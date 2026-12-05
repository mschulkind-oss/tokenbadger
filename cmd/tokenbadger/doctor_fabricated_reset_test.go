package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFabricatedResetEdges writes quota_edges.jsonl rows verbatim in the live
// shape: plan, edge_id, from/to percent, is_reset, RFC3339Nano timestamps and
// the optional markers that make a pair a window redefinition instead.
func writeFabricatedResetEdges(t *testing.T, dir string, rows ...map[string]any) {
	t.Helper()
	var buf strings.Builder
	for _, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(buf.String()), 0644); err != nil {
		t.Fatal(err)
	}
}

func fabricatedResetRow(plan, id string, from, to float64, start, end time.Time) map[string]any {
	return map[string]any{
		"plan":          plan,
		"edge_id":       id,
		"from_percent":  from,
		"to_percent":    to,
		"delta_percent": to - from,
		"is_reset":      to < from,
		"start_time":    start.Format(time.RFC3339Nano),
		"end_time":      end.Format(time.RFC3339Nano),
		"duration_secs": end.Sub(start).Seconds(),
		"source":        "ai-usagebar (ai-usagebar)",
	}
}

// The live 2026-10-16T01:51:44.597Z blip: openai-codex 100->0, then 0->100 at
// 01:52:14.923Z. Nothing else reports it - the Edge Continuity Audit skips
// reset edges, the telemetry log counts rows and holes, and plan probe health
// only speaks after 15m - so the doctor must FAIL naming the pair.
func TestDoctorFabricatedReset_SingleTickBlipFails(t *testing.T) {
	dir := t.TempDir()
	resetAt := time.Date(2026, 10, 16, 1, 51, 44, 597582762, time.UTC)
	recoverAt := time.Date(2026, 10, 16, 1, 52, 14, 923952678, time.UTC)
	writeFabricatedResetEdges(t, dir,
		fabricatedResetRow("openai-codex", "edge-openai-codex-1792115504-100-to-0", 100, 0, resetAt.Add(-30*time.Second), resetAt),
		fabricatedResetRow("openai-codex", "edge-openai-codex-1792115534-0-to-100", 0, 100, resetAt, recoverAt),
	)

	res := checkFabricatedResets(dir)
	if res.RawCode != StatusFail {
		t.Fatalf("expected FAIL for the 100->0->100 pair, got %s (%s)", res.Status, res.Details)
	}
	for _, want := range []string{"openai-codex", "100", "2026-10-16T01:51:44Z"} {
		if !strings.Contains(res.Details, want) {
			t.Errorf("details must name %q, got %s", want, res.Details)
		}
	}
	if !strings.Contains(res.Remedy, "IsQuotaReading") {
		t.Errorf("remedy must point at the ingest guard that now prevents new pairs: %s", res.Remedy)
	}
}

// A genuine reset followed by real burn is the normal window restart and must
// stay silent (live antigravity 100->0 then 0->1).
func TestDoctorFabricatedReset_GenuineResetPasses(t *testing.T) {
	dir := t.TempDir()
	resetAt := time.Date(2026, 10, 15, 3, 12, 8, 604662934, time.UTC)
	writeFabricatedResetEdges(t, dir,
		fabricatedResetRow("antigravity", "reset", 100, 0, resetAt.Add(-30*time.Second), resetAt),
		fabricatedResetRow("antigravity", "burn", 0, 1, resetAt, resetAt.Add(30*time.Second)),
	)

	res := checkFabricatedResets(dir)
	if res.RawCode != StatusPass {
		t.Fatalf("expected PASS for a genuine window restart, got %s (%s)", res.Status, res.Details)
	}
}

// The 2026-10-13T17:17:30Z config-error epoch: openrouter 83->0, recovery
// 0->85 at 17:55:33Z. The 38m gap is the failure epoch, not a poll interval,
// because no-reading rows write no edges.
func TestDoctorFabricatedReset_ConfigErrorEpochFails(t *testing.T) {
	dir := t.TempDir()
	resetAt := time.Date(2026, 10, 13, 17, 17, 30, 594563463, time.UTC)
	recoverAt := time.Date(2026, 10, 13, 17, 55, 33, 973844647, time.UTC)
	writeFabricatedResetEdges(t, dir,
		fabricatedResetRow("openrouter", "reset", 83, 0, resetAt.Add(-30*time.Second), resetAt),
		fabricatedResetRow("openrouter", "recover", 0, 85, recoverAt.Add(-33*time.Second), recoverAt),
	)

	res := checkFabricatedResets(dir)
	if res.RawCode != StatusFail {
		t.Fatalf("expected FAIL for the 38m config-error pair, got %s (%s)", res.Status, res.Details)
	}
	if !strings.Contains(res.Details, "38m") {
		t.Errorf("details must name the epoch span, got %s", res.Details)
	}
}

// A missing edge log is not a finding: the audit waits for the first edge.
func TestDoctorFabricatedReset_MissingLogPasses(t *testing.T) {
	res := checkFabricatedResets(t.TempDir())
	if res.RawCode != StatusPass {
		t.Fatalf("expected PASS with no edge log, got %s (%s)", res.Status, res.Details)
	}
}

// The audit counts what it scanned so an empty result is distinguishable from
// a scan that never ran.
func TestDoctorFabricatedReset_PassCountsScannedEdges(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 10, 18, 20, 20, 2, 247155586, time.UTC)
	writeFabricatedResetEdges(t, dir,
		fabricatedResetRow("openrouter", "window-move", 95, 72, base.Add(-28*time.Second), base),
		fabricatedResetRow("openrouter", "steady", 72, 72, base, base.Add(30*time.Second)),
	)

	res := checkFabricatedResets(dir)
	if res.RawCode != StatusPass {
		t.Fatalf("a window move to a non-zero percent is not a fabricated reset, got %s (%s)", res.Status, res.Details)
	}
	if !strings.Contains(res.Details, "2 edges scanned") {
		t.Errorf("pass details must report the scan count, got %s", res.Details)
	}
}
