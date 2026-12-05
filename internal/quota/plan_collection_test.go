package quota

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// planCollectionIDs flattens a plan slice to its ids for test assertions and
// failure messages.
func planCollectionIDs(plans []*Plan) []string {
	out := make([]string, 0, len(plans))
	for _, p := range plans {
		if p != nil {
			out = append(out, p.ID)
		}
	}
	return out
}

func hasPlanCollectionID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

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

// PlanCollectionFor splits one plan set by the ai-usagebar gate so a read
// surface can NAME what the gate dropped instead of silently reporting a
// smaller active set.
func TestPlanCollectionForSplitsCollectableAndExcluded(t *testing.T) {
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	enabled := reg.EnabledPlans()
	if len(enabled) < 2 {
		t.Fatalf("fixture needs several enabled plans, got %v", planCollectionIDs(enabled))
	}
	cfgPath := setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	split := PlanCollectionFor(enabled)

	if got := planCollectionIDs(split.Collectable); len(got) != 1 || got[0] != "openai-codex" {
		t.Fatalf("collectable = %v, want only openai-codex", got)
	}
	if got := planCollectionIDs(split.Excluded); len(got) != len(enabled)-1 {
		t.Fatalf("excluded = %v, want every enabled plan but openai-codex", got)
	}
	for _, id := range planCollectionIDs(split.Excluded) {
		if id == "openai-codex" {
			t.Errorf("openai-codex is enabled in ai-usagebar and must not be excluded")
		}
	}
	if split.ConfigSource != cfgPath {
		t.Errorf("config source = %q, want the resolved %q", split.ConfigSource, cfgPath)
	}
}

// The gate keeps every plan when the config is unreadable or vendor-less: the
// fail-safe item 27 established, now visible through the split as well.
func TestPlanCollectionForFailSafeKeepsEveryPlan(t *testing.T) {
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	enabled := reg.EnabledPlans()
	setAIUsageBarConfig(t, "")

	split := PlanCollectionFor(enabled)

	if len(split.Excluded) != 0 {
		t.Errorf("a vendor-less config must exclude nothing, got %v", planCollectionIDs(split.Excluded))
	}
	if len(split.Collectable) != len(enabled) {
		t.Errorf("collectable = %v, want all %d enabled plans", planCollectionIDs(split.Collectable), len(enabled))
	}
}

// Every known plan excluded: the state item 31 must surface. Health alone is
// empty here, exactly as it is before the first poll, so the report has to
// carry the excluded set and the config that excluded it.
func TestPlanHealthReportForDirAllPlansExcluded(t *testing.T) {
	dir := writeAnthropicHealthFixture(t)
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	report := PlanHealthReportForDir(dir, time.Now().UTC())

	if len(report.Health) != 0 {
		t.Fatalf("health = %+v, want empty when every plan is excluded", report.Health)
	}
	if len(report.CollectablePlans) != 0 {
		t.Errorf("collectable = %v, want none", report.CollectablePlans)
	}
	for _, want := range []string{"anthropic-claude", "openai-codex"} {
		if !hasPlanCollectionID(report.ExcludedPlans, want) {
			t.Errorf("excluded = %v, want %s named", report.ExcludedPlans, want)
		}
	}
	if report.ConfigSource != cfgPath {
		t.Errorf("config source = %q, want %q", report.ConfigSource, cfgPath)
	}
	if !report.Evidence {
		t.Errorf("evidence = false, want true: the fixture holds telemetry and gap rows")
	}
}

// No evidence yet and nothing excluded: pending first poll, unchanged.
func TestPlanHealthReportForDirNoEvidenceNothingExcluded(t *testing.T) {
	dir := t.TempDir()
	setAIUsageBarConfig(t, "")

	report := PlanHealthReportForDir(dir, time.Now().UTC())

	if len(report.Health) != 0 {
		t.Errorf("health = %+v, want empty before the first poll", report.Health)
	}
	if report.Evidence {
		t.Errorf("evidence = true, want false on an empty durable dir")
	}
	if len(report.ExcludedPlans) != 0 {
		t.Errorf("excluded = %v, want none", report.ExcludedPlans)
	}
	if len(report.KnownPlans) == 0 || len(report.CollectablePlans) != len(report.KnownPlans) {
		t.Errorf("known = %v collectable = %v, want the registry's enabled plans collectable", report.KnownPlans, report.CollectablePlans)
	}
}

// Zero known plans entirely: nothing enabled in the registry and no evidence.
func TestPlanHealthReportForDirZeroKnownPlans(t *testing.T) {
	dir := t.TempDir()
	writeAllPlansDisabledRegistry(t, dir)
	setAIUsageBarConfig(t, "")

	report := PlanHealthReportForDir(dir, time.Now().UTC())

	if len(report.KnownPlans) != 0 || len(report.CollectablePlans) != 0 || len(report.ExcludedPlans) != 0 {
		t.Fatalf("report = %+v, want no known, collectable, or excluded plans", report)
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
	setAIUsageBarConfig(t, "")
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
