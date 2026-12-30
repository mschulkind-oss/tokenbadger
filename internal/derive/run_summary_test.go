package derive

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func i64p(v int64) *int64     { return &v }
func f64p(v float64) *float64 { return &v }
func strp(v string) *string   { return &v }

func TestBuildRunSummaryZeroObservations(t *testing.T) {
	now := time.Date(2026, 12, 17, 16, 45, 0, 0, time.UTC)
	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	got, err := BuildRunSummary(local.Result{}, RunSummaryOptions{
		Homes:        []string{"/empty"},
		Agent:        "all",
		AsOf:         now,
		GeneratedAt:  now,
		PPIShapeMode: "run",
		PPIAnchor:    pricing.UnitPPIAnchor(),
		Catalog:      cat,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.SchemaVersion != RunSummarySchemaVersion || got.Observations != 0 {
		t.Fatalf("unexpected header: schema=%d obs=%d", got.SchemaVersion, got.Observations)
	}
	if got.ByModel == nil || len(got.ByModel) != 0 {
		t.Fatalf("expected non-nil empty by_model, got %#v", got.ByModel)
	}
	if got.Coverage == nil || got.Warnings == nil {
		t.Fatalf("expected non-nil coverage and warnings slices")
	}
	if got.NullReasons["tokens.input"] != "no_observations" {
		t.Fatalf("want no_observations for tokens.input, got %q", got.NullReasons["tokens.input"])
	}
	if got.NullReasons["cache.cold_drops"] != "no_observations" {
		t.Fatalf("want no_observations for cache.cold_drops, got %q", got.NullReasons["cache.cold_drops"])
	}
	if got.NullReasons["cache.eligible_pairs_under_5m"] != "no_observations" {
		t.Fatalf("want no_observations for cache.eligible_pairs_under_5m, got %q", got.NullReasons["cache.eligible_pairs_under_5m"])
	}
	if got.NullReasons["activity.tool_calls"] != "not_extracted_by_local_scanner" {
		t.Fatalf("want not_extracted_by_local_scanner, got %q", got.NullReasons["activity.tool_calls"])
	}
	if got.NullReasons["pricing.ppi_cost_usd"] != "no_observations" {
		t.Fatalf("want no_observations for pricing.ppi_cost_usd, got %q", got.NullReasons["pricing.ppi_cost_usd"])
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["by_model"].([]any); !ok {
		t.Fatalf("by_model must serialize as [], got %s", raw)
	}
}

func TestBuildRunSummaryParityAndColdDrops(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	t1 := t0.Add(60 * time.Second)
	t2 := t1.Add(60 * time.Second)
	tok := func(in, cr, cw, out int64) local.Tokens {
		tot := in + cr + cw + out
		return local.Tokens{
			Input:      local.Token{Value: i64p(in), Fidelity: "observed"},
			CacheRead:  local.Token{Value: i64p(cr), Fidelity: "observed"},
			CacheWrite: local.Token{Value: i64p(cw), Fidelity: "observed"},
			Output:     local.Token{Value: i64p(out), Fidelity: "observed"},
			Total:      local.Token{Value: i64p(tot), Fidelity: "observed"},
		}
	}
	res := local.Result{
		Observations: []local.Observation{
			{Agent: "claude", Model: "claude-sonnet-4-5", Provider: "openrouter", Grain: "request", Session: "s1", Time: t0, Tokens: tok(2000, 0, 0, 500), ActualUSD: strp("0.01")},
			{Agent: "claude", Model: "claude-sonnet-4-5", Provider: "openrouter", Grain: "request", Session: "s1", Time: t1, Tokens: tok(1000, 4000, 0, 400), ActualUSD: strp("0.02")},
			{Agent: "claude", Model: "claude-sonnet-4-5", Provider: "openrouter", Grain: "request", Session: "s1", Time: t2, Tokens: tok(2000, 0, 0, 300), ActualUSD: strp("0.015")},
			{Agent: "claude", Model: "claude-sonnet-4-5", Provider: "openrouter", Grain: "request", Session: "s1", Time: t2, Disposition: "ambiguous_identity", Tokens: tok(9999, 0, 0, 999)},
		},
		SDKObservations: []local.SDKObservation{
			{Grain: SpeedGrainSDKStream, Model: "claude-sonnet-4-5", Provider: "openrouter", Time: t0, Outcome: "success", CompletedMS: f64p(1200), FirstContentMS: f64p(400)},
			{Grain: SpeedGrainSDKStream, Model: "claude-sonnet-4-5", Provider: "openrouter", Time: t1, Outcome: "success", CompletedMS: f64p(1800), FirstContentMS: f64p(600)},
			{Grain: SpeedGrainSDKStream, Model: "claude-sonnet-4-5", Provider: "openrouter", Time: t1, Outcome: "success", CompletedMS: f64p(1500), FirstContentMS: f64p(500)},
			{Grain: SpeedGrainSDKStream, Model: "claude-sonnet-4-5", Provider: "openrouter", Time: t2, Outcome: "success", CompletedMS: f64p(2000), FirstContentMS: f64p(700)},
			{Grain: SpeedGrainSDKStream, Model: "claude-sonnet-4-5", Provider: "openrouter", Time: t2, Outcome: "success", CompletedMS: f64p(2200), FirstContentMS: f64p(800)},
		},
	}
	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	got, err := BuildRunSummary(res, RunSummaryOptions{
		Agent:        "all",
		AsOf:         t2,
		GeneratedAt:  t2,
		PPIShapeMode: "run",
		PPIAnchor:    pricing.UnitPPIAnchor(),
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Observations != 3 {
		t.Fatalf("want 3 additive observations, got %d", got.Observations)
	}
	wantCache := CacheRate(res, Filter{AsOf: t2})
	if got.Cache.CacheHitPct == nil || *got.Cache.CacheHitPct != *wantCache.Pct {
		t.Fatalf("cache parity mismatch: got=%v want=%v", got.Cache.CacheHitPct, wantCache.Pct)
	}
	if got.Cache.EligiblePairsUnder5m == nil || *got.Cache.EligiblePairsUnder5m != 2 {
		t.Fatalf("want 2 eligible pairs under 5m, got %v", got.Cache.EligiblePairsUnder5m)
	}
	if got.Cache.ColdDrops == nil || *got.Cache.ColdDrops != 1 {
		t.Fatalf("want 1 cold drop, got %v", got.Cache.ColdDrops)
	}
	if got.Activity.WallMS == nil || *got.Activity.WallMS != 120000 {
		t.Fatalf("want wall_ms=120000, got %v", got.Activity.WallMS)
	}
	if got.Activity.TTFTGrain == nil || *got.Activity.TTFTGrain != SpeedGrainSDKStream {
		t.Fatalf("want ttft_grain=%s, got %v", SpeedGrainSDKStream, got.Activity.TTFTGrain)
	}
	wantDecomp, err := BuildTTFTDecomposition(res, Filter{AsOf: t2})
	if err != nil {
		t.Fatal(err)
	}
	wantTTFT := wantDecomp.Grains[0].Rows[0].TTFTMS
	if got.Activity.TTFTMSP50 == nil || wantTTFT.P50 == nil || *got.Activity.TTFTMSP50 != *wantTTFT.P50 {
		t.Fatalf("want ttft_ms_p50=%v, got %v", wantTTFT.P50, got.Activity.TTFTMSP50)
	}
	if got.Activity.TTFTMSP90 == nil || wantTTFT.P90 == nil || *got.Activity.TTFTMSP90 != *wantTTFT.P90 {
		t.Fatalf("want ttft_ms_p90=%v, got %v", wantTTFT.P90, got.Activity.TTFTMSP90)
	}
	wantRollup := PriceRollup(res, Filter{AsOf: t2}, nil, nil)
	if wantRollup.Actual == nil || got.Pricing.ActualUSD == nil || math.Abs(*got.Pricing.ActualUSD-*wantRollup.Actual) > 1e-12 {
		t.Fatalf("actual_usd parity mismatch: got=%v want=%v", got.Pricing.ActualUSD, wantRollup.Actual)
	}
	if _, present := got.NullReasons["tokens.input"]; present {
		t.Fatalf("present field tokens.input must not appear in null_reasons")
	}
	if got.NullReasons["tokens.reasoning"] != "no_units_with_field" {
		t.Fatalf("want no_units_with_field for tokens.reasoning, got %q", got.NullReasons["tokens.reasoning"])
	}
}

func TestBuildRunSummaryAgentAgyFiltering(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	res := local.Result{
		Observations: []local.Observation{
			{
				Agent:            "gemini",
				SourceKind:       "gemini_antigravity_brain",
				Model:            "gemini-2.5-pro",
				Provider:         "google",
				Grain:            "session",
				Time:             t0,
				MeteredResponses: i64p(4),
				Tokens: local.Tokens{
					Input:  local.Token{Value: i64p(1000), Fidelity: "observed"},
					Output: local.Token{Value: i64p(200), Fidelity: "observed"},
					Total:  local.Token{Value: i64p(1200), Fidelity: "observed"},
				},
			},
			{
				Agent:      "gemini",
				SourceKind: "gemini_cli_chat",
				Model:      "gemini-2.5-flash",
				Provider:   "google",
				Grain:      "request",
				Time:       t0,
				Tokens: local.Tokens{
					Input:  local.Token{Value: i64p(5000), Fidelity: "observed"},
					Output: local.Token{Value: i64p(1000), Fidelity: "observed"},
					Total:  local.Token{Value: i64p(6000), Fidelity: "observed"},
				},
			},
		},
	}
	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	got, err := BuildRunSummary(res, RunSummaryOptions{
		Agent:        "agy",
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "none",
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Observations != 1 {
		t.Fatalf("want 1 agy observation, got %d", got.Observations)
	}
	if got.Tokens.Input == nil || *got.Tokens.Input != 1000 {
		t.Fatalf("want input=1000, got %v", got.Tokens.Input)
	}
	if got.Activity.Turns == nil || *got.Activity.Turns != 4 {
		t.Fatalf("want turns=4 from MeteredResponses, got %v", got.Activity.Turns)
	}
	if got.NullReasons["pricing.ppi_cost_usd"] != "ppi_disabled" {
		t.Fatalf("want ppi_disabled, got %q", got.NullReasons["pricing.ppi_cost_usd"])
	}
}

func TestBuildRunSummarySessionTurnsAndWallTimeFallback(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		t.Fatal(err)
	}

	// Steps fallback + Performance.TurnMS fallback.
	resSteps := local.Result{
		Observations: []local.Observation{
			{
				Agent:       "gemini",
				SourceKind:  "gemini_antigravity_brain",
				Model:       "gemini-2.5-pro",
				Provider:    "google",
				Grain:       "session",
				Time:        t0,
				Steps:       i64p(7),
				Performance: &local.Performance{TurnMS: f64p(4321.6)},
				Tokens: local.Tokens{
					Input: local.Token{Value: i64p(500), Fidelity: "observed"},
				},
			},
		},
	}
	got, err := BuildRunSummary(resSteps, RunSummaryOptions{
		Agent:        "all",
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "none",
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Activity.Turns == nil || *got.Activity.Turns != 7 {
		t.Fatalf("want turns=7 from Steps, got %v", got.Activity.Turns)
	}
	if got.Activity.WallMS == nil || *got.Activity.WallMS != 4322 {
		t.Fatalf("want wall_ms=4322 from TurnMS, got %v", got.Activity.WallMS)
	}
	if got.Cache.ColdDrops != nil || got.NullReasons["cache.cold_drops"] != "no_eligible_pairs_under_5m" {
		t.Fatalf("want null cold_drops with no_eligible_pairs_under_5m, got val=%v reason=%q", got.Cache.ColdDrops, got.NullReasons["cache.cold_drops"])
	}

	// Session grain missing both MeteredResponses and Steps -> null turns.
	resMissing := local.Result{
		Observations: []local.Observation{
			{
				Agent:    "gemini",
				Model:    "gemini-2.5-pro",
				Provider: "google",
				Grain:    "session",
				Time:     t0,
				Tokens:   local.Tokens{Input: local.Token{Value: i64p(500), Fidelity: "observed"}},
			},
		},
	}
	gotMissing, err := BuildRunSummary(resMissing, RunSummaryOptions{
		Agent:        "all",
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "none",
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotMissing.Activity.Turns != nil || gotMissing.NullReasons["activity.turns"] != "session_grain_turn_count_unavailable" {
		t.Fatalf("want null turns with session_grain_turn_count_unavailable, got val=%v reason=%q", gotMissing.Activity.Turns, gotMissing.NullReasons["activity.turns"])
	}
	if gotMissing.Activity.WallMS != nil || gotMissing.NullReasons["activity.wall_ms"] != "insufficient_timestamps" {
		t.Fatalf("want null wall_ms with insufficient_timestamps, got val=%v reason=%q", gotMissing.Activity.WallMS, gotMissing.NullReasons["activity.wall_ms"])
	}
}

func TestBuildRunSummaryPPIShapeModesAndSorting(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	cat := pricing.NewUnifiedCatalog(
		pricing.FromPPIRateCard("r-a", pricing.SourceRateCard, "anthropic", "model-a", "anthropic", pricing.TokenRates{
			InputPerM:     3.0,
			OutputPerM:    15.0,
			CacheReadPerM: 0.3,
		}),
		pricing.FromPPIRateCard("r-b", pricing.SourceRateCard, "openai", "model-b", "openai", pricing.TokenRates{
			InputPerM:     2.0,
			OutputPerM:    8.0,
			CacheReadPerM: 0.5,
		}),
	)
	tok := func(in, out int64) local.Tokens {
		tot := in + out
		return local.Tokens{
			Input:  local.Token{Value: i64p(in), Fidelity: "observed"},
			Output: local.Token{Value: i64p(out), Fidelity: "observed"},
			Total:  local.Token{Value: i64p(tot), Fidelity: "observed"},
		}
	}
	shape := pricing.WorkloadShape{Input: 100000, Output: 20000, CacheRead: 500000, CacheWrite: 0}

	// Single-model shape_file -> top-level copies single model's PPI.
	singleRes := local.Result{
		Observations: []local.Observation{
			{Agent: "claude", Model: "model-a", Provider: "anthropic", Grain: "request", Time: t0, Tokens: tok(1000, 200)},
		},
	}
	gotSingle, err := BuildRunSummary(singleRes, RunSummaryOptions{
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "shape_file",
		PPIShape:     &shape,
		PPIAnchor:    pricing.UnitPPIAnchor(),
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotSingle.Pricing.PPICostUSD == nil || gotSingle.ByModel[0].PPICostUSD == nil || *gotSingle.Pricing.PPICostUSD != *gotSingle.ByModel[0].PPICostUSD {
		t.Fatalf("single-model shape_file should copy model PPI to top-level: top=%v model=%v", gotSingle.Pricing.PPICostUSD, gotSingle.ByModel[0].PPICostUSD)
	}

	// Multi-model shape_file -> top-level null with multi_model_shape_file_ambiguity, sorted by_model.
	multiRes := local.Result{
		Observations: []local.Observation{
			{Agent: "codex", Model: "model-b", Provider: "openai", Grain: "request", Time: t0, Tokens: tok(1000, 200)},
			{Agent: "claude", Model: "model-a", Provider: "anthropic", Grain: "request", Time: t0, Tokens: tok(1000, 200)},
		},
	}
	gotMulti, err := BuildRunSummary(multiRes, RunSummaryOptions{
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "shape_file",
		PPIShape:     &shape,
		PPIAnchor:    pricing.UnitPPIAnchor(),
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gotMulti.ByModel) != 2 || gotMulti.ByModel[0].Model != "model-a" || gotMulti.ByModel[1].Model != "model-b" {
		t.Fatalf("by_model not sorted by (model, provider, agent): %#v", gotMulti.ByModel)
	}
	if gotMulti.Pricing.PPICostUSD != nil || gotMulti.NullReasons["pricing.ppi_cost_usd"] != "multi_model_shape_file_ambiguity" {
		t.Fatalf("want multi_model_shape_file_ambiguity, got val=%v reason=%q", gotMulti.Pricing.PPICostUSD, gotMulti.NullReasons["pricing.ppi_cost_usd"])
	}
	if gotMulti.ByModel[0].PPIIndex == nil || gotMulti.ByModel[1].PPIIndex == nil {
		t.Fatalf("expected per-model PPI under multi-model shape_file")
	}

	// Unpriced model in --ppi-shape run nulls top-level PPI.
	unpricedRes := local.Result{
		Observations: []local.Observation{
			{Agent: "claude", Model: "model-a", Provider: "anthropic", Grain: "request", Time: t0, Tokens: tok(1000, 200)},
			{Agent: "codex", Model: "unknown-model", Provider: "openai", Grain: "request", Time: t0, Tokens: tok(1000, 200)},
		},
	}
	gotUnpriced, err := BuildRunSummary(unpricedRes, RunSummaryOptions{
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "run",
		PPIAnchor:    pricing.UnitPPIAnchor(),
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotUnpriced.Pricing.PPICostUSD != nil || gotUnpriced.NullReasons["pricing.ppi_cost_usd"] != "unpriced_model_in_run" {
		t.Fatalf("want unpriced_model_in_run, got val=%v reason=%q", gotUnpriced.Pricing.PPICostUSD, gotUnpriced.NullReasons["pricing.ppi_cost_usd"])
	}
	if gotUnpriced.ByModel[0].PPICostUSD == nil {
		t.Fatalf("priced model-a should still report its own ppi_cost_usd")
	}
	if gotUnpriced.ByModel[1].PPICostUSD != nil || gotUnpriced.ByModel[1].NullReasons["pricing.ppi_cost_usd"] != "rate_unknown" {
		t.Fatalf("unpriced model should report rate_unknown, got val=%v reason=%q", gotUnpriced.ByModel[1].PPICostUSD, gotUnpriced.ByModel[1].NullReasons["pricing.ppi_cost_usd"])
	}
}

func TestBuildRunSummaryMixedGrainPriceRollup(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	res := local.Result{
		Observations: []local.Observation{
			{Agent: "claude", Model: "claude-sonnet-4-5", Provider: "anthropic", Grain: "request", Time: t0, Tokens: local.Tokens{Input: local.Token{Value: i64p(100), Fidelity: "observed"}}},
			{Agent: "gemini", Model: "gemini-2.5-pro", Provider: "google", Grain: "session", Time: t0, Steps: i64p(2), Tokens: local.Tokens{Input: local.Token{Value: i64p(200), Fidelity: "observed"}}},
		},
	}
	got, err := BuildRunSummary(res, RunSummaryOptions{
		AsOf:         t0,
		GeneratedAt:  t0,
		PPIShapeMode: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Pricing.ActualUSD != nil || got.NullReasons["pricing.actual_usd"] != "mixed_grains_not_pooled" {
		t.Fatalf("want mixed_grains_not_pooled, got val=%v reason=%q", got.Pricing.ActualUSD, got.NullReasons["pricing.actual_usd"])
	}
}

func TestBuildRunSummary_AgentScopeDoesNotLeakTTFT(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	piTTFT := 100.0
	piDur := int64(500)
	claudeTTFT := 900.0
	claudeDur := int64(1500)
	res := local.Result{
		Observations: []local.Observation{
			{
				IdentityKey: "pi-1", Disposition: "included", Agent: "pi", Model: "claude-sonnet-4-5", Provider: "anthropic",
				Grain: "tokstats", Time: t0,
				Tokens:   local.Tokens{Input: local.Token{Value: i64p(100), Fidelity: "observed"}},
				TokStats: &local.TokStats{FirstDeltaMS: &piTTFT, DurationMS: &piDur},
			},
			{
				IdentityKey: "cl-1", Disposition: "included", Agent: "claude", Model: "claude-sonnet-4-5", Provider: "anthropic",
				Grain: "tokstats", Time: t0,
				Tokens:   local.Tokens{Input: local.Token{Value: i64p(100), Fidelity: "observed"}},
				TokStats: &local.TokStats{FirstDeltaMS: &claudeTTFT, DurationMS: &claudeDur},
			},
		},
	}
	got, err := BuildRunSummary(res, RunSummaryOptions{
		AsOf:         t0,
		GeneratedAt:  t0,
		Agent:        "claude",
		PPIShapeMode: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Activity.TTFTMSP50 == nil || *got.Activity.TTFTMSP50 != 900.0 {
		t.Fatalf("claude TTFTMSP50 = %v, want 900 (pi sample leaked)", got.Activity.TTFTMSP50)
	}
}

func TestCountColdDropsUnder5m_SkipsNilCacheRead(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	rows := []local.Observation{
		{Session: "s1", Time: t0, Tokens: local.Tokens{Input: local.Token{Value: i64p(1000)}, CacheRead: local.Token{Value: i64p(500)}}},
		{Session: "s1", Time: t0.Add(60 * time.Second), Tokens: local.Tokens{Input: local.Token{Value: i64p(1000)}}},
	}
	drops, eligible := countColdDropsUnder5m(rows)
	if drops != 0 || eligible != 0 {
		t.Fatalf("countColdDropsUnder5m with nil CacheRead = (%d, %d), want (0, 0)", drops, eligible)
	}
}
