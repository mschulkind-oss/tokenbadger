package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// writeStatusState writes a quota_state.json whose only plan is a REAL reading
// at readAt, the shape a failed live probe falls back to.
func writeStatusState(t *testing.T, dir string, readAt time.Time) {
	t.Helper()
	st := quota.TrackerState{
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			"openai-codex": {Plan: "openai-codex", Timestamp: readAt, UsedPercent: 42, WindowMinutes: 10080, Source: "ai-usagebar"},
		},
		LastEdgeTimes: map[string]time.Time{},
		Updated:       readAt,
	}
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), data, 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

// Since a probe-failure sentinel never becomes a state snapshot, the cached
// fallback is the last REAL reading and can be arbitrarily old. The SOURCE
// column must say so, or a days-old reading passes as current.
func TestRunQuotaStatusLabelsCachedFallbackWithAge(t *testing.T) {
	reg := planRegistryWithEnabled(t, "openai-codex")
	setAIUsageBarConfig(t, "")
	writeStatusState(t, reg.DurableDir(), time.Now().UTC().Add(-12*time.Hour-time.Minute))
	prober := &fixedProber{errs: map[string]error{"openai-codex": errors.New("probe down")}}

	var out, diag strings.Builder
	if code := runQuotaStatus([]string{"--plan", "openai-codex"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if !strings.Contains(out.String(), "cached 12h") {
		t.Errorf("stdout = %q, want the cached fallback labeled \"cached 12h\"", out.String())
	}
}

// The control: a live probe row carries its own source and never claims to be
// cached.
func TestRunQuotaStatusLiveRowIsNotLabeledCached(t *testing.T) {
	reg := planRegistryWithEnabled(t, "openai-codex")
	setAIUsageBarConfig(t, "")
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 7, Source: "fixture"},
	}}

	var out, diag strings.Builder
	if code := runQuotaStatus([]string{"--plan", "openai-codex"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if !strings.Contains(out.String(), "fixture") {
		t.Errorf("stdout = %q, want the live source", out.String())
	}
	if strings.Contains(out.String(), "cached") {
		t.Errorf("stdout = %q, a live row must not claim to be cached", out.String())
	}
}

// A live probe can itself return the no-reading sentinel. Its used_percent is a
// zero value and the marker lives only in raw_text, which the table does not
// show, so the row rendered a measured 0.0%. It must read unknown instead.
func TestRunQuotaStatusRendersLiveSentinelAsUnknown(t *testing.T) {
	reg := planRegistryWithEnabled(t, "openai-codex")
	setAIUsageBarConfig(t, "")
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0"},
	}}

	var out, diag strings.Builder
	if code := runQuotaStatus([]string{"--plan", "openai-codex"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if strings.Contains(out.String(), "0.0%") {
		t.Errorf("stdout = %q, a sentinel must never render as a measured 0.0%%", out.String())
	}
	if !strings.Contains(out.String(), "unknown") {
		t.Errorf("stdout = %q, want the unknown marker", out.String())
	}
}

// The counter-case: antigravity genuinely sits at 0% for hours, so a live
// reading of 0 keeps its number.
func TestRunQuotaStatusRendersReportedZeroPercent(t *testing.T) {
	reg := planRegistryWithEnabled(t, "antigravity")
	setAIUsageBarConfig(t, "")
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"antigravity": {Plan: "antigravity", Timestamp: time.Now().UTC(), UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m", Source: "ai-usagebar"},
	}}

	var out, diag strings.Builder
	if code := runQuotaStatus([]string{"--plan", "antigravity"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if !strings.Contains(out.String(), "0.0%") {
		t.Errorf("stdout = %q, a reported 0%% must render as 0.0%%", out.String())
	}
	if strings.Contains(out.String(), "unknown") {
		t.Errorf("stdout = %q, a reported 0%% is a reading", out.String())
	}
}

// An identity-less row (a bare percent with no window identity) is not a
// reading, so the QUOTA/BAL column must say unknown rather than print its value
// as a measurement. Only the sentinel shape was pinned before.
func TestRunQuotaStatusRendersIdentitylessRowAsUnknown(t *testing.T) {
	reg := planRegistryWithEnabled(t, "deepseek")
	setAIUsageBarConfig(t, "")
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"deepseek": {Plan: "deepseek", Timestamp: time.Now().UTC(), UsedPercent: 40, Source: "ai-usagebar"},
	}}

	var out, diag strings.Builder
	if code := runQuotaStatus([]string{"--plan", "deepseek"}, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	if strings.Contains(out.String(), "40.0%") {
		t.Errorf("stdout = %q, a row with no window identity must never render its percent as measured", out.String())
	}
	if !strings.Contains(out.String(), "unknown") {
		t.Errorf("stdout = %q, want the unknown marker", out.String())
	}
}
