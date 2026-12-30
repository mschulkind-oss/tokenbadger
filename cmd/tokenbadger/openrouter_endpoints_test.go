package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestRunOpenRouterEndpointsHelp(t *testing.T) {
	var out, diag bytes.Buffer
	rc := runOpenRouterEndpoints([]string{"--help"}, &out, &diag, provider.Reader{})
	if rc != 0 {
		t.Fatalf("expected rc 0 for --help, got %d", rc)
	}
}

func TestRunOpenRouterEndpointsEvents(t *testing.T) {
	durableDir := t.TempDir()

	// Pre-populate some events
	events := []provider.EndpointEvent{
		{
			Timestamp:    time.Now().UTC(),
			Model:        "deepseek/deepseek-v4.1-flash-1017",
			EventType:    "vanished",
			Tag:          "ionstream/flex",
			ProviderName: "Ionstream",
			Summary:      "Endpoint vanished from active listing",
		},
	}
	if err := provider.AppendEndpointEvents(durableDir, events); err != nil {
		t.Fatalf("AppendEndpointEvents failed: %v", err)
	}

	// Test text display
	var out, diag bytes.Buffer
	rc := runOpenRouterEndpoints([]string{"--events", "--durable-dir", durableDir}, &out, &diag, provider.Reader{})
	if rc != 0 {
		t.Fatalf("expected rc 0, got %d (diag: %s)", rc, diag.String())
	}
	if !strings.Contains(out.String(), "ionstream/flex") {
		t.Errorf("expected output to contain 'ionstream/flex', got:\n%s", out.String())
	}
	if !strings.Contains(out.String(), events[0].Model) {
		t.Fatal("event table missing model identity")
	}
	if !strings.Contains(out.String(), "VANISHED") {
		t.Errorf("expected output to contain 'VANISHED', got:\n%s", out.String())
	}

	// Test JSON display
	out.Reset()
	diag.Reset()
	rc = runOpenRouterEndpoints([]string{"--events", "--json", "--durable-dir", durableDir}, &out, &diag, provider.Reader{})
	if rc != 0 {
		t.Fatalf("expected rc 0, got %d (diag: %s)", rc, diag.String())
	}
	if !strings.Contains(out.String(), `"event_type": "vanished"`) {
		t.Errorf("expected json output to contain event_type vanished, got:\n%s", out.String())
	}
}

func TestRunOpenRouterEndpointsOnceWithMock(t *testing.T) {
	durableDir := t.TempDir()

	mockResp := `{
		"data": {
			"id": "deepseek/deepseek-v4.1-flash-1017",
			"name": "DeepSeek V4.1 Flash 1017",
			"endpoints": [
				{
					"name": "StreamLake | :nitro",
					"provider_name": "StreamLake",
					"tag": "streamlake/nitro",
					"status": 0,
					"uptime_day": 0.99,
					"uptime_week": 0.99,
					"uptime_month": 0.99,
					"pricing": {
						"prompt": "0.00000015",
						"completion": "0.0000006",
						"input_cache_read": "0.000000003"
					}
				},
				{
					"name": "DeepInfra",
					"provider_name": "DeepInfra",
					"tag": "deepinfra/fp8",
					"status": 0,
					"pricing": {
						"prompt": "0.0000002",
						"completion": "0.0000008",
						"input_cache_read": "0.00000001"
					}
				}
			]
		}
	}`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/endpoints") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(mockResp))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	reader := provider.Reader{
		Client: ts.Client(),
	}

	// Step 1: Run --once (first poll, creates snapshot)
	var out, diag bytes.Buffer
	rc := runOpenRouterEndpoints([]string{
		"--once",
		"--durable-dir", durableDir,
		"--openrouter-url", ts.URL,
	}, &out, &diag, reader)

	if rc != 0 {
		t.Fatalf("expected rc 0, got %d (diag: %s)", rc, diag.String())
	}
	outStr := out.String()
	if !strings.Contains(outStr, "streamlake/nitro") {
		t.Errorf("expected table to contain streamlake/nitro, got:\n%s", outStr)
	}
	if !strings.Contains(outStr, "NOTICE: 'ionstream/flex' is currently MISSING") {
		t.Errorf("expected notice about missing ionstream/flex, got:\n%s", outStr)
	}

	// Verify snapshot was created
	snapPath := filepath.Join(durableDir, "openrouter_endpoints_latest.json")
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatalf("snapshot file was not created: %v", err)
	}

	// Step 2: Run with --json flag
	out.Reset()
	diag.Reset()
	rc = runOpenRouterEndpoints([]string{
		"--once",
		"--json",
		"--durable-dir", durableDir,
		"--openrouter-url", ts.URL,
	}, &out, &diag, reader)
	if rc != 0 {
		t.Fatalf("expected rc 0 for --json, got %d", rc)
	}
	if !strings.Contains(out.String(), `"tag": "streamlake/nitro"`) {
		t.Errorf("expected JSON output with streamlake/nitro, got:\n%s", out.String())
	}
}

func TestRunOpenRouterEndpointsRejectsNonPositiveInterval(t *testing.T) {
	for _, iv := range []string{"0s", "-5s"} {
		var out, diag bytes.Buffer
		rc := runOpenRouterEndpoints([]string{"--interval", iv, "--durable-dir", t.TempDir()}, &out, &diag, provider.Reader{})
		if rc != 1 {
			t.Fatalf("--interval=%s exit = %d, want 1", iv, rc)
		}
		if !strings.Contains(diag.String(), "invalid --interval") {
			t.Fatalf("--interval=%s diag = %q, want invalid --interval", iv, diag.String())
		}
	}
}
