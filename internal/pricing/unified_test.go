package pricing

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
)

func TestLoadBedrockCatalogParity(t *testing.T) {
	rawBytes, err := os.ReadFile("../../engines/bedrock-spend/catalog.json")
	if err != nil {
		t.Fatalf("read catalog.json: %v", err)
	}
	var raw rawBedrockCatalog
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		t.Fatalf("unmarshal catalog.json: %v", err)
	}

	loaded, err := LoadBedrockCatalog(nil)
	if err != nil {
		t.Fatalf("LoadBedrockCatalog(nil): %v", err)
	}

	wantLen := len(raw.Entries) + len(raw.ProviderEntries)
	if len(loaded) != wantLen {
		t.Fatalf("loaded %d entries, want %d", len(loaded), wantLen)
	}

	scale := 1_000_000.0 / float64(raw.PerTokens)
	checkRow := func(i int, r rawBedrockRow, got NormalizedRate) {
		t.Helper()
		wantIn, _ := strconv.ParseFloat(r.Input, 64)
		wantOut, _ := strconv.ParseFloat(r.Output, 64)
		wantCR, _ := strconv.ParseFloat(r.CacheRead, 64)
		nearFloat(t, got.ListRates.InputPerM, wantIn*scale, 1e-12, got.ID+" input")
		nearFloat(t, got.ListRates.OutputPerM, wantOut*scale, 1e-12, got.ID+" output")
		nearFloat(t, got.ListRates.CacheReadPerM, wantCR*scale, 1e-12, got.ID+" cache_read")
		if got.Model != r.Model || got.Route != r.Route || got.Tier != r.Tier {
			t.Fatalf("row %d identity mismatch: got (%s,%s,%s) want (%s,%s,%s)",
				i, got.Model, got.Route, got.Tier, r.Model, r.Route, r.Tier)
		}
		if got.EffectiveRates == nil {
			t.Fatalf("row %d (%s) EffectiveRates is nil", i, got.ID)
		}
	}

	for i, r := range raw.Entries {
		if loaded[i].Source != SourceBedrock {
			t.Fatalf("entry %d source = %q, want %q", i, loaded[i].Source, SourceBedrock)
		}
		checkRow(i, r, loaded[i])
	}
	offset := len(raw.Entries)
	for i, r := range raw.ProviderEntries {
		got := loaded[offset+i]
		if r.Provider == "github-copilot" && got.Source != SourceCopilot {
			t.Fatalf("provider entry %d source = %q, want %q", i, got.Source, SourceCopilot)
		}
		checkRow(offset+i, r, got)
	}

	// Verify PPI on a test fixture shape at 2026-11-18 against UnitPPIAnchor.
	cat := NewUnifiedCatalog(loaded...)
	at := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	fixtureShape := WorkloadShape{Input: 144_975_863, Output: 185_265_123, CacheRead: 34_422_402_590, CacheWrite: 1_763_639_214}
	anchor := UnitPPIAnchor()

	wantPPI := []struct {
		model string
		tier  string
		ppi   float64
	}{
		{"openai.gpt-6.1-sol", "standard", 2.0000},
		{"openai.gpt-6.1-terra", "standard", 1.0000},
		{"anthropic.claude-opus-5-5", "standard", 4.0000},
	}
	for _, tc := range wantPPI {
		matches := cat.Lookup(SourceBedrock, tc.model, "global", tc.tier, &at)
		if len(matches) != 1 {
			t.Fatalf("lookup (%s, global, %s) returned %d matches, want 1", tc.model, tc.tier, len(matches))
		}
		cmp, err := matches[0].Compare(fixtureShape, anchor)
		if err != nil {
			t.Fatalf("compare %s: %v", tc.model, err)
		}
		nearFloat(t, cmp.PPI, tc.ppi, 1e-3, tc.model+" fixture PPI")
	}
}

func TestClaudeSubscriptionQuotaWeights(t *testing.T) {
	rates, err := LoadClaudeSubscriptionRates(nil)
	if err != nil {
		t.Fatalf("LoadClaudeSubscriptionRates(nil): %v", err)
	}
	if len(rates) < 4 {
		t.Fatalf("got %d Claude subscription rates, want >= 4", len(rates))
	}

	var opus *NormalizedRate
	for i := range rates {
		if rates[i].Model == "claude-opus-5-5" {
			opus = &rates[i]
			break
		}
	}
	if opus == nil {
		t.Fatal("claude-opus-5-5 not found in embedded subscription rates")
	}
	if opus.Regime != RegimeSubscription || opus.Source != SourceClaudeSubscription {
		t.Fatalf("unexpected regime/source: %s / %s", opus.Regime, opus.Source)
	}
	if opus.Subscription == nil || opus.Subscription.Weekly == nil || opus.Subscription.FiveHour == nil {
		t.Fatalf("missing subscription quota metrics: %+v", opus.Subscription)
	}

	// Verify list-equivalent USD per 1% weekly/5h bar = 1 / percent_per_usd.
	w := opus.Subscription.Weekly
	nearFloat(t, *w.ListUSDPer1PctBar, 1.0/(*w.PercentPerUSD), 1e-12, "weekly USD per 1% bar")
	nearFloat(t, *w.ListUSDPerFullBar, 100.0/(*w.PercentPerUSD), 1e-12, "weekly USD per full bar")
	nearFloat(t, *opus.Subscription.FiveHour.ListUSDPer1PctBar, 1.0/(*opus.Subscription.FiveHour.PercentPerUSD), 1e-12, "5h USD per 1% bar")

	// Verify Opus 5.5 subscription PPI on a test fixture shape.
	fixtureShape := WorkloadShape{Input: 144_975_863, Output: 185_265_123, CacheRead: 34_422_402_590, CacheWrite: 1_763_639_214}
	cmp, err := opus.Compare(fixtureShape, UnitPPIAnchor())
	if err != nil {
		t.Fatalf("opus Compare: %v", err)
	}
	if cmp.PPI <= 0 {
		t.Fatalf("expected positive opus subscription PPI, got %v", cmp.PPI)
	}
	if cmp.WeeklyUSDPer1Pct == nil || cmp.FiveHourUSDPer1Pct == nil || cmp.DiscountFactor == nil {
		t.Fatalf("expected non-nil quota metrics and discount factor: %+v", cmp)
	}

	// Unidentified (nil) weight must never coerce to 0.
	customJSON := `{"generated":"2026-11-20T00:00:00Z","seat_price_usd_per_month":100,"intervals":{"five_hour":1,"seven_day":1},"models":{"claude-test":{"name":"Test","usd_per_million_tokens":{"input":2,"output":10,"cache_read":0.1,"cache_write":2.5,"cache_write_1h":4},"percent_per_usd":{"five_hour":0.5,"seven_day":null}}}}`
	qw, err := quotaweights.Parse([]byte(customJSON))
	if err != nil {
		t.Fatalf("quotaweights.Parse: %v", err)
	}
	customRates, err := LoadClaudeSubscriptionRates(qw)
	if err != nil {
		t.Fatalf("LoadClaudeSubscriptionRates(custom): %v", err)
	}
	if len(customRates) != 1 {
		t.Fatalf("got %d custom rates, want 1", len(customRates))
	}
	if customRates[0].HasEffectiveRates() {
		t.Fatal("nil weekly weight should not produce EffectiveRates")
	}
	if customRates[0].Subscription.Weekly.ListUSDPer1PctBar != nil {
		t.Fatal("nil weekly weight should leave ListUSDPer1PctBar nil")
	}
	if customRates[0].Subscription.FiveHour.ListUSDPer1PctBar == nil {
		t.Fatal("identified five_hour weight should populate ListUSDPer1PctBar")
	}
	if _, err := customRates[0].Compare(fixtureShape, UnitPPIAnchor()); err == nil {
		t.Fatal("Compare on unidentified weekly weight should return an error")
	}
}

func TestUnifiedCatalogCrossSourceComparison(t *testing.T) {
	cat, err := DefaultUnifiedCatalog()
	if err != nil {
		t.Fatalf("DefaultUnifiedCatalog: %v", err)
	}

	// Add an OpenRouter/PPI rate card.
	cwZero := 0.0
	cat.Add(FromPPIRateCard(
		"openrouter:deepseek-v4.1-flash:ionstream-flex",
		SourceOpenRouter,
		"openrouter",
		"deepseek/deepseek-v4.1-flash",
		"ionstream/flex",
		TokenRates{
			InputPerM:      0.08,
			OutputPerM:     0.24,
			CacheReadPerM:  0.0024,
			CacheWritePerM: &cwZero,
		},
	))

	at := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	fixtureShape := WorkloadShape{Input: 5000, Output: 1000, CacheRead: 100000, CacheWrite: 0}
	cmps, err := cat.CompareAll(fixtureShape, UnitPPIAnchor(), &at)
	if err != nil {
		t.Fatalf("CompareAll: %v", err)
	}
	if len(cmps) == 0 {
		t.Fatal("CompareAll returned 0 comparisons")
	}

	seenSources := map[SourceKind]bool{}
	for i, c := range cmps {
		seenSources[c.Source] = true
		if i > 0 && cmps[i-1].PPI > c.PPI {
			t.Fatalf("CompareAll not sorted by PPI ascending at %d: %v > %v", i, cmps[i-1].PPI, c.PPI)
		}
	}
	for _, want := range []SourceKind{SourceBedrock, SourceCopilot, SourceClaudeSubscription, SourceRateCard, SourceOpenRouter} {
		if !seenSources[want] {
			t.Fatalf("missing source %q in unified comparison", want)
		}
	}

	// Time-window filtering: Carbon 4 on Copilot doubles on 2026-12-01.
	beforeDec := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	afterDec := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	cBefore := cat.Lookup(SourceCopilot, "gemini-4-carbon", "copilot", "standard", &beforeDec)
	cAfter := cat.Lookup(SourceCopilot, "gemini-4-carbon", "copilot", "standard", &afterDec)
	if len(cBefore) != 1 || len(cAfter) != 1 {
		t.Fatalf("carbon-4 lookup counts: before=%d after=%d, want 1 each", len(cBefore), len(cAfter))
	}
	nearFloat(t, cBefore[0].ListRates.InputPerM, 2.0, 1e-12, "carbon-4 before 2026-12-01")
	nearFloat(t, cAfter[0].ListRates.InputPerM, 4.0, 1e-12, "carbon-4 after 2026-12-01")

	afterHe := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	he := cat.Lookup(SourceCopilot, "gemini-helium", "copilot", "standard", &afterHe)
	if len(he) != 1 {
		t.Fatalf("gemini-helium lookup count: got %d, want 1", len(he))
	}
	nearFloat(t, he[0].ListRates.InputPerM, 1.5, 1e-12, "gemini-helium input")
	nearFloat(t, he[0].ListRates.OutputPerM, 7.5, 1e-12, "gemini-helium output")
	nearFloat(t, he[0].ListRates.CacheReadPerM, 0.075, 1e-12, "gemini-helium cache_read")
}
