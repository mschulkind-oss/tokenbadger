package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

func TestAuditP2S2_PrepareWebRuntimeContextCancelledOnCleanup(t *testing.T) {
	_, opts, cleanup, code := prepareWebRuntime([]string{"--demo"}, &bytes.Buffer{})
	if code >= 0 {
		t.Fatalf("prepareWebRuntime returned exit code %d, want -1", code)
	}
	if opts.Context == nil {
		t.Fatal("opts.Context is nil")
	}
	select {
	case <-opts.Context.Done():
		t.Fatal("opts.Context already cancelled before cleanup")
	default:
	}
	cleanup()
	select {
	case <-opts.Context.Done():
	default:
		t.Fatal("opts.Context not cancelled after cleanup")
	}
}

func TestAuditP2S2_AgentLinkCLICommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	h := NewWebHandler(WebServerOptions{DemoMode: true, Port: 8080})
	endpoints := []string{
		"/api/v1/quota/edges",
		"/api/v1/quota/correlate",
		"/api/v1/quota/analysis",
		"/api/v1/quota/cache-lifetimes",
		"/api/v1/quota/sources",
	}
	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+ep, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", ep, rec.Code, rec.Body.String())
		}
		var env serve.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s decode: %v", ep, err)
		}
		if env.AgentLink == nil || env.AgentLink.CLI == "" {
			t.Fatalf("%s missing agent_link.cli", ep)
		}
		fields := strings.Fields(env.AgentLink.CLI)
		if len(fields) < 2 || fields[0] != "tokenbadger" {
			t.Fatalf("%s unexpected CLI %q", ep, env.AgentLink.CLI)
		}
		// Verify the emitted CLI command + flags are actually accepted by the binary's dispatchers.
		var out, diag bytes.Buffer
		switch fields[1] {
		case "quota":
			subArgs := fields[2:]
			if subArgs[0] == "cache-lifetime" {
				subArgs = append(subArgs, "--help")
			}
			code := runQuota(subArgs, &out, &diag)
			if code != 0 {
				t.Fatalf("%s CLI %q failed (code=%d): %s", ep, env.AgentLink.CLI, code, diag.String())
			}
		case "sources":
			// Pass --no-default-homes and a temp --home so the test doesn't scan host directories or exit 2 on empty homes.
			code := runRequests(append(fields[2:], "--no-default-homes", "--home", t.TempDir()), &out, &diag, true)
			if code != 0 {
				t.Fatalf("%s CLI %q failed (code=%d): %s", ep, env.AgentLink.CLI, code, diag.String())
			}
		default:
			t.Fatalf("%s unexpected subcommand %q in %q", ep, fields[1], env.AgentLink.CLI)
		}
	}
}

func TestAuditP2S2_CoordinationAndSessionURLEscaping(t *testing.T) {
	scope := uistate.Scope{Range: uistate.Range24h}
	if ep := coordinationEndpoint(scope, time.Time{}, time.Time{}, "", CoordinationViewAll, ""); ep != "" {
		t.Fatalf("CoordinationViewAll endpoint = %q, want empty", ep)
	}
	lanesEP := coordinationEndpoint(scope, time.Time{}, time.Time{}, "", CoordinationViewLanes, "run/with spaces")
	if !strings.Contains(lanesEP, "/api/v1/coordination/runs/run%2Fwith%20spaces/lanes") {
		t.Fatalf("lanes endpoint not escaped: %q", lanesEP)
	}
	sessEP := sessionDetailEndpoint(scope, time.Time{}, time.Time{}, "", "sess/with spaces", "")
	if !strings.Contains(sessEP, "/api/v1/sessions/sess%2Fwith%20spaces") {
		t.Fatalf("session endpoint not escaped: %q", sessEP)
	}
}

func TestAuditP2S2_CostCLIRepoAndZeroTimeGuards(t *testing.T) {
	scope := uistate.Scope{Projects: []string{"alpha", "beta"}}
	cli := costCLI(scope, time.Time{}, time.Time{}, "")
	if !strings.Contains(cli, "--repo alpha,beta") {
		t.Fatalf("costCLI missing --repo: %q", cli)
	}
	for _, s := range []string{
		cli,
		costEndpoint(scope, time.Time{}, time.Time{}, ""),
		briefCLI(scope, time.Time{}, time.Time{}, ""),
		modelsCLI(scope, time.Time{}, time.Time{}, "", "", ""),
	} {
		if strings.Contains(s, "0001-01-01") {
			t.Fatalf("zero time leaked into %q", s)
		}
	}
}

type auditStubProber struct {
	fn func(ctx context.Context, p *quota.Plan) (*quota.QuotaSnapshot, error)
}

func (s auditStubProber) Probe(ctx context.Context, p *quota.Plan) (*quota.QuotaSnapshot, error) {
	return s.fn(ctx, p)
}

func TestAuditP2S2_QuotaStatusNilSnapshotAndUTCAndNormalize(t *testing.T) {
	reg, dir := livenessTestRegistry(t)

	// 1. (nil, nil) from prober with no cached fallback must not panic.
	var out, diag bytes.Buffer
	code := runQuotaStatus([]string{"--plan", "anthropic-claude"}, &out, &diag, reg, auditStubProber{
		fn: func(context.Context, *quota.Plan) (*quota.QuotaSnapshot, error) {
			return nil, nil
		},
	})
	if code != 0 {
		t.Fatalf("runQuotaStatus((nil,nil)) code = %d, diag=%s", code, diag.String())
	}
	if !strings.Contains(out.String(), "unknown") {
		t.Fatalf("expected unknown output on (nil,nil), got %q", out.String())
	}

	// 2. Non-UTC ResetsAt must be formatted as UTC when ResetsIn is empty.
	est := time.FixedZone("EST", -5*3600)
	resetsEST := time.Date(2026, 12, 30, 10, 0, 0, 0, est) // 15:00:00 UTC
	out.Reset()
	diag.Reset()
	code = runQuotaStatus([]string{"--plan", "anthropic-claude"}, &out, &diag, reg, auditStubProber{
		fn: func(_ context.Context, p *quota.Plan) (*quota.QuotaSnapshot, error) {
			return &quota.QuotaSnapshot{
				Plan:          p.ID,
				UsedPercent:   42,
				WindowMinutes: 300,
				ResetsAt:      &resetsEST,
				Timestamp:     time.Now().UTC(),
				Source:        "stub",
			}, nil
		},
	})
	if code != 0 {
		t.Fatalf("runQuotaStatus(EST) code = %d, diag=%s", code, diag.String())
	}
	if !strings.Contains(out.String(), "15:00:00 UTC") {
		t.Fatalf("expected 15:00:00 UTC in output, got %q", out.String())
	}

	// 3. Cached fallback with expired snapshot under canonical plan ID normalizes to 0%.
	past := time.Now().UTC().Add(-1 * time.Hour)
	state := &quota.TrackerState{
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			canonicalExportPlanID(&quota.Plan{ID: "anthropic-claude"}): {
				Plan:          "anthropic-claude",
				UsedPercent:   100,
				WindowMinutes: 300,
				ResetsAt:      &past,
				ResetsIn:      "expired",
				Timestamp:     time.Now().UTC().Add(-2 * time.Hour),
				Source:        "cached-stub",
				Windows: []quota.QuotaWindow{
					{Label: "5h", UsedPercent: 100, WindowMinutes: 300, ResetsAt: &past, ResetsIn: "expired"},
				},
			},
		},
	}
	stateBytes, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), stateBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diag.Reset()
	code = runQuotaStatus([]string{"--plan", "anthropic-claude", "--json"}, &out, &diag, reg, auditStubProber{
		fn: func(context.Context, *quota.Plan) (*quota.QuotaSnapshot, error) {
			return nil, errors.New("probe failed")
		},
	})
	if code != 0 {
		t.Fatalf("runQuotaStatus(cached) code = %d, diag=%s", code, diag.String())
	}
	var parsed []struct {
		Snapshot *quota.QuotaSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out.String())
	}
	if len(parsed) != 1 || parsed[0].Snapshot == nil || parsed[0].Snapshot.UsedPercent != 0 {
		t.Fatalf("expected normalized 0%% cached snapshot, got %+v", parsed)
	}
}

func TestAuditP2S2_BuildCurrentQuotaResponse_ExpiredAndNilResetsAt(t *testing.T) {
	dir := t.TempDir()
	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	past := now.Add(-30 * time.Minute)
	state := &quota.TrackerState{
		Updated: now.Add(-time.Hour),
		LastSnapshots: map[string]*quota.QuotaSnapshot{
			"openai-codex": {
				Plan:          "openai-codex",
				UsedPercent:   100,
				WindowMinutes: 300,
				ResetsAt:      &past,
				Timestamp:     now.Add(-time.Hour),
				Source:        "test",
			},
		},
	}
	stateData, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reg.DurableDir(), "quota_state.json"), stateData, 0644); err != nil {
		t.Fatal(err)
	}

	resp := buildCurrentQuotaResponseAt(reg, now)
	var found bool
	for _, p := range resp.Plans {
		if p.ID == "openai-codex" {
			found = true
			if p.UsedPercent != 0 {
				t.Fatalf("expired cached snapshot UsedPercent = %.1f, want 0", p.UsedPercent)
			}
			if p.Pacing != nil {
				t.Fatalf("expected Pacing nil when ResetsAt cleared, got %+v", p.Pacing)
			}
		}
	}
	if !found {
		t.Fatal("openai-codex plan not found in response")
	}
}

func TestAuditP2S2_QuotaEdgesAndAnalysisValidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	reg, _ := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	edgesPath := filepath.Join(reg.DurableDir(), "quota_edges.jsonl")
	if err := os.MkdirAll(filepath.Dir(edgesPath), 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{Plan: "test-plan", StartTime: now.Add(-2 * time.Hour), EndTime: now.Add(-time.Hour), DeltaPercent: 5, WindowRoll: true},
		{Plan: "test-plan", StartTime: now.Add(-30 * time.Minute), EndTime: now, DeltaPercent: 5},
	}
	var buf bytes.Buffer
	for _, e := range edges {
		b, _ := json.Marshal(e)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(edgesPath, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	resp, err := buildEdgesResponse(edgesPath, "", "multi_step", time.Time{}, 50, edgeAttributionLookup{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Edges) != 1 {
		t.Fatalf("multi_step returned %d edges, want 1 (excluding WindowRoll)", len(resp.Edges))
	}

	h := NewWebHandler(WebServerOptions{Registry: reg, Port: 8080})
	for _, bad := range []string{
		"/api/v1/quota/edges?limit=abc",
		"/api/v1/quota/edges?since=bad",
		"/api/v1/quota/edges?step_type=bogus",
		"/api/v1/quota/analysis?until=bad",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s returned %d, want 400", bad, rec.Code)
		}
	}

	// until without since should succeed and filter
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/quota/analysis?plan=test-plan&until="+now.Add(-45*time.Minute).Format(time.RFC3339), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("analysis with until only returned %d: %s", rec.Code, rec.Body.String())
	}
	var env serve.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Matched != 1 {
		t.Fatalf("analysis with until only matched %d edges, want 1", env.Matched)
	}
}

func TestAuditP2S2_PerformanceUnsupportedFlagsAndWireSection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TOKENBADGER_CONFIG", filepath.Join(t.TempDir(), "config.json"))

	for _, args := range [][]string{
		{"--section", "wire", "--repo", "foo", "--no-default-homes"},
		{"--section", "breakdown", "--model", "bar", "--no-default-homes"},
		{"--section", "cold-cache", "--model", "bar", "--no-default-homes"},
	} {
		var out, diag bytes.Buffer
		if code := runPerformance(args, &out, &diag); code != 1 {
			t.Fatalf("runPerformance(%v) = %d, want 1", args, code)
		}
	}

	var out, diag bytes.Buffer
	if code := runPerformance([]string{"--section", "wire", "--no-default-homes"}, &out, &diag); code != 0 {
		t.Fatalf("runPerformance(wire) = %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), `"wire"`) {
		t.Fatalf("expected wire field in JSON output, got: %s", out.String())
	}
}

func TestAuditP2S2_ProjectsCLIParityAndTagStoreDegradation(t *testing.T) {
	origScan := projectsScan
	projectsScan = func(local.Options) local.Result {
		return local.Result{}
	}
	defer func() { projectsScan = origScan }()

	badTags := t.TempDir()

	h := NewWebHandler(WebServerOptions{
		DemoMode: true,
		Port:     8080,
		TagsPath: badTags,
	})
	for _, ep := range []string{"/api/v1/projects/summary", "/api/v1/costs/price"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s with corrupt tag store and no tag filter returned %d: %s", ep, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "tag_store_unreadable") {
			t.Fatalf("%s missing tag_store_unreadable warning: %s", ep, rec.Body.String())
		}
	}

	// With --since and --as-of, runProjects sets RangeCustom.
	var out, diag bytes.Buffer
	code := runProjects([]string{"--since", "2026-12-29T00:00:00Z", "--as-of", "2026-12-30T00:00:00Z", "--no-default-homes"}, &out, &diag)
	if code != 0 {
		t.Fatalf("runProjects failed (%d): %s", code, diag.String())
	}
	var env serve.Envelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Scope.Range != uistate.RangeCustom {
		t.Fatalf("env.Scope.Range = %q, want %q", env.Scope.Range, uistate.RangeCustom)
	}
}

func TestAuditP2S2_EdgeAttributionNoImplicitFallback(t *testing.T) {
	durDir := t.TempDir()
	t.Setenv("YOLO_DURABLE_DIR", durDir)
	fallbackFile := filepath.Join(durDir, config.DefaultEdgeAttributionFile)
	if err := os.WriteFile(fallbackFile, []byte(`{"edges":{"e1":{"tokens":{"total_tokens":42}}}}`), 0644); err != nil {
		t.Fatal(err)
	}

	lookup := loadEdgeAttributionLookup(filepath.Join(t.TempDir(), "missing.json"))
	if len(lookup.entries) != 0 {
		t.Fatalf("expected empty lookup when explicit path is missing, got %d entries", len(lookup.entries))
	}
}

func TestAuditP2S2_DoctorCountLinesAndScannerErr(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "lines.txt")
	var b bytes.Buffer
	for i := 0; i < 5000; i++ {
		b.WriteString("0123456789abcdef\n")
	}
	if err := os.WriteFile(bigPath, b.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if got := countLines(bigPath); got != 5000 {
		t.Fatalf("countLines = %d, want 5000", got)
	}

	// Overlong line (>1MB) in quota_edges.jsonl must return an error.
	edgesPath := filepath.Join(dir, "quota_edges.jsonl")
	overlong := strings.Repeat("a", 1024*1024+10) + "\n"
	if err := os.WriteFile(edgesPath, []byte(overlong), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readEdgeLog(edgesPath); err == nil {
		t.Fatal("expected readEdgeLog error on >1MB line")
	}

	// Overlong line in quota_probe_debug.jsonl must fail checkQuotaGaps.
	if err := os.WriteFile(filepath.Join(dir, "quota_probe_debug.jsonl"), []byte(overlong), 0644); err != nil {
		t.Fatal(err)
	}
	res := checkQuotaGaps(dir)
	if res.RawCode != StatusFail {
		t.Fatalf("checkQuotaGaps status = %v, want StatusFail", res.RawCode)
	}
}

func TestAuditP2S2_ResolvePathsReportCorruptProfile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad_profile.json")
	if err := os.WriteFile(p, []byte("{corrupt"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePathsReport("", "", p); err == nil {
		t.Fatal("expected error for corrupt profile")
	}
}

func TestAuditP2S2_ReadOnlyHelpAndExplicitPathNoConfigWrite(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "nonexistent", "nested")
	cfgPath := filepath.Join(cfgDir, "config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	var out, diag bytes.Buffer
	if code := runConfig([]string{"--help"}, &out, &diag); code != 0 {
		t.Fatalf("config --help = %d: %s", code, diag.String())
	}
	if code := runConfig([]string{"path"}, &out, &diag); code != 0 {
		t.Fatalf("config path = %d: %s", code, diag.String())
	}
	if code := runQuota([]string{"--help"}, &out, &diag); code != 0 {
		t.Fatalf("quota --help = %d: %s", code, diag.String())
	}
	if code := runQuota([]string{"metamuse"}, &out, &diag); code != 0 {
		t.Fatalf("quota metamuse = %d: %s", code, diag.String())
	}
	gotPath, err := tagsCLIPath("/tmp/explicit-tags.jsonl")
	if err != nil || gotPath != "/tmp/explicit-tags.jsonl" {
		t.Fatalf("tagsCLIPath = (%q, %v)", gotPath, err)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("config file %s should not have been created", cfgPath)
	}
}

func TestAuditP2S2_OpenRouterFetchBothFailExit1(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	var out, diag bytes.Buffer
	code := runOpenRouterFetch(nil, &out, &diag, provider.Reader{
		OpenRouterURL: srv.URL,
		Client:        srv.Client(),
		Lookup: func(k string) string {
			if k == "OPENROUTER_API_KEY" {
				return "bad-key"
			}
			return ""
		},
	})
	if code != 1 {
		t.Fatalf("runOpenRouterFetchWith = %d, want 1", code)
	}
}

func TestAuditP2S2_QuotaResetsValidation(t *testing.T) {
	if _, err := parseResetSince("-24h", time.Now()); err == nil {
		t.Fatal("expected error for negative duration")
	}
	if _, err := parseResetSince("0s", time.Now()); err == nil {
		t.Fatal("expected error for zero duration")
	}
	var out, diag bytes.Buffer
	if code := runQuotaResets([]string{"--help"}, &out, &diag, t.TempDir()); code != 0 {
		t.Fatalf("quota resets --help = %d, want 0", code)
	}
	if code := runQuotaResets([]string{"extra"}, &out, &diag, t.TempDir()); code != 1 {
		t.Fatalf("quota resets extra arg = %d, want 1", code)
	}
}
