package quota

// Tool-output capture tests for the verbose probe debug log (quota_probe_debug.jsonl).
//
// A failed ai-usagebar probe used to record only error: "exit status 2": the
// actionable stderr line ("unknown field `muse`") survived nowhere in the debug
// log and had to be recovered from a telemetry tooltip. These tests pin the
// fixed contract: every attempt (including failures) records the exit status,
// the FULL bounded redacted stderr, stdout length/payload when present, and the
// resolved ai-usagebar config fingerprint (path/mtime/size/hash).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// unknownFieldMuseStderr mirrors the host ai-usagebar error that started the
// 2026-10-16 metamuse-coder outage.
const unknownFieldMuseStderr = "config.toml: line 22, column 2: unknown field `muse`, expected one of `openai`, `muse-code`"

// writeStubAIUsageBar writes an executable ai-usagebar script into a fresh bin
// dir and points PATH at it, matching findAIUsageBarBinary's LookPath. The
// script must use only absolute interpreters (its shebang) and shell builtins,
// because PATH contains nothing else.
func writeStubAIUsageBar(t *testing.T, script string) {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ai-usagebar"), []byte(script), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	t.Setenv("PATH", binDir)
}

// failingStubAIUsageBar exits 2 printing stderr and nothing on stdout.
func failingStubAIUsageBar(t *testing.T, stderr string) {
	t.Helper()
	writeStubAIUsageBar(t, "#!/bin/sh\nprintf '%s' '"+stderr+"' >&2\nexit 2\n")
}

// failingRecordForPlan returns the newest failing debug record for plan.
func failingRecordForPlan(t *testing.T, tr *Tracker, plan string) map[string]any {
	t.Helper()
	var rec map[string]any
	for _, row := range readDebugRecords(t, tr) {
		if p, _ := row["plan"].(string); p != plan {
			continue
		}
		if ok, _ := row["success"].(bool); !ok {
			rec = row
		}
	}
	return rec
}

// A stub exit 2 with the real schema error must land exit status, the full
// stderr text and the config fingerprint (path/mtime/size/hash) in the record.
func TestProbeDebugFailureCapturesStderrExitAndConfigFingerprint(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfgBody := []byte("[muse]\nenabled = true\n")
	if err := os.WriteFile(cfgPath, cfgBody, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("AI_USAGEBAR_CONFIG", cfgPath)
	ResetAIUsageBarConfigCacheForTest()
	t.Cleanup(ResetAIUsageBarConfigCacheForTest)

	failingStubAIUsageBar(t, unknownFieldMuseStderr)

	tr, _ := debugTestTracker(t, NewDefaultProber(nil))
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick must stay green on probe failure: %v", err)
	}

	rec := failingRecordForPlan(t, tr, "metamuse-coder")
	if rec == nil {
		t.Fatalf("no failing metamuse-coder debug record written")
	}
	if code, _ := rec["exit_code"].(float64); int(code) != 2 {
		t.Errorf("exit_code = %v, want 2 (row %v)", rec["exit_code"], rec)
	}
	if stderr, _ := rec["stderr"].(string); !strings.Contains(stderr, "unknown field `muse`") {
		t.Errorf("stderr = %q, want the tool's schema error", stderr)
	}

	fp, _ := rec["ai_usagebar_config"].(map[string]any)
	if fp == nil {
		t.Fatalf("ai_usagebar_config fingerprint missing: %v", rec)
	}
	if got, _ := fp["path"].(string); got != cfgPath {
		t.Errorf("fingerprint path = %q, want %q", got, cfgPath)
	}
	sum := sha256.Sum256(cfgBody)
	if got, _ := fp["sha256"].(string); got != hex.EncodeToString(sum[:]) {
		t.Errorf("fingerprint sha256 = %q, want %q", got, hex.EncodeToString(sum[:]))
	}
	if sz, _ := fp["size"].(float64); int64(sz) != int64(len(cfgBody)) {
		t.Errorf("fingerprint size = %v, want %d", fp["size"], len(cfgBody))
	}
	if mt, _ := fp["mtime"].(string); mt == "" {
		t.Errorf("fingerprint mtime missing: %v", fp)
	}

	// The tick_skip gap reason must name the schema error too, not just the
	// exit status, so doctor/gap readers diagnose it without the debug log.
	gaps, err := tr.ReadGaps(0, "metamuse-coder")
	if err != nil {
		t.Fatalf("ReadGaps: %v", err)
	}
	sawReason := false
	for _, g := range gaps {
		if g != nil && strings.Contains(g.Reason, "unknown field `muse`") {
			sawReason = true
		}
	}
	if !sawReason {
		t.Errorf("no tick_skip gap reason carries the schema error: %+v", gaps)
	}
}

// A failure with no stdout must still write a bounded record and must not
// crash; a large stderr is clipped with an explicit omission marker.
func TestProbeDebugFailedProbeNoStdoutBounded(t *testing.T) {
	writeStubAIUsageBar(t, "#!/bin/sh\n"+
		"i=0\n"+
		"while [ $i -lt 200 ]; do\n"+
		"  printf '%s' 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx' >&2\n"+
		"  i=$((i+1))\n"+
		"done\n"+
		"exit 2\n")

	tr, _ := debugTestTracker(t, NewDefaultProber(nil))
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick must stay green on probe failure: %v", err)
	}

	rec := failingRecordForPlan(t, tr, "metamuse-coder")
	if rec == nil {
		t.Fatalf("no failing metamuse-coder debug record written")
	}
	stderr, _ := rec["stderr"].(string)
	if len(stderr) > 8192+64 {
		t.Errorf("stderr not bounded: %d bytes (bound 8192)", len(stderr))
	}
	if !strings.Contains(stderr, "stderr truncated") {
		t.Errorf("bounded stderr must carry an omission marker, got %q", stderr[:min(len(stderr), 80)])
	}
	if n, ok := rec["stdout_bytes"]; ok {
		if f, _ := n.(float64); int(f) != 0 {
			t.Errorf("stdout_bytes = %v, want 0/absent", n)
		}
	}
}

// A credential-shaped value in stderr must be redacted before it reaches the
// debug log, exactly like payload credentials.
func TestProbeDebugRedactsStderrCredential(t *testing.T) {
	fake := "PLANTED-FAKE-TOKEN-DELTA-444"
	failingStubAIUsageBar(t, "auth failed api_key="+fake+" retrying")

	tr, _ := debugTestTracker(t, NewDefaultProber(nil))
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	raw, err := os.ReadFile(tr.ProbeDebugLogPath())
	if err != nil {
		t.Fatalf("read debug log: %v", err)
	}
	if strings.Contains(string(raw), fake) {
		t.Fatalf("planted credential appears verbatim in the debug log stderr")
	}
	rec := failingRecordForPlan(t, tr, "metamuse-coder")
	if rec == nil {
		t.Fatalf("no failing debug record written")
	}
	if stderr, _ := rec["stderr"].(string); !strings.Contains(stderr, "REDACTED") {
		t.Errorf("stderr = %q, want redaction marker", stderr)
	}
}

// ComputePlanHealth (doctor's Plan Probe Health) must surface the stored
// stderr, not just "exit status 2", when the debug record separates them.
func TestComputePlanHealthSurfacesProbeStderr(t *testing.T) {
	now := testHealthNow()
	latest := map[string]*QuotaSnapshot{
		"openai-codex": testSnap("openai-codex", 1*time.Minute, 2),
	}
	debug := []*ProbeDebugRecord{{
		Timestamp: now.Add(-2 * time.Minute),
		Kind:      ProbeDebugKindFallback,
		Plan:      "metamuse-coder",
		Success:   false,
		Error:     "exit status 2",
		Stderr:    unknownFieldMuseStderr,
	}}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, nil, nil, debug))
	if got["metamuse-coder"].Status != PlanHealthFailing {
		t.Fatalf("status = %q, want failing", got["metamuse-coder"].Status)
	}
	if !strings.Contains(got["metamuse-coder"].LastError, "unknown field `muse`") {
		t.Errorf("last_error = %q, must carry the schema error text", got["metamuse-coder"].LastError)
	}
}

// The per-plan probe must REQUEST ai-usagebar's `muse-code`, while legacy
// config keys (`muse`) still enable the plan on READ.
func TestProbeRequestsMuseCodeVendorWhileReadingLegacyConfig(t *testing.T) {
	argvFile := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("STUB_ARGV_FILE", argvFile)
	writeStubAIUsageBar(t, "#!/bin/sh\n"+
		"printf '%s\\n' \"$@\" >> \"$STUB_ARGV_FILE\"\n"+
		"if [ \"$1\" = \"--vendor\" ]; then printf '%s' '{\"text\":\"2%\",\"tooltip\":\"Resets in 4h\"}'; fi\n"+
		"exit 0\n")

	prober := &AIUsageBarProber{}
	snap, _, err := prober.ProbeWithDebug(context.Background(), &Plan{ID: "metamuse-coder", Vendor: "metamuse"})
	if err != nil || snap == nil {
		t.Fatalf("ProbeWithDebug: snap=%v err=%v", snap, err)
	}

	raw, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("read argv log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	requested := ""
	for i := 0; i+1 < len(lines); i++ {
		if lines[i] == "--vendor" {
			requested = lines[i+1]
		}
	}
	if requested != "muse-code" {
		t.Errorf("per-plan probe requested --vendor %q, want muse-code (argv=%q)", requested, string(raw))
	}

	legacy := &AIUsageBarConfig{Vendors: map[string]AIUsageBarVendorStatus{
		"muse": {Vendor: "muse", Enabled: true},
	}}
	if !IsPlanEnabledInAIUsageBar("metamuse-coder", "metamuse", legacy) {
		t.Errorf("legacy [muse] config must still enable metamuse-coder on read")
	}
	canonical := &AIUsageBarConfig{Vendors: map[string]AIUsageBarVendorStatus{
		"muse-code": {Vendor: "muse-code", Enabled: true},
	}}
	if !IsPlanEnabledInAIUsageBar("metamuse-coder", "metamuse", canonical) {
		t.Errorf("upstream [muse-code] config must enable metamuse-coder")
	}
	if got := MapPlanToAIUsageBarVendor("metamuse-coder", "metamuse"); got != "muse-code" {
		t.Errorf("MapPlanToAIUsageBarVendor = %q, want muse-code", got)
	}
}
