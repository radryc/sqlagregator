package plan

import (
	"testing"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/sql"
)

const testCatalogYAML = `tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
      - {name: service, type: string}
      - {name: level, type: string}
      - {name: latency, type: int64}
      - {name: ratio, type: float64}
      - {name: amount, type: decimal}
      - {name: ok, type: bool}
  traces:
    signal: traces
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
      - {name: service, type: string}
      - {name: duration_ms, type: int64}
`

func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.LoadBytes([]byte(testCatalogYAML))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return cat
}

func bind(t *testing.T, query string) *Query {
	t.Helper()
	sel, err := sql.Parse(query)
	if err != nil {
		t.Fatalf("parse %q: %v", query, err)
	}
	q, err := Bind(testCatalog(t), sel)
	if err != nil {
		t.Fatalf("bind %q: %v", query, err)
	}
	return q
}

func TestBindUnknownTable(t *testing.T) {
	t.Parallel()
	sel, err := sql.Parse("SELECT service FROM nope")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := Bind(testCatalog(t), sel); err == nil {
		t.Fatal("Bind accepted an unknown table")
	}
}

func TestBindRowMode(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT service, latency FROM logs WHERE level = 'ERROR' ORDER BY latency DESC LIMIT 10 OFFSET 5")
	if !q.RowMode {
		t.Fatal("expected row mode")
	}
	if len(q.Aggs) != 0 || len(q.Groups) != 0 {
		t.Fatalf("row mode has aggregates/groups: %+v", q)
	}
	if len(q.Output) != 2 {
		t.Fatalf("output = %+v", q.Output)
	}
	for i, out := range q.Output {
		if out.Expr == nil {
			t.Fatalf("output[%d] = %+v", i, out)
		}
	}
	if !q.HasLimit || q.Limit != 10 || q.Offset != 5 {
		t.Fatalf("limit/offset = %v/%d/%d", q.HasLimit, q.Limit, q.Offset)
	}
	if len(q.OrderBy) != 1 || !q.OrderBy[0].Desc {
		t.Fatalf("order by = %+v", q.OrderBy)
	}
	if q.Alias != "logs" {
		t.Fatalf("alias = %q", q.Alias)
	}
}

func TestBindRowModeWithAlias(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT service AS svc FROM logs AS l")
	if !q.RowMode || q.Alias != "l" {
		t.Fatalf("row mode/alias = %v/%q", q.RowMode, q.Alias)
	}
	if q.Output[0].Alias != "svc" {
		t.Fatalf("output alias = %q", q.Output[0].Alias)
	}
}

func TestBindGroupProjection(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT service, level FROM logs GROUP BY service, level ORDER BY service")
	if q.RowMode {
		t.Fatal("group projection marked as row mode")
	}
	if len(q.Groups) != 2 {
		t.Fatalf("groups = %+v", q.Groups)
	}
	if len(q.Aggs) != 0 {
		t.Fatalf("groups projection has aggregates: %+v", q.Aggs)
	}
	if len(q.Output) != 2 || q.Output[0].Group != 0 || q.Output[1].Group != 1 {
		t.Fatalf("output = %+v", q.Output)
	}
}

func TestBindGroupProjectionAlias(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT service AS svc FROM logs GROUP BY service")
	if len(q.Output) != 1 || q.Output[0].Alias != "svc" {
		t.Fatalf("output = %+v", q.Output)
	}
}

func TestBindAggregates(t *testing.T) {
	t.Parallel()

	q := bind(t, `SELECT service,
		count(*) AS n,
		sum(latency) AS total,
		min(latency),
		max(latency),
		avg(latency) AS mean
	FROM logs
	GROUP BY service
	HAVING count(*) > 1
	ORDER BY mean DESC`)
	if q.RowMode {
		t.Fatal("aggregate query marked as row mode")
	}
	if len(q.Groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(q.Groups))
	}
	if len(q.Aggs) != 5 {
		t.Fatalf("aggregates = %d, want 5", len(q.Aggs))
	}
	if len(q.Output) != 6 {
		t.Fatalf("output = %d, want 6", len(q.Output))
	}
	if q.Having == nil {
		t.Fatal("HAVING was not bound")
	}
	if len(q.OrderBy) != 1 || !q.OrderBy[0].Desc {
		t.Fatalf("order by = %+v", q.OrderBy)
	}

	byFunc := map[string]*Aggregate{}
	for _, agg := range q.Aggs {
		byFunc[agg.Func] = agg
	}
	if agg := byFunc["count"]; agg == nil || !agg.Star || agg.Type != catalog.TypeInt64 {
		t.Fatalf("count(*) = %+v", agg)
	}
	if agg := byFunc["sum"]; agg == nil || agg.Type != catalog.TypeInt64 || len(agg.Partials) != 1 {
		t.Fatalf("sum = %+v", agg)
	}
	if agg := byFunc["avg"]; agg == nil || agg.Type != catalog.TypeDecimal || len(agg.Partials) != 2 {
		t.Fatalf("avg = %+v", agg)
	}
	if agg := byFunc["avg"]; agg.Partials[0].Func != "sum" || agg.Partials[1].Func != "count" {
		t.Fatalf("avg partials = %+v", agg.Partials)
	}
}

func TestBindCountStarWithoutGroup(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT count(*) FROM logs")
	if len(q.Aggs) != 1 || !q.Aggs[0].Star {
		t.Fatalf("aggregates = %+v", q.Aggs)
	}
	if len(q.Groups) != 0 {
		t.Fatalf("groups = %+v", q.Groups)
	}
}

func TestBindHavingAndOrderByAliases(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT service, count(*) AS n FROM logs GROUP BY service HAVING n > 1 ORDER BY n DESC")
	if q.Having == nil {
		t.Fatal("HAVING alias was not bound")
	}
	if len(q.OrderBy) != 1 || !q.OrderBy[0].Desc {
		t.Fatalf("order by = %+v", q.OrderBy)
	}
}

func TestBindDistinct(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT DISTINCT service FROM logs")
	if !q.Distinct {
		t.Fatal("DISTINCT was not propagated")
	}
	if !q.RowMode {
		t.Fatal("expected row mode")
	}
}

func TestBindErrors(t *testing.T) {
	t.Parallel()

	queries := []struct {
		name  string
		query string
	}{
		{"unknown select column", "SELECT missing FROM logs"},
		{"unknown where column", "SELECT service FROM logs WHERE missing = 'x'"},
		{"unknown group column", "SELECT service FROM logs GROUP BY missing"},
		{"unknown having column", "SELECT service, count(*) FROM logs GROUP BY service HAVING missing = 1"},
		{"unknown order column", "SELECT service FROM logs ORDER BY missing"},
		{"aggregate in where", "SELECT service FROM logs WHERE count(*) > 1"},
		{"aggregate in group by", "SELECT count(*) FROM logs GROUP BY count(*)"},
		{"non-grouped select", "SELECT service, level, count(*) FROM logs GROUP BY service"},
		{"projection not in group", "SELECT service FROM logs GROUP BY level"},
		{"row mode expression", "SELECT lower(service) FROM logs"},
		{"count distinct", "SELECT count(DISTINCT service) FROM logs"},
		{"sum of string", "SELECT sum(service) FROM logs"},
		{"avg of string", "SELECT avg(service) FROM logs"},
		{"unsupported aggregate", "SELECT stddev(latency) FROM logs"},
		{"having without group", "SELECT service FROM logs HAVING service = 'x'"},
	}
	for _, tt := range queries {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			sel, err := sql.Parse(tt.query)
			if err != nil {
				t.Fatalf("parse %q: %v", tt.query, err)
			}
			if _, err := Bind(testCatalog(t), sel); err == nil {
				t.Fatalf("Bind accepted %q", tt.query)
			}
		})
	}
}

func TestBindExpressionInGroupBy(t *testing.T) {
	t.Parallel()

	q := bind(t, "SELECT date_trunc('hour', timestamp) AS hour, count(*) FROM logs GROUP BY date_trunc('hour', timestamp)")
	if len(q.Groups) != 1 || len(q.Aggs) != 1 {
		t.Fatalf("query = %+v", q)
	}
	if _, ok := q.Groups[0].(*ast.FuncCall); !ok {
		t.Fatalf("group expression = %T", q.Groups[0])
	}
}
