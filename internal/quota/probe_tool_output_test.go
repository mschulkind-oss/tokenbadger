package quota

import (
	"strings"
	"testing"
	"time"
)

const unknownFieldMuseStderr = "config.toml: line 22, column 2: unknown field `muse`, expected one of `openai`, `muse-code`"

func TestProbeDebugStderrBoundedAndRedacted(t *testing.T) {
	longStderr := strings.Repeat("x", maxStderrDebugBytes+200)
	bounded := boundStderr(longStderr)
	if len(bounded) > maxStderrDebugBytes+64 {
		t.Errorf("stderr not bounded: %d bytes (bound %d)", len(bounded), maxStderrDebugBytes)
	}
	if !strings.Contains(bounded, "stderr truncated") {
		t.Errorf("bounded stderr must carry an omission marker, got %q", bounded[:min(len(bounded), 80)])
	}

	fake := "PLANTED-FAKE-TOKEN-DELTA-444"
	rec := newFallbackDebugRecord(1, &FallbackProbeDebug{
		PlanID:   "metamuse-coder",
		Success:  false,
		Error:    "exit status 2",
		ExitCode: 2,
		Stderr:   "auth failed api_key=" + fake + " retrying",
	}, nil)
	if strings.Contains(rec.Stderr, fake) {
		t.Fatalf("planted credential appears verbatim in debug record stderr")
	}
	if !strings.Contains(rec.Stderr, "REDACTED") {
		t.Errorf("stderr = %q, want redaction marker", rec.Stderr)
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
