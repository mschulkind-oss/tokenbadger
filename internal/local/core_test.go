package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoreRegressionSeparatePrivacySafeViews(t *testing.T) {
	d := t.TempDir()
	os.Chmod(d, 0700)
	record := `{"schemaVersion":1,"recordKind":"api_attempt","processRunId":"private-run","attemptId":"private-attempt","sessionId":"private-session","logicalRequestId":"private-logical","attemptKind":"generation","purpose":"assistant","api":"openai-completions","provider":"deepseek","transport":"http","streamProtocol":"sse","selectedModel":"deepseek-v4-flash","timing":{"startedAtUtc":"2026-10-03T12:00:00Z","completedOffsetMs":0},"effectiveSettings":{"reasoningMode":"disabled","streaming":true,"outputLimitTokens":42},"usage":{"output":0,"rawReports":[{"prompt_tokens":4,"secret":"credential-canary"}]},"actualApiHostname":"private.endpoint.invalid","outcome":"success","secret":"prompt-canary"}`
	os.WriteFile(filepath.Join(d, "attempts-1-12345678-1234-1234-1234-123456789abc-000001.jsonl"), []byte(record+"\n"), 0600)
	// JSON permits regression-first testing before Options grows the new field.
	var o Options
	json.Unmarshal([]byte(`{"PerformanceDirs":[`+quote(d)+`],"NoDefaults":true}`), &o)
	r := Scan(o)
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"transport_generation_attempt"`) {
		t.Fatal("missing standalone core attempts")
	}
	if len(r.Observations) != 0 {
		t.Fatal("core attempt entered accounting")
	}
	for _, s := range []string{"private-run", "private-attempt", "private-session", "private.endpoint.invalid", "credential-canary", "prompt-canary"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("unsafe output: %s", s)
		}
	}
}
func quote(s string) string { b, _ := json.Marshal(s); return string(b) }
