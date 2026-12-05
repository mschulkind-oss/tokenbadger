package quota

import (
	"math"
	"testing"
	"time"
)

// Token-less metamuse edges must tag every regression value as a prior.
func TestMuseProvenance_TokenLessEdgesAllPrior(t *testing.T) {
	var edges []*EdgeRecord
	for i := 0; i < 10; i++ {
		edges = append(edges, &EdgeRecord{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T05:00:00Z"),
		})
	}
	rep := RunRegressionAnalysis(edges, "metamuse-coder")
	if rep.Status != "prior_guess" {
		t.Fatalf("token-less edges must stay prior_guess, got %q", rep.Status)
	}
	for name, br := range rep.BurnRates {
		if br.Source != "prior" {
			t.Errorf("burn rate %q source = %q, want prior", name, br.Source)
		}
	}
	for _, m := range rep.Multipliers {
		if m.Source != "prior" {
			t.Errorf("multiplier %q source = %q, want prior", m.Name, m.Source)
		}
	}
}

// Muse OLS with real edge tokens measures only the Wonder Full burn rate;
// untouched priors and multipliers keep their prior tag.
func TestMuseProvenance_MeasuredWonderFull(t *testing.T) {
	edges := []*EdgeRecord{
		{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T05:00:00Z"),
			Tokens:       &TokenBreakdown{Total: 5000000},
		},
		{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T06:00:00Z"),
			Tokens:       &TokenBreakdown{Total: 6000000},
		},
	}
	rep := RunRegressionAnalysis(edges, "metamuse-coder")
	if rep.Status != "calibrating" {
		t.Fatalf("token-bearing edges must reach calibrating, got %q", rep.Status)
	}
	if got := rep.BurnRates["muse-wonder-full-1.0-contributor"].Source; got != "measured" {
		t.Errorf("wonder-full source = %q, want measured", got)
	}
	for _, name := range []string{"muse-spark-1.3-contributor", "muse-spark-1.3"} {
		if got := rep.BurnRates[name].Source; got != "prior" {
			t.Errorf("burn rate %q source = %q, want prior", name, got)
		}
	}
	for _, m := range rep.Multipliers {
		if m.Source != "prior" {
			t.Errorf("multiplier %q source = %q, want prior (OLS does not solve multipliers)", m.Name, m.Source)
		}
	}
}

// Edges with model breakdowns solve empirical burn rates for each active model
// and compute measured exchange multipliers, normalizing context window suffixes.
func TestMuseProvenance_SolvedWithModels(t *testing.T) {
	edges := []*EdgeRecord{
		{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T05:00:00Z"),
			Tokens:       &TokenBreakdown{Total: 10000000},
			Models: map[string]EdgeModelStats{
				"muse-spark-1.3-contributor": {
					TotalTokens: 10000000,
					Calls:       50,
				},
			},
		},
		{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T06:00:00Z"),
			Tokens:       &TokenBreakdown{Total: 2000000},
			Models: map[string]EdgeModelStats{
				"muse-wonder-1.0-contributor[200k]": {
					TotalTokens: 2000000,
					Calls:       10,
				},
			},
		},
		{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T07:00:00Z"),
			Tokens:       &TokenBreakdown{Total: 1000000},
			Models: map[string]EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {
					TotalTokens: 1000000,
					Calls:       5,
				},
			},
		},
	}
	rep := RunRegressionAnalysis(edges, "metamuse-coder")
	if rep.Status != "calibrating" {
		t.Fatalf("token-bearing edges must reach calibrating, got %q", rep.Status)
	}
	for _, name := range []string{
		"muse-spark-1.3-contributor",
		"muse-wonder-1.0-contributor",
		"muse-wonder-full-1.0-contributor",
	} {
		br, ok := rep.BurnRates[name]
		if !ok {
			t.Fatalf("burn rate for %q missing", name)
		}
		if br.Source != "measured" {
			t.Errorf("burn rate %q source = %q, want measured", name, br.Source)
		}
		if br.BurnRatePctPerMillion <= 0 {
			t.Errorf("burn rate %q rate = %v, want > 0", name, br.BurnRatePctPerMillion)
		}
	}
	// Non-contributor spark was not in edges, should remain prior
	if got := rep.BurnRates["muse-spark-1.3"].Source; got != "prior" {
		t.Errorf("spark non-contributor source = %q, want prior", got)
	}

	byName := make(map[string]SolvedMultiplier)
	for _, m := range rep.Multipliers {
		byName[m.Name] = m
	}
	if got := byName["Wonder Full : Spark Contributor Ratio"].Source; got != "measured" {
		t.Errorf("Wonder Full : Spark Contributor Ratio source = %q, want measured", got)
	}
	if got := byName["Wonder 1.0 : Spark Contributor Ratio"].Source; got != "measured" {
		t.Errorf("Wonder 1.0 : Spark Contributor Ratio source = %q, want measured", got)
	}
}

// Codex edges without solved model data (no Models maps) must tag every
// value as a prior, even though the report status reads calibrated.
func TestCodexProvenance_UnsolvedAllPrior(t *testing.T) {
	edges := []*EdgeRecord{
		{Plan: "openai-codex", DeltaPercent: 1.0, EndTime: mustParseTime(t, "2026-10-13T05:00:00Z")},
		{Plan: "openai-codex", DeltaPercent: 1.0, EndTime: mustParseTime(t, "2026-10-13T06:00:00Z")},
	}
	rep := RunRegressionAnalysis(edges, "openai-codex")
	for name, br := range rep.BurnRates {
		if br.Source != "prior" {
			t.Errorf("burn rate %q source = %q, want prior", name, br.Source)
		}
	}
	for _, m := range rep.Multipliers {
		if m.Source != "prior" {
			t.Errorf("multiplier %q source = %q, want prior", m.Name, m.Source)
		}
	}
}

// A codex fixture with enough clean per-model edges to run the OLS solver
// must mark exactly the solved weights (and their ratio) as measured.
// Luna keeps its rate-card prior, so every Luna ratio stays prior.
func TestCodexProvenance_SolvedMarksMeasured(t *testing.T) {
	edges := []*EdgeRecord{
		{
			Plan:         "openai-codex",
			DeltaPercent: 1.0,
			Models: map[string]EdgeModelStats{
				"gpt-6-astra": {TotalTokens: 400000},
				"gpt-6.1-sol": {TotalTokens: 14000000},
			},
		},
		{
			Plan:         "openai-codex",
			DeltaPercent: 1.0,
			Models: map[string]EdgeModelStats{
				"gpt-6-astra": {TotalTokens: 800000},
				"gpt-6.1-sol": {TotalTokens: 11000000},
			},
		},
		{
			Plan:         "openai-codex",
			DeltaPercent: 1.0,
			Models: map[string]EdgeModelStats{
				"gpt-6-astra": {TotalTokens: 1200000},
				"gpt-6.1-sol": {TotalTokens: 8000000},
			},
		},
		{
			Plan:         "openai-codex",
			DeltaPercent: 1.0,
			Models: map[string]EdgeModelStats{
				"gpt-6-astra": {TotalTokens: 200000},
				"gpt-6.1-sol": {TotalTokens: 15000000},
			},
		},
	}
	rep := RunRegressionAnalysis(edges, "openai-codex")
	want := map[string]string{
		"gpt-6-astra": "measured",
		"gpt-6.1-sol": "measured",
		"gpt-6-luna":  "prior",
	}
	for name, src := range want {
		if got := rep.BurnRates[name].Source; got != src {
			t.Errorf("burn rate %q source = %q, want %q", name, got, src)
		}
	}
	byName := make(map[string]SolvedMultiplier)
	for _, m := range rep.Multipliers {
		byName[m.Name] = m
	}
	if got := byName["Astra : Sol Exchange Ratio"].Source; got != "measured" {
		t.Errorf("Astra:Sol multiplier source = %q, want measured", got)
	}
	for _, name := range []string{"Sol : Luna Exchange Ratio", "Astra : Luna Exchange Ratio"} {
		if got := byName[name].Source; got != "prior" {
			t.Errorf("multiplier %q source = %q, want prior", name, got)
		}
	}
}

// A synthetic metamuse-coder edge must carry the window's turns grouped by
// model, with entries that sum to the edge-level Tokens breakdown.
func TestCreateEdge_AttachesPerModelSplit(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-13T05:00:00Z")
	t1 := mustParseTime(t, "2026-10-13T05:05:00Z")
	mid := t0.Add(2 * time.Minute)

	sc := &SessionCache{files: map[string]*FileMetadata{}}
	sc.files["s.jsonl"] = &FileMetadata{
		Path: "s.jsonl",
		Turns: []*CachedTurn{
			{Timestamp: mid, Provider: "metamuse", Model: "muse-wonder-full-1.0-contributor", Input: 1000, CacheRead: 200, Output: 300, Reasoning: 50},
			{Timestamp: mid.Add(time.Minute), Provider: "metamuse", Model: "muse-spark-1.3-contributor", Input: 2000, Output: 100},
			{Timestamp: mid.Add(2 * time.Minute), Provider: "metamuse", Model: "muse-spark-1.3-contributor", Input: 500, CacheRead: 4000, Output: 50},
			// Outside the edge window: must be excluded.
			{Timestamp: t0.Add(-time.Hour), Provider: "metamuse", Model: "muse-wonder-full-1.0-contributor", Input: 99999, Output: 99999},
			// Wrong plan: must be excluded.
			{Timestamp: mid, Provider: "openai-codex", Model: "gpt-6-astra", Input: 77777, Output: 77777},
		},
	}

	plan := DefaultPlans()["metamuse-coder"]
	tr := &Tracker{sessionIndex: sc}
	prev := &QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t0, UsedPercent: 40.0}
	curr := &QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t1, UsedPercent: 41.0}
	edge := tr.createEdge(plan, prev, curr, false)

	if len(edge.Models) != 2 {
		t.Fatalf("expected 2 per-model entries, got %d: %v", len(edge.Models), edge.Models)
	}
	wonder := edge.Models["muse-wonder-full-1.0-contributor"]
	if wonder.Calls != 1 || wonder.UncachedInput != 1000 || wonder.CachedInput != 200 ||
		wonder.Output != 300 || wonder.Reasoning != 50 || wonder.TotalTokens != 1500 {
		t.Errorf("unexpected wonder stats: %+v", wonder)
	}
	spark := edge.Models["muse-spark-1.3-contributor"]
	if spark.Calls != 2 || spark.UncachedInput != 2500 || spark.CachedInput != 4000 ||
		spark.Output != 150 || spark.TotalTokens != 6650 {
		t.Errorf("unexpected spark stats: %+v", spark)
	}

	// Per-model entries must reconcile with the edge-level totals.
	if edge.Tokens == nil {
		t.Fatal("expected edge-level Tokens breakdown")
	}
	var sumTotal, sumUncached, sumCached, sumOut int64
	var sumCost float64
	var sumCalls int
	for _, s := range edge.Models {
		sumTotal += s.TotalTokens
		sumUncached += s.UncachedInput
		sumCached += s.CachedInput
		sumOut += s.Output
		sumCost += s.ListCost
		sumCalls += s.Calls
	}
	if sumTotal != edge.Tokens.Total || sumUncached != edge.Tokens.UncachedInput ||
		sumCached != edge.Tokens.CachedInput || sumOut != edge.Tokens.Output || sumCalls != edge.Tokens.Calls {
		t.Errorf("models sum %+v does not match tokens %+v", edge.Models, edge.Tokens)
	}
	if math.Abs(sumCost-edge.Tokens.ListCost) > 1e-9 {
		t.Errorf("models cost sum %f does not match tokens cost %f", sumCost, edge.Tokens.ListCost)
	}

	// Expected list cost uses metamuse-coder default rates (0.20/0.005/0.80).
	wantWonderCost := 1000*0.20/1e6 + 200*0.005/1e6 + 300*0.80/1e6
	if math.Abs(wonder.ListCost-wantWonderCost) > 1e-9 {
		t.Errorf("wonder cost = %f, want %f", wonder.ListCost, wantWonderCost)
	}
}

// Edges with no matching session turns must leave Models unset rather than
// recording an empty map.
func TestCreateEdge_NoMatchingTurnsLeavesModelsUnset(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-13T05:00:00Z")
	t1 := mustParseTime(t, "2026-10-13T05:05:00Z")
	sc := &SessionCache{files: map[string]*FileMetadata{}}
	plan := DefaultPlans()["metamuse-coder"]
	tr := &Tracker{sessionIndex: sc}
	edge := tr.createEdge(plan,
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t0, UsedPercent: 40.0},
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t1, UsedPercent: 41.0}, false)
	if len(edge.Models) != 0 {
		t.Errorf("expected no per-model entries, got %v", edge.Models)
	}
}

// The Muse Code Power Usage plan is $50/mo, and the allowance is measured per
// weekly window, so the discount annualizes the weekly value before dividing.
func TestMuseEconomicsUsesFiftyDollarMonthlyFee(t *testing.T) {
	rep := RunRegressionAnalysis(nil, "metamuse-coder")
	if rep.Economics.SubscriptionBasePriceUSD != 50.00 {
		t.Fatalf("base price = %v, want 50", rep.Economics.SubscriptionBasePriceUSD)
	}
	// prior weekly allowance 250 -> monthly 250*52/12 = 1083.33 -> /50 = 21.67
	if got := rep.Economics.EffectiveDiscountMultiplier; math.Abs(got-21.67) > 0.01 {
		t.Fatalf("discount = %v, want 21.67", got)
	}
}
