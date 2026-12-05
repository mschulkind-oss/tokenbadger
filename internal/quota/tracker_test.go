package quota

import (
	"testing"
	"time"
)

// newWindowTracker builds a Tracker over an in-memory session cache with the
// given prior recorded-edge times, mirroring the state createEdge reads.
func newWindowTracker(lastEdges map[string]time.Time, turns []*CachedTurn) *Tracker {
	sc := &SessionCache{files: map[string]*FileMetadata{}}
	if len(turns) > 0 {
		sc.files["s.jsonl"] = &FileMetadata{Path: "s.jsonl", Turns: turns}
	}
	return &Tracker{
		sessionIndex: sc,
		state: &TrackerState{
			LastSnapshots: map[string]*QuotaSnapshot{},
			LastEdgeTimes: lastEdges,
		},
	}
}

func codexSnap(ts time.Time, pct float64) *QuotaSnapshot {
	return &QuotaSnapshot{Plan: "openai-codex", Timestamp: ts, UsedPercent: pct}
}

// A turn strictly between two recorded edges, with no percent change at the
// intervening poll, must be attributed to the later edge's window. The old
// per-poll window (prev.Timestamp..curr.Timestamp) dropped it entirely.
func TestCreateEdge_AttributesTurnBetweenEdgesToLaterEdge(t *testing.T) {
	prevEdge := mustParseTime(t, "2026-10-15T18:00:00Z")
	poll := mustParseTime(t, "2026-10-15T18:40:00Z") // no percent change here
	end := mustParseTime(t, "2026-10-15T18:41:00Z")
	turn := mustParseTime(t, "2026-10-15T18:30:00Z")

	if !turn.Before(poll) {
		t.Fatal("test setup: turn must predate the intervening poll")
	}

	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(map[string]time.Time{plan.ID: prevEdge}, []*CachedTurn{
		{Timestamp: turn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 1000, CacheRead: 200, Output: 300, ID: "turn-a"},
		{Timestamp: turn.Add(30 * time.Second), Provider: "openai-codex", Model: "gpt-6.1-sol", Input: 2000, Output: 100, ID: "turn-b"},
	})

	edge := tr.createEdge(plan, codexSnap(poll, 40.0), codexSnap(end, 41.0), false)

	if edge.Tokens == nil {
		t.Fatal("turn between recorded edges was not attributed to the later edge")
	}
	if edge.Tokens.Calls != 2 || edge.Tokens.Total != 3600 {
		t.Errorf("expected 2 calls totalling 3600, got %+v", edge.Tokens)
	}
	if len(edge.Models) != 2 {
		t.Fatalf("expected 2 per-model entries, got %v", edge.Models)
	}
	assertModelsSumToTokens(t, edge)
}

// A turn before the attribution window start (the previous recorded edge) is
// excluded even when it falls after the previous poll's snapshot.
func TestCreateEdge_ExcludesTurnBeforeWindowStart(t *testing.T) {
	prevEdge := mustParseTime(t, "2026-10-15T18:30:00Z")
	stale := mustParseTime(t, "2026-10-15T18:20:00Z")
	poll := mustParseTime(t, "2026-10-15T18:40:00Z")
	end := mustParseTime(t, "2026-10-15T18:41:00Z")

	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(map[string]time.Time{plan.ID: prevEdge}, []*CachedTurn{
		{Timestamp: stale, Provider: "openai-codex", Model: "gpt-6-astra", Input: 5000, Output: 5000, ID: "stale"},
	})

	edge := tr.createEdge(plan, codexSnap(poll, 40.0), codexSnap(end, 41.0), false)

	if edge.Tokens != nil {
		t.Errorf("turn before the window start must be excluded, got %+v", edge.Tokens)
	}
	if len(edge.Models) != 0 {
		t.Errorf("no per-model entries expected, got %v", edge.Models)
	}
}

// A reset edge must not pull in usage from before the reset: reset edges stay
// tokenless, so a turn recorded before the reset is attributed to nothing.
func TestCreateEdge_ResetEdgeDoesNotAttributePreResetUsage(t *testing.T) {
	oldEdge := mustParseTime(t, "2026-10-15T10:00:00Z")
	preResetTurn := mustParseTime(t, "2026-10-15T11:00:00Z")
	t0 := mustParseTime(t, "2026-10-15T12:00:00Z")
	t1 := mustParseTime(t, "2026-10-15T12:05:00Z")

	if !preResetTurn.After(oldEdge) {
		t.Fatal("test setup: stale turn must sit inside the LastEdgeTimes window")
	}

	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(map[string]time.Time{plan.ID: oldEdge}, []*CachedTurn{
		{Timestamp: preResetTurn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 99999, Output: 99999, ID: "pre-reset"},
	})

	edge := tr.createEdge(plan, codexSnap(t0, 90.0), codexSnap(t1, 5.0), false)

	if !edge.IsReset {
		t.Fatal("expected a reset edge")
	}
	if edge.Tokens != nil {
		t.Errorf("reset edge must not attribute pre-reset usage, got %+v", edge.Tokens)
	}
	if len(edge.Models) != 0 {
		t.Errorf("reset edge must carry no per-model entries, got %v", edge.Models)
	}
}

// A resets_at window roll re-based the quota window, so attribution must start
// at the new window (resets_at minus window_minutes), not at the previous
// recorded edge that lives in the old window.
func TestCreateEdge_WindowRollExcludesPreviousWindowUsage(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-15T05:02:43Z")
	t1 := mustParseTime(t, "2026-10-15T05:03:13Z")
	rollA := mustParseTime(t, "2026-10-15T05:03:04Z")
	rollB := mustParseTime(t, "2026-10-15T10:03:04Z")
	// New window start = rollB - 300min.
	newWindowStart := rollB.Add(-300 * time.Minute)
	staleTurn := newWindowStart.Add(-time.Minute)
	freshTurn := newWindowStart.Add(time.Second)
	lastEdge := newWindowStart.Add(-30 * time.Minute)

	plan := DefaultPlans()["metamuse-coder"]
	tr := newWindowTracker(map[string]time.Time{plan.ID: lastEdge}, []*CachedTurn{
		{Timestamp: staleTurn, Provider: "metamuse", Model: "muse-spark-1.3-contributor", Input: 1111, Output: 1111, ID: "old-window"},
		{Timestamp: freshTurn, Provider: "metamuse", Model: "muse-spark-1.3-contributor", Input: 700, Output: 30, ID: "new-window"},
	})

	prev := &QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t0, UsedPercent: 30.0, WindowMinutes: 300, ResetsAt: &rollA}
	curr := &QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t1, UsedPercent: 89.0, WindowMinutes: 300, ResetsAt: &rollB}
	edge := tr.createEdge(plan, prev, curr, false)

	if !edge.WindowRoll {
		t.Fatal("expected a window-roll edge")
	}
	if edge.Tokens == nil {
		t.Fatal("expected tokens from the new window")
	}
	if edge.Tokens.Calls != 1 || edge.Tokens.Total != 730 {
		t.Errorf("old-window usage leaked into the roll edge: %+v", edge.Tokens)
	}
	assertModelsSumToTokens(t, edge)
}

// With no previous recorded edge, the first edge of a window falls back to the
// current window start derived from resets_at minus window_minutes.
func TestCreateEdge_FirstEdgeFallsBackToDerivedWindowStart(t *testing.T) {
	resetsAt := mustParseTime(t, "2026-10-15T10:00:00Z")
	windowStart := resetsAt.Add(-300 * time.Minute) // 05:00:00
	poll := windowStart.Add(-5 * time.Minute)
	end := windowStart.Add(5 * time.Minute)
	staleTurn := windowStart.Add(-10 * time.Minute)
	freshTurn := windowStart.Add(2 * time.Minute)

	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(map[string]time.Time{}, []*CachedTurn{
		{Timestamp: staleTurn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 9000, Output: 9000, ID: "before-window"},
		{Timestamp: freshTurn, Provider: "openai-codex", Model: "gpt-6-astra", Input: 400, Output: 50, ID: "inside-window"},
	})

	prev := &QuotaSnapshot{Plan: "openai-codex", Timestamp: poll, UsedPercent: 40.0}
	curr := &QuotaSnapshot{Plan: "openai-codex", Timestamp: end, UsedPercent: 41.0, WindowMinutes: 300, ResetsAt: &resetsAt}
	edge := tr.createEdge(plan, prev, curr, false)

	if edge.Tokens == nil {
		t.Fatal("expected tokens from the derived current window")
	}
	if edge.Tokens.Calls != 1 || edge.Tokens.Total != 450 {
		t.Errorf("derived window start mis-scoped: %+v", edge.Tokens)
	}
}

// assertModelsSumToTokens pins the tracker invariant: per-model entries sum to
// the edge-level token breakdown over the identical window.
func assertModelsSumToTokens(t *testing.T, edge *EdgeRecord) {
	t.Helper()
	if edge.Tokens == nil {
		t.Fatal("expected edge-level tokens")
	}
	var calls int
	var uncached, cached, output, total int64
	for _, s := range edge.Models {
		calls += s.Calls
		uncached += s.UncachedInput
		cached += s.CachedInput
		output += s.Output
		total += s.TotalTokens
	}
	if calls != edge.Tokens.Calls || uncached != edge.Tokens.UncachedInput ||
		cached != edge.Tokens.CachedInput || output != edge.Tokens.Output ||
		total != edge.Tokens.Total {
		t.Errorf("models %+v do not sum to tokens %+v", edge.Models, edge.Tokens)
	}
}
