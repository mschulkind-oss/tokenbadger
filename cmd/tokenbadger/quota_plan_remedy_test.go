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

const enableFlagAdvice = "use 'tokenbadger quota plans --enable <id>'"

// planRegistryWithEnabled builds a temp registry whose quota_config.json
// enables exactly the named plans and disables every other built-in plan.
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

// When the local registry holds no active plan, the local flag is the fix.
func TestRunQuotaStatusRegistryDisabledSuggestsTheLocalFlag(t *testing.T) {
	reg := planRegistryWithEnabled(t)

	var out, diag strings.Builder
	code := runQuotaStatus(nil, &out, &diag, reg, &fixedProber{})

	if code != 1 {
		t.Fatalf("exit = %d, want 1 (%s)", code, diag.String())
	}
	if !containsStr(diag.String(), "no active plans enabled") || !containsStr(diag.String(), enableFlagAdvice) {
		t.Errorf("diagnostics %q must keep the local enable remedy", diag.String())
	}
}

func TestRunQuotaStatusEnabledPlanSucceeds(t *testing.T) {
	reg := planRegistryWithEnabled(t, "openai-codex")

	var out, diag strings.Builder
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 7, WindowMinutes: 300, Source: "native:openai"},
	}}
	code := runQuotaStatus(nil, &out, &diag, reg, prober)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if !containsStr(out.String(), "openai-codex") {
		t.Errorf("stdout %q must carry the enabled plan row", out.String())
	}
}
