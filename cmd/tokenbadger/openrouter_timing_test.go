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

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

// newTimingServer is a minimal mock for analytics/meta + analytics/query.
func newTimingServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/analytics/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"metrics": []any{
				"request_count", "avg_throughput", "time_to_first_token", "generation_time", "cache_hit_rate"}}})
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"provider": "StreamLake", "model": "deepseek/deepseek-v4.1-flash:floor",
					"created_at__day": "2026-10-09 00:00:00", "request_count": 4,
					"avg_throughput": 90.0, "time_to_first_token": 0.4,
					"generation_time": 1.1, "cache_hit_rate": 0.98,
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestOpenRouterTimingNoAuth(t *testing.T) {
	var out, diag bytes.Buffer
	reader := provider.Reader{Lookup: func(k string) string { return "" }}

	code := run([]string{"openrouter", "timing", "--days", "3"}, &out, &diag, reader)
	if code != 1 {
		t.Fatalf("expected exit 1 for missing key, got %d", code)
	}
	if !strings.Contains(out.String(), "upstream_timing: not_fetched") {
		t.Fatalf("expected not_fetched, got: %s", out.String())
	}
	if !strings.Contains(out.String(), "tokenbadger openrouter timing --days 3") {
		t.Fatalf("expected exact command, got: %s", out.String())
	}
}

func TestOpenRouterTimingNoAuthJSON(t *testing.T) {
	var out, diag bytes.Buffer
	reader := provider.Reader{Lookup: func(k string) string { return "" }}

	code := run([]string{"openrouter", "timing", "--days", "3", "--json"}, &out, &diag, reader)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json: %v; raw: %s", err, out.String())
	}
	if parsed["upstream_timing"] != "not_fetched" {
		t.Fatalf("expected not_fetched status, got: %s", out.String())
	}
}

func TestOpenRouterTimingHelpDefaultEra2(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{"openrouter", "--help"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("help failed: %d", code)
	}
	if !strings.Contains(out.String(), "timing") || !strings.Contains(out.String(), "default era: era2") {
		t.Fatalf("help must list timing with era2 default, got: %s", out.String())
	}
}

func TestOpenRouterTimingFetchAndStore(t *testing.T) {
	ts := newTimingServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-mgmt-key" },
	}

	code := run([]string{"openrouter", "timing", "--days", "3", "--durable-dir", tmpDir}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("timing failed with code %d: %s", code, diag.String())
	}
	outStr := out.String()
	for _, want := range []string{"Rows Stored:", "avg_throughput", "Timing Log:"} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected %q in output, got: %s", want, outStr)
		}
	}
	data, err := os.ReadFile(filepath.Join(tmpDir, "or-analytics-timing.jsonl"))
	if err != nil {
		t.Fatalf("timing log not created: %v", err)
	}
	if !strings.Contains(string(data), "StreamLake") {
		t.Fatalf("timing log missing StreamLake row: %s", data)
	}
	if strings.Contains(string(data), "dummy-mgmt-key") {
		t.Fatal("timing log must never contain credential values")
	}
	// Private perms.
	fi, _ := os.Stat(filepath.Join(tmpDir, "or-analytics-timing.jsonl"))
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("timing log must be 0600, got %o", fi.Mode().Perm())
	}
}

func TestOpenRouterTimingSwitchingOverGenerationsLog(t *testing.T) {
	ts := newTimingServer(t)
	defer ts.Close()

	tmpDir := t.TempDir()
	// Seed a generations log: two era2 StreamLake sessions, no switches.
	genLines := []string{
		`{"generation_id":"g1","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
		`{"generation_id":"g2","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","cost":0.001,"created_at":"2026-10-08T10:01:00Z"}`,
		`{"generation_id":"g3","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s2","cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "openrouter_generations.jsonl"),
		[]byte(strings.Join(genLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	reader := provider.Reader{
		OpenRouterURL: ts.URL,
		Client:        ts.Client(),
		Lookup:        func(k string) string { return "dummy-mgmt-key" },
	}
	code := run([]string{"openrouter", "timing", "--days", "3", "--durable-dir", tmpDir}, &out, &diag, reader)
	if code != 0 {
		t.Fatalf("timing failed: %d: %s", code, diag.String())
	}
	outStr := out.String()
	for _, want := range []string{"Switching Analysis (era2", "Total Switches:                0", "100.0%"} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected %q in output, got: %s", want, outStr)
		}
	}
}

func TestOpenRouterTimingInvalidEra(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{"openrouter", "timing", "--era", "era9"}, &out, &diag, provider.Reader{})
	if code != 1 || !strings.Contains(diag.String(), "invalid --era") {
		t.Fatalf("expected era validation error, got code %d diag %s", code, diag.String())
	}
}

func TestOpenRouterTimingDaysCap(t *testing.T) {
	var out, diag bytes.Buffer
	code := run([]string{"openrouter", "timing", "--days", "31"}, &out, &diag, provider.Reader{})
	if code != 1 || !strings.Contains(diag.String(), "capped at 30") {
		t.Fatalf("expected --days cap usage error, got code %d diag %s", code, diag.String())
	}
}
