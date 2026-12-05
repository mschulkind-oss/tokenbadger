package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// setAIUsageBarConfig points the process at a fresh ai-usagebar config.toml so
// a test can declare exactly which vendors are enabled, and resets the resolver
// cache so the new file is read immediately. It returns the config path so a
// test can assert a read surface names the file that excluded a plan. The
// cleanup reset keeps the cached config from leaking into the next test in the
// package.
func setAIUsageBarConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write ai-usagebar config: %v", err)
	}
	t.Setenv("AI_USAGEBAR_CONFIG", path)
	quota.ResetAIUsageBarConfigCacheForTest()
	t.Cleanup(quota.ResetAIUsageBarConfigCacheForTest)
	return path
}

// writeExcludedPlanHealthFixture is a durable dir whose only failing plan is
// anthropic-claude (fresh sentinel plus a recent tick_skip marker), with
// openai-codex fresh so ticks are visibly proceeding.
func writeExcludedPlanHealthFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UTC()
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	recent := now.Add(-2 * time.Minute).Format(time.RFC3339)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"window_minutes":300,"source":"t"},` +
		`"anthropic-claude":{"plan":"anthropic-claude","timestamp":"` + fresh + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}` +
		`},"last_edge_times":{},"updated":"` + fresh + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	tel := `{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"window_minutes":300,"source":"t"}` + "\n" +
		`{"plan":"anthropic-claude","timestamp":"` + fresh + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(tel), 0o644); err != nil {
		t.Fatal(err)
	}
	gaps := `{"kind":"tick_skip","plan":"anthropic-claude","reason":"credentials error","timestamp":"` + recent + `","build_version":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_gaps.jsonl"), []byte(gaps), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Plan Probe Health must not FAIL on a plan whose only problem is that it is no
// longer configured in ai-usagebar: it must be omitted from the check.
func TestCheckPlanHealthOmitsPlanNotEnabledInAIUsageBar(t *testing.T) {
	dir := writeExcludedPlanHealthFixture(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	got := checkPlanHealth(dir)

	if got.RawCode != StatusPass {
		t.Fatalf("status = %s (%s), want PASS with the unconfigured plan omitted", got.Status, got.Details)
	}
	if containsStr(got.Details, "anthropic-claude") {
		t.Errorf("details %q must not name a plan ai-usagebar does not enable", got.Details)
	}
}

// Control: the same fixture's failing plan is still reported when its vendor is
// enabled, so the exclusion cannot swallow real failures.
func TestCheckPlanHealthStillFailsForEnabledPlan(t *testing.T) {
	dir := writeExcludedPlanHealthFixture(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n[anthropic]\nenabled = true\n")

	got := checkPlanHealth(dir)

	if got.RawCode != StatusFail {
		t.Fatalf("status = %s (%s), want FAIL for an enabled failing plan", got.Status, got.Details)
	}
	if !containsStr(got.Details, "anthropic-claude") {
		t.Errorf("details %q must name the enabled failing plan", got.Details)
	}
}

// History for a plan ai-usagebar no longer enables stays readable through the
// edges read path; only the health/active view drops it.
func TestEdgesResponseKeepsExcludedPlanHistoryReadable(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"window_minutes":300,"source":"t"},` +
		`"anthropic-claude":{"plan":"anthropic-claude","timestamp":"` + fresh + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}` +
		`},"last_edge_times":{},"updated":"` + fresh + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	tel := `{"plan":"anthropic-claude","timestamp":"` + fresh + `","used_percent":11,"window_minutes":300,"source":"ai-usagebar","windows":[{"label":"Session","used_percent":11,"window_minutes":300}]}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(tel), 0o644); err != nil {
		t.Fatal(err)
	}

	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg.SetDurableDir(dir)
	tracker, err := quota.NewTracker(reg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	resp, err := buildEdgesResponse(tracker, "anthropic-claude", "", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}

	if len(resp.Windows) == 0 {
		t.Fatalf("excluded plan's history must remain readable through the edges read path: %+v", resp)
	}
	for _, h := range resp.PlanHealth {
		if h.Plan == "anthropic-claude" {
			t.Errorf("excluded plan must not appear in plan_health: %+v", h)
		}
	}
}

// filterTestRegistry returns a registry rooted in a temp durable dir, so the
// active-plan listings do not depend on the host's quota_config.json.
func filterTestRegistry(t *testing.T) *quota.Registry {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"durable_dir": "`+dir+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	reg.SetDurableDir(dir)
	return reg
}

// The Plan Registry line names the plans ai-usagebar excludes, so a shrunken
// vendor set is visible in doctor instead of silently collecting less.
func TestCheckPlanRegistryNamesExcludedPlans(t *testing.T) {
	t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
	cfgPath := setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	got := checkPlanRegistry(t.TempDir())

	if got.RawCode != StatusPass {
		t.Fatalf("status = %s (%s), want PASS", got.Status, got.Details)
	}
	for _, want := range []string{
		"1 active plans enabled: [openai-codex]",
		"; excluded by ai-usagebar config (" + cfgPath + "): [",
		"anthropic-claude",
	} {
		if !containsStr(got.Details, want) {
			t.Errorf("details %q must name %q", got.Details, want)
		}
	}
}

// Nothing excluded keeps the historic single-clause line: no empty exclusion
// clause is appended.
func TestCheckPlanRegistryOmitsExcludedClauseWhenNothingExcluded(t *testing.T) {
	t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
	setAIUsageBarConfig(t, "")

	got := checkPlanRegistry(t.TempDir())

	if containsStr(got.Details, "excluded by ai-usagebar config") {
		t.Errorf("details %q must not carry an exclusion clause when nothing is excluded", got.Details)
	}
}

// quota status names the excluded set on the active-plans view, so its output
// and doctor's agree about which plans are not being collected.
func TestRunQuotaStatusNamesExcludedPlans(t *testing.T) {
	reg := filterTestRegistry(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")
	now := time.Now().UTC()
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: now, UsedPercent: 7, Source: "fixture"},
	}}

	var out, diag strings.Builder
	code := runQuotaStatus(nil, &out, &diag, reg, prober)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if !containsStr(out.String(), "openai-codex") {
		t.Errorf("stdout %q must carry the collectable plan row", out.String())
	}
	for _, want := range []string{"excluded by ai-usagebar config", "anthropic-claude"} {
		if !containsStr(diag.String(), want) {
			t.Errorf("diagnostics %q must name %q", diag.String(), want)
		}
	}
}

// With every plan excluded, status must say WHY there is nothing active rather
// than only suggesting --enable.
func TestRunQuotaStatusAllExcludedNamesTheConfig(t *testing.T) {
	reg := filterTestRegistry(t)
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	var out, diag strings.Builder
	code := runQuotaStatus(nil, &out, &diag, reg, &fixedProber{})

	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, want := range []string{"no active plans enabled", "excluded by the ai-usagebar config", cfgPath} {
		if !containsStr(diag.String(), want) {
			t.Errorf("diagnostics %q must name %q", diag.String(), want)
		}
	}
}

// The web quota view fails shut exactly like the daemon, health, and status:
// an all-excluded config yields no targets instead of quietly serving the
// unfiltered list the daemon is not collecting.
func TestCurrentQuotaResponseFailsShutWhenAllPlansExcluded(t *testing.T) {
	reg, _ := livenessTestRegistry(t)
	setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	resp := buildCurrentQuotaResponseAt(context.Background(), reg, &fixedProber{}, nil, nil, livenessFixedNow)

	if len(resp.Plans) != 0 {
		t.Fatalf("plans = %+v, want none when every plan is excluded", resp.Plans)
	}
}

// Control: a config that enables one vendor serves exactly that plan, so the
// fail-shut change cannot widen into dropping collectable plans.
func TestCurrentQuotaResponseKeepsCollectableTargets(t *testing.T) {
	reg, _ := livenessTestRegistry(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	resp := buildCurrentQuotaResponseAt(context.Background(), reg, &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow, UsedPercent: 7, Source: "fixture"},
	}}, nil, nil, livenessFixedNow)

	if len(resp.Plans) != 1 || resp.Plans[0].ID != "openai-codex" {
		t.Fatalf("plans = %+v, want only openai-codex", resp.Plans)
	}
}

// Nothing excluded means no exclusion clause: the active-plans output keeps the
// plain table (and the plain stderr) it always had.
func TestRunQuotaStatusOmitsExcludedClauseWhenNothingExcluded(t *testing.T) {
	reg := filterTestRegistry(t)
	setAIUsageBarConfig(t, "")
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 7, Source: "fixture"},
	}}

	var out, diag strings.Builder
	if code := runQuotaStatus(nil, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if containsStr(diag.String(), "excluded by ai-usagebar config") {
		t.Errorf("diagnostics %q must not carry an exclusion clause when nothing is excluded", diag.String())
	}
}

// ITEM 38: the current-quota payload names the config-excluded plans. The web
// tier needs the excluded complement explicitly: its plans list is
// subscription-projected (a WS section snapshot may hold one plan), so absence
// cannot be told apart from a filtered response, and plan_health withholds
// excluded plans by design. Naming them lets the selector and legend mark a
// historical-only plan instead of presenting it as live.
func TestCurrentQuotaResponseNamesExcludedPlans(t *testing.T) {
	reg, _ := livenessTestRegistry(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	resp := buildCurrentQuotaResponseAt(context.Background(), reg, &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow, UsedPercent: 7, Source: "fixture"},
	}}, nil, nil, livenessFixedNow)

	if len(resp.Plans) != 1 || resp.Plans[0].ID != "openai-codex" {
		t.Fatalf("plans = %+v, want only openai-codex", resp.Plans)
	}
	want := []string{"anthropic-claude", "antigravity", "deepseek", "metamuse-coder", "openrouter"}
	if !reflect.DeepEqual(resp.ExcludedPlans, want) {
		t.Fatalf("excluded_plans = %v, want %v", resp.ExcludedPlans, want)
	}
}

// Control: an unconfigured (empty) config excludes nothing, so the additive
// field stays empty and a pre-change consumer sees no new marking.
func TestCurrentQuotaResponseExcludedPlansEmptyWhenNothingExcluded(t *testing.T) {
	reg, _ := livenessTestRegistry(t)
	setAIUsageBarConfig(t, "")

	resp := buildCurrentQuotaResponseAt(context.Background(), reg, &fixedProber{}, nil, nil, livenessFixedNow)

	if len(resp.ExcludedPlans) != 0 {
		t.Fatalf("excluded_plans = %v, want none for an unconfigured gate", resp.ExcludedPlans)
	}
	if resp.ExcludedPlans == nil {
		t.Fatalf("excluded_plans must marshal as [] (an empty set the client can rely on to clear stale marking), got nil")
	}
}
