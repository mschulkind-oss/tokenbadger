package spend

import (
	"encoding/json"
	"strings"
	"testing"
)

func pricingEvent(raw, model string) Event {
	var usage map[string]any
	if err := decode(raw, &usage); err != nil {
		panic(err)
	}
	tokens, reasons := normalize(usage, "pi-normalized")
	return Event{Agent: "pi", Provider: ptr("amazon-bedrock"), Model: ptr(model), Tier: ptr("standard"), Timestamp: ptr("2026-10-08T12:00:00+00:00"), Schema: "pi-normalized", RawUsage: usage, Tokens: tokens, Warnings: reasons}
}
func TestPriceFullRequestThresholdRoutesAndConfidence(t *testing.T) {
	c, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	q := ReportQuery{Mode: "as_of_current_rates"}
	cases := []struct{ raw, model, tier, cost string }{
		{`{"input":0,"output":100,"cacheRead":0,"cacheWrite":272000}`, "global.openai.gpt-6.1-sol", "standard", "0.681"},
		{`{"input":0,"output":100,"cacheRead":0,"cacheWrite":272001}`, "global.openai.gpt-6.1-sol", "standard", "1.361505"},
		{`{"input":2,"output":10,"cacheRead":0,"cacheWrite":0}`, "us.openai.gpt-6.1-sol", "standard", "0.0001144"},
		{`{"input":2,"output":10,"cacheRead":0,"cacheWrite":0}`, "global.openai.gpt-6-astra", "ultrafast", "0.00312"},
		{`{"input":2,"output":10,"cacheRead":0,"cacheWrite":0}`, "global.moonshotai.kimi-k3", "flex", "0.000078"},
		{`{"input":0,"output":0,"cacheRead":0,"cacheWrite":100,"cacheWrite1h":40}`, "global.anthropic.claude-opus-5-5", "standard", "0.00062"},
		{`{"input":0,"output":0,"cacheRead":0,"cacheWrite":100,"cacheWrite1h":0}`, "global.openai.gpt-6.1-sol", "standard", "0.00025"},
	}
	for _, tc := range cases {
		e := pricingEvent(tc.raw, tc.model)
		e.Tier = ptr(tc.tier)
		p := PriceEvent(e, c, q)
		if str(p.CostUSD) != tc.cost {
			t.Fatalf("%s %s: cost=%s reasons=%v", tc.model, tc.raw, str(p.CostUSD), p.Reasons)
		}
		if p.RateSource == nil || p.RateID == nil {
			t.Fatal("sourced evidence omitted")
		}
	}
	e := pricingEvent(`{"input":0,"output":0,"cacheRead":1000000,"cacheWrite":0}`, "global.anthropic.claude-sonnet-5-5")
	e.Timestamp = ptr("2026-10-07T12:00:00+00:00")
	p := PriceEvent(e, c, ReportQuery{Mode: "historical"})
	if str(p.CostUSD) != "0.1" || !strings.Contains(encode(p.Notes), "sonnet-cutover-UTC-date-assumption") {
		t.Fatal("Oct7 cutover lost")
	}
	e.Timestamp = ptr("2026-10-06T12:00:00+00:00")
	p = PriceEvent(e, c, ReportQuery{Mode: "historical"})
	if p.CostUSD != nil {
		t.Fatal("unverified old start priced")
	}
	p = PriceEvent(e, c, ReportQuery{Mode: "best_available"})
	if str(p.CostUSD) != "0.2" || !strings.Contains(encode(p.Notes), "effective-start-unverified-list-estimate") {
		t.Fatal("best available old list price/evidence lost")
	}
}
func TestUnknownsKnownSubtotalsAndZeroSplits(t *testing.T) {
	c, _ := loadCatalog(nil)
	q := ReportQuery{Mode: "best_available"}
	e := pricingEvent(`{"input":100,"output":100,"cacheRead":0,"cacheWrite":100}`, "global.anthropic.claude-opus-5-5")
	p := PriceEvent(e, c, q)
	if p.CostUSD != nil || p.KnownCostUSD != "0.0024" || !strings.Contains(encode(p.Reasons), "cache-ttl-unknown") {
		t.Fatal("unknown TTL silently zeroed known components")
	}
	e = pricingEvent(`{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"cacheWrite1h":10}`, "global.openai.gpt-6.1-sol")
	p = PriceEvent(e, c, q)
	if p.Status != "unpriced" || p.CostUSD != nil {
		t.Fatal("inconsistent zero write subtotal zero-priced")
	}
	e = pricingEvent(`{"input":2,"output":10,"cacheRead":0}`, "global.openai.gpt-6.1-sol")
	e.Timestamp = ptr("2026-11-10T12:00:00+00:00")
	p = PriceEvent(e, c, q)
	if p.CostUSD != nil || !strings.Contains(encode(p.Reasons), "context-band-unknown") {
		t.Fatal("missing context priced")
	}
	e = pricingEvent(`{"input":2,"output":10,"cacheRead":0,"cacheWrite":0}`, "claude-opus-5-5")
	e.Provider = nil
	e.Tier = nil
	p = PriceEvent(e, c, q)
	if p.CostUSD != nil || !strings.Contains(encode(p.Reasons), "route-unknown") || !strings.Contains(encode(p.Reasons), "provider-unknown") {
		t.Fatal("missing route/provider inferred")
	}
	q.Assumptions = []Assumption{{Match: map[string]string{"agent": "pi"}, From: "2026-10-01", Before: "2026-11-01", Values: map[string]string{"route": "global", "provider": "amazon-bedrock", "tier": "standard"}}}
	p = PriceEvent(e, c, q)
	if str(p.CostUSD) != "0.000208" {
		t.Fatalf("scoped missing dimensions not applied: %+v", p)
	}
	q.Assumptions[0].Before = "2026-10-08"
	p = PriceEvent(e, c, q)
	if p.CostUSD != nil {
		t.Fatal("assumption before boundary inclusive")
	}
}
func TestUsageSchemasAndProjection(t *testing.T) {
	cases := []struct {
		schema, raw string
		input, read int64
	}{
		{"converse", `{"inputTokens":2,"outputTokens":10,"cacheReadInputTokens":8,"cacheWriteInputTokens":0}`, 2, 8},
		{"responses", `{"input_tokens":10,"output_tokens":2,"input_tokens_details":{"cached_tokens":8}}`, 2, 8},
		{"claude-messages", `{"input_tokens":2,"output_tokens":10,"cache_read_input_tokens":8,"cache_creation_input_tokens":100,"cache_creation":{"ephemeral_5m_input_tokens":60,"ephemeral_1h_input_tokens":40}}`, 2, 8},
	}
	for _, tc := range cases {
		var raw map[string]any
		decode(tc.raw, &raw)
		tokens, reasons := normalize(raw, tc.schema)
		if val(tokens.Input) != tc.input || val(tokens.CacheRead) != tc.read || len(reasons) != 0 {
			t.Fatalf("%s normalization: %+v %v", tc.schema, tokens, reasons)
		}
	}
	raw := map[string]any{"input": json.Number("2"), "accessToken": "NEVER-PERSIST", "provider": map[string]any{"cachedTokens": json.Number("2"), "credential": "NEVER-PERSIST"}, "cacheDetails": []any{map[string]any{"ttl": "30m", "inputTokens": json.Number("3"), "prompt": "NEVER-PERSIST"}}}
	if strings.Contains(encode(safeUsage(raw)), "NEVER-PERSIST") {
		t.Fatal("privacy projection widened")
	}
}

func TestEffectiveWindowSubDayCutover(t *testing.T) {
	c, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ts     string
		cost   string
		rateID string
	}{
		{"2026-11-05T17:59:59Z", "0.6810025", "openai.gpt-6.1-sol:global:standard:no-long-context-before-2026-11-05"},
		{"2026-11-05T18:00:00Z", "1.361505", "openai.gpt-6.1-sol:global:standard:start-unverified"},
		{"2026-11-05T20:00:00Z", "1.361505", "openai.gpt-6.1-sol:global:standard:start-unverified"},
	} {
		e := pricingEvent(`{"input":0,"output":100,"cacheRead":0,"cacheWrite":272001}`, "global.openai.gpt-6.1-sol")
		e.Timestamp = ptr(tc.ts)
		p := PriceEvent(e, c, ReportQuery{Mode: "best_available"})
		if str(p.CostUSD) != tc.cost || str(p.RateID) != tc.rateID {
			t.Fatalf("%s: got cost=%s rateID=%s reasons=%v (want cost=%s rateID=%s)", tc.ts, str(p.CostUSD), str(p.RateID), p.Reasons, tc.cost, tc.rateID)
		}
	}
}

func TestCatalogCheckedOnValidation(t *testing.T) {
	c, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.CheckedOn < "2026-12-21" {
		t.Fatalf("top-level checked_on %q lags catalog revision", c.CheckedOn)
	}

	staleEffective := `{"revision":"test-v1","checked_on":"2026-11-17","per_tokens":1000000,"entries":[{"model":"openai.gpt-6.1-sol","route":"global","tier":"standard","effective_from":"2026-12-01T00:00:00Z","input":"1","output":"2","cache_read":"0.1","cache_write":{"5m":"1.25"}}]}`
	if _, err := loadCatalog([]byte(staleEffective)); err == nil {
		t.Fatal("expected error when top-level checked_on precedes active entry effective_from")
	}

	staleEntryChecked := `{"revision":"test-v1","checked_on":"2026-11-17","per_tokens":1000000,"entries":[{"model":"openai.gpt-6.1-sol","route":"global","tier":"standard","checked_on":"2026-12-18","input":"1","output":"2","cache_read":"0.1","cache_write":{"5m":"1.25"}}]}`
	if _, err := loadCatalog([]byte(staleEntryChecked)); err == nil {
		t.Fatal("expected error when top-level checked_on lags entry checked_on")
	}
}
