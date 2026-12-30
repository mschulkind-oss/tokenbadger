package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func TestWebDemoEndpoints(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-cfg"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "xdg-state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "xdg-cache"))
	t.Setenv("TOKENBADGER_CONFIG", filepath.Join(tmp, "config.json"))
	t.Setenv("TOKENBADGER_DB_DIR", filepath.Join(tmp, "durable"))
	t.Setenv("TOKENBADGER_DURABLE_DIR", filepath.Join(tmp, "durable"))

	var diag bytes.Buffer
	_, serverOpts, cleanup, exitCode := prepareWebRuntime([]string{"--demo"}, &diag)
	if exitCode >= 0 {
		t.Fatalf("prepareWebRuntime(--demo) exited %d: %s", exitCode, diag.String())
	}
	defer cleanup()

	handler := NewWebHandler(serverOpts)

	endpoints := []string{
		"/api/v1/brief?range=24h",
		"/api/v1/projects/summary?range=7d",
		"/api/v1/models?range=7d",
		"/api/v1/cache?range=7d",
		"/api/v1/coordination/rollups?range=7d",
		"/api/v1/sessions?range=24h",
	}

	for _, ep := range endpoints {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310"+ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, body = %s", ep, rec.Code, rec.Body.String())
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("GET %s: decode JSON: %v", ep, err)
		}
		if env["data"] == nil {
			t.Fatalf("GET %s: missing data envelope field", ep)
		}
		if matched, ok := env["matched"].(float64); ok && matched <= 0 {
			t.Fatalf("GET %s: expected matched > 0, got %v", ep, matched)
		}
	}

	// /api/v1/today must return 503 ledger-unavailable in demo mode (no personal ledger opened).
	todayRec := httptest.NewRecorder()
	handler.ServeHTTP(todayRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/today", nil))
	if todayRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/v1/today in demo mode: status = %d, want 503; body = %s", todayRec.Code, todayRec.Body.String())
	}

	// /api/v1/quota/* endpoints must all return 200 valid JSON in demo mode.
	quotaEndpoints := []string{
		"/api/v1/quota",
		"/api/v1/quota/history",
		"/api/v1/quota/current",
		"/api/v1/quota/edges",
		"/api/v1/quota/correlate",
		"/api/v1/quota/analysis",
		"/api/v1/quota/cache-lifetimes",
		"/api/v1/quota/sources",
	}
	for _, ep := range quotaEndpoints {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310"+ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s in demo mode: status = %d, body = %s", ep, rec.Code, rec.Body.String())
		}
		var body any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("GET %s in demo mode: decode JSON: %v", ep, err)
		}
	}

	// Verify Brief specifically has non-null blended cost, sparkline, projects, and events.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/brief?range=24h", nil))
	var brief briefEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &brief); err != nil {
		t.Fatalf("decode brief: %v", err)
	}
	if brief.Data.Totals.BlendedCost.Blended == nil || *brief.Data.Totals.BlendedCost.Blended <= 0 {
		t.Fatalf("demo brief blended_cost = %+v, want > 0", brief.Data.Totals.BlendedCost)
	}
	if len(brief.Data.TopProjects) < 3 {
		t.Fatalf("demo brief top_projects = %d, want >= 3", len(brief.Data.TopProjects))
	}
	if len(brief.Data.TopSessions) < 3 {
		t.Fatalf("demo brief top_sessions = %d, want >= 3", len(brief.Data.TopSessions))
	}
	if brief.Data.PeakConcurrency.Peak < 2 {
		t.Fatalf("demo brief peak_concurrency = %+v, want >= 2", brief.Data.PeakConcurrency)
	}
}

func TestWebDemoIsolatesPersonalState(t *testing.T) {
	tmp := t.TempDir()
	dbDir := filepath.Join(tmp, "durable")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"web":{"host":"127.0.0.2","port":9999}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Populate sentinel quota registry, state, edges, and edge attribution files.
	if err := os.WriteFile(filepath.Join(dbDir, "quota_config.json"), []byte(`{
		"plans": {
			"secret-personal-plan": {
				"id": "secret-personal-plan",
				"name": "Secret Personal Plan",
				"vendor": "secret-vendor",
				"plan_type": "quota",
				"enabled": true,
				"window_minutes": 300
			}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "quota_state.json"), []byte(`{
		"updated": "2026-12-29T12:00:00Z",
		"last_snapshots": {
			"secret-personal-plan": {
				"plan": "secret-personal-plan",
				"used_percent": 87.5,
				"source": "secret-prober",
				"timestamp": "2026-12-29T12:00:00Z"
			}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "quota_edges.jsonl"), []byte(`{"plan":"secret-personal-plan","start_time":"2026-12-29T11:00:00Z","end_time":"2026-12-29T11:05:00Z","delta_percent":1.0,"tokens":1234,"model":"secret-personal-model"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "edge_attribution.json"), []byte(`{"edges":{"secret-edge":{"model":"secret-personal-model"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Populate sentinel stateDir with retained quota snapshots and a ledger.sqlite sentinel.
	stateDir := filepath.Join(tmp, "xdg-state", "tokenbadger")
	quotaDir := filepath.Join(stateDir, "quota")
	if err := os.MkdirAll(quotaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quotaDir, "snapshot.json"), []byte(`{"version":1,"mode":"live","plans":[{"id":"secret-personal-plan","used_percent":99}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "ledger.sqlite"), []byte("not-a-valid-sqlite-file-should-never-be-opened"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Populate sentinel personal profile files under XDG_CONFIG_HOME/tokenbadger.
	profileCfgDir := filepath.Join(tmp, "xdg-cfg", "tokenbadger")
	profilesDir := filepath.Join(profileCfgDir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profileCfgDir, "profile.json"), []byte(`{"version":1,"timezone":"Pacific/SecretDefault"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "secret-personal-profile.json"), []byte(`{"version":1,"timezone":"Europe/SecretNamed"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-cfg"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "xdg-state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "xdg-cache"))
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv("TOKENBADGER_DURABLE_DIR", dbDir)

	var diag bytes.Buffer
	o, serverOpts, cleanup, exitCode := prepareWebRuntime([]string{"--demo"}, &diag)
	if exitCode >= 0 {
		t.Fatalf("prepareWebRuntime(--demo) exited %d: %s", exitCode, diag.String())
	}
	defer cleanup()

	if o.host != config.DefaultHost || o.port != convergedDefaultWebPort {
		t.Fatalf("demo bind defaults = %s:%d, want %s:%d (must ignore personal config.json)", o.host, o.port, config.DefaultHost, convergedDefaultWebPort)
	}
	if serverOpts.Registry != nil {
		t.Fatalf("demo serverOpts.Registry != nil; expected nil")
	}
	if serverOpts.Ledger != nil {
		t.Fatalf("demo serverOpts.Ledger != nil; expected nil")
	}
	if serverOpts.QuotaSnapshot != nil || serverOpts.QuotaHistory != nil {
		t.Fatalf("demo QuotaSnapshot/QuotaHistory must be nil")
	}
	if serverOpts.EdgeAttributionPath != "" {
		t.Fatalf("demo EdgeAttributionPath = %q, want empty", serverOpts.EdgeAttributionPath)
	}
	if serverOpts.Profiles == nil {
		t.Fatalf("demo serverOpts.Profiles == nil; expected synthetic demo profiles callback")
	}

	handler := NewWebHandler(serverOpts)

	// /api/v1/capabilities must return 200 without leaking personal profile files.
	capRec := httptest.NewRecorder()
	handler.ServeHTTP(capRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/capabilities", nil))
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/capabilities in demo mode: status = %d, want 200; body = %s", capRec.Code, capRec.Body.String())
	}
	capBody := capRec.Body.String()
	for _, secret := range []string{"secret-personal-profile", "Pacific/SecretDefault", "Europe/SecretNamed"} {
		if strings.Contains(capBody, secret) {
			t.Fatalf("GET /api/v1/capabilities leaked personal profile data %q in demo mode: %s", secret, capBody)
		}
	}

	// /api/v1/today must return 503 ledger-unavailable in demo mode (never reading personal ledger).
	todayRec := httptest.NewRecorder()
	handler.ServeHTTP(todayRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/today", nil))
	if todayRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/v1/today in demo mode: status = %d, want 503; body = %s", todayRec.Code, todayRec.Body.String())
	}

	leakedEndpoints := []string{
		"/api/v1/activity/snapshot",
		"/api/v1/quota",
		"/api/v1/quota/history",
		"/api/v1/quota/current",
		"/api/v1/quota/edges",
		"/api/v1/quota/correlate",
		"/api/v1/quota/analysis",
		"/api/v1/quota/sources",
		"/api/v1/system/doctor",
	}

	for _, ep := range leakedEndpoints {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310"+ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, body = %s", ep, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, secret := range []string{"secret-personal-plan", "Secret Personal Plan", "secret-personal-model", "secret-prober", cfgPath, dbDir} {
			if strings.Contains(body, secret) {
				t.Fatalf("GET %s leaked personal data %q in demo mode: %s", ep, secret, body)
			}
		}
	}
}
