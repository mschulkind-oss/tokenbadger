package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func TestPiPerformanceAndScope(t *testing.T) {
	d := t.TempDir()
	put(t, d, "pi/agent/sessions/work/session.jsonl", `{"type":"session","id":"private-session"}`+"\n"+`{"type":"message","id":"record","timestamp":"2026-10-02T20:00:00Z","message":{"role":"assistant","model":"deepseek-flash","provider":"deepseek","responseId":"private-response","content":"SECRET CONTENT","credential":"SECRET KEY","usage":{"input":100,"output":200,"cacheRead":900,"cacheWrite":0},"tokRate":{"schema":1,"anchoredBy":"turn_start","ratesFrom":"usage","turnStartedAt":1000,"assistantStartedAt":1100,"firstDeltaAt":1200,"lastDeltaAt":2200,"endedAt":2300,"outputTokens":200,"decodeSpanMs":1000,"decodeRate":200,"ttftMs":200,"amortizedRate":166.7,"credential":"SECRET KEY"}}}`+"\n")
	r := Scan(Options{Homes: []Home{{Path: d, Repo: "code/music", Label: "music"}}, NoDefaults: true, Repo: "music", Agent: "pi", Since: time.Date(2026, 10, 2, 19, 0, 0, 0, time.UTC)})
	if len(r.Observations) != 1 {
		t.Fatalf("observations: %+v", r)
	}
	p := r.Observations[0].Performance
	if p == nil || p.DecodeRate == nil || *p.DecodeRate != 200 || p.FirstDeltaAt == nil || *p.FirstDeltaAt != 1200 {
		t.Fatalf("timing: %+v", p)
	}
	b, _ := json.Marshal(r)
	for _, secret := range []string{"SECRET", "private-session", "private-response"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
	if got := Scan(Options{Homes: []Home{{Path: d, Repo: "code/music"}}, NoDefaults: true, Repo: "other"}); len(got.Observations) != 0 {
		t.Fatal("repo filter ignored")
	}
	if got := Scan(Options{Homes: []Home{{Path: d}}, NoDefaults: true, Since: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)}); len(got.Observations) != 0 {
		t.Fatal("since filter ignored")
	}
}

func TestPerformanceMissingAndMalformed(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `{"schema":2,"decodeRate":1}`, `{"schema":1,"decodeRate":-1}`, `{"schema":1,"decodeRate":"bad"}`} {
		p := parsePerformance(json.RawMessage(raw))
		if p != nil && p.DecodeRate != nil {
			t.Fatalf("accepted invalid timing: %s", raw)
		}
	}
}

func TestLocalPiHomeDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOKENBADGER_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv(config.CollectorRootsEnv, "")
	if err := os.MkdirAll(filepath.Join(home, ".pi", "agent", "sessions"), 0o755); err != nil {
		t.Fatalf("mkdir pi home: %v", err)
	}
	want := filepath.Join(home, ".pi")
	for _, h := range DefaultHomes() {
		if h.Path == want && h.Repo == "LOCAL" {
			return
		}
	}
	t.Fatal("current Pi home not discovered from configured roots")
}

func TestTimingNullIsUnavailable(t *testing.T) {
	p := parsePerformance(json.RawMessage(`{"schema":1,"firstDeltaAt":null,"turnMs":null,"decodeRate":0}`))
	if p == nil || p.FirstDeltaAt != nil || p.TurnMS != nil || p.DecodeRate == nil || *p.DecodeRate != 0 {
		t.Fatalf("null/zero semantics: %+v", p)
	}
}

func TestSinceAppliesToCopilot(t *testing.T) {
	d := t.TempDir()
	put(t, d, "copilot/session-state/s/events.jsonl", `{"type":"session.shutdown","timestamp":"2026-10-01T00:00:00Z","data":{"totalPremiumRequests":1,"modelMetrics":{"m":{"usage":{"inputTokens":2,"outputTokens":3,"cacheReadTokens":0,"cacheWriteTokens":0}}}}}`+"\n")
	r := Scan(Options{Homes: []Home{{Path: d}}, NoDefaults: true, Agent: "copilot", Since: time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)})
	if len(r.Observations) != 0 {
		t.Fatal("old copilot record included")
	}
}

func TestPerformanceBoundaryVsProvenance(t *testing.T) {
	p := parsePerformance(json.RawMessage(`{"schema":1,"decodeRate":100}`))
	if p == nil || p.Boundary == "" || p.Provenance != "" {
		t.Fatalf("expected boundary without invented provenance, got %+v", p)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), `"provenance"`) {
		t.Fatalf("absent provenance must be omitted from JSON: %s", b)
	}
	pWithProv := parsePerformance(json.RawMessage(`{"schema":1,"decodeRate":100,"provenance":"sdk_reported"}`))
	if pWithProv == nil || pWithProv.Provenance != "sdk_reported" || pWithProv.Boundary == "" {
		t.Fatalf("expected producer provenance preserved alongside boundary, got %+v", pWithProv)
	}
}
