package catalog

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const catalogTestYAML = `tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
      - {name: service, type: string}
      - {name: latency, type: int64}
      - {name: partition, type: string}
  traces:
    signal: traces
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
defaults:
  exclude_replicas: false
backends:
  clickhouse:
    signals: [logs, metrics]
    enforces_partition_scope: true
coverage_groups:
  archive:
    mode: time
endpoints:
  - id: ch-a
    backend: clickhouse
    tables: [logs]
    role: shard
    coverage_group: archive
    source: strata.logs
    partition:
      kind: column
      column: partition
  - id: bq
    backend: bigquery
    tables: [logs, traces]
    role: shard
    source: project.dataset.all
  - id: replica
    backend: clickhouse
    tables: [logs]
    role: replica
    replica_of: archive
    source: replica.logs
  - id: disabled
    backend: clickhouse
    tables: [logs]
    disabled: true
`

func loadTestCatalog(t *testing.T) *Catalog {
	t.Helper()
	cat, err := LoadBytes([]byte(catalogTestYAML))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cat
}

func TestLoadAndLookups(t *testing.T) {
	t.Parallel()
	cat := loadTestCatalog(t)

	table, ok := cat.Table("logs")
	if !ok {
		t.Fatal("logs table missing")
	}
	if table.Name != "logs" || table.Signal != "logs" || table.TimeColumn != "timestamp" {
		t.Fatalf("table = %+v", table)
	}
	col, ok := table.Column("latency")
	if !ok || col.Type != TypeInt64 {
		t.Fatalf("column = %+v, %v", col, ok)
	}
	if _, ok := table.Column("missing"); ok {
		t.Fatal("Column found a missing column")
	}

	if _, ok := cat.Table("db.logs"); !ok {
		t.Fatal("Table did not accept a schema-qualified name")
	}
	if _, ok := cat.Table("nope"); ok {
		t.Fatal("Table found an unknown table")
	}

	if ids := cat.IDs(); len(ids) != 4 || ids[0] != "bq" {
		t.Fatalf("IDs = %v", ids)
	}

	group := cat.Group("archive")
	if group == nil || group.Mode != "time" {
		t.Fatalf("Group(archive) = %+v", group)
	}
	if missing := cat.Group("missing"); missing == nil || missing.Mode != "hash" {
		t.Fatalf("Group(missing) = %+v", missing)
	}
}

func TestEndpointLookups(t *testing.T) {
	t.Parallel()
	cat := loadTestCatalog(t)

	endpoints := cat.EndpointsFor("logs")
	if len(endpoints) != 4 {
		t.Fatalf("EndpointsFor(logs) = %d, want 4", len(endpoints))
	}
	for i := 1; i < len(endpoints); i++ {
		if endpoints[i-1].ID > endpoints[i].ID {
			t.Fatalf("endpoints not sorted by id: %v", endpoints)
		}
	}

	traces := cat.EndpointsFor("traces")
	if len(traces) != 1 || traces[0].ID != "bq" {
		t.Fatalf("EndpointsFor(traces) = %v", traces)
	}

	if (&Endpoint{}).Serves("anything") != true {
		t.Fatal("endpoint with no table list should serve every table")
	}
	if !(&Endpoint{Tables: []string{"logs"}}).Serves("logs") {
		t.Fatal("Serves(logs) = false")
	}
	if (&Endpoint{Tables: []string{"logs"}}).Serves("traces") {
		t.Fatal("Serves(traces) = true")
	}
}

func TestCapabilitiesAndDefaults(t *testing.T) {
	t.Parallel()

	caps := Capabilities{Signals: []string{"logs", "metrics"}}
	if !caps.SupportsSignal("logs") || !caps.SupportsSignal("metrics") {
		t.Fatal("SupportsSignal rejected a declared signal")
	}
	if caps.SupportsSignal("traces") {
		t.Fatal("SupportsSignal accepted an undeclared signal")
	}
	if !(Capabilities{}).SupportsSignal("traces") {
		t.Fatal("empty signal list should support everything")
	}
	if !(Capabilities{Signals: []string{"logs"}}).SupportsSignal("") {
		t.Fatal("empty signal should be supported")
	}

	cat := loadTestCatalog(t)
	if cat.ExcludeReplicasByDefault() {
		t.Fatal("expected exclude_replicas default to be honored (false)")
	}

	cat, err := LoadBytes([]byte(catalogTestYAML))
	if err != nil {
		t.Fatal(err)
	}
	// Backend defaults are inherited.
	ep := cat.Endpoints["ch-a"]
	if len(ep.Caps.Signals) != 2 || !ep.Caps.EnforcesPartitionScope {
		t.Fatalf("backend defaults not inherited: %+v", ep.Caps)
	}

	// A replica inherits its coverage group from replica_of.
	replica := cat.Endpoints["replica"]
	if replica.CoverageGroup != "archive" {
		t.Fatalf("replica coverage group = %q", replica.CoverageGroup)
	}
	if replica.Role != RoleReplica {
		t.Fatalf("replica role = %q", replica.Role)
	}
}

func TestExcludeReplicasDefaultIsTrue(t *testing.T) {
	t.Parallel()

	cat, err := LoadBytes([]byte(`tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
`))
	if err != nil {
		t.Fatal(err)
	}
	if !cat.ExcludeReplicasByDefault() {
		t.Fatal("nil exclude_replicas should default to true")
	}
}

func TestLoadFile(t *testing.T) {
	t.Parallel()

	if _, err := LoadFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("LoadFile accepted a missing file")
	}

	path := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(path, []byte(catalogTestYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if len(cat.Tables) != 2 {
		t.Fatalf("tables = %d", len(cat.Tables))
	}
}

func TestNewValidatesInputs(t *testing.T) {
	t.Parallel()

	table := func() map[string]*Table {
		return map[string]*Table{
			"logs": {
				TimeColumn: "timestamp",
				Columns:    []Column{{Name: "timestamp", Type: TypeTimestamp}},
			},
		}
	}

	if _, err := New(table(), []*Endpoint{
		{ID: "dup", Backend: "x"},
		{ID: "dup", Backend: "x"},
	}, nil, nil, Defaults{}); err == nil {
		t.Fatal("New accepted duplicate endpoint ids")
	}

	// Nil endpoints are skipped and nil maps are initialized.
	cat, err := New(table(), []*Endpoint{nil, {ID: "ok", Backend: "x"}}, nil, nil, Defaults{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(cat.Endpoints) != 1 || cat.Groups == nil || cat.Backends == nil {
		t.Fatalf("catalog = %+v", cat)
	}
}

func TestFinalizeValidation(t *testing.T) {
	t.Parallel()

	baseTable := `tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
`

	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "endpoint missing id",
			yaml: baseTable + "endpoints:\n  - backend: x\n    tables: [logs]\n    source: logs\n",
		},
		{
			name: "endpoint missing backend",
			yaml: baseTable + "endpoints:\n  - id: e\n    tables: [logs]\n    source: logs\n",
		},
		{
			name: "unknown role",
			yaml: baseTable + "endpoints:\n  - id: e\n    backend: x\n    role: leader\n    tables: [logs]\n    source: logs\n",
		},
		{
			name: "unknown table",
			yaml: baseTable + "endpoints:\n  - id: e\n    backend: x\n    tables: [other]\n    source: other\n",
		},
		{
			name: "multi-table source required",
			yaml: `tables:
  a:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
  b:
    signal: traces
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
endpoints:
  - id: e
    backend: x
    tables: [a, b]
`,
		},
		{
			name: "unknown partition kind",
			yaml: baseTable + "endpoints:\n  - id: e\n    backend: x\n    tables: [logs]\n    source: logs\n    partition: {kind: mystery}\n",
		},
		{
			name: "table missing time column",
			yaml: `tables:
  logs:
    signal: logs
    columns:
      - {name: timestamp, type: timestamp}
`,
		},
		{
			name: "time column not declared",
			yaml: `tables:
  logs:
    signal: logs
    time_column: ts
    columns:
      - {name: timestamp, type: timestamp}
`,
		},
		{
			name: "unknown coverage mode",
			yaml: baseTable + "coverage_groups:\n  g: {mode: mystery}\n",
		},
		{
			name: "hash members unmet",
			yaml: baseTable + "coverage_groups:\n  g: {mode: hash, members: 3}\nendpoints:\n  - id: e\n    backend: x\n    tables: [logs]\n    source: logs\n    coverage_group: g\n",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			if _, err := LoadBytes([]byte(tt.yaml)); err == nil {
				t.Fatalf("LoadBytes accepted invalid catalog:\n%s", tt.yaml)
			}
		})
	}
}

func TestTimeRangeUnmarshalYAML(t *testing.T) {
	t.Parallel()

	var out struct {
		Range TimeRange `yaml:"range"`
	}
	if err := yaml.Unmarshal([]byte("range:\n  from: 2026-11-01T00:00:00Z\n  to: 2026-11-02T00:00:00Z\n"), &out); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	want := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if !out.Range.From.Equal(want) {
		t.Fatalf("from = %v", out.Range.From)
	}
	if !out.Range.To.Equal(want.Add(24 * time.Hour)) {
		t.Fatalf("to = %v", out.Range.To)
	}

	if err := yaml.Unmarshal([]byte("range:\n  from: not-a-time\n  to: 2026-11-02T00:00:00Z\n"), &out); err == nil {
		t.Fatal("UnmarshalYAML accepted an invalid from time")
	}
	if err := yaml.Unmarshal([]byte("range:\n  from: 2026-11-01T00:00:00Z\n  to: not-a-time\n"), &out); err == nil {
		t.Fatal("UnmarshalYAML accepted an invalid to time")
	}
}
