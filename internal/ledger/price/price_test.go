package price

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	bedrockspend "github.com/mschulkind-oss/bedrock-spend"
)

func p(n int64) *int64 { return &n }

var (
	after   = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	cat     *Catalog
	million = Tokens{Input: p(1e6), Output: p(1e6), CacheRead: p(1e6), CacheWrite5m: p(1e6), CacheWrite1h: p(1e6)}
)

func init() {
	c, err := Load(nil)
	if err != nil {
		panic(err)
	}
	cat = c
}

func TestEmbeddedCatalogConverts(t *testing.T) {
	if len(cat.rows) == 0 || cat.Revision() != "aws-list-2026-12-21-v1" {
		t.Fatalf("rows=%d revision=%q", len(cat.rows), cat.Revision())
	}
	for _, r := range cat.rows {
		if r.rateID == "" {
			t.Errorf("%s/%s has no rate id", r.model, r.route)
		}
	}
}

// GPT-6.2 Sol is not in the AWS price list yet; the owner stated it bills at GPT-6.1 Sol's rates.
func TestSol62PricesLikeSol61(t *testing.T) {
	for _, wire := range []string{"global.openai.gpt-6.2-sol", "us.openai.gpt-6.2-sol"} {
		for _, tok := range []Tokens{
			{Input: p(1000), Output: p(2000), CacheRead: p(3000), CacheWriteUnsplit: p(4000)},
			{Input: p(10), Output: p(2000), CacheRead: p(300_000), CacheWriteUnsplit: p(4000)},
		} {
			got := cat.Price(Request{Model: wire, At: after, HasTime: true, Tokens: tok})
			want := cat.Price(Request{Model: strings.Replace(wire, "6.2", "6.1", 1), At: after, HasTime: true, Tokens: tok})
			if !got.Priced || !want.Priced || got.CostPico != want.CostPico || got.LongContext != want.LongContext || got.Route != want.Route {
				t.Errorf("%s: got %+v, want the GPT-6.1 Sol price %+v", wire, got, want)
			}
		}
	}
}

// GPT-6.2 Astra at OpenAI's list rates: $8 input, $40 output, $0.40 cache read and $10 cache write per million,
// input and cache doubled and output at 1.5 times above 272,000 prompt tokens, regional routes 10% higher.
func TestAstra62Rates(t *testing.T) {
	short := Tokens{Input: p(1000), Output: p(1000), CacheRead: p(1000), CacheWriteUnsplit: p(1000)}
	long := Tokens{Input: p(1000), Output: p(1000), CacheRead: p(300_000), CacheWriteUnsplit: p(1000)}
	for _, tc := range []struct {
		wire string
		tok  Tokens
		want int64
		long bool
	}{
		{"global.openai.gpt-6.2-astra", short, 58_400_000_000, false},
		{"us.openai.gpt-6.2-astra", short, 64_240_000_000, false},
		{"global.openai.gpt-6.2-astra", long, 336_000_000_000, true},
	} {
		r := cat.Price(Request{Model: tc.wire, At: after, HasTime: true, Tokens: tc.tok})
		if !r.Priced || r.CostPico != tc.want || r.LongContext != tc.long {
			t.Errorf("%s: got %+v, want %d long=%v", tc.wire, r, tc.want, tc.long)
		}
	}
}

func TestNewRowsArithmetic(t *testing.T) {
	// One million tokens of each class costs the sum of the per-million rates.
	tests := []struct {
		model, wire string
		want        int64
		rate        string
	}{
		{"anthropic.claude-fable-5-2", "", 74_200_000_000_000, "anthropic.claude-fable-5-2:global:standard:start-unverified"},
		{"anthropic.claude-fable-5-2", "us.anthropic.claude-fable-5-2", 81_620_000_000_000, "anthropic.claude-fable-5-2:us_geo:standard:start-unverified"},
		{"anthropic.claude-haiku-5-5", "", 935_000_000_000, "anthropic.claude-haiku-5-5:global:standard:start-unverified"},
		{"anthropic.claude-haiku-5-5", "us.anthropic.claude-haiku-5-5", 1_028_500_000_000, "anthropic.claude-haiku-5-5:us_geo:standard:start-unverified"},
	}
	for _, tc := range tests {
		t.Run(tc.rate, func(t *testing.T) {
			// Long context applies to haiku with a million-token prompt, so use small counts there.
			tok := million
			want := tc.want
			if strings.Contains(tc.model, "haiku") {
				tok = Tokens{Input: p(1000), Output: p(1000), CacheRead: p(1000), CacheWrite5m: p(1000), CacheWrite1h: p(1000)}
				want = tc.want / 1000
			}
			r := cat.Price(Request{Model: tc.model, WireModel: tc.wire, At: after, HasTime: true, Tokens: tok})
			if !r.Priced || r.CostPico != want || r.RateID != tc.rate || r.LongContext {
				t.Fatalf("%+v want %d", r, want)
			}
		})
	}
}

func TestSonnetEffectiveBoundary(t *testing.T) {
	cr := Tokens{Input: p(0), Output: p(0), CacheRead: p(1e6), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	for _, tc := range []struct {
		at   time.Time
		want int64
		id   string
	}{
		{time.Date(2026, 10, 6, 23, 59, 59, 0, time.UTC), 200_000_000_000, "anthropic.claude-sonnet-5-5:global:standard:start-unverified"},
		{time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC), 100_000_000_000, "anthropic.claude-sonnet-5-5:global:standard:2026-10-07"},
	} {
		r := cat.Price(Request{Model: "claude-sonnet-5-5", At: tc.at, HasTime: true, Tokens: cr})
		if !r.Priced || r.CostPico != tc.want || r.RateID != tc.id {
			t.Errorf("%v: %+v", tc.at, r)
		}
	}
}

func TestRoute(t *testing.T) {
	tok := Tokens{Input: p(1e6), Output: p(0), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	for _, tc := range []struct {
		name, model, wire, route string
		assumed                  bool
		cost                     int64
		catalog                  string
	}{
		{"wire", "claude-fable-5-2", "us.anthropic.claude-fable-5-2", "us_geo", false, 8_800_000_000_000, "anthropic.claude-fable-5-2"},
		{"wire wins over model prefix", "global.anthropic.claude-fable-5-2", "us.anthropic.claude-fable-5-2", "us_geo", false, 8_800_000_000_000, "anthropic.claude-fable-5-2"},
		{"model prefix", "us.anthropic.claude-fable-5-2", "", "us_geo", false, 8_800_000_000_000, "anthropic.claude-fable-5-2"},
		{"assumed", "claude-fable-5-2", "", "global", true, 8_000_000_000_000, "anthropic.claude-fable-5-2"},
		{"1m suffix", "claude-fable-5-2[1m]", "", "global", true, 8_000_000_000_000, "anthropic.claude-fable-5-2"},
		{"1m suffix with prefix", "global.anthropic.claude-fable-5-2[1m]", "", "global", false, 8_000_000_000_000, "anthropic.claude-fable-5-2"},
		{"model from model not wire", "claude-fable-5-2", "global.anthropic.claude-haiku-5-5", "global", false, 8_000_000_000_000, "anthropic.claude-fable-5-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := cat.Price(Request{Model: tc.model, WireModel: tc.wire, At: after, HasTime: true, Tokens: tok})
			if !r.Priced || r.Route != tc.route || r.RouteAssumed != tc.assumed || r.CostPico != tc.cost || r.CatalogModel != tc.catalog {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestReasons(t *testing.T) {
	full := million
	missing := func(f func(*Tokens)) Tokens { t := full; f(&t); return t }
	for _, tc := range []struct {
		name   string
		req    Request
		reason string
	}{
		{"unknown model", Request{Model: "mystery-1", At: after, HasTime: true, Tokens: full}, "model-not-in-catalog"},
		{"unknown model has no catalog model", Request{Model: "claude-nope-1", At: after, HasTime: true, Tokens: full}, "model-not-in-catalog"},
		{"known model, route without rows", Request{Model: "claude-fable-5-2", WireModel: "in.anthropic.claude-fable-5-2", At: after, HasTime: true, Tokens: full}, "model-not-in-catalog"},
		{"unknown tier", Request{Model: "claude-fable-5-2", Tier: "flex", At: after, HasTime: true, Tokens: full}, "tier-not-in-catalog"},
		{"no time", Request{Model: "claude-fable-5-2", Tokens: full}, "timestamp-unknown"},
		{"no input", Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: missing(func(t *Tokens) { t.Input = nil })}, "missing-token-count"},
		{"no output", Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: missing(func(t *Tokens) { t.Output = nil })}, "missing-token-count"},
		{"no cache read", Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: missing(func(t *Tokens) { t.CacheRead = nil })}, "missing-token-count"},
		{"no cache writes", Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: missing(func(t *Tokens) { t.CacheWrite5m, t.CacheWrite1h = nil, nil })}, "missing-token-count"},
		{"half split only", Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: missing(func(t *Tokens) { t.CacheWrite1h = nil })}, "missing-token-count"},
		{"negative count", Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: missing(func(t *Tokens) { t.Input = p(-1) })}, "invalid-token-count"},
		{"before any effective row", Request{Model: "claude-sonnet-5-5", At: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), HasTime: true, Tokens: full, WireModel: "us.anthropic.claude-sonnet-5-5"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := cat.Price(tc.req)
			if tc.reason == "" {
				if !r.Priced {
					t.Fatalf("%+v", r)
				}
				return
			}
			if r.Priced || r.Reason != tc.reason {
				t.Fatalf("%+v", r)
			}
		})
	}
	if r := cat.Price(Request{Model: "claude-nope-1", At: after, HasTime: true, Tokens: full}); r.CatalogModel != "" {
		t.Errorf("catalog model %q", r.CatalogModel)
	}
}

func TestCacheWrites(t *testing.T) {
	base := func(f func(*Tokens)) Tokens {
		t := Tokens{Input: p(0), Output: p(0), CacheRead: p(0)}
		f(&t)
		return t
	}
	for _, tc := range []struct {
		name     string
		model    string
		tok      Tokens
		want     int64
		inferred bool
		reason   string
	}{
		{"split", "claude-fable-5-2", base(func(t *Tokens) { t.CacheWrite5m, t.CacheWrite1h = p(100), p(10) }), 100*10_000_000 + 10*16_000_000, false, ""},
		{"unsplit multi-duration uses shortest", "claude-fable-5-2", base(func(t *Tokens) { t.CacheWriteUnsplit = p(100) }), 100 * 10_000_000, true, ""},
		{"unsplit zero is not inferred", "claude-fable-5-2", base(func(t *Tokens) { t.CacheWriteUnsplit = p(0) }), 0, false, ""},
		{"split and unsplit combine", "claude-fable-5-2", base(func(t *Tokens) { t.CacheWrite1h = p(10); t.CacheWriteUnsplit = p(100) }), 100*10_000_000 + 10*16_000_000, true, ""},
		{"single-duration row", "openai.gpt-6.1-sol", base(func(t *Tokens) { t.CacheWriteUnsplit = p(100) }), 100 * 2_500_000, true, ""},
		{"duration absent from row", "openai.gpt-6.1-sol", base(func(t *Tokens) { t.CacheWrite5m, t.CacheWrite1h = p(1), p(0) }), 0, false, "cache-duration-not-in-catalog"},
		{"zero count of absent duration is fine", "openai.gpt-6.1-sol", base(func(t *Tokens) { t.CacheWrite5m, t.CacheWrite1h = p(0), p(0) }), 0, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := cat.Price(Request{Model: tc.model, At: after, HasTime: true, Tokens: tc.tok})
			if tc.reason != "" {
				if r.Priced || r.Reason != tc.reason {
					t.Fatalf("%+v", r)
				}
				return
			}
			if !r.Priced || r.CostPico != tc.want || r.DurationInferred != tc.inferred {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestLongContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		tok  Tokens
		want int64
		long bool
	}{
		{"at threshold", Tokens{Input: p(100000), Output: p(1000), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}, 100000*100_000 + 1000*500_000, false},
		{"over threshold", Tokens{Input: p(100001), Output: p(1000), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}, 5 * (100001*100_000 + 1000*500_000), true},
		{"cache counts toward the prompt and every class is multiplied", Tokens{Input: p(1), Output: p(1), CacheRead: p(50000), CacheWrite5m: p(30000), CacheWrite1h: p(20000)}, 5 * (100_000 + 500_000 + 50000*10_000 + 30000*125_000 + 20000*200_000), true},
		{"unsplit writes count toward the prompt", Tokens{Input: p(1), Output: p(0), CacheRead: p(0), CacheWriteUnsplit: p(100000)}, 5 * (100_000 + 100000*125_000), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := cat.Price(Request{Model: "claude-haiku-5-5", At: after, HasTime: true, Tokens: tc.tok})
			if !r.Priced || r.CostPico != tc.want || r.LongContext != tc.long {
				t.Fatalf("%+v want %d", r, tc.want)
			}
		})
	}
	// Existing engine row with non-uniform multipliers.
	r := cat.Price(Request{Model: "openai.gpt-6.1-sol", At: after, HasTime: true, Tokens: Tokens{Input: p(272001), Output: p(10), CacheRead: p(0), CacheWriteUnsplit: p(0)}})
	if !r.Priced || !r.LongContext || r.CostPico != 272001*4_000_000+10*15_000_000 {
		t.Fatalf("%+v", r)
	}
}

func TestOverflow(t *testing.T) {
	for _, tc := range []Tokens{
		{Input: p(0), Output: p(math.MaxInt64 / 2), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(math.MaxInt64), Output: p(math.MaxInt64), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)},
		{Input: p(math.MaxInt64), Output: p(0), CacheRead: p(1), CacheWriteUnsplit: p(0)},
	} {
		r := cat.Price(Request{Model: "claude-fable-5-2", At: after, HasTime: true, Tokens: tc})
		if r.Priced || r.Reason != "cost-out-of-range" {
			t.Errorf("%+v", r)
		}
	}
}

func TestScenario(t *testing.T) {
	tok := Tokens{Input: p(1e6), Output: p(0), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	r := cat.Scenario("claude-fable-5-2", after, tok)
	if !r.Priced || r.CostPico != 8_000_000_000_000 || r.RouteAssumed || r.Route != "global" {
		t.Fatalf("%+v", r)
	}
	r = cat.Scenario("us.anthropic.claude-fable-5-2", after, tok)
	if !r.Priced || r.CostPico != 8_000_000_000_000 || r.Route != "global" {
		t.Fatalf("route must be global: %+v", r)
	}
	if r := cat.Scenario("nope", after, tok); r.Priced || r.Reason != "model-not-in-catalog" {
		t.Fatalf("%+v", r)
	}
	tok.Output = nil
	if r := cat.Scenario("claude-fable-5-2", after, tok); r.Reason != "missing-token-count" {
		t.Fatalf("%+v", r)
	}
	before := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	cr := Tokens{Input: p(0), Output: p(0), CacheRead: p(1e6), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	if r := cat.Scenario("claude-sonnet-5-5", before, cr); !r.Priced || r.CostPico != 200_000_000_000 {
		t.Fatalf("%+v", r)
	}
}

func TestNewerInFamily(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"claude-sonnet-4-5", "claude-sonnet-5-5", true},
		{"claude-sonnet-4-5-20250929", "claude-sonnet-5-5", true},
		{"anthropic.claude-sonnet-4-5", "claude-sonnet-5-5", true},
		{"global.anthropic.claude-sonnet-4-5-20250929-v1:0", "claude-sonnet-5-5", true},
		{"claude-sonnet-5-5[1m]", "", false},
		{"claude-sonnet-5-5", "", false},
		{"claude-haiku-4-5", "claude-haiku-5-5", true},
		{"claude-sonnet-5", "claude-sonnet-5-5", true},
		{"openai.gpt-6.1-sol", "", false},
		{"claude-zeta-1", "", false},
		{"", "", false},
	} {
		got, ok := cat.NewerInFamily(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%q: got %q %v", tc.in, got, ok)
		}
	}
	multi, err := Load([]byte(catalogJSON("1000000", entry("anthropic.claude-sonnet-5-5", "1")+","+entry("anthropic.claude-sonnet-5-7", "1")+","+entry("anthropic.claude-sonnet-5-6", "1")+","+entry("anthropic.claude-haiku-9", "1"))))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := multi.NewerInFamily("claude-sonnet-4-5"); got != "claude-sonnet-5-7" || !ok {
		t.Errorf("greatest: %q %v", got, ok)
	}
}

func TestFormatUSD(t *testing.T) {
	for in, want := range map[int64]string{
		0:                   "0",
		1:                   "0.000000000001",
		10683205800000:      "10.6832058",
		1_000_000_000_000:   "1",
		1_500_000_000_000:   "1.5",
		-1:                  "-0.000000000001",
		-10683205800000:     "-10.6832058",
		math.MaxInt64:       "9223372.036854775807",
		math.MinInt64:       "-9223372.036854775808",
		100_000_000_000:     "0.1",
		123_456_789_012_345: "123.456789012345",
	} {
		if got := FormatUSD(in); got != want {
			t.Errorf("%d: got %q want %q", in, got, want)
		}
	}
}

func entry(model, input string) string {
	return fmt.Sprintf(`{"model":%q,"route":"global","tier":"standard","effective_from":null,"input":%q,"output":"1","cache_read":"1","cache_write":{"5m":"1"},"long_context_threshold":null,"rate_id":"x"}`, model, input)
}

func catalogJSON(per, entries string) string {
	return fmt.Sprintf(`{"revision":"r","per_tokens":%s,"entries":[%s]}`, per, entries)
}

func TestLoadRejects(t *testing.T) {
	long := func(thr, mult string) string {
		return fmt.Sprintf(`{"model":"m","route":"global","tier":"standard","input":"1","output":"1","cache_read":"1","cache_write":{"5m":"1"},"long_context_threshold":%s,"long_multipliers":{"input":%q}}`, thr, mult)
	}
	for _, tc := range []struct{ name, json string }{
		{"seven decimals", catalogJSON("1000000", entry("m", "0.0000001"))},
		{"negative", catalogJSON("1000000", entry("m", "-1"))},
		{"not a decimal", catalogJSON("1000000", entry("m", "1e3"))},
		{"fraction", catalogJSON("1000000", entry("m", "1/2"))},
		{"per_tokens not power of ten", catalogJSON("2000000", entry("m", "1"))},
		{"per_tokens zero", catalogJSON("0", entry("m", "1"))},
		{"empty entries", catalogJSON("1000000", "")},
		{"missing revision", `{"per_tokens":1000000,"entries":[` + entry("m", "1") + `]}`},
		{"bad json", `{`},
		{"multiplier non-integer", catalogJSON("1000000", long("100", "0.0000001"))},
		{"multiplier without threshold", catalogJSON("1000000", long("null", "2"))},
		{"unparseable duration", `{"revision":"r","per_tokens":1000000,"entries":[{"model":"m","route":"global","tier":"standard","input":"1","output":"1","cache_read":"1","cache_write":{"soon":"1"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if c, err := Load([]byte(tc.json)); err == nil {
				t.Fatalf("loaded %+v", c)
			}
		})
	}
	// Six decimals per million is exactly one pico-dollar per token, and per_tokens=1 scales accordingly.
	if _, err := Load([]byte(catalogJSON("1000000", entry("m", "0.000001")))); err != nil {
		t.Errorf("six decimals: %v", err)
	}
	c, err := Load([]byte(catalogJSON("1", entry("m", "0.000001"))))
	if err != nil {
		t.Fatal(err)
	}
	r := c.Scenario("m", after, Tokens{Input: p(2), Output: p(0), CacheRead: p(0), CacheWriteUnsplit: p(0)})
	if !r.Priced || r.CostPico != 2_000_000 {
		t.Errorf("%+v", r)
	}
}

func TestAmbiguousAndGapRows(t *testing.T) {
	a := `{"model":"m","route":"global","tier":"standard","effective_from":null,"effective_before":"2026-01-01","input":"1","output":"1","cache_read":"1","cache_write":{"5m":"1"},"rate_id":"a"}`
	b := strings.Replace(strings.Replace(a, `"effective_before":"2026-01-01"`, `"effective_before":null`, 1), `"rate_id":"a"`, `"rate_id":"b"`, 1)
	c, err := Load([]byte(catalogJSON("1000000", a+","+b)))
	if err != nil {
		t.Fatal(err)
	}
	tok := Tokens{Input: p(0), Output: p(0), CacheRead: p(0), CacheWriteUnsplit: p(0)}
	if r := c.Scenario("m", time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC), tok); r.Reason != "effective-rate-ambiguous" {
		t.Errorf("%+v", r)
	}
	c, _ = Load([]byte(catalogJSON("1000000", strings.Replace(a, "null", `"2025-01-01"`, 1))))
	if r := c.Scenario("m", time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC), tok); r.Reason != "effective-rate-unknown" {
		t.Errorf("%+v", r)
	}
}

func TestModelIDSpellings(t *testing.T) {
	tok := Tokens{Input: p(100_000), Output: p(0), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	for _, tc := range []struct {
		id, catalog, route string
		assumed            bool
		cost               int64
	}{
		{"claude-opus-5-5", "anthropic.claude-opus-5-5", "global", true, 400_000_000_000},
		{"gpt-6.1-sol", "openai.gpt-6.1-sol", "global", true, 200_000_000_000},
		{"global.anthropic.claude-opus-5-5", "anthropic.claude-opus-5-5", "global", false, 400_000_000_000},
		{"us.anthropic.claude-opus-4-6-v1", "anthropic.claude-opus-4-6", "us_geo", false, 550_000_000_000},
		{"anthropic.claude-haiku-4-5-20251001-v1:0", "anthropic.claude-haiku-4-5", "global", true, 100_000_000_000},
		{"global.anthropic.claude-haiku-4-5-20251001-v1:0", "anthropic.claude-haiku-4-5", "global", false, 100_000_000_000},
		{"claude-sonnet-4-5-20250929", "anthropic.claude-sonnet-4-5", "global", true, 300_000_000_000},
		{"global.anthropic.claude-sonnet-4-5-20250929-v1:0", "anthropic.claude-sonnet-4-5", "global", false, 300_000_000_000},
		{"global.anthropic.claude-sonnet-5", "anthropic.claude-sonnet-5", "global", false, 200_000_000_000},
		{"claude-opus-5", "anthropic.claude-opus-5", "global", true, 500_000_000_000},
		{"claude-opus-4-8", "anthropic.claude-opus-4-8", "global", true, 500_000_000_000},
		{"us.anthropic.claude-opus-4-7", "anthropic.claude-opus-4-7", "us_geo", false, 550_000_000_000},
		{"claude-opus-4-6[1m]", "anthropic.claude-opus-4-6", "global", true, 500_000_000_000},
		{"us.anthropic.claude-sonnet-4-6", "anthropic.claude-sonnet-4-6", "us_geo", false, 330_000_000_000},
		{"global.openai.gpt-6.1-sol", "openai.gpt-6.1-sol", "global", false, 200_000_000_000},
	} {
		t.Run(tc.id, func(t *testing.T) {
			r := cat.Price(Request{Model: tc.id, At: after, HasTime: true, Tokens: tok})
			if !r.Priced || r.CatalogModel != tc.catalog || r.Route != tc.route || r.RouteAssumed != tc.assumed || r.CostPico != tc.cost {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestVendorPrefixSpellings(t *testing.T) {
	if r := cat.Price(Request{Model: "global.moonshotai.kimi-k9", At: after, HasTime: true, Tokens: million}); r.Priced || r.Reason != "model-not-in-catalog" {
		t.Errorf("unknown vendor model: %+v", r)
	}
	c, err := Load([]byte(catalogJSON("1000000", entry("moonshotai.kimi-k3.1", "2")+","+entry("zai.glm-5.3", "1"))))
	if err != nil {
		t.Fatal(err)
	}
	tok := Tokens{Input: p(1e6), Output: p(0), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	for id, want := range map[string]int64{"global.moonshotai.kimi-k3.1": 2_000_000_000_000, "global.zai.glm-5.3": 1_000_000_000_000} {
		r := c.Price(Request{Model: id, At: after, HasTime: true, Tokens: tok})
		if !r.Priced || r.RouteAssumed || r.Route != "global" || r.CostPico != want {
			t.Errorf("%s: %+v", id, r)
		}
	}
}

func TestUnsplitDurationPreference(t *testing.T) {
	un := Tokens{Input: p(0), Output: p(0), CacheRead: p(0), CacheWriteUnsplit: p(100)}
	for _, tc := range []struct {
		name, model, prefer string
		want                int64
	}{
		{"preferred duration offered", "claude-fable-5-2", "1h", 100 * 16_000_000},
		{"no preference is shortest", "claude-fable-5-2", "", 100 * 10_000_000},
		{"preferred duration absent falls back", "openai.gpt-6.1-sol", "1h", 100 * 2_500_000},
		{"split counts ignore the preference", "claude-opus-4-6", "1h", 100 * 6_250_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := un
			if strings.HasPrefix(tc.name, "split") {
				tok = Tokens{Input: p(0), Output: p(0), CacheRead: p(0), CacheWrite5m: p(100), CacheWrite1h: p(0)}
			}
			r := cat.Price(Request{Model: tc.model, At: after, HasTime: true, Tokens: tok, UnsplitDuration: tc.prefer})
			if !r.Priced || r.CostPico != tc.want || r.DurationInferred == strings.HasPrefix(tc.name, "split") {
				t.Fatalf("%+v want %d", r, tc.want)
			}
			if s := cat.ScenarioWith(tc.model, after, tok, tc.prefer); !s.Priced || s.CostPico != tc.want {
				t.Fatalf("scenario %+v want %d", s, tc.want)
			}
		})
	}
}

func TestGeneratedRows(t *testing.T) {
	// One million tokens of each class: input + output + cache read + 5m write + 1h write.
	for _, tc := range []struct {
		model, wire string
		want        int64
	}{
		{"claude-haiku-4-5", "", 9_350_000_000_000},
		{"claude-haiku-4-5", "us.anthropic.claude-haiku-4-5-20251001-v1:0", 10_285_000_000_000},
		{"claude-sonnet-4-5", "", 28_050_000_000_000},
		{"claude-sonnet-4-6", "us.anthropic.claude-sonnet-4-6", 30_855_000_000_000},
		{"claude-sonnet-5", "", 18_700_000_000_000},
		{"claude-opus-5", "us.anthropic.claude-opus-5", 51_425_000_000_000},
		{"claude-opus-4-8", "", 46_750_000_000_000},
		{"claude-opus-4-7", "", 46_750_000_000_000},
		{"claude-opus-4-6", "us.anthropic.claude-opus-4-6-v1", 51_425_000_000_000},
	} {
		t.Run(tc.model+" "+tc.wire, func(t *testing.T) {
			r := cat.Price(Request{Model: tc.model, WireModel: tc.wire, At: after, HasTime: true, Tokens: million})
			if !r.Priced || r.CostPico != tc.want || r.LongContext || !strings.HasSuffix(r.RateID, ":standard:aws-list-2026-11-09") {
				t.Fatalf("%+v want %d", r, tc.want)
			}
		})
	}
}

func TestBilledRows(t *testing.T) {
	noWrite := Tokens{Input: p(1e6), Output: p(1e6), CacheRead: p(1e6), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	for _, tc := range []struct {
		model, tier string
		tok         Tokens
		want        int64
		reason      string
	}{
		{"global.moonshotai.kimi-k3.1", "flex", noWrite, 12_100_000_000_000, ""},
		{"global.moonshotai.kimi-k3.1", "", noWrite, 0, "tier-not-in-catalog"},
		{"global.zai.glm-5.3", "", noWrite, 7_272_000_000_000, ""},
		{"global.zai.glm-5.3", "", Tokens{Input: p(0), Output: p(0), CacheRead: p(0), CacheWriteUnsplit: p(10)}, 0, "cache-duration-not-in-catalog"},
		{"global.openai.gpt-5.6-terra", "", Tokens{Input: p(1e6), Output: p(1e6), CacheRead: p(1e6), CacheWriteUnsplit: p(1e6)}, 16_700_000_000_000, ""},
	} {
		r := cat.Price(Request{Model: tc.model, Tier: tc.tier, At: after, HasTime: true, Tokens: tc.tok})
		if r.Priced != (tc.reason == "") || r.CostPico != tc.want || r.Reason != tc.reason {
			t.Errorf("%s %q: %+v", tc.model, tc.tier, r)
		}
		if r.Priced && !strings.Contains(r.RateID, ":billed-") {
			t.Errorf("%s: rate id %q does not name the billed source", tc.model, r.RateID)
		}
	}
}

func TestLongContextThresholdsFromTheBill(t *testing.T) {
	prompt := func(n int64) Tokens {
		return Tokens{Input: p(0), Output: p(0), CacheRead: p(n), CacheWriteUnsplit: p(0)}
	}
	for _, tc := range []struct {
		name, model string
		at          time.Time
		tokens      int64
		long        bool
	}{
		{"terra at the threshold", "global.openai.gpt-6.1-terra", after, 272000, false},
		{"terra above it", "global.openai.gpt-6.1-terra", after, 272001, true},
		{"haiku 5.5 above 100k", "global.anthropic.claude-haiku-5-5", after, 100001, true},
		{"sol before the cutover", "global.openai.gpt-6-sol", time.Date(2026, 11, 5, 17, 59, 59, 0, time.UTC), 500000, false},
		{"sol from the cutover", "global.openai.gpt-6-sol", time.Date(2026, 11, 5, 18, 0, 0, 0, time.UTC), 500000, true},
		{"luna before the cutover", "global.openai.gpt-6-luna", time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC), 500000, false},
	} {
		r := cat.Price(Request{Model: tc.model, At: tc.at, HasTime: true, Tokens: prompt(tc.tokens)})
		if !r.Priced || r.LongContext != tc.long {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
}

func TestEffectiveBoundsAreDaysOrInstants(t *testing.T) {
	row := func(id, from, before string) string {
		return `{"model":"m","route":"global","tier":"standard","effective_from":` + from + `,"effective_before":` + before +
			`,"input":"1","output":"1","cache_read":"1","cache_write":{"5m":"1"},"rate_id":"` + id + `"}`
	}
	c, err := Load([]byte(catalogJSON("1000000", row("old", "null", `"2026-11-05T18:00:00Z"`)+","+row("new", `"2026-11-05T18:00:00Z"`, `"2026-11-06"`))))
	if err != nil {
		t.Fatal(err)
	}
	tok := Tokens{Input: p(1), Output: p(0), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(0)}
	for at, want := range map[time.Time]string{
		time.Date(2026, 11, 5, 17, 59, 59, 999e6, time.UTC): "old",
		time.Date(2026, 11, 5, 18, 0, 0, 0, time.UTC):       "new",
		time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC):        "",
	} {
		r := c.Price(Request{Model: "global.m", At: at, HasTime: true, Tokens: tok})
		if r.RateID != want && !(want == "" && r.Reason == "effective-rate-unknown") {
			t.Errorf("%s: %+v want %s", at, r, want)
		}
	}
	if _, err := Load([]byte(catalogJSON("1000000", row("bad", `"Nov 5"`, "null")))); err == nil {
		t.Fatal("an unreadable effective bound loaded")
	}
}

// copilotAt prices tokens at GitHub Copilot's published rates the way the ledger does for a pi response.
func copilotAt(model string, at time.Time, tok Tokens) Result {
	return cat.PriceRoute("copilot", Request{Model: model, At: at, HasTime: true, Tokens: tok, UnsplitDuration: "1h"})
}

func TestCopilotRatesByExactModelID(t *testing.T) {
	small := Tokens{Input: p(1e6), Output: p(1e6), CacheRead: p(1e6), CacheWriteUnsplit: p(1e6)}
	for _, tc := range []struct {
		model string
		at    time.Time
		usd   string // input + output + cache read + cache write, one million tokens each
		long  bool
	}{
		{"claude-opus-5.5", after, "29.2", false},
		{"claude-sonnet-5.5", after, "14.6", false},
		// Haiku 5.5 is five times every rate above 100,000 prompt tokens.
		{"claude-haiku-5.5", after, "3.675", true},
		// GPT models double input, cache read and cache write and take output at 1.5 times above 272,000.
		{"gpt-6.1-sol", after, "24.2", true},
		{"gpt-6-sol", after, "24.4", true},
		{"gpt-6.1-terra", after, "12.1", true},
		{"gpt-6-luna", after, "1.22", true},
		{"gpt-6-astra", after, "122", true},
		{"gpt-5.6-sol", after, "48.8", true},
		// Gemini has no cache-write charge.
		{"gemini-4-hydrogen", after, "9.075", false},
		{"gemini-4-carbon", after, "12.1", false},
		{"gemini-4-carbon", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "24.2", false},
		{"gemini-4-argon", after, "12.1", false},
		{"gemini-3.8-flash", time.Date(2026, 12, 16, 23, 59, 0, 0, time.UTC), "4.575", false},
		{"gpt-6.2-astra", after, "96.8", true},
		{"gemini-4-neon", after, "18.15", false},
		// MAI Code 2 and its Flash are promotional until 2027-05-17, then double; neither has a cache-write charge.
		{"mai-code-2", after, "3.025", false},
		{"mai-code-2", time.Date(2027, 5, 17, 0, 0, 0, 0, time.UTC), "6.05", false},
		{"mai-code-2-flash", after, "0.305", false},
		{"mai-code-2-flash", time.Date(2027, 5, 17, 0, 0, 0, 0, time.UTC), "0.61", false},
	} {
		got := copilotAt(tc.model, tc.at, small)
		if !got.Priced || FormatUSD(got.CostPico) != tc.usd || got.LongContext != tc.long || got.Route != "copilot" ||
			got.RouteAssumed || !got.DurationInferred || got.CatalogModel != tc.model || got.RateID == "" {
			t.Errorf("%s at %s: got %+v (%s USD), want %s USD long=%v", tc.model, tc.at, got, FormatUSD(got.CostPico), tc.usd, tc.long)
		}
	}
	// Below each threshold the base rates apply: 100,000 prompt tokens for Haiku, 272,000 for GPT.
	short := Tokens{Input: p(50_000), Output: p(1000), CacheRead: p(50_000), CacheWriteUnsplit: p(0)}
	if got := copilotAt("claude-haiku-5.5", after, short); !got.Priced || got.LongContext || FormatUSD(got.CostPico) != "0.006" {
		t.Errorf("haiku at 100,000 prompt tokens: %+v %s", got, FormatUSD(got.CostPico))
	}
	if got := copilotAt("gpt-6.1-sol", after, short); !got.Priced || got.LongContext || got.DurationInferred || FormatUSD(got.CostPico) != "0.115" {
		t.Errorf("gpt-6.1-sol short: %+v %s", got, FormatUSD(got.CostPico))
	}
}

// Copilot publishes one cache-write rate per model, so a write that pi recorded with a one-hour lifetime is
// priced at that rate like any other write. Reproduces the live ledger's unpriced Haiku 5.5 response of
// 2026-11-19 (2 input, 47 output, 38,253 one-hour cache-write tokens).
func TestCopilotPricesSplitCacheWritesAtTheOneRate(t *testing.T) {
	got := copilotAt("claude-haiku-5.5", after, Tokens{Input: p(2), Output: p(47), CacheRead: p(0), CacheWrite5m: p(0), CacheWrite1h: p(38253)})
	// 2 x $0.10 + 47 x $0.50 + 38,253 x $0.125, per million.
	if !got.Priced || got.Reason != "" || FormatUSD(got.CostPico) != "0.004805325" || got.LongContext {
		t.Errorf("one-hour write: %+v %s", got, FormatUSD(got.CostPico))
	}
	both := copilotAt("claude-opus-5.5", after, Tokens{Input: p(0), Output: p(0), CacheRead: p(0), CacheWrite5m: p(1e6), CacheWrite1h: p(1e6)})
	if !both.Priced || FormatUSD(both.CostPico) != "10" {
		t.Errorf("both lifetimes: %+v %s", both, FormatUSD(both.CostPico))
	}
	// Bedrock pricing still refuses a lifetime its row does not list.
	if got := cat.PriceRoute("global", Request{Model: "claude-haiku-5.5", At: after, HasTime: true}); got.Priced {
		t.Errorf("provider row priced on a Bedrock route: %+v", got)
	}
}

func TestCopilotUnpricedCases(t *testing.T) {
	tok := Tokens{Input: p(10), Output: p(10), CacheRead: p(10), CacheWriteUnsplit: p(10)}
	for _, tc := range []struct {
		model, reason string
		at            time.Time
	}{
		// The promotional rates end and no later rate is known.
		{"gemini-4-argon", "effective-rate-unknown", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		{"gemini-3.8-flash", "effective-rate-unknown", time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)},
		// Copilot billed by token from 2026-06-01.
		{"claude-opus-5.5", "effective-rate-unknown", time.Date(2026, 5, 31, 23, 59, 0, 0, time.UTC)},
		// Only exact ids match: no Bedrock spelling, prefix or version suffix.
		{"claude-opus-5-5", "model-not-in-catalog", after},
		{"anthropic.claude-opus-5.5", "model-not-in-catalog", after},
		{"global.openai.gpt-6.1-sol", "model-not-in-catalog", after},
		{"gpt-6.1-sol-v1", "model-not-in-catalog", after},
	} {
		got := copilotAt(tc.model, tc.at, tok)
		if got.Priced || got.Reason != tc.reason || got.Route != "copilot" {
			t.Errorf("%s at %s: got %+v, want reason %s", tc.model, tc.at, got, tc.reason)
		}
	}
	if got := cat.PriceRoute("global", Request{Model: "gpt-6.1-sol", At: after, HasTime: true, Tokens: tok}); got.Priced ||
		got.Reason != "model-not-in-catalog" {
		t.Errorf("a provider row on another route priced: %+v", got)
	}
	if got := cat.PriceRoute("copilot", Request{Model: "gpt-6.1-sol", Tokens: tok}); got.Priced || got.Reason != "timestamp-unknown" {
		t.Errorf("undated: %+v", got)
	}
}

// The provider rows take no part in Bedrock pricing: the embedded catalog without them resolves, fingerprints
// and prices Bedrock requests exactly as it does with them, and Price never reaches a provider row.
func TestProviderRowsLeaveBedrockAlone(t *testing.T) {
	raw := map[string]any{}
	if err := json.Unmarshal(bedrockspend.Catalog, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw["provider_entries"].([]any)) == 0 {
		t.Fatal("the embedded catalog has no provider rows")
	}
	delete(raw, "provider_entries")
	b, _ := json.Marshal(raw)
	bare, err := Load(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bare.Fingerprints(), cat.Fingerprints()) || !reflect.DeepEqual(bare.known, cat.known) ||
		!reflect.DeepEqual(bare.families, cat.families) || !reflect.DeepEqual(bare.rows, cat.rows) {
		t.Error("provider rows changed Bedrock rows, model ids, families or fingerprints")
	}
	tok := Tokens{Input: p(10), Output: p(10), CacheRead: p(10), CacheWriteUnsplit: p(10)}
	for _, m := range []string{"claude-opus-5.5", "gpt-6.1-sol", "gemini-4-carbon", "global.gemini-4-carbon", "us.gpt-6-luna",
		"global.anthropic.claude-opus-5-5", "openai.gpt-6.1-sol"} {
		got, want := cat.Price(Request{Model: m, At: after, HasTime: true, Tokens: tok}), bare.Price(Request{Model: m, At: after, HasTime: true, Tokens: tok})
		if got != want || got.Route == "copilot" {
			t.Errorf("%s: %+v, without provider rows %+v", m, got, want)
		}
	}
}

// TestCatalogCopilotDualSourceParity prevents silent $0.00 unpriced Copilot facts whenever
// a new OpenAI GPT-6+ or Claude 5.5 model is added to Bedrock entries without a matching
// github-copilot rate card in provider_entries.
func TestCatalogCopilotDualSourceParity(t *testing.T) {
	var raw struct {
		Entries []struct {
			Model string `json:"model"`
		} `json:"entries"`
		ProviderEntries []struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		} `json:"provider_entries"`
	}
	if err := json.Unmarshal(bedrockspend.Catalog, &raw); err != nil {
		t.Fatal(err)
	}
	// Explicit allowlist for OpenAI/Claude-5.5 Bedrock models genuinely absent from GitHub Copilot.
	bedrockOnly := map[string]bool{}

	copilotModels := map[string]bool{}
	for _, pe := range raw.ProviderEntries {
		if pe.Provider == "github-copilot" {
			copilotModels[pe.Model] = true
		}
	}

	seen := map[string]bool{}
	tok := Tokens{Input: p(1000), Output: p(1000), CacheRead: p(1000), CacheWriteUnsplit: p(1000)}
	for _, e := range raw.Entries {
		if seen[e.Model] || bedrockOnly[e.Model] {
			continue
		}
		seen[e.Model] = true

		var wantCopilot string
		switch {
		case strings.HasPrefix(e.Model, "openai.gpt-6"):
			wantCopilot = strings.TrimPrefix(e.Model, "openai.")
		case strings.HasPrefix(e.Model, "anthropic.claude-") && strings.HasSuffix(e.Model, "-5-5"):
			// Copilot uses dot notation for Claude 5.5 (e.g. claude-opus-5.5).
			base := strings.TrimPrefix(e.Model, "anthropic.")
			wantCopilot = strings.TrimSuffix(base, "-5-5") + "-5.5"
		default:
			continue
		}
		if !copilotModels[wantCopilot] {
			t.Errorf("dual-source model %q is in Bedrock entries but missing github-copilot provider_entry %q in engines/bedrock-spend/catalog.json", e.Model, wantCopilot)
			continue
		}
		got := copilotAt(wantCopilot, after, tok)
		if !got.Priced {
			t.Errorf("github-copilot provider_entry %q failed to price: reason=%q", wantCopilot, got.Reason)
		}
	}
}
