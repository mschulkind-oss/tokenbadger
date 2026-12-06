package price

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// goldenCatalog exercises every part of resolution and selection: vendor prefixes, routes, tiers, day and
// instant effective bounds, long-context multipliers and cache-write durations.
func goldenCatalog(t *testing.T) *Catalog {
	return fpCatalog(t, "golden",
		entryJSON("anthropic.claude-g-1", "global", `,"rate_id":"g:early","effective_before":"2026-11-10"`),
		entryJSON("anthropic.claude-g-1", "global", `,"rate_id":"g:late","effective_from":"2026-11-10","input":"3",
		 "long_context_threshold":1000,"long_multipliers":{"input":"2","output":"1.5","cache_read":"2","cache_write":"2"}`),
		entryJSON("anthropic.claude-g-1", "us_geo", `,"input":"1.1"`),
		entryJSON("anthropic.claude-g-1", "global", `,"rate_id":"g:flex","tier":"flex","input":"0.5"`),
		entryJSON("openai.gpt-9", "global", `,"cache_write":{"30m":"2.5"},"effective_before":"2026-11-16T12:00:00Z"`),
		entryJSON("openai.gpt-9", "global", `,"rate_id":"gpt:late","cache_write":{"30m":"3"},"effective_from":"2026-11-16T12:00:00Z"`),
		entryJSON("openai.gpt-9", "in_geo", `,"cache_write":{}`),
		entryJSON("vendor.v", "us_geo", ""))
}

// goldenPricing is the hash of everything Price, ScenarioWith and Fingerprints return over a fixed corpus, per
// FingerprintVersion. A change in either means stored fingerprints no longer describe how facts were priced.
var goldenPricing = map[int]string{1: "0121954312a378f715ded5c66fd0e0cfb8082842f20e3cad82e4bdc6f32b8f4e"}

// pricing names the Result fields a stored fact keeps, so a field added to Result for another purpose does
// not move the hash.
func pricing(r Result) string {
	return fmt.Sprintf("priced=%v cost=%d rate=%q reason=%q model=%q route=%q assumed=%v inferred=%v long=%v",
		r.Priced, r.CostPico, r.RateID, r.Reason, r.CatalogModel, r.Route, r.RouteAssumed, r.DurationInferred, r.LongContext)
}

func TestPricingGolden(t *testing.T) {
	c := goldenCatalog(t)
	h := sha256.New()
	fps := c.Fingerprints()
	ms := make([]string, 0, len(fps))
	for m := range fps {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	for _, m := range ms {
		fmt.Fprintf(h, "fp %s %s\n", m, fps[m])
	}
	models := []string{"claude-g-1", "claude-g-1[1m]", "anthropic.claude-g-1-v1:0", "claude-g-1-20260101", "global.anthropic.claude-g-1",
		"us.anthropic.claude-g-1", "in.anthropic.claude-g-1", "us.claude-g-1", "gpt-9", "openai.gpt-9", "us.gpt-9", "in.openai.gpt-9",
		"vendor.v", "us.vendor.v", "us.unknown.x", "mystery", ""}
	wires := []string{"", "us.anthropic.claude-g-1", "global.openai.gpt-9", "in.openai.gpt-9", "us.vendor.v", "us.nothing"}
	times := []time.Time{time.Date(2026, 11, 9, 23, 0, 0, 0, time.UTC), time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 16, 11, 59, 59, 0, time.UTC), time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)}
	tokens := []Tokens{
		{Input: p(10), Output: p(20), CacheRead: p(30), CacheWrite5m: p(40), CacheWrite1h: p(50)},
		{Input: p(10), Output: p(20), CacheRead: p(3000), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(10), Output: p(20), CacheRead: p(30), CacheWriteUnsplit: p(60)},
		{Input: p(900), Output: p(20), CacheRead: p(50), CacheWriteUnsplit: p(60)},
		{Input: p(10), Output: p(20), CacheRead: p(30)},
		{Input: p(10), CacheRead: p(30), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(-1), Output: p(20), CacheRead: p(30), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(1 << 62), Output: p(20), CacheRead: p(30), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		// Prompts of 999, 1000 and 1001 tokens around the long-context threshold of 1000.
		{Input: p(900), Output: p(20), CacheRead: p(99), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(900), Output: p(20), CacheRead: p(100), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(900), Output: p(20), CacheRead: p(101), CacheWrite5m: p(0), CacheWrite1h: p(0)},
	}
	n := 0
	seen := map[string]bool{} // outcomes the corpus reaches, so it cannot silently stop exercising them
	for _, m := range models {
		for _, w := range wires {
			for _, tier := range []string{"", "standard", "flex", "priority"} {
				for ti, at := range times {
					for ki, tok := range tokens {
						for _, pref := range []string{"", "1h", "30m"} {
							r := c.Price(Request{Model: m, WireModel: w, Tier: tier, At: at, HasTime: ti != 0 || ki != 0, Tokens: tok, UnsplitDuration: pref})
							fmt.Fprintf(h, "%q %q %q %d %d %q %s\n", m, w, tier, ti, ki, pref, pricing(r))
							seen[fmt.Sprintf("%s priced=%v long=%v inferred=%v assumed=%v %s", r.Reason, r.Priced, r.LongContext, r.DurationInferred, r.RouteAssumed, r.Route)] = true
							n++
						}
					}
				}
			}
		}
		for ki, tok := range tokens {
			fmt.Fprintf(h, "scenario %q %d %s\n", m, ki, pricing(c.ScenarioWith(m, times[3], tok, "1h")))
		}
	}
	if len(seen) < 20 {
		t.Errorf("the corpus reaches only %d outcomes: %v", len(seen), seen)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if want := goldenPricing[FingerprintVersion]; got != want {
		t.Errorf("pricing behavior changed: bump the constant and record the new hash (price.FingerprintVersion %d, %d requests): got %s, want %s",
			FingerprintVersion, n, got, want)
	}
}

// TestFingerprintCoversEveryRowField: a field added to the catalog row must be added to the fingerprint
// deliberately, or this fails.
func TestFingerprintCoversEveryRowField(t *testing.T) {
	names := func(v any) []string {
		var out []string
		ty := reflect.TypeOf(v)
		for i := 0; i < ty.NumField(); i++ {
			out = append(out, strings.ToLower(ty.Field(i).Name))
		}
		sort.Strings(out)
		return out
	}
	// The fingerprint names the row's base and long rates Base and Long, and the row's threshold LongThreshold.
	if got, want := names(fpRow{}), names(row{}); !reflect.DeepEqual(got, want) {
		t.Errorf("fingerprint fields %v, row fields %v", got, want)
	}
	if got, want := names(fpRates{}), names(rates{}); !reflect.DeepEqual(got, want) {
		t.Errorf("fingerprint rate fields %v, rate fields %v", got, want)
	}
}
