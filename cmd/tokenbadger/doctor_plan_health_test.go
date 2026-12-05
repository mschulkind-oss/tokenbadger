package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// Fixture: ticks proceeding (openai-codex fresh) but metamuse-coder failing
// with tick_skip markers and no successful telemetry, mirroring the host
// ai-usagebar config.toml 'muse' outage.
func writePlanHealthFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UTC()
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	recent := now.Add(-2 * time.Minute).Format(time.RFC3339)
	state := `{"last_snapshots":{"openai-codex":{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"window_minutes":300,"source":"t"}},"last_edge_times":{},"updated":"` + fresh + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0644); err != nil {
		t.Fatal(err)
	}
	// Health recency reads the telemetry record, so the fresh openai-codex
	// reading that proves ticks proceed must be a telemetry row too.
	tel := `{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(tel), 0644); err != nil {
		t.Fatal(err)
	}
	gaps := `{"kind":"tick_skip","plan":"metamuse-coder","reason":"exit status 2: unknown field 'muse'","timestamp":"` + recent + `","build_version":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_gaps.jsonl"), []byte(gaps), 0644); err != nil {
		t.Fatal(err)
	}
	debug := `{"timestamp":"` + recent + `","tick_seq":7,"kind":"bulk","command":"ai-usagebar usage --json","duration_secs":0.1,"success":false,"error":"exit status 2: unknown field 'muse'","plans_missing":["metamuse-coder"],"build_version":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_probe_debug.jsonl"), []byte(debug), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Fixture: ticks proceeding (openai-codex fresh) and metamuse-coder's NEWEST
// telemetry row is the ai-usagebar warning-glyph sentinel while an earlier row
// is a real reading. The doctor must name the last SUCCESSFUL reading, not the
// sentinel tick that failed.
func writePlanHealthSentinelFixture(t *testing.T) (dir, good, sentinel string) {
	t.Helper()
	dir = t.TempDir()
	now := time.Now().UTC()
	good = now.Add(-40 * time.Minute).Format(time.RFC3339)
	sentinel = now.Add(-1 * time.Minute).Format(time.RFC3339)
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"window_minutes":300,"source":"t"},` +
		`"metamuse-coder":{"plan":"metamuse-coder","timestamp":"` + sentinel + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}` +
		`},"last_edge_times":{},"updated":"` + fresh + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0644); err != nil {
		t.Fatal(err)
	}
	tel := `{"plan":"metamuse-coder","timestamp":"` + good + `","used_percent":2,"window_minutes":300,"source":"ai-usagebar","plan_type":"Muse Code Power Usage"}` + "\n" +
		`{"plan":"metamuse-coder","timestamp":"` + sentinel + `","used_percent":0,"source":"","raw_text":"\u26a0"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(tel), 0644); err != nil {
		t.Fatal(err)
	}
	return dir, good, sentinel
}

func TestCheckPlanHealthNamesLastSuccessNotSentinel(t *testing.T) {
	dir, good, sentinel := writePlanHealthSentinelFixture(t)
	got := checkPlanHealth(dir)
	if got.RawCode != StatusFail {
		t.Fatalf("status = %s (%s), want FAIL", got.Status, got.Details)
	}
	if !containsStr(got.Details, "metamuse-coder") {
		t.Errorf("details %q must name the failing plan", got.Details)
	}
	if !containsStr(got.Details, good) {
		t.Errorf("details %q must name the last SUCCESSFUL reading %s", got.Details, good)
	}
	if containsStr(got.Details, sentinel) {
		t.Errorf("details %q must not present the sentinel tick %s as a success", got.Details, sentinel)
	}
}

func TestCheckPlanHealthFailsNamingMetamuse(t *testing.T) {
	dir := writePlanHealthFixture(t)
	got := checkPlanHealth(dir)
	if got.RawCode != StatusFail {
		t.Fatalf("status = %s (%s), want FAIL", got.Status, got.Details)
	}
	for _, want := range []string{"metamuse-coder", "tick_skip", "exit status 2"} {
		if !containsStr(got.Details, want) {
			t.Errorf("details %q must name %q (plan, marker kind, error)", got.Details, want)
		}
	}
}

func TestCheckPlanHealthPassesWhenFresh(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339)
	state := `{"last_snapshots":{"openai-codex":{"plan":"openai-codex","timestamp":"` + now + `","used_percent":2,"window_minutes":300,"source":"t"}},"last_edge_times":{},"updated":"` + now + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0644); err != nil {
		t.Fatal(err)
	}
	tel := `{"plan":"openai-codex","timestamp":"` + now + `","used_percent":2,"window_minutes":300,"source":"t"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(tel), 0644); err != nil {
		t.Fatal(err)
	}
	got := checkPlanHealth(dir)
	if got.RawCode != StatusPass {
		t.Fatalf("status = %s (%s), want PASS", got.Status, got.Details)
	}
}

func TestCheckPlanHealthSilentBeforeFirstPoll(t *testing.T) {
	got := checkPlanHealth(t.TempDir())
	if got.RawCode != StatusPass {
		t.Fatalf("empty durable dir = %s (%s), want PASS (pending first poll)", got.Status, got.Details)
	}
}

func containsStr(hay, needle string) bool {
	return len(hay) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(hay); i++ {
			if hay[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	}())
}

// allPlansDisabledRegistry writes a durable dir whose quota_config.json
// disables every built-in plan, so the registry holds no enabled plan at all.
func allPlansDisabledRegistry(t *testing.T, dir string) {
	t.Helper()
	cfg := quota.Config{Plans: map[string]*quota.Plan{}}
	for id := range quota.DefaultPlans() {
		cfg.Plans[id] = &quota.Plan{ID: id, Enabled: false}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal registry config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_config.json"), data, 0644); err != nil {
		t.Fatalf("write registry config: %v", err)
	}
}

// Every plan excluded by the ai-usagebar config must WARN and name the fact and
// the config file. A PASS here would be indistinguishable from a daemon that
// has not polled yet, which is how a real outage stayed masked exactly when
// collection went quiet.
func TestCheckPlanHealthWarnsWhenEveryPlanExcluded(t *testing.T) {
	dir := writeExcludedPlanHealthFixture(t)
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	got := checkPlanHealth(dir)

	if got.RawCode != StatusWarn {
		t.Fatalf("status = %s (%s), want WARN when every plan is excluded", got.Status, got.Details)
	}
	for _, want := range []string{"excluded by the ai-usagebar config", cfgPath, "anthropic-claude"} {
		if !containsStr(got.Details, want) {
			t.Errorf("details %q must name %q", got.Details, want)
		}
	}
	if containsStr(got.Details, "pending first daemon poll") {
		t.Errorf("details %q must not claim a pending first poll when every plan is excluded", got.Details)
	}
	if got.Remedy == "" {
		t.Errorf("a WARN must tell the operator what to change")
	}
}

// The same all-excluded state before any evidence exists must warn too: no
// plan is collectable, so nothing is pending.
func TestCheckPlanHealthWarnsWhenEveryPlanExcludedBeforeFirstPoll(t *testing.T) {
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	got := checkPlanHealth(t.TempDir())

	if got.RawCode != StatusWarn {
		t.Fatalf("status = %s (%s), want WARN when every plan is excluded", got.Status, got.Details)
	}
	if !containsStr(got.Details, cfgPath) {
		t.Errorf("details %q must name the excluding config %s", got.Details, cfgPath)
	}
}

// No evidence and nothing excluded keeps the exact pending-first-poll PASS.
func TestCheckPlanHealthPendingFirstPollWhenNothingExcluded(t *testing.T) {
	setAIUsageBarConfig(t, "")

	got := checkPlanHealth(t.TempDir())

	if got.RawCode != StatusPass {
		t.Fatalf("status = %s (%s), want PASS", got.Status, got.Details)
	}
	if got.Details != "no probe evidence yet (pending first daemon poll)" {
		t.Errorf("details = %q, want the unchanged pending-first-poll text", got.Details)
	}
}

// No known plan at all (registry empty, no evidence) is reported plainly
// instead of as a pending poll.
func TestCheckPlanHealthWarnsWhenNoPlansKnown(t *testing.T) {
	dir := t.TempDir()
	allPlansDisabledRegistry(t, dir)
	setAIUsageBarConfig(t, "")

	got := checkPlanHealth(dir)

	if got.RawCode != StatusWarn {
		t.Fatalf("status = %s (%s), want WARN with no plan to monitor", got.Status, got.Details)
	}
	if containsStr(got.Details, "pending first daemon poll") {
		t.Errorf("details %q must not claim a pending first poll when no plan is known", got.Details)
	}
	if !containsStr(got.Details, "no plans known") {
		t.Errorf("details %q must say plainly that no plan is known", got.Details)
	}
}

// A state-only directory (a rotated telemetry log, or a failed append that
// still saved state) holds the last REAL reading, so doctor must evaluate it:
// a 48h-old reading is stale, never a PASS claiming a pending first poll.
func TestCheckPlanHealthEvaluatesStateOnlyDirectory(t *testing.T) {
	dir := t.TempDir()
	setAIUsageBarConfig(t, "")
	readAt := time.Now().UTC().Add(-48 * time.Hour)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + readAt.Format(time.RFC3339) + `","used_percent":42,"window_minutes":10080,"source":"ai-usagebar"}` +
		`},"last_edge_times":{},"updated":"` + readAt.Format(time.RFC3339) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}

	got := checkPlanHealth(dir)

	if containsStr(got.Details, "pending first daemon poll") {
		t.Fatalf("details = %q, want an evaluated plan, not a pending first poll", got.Details)
	}
	if got.RawCode != StatusWarn {
		t.Fatalf("status = %s (%s), want WARN for a 48h-old state reading", got.Status, got.Details)
	}
	if !containsStr(got.Details, "openai-codex") || !containsStr(got.Details, "stale") {
		t.Errorf("details = %q, want openai-codex reported stale", got.Details)
	}
}
