package quota

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// liveWindow builds one reported window with the live ai-usagebar shape
// (label, percent, window_secs-derived minutes, reset instant).
func liveWindow(t *testing.T, label string, minutes int, pct float64, reset string) QuotaWindow {
	t.Helper()
	w := QuotaWindow{Label: label, UsedPercent: pct, WindowMinutes: minutes}
	if reset != "" {
		r := mustParseTime(t, reset)
		w.ResetsAt = &r
	}
	return w
}

// The tracker pins the previously selected window while it is still reported:
// chooseHeadlineWindow re-selects from scratch every poll, so a stateless
// re-selection would silently re-base the percent series and record a fake
// burn (+88% live at muse-code 18:40:32Z).
func TestPinHeadlineWindow_KeepsPreviouslySelectedWindow(t *testing.T) {
	prev := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:02Z"),
		UsedPercent: 11, WindowMinutes: 300,
		HeadlineWindowLabel: "Session quota", HeadlineWindowRule: headlineRuleShortest,
	}
	curr := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:32Z"),
		UsedPercent: 99, WindowMinutes: 10080,
		HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: headlineRuleShortest,
		Windows: []QuotaWindow{
			liveWindow(t, "Session quota", 300, 12, "2026-10-17T18:45:03Z"),
			liveWindow(t, "Weekly quota", 10080, 99, "2026-10-19T00:00:00Z"),
		},
	}
	if switched := pinHeadlineWindow(prev, curr); switched {
		t.Fatal("session window still reported: pin must not report a switch")
	}
	if curr.UsedPercent != 12 || curr.WindowMinutes != 300 || curr.HeadlineWindowLabel != "Session quota" {
		t.Fatalf("pin did not keep the session window: %+v", curr)
	}
	if curr.HeadlineWindowRule != headlineRulePinned {
		t.Errorf("pinned rule = %q, want %q", curr.HeadlineWindowRule, headlineRulePinned)
	}
}

// When the pinned window has vanished from the report (live muse-code
// 18:40:32Z: Session expired, only Weekly remained) the pin falls back to the
// stateless selection and reports the switch so it is recorded, not read as burn.
func TestPinHeadlineWindow_ReportsVanishedWindow(t *testing.T) {
	prev := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:02Z"),
		UsedPercent: 11, WindowMinutes: 300,
		HeadlineWindowLabel: "Session quota", HeadlineWindowRule: headlineRuleShortest,
	}
	curr := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:32Z"),
		UsedPercent: 99, WindowMinutes: 10080,
		HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: headlineRuleShortest,
		Windows: []QuotaWindow{
			liveWindow(t, "Weekly quota", 10080, 99, "2026-10-19T00:00:00Z"),
		},
	}
	if switched := pinHeadlineWindow(prev, curr); !switched {
		t.Fatal("expired session window must be reported as a switch")
	}
	if curr.HeadlineWindowLabel != "Weekly quota" || curr.UsedPercent != 99 {
		t.Fatalf("vanished-window fallback changed the stateless selection: %+v", curr)
	}
}

// The latch (open decision §12 option A): because a still-reported pinned
// identity always wins, a shorter window that vanished and later reappears does
// NOT retake the headline. The series latched onto "Weekly quota" 10080 after
// the Session window expired; on the poll where "Session quota" 300 returns the
// pin keeps Weekly and records rule "pinned" instead of moving onto Session.
// The contrast is TestPinHeadlineWindow_ReportsVanishedWindow, where the pinned
// identity is absent and the headline does move (reported as a switch); the
// question of whether this reappearance should instead follow the shorter
// window is what §12 leaves undecided.
func TestPinHeadlineWindow_ReappearingShorterWindowStaysLatched(t *testing.T) {
	prev := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:40:32Z"),
		UsedPercent: 99, WindowMinutes: 10080,
		HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: headlineRuleNearest,
	}
	curr := &QuotaSnapshot{
		Plan: "muse-code", Timestamp: mustParseTime(t, "2026-10-17T18:41:02Z"),
		// The stateless selection would pick the configured/shortest Session window.
		UsedPercent: 12, WindowMinutes: 300,
		HeadlineWindowLabel: "Session quota", HeadlineWindowRule: headlineRuleConfigured,
		Windows: []QuotaWindow{
			liveWindow(t, "Session quota", 300, 12, "2026-10-17T18:45:03Z"),
			liveWindow(t, "Weekly quota", 10080, 99, "2026-10-19T00:00:00Z"),
		},
	}
	if switched := pinHeadlineWindow(prev, curr); switched {
		t.Fatal("reappearing shorter window must not be reported as a switch while the pinned window is present")
	}
	if curr.HeadlineWindowLabel != "Weekly quota" || curr.WindowMinutes != 10080 || curr.UsedPercent != 99 {
		t.Fatalf("latch did not hold the pinned weekly window: %+v", curr)
	}
	if curr.HeadlineWindowRule != headlineRulePinned {
		t.Errorf("latched rule = %q, want %q", curr.HeadlineWindowRule, headlineRulePinned)
	}
}

// A same-minutes pool reorder must not move the series off the pinned pool
// while that pool is still reported (antigravity lists Gemini and
// Claude & GPT OSS both at 300 minutes; report order decides 'configured').
func TestPinHeadlineWindow_KeepsPoolOnReportReorder(t *testing.T) {
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:20Z"),
		UsedPercent: 31, WindowMinutes: 300,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		Windows: []QuotaWindow{
			liveWindow(t, "Claude & GPT OSS", 300, 31, "2026-10-17T09:17:05Z"),
			liveWindow(t, "Gemini", 300, 5, "2026-10-17T08:47:44Z"),
		},
	}
	if switched := pinHeadlineWindow(prev, curr); switched {
		t.Fatal("Gemini still reported: reorder must not be a switch")
	}
	if curr.HeadlineWindowLabel != "Gemini" || curr.UsedPercent != 5 {
		t.Fatalf("pin did not keep the Gemini pool: %+v", curr)
	}
}

// A same-minutes pool flip is a window switch when the pool actually vanishes
// (live antigravity 04:24:50Z: Gemini gone, Claude & GPT OSS 31 remains at the
// same 300 minutes), even with no resets_at change to key on.
func TestCreateEdge_SameMinutesPoolFlipIsWindowSwitch(t *testing.T) {
	plan := DefaultPlans()["antigravity"]
	reset := mustParseTime(t, "2026-10-17T09:17:05Z")
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300, ResetsAt: &reset,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:50Z"),
		UsedPercent: 31, WindowMinutes: 300, ResetsAt: &reset,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
	}
	edge := (&Tracker{}).createEdge(plan, prev, curr, false)
	if !edge.WindowSwitch {
		t.Fatal("same-minutes pool identity change must mark WindowSwitch")
	}
	if edge.IsReset {
		t.Error("an upward window switch is not a reset")
	}
	if edge.HeadlineWindowLabel != "Claude & GPT OSS" || edge.HeadlineWindowRule != headlineRuleConfigured {
		t.Errorf("edge does not carry the headline window identity: %+v", edge)
	}
}

// A genuine same-identity rise must keep recording as burn: the antigravity
// Claude & GPT OSS series 12 -> 21 -> 31 is real usage, not a switch.
func TestCreateEdge_SameIdentityRiseStaysBurn(t *testing.T) {
	plan := DefaultPlans()["antigravity"]
	reset := mustParseTime(t, "2026-10-17T09:17:05Z")
	tr := &Tracker{}
	for _, s := range [][2]float64{{12, 21}, {21, 31}} {
		prev := &QuotaSnapshot{
			Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:18:20Z"),
			UsedPercent: s[0], WindowMinutes: 300, ResetsAt: &reset,
			HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		}
		curr := &QuotaSnapshot{
			Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:18:50Z"),
			UsedPercent: s[1], WindowMinutes: 300, ResetsAt: &reset,
			HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		}
		edge := tr.createEdge(plan, prev, curr, false)
		if edge.WindowSwitch || edge.WindowRoll || edge.IsReset {
			t.Fatalf("same-identity rise %.0f->%.0f must stay burn, got switch=%v roll=%v reset=%v",
				s[0], s[1], edge.WindowSwitch, edge.WindowRoll, edge.IsReset)
		}
		if edge.DeltaPercent != s[1]-s[0] {
			t.Errorf("delta = %v, want %v", edge.DeltaPercent, s[1]-s[0])
		}
	}
}

// Second-scale resets_at drift on a sliding window is not a re-base: live
// antigravity moved 09:16:46 -> 09:17:05 (19s) and was wrongly marked
// window_roll, hiding a genuine 0->12 burn.
func TestCreateEdge_SecondScaleResetsDriftIsNotWindowRoll(t *testing.T) {
	plan := DefaultPlans()["antigravity"]
	driftA := mustParseTime(t, "2026-10-17T09:16:46Z")
	driftB := mustParseTime(t, "2026-10-17T09:17:05Z")
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:17:20Z"),
		UsedPercent: 0, WindowMinutes: 300, ResetsAt: &driftA,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:17:51Z"),
		UsedPercent: 12, WindowMinutes: 300, ResetsAt: &driftB,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
	}
	edge := (&Tracker{}).createEdge(plan, prev, curr, false)
	if edge.WindowRoll {
		t.Error("19s sliding-window resets drift must not be marked WindowRoll")
	}
	if edge.WindowSwitch {
		t.Error("unchanged window identity must not be marked WindowSwitch")
	}
}

// A drift that no longer re-bases attribution must not pull a stale previous
// edge into the token window: attribution begins at the current window start.
func TestCreateEdge_SlidingDriftClampsAttributionToWindowStart(t *testing.T) {
	resetsAt := mustParseTime(t, "2026-10-17T09:17:05Z") // window start 04:17:05
	windowStart := resetsAt.Add(-300 * time.Minute)
	staleEdge := mustParseTime(t, "2026-10-15T21:25:43Z")
	plan := DefaultPlans()["antigravity"]
	tr := newWindowTracker(map[string]time.Time{plan.ID: staleEdge}, []*CachedTurn{
		{Timestamp: mustParseTime(t, "2026-10-16T12:00:00Z"), Provider: "antigravity", Model: "gemini-2.5-pro", Input: 9000, Output: 9000, ID: "stale"},
		{Timestamp: windowStart.Add(time.Second), Provider: "antigravity", Model: "gemini-2.5-pro", Input: 400, Output: 50, ID: "fresh"},
	})
	driftA := mustParseTime(t, "2026-10-17T09:16:46Z")
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:17:20Z"),
		UsedPercent: 0, WindowMinutes: 300, ResetsAt: &driftA,
		HeadlineWindowLabel: "Claude & GPT OSS",
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:17:51Z"),
		UsedPercent: 12, WindowMinutes: 300, ResetsAt: &resetsAt,
		HeadlineWindowLabel: "Claude & GPT OSS",
	}
	edge := tr.createEdge(plan, prev, curr, false)
	if edge.WindowRoll {
		t.Fatal("drift must not re-base attribution")
	}
	if edge.Tokens == nil {
		t.Fatal("expected the fresh-window turn to be attributed")
	}
	if edge.Tokens.Calls != 1 || edge.Tokens.Total != 450 {
		t.Errorf("stale previous-window usage leaked into the drift edge: %+v", edge.Tokens)
	}
}

// The live antigravity 0->12 row recorded a window_roll, but its resets_at
// pair moved 30h51m29s across a 30h52m7s edge gap -- 38s short of elapsed,
// inside resetsAtDriftTolerance -- so the re-derivation reads mere drift.
// Telemetry confirms the marker is a record-time false positive there (a 19s
// resets_at slide across a 30.33s poll, ratio 0.626, while the 7-day window
// rose 0 -> 6 -> 11 -> 15% and the pool label never changed), so
// MarkWindowRolls must clear the marker and the +12% must count as burn.
// Re-deriving is the producer's own predicate; only a pair with no resets_at
// leaves the recorded marker to decide.
func TestMarkWindowRolls_RecomputesRecordedRollAgainstDrift(t *testing.T) {
	prevResets := mustParseTime(t, "2026-10-16T02:25:36Z")
	currResets := mustParseTime(t, "2026-10-17T09:17:05Z")
	older := &EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792099543-13-to-0",
		FromPercent: 13, ToPercent: 0, DeltaPercent: -13, IsReset: true,
		StartTime:    mustParseTime(t, "2026-10-15T21:25:14.00943007Z"),
		EndTime:      mustParseTime(t, "2026-10-15T21:25:43.911046807Z"),
		DurationSecs: 29.901616737, ResetsAt: &prevResets}
	newer := &EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792210671-0-to-12",
		FromPercent: 0, ToPercent: 12, DeltaPercent: 12,
		StartTime:    mustParseTime(t, "2026-10-17T04:17:20.984465278Z"),
		EndTime:      mustParseTime(t, "2026-10-17T04:17:51.31799977Z"),
		DurationSecs: 30.333534492, ResetsAt: &currResets, WindowRoll: true}

	MarkWindowRolls([]*EdgeRecord{newer, older})

	if newer.WindowRoll {
		t.Error("a recorded window_roll whose resets_at pair merely slides is drift, not a re-base: the marker must be cleared")
	}
	if !EdgeCountsAsConsumption(newer) {
		t.Error("the cleared row is real burn and must count as consumption")
	}
}

// The no-resets_at fallback: nothing can re-derive a pair that carries no
// resets_at, so the recorded marker decides and the row stays non-consumption.
func TestMarkWindowRolls_MarkedRowWithoutResetsAtStaysNonConsumption(t *testing.T) {
	older := &EdgeRecord{Plan: "metamuse-coder", EdgeID: "edge-muse-legacy-30-to-89",
		FromPercent: 30, ToPercent: 89, DeltaPercent: 59,
		StartTime:    mustParseTime(t, "2026-10-15T05:00:00Z"),
		EndTime:      mustParseTime(t, "2026-10-15T05:00:30Z"),
		DurationSecs: 30}
	newer := &EdgeRecord{Plan: "metamuse-coder", EdgeID: "edge-muse-legacy-89-to-99",
		FromPercent: 89, ToPercent: 99, DeltaPercent: 10,
		StartTime:    mustParseTime(t, "2026-10-15T05:01:00Z"),
		EndTime:      mustParseTime(t, "2026-10-15T05:01:30Z"),
		DurationSecs: 30, WindowRoll: true}

	MarkWindowRolls([]*EdgeRecord{newer, older})

	if !newer.WindowRoll {
		t.Fatal("a marked row with no resets_at cannot be re-derived and must keep its marker")
	}
	if EdgeCountsAsConsumption(newer) {
		t.Error("an un-re-derivable marked row contributes no consumption")
	}
}

// The negative control: the antigravity genuine burst is the unmarked
// 12->21->31 pair, which carries no marker and whose resets_at never moves, so
// it is real burn and must keep counting in full after the marker rule lands.
func TestMarkWindowRolls_UnmarkedGenuineBurnStillCounts(t *testing.T) {
	resets := mustParseTime(t, "2026-10-17T09:17:05Z")
	roll := &EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792210671-0-to-12",
		FromPercent: 0, ToPercent: 12, DeltaPercent: 12,
		StartTime:    mustParseTime(t, "2026-10-17T04:17:20.984465278Z"),
		EndTime:      mustParseTime(t, "2026-10-17T04:17:51.31799977Z"),
		DurationSecs: 30.333534492, ResetsAt: &resets, WindowRoll: true}
	step1 := &EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792210730-12-to-21",
		FromPercent: 12, ToPercent: 21, DeltaPercent: 9,
		StartTime:    mustParseTime(t, "2026-10-17T04:18:20.680398319Z"),
		EndTime:      mustParseTime(t, "2026-10-17T04:18:50.938996766Z"),
		DurationSecs: 30.258598447, ResetsAt: &resets}
	step2 := &EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792210790-21-to-31",
		FromPercent: 21, ToPercent: 31, DeltaPercent: 10,
		StartTime:    mustParseTime(t, "2026-10-17T04:19:20.304017181Z"),
		EndTime:      mustParseTime(t, "2026-10-17T04:19:50.518544667Z"),
		DurationSecs: 30.214527486, ResetsAt: &resets}

	MarkWindowRolls([]*EdgeRecord{step2, step1, roll})

	if step1.WindowRoll || step2.WindowRoll {
		t.Fatalf("unmarked same-window burn must not be marked as a roll: step1=%v step2=%v", step1.WindowRoll, step2.WindowRoll)
	}
	consumed := 0.0
	for _, e := range []*EdgeRecord{roll, step1, step2} {
		if EdgeCountsAsConsumption(e) {
			consumed += e.DeltaPercent
		}
	}
	if consumed != 19 {
		t.Errorf("the trio must contribute 19%% (the 12%% re-base plus the 9%%+10%% burst), got %v%%", consumed)
	}
	if EdgeCountsAsConsumption(roll) {
		t.Errorf("the recorded 0->12 re-base must contribute no consumption")
	}
}

// The inference still fills the gap it exists for: a legacy row recorded before
// the marker existed re-bases resets_at well beyond the edge span, so
// MarkWindowRolls marks it and it contributes no consumption.
func TestMarkWindowRolls_InferenceMarksUnmarkedLegacyRoll(t *testing.T) {
	prevResets := mustParseTime(t, "2026-10-15T05:03:04Z")
	currResets := mustParseTime(t, "2026-10-15T10:03:04Z")
	older := &EdgeRecord{Plan: "metamuse-coder", EdgeID: "edge-muse-legacy-29-to-30",
		FromPercent: 29, ToPercent: 30, DeltaPercent: 1,
		StartTime:    mustParseTime(t, "2026-10-15T04:59:30Z"),
		EndTime:      mustParseTime(t, "2026-10-15T05:00:00Z"),
		DurationSecs: 30, ResetsAt: &prevResets}
	newer := &EdgeRecord{Plan: "metamuse-coder", EdgeID: "edge-muse-legacy-30-to-89",
		FromPercent: 30, ToPercent: 89, DeltaPercent: 59,
		StartTime:    mustParseTime(t, "2026-10-15T05:00:00Z"),
		EndTime:      mustParseTime(t, "2026-10-15T05:00:30Z"),
		DurationSecs: 30, ResetsAt: &currResets}

	MarkWindowRolls([]*EdgeRecord{newer, older})

	if !newer.WindowRoll {
		t.Fatal("an unmarked legacy row whose resets_at re-based must still be inferred as a roll")
	}
	if EdgeCountsAsConsumption(newer) {
		t.Error("an inferred roll contributes no consumption")
	}
	if older.WindowRoll || !EdgeCountsAsConsumption(older) {
		t.Errorf("the same-window legacy step must keep counting: roll=%v", older.WindowRoll)
	}
}

// Old edge rows that predate the switch/identity fields still parse and keep
// their recorded fields (backward-compatible JSON).
func TestEdgeRecordJSON_OldRowsWithoutSwitchFields(t *testing.T) {
	raw := []byte(`{"plan":"muse-code","edge_id":"e-old","from_percent":11,"to_percent":99,"delta_percent":88,"is_reset":false,"start_time":"2026-10-17T18:40:02Z","end_time":"2026-10-17T18:40:32Z","duration_secs":30,"window_minutes":10080,"resets_at":"2026-10-19T00:00:00Z","window_roll":true,"source":"ai-usagebar"}`)
	var e EdgeRecord
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("old row must parse: %v", err)
	}
	if e.WindowSwitch || e.HeadlineWindowLabel != "" || e.HeadlineWindowRule != "" {
		t.Errorf("absent fields must decode to zero values, got %+v", e)
	}
	if !e.WindowRoll || e.ToPercent != 99 {
		t.Errorf("recorded fields must survive: %+v", e)
	}
}

// Registry.WindowMinutes must resolve plan aliases through NormalizePlanID so
// muse-code (the live muse telemetry id) gets its configured 300-minute window
// instead of falling through to 0 (which read as rule 'shortest').
func TestWindowMinutes_NormalizesPlanAliases(t *testing.T) {
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	for _, id := range []string{"metamuse-coder", "muse-code", "muse", "metamuse"} {
		if got := reg.WindowMinutes(id); got != 300 {
			t.Errorf("Registry.WindowMinutes(%q) = %d, want 300", id, got)
		}
		if got := builtinWindowMinutes(id); got != 300 {
			t.Errorf("builtinWindowMinutes(%q) = %d, want 300", id, got)
		}
	}
	if got := reg.WindowMinutes("openai"); got != 300 {
		t.Errorf("Registry.WindowMinutes(\"openai\") = %d, want 300", got)
	}
	if got := builtinWindowMinutes("openai"); got != 300 {
		t.Errorf("builtinWindowMinutes(\"openai\") = %d, want 300", got)
	}
	if got := reg.WindowMinutes("unknown-dynamic"); got != 0 {
		t.Errorf("unknown dynamic plan must resolve 0, got %d", got)
	}
}
