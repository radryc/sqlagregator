package merge

import (
	"testing"
	"time"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/value"
)

func evalCtx() *rowCtx {
	ctx := newRowCtx()
	ctx.set("i", value.Int64(7))
	ctx.set("neg", value.Int64(-3))
	ctx.set("f", value.Float64(2.5))
	ctx.set("d", value.Dec(mustDecimal("1.25")))
	ctx.set("s", value.Str("Hello"))
	ctx.set("b", value.Boolean(true))
	ctx.set("null", value.NullValue())
	ctx.set("ts", value.Time(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
	return ctx
}

func mustDecimal(s string) *value.Decimal {
	d, ok := value.NewDecimalFromString(s)
	if !ok {
		panic("bad decimal: " + s)
	}
	return d
}

func mustEval(t *testing.T, e ast.Expr, ctx *rowCtx) value.Value {
	t.Helper()
	v, err := eval(e, ctx)
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	return v
}

func TestEvalBasicNodes(t *testing.T) {
	t.Parallel()
	ctx := evalCtx()

	if v := mustEval(t, nil, ctx); v.Kind != value.KNull {
		t.Fatalf("nil = %v", v)
	}
	if v := mustEval(t, &ast.ColumnRef{Name: "i"}, ctx); value.Compare(v, value.Int64(7)) != 0 {
		t.Fatalf("column = %v", v)
	}
	if v := mustEval(t, &ast.Literal{Value: value.Str("lit")}, ctx); v.AsString() != "lit" {
		t.Fatalf("literal = %v", v)
	}
	if _, err := eval(&ast.ColumnRef{Name: "missing"}, ctx); err == nil {
		t.Fatal("missing column did not error")
	}
	if _, err := eval(&ast.Unary{Op: "~", X: &ast.ColumnRef{Name: "i"}}, ctx); err == nil {
		t.Fatal("unsupported unary did not error")
	}
	if v := mustEval(t, &ast.Unary{Op: "NOT", X: &ast.ColumnRef{Name: "b"}}, ctx); value.Compare(v, value.Boolean(false)) != 0 {
		t.Fatalf("NOT = %v", v)
	}
	if v := mustEval(t, &ast.Unary{Op: "NOT", X: &ast.ColumnRef{Name: "null"}}, ctx); v.Kind != value.KNull {
		t.Fatalf("NOT null = %v", v)
	}
	if v := mustEval(t, &ast.Unary{Op: "-", X: &ast.ColumnRef{Name: "i"}}, ctx); value.Compare(v, value.Int64(-7)) != 0 {
		t.Fatalf("unary - = %v", v)
	}
	if v := mustEval(t, &ast.Unary{Op: "-", X: &ast.ColumnRef{Name: "f"}}, ctx); value.Compare(v, value.Float64(-2.5)) != 0 {
		t.Fatalf("unary - float = %v", v)
	}
	if v := mustEval(t, &ast.Unary{Op: "-", X: &ast.ColumnRef{Name: "d"}}, ctx); v.AsString() != "-1.25" {
		t.Fatalf("unary - decimal = %v", v)
	}
}

func TestEvalComparisonsAndLogic(t *testing.T) {
	t.Parallel()
	ctx := evalCtx()

	cases := []struct {
		op   string
		x, y ast.Expr
		want bool
	}{
		{"=", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(7)}, true},
		{"!=", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(7)}, false},
		{"<", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(8)}, true},
		{"<=", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(7)}, true},
		{">", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(6)}, true},
		{">=", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(7)}, true},
	}
	for _, tt := range cases {
		got := mustEval(t, &ast.Binary{Op: tt.op, X: tt.x, Y: tt.y}, ctx)
		if value.Compare(got, value.Boolean(tt.want)) != 0 {
			t.Fatalf("%s = %v, want %v", tt.op, got, tt.want)
		}
	}

	if v := mustEval(t, &ast.Binary{Op: "=", X: &ast.ColumnRef{Name: "null"}, Y: &ast.ColumnRef{Name: "i"}}, ctx); v.Kind != value.KNull {
		t.Fatalf("null comparison = %v", v)
	}

	logic := []struct {
		op   string
		x, y value.Value
		want value.Value
	}{
		{"AND", value.Boolean(true), value.Boolean(true), value.Boolean(true)},
		{"AND", value.Boolean(true), value.Boolean(false), value.Boolean(false)},
		{"AND", value.Boolean(true), value.NullValue(), value.NullValue()},
		{"AND", value.NullValue(), value.Boolean(false), value.Boolean(false)},
		{"OR", value.Boolean(false), value.Boolean(false), value.Boolean(false)},
		{"OR", value.Boolean(false), value.NullValue(), value.NullValue()},
		{"OR", value.NullValue(), value.Boolean(true), value.Boolean(true)},
	}
	for _, tt := range logic {
		got := mustEval(t, &ast.Binary{Op: tt.op, X: &ast.Literal{Value: tt.x}, Y: &ast.Literal{Value: tt.y}}, ctx)
		if value.Compare(got, tt.want) != 0 {
			t.Fatalf("%s(%v, %v) = %v, want %v", tt.op, tt.x, tt.y, got, tt.want)
		}
	}

	if tri(value.Int64(1)) != 1 || tri(value.Int64(0)) != 0 || tri(value.NullValue()) != 2 || tri(value.Str("x")) != 0 {
		t.Fatal("tri mapping is wrong")
	}
	if !compareOps(">=", value.Int64(2), value.Int64(1)) || !compareOps("<=", value.Int64(1), value.Int64(2)) {
		t.Fatal("compareOps is wrong")
	}
}

func TestEvalArithmetic(t *testing.T) {
	t.Parallel()
	ctx := evalCtx()

	expr := func(op string, x, y ast.Expr) value.Value {
		return mustEval(t, &ast.Binary{Op: op, X: x, Y: y}, ctx)
	}

	if got := expr("+", &ast.ColumnRef{Name: "i"}, &ast.ColumnRef{Name: "neg"}); value.Compare(got, value.Int64(4)) != 0 {
		t.Fatalf("+ = %v", got)
	}
	if got := expr("-", &ast.ColumnRef{Name: "i"}, &ast.ColumnRef{Name: "neg"}); value.Compare(got, value.Int64(10)) != 0 {
		t.Fatalf("- = %v", got)
	}
	if got := expr("*", &ast.ColumnRef{Name: "i"}, &ast.ColumnRef{Name: "neg"}); got.AsString() != "-21" {
		t.Fatalf("* = %v", got)
	}
	if got := expr("*", &ast.ColumnRef{Name: "f"}, &ast.ColumnRef{Name: "i"}); value.Compare(got, value.Float64(17.5)) != 0 {
		t.Fatalf("float * = %v", got)
	}
	if got := expr("/", &ast.ColumnRef{Name: "i"}, &ast.ColumnRef{Name: "neg"}); got.Kind != value.KDecimal {
		t.Fatalf("/ = %v", got)
	}
	if got := expr("/", &ast.ColumnRef{Name: "f"}, &ast.ColumnRef{Name: "i"}); value.Compare(got, value.Float64(2.5/7)) != 0 {
		t.Fatalf("float / = %v", got)
	}
	if got := expr("/", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(0)}); got.Kind != value.KNull {
		t.Fatalf("division by zero = %v", got)
	}
	if got := expr("%", &ast.ColumnRef{Name: "i"}, &ast.ColumnRef{Name: "neg"}); value.Compare(got, value.Int64(1)) != 0 {
		t.Fatalf("%% = %v", got)
	}
	if got := expr("%", &ast.ColumnRef{Name: "i"}, &ast.Literal{Value: value.Int64(0)}); got.Kind != value.KNull {
		t.Fatalf("modulo by zero = %v", got)
	}
	if got := expr("+", &ast.ColumnRef{Name: "null"}, &ast.ColumnRef{Name: "i"}); got.Kind != value.KNull {
		t.Fatalf("null arithmetic = %v", got)
	}
	if _, err := eval(&ast.Binary{Op: "^", X: &ast.ColumnRef{Name: "i"}, Y: &ast.ColumnRef{Name: "i"}}, ctx); err == nil {
		t.Fatal("unsupported arithmetic did not error")
	}
}

func TestEvalPredicates(t *testing.T) {
	t.Parallel()
	ctx := evalCtx()
	col := func(name string) ast.Expr { return &ast.ColumnRef{Name: name} }
	lit := func(v value.Value) ast.Expr { return &ast.Literal{Value: v} }

	if v := mustEval(t, &ast.IsNull{X: col("null")}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("IS NULL = %v", v)
	}
	if v := mustEval(t, &ast.IsNull{X: col("null"), Not: true}, ctx); value.Compare(v, value.Boolean(false)) != 0 {
		t.Fatalf("IS NOT NULL = %v", v)
	}
	if v := mustEval(t, &ast.Between{X: col("i"), Low: lit(value.Int64(1)), High: lit(value.Int64(10))}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("BETWEEN = %v", v)
	}
	if v := mustEval(t, &ast.Between{X: col("i"), Low: lit(value.Int64(1)), High: lit(value.Int64(5)), Not: true}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("NOT BETWEEN = %v", v)
	}
	if v := mustEval(t, &ast.Between{X: col("null"), Low: lit(value.Int64(1)), High: lit(value.Int64(5))}, ctx); v.Kind != value.KNull {
		t.Fatalf("BETWEEN null = %v", v)
	}

	if v := mustEval(t, &ast.In{X: col("i"), List: []ast.Expr{lit(value.Int64(1)), lit(value.Int64(7))}}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("IN = %v", v)
	}
	if v := mustEval(t, &ast.In{X: col("i"), List: []ast.Expr{lit(value.Int64(1))}, Not: true}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("NOT IN = %v", v)
	}
	if v := mustEval(t, &ast.In{X: col("null"), List: []ast.Expr{lit(value.Int64(1))}}, ctx); v.Kind != value.KNull {
		t.Fatalf("IN null lhs = %v", v)
	}
	if v := mustEval(t, &ast.In{X: col("i"), List: []ast.Expr{lit(value.Int64(1)), lit(value.NullValue())}}, ctx); v.Kind != value.KNull {
		t.Fatalf("IN null list = %v", v)
	}

	if v := mustEval(t, &ast.Like{X: col("s"), Pattern: lit(value.Str("H%"))}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("LIKE = %v", v)
	}
	if v := mustEval(t, &ast.Like{X: col("s"), Pattern: lit(value.Str("h_llo")), IgnoreCase: true}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("ILIKE = %v", v)
	}
	if v := mustEval(t, &ast.Like{X: col("s"), Pattern: lit(value.Str("x%")), Not: true}, ctx); value.Compare(v, value.Boolean(true)) != 0 {
		t.Fatalf("NOT LIKE = %v", v)
	}
	if v := mustEval(t, &ast.Like{X: col("null"), Pattern: lit(value.Str("%"))}, ctx); v.Kind != value.KNull {
		t.Fatalf("LIKE null = %v", v)
	}
}

func TestEvalCastAndFunctions(t *testing.T) {
	t.Parallel()
	ctx := evalCtx()
	lit := func(v value.Value) ast.Expr { return &ast.Literal{Value: v} }

	casts := []struct {
		in   value.Value
		typ  string
		want value.Kind
	}{
		{value.Str("42"), "int64", value.KInt},
		{value.Str("1.5"), "float64", value.KFloat},
		{value.Int64(42), "string", value.KString},
		{value.Int64(1), "bool", value.KBool},
		{value.Str("2.5"), "decimal", value.KDecimal},
		{value.Int64(1), "timestamp", value.KInt},
		{value.Int64(1), "json", value.KInt},
		{value.NullValue(), "int64", value.KInt},
	}
	for _, tt := range casts {
		got := mustEval(t, &ast.Cast{X: lit(tt.in), Type: tt.typ}, ctx)
		if got.Kind != tt.want {
			t.Fatalf("cast %q of %v = %v, want %v", tt.typ, tt.in, got, tt.want)
		}
	}

	call := func(name string, args ...ast.Expr) ast.Expr {
		return &ast.FuncCall{Name: name, Args: args}
	}
	if v := mustEval(t, call("lower", lit(value.Str("ABC"))), ctx); v.AsString() != "abc" {
		t.Fatalf("lower = %v", v)
	}
	if v := mustEval(t, call("upper", lit(value.Str("abc"))), ctx); v.AsString() != "ABC" {
		t.Fatalf("upper = %v", v)
	}
	if v := mustEval(t, call("lower", lit(value.NullValue())), ctx); v.Kind != value.KNull {
		t.Fatalf("lower null = %v", v)
	}
	if v := mustEval(t, call("length", lit(value.Str("abcd"))), ctx); v.Int() != 4 {
		t.Fatalf("length = %v", v)
	}
	if v := mustEval(t, call("length", lit(value.NullValue())), ctx); v.Kind != value.KNull {
		t.Fatalf("length null = %v", v)
	}
	if v := mustEval(t, call("coalesce", lit(value.NullValue()), lit(value.Str("x"))), ctx); v.AsString() != "x" {
		t.Fatalf("coalesce = %v", v)
	}
	if v := mustEval(t, call("coalesce", lit(value.NullValue())), ctx); v.Kind != value.KNull {
		t.Fatalf("coalesce all null = %v", v)
	}
	if v := mustEval(t, call("abs", lit(value.Int64(-5))), ctx); v.Int() != 5 {
		t.Fatalf("abs int = %v", v)
	}
	if v := mustEval(t, call("abs", lit(value.Float64(-5.5))), ctx); v.Float64() != 5.5 {
		t.Fatalf("abs float = %v", v)
	}
	if v := mustEval(t, call("round", lit(value.Float64(2.6))), ctx); v.Float64() != 3 {
		t.Fatalf("round = %v", v)
	}
	if v := mustEval(t, call("concat", lit(value.Str("a")), lit(value.Int64(1)), lit(value.NullValue())), ctx); v.AsString() != "a1" {
		t.Fatalf("concat = %v", v)
	}

	for _, bad := range []ast.Expr{
		call("lower"),
		call("length"),
		call("abs"),
		call("round"),
		call("sum", lit(value.Int64(1))),
	} {
		if _, err := eval(bad, ctx); err == nil {
			t.Fatalf("eval(%v) did not error", bad)
		}
	}
}

func TestCastValueAndLike(t *testing.T) {
	t.Parallel()

	if got := castValue(value.NullValue(), catalog.TypeDecimal); got.Kind != value.KDecimal {
		// Null converts to decimal zero via asDecimal.
		t.Fatalf("null decimal cast = %v", got)
	}
	if got := castValue(value.Dec(nil), catalog.TypeDecimal); got.Kind != value.KDecimal {
		t.Fatalf("nil decimal cast = %v", got)
	}

	likeCases := []struct {
		s, p string
		ic   bool
		want bool
	}{
		{"hello", "h%", false, true},
		{"hello", "h_llo", false, true},
		{"hello", "H%", false, false},
		{"hello", "H%", true, true},
		{"hello", "%ell%", false, true},
		{"hello", "%xyz%", false, false},
		{"", "%", false, true},
		{"abc", "a%c", false, true},
	}
	for _, tt := range likeCases {
		if got := likeMatch(tt.s, tt.p, tt.ic); got != tt.want {
			t.Fatalf("likeMatch(%q, %q, %v) = %v", tt.s, tt.p, tt.ic, got)
		}
	}

	for _, s := range []string{"2026-01-02T03:04:05Z", "2026-01-02 03:04:05", "2026-01-02"} {
		if _, ok := parseTimestamp(s); !ok {
			t.Fatalf("parseTimestamp(%q) failed", s)
		}
	}
	if _, ok := parseTimestamp("nope"); ok {
		t.Fatal("parseTimestamp accepted garbage")
	}
	if formatFloat(1.5) != "1.5" {
		t.Fatalf("formatFloat = %q", formatFloat(1.5))
	}
}
