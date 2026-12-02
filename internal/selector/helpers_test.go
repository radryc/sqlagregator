package selector

import (
	"testing"
	"time"

	"github.com/radryc/sqlagregator/internal/catalog"
)

func ep() *catalog.Endpoint {
	return &catalog.Endpoint{
		ID:            "ch-a",
		Backend:       "clickhouse",
		Role:          catalog.RoleShard,
		CoverageGroup: "archive",
		Tags:          map[string]string{"tier": "hot", "region": "us"},
		Caps:          catalog.Capabilities{Signals: []string{"logs"}},
	}
}

func TestCoverageError(t *testing.T) {
	t.Parallel()

	err := &CoverageError{Code: "gap", Message: "missing data"}
	if got := err.Error(); got != "gap: missing data" {
		t.Fatalf("Error = %q", got)
	}
	err.Missing = []string{"a", "b"}
	if got := err.Error(); got != "gap: missing data (missing: a, b)" {
		t.Fatalf("Error = %q", got)
	}
}

func TestEffectiveRole(t *testing.T) {
	t.Parallel()

	e := ep()
	if role := effectiveRole(&catalog.Endpoint{}, nil); role != catalog.RoleShard {
		t.Fatalf("empty role = %q", role)
	}
	if role := effectiveRole(e, nil); role != catalog.RoleShard {
		t.Fatalf("shard role = %q", role)
	}
	replica := ep()
	replica.Role = catalog.RoleReplica
	if role := effectiveRole(replica, nil); role != catalog.RoleReplica {
		t.Fatalf("replica role = %q", role)
	}
	if role := effectiveRole(e, []Matcher{{IDs: []string{"ch-*"}}}); role != catalog.RoleReplica {
		t.Fatalf("treated role = %q", role)
	}
}

func TestRejectReason(t *testing.T) {
	t.Parallel()

	e := ep()
	tests := []struct {
		name            string
		ep              *catalog.Endpoint
		role            catalog.Role
		sel             Selector
		excludeReplicas bool
		signal          string
		want            string
	}{
		{"ok", e, catalog.RoleShard, Selector{}, true, "logs", ""},
		{"disabled", &catalog.Endpoint{Disabled: true}, catalog.RoleShard, Selector{}, true, "", ReasonDisabled},
		{"not included", e, catalog.RoleShard, Selector{Include: []Matcher{{IDs: []string{"other"}}}}, true, "", ReasonNotIncluded},
		{"excluded", e, catalog.RoleShard, Selector{Exclude: []Matcher{{IDs: []string{"ch-*"}}}}, true, "", ReasonRequestExclude},
		{"replica", e, catalog.RoleReplica, Selector{}, true, "", ReasonReplica},
		{"replica included", e, catalog.RoleReplica, Selector{IncludeReplicas: true}, true, "", ""},
		{"missing signal", e, catalog.RoleShard, Selector{}, true, "traces", ReasonMissingCapability},
	}
	for _, tt := range tests {
		if got := rejectReason(tt.ep, tt.role, tt.sel, tt.excludeReplicas, tt.signal); got != tt.want {
			t.Fatalf("%s: reason = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestMatcherMatches(t *testing.T) {
	t.Parallel()

	e := ep()
	cases := []struct {
		name string
		m    Matcher
		role catalog.Role
		want bool
	}{
		{"empty", Matcher{}, catalog.RoleShard, true},
		{"id glob", Matcher{IDs: []string{"ch-*"}}, catalog.RoleShard, true},
		{"id miss", Matcher{IDs: []string{"bq"}}, catalog.RoleShard, false},
		{"backend", Matcher{Backends: []string{"click*"}}, catalog.RoleShard, true},
		{"backend miss", Matcher{Backends: []string{"bigquery"}}, catalog.RoleShard, false},
		{"role", Matcher{Roles: []string{"shard"}}, catalog.RoleShard, true},
		{"role miss", Matcher{Roles: []string{"replica"}}, catalog.RoleShard, false},
		{"group", Matcher{Groups: []string{"arch*"}}, catalog.RoleShard, true},
		{"group miss", Matcher{Groups: []string{"live"}}, catalog.RoleShard, false},
		{"tag", Matcher{Tags: map[string]string{"tier": "hot"}}, catalog.RoleShard, true},
		{"tag glob", Matcher{Tags: map[string]string{"region": "us*"}}, catalog.RoleShard, true},
		{"tag miss", Matcher{Tags: map[string]string{"tier": "cold"}}, catalog.RoleShard, false},
		{"tag absent", Matcher{Tags: map[string]string{"missing": "*"}}, catalog.RoleShard, false},
	}
	for _, tt := range cases {
		if got := tt.m.matches(e, tt.role); got != tt.want {
			t.Fatalf("%s: matches = %v", tt.name, got)
		}
	}
	if !globAny([]string{"x", "ch-*"}, "ch-a") {
		t.Fatal("globAny missed a match")
	}
	if globAny([]string{"x"}, "ch-a") {
		t.Fatal("globAny matched incorrectly")
	}
	if !glob("ch-a", "ch-a") || !glob("ch-*", "ch-a") {
		t.Fatal("glob is wrong")
	}
	if glob("[", "x") {
		t.Fatal("glob accepted an invalid pattern")
	}
}

func TestShardCountAndMissingMembers(t *testing.T) {
	t.Parallel()

	cat := testSelectorCatalog(t)
	if got := shardCount(cat, "logs", "archive"); got != 3 {
		t.Fatalf("shardCount = %d", got)
	}
	if got := shardCount(cat, "logs", "missing"); got != 0 {
		t.Fatalf("shardCount missing = %d", got)
	}

	selected := []*catalog.Endpoint{cat.Endpoints["a"]}
	missing := missingMembers(cat, "logs", "archive", selected, 2)
	if len(missing) != 2 || missing[0] != "b" || missing[1] != "c" {
		t.Fatalf("missingMembers = %v", missing)
	}
	if got := missingMembers(cat, "logs", "archive", []*catalog.Endpoint{}, 2); len(got) != 3 {
		t.Fatalf("missingMembers none = %v", got)
	}
	if got := missingMembers(cat, "logs", "archive", []*catalog.Endpoint{cat.Endpoints["a"]}, 3); len(got) != 2 {
		t.Fatalf("missingMembers required = %v", got)
	}
}

func TestCoverageFraction(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	window := catalog.TimeRange{From: from, To: from.Add(time.Hour)}

	if got := coverageFraction(CoverageInfo{}, nil, window); got != 1 {
		t.Fatalf("empty fraction = %v", got)
	}
	if got := coverageFraction(CoverageInfo{Groups: []GroupCoverage{{Mode: "hash", Selected: 1, Required: 2}}}, nil, window); got != 0.5 {
		t.Fatalf("hash fraction = %v", got)
	}
	if got := coverageFraction(CoverageInfo{Groups: []GroupCoverage{{Mode: "hash", Selected: 1, Required: 0}}}, nil, window); got != 1 {
		t.Fatalf("hash unrequired fraction = %v", got)
	}
	if got := coverageFraction(CoverageInfo{Groups: []GroupCoverage{{Mode: "time", Gaps: []catalog.TimeRange{{From: from, To: from.Add(30 * time.Minute)}}}}}, nil, window); got != 0.5 {
		t.Fatalf("time fraction = %v", got)
	}
	if got := coverageFraction(CoverageInfo{Groups: []GroupCoverage{{Mode: "unknown"}}}, nil, window); got != 1 {
		t.Fatalf("unknown fraction = %v", got)
	}
	if got := coverageFraction(CoverageInfo{}, nil, catalog.TimeRange{}); got != 1 {
		t.Fatalf("zero window fraction = %v", got)
	}
}

func TestIntervalHelpers(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := func(start, end int) catalog.TimeRange {
		return catalog.TimeRange{From: from.Add(time.Duration(start) * time.Hour), To: from.Add(time.Duration(end) * time.Hour)}
	}

	if mergeIntervals(nil) != nil {
		t.Fatal("mergeIntervals(nil) != nil")
	}
	merged := mergeIntervals([]catalog.TimeRange{r(2, 3), r(0, 1), r(1, 2), r(4, 5)})
	if len(merged) != 2 || !merged[0].From.Equal(r(0, 1).From) || !merged[0].To.Equal(r(3, 0).From) {
		t.Fatalf("merged = %+v", merged)
	}

	window := r(0, 4)
	gaps := subtract(window, []catalog.TimeRange{r(-1, 0), r(1, 2), r(3, 5)})
	if len(gaps) != 2 || !gaps[0].From.Equal(r(0, 1).From) || !gaps[1].From.Equal(r(2, 3).From) {
		t.Fatalf("gaps = %+v", gaps)
	}
	if gaps := subtract(window, []catalog.TimeRange{r(0, 4)}); len(gaps) != 0 {
		t.Fatalf("full gaps = %+v", gaps)
	}
}

func testSelectorCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.LoadBytes([]byte(`tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
coverage_groups:
  archive: {mode: hash, members: 2}
endpoints:
  - id: a
    backend: clickhouse
    tables: [logs]
    role: shard
    coverage_group: archive
    source: logs
  - id: b
    backend: clickhouse
    tables: [logs]
    role: shard
    coverage_group: archive
    source: logs
  - id: c
    backend: clickhouse
    tables: [logs]
    role: shard
    coverage_group: archive
    source: logs
`))
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	return cat
}
