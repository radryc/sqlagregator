package rewrite

import (
	"errors"
	"testing"
	"time"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/plan"
	"github.com/radryc/sqlagregator/internal/sql"
)

const rewriteCatalogYAML = `tables:
  logs:
    signal: logs
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
      - {name: service, type: string}
      - {name: level, type: string}
      - {name: latency, type: int64}
      - {name: partition, type: string}
  traces:
    signal: traces
    time_column: timestamp
    columns:
      - {name: timestamp, type: timestamp}
      - {name: service, type: string}
      - {name: duration_ms, type: int64}
`

func rewriteCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.LoadBytes([]byte(rewriteCatalogYAML))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return cat
}

func bindQuery(t *testing.T, cat *catalog.Catalog, query string) *plan.Query {
	t.Helper()
	sel, err := sql.Parse(query)
	if err != nil {
		t.Fatalf("parse %q: %v", query, err)
	}
	q, err := plan.Bind(cat, sel)
	if err != nil {
		t.Fatalf("bind %q: %v", query, err)
	}
	return q
}

func rowQuery(t *testing.T, cat *catalog.Catalog) *plan.Query {
	return bindQuery(t, cat, "SELECT service, latency FROM logs WHERE level = 'ERROR'")
}

func aggQuery(t *testing.T, cat *catalog.Catalog) *plan.Query {
	return bindQuery(t, cat, "SELECT service, count(*), avg(latency) FROM logs WHERE level = 'ERROR' GROUP BY service")
}

func countQuery(table *catalog.Table) *plan.Query {
	return &plan.Query{
		Table: table,
		Aggs: []*plan.Aggregate{{
			Func:     "count",
			Partials: []plan.Partial{{Alias: "p0", Func: "count"}},
		}},
	}
}

func TestBuildNilQuery(t *testing.T) {
	t.Parallel()

	if _, err := Build(nil, nil, time.Time{}, time.Time{}, Scope{}); err == nil {
		t.Fatal("Build accepted a nil query")
	}
	if _, err := Build(&plan.Query{}, nil, time.Time{}, time.Time{}, Scope{}); err == nil {
		t.Fatal("Build accepted a query without a table")
	}
}

func TestBuildRowMode(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	ep := &catalog.Endpoint{ID: "primary", Backend: "clickhouse", Source: "strata.logs"}

	p, err := Build(rowQuery(t, cat), ep, from, to, Scope{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.Source != "strata.logs" || p.Backend != "clickhouse" {
		t.Fatalf("source/backend = %q/%q", p.Source, p.Backend)
	}
	if !p.RowMode {
		t.Fatal("RowMode = false")
	}
	if !p.From.Equal(from) || !p.To.Equal(to) {
		t.Fatalf("range = %v..%v", p.From, p.To)
	}
	if col, ok := p.TimeColumn.(*ast.ColumnRef); !ok || col.Name != "timestamp" {
		t.Fatalf("time column = %#v", p.TimeColumn)
	}
	if len(p.Projections) != 2 {
		t.Fatalf("projections = %+v", p.Projections)
	}
	if p.Projections[0].Alias != "service" || p.Projections[0].Type != catalog.TypeString {
		t.Fatalf("projection[0] = %+v", p.Projections[0])
	}
	if p.Projections[1].Type != catalog.TypeInt64 {
		t.Fatalf("projection[1] = %+v", p.Projections[1])
	}
	if len(p.Filters) != 1 {
		t.Fatalf("filters = %+v", p.Filters)
	}
}

func TestBuildAggregate(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	q := aggQuery(t, cat)

	p, err := Build(q, &catalog.Endpoint{ID: "ep", Backend: "bigquery", Source: "project.dataset.logs"}, time.Time{}, time.Time{}, Scope{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.RowMode {
		t.Fatal("aggregate pushdown marked RowMode")
	}
	if len(p.GroupBy) != 1 || len(p.GroupAliases) != 1 || p.GroupAliases[0] != "k0" {
		t.Fatalf("groups = %+v / %+v", p.GroupBy, p.GroupAliases)
	}
	if len(p.GroupTypes) != 1 || p.GroupTypes[0] != catalog.TypeString {
		t.Fatalf("group types = %+v", p.GroupTypes)
	}
	// count(*) has one partial; avg has sum+count partials.
	if len(p.Partials) != 3 {
		t.Fatalf("partials = %+v", p.Partials)
	}
	if len(p.Filters) != 1 {
		t.Fatalf("filters = %+v", p.Filters)
	}
}

func TestBuildWithoutAggregatesOrRowMode(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	q := bindQuery(t, cat, "SELECT service FROM logs GROUP BY service")
	q.Groups = nil
	if _, err := Build(q, nil, time.Time{}, time.Time{}, Scope{}); err == nil {
		t.Fatal("Build accepted a query without aggregates or row mode")
	}
}

func TestBuildRowModeMissingExpression(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	q := rowQuery(t, cat)
	q.Output = append(q.Output, plan.Output{Alias: "broken"})
	if _, err := Build(q, nil, time.Time{}, time.Time{}, Scope{}); err == nil {
		t.Fatal("Build accepted a row projection without an expression")
	}
}

func TestBuildTooManyGroupKeys(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("logs")
	q := &plan.Query{Table: table}
	for i := 0; i < 64; i++ {
		q.Groups = append(q.Groups, &ast.ColumnRef{Name: "service"})
	}
	q.Aggs = []*plan.Aggregate{{Func: "count"}}
	if _, err := Build(q, nil, time.Time{}, time.Time{}, Scope{}); err == nil {
		t.Fatal("Build accepted more than 63 group keys")
	}
}

func TestBuildScopeColumnDefault(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	scope := Scope{Restricted: true, Partitions: []string{"p1", "p2"}}

	p, err := Build(aggQuery(t, cat), nil, time.Time{}, time.Time{}, scope)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.Partition == nil || p.Partition.Kind != "column" || p.Partition.Column != "partition" {
		t.Fatalf("partition = %+v", p.Partition)
	}
	if len(p.Partition.Partitions) != 2 {
		t.Fatalf("partitions = %+v", p.Partition.Partitions)
	}
}

func TestBuildScopeExplicitColumn(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	ep := &catalog.Endpoint{
		ID:        "ep",
		Partition: &catalog.PartitionBinding{Kind: "column", Column: "service"},
	}
	scope := Scope{Restricted: true, Partitions: []string{"p1"}}
	p, err := Build(aggQuery(t, cat), ep, time.Time{}, time.Time{}, scope)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.Partition.Column != "service" {
		t.Fatalf("column = %q", p.Partition.Column)
	}
}

func TestBuildScopeErrors(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)

	tests := []struct {
		name  string
		table string
		ep    *catalog.Endpoint
		scope Scope
	}{
		{
			name:  "no visible partitions",
			table: "logs",
			scope: Scope{Restricted: true},
		},
		{
			name:  "unenforceable endpoint",
			table: "traces",
			ep:    &catalog.Endpoint{ID: "traces-ep"},
			scope: Scope{Restricted: true, Partitions: []string{"p1"}},
		},
		{
			name:  "unknown binding kind",
			table: "logs",
			ep:    &catalog.Endpoint{ID: "ep", Partition: &catalog.PartitionBinding{Kind: "mystery"}},
			scope: Scope{Restricted: true, Partitions: []string{"p1"}},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			table, _ := cat.Table(tt.table)
			q := countQuery(table)
			if _, err := Build(q, tt.ep, time.Time{}, time.Time{}, tt.scope); !errors.Is(err, ErrScopeNotEnforceable) {
				t.Fatalf("error = %v, want ErrScopeNotEnforceable", err)
			}
		})
	}
}

func TestBuildScopeEnforcedByEndpoint(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("traces")
	q := countQuery(table)
	ep := &catalog.Endpoint{ID: "ep", Caps: catalog.Capabilities{EnforcesPartitionScope: true}}

	p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.Partition != nil {
		t.Fatalf("partition = %+v, want nil", p.Partition)
	}
}

func TestBuildScopeAttribute(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("logs")

	t.Run("endpoint binding", func(t *testing.T) {
		ep := &catalog.Endpoint{
			ID:        "ep",
			Partition: &catalog.PartitionBinding{Kind: "attribute", Path: []string{"attrs", "team"}},
			Binding:   &catalog.PartitionBindingValue{Partition: "p1", Attributes: map[string]string{"team": "blue"}},
		}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if len(p.Partition.Values) != 1 || p.Partition.Values[0] != "blue" {
			t.Fatalf("values = %+v", p.Partition.Values)
		}
	})

	t.Run("scope bindings", func(t *testing.T) {
		ep := &catalog.Endpoint{
			ID:        "ep",
			Partition: &catalog.PartitionBinding{Kind: "attribute", Path: []string{"attrs", "team"}},
		}
		scope := Scope{
			Restricted: true,
			Partitions: []string{"p1", "p2"},
			Bindings: []catalog.PartitionBindingValue{
				{Partition: "p1", Attributes: map[string]string{"team": "blue"}},
				{Partition: "p2"},
			},
		}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, scope)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if len(p.Partition.Values) != 2 || p.Partition.Values[0] != "blue" || p.Partition.Values[1] != "p2" {
			t.Fatalf("values = %+v", p.Partition.Values)
		}
	})

	t.Run("short path", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: &catalog.PartitionBinding{Kind: "attribute", Path: []string{"team"}}}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}}); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestBuildScopeAccountRegion(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("logs")
	binding := &catalog.PartitionBinding{Kind: "account_region"}

	t.Run("endpoint binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{Account: "123", Region: "us-east-1"}}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if len(p.Partition.Pairs) != 1 || p.Partition.Pairs[0].Account != "123" {
			t.Fatalf("pairs = %+v", p.Partition.Pairs)
		}
	})

	t.Run("empty endpoint binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{}}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}}); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("scope bindings deduplicate", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding}
		scope := Scope{
			Restricted: true,
			Partitions: []string{"p1", "p2"},
			Bindings: []catalog.PartitionBindingValue{
				{Partition: "p1", Account: "123", Region: "us-east-1"},
				{Partition: "p2", Account: "123", Region: "us-east-1"},
			},
		}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, scope)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if len(p.Partition.Pairs) != 1 {
			t.Fatalf("pairs = %+v", p.Partition.Pairs)
		}
	})

	t.Run("missing partition binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}}); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestBuildScopeDataSource(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("logs")
	binding := &catalog.PartitionBinding{Kind: "data_source"}

	t.Run("endpoint binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{DataSource: "ds1"}}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
		if err != nil || len(p.Partition.Values) != 1 || p.Partition.Values[0] != "ds1" {
			t.Fatalf("partition = %+v, err = %v", p.Partition, err)
		}
	})

	t.Run("empty value", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{}}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}}); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("scope binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding}
		scope := Scope{
			Restricted: true,
			Partitions: []string{"p1", "p2"},
			Bindings:   []catalog.PartitionBindingValue{{Partition: "p1", DataSource: "ds1"}, {Partition: "p2", DataSource: "ds2"}},
		}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, scope)
		if err != nil || len(p.Partition.Values) != 2 {
			t.Fatalf("partition = %+v, err = %v", p.Partition, err)
		}
	})
}

func TestBuildScopeLogGroup(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("logs")
	binding := &catalog.PartitionBinding{Kind: "log_group"}

	t.Run("endpoint log groups", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{LogGroups: []string{"g1", "g2"}}}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
		if err != nil || len(p.Partition.Values) != 2 {
			t.Fatalf("partition = %+v, err = %v", p.Partition, err)
		}
	})

	t.Run("endpoint single log group", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{LogGroup: "g1"}}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
		if err != nil || len(p.Partition.Values) != 1 {
			t.Fatalf("partition = %+v, err = %v", p.Partition, err)
		}
	})

	t.Run("empty endpoint binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding, Binding: &catalog.PartitionBindingValue{}}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}}); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("scope bindings", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding}
		scope := Scope{
			Restricted: true,
			Partitions: []string{"p1", "p2"},
			Bindings: []catalog.PartitionBindingValue{
				{Partition: "p1", LogGroups: []string{"g1", "g2"}},
				{Partition: "p2", LogGroup: "g3"},
			},
		}
		q := countQuery(table)
		p, err := Build(q, ep, time.Time{}, time.Time{}, scope)
		if err != nil || len(p.Partition.Values) != 3 {
			t.Fatalf("partition = %+v, err = %v", p.Partition, err)
		}
	})

	t.Run("empty scope binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding}
		scope := Scope{Restricted: true, Partitions: []string{"p1"}, Bindings: []catalog.PartitionBindingValue{{Partition: "p1"}}}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, scope); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("missing scope binding", func(t *testing.T) {
		ep := &catalog.Endpoint{ID: "ep", Partition: binding}
		q := countQuery(table)
		if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}}); !errors.Is(err, ErrScopeNotEnforceable) {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestBuildScopeFixed(t *testing.T) {
	t.Parallel()
	cat := rewriteCatalog(t)
	table, _ := cat.Table("logs")
	binding := &catalog.PartitionBinding{Kind: "fixed", Values: []string{"p1", "p2"}}

	ep := &catalog.Endpoint{ID: "ep", Partition: binding}
	q := countQuery(table)

	p, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"p1"}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if p.Partition != nil {
		t.Fatalf("partition = %+v, want nil", p.Partition)
	}

	if _, err := Build(q, ep, time.Time{}, time.Time{}, Scope{Restricted: true, Partitions: []string{"outside"}}); !errors.Is(err, ErrScopeNotEnforceable) {
		t.Fatalf("error = %v", err)
	}
}

func TestContainsString(t *testing.T) {
	t.Parallel()

	if !containsString([]string{"a", "b"}, "b") {
		t.Fatal("containsString missed b")
	}
	if containsString([]string{"a"}, "b") {
		t.Fatal("containsString found b")
	}
}
