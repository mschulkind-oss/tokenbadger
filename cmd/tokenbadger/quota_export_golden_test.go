package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestQuotaExportGoldenFixtures(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	freshAt := now.Add(-2 * time.Minute)
	staleAt := now.Add(-25 * time.Minute)
	reset5h := now.Add(3 * time.Hour)
	reset7d := now.Add(5 * 24 * time.Hour)
	reset24h := now.Add(14 * time.Hour)

	f64 := func(v float64) *float64 { return &v }
	fixturesDir := filepath.Join("..", "..", "docs", "reference", "quota-export-v1-fixtures")

	cases := []struct {
		name      string
		fixture   string
		args      []string
		setupReg  func(t *testing.T, reg *quota.Registry)
		snapshots map[string]*quota.QuotaSnapshot // nil = do not write quota_state.json
	}{
		{
			name:    "all six built-in vendors ok",
			fixture: "all-vendors-ok.json",
			args:    []string{"--json"},
			snapshots: map[string]*quota.QuotaSnapshot{
				"anthropic-claude": {
					Plan:      "anthropic-claude",
					Timestamp: freshAt,
					PlanType:  "max_5x",
					Windows: []quota.QuotaWindow{
						{Label: "Session", UsedPercent: 42.5, WindowMinutes: 300, ResetsAt: &reset5h},
						{Label: "Weekly", UsedPercent: 68, WindowMinutes: 10080, ResetsAt: &reset7d},
					},
				},
				"antigravity": {
					Plan:      "antigravity",
					Timestamp: freshAt,
					Windows: []quota.QuotaWindow{
						{Label: "Quota", UsedPercent: 15.0, WindowMinutes: 300},
					},
				},
				"deepseek": {
					Plan:       "deepseek",
					Timestamp:  freshAt,
					BalanceUSD: f64(18.42),
					Currency:   "USD",
				},
				"metamuse-coder": {
					Plan:      "metamuse-coder",
					Timestamp: freshAt,
					Windows: []quota.QuotaWindow{
						{Label: "Daily", UsedPercent: 25.5, WindowMinutes: 1440, ResetsAt: &reset24h},
					},
				},
				"openai-codex": {
					Plan:      "openai-codex",
					Timestamp: freshAt,
					Windows: []quota.QuotaWindow{
						{Label: "Session", UsedPercent: 12, WindowMinutes: 300, ResetsAt: &reset5h},
						{Label: "Weekly", UsedPercent: 54.2, WindowMinutes: 10080, ResetsAt: &reset7d},
					},
				},
				"openrouter": {
					Plan:       "openrouter",
					Timestamp:  freshAt,
					BalanceUSD: f64(34.50),
					UsedUSD:    f64(15.50),
					LimitUSD:   f64(50.00),
					Currency:   "USD",
				},
			},
		},
		{
			name:    "mixed ok, stale, error, unavailable, and disabled",
			fixture: "mixed-states.json",
			args:    []string{"--json", "--include-disabled", "--max-age", "10m"},
			setupReg: func(t *testing.T, reg *quota.Registry) {
				t.Helper()
				if p, ok := reg.Get("antigravity"); ok && p != nil {
					p.Enabled = false
				}
			},
			snapshots: map[string]*quota.QuotaSnapshot{
				"anthropic-claude": {
					Plan:      "anthropic-claude",
					Timestamp: freshAt,
					Windows: []quota.QuotaWindow{
						{Label: "Session", UsedPercent: 31.0, WindowMinutes: 300, ResetsAt: &reset5h},
					},
				},
				"openai-codex": {
					Plan:      "openai-codex",
					Timestamp: staleAt,
					Windows: []quota.QuotaWindow{
						{Label: "Session", UsedPercent: 80.0, WindowMinutes: 300, ResetsAt: &reset5h},
					},
				},
				"openrouter": {
					Plan:      "openrouter",
					Timestamp: freshAt,
					RawText:   "upstream HTTP 503",
				},
				// deepseek, metamuse-coder: missing cached reading -> unavailable
				// antigravity: disabled -> unavailable ("plan disabled")
			},
		},
		{
			name:      "missing quota_state.json",
			fixture:   "missing-state.json",
			args:      []string{"--json"},
			snapshots: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			durableDir := t.TempDir()
			reg, err := quota.NewRegistry(filepath.Join(durableDir, "quota_config.json"))
			if err != nil {
				t.Fatalf("NewRegistry: %v", err)
			}
			if tc.setupReg != nil {
				tc.setupReg(t, reg)
			}
			if tc.snapshots != nil {
				writeExportStateFile(t, reg.DurableDir(), quota.TrackerState{LastSnapshots: tc.snapshots})
			}

			var out, diag bytes.Buffer
			code := runQuotaExportWithNow(tc.args, &out, &diag, reg, nil, func() time.Time { return now })
			if code != 0 {
				t.Fatalf("runQuotaExportWithNow exit=%d diag=%s", code, diag.String())
			}

			goldenPath := filepath.Join(fixturesDir, tc.fixture)
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				if err := os.MkdirAll(fixturesDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(goldenPath, out.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}

			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatalf("read golden %s: %v (run with UPDATE_GOLDEN=1 to generate)", goldenPath, err)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatalf("golden mismatch for %s:\n--- got ---\n%s\n--- want ---\n%s", tc.fixture, out.String(), string(want))
			}
		})
	}
}
