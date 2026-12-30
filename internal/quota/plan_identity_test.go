package quota

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// The muse subscription is recorded under two plan ids: the registered
// metamuse-coder (dead after 2026-10-16T01:51:44Z) and upstream's muse-code
// (fresh from 2026-10-16T01:52:14Z); a legacy "muse" id also appears
// historically. Read-side normalization must present one continuous series.

const (
	splitBefore = "2026-10-16T01:51:00Z" // under metamuse-coder
	splitAfter  = "2026-10-16T01:52:30Z" // under muse-code
	legacyMuse  = "2026-10-13T19:05:00Z" // under muse
)

func newPlanIdentityTracker(t *testing.T) *Tracker {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dir)
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	return tr
}

// edgeRow renders one edge JSON line with an explicit end instant.
func edgeRow(t *testing.T, plan, edgeID, end string) string {
	t.Helper()
	row := map[string]any{
		"plan":          plan,
		"edge_id":       edgeID,
		"from_percent":  10.0,
		"to_percent":    11.0,
		"delta_percent": 1.0,
		"is_reset":      false,
		"start_time":    end,
		"end_time":      end,
		"duration_secs": 30.0,
		"source":        "test",
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func writePlanIdentityEdges(t *testing.T, dir string) {
	t.Helper()
	body := edgeRow(t, "metamuse-coder", "e-before", splitBefore) +
		edgeRow(t, "muse-code", "e-after", splitAfter) +
		edgeRow(t, "muse", "e-legacy", legacyMuse)
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizePlanIDAliases(t *testing.T) {
	cases := map[string]string{
		"muse-code":      "metamuse-coder",
		"muse":           "metamuse-coder",
		"metamuse":       "metamuse-coder",
		"MUSE-CODE":      "metamuse-coder",
		"MetaMuse":       "metamuse-coder",
		"metamuse-coder": "metamuse-coder",
		"openai":         "openai-codex",
		"anthropic":      "anthropic-claude",
		"openrouter":     "openrouter", // unknown ids pass through unchanged
		"":               "",
	}
	for in, want := range cases {
		if got := NormalizePlanID(in); got != want {
			t.Errorf("NormalizePlanID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadEdgesMergesSplitPlanHistory(t *testing.T) {
	tr := newPlanIdentityTracker(t)
	writePlanIdentityEdges(t, tr.DurableDir())

	all, err := tr.ReadEdges(0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d edges, want 3", len(all))
	}
	for _, e := range all {
		if e.Plan != "metamuse-coder" {
			t.Errorf("edge %s plan = %q, want metamuse-coder", e.EdgeID, e.Plan)
		}
	}

	// Filtering by any alias yields the same single continuous series.
	byAlias, err := tr.ReadEdges(0, "muse-code")
	if err != nil {
		t.Fatal(err)
	}
	byMuse, err := tr.ReadEdges(0, "muse")
	if err != nil {
		t.Fatal(err)
	}
	byRegistered, err := tr.ReadEdges(0, "metamuse-coder")
	if err != nil {
		t.Fatal(err)
	}
	if len(byAlias) != 3 || len(byMuse) != 3 || len(byRegistered) != 3 {
		t.Fatalf("alias filters dropped history: muse-code=%d muse=%d metamuse-coder=%d, want 3 each",
			len(byAlias), len(byMuse), len(byRegistered))
	}

	// One continuous series across the 2026-10-16T01:51Z boundary.
	sort.Slice(byAlias, func(i, j int) bool { return byAlias[i].EndTime.Before(byAlias[j].EndTime) })
	ends := []string{
		byAlias[0].EndTime.UTC().Format(time.RFC3339),
		byAlias[1].EndTime.UTC().Format(time.RFC3339),
		byAlias[2].EndTime.UTC().Format(time.RFC3339),
	}
	want := []string{legacyMuse, splitBefore, splitAfter}
	for i := range want {
		if ends[i] != want[i] {
			t.Errorf("series point %d = %s, want %s", i, ends[i], want[i])
		}
	}
}

func TestReadEdgesSameInstantCollisionPrefersRegisteredID(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dir)
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := NewTracker(reg, nil)
	if err != nil {
		t.Fatal(err)
	}

	const instant = "2026-10-16T02:00:00Z"
	// Registered id written second: the tie-break must not depend on order.
	body := edgeRow(t, "muse-code", "alias-row", instant) +
		edgeRow(t, "metamuse-coder", "registered-row", instant)
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}

	edges, err := tr.ReadEdges(0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 {
		t.Fatalf("same-instant collision not deduped: got %d edges", len(edges))
	}
	if edges[0].Plan != "metamuse-coder" || edges[0].EdgeID != "registered-row" {
		t.Errorf("collision kept %s/%s, want metamuse-coder/registered-row", edges[0].Plan, edges[0].EdgeID)
	}

	// Reversing the write order must keep the same winner.
	body = edgeRow(t, "metamuse-coder", "registered-row", instant) +
		edgeRow(t, "muse-code", "alias-row", instant)
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	edges, err = tr.ReadEdges(0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].EdgeID != "registered-row" {
		t.Errorf("order-dependent tie-break: got %+v", edges)
	}
}

func TestReadGapsCanonicalizesPlan(t *testing.T) {
	tr := newPlanIdentityTracker(t)
	body := `{"kind":"tick_skip","plan":"muse-code","reason":"x","timestamp":"` + splitAfter + `"}` + "\n" +
		`{"kind":"tick_skip","plan":"metamuse-coder","reason":"y","timestamp":"` + splitBefore + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(tr.DurableDir(), "quota_gaps.jsonl"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	gaps, err := tr.ReadGaps(0, "muse-code")
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 2 {
		t.Fatalf("got %d gaps, want 2 (alias filter merges both ids)", len(gaps))
	}
	for _, g := range gaps {
		if g.Plan != "metamuse-coder" {
			t.Errorf("gap plan = %q, want metamuse-coder", g.Plan)
		}
	}
}

func TestWindowSeriesForPlanMergesSplitHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	body := `{"plan":"metamuse-coder","timestamp":"` + splitBefore + `","used_percent":9,"window_minutes":300,"source":"t"}` + "\n" +
		`{"plan":"muse-code","timestamp":"` + splitAfter + `","used_percent":12,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}

	series, err := WindowSeriesForPlan(path, "muse-code", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 {
		t.Fatalf("got %d series, want 1 continuous single window", len(series))
	}
	if len(series[0].Points) != 2 {
		t.Fatalf("got %d points, want 2 across the split boundary", len(series[0].Points))
	}
	if series[0].Points[0].UsedPercent != 9 || series[0].Points[1].UsedPercent != 12 {
		t.Errorf("series = %+v, want 9 then 12", series[0].Points)
	}
}

func TestCanonicalSnapshotMapTieBreak(t *testing.T) {
	older := time.Date(2026, 10, 16, 1, 51, 0, 0, time.UTC)
	newer := older.Add(time.Minute)
	in := map[string]*QuotaSnapshot{
		"metamuse-coder": {Plan: "metamuse-coder", Timestamp: older, UsedPercent: 50},
		"muse-code":      {Plan: "muse-code", Timestamp: newer, UsedPercent: 11},
		"muse":           {Plan: "muse", Timestamp: older, UsedPercent: 90},
	}
	out := CanonicalSnapshotMap(in)
	if len(out) != 1 {
		t.Fatalf("got %d canonical plans, want 1: %v", len(out), out)
	}
	got, ok := out["metamuse-coder"]
	if !ok {
		t.Fatalf("missing metamuse-coder entry: %v", out)
	}
	if got.UsedPercent != 11 {
		t.Errorf("newest snapshot not kept: got %v", got.UsedPercent)
	}
	if got.Plan != "metamuse-coder" {
		t.Errorf("snapshot plan = %q, want normalized metamuse-coder", got.Plan)
	}

	// Same instant: the registered id wins even when the alias is newer-keyed.
	in = map[string]*QuotaSnapshot{
		"metamuse-coder": {Plan: "metamuse-coder", Timestamp: newer, UsedPercent: 50},
		"muse-code":      {Plan: "muse-code", Timestamp: newer, UsedPercent: 11},
	}
	got = CanonicalSnapshotMap(in)["metamuse-coder"]
	if got.UsedPercent != 50 {
		t.Errorf("same-instant tie-break kept %v, want registered id (50)", got.UsedPercent)
	}
}

func TestComputePlanHealthSingleEntryAcrossAliases(t *testing.T) {
	now := time.Now().UTC()
	latest := map[string]*QuotaSnapshot{
		"muse-code":      {Plan: "muse-code", Timestamp: now.Add(-time.Minute), UsedPercent: 11, WindowMinutes: 300},
		"metamuse-coder": {Plan: "metamuse-coder", Timestamp: now.Add(-40 * time.Hour), UsedPercent: 9, WindowMinutes: 300},
	}
	gaps := []*CollectionGap{}
	health := ComputePlanHealth(now, []string{"metamuse-coder", "muse-code"}, latest, nil, gaps, nil)
	var muse []PlanHealth
	for _, h := range health {
		if h.Plan == "muse-code" {
			t.Errorf("alias plan leaked into health: %+v", h)
		}
		if h.Plan == "metamuse-coder" {
			muse = append(muse, h)
		}
	}
	if len(muse) != 1 {
		t.Fatalf("got %d metamuse-coder health entries, want 1", len(muse))
	}
	if muse[0].Status != PlanHealthOK {
		t.Errorf("status = %q, want ok (newest row is 1m old)", muse[0].Status)
	}
	if muse[0].LastTelemetryAt == nil || !muse[0].LastTelemetryAt.Equal(now.Add(-time.Minute)) {
		t.Errorf("last_telemetry_at = %v, want the fresh muse-code reading", muse[0].LastTelemetryAt)
	}
}

func TestAggregationMergesSplitPlanHistory(t *testing.T) {
	tr := newPlanIdentityTracker(t)
	writePlanIdentityEdges(t, tr.DurableDir())

	edges, err := tr.ReadEdges(0, "muse-code")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 3 {
		t.Errorf("ReadEdges saw %d edges, want 3 merged", len(edges))
	}
}

func TestCanonicalizeEdgePlanPreservesSimultaneousWindowSeries(t *testing.T) {
	ts := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	edges := []*EdgeRecord{
		{
			Plan:                "antigravity",
			EndTime:             ts,
			HeadlineWindowLabel: "5-Hour",
			WindowGroup:         "Claude & GPT Models",
			WindowMinutes:       300,
			WindowSeries:        false,
			ToPercent:           10,
		},
		{
			Plan:                "antigravity",
			EndTime:             ts,
			HeadlineWindowLabel: "Weekly",
			WindowGroup:         "Gemini Models",
			WindowMinutes:       10080,
			WindowSeries:        true,
			ToPercent:           20,
		},
		{
			Plan:                "antigravity",
			EndTime:             ts,
			HeadlineWindowLabel: "Weekly",
			WindowGroup:         "Claude & GPT Models",
			WindowMinutes:       10080,
			WindowSeries:        true,
			ToPercent:           30,
		},
	}

	got := canonicalizeEdgePlan(edges)
	if len(got) != 3 {
		t.Fatalf("canonicalizeEdgePlan dropped simultaneous edges: got %d, want 3", len(got))
	}
}
