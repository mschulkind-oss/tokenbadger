package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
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

func writeSentinelFixture(t *testing.T, dir string, ev quota.ContinuitySentinelEvent) {
	t.Helper()
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, quota.ContinuitySentinelsFilename), append(raw, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorQuotaContinuity_CleanPasses(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}

	code := runDoctor([]string{"quota-continuity", "--json", "--durable-dir", dir}, out, diag)
	if code != 0 {
		t.Fatalf("expected exit 0 on clean dir, got %d (out: %s, diag: %s)", code, out.String(), diag.String())
	}
	var rep QuotaContinuityReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if rep.Failed != 0 || rep.Warnings != 0 {
		t.Fatalf("expected 0 failed and 0 warnings, got %+v", rep)
	}
	if len(rep.Sentinels) != 0 {
		t.Fatalf("expected 0 sentinels, got %+v", rep.Sentinels)
	}
}

func TestDoctorQuotaContinuity_UnmarkedRecoveryFails(t *testing.T) {
	dir := t.TempDir()
	writeContinuityEdges(t, dir, "muse-code", 0, 90, 13*time.Hour, false)

	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	code := runDoctor([]string{"quota-continuity", "--json", "--durable-dir", dir}, out, diag)
	if code != 1 {
		t.Fatalf("expected exit 1 on unmarked stale recovery, got %d", code)
	}
	var rep QuotaContinuityReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if rep.Failed != 1 {
		t.Fatalf("expected 1 failed check, got %+v", rep)
	}
}

func TestDoctorQuotaContinuity_UnresetSentinelWarnsAndReportsJSON(t *testing.T) {
	dir := t.TempDir()
	detected := time.Date(2026, 10, 23, 16, 41, 0, 0, time.UTC)
	writeSentinelFixture(t, dir, quota.ContinuitySentinelEvent{
		Plan:             "antigravity",
		Window:           "Gemini/300",
		Kind:             quota.SentinelKindUnreset,
		PrePercent:       95,
		TransientPercent: 0,
		RecoveredPercent: 95,
		FirstSeenAt:      detected.Add(-3 * time.Minute),
		DetectedAt:       detected,
		HysteresisSecs:   180,
		PollsObserved:    3,
		Detail:           "phantom reset 95% -> 0% reverted to 95% after 180s",
	})

	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	code := run([]string{"doctor", "quota-continuity", "--json", "--durable-dir", dir}, out, diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("expected exit 0 when hysteresis caught sentinel with no edge failure, got %d (out: %s)", code, out.String())
	}
	var rep QuotaContinuityReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if rep.Warnings != 1 || rep.Failed != 0 {
		t.Fatalf("expected 1 warning and 0 failed, got %+v", rep)
	}
	if len(rep.Sentinels) != 1 || rep.Sentinels[0].Plan != "antigravity" {
		t.Fatalf("expected 1 antigravity sentinel in JSON output, got %+v", rep.Sentinels)
	}

	// Text mode also succeeds deterministically.
	out.Reset()
	diag.Reset()
	code = runDoctor([]string{"quota-continuity", "--durable-dir", dir}, out, diag)
	if code != 0 {
		t.Fatalf("expected text mode exit 0, got %d", code)
	}
	if !strings.Contains(out.String(), "Quota Continuity Sentinels") || !strings.Contains(out.String(), "antigravity") {
		t.Fatalf("expected sentinel details in text output, got:\n%s", out.String())
	}
}
