package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestSDKPublicCommandsAndCompleteCompareInput(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/runs")
	os.MkdirAll(p, 0700)
	records := map[string]any{}
	for _, phase := range []string{"started", "closed"} {
		records[phase] = map[string]any{"schemaVersion": 1, "recordKind": "workflow_request_observation", "source": "pi-dynamic-workflows", "accountingRole": "request_evidence", "recordId": "private-" + phase, "observationId": "private-observation", "sdkInvocationId": "private-invocation", "sessionId": "private-session", "phase": phase, "granularity": "sdk_stream_invocation", "requestedProvider": "deepseek", "requestedModel": "deepseek-v4.1-flash", "outcome": "success", "content": "PRIVATE SENTINEL", "usage": map[string]any{"output": map[string]any{"value": 200, "status": "sdk_normalized"}}, "timing": map[string]any{"processClockId": "private-clock", "startedAtUtc": "2026-10-03T00:00:00Z", "startedAtMonotonicMs": 100, "startBoundary": "sdk_stream_invocation", "completedOffsetMs": 1000, "completionBoundary": "sdk_stream_result"}, "transportLink": map[string]any{"activation": "enabled"}}
	}
	b, _ := json.Marshal(map[string]any{"runId": "private-run", "requestObservations": records})
	os.WriteFile(filepath.Join(p, "r.json"), b, 0600)
	cache := filepath.Join(d, "cache")
	input := filepath.Join(d, "collect.json")
	for _, command := range []string{"collect", "requests", "report"} {
		args := []string{command, "--home", d, "--cache-dir", cache, "--since", "2026-10-03T00:00:00Z", "--as-of", "2026-10-03T01:00:00Z"}
		if command != "report" {
			args = append(args, "--limit", "0")
		}
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag, provider.Reader{}); code != 0 {
			t.Fatal(command, code, diag.String())
		}
		if !strings.Contains(out.String(), `"sdk_observations"`) || !strings.Contains(out.String(), "paired") || !strings.Contains(out.String(), "uncollected_opt_in_core_attempts") {
			t.Fatal(command, out.String())
		}
		for _, secret := range []string{"private-observation", "private-invocation", "private-session", "private-clock", "PRIVATE SENTINEL", d} {
			if strings.Contains(out.String(), secret) {
				t.Fatal("public privacy", secret)
			}
		}
		if command == "collect" {
			os.WriteFile(input, out.Bytes(), 0600)
		}
	}
	entries, _ := os.ReadDir(cache)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(cache, e.Name()))
		if strings.Contains(string(b), "private-") || strings.Contains(string(b), "PRIVATE SENTINEL") || strings.Contains(string(b), d) {
			t.Fatal("cache privacy")
		}
	}
	for _, format := range []string{"json", "text"} {
		var out, diag bytes.Buffer
		code := run([]string{"compare", "--input", input, "--since", "2026-10-03T00:00:00Z", "--as-of", "2026-10-03T01:00:00Z", "--format", format}, &out, &diag, provider.Reader{})
		if code != 2 || out.Len() == 0 {
			t.Fatal(code, diag.String())
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"requests", "--home", d, "--since", "2026-10-04T00:00:00Z", "--as-of", "2026-10-05T00:00:00Z", "--limit", "0"}, &out, &diag, provider.Reader{}); code != 2 {
		t.Fatal("window no evidence", code)
	}
}
