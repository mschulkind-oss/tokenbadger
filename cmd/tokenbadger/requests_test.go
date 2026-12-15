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

func TestRequestsCommand(t *testing.T) {
	d := t.TempDir()
	dir := filepath.Join(d, "pi", "agent", "sessions", "work")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session","id":"private-session"}` + "\n" + `{"type":"message","id":"a","timestamp":"2026-10-02T20:00:00Z","message":{"role":"assistant","provider":"deepseek","model":"deepseek-flash","content":"SECRET","usage":{"input":1,"output":3,"cacheRead":2,"cacheWrite":0},"tokRate":{"schema":1,"decodeRate":123}}}` + "\n" + `{"type":"message","id":"b","timestamp":"2026-10-02T21:00:00Z","message":{"role":"assistant","provider":"deepseek","model":"deepseek-flash","usage":{"input":1,"output":5,"cacheRead":2,"cacheWrite":0}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	code := run([]string{"requests", "--home", d, "--limit", "1", "--since", "2026-10-02T19:00:00Z", "--as-of", "2026-10-03T00:00:00Z"}, &out, &diag, provider.Reader{})
	if code != 0 || strings.Contains(out.String(), "SECRET") || strings.Contains(out.String(), "private-session") || !strings.Contains(out.String(), `"matched": 2`) || !strings.Contains(out.String(), `"output"`) || strings.Contains(out.String(), `"decodeRate": 123`) {
		t.Fatalf("code %d output %s diag %s", code, out.String(), diag.String())
	}
	for _, args := range [][]string{{"requests", "--limit", "-1"}, {"requests", "--since", "bad"}, {"requests", "--agent", "invalid"}, {"requests", "--repo", "nonexistent-repo-xyz"}} {
		out.Reset()
		diag.Reset()
		if run(args, &out, &diag, provider.Reader{}) == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestSourcesAndStableKeys(t *testing.T) {
	d := t.TempDir()
	var out, diag bytes.Buffer
	if code := run([]string{"sources", "--home", d}, &out, &diag, provider.Reader{}); code != 0 || strings.Contains(out.String(), d) || !strings.Contains(out.String(), "source_key") {
		t.Fatalf("sources %d: %s %s", code, out.String(), diag.String())
	}
	k1, k2 := opaqueKey("home", "session"), opaqueKey("home", "session")
	if k1 != k2 || k1 == opaqueKey("other", "session") || opaqueKey("ab", "c") == opaqueKey("a", "bc") {
		t.Fatal("unstable or unscoped keys")
	}
}

func TestPiTransportBeforeLimits(t *testing.T) {
	t.Setenv("PI_API_PERFORMANCE_DIR", "")
	home := t.TempDir()
	agent := filepath.Join(home, "pi", "agent")
	sessions := filepath.Join(agent, "sessions", "work")
	core := filepath.Join(agent, "transport-attempts")
	for _, dir := range []string{sessions, core} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data := `{"type":"session","id":"private-session"}
{"type":"message","id":"a","timestamp":"2023-11-14T22:13:20Z","message":{"role":"assistant","provider":"p","model":"m","usage":{"output":3},"tokRate":{"schema":1,"endedAt":1700000000000}}}
{"type":"message","id":"b","timestamp":"2023-11-14T22:13:25Z","message":{"role":"assistant","provider":"p","model":"m","usage":{"output":3},"tokRate":{"schema":1,"endedAt":1700000005000}}}
`
	if err := os.WriteFile(filepath.Join(sessions, "session.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	first := `{"schemaVersion":1,"recordKind":"api_attempt","processRunId":"run","attemptId":"one","sessionId":"private-session","attemptKind":"generation","api":"openai-responses","purpose":"assistant","provider":"p","selectedModel":"m","timing":{"startedAtUtc":"2023-11-14T22:13:19Z","completedOffsetMs":1000,"completionBoundary":"adapter_terminal"},"usage":{"output":3},"outcome":"success"}` + "\n"
	second := strings.NewReplacer(`"one"`, `"two"`, "13:19Z", "13:24Z").Replace(first)
	if err := os.WriteFile(filepath.Join(core, "attempts-1-12345678-1234-1234-1234-123456789abc-000001.jsonl"), []byte(first+second), 0600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(t.TempDir(), "cache")
	for _, cmd := range []string{"requests", "collect"} {
		var out, diag bytes.Buffer
		code := run([]string{cmd, "--agent", "pi", "--home", home, "--limit", "1", "--cache-dir", cache, "--since", "2023-11-14T22:00:00Z", "--as-of", "2023-11-14T23:00:00Z"}, &out, &diag, provider.Reader{})
		var payload struct {
			Coverage []struct {
				Heuristic *struct {
					Pairs int `json:"pairs"`
				} `json:"heuristic"`
			} `json:"pi_transport_coverage"`
			Limited     bool `json:"limited"`
			CoreLimited bool `json:"core_limited"`
		}
		if code != 0 || json.Unmarshal(out.Bytes(), &payload) != nil || !payload.Limited || !payload.CoreLimited || len(payload.Coverage) != 1 || payload.Coverage[0].Heuristic == nil || payload.Coverage[0].Heuristic.Pairs != 2 || strings.Contains(out.String(), "private-session") {
			t.Fatalf("%s code=%d: %s %s", cmd, code, out.String(), diag.String())
		}
	}
}
