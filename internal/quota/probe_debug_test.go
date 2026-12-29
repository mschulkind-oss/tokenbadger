package quota

// Verbose per-probe debug log (quota_probe_debug.jsonl): one record per probe
// attempt with the FULL untruncated redacted payload, per-plan parse outcomes
// and edge-decision context, plus a per-tick summary. These tests define the
// contract; the implementation lives in probe_debug.go (types/redaction) with
// capture in probe.go (WithDebug variants) and writing in tracker.go (Tick).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// debugTestTracker builds a tracker over a temp durable dir with the given
// prober, mirroring the quota_test.go setup idiom.
func debugTestTracker(t *testing.T, prober Prober) (*Tracker, string) {
	t.Helper()
	tmpDir := t.TempDir()
	reg, err := NewRegistry(filepath.Join(tmpDir, "config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	reg.SetDurableDir(tmpDir)
	tr, err := NewTracker(reg, prober)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	if err := tr.SetDurableDir(tmpDir); err != nil {
		t.Fatalf("tracker SetDurableDir: %v", err)
	}
	return tr, tmpDir
}

// readDebugRecords loads every quota_probe_debug.jsonl row as a generic map.
func readDebugRecords(t *testing.T, tr *Tracker) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(tr.ProbeDebugLogPath())
	if err != nil {
		t.Fatalf("read debug log: %v", err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("debug row is not valid JSON: %v", err)
		}
		out = append(out, row)
	}
	return out
}

// A bulk payload larger than the 4096B telemetry cap must survive intact in
// the debug log: the tail sentinel planted past the cap proves no truncation.
func TestProbeDebugPreservesFullPayloadUntruncated(t *testing.T) {
	sentinel := "TAIL-SENTINEL-ABC123-XYZ"
	padding := strings.Repeat("p", maxRawPayloadBytes+4096) + sentinel
	payload := `{"plan_type":"pro","notes":"` + padding + `","rate_limit":{"primary_window":{"used_percent":2,"limit_window_seconds":18000,"reset_after_seconds":14400}}}`
	if len(payload) <= maxRawPayloadBytes {
		t.Fatalf("test setup: payload %d bytes does not exceed cap %d", len(payload), maxRawPayloadBytes)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "test-codex-token")
	t.Setenv("OPENAI_CODEX_USAGE_URL", srv.URL)

	tr, _ := debugTestTracker(t, NewDefaultProber(nil))
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	rows := readDebugRecords(t, tr)
	found := false
	for _, row := range rows {
		if p, _ := row["payload_full"].(string); strings.Contains(p, sentinel) {
			found = true
			if !strings.Contains(p, padding) {
				t.Fatalf("payload_full truncated: full padding not preserved")
			}
		}
	}
	if !found {
		t.Fatalf("no debug record carries the full untruncated payload (sentinel %q missing)", sentinel)
	}
}

// Credential-shaped keys must be redacted recursively in JSON payloads and in
// plain-text fallbacks; the planted values must never reach the log.
func TestProbeDebugRedactsNestedTokenKeys(t *testing.T) {
	fake1 := "PLANTED-FAKE-TOKEN-ALPHA-111"
	fake2 := "PLANTED-FAKE-TOKEN-BETA-222"
	nested := `{"entries": [{"id": "x", "auth": {"access_token": "` + fake1 + `", "deep": {"api_key": "` + fake2 + `"}}}]}`
	if got := redactForDebug(nested); strings.Contains(got, fake1) || strings.Contains(got, fake2) {
		t.Fatalf("nested JSON token values survived redaction: %q", got)
	}
	if got := redactForDebug(nested); !strings.Contains(got, "REDACTED") {
		t.Fatalf("redaction marker missing: %q", got)
	}

	fake3 := "PLANTED-FAKE-TOKEN-GAMMA-333"
	plain := "something failed api_key=" + fake3 + " retry later"
	if got := redactForDebug(plain); strings.Contains(got, fake3) {
		t.Fatalf("plain-text token survived redaction: %q", got)
	}
}

func TestProbeDebugRedactsBearerAndAuthorizationTokens(t *testing.T) {
	bearerTok := "eyJhbGciOiJIUzI1NiJ9.PLANTED-BEARER-PAYLOAD.sig_123"
	authTok := "eyJhbGciOiJSUzI1NiJ9.PLANTED-AUTH-PAYLOAD.sig_456"

	cases := []struct {
		name  string
		input string
		token string
	}{
		{
			name:  "standalone Bearer token",
			input: "upstream error: Bearer " + bearerTok + " rejected",
			token: bearerTok,
		},
		{
			name:  "Authorization Bearer header",
			input: "request failed with Authorization: Bearer " + authTok + " (401)",
			token: authTok,
		},
		{
			name:  "lowercase authorization bearer",
			input: "authorization=bearer " + authTok,
			token: authTok,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactForDebug(tc.input)
			if strings.Contains(got, tc.token) {
				t.Fatalf("%s survived redaction: %q", tc.name, got)
			}
			if !strings.Contains(got, redactedReplacement) {
				t.Fatalf("%s missing redaction marker: %q", tc.name, got)
			}
		})
	}
}

// A failed probe (no mock snapshot for any plan) must still leave a debug
// record naming the error and the attempt duration; Tick itself stays green.
func TestProbeDebugFailedProbeStillRecorded(t *testing.T) {
	tr, _ := debugTestTracker(t, &MockProber{Snapshots: map[string]*QuotaSnapshot{}})

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick with failing prober must not fail: %v", err)
	}

	rows := readDebugRecords(t, tr)
	if len(rows) == 0 {
		t.Fatalf("failed probe left no debug record")
	}
	sawFailure := false
	for _, row := range rows {
		kind, _ := row["kind"].(string)
		if kind == "tick_summary" {
			continue // covered by its own totals; not a probe attempt
		}
		if s, _ := row["success"].(bool); !s {
			sawFailure = true
			if e, _ := row["error"].(string); e == "" {
				t.Fatalf("failure record carries no error: %v", row)
			}
			if _, ok := row["duration_secs"]; !ok {
				t.Fatalf("failure record carries no duration: %v", row)
			}
		}
	}
	if !sawFailure {
		t.Fatalf("no failure debug record found: %v", rows)
	}
}

// Edge decisions must be recorded per plan: a changed percent is an edge, an
// unchanged plan is no_change, and the first tick is first_snapshot.
func TestProbeDebugEdgeDecisions(t *testing.T) {
	now := time.Now().UTC()
	mp := &MockProber{Snapshots: map[string]*QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: now, UsedPercent: 30.0, WindowMinutes: 10080},
	}}
	tr, _ := debugTestTracker(t, mp)

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	mp.Snapshots["openai-codex"] = &QuotaSnapshot{Plan: "openai-codex", Timestamp: now, UsedPercent: 31.0, WindowMinutes: 10080}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("tick 2: %v", err)
	}

	rows := readDebugRecords(t, tr)
	decisions := map[string]string{}
	for _, row := range rows {
		outs, _ := row["plan_outcomes"].([]any)
		for _, o := range outs {
			om, _ := o.(map[string]any)
			p, _ := om["plan"].(string)
			d, _ := om["decision"].(string)
			if p != "" && d != "" {
				decisions[p] = d
			}
		}
	}
	if decisions["openai-codex"] != "edge_percent" {
		t.Fatalf("expected edge_percent for changed plan, got %q (all: %v)", decisions["openai-codex"], decisions)
	}
}

// A debug log that cannot be written (path is a directory) must not break the
// tick: telemetry still lands and Tick returns success.
func TestProbeDebugWriteFailureDoesNotBreakTick(t *testing.T) {
	now := time.Now().UTC()
	mp := &MockProber{Snapshots: map[string]*QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: now, UsedPercent: 30.0},
	}}
	tr, _ := debugTestTracker(t, mp)
	if err := tr.SetProbeDebugLog(t.TempDir()); err != nil { // a directory: opens fail
		t.Fatalf("SetProbeDebugLog: %v", err)
	}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick must succeed when the debug log is unwritable: %v", err)
	}
	raw, err := os.ReadFile(tr.TelemetryLogPath())
	if err != nil || len(raw) == 0 {
		t.Fatalf("telemetry must still be written when debug fails: err=%v len=%d", err, len(raw))
	}
}

// End to end: a credential planted in the live probe response must not appear
// anywhere in the debug log file.
func TestProbeDebugPlantedTokenNeverInLog(t *testing.T) {
	fake := "PLANTED-LIVE-TOKEN-ZETA-999-" + "s3cr3t"
	payload := `{"plan_type":"pro","access_token":"` + fake + `","rate_limit":{"primary_window":{"used_percent":2,"limit_window_seconds":18000,"reset_after_seconds":14400}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "test-codex-token")
	t.Setenv("OPENAI_CODEX_USAGE_URL", srv.URL)

	tr, _ := debugTestTracker(t, NewDefaultProber(nil))
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	raw, err := os.ReadFile(tr.ProbeDebugLogPath())
	if err != nil {
		t.Fatalf("read debug log: %v", err)
	}
	if strings.Contains(string(raw), fake) {
		t.Fatalf("planted token appears verbatim in the debug log")
	}
}
