package quota

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The ai-usagebar wire format carries percent as a JSON number (float64);
// when the source reports fractional values they must survive end-to-end
// with no truncation (no %.0f formatting or int casts in the data path).
func TestFractionalPercent_PreservedFromEntryToEdge(t *testing.T) {
	em := map[string]any{
		"id":      "openai",
		"percent": 52.3,
	}
	snap := parseEntryToSnapshot(em, "openai-codex", nil)
	if snap.UsedPercent != 52.3 {
		t.Fatalf("entry percent 52.3 truncated to %v", snap.UsedPercent)
	}

	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(nil, nil)
	prevTime := mustParseTime(t, "2026-10-15T12:00:00Z")
	prev := &QuotaSnapshot{Plan: "openai-codex", Timestamp: prevTime, UsedPercent: 52.3}
	curr := &QuotaSnapshot{Plan: "openai-codex", Timestamp: prevTime.Add(30 * time.Second), UsedPercent: 53.7}
	edge := tr.createEdge(plan, prev, curr, false)
	if edge.FromPercent != 52.3 || edge.ToPercent != 53.7 {
		t.Fatalf("edge truncated fractions: %.4f->%.4f", edge.FromPercent, edge.ToPercent)
	}
	if diff := edge.DeltaPercent - 1.4; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("edge delta must preserve fractions, got %v", edge.DeltaPercent)
	}
}

// The live telemetry log (61k+ rows, Oct 2026) carries integer-valued
// percents only, so integer plans report a 1.0 quantum derived from the
// data itself; a plan that ever reports tenths reports 0.1.
func TestEstimatePercentQuantum(t *testing.T) {
	if q := EstimatePercentQuantum([]float64{3, 9, 0, 90, 42}); q != 1.0 {
		t.Errorf("all-integral values must yield quantum 1.0, got %v", q)
	}
	if q := EstimatePercentQuantum([]float64{52.3, 53.7}); q != 0.1 {
		t.Errorf("tenths values must yield quantum 0.1, got %v", q)
	}
	if q := EstimatePercentQuantum(nil); q != 1.0 {
		t.Errorf("no data must default to quantum 1.0, got %v", q)
	}
}

func continuityEdge(plan, id string, from, to float64, dur time.Duration, marked bool) *EdgeRecord {
	end := mustParseTimeForContinuity("2026-10-15T12:00:00Z")
	return &EdgeRecord{
		Plan:         plan,
		EdgeID:       id,
		FromPercent:  from,
		ToPercent:    to,
		DeltaPercent: to - from,
		StartTime:    end.Add(-dur),
		EndTime:      end,
		DurationSecs: dur.Seconds(),
		GapRecovery:  marked,
	}
}

func mustParseTimeForContinuity(s string) time.Time {
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return ts
}

// A gap_recovery-marked upward jump classifies OK/info regardless of size.
func TestContinuity_MarkedGapRecoveryIsOK(t *testing.T) {
	edges := []*EdgeRecord{continuityEdge("muse-code", "e1", 0, 100, 13*time.Hour, true)}
	got := CheckEdgesContinuity(edges)
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("marked gap recovery must classify OK, got %v", got[0].Class)
	}
}

// A single-poll jump within the plan quantum/fast-burn range warns with
// quantum context instead of pretending precision.
func TestContinuity_SinglePollQuantumJumpWarns(t *testing.T) {
	edges := []*EdgeRecord{continuityEdge("muse-code", "e2", 3, 9, 30*time.Second, false)}
	got := CheckEdgesContinuity(edges)
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Class != ContinuityWarning {
		t.Errorf("single-poll quantum jump must classify warning, got %v", got[0].Class)
	}
	if got[0].Quantum != 1.0 {
		t.Errorf("integer plan must report quantum 1.0, got %v", got[0].Quantum)
	}
}

// A planted UNMARKED 0->90 recovery spanning a stale window must FAIL.
func TestContinuity_UnmarkedStaleRecoveryFails(t *testing.T) {
	edges := []*EdgeRecord{continuityEdge("muse-code", "e3", 0, 90, 13*time.Hour, false)}
	got := CheckEdgesContinuity(edges)
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Class != ContinuityFailure {
		t.Errorf("unmarked stale recovery must classify FAILURE, got %v", got[0].Class)
	}
}

// A record-time window switch (headline window identity changed) is a
// redefinition, not burn: the audit must classify it OK/info, never as an
// unmarked burn warning (the live muse +88% and antigravity +29% switches).
func TestContinuity_WindowSwitchMarkedIsOK(t *testing.T) {
	e := continuityEdge("muse-code", "sw1", 11, 99, 30*time.Second, false)
	e.WindowSwitch = true
	got := CheckEdgesContinuity([]*EdgeRecord{e})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("window-switch edge must classify OK, got %v", got[0].Class)
	}
}

// A resets_at re-base the record-time marker wrote (window_roll) is likewise
// non-burn and must not warn.
func TestContinuity_WindowRollMarkedIsOK(t *testing.T) {
	e := continuityEdge("muse-code", "wr1", 47, 96, 30*time.Second, false)
	roll := mustParseTimeForContinuity("2026-10-19T00:00:00Z")
	e.ResetsAt = &roll
	e.WindowRoll = true
	got := CheckEdgesContinuity([]*EdgeRecord{e})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("window-roll edge must classify OK, got %v", got[0].Class)
	}
}

// A same-identity rise with no switch/roll/gap marker must keep warning: the
// switch handling must not over-suppress genuine burn.
func TestContinuity_UnmarkedSameIdentityBurnStillWarns(t *testing.T) {
	e := continuityEdge("antigravity", "burn1", 2, 31, 30*time.Second, false)
	got := CheckEdgesContinuity([]*EdgeRecord{e})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Class != ContinuityWarning {
		t.Errorf("unmarked same-identity rise must stay a warning, got %v", got[0].Class)
	}
}

// continuityPair builds two same-plan adjacent edges whose resets_at re-based
// across the span (so the read-time window_roll inference fires when the pair
// is replayed) and whose newer edge jumps delta percent over dur. No marker is
// set on the newer edge unless the caller sets one.
func continuityPair(plan, olderID, newerID string, delta float64, dur time.Duration) (older, newer *EdgeRecord) {
	base := mustParseTimeForContinuity("2026-10-15T12:00:00Z")
	olderResets := base.Add(6 * time.Hour)
	newerResets := base.Add(30 * time.Hour) // 24h beyond the older reset: a re-base, not drift
	older = &EdgeRecord{
		Plan:         plan,
		EdgeID:       olderID,
		FromPercent:  0,
		ToPercent:    0,
		StartTime:    base.Add(-30 * time.Second),
		EndTime:      base,
		DurationSecs: 30,
		ResetsAt:     &olderResets,
	}
	newer = &EdgeRecord{
		Plan:         plan,
		EdgeID:       newerID,
		FromPercent:  0,
		ToPercent:    delta,
		DeltaPercent: delta,
		StartTime:    base,
		EndTime:      base.Add(dur),
		DurationSecs: dur.Seconds(),
		ResetsAt:     &newerResets,
	}
	return older, newer
}

// The hazard item 41 closes: an UNMARKED edge spanning a stale window is a
// silent gap recovery by the audit's own definition, and a resets_at re-base
// inferred from the neighbor must not downgrade it to OK. Before the fix the
// roll re-derivation ran first, so a source that started reporting resets_at
// on historical rows could launder a >5m failure into OK.
func TestContinuity_UnmarkedStaleRollInferredRecoveryStillFails(t *testing.T) {
	older, newer := continuityPair("openai-codex", "h0", "h1", 13, 13716*time.Second) // 3.8h, the live row's span
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityFailure {
		t.Fatalf("unmarked >5m jump with a re-based resets_at must stay FAILURE, got %v: %s", got[0].Class, got[0].Detail)
	}
	if !strings.Contains(got[0].Detail, "window_roll") {
		t.Errorf("failure must also name the inferred re-base, got %q", got[0].Detail)
	}
}

// Control for the fix: the same >5m jump is OK when the row itself carries the
// recorded roll marker, so item 28's roll classification is not over-corrected.
func TestContinuity_RollMarkedStaleJumpStaysOK(t *testing.T) {
	older, newer := continuityPair("antigravity", "m0", "m1", 13, 13716*time.Second)
	newer.WindowRoll = true
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("roll-marked >5m jump must stay OK, got %v: %s", got[0].Class, got[0].Detail)
	}
}

// A switch-marked >5m jump is a headline redefinition, not a stale recovery:
// the switch marker still outranks the stale span (item 28).
func TestContinuity_SwitchMarkedStaleJumpStaysOK(t *testing.T) {
	older, newer := continuityPair("antigravity", "s0", "s1", 13, 13716*time.Second)
	newer.WindowSwitch = true
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("switch-marked >5m jump must stay OK, got %v: %s", got[0].Class, got[0].Detail)
	}
}

// A gap_recovery marker is a recorded fact that the span was a recovery hole,
// so it stays OK even when resets_at also re-based: the fix must not turn a
// marked recovery into a failure.
func TestContinuity_GapMarkedStaleJumpStaysOK(t *testing.T) {
	older, newer := continuityPair("muse-code", "g0", "g1", 13, 13716*time.Second)
	newer.GapRecovery = true
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("gap_recovery-marked >5m jump must stay OK, got %v: %s", got[0].Class, got[0].Detail)
	}
}

// The read-time re-derivation is preserved where it belongs: an UNMARKED
// single-poll jump whose resets_at re-based is a window re-base (item 28), not
// a burn warning, so the stale-span guard must not swallow it.
func TestContinuity_UnmarkedShortSpanRollInferenceStaysOK(t *testing.T) {
	older, newer := continuityPair("antigravity", "r0", "r1", 60, 30*time.Second)
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("unmarked single-poll re-base must stay OK, got %v: %s", got[0].Class, got[0].Detail)
	}
}

// The two historical openai-codex rows the live audit reports: unmarked, >5m,
// and resets_at NIL, so the read-time re-derivation cannot reach them. The fix
// must keep both reporting.
func TestContinuity_HistoricalNilResetsStaleFailuresStillReport(t *testing.T) {
	first := &EdgeRecord{Plan: "openai-codex", EdgeID: "openai-codex@2026-10-08T02:06:14Z", FromPercent: 0, ToPercent: 13, DeltaPercent: 13, DurationSecs: 13716}
	second := &EdgeRecord{Plan: "openai-codex", EdgeID: "openai-codex@2026-10-08T18:31:51.106494Z", FromPercent: 0, ToPercent: 13, DeltaPercent: 13, DurationSecs: 50674.3}
	got := CheckEdgesContinuity([]*EdgeRecord{first, second})
	if len(got) != 2 {
		t.Fatalf("expected both historical failures, got %d (%+v)", len(got), got)
	}
	for _, fd := range got {
		if fd.Class != ContinuityFailure {
			t.Errorf("historical nil-resets stale row %s must stay FAILURE, got %v", fd.EdgeID, fd.Class)
		}
	}
}

// A recorded window_roll whose resets_at pair actually just slides (second-
// scale drift, no re-base) must be re-derived as burn, not OK. Live telemetry
// has since confirmed the marker in this shape is a record-time false
// positive: the antigravity 0->12 row (2026-10-17T04:17:51.317999Z) slid
// resets_at 19s across a 30.33s poll (ratio 0.626, which is the normal
// re-anchoring of a ~60s source cache) while the 7-day window rose 0 -> 6 ->
// 11 -> 15% and the pool label stayed "Claude & GPT OSS", so the +12% is real
// consumption. Both shapes below are that row's resets_at pair, at the
// recorded edge gap and at the poll gap.
func TestContinuity_RecomputesRecordedRollAgainstDrift(t *testing.T) {
	cases := []struct {
		name    string
		prevEnd string
		prevRes string
		end     string
		currRes string
	}{
		{
			name:    "live antigravity 0->12 across the recorded 30.9h edge gap",
			prevEnd: "2026-10-15T21:25:43.911046807Z",
			prevRes: "2026-10-16T02:25:36Z",
			end:     "2026-10-17T04:17:51.31799977Z",
			currRes: "2026-10-17T09:17:05Z",
		},
		{
			name:    "second-scale sliding drift",
			prevEnd: "2026-10-17T04:17:20Z",
			prevRes: "2026-10-17T09:16:46Z",
			end:     "2026-10-17T04:17:51Z",
			currRes: "2026-10-17T09:17:05Z",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prevResets := mustParseTimeForContinuity(tc.prevRes)
			currResets := mustParseTimeForContinuity(tc.currRes)
			older := continuityEdge("antigravity", "d0", 13, 0, 30*time.Second, false)
			older.EndTime = mustParseTimeForContinuity(tc.prevEnd)
			older.StartTime = older.EndTime.Add(-30 * time.Second)
			older.ResetsAt = &prevResets
			newer := continuityEdge("antigravity", "d1", 0, 12, 30*time.Second, false)
			newer.EndTime = mustParseTimeForContinuity(tc.end)
			newer.StartTime = newer.EndTime.Add(-30 * time.Second)
			newer.ResetsAt = &currResets
			newer.WindowRoll = true // record-time false positive
			got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
			if len(got) != 1 {
				t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
			}
			if got[0].Class != ContinuityWarning {
				t.Errorf("drift-marked roll must re-derive as burn warning, got %v: %s", got[0].Class, got[0].Detail)
			}
		})
	}
}

// Cell from item 41's truth table left untested: a recorded window_roll marker
// on a >5m jump whose pair carries no resets_at to compare against. The
// read-time re-derivation cannot run with a nil neighbor, so the recorded
// marker is honored and the long span reads OK, not the stale-span FAILURE.
func TestContinuity_RollMarkedStaleJumpWithNilResetsStaysOK(t *testing.T) {
	older, newer := continuityPair("muse-code", "nr0", "nr1", 13, 13716*time.Second)
	older.ResetsAt = nil
	newer.ResetsAt = nil
	newer.WindowRoll = true
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityOK {
		t.Errorf("recorded roll with no resets_at to re-derive against must stay OK on a >5m span, got %v: %s", got[0].Class, got[0].Detail)
	}
}

// Cell from item 41's truth table left untested: an UNMARKED >5m jump whose
// resets_at pair merely drifts (19s, well inside drift tolerance) re-derives as
// "not a re-base", so it is a silent gap recovery and must FAIL, never warn and
// never read OK.
func TestContinuity_UnmarkedStaleDriftPairStillFails(t *testing.T) {
	older, newer := continuityPair("antigravity", "dp0", "dp1", 13, 13716*time.Second)
	driftA := mustParseTimeForContinuity("2026-10-17T09:16:46Z")
	driftB := mustParseTimeForContinuity("2026-10-17T09:17:05Z")
	older.ResetsAt = &driftA
	newer.ResetsAt = &driftB
	got := CheckEdgesContinuity([]*EdgeRecord{older, newer})
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
	}
	if got[0].Class != ContinuityFailure {
		t.Errorf("unmarked >5m jump with a drifting resets_at pair must stay FAILURE, got %v: %s", got[0].Class, got[0].Detail)
	}
}

// Resets and sub-threshold steps stay silent: the audit targets upward
// jumps >2% only.
func TestContinuity_ResetsAndSmallStepsSilent(t *testing.T) {
	edges := []*EdgeRecord{
		continuityEdge("muse-code", "r1", 90, 5, 30*time.Second, false), // reset
		continuityEdge("muse-code", "s1", 3, 5, 30*time.Second, false),  // exactly 2%
	}
	if got := CheckEdgesContinuity(edges); len(got) != 0 {
		t.Fatalf("resets and <=2%% jumps must stay silent, got %+v", got)
	}
}

// The WARN text must be true for every population the warning path actually
// fires on: a +3pp burn (the most common of the 40 real steps), a genuine 10pp
// step (12pp is the corpus's largest, the restored drift row), and a 40-100pp
// step whose base was a probe-failure sentinel rendered as 0%. Integer
// reporting at quantum 1.0 explains about +-0.5pp, not ten or seventy, so the
// text must name both readings and must not claim integer reporting is what
// the step is. CheckEdgesContinuity sees only edge records and cannot tell the
// populations apart; the text says so.
func TestContinuity_WarningTextDoesNotBlameIntegerReportingForLargeSteps(t *testing.T) {
	const shape = "unmarked short-span +%s over 30s at quantum 1.0: a burn reported at integer precision, or a base reading that was a no-reading sentinel rendered as 0%% - the audit sees only edge records and cannot tell which; check the base snapshot"
	cases := []struct {
		name     string
		from, to float64
		delta    string
	}{
		{"coarse 3pp burn", 2, 5, "3%"},
		{"genuine 10pp step", 21, 31, "10%"},
		{"70pp sentinel-base artifact", 30, 100, "70%"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckEdgesContinuity([]*EdgeRecord{continuityEdge("antigravity", "w1", tc.from, tc.to, 30*time.Second, false)})
			if len(got) != 1 {
				t.Fatalf("expected 1 finding, got %d (%+v)", len(got), got)
			}
			want := fmt.Sprintf(shape, tc.delta)
			if got[0].Detail != want {
				t.Errorf("warning text must describe both readings:\n got: %s\nwant: %s", got[0].Detail, want)
			}
			if strings.Contains(got[0].Detail, "coarseness") {
				t.Errorf("warning text must not blame integer coarseness for a %s step: %s", tc.delta, got[0].Detail)
			}
		})
	}
}
