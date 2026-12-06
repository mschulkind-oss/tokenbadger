package quota

import (
	"testing"
	"time"
)

func TestPlanErasRoundTripAndFilter(t *testing.T) {
	dbDir := t.TempDir()
	if err := AppendPlanEra(dbDir, PlanEra{Plan: "antigravity", Tier: "ai-pro", Since: "2026-10-01T00:00:00Z"}); err != nil {
		t.Fatalf("append pro: %v", err)
	}
	if err := AppendPlanEra(dbDir, PlanEra{Plan: "antigravity", Tier: "ai-ultra-5x", Since: "2026-12-06T17:49:52Z"}); err != nil {
		t.Fatalf("append ultra: %v", err)
	}
	eras, err := ReadPlanEras(dbDir)
	if err != nil {
		t.Fatalf("read eras: %v", err)
	}
	if len(eras) != 2 {
		t.Fatalf("expected 2 eras, got %d", len(eras))
	}

	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	upgrade := time.Date(2026, 12, 6, 17, 49, 52, 0, time.UTC)
	edges := []*EdgeRecord{
		{EdgeID: "pro-1", Plan: "antigravity", StartTime: t0, EndTime: t0.Add(time.Minute), DeltaPercent: 5},
		{EdgeID: "ultra-1", Plan: "antigravity", StartTime: upgrade, EndTime: upgrade.Add(5 * time.Minute), DeltaPercent: 1},
	}

	got, win, err := ApplyPlanEraFilter(edges, "antigravity", eras, "", false)
	if err != nil {
		t.Fatalf("latest era error: %v", err)
	}
	if win == nil || win.Tier != "ai-ultra-5x" || len(got) != 1 || got[0].EdgeID != "ultra-1" {
		t.Fatalf("expected only ultra-1 in latest era, got win=%+v edges=%+v", win, got)
	}

	gotPro, winPro, err := ApplyPlanEraFilter(edges, "antigravity", eras, "ai-pro", false)
	if err != nil {
		t.Fatalf("pro era error: %v", err)
	}
	if winPro == nil || winPro.Tier != "ai-pro" || len(gotPro) != 1 || gotPro[0].EdgeID != "pro-1" {
		t.Fatalf("expected only pro-1 in ai-pro era, got win=%+v edges=%+v", winPro, gotPro)
	}

	gotAll, winAll, err := ApplyPlanEraFilter(edges, "antigravity", eras, "", true)
	if err != nil {
		t.Fatalf("all eras error: %v", err)
	}
	if winAll != nil || len(gotAll) != 2 {
		t.Fatalf("expected all 2 edges, got win=%+v len=%d", winAll, len(gotAll))
	}
}

func TestRecordObservedTierIfChanged(t *testing.T) {
	dbDir := t.TempDir()
	ts := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)

	// Generic fallback "Antigravity" must be ignored.
	changed, err := RecordObservedTierIfChanged(dbDir, "antigravity", "Antigravity", ts)
	if err != nil || changed {
		t.Fatalf("expected generic fallback ignored, got changed=%v err=%v", changed, err)
	}

	// Concrete "Ultra 5x" records "ai-ultra-5x".
	changed, err = RecordObservedTierIfChanged(dbDir, "antigravity", "Ultra 5x", ts)
	if err != nil || !changed {
		t.Fatalf("expected ai-ultra-5x recorded, got changed=%v err=%v", changed, err)
	}

	// Same tier again is a no-op (no duplicate line).
	changed, err = RecordObservedTierIfChanged(dbDir, "antigravity", "Ultra 5x", ts.Add(time.Minute))
	if err != nil || changed {
		t.Fatalf("expected duplicate tier ignored, got changed=%v err=%v", changed, err)
	}

	// Upgrade to "Ultra 20x" appends a new era.
	changed, err = RecordObservedTierIfChanged(dbDir, "antigravity", "Ultra 20x", ts.Add(2*time.Minute))
	if err != nil || !changed {
		t.Fatalf("expected ai-ultra-20x recorded, got changed=%v err=%v", changed, err)
	}

	eras, err := ReadPlanEras(dbDir)
	if err != nil || len(eras) != 2 || eras[0].Tier != "ai-ultra-5x" || eras[1].Tier != "ai-ultra-20x" {
		t.Fatalf("unexpected eras: %+v err=%v", eras, err)
	}
}
