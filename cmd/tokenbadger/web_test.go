package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	"github.com/mschulkind-oss/tokenbadger/internal/server"
	webassets "github.com/mschulkind-oss/tokenbadger/web"
)

func setupTestWebHandler(t *testing.T) http.Handler {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)), 0644)
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("failed to create test registry: %v", err)
	}

	now := time.Now().UTC()
	codexResetsAt := now.Add(4 * time.Hour)
	metamuseResetsAt := now.Add(3 * time.Hour)
	mockProber := &quota.MockProber{
		Snapshots: map[string]*quota.QuotaSnapshot{
			"openai-codex": {
				Plan:          "openai-codex",
				Timestamp:     now,
				UsedPercent:   18.5,
				PlanType:      "pro",
				WindowMinutes: 300,
				ResetsIn:      "3d 14h",
				ResetsAt:      &codexResetsAt,
				Source:        "mock-ai-usagebar",
			},
			"metamuse-coder": {
				Plan:          "metamuse-coder",
				Timestamp:     now,
				UsedPercent:   34.0,
				PlanType:      "mimo-coder",
				WindowMinutes: 300,
				ResetsIn:      "4d 08h",
				ResetsAt:      &metamuseResetsAt,
				Source:        "mock-metamuse",
			},
		},
	}

	tracker, _ := quota.NewTracker(reg, mockProber)
	_, _ = tracker.Tick(context.Background())

	return NewWebHandler(WebServerOptions{
		Host:         "127.0.0.1",
		Port:         8080,
		Registry:     reg,
		Observations: []local.Observation{},
	})
}

func TestStaticFilesServing(t *testing.T) {
	// Default web.Assets() serves index.html when built or 503 guidance when unbuilt.
	handler := setupTestWebHandler(t)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if _, err := webassets.Assets().Open("index.html"); err == nil {
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / returned status %d; expected 200", rec.Code)
		}
	} else {
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Frontend not built") {
			t.Fatalf("GET / unbuilt status=%d body=%q; expected 503 with Vite guidance", rec.Code, rec.Body.String())
		}
	}

	// Custom Assets fs.FS is served through server.Handler with SPA fallback and dotfile rejection.
	spaHandler := NewWebHandler(WebServerOptions{
		Host: "127.0.0.1",
		Port: 8310,
		Assets: fstest.MapFS{
			"index.html": {Data: []byte("<!doctype html><html><body>tokenbadger-spa</body></html>")},
			"app.js":     {Data: []byte("console.log('ok');")},
		},
	})
	recRoot := httptest.NewRecorder()
	spaHandler.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/", nil))
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "tokenbadger-spa") {
		t.Fatalf("GET / status=%d body=%q", recRoot.Code, recRoot.Body.String())
	}

	recJS := httptest.NewRecorder()
	spaHandler.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/app.js", nil))
	if recJS.Code != http.StatusOK || !strings.Contains(recJS.Body.String(), "console.log('ok')") {
		t.Fatalf("GET /app.js status=%d body=%q", recJS.Code, recJS.Body.String())
	}

	recDot := httptest.NewRecorder()
	spaHandler.ServeHTTP(recDot, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/.env", nil))
	if recDot.Code != http.StatusNotFound {
		t.Fatalf("GET /.env status=%d; expected 404", recDot.Code)
	}
}

func TestSecurityHeadersAndMethods(t *testing.T) {
	handler := setupTestWebHandler(t)

	// Test Security Headers on GET
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("expected X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("expected X-Frame-Options: DENY")
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("expected frame-ancestors 'none' in CSP, got: %q", csp)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("expected Cache-Control: no-store")
	}

	// Test rejecting POST method (405 Method Not Allowed)
	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/quota/current", strings.NewReader(`{}`))
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST request returned status %d; expected 405 Method Not Allowed", postRec.Code)
	}

	// Test rejecting DELETE method (405 Method Not Allowed)
	delReq := httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:8080/healthz", nil)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE request returned status %d; expected 405 Method Not Allowed", delRec.Code)
	}

	// Test rejecting foreign Host (403 host-denied)
	hostReq := httptest.NewRequest(http.MethodGet, "http://evil.example:8080/healthz", nil)
	hostRec := httptest.NewRecorder()
	handler.ServeHTTP(hostRec, hostReq)
	if hostRec.Code != http.StatusForbidden {
		t.Fatalf("foreign Host returned status %d; expected 403", hostRec.Code)
	}
}

func TestHealthzEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status %d; expected 200", rec.Code)
	}

	var obj struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &obj); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if obj.Status != "ok" {
		t.Fatalf("expected status 'ok', got %q", obj.Status)
	}
}

func TestSystemDoctorEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/system/doctor", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/doctor status %d; expected 200", rec.Code)
	}

	var rep DoctorReport
	decodeData(t, rec.Body.Bytes(), &rep)
	if len(rep.Checks) == 0 {
		t.Fatalf("expected doctor checks in report")
	}
	if rep.Passed == 0 && rep.Warnings == 0 && rep.Failed == 0 {
		t.Fatalf("expected non-empty check tally")
	}
}

func TestCurrentQuotaEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/quota/current", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/current status %d; expected 200", rec.Code)
	}

	var resp CurrentQuotaResponse
	decodeData(t, rec.Body.Bytes(), &resp)
	if len(resp.Plans) == 0 {
		t.Fatalf("expected active plans returned")
	}

	foundCodex := false
	for _, p := range resp.Plans {
		if p.ID == "openai-codex" {
			foundCodex = true
			if p.UsedPercent != 18.5 {
				t.Fatalf("expected 18.5%% used, got %f", p.UsedPercent)
			}
			if p.Pacing == nil {
				t.Fatalf("expected pacing calculated for openai-codex")
			}
		}
	}
	if !foundCodex {
		t.Fatalf("openai-codex not found in current plans")
	}

	// Repeat call reads the same cached quota_state.json snapshot.
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second call status %d; expected 200", rec2.Code)
	}
	var resp2 CurrentQuotaResponse
	decodeData(t, rec2.Body.Bytes(), &resp2)
	if len(resp2.Plans) != len(resp.Plans) {
		t.Fatalf("second call plans=%d, want %d", len(resp2.Plans), len(resp.Plans))
	}
	if (resp.StateUpdated == nil) != (resp2.StateUpdated == nil) ||
		(resp.StateUpdated != nil && *resp.StateUpdated != *resp2.StateUpdated) {
		t.Fatalf("second call StateUpdated=%v, want %v", resp2.StateUpdated, resp.StateUpdated)
	}
}

func TestEdgesEndpoint(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)), 0644)
	reg, _ := quota.NewRegistry(cfgPath)

	// A real reading carries its window identity; a bare percent is a no-reading
	// (quota.IsQuotaReading) and would never reach the edge log.
	reset := time.Now().UTC().Add(48 * time.Hour)
	codexReading := func(pct float64) *quota.QuotaSnapshot {
		return &quota.QuotaSnapshot{Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: pct, ResetsAt: &reset}
	}
	mockProber := &quota.MockProber{
		Snapshots: map[string]*quota.QuotaSnapshot{
			"openai-codex": codexReading(30.0),
		},
	}
	tracker, _ := quota.NewTracker(reg, mockProber)
	tracker.Tick(context.Background())

	// Step 1: 30% -> 31% (1% single step)
	mockProber.Snapshots["openai-codex"] = codexReading(31.0)
	tracker.Tick(context.Background())

	// Step 2: 31% -> 35% (multi step)
	mockProber.Snapshots["openai-codex"] = codexReading(35.0)
	tracker.Tick(context.Background())

	handler := NewWebHandler(WebServerOptions{
		Registry: reg,
	})

	// Test All Edges
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/quota/edges?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/edges status %d; expected 200", rec.Code)
	}

	var resp EdgesResponse
	decodeData(t, rec.Body.Bytes(), &resp)
	if resp.TotalEdges != 2 {
		t.Fatalf("expected 2 edges, got %d", resp.TotalEdges)
	}

	// Test filter by step_type=single_step
	reqSingle := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/quota/edges?step_type=single_step", nil)
	recSingle := httptest.NewRecorder()
	handler.ServeHTTP(recSingle, reqSingle)

	var respSingle EdgesResponse
	decodeData(t, recSingle.Body.Bytes(), &respSingle)
	if respSingle.FilteredCount != 1 {
		t.Fatalf("expected 1 single_step edge, got %d", respSingle.FilteredCount)
	}
	if respSingle.Edges[0].StepClassification != "calibrated_single_step" {
		t.Fatalf("expected calibrated_single_step, got %q", respSingle.Edges[0].StepClassification)
	}
}

// ITEM97/m5: the edges response must carry gap_recovery on the wire. The
// browser badges the row and drops it from its consumed-% walk off this field,
// so deleting the emission has to fail a Go test, not only the JS fixture that
// fabricates the field client-side.
func TestEdgesEndpointCarriesGapRecovery(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)), 0644)
	reg, _ := quota.NewRegistry(cfgPath)

	now := time.Now()
	edges := []quota.EdgeRecord{
		{Plan: "metamuse-coder", EdgeID: "edge-metamuse-coder-gap", FromPercent: 0, ToPercent: 99,
			DeltaPercent: 99, GapRecovery: true, GapSecs: 154605,
			StartTime: now.Add(-2 * time.Hour), EndTime: now, DurationSecs: 154605},
	}
	var buf bytes.Buffer
	for _, e := range edges {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal edge: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "quota_edges.jsonl"), buf.Bytes(), 0600); err != nil {
		t.Fatalf("write edges: %v", err)
	}

	handler := NewWebHandler(WebServerOptions{Registry: reg})

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/quota/edges", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d; expected 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"gap_recovery":true`) {
		t.Errorf("edges response lost the gap_recovery flag the browser badges on: %s", rec.Body.String())
	}
	var resp EdgesResponse
	decodeData(t, rec.Body.Bytes(), &resp)
	if len(resp.Edges) != 1 || !resp.Edges[0].GapRecovery {
		t.Fatalf("decoded edges = %+v, want one gap_recovery edge", resp.Edges)
	}
}

// ITEM35: the single_step filter selects genuine calibrated steps only. A
// +1.0% window switch or roll is a redefinition (step_classification
// window_switch/window_roll), so it must not be returned under single_step
// even when its delta lands within the 1% tolerance; the genuine +1.0% burn
// still is. This is the same shared non-consumption notion as the rollup count.
func TestEdgesEndpointSingleStepFilterExcludesBoundaries(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)), 0644)
	reg, _ := quota.NewRegistry(cfgPath)

	now := time.Now()
	edges := []quota.EdgeRecord{
		{Plan: "openai-codex", FromPercent: 40, ToPercent: 41, DeltaPercent: 1.0,
			StartTime: now.Add(-30 * time.Second), EndTime: now, DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 30, ToPercent: 31, DeltaPercent: 1.0, WindowSwitch: true,
			HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: "configured",
			StartTime: now, EndTime: now.Add(30 * time.Second), DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 70, ToPercent: 71, DeltaPercent: 1.0, WindowRoll: true,
			StartTime: now.Add(30 * time.Second), EndTime: now.Add(60 * time.Second), DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 60, ToPercent: 10, DeltaPercent: -50.0, IsReset: true,
			StartTime: now.Add(60 * time.Second), EndTime: now.Add(90 * time.Second), DurationSecs: 30},
	}
	var buf bytes.Buffer
	for _, e := range edges {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal edge: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "quota_edges.jsonl"), buf.Bytes(), 0600); err != nil {
		t.Fatalf("write edges: %v", err)
	}

	handler := NewWebHandler(WebServerOptions{Registry: reg})

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/quota/edges?step_type=single_step", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d; expected 200", rec.Code)
	}
	var resp EdgesResponse
	decodeData(t, rec.Body.Bytes(), &resp)
	if resp.FilteredCount != 1 {
		t.Fatalf("single_step filter returned %d edges, want 1 (switch/roll excluded, genuine kept); edges=%+v", resp.FilteredCount, resp.Edges)
	}
	if len(resp.Edges) != 1 || resp.Edges[0].StepClassification != "calibrated_single_step" {
		t.Fatalf("single_step filter kept a boundary edge: %+v", resp.Edges)
	}
}

func TestCorrelateEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/quota/correlate", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/correlate status %d; expected 200", rec.Code)
	}

	var rep derive.EmpiricalReport
	decodeData(t, rec.Body.Bytes(), &rep)

	if rep.ExchangeMultipliers.AstraToSolRatio <= 0 {
		t.Fatalf("expected positive astra_to_sol_ratio")
	}
	if rep.ExchangeMultipliers.SolToLunaRatio <= 0 {
		t.Fatalf("expected positive sol_to_luna_ratio")
	}
	if !strings.Contains(rep.ExchangeMultipliers.Interpretation, "Astra token") {
		t.Fatalf("expected interpretation string in exchange multipliers")
	}
}

func TestMainUsageHelpIncludesWeb(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{}, &out, &diag, provider.Reader{})
	if code != 1 {
		t.Fatalf("expected exit code 1 on empty args")
	}
	if !strings.Contains(diag.String(), "web") {
		t.Fatalf("expected usage line to include 'web', got: %s", diag.String())
	}
}

func TestQuotaAnalysisEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/quota/analysis?plan=metamuse-coder", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/analysis status %d; expected 200", rec.Code)
	}

	var rep derive.PlanRegressionReport
	decodeData(t, rec.Body.Bytes(), &rep)

	if rep.Plan != "metamuse-coder" {
		t.Errorf("expected plan metamuse-coder, got %q", rep.Plan)
	}
	if rep.Status != "prior_guess" {
		t.Errorf("expected status prior_guess with 0 test edges, got %q", rep.Status)
	}
	if len(rep.BurnRates) == 0 {
		t.Fatalf("expected burn rates in analysis report")
	}
}

func TestQuotaCacheLifetimesEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/quota/cache-lifetimes?vendor=meta", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/cache-lifetimes status %d; expected 200", rec.Code)
	}

	var summary derive.CacheLifetimeSummary
	decodeData(t, rec.Body.Bytes(), &summary)

	if summary.Vendor != "meta" {
		t.Errorf("expected vendor meta, got %q", summary.Vendor)
	}
	if len(summary.Bins) != len(derive.DefaultCacheBins()) {
		t.Errorf("expected %d bins, got %d", len(derive.DefaultCacheBins()), len(summary.Bins))
	}
}

func TestInferenceSourcesEndpoint(t *testing.T) {
	cost := "0.02"
	in := int64(1000)
	out := int64(200)
	cr := int64(3000)
	obs := []local.Observation{{
		ID:        "turn-src-1",
		Session:   "session-src-1",
		Time:      time.Now().UTC(),
		Repo:      "projects/sysadmin",
		Agent:     "worker",
		Provider:  "anthropic",
		Model:     "claude-3-7-sonnet",
		ActualUSD: &cost,
		Tokens: local.Tokens{
			Input:     local.Token{Value: &in},
			Output:    local.Token{Value: &out},
			CacheRead: local.Token{Value: &cr},
		},
	}}

	handler := NewWebHandler(WebServerOptions{
		Observations: obs,
	})

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/quota/sources", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("quota/sources status %d; expected 200", rec.Code)
	}

	var sourcesResp InferenceSourcesResponse
	decodeData(t, rec.Body.Bytes(), &sourcesResp)

	if sourcesResp.TotalSources == 0 {
		t.Fatalf("expected non-zero sources")
	}

	foundAnthropic := false
	for _, s := range sourcesResp.Sources {
		if s.Vendor == "anthropic" || s.ID == "anthropic" {
			foundAnthropic = true
			if s.TotalTurns != 1 {
				t.Errorf("expected 1 turn for anthropic, got %d", s.TotalTurns)
			}
		}
	}
	if !foundAnthropic {
		t.Errorf("expected anthropic source to be found in historical sources")
	}
}

func TestWebBindDefaultsOverridesAndNonLoopbackGuard(t *testing.T) {
	// Missing config.json: defaults to 127.0.0.1:8310 and does not write config.json.
	cfgDir := t.TempDir()
	missingCfg := filepath.Join(cfgDir, "missing-config.json")
	host, port, _ := resolveWebBindDefaults(missingCfg)
	if host != "127.0.0.1" || port != 8310 {
		t.Fatalf("missing config defaults = %s:%d, want 127.0.0.1:8310", host, port)
	}
	if _, err := os.Stat(missingCfg); !os.IsNotExist(err) {
		t.Fatalf("resolveWebBindDefaults created %s", missingCfg)
	}

	// NewWebHandler in live mode must also not write TOKENBADGER_CONFIG.
	liveMissingCfg := filepath.Join(cfgDir, "live-never-created.json")
	t.Setenv("TOKENBADGER_CONFIG", liveMissingCfg)
	_ = NewWebHandler(WebServerOptions{
		Host:        "127.0.0.1",
		Port:        8310,
		ActivityHub: server.NewHub(activity.Empty(time.Now().UTC())),
	})
	if _, err := os.Stat(liveMissingCfg); !os.IsNotExist(err) {
		t.Fatalf("live NewWebHandler created %s", liveMissingCfg)
	}

	// Config without explicit web.port still defaults to 8310.
	noPortCfg := filepath.Join(cfgDir, "no-port.json")
	if err := os.WriteFile(noPortCfg, []byte(`{"openrouter":{"auto_sync":true}}`), 0644); err != nil {
		t.Fatal(err)
	}
	host, port, _ = resolveWebBindDefaults(noPortCfg)
	if host != "127.0.0.1" || port != 8310 {
		t.Fatalf("no-port config defaults = %s:%d, want 127.0.0.1:8310", host, port)
	}

	// Explicit userCfg.Web.Port (e.g. 8080) is honored.
	explicitCfg := filepath.Join(cfgDir, "explicit.json")
	if err := os.WriteFile(explicitCfg, []byte(`{"web":{"port":8080,"host":"127.0.0.1"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	host, port, _ = resolveWebBindDefaults(explicitCfg)
	if host != "127.0.0.1" || port != 8080 {
		t.Fatalf("explicit config = %s:%d, want 127.0.0.1:8080", host, port)
	}

	// Non-loopback bind requires --allow-non-loopback.
	if _, err := parseWebOptions([]string{"--listen", "0.0.0.0:8310"}, "127.0.0.1", 8310, &bytes.Buffer{}); err == nil {
		t.Fatalf("expected non-loopback bind without --allow-non-loopback to fail")
	}
	o, err := parseWebOptions([]string{"--listen", "0.0.0.0:8310", "--allow-non-loopback"}, "127.0.0.1", 8310, &bytes.Buffer{})
	if err != nil || o.host != "0.0.0.0" || o.port != 8310 || !o.allowNonLoopback {
		t.Fatalf("non-loopback with flag = %+v, err=%v", o, err)
	}

	// --offline, --snapshot, --ledger (both single-dash and double-dash) all force offline mode.
	for _, args := range [][]string{
		{"--offline"},
		{"-offline"},
		{"--snapshot", "/tmp/snap"},
		{"-snapshot", "/tmp/snap"},
		{"--ledger", "/tmp/ledger.sqlite"},
		{"-ledger", "/tmp/ledger.sqlite"},
	} {
		opt, err := parseWebOptions(args, "127.0.0.1", 8310, &bytes.Buffer{})
		if err != nil || !opt.offline {
			t.Fatalf("args %v: offline=%v err=%v", args, opt.offline, err)
		}
	}
}

func TestWebOfflineModeCapabilitiesSSEAndZeroWriteSideEffects(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := ledger.Open(context.Background(), dir, cat)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	dbPath := filepath.Join(dir, ledger.FileName)
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// Ensure offline mode never writes TOKENBADGER_CONFIG.
	cfgPath := filepath.Join(dir, "never-created-config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	reader, err := openOfflineOrLiveLedger(context.Background(), dbPath, "", "", true)
	if err != nil {
		t.Fatalf("openOfflineOrLiveLedger file: %v", err)
	}
	defer reader.Close()

	snap := activity.Empty(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	snap.Mode = "offline"
	handler := NewWebHandler(WebServerOptions{
		Host:        "127.0.0.1",
		Port:        8310,
		Offline:     true,
		Ledger:      reader,
		ActivityHub: server.NewHub(snap),
	})

	// 1. Capabilities reports offline mode and activity unavailable.
	capsRec := httptest.NewRecorder()
	handler.ServeHTTP(capsRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/capabilities", nil))
	if capsRec.Code != http.StatusOK {
		t.Fatalf("capabilities status %d: %s", capsRec.Code, capsRec.Body.String())
	}
	var caps server.Capabilities
	decodeData(t, capsRec.Body.Bytes(), &caps)
	if caps.Mode != "offline" {
		t.Fatalf("capabilities mode = %q, want offline", caps.Mode)
	}
	if caps.Planes.Activity.Enabled || caps.Planes.Activity.Unavailable != "offline" {
		t.Fatalf("activity plane = %+v, want disabled/offline", caps.Planes.Activity)
	}
	if !caps.Planes.Ledger.Enabled || !caps.Planes.Analytics.Enabled {
		t.Fatalf("expected ledger and analytics enabled in offline mode with ledger: %+v", caps.Planes)
	}

	// 2. SSE /api/v1/events and legacy /api/events are unconditionally disabled in offline mode.
	for _, path := range []string{"/api/v1/events", "/api/events"} {
		sseRec := httptest.NewRecorder()
		handler.ServeHTTP(sseRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310"+path, nil))
		if sseRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("SSE %s status %d, want 503", path, sseRec.Code)
		}
	}

	// 3. Today endpoint returns offline summary inside serve.Envelope.
	todayRec := httptest.NewRecorder()
	handler.ServeHTTP(todayRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/today", nil))
	if todayRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/today status %d: %s", todayRec.Code, todayRec.Body.String())
	}
	var today server.TodayPayload
	decodeData(t, todayRec.Body.Bytes(), &today)
	if today.Summary.Mode != "offline" {
		t.Fatalf("today summary mode = %q, want offline", today.Summary.Mode)
	}

	// 4. Zero write/ingest side effects.
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("offline mode created config file %s", cfgPath)
	}
	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("offline mode modified ledger.sqlite: before=(%v,%d) after=(%v,%d)",
			beforeInfo.ModTime(), beforeInfo.Size(), afterInfo.ModTime(), afterInfo.Size())
	}
}

func TestCurrentQuotaRespectsDisabledOpenRouterAndNoFabricatedBalance(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetEnabled("openrouter", false); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetEnabled("deepseek", true); err != nil {
		t.Fatal(err)
	}

	resp := buildCurrentQuotaResponseAtWithInterval(reg, time.Now().UTC(), 60)
	for _, p := range resp.Plans {
		if p.ID == "openrouter" {
			t.Fatalf("disabled openrouter plan was force-injected into current quota plans: %+v", p)
		}
		if p.ID == "deepseek" {
			if p.CreditBalanceUSD != nil {
				t.Fatalf("deepseek CreditBalanceUSD = %v, want nil when no snapshot exists", *p.CreditBalanceUSD)
			}
			if p.Source == "streamlake-floor (pinned)" {
				t.Fatalf("deepseek Source = %q, want non-fabricated source", p.Source)
			}
		}
	}
}

func TestInferenceSourcesCacheHitRateNormalizationAndZeroTime(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	// Set mixed-case Vendor on an existing plan to verify case-insensitive key matching.
	if p, ok := reg.Get("anthropic-claude"); ok {
		p.Vendor = "Anthropic"
	} else {
		t.Fatalf("expected anthropic-claude plan in default registry")
	}

	in := int64(1000)
	out := int64(5000)
	cr := int64(3000)
	cw := int64(200)
	ts := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)

	obs := []local.Observation{
		{
			ID:       "obs-1",
			Provider: "anthropic",
			Model:    "claude-3-7-sonnet",
			Time:     ts,
			Tokens: local.Tokens{
				Input:      local.Token{Value: &in},
				Output:     local.Token{Value: &out},
				CacheRead:  local.Token{Value: &cr},
				CacheWrite: local.Token{Value: &cw},
			},
		},
		{
			ID:       "obs-2-zero-time",
			Provider: "anthropic",
			Model:    "claude-3-7-sonnet",
			Time:     time.Time{},
		},
	}

	resp := buildInferenceSourcesResponse(obs, reg)
	var matches []InferenceSourceSummary
	for _, s := range resp.Sources {
		if strings.EqualFold(s.Vendor, "anthropic") {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("expected 1 merged anthropic source, got %d: %+v", len(matches), matches)
	}
	got := matches[0]
	if got.TotalTokens != 9200 {
		t.Fatalf("TotalTokens = %d, want 9200 (input+output+cache_read+cache_write)", got.TotalTokens)
	}
	if got.CacheHitRatePct != 75.0 {
		t.Fatalf("CacheHitRatePct = %v, want 75.0 (cached/(input+cached))", got.CacheHitRatePct)
	}
	if got.FirstSeen != ts.Format(time.RFC3339) {
		t.Fatalf("FirstSeen = %q, want %q (zero-time observation must not overwrite)", got.FirstSeen, ts.Format(time.RFC3339))
	}
}
