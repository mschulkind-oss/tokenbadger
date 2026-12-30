package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, root, path, data string) {
	t.Helper()
	p := filepath.Join(root, path)
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
}
func run(root string) Result {
	return Scan(Options{NoDefaults: true, Homes: []Home{{Path: root, Repo: "projects/sample", Label: "fixture", Explicit: true}}, AsOf: time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)})
}
func TestClaudeBestOutputAndUnavailable(t *testing.T) {
	d := t.TempDir()
	p := "claude/projects/foo/a.jsonl"
	makeLine := func(out int) string {
		b, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-09-20T01:00:00Z", "message": map[string]any{"id": "m1", "model": "glm-5.3[1m]", "usage": map[string]int{"input_tokens": 0, "output_tokens": out, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}}})
		return string(b) + "\n"
	}
	put(t, d, p, makeLine(2)+makeLine(5))
	r := run(d)
	if len(r.Observations) != 1 || r.Duplicates != 1 || *r.Observations[0].Tokens.Output.Value != 5 || r.Observations[0].Tokens.Input.Value != nil || r.Observations[0].Tokens.Total.Value != nil {
		t.Fatalf("claude: %+v", r)
	}
}
func TestPiSessionAndWorkflowDedupe(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","id":"record","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","responseId":"gen_1","model":"m","provider":"p","usage":{"input":2,"output":3,"cacheRead":4,"cacheWrite":0,"totalTokens":9}}}` + "\n"
	put(t, d, "pi/agent/sessions/workspace/a.jsonl", line)
	put(t, d, "pi/workflows/projects/foo/runs/x/a/run-0/session.jsonl", line)
	put(t, d, "pi/workflows/projects/foo/runs/x.json", `{"tokenUsage":{"total":100}}`)
	r := run(d)
	if len(r.Observations) != 1 || r.Duplicates != 1 || *r.Observations[0].Tokens.Total.Value != 9 {
		t.Fatalf("pi: %+v", r)
	}
}
func TestCodexContainedCacheAndNoCumulative(t *testing.T) {
	d := t.TempDir()
	put(t, d, "codex/sessions/2026/a.jsonl", `{"type":"turn_context","payload":{"model":"gpt-test"}}`+"\n"+`{"type":"token_usage_record","timestamp":"2026-09-20T00:00:00Z","payload":{"response_id":"resp","usage":{"input_tokens":10,"cached_input_tokens":8,"output_tokens":3,"reasoning_output_tokens":2}}}`+"\n"+`{"type":"event_msg","payload":{"type":"token_count","last_token_usage":{"input_tokens":10}}}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || *r.Observations[0].Tokens.Total.Value != 13 || r.Observations[0].Model != "gpt-test" {
		t.Fatalf("codex: %+v", r)
	}
}
func TestCopilotFractionalPremiumIsRetained(t *testing.T) {
	d := t.TempDir()
	put(t, d, "copilot/session-state/abc/events.jsonl", `{"type":"session.shutdown","timestamp":"2026-09-20T00:00:00Z","data":{"totalPremiumRequests":2.5,"modelMetrics":{"m":{"usage":{"inputTokens":1,"outputTokens":1,"cacheReadTokens":0,"cacheWriteTokens":0}}}}}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].Premium == nil || *r.Observations[0].Premium != 2.5 || len(r.Warnings) != 0 {
		t.Fatalf("fractional premium must be kept, not dropped: %+v", r)
	}
}

// TestCopilotMessageOutputFallback covers the stores that never wrote a shutdown
// with modelMetrics: the per-message output tokens are the only usage left.
func TestCopilotMessageOutputFallback(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session.start","timestamp":"2026-09-20T00:00:00Z","data":{"selectedModel":"claude-opus-4.6"}}` + "\n" +
		`{"type":"assistant.message","timestamp":"2026-09-20T00:01:00Z","data":{"outputTokens":10}}` + "\n" +
		`{"type":"assistant.message","timestamp":"2026-09-20T00:02:00Z","data":{"outputTokens":5}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("want one output-only observation, got %+v", r.Observations)
	}
	o := r.Observations[0]
	if o.ID != ProtectedIdentity("abc")+"/message-output" || o.Provider != "github-copilot" || o.Model != "claude-opus-4.6" || o.Tokens.Output.Value == nil || *o.Tokens.Output.Value != 15 || o.Tokens.Total.Value == nil || *o.Tokens.Total.Value != 15 || o.Tokens.Input.Value != nil {
		t.Fatalf("message-output fallback: %+v", o)
	}
}

// TestCopilotShutdownSuppressesFallback proves a shutdown aggregate is never
// added to the message-level constituents it already covers.
func TestCopilotShutdownSuppressesFallback(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"assistant.message","timestamp":"2026-09-20T00:01:00Z","data":{"outputTokens":10}}` + "\n" +
		`{"type":"session.shutdown","timestamp":"2026-09-20T00:02:00Z","data":{"totalPremiumRequests":1,"modelMetrics":{"m":{"usage":{"inputTokens":1,"outputTokens":10,"cacheReadTokens":0,"cacheWriteTokens":0}}}}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].ID == ProtectedIdentity("abc")+"/message-output" {
		t.Fatalf("shutdown must suppress the message fallback: %+v", r.Observations)
	}
}

// TestCopilotCompactionFallback keeps compaction usage for a store with no
// shutdown metrics; cachedInput is contained in input, so Total is input+output.
func TestCopilotCompactionFallback(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session.compaction_complete","timestamp":"2026-09-20T00:01:00Z","data":{"compactionTokensUsed":{"input":100,"output":20,"cachedInput":60}}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("want one compaction observation, got %+v", r.Observations)
	}
	o := r.Observations[0]
	if o.Tokens.Input.Value == nil || *o.Tokens.Input.Value != 100 || o.Tokens.Output.Value == nil || *o.Tokens.Output.Value != 20 || o.Tokens.CacheRead.Value == nil || *o.Tokens.CacheRead.Value != 60 || o.Tokens.Total.Value == nil || *o.Tokens.Total.Value != 120 {
		t.Fatalf("compaction fallback: %+v", o)
	}
}

// TestCopilotFallbackSurvivesCache pins that the line-cache projection keeps
// the message/compaction fields the fallback reads, not just shutdown data.
func TestCopilotFallbackSurvivesCache(t *testing.T) {
	d := t.TempDir()
	cache := t.TempDir()
	line := `{"type":"assistant.message","timestamp":"2026-09-20T00:01:00Z","data":{"outputTokens":10}}` + "\n" +
		`{"type":"session.compaction_complete","timestamp":"2026-09-20T00:02:00Z","data":{"compactionTokensUsed":{"input":100,"output":20,"cachedInput":60}}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	homes := []Home{{Path: d, Repo: "projects/sample", Label: "fixture", Explicit: true}}
	asOf := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	first := Scan(Options{NoDefaults: true, Homes: homes, AsOf: asOf, CacheDir: cache})
	second := Scan(Options{NoDefaults: true, Homes: homes, AsOf: asOf, CacheDir: cache})
	if len(first.Observations) != 2 || len(second.Observations) != 2 {
		t.Fatalf("fallback lost across the cache: first=%+v second=%+v", first.Observations, second.Observations)
	}
	if *second.Observations[0].Tokens.Output.Value != 10 || *second.Observations[1].Tokens.Input.Value != 100 {
		t.Fatalf("cached fallback values diverged: %+v", second.Observations)
	}
}
func TestCopilotEmptyShutdownIsNotMalformed(t *testing.T) {
	d := t.TempDir()
	put(t, d, "copilot/session-state/abc/events.jsonl", `{"type":"session.shutdown","timestamp":"2026-09-20T00:00:00Z","data":{"totalPremiumRequests":0,"modelMetrics":{}}}`+"\n")
	r := run(d)
	if len(r.Observations) != 0 || len(r.Warnings) != 0 || r.Coverage[0].Rejected != 0 {
		t.Fatalf("empty shutdown is valid non-usage: %+v", r)
	}
}
func TestCopilotMapMetricsFromShutdown(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session.shutdown","timestamp":"2026-09-20T00:00:00Z","data":{"totalPremiumRequests":3,"modelMetrics":{"m":{"requests":{"cost":3},"usage":{"inputTokens":10,"outputTokens":2,"cacheReadTokens":7,"cacheWriteTokens":0}}}}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	put(t, d, "copilot-sessions/abc/events.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Duplicates != 1 || *r.Observations[0].Tokens.Total.Value != 12 || *r.Observations[0].Premium != 3 || r.Observations[0].ActualUSD != nil {
		t.Fatalf("map metrics: %+v", r)
	}
}
func TestClaudeBlocksMinutesApartStillOneResponse(t *testing.T) {
	d := t.TempDir()
	first := `{"type":"assistant","timestamp":"2026-09-20T00:00:00Z","message":{"id":"m1","model":"opus","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	final := `{"type":"assistant","timestamp":"2026-09-20T00:03:00Z","message":{"id":"m1","model":"opus","usage":{"input_tokens":1,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	put(t, d, "claude/projects/foo/a.jsonl", first+final)
	r := run(d)
	if len(r.Observations) != 1 || r.Duplicates != 1 || r.Conflicts != 0 || *r.Observations[0].Tokens.Output.Value != 5 {
		t.Fatalf("blocks not deduped: %+v", r)
	}
}
func TestCopilotSegmentsAndTwinStores(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session.shutdown","timestamp":"2026-09-20T00:00:00Z","data":{"totalPremiumRequests":2,"modelMetrics":[{"key":"m","value":{"requests":{"cost":2},"usage":{"inputTokens":10,"outputTokens":2,"cacheReadTokens":7,"cacheWriteTokens":0}}}]}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	put(t, d, "copilot-sessions/abc/events.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Duplicates != 1 || *r.Observations[0].Tokens.Total.Value != 12 || *r.Observations[0].Premium != 2 || r.Observations[0].ActualUSD != nil {
		t.Fatalf("copilot: %+v", r)
	}
}
func TestRejectPartialOversizeMalformedAndMissingIdentity(t *testing.T) {
	d := t.TempDir()
	put(t, d, "codex/sessions/2026/a.jsonl", strings.Repeat("x", maxLine+1)+"\n"+"not json\n"+`{"type":"token_usage_record","timestamp":"2026-09-20T00:00:00Z","payload":{"usage":{"output_tokens":1}}}`+"\n"+`{"type":"token_usage_record"`)
	r := run(d)
	if len(r.Observations) != 0 {
		t.Fatalf("invented usage: %+v", r)
	}
	codes := map[string]bool{}
	for _, w := range r.Warnings {
		codes[w.Code] = true
	}
	for _, code := range []string{"oversized_line", "parse_failure", "missing_identity_or_usage", "partial_file"} {
		if !codes[code] {
			t.Errorf("missing %s: %+v", code, r.Warnings)
		}
	}
}
func TestAbsentExplicitAndNoDefaults(t *testing.T) {
	r := run(filepath.Join(t.TempDir(), "missing"))
	if len(r.Warnings) != 1 || r.Warnings[0].Code != "source_failure" {
		t.Fatalf("missing: %+v", r)
	}
	empty := Scan(Options{NoDefaults: true})
	if len(empty.Warnings) != 0 || len(empty.Observations) != 0 {
		t.Fatalf("empty: %+v", empty)
	}
}
func TestNoConfigTraversalAndIdentityConflict(t *testing.T) {
	d := t.TempDir()
	put(t, d, "pi/config.jsonl", `{"type":"message"}`)
	base := `{"type":"message","id":"id","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","responseId":"gen_a","model":"%s","usage":{"output":2}}}` + "\n"
	put(t, d, "pi/agent/sessions/ws/a.jsonl", `{"type":"session","id":"s"}`+"\n"+strings.ReplaceAll(base, "%s", "one"))
	put(t, d, "pi/agent/sessions/ws/b.jsonl", `{"type":"session","id":"s"}`+"\n"+strings.ReplaceAll(base, "%s", "two"))
	r := run(d)
	if len(r.Observations) != 2 || r.Conflicts == 0 {
		t.Fatalf("conflict: %+v", r)
	}
}

func TestAntigravityPairedTranscriptsCountOnceWithoutTokens(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		put(t, d, "gemini/antigravity-cli/brain/uuid/.system_generated/logs/"+name, `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:00:00Z"}`+"\n")
	}
	r := run(d)
	// The pair counts once (transcript.jsonl wins over its _full mirror)
	// and enumerates as one session with tokens unknown, never invented.
	if len(r.Observations) != 1 || r.Observations[0].Tokens.Input.Value != nil || r.Observations[0].Tokens.Output.Value != nil {
		t.Fatalf("paired session must enumerate once with unknown tokens: %+v", r.Observations)
	}
	found := false
	for _, c := range r.Coverage {
		if c.Agent == "gemini" {
			found = true
			if c.Files != 1 || c.Units != 1 {
				t.Fatalf("paired sessions: %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("missing coverage: %+v", r)
	}
}

func TestStableFixedAsOfAndNoLeakedIdentity(t *testing.T) {
	d := t.TempDir()
	put(t, d, "codex/sessions/2026/z.jsonl", `{"type":"token_usage_record","timestamp":"2026-09-20T00:00:00Z","payload":{"response_id":"sensitive-id","usage":{"input_tokens":1,"output_tokens":2}}}`+"\n")
	put(t, d, "codex/sessions/2026/a.jsonl", `{"type":"token_usage_record","timestamp":"2026-09-26T00:00:00Z","payload":{"response_id":"later","usage":{"output_tokens":99}}}`+"\n")
	first, _ := json.Marshal(run(d))
	second, _ := json.Marshal(run(d))
	if string(first) != string(second) {
		t.Fatal("unstable fixed-input JSON")
	}
	if strings.Contains(string(first), "sensitive-id") || strings.Contains(string(first), d) || strings.Contains(string(first), "later") {
		t.Fatalf("leaked identity/path or future record: %s", first)
	}
}
func TestUnsupportedOlderLayoutWarns(t *testing.T) {
	d := t.TempDir()
	put(t, d, "codex/sessions/2026/a.jsonl", `{"type":"token_usage_record","timestamp":"2026-09-20T00:00:00Z","payload":{"response_id":"r","thread_token_usage":{"output_tokens":8}}}`+"\n")
	r := run(d)
	if len(r.Observations) != 0 || len(r.Warnings) != 1 || r.Warnings[0].Code != "unsupported_format" {
		t.Fatalf("older layout: %+v", r)
	}
}

func TestExtractActualUSDFromProviderRawCost(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","id":"msg1","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","responseId":"gen_1","model":"m","provider":"openrouter","usage":{"input":10,"output":20,"provider":{"raw":{"cost":0.00063653352}},"cost":{"total":0.000649524}}}}` + "\n"
	put(t, d, "pi/agent/sessions/s.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].ActualUSD == nil || *r.Observations[0].ActualUSD != "0.00063653352" || r.Observations[0].ActualUSDSource != ActualUSDSourceProviderRawCost {
		t.Fatalf("expected raw cost priority: %+v", r)
	}
}

func TestExtractActualUSDFromCostTotalFallback(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","id":"msg2","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","responseId":"gen_2","model":"m","provider":"deepseek","usage":{"input":10,"output":20,"cost":{"total":0.001981422}}}}` + "\n"
	put(t, d, "pi/agent/sessions/s.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].ActualUSD == nil || *r.Observations[0].ActualUSD != "0.001981422" || r.Observations[0].ActualUSDSource != ActualUSDSourceUsageCostTotal {
		t.Fatalf("expected cost.total fallback: %+v", r)
	}
}

func TestExtractActualUSDDirectCostNumber(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","id":"msg3","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","responseId":"gen_3","model":"m","provider":"deepseek","usage":{"input":10,"output":20,"cost":0.00239274}}}` + "\n"
	put(t, d, "pi/agent/sessions/s.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].ActualUSD == nil || *r.Observations[0].ActualUSD != "0.00239274" || r.Observations[0].ActualUSDSource != ActualUSDSourceUsageCost {
		t.Fatalf("expected direct cost number: %+v", r)
	}
}

func TestExtractActualUSDAbsentCostHasNoSource(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","id":"msg4","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","responseId":"gen_4","model":"m","provider":"deepseek","usage":{"input":10,"output":20,"cost":{"total":null}}}}` + "\n"
	put(t, d, "pi/agent/sessions/s.jsonl", line)
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].ActualUSD != nil || r.Observations[0].ActualUSDSource != "" {
		t.Fatalf("expected no actual USD source, got %+v", r)
	}
}
