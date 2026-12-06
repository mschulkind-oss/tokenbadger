package quota

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanRegistry(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "test_config.json")

	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("failed to init registry: %v", err)
	}

	plans := reg.List()
	if len(plans) < 2 {
		t.Fatalf("expected at least 2 default plans, got %d", len(plans))
	}

	codex, ok := reg.Get("openai-codex")
	if !ok || !codex.Enabled {
		t.Fatalf("expected openai-codex enabled by default")
	}

	metamuse, ok := reg.Get("metamuse-coder")
	if !ok || !metamuse.Enabled {
		t.Fatalf("expected metamuse-coder enabled by default")
	}

	// Test disabling metamuse
	if err := reg.SetEnabled("metamuse-coder", false); err != nil {
		t.Fatalf("failed to disable metamuse: %v", err)
	}

	// Reload registry from disk to verify persistence
	reg2, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("failed to reload registry: %v", err)
	}

	p2, ok := reg2.Get("metamuse-coder")
	if !ok || p2.Enabled {
		t.Fatalf("expected metamuse-coder disabled in reloaded registry")
	}

	// Re-enable
	if err := reg2.SetEnabled("metamuse-coder", true); err != nil {
		t.Fatalf("failed to re-enable metamuse: %v", err)
	}
	if len(reg2.EnabledPlans()) < 2 {
		t.Fatalf("expected at least 2 enabled plans")
	}
}

func TestTrackerEdgeDetection(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	reg, _ := NewRegistry(cfgPath)

	t0 := time.Now().UTC().Add(-10 * time.Minute)
	t1 := t0.Add(2 * time.Minute)
	t2 := t1.Add(2 * time.Minute)

	mockProber := &MockProber{
		Snapshots: map[string]*QuotaSnapshot{
			"openai-codex": {
				Plan:          "openai-codex",
				Timestamp:     t0,
				UsedPercent:   30.0,
				WindowMinutes: 10080,
				PlanType:      "pro",
			},
		},
	}

	reg.SetDurableDir(tmpDir)
	tracker, err := NewTracker(reg, mockProber, nil)
	if err != nil {
		t.Fatalf("failed to create tracker: %v", err)
	}
	if err := tracker.SetDurableDir(tmpDir); err != nil {
		t.Fatalf("failed to set durable dir: %v", err)
	}

	// 1. Initial tick (seeds last state, no edge)
	edges1, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 1 failed: %v", err)
	}
	if len(edges1) != 0 {
		t.Fatalf("expected 0 edges on seed tick, got %d", len(edges1))
	}

	// 2. Second tick: simulate percentage increase (30% -> 31%)
	mockProber.Snapshots["openai-codex"] = &QuotaSnapshot{
		Plan:          "openai-codex",
		Timestamp:     t1,
		UsedPercent:   31.0,
		WindowMinutes: 10080,
		PlanType:      "pro",
	}

	edges2, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 2 failed: %v", err)
	}
	if len(edges2) != 1 {
		t.Fatalf("expected 1 edge detected, got %d", len(edges2))
	}

	e := edges2[0]
	if e.FromPercent != 30.0 || e.ToPercent != 31.0 || e.DeltaPercent != 1.0 {
		t.Fatalf("unexpected edge values: %+v", e)
	}
	if e.IsReset {
		t.Fatalf("expected non-reset transition edge")
	}

	// 3. Third tick: simulate reset (100% -> 0%)
	mockProber.Snapshots["openai-codex"] = &QuotaSnapshot{
		Plan:          "openai-codex",
		Timestamp:     t2,
		UsedPercent:   0.0,
		WindowMinutes: 10080,
		PlanType:      "pro",
	}

	edges3, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 3 failed: %v", err)
	}
	if len(edges3) != 1 {
		t.Fatalf("expected 1 reset edge detected, got %d", len(edges3))
	}
	if !edges3[0].IsReset {
		t.Fatalf("expected reset edge to have IsReset=true")
	}

	// Verify reading edges from log
	allEdges, err := tracker.ReadEdges(0, "openai-codex")
	if err != nil {
		t.Fatalf("failed to read edges: %v", err)
	}
	if len(allEdges) != 2 {
		t.Fatalf("expected 2 logged edges, got %d", len(allEdges))
	}
}

func TestCorrelateEdges(t *testing.T) {
	now := time.Now().UTC()
	edges := []*EdgeRecord{
		{
			Plan:         "openai-codex",
			FromPercent:  31.0,
			ToPercent:    32.0,
			DeltaPercent: 1.0,
			IsReset:      false,
			StartTime:    now.Add(-5 * time.Minute),
			EndTime:      now,
			Tokens: &TokenBreakdown{
				Calls:         5,
				UncachedInput: 100000,
				CachedInput:   900000,
				Output:        5000,
				Total:         1005000,
				ListCost:      2.50,
			},
		},
		{
			Plan:         "openai-codex",
			FromPercent:  32.0,
			ToPercent:    33.0,
			DeltaPercent: 1.0,
			IsReset:      false,
			StartTime:    now.Add(-10 * time.Minute),
			EndTime:      now.Add(-5 * time.Minute),
			Tokens: &TokenBreakdown{
				Calls:         6,
				UncachedInput: 120000,
				CachedInput:   880000,
				Output:        6000,
				Total:         1006000,
				ListCost:      2.60,
			},
		},
		{
			Plan:         "openai-codex",
			FromPercent:  100.0,
			ToPercent:    0.0,
			DeltaPercent: -100.0,
			IsReset:      true,
			StartTime:    now.Add(-1 * time.Minute),
			EndTime:      now,
		},
	}

	report := CorrelateEdges(edges, "openai-codex")
	if report.ActiveEdges != 2 {
		t.Fatalf("expected 2 active edges, got %d", report.ActiveEdges)
	}
	if report.TotalDeltaPercent != 2.0 {
		t.Fatalf("expected total delta 2.0, got %f", report.TotalDeltaPercent)
	}
	if report.TotalTokens != 2011000 {
		t.Fatalf("expected total tokens 2,011,000, got %d", report.TotalTokens)
	}
	if report.TokensPerPercent < 1000000 || report.TokensPerPercent > 1006000 {
		t.Fatalf("unexpected tokens per percent: %f", report.TokensPerPercent)
	}
	if report.DollarsPerPercent != 2.55 {
		t.Fatalf("expected dollars per percent 2.55, got %f", report.DollarsPerPercent)
	}
}

func TestServiceUnitGeneration(t *testing.T) {
	unit := GenerateUnit("/usr/bin/usage", 30)
	if !strings.Contains(unit, "ExecStart=/usr/bin/usage quota watch --interval 30") {
		t.Fatalf("missing ExecStart command in unit: %s", unit)
	}
	if !strings.Contains(unit, "Restart=always") {
		t.Fatalf("missing Restart=always in unit: %s", unit)
	}
	if !strings.Contains(unit, "WantedBy=default.target") {
		t.Fatalf("missing WantedBy in unit: %s", unit)
	}

	tmpDir := t.TempDir()
	origDB := os.Getenv("TOKENBADGER_DB_DIR")
	defer os.Setenv("TOKENBADGER_DB_DIR", origDB)
	os.Setenv("TOKENBADGER_DB_DIR", tmpDir)

	res, err := Install("/usr/bin/usage", 45)
	if err != nil {
		t.Fatalf("Install returned error: %v", err)
	}
	if res.UnitPath == "" {
		t.Fatalf("expected non-empty UnitPath")
	}
	if res.HostScript == "" && !res.SystemdLive {
		t.Fatalf("expected host script when systemd is not live")
	}

	if _, err := os.Stat(filepath.Join(tmpDir, ServiceFile)); err != nil {
		t.Fatalf("service file was not written to durable dir: %v", err)
	}
}

func TestSessionCacheIncremental(t *testing.T) {
	tmpDir := t.TempDir()
	cachePath := filepath.Join(tmpDir, "session_cache.json")

	sc, err := NewSessionCache(cachePath)
	if err != nil {
		t.Fatalf("failed to init session cache: %v", err)
	}

	// Create a dummy session file in a fake repo path
	repoDir := filepath.Join(tmpDir, "ctx", "code", "demo-lab", ".yolo", "home", "pi", "agent", "sessions")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	sessFile := filepath.Join(repoDir, "test.jsonl")

	turnJSON := `{"type":"message","timestamp":"2026-10-12T12:00:00Z","message":{"role":"assistant","model":"metamuse/mimo-coder","provider":"metamuse","usage":{"input":100,"output":50,"cacheRead":500,"cost":{"total":0.0005}}}}` + "\n"
	if err := os.WriteFile(sessFile, []byte(turnJSON), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	reused, parsed, err := sc.ScanRoots([]string{filepath.Join(tmpDir, "ctx")})
	if err != nil {
		t.Fatalf("scan roots failed: %v", err)
	}
	if parsed != 1 || reused != 0 {
		t.Fatalf("expected 1 parsed, 0 reused; got parsed=%d reused=%d", parsed, reused)
	}

	// Query
	res := sc.Query(QueryFilter{Provider: "metamuse"})
	if res.TotalTurns != 1 {
		t.Fatalf("expected 1 turn in query, got %d", res.TotalTurns)
	}
	if res.TotalInp != 100 || res.TotalOut != 50 || res.TotalCache != 500 {
		t.Fatalf("unexpected token counts: %+v", res)
	}

	// Save and rescan without modification: should reuse
	if err := sc.Save(); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	sc2, _ := NewSessionCache(cachePath)
	reused2, parsed2, _ := sc2.ScanRoots([]string{filepath.Join(tmpDir, "ctx")})
	if reused2 != 1 || parsed2 != 0 {
		t.Fatalf("expected 1 reused, 0 parsed; got reused=%d parsed=%d", reused2, parsed2)
	}
}

func TestAIUsageBarVendorScoping(t *testing.T) {
	singleVendorJSON := []byte(`{"text":"100%","tooltip":"ChatGPT Prolite\nResets in 5d 1h"}`)

	// When queried for openai-codex, it should parse successfully
	snap, err := parseAIUsageBarOutput(singleVendorJSON, "openai-codex", "openai", nil)
	if err != nil {
		t.Fatalf("expected openai-codex to parse, got error: %v", err)
	}
	if snap.UsedPercent != 100.0 || snap.ResetsIn != "5d 1h" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// When queried for metamuse-coder, it MUST reject single-vendor output and error
	_, err = parseAIUsageBarOutput(singleVendorJSON, "metamuse-coder", "metamuse", nil)
	if err == nil {
		t.Fatalf("expected metamuse-coder to be rejected by single-vendor output, but got nil error")
	}
}

func TestFindAIUsageBarBinary(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	// Create fake ai-usagebar in ~/.local/bin and prepend/isolate PATH so
	// system installs like /usr/bin/ai-usagebar do not shadow it.
	localBin := filepath.Join(tmpDir, ".local", "bin")
	if err := os.MkdirAll(localBin, 0755); err != nil {
		t.Fatalf("failed to mkdir localBin: %v", err)
	}
	fakeBin := filepath.Join(localBin, "ai-usagebar")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatalf("failed to write fakeBin: %v", err)
	}
	t.Setenv("PATH", localBin)

	found := findAIUsageBarBinary()
	if found != fakeBin {
		t.Errorf("expected findAIUsageBarBinary to find %s, got %s", fakeBin, found)
	}
}

func TestAIUsageBarMultiProviderReportParsing(t *testing.T) {
	reportJSON := []byte(`{
		"version": 1,
		"primary": "openai",
		"entries": [
			{
				"id": "openai",
				"name": "openai",
				"display_name": "ChatGPT / Codex",
				"short_name": "gpt",
				"plan": "Pro",
				"sections": [
					{
						"type": "metric",
						"label": "5-Hour Limit",
						"percent": 30,
						"value": "30%",
						"detail": "Resets in 2h 45m",
						"headline": "percent",
						"severity": "low",
						"reset_at": "2026-10-13T15:00:00Z",
						"window_secs": 18000
					}
				],
				"reset_credits": {
					"credits": [
						{"title": "Pro Bonus", "description": "expires tomorrow"}
					]
				}
			},
			{
				"id": "openrouter",
				"name": "openrouter",
				"display_name": "OpenRouter",
				"short_name": "opr",
				"sections": [
					{
						"type": "text",
						"label": "Balance",
						"value": "$24.50",
						"used_cents": 150,
						"limit_cents": 2600,
						"percent": 5
					}
				]
			},
			{
				"id": "deepseek",
				"name": "deepseek",
				"display_name": "DeepSeek",
				"short_name": "dsk",
				"sections": [
					{
						"type": "text",
						"label": "Balance",
						"value": "$15.20"
					}
				]
			},
			{
				"id": "antigravity",
				"name": "antigravity",
				"display_name": "Antigravity",
				"short_name": "agy",
				"sections": [
					{
						"type": "metric",
						"label": "Session",
						"percent": 15,
						"value": "15%",
						"detail": "Resets in 3h 10m"
					}
				]
			},
			{
				"id": "anthropic",
				"name": "anthropic",
				"display_name": "Claude",
				"short_name": "cld",
				"sections": [
					{
						"type": "metric",
						"label": "Session",
						"percent": 40,
						"value": "40%",
						"detail": "Resets in 1h 30m"
					}
				]
			}
		]
	}`)

	snaps, err := parseAIUsageBarReport(reportJSON, nil)
	if err != nil {
		t.Fatalf("failed to parse multi-provider report: %v", err)
	}
	if len(snaps) != 5 {
		t.Fatalf("expected 5 snapshots, got %d", len(snaps))
	}

	snapMap := make(map[string]*QuotaSnapshot)
	for _, s := range snaps {
		snapMap[s.Plan] = s
	}

	// 1. OpenAI
	oai, ok := snapMap["openai-codex"]
	if !ok {
		t.Fatalf("missing openai-codex snapshot")
	}
	if oai.UsedPercent != 30.0 || oai.WindowMinutes != 300 || oai.ResetsIn != "Resets in 2h 45m" {
		t.Errorf("unexpected openai snapshot: %+v", oai)
	}
	if oai.ResetCredit != "Pro Bonus · expires tomorrow" {
		t.Errorf("unexpected reset credit: %q", oai.ResetCredit)
	}

	// 2. OpenRouter
	opr, ok := snapMap["openrouter"]
	if !ok {
		t.Fatalf("missing openrouter snapshot")
	}
	if opr.BalanceUSD == nil || *opr.BalanceUSD != 24.50 {
		t.Errorf("expected OpenRouter balance $24.50, got %+v", opr.BalanceUSD)
	}
	if opr.UsedUSD == nil || *opr.UsedUSD != 1.50 {
		t.Errorf("expected OpenRouter used $1.50, got %+v", opr.UsedUSD)
	}
	if opr.LimitUSD == nil || *opr.LimitUSD != 26.00 {
		t.Errorf("expected OpenRouter limit $26.00, got %+v", opr.LimitUSD)
	}
	if opr.Currency != "USD" {
		t.Errorf("expected USD currency, got %q", opr.Currency)
	}

	// 3. DeepSeek
	dsk, ok := snapMap["deepseek"]
	if !ok {
		t.Fatalf("missing deepseek snapshot")
	}
	if dsk.BalanceUSD == nil || *dsk.BalanceUSD != 15.20 {
		t.Errorf("expected DeepSeek balance $15.20, got %+v", dsk.BalanceUSD)
	}
	if dsk.Currency != "USD" {
		t.Errorf("expected USD currency, got %q", dsk.Currency)
	}

	// 4. Antigravity
	agy, ok := snapMap["antigravity"]
	if !ok {
		t.Fatalf("missing antigravity snapshot")
	}
	if agy.UsedPercent != 15.0 || agy.ResetsIn != "Resets in 3h 10m" {
		t.Errorf("unexpected antigravity snapshot: %+v", agy)
	}

	// 5. Anthropic
	cld, ok := snapMap["anthropic-claude"]
	if !ok {
		t.Fatalf("missing anthropic-claude snapshot")
	}
	if cld.UsedPercent != 40.0 || cld.ResetsIn != "Resets in 1h 30m" {
		t.Errorf("unexpected anthropic snapshot: %+v", cld)
	}
}

func TestAIUsageBarSingleVendorDollarExtraction(t *testing.T) {
	data := []byte(`{"text":"$24.50","tooltip":"OpenRouter\nBalance: $24.50\nUsed: $1.20\nLimit: $25.70"}`)
	snap, err := parseAIUsageBarOutput(data, "openrouter", "openrouter", nil)
	if err != nil {
		t.Fatalf("failed to parse single vendor output: %v", err)
	}
	if snap.BalanceUSD == nil || *snap.BalanceUSD != 24.50 {
		t.Errorf("expected BalanceUSD 24.50, got %+v", snap.BalanceUSD)
	}
	if snap.UsedUSD == nil || *snap.UsedUSD != 1.20 {
		t.Errorf("expected UsedUSD 1.20, got %+v", snap.UsedUSD)
	}
	if snap.LimitUSD == nil || *snap.LimitUSD != 25.70 {
		t.Errorf("expected LimitUSD 25.70, got %+v", snap.LimitUSD)
	}
	if snap.Currency != "USD" {
		t.Errorf("expected currency USD, got %q", snap.Currency)
	}
}

func TestTrackerBalanceEdgeDetection(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	reg, _ := NewRegistry(cfgPath)

	t0 := time.Now().UTC().Add(-10 * time.Minute)
	t1 := t0.Add(2 * time.Minute)
	t2 := t1.Add(2 * time.Minute)

	bal50 := 50.00
	mockProber := &MockProber{
		Snapshots: map[string]*QuotaSnapshot{
			"openrouter": {
				Plan:        "openrouter",
				Timestamp:   t0,
				BalanceUSD:  &bal50,
				UsedPercent: 0.0,
			},
		},
	}

	reg.SetDurableDir(tmpDir)
	tracker, err := NewTracker(reg, mockProber, nil)
	if err != nil {
		t.Fatalf("failed to create tracker: %v", err)
	}
	if err := tracker.SetDurableDir(tmpDir); err != nil {
		t.Fatalf("failed to set durable dir: %v", err)
	}

	// 1. Initial tick seeds state (no edge)
	edges1, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 1 failed: %v", err)
	}
	if len(edges1) != 0 {
		t.Fatalf("expected 0 edges on seed tick, got %d", len(edges1))
	}

	// 2. Spend tick: balance drops $50.00 -> $48.50
	bal48 := 48.50
	mockProber.Snapshots["openrouter"] = &QuotaSnapshot{
		Plan:        "openrouter",
		Timestamp:   t1,
		BalanceUSD:  &bal48,
		UsedPercent: 0.0,
	}

	edges2, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 2 failed: %v", err)
	}
	if len(edges2) != 1 {
		t.Fatalf("expected 1 edge detected, got %d", len(edges2))
	}

	e2 := edges2[0]
	if e2.FromBalanceUSD == nil || *e2.FromBalanceUSD != 50.00 {
		t.Errorf("expected from balance $50.00, got %+v", e2.FromBalanceUSD)
	}
	if e2.ToBalanceUSD == nil || *e2.ToBalanceUSD != 48.50 {
		t.Errorf("expected to balance $48.50, got %+v", e2.ToBalanceUSD)
	}
	if e2.DeltaUSD == nil || *e2.DeltaUSD != -1.50 {
		t.Errorf("expected delta -$1.50, got %+v", e2.DeltaUSD)
	}
	if e2.IsReset {
		t.Errorf("spend edge should not be a reset")
	}

	// 3. Top-up tick: balance increases $48.50 -> $100.00
	bal100 := 100.00
	mockProber.Snapshots["openrouter"] = &QuotaSnapshot{
		Plan:        "openrouter",
		Timestamp:   t2,
		BalanceUSD:  &bal100,
		UsedPercent: 0.0,
	}

	edges3, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 3 failed: %v", err)
	}
	if len(edges3) != 1 {
		t.Fatalf("expected 1 edge detected, got %d", len(edges3))
	}

	e3 := edges3[0]
	if e3.DeltaUSD == nil || *e3.DeltaUSD != 51.50 {
		t.Errorf("expected delta +$51.50, got %+v", e3.DeltaUSD)
	}
	if !e3.IsReset {
		t.Errorf("balance top-up should be classified as a reset/credit top-up edge")
	}
}

// A resets_at discontinuity between the two polls means the source closed
// one quota window and opened another: the delta re-based, it did not burn.
func TestCreateEdge_WindowRoll(t *testing.T) {
	t0 := mustParseTime(t, "2026-10-15T05:02:43Z")
	t1 := mustParseTime(t, "2026-10-15T05:03:13Z")
	rollA := mustParseTime(t, "2026-10-15T05:03:04Z")
	rollB := mustParseTime(t, "2026-10-15T10:03:04Z")
	plan := DefaultPlans()["metamuse-coder"]
	tr := &Tracker{}

	rolled := tr.createEdge(plan,
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t0, UsedPercent: 30.0, ResetsAt: &rollA},
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t1, UsedPercent: 89.0, ResetsAt: &rollB}, false)
	if !rolled.WindowRoll {
		t.Errorf("expected WindowRoll on resets_at discontinuity (30->89 window re-base)")
	}

	same := tr.createEdge(plan,
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t0, UsedPercent: 30.0, ResetsAt: &rollA},
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t1, UsedPercent: 31.0, ResetsAt: &rollA}, false)
	if same.WindowRoll {
		t.Errorf("same-window 1%% step must not be marked WindowRoll")
	}

	unknown := tr.createEdge(plan,
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t0, UsedPercent: 30.0},
		&QuotaSnapshot{Plan: "metamuse-coder", Timestamp: t1, UsedPercent: 89.0}, false)
	if unknown.WindowRoll {
		t.Errorf("missing resets_at must not be marked WindowRoll")
	}
}

// MarkWindowRolls backfills the rollover marker on historical edges by
// comparing true same-plan neighbors, newest-first.
func TestMarkWindowRolls(t *testing.T) {
	rollA := mustParseTime(t, "2026-10-15T05:03:04Z")
	rollB := mustParseTime(t, "2026-10-15T10:03:04Z")
	newest := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 30, ToPercent: 89, ResetsAt: &rollB}
	middle := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 29, ToPercent: 30, ResetsAt: &rollA}
	other := &EdgeRecord{Plan: "openai-codex", FromPercent: 50, ToPercent: 51, ResetsAt: &rollB}
	oldest := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 28, ToPercent: 29}

	MarkWindowRolls([]*EdgeRecord{newest, middle, other, oldest})
	if !newest.WindowRoll {
		t.Errorf("30->89 edge spanning the resets_at discontinuity must be marked WindowRoll")
	}
	if middle.WindowRoll {
		t.Errorf("same-window 29->30 edge must not be marked WindowRoll")
	}
	if other.WindowRoll {
		t.Errorf("cross-plan neighbor must not trigger WindowRoll")
	}
	if oldest.WindowRoll {
		t.Errorf("edge without resets_at must not be marked WindowRoll")
	}
}

// MarkWindowRolls pairs neighbors per plan: in a mixed newest-first list the
// rollover must still be found, and cross-plan adjacency must not mark.
func TestMarkWindowRollsMixedPlans(t *testing.T) {
	rollA := mustParseTime(t, "2026-10-15T05:03:04Z")
	rollB := mustParseTime(t, "2026-10-15T10:03:04Z")
	newestMuse := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 30, ToPercent: 89, ResetsAt: &rollB}
	newestCodex := &EdgeRecord{Plan: "openai-codex", FromPercent: 99, ToPercent: 100, ResetsAt: &rollA}
	olderMuse := &EdgeRecord{Plan: "metamuse-coder", FromPercent: 29, ToPercent: 30, ResetsAt: &rollA}
	olderCodex := &EdgeRecord{Plan: "openai-codex", FromPercent: 98, ToPercent: 99, ResetsAt: &rollA}

	// Newest-first mixed interleaving, as ReadEdges returns unfiltered.
	MarkWindowRolls([]*EdgeRecord{newestMuse, newestCodex, olderMuse, olderCodex})
	if !newestMuse.WindowRoll {
		t.Errorf("muse 30->89 spanning the resets discontinuity must be marked across interleaved plans")
	}
	if newestCodex.WindowRoll || olderMuse.WindowRoll || olderCodex.WindowRoll {
		t.Errorf("same-window edges must stay unmarked: codex=%v muse=%v codexOld=%v",
			newestCodex.WindowRoll, olderMuse.WindowRoll, olderCodex.WindowRoll)
	}
}

// parseSingleEntry parses one ai-usagebar entry into its snapshot, mirroring the
// bulk report path so the per-entry window logic is exercised directly. A nil
// resolver uses the built-in DefaultPlans windows.
func parseSingleEntry(t *testing.T, entryJSON string) *QuotaSnapshot {
	t.Helper()
	return parseSingleEntryWithResolver(t, entryJSON, nil)
}

// parseSingleEntryWithResolver is parseSingleEntry with an explicit effective
// window resolver (e.g. Registry.WindowMinutes).
func parseSingleEntryWithResolver(t *testing.T, entryJSON string, resolveWindow WindowResolver) *QuotaSnapshot {
	t.Helper()
	report := []byte(`{"version":1,"entries":[` + entryJSON + `]}`)
	snaps, err := parseAIUsageBarReport(report, resolveWindow)
	if err != nil {
		t.Fatalf("parseAIUsageBarReport failed: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}
	return snaps[0]
}

// A multi-window entry must keep every window's fields within that window: the
// Session 2%/5h detail must never be paired with the Weekly reset_at, and both
// windows must be retained for telemetry.
func TestAIUsageBarMultiWindowHeadlineSelection(t *testing.T) {
	snap := parseSingleEntry(t, `{
		"id": "openai",
		"name": "openai",
		"plan": "Pro",
		"metrics": [
			{
				"label": "Session",
				"percent": 2,
				"value": "2%",
				"headline": "percent",
				"detail": "Resets in 4h 09m · 16% elapsed · 14pts under",
				"window_secs": 18000
			},
			{
				"label": "Weekly",
				"percent": 4,
				"value": "4%",
				"headline": "percent",
				"reset_at": "2026-10-19T00:00:00Z",
				"window_secs": 604800
			}
		]
	}`)

	weeklyReset := mustParseTime(t, "2026-10-19T00:00:00Z")

	// Headline must come entirely from the Session (5h) window, the plan's
	// configured window for openai-codex. Weekly values must not leak in.
	if snap.UsedPercent != 2 {
		t.Errorf("headline used_percent = %v, want 2 (Session)", snap.UsedPercent)
	}
	if snap.WindowMinutes != 300 {
		t.Errorf("headline window_minutes = %d, want 300 (Session)", snap.WindowMinutes)
	}
	if snap.ResetsIn != "Resets in 4h 09m · 16% elapsed · 14pts under" {
		t.Errorf("headline resets_in = %q, want Session detail", snap.ResetsIn)
	}
	if snap.ResetsAt != nil {
		t.Errorf("headline resets_at = %v, want nil (Session has none; must not borrow Weekly)", snap.ResetsAt)
	}

	// Both windows must be retained, each self-consistent.
	if len(snap.Windows) != 2 {
		t.Fatalf("expected 2 retained windows, got %d: %+v", len(snap.Windows), snap.Windows)
	}
	sess := snap.Windows[0]
	if sess.Label != "Session" || sess.UsedPercent != 2 || sess.WindowMinutes != 300 || sess.ResetsAt != nil {
		t.Errorf("unexpected Session window: %+v", sess)
	}
	if sess.ResetsIn != "Resets in 4h 09m · 16% elapsed · 14pts under" {
		t.Errorf("Session window resets_in = %q", sess.ResetsIn)
	}
	wk := snap.Windows[1]
	if wk.Label != "Weekly" || wk.UsedPercent != 4 || wk.WindowMinutes != 10080 {
		t.Errorf("unexpected Weekly window: %+v", wk)
	}
	if wk.ResetsAt == nil || !wk.ResetsAt.Equal(weeklyReset) {
		t.Errorf("Weekly window reset_at = %v, want %v", wk.ResetsAt, weeklyReset)
	}
}

// The sections-with-type-"metric" variant is the schema that produced the
// observed mixed telemetry (Session percent paired with the Weekly reset_at).
func TestAIUsageBarSectionsMetricWindows(t *testing.T) {
	snap := parseSingleEntry(t, `{
		"id": "openai",
		"sections": [
			{
				"type": "metric",
				"label": "Session",
				"percent": 2,
				"value": "2%",
				"detail": "Resets in 4h 09m · 16% elapsed · 14pts under",
				"window_secs": 18000
			},
			{
				"type": "metric",
				"label": "Weekly",
				"percent": 4,
				"value": "4%",
				"reset_at": "2026-10-19T00:00:00Z",
				"window_secs": 604800
			}
		]
	}`)

	if snap.UsedPercent != 2 || snap.WindowMinutes != 300 {
		t.Errorf("headline = %v%%/%dm, want 2%%/300m (Session)", snap.UsedPercent, snap.WindowMinutes)
	}
	if snap.ResetsAt != nil {
		t.Errorf("headline resets_at = %v, want nil (must not borrow Weekly)", snap.ResetsAt)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("expected 2 retained windows, got %d", len(snap.Windows))
	}
	if snap.Windows[1].UsedPercent != 4 || snap.Windows[1].WindowMinutes != 10080 {
		t.Errorf("Weekly window not retained: %+v", snap.Windows[1])
	}
}

// A window at 0% must never be overwritten by a longer window's percent, and a
// weekly-only document must report the weekly window rather than borrowing a
// session window.
func TestAIUsageBarWindowHeadlineNeverBorrowsPercent(t *testing.T) {
	t.Run("session at zero", func(t *testing.T) {
		// Session percent 0 with the old guard (percent==0) was exactly where the
		// Weekly 4% leaked onto the Session window.
		snap := parseSingleEntry(t, `{
			"id": "openai",
			"sections": [
				{"type":"metric","label":"Session","percent":0,"value":"0%","detail":"Resets in 4h 59m","window_secs":18000},
				{"type":"metric","label":"Weekly","percent":4,"value":"4%","reset_at":"2026-10-19T00:00:00Z","window_secs":604800}
			]
		}`)
		if snap.UsedPercent != 0 {
			t.Errorf("headline used_percent = %v, want 0 (Session at 0%% must not borrow Weekly 4%%)", snap.UsedPercent)
		}
		if snap.WindowMinutes != 300 {
			t.Errorf("headline window_minutes = %d, want 300 (Session)", snap.WindowMinutes)
		}
		if snap.ResetsAt != nil {
			t.Errorf("headline resets_at = %v, want nil (Session)", snap.ResetsAt)
		}
		if len(snap.Windows) != 2 || snap.Windows[1].UsedPercent != 4 {
			t.Errorf("expected both windows retained with Weekly 4%%: %+v", snap.Windows)
		}
	})

	t.Run("weekly only", func(t *testing.T) {
		snap := parseSingleEntry(t, `{
			"id": "openai",
			"metrics": [
				{"label":"Weekly","percent":4,"value":"4%","reset_at":"2026-10-19T00:00:00Z","window_secs":604800}
			]
		}`)
		if snap.UsedPercent != 4 {
			t.Errorf("headline used_percent = %v, want 4 (Weekly)", snap.UsedPercent)
		}
		if snap.WindowMinutes != 10080 {
			t.Errorf("headline window_minutes = %d, want 10080 (Weekly)", snap.WindowMinutes)
		}
		if len(snap.Windows) != 1 {
			t.Errorf("expected 1 retained window, got %d", len(snap.Windows))
		}
	})
}

// A window_minutes override persisted in the plan registry (quota_config.json)
// must drive headline selection: the selected window is the plan's ACTUAL
// configured window, not the built-in DefaultPlans default.
func TestHeadlineWindowFollowsRegistryOverride(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	cfg := `{"plans":{"openai-codex":{"enabled":true,"window_minutes":10080}}}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// The override must differ from the built-in for this test to be meaningful.
	if got := DefaultPlans()["openai-codex"].WindowMinutes; got != 300 {
		t.Fatalf("built-in openai-codex window = %d, want 300", got)
	}
	if got := reg.WindowMinutes("openai-codex"); got != 10080 {
		t.Fatalf("registry openai-codex window = %d, want 10080 (override)", got)
	}

	snap := parseSingleEntryWithResolver(t, `{
		"id": "openai",
		"metrics": [
			{"label":"Session","percent":2,"value":"2%","detail":"Resets in 4h 09m","window_secs":18000},
			{"label":"Weekly","percent":4,"value":"4%","reset_at":"2026-10-19T00:00:00Z","window_secs":604800}
		]
	}`, reg.WindowMinutes)

	// With the built-in 300 the Session window would win; the registry override
	// to 10080 must make the Weekly window the headline.
	if snap.UsedPercent != 4 || snap.WindowMinutes != 10080 {
		t.Errorf("headline = %v%%/%dm, want 4%%/10080m (registry Weekly)", snap.UsedPercent, snap.WindowMinutes)
	}
	if snap.HeadlineWindowRule != "configured" {
		t.Errorf("headline rule = %q, want configured", snap.HeadlineWindowRule)
	}
}

// TestProberHeadlineFollowsRegistryWindow is the production-path counterpart
// to TestHeadlineWindowFollowsRegistryOverride: that test calls
// parseAIUsageBarReport directly, bypassing the prober construction used in
// production. This test mirrors the production call sites
// (cmd/tokenbadger/quota.go, web.go and doctor.go all construct
// NewDefaultProber(reg.WindowMinutes)) and drives the full path
// CompositeProber.Probe -> AIUsageBarProber.Probe -> probeVendor ->
// parseAIUsageBarOutput against a stub ai-usagebar binary, so a resolver
// dropped anywhere in that wiring would fail here.
//
// Built-in DefaultPlans window for openai-codex: 300 minutes (Session).
// Registry override used here: 10080 minutes (Weekly). The fixture's two
// windows therefore select different headlines under the two values.
func TestProberHeadlineFollowsRegistryWindow(t *testing.T) {
	const builtinMinutes = 300    // DefaultPlans()["openai-codex"].WindowMinutes
	const registryMinutes = 10080 // registry override below; deliberately != built-in
	if got := DefaultPlans()["openai-codex"].WindowMinutes; got != builtinMinutes {
		t.Fatalf("built-in openai-codex window = %d, want %d", got, builtinMinutes)
	}

	// Real-shape ai-usagebar report: both windows carry distinguishable
	// percent/detail/reset_at values so any cross-window borrowing or a
	// wrong-window headline changes an asserted field.
	report := `{"version":1,"entries":[{"id":"openai","name":"openai","plan":"Pro","metrics":[` +
		`{"label":"Session","percent":2,"value":"2%","headline":"percent","detail":"SESSION-DETAIL resets in 4h 09m","window_secs":18000,"reset_at":"2026-10-16T18:30:00Z"},` +
		`{"label":"Weekly","percent":4,"value":"4%","headline":"percent","detail":"WEEKLY-DETAIL resets in 6d 4h","window_secs":604800,"reset_at":"2026-10-19T00:00:00Z"}` +
		`]}]}`
	reportPath := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(reportPath, []byte(report), 0600); err != nil {
		t.Fatalf("write report: %v", err)
	}
	binDir := t.TempDir()
	stub := "#!/bin/sh\ncat " + reportPath + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "ai-usagebar"), []byte(stub), 0700); err != nil {
		t.Fatalf("write ai-usagebar stub: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	cfg := `{"plans":{"openai-codex":{"enabled":true,"window_minutes":10080}}}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if got := reg.WindowMinutes("openai-codex"); got != registryMinutes {
		t.Fatalf("registry openai-codex window = %d, want %d (override)", got, registryMinutes)
	}
	plan, ok := reg.Get("openai-codex")
	if !ok || plan == nil {
		t.Fatalf("registry plan openai-codex not found")
	}

	ctx := context.Background()
	weeklyReset := mustParseTime(t, "2026-10-19T00:00:00Z")
	sessionReset := mustParseTime(t, "2026-10-16T18:30:00Z")

	// Production construction: NewDefaultProber(reg.WindowMinutes), as in
	// cmd/tokenbadger/quota.go, web.go and doctor.go. The registry window
	// (10080) must make the Weekly window the headline, as a full tuple.
	snap, err := NewDefaultProber(reg.WindowMinutes).Probe(ctx, plan)
	if err != nil {
		t.Fatalf("registry-resolver probe: %v", err)
	}
	if snap.Plan != "openai-codex" {
		t.Errorf("snapshot plan = %q, want openai-codex", snap.Plan)
	}
	if snap.UsedPercent != 4 || snap.WindowMinutes != registryMinutes || snap.ResetsIn != "WEEKLY-DETAIL resets in 6d 4h" {
		t.Errorf("registry headline = %v%%/%dm detail=%q, want 4%%/%dm Weekly detail",
			snap.UsedPercent, snap.WindowMinutes, snap.ResetsIn, registryMinutes)
	}
	if snap.ResetsAt == nil || !snap.ResetsAt.Equal(weeklyReset) {
		t.Errorf("registry headline resets_at = %v, want %v (Weekly)", snap.ResetsAt, weeklyReset)
	}
	if snap.HeadlineWindowRule != "configured" {
		t.Errorf("headline rule = %q, want configured", snap.HeadlineWindowRule)
	}
	if len(snap.Windows) != 2 {
		t.Errorf("expected 2 retained windows, got %d: %+v", len(snap.Windows), snap.Windows)
	}

	// Control through the same production constructor with a nil resolver
	// (built-in 300): the Session window must win instead, proving the
	// fixture really does select different headlines under the two windows.
	snap, err = NewDefaultProber(nil).Probe(ctx, plan)
	if err != nil {
		t.Fatalf("built-in probe: %v", err)
	}
	if snap.UsedPercent != 2 || snap.WindowMinutes != builtinMinutes || snap.ResetsIn != "SESSION-DETAIL resets in 4h 09m" {
		t.Errorf("built-in headline = %v%%/%dm detail=%q, want 2%%/%dm Session detail",
			snap.UsedPercent, snap.WindowMinutes, snap.ResetsIn, builtinMinutes)
	}
	if snap.ResetsAt == nil || !snap.ResetsAt.Equal(sessionReset) {
		t.Errorf("built-in headline resets_at = %v, want %v (Session)", snap.ResetsAt, sessionReset)
	}
}

// When the document reports only a longer window than the plan's configured
// window, selection falls back to the nearest reported window and records the
// rule so the fallback is auditable rather than implicit.
func TestHeadlineWindowFallbackRecordsNearestRule(t *testing.T) {
	// openai-codex's built-in window is 300 (5h); this document reports only the
	// 7d Weekly window.
	snap := parseSingleEntry(t, `{
		"id": "openai",
		"metrics": [
			{"label":"Weekly","percent":4,"value":"4%","reset_at":"2026-10-19T00:00:00Z","window_secs":604800}
		]
	}`)
	if snap.UsedPercent != 4 || snap.WindowMinutes != 10080 {
		t.Errorf("headline = %v%%/%dm, want 4%%/10080m (only reported window)", snap.UsedPercent, snap.WindowMinutes)
	}
	if snap.HeadlineWindowRule != "nearest" {
		t.Errorf("headline rule = %q, want nearest", snap.HeadlineWindowRule)
	}
}

// A single-window document is unchanged: its only window is the headline, the
// window is retained, and the reported fields are copied through exactly.
func TestHeadlineWindowSingleWindowUnchanged(t *testing.T) {
	snap := parseSingleEntry(t, `{
		"id": "openai",
		"metrics": [
			{"label":"Session","percent":2,"value":"2%","detail":"Resets in 4h 09m · 16% elapsed","window_secs":18000}
		]
	}`)
	if snap.UsedPercent != 2 || snap.WindowMinutes != 300 || snap.ResetsIn != "Resets in 4h 09m · 16% elapsed" {
		t.Errorf("headline = %v%%/%dm resets_in=%q, want 2%%/300m (Session)",
			snap.UsedPercent, snap.WindowMinutes, snap.ResetsIn)
	}
	if snap.ResetsAt != nil {
		t.Errorf("headline resets_at = %v, want nil", snap.ResetsAt)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Label != "Session" {
		t.Errorf("expected single retained Session window, got %+v", snap.Windows)
	}
	if snap.HeadlineWindowRule != "configured" {
		t.Errorf("headline rule = %q, want configured", snap.HeadlineWindowRule)
	}
}

// TestAIUsageBarMultiWindowNoCrossContamination is the strict field-purity
// proof over a multi-window fixture: unlike the earlier multi-window tests
// (where Session had no reset_at and Weekly had no detail, so a mixed tuple
// could still look plausible), BOTH windows here carry a deliberately
// distinguishable value in EVERY field. Any cross-window borrowing therefore
// changes an asserted value. The fixture uses the real ai-usagebar metrics[]
// shape (label/percent/value/headline/detail/window_secs/reset_at).
func TestAIUsageBarMultiWindowNoCrossContamination(t *testing.T) {
	const entry = `{
		"id": "openai",
		"name": "openai",
		"plan": "Pro",
		"metrics": [
			{"label":"Session","percent":17,"value":"17%","headline":"percent","detail":"SESSION-DETAIL resets in 1h 23m","window_secs":18000,"reset_at":"2026-10-16T18:30:00Z"},
			{"label":"Weekly","percent":73,"value":"73%","headline":"percent","detail":"WEEKLY-DETAIL resets in 6d 4h","window_secs":604800,"reset_at":"2027-01-04T00:00:00Z"}
		]
	}`
	sessionReset := mustParseTime(t, "2026-10-16T18:30:00Z")
	weeklyReset := mustParseTime(t, "2027-01-04T00:00:00Z")

	// wantWindow asserts one retained window is exactly the tuple read from a
	// single source entry: label, percent, window_minutes, resets_at, detail.
	wantWindow := func(t *testing.T, w QuotaWindow, label string, pct float64, mins int, reset time.Time, detail string) {
		t.Helper()
		if w.Label != label || w.UsedPercent != pct || w.WindowMinutes != mins || w.ResetsIn != detail {
			t.Errorf("window = %+v, want label=%q percent=%v window_minutes=%d detail=%q", w, label, pct, mins, detail)
		}
		if w.ResetsAt == nil || !w.ResetsAt.Equal(reset) {
			t.Errorf("window %q resets_at = %v, want %v", label, w.ResetsAt, reset)
		}
	}
	// wantHeadline asserts the headline fields are exactly one window's tuple.
	wantHeadline := func(t *testing.T, snap *QuotaSnapshot, pct float64, mins int, reset time.Time, detail string) {
		t.Helper()
		if snap.UsedPercent != pct || snap.WindowMinutes != mins || snap.ResetsIn != detail {
			t.Errorf("headline = %v%%/%dm detail=%q, want %v%%/%dm detail=%q",
				snap.UsedPercent, snap.WindowMinutes, snap.ResetsIn, pct, mins, detail)
		}
		if snap.ResetsAt == nil || !snap.ResetsAt.Equal(reset) {
			t.Errorf("headline resets_at = %v, want %v", snap.ResetsAt, reset)
		}
		if snap.HeadlineWindowRule != "configured" {
			t.Errorf("headline rule = %q, want configured", snap.HeadlineWindowRule)
		}
	}
	wantBothWindows := func(t *testing.T, snap *QuotaSnapshot) {
		t.Helper()
		if len(snap.Windows) != 2 {
			t.Fatalf("expected 2 retained windows, got %d: %+v", len(snap.Windows), snap.Windows)
		}
		wantWindow(t, snap.Windows[0], "Session", 17, 300, sessionReset, "SESSION-DETAIL resets in 1h 23m")
		wantWindow(t, snap.Windows[1], "Weekly", 73, 10080, weeklyReset, "WEEKLY-DETAIL resets in 6d 4h")
	}

	t.Run("session preferred headline is one intact tuple", func(t *testing.T) {
		snap := parseSingleEntryWithResolver(t, entry, func(string) int { return 300 })
		wantBothWindows(t, snap)
		wantHeadline(t, snap, 17, 300, sessionReset, "SESSION-DETAIL resets in 1h 23m")
	})

	t.Run("weekly preferred flips the whole tuple together", func(t *testing.T) {
		snap := parseSingleEntryWithResolver(t, entry, func(string) int { return 10080 })
		// Retained windows are unchanged by headline choice...
		wantBothWindows(t, snap)
		// ...and every headline field flips to Weekly together: no Session
		// percent with Weekly resets_at/detail (or any other partial flip).
		wantHeadline(t, snap, 73, 10080, weeklyReset, "WEEKLY-DETAIL resets in 6d 4h")
	})

	// Honest degradation: when the headline window lacks a field the other
	// window has, the headline field stays empty/nil. The parser copies only
	// the selected window's fields (parseEntryToSnapshot step 3) and never
	// borrows the sibling window's detail or reset_at.
	t.Run("headline window without detail does not borrow weekly detail", func(t *testing.T) {
		snap := parseSingleEntryWithResolver(t, `{
			"id": "openai",
			"metrics": [
				{"label":"Session","percent":17,"value":"17%","headline":"percent","window_secs":18000,"reset_at":"2026-10-16T18:30:00Z"},
				{"label":"Weekly","percent":73,"value":"73%","headline":"percent","detail":"WEEKLY-DETAIL resets in 6d 4h","window_secs":604800,"reset_at":"2027-01-04T00:00:00Z"}
			]
		}`, func(string) int { return 300 })
		if snap.UsedPercent != 17 || snap.WindowMinutes != 300 {
			t.Errorf("headline = %v%%/%dm, want 17%%/300m (Session)", snap.UsedPercent, snap.WindowMinutes)
		}
		if snap.ResetsIn != "" {
			t.Errorf("headline detail = %q, want empty (Session has none; must not borrow Weekly)", snap.ResetsIn)
		}
		if snap.ResetsAt == nil || !snap.ResetsAt.Equal(sessionReset) {
			t.Errorf("headline resets_at = %v, want Session %v", snap.ResetsAt, sessionReset)
		}
		if len(snap.Windows) != 2 || snap.Windows[0].ResetsIn != "" || snap.Windows[1].ResetsIn != "WEEKLY-DETAIL resets in 6d 4h" {
			t.Errorf("retained windows must keep detail with its own window: %+v", snap.Windows)
		}
	})

	t.Run("headline window without reset_at does not borrow weekly reset", func(t *testing.T) {
		snap := parseSingleEntryWithResolver(t, `{
			"id": "openai",
			"metrics": [
				{"label":"Session","percent":17,"value":"17%","headline":"percent","detail":"SESSION-DETAIL resets in 1h 23m","window_secs":18000},
				{"label":"Weekly","percent":73,"value":"73%","headline":"percent","detail":"WEEKLY-DETAIL resets in 6d 4h","window_secs":604800,"reset_at":"2027-01-04T00:00:00Z"}
			]
		}`, func(string) int { return 300 })
		if snap.ResetsAt != nil {
			t.Errorf("headline resets_at = %v, want nil (Session has none; must not borrow Weekly)", snap.ResetsAt)
		}
		if snap.UsedPercent != 17 || snap.WindowMinutes != 300 || snap.ResetsIn != "SESSION-DETAIL resets in 1h 23m" {
			t.Errorf("headline = %v%%/%dm detail=%q, want Session tuple with its own detail",
				snap.UsedPercent, snap.WindowMinutes, snap.ResetsIn)
		}
		if len(snap.Windows) != 2 || snap.Windows[1].ResetsAt == nil || !snap.Windows[1].ResetsAt.Equal(weeklyReset) {
			t.Errorf("Weekly reset must stay on the Weekly window: %+v", snap.Windows)
		}
	})
}
