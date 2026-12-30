package activitycli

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

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

func seedReconcileFacts(t *testing.T, stateDir string, entries []struct {
	session, respID, provider, model string
	at                               time.Time
	inTok, outTok                    int64
	bedrock                          bool
}) {
	t.Helper()
	ctx := context.Background()
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ledger.Open(ctx, stateDir, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for i, e := range entries {
		c, committed, err := s.PutCursor(ctx, ledger.Cursor{
			Dev: 1, Ino: uint64(i + 1), Path: "/src/" + e.session + ".jsonl", Root: "/src",
			Workspace: "/ws", Harness: event.Pi, Kind: ledger.Transcript,
			State: ledger.Behind, Session: e.session,
		})
		if err != nil || !committed {
			t.Fatalf("PutCursor: %v %v", committed, err)
		}
		c.Consumed = 1
		c.Size = 1
		c.State = ledger.Current
		inT, outT, zero := e.inTok, e.outTok, int64(0)
		if _, err := s.Apply(ctx, ledger.Batch{
			Cursor: c,
			Lines: []event.Line{{
				Responses: []event.Response{{
					Run:           event.RunKey{Harness: event.Pi, Session: e.session},
					ID:            e.respID,
					At:            e.at,
					HasTime:       true,
					Model:         e.model,
					Bedrock:       e.bedrock,
					OtherProvider: e.provider,
					Terminal:      true,
					Tokens: price.Tokens{
						Input:             &inT,
						Output:            &outT,
						CacheRead:         &zero,
						CacheWrite5m:      &zero,
						CacheWrite1h:      &zero,
						CacheWriteUnsplit: &zero,
					},
				}},
			}},
		}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
	}
}

func TestLedgerReconcileAllOutcomesAndPersistence(t *testing.T) {
	p, profilePath := setupProfileWithState(t)
	d1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		// bedrock / claude-sonnet-4-5-20250929: 1000+1000 = 2000 tokens (price_mismatch)
		{"s1", "r1", "", "claude-sonnet-4-5-20250929", d1, 1000, 1000, true},
		// bedrock / gpt-4o-mini: 500+500 = 1000 tokens (missing_events vs billed 5000)
		{"s2", "r2", "", "gpt-4o-mini", d1, 500, 500, true},
		// bedrock / gpt-4o: 2000+2000 = 4000 tokens (double_count vs billed 1000)
		{"s3", "r3", "", "gpt-4o", d1, 2000, 2000, true},
		// bedrock / claude-haiku-4-5-20251001: 2000 on d1, 0 on d2 (bucket_misalignment vs 1000 on d1, 1000 on d2)
		{"s4", "r4", "", "claude-haiku-4-5-20251001", d1, 1000, 1000, true},
		// kilo / deepseek-chat: API-less provider -> no_provider_api
		{"s5", "r5", "kilo", "deepseek-chat", d1, 500, 500, false},
	})

	// Read back observed shadow costs so we can trigger price_mismatch and bucket_misalignment cleanly
	cat, _ := price.Load(nil)
	ro, err := ledger.OpenReadOnly(context.Background(), p.StateDir, cat)
	if err != nil {
		t.Fatal(err)
	}
	obsBuckets, err := ro.ObservedBuckets(context.Background())
	ro.Close()
	if err != nil {
		t.Fatal(err)
	}
	var sonnetShadow, haikuShadow float64
	for _, ob := range obsBuckets {
		if ob.Provider == "bedrock" && ob.Model == "claude-sonnet-4-5-20250929" && ob.ShadowCostUSD != nil {
			sonnetShadow = *ob.ShadowCostUSD
		}
		if ob.Provider == "bedrock" && ob.Model == "claude-haiku-4-5-20251001" && ob.ShadowCostUSD != nil {
			haikuShadow = *ob.ShadowCostUSD
		}
	}
	if sonnetShadow <= 0 || haikuShadow <= 0 {
		t.Fatalf("expected non-zero shadow costs, got sonnet=%v haiku=%v (obs=%+v)", sonnetShadow, haikuShadow, obsBuckets)
	}

	tok2000 := int64(2000)
	tok5000 := int64(5000)
	tok1000 := int64(1000)
	costMismatch := sonnetShadow * 1.50 // 50% cost drift -> price_mismatch
	costMini := 0.05
	costGPT := 0.01
	costHaikuHalf := haikuShadow / 2.0

	billedPath := filepath.Join(t.TempDir(), "billed.json")
	payload := billedFilePayload{
		Billed: []reconcile.BilledBucket{
			{Provider: "bedrock", Day: "2026-12-01", Model: "claude-sonnet-4-5-20250929", Tokens: &tok2000, CostUSD: &costMismatch},
			{Provider: "bedrock", Day: "2026-12-01", Model: "gpt-4o-mini", Tokens: &tok5000, CostUSD: &costMini},
			{Provider: "bedrock", Day: "2026-12-01", Model: "gpt-4o", Tokens: &tok1000, CostUSD: &costGPT},
			{Provider: "bedrock", Day: "2026-12-01", Model: "claude-haiku-4-5-20251001", Tokens: &tok1000, CostUSD: &costHaikuHalf},
			{Provider: "bedrock", Day: "2026-12-02", Model: "claude-haiku-4-5-20251001", Tokens: &tok1000, CostUSD: &costHaikuHalf},
		},
		Statuses: []reconcile.ProviderStatus{
			{Provider: "anthropic", Status: reconcile.ProviderUnreachable, Detail: "http 503"},
		},
	}
	b, _ := json.Marshal(payload)
	if err := os.WriteFile(billedPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = d2

	// First run with --json
	var out1, errOut1 bytes.Buffer
	if err := ledgerCommand(context.Background(), []string{
		"reconcile", "--profile", profilePath, "--billed-file", billedPath, "--json",
	}, &out1, &errOut1); err != nil {
		t.Fatalf("ledger reconcile --json failed: %v stderr=%s", err, errOut1.String())
	}
	var res1 reconcile.Result
	if err := json.Unmarshal(out1.Bytes(), &res1); err != nil {
		t.Fatalf("decode json: %v output=%s", err, out1.String())
	}

	reasons := map[reconcile.ReasonClass]bool{}
	for _, f := range res1.Findings {
		reasons[f.ReasonClass] = true
	}
	for _, want := range []reconcile.ReasonClass{
		reconcile.ReasonPriceMismatch,
		reconcile.ReasonMissingEvents,
		reconcile.ReasonDoubleCount,
		reconcile.ReasonBucketMisalignment,
		reconcile.ReasonNoProviderAPI,
		reconcile.ReasonProviderUnreachable,
	} {
		if !reasons[want] {
			t.Fatalf("missing reason class %q in findings: %+v", want, res1.Findings)
		}
	}

	// Second run in text mode: verify no_provider_api is deduplicated in DB
	var out2, errOut2 bytes.Buffer
	if err := ledgerCommand(context.Background(), []string{
		"reconcile", "--profile", profilePath, "--billed-file", billedPath,
	}, &out2, &errOut2); err != nil {
		t.Fatalf("ledger reconcile text failed: %v stderr=%s", err, errOut2.String())
	}
	if !strings.Contains(out2.String(), "reconcile: checked") || !strings.Contains(out2.String(), "reason=no_provider_api") {
		t.Fatalf("unexpected text output: %s", out2.String())
	}

	ro2, err := ledger.OpenReadOnly(context.Background(), p.StateDir, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer ro2.Close()
	persisted, err := ro2.ReconciliationFindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	noAPICount := 0
	for _, f := range persisted {
		if f.Provider == "kilo" && f.ReasonClass == reconcile.ReasonNoProviderAPI {
			noAPICount++
		}
	}
	if noAPICount != 1 {
		t.Fatalf("expected 1 deduplicated kilo no_provider_api row after 2 runs, got %d", noAPICount)
	}
}

func TestLedgerReconcileThresholdAndCleanMatch(t *testing.T) {
	p, profilePath := setupProfileWithState(t)
	d1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		{"s1", "r1", "", "claude-sonnet-4-5-20250929", d1, 1000, 1000, true},
	})

	cat, _ := price.Load(nil)
	ro, _ := ledger.OpenReadOnly(context.Background(), p.StateDir, cat)
	obs, _ := ro.ObservedBuckets(context.Background())
	ro.Close()
	if len(obs) != 1 || obs[0].ShadowCostUSD == nil {
		t.Fatalf("expected 1 priced observed bucket, got %+v", obs)
	}
	shadow := *obs[0].ShadowCostUSD

	// 4% cost drift: fails default 0.02, passes --threshold 0.05
	tok := int64(2000)
	billedCost := shadow / 1.04
	billedPath := filepath.Join(t.TempDir(), "billed.json")
	b, _ := json.Marshal([]reconcile.BilledBucket{
		{Provider: "bedrock", Day: "2026-12-01", Model: "claude-sonnet-4-5-20250929", Tokens: &tok, CostUSD: &billedCost},
	})
	if err := os.WriteFile(billedPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	var outDefault bytes.Buffer
	if err := ledgerCommand(context.Background(), []string{
		"reconcile", "--profile", profilePath, "--billed-file", billedPath, "--json",
	}, &outDefault, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var resDefault reconcile.Result
	_ = json.Unmarshal(outDefault.Bytes(), &resDefault)
	if len(resDefault.Findings) != 1 || resDefault.Findings[0].ReasonClass != reconcile.ReasonPriceMismatch {
		t.Fatalf("expected price_mismatch at default threshold, got %+v", resDefault)
	}

	var outRelaxed bytes.Buffer
	if err := ledgerCommand(context.Background(), []string{
		"reconcile", "--profile", profilePath, "--billed-file", billedPath, "--threshold", "0.05", "--json",
	}, &outRelaxed, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var resRelaxed reconcile.Result
	_ = json.Unmarshal(outRelaxed.Bytes(), &resRelaxed)
	if len(resRelaxed.Findings) != 0 || resRelaxed.BucketsMatched != 1 {
		t.Fatalf("expected clean match at threshold 0.05, got %+v", resRelaxed)
	}
}

func TestLedgerReconcileErrors(t *testing.T) {
	p, profilePath := setupProfileWithState(t)

	// Missing billed file -> non-zero exit
	err := ledgerCommand(context.Background(), []string{
		"reconcile", "--profile", profilePath, "--billed-file", filepath.Join(t.TempDir(), "missing.json"),
	}, &bytes.Buffer{}, &bytes.Buffer{})
	var ee exitError
	if !errors.As(err, &ee) || ee.Code != exitFailure {
		t.Fatalf("expected exitFailure for missing billed file, got %v", err)
	}

	// Negative threshold -> exitUsage
	err = ledgerCommand(context.Background(), []string{
		"reconcile", "--profile", profilePath, "--threshold", "-0.1",
	}, &bytes.Buffer{}, &bytes.Buffer{})
	if !errors.As(err, &ee) || ee.Code != exitUsage {
		t.Fatalf("expected exitUsage for negative threshold, got %v", err)
	}

	// No billed file and observed kilo -> exits 0 with no_provider_api, never crashing
	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		{"s1", "r1", "kilo", "deepseek-chat", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), 100, 100, false},
	})
	var out bytes.Buffer
	env := defaultLedgerEnv()
	env.fetchProviders = func(context.Context, time.Time) provider.Result {
		return provider.Result{OpenRouter: provider.Account{Status: "unavailable"}}
	}
	if err := runLedger(context.Background(), env, []string{
		"reconcile", "--profile", profilePath, "--json",
	}, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("expected exit 0 on no_provider_api, got %v", err)
	}
	var res reconcile.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	var sawKiloNoAPI bool
	for _, f := range res.Findings {
		if f.Provider == "kilo" && f.ReasonClass == reconcile.ReasonNoProviderAPI {
			sawKiloNoAPI = true
		}
	}
	if !sawKiloNoAPI {
		t.Fatalf("expected kilo no_provider_api finding, got %+v", res)
	}
}

func TestLedgerReconcileBedrockCWUsesReadOnlyReader(t *testing.T) {
	p, profilePath := setupProfileWithState(t)
	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		{"s1", "r1", "", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 10, 10, 0, 0, 0, time.UTC), 100, 100, true},
	})
	cwPath := filepath.Join(t.TempDir(), "cw.json")
	if err := os.WriteFile(cwPath, []byte(`{"MetricDataResults":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	holdElsewhere(t, p.StateDir)

	env := defaultLedgerEnv()
	env.fetchProviders = func(context.Context, time.Time) provider.Result {
		return provider.Result{OpenRouter: provider.Account{Status: "unavailable"}}
	}
	var out bytes.Buffer
	if err := runLedger(context.Background(), env, []string{
		"reconcile", "--profile", profilePath, "--bedrock-cw", cwPath, "--format", "json",
	}, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("reconcile --bedrock-cw should use read-only reader when writer lock is held, got %v", err)
	}
	var res reconcile.ThreeStreamResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal three-stream result: %v", err)
	}
}

func TestLedgerReconcileUntilInclusiveDate(t *testing.T) {
	p, profilePath := setupProfileWithState(t)
	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		{"s-before", "r-before", "", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 9, 12, 0, 0, 0, time.UTC), 100, 100, true},
		{"s-target", "r-target", "", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC), 100, 100, true},
		{"s-after", "r-after", "", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 11, 12, 0, 0, 0, time.UTC), 100, 100, true},
	})
	cwPath := filepath.Join(t.TempDir(), "cw.json")
	if err := os.WriteFile(cwPath, []byte(`{"MetricDataResults":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	env := defaultLedgerEnv()
	env.fetchProviders = func(context.Context, time.Time) provider.Result {
		return provider.Result{OpenRouter: provider.Account{Status: "unavailable"}}
	}
	var out bytes.Buffer
	if err := runLedger(context.Background(), env, []string{
		"reconcile", "--profile", profilePath, "--bedrock-cw", cwPath,
		"--provider", "bedrock", "--since", "2026-04-10", "--until", "2026-04-10", "--format", "json",
	}, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("reconcile --since 2026-04-10 --until 2026-04-10 failed: %v", err)
	}
	var res reconcile.ThreeStreamResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Buckets) != 1 || res.Buckets[0].Day != "2026-04-10" {
		t.Fatalf("expected only 2026-04-10 bucket, got %+v", res.Buckets)
	}
}

func TestLedgerReconcileTwoStreamAppliesProviderAndDateFilters(t *testing.T) {
	p, profilePath := setupProfileWithState(t)
	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		{"s1", "r1", "openrouter", "openai/gpt-4o", time.Date(2026, 4, 9, 12, 0, 0, 0, time.UTC), 100, 100, false},
		{"s2", "r2", "openrouter", "openai/gpt-4o", time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC), 100, 100, false},
		{"s3", "r3", "bedrock", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC), 100, 100, true},
	})
	tok := int64(200)
	cost := 0.01
	billedPath := filepath.Join(t.TempDir(), "billed.json")
	billedData, _ := json.Marshal([]reconcile.BilledBucket{
		{Provider: "openrouter", Day: "2026-04-09", Model: "openai/gpt-4o", Tokens: &tok, CostUSD: &cost},
		{Provider: "openrouter", Day: "2026-04-10", Model: "openai/gpt-4o", Tokens: &tok, CostUSD: &cost},
		{Provider: "bedrock", Day: "2026-04-10", Model: "claude-sonnet-4-5-20250929", Tokens: &tok, CostUSD: &cost},
	})
	if err := os.WriteFile(billedPath, billedData, 0o600); err != nil {
		t.Fatal(err)
	}

	env := defaultLedgerEnv()
	env.fetchProviders = func(context.Context, time.Time) provider.Result {
		return provider.Result{OpenRouter: provider.Account{Status: "unavailable"}}
	}
	var out bytes.Buffer
	if err := runLedger(context.Background(), env, []string{
		"reconcile", "--profile", profilePath, "--billed-file", billedPath,
		"--provider", "bedrock", "--since", "2026-04-10", "--until", "2026-04-10", "--format", "json",
	}, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("two-stream reconcile with filters failed: %v", err)
	}
	var res reconcile.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Findings) == 0 {
		t.Fatalf("expected at least 1 finding for filtered bedrock 2026-04-10, got %+v", res)
	}
	for _, f := range res.Findings {
		if f.Provider != "bedrock" || f.Day != "2026-04-10" {
			t.Fatalf("unexpected unfiltered finding: %+v", f)
		}
	}
}

func TestLedgerReconcileThreeStreamSinceUntil(t *testing.T) {
	p, profilePath := setupProfileWithState(t)
	seedReconcileFacts(t, p.StateDir, []struct {
		session, respID, provider, model string
		at                               time.Time
		inTok, outTok                    int64
		bedrock                          bool
	}{
		{"s-before", "r-before", "bedrock", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 9, 12, 0, 0, 0, time.UTC), 100, 100, true},
		{"s-in", "r-in", "bedrock", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC), 100, 100, true},
		{"s-after", "r-after", "bedrock", "claude-sonnet-4-5-20250929", time.Date(2026, 4, 11, 12, 0, 0, 0, time.UTC), 100, 100, true},
	})

	env := defaultLedgerEnv()
	env.fetchProviders = func(context.Context, time.Time) provider.Result {
		return provider.Result{OpenRouter: provider.Account{Status: "unavailable"}}
	}
	var out bytes.Buffer
	if err := runLedger(context.Background(), env, []string{
		"reconcile", "--profile", profilePath, "--three-stream",
		"--since", "2026-04-10", "--until", "2026-04-10", "--format", "json",
	}, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("reconcile --three-stream --since --until failed: %v", err)
	}
	var res reconcile.ThreeStreamResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Buckets) != 1 || res.Buckets[0].Day != "2026-04-10" {
		t.Fatalf("expected only 2026-04-10 bucket, got %+v", res.Buckets)
	}
}
