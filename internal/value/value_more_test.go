package value

import (
	"encoding/json"
	"math"
	"math/big"
	"testing"
	"time"
)

func TestNewDecimalFromString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "0", false},
		{"   ", "0", false},
		{"1", "1", true},
		{"-1", "-1", true},
		{"+1", "1", true},
		{"1.25", "1.25", true},
		{"-0.05", "-0.05", true},
		{"1e3", "1000.000000000", true},
		{"-1.2e2", "-120.000000000", true},
		{".5", "0.5", true},
		{"5.", "5", true},
		{"1e", "0", false},
		{"abc", "0", false},
		{".", "0", false},
	}
	for _, tt := range tests {
		got, ok := NewDecimalFromString(tt.in)
		if ok != tt.ok {
			t.Fatalf("NewDecimalFromString(%q) ok = %v, want %v", tt.in, ok, tt.ok)
		}
		if ok && got.String() != tt.want {
			t.Fatalf("NewDecimalFromString(%q) = %q, want %q", tt.in, got.String(), tt.want)
		}
	}
}

func TestDecimalArithmetic(t *testing.T) {
	t.Parallel()

	a := NewDecimalFromStringOrFail(t, "1.2")
	b := NewDecimalFromStringOrFail(t, "3.45")

	if got := a.Add(b).String(); got != "4.65" {
		t.Fatalf("Add = %q", got)
	}
	if got := a.Add(nil).String(); got != "1.2" {
		t.Fatalf("Add(nil) = %q", got)
	}
	var nilDec *Decimal
	if got := nilDec.Add(a).String(); got != "1.2" {
		t.Fatalf("nil.Add = %q", got)
	}
	if got := nilDec.Add(nil).String(); got != "0" {
		t.Fatalf("nil.Add(nil) = %q", got)
	}

	if a.Cmp(b) >= 0 {
		t.Fatalf("Cmp(1.2, 3.45) = %d", a.Cmp(b))
	}
	if a.Cmp(NewDecimalFromStringOrFail(t, "1.20")) != 0 {
		t.Fatal("Cmp did not align scales")
	}
	if nilDec.Cmp(a) >= 0 || a.Cmp(nilDec) <= 0 {
		t.Fatal("nil decimal ordering is wrong")
	}
	if nilDec.Cmp(nil) != 0 {
		t.Fatal("nil.Cmp(nil) != 0")
	}

	if got := NewDecimalFromInt64(10).DivInt(4, 2).String(); got != "2.50" {
		t.Fatalf("DivInt = %q", got)
	}
	if got := NewDecimalFromStringOrFail(t, "2.00").DivInt(2, 0).String(); got != "1" {
		t.Fatalf("DivInt scale down = %q", got)
	}
	if nilDec.DivInt(2, 2) != nil || a.DivInt(0, 2) != nil {
		t.Fatal("DivInt should return nil for nil/zero")
	}

	if got := a.Mul(b).String(); got != "4.140" {
		t.Fatalf("Mul = %q", got)
	}
	if nilDec.Mul(a) != nil || a.Mul(nil) != nil {
		t.Fatal("Mul(nil) should be nil")
	}
	if got := a.Neg().String(); got != "-1.2" {
		t.Fatalf("Neg = %q", got)
	}
	if nilDec.Neg() != nil {
		t.Fatal("Neg(nil) should be nil")
	}

	if got := a.Float64(); got != 1.2 {
		t.Fatalf("Float64 = %v", got)
	}
	if got := nilDec.Float64(); got != 0 {
		t.Fatalf("nil Float64 = %v", got)
	}
	if got := (&Decimal{}).Float64(); got != 0 {
		t.Fatalf("empty Float64 = %v", got)
	}
	if got := nilDec.String(); got != "0" {
		t.Fatalf("nil String = %q", got)
	}
	if got := (&Decimal{}).String(); got != "0" {
		t.Fatalf("empty String = %q", got)
	}
	if got := NewDecimalFromStringOrFail(t, "-0.5").String(); got != "-0.5" {
		t.Fatalf("negative string = %q", got)
	}
}

func NewDecimalFromStringOrFail(t *testing.T, s string) *Decimal {
	t.Helper()
	d, ok := NewDecimalFromString(s)
	if !ok {
		t.Fatalf("NewDecimalFromString(%q) failed", s)
	}
	return d
}

func TestCompare(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		a, b Value
		want int
	}{
		{"null equal", NullValue(), NullValue(), 0},
		{"null before", NullValue(), Int64(1), -1},
		{"null after", Int64(1), NullValue(), 1},
		{"int", Int64(1), Int64(2), -1},
		{"int equal", Int64(2), Int64(2), 0},
		{"int/uint", Int64(1), Uint64(2), -1},
		{"negative int/uint", Int64(-1), Uint64(0), -1},
		{"negative equal", Int64(-7), Int64(-7), 0},
		{"negative order", Int64(-7), Int64(-3), -1},
		{"negative reverse", Int64(-3), Int64(-7), 1},
		{"negative uint/int", Uint64(0), Int64(-1), 1},
		{"float", Float64(1.5), Float64(2.5), -1},
		{"float/int", Float64(2.0), Int64(2), 0},
		{"decimal", Dec(NewDecimalFromStringOrFail(t, "1.5")), Dec(NewDecimalFromStringOrFail(t, "1.50")), 0},
		{"decimal/int", Dec(NewDecimalFromStringOrFail(t, "2.0")), Int64(2), 0},
		{"string", Str("a"), Str("b"), -1},
		{"string equal", Str("a"), Str("a"), 0},
		{"bool", Boolean(false), Boolean(true), -1},
		{"bool equal", Boolean(true), Boolean(true), 0},
		{"timestamp", Time(ts), Time(ts.Add(time.Second)), -1},
		{"timestamp equal", Time(ts), Time(ts), 0},
		{"different kinds", Str("x"), Boolean(true), -1},
	}
	for _, tt := range tests {
		if got := Compare(tt.a, tt.b); got != tt.want {
			t.Fatalf("%s: Compare = %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestAdd(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		a, b Value
		want Value
		ok   bool
	}{
		{"null left", NullValue(), Int64(2), Int64(2), true},
		{"null right", Int64(2), NullValue(), Int64(2), true},
		{"int", Int64(2), Int64(3), Int64(5), true},
		{"int overflow", Int64(math.MaxInt64), Int64(1), Dec(NewDecimalFromStringOrFail(t, "9223372036854775808")), true},
		{"uint", Uint64(2), Uint64(3), Uint64(5), true},
		{"uint overflow", Uint64(math.MaxUint64), Uint64(1), Dec(&Decimal{Unscaled: new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1))}), true},
		{"int negative + uint", Int64(-2), Uint64(3), Dec(NewDecimalFromInt64(1)), true},
		{"float", Float64(1.5), Int64(2), Float64(3.5), true},
		{"decimal", Dec(NewDecimalFromStringOrFail(t, "1.5")), Int64(2), Dec(NewDecimalFromStringOrFail(t, "3.5")), true},
		{"non numeric", Str("a"), Int64(1), Value{}, false},
	}
	for _, tt := range tests {
		got, ok := Add(tt.a, tt.b)
		if ok != tt.ok {
			t.Fatalf("%s: ok = %v, want %v", tt.name, ok, tt.ok)
		}
		if !ok {
			continue
		}
		if got.Kind != tt.want.Kind {
			t.Fatalf("%s: kind = %v, want %v", tt.name, got.Kind, tt.want.Kind)
		}
		if Compare(got, tt.want) != 0 {
			t.Fatalf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestConversions(t *testing.T) {
	t.Parallel()

	dec := NewDecimalFromStringOrFail(t, "2.9")
	values := []Value{
		NullValue(), Int64(-2), Uint64(3), Float64(4.9), Dec(dec), Str("x"), Boolean(true),
	}
	for _, v := range values {
		_ = v.Float64()
		_ = v.Int()
		_ = v.Uint()
		_ = v.AsDecimal()
		_ = v.AsString()
		_ = v.ToAny()
		_ = v.IsNull()
		_ = v.IsNumeric()
	}

	if got := Int64(5).Uint(); got != 5 {
		t.Fatalf("Int.Uint = %d", got)
	}
	if got := Int64(-5).Uint(); got != 0 {
		t.Fatalf("negative Int.Uint = %d", got)
	}
	if got := Float64(-5.5).Uint(); got != 0 {
		t.Fatalf("negative Float.Uint = %d", got)
	}
	if got := Dec(NewDecimalFromInt64(-1)).Uint(); got != 0 {
		t.Fatalf("negative Dec.Uint = %d", got)
	}
	if got := Uint64(math.MaxUint64).Int(); got != math.MaxInt64 {
		t.Fatalf("Uint.Int = %d", got)
	}
	if got := Float64(3.9).Int(); got != 3 {
		t.Fatalf("Float.Int = %d", got)
	}
	if got := Dec(nil).Int(); got != 0 {
		t.Fatalf("nil Dec.Int = %d", got)
	}
	if got := Dec(nil).Float64(); got != 0 {
		t.Fatalf("nil Dec.Float64 = %v", got)
	}
	if got := Dec(nil).Uint(); got != 0 {
		t.Fatalf("nil Dec.Uint = %d", got)
	}
	if got := Str("x").Int(); got != 0 {
		t.Fatalf("Str.Int = %d", got)
	}
}

func TestToAnyAndParseAny(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	dec := NewDecimalFromStringOrFail(t, "1.25")
	inputs := []Value{
		NullValue(), Int64(1), Uint64(2), Float64(3.5), Dec(dec), Str("s"), Boolean(true), Time(ts),
	}
	for _, v := range inputs {
		anyValue := v.ToAny()
		if v.Kind == KNull {
			if anyValue != nil {
				t.Fatalf("Null.ToAny = %v", anyValue)
			}
			continue
		}
		parsed, err := ParseAny(anyValue)
		if err != nil {
			t.Fatalf("ParseAny(%T) = %v", anyValue, err)
		}
		if Compare(parsed, v) != 0 {
			t.Fatalf("round trip %v -> %v -> %v", v, anyValue, parsed)
		}
	}

	jsonNumber := json.Number("42")
	if got, err := ParseAny(jsonNumber); err != nil || got.Int() != 42 {
		t.Fatalf("ParseAny(json int) = %v, %v", got, err)
	}
	if got, err := ParseAny(json.Number("1.5")); err != nil || got.Kind != KDecimal {
		t.Fatalf("ParseAny(json decimal) = %v, %v", got, err)
	}
	if _, err := ParseAny(json.Number("nope")); err == nil {
		t.Fatal("ParseAny accepted an invalid json number")
	}
	if _, err := ParseAny(struct{}{}); err == nil {
		t.Fatal("ParseAny accepted an unsupported type")
	}

	for _, x := range []any{
		int(1), int8(1), int16(1), int32(1), int64(1),
		uint(1), uint8(1), uint16(1), uint32(1), uint64(1),
		float32(1.5), float64(1.5), true, "s", []byte("b"), ts, NullValue(),
	} {
		if _, err := ParseAny(x); err != nil {
			t.Fatalf("ParseAny(%T) error: %v", x, err)
		}
	}
}

func TestAsString(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)
	tests := []struct {
		value Value
		want  string
	}{
		{NullValue(), ""},
		{Int64(-2), "-2"},
		{Uint64(2), "2"},
		{Float64(2.5), "2.5"},
		{Dec(NewDecimalFromStringOrFail(t, "1.25")), "1.25"},
		{Str("s"), "s"},
		{Boolean(true), "true"},
		{Boolean(false), "false"},
		{Time(ts), "2026-01-02T03:04:05.123Z"},
		{Dec(nil), "0"},
	}
	for _, tt := range tests {
		if got := tt.value.AsString(); got != tt.want {
			t.Fatalf("AsString(%v) = %q, want %q", tt.value, got, tt.want)
		}
	}
}

func TestKindAndNumeric(t *testing.T) {
	t.Parallel()

	kinds := []Kind{KNull, KInt, KUint, KFloat, KDecimal, KString, KBool, KTimestamp, 99}
	for _, k := range kinds {
		if k.String() == "" {
			t.Fatalf("Kind(%d).String is empty", k)
		}
	}
	for _, k := range []Kind{KInt, KUint, KFloat, KDecimal} {
		if !isNumeric(k) {
			t.Fatalf("isNumeric(%v) = false", k)
		}
	}
	for _, k := range []Kind{KNull, KString, KBool, KTimestamp} {
		if isNumeric(k) {
			t.Fatalf("isNumeric(%v) = true", k)
		}
	}
}
