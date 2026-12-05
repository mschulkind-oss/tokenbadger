package quota

import (
	"path/filepath"
	"testing"
	"time"
)

// backfillTestCache builds an in-memory session cache holding the given turns,
// mirroring what a scan of the configured session roots would index.
func backfillTestCache(turns []*CachedTurn) *SessionCache {
	sc := &SessionCache{files: map[string]*FileMetadata{}}
	if len(turns) > 0 {
		sc.files["s.jsonl"] = &FileMetadata{Path: "s.jsonl", Turns: turns}
	}
	return sc
}

func backfillTestRegistry(t *testing.T) *Registry {
	t.Helper()
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("failed to create registry: %v", err)
	}
	return reg
}

func edgeByID(t *testing.T, got []EdgeTokenBackfill, id string) EdgeTokenBackfill {
	t.Helper()
	for _, e := range got {
		if e.EdgeID == id {
			return e
		}
	}
	t.Fatalf("no backfill result for edge %q", id)
	return EdgeTokenBackfill{}
}

// A recorded edge whose window contains turns gains the aggregated attribution.
func TestBackfillAttributesTurnsInWindow(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-15T18:00:00Z")
	t1 := mustParseTime(t, "2026-10-15T18:41:00Z")
	turn := mustParseTime(t, "2026-10-15T18:30:00Z")

	sc := backfillTestCache([]*CachedTurn{
		{Timestamp: turn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 1000, CacheRead: 200, Output: 300, ID: "a"},
		{Timestamp: turn.Add(30 * time.Second), Provider: "openai-codex", Model: "gpt-6.1-sol", Input: 2000, Output: 100, ID: "b"},
		{Timestamp: turn.Add(-time.Hour), Provider: "openai-codex", Model: "gpt-6-astra", Input: 9999, Output: 9999, ID: "before-window"},
	})
	edges := []*EdgeRecord{
		{Plan: "openai-codex", EdgeID: "e1", FromPercent: 39, ToPercent: 41, DeltaPercent: 2, StartTime: t0, EndTime: t1},
	}

	got := BackfillEdges(edges, sc, backfillTestRegistry(t))
	e := edgeByID(t, got, "e1")
	if e.Tokens == nil {
		t.Fatal("window containing turns was not attributed")
	}
	if e.Tokens.Calls != 2 || e.Tokens.Total != 3600 {
		t.Errorf("expected 2 calls totalling 3600, got %+v", e.Tokens)
	}
	assertModelsSumToTokens(t, &EdgeRecord{Tokens: e.Tokens, Models: e.Models})
}

// A window with no matching turns yields nil Tokens, never a zero-valued
// breakdown pretending to be a measurement.
func TestBackfillOmitsTokensWhenWindowEmpty(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-15T18:00:00Z")
	t1 := mustParseTime(t, "2026-10-15T18:05:00Z")

	sc := backfillTestCache([]*CachedTurn{
		{Timestamp: mustParseTime(t, "2026-10-15T10:00:00Z"), Provider: "openai-codex", Model: "gpt-6-astra", Input: 500, Output: 500, ID: "elsewhere"},
	})
	edges := []*EdgeRecord{
		{Plan: "openai-codex", EdgeID: "e1", FromPercent: 39, ToPercent: 41, DeltaPercent: 2, StartTime: t0, EndTime: t1},
	}

	got := BackfillEdges(edges, sc, backfillTestRegistry(t))
	e := edgeByID(t, got, "e1")
	if e.Tokens != nil {
		t.Errorf("empty window must yield nil Tokens, got %+v", e.Tokens)
	}
	if len(e.Models) != 0 {
		t.Errorf("empty window must yield no per-model entries, got %v", e.Models)
	}
}

// A reset edge is not attributed, and the reset boundary must not let a later
// edge pull in usage recorded before the reset.
func TestBackfillResetEdgeDoesNotAttributeAcrossBoundary(t *testing.T) {
	normalEnd := mustParseTime(t, "2026-10-15T10:00:00Z")
	preResetTurn := mustParseTime(t, "2026-10-15T11:30:00Z")
	resetStart := mustParseTime(t, "2026-10-15T12:00:00Z")
	resetEnd := mustParseTime(t, "2026-10-15T12:05:00Z")
	postResetTurn := mustParseTime(t, "2026-10-15T12:10:00Z")
	nextEnd := mustParseTime(t, "2026-10-15T12:30:00Z")

	sc := backfillTestCache([]*CachedTurn{
		{Timestamp: preResetTurn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 99999, Output: 99999, ID: "pre-reset"},
		{Timestamp: postResetTurn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 400, Output: 50, ID: "post-reset"},
	})
	edges := []*EdgeRecord{
		{Plan: "openai-codex", EdgeID: "e0", FromPercent: 38, ToPercent: 39, DeltaPercent: 1, StartTime: mustParseTime(t, "2026-10-15T09:55:00Z"), EndTime: normalEnd},
		{Plan: "openai-codex", EdgeID: "e1", FromPercent: 90, ToPercent: 5, DeltaPercent: -85, IsReset: true, StartTime: resetStart, EndTime: resetEnd},
		{Plan: "openai-codex", EdgeID: "e2", FromPercent: 5, ToPercent: 6, DeltaPercent: 1, StartTime: resetEnd, EndTime: nextEnd},
	}

	got := BackfillEdges(edges, sc, backfillTestRegistry(t))

	reset := edgeByID(t, got, "e1")
	if reset.Tokens != nil || len(reset.Models) != 0 {
		t.Errorf("reset edge must not be attributed, got tokens=%+v models=%v", reset.Tokens, reset.Models)
	}

	next := edgeByID(t, got, "e2")
	if next.Tokens == nil {
		t.Fatal("expected post-reset window to be attributed")
	}
	if next.Tokens.Calls != 1 || next.Tokens.Total != 450 {
		t.Errorf("pre-reset usage leaked across the reset boundary: %+v", next.Tokens)
	}
	if !next.WindowStart.Equal(resetEnd) {
		t.Errorf("post-reset window must start at the reset edge end %v, got %v", resetEnd, next.WindowStart)
	}
}

// A resets_at window roll re-based the quota window, so attribution must start
// at the new window, not at the previous recorded edge in the old window.
func TestBackfillWindowRollExcludesPreviousWindowUsage(t *testing.T) {
	rollA := mustParseTime(t, "2026-10-15T05:03:04Z")
	rollB := mustParseTime(t, "2026-10-15T10:03:04Z")
	newWindowStart := rollB.Add(-300 * time.Minute)
	staleTurn := newWindowStart.Add(-time.Minute)
	freshTurn := newWindowStart.Add(time.Second)

	sc := backfillTestCache([]*CachedTurn{
		{Timestamp: staleTurn, Provider: "metamuse", Model: "muse-spark-1.3-contributor", Input: 1111, Output: 1111, ID: "old-window"},
		{Timestamp: freshTurn, Provider: "metamuse", Model: "muse-spark-1.3-contributor", Input: 700, Output: 30, ID: "new-window"},
	})
	edges := []*EdgeRecord{
		{Plan: "metamuse-coder", EdgeID: "e0", FromPercent: 30, ToPercent: 31, DeltaPercent: 1,
			StartTime: mustParseTime(t, "2026-10-15T05:02:43Z"), EndTime: mustParseTime(t, "2026-10-15T05:03:13Z"),
			WindowMinutes: 300, ResetsAt: &rollA},
		{Plan: "metamuse-coder", EdgeID: "e1", FromPercent: 30, ToPercent: 89, DeltaPercent: 59,
			StartTime: mustParseTime(t, "2026-10-15T05:03:13Z"), EndTime: mustParseTime(t, "2026-10-15T10:03:13Z"),
			WindowMinutes: 300, ResetsAt: &rollB},
	}

	got := BackfillEdges(edges, sc, backfillTestRegistry(t))
	e := edgeByID(t, got, "e1")
	if !e.WindowStart.Equal(newWindowStart) {
		t.Errorf("roll window start must be %v, got %v", newWindowStart, e.WindowStart)
	}
	if e.Tokens == nil {
		t.Fatal("expected tokens from the new window")
	}
	if e.Tokens.Calls != 1 || e.Tokens.Total != 730 {
		t.Errorf("old-window usage leaked into the roll edge: %+v", e.Tokens)
	}
	assertModelsSumToTokens(t, &EdgeRecord{Tokens: e.Tokens, Models: e.Models})
}

// Edge-to-edge chaining: a turn between a recorded edge and an intervening poll
// still belongs to the next edge's window.
func TestBackfillChainsBetweenRecordedEdges(t *testing.T) {
	prevEdgeEnd := mustParseTime(t, "2026-10-15T18:00:00Z")
	poll := mustParseTime(t, "2026-10-15T18:40:00Z")
	end := mustParseTime(t, "2026-10-15T18:41:00Z")
	turn := mustParseTime(t, "2026-10-15T18:30:00Z")

	sc := backfillTestCache([]*CachedTurn{
		{Timestamp: turn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 1000, Output: 300, ID: "between"},
	})
	edges := []*EdgeRecord{
		{Plan: "openai-codex", EdgeID: "e0", FromPercent: 38, ToPercent: 39, DeltaPercent: 1, StartTime: prevEdgeEnd.Add(-time.Minute), EndTime: prevEdgeEnd},
		{Plan: "openai-codex", EdgeID: "e1", FromPercent: 39, ToPercent: 40, DeltaPercent: 1, StartTime: poll, EndTime: end},
	}

	got := BackfillEdges(edges, sc, backfillTestRegistry(t))
	e := edgeByID(t, got, "e1")
	if e.Tokens == nil || e.Tokens.Calls != 1 || e.Tokens.Total != 1300 {
		t.Fatalf("turn between recorded edges was not attributed to the later edge: %+v", e.Tokens)
	}
	if !e.WindowStart.Equal(prevEdgeEnd) {
		t.Errorf("chained window must start at the previous recorded edge %v, got %v", prevEdgeEnd, e.WindowStart)
	}
}

// ITEM32: a window switch is a re-measurement against a different window, not
// burn. Live recording suppresses its token attribution; the historical
// backfill must agree (an independent review saw the backfill sidecar return
// 1 call / 1000 tokens for a switch edge the live path left tokenless). The
// genuine same-identity control proves the guard does not also drop real burn.
func TestWindowSwitchAttributionAgreesLiveAndBackfill(t *testing.T) {
	plan := DefaultPlans()["openai-codex"]
	t0 := mustParseTime(t, "2026-10-15T18:00:00Z")
	t1 := mustParseTime(t, "2026-10-15T18:10:00Z")
	turn := mustParseTime(t, "2026-10-15T18:05:00Z")

	sc := backfillTestCache([]*CachedTurn{
		{Timestamp: turn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 1000, Output: 0, ID: "in-window"},
	})

	// Live: a same-minutes headline identity change is a window switch and must
	// stay tokenless even with a matching turn in the window.
	tr := &Tracker{sessionIndex: sc}
	prev := &QuotaSnapshot{Plan: "openai-codex", Timestamp: t0, UsedPercent: 12, WindowMinutes: 300,
		HeadlineWindowLabel: "Session quota", HeadlineWindowRule: headlineRuleConfigured}
	curr := &QuotaSnapshot{Plan: "openai-codex", Timestamp: t1, UsedPercent: 90, WindowMinutes: 300,
		HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: headlineRuleConfigured}
	liveSwitch := tr.createEdge(plan, prev, curr, false)
	if !liveSwitch.WindowSwitch {
		t.Fatalf("same-minutes identity change must mark WindowSwitch, got %+v", liveSwitch)
	}
	if liveSwitch.Tokens != nil {
		t.Errorf("live switch edge must stay tokenless, got %+v", liveSwitch.Tokens)
	}

	// Backfill: the equivalent recorded switch edge must agree with live.
	switchEdges := []*EdgeRecord{
		{Plan: "openai-codex", EdgeID: "sw", FromPercent: 12, ToPercent: 90, DeltaPercent: 78,
			WindowSwitch: true, StartTime: t0, EndTime: t1, HeadlineWindowLabel: "Weekly quota"},
	}
	gotSwitch := edgeByID(t, BackfillEdges(switchEdges, sc, backfillTestRegistry(t)), "sw")
	if gotSwitch.Tokens != nil || len(gotSwitch.Models) != 0 {
		t.Errorf("backfill switch edge must stay tokenless like live, got tokens=%+v models=%v", gotSwitch.Tokens, gotSwitch.Models)
	}

	// Control: a genuine same-identity burn edge is still attributed by backfill.
	burnEdges := []*EdgeRecord{
		{Plan: "openai-codex", EdgeID: "burn", FromPercent: 12, ToPercent: 13, DeltaPercent: 1,
			StartTime: t0, EndTime: t1},
	}
	gotBurn := edgeByID(t, BackfillEdges(burnEdges, sc, backfillTestRegistry(t)), "burn")
	if gotBurn.Tokens == nil {
		t.Fatal("a genuine same-identity burn edge must still be attributed")
	}
}
