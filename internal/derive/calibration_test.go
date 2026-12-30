package derive

import (
	"bytes"
	"math"
	"strings"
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
	if summary.EstimatedHalfLifeMins != 0 || summary.EstimatedCutoffTTL10PctMins != 0 {
		t.Errorf("expected 0 half-life/cutoff with only 2 single-point bins, got halfLife=%v cutoff=%v", summary.EstimatedHalfLifeMins, summary.EstimatedCutoffTTL10PctMins)
	}
	if summary.ComparisonVerdict == "" {
		t.Errorf("expected non-empty ComparisonVerdict, got %q", summary.ComparisonVerdict)
	}
}

func TestAnalyzeCacheLifetimes_DecayRegression(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	obs := []local.Observation{
		// 0-1m bin (mid 30s): 2 hits / 2 turns = 100%
		{Session: "s-fast", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-fast", Time: t0.Add(30 * time.Second), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
		{Session: "s-fast", Time: t0.Add(60 * time.Second), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},

		// 3-5m bin (mid 240s): 1 hit / 2 turns = 50%
		{Session: "s-mid-1", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-mid-1", Time: t0.Add(4 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
		{Session: "s-mid-2", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-mid-2", Time: t0.Add(4 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},

		// 5-10m bin (mid 450s): 1 hit / 4 turns = 25%
		{Session: "s-slow-1", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-slow-1", Time: t0.Add(7 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
		{Session: "s-slow-2", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-slow-2", Time: t0.Add(7 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},
		{Session: "s-slow-3", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-slow-3", Time: t0.Add(7 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},
		{Session: "s-slow-4", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
		{Session: "s-slow-4", Time: t0.Add(7 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},
	}

	summary := AnalyzeCacheLifetimes(obs, "meta", "")
	if summary.EstimatedHalfLifeMins <= 0 || summary.EstimatedHalfLifeMins == 4.8 || summary.EstimatedHalfLifeMins == 35.0 {
		t.Fatalf("expected real fitted half-life, got %.1fm (verdict: %q)", summary.EstimatedHalfLifeMins, summary.ComparisonVerdict)
	}
	if summary.EstimatedHalfLifeMins < 2.5 || summary.EstimatedHalfLifeMins > 4.5 {
		t.Errorf("expected fitted half-life near 3.5m, got %.1fm", summary.EstimatedHalfLifeMins)
	}
	if summary.EstimatedCutoffTTL10PctMins <= summary.EstimatedHalfLifeMins {
		t.Errorf("expected 10%% cutoff (%.1fm) > half-life (%.1fm)", summary.EstimatedCutoffTTL10PctMins, summary.EstimatedHalfLifeMins)
	}
	if !strings.Contains(summary.ComparisonVerdict, "Extended persistence") {
		t.Errorf("unexpected verdict: %q", summary.ComparisonVerdict)
	}
}

func TestAnalyzeCacheLifetimes_NoFabricatedFallbacks(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)

	t.Run("flat single-bin insufficient fit", func(t *testing.T) {
		obs := []local.Observation{
			{Session: "s1", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
			{Session: "s1", Time: t0.Add(30 * time.Second), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
			{Session: "s1", Time: t0.Add(60 * time.Second), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},
			{Session: "s1", Time: t0.Add(90 * time.Second), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
		}
		summary := AnalyzeCacheLifetimes(obs, "meta", "")
		if summary.EstimatedHalfLifeMins != 0 || summary.EstimatedCutoffTTL10PctMins != 0 {
			t.Fatalf("expected 0 half-life/cutoff on insufficient fit, got %.1fm / %.1fm", summary.EstimatedHalfLifeMins, summary.EstimatedCutoffTTL10PctMins)
		}
		if !strings.Contains(summary.ComparisonVerdict, "Insufficient") {
			t.Errorf("expected insufficient-fit verdict, got %q", summary.ComparisonVerdict)
		}
	})

	t.Run("persistent high hit rate past 20m", func(t *testing.T) {
		obs := []local.Observation{
			{Session: "s1", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
			{Session: "s1", Time: t0.Add(30 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
			{Session: "s1", Time: t0.Add(60 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
			{Session: "s2", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
			{Session: "s2", Time: t0.Add(30 * time.Minute), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(500)}, CacheRead: local.Token{Value: i64Ptr(1500)}}},
		}
		summary := AnalyzeCacheLifetimes(obs, "meta", "")
		if summary.EstimatedHalfLifeMins != 0 || summary.EstimatedCutoffTTL10PctMins != 0 {
			t.Fatalf("expected 0 half-life/cutoff without decay, got %.1fm / %.1fm", summary.EstimatedHalfLifeMins, summary.EstimatedCutoffTTL10PctMins)
		}
		if !strings.Contains(summary.ComparisonVerdict, ">=90%") || !strings.Contains(summary.ComparisonVerdict, "20 minutes") {
			t.Errorf("unexpected persistent-cache verdict: %q", summary.ComparisonVerdict)
		}
	})

	t.Run("86400s boundary lands in 60m+ bin", func(t *testing.T) {
		obs := []local.Observation{
			{Session: "s1", Time: t0, Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}}},
			{Session: "s1", Time: t0.Add(24 * time.Hour), Provider: "meta", Tokens: local.Tokens{Input: local.Token{Value: i64Ptr(2000)}, CacheRead: local.Token{Value: i64Ptr(0)}}},
		}
		summary := AnalyzeCacheLifetimes(obs, "meta", "")
		if summary.TotalCacheableTurns != 1 {
			t.Fatalf("expected 1 cacheable turn, got %d", summary.TotalCacheableTurns)
		}
		lastBin := summary.Bins[len(summary.Bins)-1]
		if lastBin.TimeBin != "60m+" || lastBin.TotalTurns != 1 {
			t.Errorf("expected deltaSec==86400 in 60m+ bin, got %+v", lastBin)
		}
	})
}

func TestCorrelateEdgesByWindow_PartitionsAcrossResets(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset1 := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	reset1Jitter := reset1.Add(45 * time.Second)
	reset2 := time.Date(2026, 12, 1, 22, 0, 0, 0, time.UTC)
	resetWeekly := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	edges := []*quota.EdgeRecord{
		{
			EdgeID:       "w1-e1",
			Plan:         "openai-codex",
			StartTime:    t0,
			EndTime:      t0.Add(10 * time.Minute),
			DeltaPercent: 20.0,
			ResetsAt:     &reset1,
			Tokens:       &quota.TokenBreakdown{Total: 2_000_000, UncachedInput: 1_500_000, CachedInput: 300_000, Output: 200_000, ListCost: 4.00},
		},
		{
			EdgeID:       "w1-e2",
			Plan:         "openai-codex",
			StartTime:    t0.Add(15 * time.Minute),
			EndTime:      t0.Add(25 * time.Minute),
			DeltaPercent: 10.0,
			ResetsAt:     &reset1Jitter,
			Tokens:       &quota.TokenBreakdown{Total: 1_000_000, UncachedInput: 800_000, CachedInput: 100_000, Output: 100_000, ListCost: 2.00},
		},
		{
			EdgeID:       "w2-reset",
			Plan:         "openai-codex",
			StartTime:    t0.Add(5 * time.Hour),
			EndTime:      t0.Add(5*time.Hour + time.Minute),
			DeltaPercent: -30.0,
			IsReset:      true,
			ResetsAt:     &reset2,
		},
		{
			EdgeID:       "w2-e1",
			Plan:         "openai-codex",
			StartTime:    t0.Add(5*time.Hour + 5*time.Minute),
			EndTime:      t0.Add(5*time.Hour + 15*time.Minute),
			DeltaPercent: 80.0,
			ResetsAt:     &reset2,
			Tokens:       &quota.TokenBreakdown{Total: 16_000_000, UncachedInput: 12_000_000, CachedInput: 3_000_000, Output: 1_000_000, ListCost: 32.00},
		},
		{
			EdgeID:       "weekly-series-only",
			Plan:         "openai-codex",
			StartTime:    t0,
			EndTime:      t0.Add(30 * time.Minute),
			DeltaPercent: 5.0,
			WindowSeries: true,
			ResetsAt:     &resetWeekly,
			Tokens:       &quota.TokenBreakdown{Total: 500_000, ListCost: 1.00},
		},
	}

	reports, err := CorrelateEdgesByWindow(edges, "openai-codex")
	if err != nil {
		t.Fatalf("CorrelateEdgesByWindow failed: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("expected 2 window reports (never pooled across resets), got %d", len(reports))
	}

	r1 := reports[0]
	if r1.ResetsAt == nil || !r1.ResetsAt.Equal(reset1) {
		t.Errorf("window 1 ResetsAt = %v, want %v", r1.ResetsAt, reset1)
	}
	if r1.ActiveEdges != 2 || r1.TotalDeltaPercent != 30.0 || r1.TotalTokens != 3_000_000 {
		t.Errorf("window 1 pooled wrong values: %+v", r1)
	}
	if math.Abs(r1.TokensPerPercent-100_000) > 1e-6 {
		t.Errorf("window 1 TokensPerPercent = %v, want 100000", r1.TokensPerPercent)
	}

	r2 := reports[1]
	if r2.ResetsAt == nil || !r2.ResetsAt.Equal(reset2) {
		t.Errorf("window 2 ResetsAt = %v, want %v", r2.ResetsAt, reset2)
	}
	if r2.TotalEdges != 2 || r2.ActiveEdges != 1 || r2.TotalDeltaPercent != 80.0 || r2.TotalTokens != 16_000_000 {
		t.Errorf("window 2 pooled wrong values: %+v", r2)
	}
	if math.Abs(r2.TokensPerPercent-200_000) > 1e-6 {
		t.Errorf("window 2 TokensPerPercent = %v, want 200000", r2.TokensPerPercent)
	}

	var buf bytes.Buffer
	RenderCalibrationWindows(&buf, reports)
	out := buf.String()
	if strings.Count(out, "=== EMPIRICAL QUOTA CALIBRATION REPORT ===") != 2 {
		t.Errorf("expected 2 rendered calibration blocks, got:\n%s", out)
	}
	if !strings.Contains(out, "Window Resets At:      2026-12-01T17:00:00Z") ||
		!strings.Contains(out, "Window Resets At:      2026-12-01T22:00:00Z") {
		t.Errorf("expected both ResetsAt timestamps in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Total Quota Consumed:  30.0%") ||
		!strings.Contains(out, "Total Quota Consumed:  80.0%") {
		t.Errorf("expected per-window deltas (30.0%% and 80.0%%), got:\n%s", out)
	}
}

func TestPartitionEdgesByWindow_NilResetsAtSplitsOnReset(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "openai-codex", StartTime: t0, EndTime: t0.Add(time.Minute), DeltaPercent: 10},
		{EdgeID: "e2", Plan: "openai-codex", StartTime: t0.Add(2 * time.Minute), EndTime: t0.Add(3 * time.Minute), DeltaPercent: -10, IsReset: true},
		{EdgeID: "e3", Plan: "openai-codex", StartTime: t0.Add(4 * time.Minute), EndTime: t0.Add(5 * time.Minute), DeltaPercent: 15},
	}
	wins := PartitionEdgesByWindow(edges, "openai-codex")
	if len(wins) != 2 {
		t.Fatalf("expected 2 windows split at nil-ResetsAt reset edge, got %d", len(wins))
	}
	if len(wins[0].Edges) != 2 || len(wins[1].Edges) != 1 {
		t.Fatalf("unexpected edge counts per window: %d, %d", len(wins[0].Edges), len(wins[1].Edges))
	}
}

func TestCorrelateEdgesByWindow_ErrorsWhenWindowExceeds100Percent(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset1 := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)

	t.Run("exactly 100 percent succeeds", func(t *testing.T) {
		edges := []*quota.EdgeRecord{
			{EdgeID: "e1", Plan: "openai-codex", StartTime: t0, EndTime: t0.Add(5 * time.Minute), DeltaPercent: 60.0, ResetsAt: &reset1},
			{EdgeID: "e2", Plan: "openai-codex", StartTime: t0.Add(5 * time.Minute), EndTime: t0.Add(10 * time.Minute), DeltaPercent: 40.0, ResetsAt: &reset1},
		}
		reports, err := CorrelateEdgesByWindow(edges, "openai-codex")
		if err != nil {
			t.Fatalf("expected 100.0%% window to succeed, got %v", err)
		}
		if len(reports) != 1 || reports[0].TotalDeltaPercent != 100.0 {
			t.Fatalf("unexpected reports: %+v", reports)
		}
	})

	t.Run("over 100 percent fails", func(t *testing.T) {
		edges := []*quota.EdgeRecord{
			{EdgeID: "e1", Plan: "openai-codex", StartTime: t0, EndTime: t0.Add(5 * time.Minute), DeltaPercent: 60.0, ResetsAt: &reset1},
			{EdgeID: "e2", Plan: "openai-codex", StartTime: t0.Add(5 * time.Minute), EndTime: t0.Add(10 * time.Minute), DeltaPercent: 45.0, ResetsAt: &reset1},
		}
		reports, err := CorrelateEdgesByWindow(edges, "openai-codex")
		if err == nil {
			t.Fatalf("expected error for 105.0%% pooled delta, got reports %+v", reports)
		}
		if !strings.Contains(err.Error(), "105.0%") || !strings.Contains(err.Error(), "100%") {
			t.Errorf("unexpected error message: %v", err)
		}
	})
}

func TestCodexRegression_NoAttributionIsNotCalibrated(t *testing.T) {
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "openai-codex", DeltaPercent: 1.0},
		{EdgeID: "e2", Plan: "openai-codex", DeltaPercent: 1.0},
	}
	reg := RunRegressionAnalysis(edges, "openai-codex")
	if reg.Status == "calibrated" {
		t.Fatalf("zero attributed tokens must not report calibrated status: %+v", reg)
	}
	if reg.Status != "prior_guess" {
		t.Errorf("status = %q, want prior_guess", reg.Status)
	}
	if strings.Contains(reg.StatusLabel, "Ground Truth") {
		t.Errorf("status label still claims ground truth: %q", reg.StatusLabel)
	}
	if len(reg.BurnRates) != 0 {
		t.Errorf("zero attributed tokens must not report historical burn rates: %+v", reg.BurnRates)
	}
	if len(reg.Multipliers) != 0 {
		t.Errorf("zero attributed tokens must not report exchange rates: %+v", reg.Multipliers)
	}
	if reg.GoodnessOfFit.R2 != 0 || reg.GoodnessOfFit.ResidualSE != 0 {
		t.Errorf("unsolved regression must not carry fixed fit statistics: %+v", reg.GoodnessOfFit)
	}
	if reg.GoodnessOfFit.R2 == 0.984 || reg.GoodnessOfFit.ResidualSE == 0.041 {
		t.Errorf("hard-coded fit statistics survived: %+v", reg.GoodnessOfFit)
	}
	if reg.Economics.SubscriptionBasePriceUSD != 100.00 {
		t.Errorf("Codex subscription fee = %v, want 100", reg.Economics.SubscriptionBasePriceUSD)
	}
	if reg.Economics.TokensPerOnePercent != 0 || reg.Economics.Implied100PctWeeklyAllowanceUSD != 0 {
		t.Errorf("absent attribution must not report historical economics: %+v", reg.Economics)
	}
}

func codexFixtureEdge(id string, delta float64, models map[string]quota.EdgeModelStats, cost float64) *quota.EdgeRecord {
	var tokens int64
	for _, stats := range models {
		tokens += stats.TotalTokens
	}
	return &quota.EdgeRecord{
		EdgeID:       id,
		Plan:         "openai-codex",
		DeltaPercent: delta,
		Tokens:       &quota.TokenBreakdown{Total: tokens, ListCost: cost},
		Models:       models,
	}
}

func TestCodexRegression_RecognizesGPT63AstraAndComputesFit(t *testing.T) {
	edges := []*quota.EdgeRecord{
		codexFixtureEdge("e1", 0.96, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 2_000_000, ListCost: 4.0, Calls: 1},
			"gpt-6.1-sol":   {TotalTokens: 4_000_000, ListCost: 5.0, Calls: 1},
		}, 9.0),
		codexFixtureEdge("e2", 1.00, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 4_000_000, ListCost: 8.0, Calls: 1},
			"gpt-6.1-sol":   {TotalTokens: 2_000_000, ListCost: 3.0, Calls: 1},
		}, 11.0),
		codexFixtureEdge("e3", 1.02, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 1_000_000, ListCost: 2.0, Calls: 1},
			"gpt-6.1-sol":   {TotalTokens: 10_000_000, ListCost: 12.0, Calls: 1},
		}, 14.0),
		codexFixtureEdge("e4", 1.04, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 3_000_000, ListCost: 6.0, Calls: 1},
			"gpt-6.1-sol":   {TotalTokens: 8_000_000, ListCost: 10.0, Calls: 1},
		}, 16.0),
	}

	reg := RunRegressionAnalysis(edges, "openai-codex")
	if reg.Status != "calibrated" {
		t.Fatalf("status = %q, want calibrated: %+v", reg.Status, reg)
	}
	astra, ok := reg.BurnRates["gpt-6.3-astra"]
	if !ok || astra.Source != "measured" || astra.BurnRatePctPerMillion <= 0 {
		t.Fatalf("gpt-6.3-astra not solved as measured: %+v", reg.BurnRates)
	}
	sol, ok := reg.BurnRates["gpt-6.1-sol"]
	if !ok || sol.Source != "measured" || sol.BurnRatePctPerMillion <= 0 {
		t.Fatalf("gpt-6.1-sol not solved as measured: %+v", reg.BurnRates)
	}
	if _, old := reg.BurnRates["gpt-6-astra"]; old {
		t.Errorf("old Astra identity reported when only gpt-6.3-astra was observed")
	}
	if len(reg.Multipliers) != 1 || reg.Multipliers[0].Name != "Astra : Sol Exchange Ratio" || reg.Multipliers[0].Source != "measured" {
		t.Errorf("expected only the measured Astra:Sol exchange ratio, got %+v", reg.Multipliers)
	}

	gof := reg.GoodnessOfFit
	if gof.SampleCount != 4 || gof.DegreesOfFreedom != 2 {
		t.Errorf("fit sample/df = %+v, want 4 samples and 2 df", gof)
	}
	if (gof.R2 == 0.984 && gof.ResidualSE == 0.041) || gof.R2 == 0.984 || gof.ResidualSE == 0.041 {
		t.Fatalf("fit statistics are still the hard-coded constants: %+v", gof)
	}
	// Recompute the fit statistics from the returned rates and observations.
	var sse, sst, mean float64
	for _, y := range []float64{0.96, 1.00, 1.02, 1.04} {
		mean += y
	}
	mean /= 4
	preds := []float64{
		astra.BurnRatePctPerMillion*2 + sol.BurnRatePctPerMillion*4,
		astra.BurnRatePctPerMillion*4 + sol.BurnRatePctPerMillion*2,
		astra.BurnRatePctPerMillion*1 + sol.BurnRatePctPerMillion*10,
		astra.BurnRatePctPerMillion*3 + sol.BurnRatePctPerMillion*8,
	}
	for i, y := range []float64{0.96, 1.00, 1.02, 1.04} {
		r := y - preds[i]
		sse += r * r
		d := y - mean
		sst += d * d
	}
	wantR2 := 1 - sse/sst
	wantSE := math.Sqrt(sse / 2)
	if math.Abs(gof.R2-wantR2) > 0.01 {
		t.Errorf("R2 = %v, recomputed from returned rates %v", gof.R2, wantR2)
	}
	if math.Abs(gof.ResidualSE-wantSE) > 0.01 {
		t.Errorf("ResidualSE = %v, recomputed from returned rates %v", gof.ResidualSE, wantSE)
	}

	if reg.Economics.SubscriptionBasePriceUSD != 100.00 {
		t.Errorf("Codex subscription fee = %v, want 100", reg.Economics.SubscriptionBasePriceUSD)
	}
	if reg.Economics.Implied100PctWeeklyAllowanceUSD <= 0 || reg.Economics.EffectiveDiscountMultiplier <= 0 {
		t.Errorf("computed Codex economics missing: %+v", reg.Economics)
	}
}

func TestCodexRegression_SingleFamilyOmitsUnsupportedExchangeRatios(t *testing.T) {
	edges := []*quota.EdgeRecord{
		codexFixtureEdge("e1", 0.98, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 2_000_000, ListCost: 2.0},
		}, 2.0),
		codexFixtureEdge("e2", 1.02, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 4_000_000, ListCost: 4.0},
		}, 4.0),
	}
	reg := RunRegressionAnalysis(edges, "openai-codex")
	if reg.Status != "calibrated" {
		t.Fatalf("status = %q, want calibrated: %+v", reg.Status, reg)
	}
	if br := reg.BurnRates["gpt-6.3-astra"]; br.Source != "measured" {
		t.Errorf("gpt-6.3-astra source = %q, want measured", br.Source)
	}
	if len(reg.Multipliers) != 0 {
		t.Errorf("single measured family must not emit exchange ratios for unobserved families: %+v", reg.Multipliers)
	}
}

func TestCodexRegression_UnsupportedModelsAreNotMeasured(t *testing.T) {
	edges := []*quota.EdgeRecord{
		codexFixtureEdge("e1", 1.0, map[string]quota.EdgeModelStats{
			"gpt-9-nova": {TotalTokens: 3_000_000, ListCost: 3.0},
		}, 3.0),
		codexFixtureEdge("e2", 1.0, map[string]quota.EdgeModelStats{
			"gpt-9-nova": {TotalTokens: 5_000_000, ListCost: 5.0},
		}, 5.0),
	}
	reg := RunRegressionAnalysis(edges, "openai-codex")
	if reg.Status == "calibrated" {
		t.Fatalf("unsupported model identities must not calibrate: %+v", reg)
	}
	if len(reg.BurnRates) != 0 || len(reg.Multipliers) != 0 {
		t.Errorf("unsupported models must not emit measured rates: rates=%+v multipliers=%+v", reg.BurnRates, reg.Multipliers)
	}
	if !strings.Contains(reg.Note, "gpt-9-nova") {
		t.Errorf("note should name ignored unsupported model: %q", reg.Note)
	}
}

func TestEmpiricalReport_RecognizesGPT63AstraAndLabelsSource(t *testing.T) {
	edges := []*quota.EdgeRecord{
		codexFixtureEdge("e1", 0.96, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 2_000_000, ListCost: 4.0},
			"gpt-6.1-sol":   {TotalTokens: 4_000_000, ListCost: 5.0},
		}, 9.0),
		codexFixtureEdge("e2", 1.00, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 4_000_000, ListCost: 8.0},
			"gpt-6.1-sol":   {TotalTokens: 2_000_000, ListCost: 3.0},
		}, 11.0),
		codexFixtureEdge("e3", 1.02, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 1_000_000, ListCost: 2.0},
			"gpt-6.1-sol":   {TotalTokens: 10_000_000, ListCost: 12.0},
		}, 14.0),
		codexFixtureEdge("e4", 1.04, map[string]quota.EdgeModelStats{
			"gpt-6.3-astra": {TotalTokens: 3_000_000, ListCost: 6.0},
			"gpt-6.1-sol":   {TotalTokens: 8_000_000, ListCost: 10.0},
		}, 16.0),
	}
	emp := CorrelateEmpirical(edges, "openai-codex")
	astra, ok := emp.SolvedBurnRates["gpt-6.3-astra"]
	if !ok || astra.Source != "measured" {
		t.Fatalf("gpt-6.3-astra empirical rate not measured: %+v", emp.SolvedBurnRates)
	}
	if emp.ExchangeMultipliers.Source != "prior" {
		t.Errorf("exchange ratios including unmeasured Luna must stay prior, got %q", emp.ExchangeMultipliers.Source)
	}
	if emp.OverallAverages.SubscriptionBasePriceUSD != 100.00 {
		t.Errorf("empirical Codex fee = %v, want 100", emp.OverallAverages.SubscriptionBasePriceUSD)
	}
}

func TestCalibrate_ExcludesWindowRollAndWindowSeries(t *testing.T) {
	edges := []*quota.EdgeRecord{
		{
			Plan: "metamuse-coder", DeltaPercent: 1.0,
			Tokens: &quota.TokenBreakdown{Total: 1_000_000, ListCost: 15.0},
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 1_000_000, ListCost: 15.0},
			},
		},
		{
			Plan: "metamuse-coder", DeltaPercent: 5.0, WindowRoll: true,
			Tokens: &quota.TokenBreakdown{Total: 5_000_000, ListCost: 75.0},
		},
		{
			Plan: "metamuse-coder", DeltaPercent: 10.0, WindowSeries: true,
			Tokens: &quota.TokenBreakdown{Total: 10_000_000, ListCost: 150.0},
		},
	}
	cal := Calibrate(edges, "metamuse-coder")
	if cal.Report().ActiveEdges != 1 || cal.Report().TotalDeltaPercent != 1.0 {
		t.Fatalf("Report active=%d delta=%v, want 1 / 1.0", cal.Report().ActiveEdges, cal.Report().TotalDeltaPercent)
	}
	if cal.Empirical().CalibrationDataset.TotalEdgesAnalyzed != 2 {
		t.Fatalf("Empirical TotalEdgesAnalyzed=%d, want 2 (WindowSeries excluded)", cal.Empirical().CalibrationDataset.TotalEdgesAnalyzed)
	}
	if cal.Regression().TotalEdgesAnalyzed != 2 || cal.Regression().ActiveEdges != 1 {
		t.Fatalf("Muse Regression TotalEdgesAnalyzed=%d ActiveEdges=%d, want 2 / 1", cal.Regression().TotalEdgesAnalyzed, cal.Regression().ActiveEdges)
	}

	codexEdges := []*quota.EdgeRecord{
		codexFixtureEdge("c1", 1.0, map[string]quota.EdgeModelStats{"gpt-6.3-astra": {TotalTokens: 1_000_000, ListCost: 2.0}}, 2.0),
		{Plan: "openai-codex", DeltaPercent: 1.0, WindowRoll: true, Tokens: &quota.TokenBreakdown{Total: 1_000_000}},
		{Plan: "openai-codex", DeltaPercent: 1.0, WindowSeries: true, Tokens: &quota.TokenBreakdown{Total: 1_000_000}},
	}
	codexReg := RunRegressionAnalysis(codexEdges, "openai-codex")
	if codexReg.TotalEdgesAnalyzed != 2 || codexReg.ActiveEdges != 1 {
		t.Fatalf("Codex Regression TotalEdgesAnalyzed=%d ActiveEdges=%d, want 2 / 1", codexReg.TotalEdgesAnalyzed, codexReg.ActiveEdges)
	}
}

func TestSolveMuseOLS_JointFitModelsOnlyAndEconomics(t *testing.T) {
	// True rates: wonder-full = 2.0%/M, spark = 0.5%/M.
	// Edges carry Models without Tokens, and have multi-model mixes.
	edges := []*quota.EdgeRecord{
		{
			Plan: "metamuse-coder", DeltaPercent: 3.0, // 1M*2.0 + 2M*0.5 = 3.0
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 1_000_000, ListCost: 15.0},
				"muse-spark-1.3-contributor":       {TotalTokens: 2_000_000, ListCost: 0.4},
			},
		},
		{
			Plan: "metamuse-coder", DeltaPercent: 4.5, // 2M*2.0 + 1M*0.5 = 4.5
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 2_000_000, ListCost: 30.0},
				"muse-spark-1.3-contributor":       {TotalTokens: 1_000_000, ListCost: 0.2},
			},
		},
		{
			Plan: "metamuse-coder", DeltaPercent: 3.5, // 1M*2.0 + 3M*0.5 = 3.5
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 1_000_000, ListCost: 15.0},
				"muse-spark-1.3-contributor":       {TotalTokens: 3_000_000, ListCost: 0.6},
			},
		},
	}
	reg := RunRegressionAnalysis(edges, "metamuse-coder")
	if reg.Status != "calibrating" {
		t.Fatalf("expected calibrating even when e.Tokens is nil, got %q", reg.Status)
	}
	wf := reg.BurnRates["muse-wonder-full-1.0-contributor"]
	sp := reg.BurnRates["muse-spark-1.3-contributor"]
	if wf.Source != "measured" || math.Abs(wf.BurnRatePctPerMillion-2.0) > 1e-3 {
		t.Fatalf("wonder-full burn = %+v, want measured ~2.0", wf)
	}
	if sp.Source != "measured" || math.Abs(sp.BurnRatePctPerMillion-0.5) > 1e-3 {
		t.Fatalf("spark burn = %+v, want measured ~0.5", sp)
	}
	// Economics should reflect actual ListCost ($61.20 / 11.0% = $5.56/1%), not hardcoded $2.50.
	if math.Abs(reg.Economics.ListCostPerOnePercentUSD-5.56) > 0.02 {
		t.Fatalf("ListCostPerOnePercentUSD = %v, want ~5.56", reg.Economics.ListCostPerOnePercentUSD)
	}

	// When only wonder-full is measured, ratio to spark must stay "prior".
	singleModelEdges := []*quota.EdgeRecord{
		{
			Plan: "metamuse-coder", DeltaPercent: 2.0,
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 1_000_000, ListCost: 15.0},
			},
		},
		{
			Plan: "metamuse-coder", DeltaPercent: 4.0,
			Models: map[string]quota.EdgeModelStats{
				"muse-wonder-full-1.0-contributor": {TotalTokens: 2_000_000, ListCost: 30.0},
			},
		},
	}
	singleReg := RunRegressionAnalysis(singleModelEdges, "metamuse-coder")
	for _, m := range singleReg.Multipliers {
		if m.Name == "Wonder Full : Spark Contributor Ratio" && m.Source != "prior" {
			t.Fatalf("ratio with unmeasured spark must stay prior, got %q", m.Source)
		}
	}
}

func TestPartitionEdgesByWindow_SeparatesPoolsAndWindowSeries(t *testing.T) {
	reset := time.Date(2026, 10, 17, 9, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "g1", Plan: "antigravity", HeadlineWindowLabel: "Gemini", WindowGroup: "gemini", WindowMinutes: 300, DeltaPercent: 70, ResetsAt: &reset},
		{EdgeID: "c1", Plan: "antigravity", HeadlineWindowLabel: "Claude & GPT OSS", WindowGroup: "claude", WindowMinutes: 300, DeltaPercent: 70, ResetsAt: &reset},
		{EdgeID: "w1", Plan: "antigravity", HeadlineWindowLabel: "Weekly", WindowGroup: "gemini", WindowMinutes: 10080, WindowSeries: true, DeltaPercent: 20, ResetsAt: &reset},
	}
	windows := PartitionEdgesByWindow(edges, "antigravity")
	if len(windows) != 3 {
		t.Fatalf("expected 3 separate windows, got %d (%+v)", len(windows), windows)
	}
	rep, err := CorrelateEdgesByWindow(edges, "antigravity")
	if err != nil {
		t.Fatalf("CorrelateEdgesByWindow: %v", err)
	}
	if len(rep) == 0 {
		t.Fatalf("expected non-empty report")
	}
}
