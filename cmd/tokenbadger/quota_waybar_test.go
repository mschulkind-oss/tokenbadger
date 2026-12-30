package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestQuotaWaybarPlaceholdersAndRelativeReset(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude", "openrouter")

	now := time.Date(2026, 12, 7, 20, 30, 0, 0, time.UTC)
	freshAt := now.Add(-2 * time.Minute)
	sessReset := now.Add(90 * time.Minute)
	weekReset := now.Add(26*time.Hour + 15*time.Minute)

	writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
		Updated: freshAt,
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			"anthropic-claude": {
				Plan:      "anthropic-claude",
				Timestamp: freshAt,
				PlanType:  "max",
				Source:    "native:anthropic",
				Windows: []quota.QuotaWindow{
					{Label: "Session (5h)", UsedPercent: 12.5, WindowMinutes: 300, ResetsAt: &sessReset, ResetsIn: "STALE_TEXT_SHOULD_NOT_APPEAR"},
					{Label: "Weekly (7d)", UsedPercent: 82.5, WindowMinutes: 10080, ResetsAt: &weekReset, ResetsIn: "STALE_WEEKLY_TEXT"},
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
				Windows:    []quota.QuotaWindow{{Label: "Credits", UsedPercent: 15.0}},
			},
		},
	})

	var out, diag bytes.Buffer
	code := runQuotaWaybarWithNow(
		[]string{
			"--plan", "anthropic",
			"--format", "{plan}|{vendor}|{binding_label}|{binding_pct}|{binding_reset}",
			"--color-high", "#ffaa00",
			"--web-url", "http://127.0.0.1:8099/#quota",
		},
		&out,
		&diag,
		reg,
		func() time.Time { return now },
	)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (diag: %s)", code, diag.String())
	}

	var got waybarOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal waybar json: %v\n%s", err, out.String())
	}

	wantText := `<span color="#ffaa00">anthropic-claude|anthropic|Weekly (7d)|82.5%|1d 2h</span>`
	if got.Text != wantText {
		t.Errorf("text = %q, want %q", got.Text, wantText)
	}
	if strings.Contains(got.Text, "STALE_") || strings.Contains(got.Tooltip, "STALE_") {
		t.Errorf("stale ResetsIn text leaked into output: %+v", got)
	}
	if got.Class != "high" {
		t.Errorf("class = %q, want %q", got.Class, "high")
	}
	if !strings.Contains(got.Tooltip, "Weekly (7d) 82.5%") {
		t.Errorf("tooltip missing binding window: %q", got.Tooltip)
	}
	if !strings.Contains(got.Tooltip, "http://127.0.0.1:8099/#quota") {
		t.Errorf("tooltip missing web-url: %q", got.Tooltip)
	}

	// Verify {balance} and {used_usd} placeholders on openrouter.
	out.Reset()
	diag.Reset()
	code = runQuotaWaybarWithNow(
		[]string{
			"--plan", "openrouter",
			"--format", "{vendor} {balance} / {used_usd} ({binding_pct})",
		},
		&out,
		&diag,
		reg,
		func() time.Time { return now },
	)
	if code != 0 {
		t.Fatalf("openrouter exit = %d, want 0 (diag: %s)", code, diag.String())
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal openrouter waybar json: %v", err)
	}
	wantOR := `<span color="#a6e3a1">openrouter $42.50 / $7.50 (15%)</span>`
	if got.Text != wantOR {
		t.Errorf("openrouter text = %q, want %q", got.Text, wantOR)
	}
	if got.Class != "low" {
		t.Errorf("openrouter class = %q, want %q", got.Class, "low")
	}
}

func TestQuotaWaybarThresholdsAndStaleClass(t *testing.T) {
	cases := []struct {
		name      string
		pct       float64
		age       time.Duration
		maxAge    time.Duration
		wantClass string
		wantColor string
	}{
		{"low_fresh", 49.9, 1 * time.Minute, 10 * time.Minute, "low", "#111111"},
		{"mid_lower_bound", 50.0, 1 * time.Minute, 10 * time.Minute, "mid", "#222222"},
		{"mid_upper_bound", 74.9, 1 * time.Minute, 10 * time.Minute, "mid", "#222222"},
		{"high_lower_bound", 75.0, 1 * time.Minute, 10 * time.Minute, "high", "#333333"},
		{"high_upper_bound", 89.9, 1 * time.Minute, 10 * time.Minute, "high", "#333333"},
		{"critical_lower_bound", 90.0, 1 * time.Minute, 10 * time.Minute, "critical", "#444444"},
		{"critical_stale", 95.0, 15 * time.Minute, 10 * time.Minute, "critical stale", "#444444"},
	}

	now := time.Date(2026, 12, 7, 20, 30, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := planRegistryWithEnabled(t, "anthropic-claude")
			ts := now.Add(-tc.age)
			reset := now.Add(30 * time.Minute)
			writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
				Updated: ts,
				LastSnapshots: map[string]*quota.QuotaSnapshot{
					"anthropic-claude": {
						Plan:      "anthropic-claude",
						Timestamp: ts,
						Windows: []quota.QuotaWindow{
							{Label: "Session", UsedPercent: tc.pct, WindowMinutes: 300, ResetsAt: &reset},
						},
					},
				},
			})

			var out, diag bytes.Buffer
			code := runQuotaWaybarWithNow(
				[]string{
					"--plan", "anthropic-claude",
					"--format", "{binding_pct} {binding_reset}",
					"--color-low", "#111111",
					"--color-mid", "#222222",
					"--color-high", "#333333",
					"--color-critical", "#444444",
					"--max-age", tc.maxAge.String(),
				},
				&out,
				&diag,
				reg,
				func() time.Time { return now },
			)
			if code != 0 {
				t.Fatalf("exit = %d, want 0 (diag: %s)", code, diag.String())
			}

			var got waybarOutput
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got.Class != tc.wantClass {
				t.Errorf("class = %q, want %q", got.Class, tc.wantClass)
			}
			if !strings.Contains(got.Text, `color="`+tc.wantColor+`"`) {
				t.Errorf("text = %q, want color %q", got.Text, tc.wantColor)
			}
			if strings.Contains(got.Text, "-") {
				t.Errorf("negative reset countdown in %q", got.Text)
			}
		})
	}
}

func TestQuotaWaybarMissingAndUnusableStates(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 30, 0, 0, time.UTC)

	t.Run("missing_state_file", func(t *testing.T) {
		reg := planRegistryWithEnabled(t, "anthropic-claude")
		var out, diag bytes.Buffer
		if code := runQuotaWaybarWithNow(nil, &out, &diag, reg, func() time.Time { return now }); code != 0 {
			t.Fatalf("exit = %d, want 0", code)
		}
		if strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("stdout = %q, want {}", out.String())
		}

		out.Reset()
		if code := runQuotaWaybarWithNow([]string{"--exec-if"}, &out, &diag, reg, func() time.Time { return now }); code != 1 {
			t.Fatalf("--exec-if exit = %d, want 1", code)
		}
		if strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("--exec-if stdout = %q, want {}", out.String())
		}
	})

	t.Run("corrupt_state_file", func(t *testing.T) {
		reg := planRegistryWithEnabled(t, "anthropic-claude")
		if err := os.WriteFile(filepath.Join(reg.DurableDir(), "quota_state.json"), []byte("{not-json"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		if code := runQuotaWaybarWithNow([]string{"--exec-if"}, &out, &diag, reg, func() time.Time { return now }); code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("stdout = %q, want {}", out.String())
		}
	})

	t.Run("disabled_or_missing_plan", func(t *testing.T) {
		reg := planRegistryWithEnabled(t, "openrouter")
		writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
			Updated: now,
			LastSnapshots: map[string]*quota.QuotaSnapshot{
				"anthropic-claude": {
					Plan:      "anthropic-claude",
					Timestamp: now,
					Windows:   []quota.QuotaWindow{{Label: "Session", UsedPercent: 10}},
				},
			},
		})

		for _, target := range []string{"anthropic-claude", "nonexistent-plan"} {
			var out, diag bytes.Buffer
			if code := runQuotaWaybarWithNow([]string{"--plan", target}, &out, &diag, reg, func() time.Time { return now }); code != 0 {
				t.Fatalf("target=%q exit = %d, want 0", target, code)
			}
			if strings.TrimSpace(out.String()) != "{}" {
				t.Fatalf("target=%q stdout = %q, want {}", target, out.String())
			}

			out.Reset()
			if code := runQuotaWaybarWithNow([]string{"--plan", target, "--exec-if"}, &out, &diag, reg, func() time.Time { return now }); code != 1 {
				t.Fatalf("target=%q --exec-if exit = %d, want 1", target, code)
			}
		}
	})

	t.Run("probe_failure_snapshot_no_0pct_fabrication", func(t *testing.T) {
		reg := planRegistryWithEnabled(t, "anthropic-claude")
		writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
			Updated: now,
			LastSnapshots: map[string]*quota.QuotaSnapshot{
				"anthropic-claude": {
					Plan:      "anthropic-claude",
					Timestamp: now,
					RawText:   "⚠ auth error",
				},
			},
		})
		var out, diag bytes.Buffer
		if code := runQuotaWaybarWithNow([]string{"--plan", "anthropic-claude", "--exec-if"}, &out, &diag, reg, func() time.Time { return now }); code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("stdout = %q, want {}", out.String())
		}
	})
}

func TestQuotaWaybarRunQuotaFastPath(t *testing.T) {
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
				Windows:   []quota.QuotaWindow{{Label: "Session", UsedPercent: 33, WindowMinutes: 300, ResetsAt: &reset}},
			},
		},
	})

	var out, diag bytes.Buffer
	start := time.Now()
	code := runQuota([]string{"waybar", "--plan", "anthropic-claude"}, &out, &diag)
	elapsed := time.Since(start)
	if code != 0 {
		t.Fatalf("runQuota waybar exit = %d, want 0 (diag: %s)", code, diag.String())
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("runQuota waybar took %v, expected fast-path (< 500ms)", elapsed)
	}

	var got waybarOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out.String())
	}
	if got.Class != "low" || !strings.Contains(got.Text, "33%") {
		t.Errorf("unexpected waybar output: %+v", got)
	}

	// Verify fast-path did not acquire lock or create user config.
	if _, err := os.Stat(filepath.Join(durable, "quota_recorder.lock")); !os.IsNotExist(err) {
		t.Errorf("fast-path should not create quota_recorder.lock")
	}
}

func TestQuotaWaybarExpiredWindowPastResetsAt(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 6, 0, 0, time.UTC)
	fetchedAt := time.Date(2026, 12, 10, 19, 59, 45, 0, time.UTC) // 14s before reset, < 10m max-age
	expired5h := time.Date(2026, 12, 10, 19, 59, 59, 0, time.UTC)
	active7d := now.Add(72 * time.Hour)

	t.Run("single expired 100pct window resets to 0pct stale", func(t *testing.T) {
		reg := planRegistryWithEnabled(t, "anthropic-claude")
		writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
			Updated: fetchedAt,
			LastSnapshots: map[string]*quota.QuotaSnapshot{
				"anthropic-claude": {
					Plan:      "anthropic-claude",
					Timestamp: fetchedAt,
					Windows: []quota.QuotaWindow{
						{Label: "Session", UsedPercent: 100, WindowMinutes: 300, ResetsAt: &expired5h},
					},
				},
			},
		})
		var out, diag bytes.Buffer
		if code := runQuotaWaybarWithNow([]string{"--plan", "anthropic-claude"}, &out, &diag, reg, func() time.Time { return now }); code != 0 {
			t.Fatalf("exit = %d, want 0 (diag: %s)", code, diag.String())
		}
		var got waybarOutput
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Class != "low stale" {
			t.Errorf("class = %q, want %q", got.Class, "low stale")
		}
		if strings.Contains(got.Text, "100%") || !strings.Contains(got.Text, "0%") {
			t.Errorf("text = %q, want 0%% and not stale 100%%", got.Text)
		}
	})

	t.Run("expired 100pct 5h window yields to active 42pct 7d window with stale flag", func(t *testing.T) {
		reg := planRegistryWithEnabled(t, "anthropic-claude")
		writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{
			Updated: fetchedAt,
			LastSnapshots: map[string]*quota.QuotaSnapshot{
				"anthropic-claude": {
					Plan:      "anthropic-claude",
					Timestamp: fetchedAt,
					Windows: []quota.QuotaWindow{
						{Label: "Session", UsedPercent: 100, WindowMinutes: 300, ResetsAt: &expired5h},
						{Label: "Weekly", UsedPercent: 42, WindowMinutes: 10080, ResetsAt: &active7d},
					},
				},
			},
		})
		var out, diag bytes.Buffer
		if code := runQuotaWaybarWithNow([]string{"--plan", "anthropic-claude"}, &out, &diag, reg, func() time.Time { return now }); code != 0 {
			t.Fatalf("exit = %d, want 0", code)
		}
		var got waybarOutput
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Class != "low stale" {
			t.Errorf("class = %q, want %q", got.Class, "low stale")
		}
		if strings.Contains(got.Text, "100%") || !strings.Contains(got.Text, "42%") {
			t.Errorf("text = %q, want active 42%% and not expired 100%%", got.Text)
		}

		// Also verify quota export --json promotes the active 42% window and sets stale=true.
		var expOut, expDiag bytes.Buffer
		if code := runQuotaExportWithNow([]string{"--json"}, &expOut, &expDiag, reg, nil, func() time.Time { return now }); code != 0 {
			t.Fatalf("quota export exit = %d, want 0", code)
		}
		var env QuotaExportEnvelope
		if err := json.Unmarshal(expOut.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal export: %v", err)
		}
		if len(env.Plans) != 1 || !env.Plans[0].Stale || env.Plans[0].Binding == nil || env.Plans[0].Binding.Percent != 42 {
			t.Fatalf("unexpected export plan: %+v", env.Plans)
		}
	})
}

func TestSelectWaybarPlanSkipsExpiredWindow(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 30, 0, 0, time.UTC)
	fetchedAt := now.Add(-10 * time.Minute)
	expired := now.Add(-5 * time.Minute)
	active := now.Add(2 * time.Hour)

	reg := planRegistryWithEnabled(t, "anthropic-claude", "openai-codex")
	cachedSnaps := map[string]*quota.QuotaSnapshot{
		"anthropic-claude": {
			Plan:      "anthropic-claude",
			Timestamp: fetchedAt,
			Windows: []quota.QuotaWindow{
				{Label: "Session", UsedPercent: 100, WindowMinutes: 300, ResetsAt: &expired},
			},
		},
		"openai-codex": {
			Plan:      "openai-codex",
			Timestamp: fetchedAt,
			Windows: []quota.QuotaWindow{
				{Label: "Session", UsedPercent: 85, WindowMinutes: 300, ResetsAt: &active},
			},
		},
	}

	plan, _ := selectWaybarPlanAndSnapshot(reg, cachedSnaps, "", now)
	if plan == nil || canonicalExportPlanID(plan) != "openai-codex" {
		t.Fatalf("selected plan = %v, want openai-codex (85%% active over expired 100%%)", plan)
	}
}

func TestWaybarTooltipKeepsDifferentGroupSameLabel(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(24 * time.Hour)
	windows := []quota.QuotaWindow{
		{Group: "Claude", Label: "Weekly", UsedPercent: 80, WindowMinutes: 10080, ResetsAt: &reset},
		{Group: "Gemini", Label: "Weekly", UsedPercent: 40, WindowMinutes: 10080, ResetsAt: &reset},
	}
	snap := &quota.QuotaSnapshot{Plan: "antigravity", Timestamp: now, Windows: windows}
	bw := &windows[0]
	tip := buildWaybarTooltip(&quota.Plan{Vendor: "antigravity", Name: "Antigravity"}, "antigravity", snap, windows, bw, true, "USD", false, now, "")
	if !strings.Contains(tip, "40%") {
		t.Errorf("tooltip dropped same-label window from different group:\n%s", tip)
	}
}
