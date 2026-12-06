package quota

import (
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func TestApplyPlanEraFilter(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	upgrade := time.Date(2026, 12, 6, 17, 49, 52, 0, time.UTC)
	tAfter := upgrade.Add(5 * time.Minute)

	edges := []*EdgeRecord{
		{EdgeID: "pro-1", Plan: "antigravity", StartTime: t0, EndTime: t0.Add(time.Minute), DeltaPercent: 5},
		{EdgeID: "ultra-1", Plan: "antigravity", StartTime: upgrade, EndTime: tAfter, DeltaPercent: 1},
	}
	eras := []config.PlanEra{
		{Plan: "antigravity", Tier: "ai-pro", Since: "2026-10-01T00:00:00Z"},
		{Plan: "antigravity", Tier: "ai-ultra", Since: "2026-12-06T17:49:52Z"},
	}

	got, win, err := ApplyPlanEraFilter(edges, "antigravity", eras, "", false)
	if err != nil {
		t.Fatalf("latest era error: %v", err)
	}
	if win == nil || win.Tier != "ai-ultra" || len(got) != 1 || got[0].EdgeID != "ultra-1" {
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
