package plan

import (
	"testing"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/value"
)

func testTable(t *testing.T) *catalog.Table {
	t.Helper()
	cat, err := catalog.LoadBytes([]byte(testCatalogYAML))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	table, ok := cat.Table("logs")
	if !ok {
		t.Fatal("logs table missing from catalog")
	}
	return table
}

func TestTypeOfColumnRef(t *testing.T) {
	t.Parallel()
	table := testTable(t)

	tests := map[string]catalog.Type{
		"timestamp": catalog.TypeTimestamp,
		"service":   catalog.TypeString,
		"latency":   catalog.TypeInt64,
		"ok":        catalog.TypeBool,
	}
	for name, want := range tests {
		got, err := TypeOf(&ast.ColumnRef{Name: name}, table)
		if err != nil || got != want {
			t.Fatalf("TypeOf(%s) = (%q, %v), want %q", name, got, err, want)
		}
	}
	if _, err := TypeOf(&ast.ColumnRef{Name: "missing"}, table); err == nil {
		t.Fatal("TypeOf accepted an unknown column")
	}
}

func TestTypeOfLiterals(t *testing.T) {
	t.Parallel()
	table := testTable(t)

	tests := []struct {
		val  value.Value
		want catalog.Type
	}{
		{value.Int64(1), catalog.TypeInt64},
		{value.Uint64(1), catalog.TypeUint64},
		{value.Float64(1), catalog.TypeFloat64},
		{value.Str("x"), catalog.TypeString},
		{value.Boolean(true), catalog.TypeBool},
		{value.NullValue(), catalog.TypeString},
	}
	for _, tt := range tests {
		got, err := TypeOf(&ast.Literal{Value: tt.val}, table)
		if err != nil || got != tt.want {
			t.Fatalf("TypeOf(%v) = (%q, %v), want %q", tt.val, got, err, tt.want)
		}
	}
}

func TestTypeOfCompoundExpressions(t *testing.T) {
	t.Parallel()
	table := testTable(t)
	col := func(name string) ast.Expr { return &ast.ColumnRef{Name: name} }

	tests := []struct {
		name string
		expr ast.Expr
		want catalog.Type
	}{
		{"unary", &ast.Unary{Op: "-", X: col("latency")}, catalog.TypeInt64},
		{"and", &ast.Binary{Op: "AND", X: col("ok"), Y: col("ok")}, catalog.TypeBool},
		{"equality", &ast.Binary{Op: "=", X: col("service"), Y: col("service")}, catalog.TypeBool},
		{"addition", &ast.Binary{Op: "+", X: col("latency"), Y: col("latency")}, catalog.TypeInt64},
		{"float promotion", &ast.Binary{Op: "+", X: col("latency"), Y: col("ratio")}, catalog.TypeFloat64},
		{"decimal promotion", &ast.Binary{Op: "+", X: col("latency"), Y: col("amount")}, catalog.TypeDecimal},
		{"uint promotion", &ast.Binary{Op: "+", X: col("latency"), Y: &ast.Literal{Value: value.Uint64(1)}}, catalog.TypeUint64},
		{"is null", &ast.IsNull{X: col("service")}, catalog.TypeBool},
		{"between", &ast.Between{X: col("latency"), Low: col("latency"), High: col("latency")}, catalog.TypeBool},
		{"in", &ast.In{X: col("service"), List: []ast.Expr{col("service")}}, catalog.TypeBool},
		{"like", &ast.Like{X: col("service"), Pattern: col("service")}, catalog.TypeBool},
		{"cast", &ast.Cast{X: col("service"), Type: "bigint"}, catalog.TypeInt64},
	}
	for _, tt := range tests {
		got, err := TypeOf(tt.expr, table)
		if err != nil || got != tt.want {
			t.Fatalf("%s: TypeOf = (%q, %v), want %q", tt.name, got, err, tt.want)
		}
	}

	if _, err := TypeOf(&ast.Binary{Op: "+", X: col("missing"), Y: col("latency")}, table); err == nil {
		t.Fatal("TypeOf accepted an unknown column in a binary expression")
	}
}

func TestTypeOfFunctionCalls(t *testing.T) {
	t.Parallel()
	table := testTable(t)
	arg := &ast.ColumnRef{Name: "latency"}

	tests := []struct {
		name string
		call *ast.FuncCall
		want catalog.Type
	}{
		{"date_trunc", &ast.FuncCall{Name: "date_trunc", Args: []ast.Expr{arg}}, catalog.TypeTimestamp},
		{"time_bucket", &ast.FuncCall{Name: "time_bucket", Args: []ast.Expr{arg}}, catalog.TypeTimestamp},
		{"now", &ast.FuncCall{Name: "now"}, catalog.TypeTimestamp},
		{"lower", &ast.FuncCall{Name: "lower", Args: []ast.Expr{arg}}, catalog.TypeString},
		{"upper", &ast.FuncCall{Name: "upper", Args: []ast.Expr{arg}}, catalog.TypeString},
		{"concat", &ast.FuncCall{Name: "concat", Args: []ast.Expr{arg}}, catalog.TypeString},
		{"length", &ast.FuncCall{Name: "length", Args: []ast.Expr{arg}}, catalog.TypeInt64},
		{"coalesce", &ast.FuncCall{Name: "coalesce", Args: []ast.Expr{arg}}, catalog.TypeInt64},
		{"abs", &ast.FuncCall{Name: "abs", Args: []ast.Expr{arg}}, catalog.TypeInt64},
		{"round", &ast.FuncCall{Name: "round", Args: []ast.Expr{arg}}, catalog.TypeInt64},
		{"count", &ast.FuncCall{Name: "count"}, catalog.TypeInt64},
		{"avg", &ast.FuncCall{Name: "avg", Args: []ast.Expr{arg}}, catalog.TypeFloat64},
		{"stddev", &ast.FuncCall{Name: "stddev", Args: []ast.Expr{arg}}, catalog.TypeFloat64},
		{"sum", &ast.FuncCall{Name: "sum", Args: []ast.Expr{arg}}, catalog.TypeInt64},
		{"min", &ast.FuncCall{Name: "min", Args: []ast.Expr{arg}}, catalog.TypeInt64},
		{"max", &ast.FuncCall{Name: "max", Args: []ast.Expr{arg}}, catalog.TypeInt64},
	}
	for _, tt := range tests {
		got, err := TypeOf(tt.call, table)
		if err != nil || got != tt.want {
			t.Fatalf("%s: TypeOf = (%q, %v), want %q", tt.name, got, err, tt.want)
		}
	}

	errors := []*ast.FuncCall{
		{Name: "coalesce"},
		{Name: "abs"},
		{Name: "sum"},
		{Name: "unknown_func", Args: []ast.Expr{arg}},
	}
	for _, call := range errors {
		if _, err := TypeOf(call, table); err == nil {
			t.Fatalf("TypeOf(%s) accepted an invalid call", call.Name)
		}
	}
}

func TestParseType(t *testing.T) {
	t.Parallel()

	tests := map[string]catalog.Type{
		"int":              catalog.TypeInt64,
		"BIGINT":           catalog.TypeInt64,
		"decimal(38,0)":    catalog.TypeDecimal,
		"numeric":          catalog.TypeDecimal,
		"double precision": catalog.TypeFloat64,
		"bool":             catalog.TypeBool,
		"timestamptz":      catalog.TypeTimestamp,
		"jsonb":            catalog.TypeJSON,
		"varchar":          catalog.TypeString,
		"":                 catalog.TypeString,
		"  uint64  ":       catalog.TypeUint64,
	}
	for in, want := range tests {
		if got := ParseType(in); got != want {
			t.Fatalf("ParseType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNumericAndPromotion(t *testing.T) {
	t.Parallel()

	for _, typ := range []catalog.Type{catalog.TypeInt64, catalog.TypeUint64, catalog.TypeFloat64, catalog.TypeDecimal} {
		if !isNumericType(typ) {
			t.Fatalf("isNumericType(%q) = false", typ)
		}
	}
	for _, typ := range []catalog.Type{catalog.TypeString, catalog.TypeBool, catalog.TypeTimestamp, catalog.TypeJSON} {
		if isNumericType(typ) {
			t.Fatalf("isNumericType(%q) = true", typ)
		}
	}

	tests := []struct {
		a, b, want catalog.Type
	}{
		{catalog.TypeInt64, catalog.TypeInt64, catalog.TypeInt64},
		{catalog.TypeInt64, catalog.TypeFloat64, catalog.TypeFloat64},
		{catalog.TypeDecimal, catalog.TypeInt64, catalog.TypeDecimal},
		{catalog.TypeUint64, catalog.TypeInt64, catalog.TypeUint64},
		{catalog.TypeString, catalog.TypeInt64, catalog.TypeInt64},
	}
	for _, tt := range tests {
		if got := promote(tt.a, tt.b); got != tt.want {
			t.Fatalf("promote(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}
