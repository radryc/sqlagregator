package dialect

import (
	"strings"
	"testing"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/plan"
	"github.com/radryc/sqlagregator/internal/rewrite"
	"github.com/radryc/sqlagregator/internal/value"
)

func testEmitter(d Dialect) *Emitter {
	return &Emitter{D: d, EP: &catalog.Endpoint{Columns: map[string]string{
		"timestamp": "@timestamp",
		"service":   "svc",
	}}}
}

func lit(v value.Value) ast.Expr { return &ast.Literal{Value: v} }

func TestEmitterExprNodes(t *testing.T) {
	t.Parallel()

	e := testEmitter(DuckDB{})
	col := func(name string) ast.Expr { return &ast.ColumnRef{Name: name} }

	tests := []struct {
		name string
		expr ast.Expr
		want string
	}{
		{"mapped column", col("timestamp"), `"@timestamp"`},
		{"unmapped column", col("level"), `"level"`},
		{"literal", lit(value.Int64(42)), "42"},
		{"not", &ast.Unary{Op: "NOT", X: col("ok")}, `(NOT "ok")`},
		{"negate", &ast.Unary{Op: "-", X: col("latency")}, `(-"latency")`},
		{"binary neq", &ast.Binary{Op: "!=", X: col("a"), Y: col("b")}, `("a" <> "b")`},
		{"binary eq", &ast.Binary{Op: "=", X: col("a"), Y: lit(value.Int64(1))}, `("a" = 1)`},
		{"is null", &ast.IsNull{X: col("a")}, `("a" IS NULL)`},
		{"is not null", &ast.IsNull{X: col("a"), Not: true}, `("a" IS NOT NULL)`},
		{"between", &ast.Between{X: col("a"), Low: lit(value.Int64(1)), High: lit(value.Int64(2))}, `("a" BETWEEN 1 AND 2)`},
		{"not between", &ast.Between{X: col("a"), Low: lit(value.Int64(1)), High: lit(value.Int64(2)), Not: true}, `("a" NOT BETWEEN 1 AND 2)`},
		{"in", &ast.In{X: col("a"), List: []ast.Expr{lit(value.Str("x")), lit(value.Str("y"))}}, `("a" IN ('x', 'y'))`},
		{"not in", &ast.In{X: col("a"), List: []ast.Expr{lit(value.Str("x"))}, Not: true}, `("a" NOT IN ('x'))`},
		{"like", &ast.Like{X: col("a"), Pattern: lit(value.Str("x%"))}, `("a" LIKE 'x%')`},
		{"not like", &ast.Like{X: col("a"), Pattern: lit(value.Str("x%")), Not: true}, `(NOT ("a" LIKE 'x%'))`},
		{"ilike", &ast.Like{X: col("a"), Pattern: lit(value.Str("x%")), IgnoreCase: true}, `("a" ILIKE 'x%')`},
		{"cast", &ast.Cast{X: col("a"), Type: "bigint"}, `CAST("a" AS BIGINT)`},
	}
	for _, tt := range tests {
		got, err := e.Expr(tt.expr)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got != tt.want {
			t.Fatalf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}

	if _, err := e.Expr(&ast.Unary{Op: "~", X: col("a")}); err == nil {
		t.Fatal("unsupported unary did not error")
	}
}

func TestEmitterFunctions(t *testing.T) {
	t.Parallel()

	e := testEmitter(DuckDB{})
	col := func(name string) ast.Expr { return &ast.ColumnRef{Name: name} }
	call := func(name string, args ...ast.Expr) ast.Expr {
		return &ast.FuncCall{Name: name, Args: args}
	}

	tests := []struct {
		name string
		expr ast.Expr
		want string
	}{
		{"now", call("now"), "now()"},
		{"current_timestamp", call("current_timestamp"), "now()"},
		{"date_trunc", call("date_trunc", lit(value.Str("hour")), col("timestamp")), `date_trunc('hour', "@timestamp")`},
		{"time_bucket", call("time_bucket", lit(value.Int64(5)), lit(value.Str("minute")), col("timestamp")), `time_bucket(INTERVAL '5 minute', "@timestamp")`},
		{"lower", call("lower", col("service")), `LOWER("svc")`},
		{"upper", call("upper", col("service")), `UPPER("svc")`},
		{"length", call("length", col("service")), `LENGTH("svc")`},
		{"abs", call("abs", col("service")), `ABS("svc")`},
		{"round", call("round", col("service")), `ROUND("svc")`},
		{"coalesce", call("coalesce", col("service"), lit(value.Str("x"))), `COALESCE("svc", 'x')`},
		{"concat", call("concat", col("service"), lit(value.Str("x"))), `CONCAT("svc", 'x')`},
	}
	for _, tt := range tests {
		got, err := e.Expr(tt.expr)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got != tt.want {
			t.Fatalf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}

	bad := []ast.Expr{
		call("count", col("a")),
		call("sum"),
		call("date_trunc", lit(value.Str("hour"))),
		call("date_trunc", col("a"), col("timestamp")),
		call("time_bucket", lit(value.Int64(1)), lit(value.Str("minute"))),
		call("time_bucket", col("a"), lit(value.Str("minute")), col("timestamp")),
		call("time_bucket", lit(value.Int64(1)), col("a"), col("timestamp")),
		call("unknown", col("a")),
	}
	for _, expr := range bad {
		if _, err := e.Expr(expr); err == nil {
			t.Fatalf("Expr(%v) did not error", expr)
		}
	}
}

func TestEmitterPartials(t *testing.T) {
	t.Parallel()

	e := testEmitter(DuckDB{})
	arg := &ast.ColumnRef{Name: "latency"}
	filter := &ast.Binary{Op: ">", X: &ast.ColumnRef{Name: "latency"}, Y: lit(value.Int64(1))}

	tests := []struct {
		name    string
		partial plan.Partial
		check   func(string) bool
	}{
		{"count star", plan.Partial{Func: "count", Star: true, Alias: "p0"}, func(s string) bool { return strings.HasPrefix(s, "COUNT(*) AS") }},
		{"count arg", plan.Partial{Func: "count", Arg: arg, Alias: "p0"}, func(s string) bool { return strings.HasPrefix(s, `COUNT("latency") AS`) }},
		{"sum int", plan.Partial{Func: "sum", Arg: arg, Type: catalog.TypeInt64, Alias: "p0"}, func(s string) bool { return strings.Contains(s, "SUM(CAST(") }},
		{"sum float", plan.Partial{Func: "sum", Arg: arg, Type: catalog.TypeFloat64, Alias: "p0"}, func(s string) bool { return strings.Contains(s, `SUM(CAST("latency" AS DOUBLE))`) }},
		{"min", plan.Partial{Func: "min", Arg: arg, Type: catalog.TypeInt64, Alias: "p0"}, func(s string) bool { return strings.HasPrefix(s, "MIN(") }},
		{"max", plan.Partial{Func: "max", Arg: arg, Type: catalog.TypeInt64, Alias: "p0"}, func(s string) bool { return strings.HasPrefix(s, "MAX(") }},
		{"count filter", plan.Partial{Func: "count", Star: true, Filter: filter, Alias: "p0"}, func(s string) bool { return strings.Contains(s, "FILTER (WHERE") }},
		{"sum filter", plan.Partial{Func: "sum", Arg: arg, Type: catalog.TypeInt64, Filter: filter, Alias: "p0"}, func(s string) bool { return strings.Contains(s, "FILTER (WHERE") }},
		{"min filter", plan.Partial{Func: "min", Arg: arg, Type: catalog.TypeInt64, Filter: filter, Alias: "p0"}, func(s string) bool { return strings.Contains(s, "FILTER (WHERE") }},
	}
	for _, tt := range tests {
		got, err := e.partial(tt.partial)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if !tt.check(got) {
			t.Fatalf("%s: %q", tt.name, got)
		}
	}

	// Insights does not support FILTER, so partials become CASE expressions.
	insights := testEmitter(CloudWatchLogsInsights{})
	got, err := insights.partial(plan.Partial{Func: "count", Star: true, Filter: filter, Alias: "p0"})
	if err != nil || !strings.Contains(got, "SUM(CASE WHEN") {
		t.Fatalf("insights count filter = %q, %v", got, err)
	}
	got, err = insights.partial(plan.Partial{Func: "sum", Arg: arg, Type: catalog.TypeInt64, Filter: filter, Alias: "p0"})
	if err != nil || !strings.Contains(got, "SUM(CASE WHEN") {
		t.Fatalf("insights sum filter = %q, %v", got, err)
	}
	got, err = insights.partial(plan.Partial{Func: "min", Arg: arg, Type: catalog.TypeInt64, Filter: filter, Alias: "p0"})
	if err != nil || !strings.Contains(got, "MIN(CASE WHEN") {
		t.Fatalf("insights min filter = %q, %v", got, err)
	}

	if _, err := e.partial(plan.Partial{Func: "avg", Alias: "p0"}); err == nil {
		t.Fatal("unsupported partial did not error")
	}
}

func TestPartitionExpr(t *testing.T) {
	t.Parallel()

	e := testEmitter(Omni{})

	tests := []struct {
		name string
		in   rewrite.PartitionFilter
		want string
	}{
		{"column default", rewrite.PartitionFilter{Kind: "column", Partitions: []string{"a", "b"}}, `"partition" IN ('a', 'b')`},
		{"column named", rewrite.PartitionFilter{Kind: "column", Column: "svc", Partitions: []string{"a"}}, `"svc" IN ('a')`},
		{"attribute", rewrite.PartitionFilter{Kind: "attribute", Path: []string{"labels", "team"}, Values: []string{"blue"}}, `labels['team'] IN ('blue')`},
		{"account region", rewrite.PartitionFilter{Kind: "account_region", Pairs: []rewrite.AccountRegionPair{{Account: "123", Region: "us-east-1"}}}, `(("@aws.account" = '123' AND "@aws.region" = 'us-east-1'))`},
		{"data source", rewrite.PartitionFilter{Kind: "data_source", Values: []string{"ds"}}, `"@data_source_name" IN ('ds')`},
		{"log group", rewrite.PartitionFilter{Kind: "log_group", Values: []string{"g"}}, `"@logGroupName" IN ('g')`},
		{"fixed", rewrite.PartitionFilter{Kind: "fixed"}, ""},
	}
	for _, tt := range tests {
		got, err := e.partitionExpr(&tt.in)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got != tt.want {
			t.Fatalf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}

	bad := []rewrite.PartitionFilter{
		{Kind: "attribute"},
		{Kind: "attribute", Path: []string{"x"}, Values: nil},
		{Kind: "account_region"},
		{Kind: "unknown"},
	}
	for _, f := range bad {
		if _, err := e.partitionExpr(&f); err == nil {
			t.Fatalf("partitionExpr accepted %+v", f)
		}
	}
}

func TestLiteralHelpers(t *testing.T) {
	t.Parallel()

	if got, err := literalString(lit(value.Str("x"))); err != nil || got != "x" {
		t.Fatalf("literalString = %q, %v", got, err)
	}
	if _, err := literalString(lit(value.Int64(1))); err == nil {
		t.Fatal("literalString accepted an int")
	}
	if got, err := literalInt(lit(value.Int64(5))); err != nil || got != 5 {
		t.Fatalf("literalInt = %d, %v", got, err)
	}
	if _, err := literalInt(lit(value.Str("x"))); err == nil {
		t.Fatal("literalInt accepted a string")
	}
}
