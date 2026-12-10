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
