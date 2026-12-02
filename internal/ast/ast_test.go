package ast

import (
	"strings"
	"testing"

	"github.com/radryc/sqlagregator/internal/value"
)

func TestTableRefFullName(t *testing.T) {
	t.Parallel()

	if got := (TableRef{Name: "logs"}).FullName(); got != "logs" {
		t.Fatalf("FullName = %q", got)
	}
	if got := (TableRef{Schema: "db", Name: "logs"}).FullName(); got != "db.logs" {
		t.Fatalf("FullName = %q", got)
	}
}

func TestCanonicalIsStableAndDistinguishes(t *testing.T) {
	t.Parallel()

	col := &ColumnRef{Name: "service"}
	literal := &Literal{Value: value.Int64(1)}

	tests := []struct {
		name   string
		expr   Expr
		prefix string
	}{
		{"nil", nil, "<nil>"},
		{"column", col, "col(.service)"},
		{"literal", literal, "lit("},
		{"unary", &Unary{Op: "-", X: col}, "un(- col(.service))"},
		{"binary", &Binary{Op: "=", X: col, Y: literal}, "bin(= col(.service) lit("},
		{"is null", &IsNull{X: col}, "isnull(false col(.service))"},
		{"between", &Between{X: col, Low: literal, High: literal}, "between(false col(.service)"},
		{"in", &In{X: col, List: []Expr{literal}}, "in(false col(.service)"},
		{"like", &Like{X: col, Pattern: literal}, "like(false false col(.service)"},
		{"func", &FuncCall{Name: "COUNT", Star: true}, "fn(count,false,true,)"},
		{"cast", &Cast{X: col, Type: "BIGINT"}, "cast(bigint col(.service))"},
	}
	for _, tt := range tests {
		first := Canonical(tt.expr)
		second := Canonical(tt.expr)
		if first != second {
			t.Fatalf("%s: canonical not stable: %q vs %q", tt.name, first, second)
		}
		if !strings.HasPrefix(first, tt.prefix) {
			t.Fatalf("%s: canonical = %q, want prefix %q", tt.name, first, tt.prefix)
		}
	}

	if Canonical(col) == Canonical(&ColumnRef{Table: "t", Name: "service"}) {
		t.Fatal("canonical ignored the table qualifier")
	}
	if Canonical(&Literal{Value: value.Int64(1)}) == Canonical(&Literal{Value: value.Int64(2)}) {
		t.Fatal("canonical ignored the literal value")
	}
	if Canonical(&FuncCall{Name: "count", Star: true}) == Canonical(&FuncCall{Name: "count", Distinct: true}) {
		t.Fatal("canonical ignored aggregate modifiers")
	}
}

func TestWalkVisitsEveryNode(t *testing.T) {
	t.Parallel()

	col := func(name string) Expr { return &ColumnRef{Name: name} }
	expr := &Binary{
		Op: "AND",
		X:  &FuncCall{Name: "lower", Args: []Expr{col("service")}},
		Y: &Between{
			X:    col("latency"),
			Low:  &Literal{Value: value.Int64(1)},
			High: &Literal{Value: value.Int64(10)},
		},
	}

	var visited []Expr
	Walk(expr, func(e Expr) { visited = append(visited, e) })
	// binary, func, column, between, column, literal, literal
	if len(visited) != 7 {
		t.Fatalf("visited %d nodes, want 7: %#v", len(visited), visited)
	}
	if visited[0] != expr {
		t.Fatalf("first visit = %#v", visited[0])
	}

	// Other node types recurse into their children too.
	count := 0
	Walk(&Unary{Op: "NOT", X: col("ok")}, func(Expr) { count++ })
	Walk(&IsNull{X: col("ok")}, func(Expr) { count++ })
	Walk(&In{X: col("level"), List: []Expr{col("level"), col("level")}}, func(Expr) { count++ })
	Walk(&Like{X: col("service"), Pattern: col("service")}, func(Expr) { count++ })
	Walk(&Cast{X: col("latency"), Type: "text"}, func(Expr) { count++ })
	if count != 2+2+4+3+2 {
		t.Fatalf("walked %d nodes, want 13", count)
	}

	Walk(nil, func(Expr) { t.Fatal("Walk(nil) invoked the callback") })
}
