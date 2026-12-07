package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// Split-identity regression: the muse subscription was written under
// metamuse-coder before 2026-10-16T01:51:44Z and under muse-code after
// 2026-10-16T01:52:14Z. Every read path that presents plans to the Edges API
// and reports must show ONE registered plan with a continuous series.

const (
	splitEdgeBefore = "2026-10-16T01:51:00Z" // written under metamuse-coder
	splitEdgeAfter  = "2026-10-16T01:52:30Z" // written under muse-code
)

func writeSplitIdentityFixture(t *testing.T) *quota.Tracker {
	t.Helper()
	dir := t.TempDir()

	state := `{"last_snapshots":{` +
		`"metamuse-coder":{"plan":"metamuse-coder","timestamp":"` + splitEdgeBefore + `","used_percent":9,"window_minutes":300,"source":"stale"},` +
		`"muse-code":{"plan":"muse-code","timestamp":"` + splitEdgeAfter + `","used_percent":12,"window_minutes":300,"source":"fresh"}},` +
		`"last_edge_times":{},"updated":"` + splitEdgeAfter + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0644); err != nil {
		t.Fatal(err)
	}

	edges := `{"plan":"metamuse-coder","edge_id":"e-before","from_percent":8,"to_percent":9,"delta_percent":1,"start_time":"` + splitEdgeBefore + `","end_time":"` + splitEdgeBefore + `","duration_secs":30,"source":"t"}` + "\n" +
		`{"plan":"muse-code","edge_id":"e-after","from_percent":11,"to_percent":12,"delta_percent":1,"start_time":"` + splitEdgeAfter + `","end_time":"` + splitEdgeAfter + `","duration_secs":30,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(edges), 0644); err != nil {
		t.Fatal(err)
	}

	telemetry := `{"plan":"metamuse-coder","timestamp":"` + splitEdgeBefore + `","used_percent":9,"window_minutes":300,"source":"t"}` + "\n" +
		`{"plan":"muse-code","timestamp":"` + splitEdgeAfter + `","used_percent":12,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(telemetry), 0644); err != nil {
		t.Fatal(err)
	}

	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := quota.NewTracker(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}
	return tracker
}

// The Edges API must present the merged history as one plan: canonical edge
// plans, a continuous telemetry series, and exactly one plan_health entry.
func TestEdgesAPIMergesSplitPlanIdentity(t *testing.T) {
	tracker := writeSplitIdentityFixture(t)
	resp, err := buildEdgesResponse(tracker.EdgesLogPath(), "muse-code", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}

	if resp.TotalEdges != 2 || len(resp.Edges) != 2 {
		t.Fatalf("merged edge count = %d (edges %d), want 2", resp.TotalEdges, len(resp.Edges))
	}
	for _, e := range resp.Edges {
		if e.Plan != "metamuse-coder" {
			t.Errorf("edge %d plan = %q, want metamuse-coder", e.Index, e.Plan)
		}
	}

	if len(resp.Windows) != 1 {
		t.Fatalf("got %d window series, want 1 continuous", len(resp.Windows))
	}
	if pts := resp.Windows[0].Points; len(pts) != 2 || pts[0].UsedPercent != 9 || pts[1].UsedPercent != 12 {
		t.Errorf("window series = %+v, want both split points (9 then 12)", resp.Windows[0].Points)
	}

	assertSingleMusePlanHealth(t, resp.PlanHealth)

	// The registered id must select the identical merged view.
	regResp, err := buildEdgesResponse(tracker.EdgesLogPath(), "metamuse-coder", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	if regResp.TotalEdges != resp.TotalEdges || len(regResp.Windows) != 1 {
		t.Errorf("registered-id view diverged: %d edges / %d series", regResp.TotalEdges, len(regResp.Windows))
	}

	// Unfiltered: still one plan, never two.
	all, err := buildEdgesResponse(tracker.EdgesLogPath(), "", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	assertSingleMusePlanHealth(t, all.PlanHealth)
}

func assertSingleMusePlanHealth(t *testing.T, health []quota.PlanHealth) {
	t.Helper()
	var muse int
	for _, h := range health {
		switch h.Plan {
		case "metamuse-coder":
			muse++
		case "muse-code", "muse":
			t.Errorf("alias plan %q leaked into plan_health", h.Plan)
		}
	}
	if muse != 1 {
		t.Errorf("got %d metamuse-coder plan_health entries, want 1: %+v", muse, health)
	}
}

// The regression report built from the same history must name the registered
// plan and see the merged edge set.
func TestReportMergesSplitPlanIdentity(t *testing.T) {
	tracker := writeSplitIdentityFixture(t)
	edges, err := tracker.ReadEdges(0, "muse-code")
	if err != nil {
		t.Fatal(err)
	}
	rep := derive.RunRegressionAnalysis(edges, "muse-code")
	if rep == nil {
		t.Fatal("nil regression report")
	}
	if rep.Plan != "metamuse-coder" {
		t.Errorf("report plan = %q, want metamuse-coder", rep.Plan)
	}
	if rep.TotalEdgesAnalyzed != 2 {
		t.Errorf("report saw %d edges, want 2 merged", rep.TotalEdgesAnalyzed)
	}
}

// The quota/current fallback must read the fresh muse-code cached snapshot for
// the registered metamuse-coder plan instead of reporting an outage.
func TestCurrentQuotaFallbackUsesAliasSnapshot(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"durable_dir": `+jsonString(dir)+`}`), 0644); err != nil {
		t.Fatal(err)
	}
	state := `{"last_snapshots":{"muse-code":{"plan":"muse-code","timestamp":"` + splitEdgeAfter + `","used_percent":12,"window_minutes":300,"source":"cached-alias"}},"last_edge_times":{},"updated":"` + splitEdgeAfter + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	resp := buildCurrentQuotaResponseAtWithInterval(reg, time.Now().UTC(), 0)

	var found bool
	for _, p := range resp.Plans {
		if p.ID != "metamuse-coder" {
			continue
		}
		found = true
		if p.Error != "" {
			t.Fatalf("metamuse-coder errored instead of using the cached alias: %s", p.Error)
		}
		if p.UsedPercent != 12 || p.Source != "cached-alias" {
			t.Errorf("metamuse-coder = %.1f%%/%q, want 12%%/cached-alias", p.UsedPercent, p.Source)
		}
	}
	if !found {
		t.Errorf("metamuse-coder plan missing from quota/current reply: %+v", resp.Plans)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
