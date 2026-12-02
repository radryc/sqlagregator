package sql_test

import (
	"strings"
	"testing"

	"github.com/radryc/sqlagregator/internal/ast"
	"github.com/radryc/sqlagregator/internal/sql"
	"github.com/radryc/sqlagregator/internal/value"
)

func TestParseKitchenSink(t *testing.T) {
	t.Parallel()

	query := `
		-- leading comment
		SELECT DISTINCT
		       "weird name" AS x,
		       1,
		       1.5,
		       1e3,
		       TRUE,
		       FALSE,
		       NULL,
		       CAST(ts AS decimal(10,2)) AS amount,
		       lower(service) AS svc,
		       count(*) FILTER (WHERE status >= 500) AS errors
		/* block comment */
		FROM db.logs AS l
		WHERE (a = 1 OR b <> 2) AND c IS NOT NULL
		  AND d BETWEEN 1 AND 5
		  AND e NOT IN (1, 2, 3)
		  AND f LIKE 'x%'
		  AND g NOT ILIKE 'y_'
		GROUP BY "weird name", 1
		HAVING count(*) > 1
		ORDER BY x ASC NULLS FIRST, errors DESC NULLS LAST
		LIMIT 5 OFFSET 2;
	`
	sel, err := sql.Parse(query)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !sel.Distinct {
		t.Fatal("DISTINCT not parsed")
	}
	if len(sel.Items) != 10 {
		t.Fatalf("items = %d, want 10", len(sel.Items))
	}
	if sel.Items[0].Alias != "x" {
		t.Fatalf("alias = %q", sel.Items[0].Alias)
	}
	if _, ok := sel.Items[0].Expr.(*ast.ColumnRef); !ok {
		t.Fatalf("first item = %T", sel.Items[0].Expr)
	}
	if lit, ok := sel.Items[2].Expr.(*ast.Literal); !ok || lit.Value.Kind != value.KDecimal {
		t.Fatalf("1.5 = %#v", sel.Items[2].Expr)
	}
	if lit, ok := sel.Items[3].Expr.(*ast.Literal); !ok || lit.Value.Kind != value.KDecimal {
		t.Fatalf("1e3 = %#v", sel.Items[3].Expr)
	}
	if lit, ok := sel.Items[6].Expr.(*ast.Literal); !ok || lit.Value.Kind != value.KNull {
		t.Fatalf("NULL = %#v", sel.Items[6].Expr)
	}
	if cast, ok := sel.Items[7].Expr.(*ast.Cast); !ok || cast.Type != "decimal(10,2)" {
		t.Fatalf("cast = %#v", sel.Items[7].Expr)
	}
	fn, ok := sel.Items[8].Expr.(*ast.FuncCall)
	if !ok || fn.Name != "lower" || len(fn.Args) != 1 {
		t.Fatalf("lower = %#v", sel.Items[8].Expr)
	}
	count, ok := sel.Items[9].Expr.(*ast.FuncCall)
	if !ok || !count.Star || count.Filter == nil {
		t.Fatalf("count = %#v", sel.Items[9].Expr)
	}

	if sel.From.Schema != "db" || sel.From.Name != "logs" || sel.From.Alias != "l" {
		t.Fatalf("from = %+v", sel.From)
	}
	if sel.Where == nil || sel.Having == nil {
		t.Fatal("WHERE/HAVING not parsed")
	}
	if len(sel.GroupBy) != 2 {
		t.Fatalf("group by = %d", len(sel.GroupBy))
	}
	if len(sel.OrderBy) != 2 {
		t.Fatalf("order by = %d", len(sel.OrderBy))
	}
	if !sel.OrderBy[0].Desc && (sel.OrderBy[0].NullsFirst == nil || !*sel.OrderBy[0].NullsFirst) {
		t.Fatalf("order[0] = %+v", sel.OrderBy[0])
	}
	if !sel.OrderBy[1].Desc || sel.OrderBy[1].NullsFirst == nil || *sel.OrderBy[1].NullsFirst {
		t.Fatalf("order[1] = %+v", sel.OrderBy[1])
	}
	if !sel.HasLimit || sel.Limit != 5 || sel.Offset != 2 {
		t.Fatalf("limit = %v/%d/%d", sel.HasLimit, sel.Limit, sel.Offset)
	}
}

func TestParseLiteralsAndIdentifiers(t *testing.T) {
	t.Parallel()

	sel, err := sql.Parse(`SELECT "a""b", ` + "`c`" + `, 'it''s', .5, -7, +3 FROM "t"`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(sel.Items) != 6 {
		t.Fatalf("items = %d", len(sel.Items))
	}
	if ref := sel.Items[0].Expr.(*ast.ColumnRef); ref.Name != `a"b` {
		t.Fatalf("quoted ident = %q", ref.Name)
	}
	if ref := sel.Items[1].Expr.(*ast.ColumnRef); ref.Name != "c" {
		t.Fatalf("backtick ident = %q", ref.Name)
	}
	if lit := sel.Items[2].Expr.(*ast.Literal); lit.Value.S != "it's" {
		t.Fatalf("string = %q", lit.Value.S)
	}
	if sel.From.Name != "t" {
		t.Fatalf("from = %+v", sel.From)
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()

	queries := []struct {
		name  string
		query string
	}{
		{"empty", ""},
		{"select only", "SELECT"},
		{"missing from", "SELECT a FROM logs WHERE x = 1 GROUP"},
		{"no from keyword", "SELECT a logs"},
		{"missing table", "SELECT a FROM"},
		{"empty where", "SELECT a FROM logs WHERE"},
		{"empty group", "SELECT a FROM logs GROUP BY"},
		{"empty having", "SELECT a FROM logs HAVING"},
		{"empty order", "SELECT a FROM logs ORDER BY"},
		{"limit missing", "SELECT a FROM logs LIMIT"},
		{"limit decimal", "SELECT a FROM logs LIMIT 1.5"},
		{"limit negative", "SELECT a FROM logs LIMIT -1"},
		{"offset alone", "SELECT a FROM logs OFFSET 1"},
		{"bad nulls", "SELECT a FROM logs ORDER BY a NULLS"},
		{"join", "SELECT a FROM logs JOIN logs b ON a.id = b.id"},
		{"union", "SELECT a FROM logs UNION SELECT a FROM logs"},
		{"except", "SELECT a FROM logs EXCEPT SELECT a FROM logs"},
		{"intersect", "SELECT a FROM logs INTERSECT SELECT a FROM logs"},
		{"qualify", "SELECT a FROM logs QUALIFY x = 1"},
		{"multiple from", "SELECT a FROM logs, traces"},
		{"multi statement", "SELECT a FROM logs; SELECT a FROM logs"},
		{"double semicolon", "SELECT a FROM logs; ;"},
		{"bad cast precision", "SELECT CAST(a AS decimal(x)) FROM logs"},
		{"unclosed cast", "SELECT CAST(a AS decimal(10) FROM logs"},
		{"cast missing as", "SELECT CAST(a decimal(10)) FROM logs"},
		{"count star comma", "SELECT count(*, 1) FROM logs"},
		{"unterminated string", "SELECT 'abc FROM logs"},
		{"unterminated quoted ident", `SELECT "abc FROM logs`},
		{"unterminated comment", "SELECT a FROM logs /* abc"},
		{"unexpected char", "SELECT a FROM logs WHERE x ~ 1"},
		{"unexpected bang", "SELECT a FROM logs WHERE x ! 1"},
		{"trailing dot", "SELECT a FROM db."},
		{"three part column", "SELECT a.b.c FROM logs"},
		{"not without predicate", "SELECT a FROM logs WHERE a NOT 1"},
		{"is not null only", "SELECT a FROM logs WHERE a IS TRUE"},
	}
	for _, tt := range queries {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			if _, err := sql.Parse(tt.query); err == nil {
				t.Fatalf("Parse accepted %q", tt.query)
			}
		})
	}
}

func TestParseFunctionAliasesAndParentheses(t *testing.T) {
	t.Parallel()

	sel, err := sql.Parse(`SELECT (a + b) * 2 AS total, upper(name) label, coalesce(x, 1) FROM logs t`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if sel.Items[0].Alias != "total" || sel.Items[1].Alias != "label" {
		t.Fatalf("aliases = %q/%q", sel.Items[0].Alias, sel.Items[1].Alias)
	}
	if sel.From.Alias != "t" {
		t.Fatalf("table alias = %q", sel.From.Alias)
	}
	if _, ok := sel.Items[0].Expr.(*ast.Binary); !ok {
		t.Fatalf("expression = %T", sel.Items[0].Expr)
	}
}

func TestParseErrorsMentionClause(t *testing.T) {
	t.Parallel()

	_, err := sql.Parse("SELECT a FROM logs JOIN logs b ON a.id = b.id")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "join") {
		t.Fatalf("join error = %v", err)
	}
}
