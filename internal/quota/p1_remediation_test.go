package quota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegistryLoadSkipsNullPlanEntries(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "quota_plans.json")
	if err := os.WriteFile(cfgPath, []byte(`{"plans":{"openai-codex":null,"custom-null":null}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if p, ok := reg.Get("openai-codex"); !ok || p == nil {
		t.Fatalf("openai-codex missing or nil after null merge: %+v", p)
	}
	if p, ok := reg.Get("custom-null"); ok || p != nil {
		t.Fatalf("custom-null should have been skipped, got (%+v, %v)", p, ok)
	}
}

func TestMarkWindowRollsPartitionsByWindowSeries(t *testing.T) {
	t1 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	rHead1 := t1.Add(5 * time.Hour)
	rHead2 := rHead1
	rSeries := t1.Add(7 * 24 * time.Hour)

	headOld := &EdgeRecord{
		Plan:                "antigravity",
		EndTime:             t1,
		HeadlineWindowLabel: "5-Hour",
		WindowGroup:         "Claude & GPT Models",
		WindowMinutes:       300,
		ResetsAt:            &rHead1,
		WindowSeries:        false,
	}
	seriesMid := &EdgeRecord{
		Plan:                "antigravity",
		EndTime:             t1.Add(30 * time.Second),
		HeadlineWindowLabel: "Weekly",
		WindowGroup:         "Gemini Models",
		WindowMinutes:       10080,
		ResetsAt:            &rSeries,
		WindowSeries:        true,
	}
	headNew := &EdgeRecord{
		Plan:                "antigravity",
		EndTime:             t2,
		HeadlineWindowLabel: "5-Hour",
		WindowGroup:         "Claude & GPT Models",
		WindowMinutes:       300,
		ResetsAt:            &rHead2,
		WindowSeries:        false,
	}

	MarkWindowRolls([]*EdgeRecord{headOld, seriesMid, headNew})
	if headNew.WindowRoll {
		t.Fatalf("headNew.WindowRoll = true, want false (must not compare against WindowSeries edge)")
	}
	if seriesMid.WindowRoll {
		t.Fatalf("seriesMid.WindowRoll = true, want false")
	}
}

func TestTrackerTickPendingHeadlineResetDoesNotDuplicateWindowSeries(t *testing.T) {
	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	reset := base.Add(48 * time.Hour)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	mk := func(ts time.Time, headPct, weeklyPct float64) *QuotaSnapshot {
		ws := groupedWindows(reset, 100, weeklyPct, headPct)
		s := antigravitySnapshot(ts, ws)
		s.UsedPercent = headPct
		s.HeadlineWindowLabel = "5-Hour"
		s.HeadlineWindowGroup = "Claude & GPT Models"
		s.WindowMinutes = 300
		return s
	}

	// Tick 1: baseline (headline 80%, weekly 10%)
	tickSnaps(t, tr, prober, mk(base, 80, 10))
	// Tick 2: headline drops 80->0 (pending reset, keepPrevSnapshot=true), weekly moves 10->15
	edges2 := tickSnaps(t, tr, prober, mk(base.Add(30*time.Second), 0, 15))
	if len(edges2) != 1 || edges2[0].ToPercent != 15 || edges2[0].WindowGroup != "Claude & GPT Models" {
		t.Fatalf("tick 2 edges = %+v, want single weekly edge 10->15", edges2)
	}
	// Tick 3: headline still 0 (still pending), weekly unchanged at 15 -> must emit 0 edges
	edges3 := tickSnaps(t, tr, prober, mk(base.Add(60*time.Second), 0, 15))
	if len(edges3) != 0 {
		t.Fatalf("tick 3 emitted duplicate window series edges while headline reset pending: %+v", edges3)
	}
}

func TestReadEdgesFileLargeLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_edges.jsonl")
	longSource := strings.Repeat("x", 100*1024)
	t1 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	line1 := `{"plan":"openai-codex","edge_id":"e1","end_time":"` + t1.Format(time.RFC3339) + `","source":"` + longSource + `"}` + "\n"
	line2 := `{"plan":"openai-codex","edge_id":"e2","end_time":"` + t2.Format(time.RFC3339) + `","source":"ok"}` + "\n"
	if err := os.WriteFile(path, []byte(line1+line2), 0o644); err != nil {
		t.Fatal(err)
	}

	edges, err := ReadEdgesFile(path, 0, "")
	if err != nil {
		t.Fatalf("ReadEdgesFile: %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("ReadEdgesFile got %d edges, want 2 (large line truncated?)", len(edges))
	}
}
