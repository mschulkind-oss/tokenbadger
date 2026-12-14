package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

type panicProber struct {
	t *testing.T
}

func (p *panicProber) Probe(_ context.Context, plan *quota.Plan) (*quota.QuotaSnapshot, error) {
	p.t.Fatalf("unexpected live Probe(%q) call in state-backed export mode", plan.ID)
	return nil, nil
}

func writeExportStateFile(t *testing.T, dir string, st quota.TrackerState) {
	t.Helper()
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), data, 0o644); err != nil {
		t.Fatalf("write quota_state.json: %v", err)
	}
}

func floatPtr(v float64) *float64 { return &v }

func TestQuotaExportStateBackedContract(t *testing.T) {
	reg := planRegistryWithEnabled(t,
		"openrouter",
		"anthropic-claude",
		"deepseek",
		"openai-codex",
	)

	now := time.Date(2026, 12, 7, 20, 30, 0, 0, time.UTC)
	freshAt := now.Add(-2 * time.Minute)
	staleAt := now.Add(-20 * time.Minute)
	sessReset := now.Add(3 * time.Hour)
	weekReset := now.Add(96 * time.Hour)
	codexReset := now.Add(4 * time.Hour)

	writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
		Updated: freshAt,
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			"anthropic-claude": {
				Plan:      "anthropic-claude",
				Timestamp: freshAt,
				PlanType:  "max",
				Source:    "native:anthropic",
				Windows: []quota.QuotaWindow{
					{Label: "Session (5h)", UsedPercent: 12.5, WindowMinutes: 300, ResetsAt: &sessReset},
					{Label: "Weekly (7d)", UsedPercent: 100.0, WindowMinutes: 10080, ResetsAt: &weekReset},
				},
			},
			"openrouter": {
				Plan:       "openrouter",
				Timestamp:  freshAt,
				PlanType:   "credits",
				Source:     "native:openrouter",
				BalanceUSD: floatPtr(42.50),
				UsedUSD:    floatPtr(7.50),
				LimitUSD:   floatPtr(50.00),
				Currency:   "USD",
				RawText:    "prose $999.99 should never be scraped",
				Windows:    []quota.QuotaWindow{{Label: "Credits", UsedPercent: 15.0}},
			},
			"deepseek": {
				Plan:       "deepseek",
				Timestamp:  staleAt,
				PlanType:   "prepaid",
				Source:     "native:deepseek",
				BalanceUSD: floatPtr(18.75),
				Currency:   "USD",
				Windows:    []quota.QuotaWindow{{Label: "Balance", NoPercent: true}},
			},
			// Legacy single-window snapshot without Windows slice.
			"openai-codex": {
				Plan:                "openai-codex",
				Timestamp:           freshAt,
				UsedPercent:         35.0,
				WindowMinutes:       300,
				HeadlineWindowLabel: "Session",
				ResetsAt:            &codexReset,
				Source:              "native:openai",
			},
		},
		LastEdgeTimes: map[string]time.Time{},
	})

	var out, diag bytes.Buffer
	code := runQuotaExportWithNow(
		[]string{"--json"},
		&out,
		&diag,
		reg,
		&panicProber{t: t},
		func() time.Time { return now },
	)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (diag: %s)", code, diag.String())
	}

	var env QuotaExportEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v\n%s", err, out.String())
	}

	if env.SchemaVersion != 1 {
		t.Errorf("schema_version = %d, want 1", env.SchemaVersion)
	}
	if env.GeneratedAt != "2026-12-07T20:30:00Z" {
		t.Errorf("generated_at = %q, want 2026-12-07T20:30:00Z", env.GeneratedAt)
	}
	if env.WebURL != "http://127.0.0.1:8099/#quota" {
		t.Errorf("web_url = %q, want http://127.0.0.1:8099/#quota", env.WebURL)
	}

	wantOrder := []string{"anthropic-claude", "deepseek", "openai-codex", "openrouter"}
	if len(env.Plans) != len(wantOrder) {
		t.Fatalf("len(plans) = %d, want %d (%+v)", len(env.Plans), len(wantOrder), env.Plans)
	}
	for i, wantID := range wantOrder {
		if env.Plans[i].ID != wantID {
			t.Errorf("plans[%d].id = %q, want %q (sorted ascending)", i, env.Plans[i].ID, wantID)
		}
	}

	// Verify anthropic-claude: Weekly 100% beats Session 12.5% as binding window.
	claude := env.Plans[0]
	if claude.Vendor != "anthropic" || claude.Plan != "max" || !claude.Enabled || claude.Status != "ok" || claude.Stale {
		t.Errorf("claude metadata mismatch: %+v", claude)
	}
	if claude.FetchedAt != freshAt.Format(time.RFC3339) {
		t.Errorf("claude.fetched_at = %q, want %q", claude.FetchedAt, freshAt.Format(time.RFC3339))
	}
	if claude.Binding == nil {
		t.Fatalf("claude.binding = nil, want Weekly (7d)")
	}
	if claude.Binding.Label != "Weekly (7d)" || claude.Binding.Percent != 100.0 || claude.Binding.WindowSecs != 604800 || claude.Binding.ResetAt != weekReset.Format(time.RFC3339) {
		t.Errorf("claude.binding = %+v, want Weekly (7d) 100%% 604800s", claude.Binding)
	}
	if len(claude.Metrics) != 2 {
		t.Fatalf("len(claude.metrics) = %d, want 2", len(claude.Metrics))
	}
	if claude.Metrics[0].Label != "Session (5h)" || claude.Metrics[0].WindowSecs != 18000 || claude.Metrics[0].Value != "12.5%" {
		t.Errorf("claude.metrics[0] = %+v", claude.Metrics[0])
	}
	if len(claude.Balances) != 0 {
		t.Errorf("claude.balances = %+v, want empty", claude.Balances)
	}

	// Verify deepseek: stale (>10m), balance-only (no binding, empty metrics, structured balance).
	ds := env.Plans[1]
	if ds.Status != "ok" || !ds.Stale {
		t.Errorf("deepseek status=%q stale=%v, want ok/true", ds.Status, ds.Stale)
	}
	if ds.Binding != nil {
		t.Errorf("deepseek.binding = %+v, want nil for NoPercent balance plan", ds.Binding)
	}
	if len(ds.Metrics) != 0 {
		t.Errorf("deepseek.metrics = %+v, want empty for NoPercent balance plan", ds.Metrics)
	}
	if len(ds.Balances) != 1 || ds.Balances[0].Amount != 18.75 || ds.Balances[0].Currency != "USD" || ds.Balances[0].Formatted != "$18.75" {
		t.Errorf("deepseek.balances = %+v, want $18.75", ds.Balances)
	}

	// Verify openai-codex: legacy single-window snapshot gets qualifier label and binding.
	codex := env.Plans[2]
	if codex.Binding == nil || codex.Binding.Label != "Session (5h)" || codex.Binding.WindowSecs != 18000 {
		t.Errorf("codex.binding = %+v, want Session (5h) 18000s", codex.Binding)
	}
	if len(codex.Metrics) != 1 || codex.Metrics[0].Label != "Session (5h)" {
		t.Errorf("codex.metrics = %+v, want 1 Session (5h) metric", codex.Metrics)
	}

	// Verify openrouter: balances come from typed fields, never RawText prose.
	or := env.Plans[3]
	if len(or.Balances) != 3 || or.Balances[0].Formatted != "$42.50" || or.Balances[1].Formatted != "$7.50" || or.Balances[2].Formatted != "$50.00" {
		t.Errorf("openrouter.balances = %+v", or.Balances)
	}
}

func TestQuotaExportMissingStateDegenerate(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude", "openrouter")
	now := time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC)

	var out, diag bytes.Buffer
	code := runQuotaExportWithNow(
		[]string{"--web-url", "http://localhost:9999/#quota"},
		&out,
		&diag,
		reg,
		&panicProber{t: t},
		func() time.Time { return now },
	)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 when quota_state.json is missing (%s)", code, diag.String())
	}

	var env QuotaExportEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out.String())
	}
	if env.WebURL != "http://localhost:9999/#quota" {
		t.Errorf("web_url = %q, want custom --web-url", env.WebURL)
	}
	if len(env.Plans) != 2 {
		t.Fatalf("len(plans) = %d, want 2", len(env.Plans))
	}
	for _, pl := range env.Plans {
		if pl.Status != "unavailable" || !pl.Stale {
			t.Errorf("plan %s: status=%q stale=%v, want unavailable/true", pl.ID, pl.Status, pl.Stale)
		}
		if pl.Metrics == nil || len(pl.Metrics) != 0 {
			t.Errorf("plan %s: metrics = %#v, want non-nil empty slice", pl.ID, pl.Metrics)
		}
		if pl.Balances == nil || len(pl.Balances) != 0 {
			t.Errorf("plan %s: balances = %#v, want non-nil empty slice", pl.ID, pl.Balances)
		}
	}

	// Ensure raw JSON has [] (not null) for metrics and balances.
	raw := out.String()
	if strings.Contains(raw, `"metrics": null`) || strings.Contains(raw, `"balances": null`) {
		t.Errorf("expected [] instead of null for metrics/balances:\n%s", raw)
	}
}

func TestQuotaExportIncludeDisabledAndMaxAge(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude")
	now := time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC)
	readAt := now.Add(-4 * time.Minute)

	writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
		Updated: readAt,
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			"anthropic-claude": {
				Plan:      "anthropic-claude",
				Timestamp: readAt,
				Source:    "native:anthropic",
				Windows:   []quota.QuotaWindow{{Label: "Session (5h)", UsedPercent: 0, WindowMinutes: 300}},
			},
		},
	})

	// With --max-age 3m, a 4m-old reading is stale; --include-disabled brings in all 6 plans.
	var out, diag bytes.Buffer
	code := runQuotaExportWithNow(
		[]string{"--max-age", "3m", "--include-disabled"},
		&out,
		&diag,
		reg,
		&panicProber{t: t},
		func() time.Time { return now },
	)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}

	var env QuotaExportEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Plans) != 6 {
		t.Fatalf("len(plans) = %d, want 6 with --include-disabled", len(env.Plans))
	}

	// Genuine 0% reading is preserved as 0, not omitted or treated as unavailable.
	claude := env.Plans[0]
	if claude.ID != "anthropic-claude" || !claude.Enabled || claude.Status != "ok" || !claude.Stale {
		t.Fatalf("claude = %+v, want enabled/ok/stale", claude)
	}
	if claude.Binding == nil || claude.Binding.Percent != 0 {
		t.Errorf("claude.binding = %+v, want genuine 0%% binding", claude.Binding)
	}

	disabledFound := 0
	for _, pl := range env.Plans[1:] {
		if !pl.Enabled && pl.Status == "unavailable" && pl.Stale {
			disabledFound++
		}
	}
	if disabledFound != 5 {
		t.Errorf("disabled unavailable plans = %d, want 5", disabledFound)
	}
}

func TestQuotaExportLiveMode(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude", "deepseek", "openai-codex")
	now := time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC)

	prober := &fixedProber{
		snaps: map[string]*quota.QuotaSnapshot{
			"anthropic-claude": {
				Plan:      "anthropic-claude",
				Timestamp: now,
				Source:    "native:anthropic",
				Windows:   []quota.QuotaWindow{{Label: "Session (5h)", UsedPercent: 25, WindowMinutes: 300}},
			},
		},
		errs: map[string]error{
			"deepseek":     &quota.UnavailableError{PlanID: "deepseek", Vendor: "deepseek", Reason: "missing DEEPSEEK_API_KEY"},
			"openai-codex": errors.New("http 503"),
		},
	}

	var out, diag bytes.Buffer
	code := runQuotaExportWithNow(
		[]string{"--live"},
		&out,
		&diag,
		reg,
		prober,
		func() time.Time { return now },
	)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}

	var env QuotaExportEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Plans) != 3 {
		t.Fatalf("len(plans) = %d, want 3", len(env.Plans))
	}

	if env.Plans[0].ID != "anthropic-claude" || env.Plans[0].Status != "ok" || env.Plans[0].Stale {
		t.Errorf("claude = %+v, want ok/not-stale", env.Plans[0])
	}
	if env.Plans[1].ID != "deepseek" || env.Plans[1].Status != "unavailable" || !env.Plans[1].Stale {
		t.Errorf("deepseek = %+v, want unavailable/stale", env.Plans[1])
	}
	if env.Plans[2].ID != "openai-codex" || env.Plans[2].Status != "error" || !env.Plans[2].Stale {
		t.Errorf("openai-codex = %+v, want error/stale", env.Plans[2])
	}
}

func TestQuotaExportCorruptStateFailsVisibly(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude")
	if err := os.WriteFile(filepath.Join(reg.DurableDir(), "quota_state.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}

	var out, diag bytes.Buffer
	code := runQuotaExportWithNow(nil, &out, &diag, reg, &panicProber{t: t}, time.Now)
	if code == 0 {
		t.Fatalf("expected non-zero exit for corrupt quota_state.json")
	}
	if !strings.Contains(diag.String(), "quota_state.json") {
		t.Errorf("diag = %q, want error naming quota_state.json", diag.String())
	}
}

func TestQuotaExportCLIDispatch(t *testing.T) {
	var out, diag bytes.Buffer
	code := runQuota([]string{"help"}, &out, &diag)
	if code != 0 {
		t.Fatalf("quota help exit = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "export") {
		t.Errorf("quota help should document export subcommand:\n%s", out.String())
	}

	out.Reset()
	diag.Reset()
	code = runQuota([]string{"export", "--help"}, &out, &diag)
	if code != 0 {
		t.Fatalf("quota export --help exit = %d, want 0 (%s)", code, diag.String())
	}
}

func TestQuotaExportRunQuotaFastPath(t *testing.T) {
	tmp := t.TempDir()
	durable := filepath.Join(tmp, "durable")
	if err := os.MkdirAll(durable, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("TOKENBADGER_DB_DIR", durable)

	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(2 * time.Hour)
	writeExportStateFile(t, durable, quota.TrackerState{
		Updated: now,
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			"anthropic-claude": {
				Plan:      "anthropic-claude",
				Timestamp: now,
				Source:    "native:anthropic",
				Windows:   []quota.QuotaWindow{{Label: "Session (5h)", UsedPercent: 42, WindowMinutes: 300, ResetsAt: &reset}},
			},
		},
	})

	var out, diag bytes.Buffer
	start := time.Now()
	code := runQuota([]string{"export", "--json"}, &out, &diag)
	elapsed := time.Since(start)
	if code != 0 {
		t.Fatalf("runQuota export exit = %d, want 0 (diag: %s)", code, diag.String())
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("runQuota export took %v, expected fast-path (< 500ms)", elapsed)
	}

	var env QuotaExportEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out.String())
	}
	if env.SchemaVersion != 1 || len(env.Plans) == 0 {
		t.Fatalf("unexpected export envelope: %+v", env)
	}

	// Verify fast-path did not acquire lock.
	if _, err := os.Stat(filepath.Join(durable, "quota_recorder.lock")); !os.IsNotExist(err) {
		t.Errorf("fast-path should not create quota_recorder.lock")
	}
}

type staticQuotaProber struct {
	snaps map[string]*quota.QuotaSnapshot
}

func (s *staticQuotaProber) Probe(_ context.Context, plan *quota.Plan) (*quota.QuotaSnapshot, error) {
	if snap, ok := s.snaps[plan.ID]; ok {
		return snap, nil
	}
	return nil, errors.New("not configured")
}

func TestQuotaExportPropagatesGroupForAntigravity(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	freshAt := now.Add(-1 * time.Minute)
	reset5h := now.Add(3 * time.Hour)
	resetWeekly := now.Add(5 * 24 * time.Hour)

	antigravitySnap := &quota.QuotaSnapshot{
		Plan:      "antigravity",
		Timestamp: freshAt,
		PlanType:  "Google AI Ultra",
		Source:    "native:antigravity",
		Windows: []quota.QuotaWindow{
			{Group: "Gemini Models", Label: "5-Hour", UsedPercent: 10.0, WindowMinutes: 300, ResetsAt: &reset5h},
			{Group: "Gemini Models", Label: "Weekly", UsedPercent: 42.0, WindowMinutes: 10080, ResetsAt: &resetWeekly},
			{Group: "Claude & GPT Models", Label: "5-Hour", UsedPercent: 0.0, WindowMinutes: 300, ResetsAt: &reset5h},
			{Group: "Claude & GPT Models", Label: "Weekly", UsedPercent: 15.0, WindowMinutes: 10080, ResetsAt: &resetWeekly},
		},
	}

	assertAntigravityPlan := func(t *testing.T, pl QuotaExportPlan) {
		t.Helper()
		if pl.Status != "ok" {
			t.Fatalf("status = %q, want ok (err=%q)", pl.Status, pl.Error)
		}
		if pl.Binding == nil || pl.Binding.Group != "Gemini Models" || pl.Binding.Label != "Weekly (7d)" {
			t.Fatalf("binding = %+v, want Group=Gemini Models Label=Weekly (7d)", pl.Binding)
		}
		if len(pl.Metrics) != 4 {
			t.Fatalf("len(metrics) = %d, want 4: %+v", len(pl.Metrics), pl.Metrics)
		}
		want := []struct {
			group string
			label string
			secs  int
		}{
			{"Gemini Models", "5-Hour (5h)", 18000},
			{"Gemini Models", "Weekly (7d)", 604800},
			{"Claude & GPT Models", "5-Hour (5h)", 18000},
			{"Claude & GPT Models", "Weekly (7d)", 604800},
		}
		for i, m := range pl.Metrics {
			if m.Group != want[i].group || m.Label != want[i].label || m.WindowSecs != want[i].secs {
				t.Errorf("metric[%d] = {Group:%q Label:%q WindowSecs:%d}, want %+v", i, m.Group, m.Label, m.WindowSecs, want[i])
			}
		}
	}

	// 1. State-backed export (buildExportPlanFromState)
	regState := planRegistryWithEnabled(t, "antigravity")
	writeExportStateFile(t, regState.DurableDir(), quota.TrackerState{
		Updated:       freshAt,
		LastSnapshots: map[string]*quota.QuotaSnapshot{"antigravity": antigravitySnap},
	})
	var outState, diagState bytes.Buffer
	if code := runQuotaExportWithNow([]string{"--json"}, &outState, &diagState, regState, &panicProber{t: t}, func() time.Time { return now }); code != 0 {
		t.Fatalf("state export exit = %d, want 0: %s", code, diagState.String())
	}
	var envState QuotaExportEnvelope
	if err := json.Unmarshal(outState.Bytes(), &envState); err != nil {
		t.Fatalf("unmarshal state export: %v", err)
	}
	if len(envState.Plans) != 1 {
		t.Fatalf("len(plans) = %d, want 1", len(envState.Plans))
	}
	assertAntigravityPlan(t, envState.Plans[0])

	// 2. Live export (probePlansForExport)
	regLive := planRegistryWithEnabled(t, "antigravity")
	var outLive, diagLive bytes.Buffer
	prober := &staticQuotaProber{snaps: map[string]*quota.QuotaSnapshot{"antigravity": antigravitySnap}}
	if code := runQuotaExportWithNow([]string{"--json", "--live"}, &outLive, &diagLive, regLive, prober, func() time.Time { return now }); code != 0 {
		t.Fatalf("live export exit = %d, want 0: %s", code, diagLive.String())
	}
	var envLive QuotaExportEnvelope
	if err := json.Unmarshal(outLive.Bytes(), &envLive); err != nil {
		t.Fatalf("unmarshal live export: %v", err)
	}
	if len(envLive.Plans) != 1 {
		t.Fatalf("len(plans) = %d, want 1", len(envLive.Plans))
	}
	assertAntigravityPlan(t, envLive.Plans[0])
}

// A limit that does not currently apply (a 5-hour limit while the weekly is
// exhausted) stays in the export as a "disabled" metric with no percent, so
// the number of bars never shifts with the cycle.
func TestQuotaExportKeepsDisabledWindowAsMetric(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	resetWeekly := now.Add(36 * time.Hour)
	p := &quota.Plan{Vendor: "antigravity", Name: "Antigravity", Enabled: true}
	snap := &quota.QuotaSnapshot{
		Plan:      "antigravity",
		Timestamp: now,
		Windows: []quota.QuotaWindow{
			{Group: "Gemini Models", Label: "5-Hour", WindowMinutes: 300, NoPercent: true, Disabled: true},
			{Group: "Gemini Models", Label: "Weekly", UsedPercent: 100, WindowMinutes: 10080, ResetsAt: &resetWeekly},
		},
	}
	pl := buildOKExportPlan(p, "antigravity", snap, false, now)
	if len(pl.Metrics) != 2 {
		t.Fatalf("metrics = %+v, want 2 (disabled 5h kept)", pl.Metrics)
	}
	m := pl.Metrics[0]
	if m.State != "disabled" || m.Percent != nil || m.Value != "disabled" || m.WindowSecs != 18000 {
		t.Errorf("disabled metric = %+v, want state=disabled, no percent, value=disabled, 18000s", m)
	}
	if w := pl.Metrics[1]; w.State != "" || w.Percent == nil || *w.Percent != 100 {
		t.Errorf("weekly metric = %+v, want a normal 100%% reading", w)
	}
}

func TestWaybarTooltipShowsDisabledWindow(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	resetWeekly := now.Add(36 * time.Hour)
	windows := []quota.QuotaWindow{
		{Group: "Gemini Models", Label: "5-Hour", WindowMinutes: 300, NoPercent: true, Disabled: true},
		{Group: "Gemini Models", Label: "Weekly", UsedPercent: 100, WindowMinutes: 10080, ResetsAt: &resetWeekly},
	}
	snap := &quota.QuotaSnapshot{Plan: "antigravity", Timestamp: now, Windows: windows}
	tip := buildWaybarTooltip(&quota.Plan{Vendor: "antigravity", Name: "Antigravity"}, "antigravity", snap, windows, nil, false, "USD", false, now, "")
	if !strings.Contains(tip, "5-Hour (5h): disabled") {
		t.Errorf("tooltip lacks the disabled 5h line:\n%s", tip)
	}
}
