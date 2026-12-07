package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func writeEdgesHealthFixture(t *testing.T) *quota.Tracker {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UTC()
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	recent := now.Add(-2 * time.Minute).Format(time.RFC3339)
	base := now.Add(-2 * time.Hour).Format(time.RFC3339)
	// later is the reading that makes the state row fresh, so the telemetry row
	// carries the same instant: health recency reads the log, not the state file.
	later := fresh

	state := `{"last_snapshots":{"openai-codex":{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":3,"window_minutes":300,"source":"t"}},"last_edge_times":{},"updated":"` + fresh + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0644); err != nil {
		t.Fatal(err)
	}
	telemetry :=
		`{"plan":"openai-codex","timestamp":"` + base + `","used_percent":2,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":2,"window_minutes":300},{"label":"Weekly","used_percent":4,"window_minutes":10080}]}` + "\n" +
			`{"plan":"openai-codex","timestamp":"` + later + `","used_percent":3,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":3,"window_minutes":300},{"label":"Weekly","used_percent":5,"window_minutes":10080}]}` + "\n" +
			`{"plan":"metamuse-coder","timestamp":"` + base + `","used_percent":9,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(telemetry), 0644); err != nil {
		t.Fatal(err)
	}
	gaps := `{"kind":"tick_skip","plan":"metamuse-coder","reason":"exit status 2: unknown field 'muse'","timestamp":"` + recent + `","build_version":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_gaps.jsonl"), []byte(gaps), 0644); err != nil {
		t.Fatal(err)
	}

	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := quota.NewTracker(reg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}
	return tracker
}

func TestEdgesResponseCarriesPlanHealth(t *testing.T) {
	tracker := writeEdgesHealthFixture(t)
	resp, err := buildEdgesResponse(tracker.EdgesLogPath(), "", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	byPlan := map[string]quota.PlanHealth{}
	for _, h := range resp.PlanHealth {
		byPlan[h.Plan] = h
	}
	mm, ok := byPlan["metamuse-coder"]
	if !ok {
		t.Fatalf("plan_health must cover all known plans, got %+v", resp.PlanHealth)
	}
	if mm.Status != quota.PlanHealthFailing {
		t.Errorf("metamuse-coder health = %q, want failing", mm.Status)
	}
	if mm.LastError == "" {
		t.Error("failing plan must carry last_error")
	}
	oa, ok := byPlan["openai-codex"]
	if !ok || oa.Status != quota.PlanHealthOK {
		t.Errorf("openai-codex health = %+v, want ok", oa)
	}
	// Existing fields untouched: empty edge log keeps the pre-existing shape.
	if resp.TotalEdges != 0 || resp.FilteredCount != 0 {
		t.Errorf("total/filtered = %d/%d, want 0/0 (existing fields unchanged)", resp.TotalEdges, resp.FilteredCount)
	}
}

func TestEdgesResponseSeriesTwoWindowPlan(t *testing.T) {
	tracker := writeEdgesHealthFixture(t)
	resp, err := buildEdgesResponse(tracker.EdgesLogPath(), "openai-codex", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Windows) != 2 {
		t.Fatalf("expected 2 series for openai-codex, got %+v", resp.Windows)
	}
	byWin := map[int]quota.PlanWindowSeries{}
	for _, s := range resp.Windows {
		byWin[s.WindowMinutes] = s
	}
	if byWin[300].Label == "" || len(byWin[300].Points) != 2 {
		t.Errorf("bad 5h series: %+v", byWin[300])
	}
	if byWin[10080].Label == "" || len(byWin[10080].Points) != 2 || byWin[10080].Points[1].UsedPercent != 5 {
		t.Errorf("bad Weekly series: %+v", byWin[10080])
	}
}

func TestEdgesResponseSeriesSingleWindowExplicit(t *testing.T) {
	tracker := writeEdgesHealthFixture(t)
	resp, err := buildEdgesResponse(tracker.EdgesLogPath(), "metamuse-coder", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Windows) != 1 {
		t.Fatalf("expected explicit single window for metamuse-coder, got %+v", resp.Windows)
	}
	s := resp.Windows[0]
	if !s.SingleWindow {
		t.Error("metamuse-coder series must be marked single_window (source reports one window)")
	}
	if s.WindowMinutes != 300 {
		t.Errorf("window_minutes = %d, want 300 from headline", s.WindowMinutes)
	}
}

func TestEdgesResponseSeriesEmptyWithoutPlanFilter(t *testing.T) {
	tracker := writeEdgesHealthFixture(t)
	resp, err := buildEdgesResponse(tracker.EdgesLogPath(), "", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Windows) != 0 {
		t.Errorf("unfiltered edges must not pay for a telemetry scan, got %+v", resp.Windows)
	}
}

// TestEdgesResponsePlanHealthReflectsFreshDiskState is the ITEM 12(C)
// regression test. Root cause: the web tier never Ticks, so the tracker's
// in-memory snapshot state is frozen at process start while the watch
// daemon keeps writing quota_state.json every ~30s. Serving plan_health
// from that stale copy freezes the Edges DATA badge (max of edge times and
// last_telemetry_at) even though the 30s frontend poll fires and
// re-renders. plan_health must reflect the durable file, like the quota
// endpoint (LoadTrackerState per request) and doctor (PlanHealthForDir)
// already do.
func TestEdgesResponsePlanHealthReflectsFreshDiskState(t *testing.T) {
	dir := t.TempDir()
	oldTs := "2026-01-01T00:00:00Z"
	newTs := "2026-06-01T00:00:00Z"
	oldState := `{"last_snapshots":{"openai-codex":{"plan":"openai-codex","timestamp":"` + oldTs + `","used_percent":3,"window_minutes":300,"source":"t"}},"last_edge_times":{},"updated":"` + oldTs + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(oldState), 0644); err != nil {
		t.Fatal(err)
	}
	// last_telemetry_at is read from the telemetry record, so the durable
	// evidence the daemon appends alongside state must advance with it.
	oldTel := `{"plan":"openai-codex","timestamp":"` + oldTs + `","used_percent":3,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(oldTel), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := quota.NewTracker(reg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}
	// The watch daemon ticks after the web process started: the durable
	// file advances, the web process ingests nothing.
	newState := `{"last_snapshots":{"openai-codex":{"plan":"openai-codex","timestamp":"` + newTs + `","used_percent":4,"window_minutes":300,"source":"t"}},"last_edge_times":{},"updated":"` + newTs + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(newState), 0644); err != nil {
		t.Fatal(err)
	}
	newTel := `{"plan":"openai-codex","timestamp":"` + newTs + `","used_percent":4,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(oldTel+newTel), 0644); err != nil {
		t.Fatal(err)
	}
	resp, err := buildEdgesResponse(tracker.EdgesLogPath(), "", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, h := range resp.PlanHealth {
		if h.Plan == "openai-codex" && h.LastTelemetryAt != nil {
			got = h.LastTelemetryAt.UTC().Format(time.RFC3339)
		}
	}
	if got != newTs {
		t.Errorf("openai-codex last_telemetry_at = %q, want durable %q (stale in-memory copy served)", got, newTs)
	}
}
