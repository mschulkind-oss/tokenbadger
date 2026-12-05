package quota

// Tick-driven coverage for the headline-window pin and its switch suppression.
//
// The unit tests in window_switch_test.go exercise pinHeadlineWindow and
// createEdge directly, so they stay green even when the pin is dropped from
// Tick or the switch suppression is dropped from edge creation. These tests
// drive the real Tick path over a persisted durable dir, so both wirings are
// pinned:
//
//   - removing pinHeadlineWindow(prev, snap) from ingestSnapshot turns the
//     switch-pool assertion and the restart-persistence assertion red;
//   - dropping !windowSwitch from the attribution guard turns the
//     "switch edge carries no tokens" assertion red.
//
// docs/qa/window-switch-pin-gate.md records the red/green mutation transcript.

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// newPinTickTracker builds a Tracker over an explicit durable dir so a second
// Tracker can be constructed over the same dir to prove the pin is persisted
// (state, not process memory). Mirrors debugTestTracker with a caller-owned
// dir.
func newPinTickTracker(t *testing.T, dir string, prober Prober, sc *SessionCache) *Tracker {
	t.Helper()
	reg, err := NewRegistry(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	reg.SetDurableDir(dir)
	tr, err := NewTracker(reg, prober, sc)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	if err := tr.SetDurableDir(dir); err != nil {
		t.Fatalf("SetDurableDir: %v", err)
	}
	return tr
}

// findEdge returns the sole edge recorded for plan on this tick, failing when
// the tick produced none.
func findEdge(t *testing.T, edges []*EdgeRecord, plan string) *EdgeRecord {
	t.Helper()
	for _, e := range edges {
		if NormalizePlanID(e.Plan) == plan {
			return e
		}
	}
	t.Fatalf("no edge recorded for %s: %+v", plan, edges)
	return nil
}

// TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart drives Tick
// across four polls: it seeds a pinned window, makes that window vanish (a
// switch that must not be attributed), re-establishes the label with a
// same-identity rise (a control that must be attributed), then restarts the
// Tracker over the same durable dir and proves the persisted pin still wins
// over a stateless re-selection on a same-length pool reorder.
func TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart(t *testing.T) {
	const planID = "antigravity"
	t0 := mustParseTime(t, "2026-10-17T13:00:00Z")
	t1 := mustParseTime(t, "2026-10-17T13:00:30Z")
	t2 := mustParseTime(t, "2026-10-17T13:01:00Z")
	t3 := mustParseTime(t, "2026-10-17T13:01:30Z")
	resetA := mustParseTime(t, "2026-10-17T18:00:00Z")
	resetB := mustParseTime(t, "2026-10-17T18:00:19Z") // 19s sliding drift, not a roll
	resetC := mustParseTime(t, "2026-10-17T18:10:00Z")

	// T2 sits in the switch edge's attribution window and must be suppressed;
	// T3 sits in the control rise's window and must be attributed.
	sc := &SessionCache{files: map[string]*FileMetadata{}}
	sc.files["s.jsonl"] = &FileMetadata{Path: "s.jsonl", Turns: []*CachedTurn{
		{Timestamp: mustParseTime(t, "2026-10-17T13:00:25Z"), Provider: planID, Model: "gemini-2.5-pro", Input: 1000, Output: 200, ID: "switch-window"},
		{Timestamp: mustParseTime(t, "2026-10-17T13:00:45Z"), Provider: planID, Model: "gemini-2.5-pro", Input: 400, Output: 50, ID: "rise-window"},
	}}

	prober := &scriptProber{}
	dir := t.TempDir()
	tr := newPinTickTracker(t, dir, prober, sc)

	// Poll 1: seed the pinned window (Gemini, 300 min).
	prober.snaps = []*QuotaSnapshot{{
		Plan: planID, Timestamp: t0, UsedPercent: 10, WindowMinutes: 300, ResetsAt: &resetA,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
		Source: "test",
		Windows: []QuotaWindow{
			liveWindow(t, "Gemini", 300, 10, resetA.Format(time.RFC3339)),
		},
	}}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("tick 1: %v", err)
	}

	// Poll 2: the pinned window vanishes (the report degrades to the
	// entry-level percent path, no windows). The pin must report a switch, so
	// the jump is a window redefinition, not burn.
	prober.snaps = []*QuotaSnapshot{{
		Plan: planID, Timestamp: t1, UsedPercent: 31, WindowMinutes: 300, ResetsAt: &resetB,
		Source: "test",
	}}
	edges, err := tr.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	sw := findEdge(t, edges, planID)
	if !sw.WindowSwitch {
		t.Fatalf("a vanished pinned window must record window_switch, got %+v", sw)
	}
	if sw.IsReset {
		t.Errorf("an upward switch must not be a reset: %+v", sw)
	}
	if sw.DeltaPercent != 21 {
		t.Errorf("delta = %v, want 21", sw.DeltaPercent)
	}
	if sw.Tokens != nil {
		t.Errorf("a switch edge must carry no attributed tokens, got %+v", sw.Tokens)
	}

	// Poll 3 (control): the labelled pool is re-established and a
	// same-identity rise must still be attributed.
	prober.snaps = []*QuotaSnapshot{{
		Plan: planID, Timestamp: t2, UsedPercent: 40, WindowMinutes: 300, ResetsAt: &resetB,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
		Source: "test",
		Windows: []QuotaWindow{
			liveWindow(t, "Gemini", 300, 40, resetB.Format(time.RFC3339)),
		},
	}}
	edges, err = tr.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 3: %v", err)
	}
	rise := findEdge(t, edges, planID)
	if rise.WindowSwitch || rise.IsReset {
		t.Errorf("a same-identity rise must stay burn, got switch=%v reset=%v", rise.WindowSwitch, rise.IsReset)
	}
	if rise.Tokens == nil || rise.Tokens.Calls != 1 {
		t.Fatalf("a same-identity rise must attribute its in-window turn, got %+v", rise.Tokens)
	}

	// Restart: a SECOND Tracker over the same durable dir must still pin the
	// persisted headline window. Poll 4 reorders the two same-length pools so a
	// missing pin would statelessly select "Claude & GPT OSS".
	prober2 := &scriptProber{snaps: []*QuotaSnapshot{{
		Plan: planID, Timestamp: t3, UsedPercent: 45, WindowMinutes: 300, ResetsAt: &resetC,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		Source: "test",
		Windows: []QuotaWindow{
			liveWindow(t, "Claude & GPT OSS", 300, 45, resetC.Format(time.RFC3339)),
			liveWindow(t, "Gemini", 300, 40, resetB.Format(time.RFC3339)),
		},
	}}}
	tr2 := newPinTickTracker(t, dir, prober2, sc)
	if _, err := tr2.Tick(context.Background()); err != nil {
		t.Fatalf("tick 4: %v", err)
	}
	snap := tr2.CurrentSnapshots()[planID]
	if snap == nil {
		t.Fatalf("no snapshot for %s after restart", planID)
	}
	if snap.HeadlineWindowLabel != "Gemini" || snap.UsedPercent != 40 {
		t.Fatalf("restart lost the persisted pinned window: label=%q pct=%v",
			snap.HeadlineWindowLabel, snap.UsedPercent)
	}
}

// P2-3: a labelled pinned window whose report degrades to the entry-level
// percent path (no windows, blank label) must be recorded as a switch, not
// burn. The pin knows the identity changed even though the blank current label
// would compare equal under same()'s missing-label wildcard, so its switched
// result is threaded into the switch decision.
func TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn(t *testing.T) {
	plan := DefaultPlans()["antigravity"]
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:20Z"),
		UsedPercent: 31, WindowMinutes: 300, // entry-level report: no windows, no label
	}
	pinSwitched := pinHeadlineWindow(prev, curr)
	if !pinSwitched {
		t.Fatal("a labelled pinned window missing from a windowless report must report a switch")
	}
	edge := (&Tracker{}).createEdge(plan, prev, curr, pinSwitched)
	if !edge.WindowSwitch {
		t.Fatalf("the pin's switch must mark WindowSwitch, got %+v", edge)
	}
	if edge.IsReset {
		t.Errorf("an upward switch is not a reset: %+v", edge)
	}
	if edge.DeltaPercent != 29 {
		t.Errorf("delta = %v, want 29", edge.DeltaPercent)
	}
}

// P2-4: a pre-upgrade state row pins antigravity by minutes only (no label).
// The first labelled report must re-establish the label rather than
// wildcard-match one of two same-length pools: with several candidates the
// pinned pool is unknowable, so the pin declines to adopt a pool and reports a
// switch, so the jump is never recorded as burn.
func TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools(t *testing.T) {
	plan := DefaultPlans()["antigravity"]
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300, // minutes only: no label on the state row
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:20Z"),
		UsedPercent: 31, WindowMinutes: 300,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		Windows: []QuotaWindow{
			liveWindow(t, "Claude & GPT OSS", 300, 31, "2026-10-17T09:17:05Z"),
			liveWindow(t, "Gemini", 300, 2, "2026-10-17T08:47:44Z"),
		},
	}
	pinSwitched := pinHeadlineWindow(prev, curr)
	if !pinSwitched {
		t.Fatal("an ambiguous minutes-only pin must report a switch, not adopt a pool")
	}
	if curr.HeadlineWindowRule == headlineRulePinned {
		t.Fatalf("an ambiguous minutes-only pin must not pin a pool: %+v", curr)
	}
	edge := (&Tracker{}).createEdge(plan, prev, curr, pinSwitched)
	if !edge.WindowSwitch {
		t.Fatalf("the first labelled tick must record a switch, not burn: %+v", edge)
	}
	if edge.IsReset {
		t.Errorf("an upward switch is not a reset: %+v", edge)
	}
}
