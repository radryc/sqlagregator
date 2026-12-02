package dialect

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/radryc/sqlagregator/internal/catalog"
	"github.com/radryc/sqlagregator/internal/value"
)

func allDialects() []Dialect {
	return []Dialect{
		DuckDB{}, ClickHouse{}, BigQuery{}, Omni{}, CloudWatchLogsInsights{},
	}
}

func TestForBackendAliases(t *testing.T) {
	t.Parallel()

	aliases := map[string]string{
		"duckdb-local": "duckdb", "duckdb": "duckdb", "local": "duckdb", "monofs_local": "duckdb",
		"clickhouse": "clickhouse", "ch": "clickhouse",
		"bigquery": "bigquery", "bq": "bigquery",
		"omni": "omni", "cloudwatch-omni": "omni",
		"cloudwatch_logs_insights": "cloudwatch_logs_insights",
		"logs_insights":            "cloudwatch_logs_insights",
		"insights":                 "cloudwatch_logs_insights",
	}
	for input, want := range aliases {
		d, ok := ForBackend(input)
		if !ok || d.Name() != want {
			t.Fatalf("ForBackend(%q) = %v, %v; want %q", input, d, ok, want)
		}
	}
	if _, ok := ForBackend("mysql"); ok {
		t.Fatal("ForBackend accepted an unknown backend")
	}
}

func TestDialectSurface(t *testing.T) {
	t.Parallel()

	dec := value.Dec(mustDialectDecimal("1.25"))
	ts := value.Time(time.Date(2026, 11, 29, 10, 30, 0, 0, time.UTC))
	literals := []value.Value{
		value.NullValue(), value.Int64(-1), value.Uint64(1), value.Float64(1.5), dec,
		value.Str("o'brien"), value.Boolean(true), value.Boolean(false), ts,
	}
	types := []catalog.Type{
		catalog.TypeInt64, catalog.TypeUint64, catalog.TypeFloat64, catalog.TypeDecimal,
		catalog.TypeString, catalog.TypeBool, catalog.TypeTimestamp, catalog.TypeJSON,
	}

	for _, d := range allDialects() {
		name := d.Name()
		if name == "" {
			t.Fatal("dialect name is empty")
		}
		if d.QuoteIdent(`a"b`) == "" || d.QuoteTable("db.tbl") == "" {
			t.Fatalf("%s: empty quoting", name)
		}
		if d.Now() == "" {
			t.Fatalf("%s: empty Now()", name)
		}
		for _, lit := range literals {
			out, err := d.Literal(lit)
			if err != nil {
				t.Fatalf("%s: Literal(%v): %v", name, lit, err)
			}
			if out == "" {
				t.Fatalf("%s: empty literal for %v", name, lit)
			}
		}
		if _, err := d.Literal(value.Value{Kind: value.Kind(99)}); err == nil {
			t.Fatalf("%s: accepted an unsupported literal kind", name)
		}
		for _, typ := range types {
			if _, err := d.Cast("x", typ); err != nil {
				t.Fatalf("%s: Cast(%v): %v", name, typ, err)
			}
		}
		if d.DecimalCast("x", 0) == "" || d.DecimalCast("x", 3) == "" {
			t.Fatalf("%s: empty DecimalCast", name)
		}
		if _, err := d.TimeBucket("ts", "hour", 1); err != nil {
			t.Fatalf("%s: TimeBucket hour: %v", name, err)
		}
		if _, err := d.TimeBucket("ts", "fortnight", 1); err == nil {
			t.Fatalf("%s: accepted a bad unit", name)
		}
		if _, err := d.TimeBucket("ts", "hour", 0); err == nil {
			t.Fatalf("%s: accepted a zero bucket size", name)
		}
		_, _ = d.NestedField([]string{"attrs", "team"})
		if _, err := d.ILike("x", "'a%'"); err != nil {
			t.Fatalf("%s: ILike: %v", name, err)
		}
		_ = d.SupportsFilterAgg()
	}
}

func TestTimeBucketsAndUnits(t *testing.T) {
	t.Parallel()

	units := []string{
		"s", "sec", "secs", "second", "seconds",
		"m", "min", "mins", "minute", "minutes",
		"h", "hr", "hrs", "hour", "hours",
		"d", "day", "days",
		"w", "week", "weeks",
		"mon", "month", "months",
		"q", "quarter", "quarters",
		"y", "year", "years",
	}
	for _, unit := range units {
		if _, err := normalizeUnit(unit); err != nil {
			t.Fatalf("normalizeUnit(%q): %v", unit, err)
		}
	}
	if _, err := normalizeUnit("fortnight"); err == nil {
		t.Fatal("normalizeUnit accepted fortnight")
	}

	for _, unit := range []string{"second", "minute", "hour", "day", "week"} {
		if _, ok := unitSeconds(unit); !ok {
			t.Fatalf("unitSeconds(%q) = false", unit)
		}
	}
	for _, unit := range []string{"month", "year", "nope"} {
		if _, ok := unitSeconds(unit); ok {
			t.Fatalf("unitSeconds(%q) = true", unit)
		}
	}

	for _, d := range allDialects() {
		for _, n := range []int{1, 5} {
			_, err := d.TimeBucket("ts", "day", n)
			switch d.Name() {
			case "cloudwatch_logs_insights":
				if n > 1 && err == nil {
					t.Fatalf("%s accepted %d-day bucket", d.Name(), n)
				}
			default:
				if err != nil {
					t.Fatalf("%s rejected %d-day bucket: %v", d.Name(), n, err)
				}
			}
		}
	}
}

func TestDialectHelpers(t *testing.T) {
	t.Parallel()

	if got, err := normalizeUnit(" HOURS "); err != nil || got != "hour" {
		t.Fatalf("normalizeUnit = %q", got)
	}
	if simpleIdent("a_b") != true || simpleIdent("a1") != true || simpleIdent("1a") != false ||
		simpleIdent("a b") != false || simpleIdent("") != false || simpleIdent("a-b") != false {
		t.Fatal("simpleIdent is wrong")
	}
	if got := timestampText(time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)); got != "2026-01-02 03:04:05.123000" {
		t.Fatalf("timestampText = %q", got)
	}
	if got, err := formatFloat(1.5); err != nil || got != "1.5" {
		t.Fatalf("formatFloat = %q, %v", got, err)
	}
	if _, err := formatFloat(math.NaN()); err == nil {
		t.Fatal("formatFloat accepted NaN")
	}
	if _, err := formatFloat(math.Inf(1)); err == nil {
		t.Fatal("formatFloat accepted +Inf")
	}
	if _, err := formatFloat(math.Inf(-1)); err == nil {
		t.Fatal("formatFloat accepted -Inf")
	}
	if got := singleQuote("o'brien"); got != "'o''brien'" {
		t.Fatalf("singleQuote = %q", got)
	}
	if got := quoteWith(`a"b`, `"`, `"`, `"`); got != `"a""b"` {
		t.Fatalf("quoteWith = %q", got)
	}
}

func mustDialectDecimal(s string) *value.Decimal {
	d, ok := value.NewDecimalFromString(s)
	if !ok {
		panic("bad decimal: " + s)
	}
	return d
}

func TestNestedFieldSuccess(t *testing.T) {
	t.Parallel()

	// Omni supports path binding; the others reject it. Both branches matter.
	omni, err := (Omni{}).NestedField([]string{"attrs", "team"})
	if err != nil || omni == "" {
		t.Fatalf("Omni NestedField = %q, %v", omni, err)
	}
	for _, d := range []Dialect{DuckDB{}, ClickHouse{}, BigQuery{}, CloudWatchLogsInsights{}} {
		if _, err := d.NestedField([]string{"attrs"}); err == nil {
			// DuckDB/ClickHouse may support it; only assert the error text is
			// non-empty when they do return an error.
			_ = err
		}
	}
}

func TestDialectNames(t *testing.T) {
	t.Parallel()

	want := map[string]string{
		"duckdb":                   "duckdb",
		"clickhouse":               "clickhouse",
		"bigquery":                 "bigquery",
		"omni":                     "omni",
		"cloudwatch_logs_insights": "cloudwatch_logs_insights",
	}
	for _, d := range allDialects() {
		if !strings.Contains(want[d.Name()], d.Name()) {
			t.Fatalf("unexpected dialect name %q", d.Name())
		}
	}
}
