package quota

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeAllPlansDisabledRegistry writes a durable dir whose quota_config.json
// disables every built-in plan, so the registry holds no enabled plan at all.
func writeAllPlansDisabledRegistry(t *testing.T, dir string) {
	t.Helper()
	cfg := Config{IntervalSec: 30, Plans: map[string]*Plan{}}
	for id := range DefaultPlans() {
		cfg.Plans[id] = &Plan{ID: id, Enabled: false}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal registry config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_config.json"), data, 0o644); err != nil {
		t.Fatalf("write registry config: %v", err)
	}
}

func TestRegistryEnabledPlansSoleAuthority(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := reg.SetEnabled("anthropic-claude", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	for _, p := range reg.EnabledPlans() {
		if p.ID == "anthropic-claude" {
			t.Fatalf("anthropic-claude must not be in EnabledPlans after Disable")
		}
	}
	if err := reg.SetEnabled("anthropic-claude", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	found := false
	for _, p := range reg.EnabledPlans() {
		if p.ID == "anthropic-claude" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("anthropic-claude must be in EnabledPlans after Enable")
	}
}

// No evidence yet: pending first poll.
func TestPlanHealthReportForDirNoEvidence(t *testing.T) {
	dir := t.TempDir()

	report := PlanHealthReportForDir(dir, time.Now().UTC())

	if len(report.Health) != 0 {
		t.Errorf("health = %+v, want empty before the first poll", report.Health)
	}
	if report.Evidence {
		t.Errorf("evidence = true, want false on an empty durable dir")
	}
	if len(report.KnownPlans) == 0 {
		t.Errorf("known = %v, want the registry's enabled plans", report.KnownPlans)
	}
}

// Zero known plans entirely: nothing enabled in the registry and no evidence.
func TestPlanHealthReportForDirZeroKnownPlans(t *testing.T) {
	dir := t.TempDir()
	writeAllPlansDisabledRegistry(t, dir)

	report := PlanHealthReportForDir(dir, time.Now().UTC())

	if len(report.KnownPlans) != 0 {
		t.Fatalf("report = %+v, want no known plans", report)
	}
	if report.Evidence {
		t.Errorf("evidence = true, want false on an empty durable dir")
	}
}

// A directory holding quota_state.json but no telemetry (a rotated log, or a
// failed append that still saved state) is still evaluable: the state file's
// last REAL reading is evidence a plan reported, so health must classify it
// (stale here) instead of leaving the list empty for a pending-first-poll
// report. Presence is the test, never the reading's age.
func TestPlanHealthReportForDirStateOnlyIsEvaluable(t *testing.T) {
	dir := t.TempDir()
	readAt := time.Now().UTC().Add(-48 * time.Hour)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + readAt.Format(time.RFC3339) + `","used_percent":42,"window_minutes":10080,"source":"ai-usagebar"}` +
		`},"last_edge_times":{},"updated":"` + readAt.Format(time.RFC3339) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}

	report := PlanHealthReportForDir(dir, time.Now().UTC())

	if !report.Evidence {
		t.Error("evidence = false, want true: quota_state.json holds a real reading")
	}
	if len(report.Health) != 1 {
		t.Fatalf("health = %+v, want one evaluated plan from state alone", report.Health)
	}
	h := report.Health[0]
	if h.Plan != "openai-codex" || h.Status != PlanHealthStale {
		t.Errorf("health = %+v, want openai-codex stale (48h-old reading)", h)
	}
}
