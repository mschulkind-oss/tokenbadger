package quota

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// consumptionEdge builds one edge for the consumption-walk fixtures.
func consumptionEdge(t *testing.T, plan string, from, to float64, at string) *EdgeRecord {
	t.Helper()
	return &EdgeRecord{
		Plan:         plan,
		FromPercent:  from,
		ToPercent:    to,
		DeltaPercent: to - from,
		StartTime:    mustParseTime(t, at),
		EndTime:      mustParseTime(t, at),
		DurationSecs: 30,
	}
}

// ITEM96: the ceiling walk, not the sum, is the one consumption definition.
// The plain sum counts a window opening as burn; the walk credits only burn
// above the level the window already reported.
func TestConsumptionWithinWindow_CountsOnlyBurnAboveTheCeiling(t *testing.T) {
	edges := []*EdgeRecord{
		consumptionEdge(t, "openai-codex", 1, 11, "2026-10-17T10:00:00Z"),
		consumptionEdge(t, "openai-codex", 11, 99, "2026-10-17T10:30:00Z"),
		{Plan: "openai-codex", FromPercent: 99, ToPercent: 5, DeltaPercent: -94, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T11:00:00Z"), EndTime: mustParseTime(t, "2026-10-17T11:00:30Z")},
		consumptionEdge(t, "openai-codex", 5, 105, "2026-10-17T11:30:00Z"),
	}
	if got, want := ConsumptionWithinWindow(edges), 104.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (10+88, then only the 6 points above the reset's 99 ceiling)", got, want)
	}
	// The same rows summed are 10+88+100 = 198: the reset's window opening
	// re-reports the level the window already reached, so it is not burn.
	sum := 0.0
	for _, e := range edges {
		if EdgeCountsAsConsumption(e) {
			sum += e.DeltaPercent
		}
	}
	if sum != 198 {
		t.Fatalf("fixture guard: plain sum = %v, want 198 (the sum must differ from the walk)", sum)
	}
}

// ITEM96: the ceiling is per plan. A single shared ceiling fails in both
// directions once two plans interleave: another plan's reset leaves a 100
// ceiling that swallows a 0->99 window opening (under-count), and another
// plan's proven restart clears a ceiling that a dip had set (over-count).
func TestConsumptionWithinWindow_CeilingIsPerPlan(t *testing.T) {
	// Under-count: openai-codex's reset leaves a ceiling at 100, so a shared
	// walk drops metamuse-coder's 99-point window opening entirely.
	underCount := []*EdgeRecord{
		consumptionEdge(t, "openai-codex", 40, 100, "2026-10-17T10:00:00Z"),
		{Plan: "openai-codex", FromPercent: 100, ToPercent: 0, DeltaPercent: -100, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T10:10:00Z"), EndTime: mustParseTime(t, "2026-10-17T10:10:30Z")},
		consumptionEdge(t, "metamuse-coder", 0, 99, "2026-10-17T10:20:00Z"),
	}
	if got, want := ConsumptionWithinWindow(underCount), 159.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (60 for openai-codex + 99 for metamuse-coder; a shared ceiling reports 60)", got, want)
	}

	// Over-count: metamuse-coder's dip sets a ceiling at 50, then
	// openai-codex's proven restart must clear only its own ceiling, so the
	// 45->52 recovery adds 2, not 7.
	prevResets := mustParseTime(t, "2026-10-17T09:00:00Z")
	currResets := mustParseTime(t, "2026-10-17T14:00:00Z")
	overCount := []*EdgeRecord{
		{Plan: "openai-codex", FromPercent: 40, ToPercent: 100, DeltaPercent: 60,
			StartTime: mustParseTime(t, "2026-10-17T09:59:30Z"), EndTime: mustParseTime(t, "2026-10-17T10:00:00Z"), ResetsAt: &prevResets},
		{Plan: "metamuse-coder", FromPercent: 50, ToPercent: 45, DeltaPercent: -5, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T10:10:00Z"), EndTime: mustParseTime(t, "2026-10-17T10:10:30Z")},
		{Plan: "openai-codex", FromPercent: 100, ToPercent: 0, DeltaPercent: -100, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T10:20:00Z"), EndTime: mustParseTime(t, "2026-10-17T10:20:30Z"), ResetsAt: &currResets},
		consumptionEdge(t, "metamuse-coder", 45, 52, "2026-10-17T10:30:00Z"),
	}
	if got, want := ConsumptionWithinWindow(overCount), 62.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (60 + the dip's 2-point recovery; a shared ceiling cleared by openai-codex's restart adds 7)", got, want)
	}
}

// ITEM96 negative control: a dip inside one window must not clear the ceiling,
// or the recovery double-counts. The net level change is 40 -> 52 = 12; the
// walk gives 5+5+2 = 12, while clearing on the dip would give 5+5+7 = 17.
func TestConsumptionWithinWindow_DipDoesNotDoubleCountTheRecovery(t *testing.T) {
	edges := []*EdgeRecord{
		consumptionEdge(t, "metamuse-coder", 40, 45, "2026-10-17T10:00:00Z"),
		consumptionEdge(t, "metamuse-coder", 45, 50, "2026-10-17T10:30:00Z"),
		{Plan: "metamuse-coder", FromPercent: 50, ToPercent: 45, DeltaPercent: -5, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T11:00:00Z"), EndTime: mustParseTime(t, "2026-10-17T11:00:30Z")},
		consumptionEdge(t, "metamuse-coder", 45, 52, "2026-10-17T11:30:00Z"),
	}
	if got, want := ConsumptionWithinWindow(edges), 12.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (the dip raises the ceiling, it does not restart the window)", got, want)
	}
}

// ITEM96: an unproven re-base is not a restart. A 100->0 drop with no resets_at
// re-base and no marker leaves the ceiling at 100, so the 0->100 poll that the
// ceiling was built for adds nothing. A proven restart is the opposite case and
// is pinned separately.
func TestConsumptionWithinWindow_UnprovenRebaseAddsNoBurn(t *testing.T) {
	edges := []*EdgeRecord{
		consumptionEdge(t, "openai-codex", 40, 100, "2026-10-17T10:00:00Z"),
		{Plan: "openai-codex", FromPercent: 100, ToPercent: 0, DeltaPercent: -100, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T10:30:00Z"), EndTime: mustParseTime(t, "2026-10-17T10:30:30Z")},
		consumptionEdge(t, "openai-codex", 0, 100, "2026-10-17T11:00:00Z"),
	}
	if got, want := ConsumptionWithinWindow(edges), 60.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (60 to the first 100, then the re-base adds 0, not 100)", got, want)
	}
}

// ITEM96: the restart decision is observable exactly when a reset drops the
// level and the following rise stays under the level the reset left behind.
// A proven resets_at re-base clears the ceiling, so the new window's burn
// counts from its own zero.
func TestConsumptionWithinWindow_ProvenRestartClearsTheCeiling(t *testing.T) {
	prevResets := mustParseTime(t, "2026-10-17T09:00:00Z")
	currResets := mustParseTime(t, "2026-10-17T14:00:00Z")
	proven := []*EdgeRecord{
		{Plan: "openai-codex", FromPercent: 40, ToPercent: 100, DeltaPercent: 60,
			StartTime: mustParseTime(t, "2026-10-17T09:59:30Z"), EndTime: mustParseTime(t, "2026-10-17T10:00:00Z"), ResetsAt: &prevResets},
		{Plan: "openai-codex", FromPercent: 100, ToPercent: 0, DeltaPercent: -100, IsReset: true,
			StartTime: mustParseTime(t, "2026-10-17T10:00:00Z"), EndTime: mustParseTime(t, "2026-10-17T10:00:30Z"), ResetsAt: &currResets},
		{Plan: "openai-codex", FromPercent: 0, ToPercent: 100, DeltaPercent: 100,
			StartTime: mustParseTime(t, "2026-10-17T10:00:30Z"), EndTime: mustParseTime(t, "2026-10-17T10:01:00Z"), ResetsAt: &currResets},
	}
	// resets_at jumped 5h across a 30s poll, so the window really restarted and
	// the whole 100 points belong to the new window.
	if got, want := ConsumptionWithinWindow(proven), 160.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (a resets_at re-base restarts the scale)", got, want)
	}
	// Same rows with no re-base: the reset leaves a ceiling at 100, so the
	// 0->100 poll restores a level already reported and adds nothing.
	unproven := []*EdgeRecord{proven[0], proven[1], proven[2]}
	unproven[1].ResetsAt = &prevResets
	unproven[2].ResetsAt = &prevResets
	if got, want := ConsumptionWithinWindow(unproven), 60.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v without a re-base (the 0->100 re-base must not count 100)", got, want)
	}
}

// ITEM96: the walk re-derives the re-base from resets_at rather than trusting a
// recorded marker, exactly as MarkWindowRolls and CheckEdgesContinuity do, so a
// legacy drift marker cannot clear the ceiling and inflate the figure.
func TestConsumptionWithinWindow_ReDerivesLegacyDriftMarker(t *testing.T) {
	prevResets := mustParseTime(t, "2026-10-17T09:00:00Z")
	currResets := mustParseTime(t, "2026-10-17T10:00:04Z")
	older := &EdgeRecord{Plan: "openai-codex", FromPercent: 40, ToPercent: 100, DeltaPercent: 60,
		StartTime: mustParseTime(t, "2026-10-17T08:59:56Z"), EndTime: mustParseTime(t, "2026-10-17T09:00:26Z"), ResetsAt: &prevResets}
	// resets_at moved 1h00m04s across the same 1h00m04s span: a slide, not a
	// re-base, so the recorded marker is a legacy false positive.
	reset := &EdgeRecord{Plan: "openai-codex", FromPercent: 100, ToPercent: 0, DeltaPercent: -100, IsReset: true, WindowRoll: true,
		StartTime: mustParseTime(t, "2026-10-17T10:00:00Z"), EndTime: mustParseTime(t, "2026-10-17T10:00:30Z"), ResetsAt: &currResets}
	rise := &EdgeRecord{Plan: "openai-codex", FromPercent: 0, ToPercent: 100, DeltaPercent: 100,
		StartTime: mustParseTime(t, "2026-10-17T10:00:30Z"), EndTime: mustParseTime(t, "2026-10-17T10:01:00Z"), ResetsAt: &currResets}
	edges := []*EdgeRecord{older, reset, rise}

	if got, want := ConsumptionWithinWindow(edges), 60.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (resets_at proves drift, so the recorded marker must not clear the ceiling)", got, want)
	}
	MarkWindowRolls(edges)
	if reset.WindowRoll {
		t.Fatal("fixture guard: MarkWindowRolls must clear the drift marker")
	}
	if got, want := ConsumptionWithinWindow(edges), 60.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v after the marker is cleared", got, want)
	}
}

// ITEM97: a gap recovery is not burn. The +99 accumulated over a collection
// hole is unobserved usage, so the one non-consumption predicate must drop it
// exactly as the doctor's audit does. The negative control is the real burst
// that merely followed the gap: it still counts in full.
func TestConsumptionWithinWindow_ExcludesGapRecovery(t *testing.T) {
	gap := &EdgeRecord{Plan: "metamuse-coder", EdgeID: "edge-metamuse-coder-1792270110-0-to-99",
		FromPercent: 0, ToPercent: 99, DeltaPercent: 99, GapRecovery: true, GapSecs: 154605,
		StartTime: mustParseTime(t, "2026-10-16T02:00:00Z"), EndTime: mustParseTime(t, "2026-10-17T21:00:00Z"), DurationSecs: 154605}
	burst := &EdgeRecord{Plan: "metamuse-coder", EdgeID: "edge-metamuse-coder-1792270140-99-to-104",
		FromPercent: 99, ToPercent: 104, DeltaPercent: 5,
		StartTime: mustParseTime(t, "2026-10-17T21:00:30Z"), EndTime: mustParseTime(t, "2026-10-17T21:01:00Z"), DurationSecs: 30}
	edges := []*EdgeRecord{gap, burst}

	if EdgeCountsAsConsumption(gap) {
		t.Error("a gap_recovery edge is not observed burn and must not count as consumption")
	}
	if EdgeIsCalibratedStep(&EdgeRecord{DeltaPercent: 1.0, GapRecovery: true}) {
		t.Error("a gap_recovery edge must not count as a calibrated step either: the step count composes the same predicate")
	}
	// The ceiling seeded by the gap is 99, so the genuine +5 that followed it
	// still counts in full.
	if got, want := ConsumptionWithinWindow(edges), 5.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (the gap's +99 is unobserved, the burst's +5 is real)", got, want)
	}
}

// ITEM96/ITEM97: the total is identical whether or not a row carries edge_id or
// plan. The live log's first 137 rows use the legacy schema
// (timestamp/previous_percent/new_percent) and are worth +159.0; a future
// schema assumption that keyed on edge_id or plan would silently drop them, and
// that is the discrepancy that made three lanes disagree by exactly 159 points.
// The Go reader already includes them (UnmarshalJSON defaults plan and derives
// delta_percent), so this test is green today; it exists to keep it that way.
func TestConsumptionWithinWindow_LegacySchemaRowsCountIdentically(t *testing.T) {
	legacy := []byte(`[
		{"timestamp":"2026-10-08T02:06:14Z","previous_percent":10,"new_percent":23,"delta_percent":13,"start_timestamp":"2026-10-07T22:17:38Z"},
		{"timestamp":"2026-10-08T03:08:48Z","previous_percent":23,"new_percent":24,"delta_percent":1,"start_timestamp":"2026-10-08T02:25:50Z"},
		{"timestamp":"2026-10-08T04:08:48Z","previous_percent":24,"new_percent":30,"delta_percent":6,"start_timestamp":"2026-10-08T03:08:48Z"},
		{"timestamp":"2026-10-08T05:08:48Z","previous_percent":30,"new_percent":0,"delta_percent":-30,"start_timestamp":"2026-10-08T04:08:48Z"},
		{"timestamp":"2026-10-08T06:08:48Z","previous_percent":0,"new_percent":12,"delta_percent":12,"start_timestamp":"2026-10-08T05:08:48Z"}
	]`)
	modern := []byte(`[
		{"plan":"openai-codex","edge_id":"edge-openai-codex-1-10-to-23","from_percent":10,"to_percent":23,"delta_percent":13,"start_time":"2026-10-07T22:17:38Z","end_time":"2026-10-08T02:06:14Z"},
		{"plan":"openai-codex","edge_id":"edge-openai-codex-2-23-to-24","from_percent":23,"to_percent":24,"delta_percent":1,"start_time":"2026-10-08T02:25:50Z","end_time":"2026-10-08T03:08:48Z"},
		{"plan":"openai-codex","edge_id":"edge-openai-codex-3-24-to-30","from_percent":24,"to_percent":30,"delta_percent":6,"start_time":"2026-10-08T03:08:48Z","end_time":"2026-10-08T04:08:48Z"},
		{"plan":"openai-codex","edge_id":"edge-openai-codex-4-30-to-0","from_percent":30,"to_percent":0,"delta_percent":-30,"is_reset":true,"start_time":"2026-10-08T04:08:48Z","end_time":"2026-10-08T05:08:48Z"},
		{"plan":"openai-codex","edge_id":"edge-openai-codex-5-0-to-12","from_percent":0,"to_percent":12,"delta_percent":12,"start_time":"2026-10-08T05:08:48Z","end_time":"2026-10-08T06:08:48Z"}
	]`)

	parse := func(raw []byte) []*EdgeRecord {
		t.Helper()
		var out []*EdgeRecord
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("parse fixture: %v", err)
		}
		return out
	}
	legacyEdges, modernEdges := parse(legacy), parse(modern)

	if got := ConsumptionWithinWindow(legacyEdges); got != ConsumptionWithinWindow(modernEdges) {
		t.Errorf("legacy total = %v, modern total = %v: a row's schema must not change its consumption",
			got, ConsumptionWithinWindow(modernEdges))
	}
	// 13+1+6, then the reset's 30 ceiling absorbs the 0->12: a reader that
	// ignored the legacy previous_percent/new_percent would see a 0 ceiling
	// there and report 32 instead of 20.
	if got, want := ConsumptionWithinWindow(legacyEdges), 20.0; got != want {
		t.Errorf("legacy total = %v, want %v (no row may be dropped or mis-read for lacking edge_id/plan)", got, want)
	}
	for _, e := range legacyEdges {
		if e.DeltaPercent > 0 && !EdgeCountsAsConsumption(e) {
			t.Errorf("legacy burn row %+v must count as consumption", e)
		}
		if e.Plan != "openai-codex" {
			t.Errorf("legacy row plan = %q, want the openai-codex default", e.Plan)
		}
		if e.FromPercent == 0 && e.ToPercent == 0 && e.DeltaPercent != 0 {
			t.Errorf("legacy row %+v lost its previous_percent/new_percent", e)
		}
	}
}

// ITEM96: MarkWindowRolls normalizes its own input, so the replay orientation
// that reported 1583.0 instead of the production 1327.0 cannot recur. The walk
// only means anything newest-first; replaying the log oldest-first paired each
// edge with its older neighbor and moved exactly the rows whose resets_at pair
// the re-derivation decides.
func TestMarkWindowRolls_OrderInsensitiveAfterNormalization(t *testing.T) {
	prevResets := mustParseTime(t, "2026-10-15T05:00:04Z")
	currResets := mustParseTime(t, "2026-10-15T10:00:04Z")
	build := func() []*EdgeRecord {
		return []*EdgeRecord{
			{Plan: "metamuse-coder", EdgeID: "a", FromPercent: 28, ToPercent: 29, DeltaPercent: 1,
				StartTime: mustParseTime(t, "2026-10-15T04:59:00Z"), EndTime: mustParseTime(t, "2026-10-15T04:59:30Z")},
			{Plan: "metamuse-coder", EdgeID: "b", FromPercent: 29, ToPercent: 30, DeltaPercent: 1,
				StartTime: mustParseTime(t, "2026-10-15T04:59:30Z"), EndTime: mustParseTime(t, "2026-10-15T05:00:00Z"), ResetsAt: &prevResets},
			{Plan: "metamuse-coder", EdgeID: "c", FromPercent: 30, ToPercent: 89, DeltaPercent: 59,
				StartTime: mustParseTime(t, "2026-10-15T05:00:00Z"), EndTime: mustParseTime(t, "2026-10-15T05:00:30Z"), ResetsAt: &currResets},
		}
	}
	newest := build()
	oldest := build()
	for i, j := 0, len(oldest)-1; i < j; i, j = i+1, j-1 {
		oldest[i], oldest[j] = oldest[j], oldest[i]
	}

	MarkWindowRolls(newest)
	MarkWindowRolls(oldest)

	rolls := func(edges []*EdgeRecord) map[string]bool {
		out := map[string]bool{}
		for _, e := range edges {
			out[e.EdgeID] = e.WindowRoll
		}
		return out
	}
	newestRolls, oldestRolls := rolls(newest), rolls(oldest)
	for id, want := range newestRolls {
		if got := oldestRolls[id]; got != want {
			t.Errorf("edge %s: window_roll = %v oldest-first, %v newest-first; the order must not decide", id, got, want)
		}
	}
	if !newestRolls["c"] {
		t.Fatal("fixture guard: the 30->89 edge spanning the resets_at re-base must be a roll")
	}
	if got, want := ConsumptionWithinWindow(newest), ConsumptionWithinWindow(oldest); got != want {
		t.Errorf("consumption = %v newest-first, %v oldest-first; the order must not decide", got, want)
	}
}

// ITEM96: ReadEdges is the contract MarkWindowRolls now enforces for itself;
// every production caller feeds it straight through, so pin the orientation it
// actually returns.
func TestReadEdges_ReturnsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_edges.jsonl")
	log := `{"plan":"openai-codex","edge_id":"e1","from_percent":10,"to_percent":11,"delta_percent":1,"start_time":"2026-10-17T10:00:00Z","end_time":"2026-10-17T10:00:30Z"}
{"plan":"openai-codex","edge_id":"e2","from_percent":11,"to_percent":12,"delta_percent":1,"start_time":"2026-10-17T10:01:00Z","end_time":"2026-10-17T10:01:30Z"}
`
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatalf("write edges: %v", err)
	}
	edges, err := (&Tracker{edgesLog: path}).ReadEdges(0, "")
	if err != nil {
		t.Fatalf("ReadEdges: %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("rows = %d, want 2", len(edges))
	}
	if edges[0].EdgeID != "e2" || edges[1].EdgeID != "e1" {
		t.Errorf("ReadEdges order = %s,%s; want e2,e1 (newest first)", edges[0].EdgeID, edges[1].EdgeID)
	}
}
