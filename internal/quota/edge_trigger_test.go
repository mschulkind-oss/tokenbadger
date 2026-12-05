package quota

// Coverage for the edge TRIGGER. A headline-window identity change is a
// transition in its own right: the series was re-measured against a different
// window even when no number moved. Before the fix isEdgeTransition looked only
// at used_percent and balance_usd, so such a poll never reached createEdge and
// its WindowSwitch marker was unreachable (live census: "window_switch":true was
// zero across every row of quota_edges.jsonl).
//
// The other half of the contract is just as load-bearing: the edge log is a
// change-only projection of telemetry, so an unchanged identity with an
// unchanged percent and balance records nothing. That is why the trigger is the
// identity move alone and not the pin's verdict -- a report that carries no
// windows gives the pin no candidate to match, so it reports a switch on every
// poll, and the live telemetry replay in the item-70 report shows that gating on
// it would add 30,232 zero-delta rows (5,466 of them after 2026-10-17) to a
// 76,973-pair log.

import (
	"context"
	"testing"
	"time"
)

// identitySnap builds one antigravity poll at a fixed percent, window identity,
// reset instant and optional balance.
func identitySnap(t *testing.T, label string, minutes int, pct float64, ts, reset string, balance *float64) *QuotaSnapshot {
	t.Helper()
	snap := &QuotaSnapshot{
		Plan:                "antigravity",
		Timestamp:           mustParseTime(t, ts),
		UsedPercent:         pct,
		WindowMinutes:       minutes,
		HeadlineWindowLabel: label,
		HeadlineWindowRule:  headlineRuleConfigured,
		BalanceUSD:          balance,
		Source:              "test",
	}
	if reset != "" {
		r := mustParseTime(t, reset)
		snap.ResetsAt = &r
	}
	return snap
}

// A window-identity change with an identical percent and an identical balance is
// an edge, and that edge carries window_switch. Both identity shapes count: a
// same-minutes pool flip (antigravity reports Gemini and Claude & GPT OSS at the
// same 300 minutes, so the length alone cannot see the move) and a window-period
// change.
func TestIsEdgeTransition_IdentityChangeAtConstantPercent(t *testing.T) {
	balance := 12.5
	cases := []struct {
		name                     string
		prevLabel, currLabel     string
		prevMinutes, currMinutes int
	}{
		{"same-minutes pool flip", "Gemini", "Claude & GPT OSS", 300, 300},
		{"window-period change", "Session quota", "Weekly quota", 300, 10080},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prev := identitySnap(t, tc.prevLabel, tc.prevMinutes, 7, "2026-10-17T04:23:50Z", "2026-10-17T09:17:05Z", &balance)
			curr := identitySnap(t, tc.currLabel, tc.currMinutes, 7, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &balance)
			tr := &Tracker{}
			if !tr.isEdgeTransition(prev, curr) {
				t.Fatal("an identity change at a constant percent and balance must be an edge")
			}
			edge := tr.createEdge(DefaultPlans()["antigravity"], prev, curr, false)
			if !edge.WindowSwitch {
				t.Fatalf("the recorded edge must carry window_switch: %+v", edge)
			}
			if edge.DeltaPercent != 0 || edge.IsReset {
				t.Errorf("a constant-percent switch is a redefinition, not a move or a reset: %+v", edge)
			}
			if got := edgeDecision(prev, curr, false); got != EdgeDecisionWindowSwitch {
				t.Errorf("debug decision = %q, want %q", got, EdgeDecisionWindowSwitch)
			}
		})
	}
}

// A pin re-point at a constant percent is recorded. The pinned Gemini pool
// vanishes while the other 300-minute pool stays at the same 0%, so no percent
// and no balance moves; the pin declines to re-point and the headline identity
// moves, which is the transition. Driven through Tick so the pin verdict is
// proven to reach createEdge's marker.
func TestTickRecordsPinSwitchAtConstantPercent(t *testing.T) {
	const planID = "antigravity"
	t0 := mustParseTime(t, "2026-10-17T13:00:00Z")
	t1 := mustParseTime(t, "2026-10-17T13:00:30Z")
	reset := mustParseTime(t, "2026-10-17T18:00:00Z")

	prober := &scriptProber{}
	tr := newPinTickTracker(t, t.TempDir(), prober, nil)

	prober.snaps = []*QuotaSnapshot{{
		Plan: planID, Timestamp: t0, UsedPercent: 0, WindowMinutes: 300, ResetsAt: &reset,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
		Source:  "test",
		Windows: []QuotaWindow{liveWindow(t, "Gemini", 300, 0, reset.Format(time.RFC3339))},
	}}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("tick 1: %v", err)
	}

	// Gemini is gone; the report still names a window, so the pin has candidates
	// and declines to keep the vanished pool: the headline lands on the other
	// 300-minute pool at the same 0%.
	prober.snaps = []*QuotaSnapshot{{
		Plan: planID, Timestamp: t1, UsedPercent: 0, WindowMinutes: 300, ResetsAt: &reset,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		Source:  "test",
		Windows: []QuotaWindow{liveWindow(t, "Claude & GPT OSS", 300, 0, reset.Format(time.RFC3339))},
	}}
	edges, err := tr.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	edge := findEdge(t, edges, planID)
	if !edge.WindowSwitch {
		t.Fatalf("a pin switch at a constant percent must record window_switch, got %+v", edge)
	}
	if edge.DeltaPercent != 0 || edge.IsReset {
		t.Errorf("a constant-percent switch is a redefinition, not a move or a reset: %+v", edge)
	}
	if edge.HeadlineWindowLabel != "Claude & GPT OSS" {
		t.Errorf("the switch edge must carry the new headline identity, got %q", edge.HeadlineWindowLabel)
	}
	if edge.Tokens != nil {
		t.Errorf("a switch edge must carry no attributed tokens, got %+v", edge.Tokens)
	}
}

// The gate stays change-only. An unchanged identity with an unchanged percent and
// balance records nothing, and the same pair with only the pool label moved does
// record an edge, so the no-edge assertion cannot pass because the gate is dead.
// A pair whose previous identity carries no signal has nothing to have moved away
// from, so it is not a switch either.
func TestIsEdgeTransition_UnchangedIdentityRecordsNoEdge(t *testing.T) {
	balance := 12.5
	prev := identitySnap(t, "Gemini", 300, 7, "2026-10-17T04:23:50Z", "2026-10-17T09:17:05Z", &balance)
	unchanged := identitySnap(t, "Gemini", 300, 7, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &balance)
	tr := &Tracker{}
	if tr.isEdgeTransition(prev, unchanged) {
		t.Fatal("an unchanged identity, percent and balance must not record an edge")
	}
	if got := edgeDecision(prev, unchanged, false); got != EdgeDecisionNoChange {
		t.Errorf("debug decision = %q, want %q", got, EdgeDecisionNoChange)
	}

	moved := identitySnap(t, "Claude & GPT OSS", 300, 7, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &balance)
	if !tr.isEdgeTransition(prev, moved) {
		t.Fatal("the same pair with only the pool label changed must be an edge")
	}

	unidentified := identitySnap(t, "", 0, 7, "2026-10-17T04:23:50Z", "", &balance)
	if tr.isEdgeTransition(unidentified, unchanged) {
		t.Error("a pair with no previous identity must not read as a switch")
	}
}

// No spam on the Tick path. The pin's verdict is not the trigger, because a
// windowless report makes the pin report a switch on every poll: it has no
// candidate to match. Recording that would write a zero-delta switch row per poll
// for every entry-level plan (the live replay adds 30,232 such rows), so the gate
// stays quiet until an identity actually moves.
func TestTickUnchangedPollsRecordNoEdge(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-17T13:00:00Z")

	t.Run("windowless report at a constant percent", func(t *testing.T) {
		const planID = "openai-codex"
		windowless := func(ts time.Time) *QuotaSnapshot {
			return &QuotaSnapshot{Plan: planID, Timestamp: ts, UsedPercent: 0, WindowMinutes: 10080, Source: "test"}
		}
		// The pin cannot match a report that names no window, so it reports a
		// switch on the second poll. That verdict alone must not create an edge.
		if !pinHeadlineWindow(windowless(t0), windowless(t0.Add(30*time.Second))) {
			t.Fatal("a windowless report must report a pin switch: the trigger must not depend on it")
		}
		prober := &scriptProber{snaps: []*QuotaSnapshot{windowless(t0)}}
		tr := newPinTickTracker(t, t.TempDir(), prober, nil)
		if _, err := tr.Tick(context.Background()); err != nil {
			t.Fatalf("tick 1: %v", err)
		}
		for i := 1; i <= 2; i++ {
			prober.snaps = []*QuotaSnapshot{windowless(t0.Add(time.Duration(i) * 30 * time.Second))}
			edges, err := tr.Tick(context.Background())
			if err != nil {
				t.Fatalf("tick %d: %v", i+1, err)
			}
			if len(edges) != 0 {
				t.Fatalf("tick %d recorded an edge for an unchanged windowless poll: %+v", i+1, edges)
			}
		}
	})

	t.Run("labelled identity", func(t *testing.T) {
		const planID = "antigravity"
		reset := mustParseTime(t, "2026-10-17T18:00:00Z")
		labelled := func(ts time.Time) *QuotaSnapshot {
			return &QuotaSnapshot{
				Plan: planID, Timestamp: ts, UsedPercent: 0, WindowMinutes: 300, ResetsAt: &reset,
				HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
				Source:  "test",
				Windows: []QuotaWindow{liveWindow(t, "Gemini", 300, 0, reset.Format(time.RFC3339))},
			}
		}
		prober := &scriptProber{snaps: []*QuotaSnapshot{labelled(t0)}}
		tr := newPinTickTracker(t, t.TempDir(), prober, nil)
		if _, err := tr.Tick(context.Background()); err != nil {
			t.Fatalf("tick 1: %v", err)
		}
		prober.snaps = []*QuotaSnapshot{labelled(t0.Add(30 * time.Second))}
		edges, err := tr.Tick(context.Background())
		if err != nil {
			t.Fatalf("tick 2: %v", err)
		}
		if len(edges) != 0 {
			t.Fatalf("an unchanged labelled poll must record no edge, got %+v", edges)
		}
	})
}

// The muse-code +88% fake burn stays fixed under the identity trigger: the pin
// keeps the series on the Session window across a report whose stateless
// selection is the Weekly window, so the cross-window jump never reads as
// consumption. When the pinned window really has vanished the 88-point jump IS
// recorded, but as a window_switch no consumption reader counts.
func TestMuseCodeFakeBurnStaysFixedUnderTheIdentityTrigger(t *testing.T) {
	plan := DefaultPlans()["metamuse-coder"]
	tr := &Tracker{}
	prev := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:02Z"),
		UsedPercent: 11, WindowMinutes: 300,
		HeadlineWindowLabel: "Session quota", HeadlineWindowRule: headlineRuleShortest,
	}
	reported := func() *QuotaSnapshot {
		return &QuotaSnapshot{
			Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:32Z"),
			UsedPercent: 99, WindowMinutes: 10080,
			HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: headlineRuleShortest,
			Windows: []QuotaWindow{
				liveWindow(t, "Session quota", 300, 12, "2026-10-17T18:45:03Z"),
				liveWindow(t, "Weekly quota", 10080, 99, "2026-10-19T00:00:00Z"),
			},
		}
	}

	// The pin keeps the Session window: the recorded edge is the genuine +1%.
	curr := reported()
	if pinHeadlineWindow(prev, curr) {
		t.Fatal("the Session window is still reported: the pin must not report a switch")
	}
	if !tr.isEdgeTransition(prev, curr) {
		t.Fatal("the genuine same-identity +1% rise must still be an edge")
	}
	edge := tr.createEdge(plan, prev, curr, false)
	if edge.DeltaPercent != 1 {
		t.Fatalf("pinned delta = %v, want the genuine 1 (88 is the fake burn the pin prevents)", edge.DeltaPercent)
	}
	if edge.WindowSwitch || edge.IsReset {
		t.Errorf("a same-identity rise must stay burn, got switch=%v reset=%v", edge.WindowSwitch, edge.IsReset)
	}
	if !EdgeCountsAsConsumption(edge) {
		t.Error("a same-identity +1% rise is genuine consumption")
	}

	// Control: without the pin the same report is a +88-point cross-window jump.
	// The identity trigger marks it as a switch, so the jump is recorded and is
	// never consumption; the pin's own job is narrower -- keep the series ON the
	// Session window, so the genuine +1% is what gets recorded at all.
	raw := tr.createEdge(plan, prev, reported(), false)
	if raw.DeltaPercent != 88 || !raw.WindowSwitch {
		t.Fatalf("the unpinned report must be a +88-point switch, got %+v", raw)
	}
	if EdgeCountsAsConsumption(raw) {
		t.Fatal("a cross-window +88 jump must never count as consumption")
	}

	// The pinned window vanished: the 88-point jump is recorded, marked as a
	// switch, and no consumption reader counts it.
	gone := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:32Z"),
		UsedPercent: 99, WindowMinutes: 10080,
		HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: headlineRuleShortest,
		Windows: []QuotaWindow{liveWindow(t, "Weekly quota", 10080, 99, "2026-10-19T00:00:00Z")},
	}
	pinSwitched := pinHeadlineWindow(prev, gone)
	if !pinSwitched {
		t.Fatal("a vanished Session window must report a switch")
	}
	if !tr.isEdgeTransition(prev, gone) {
		t.Fatal("the vanished-window poll must be an edge")
	}
	switchEdge := tr.createEdge(plan, prev, gone, pinSwitched)
	if switchEdge.DeltaPercent != 88 || !switchEdge.WindowSwitch {
		t.Fatalf("the cross-window jump must be recorded as an 88-point switch, got %+v", switchEdge)
	}
	if EdgeCountsAsConsumption(switchEdge) {
		t.Error("a cross-window jump must never count as consumption")
	}
}

// Every pair the gate admits has a named reason, and the WindowSwitch marker is
// always set when the identity is the only reason. A gate that stopped looking at
// identity, or a marker that drifted from it, breaks this table.
func TestEdgeTriggerAgreesWithWindowSwitchMarker(t *testing.T) {
	balance, lowerBalance := 12.5, 12.4
	prev := identitySnap(t, "Gemini", 300, 7, "2026-10-17T04:23:50Z", "2026-10-17T09:17:05Z", &balance)
	cases := []struct {
		name       string
		curr       *QuotaSnapshot
		wantEdge   bool
		wantSwitch bool
	}{
		{"percent change", identitySnap(t, "Gemini", 300, 9, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &balance), true, false},
		{"balance change", identitySnap(t, "Gemini", 300, 7, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &lowerBalance), true, false},
		{"identity change", identitySnap(t, "Claude & GPT OSS", 300, 7, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &balance), true, true},
		{"no change", identitySnap(t, "Gemini", 300, 7, "2026-10-17T04:24:20Z", "2026-10-17T09:17:05Z", &balance), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &Tracker{}
			gotEdge := tr.isEdgeTransition(prev, tc.curr)
			edge := tr.createEdge(DefaultPlans()["antigravity"], prev, tc.curr, false)
			if gotEdge != tc.wantEdge {
				t.Errorf("isEdgeTransition = %v, want %v", gotEdge, tc.wantEdge)
			}
			if edge.WindowSwitch != tc.wantSwitch {
				t.Errorf("WindowSwitch = %v, want %v", edge.WindowSwitch, tc.wantSwitch)
			}
			if gotEdge && edge.DeltaPercent == 0 && edge.DeltaUSD == nil && !edge.WindowSwitch {
				t.Errorf("the gate admitted a pair with no marker to explain it: %+v", edge)
			}
		})
	}
}
