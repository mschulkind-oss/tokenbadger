package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/collect"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestPricingDispatchAndHelp(t *testing.T) {
	var out, diag bytes.Buffer
	if code := run([]string{"pricing"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("pricing with no args = %d, want 1", code)
	}
	if !strings.Contains(diag.String(), "tokenbadger pricing index") {
		t.Fatalf("expected pricing usage on diag, got %q", diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "help"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing help = %d, want 0 (diag=%q)", code, diag.String())
	}
	if !strings.Contains(out.String(), "tokenbadger pricing index") {
		t.Fatalf("expected pricing usage on out, got %q", out.String())
	}

	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "bogus"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("pricing bogus = %d, want 1", code)
	}
	if !strings.Contains(diag.String(), "unknown pricing subcommand") {
		t.Fatalf("expected unknown subcommand error, got %q", diag.String())
	}
}

func TestPricingIndexFlagValidation(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown flag", args: []string{"pricing", "index", "--bogus"}},
		{name: "positional arg", args: []string{"pricing", "index", "extra"}, want: "unexpected positional arguments"},
		{name: "invalid as-of", args: []string{"pricing", "index", "--as-of", "not-a-date"}, want: "invalid --as-of"},
		{name: "invalid since", args: []string{"pricing", "index", "--since", "not-a-date"}, want: "invalid --since"},
		{name: "invalid until", args: []string{"pricing", "index", "--until", "not-a-date"}, want: "invalid --until"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			if code := run(tc.args, &out, &diag, provider.Reader{}); code != 1 {
				t.Fatalf("%v = %d, want 1 (out=%q diag=%q)", tc.args, code, out.String(), diag.String())
			}
			if tc.want != "" && !strings.Contains(diag.String(), tc.want) {
				t.Fatalf("diag = %q, want substring %q", diag.String(), tc.want)
			}
		})
	}
}

func TestPricingIndexTableOutput(t *testing.T) {
	shapePath := filepath.Join(t.TempDir(), "shape.json")
	if err := os.WriteFile(shapePath, []byte(`{"input":1000,"output":200,"cache_read":9000,"cache_write":500}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	code := run([]string{"pricing", "index", "--shape-file", shapePath, "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("pricing index table failed (%d): %s", code, diag.String())
	}
	got := out.String()
	for _, want := range []string{
		"Pricing Index (shape=shape_file, as_of=2026-11-18T00:00:00Z, anchor=unit-1x-5x-0.05x-1.25x@1.00)",
		"Workload Mix:",
		"SOURCE",
		"PPI",
		"EFF $/M",
		"LIST $/M",
		"bedrock",
		"copilot",
		"claude_subscription",
		"rate_card",
		"Claude Subscription List-Equivalent Quota:",
		"WK $/1%",
		"WK $/100%",
		"SUB FACTOR",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("table output missing %q:\n%s", want, got)
		}
	}
}

func TestPricingIndexJSONOutput(t *testing.T) {
	shapePath := filepath.Join(t.TempDir(), "shape.json")
	if err := os.WriteFile(shapePath, []byte(`{"input":1000,"output":200,"cache_read":9000,"cache_write":500}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	code := run([]string{"pricing", "index", "--shape-file", shapePath, "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("pricing index json failed (%d): %s", code, diag.String())
	}
	for _, wantKey := range []string{`"shape_source"`, `"ppi_shape"`, `"ppi_anchor"`, `"ppi_index"`} {
		if !strings.Contains(out.String(), wantKey) {
			t.Fatalf("json output missing key %s:\n%s", wantKey, out.String())
		}
	}
	var payload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out.String())
	}
	if payload.ShapeSource != "shape_file" {
		t.Fatalf("ShapeSource = %q, want shape_file", payload.ShapeSource)
	}
	if payload.Anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" || payload.Anchor.ReferenceIndex != 1.0 {
		t.Fatalf("unexpected anchor: %+v", payload.Anchor)
	}
	if len(payload.Comparisons) == 0 {
		t.Fatal("expected non-empty comparisons")
	}

	seen := map[pricing.SourceKind]bool{}
	for i, c := range payload.Comparisons {
		seen[c.Source] = true
		if i > 0 && payload.Comparisons[i-1].PPI > c.PPI {
			t.Fatalf("comparisons not sorted by PPI ascending at %d: %v > %v", i, payload.Comparisons[i-1].PPI, c.PPI)
		}
	}
	for _, src := range []pricing.SourceKind{
		pricing.SourceBedrock,
		pricing.SourceCopilot,
		pricing.SourceClaudeSubscription,
		pricing.SourceRateCard,
	} {
		if !seen[src] {
			t.Fatalf("missing source %q in comparisons", src)
		}
	}

	if len(payload.SubscriptionQuotas) < 4 {
		t.Fatalf("got %d subscription_quotas, want >= 4", len(payload.SubscriptionQuotas))
	}
	for _, sq := range payload.SubscriptionQuotas {
		if sq.SeatPriceUSDPerMonth <= 0 || sq.WeeklySeatUSD <= 0 {
			t.Fatalf("invalid seat pricing on %s: %+v", sq.Model, sq)
		}
		if sq.Weekly == nil || sq.Weekly.ListUSDPer1PctBar == nil || sq.Weekly.SubscriptionFactor == nil {
			t.Fatalf("missing weekly quota metrics on %s: %+v", sq.Model, sq)
		}
	}

	// Verify --anchor overrides the default unit anchor.
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", shapePath, "--anchor", "openai.gpt-6.1-sol", "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing index --anchor failed (%d): %s", code, diag.String())
	}
	var anchorPayload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &anchorPayload); err != nil {
		t.Fatalf("unmarshal anchor json: %v", err)
	}
	if anchorPayload.Anchor.ModelKey != "openai.gpt-6.1-sol" || anchorPayload.Anchor.ReferenceIndex != 2.0 {
		t.Fatalf("unexpected custom anchor: %+v", anchorPayload.Anchor)
	}
}

func TestPricingIndexProfileLedgerMix(t *testing.T) {
	home := t.TempDir()
	cfgHome := filepath.Join(home, "cfg")
	stateHome := filepath.Join(home, "state")
	ws := filepath.Join(home, "ws")
	for _, dir := range []string{cfgHome, stateHome, ws} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)

	claudeRoot := filepath.Join(ws, ".yolo", "home", "claude", "projects")
	ledgertest.WriteClaudeTree(t, claudeRoot, time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC))

	prof := config.Profile{
		Version:    1,
		Timezone:   "UTC",
		Workspaces: []string{ws},
	}
	if err := config.Save("work", prof); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	loaded, err := config.Load("work")
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}

	cat, err := price.Load(nil)
	if err != nil {
		t.Fatalf("price.Load: %v", err)
	}
	store, err := ledger.Open(context.Background(), loaded.StateDir, cat)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	c := collect.New(collect.Options{
		Store:      store,
		Roots:      func() []collect.Root { return collect.HistoryRoots([]string{ws}, nil) },
		Workspaces: func() []string { return []string{ws} },
		Pace:       false,
	})
	if _, err := c.Sync(context.Background()); err != nil {
		store.Close()
		t.Fatalf("collect.Sync: %v", err)
	}
	store.Close()

	var out, diag bytes.Buffer
	code := run([]string{"pricing", "index", "--profile", "work", "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("pricing index --profile work failed (%d): %s", code, diag.String())
	}
	var payload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal profile json: %v\n%s", err, out.String())
	}
	if payload.ShapeSource != "ledger" || payload.Filters == nil || payload.Filters.Profile != "work" {
		t.Fatalf("unexpected profile metadata: %q / %+v", payload.ShapeSource, payload.Filters)
	}
	if payload.Shape.TotalTokens() <= 0 {
		t.Fatalf("expected positive observed token mix, got %+v", payload.Shape)
	}
	if len(payload.Comparisons) == 0 {
		t.Fatal("expected comparisons for profile mix")
	}

	// Missing ledger for an existing profile with no synced state returns exit 1.
	if err := config.Save("empty", config.Profile{Version: 1, Timezone: "UTC"}); err != nil {
		t.Fatalf("save empty profile: %v", err)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--profile", "empty"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("expected missing ledger to return 1, got %d", code)
	}
}

func TestPricingWorkImportCLI(t *testing.T) {
	// Help mentions work-import
	var out, diag bytes.Buffer
	if code := run([]string{"pricing", "help"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing help = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "tokenbadger pricing work-import") {
		t.Fatalf("expected work-import in pricing help, got %q", out.String())
	}

	// Flag validation
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"pricing", "work-import"}, "--file is required"},
		{[]string{"pricing", "work-import", "--file", "a.json", "--format", "xml"}, "invalid --format"},
		{[]string{"pricing", "work-import", "extra"}, "unexpected positional arguments"},
	} {
		out.Reset()
		diag.Reset()
		if code := run(tc.args, &out, &diag, provider.Reader{}); code != 1 {
			t.Fatalf("%v = %d, want 1", tc.args, code)
		}
		if !strings.Contains(diag.String(), tc.want) {
			t.Fatalf("%v diag = %q, want %q", tc.args, diag.String(), tc.want)
		}
	}

	dir := t.TempDir()

	// Admin API JSON input -> --json output
	jsonPath := filepath.Join(dir, "anthropic.json")
	jsonBody := `{
		"provider": "anthropic",
		"data": [
			{
				"starting_at": "2026-11-18T00:00:00Z",
				"results": [
					{
						"workspace_id": "ws_eng",
						"model": "claude-sonnet-4-6",
						"amount": "12.50",
						"uncached_input_tokens": 50000,
						"output_tokens": 10000
					}
				]
			}
		]
	}`
	if err := os.WriteFile(jsonPath, []byte(jsonBody), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "work-import", "--file", jsonPath, "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("work-import json failed (%d): %s", code, diag.String())
	}
	var sum pricing.WorkSummary
	if err := json.Unmarshal(out.Bytes(), &sum); err != nil {
		t.Fatalf("unmarshal work-import json: %v\n%s", err, out.String())
	}
	if len(sum.Records) != 1 || sum.TotalActualUSD == nil || *sum.TotalActualUSD != 12.50 {
		t.Fatalf("unexpected work-import summary: %+v", sum)
	}
	if sum.Coverage.TokenCoverage.Covered != 1 || sum.Coverage.AttributionCoverage.Covered != 1 {
		t.Fatalf("unexpected two-dim coverage: %+v", sum.Coverage)
	}

	// CSV fallback with no_provider_api deduplication + table output
	csvPath := filepath.Join(dir, "kilo.csv")
	csvBody := strings.Join([]string{
		"provider,day,model,cost_actual_usd,total_tokens",
		"kilo,2026-11-18,deepseek-v4.1-flash,,25000",
		"kilo,2026-11-19,deepseek-v4.1-flash,2.10,",
	}, "\n")
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "work-import", "--file", csvPath}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("work-import csv table failed (%d): %s", code, diag.String())
	}
	tableOut := out.String()
	for _, want := range []string{
		"Work Metadata Import (records=2, total_actual_usd=$2.1000)",
		"Token Coverage: 1/2",
		"Attribution Coverage: 0/2",
		"[no_provider_api] kilo",
	} {
		if !strings.Contains(tableOut, want) {
			t.Fatalf("table output missing %q:\n%s", want, tableOut)
		}
	}

	// Rejects forbidden content fields
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte(`[{"provider":"openai","day":"2026-11-18","prompt":"leaked"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "work-import", "--file", badPath}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("expected forbidden content field to fail with 1, got %d", code)
	}
}

type fakeCLIExperimentEnv struct {
	fraction float64
}

func (f *fakeCLIExperimentEnv) ReadWindowState(_ context.Context, accountID string) (quota.WindowState, error) {
	return quota.WindowState{
		AccountID:  accountID,
		WindowID:   "cli-win-1",
		Fraction:   f.fraction,
		ObservedAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
	}, nil
}

func (f *fakeCLIExperimentEnv) RunProbe(_ context.Context, req quota.ProbeRequest) (quota.ProbeResponse, error) {
	resp := quota.ProbeResponse{
		InputTokens:    10,
		OutputTokens:   req.MaxOutputTokens,
		ModelRequested: req.Model,
		ModelServed:    req.Model,
		Endpoint:       req.Endpoint,
	}
	switch req.Arm {
	case quota.ArmWarmRead:
		if req.Warmup {
			resp.CacheWriteTokens = req.PromptTokens
		} else {
			resp.CacheReadTokens = req.PromptTokens
		}
	case quota.ArmColdWrite:
		resp.CacheWriteTokens = req.PromptTokens
	case quota.ArmOutputControl:
		resp.CacheReadTokens = req.PromptTokens
	}
	f.fraction += float64(resp.InputTokens)*1e-6 +
		float64(resp.OutputTokens)*5e-6 +
		float64(resp.CacheReadTokens)*1e-7 +
		float64(resp.CacheWriteTokens)*1.25e-6
	return resp, nil
}

func TestPricingExperimentValidationAndDryRun(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing account", args: []string{"pricing", "experiment", "--dry-run"}, want: "explicit target account is required"},
		{name: "max windows > 1", args: []string{"pricing", "experiment", "--account", "acct-1", "--max-windows", "2", "--dry-run"}, want: "hard ceiling"},
		{name: "positional arg", args: []string{"pricing", "experiment", "--account", "acct-1", "extra"}, want: "unexpected positional arguments"},
		{name: "invalid prompt sizes", args: []string{"pricing", "experiment", "--account", "acct-1", "--prompt-sizes", "abc"}, want: "invalid --prompt-sizes"},
		{name: "no live runner", args: []string{"pricing", "experiment", "--account", "acct-1"}, want: "requires a configured window-state reader"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			if code := run(tc.args, &out, &diag, provider.Reader{}); code != 1 {
				t.Fatalf("%v = %d, want 1 (out=%q diag=%q)", tc.args, code, out.String(), diag.String())
			}
			if !strings.Contains(diag.String(), tc.want) {
				t.Fatalf("diag = %q, want substring %q", diag.String(), tc.want)
			}
		})
	}

	var out, diag bytes.Buffer
	code := run([]string{"pricing", "experiment", "--account", "acct-1", "--dry-run", "--json"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("dry-run failed (%d): %s", code, diag.String())
	}
	var res quota.ExperimentResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal dry-run json: %v", err)
	}
	if res.Status != quota.ExperimentStatusDryRun || res.MaxRequests != 36 || res.MaxWindows != 1 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
}

func TestPricingExperimentCLIRequiresDryRun(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{"pricing", "--help"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("pricing --help exited %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "dry-run only") {
		t.Fatalf("pricing --help should mark experiment as dry-run only:\n%s", out.String())
	}

	out.Reset()
	diag.Reset()
	code = run([]string{"pricing", "experiment", "--account", "acct-1"}, &out, &diag, provider.Reader{})
	if code != 1 {
		t.Fatalf("pricing experiment without --dry-run exited %d, want 1", code)
	}
	if !strings.Contains(diag.String(), "live execution requires a configured window-state reader and probe runner") {
		t.Fatalf("unexpected diagnostic: %s", diag.String())
	}
}

func TestPricingExperimentOfflineExecution(t *testing.T) {
	env := &fakeCLIExperimentEnv{}
	var out, diag bytes.Buffer
	code := runPricingExperimentWithDeps(
		[]string{"--account", "acct-offline", "--model", "claude-sonnet-4-6", "--json"},
		&out, &diag, env, env,
	)
	if code != 0 {
		t.Fatalf("offline experiment failed (%d): %s", code, diag.String())
	}
	var res quota.ExperimentResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal result: %v\n%s", err, out.String())
	}
	if res.Status != quota.ExperimentStatusCompleted || res.Fit.State != "measured" || res.Fit.Branch != "branch_a" {
		t.Fatalf("unexpected experiment result: status=%s fit=%+v", res.Status, res.Fit)
	}

	// Table output check
	env2 := &fakeCLIExperimentEnv{}
	out.Reset()
	diag.Reset()
	code = runPricingExperimentWithDeps(
		[]string{"--account", "acct-offline"},
		&out, &diag, env2, env2,
	)
	if code != 0 {
		t.Fatalf("offline experiment table failed (%d): %s", code, diag.String())
	}
	for _, want := range []string{"Cache-Quota Experiment", "Fit State: measured (branch=branch_a)", "a[cache_read]"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("table output missing %q:\n%s", want, out.String())
		}
	}
}

func TestPricingExportJSON(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{"pricing", "export", "--json"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("pricing export --json failed (%d): %s", code, diag.String())
	}
	var payload pricingExportOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal export json: %v\n%s", err, out.String())
	}
	if payload.Currency != "USD" || payload.PerTokens != 1_000_000 {
		t.Fatalf("unexpected currency/per_tokens: %+v", payload)
	}
	if payload.Count == 0 || payload.Count != len(payload.Rates) {
		t.Fatalf("count=%d len(rates)=%d, want >0 and equal", payload.Count, len(payload.Rates))
	}
	sources := map[pricing.SourceKind]int{}
	for _, r := range payload.Rates {
		if r.ID == "" || r.Model == "" || r.Provider == "" {
			t.Fatalf("rate missing required identity fields: %+v", r)
		}
		sources[r.Source]++
	}
	for _, src := range []pricing.SourceKind{
		pricing.SourceBedrock,
		pricing.SourceCopilot,
		pricing.SourceClaudeSubscription,
		pricing.SourceRateCard,
	} {
		if sources[src] == 0 {
			t.Fatalf("expected at least one rate for source %q, got counts %+v", src, sources)
		}
	}
}

func TestPricingExportTableAndValidation(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{"pricing", "export"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("pricing export table failed (%d): %s", code, diag.String())
	}
	for _, want := range []string{"ID", "SOURCE", "PROVIDER", "MODEL", "INPUT", "OUTPUT", "bedrock"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("table output missing %q:\n%s", want, out.String())
		}
	}

	for _, args := range [][]string{
		{"pricing", "export", "extra"},
		{"pricing", "export", "--bogus"},
	} {
		out.Reset()
		diag.Reset()
		if code := run(args, &out, &diag, provider.Reader{}); code != 1 {
			t.Fatalf("%v = %d, want 1", args, code)
		}
	}
}

func TestPricingShapeAndIndexRoundTrip(t *testing.T) {
	home := t.TempDir()
	cfgHome := filepath.Join(home, "cfg")
	stateHome := filepath.Join(home, "state")
	ws := filepath.Join(home, "ws")
	for _, dir := range []string{cfgHome, stateHome, ws} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)

	claudeRoot := filepath.Join(ws, ".yolo", "home", "claude", "projects")
	ledgertest.WriteClaudeTree(t, claudeRoot, time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC))

	if err := config.Save("work", config.Profile{Version: 1, Timezone: "UTC", Workspaces: []string{ws}}); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	loaded, err := config.Load("work")
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatalf("price.Load: %v", err)
	}
	store, err := ledger.Open(context.Background(), loaded.StateDir, cat)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	c := collect.New(collect.Options{
		Store:      store,
		Roots:      func() []collect.Root { return collect.HistoryRoots([]string{ws}, nil) },
		Workspaces: func() []string { return []string{ws} },
		Pace:       false,
	})
	if _, err := c.Sync(context.Background()); err != nil {
		store.Close()
		t.Fatalf("collect.Sync: %v", err)
	}
	store.Close()

	// Export stratified shape via `pricing shape`.
	var out, diag bytes.Buffer
	if code := run([]string{"pricing", "shape", "--profile", "work", "--role", "main"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing shape failed (%d): %s", code, diag.String())
	}
	var exported pricing.WorkloadShape
	if err := json.Unmarshal(out.Bytes(), &exported); err != nil {
		t.Fatalf("unmarshal pricing shape: %v\n%s", err, out.String())
	}
	if exported.TotalTokens() <= 0 {
		t.Fatalf("expected positive exported shape, got %+v", exported)
	}

	// Feed exported shape into `pricing index --shape-file`.
	shapePath := filepath.Join(home, "main-shape.json")
	if err := os.WriteFile(shapePath, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", shapePath, "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing index --shape-file failed (%d): %s", code, diag.String())
	}
	var payload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal pricing index: %v\n%s", err, out.String())
	}
	if payload.ShapeSource != "shape_file" || payload.Shape != exported {
		t.Fatalf("round-trip shape mismatch: source=%q got=%+v want=%+v", payload.ShapeSource, payload.Shape, exported)
	}
	if payload.Anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" || len(payload.Comparisons) == 0 {
		t.Fatalf("unexpected anchor/comparisons: anchor=%+v len=%d", payload.Anchor, len(payload.Comparisons))
	}

	// Empty ledger slice exits 1 with settled diagnostic.
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--profile", "work", "--role", "nonexistent", "--json"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("empty ledger slice = %d, want 1 (diag=%q)", code, diag.String())
	}
	if !strings.Contains(diag.String(), "pricing index: no ledger facts match the requested slice") {
		t.Fatalf("expected empty-slice diagnostic, got %q", diag.String())
	}
}

func TestPricingIndexEmptyAndInvalidShapeFile(t *testing.T) {
	dir := t.TempDir()
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	zeroShape := filepath.Join(dir, "zero.json")
	if err := os.WriteFile(zeroShape, []byte(`{"input":0,"output":0,"cache_read":0,"cache_write":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{badJSON, zeroShape} {
		var out, diag bytes.Buffer
		if code := run([]string{"pricing", "index", "--shape-file", path}, &out, &diag, provider.Reader{}); code != 2 {
			t.Fatalf("--shape-file %s = %d, want 2 (diag=%q)", path, code, diag.String())
		}
	}

	// Mutually exclusive: --shape-file + --role
	validShape := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(validShape, []byte(`{"input":1000,"output":200,"cache_read":9000,"cache_write":500}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := run([]string{"pricing", "index", "--shape-file", validShape, "--role", "main"}, &out, &diag, provider.Reader{}); code != 2 {
		t.Fatalf("--shape-file + --role = %d, want 2 (diag=%q)", code, diag.String())
	}

	// Valid --shape-file with unit anchor succeeds
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", validShape, "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing index --shape-file failed (%d): %s", code, diag.String())
	}
	var payload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if payload.ShapeSource != "shape_file" || payload.Anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" {
		t.Fatalf("unexpected payload metadata: source=%q anchor=%+v", payload.ShapeSource, payload.Anchor)
	}

	// Unknown --anchor exits 1
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", validShape, "--anchor", "no-such-model"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("unknown --anchor = %d, want 1 (diag=%q)", code, diag.String())
	}
}
