package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func mockOpenRouterServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"label":           "test-key-badge",
					"usage":           12.50,
					"limit_remaining": 87.50,
					"rate_limit": map[string]any{
						"requests": 50,
						"interval": "10s",
					},
				},
			})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []any{
					map[string]any{
						"date":     "2026-10-10",
						"model":    "deepseek/deepseek-v4.1-flash:floor",
						"usage":    0.05,
						"requests": 15,
					},
				},
			})
		case "/api/v1/analytics/query":
			var req struct {
				Metrics []string `json:"metrics"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.Metrics) == 1 && req.Metrics[0] == "total_request_count" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"metadata": map[string]any{"truncated": false, "row_count": 1},
						"data": []any{
							map[string]any{
								"model":               "deepseek/deepseek-v4.1-flash:floor",
								"provider":            "StreamLake",
								"total_request_count": 5,
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"metadata": map[string]any{"truncated": false, "row_count": 1, "total_request_count": 5},
					"data": []any{
						map[string]any{
							"generation_id":     "gen-test-cli-1",
							"model":             "deepseek/deepseek-v4.1-flash:floor",
							"provider":          "StreamLake",
							"session_id":        "sess-cli-abc",
							"tokens_prompt":     1200,
							"tokens_completion": 150,
							"cached_tokens":     1000,
							"total_usage":       0.0012,
							"created_at":        "2026-10-10T14:00:00Z",
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestOpenRouterCLIHelp(t *testing.T) {
	var out, diag bytes.Buffer
	reader := provider.Reader{}

	// No subcommands
	code := run([]string{"openrouter"}, &out, &diag, reader)
	if code != 1 || !strings.Contains(diag.String(), "usage: tokenbadger openrouter") {
		t.Fatalf("expected usage error, got code %d, diag: %s", code, diag.String())
	}

	out.Reset()
	diag.Reset()
	// Help flag
	code = run([]string{"openrouter", "--help"}, &out, &diag, reader)
	if code != 0 || !strings.Contains(out.String(), "usage: tokenbadger openrouter") {
		t.Fatalf("expected help output, got code %d, out: %s", code, out.String())
	}
}

func TestOpenRouterCLIFetch(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
	}

	code := run([]string{"openrouter", "fetch"}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter fetch failed with exit code %d: %s", code, diag.String())
	}

	outStr := out.String()
	if !strings.Contains(outStr, "test-key-badge") || !strings.Contains(outStr, "12.50") {
		t.Fatalf("expected key info in output, got: %s", outStr)
	}
	if !strings.Contains(outStr, "2026-10-10") || !strings.Contains(outStr, "deepseek/deepseek-v4.1-flash:floor") {
		t.Fatalf("expected activity table in output, got: %s", outStr)
	}
}

func TestOpenRouterCLIFetchJSON(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
	}

	code := run([]string{"openrouter", "fetch", "--json"}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter fetch --json failed with exit code %d: %s", code, diag.String())
	}

	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output: %v; raw: %s", err, out.String())
	}
	if _, ok := parsed["key_info"]; !ok {
		t.Fatalf("missing key_info in json output: %s", out.String())
	}
}

func TestOpenRouterCLISync(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
	}

	args := []string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
	}

	code := run(args, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter sync failed with exit code %d: %s", code, diag.String())
	}

	outStr := out.String()
	if !strings.Contains(outStr, "Sync Succeeded") || !strings.Contains(outStr, "gen-test-cli-1") {
		// Output contains summary count and log path
		if !strings.Contains(outStr, "Synced Generations:  1") {
			t.Fatalf("unexpected sync output: %s", outStr)
		}
	}
	if !strings.Contains(outStr, "Analytics Window:") || !strings.Contains(outStr, "complete=true") {
		t.Fatalf("sync output missing analytics completeness: %s", outStr)
	}
	if !strings.Contains(outStr, "Analytics Fetched:   1") || !strings.Contains(outStr, "Analytics Queries:") {
		t.Fatalf("sync output missing analytics query summary: %s", outStr)
	}
	if !strings.Contains(outStr, "rows=1 truncated=false id_set_match=true") || !strings.Contains(outStr, "query_time=") {
		t.Fatalf("sync output missing per-query metadata: %s", outStr)
	}
	if !strings.Contains(outStr, "coverage=complete") || !strings.Contains(outStr, "source=openrouter_analytics_query") ||
		!strings.Contains(outStr, "total_request_count=5") || !strings.Contains(outStr, "Analytics Fetched At:") {
		t.Fatalf("sync output missing fetch provenance: %s", outStr)
	}
	if !strings.Contains(outStr, "Analytics Attempts:  total_request_count=") || !strings.Contains(outStr, "coverage=complete") {
		t.Fatalf("sync output missing attempts provenance: %s", outStr)
	}

	// Verify durable files created
	genFile := filepath.Join(tmpDir, "openrouter_generations.jsonl")
	if _, err := os.Stat(genFile); err != nil {
		t.Fatalf("generations jsonl not created: %v", err)
	}

	syncFile := filepath.Join(tmpDir, "openrouter_sync.json")
	if _, err := os.Stat(syncFile); err != nil {
		t.Fatalf("sync json not created: %v", err)
	}
}

func TestOpenRouterCLISyncWithReconcile(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	costStr := "0.0011"
	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
		Observations: []local.Observation{
			{
				ID:        "gen-test-cli-1",
				Session:   "sess-cli-abc",
				Time:      time.Date(2026, 10, 10, 14, 0, 0, 0, time.UTC),
				Repo:      "code/demo",
				Provider:  "openrouter",
				Model:     "deepseek-floor",
				ActualUSD: &costStr,
			},
		},
	}

	args := []string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
		"--reconcile",
	}

	code := run(args, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter sync --reconcile failed with code %d: %s", code, diag.String())
	}

	outStr := out.String()
	if !strings.Contains(outStr, "Session Cache Reconciliation") {
		t.Fatalf("expected reconciliation section in output: %s", outStr)
	}
	if !strings.Contains(outStr, "Matched Turns:        1") {
		t.Fatalf("expected 1 matched turn in output: %s", outStr)
	}
	for _, want := range []string{
		"  Normal Matches:       1\n",
		"  Zero-Local-Usage:     0 ($0.000000 provider billed)\n",
		"  Provider-Only:        0\n",
	} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected aligned classification line %q in output: %s", want, outStr)
		}
	}
	if !strings.Contains(outStr, "Provider Endpoint Adherence") || !strings.Contains(outStr, "100.0%") {
		t.Fatalf("expected 100.0%% adherence in output: %s", outStr)
	}
}

func TestOpenRouterCLISyncLegacySummaryOmitsClassificationBreakdown(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream failure", http.StatusUnauthorized)
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	// A pre-classification summary has matched/unmatched counts but none of
	// the newer classification fields. Unmarshaling yields zero classification
	// counts, so the text output must not present them as real zeros.
	legacy := `{"synced_at":"2026-10-13T00:00:00Z","since":"2026-10-08T00:00:00Z","status":"success","generations_count":10915,"total_cost_usd":1.0,"generations_file":"/tmp/gens.jsonl","reconciliation":{"total_upstream_generations":10915,"matched_turns":10914,"unmatched_upstream":1,"backfilled_turns":0,"total_local_estimated_cost":0,"total_upstream_billed_cost":1.0,"cost_variance_usd":-1.0,"cost_variance_percent":-100,"adherence_stats":{"total_floor_requests":0,"streamlake_count":0,"unexpected_hops":0,"adherence_rate":null}}}`
	if err := os.WriteFile(filepath.Join(tmpDir, "openrouter_sync.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
	}
	code := run([]string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
	}, &out, &diag, reader)
	if code != 1 {
		t.Fatalf("failed sync exit code = %d, want 1; out=%s diag=%s", code, out.String(), diag.String())
	}

	outStr := out.String()
	if !strings.Contains(outStr, "Matched Turns:        10914") {
		t.Fatalf("expected preserved matched count in output: %s", outStr)
	}
	if !strings.Contains(outStr, "Match Classification: unavailable (summary predates classification counts)") {
		t.Fatalf("expected unavailable classification notice in output: %s", outStr)
	}
	for _, forbidden := range []string{"Normal Matches:", "Zero-Local-Usage:", "Provider-Only:"} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("legacy summary must not print invented zero %q in output: %s", forbidden, outStr)
		}
	}
}

func TestOpenRouterCLISyncPrintsUnknownCachedTotal(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	// A record written before the cache-counts provenance marker whose
	// cached_tokens is zero: its cache volume is unknowable, not zero, so the
	// account total cannot be printed as a number.
	seeded := `{"generation_id":"gen-old-zero","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"sess-cli-abc","tokens_prompt":1749,"cached_tokens":0,"cost":0.001,"created_at":"2026-10-09T14:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(tmpDir, "openrouter_generations.jsonl"), []byte(seeded), 0600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
	}

	code := run([]string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
	}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter sync failed with code %d: %s", code, diag.String())
	}

	outStr := out.String()
	if !strings.Contains(outStr, "Total Cached Tokens: unknown (1 generations without reported cache counts)") {
		t.Fatalf("an unknowable record must print an unknown total, got: %s", outStr)
	}
	if strings.Contains(outStr, "Total Cached Tokens: 1000") {
		t.Fatalf("the total must never be printed as the sum that silently dropped a record: %s", outStr)
	}
}

func TestOpenRouterCLISyncPrintsUnknownPromptTotal(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	// A record the writer stored without tokens_prompt: the analytics row never
	// reported the metric, so the account prompt total cannot be printed as a
	// number that silently omits this record's prompt volume.
	seeded := `{"generation_id":"gen-absent-prompt","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"sess-cli-abc","tokens_completion":150,"cached_tokens":1000,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-09T14:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(tmpDir, "openrouter_generations.jsonl"), []byte(seeded), 0600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-key" },
	}

	code := run([]string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
	}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter sync failed with code %d: %s", code, diag.String())
	}

	outStr := out.String()
	if !strings.Contains(outStr, "Total Prompt Tokens: unknown (1 generations without reported prompt tokens)") {
		t.Fatalf("an unknowable record must print an unknown total, got: %s", outStr)
	}
	if strings.Contains(outStr, "Total Prompt Tokens: 1200") {
		t.Fatalf("the total must never be printed as the sum that silently dropped a record: %s", outStr)
	}
}

func TestOpenRouterCLIMissingKey(t *testing.T) {
	var out, diag bytes.Buffer
	reader := provider.Reader{
		Lookup: func(k string) string { return "" },
	}

	code := run([]string{"openrouter", "fetch"}, &out, &diag, reader)
	if code != 1 {
		t.Fatalf("expected exit code 1 for missing key, got %d", code)
	}
	if !strings.Contains(diag.String(), "no OpenRouter API key found") {
		t.Fatalf("expected missing key error message, got: %s", diag.String())
	}
}

func TestOpenRouterCLISyncFailureExposesSanitizedHealth(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream failure", http.StatusInternalServerError)
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "secret-test-key" },
	}
	code := run([]string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
	}, &out, &diag, reader)
	if code != 1 {
		t.Fatalf("failed sync exit code = %d, want 1; out=%s diag=%s", code, out.String(), diag.String())
	}
	outStr := out.String()
	if strings.Contains(outStr, "Sync Succeeded") {
		t.Fatalf("failed sync must not claim success: %s", outStr)
	}
	for _, want := range []string{"Sync Failed", "Status:              error", "Last Success:        never", "Last Error:          http_status"} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("missing %q in failure output: %s", want, outStr)
		}
	}
	combined := outStr + diag.String()
	if strings.Contains(combined, "secret-test-key") {
		t.Fatalf("CLI output leaked credential: %s", combined)
	}
	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatalf("failure health not persisted: %v", err)
	}
	if strings.Contains(string(raw), "secret-test-key") {
		t.Fatalf("persisted health leaked credential: %s", raw)
	}
}

func TestOpenRouterCLISyncJSONIncludesAnalyticsMetadata(t *testing.T) {
	ts := mockOpenRouterServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-secret-key" },
	}
	code := run([]string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
		"--json",
	}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("openrouter sync --json failed with code %d: %s", code, diag.String())
	}
	if strings.Contains(out.String(), "gen-test-cli-1") || strings.Contains(out.String(), "dummy-secret-key") {
		t.Fatalf("json output leaked generation ID or key: %s", out.String())
	}
	var parsed struct {
		AnalyticsMetadata *provider.AnalyticsSyncMetadata `json:"analytics_metadata"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output: %v; raw: %s", err, out.String())
	}
	am := parsed.AnalyticsMetadata
	if am == nil || am.WindowComplete == nil || !*am.WindowComplete || am.TotalFetched != 1 || len(am.Queries) == 0 {
		t.Fatalf("json analytics metadata missing or malformed: %+v", am)
	}
	if am.Coverage != provider.CoverageComplete || am.FetchSource != provider.FetchSourceOpenRouterAnalytics || am.FetchedAt == nil {
		t.Fatalf("json sync provenance malformed: %+v", am)
	}
	if am.Attempts == nil || am.Attempts.TotalRequestCount == nil || *am.Attempts.TotalRequestCount <= 0 ||
		am.Attempts.Coverage != provider.CoverageComplete {
		t.Fatalf("json attempts provenance malformed: %+v", am.Attempts)
	}
	for _, q := range am.Queries {
		if q.RowCount == nil || *q.RowCount != 1 || q.Truncated == nil || *q.Truncated ||
			q.IDSetMatch == nil || !*q.IDSetMatch || q.QueryTimeMS == nil {
			t.Fatalf("json query metadata malformed: %+v", q)
		}
		if q.Coverage != provider.CoverageComplete || q.FetchSource != provider.FetchSourceOpenRouterAnalytics ||
			q.FetchedAt == nil || q.TotalRequestCount == nil || *q.TotalRequestCount != 5 {
			t.Fatalf("json query provenance malformed: %+v", q)
		}
	}
}

func TestOpenRouterCLIFetchAPIKeyOnlySkipsManagementActivity(t *testing.T) {
	var activityCalls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"label": "api-only-label", "usage": 1.5}})
		case "/api/v1/activity":
			activityCalls.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup: func(k string) string {
			if k == "OPENROUTER_API_KEY" {
				return "api-only-secret"
			}
			return ""
		},
	}
	code := run([]string{"openrouter", "fetch", "--json"}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("fetch with API key only failed with code %d: %s", code, diag.String())
	}
	if activityCalls.Load() != 0 {
		t.Fatalf("activity endpoint called with ordinary API key %d times", activityCalls.Load())
	}
	if !strings.Contains(diag.String(), "management key") {
		t.Fatalf("expected missing management key warning, got: %s", diag.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output: %v; raw: %s", err, out.String())
	}
	if _, ok := parsed["key_info"]; !ok {
		t.Fatalf("missing key_info in json output: %s", out.String())
	}
	if strings.Contains(out.String()+diag.String(), "api-only-secret") {
		t.Fatalf("CLI output leaked credential: out=%s diag=%s", out.String(), diag.String())
	}
}

func TestOpenRouterCLISyncAPIKeyOnlyReportsMissingKey(t *testing.T) {
	var managementCalls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"label": "api-only-label", "usage": 1.5}})
		case "/api/v1/activity", "/api/v1/analytics/query":
			managementCalls.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup: func(k string) string {
			if k == "OPENROUTER_API_KEY" {
				return "api-only-secret"
			}
			return ""
		},
	}
	code := run([]string{
		"openrouter", "sync",
		"--since", "2026-10-08T00:00:00Z",
		"--durable-dir", tmpDir,
	}, &out, &diag, reader)
	if code != 1 {
		t.Fatalf("sync with API key only exit code = %d, want 1; out=%s diag=%s", code, out.String(), diag.String())
	}
	if managementCalls.Load() != 0 {
		t.Fatalf("management-only endpoints called with ordinary API key %d times", managementCalls.Load())
	}
	outStr := out.String()
	if !strings.Contains(outStr, "Sync Failed") || !strings.Contains(outStr, "Last Error:          missing_key (component=analytics") {
		t.Fatalf("missing management key not surfaced as missing_key: %s", outStr)
	}
	if strings.Contains(outStr+diag.String(), "api-only-secret") {
		t.Fatalf("CLI output leaked credential: out=%s diag=%s", outStr, diag.String())
	}
}

func TestOpenRouterCLISyncTimeoutFlagRejectsNonPositive(t *testing.T) {
	var out, diag bytes.Buffer
	reader := provider.Reader{Lookup: func(string) string { return "dummy-key" }}
	code := run([]string{
		"openrouter", "sync",
		"--timeout", "0",
		"--durable-dir", t.TempDir(),
	}, &out, &diag, reader)
	if code != 1 || !strings.Contains(diag.String(), "--timeout must be greater than zero") {
		t.Fatalf("expected non-positive timeout error, got code %d diag: %s", code, diag.String())
	}
}

func TestOpenRouterCLISyncTimeoutFlagBoundsAttempt(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			http.Error(w, "request was not canceled", http.StatusInternalServerError)
		}
	}))
	defer ts.Close()

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(string) string { return "dummy-key" },
	}
	start := time.Now()
	code := run([]string{
		"openrouter", "sync",
		"--timeout", "50ms",
		"--durable-dir", t.TempDir(),
	}, &out, &diag, reader)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("--timeout did not bound sync attempt: elapsed %v", elapsed)
	}
	if code != 1 || !strings.Contains(diag.String(), "sync error:") {
		t.Fatalf("expected timeout failure, got code %d out=%s diag=%s", code, out.String(), diag.String())
	}
}
