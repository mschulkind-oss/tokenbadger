package quota

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// TestMuseEdgeCarriesRecordTimeTokens reproduces the record-time attribution
// gap: synthetic Meta Muse turns using the exact provider/model strings seen
// in live Pi sessions (provider "meta", model "muse-spark-1.3-contributor")
// must be attributed to a metamuse-coder edge recorded through a Tracker.
func TestMuseEdgeCarriesRecordTimeTokens(t *testing.T) {
	tmpDir := t.TempDir()
	reg, _ := NewRegistry(filepath.Join(tmpDir, "config.json"))
	reg.SetDurableDir(tmpDir)

	cache, err := NewSessionCache(filepath.Join(tmpDir, "sessions.json"))
	if err != nil {
		t.Fatalf("failed to create session cache: %v", err)
	}

	reset := time.Date(2026, 10, 13, 21, 0, 0, 0, time.UTC)
	mockProber := &MockProber{
		Snapshots: map[string]*QuotaSnapshot{
			"metamuse-coder": {
				Plan:        "metamuse-coder",
				UsedPercent: 12.0,
				ResetsAt:    &reset,
				PlanType:    "mimo-coder",
			},
		},
	}
	tracker, err := NewTracker(reg, mockProber, cache)
	if err != nil {
		t.Fatalf("failed to create tracker: %v", err)
	}

	// Seed tick: establishes the previous snapshot, no edge.
	if edges, err := tracker.Tick(context.Background()); err != nil {
		t.Fatalf("seed tick failed: %v", err)
	} else if len(edges) != 0 {
		t.Fatalf("expected 0 edges on seed tick, got %d", len(edges))
	}

	// Fixture turns land strictly inside the edge window (after the seed
	// snapshot timestamp, before the next probe timestamp) and use the real
	// observed strings: provider "meta" (never the literal "metamuse"),
	// plus alias/case variants the old matcher dropped.
	now := time.Now().UTC()
	fixtures := []*CachedTurn{
		{Timestamp: now, Provider: "meta", Model: "muse-spark-1.3-contributor", Input: 1000, Output: 500, CacheRead: 2000, Reasoning: 100, ID: "turn-1"},
		{Timestamp: now, Provider: "meta", Model: "unknown", Input: 100, Output: 50, ID: "turn-2"},
		{Timestamp: now, Provider: "mimo", Model: "Xiaomi-MIMO-v2-flash", Input: 10, Output: 5, ID: "turn-3"},
		// Negative controls: another plan's traffic and out-of-window turns.
		{Timestamp: now, Provider: "openrouter", Model: "deepseek/deepseek-v4.1-flash:floor", Input: 9999, Output: 9999, ID: "turn-other-plan"},
		{Timestamp: now.Add(-time.Hour), Provider: "meta", Model: "muse-spark-1.3-contributor", Input: 7777, Output: 7777, ID: "turn-stale"},
	}
	for _, turn := range fixtures {
		if !cache.BackfillTurn("fixture-session", turn) {
			t.Fatalf("failed to backfill turn %s", turn.ID)
		}
	}

	mockProber.Snapshots["metamuse-coder"] = &QuotaSnapshot{
		Plan:        "metamuse-coder",
		UsedPercent: 13.0,
		ResetsAt:    &reset,
		PlanType:    "mimo-coder",
	}
	edges, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("edge tick failed: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("expected 1 metamuse edge, got %d", len(edges))
	}
	e := edges[0]
	if e.Tokens == nil {
		t.Fatal("metamuse edge carries no Tokens; record-time attribution missed")
	}
	tb := e.Tokens
	if tb.Calls != 3 {
		t.Errorf("expected 3 attributed calls, got %d", tb.Calls)
	}
	if tb.UncachedInput != 1110 {
		t.Errorf("expected 1110 uncached input, got %d", tb.UncachedInput)
	}
	if tb.Output != 555 {
		t.Errorf("expected 555 output, got %d", tb.Output)
	}
	if want := int64(1110 + 2000 + 555); tb.Total != want {
		t.Errorf("expected total %d, got %d", want, tb.Total)
	}
	if tb.ListCost <= 0 {
		t.Errorf("expected positive list cost, got %f", tb.ListCost)
	}
}

// TestMuseEdgeOmitsTokensWhenCacheEmpty pins the honest-unknown semantic:
// an edge recorded against an unscanned (empty) session index carries nil
// Tokens rather than a zero-valued breakdown, so downstream regression can
// tell "no evidence" apart from "measured zero".
func TestMuseEdgeOmitsTokensWhenCacheEmpty(t *testing.T) {
	tmpDir := t.TempDir()
	reg, _ := NewRegistry(filepath.Join(tmpDir, "config.json"))
	reg.SetDurableDir(tmpDir)

	cache, err := NewSessionCache(filepath.Join(tmpDir, "sessions.json"))
	if err != nil {
		t.Fatalf("failed to create session cache: %v", err)
	}

	mockProber := &MockProber{
		Snapshots: map[string]*QuotaSnapshot{
			"metamuse-coder": {Plan: "metamuse-coder", UsedPercent: 20.0, WindowMinutes: 300},
		},
	}
	tracker, err := NewTracker(reg, mockProber, cache)
	if err != nil {
		t.Fatalf("failed to create tracker: %v", err)
	}
	if _, err := tracker.Tick(context.Background()); err != nil {
		t.Fatalf("seed tick failed: %v", err)
	}

	mockProber.Snapshots["metamuse-coder"] = &QuotaSnapshot{
		Plan: "metamuse-coder", UsedPercent: 21.0, WindowMinutes: 300,
	}
	edges, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("edge tick failed: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("expected 1 edge, got %d", len(edges))
	}
	if edges[0].Tokens != nil {
		t.Errorf("empty cache must yield nil Tokens, got %+v", edges[0].Tokens)
	}
}

// TestMuseProvenanceAllPriorOnTokenlessSolve asserts every burn rate and
// multiplier stays 'prior' when edges carry no per-edge token totals.
func TestMuseProvenanceAllPriorOnTokenlessSolve(t *testing.T) {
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
	for name, b := range rep.BurnRates {
		if b.Source != "prior" {
			t.Errorf("burn %q: expected source prior, got %q", name, b.Source)
		}
	}
	for _, m := range rep.Multipliers {
		if m.Source != "prior" {
			t.Errorf("multiplier %q: expected source prior, got %q", m.Name, m.Source)
		}
	}
}

// TestMuseProvenanceMeasuredOnTokenSolve asserts that a solve over
// token-carrying fixture edges marks exactly the empirically updated
// wonder-full burn 'measured' while untouched priors stay 'prior'.
func TestMuseProvenanceMeasuredOnTokenSolve(t *testing.T) {
	mk := func(total int64) *EdgeRecord {
		return &EdgeRecord{
			Plan:         "metamuse-coder",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T05:00:00Z"),
			Tokens:       &TokenBreakdown{Total: total, Calls: 5},
		}
	}
	rep := RunRegressionAnalysis([]*EdgeRecord{mk(5000000), mk(6000000)}, "metamuse-coder")
	if rep.Status == "prior_guess" {
		t.Fatal("token-carrying edges should leave prior_guess")
	}
	wonder, ok := rep.BurnRates["muse-wonder-full-1.0-contributor"]
	if !ok {
		t.Fatal("missing wonder-full burn rate")
	}
	if wonder.Source != "measured" {
		t.Errorf("wonder-full burn: expected source measured, got %q", wonder.Source)
	}
	for name, b := range rep.BurnRates {
		if name == "muse-wonder-full-1.0-contributor" {
			continue
		}
		if b.Source != "prior" {
			t.Errorf("burn %q: expected source prior, got %q", name, b.Source)
		}
	}
	for _, m := range rep.Multipliers {
		if m.Source != "prior" {
			t.Errorf("multiplier %q: expected source prior, got %q", m.Name, m.Source)
		}
	}
}

// TestCodexProvenanceMeasuredOnOLSSolve asserts the codex OLS path marks
// only the weights solved from this run's edges (Astra, Sol and their
// ratio) 'measured'; the never-solved Luna weight stays 'prior'.
func TestCodexProvenanceMeasuredOnOLSSolve(t *testing.T) {
	mk := func(a, s int64) *EdgeRecord {
		return &EdgeRecord{
			Plan:         "openai-codex",
			DeltaPercent: 1.0,
			EndTime:      mustParseTime(t, "2026-10-13T05:00:00Z"),
			Models: map[string]EdgeModelStats{
				"gpt-6-astra": {TotalTokens: a},
				"gpt-6.1-sol": {TotalTokens: s},
			},
		}
	}
	edges := []*EdgeRecord{
		mk(2000000, 100000),
		mk(100000, 2000000),
		mk(1000000, 1000000),
		mk(3000000, 500000),
	}
	rep := RunRegressionAnalysis(edges, "openai-codex")
	if got := rep.BurnRates["gpt-6-astra"].Source; got != "measured" {
		t.Errorf("astra burn: expected source measured, got %q", got)
	}
	if got := rep.BurnRates["gpt-6.1-sol"].Source; got != "measured" {
		t.Errorf("sol burn: expected source measured, got %q", got)
	}
	if got := rep.BurnRates["gpt-6-luna"].Source; got != "prior" {
		t.Errorf("luna burn: expected source prior, got %q", got)
	}
	for _, m := range rep.Multipliers {
		want := "prior"
		if m.Name == "Astra : Sol Exchange Ratio" {
			want = "measured"
		}
		if m.Source != want {
			t.Errorf("multiplier %q: expected source %s, got %q", m.Name, want, m.Source)
		}
	}
}

// TestCodexProvenanceAllPriorWithoutOLSSolve asserts codex reports stay
// fully 'prior' when too few clean edges exist to solve.
func TestCodexProvenanceAllPriorWithoutOLSSolve(t *testing.T) {
	rep := RunRegressionAnalysis(nil, "openai-codex")
	for name, b := range rep.BurnRates {
		if b.Source != "prior" {
			t.Errorf("burn %q: expected source prior, got %q", name, b.Source)
		}
	}
	for _, m := range rep.Multipliers {
		if m.Source != "prior" {
			t.Errorf("multiplier %q: expected source prior, got %q", m.Name, m.Source)
		}
	}
}
