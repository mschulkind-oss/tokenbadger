package quota

import (
	"testing"
	"time"
)

func mustParseTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("invalid RFC3339 timestamp %q: %v", s, err)
	}
	return ts
}

func newWindowTracker(lastEdges map[string]time.Time) *Tracker {
	return &Tracker{
		state: &TrackerState{
			LastSnapshots: map[string]*QuotaSnapshot{},
			LastEdgeTimes: lastEdges,
		},
	}
}

func codexSnap(ts time.Time, pct float64) *QuotaSnapshot {
	return &QuotaSnapshot{Plan: "openai-codex", Timestamp: ts, UsedPercent: pct}
}
