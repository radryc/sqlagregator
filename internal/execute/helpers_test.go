package execute

import (
	"context"
	"testing"
	"time"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/plan"
)

func execCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.LoadBytes([]byte(`tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
      - {name: service, type: string}
      - {name: latency, type: int64}
      - {name: ratio, type: float64}
endpoints:
  - id: ch
    backend: clickhouse
    tables: [logs]
    role: shard
    source: logs
`))
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	return cat
}

func TestExpectedSchemaAndTypes(t *testing.T) {
	t.Parallel()
	cat := execCatalog(t)
	table, _ := cat.Table("logs")
	col := func(name string) ast.Expr { return &ast.ColumnRef{Name: name} }

	row := &plan.Query{Table: table, RowMode: true, Output: []plan.Output{{Alias: "a"}, {Alias: "b"}}}
	if got := expectedSchema(row); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("row schema = %v", got)
	}
	if got := expectedTypes(row); len(got) != 0 {
		t.Fatalf("row types = %v", got)
	}

	agg := &plan.Query{
		Table:  table,
		Groups: []ast.Expr{col("timestamp"), col("service")},
		Aggs: []*plan.Aggregate{
			{Partials: []plan.Partial{
				{Alias: "p0", Func: "count"},
				{Alias: "p1", Func: "sum", Type: catalog.TypeInt64},
				{Alias: "p2", Func: "sum", Type: catalog.TypeFloat64},
				{Alias: "p3", Func: "min", Type: catalog.TypeString},
			}},
		},
	}
	schema := expectedSchema(agg)
	if len(schema) != 6 || schema[0] != "k0" || schema[1] != "k1" || schema[5] != "p3" {
		t.Fatalf("agg schema = %v", schema)
	}
	types := expectedTypes(agg)
	if len(types) != 6 || types[0] != catalog.TypeTimestamp || types[1] != catalog.TypeString ||
		types[2] != catalog.TypeInt64 || types[3] != catalog.TypeDecimal ||
		types[4] != catalog.TypeFloat64 || types[5] != catalog.TypeString {
		t.Fatalf("agg types = %v", types)
	}

	// Unknown group columns fall back to string instead of failing the schema.
	broken := &plan.Query{Table: table, Groups: []ast.Expr{col("missing")}}
	if got := expectedTypes(broken); len(got) != 1 || got[0] != catalog.TypeString {
		t.Fatalf("broken types = %v", got)
	}
}

func TestPrepareErrorsAndMode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	if _, err := (&Coordinator{}).prepare(ctx, Request{}); err == nil {
		t.Fatal("prepare accepted a nil catalog")
	}
	cat := execCatalog(t)
	coord := New(cat)
	now := time.Now().UTC()

	for _, req := range []Request{
		{SQL: "not sql", From: now.Add(-time.Hour), To: now},
		{SQL: "SELECT count(*) FROM nope", From: now.Add(-time.Hour), To: now},
		{SQL: "SELECT count(*) FROM logs", From: now, To: now.Add(-time.Hour)},
	} {
		if _, err := coord.prepare(ctx, req); err == nil {
			t.Fatalf("prepare accepted %+v", req)
		}
	}

	p, err := coord.prepare(ctx, Request{SQL: "SELECT count(*) FROM logs", To: now})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(p.entries) != 1 {
		t.Fatalf("entries = %d", len(p.entries))
	}
	if got := modeFor(p); got != "passthrough" {
		t.Fatalf("mode = %q", got)
	}
	p.entries = append(p.entries, p.entries[0])
	if got := modeFor(p); got != "federated" {
		t.Fatalf("mode = %q", got)
	}

	if got := max(1, 2); got != 2 {
		t.Fatalf("max = %d", got)
	}
	if got := max(2, 1); got != 2 {
		t.Fatalf("max = %d", got)
	}

	noDialect := execCatalog(t)
	noDialect.Endpoints["ch"].Backend = "mysql"
	if _, err := New(noDialect).prepare(ctx, Request{SQL: "SELECT count(*) FROM logs", To: now}); err == nil {
		t.Fatal("prepare accepted an endpoint without a dialect")
	}
}

func TestRunOneWithoutBackend(t *testing.T) {
	t.Parallel()

	cat := execCatalog(t)
	coord := New(cat)
	table, _ := cat.Table("logs")
	out := coord.runOne(context.Background(), pushdownEntry{endpoint: cat.Endpoints["ch"]}, &prepared{
		query: &plan.Query{Table: table},
	})
	if out.err == nil {
		t.Fatal("runOne accepted a missing backend")
	}
}
