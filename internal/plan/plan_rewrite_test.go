package plan

import (
	"testing"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/sql"
	"github.com/radryc/sqlagregator/internal/value"
)

func TestRewriteHavingAndOrderByExpressions(t *testing.T) {
	t.Parallel()
	cat := testCatalog(t)

	valid := []string{
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING upper(service) = 'A' ORDER BY lower(service)",
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING count(*) > 1 ORDER BY count(*) DESC",
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING NOT (count(*) = 1)",
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING count(*) BETWEEN 1 AND 5",
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING count(*) IN (1, 2, 3)",
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING upper(service) LIKE 'A%'",
		"SELECT service, count(*) AS n FROM logs GROUP BY service HAVING CAST(count(*) AS bigint) > 1",
		"SELECT service, count(*) AS n FROM logs GROUP BY service ORDER BY 1",
		"SELECT service, latency FROM logs ORDER BY latency",
		"SELECT service, latency FROM logs ORDER BY upper(service)",
	}
	for _, query := range valid {
		sel, err := sql.Parse(query)
		if err != nil {
			t.Fatalf("parse %q: %v", query, err)
		}
		if _, err := Bind(cat, sel); err != nil {
			t.Fatalf("bind %q: %v", query, err)
		}
	}

	invalid := []string{
		"SELECT service, count(*) FROM logs GROUP BY service HAVING count(latency) > 1",
		"SELECT service, count(*) FROM logs GROUP BY service HAVING level = 'x'",
		"SELECT service, latency FROM logs ORDER BY missing",
		"SELECT service, count(*) FROM logs GROUP BY service HAVING count(*) > 1 AND level = 'x'",
	}
	for _, query := range invalid {
		sel, err := sql.Parse(query)
		if err != nil {
			t.Fatalf("parse %q: %v", query, err)
		}
		if _, err := Bind(cat, sel); err == nil {
			t.Fatalf("Bind accepted %q", query)
		}
	}
}

func TestRewriteExprNil(t *testing.T) {
	t.Parallel()

	if got, err := rewriteExpr(nil, &Query{}, nil, nil, nil); err != nil || got != nil {
		t.Fatalf("rewriteExpr(nil) = %v, %v", got, err)
	}
}

func TestAggregateHelpers(t *testing.T) {
	t.Parallel()

	col := &ast.ColumnRef{Name: "latency"}
	if !isAggregate("COUNT") || !isAggregate("stddev") || isAggregate("lower") {
		t.Fatal("isAggregate is wrong")
	}
	if !containsAggregate(&ast.Binary{Op: ">", X: &ast.FuncCall{Name: "count", Star: true}, Y: &ast.Literal{Value: value.Int64(1)}}) {
		t.Fatal("containsAggregate missed a nested aggregate")
	}
	if containsAggregate(col) {
		t.Fatal("containsAggregate found an aggregate in a column")
	}

	q := &Query{Aggs: []*Aggregate{
		{Alias: "n", Func: "count", Star: true},
		{Alias: "mean", Func: "avg", Arg: col},
	}}
	if alias, ok := aggregateAlias(&ast.FuncCall{Name: "COUNT", Star: true}, q); !ok || alias != "n" {
		t.Fatalf("aggregateAlias count = %q, %v", alias, ok)
	}
	if alias, ok := aggregateAlias(&ast.FuncCall{Name: "avg", Args: []ast.Expr{col}}, q); !ok || alias != "mean" {
		t.Fatalf("aggregateAlias avg = %q, %v", alias, ok)
	}
	if _, ok := aggregateAlias(&ast.FuncCall{Name: "sum", Args: []ast.Expr{col}}, q); ok {
		t.Fatal("aggregateAlias found an unselected aggregate")
	}

	if !groupContains([]ast.Expr{col}, ast.Canonical(col)) {
		t.Fatal("groupContains missed a group")
	}
	if groupContains([]ast.Expr{col}, "col(.missing)") {
		t.Fatal("groupContains found a missing group")
	}

	used := map[string]bool{}
	if got := uniqueAlias("n", "fallback", used); got != "n" {
		t.Fatalf("uniqueAlias preferred = %q", got)
	}
	if got := uniqueAlias("n", "fallback", used); got != "n_2" {
		t.Fatalf("uniqueAlias duplicate = %q", got)
	}
	if got := uniqueAlias("", "fallback", used); got != "fallback" {
		t.Fatalf("uniqueAlias fallback = %q", got)
	}
	if got := uniqueAlias("", "", used); got != "col" {
		t.Fatalf("uniqueAlias empty = %q", got)
	}

	if got := generatedAlias(&ast.FuncCall{Name: "COUNT", Star: true}); got != "count" {
		t.Fatalf("generatedAlias star = %q", got)
	}
	if got := generatedAlias(&ast.FuncCall{Name: "AVG", Args: []ast.Expr{col}}); got != "avg_latency" {
		t.Fatalf("generatedAlias column = %q", got)
	}
	if got := generatedAlias(&ast.FuncCall{Name: "sum", Args: []ast.Expr{&ast.Literal{Value: value.Int64(1)}}}); got != "sum" {
		t.Fatalf("generatedAlias literal = %q", got)
	}
	if got := generatedGroupAlias(col); got != "latency" {
		t.Fatalf("generatedGroupAlias column = %q", got)
	}
	if got := generatedGroupAlias(&ast.FuncCall{Name: "DATE_TRUNC"}); got != "date_trunc" {
		t.Fatalf("generatedGroupAlias func = %q", got)
	}
	if got := generatedGroupAlias(&ast.Literal{Value: value.Int64(1)}); got != "col" {
		t.Fatalf("generatedGroupAlias literal = %q", got)
	}
}
