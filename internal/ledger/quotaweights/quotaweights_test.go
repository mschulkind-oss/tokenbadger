package quotaweights

import (
	"math"
	"testing"
)

const doc = `{"generated": "2026-11-01T06:00:00Z", "fitted_from": null, "fitted_through": "2026-11-01T01:00:00Z",
 "seat_price_usd_per_month": 100, "intervals": {"five_hour": 4, "seven_day": 4},
 "models": {
  "m-a": {"name": "A", "usd_per_million_tokens": {"input": 4, "output": 20, "cache_read": 0.2, "cache_write": 5, "cache_write_1h": 8},
          "percent_per_usd": {"five_hour": 0.5, "seven_day": 0.1}},
  "m-b": {"name": "B", "usd_per_million_tokens": {"input": 1, "output": 5, "cache_read": 0.1, "cache_write": 1.25, "cache_write_1h": 2},
          "percent_per_usd": {"five_hour": null, "seven_day": 0.3}}}}`

func TestPercentIsListDollarsTimesTheWeight(t *testing.T) {
	w, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	// 1M of each counter on A: 4 + 20 + 0.2 + (5m and unrecorded at 5) 10 + 8 = $42.20.
	tok := Tokens{Input: 1e6, Output: 1e6, CacheRead: 1e6, CacheWrite5m: 1e6, CacheWrite1h: 1e6, CacheWriteUnsplit: 1e6}
	if usd, ok := w.USD("m-a", tok); !ok || math.Abs(usd-42.2) > 1e-9 {
		t.Errorf("usd %v %v", usd, ok)
	}
	if p, ok := w.Percent(FiveHour, "m-a", tok); !ok || math.Abs(p-21.1) > 1e-9 {
		t.Errorf("five-hour %v %v", p, ok)
	}
	if p, ok := w.Percent(Weekly, "m-a", tok); !ok || math.Abs(p-4.22) > 1e-9 {
		t.Errorf("weekly %v %v", p, ok)
	}
	// A null weight and an unknown model give no estimate, not zero.
	if _, ok := w.Percent(FiveHour, "m-b", tok); ok {
		t.Error("an unidentified weight gave an estimate")
	}
	if p, ok := w.Percent(Weekly, "m-b", Tokens{Output: 2e6}); !ok || math.Abs(p-3) > 1e-9 {
		t.Errorf("weekly b %v %v", p, ok)
	}
	if _, ok := w.Percent(Weekly, "m-c", tok); ok {
		t.Error("an unknown model gave an estimate")
	}
}

func TestParseRefusesBadDocuments(t *testing.T) {
	for name, bad := range map[string]string{
		"not json":        `{`,
		"no models":       `{"generated": "x", "models": {}}`,
		"zero rate":       `{"generated": "x", "models": {"m": {"usd_per_million_tokens": {"input": 0, "output": 1}}}}`,
		"negative weight": `{"generated": "x", "models": {"m": {"usd_per_million_tokens": {"input": 1, "output": 1}, "percent_per_usd": {"seven_day": -1}}}}`,
		"unknown window":  `{"generated": "x", "models": {"m": {"usd_per_million_tokens": {"input": 1, "output": 1}, "percent_per_usd": {"month": 1}}}}`,
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The embedded file is what the fit tool wrote: it parses, and every Claude plan model has rates.
func TestEmbeddedWeightsParse(t *testing.T) {
	w, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"claude-opus-5-5", "claude-fable-5-2", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		if _, ok := w.USD(id, Tokens{Output: 1}); !ok {
			t.Errorf("%s has no rates", id)
		}
	}
	if w.FittedThrough == nil || w.Intervals[Weekly] == 0 {
		t.Errorf("%+v", w)
	}
}
