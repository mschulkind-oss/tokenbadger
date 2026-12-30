package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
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
	if !strings.Contains(out.String(), "usage") {
		t.Fatalf("quota help must document the usage subcommand: %s", out.String())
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
	if !strings.Contains(text, "used 100.0%") {
		t.Errorf("text output = %q, want \"used 100.0%%\" from Weekly binding window", text)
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
	binDir := t.TempDir()
	yoloPath := filepath.Join(binDir, "yolo")
	if err := os.WriteFile(yoloPath, []byte("#!/bin/sh\necho \"  --credentials-only  fast path\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", t.TempDir())

	if unit := quota.GenerateUnit("/usr/local/bin/tokenbadger", 30); !strings.Contains(unit, `yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all}"`) {
		t.Errorf("quota.GenerateUnit must default to yolo host wrapper, got:\n%s", unit)
	}

	var out, diag bytes.Buffer
	if code := runQuotaService([]string{"cat"}, &out, &diag); code != 0 {
		t.Fatalf("quota service cat failed: %d (%s)", code, diag.String())
	}
	if !strings.Contains(out.String(), `yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all}"`) {
		t.Errorf("quota service cat must default --yolo-host to true, got:\n%s", out.String())
	}
}

func TestQuotaCorrelate_PartitionsByResetsAtWindow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)

	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := quota.NewTracker(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}

	reset1 := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	reset2 := time.Date(2026, 12, 1, 22, 0, 0, 0, time.UTC)
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	edges := []*quota.EdgeRecord{
		{
			Plan:         "openai-codex",
			EdgeID:       "e1",
			StartTime:    t0,
			EndTime:      t0.Add(5 * time.Minute),
			DeltaPercent: 10.0,
			ResetsAt:     &reset1,
			Source:       "test",
			Tokens:       &quota.TokenBreakdown{Total: 1_000_000, UncachedInput: 800_000, Output: 200_000, ListCost: 2.00},
		},
		{
			Plan:         "openai-codex",
			EdgeID:       "e2",
			StartTime:    t0.Add(5*time.Hour + 5*time.Minute),
			EndTime:      t0.Add(5*time.Hour + 10*time.Minute),
			DeltaPercent: 40.0,
			ResetsAt:     &reset2,
			Source:       "test",
			Tokens:       &quota.TokenBreakdown{Total: 8_000_000, UncachedInput: 6_000_000, Output: 2_000_000, ListCost: 16.00},
		},
	}
	var lines strings.Builder
	for _, e := range edges {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(b)
		lines.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(lines.String()), 0644); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	code := runQuotaCorrelate([]string{"--plan", "openai-codex", "--all-eras"}, &out, &diag, tracker)
	if code != 0 {
		t.Fatalf("runQuotaCorrelate failed (%d): %s", code, diag.String())
	}
	text := out.String()
	if strings.Count(text, "=== EMPIRICAL QUOTA CALIBRATION REPORT ===") != 2 {
		t.Fatalf("expected 2 window blocks, got:\n%s", text)
	}
	if !strings.Contains(text, "Window Resets At:      2026-12-01T17:00:00Z") ||
		!strings.Contains(text, "Window Resets At:      2026-12-01T22:00:00Z") {
		t.Errorf("expected both ResetsAt headers, got:\n%s", text)
	}
	if !strings.Contains(text, "Total Quota Consumed:  10.0%") ||
		!strings.Contains(text, "Total Quota Consumed:  40.0%") {
		t.Errorf("expected unpooled per-window deltas, got:\n%s", text)
	}
}

func TestRunQuotaStatusLabelsConsumedPercent(t *testing.T) {
	reg := planRegistryWithEnabled(t, "anthropic-claude", "openai-codex", "deepseek")
	bal := 12.34
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"anthropic-claude": {Plan: "anthropic-claude", Timestamp: time.Now().UTC(), UsedPercent: 0, WindowMinutes: 300, Source: "fixture"},
		"openai-codex":     {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 42.5, WindowMinutes: 10080, Source: "fixture"},
		"deepseek":         {Plan: "deepseek", Timestamp: time.Now().UTC(), BalanceUSD: &bal, WindowMinutes: 300, Source: "fixture"},
	}}

	var out, diag strings.Builder
	if code := runQuotaStatus(nil, &out, &diag, reg, prober); code != 0 {
		t.Fatalf("exit = %d, want 0 (%s)", code, diag.String())
	}
	text := out.String()
	for _, want := range []string{"used 0.0%", "used 42.5%", "$12.34"} {
		if !strings.Contains(text, want) {
			t.Errorf("status output missing %q:\n%s", want, text)
		}
	}
}

func TestQuotaCorrelate_FailsLoudlyWhenWindowExceeds100Percent(t *testing.T) {
	oldScan := quotaScan
	quotaScan = func(local.Options) local.Result { return local.Result{} }
	t.Cleanup(func() { quotaScan = oldScan })

	reset1 := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		plan string
		e1   *quota.EdgeRecord
		e2   *quota.EdgeRecord
	}{
		{
			name: "generic calibration",
			plan: "openai-codex",
			e1: &quota.EdgeRecord{
				Plan: "openai-codex", EdgeID: "e1", StartTime: t0, EndTime: t0.Add(5 * time.Minute),
				DeltaPercent: 60.0, ResetsAt: &reset1, Source: "test",
			},
			e2: &quota.EdgeRecord{
				Plan: "openai-codex", EdgeID: "e2", StartTime: t0.Add(5 * time.Minute), EndTime: t0.Add(10 * time.Minute),
				DeltaPercent: 50.0, ResetsAt: &reset1, Source: "test",
			},
		},
		{
			name: "antigravity attribution",
			plan: "antigravity",
			e1: &quota.EdgeRecord{
				Plan: "antigravity", EdgeID: "a1", StartTime: t0, EndTime: t0.Add(5 * time.Minute),
				DeltaPercent: 75.0, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1, Source: "test",
			},
			e2: &quota.EdgeRecord{
				Plan: "antigravity", EdgeID: "a2", StartTime: t0.Add(5 * time.Minute), EndTime: t0.Add(10 * time.Minute),
				DeltaPercent: 35.0, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1, Source: "test",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)

			reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
			if err != nil {
				t.Fatal(err)
			}
			tracker, err := quota.NewTracker(reg, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := tracker.SetDurableDir(dir); err != nil {
				t.Fatal(err)
			}

			var lines strings.Builder
			for _, e := range []*quota.EdgeRecord{tc.e1, tc.e2} {
				b, err := json.Marshal(e)
				if err != nil {
					t.Fatal(err)
				}
				lines.Write(b)
				lines.WriteByte('\n')
			}
			if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(lines.String()), 0644); err != nil {
				t.Fatal(err)
			}

			var out, diag bytes.Buffer
			code := runQuotaCorrelate([]string{"--plan", tc.plan, "--all-eras"}, &out, &diag, tracker)
			if code == 0 {
				t.Fatalf("expected non-zero exit code when window exceeds 100%%, got 0; out:\n%s", out.String())
			}
			if out.Len() != 0 {
				t.Errorf("expected no report printed on failure, got:\n%s", out.String())
			}
			if !strings.Contains(diag.String(), "exceeding 100%") {
				t.Errorf("expected error naming >100%% violation on diag, got:\n%s", diag.String())
			}
		})
	}
}

func TestRunQuotaEdgesTokensColumn(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	setupTracker := func(t *testing.T, edges []*quota.EdgeRecord) (string, *quota.Tracker) {
		t.Helper()
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		t.Setenv("YOLO_DURABLE_DIR", dir)

		reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
		if err != nil {
			t.Fatal(err)
		}
		tracker, err := quota.NewTracker(reg, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := tracker.SetDurableDir(dir); err != nil {
			t.Fatal(err)
		}

		var lines strings.Builder
		for _, e := range edges {
			b, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			lines.Write(b)
			lines.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), []byte(lines.String()), 0644); err != nil {
			t.Fatal(err)
		}
		return dir, tracker
	}

	t.Run("omits empty TOKENS OBSERVED column and points to where tokens live", func(t *testing.T) {
		edge := &quota.EdgeRecord{
			Plan:         "antigravity",
			EdgeID:       "e-empty",
			FromPercent:  10.0,
			ToPercent:    20.0,
			DeltaPercent: 10.0,
			StartTime:    t0,
			EndTime:      t0.Add(5 * time.Minute),
			DurationSecs: 300,
			Source:       "test",
		}
		_, tracker := setupTracker(t, []*quota.EdgeRecord{edge})

		var out, diag bytes.Buffer
		if code := runQuotaEdges([]string{"--plan", "antigravity"}, &out, &diag, tracker); code != 0 {
			t.Fatalf("runQuotaEdges failed (%d): %s", code, diag.String())
		}
		got := out.String()
		if strings.Contains(got, "TOKENS OBSERVED") {
			t.Errorf("expected empty TOKENS OBSERVED column to be omitted, got:\n%s", got)
		}
		if !strings.Contains(got, "quota backfill") || !strings.Contains(got, "quota correlate") {
			t.Errorf("expected pointer to where tokens live, got:\n%s", got)
		}
		if strings.Contains(got, "quota usage") {
			t.Errorf("expected no reference to nonexistent 'quota usage' subcommand, got:\n%s", got)
		}
	})

	t.Run("populates TOKENS OBSERVED from edge_attribution join", func(t *testing.T) {
		edge := &quota.EdgeRecord{
			Plan:         "openai-codex",
			EdgeID:       "e-backfill",
			FromPercent:  0.0,
			ToPercent:    12.5,
			DeltaPercent: 12.5,
			StartTime:    t0,
			EndTime:      t0.Add(5 * time.Minute),
			DurationSecs: 300,
			Source:       "test",
		}
		dir, tracker := setupTracker(t, []*quota.EdgeRecord{edge})

		art := backfillArtifact{
			GeneratedAt: t0.Add(6 * time.Minute),
			Rule:        "edge-to-edge",
			Edges: map[string]backfillArtifactEntry{
				derive.EdgeBackfillKey(edge): {
					Plan:        edge.Plan,
					WindowStart: edge.StartTime,
					WindowEnd:   edge.EndTime,
					Tokens: &quota.TokenBreakdown{
						UncachedInput: 1000,
						CachedInput:   2000,
						Output:        500,
						Total:         3500,
						ListCost:      0.1234,
					},
				},
			},
		}
		b, err := json.Marshal(art)
		if err != nil {
			t.Fatal(err)
		}
		attrPath := filepath.Join(dir, "edge_attribution.json")
		if err := os.WriteFile(attrPath, b, 0644); err != nil {
			t.Fatal(err)
		}

		var out, diag bytes.Buffer
		if code := runQuotaEdges([]string{"--plan", "openai-codex", "--attribution-path", attrPath}, &out, &diag, tracker); code != 0 {
			t.Fatalf("runQuotaEdges failed (%d): %s", code, diag.String())
		}
		got := out.String()
		if !strings.Contains(got, "TOKENS OBSERVED") {
			t.Errorf("expected TOKENS OBSERVED header, got:\n%s", got)
		}
		if !strings.Contains(got, "in:1000 out:500 cache:2000 ($0.1234)") {
			t.Errorf("expected joined tokens in output, got:\n%s", got)
		}

		out.Reset()
		diag.Reset()
		if code := runQuotaEdges([]string{"--plan", "openai-codex", "--attribution-path", attrPath, "--json"}, &out, &diag, tracker); code != 0 {
			t.Fatalf("runQuotaEdges --json failed (%d): %s", code, diag.String())
		}
		var parsed []*quota.EdgeRecord
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatalf("unmarshal json output: %v\n%s", err, out.String())
		}
		if len(parsed) != 1 || parsed[0].Tokens == nil || parsed[0].Tokens.Total != 3500 {
			t.Fatalf("expected joined tokens in json output, got %+v", parsed)
		}
	})

	t.Run("renders TOKENS OBSERVED when edge has recorded tokens", func(t *testing.T) {
		edge := &quota.EdgeRecord{
			Plan:         "openai-codex",
			EdgeID:       "e-obs",
			FromPercent:  5.0,
			ToPercent:    10.0,
			DeltaPercent: 5.0,
			StartTime:    t0,
			EndTime:      t0.Add(5 * time.Minute),
			DurationSecs: 300,
			Source:       "test",
			Tokens: &quota.TokenBreakdown{
				UncachedInput: 400,
				CachedInput:   100,
				Output:        50,
				Total:         550,
				ListCost:      0.0150,
			},
		}
		_, tracker := setupTracker(t, []*quota.EdgeRecord{edge})

		var out, diag bytes.Buffer
		if code := runQuotaEdges([]string{"--plan", "openai-codex"}, &out, &diag, tracker); code != 0 {
			t.Fatalf("runQuotaEdges failed (%d): %s", code, diag.String())
		}
		got := out.String()
		if !strings.Contains(got, "TOKENS OBSERVED") {
			t.Errorf("expected TOKENS OBSERVED header, got:\n%s", got)
		}
		if !strings.Contains(got, "in:400 out:50 cache:100 ($0.0150)") {
			t.Errorf("expected observed tokens in output, got:\n%s", got)
		}
	})
}

func TestDefaultProviderSyncScanOptionsUsesCacheDir(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("TOKENBADGER_CACHE_DIR", "")
	opts := defaultProviderSyncScanOptions()
	if opts == nil || opts.CacheDir == "" {
		t.Fatalf("expected non-empty CacheDir, got %+v", opts)
	}
	if !strings.HasPrefix(opts.CacheDir, cacheRoot) {
		t.Fatalf("expected CacheDir under %q, got %q", cacheRoot, opts.CacheDir)
	}
}

func TestQuotaAutoSyncOptionsDisablesReconcile(t *testing.T) {
	opts := quotaAutoSyncOptions("/tmp/durable")
	if opts.DurableDir != "/tmp/durable" {
		t.Fatalf("DurableDir = %q, want /tmp/durable", opts.DurableDir)
	}
	if opts.Reconcile {
		t.Fatalf("expected Reconcile=false for quota watch background sync")
	}
	if opts.ScanOptions != nil {
		t.Fatalf("expected ScanOptions=nil when Reconcile is disabled, got %+v", opts.ScanOptions)
	}
}

func TestRunQuotaCorrelateAndAnalyzeRejectMalformedSince(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("YOLO_DURABLE_DIR", dir)

	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := quota.NewTracker(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	edge := &quota.EdgeRecord{
		Plan:         "openai-codex",
		EdgeID:       "e-bad-since",
		FromPercent:  10,
		ToPercent:    20,
		DeltaPercent: 10,
		StartTime:    t0,
		EndTime:      t0.Add(5 * time.Minute),
		DurationSecs: 300,
		Source:       "test",
	}
	b, _ := json.Marshal(edge)
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), append(b, '\n'), 0644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		fn   func([]string, *bytes.Buffer, *bytes.Buffer, *quota.Tracker) int
	}{
		{"correlate", func(a []string, o, d *bytes.Buffer, tr *quota.Tracker) int { return runQuotaCorrelate(a, o, d, tr) }},
		{"analyze", func(a []string, o, d *bytes.Buffer, tr *quota.Tracker) int { return runQuotaAnalyze(a, o, d, tr) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := tc.fn([]string{"--plan", "openai-codex", "--since", "not-a-timestamp"}, &out, &diag, tracker)
			if code != 1 {
				t.Fatalf("%s exit = %d, want 1", tc.name, code)
			}
			if !strings.Contains(diag.String(), "invalid --since") {
				t.Fatalf("%s diag = %q, want invalid --since", tc.name, diag.String())
			}
		})
	}
}
