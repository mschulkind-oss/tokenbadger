package quota

import (
	"testing"
	"time"
)

func TestCacheAnalysis_WilsonScoreInterval(t *testing.T) {
	low, high := wilsonScoreInterval(50, 100, 1.96)
	if low < 39.0 || low > 41.0 || high < 59.0 || high > 61.0 {
		t.Errorf("expected ~40%%-60%% interval for 50/100, got [%.2f, %.2f]", low, high)
	}

	low0, high0 := wilsonScoreInterval(0, 10, 1.96)
	if low0 != 0.0 || high0 <= 0.0 || high0 > 35.0 {
		t.Errorf("expected [0.0, ~28.0] for 0/10, got [%.2f, %.2f]", low0, high0)
	}
}

func TestCacheAnalysis_SyntheticTurns(t *testing.T) {
	sc := &SessionCache{
		files: make(map[string]*FileMetadata),
	}

	now := time.Now().UTC()
	turns := []*CachedTurn{
		{
			Timestamp: now.Add(-30 * time.Minute),
			Provider:  "meta",
			Model:     "muse-wonder-full-1.0-contributor",
			Input:     5000,
			CacheRead: 0,
		},
		{
			// 30 seconds later -> hit in 0-1m bin
			Timestamp: now.Add(-30 * time.Minute).Add(30 * time.Second),
			Provider:  "meta",
			Model:     "muse-wonder-full-1.0-contributor",
			Input:     200,
			CacheRead: 4800,
		},
		{
			// 4 minutes later (from 29:30 to 25:30 -> 240 seconds in 3-5m bin)
			Timestamp: now.Add(-30 * time.Minute).Add(30 * time.Second).Add(4 * time.Minute),
			Provider:  "meta",
			Model:     "muse-wonder-full-1.0-contributor",
			Input:     300,
			CacheRead: 5000,
		},
		{
			// 7 minutes later (420 seconds in 5-10m bin)
			Timestamp: now.Add(-30 * time.Minute).Add(30 * time.Second).Add(4 * time.Minute).Add(7 * time.Minute),
			Provider:  "meta",
			Model:     "muse-spark-1.3-contributor",
			Input:     6000,
			CacheRead: 0,
		},
	}

	sc.files["dummy.jsonl"] = &FileMetadata{
		Path:  "dummy.jsonl",
		Turns: turns,
	}

	rep := AnalyzeCacheLifetimes(sc, "meta", "")
	if rep == nil {
		t.Fatal("expected non-nil summary")
	}

	if rep.TotalCacheableTurns != 3 {
		t.Errorf("expected 3 cacheable turn pairs, got %d", rep.TotalCacheableTurns)
	}
	if rep.TotalHits != 2 || rep.TotalMisses != 1 {
		t.Errorf("expected 2 hits and 1 miss, got %d hits, %d misses", rep.TotalHits, rep.TotalMisses)
	}

	// Check bins
	bin01 := rep.Bins[0]
	if bin01.TotalTurns != 1 || bin01.CacheHits != 1 {
		t.Errorf("bin 0-1m expected 1 turn with 1 hit, got %+v", bin01)
	}

	bin510 := rep.Bins[3]
	if bin510.TotalTurns != 1 || bin510.CacheMisses != 1 {
		t.Errorf("bin 5-10m expected 1 turn with 1 miss, got %+v", bin510)
	}

	if rep.EstimatedHalfLifeMins <= 0 {
		t.Errorf("expected positive half-life, got %.2f", rep.EstimatedHalfLifeMins)
	}
}

func TestRegressionAnalysis_MusePrior(t *testing.T) {
	// With 0 edges, Muse should return prior_guess status
	rep := RunRegressionAnalysis(nil, "metamuse-coder")
	if rep == nil {
		t.Fatal("expected non-nil report")
	}

	if rep.Status != "prior_guess" {
		t.Errorf("expected status 'prior_guess', got %q", rep.Status)
	}

	wonder, ok := rep.BurnRates["muse-wonder-full-1.0-contributor"]
	if !ok {
		t.Fatal("expected muse-wonder-full-1.0-contributor burn rate")
	}

	if wonder.BurnRatePctPerMillion <= 0 || wonder.StdError <= 0 {
		t.Errorf("expected positive burn rate and standard error, got rate=%.4f se=%.4f", wonder.BurnRatePctPerMillion, wonder.StdError)
	}

	if len(rep.Multipliers) < 2 {
		t.Errorf("expected at least 2 solved multipliers, got %d", len(rep.Multipliers))
	}
}

// Edges recorded without per-edge token totals (no session index at
// record time) must not masquerade as calibrating: the report stays an
// explicit prior even with hundreds of clean edges.
func TestMuseStaysPriorWithoutEdgeTokens(t *testing.T) {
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
	if rep.GoodnessOfFit.CalibrationMode != "Bayesian Prior Guess (Uncalibrated)" {
		t.Fatalf("unexpected calibration mode %q", rep.GoodnessOfFit.CalibrationMode)
	}
}

func TestFilterEdgesByWindow(t *testing.T) {
	mk := func(ts string) *EdgeRecord {
		tm, _ := time.Parse(time.RFC3339, ts)
		return &EdgeRecord{EndTime: tm}
	}
	edges := []*EdgeRecord{
		mk("2026-09-15T12:00:00Z"),
		mk("2026-10-01T00:00:00Z"),
		mk("2026-10-13T05:00:00Z"),
		nil,
		{StartTime: mustParseTime(t, "2026-10-05T00:00:00Z")},
	}
	since := mustParseTime(t, "2026-10-01T00:00:00Z")
	until := mustParseTime(t, "2026-11-01T00:00:00Z")
	got := FilterEdgesByWindow(edges, since, until)
	if len(got) != 3 {
		t.Fatalf("want 3 edges in October window, got %d", len(got))
	}
	if len(FilterEdgesByWindow(edges[:3], time.Time{}, time.Time{})) != 3 {
		t.Fatal("unbounded window must keep all edges")
	}
	if len(FilterEdgesByWindow(edges, mustParseTime(t, "2027-01-01T00:00:00Z"), time.Time{})) != 0 {
		t.Fatal("future window must be empty")
	}
	// End-exclusive: edge exactly at `until` is out.
	if len(FilterEdgesByWindow(edges, since, mustParseTime(t, "2026-10-13T05:00:00Z"))) != 2 {
		t.Fatal("until bound must be exclusive")
	}
}

func mustParseTime(t *testing.T, v string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

// A window_switch edge is a headline-window redefinition, not burn: it must not
// be added to the consumed-% totals that `quota report` / `correlate` print,
// while a genuine in-window rise still is (the control). A WindowRoll keeps its
// prior handling (excluded only when its delta is non-positive).
func TestQuotaConsumptionSumsExcludeWindowSwitch(t *testing.T) {
	genuine := &EdgeRecord{
		Plan: "openai-codex", FromPercent: 40, ToPercent: 50, DeltaPercent: 10,
		Tokens: &TokenBreakdown{Total: 1000000, ListCost: 1.0},
	}
	sw := &EdgeRecord{
		Plan: "openai-codex", FromPercent: 50, ToPercent: 99, DeltaPercent: 49,
		WindowSwitch: true,
	}
	roll := &EdgeRecord{
		Plan: "openai-codex", FromPercent: 99, ToPercent: 5, DeltaPercent: -94,
		WindowRoll: true,
	}
	reset := &EdgeRecord{
		Plan: "openai-codex", FromPercent: 90, ToPercent: 0, DeltaPercent: -90,
		IsReset: true,
	}

	cal := CorrelateEdges([]*EdgeRecord{genuine, sw, roll, reset}, "openai-codex")
	if cal.ActiveEdges != 1 {
		t.Fatalf("only the genuine rise is an active edge, got %d", cal.ActiveEdges)
	}
	if cal.TotalDeltaPercent != 10 {
		t.Fatalf("a window switch must not count as consumed quota, want 10, got %.1f", cal.TotalDeltaPercent)
	}
	if cal.TotalTokens != 1000000 {
		t.Fatalf("switch/reset/roll tokens must not be added, want 1000000, got %d", cal.TotalTokens)
	}

	codex := RunRegressionAnalysis([]*EdgeRecord{genuine, sw}, "openai-codex")
	if codex.TotalDeltaPercent != 10 {
		t.Fatalf("codex regression must exclude the switch delta, want 10, got %.1f", codex.TotalDeltaPercent)
	}

	museGenuine := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 40, ToPercent: 41, DeltaPercent: 1}
	museSwitch := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 41, ToPercent: 99, DeltaPercent: 58, WindowSwitch: true}
	muse := RunRegressionAnalysis([]*EdgeRecord{museGenuine, museSwitch}, "metamuse-coder")
	if muse.TotalDeltaPercent != 1 {
		t.Fatalf("muse regression must exclude the switch delta, want 1, got %.1f", muse.TotalDeltaPercent)
	}
}

func TestRegressionAnalysis_CodexEdges(t *testing.T) {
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
	if rep == nil {
		t.Fatal("expected non-nil report")
	}

	if rep.Status != "calibrated" {
		t.Errorf("expected status 'calibrated', got %q", rep.Status)
	}

	sol, ok := rep.BurnRates["gpt-6.1-sol"]
	if !ok {
		t.Fatal("expected gpt-6.1-sol burn rate")
	}
	if sol.BurnRatePctPerMillion <= 0 || sol.StdError <= 0 {
		t.Errorf("expected positive burn rate and std error for sol, got rate=%.4f se=%.4f", sol.BurnRatePctPerMillion, sol.StdError)
	}
}
