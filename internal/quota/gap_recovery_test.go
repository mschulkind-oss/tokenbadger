package quota

import (
	"testing"
	"time"
)

// A stale-prev edge (first poll after an outage compared against a
// hours-old LastSnapshots prev) must be marked as gap recovery with the
// correct gap duration, so no consumer can mistake it for a 30s burn.
func TestCreateEdge_StalePrevMarksGapRecovery(t *testing.T) {
	prevTime := mustParseTime(t, "2026-10-15T00:00:00Z")
	currTime := prevTime.Add(13 * time.Hour) // 13h collection hole
	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(nil, nil)

	edge := tr.createEdge(plan, codexSnap(prevTime, 0), codexSnap(currTime, 90), false)

	if !edge.GapRecovery {
		t.Fatal("stale-prev edge must be marked gap_recovery")
	}
	if edge.GapSecs != 13*3600 {
		t.Errorf("expected gap_secs %.0f, got %f", 13*3600.0, edge.GapSecs)
	}
	if !edge.StartTime.Equal(prevTime) {
		t.Errorf("StartTime must carry the prev snapshot timestamp, got %v", edge.StartTime)
	}
	if edge.FromPercent != 0 || edge.ToPercent != 90 {
		t.Errorf("no intermediate steps may be fabricated: got %.0f->%.0f", edge.FromPercent, edge.ToPercent)
	}
}

// A fresh-prev edge (routine 30s poll) must stay unmarked.
func TestCreateEdge_FreshPrevLeavesGapRecoveryUnset(t *testing.T) {
	prevTime := mustParseTime(t, "2026-10-15T12:00:00Z")
	currTime := prevTime.Add(30 * time.Second)
	plan := DefaultPlans()["openai-codex"]
	tr := newWindowTracker(nil, nil)

	edge := tr.createEdge(plan, codexSnap(prevTime, 3), codexSnap(currTime, 9), false)

	if edge.GapRecovery {
		t.Error("fresh-prev edge must not be marked gap_recovery")
	}
	if edge.GapSecs != 0 {
		t.Errorf("fresh-prev edge must carry no gap_secs, got %f", edge.GapSecs)
	}
}
