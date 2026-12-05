package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// enableFlagAdvice is the imperative sentence item 27's review flagged as
// misleading: for a plan the ai-usagebar config excludes, re-running it changes
// nothing, so the operator loops. It is correct only where the cause really is
// the local registry (a plan disabled in quota_config.json).
const enableFlagAdvice = "use 'tokenbadger quota plans --enable <id>'"

// configFixAdvice is the affirmative half every config-exclusion message must
// carry: the vendor has to be enabled in the resolved ai-usagebar config (which
// the message names) on the host, and a local registry toggle cannot override
// that gate.
const configFixAdvice = "cannot override the ai-usagebar gate"

// excludedClause is the shared lead-in both quota status exclusion messages
// use, so a test can prove the fix follows the clause it belongs to.
const excludedClause = "excluded by ai-usagebar config"

// planRegistryWithEnabled builds a temp registry whose quota_config.json
// enables exactly the named plans and disables every other built-in plan, so a
// test can hold the local-registry half of the two not-collected causes fixed.
func planRegistryWithEnabled(t *testing.T, enabled ...string) *quota.Registry {
	t.Helper()
	dir := t.TempDir()
	on := make(map[string]struct{}, len(enabled))
	for _, id := range enabled {
		on[id] = struct{}{}
	}
	cfg := quota.Config{Plans: map[string]*quota.Plan{}}
	for id := range quota.DefaultPlans() {
		_, active := on[id]
		cfg.Plans[id] = &quota.Plan{ID: id, Enabled: active}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal registry config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_config.json"), data, 0o644); err != nil {
		t.Fatalf("write registry config: %v", err)
	}
	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	reg.SetDurableDir(dir)
	return reg
}

// allBuiltinPlanIDs names every built-in plan, so a caller can enable the whole
// registry without naming each id.
func allBuiltinPlanIDs() []string {
	ids := make([]string, 0, len(quota.DefaultPlans()))
	for id := range quota.DefaultPlans() {
		ids = append(ids, id)
	}
	return ids
}

// A plan set the ai-usagebar config excludes must name the resolved config file
// AND the fix in that file. It must not suggest the local enable flag: the flag
// cannot make an excluded vendor collectable, and asserting its absence here
// fails any regression that reintroduces the wrong advice.
func TestRunQuotaStatusAllExcludedNamesTheConfigFixNotTheFlag(t *testing.T) {
	reg := planRegistryWithEnabled(t, allBuiltinPlanIDs()...)
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	var out, diag strings.Builder
	code := runQuotaStatus(nil, &out, &diag, reg, &fixedProber{})

	if code != 1 {
		t.Fatalf("exit = %d, want 1 (%s)", code, diag.String())
	}
	for _, want := range []string{"no active plans enabled", "excluded by the ai-usagebar config", cfgPath, configFixAdvice} {
		if !containsStr(diag.String(), want) {
			t.Errorf("diagnostics %q must name %q", diag.String(), want)
		}
	}
	// Every plan here is active in the registry, so the config is the only
	// cause: the local flag must not be offered at all.
	if containsStr(diag.String(), "--enable") {
		t.Errorf("diagnostics %q must not suggest the local enable flag for a config-excluded plan set", diag.String())
	}
}

// The live shape of the defect: some plans collectable, the rest excluded by
// the config. Status still prints its table, and the exclusion note must carry
// the fix for the excluded set instead of leaving the operator to guess (or to
// reach for the local flag).
func TestRunQuotaStatusPartialExclusionNamesTheConfigFixNotTheFlag(t *testing.T) {
	reg := planRegistryWithEnabled(t, allBuiltinPlanIDs()...)
	cfgPath := setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	var out, diag strings.Builder
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 7, Source: "fixture"},
	}}
	code := runQuotaStatus(nil, &out, &diag, reg, prober)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if !containsStr(out.String(), "openai-codex") {
		t.Errorf("stdout %q must carry the collectable plan row", out.String())
	}
	for _, want := range []string{excludedClause, cfgPath, "anthropic-claude", configFixAdvice} {
		if !containsStr(diag.String(), want) {
			t.Errorf("diagnostics %q must name %q", diag.String(), want)
		}
	}
	if containsStr(diag.String(), "--enable") {
		t.Errorf("diagnostics %q must not suggest the local enable flag for config-excluded plans", diag.String())
	}
}

// Control for the two causes: when the config excludes nothing and the local
// registry holds no active plan, the local flag IS the fix, so the message must
// still point at it.
func TestRunQuotaStatusRegistryDisabledSuggestsTheLocalFlag(t *testing.T) {
	reg := planRegistryWithEnabled(t)
	setAIUsageBarConfig(t, "")

	var out, diag strings.Builder
	code := runQuotaStatus(nil, &out, &diag, reg, &fixedProber{})

	if code != 1 {
		t.Fatalf("exit = %d, want 1 (%s)", code, diag.String())
	}
	if !containsStr(diag.String(), "no active plans enabled") || !containsStr(diag.String(), enableFlagAdvice) {
		t.Errorf("diagnostics %q must keep the local enable remedy when nothing is excluded by the config", diag.String())
	}
	if containsStr(diag.String(), excludedClause) {
		t.Errorf("diagnostics %q must not claim a config exclusion that did not happen", diag.String())
	}
}

// The two causes can co-occur: one plan is config-excluded while the rest are
// disabled in the local registry. Each set must be named with its own fix, so
// neither cause hides the other and the message stays accurate for both.
func TestRunQuotaStatusNamesBothCausesWhenTheyCoOccur(t *testing.T) {
	reg := planRegistryWithEnabled(t, "openai-codex")
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	var out, diag strings.Builder
	code := runQuotaStatus(nil, &out, &diag, reg, &fixedProber{})

	if code != 1 {
		t.Fatalf("exit = %d, want 1 (%s)", code, diag.String())
	}
	for _, want := range []string{cfgPath, configFixAdvice, "openai-codex", "disabled in the local registry", enableFlagAdvice, "anthropic-claude"} {
		if !containsStr(diag.String(), want) {
			t.Errorf("diagnostics %q must name %q for the cause it belongs to", diag.String(), want)
		}
	}
}

// The doctor's sibling remedy must name the resolved config file and that fix
// too. The all-excluded WARN is doctor's only remedy surface for this cause, and
// it must not send the operator to the local flag.
func TestCheckPlanHealthAllExcludedRemedyNamesTheConfigFixNotTheFlag(t *testing.T) {
	cfgPath := setAIUsageBarConfig(t, "[zai]\nenabled = true\n")

	got := checkPlanHealth(t.TempDir())

	if got.RawCode != StatusWarn {
		t.Fatalf("status = %s (%s), want WARN when every plan is excluded", got.Status, got.Details)
	}
	for _, want := range []string{cfgPath, configFixAdvice} {
		if !containsStr(got.Remedy, want) {
			t.Errorf("remedy %q must name %q", got.Remedy, want)
		}
	}
	if containsStr(got.Remedy, "--enable") {
		t.Errorf("remedy %q must not suggest the local enable flag for a config-excluded plan set", got.Remedy)
	}
}
