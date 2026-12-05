package quota

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// truncateRawPayload keeps small payloads verbatim and marks the dropped tail
// explicitly instead of silently dropping bytes.
func TestTruncateRawPayload(t *testing.T) {
	small := `{"entries":[]}`
	if got := truncateRawPayload(small); got != small {
		t.Fatalf("small payload changed: %q", got)
	}

	big := strings.Repeat("x", maxRawPayloadBytes+500)
	got := truncateRawPayload(big)
	if !strings.Contains(got, "raw payload truncated: 500 bytes omitted") {
		t.Fatalf("large payload missing truncation marker: %q", got)
	}
	if len(got) > maxRawPayloadBytes+128 {
		t.Fatalf("truncated payload not bounded: %d bytes", len(got))
	}
	if !strings.HasPrefix(got, strings.Repeat("x", maxRawPayloadBytes)) {
		t.Fatalf("truncated payload lost its prefix")
	}
}

// reportJSON is a two-window ai-usagebar report used to exercise the raw-payload
// and per-window fields end to end.
const reportJSON = `{"version":1,"entries":[{"id":"openai","name":"openai","plan":"Pro","metrics":[{"label":"Session","percent":2,"value":"2%","detail":"Resets in 4h 09m","window_secs":18000},{"label":"Weekly","percent":4,"value":"4%","reset_at":"2026-10-19T00:00:00Z","window_secs":604800}]}]}`

// TestProbeAllRecordsRawPayloadAndWindows stubs ai-usagebar and asserts the bulk
// probe copies the raw response and every labeled window onto each snapshot.
func TestProbeAllRecordsRawPayloadAndWindows(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	stub := "#!/bin/sh\nprintf '%s' '" + reportJSON + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "ai-usagebar"), []byte(stub), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	t.Setenv("PATH", binDir)

	snaps, err := (&AIUsageBarProber{}).ProbeAll(context.Background())
	if err != nil {
		t.Fatalf("ProbeAll: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}
	snap := snaps[0]
	if snap.RawPayload != reportJSON {
		t.Fatalf("raw payload not recorded:\n got %q\nwant %q", snap.RawPayload, reportJSON)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("expected 2 labeled windows, got %+v", snap.Windows)
	}
	if snap.Windows[0].Label != "Session" || snap.Windows[1].Label != "Weekly" {
		t.Fatalf("window labels not retained: %+v", snap.Windows)
	}
}

// TestTelemetryRowCarriesProvenance asserts a written telemetry row exposes the
// raw payload, the labeled windows, and the running build version.
func TestTelemetryRowCarriesProvenance(t *testing.T) {
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)

	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, NewDefaultProber(nil), nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}

	tr.appendTelemetry(&QuotaSnapshot{
		Plan:       "openai-codex",
		Timestamp:  time.Now().UTC(),
		RawPayload: reportJSON,
		Windows: []QuotaWindow{
			{Label: "Session", UsedPercent: 2, WindowMinutes: 300},
			{Label: "Weekly", UsedPercent: 4, WindowMinutes: 10080},
		},
	})

	raw, err := os.ReadFile(tr.TelemetryLogPath())
	if err != nil {
		t.Fatalf("read telemetry: %v", err)
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &row); err != nil {
		t.Fatalf("telemetry row is not valid JSON: %v", err)
	}
	if row["raw_payload"] != reportJSON {
		t.Fatalf("raw_payload missing or wrong: %v", row["raw_payload"])
	}
	if v, _ := row["build_version"].(string); v == "" {
		t.Fatalf("build_version missing from telemetry row: %v", row)
	}
	windows, ok := row["windows"].([]any)
	if !ok || len(windows) != 2 {
		t.Fatalf("windows missing from telemetry row: %v", row["windows"])
	}
}

// TestStateRecordsBuildVersion asserts the atomic state file names the running
// build, not just telemetry rows.
func TestStateRecordsBuildVersion(t *testing.T) {
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)

	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, NewDefaultProber(nil), nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	if err := tr.saveState(); err != nil {
		t.Fatalf("saveState: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dbDir, "quota_state.json"))
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var state TrackerState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("state not valid JSON: %v", err)
	}
	if state.BuildVersion == "" {
		t.Fatalf("build_version missing from quota_state.json")
	}
}
