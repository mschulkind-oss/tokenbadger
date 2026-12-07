package quota

import (
	"os"
	"path/filepath"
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

// TestMain pins the ambient ai-usagebar config to an empty file for the whole
// package. Collection and plan-health consult ai-usagebar's config as the
// source of truth (see FilterCollectablePlans); without this pin a host
// config.toml discovered under /ctx would make every plan-collection test
// depend on the machine it runs on. Tests that need a specific config set
// AI_USAGEBAR_CONFIG themselves and reset the resolver cache.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "quota-aiusagebar")
	if err != nil {
		panic(err)
	}
	empty := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		panic(err)
	}
	os.Setenv("AI_USAGEBAR_CONFIG", empty)
	ResetAIUsageBarConfigCacheForTest()
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
