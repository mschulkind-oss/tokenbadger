package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeContinuityEdges(t *testing.T, dir, plan string, from, to float64, dur time.Duration, marked bool) {
	t.Helper()
	end := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	row := map[string]any{
		"plan":          plan,
		"edge_id":       "edge-" + plan + "-planted",
		"from_percent":  from,
		"to_percent":    to,
		"delta_percent": to - from,
		"is_reset":      false,
		"start_time":    end.Add(-dur).Format(time.RFC3339Nano),
		"end_time":      end.Format(time.RFC3339Nano),
		"duration_secs": dur.Seconds(),
		"source":        "test",
	}
	if marked {
		row["gap_recovery"] = true
		row["gap_secs"] = dur.Seconds()
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), append(raw, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
}

// A planted UNMARKED 0->90 recovery spanning a stale window must surface
// as a doctor FAILURE (exit-code convention: failed checks fail doctor).
func TestDoctorEdgesContinuity_UnmarkedRecoveryFails(t *testing.T) {
	dir := t.TempDir()
	writeContinuityEdges(t, dir, "muse-code", 0, 90, 13*time.Hour, false)

	res := checkEdgesContinuity(dir)
	if res.RawCode != StatusFail {
		t.Fatalf("expected FAIL for unmarked stale recovery, got %s (%s)", res.Status, res.Details)
	}
}

// A gap_recovery-marked edge over the same window passes the audit.
func TestDoctorEdgesContinuity_MarkedRecoveryPasses(t *testing.T) {
	dir := t.TempDir()
	writeContinuityEdges(t, dir, "muse-code", 0, 90, 13*time.Hour, true)

	res := checkEdgesContinuity(dir)
	if res.RawCode != StatusPass {
		t.Fatalf("expected PASS for marked gap recovery, got %s (%s)", res.Status, res.Details)
	}
}

// A single-poll integer-quantum jump warns with quantum context.
func TestDoctorEdgesContinuity_SinglePollJumpWarns(t *testing.T) {
	dir := t.TempDir()
	writeContinuityEdges(t, dir, "muse-code", 3, 9, 30*time.Second, false)

	res := checkEdgesContinuity(dir)
	if res.RawCode != StatusWarn {
		t.Fatalf("expected WARN for single-poll quantum jump, got %s (%s)", res.Status, res.Details)
	}
}

// The doctor WARN surface must not tell the operator that a single-poll step is
// merely coarse: integer reporting explains about +-0.5pp, while the audit also
// warns on 10-100pp steps whose base was a sentinel rendered as 0%. Both the
// Details and the Remedy must point at the base snapshot instead.
func TestDoctorEdgesContinuity_WarnTextNamesSentinelBaseNotCoarseness(t *testing.T) {
	dir := t.TempDir()
	writeContinuityEdges(t, dir, "muse-code", 3, 9, 30*time.Second, false)

	res := checkEdgesContinuity(dir)
	if res.RawCode != StatusWarn {
		t.Fatalf("expected WARN, got %s (%s)", res.Status, res.Details)
	}
	for _, text := range []string{res.Details, res.Remedy} {
		if strings.Contains(text, "coarse, not precise") || strings.Contains(text, "coarseness") {
			t.Errorf("WARN surface must not blame integer coarseness: %s", text)
		}
	}
	if !strings.Contains(res.Remedy, "sentinel") || !strings.Contains(res.Remedy, "base snapshot") {
		t.Errorf("WARN remedy must name the sentinel-base alternative and the check: %s", res.Remedy)
	}
}
