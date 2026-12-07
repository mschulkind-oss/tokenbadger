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
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func setupTestWebHandler(t *testing.T) http.Handler {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)), 0644)
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("failed to create test registry: %v", err)
	}

	mockProber := &quota.MockProber{
		Snapshots: map[string]*quota.QuotaSnapshot{
			"openai-codex": {
				Plan:          "openai-codex",
				Timestamp:     time.Now().UTC(),
				UsedPercent:   18.5,
				PlanType:      "pro",
				WindowMinutes: 300,
				ResetsIn:      "3d 14h",
				Source:        "mock-ai-usagebar",
			},
			"metamuse-coder": {
				Plan:          "metamuse-coder",
				Timestamp:     time.Now().UTC(),
				UsedPercent:   34.0,
				PlanType:      "mimo-coder",
				WindowMinutes: 300,
				ResetsIn:      "4d 08h",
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
	handler := setupTestWebHandler(t)

	// Test GET / (index.html)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / returned status %d; expected 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "tokenbadger") {
		t.Fatalf("GET / body missing brand 'tokenbadger'")
	}
	if !strings.Contains(body, `data-nav="brief"`) {
		t.Fatalf("GET / body missing the Brief nav link")
	}

	// Test GET /style.css
	reqCSS := httptest.NewRequest(http.MethodGet, "/style.css", nil)
	recCSS := httptest.NewRecorder()
	handler.ServeHTTP(recCSS, reqCSS)

	if recCSS.Code != http.StatusOK {
		t.Fatalf("GET /style.css returned status %d; expected 200", recCSS.Code)
	}
	if !strings.Contains(recCSS.Body.String(), "--bg-primary") {
		t.Fatalf("GET /style.css missing dark theme css variable")
	}

	// Test GET /app.js
	reqJS := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	recJS := httptest.NewRecorder()
	handler.ServeHTTP(recJS, reqJS)

	if recJS.Code != http.StatusOK {
		t.Fatalf("GET /app.js returned status %d; expected 200", recJS.Code)
	}
	if !strings.Contains(recJS.Body.String(), "fetchBrief") {
		t.Fatalf("GET /app.js missing app controller code")
	}
}

func TestSecurityHeadersAndMethods(t *testing.T) {
	handler := setupTestWebHandler(t)

	// Test Security Headers on GET
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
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
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/quota/current", strings.NewReader(`{}`))
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST request returned status %d; expected 405 Method Not Allowed", postRec.Code)
	}

	// Test rejecting DELETE method (405 Method Not Allowed)
	delReq := httptest.NewRequest(http.MethodDelete, "/healthz", nil)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE request returned status %d; expected 405 Method Not Allowed", delRec.Code)
	}
}

func TestHealthzEndpoint(t *testing.T) {
	handler := setupTestWebHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/doctor", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/current", nil)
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

	// Test 5-second prober cache debouncing
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second call status %d; expected 200", rec2.Code)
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
	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/edges?limit=10", nil)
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
	reqSingle := httptest.NewRequest(http.MethodGet, "/api/v1/quota/edges?step_type=single_step", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/edges", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/edges?step_type=single_step", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/correlate", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/analysis?plan=metamuse-coder", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/cache-lifetimes?vendor=meta", nil)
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/sources", nil)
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
