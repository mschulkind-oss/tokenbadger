package backtest

import (
	"strings"
	"testing"
)

func TestDecimalSourceSpellingAndBounds(t *testing.T) {
	for _, tc := range []struct{ source, want string }{{"1e-18", "0.000000000000000001"}, {"+01.2300", "1.23"}, {"-0.0000", "0"}, {"1e18", "1000000000000000000"}, {".01", "0.01"}} {
		v, e := decimal(tc.source)
		if e != nil || money(v) != tc.want {
			t.Fatalf("%s: %v", tc.source, e)
		}
	}
	for _, s := range []string{"NaN", "Inf", "1e19", "1e-19", strings.Repeat("1", 129), "1/2", "1_000", " 1", ""} {
		if _, e := decimal(s); e == nil {
			t.Fatalf("admitted %q", s)
		}
	}
	if _, e := decimal(strings.Repeat("1", 128)); e != nil {
		t.Fatal(e)
	}
}
func TestDecimalHalfEvenDisplay(t *testing.T) {
	for _, tc := range []struct{ a, b, w string }{{"0.0000005", "1", "0.000000"}, {"0.0000015", "1", "0.000002"}, {"-0.0000015", "1", "-0.000002"}, {"-0.001485", "0.01485", "-0.100000"}} {
		v := ratio(tc.a, tc.b)
		if v == nil || *v != tc.w {
			t.Fatalf("%+v %v", tc, v)
		}
	}
	if ratio("1", "0") != nil {
		t.Fatal("zero ratio")
	}
}
func TestDecimalTokenNormalization(t *testing.T) {
	v, e := normalizedTokens("0.5", "1000")
	if e != nil || v != "500" {
		t.Fatal(v, e)
	}
	for _, s := range []string{"0.00001", "9223372036854775808", "-1"} {
		if _, e = normalizedTokens(s, "1"); e == nil {
			t.Fatal(s)
		}
	}
	if _, e = boundedTokenSum("9223372036854775807", "1"); e == nil {
		t.Fatal("overflow")
	}
}
