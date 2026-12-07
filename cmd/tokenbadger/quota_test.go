package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestQuotaCLISubcommands(t *testing.T) {
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}

	// Test help
	code := runQuota([]string{"help"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota help, got %d", code)
	}
	if !strings.Contains(out.String(), "usage: tokenbadger quota") {
		t.Fatalf("unexpected help output: %s", out.String())
	}
	if !strings.Contains(out.String(), "backfill") {
		t.Fatalf("quota help must document the backfill subcommand: %s", out.String())
	}

	// Test metamuse help
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"help", "metamuse"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota help metamuse, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Meta Muse Coder / Mimo Quota Tracking Guide") ||
		!strings.Contains(out.String(), "auth.json") ||
		!strings.Contains(out.String(), "metamuse-quota-capture.ts") {
		t.Fatalf("unexpected metamuse help output: %s", out.String())
	}

	out.Reset()
	diag.Reset()
	code = runQuota([]string{"metamuse", "help"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota metamuse help, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Meta Muse Coder / Mimo Quota Tracking Guide") {
		t.Fatalf("unexpected metamuse help output: %s", out.String())
	}

	// Test plans list
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"plans"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota plans, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "openai-codex") || !strings.Contains(out.String(), "metamuse-coder") {
		t.Fatalf("expected plans in output: %s", out.String())
	}

	// Test service cat
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"service", "cat"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota service cat, got %d", code)
	}
	if !strings.Contains(out.String(), "tokenbadger") {
		t.Fatalf("expected service unit in output: %s", out.String())
	}

	// Test watch help flag parsing
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"watch", "-h"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for watch -h, got %d", code)
	}
}

func TestRunQuotaStatusBindingWindow(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude")

	sessReset := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	weekReset := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	snap := &quota.QuotaSnapshot{
		Plan:                "anthropic-claude",
		Timestamp:           time.Now().UTC(),
		UsedPercent:         0,
		WindowMinutes:       300,
		ResetsAt:            &sessReset,
		ResetsIn:            "4h 59m",
		HeadlineWindowRule:  "configured",
		HeadlineWindowLabel: "Session",
		Source:              "fixture",
		Windows: []quota.QuotaWindow{
			{
				Label:         "Session",
				UsedPercent:   0,
				WindowMinutes: 300,
				ResetsAt:      &sessReset,
				ResetsIn:      "4h 59m",
			},
			{
				Label:         "Weekly",
				UsedPercent:   100,
				WindowMinutes: 10080,
				ResetsAt:      &weekReset,
				ResetsIn:      "4d 9h",
			},
		},
	}
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"anthropic-claude": snap,
	}}

	// Text output should display the binding window (Weekly 100%, 10080m, 4d 9h).
	var out, diag strings.Builder
	if code := runQuotaStatus([]string{"--plan", "anthropic-claude"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("text exit = %d, want 0 (%s)", code, diag.String())
	}
	text := out.String()
	if !strings.Contains(text, "100.0%") {
		t.Errorf("text output = %q, want 100.0%% from Weekly binding window", text)
	}
	if !strings.Contains(text, "10080m (168h)") {
		t.Errorf("text output = %q, want 10080m (168h) from Weekly binding window", text)
	}
	if !strings.Contains(text, "4d 9h") {
		t.Errorf("text output = %q, want Weekly reset detail 4d 9h", text)
	}

	// JSON output should populate snapshot.binding_window (Weekly 100%) while
	// keeping snapshot.used_percent (0) and snapshot.headline_window_rule ("configured").
	out.Reset()
	diag.Reset()
	if code := runQuotaStatus([]string{"--plan", "anthropic-claude", "--json"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("json exit = %d, want 0 (%s)", code, diag.String())
	}
	var parsed []struct {
		Plan     string               `json:"plan"`
		Snapshot *quota.QuotaSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal([]byte(out.String()), &parsed); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out.String())
	}
	if len(parsed) != 1 || parsed[0].Snapshot == nil {
		t.Fatalf("unexpected json result: %+v", parsed)
	}
	gotSnap := parsed[0].Snapshot
	if gotSnap.UsedPercent != 0 || gotSnap.HeadlineWindowRule != "configured" {
		t.Errorf("headline fields altered: used_percent=%.1f rule=%q, want 0 / configured", gotSnap.UsedPercent, gotSnap.HeadlineWindowRule)
	}
	if gotSnap.BindingWindow == nil {
		t.Fatalf("snapshot.binding_window is nil in JSON output: %s", out.String())
	}
	if gotSnap.BindingWindow.Label != "Weekly" || gotSnap.BindingWindow.UsedPercent != 100 || gotSnap.BindingWindow.WindowMinutes != 10080 {
		t.Errorf("binding_window = %+v, want Weekly 100%% 10080m", gotSnap.BindingWindow)
	}
}

func TestQuotaServiceDefaultsYoloHostTrue(t *testing.T) {
	if unit := quota.GenerateUnit("/usr/local/bin/tokenbadger", 30); !strings.Contains(unit, "yolo host --credentials-only --with-credentials all") {
		t.Errorf("quota.GenerateUnit must default to yolo host wrapper, got:\n%s", unit)
	}

	var out, diag bytes.Buffer
	if code := runQuotaService([]string{"cat"}, &out, &diag); code != 0 {
		t.Fatalf("quota service cat failed: %d (%s)", code, diag.String())
	}
	if !strings.Contains(out.String(), "yolo host --credentials-only --with-credentials all") {
		t.Errorf("quota service cat must default --yolo-host to true, got:\n%s", out.String())
	}
}
