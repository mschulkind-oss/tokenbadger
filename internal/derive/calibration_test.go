package derive

import (
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestCalibrate_ExcludesGapRecoveryFromAllProjections(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{
			EdgeID:       "burn-1",
			Plan:         "openai-codex",
			StartTime:    t0,
			EndTime:      t0.Add(5 * time.Minute),
			DeltaPercent: 1.0,
			Tokens:       &quota.TokenBreakdown{Total: 1_000_000, UncachedInput: 800_000, Output: 200_000, ListCost: 2.00},
			Models: map[string]quota.EdgeModelStats{
				"gpt-6-astra": {TotalTokens: 1_000_000, ListCost: 2.00, Calls: 1},
			},
		},
		{
			EdgeID:       "gap-1",
			Plan:         "openai-codex",
			StartTime:    t0.Add(10 * time.Minute),
			EndTime:      t0.Add(2 * time.Hour),
			DeltaPercent: 1.0, // even if delta is 1.0%, GapRecovery MUST exclude it
			GapRecovery:  true,
			GapSecs:      6600,
			Tokens:       &quota.TokenBreakdown{Total: 99_000_000, UncachedInput: 99_000_000, ListCost: 99.00},
			Models: map[string]quota.EdgeModelStats{
				"gpt-6-astra": {TotalTokens: 99_000_000, ListCost: 99.00, Calls: 10},
			},
		},
		{
			EdgeID:       "sw-1",
			Plan:         "openai-codex",
			StartTime:    t0.Add(3 * time.Hour),
			EndTime:      t0.Add(3*time.Hour + time.Minute),
			DeltaPercent: 1.0,
			WindowSwitch: true,
			Tokens:       &quota.TokenBreakdown{Total: 50_000_000, ListCost: 50.00},
		},
	}

	cal := Calibrate(edges, "openai-codex")
	rep := cal.Report()
	if rep.ActiveEdges != 1 || rep.TotalTokens != 1_000_000 || rep.TotalDeltaPercent != 1.0 {
		t.Errorf("CalibrationReport leaked gap/switch edge: %+v", rep)
	}

	emp := cal.Empirical()
	if emp.CalibrationDataset.CalibratedSingleStepEdges != 1 || emp.CalibrationDataset.TotalCodexTokens != 1_000_000 {
		t.Errorf("EmpiricalReport leaked gap/switch edge: %+v", emp.CalibrationDataset)
	}

	reg := cal.Regression()
	if reg.ActiveEdges != 1 || reg.TotalTokens != 1_000_000 || reg.TotalDeltaPercent != 1.0 {
		t.Errorf("PlanRegressionReport leaked gap/switch edge: %+v", reg)
	}
}

func TestCalibrate_MusePriorAndOLS(t *testing.T) {
	// Tokenless edges stay prior
	prior := RunRegressionAnalysis(nil, "metamuse-coder")
	if prior.Status != "prior_guess" {
		t.Fatalf("expected prior_guess, got %q", prior.Status)
	}
	if prior.Economics.SubscriptionBasePriceUSD != 50.00 {
		t.Fatalf("base price = %v, want 50", prior.Economics.SubscriptionBasePriceUSD)
	}
	if math.Abs(prior.Economics.EffectiveDiscountMultiplier-21.67) > 0.01 {
		t.Fatalf("discount = %v, want 21.67", prior.Economics.EffectiveDiscountMultiplier)
	}

	// Clean edges with tokens trigger calibrating OLS
	edges := []*quota.EdgeRecord{
		{
			Plan: "metamuse-coder", DeltaPercent: 1.0,
			Tokens: &quota.TokenBreakdown{Total: 1_000_000},
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 1_000_000, Calls: 5},
			},
		},
		{
			Plan: "metamuse-coder", DeltaPercent: 1.0,
			Tokens: &quota.TokenBreakdown{Total: 2_000_000},
			Models: map[string]quota.EdgeModelStats{
				"muse-spark-1.3-contributor": {TotalTokens: 2_000_000, Calls: 10},
			},
		},
	}
	reg := RunRegressionAnalysis(edges, "metamuse-coder")
	if reg.Status != "calibrating" {
		t.Fatalf("expected calibrating, got %q", reg.Status)
	}
	if reg.BurnRates["muse-wonder-full-1.0-contributor"].Source != "measured" {
		t.Errorf("expected measured burn rate for wonder-full, got %+v", reg.BurnRates["muse-wonder-full-1.0-contributor"])
	}
}

func TestAnalyzeCacheLifetimesFromObservations(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	obs := []local.Observation{
		{Session: "s1", Time: t0, Provider: "meta", Model: "muse-spark-1.3", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s1", Time: t0.Add(30 * time.Second), Provider: "meta", Model: "muse-spark-1.3", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
		{Session: "s1", Time: t0.Add(45 * time.Minute), Provider: "meta", Model: "muse-spark-1.3", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},
	}

	summary := AnalyzeCacheLifetimes(obs, "meta", "")
	if summary.TotalCacheableTurns != 2 {
		t.Fatalf("expected 2 cacheable turns, got %d", summary.TotalCacheableTurns)
	}
	if summary.TotalHits != 1 || summary.TotalMisses != 1 {
		t.Errorf("expected 1 hit / 1 miss, got %d / %d", summary.TotalHits, summary.TotalMisses)
	}
}
