package main

import (
	"bytes"
	"encoding/json"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const piAttemptFixture = `{"schemaVersion":1,"recordKind":"api_attempt","processRunId":"run-canary","attemptId":"attempt-canary","sessionId":"session-canary","attemptKind":"generation","api":"openai-completions","purpose":"assistant","timing":{"startedAtUtc":"2026-10-03T12:00:00Z"},"outcome":"success"}`

func TestPerformanceCommandsSeparateEvidence(t *testing.T) {
	t.Setenv("PI_API_PERFORMANCE_DIR", "")
	d := t.TempDir()
	os.Chmod(d, 0700)
	os.WriteFile(filepath.Join(d, "attempts-1-12345678-1234-1234-1234-123456789abc-000001.jsonl"), []byte(piAttemptFixture+"\n"), 0600)
	flags := []string{"--no-default-homes", "--performance-dir", d, "--performance-repo", "music", "--repo", "music", "--since", "2026-10-03T00:00:00Z", "--as-of", "2026-10-03T23:59:59Z"}
	for _, command := range []string{"collect", "requests", "report", "sources"} {
		t.Run(command, func(t *testing.T) {
			out, diag := new(bytes.Buffer), new(bytes.Buffer)
			code := run(append([]string{command}, flags...), out, diag, provider.Reader{})
			if code != 0 {
				t.Fatalf("command failed %d: %s", code, diag)
			}
			var value any
			if json.Unmarshal(out.Bytes(), &value) != nil {
				t.Fatal("not JSON")
			}
			if !strings.Contains(out.String(), "pi_core_performance_v1") || strings.Contains(out.String(), d) || strings.Contains(out.String(), "run-canary") {
				t.Fatal("unsafe or absent transport projection")
			}
			if command != "sources" && !strings.Contains(out.String(), `"core_matched_attempts":`) {
				t.Fatal("no independent denominator")
			}
		})
	}
	// Public environment variable is only a path hint; explicit input overrides it.
	t.Setenv("PI_API_PERFORMANCE_DIR", d)
	if len(selectedPerformanceDirs(nil)) != 1 || selectedPerformanceDirs(homes{"/explicit"})[0] != "/explicit" {
		t.Fatal("environment default/override")
	}
}
func TestPerformanceMissingSourceExitAndScope(t *testing.T) {
	t.Setenv("PI_API_PERFORMANCE_DIR", "")
	for _, command := range []string{"collect", "requests", "report", "sources"} {
		out, diag := new(bytes.Buffer), new(bytes.Buffer)
		code := run([]string{command, "--no-default-homes", "--performance-dir", filepath.Join(t.TempDir(), "missing")}, out, diag, provider.Reader{})
		if code != 2 || !strings.Contains(out.String(), "source_failure") {
			t.Fatalf("%s missing source hidden: %d %s", command, code, out)
		}
	}
}

func TestPerformancePiDiscoveryPrecedence(t *testing.T) {
	home := t.TempDir()
	auto := filepath.Join(home, ".pi", ".yolo-sessions", "session-canary", "agent", "work-control", "--slug--", "transport-attempts")
	if err := os.MkdirAll(auto, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(auto, "attempts-1-12345678-1234-1234-1234-123456789abc-000001.jsonl"), []byte(piAttemptFixture+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"collect", "requests", "sources"} {
		args := []string{command, "--home", home, "--since", "2026-10-03T00:00:00Z", "--as-of", "2026-10-03T23:59:59Z"}
		check := func(want int, extra ...string) {
			t.Helper()
			var out, diag bytes.Buffer
			code := run(append(args, extra...), &out, &diag, provider.Reader{})
			body := out.String()
			if code != want || !strings.Contains(body, "pi_core_performance_v1") || strings.Contains(body, "session-canary") {
				t.Fatalf("%s: exit %d %s %s", command, code, diag.String(), body)
			}
			if command == "sources" && strings.Count(body, "pi_core_performance_v1") != 1 {
				t.Fatalf("expected exactly one core source: %s", body)
			}
			if command != "sources" && strings.Contains(body, "transport_generation_attempt") != (want == 0) {
				t.Fatalf("%s: exit %d %s %s", command, code, diag.String(), out.String())
			}
		}
		t.Setenv("PI_API_PERFORMANCE_DIR", "")
		check(0)
		t.Setenv("PI_API_PERFORMANCE_DIR", filepath.Join(home, "missing"))
		check(2)
		check(0, "--performance-dir", auto)
	}
}

func TestPerformanceEfficiencyWireCoverage(t *testing.T) {
	for facts, want := range []string{"wire_coverage=—", "wire_coverage=0.0%"} {
		var out bytes.Buffer
		renderEfficiencyBreakdownText(&out, ledger.SessionTimeBreakdownReport{TranscriptFacts: facts, Sessions: 1})
		if !strings.Contains(out.String(), want) {
			t.Fatalf("want %s for %d facts: %s", want, facts, out.String())
		}
	}
}
