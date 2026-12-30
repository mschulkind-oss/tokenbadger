package extract

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

var claudeCtx = event.FileContext{Harness: event.Claude, Session: "ctx-sess", Agent: "ctx-agent"}

func i64(v int64) *int64 { return &v }

func eqp(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestClaudeResponse(t *testing.T) {
	const full = `{"type":"assistant","sessionId":"s1","agentId":"a1","timestamp":"2026-11-01T10:00:00.123Z","cwd":"/w","requestedModel":"claude-x","message":{"id":"msg_1","model":"claude-x-1","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":9,"cache_creation":{"ephemeral_5m_input_tokens":4,"ephemeral_1h_input_tokens":5},"service_tier":"standard"}}}`
	l := ClaudeLine(claudeCtx, []byte(full))
	if len(l.Responses) != 1 || l.Cwd != "/w" || l.Skip != event.SkipNone {
		t.Fatalf("line: %+v", l)
	}
	r := l.Responses[0]
	if r.Run != (event.RunKey{Harness: event.Claude, Session: "s1", Agent: "a1"}) {
		t.Errorf("run %+v", r.Run)
	}
	if r.ID != "msg_1" || r.Model != "claude-x-1" || r.WireModel != "claude-x" || r.Tier != "standard" || !r.Terminal || r.Bedrock {
		t.Errorf("fields %+v", r)
	}
	if !r.HasTime || !r.At.Equal(time.Date(2026, 11, 1, 10, 0, 0, 123000000, time.UTC)) {
		t.Errorf("time %v %v", r.At, r.HasTime)
	}
	tk := r.Tokens
	if !eqp(tk.Input, i64(1)) || !eqp(tk.Output, i64(2)) || !eqp(tk.CacheRead, i64(3)) ||
		!eqp(tk.CacheWrite5m, i64(4)) || !eqp(tk.CacheWrite1h, i64(5)) {
		t.Errorf("tokens %+v", tk)
	}
	if tk.CacheWriteUnsplit != nil {
		t.Errorf("unsplit must be nil when the split is present")
	}
}

func TestClaudeCacheWriteShapes(t *testing.T) {
	tests := []struct {
		name, usage     string
		w5, w1, unsplit *int64
	}{
		{"unsplit only", `"cache_creation_input_tokens":7`, nil, nil, i64(7)},
		{"empty cache_creation object", `"cache_creation_input_tokens":7,"cache_creation":{}`, nil, nil, i64(7)},
		{"only 5m", `"cache_creation_input_tokens":7,"cache_creation":{"ephemeral_5m_input_tokens":7}`, i64(7), nil, nil},
		{"only 1h", `"cache_creation":{"ephemeral_1h_input_tokens":6}`, nil, i64(6), nil},
		{"none", `"input_tokens":1`, nil, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			line := `{"type":"assistant","message":{"id":"m","usage":{` + tc.usage + `}}}`
			l := ClaudeLine(claudeCtx, []byte(line))
			if len(l.Responses) != 1 {
				t.Fatalf("%+v", l)
			}
			tk := l.Responses[0].Tokens
			if !eqp(tk.CacheWrite5m, tc.w5) || !eqp(tk.CacheWrite1h, tc.w1) || !eqp(tk.CacheWriteUnsplit, tc.unsplit) {
				t.Errorf("tokens %+v", tk)
			}
		})
	}
}

func TestClaudeIdentityFallbackAndStop(t *testing.T) {
	l := ClaudeLine(claudeCtx, []byte(`{"type":"assistant","message":{"id":"m","stop_reason":null,"usage":{"output_tokens":1}}}`))
	r := l.Responses[0]
	if r.Run != (event.RunKey{Harness: event.Claude, Session: "ctx-sess", Agent: "ctx-agent"}) {
		t.Errorf("run %+v", r.Run)
	}
	if r.Terminal || r.HasTime {
		t.Errorf("terminal/time %+v", r)
	}
}

func TestClaudeBedrock(t *testing.T) {
	tests := []struct {
		name, line string
		want       bool
	}{
		{"id prefix", `{"type":"assistant","message":{"id":"msg_bdrk_1","usage":{}}}`, true},
		{"wire id", `{"type":"assistant","requestedModel":"us.anthropic.claude-x","message":{"id":"m","usage":{}}}`, true},
		{"provider", `{"type":"assistant","provider":"amazon-bedrock","message":{"id":"m","usage":{}}}`, true},
		{"none", `{"type":"assistant","requestedModel":"claude-x","message":{"id":"msg_01","usage":{}}}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := ClaudeLine(claudeCtx, []byte(tc.line))
			if len(l.Responses) != 1 || l.Responses[0].Bedrock != tc.want {
				t.Errorf("%+v", l)
			}
		})
	}
}

func TestClaudeTimestamps(t *testing.T) {
	tests := []struct {
		ts   string
		want bool
	}{
		{"2026-11-01T10:00:00Z", true},
		{"2026-11-01T10:00:00.5+0100", true},
		{"garbage", false},
		{"", false},
		{"0000-01-01T00:00:00Z", false},
	}
	for _, tc := range tests {
		line := `{"type":"assistant","timestamp":"` + tc.ts + `","message":{"id":"m","usage":{}}}`
		l := ClaudeLine(claudeCtx, []byte(line))
		if len(l.Responses) != 1 || l.Responses[0].HasTime != tc.want {
			t.Errorf("%q: %+v", tc.ts, l)
		}
	}
}

func TestClaudeSkips(t *testing.T) {
	tests := []struct {
		name, line string
		skip       event.Skip
	}{
		{"synthetic", `{"type":"assistant","message":{"id":"m","model":"<synthetic>","usage":{},"content":[{"type":"tool_use","id":"t","name":"Agent"}]}}`, event.SkipSynthetic},
		{"api error", `{"type":"assistant","isApiErrorMessage":true,"message":{"id":"m","usage":{},"content":[{"type":"tool_use","id":"t","name":"Agent"}]}}`, event.SkipAPIError},
		{"array", `[{"usage":1}]`, event.SkipMalformed},
		{"scalar", `"usage"`, event.SkipMalformed},
		{"truncated", `{"type":"assistant","usage":`, event.SkipMalformed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := ClaudeLine(claudeCtx, []byte(tc.line))
			if l.Skip != tc.skip || len(l.Responses) != 0 || len(l.Launches) != 0 {
				t.Errorf("%+v", l)
			}
		})
	}
}

func TestClaudePrefilter(t *testing.T) {
	for _, s := range []string{``, `not json`, `{"type":"user","message":{"content":"hi"}}`, `[1`} {
		if l := ClaudeLine(claudeCtx, []byte(s)); l.Skip != event.SkipNone || l.Responses != nil {
			t.Errorf("%q: %+v", s, l)
		}
	}
}

const launchLine = `{"type":"assistant","sessionId":"s1","timestamp":"2026-11-01T10:00:00Z","message":{"id":"m","model":"claude-x","usage":{"output_tokens":5},"content":[{"type":"text","text":"PLACEHOLDER"},{"type":"tool_use","id":"toolu_1","name":"Agent","input":{"model":"opus","subagent_type":"general","effort":"high","prompt":"PLACEHOLDER","description":"PLACEHOLDER"}},{"type":"tool_use","id":"toolu_2","name":"Task","input":{}},{"type":"tool_use","id":"toolu_3","name":"Bash","input":{}}]}}`

func TestClaudeLaunches(t *testing.T) {
	l := ClaudeLine(claudeCtx, []byte(launchLine))
	if len(l.Responses) != 1 || len(l.Launches) != 2 {
		t.Fatalf("%+v", l)
	}
	got := l.Launches[0]
	want := event.Launch{
		Parent:    event.RunKey{Harness: event.Claude, Session: "s1", Agent: "ctx-agent"},
		ToolUseID: "toolu_1", Alias: "opus", AgentType: "general", Effort: "high",
		At: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), HasTime: true,
	}
	if got != want {
		t.Errorf("got %+v", got)
	}
	if l.Launches[1].ToolUseID != "toolu_2" || l.Launches[1].Alias != "" {
		t.Errorf("second %+v", l.Launches[1])
	}
}

func TestClaudeLaunchResult(t *testing.T) {
	tests := []struct {
		name, line string
		want       []event.LaunchResult
	}{
		{"object", `{"type":"user","sessionId":"s1","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"PLACEHOLDER"}]},"toolUseResult":{"agentId":"ag1","resolvedModel":"claude-y","prompt":"PLACEHOLDER","description":"PLACEHOLDER"}}`,
			[]event.LaunchResult{{Parent: event.RunKey{Harness: event.Claude, Session: "s1", Agent: "ctx-agent"}, ToolUseID: "toolu_1", ChildAgent: "ag1", ResolvedModel: "claude-y"}}},
		{"string result", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t"}]},"toolUseResult":"PLACEHOLDER"}`, nil},
		{"array result", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t"}]},"toolUseResult":[1,2]}`, nil},
		{"unrelated object", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t"}]},"toolUseResult":{"stdout":"x"}}`, nil},
		{"string content", `{"type":"user","message":{"content":"PLACEHOLDER"},"toolUseResult":{"agentId":"a"}}`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := ClaudeLine(claudeCtx, []byte(tc.line))
			if l.Skip != event.SkipNone || len(l.Results) != len(tc.want) {
				t.Fatalf("%+v", l)
			}
			for i := range tc.want {
				if l.Results[i] != tc.want[i] {
					t.Errorf("got %+v", l.Results[i])
				}
			}
		})
	}
}

func TestClaudeHugeLaunchDoesNotCopyPrompt(t *testing.T) {
	const size = 8 << 20
	line := []byte(`{"type":"assistant","message":{"id":"m","usage":{},"content":[{"type":"tool_use","id":"toolu_1","name":"Agent","input":{"model":"opus","prompt":"` +
		strings.Repeat("p", size) + `"}}]}}`)
	l := ClaudeLine(claudeCtx, line)
	if len(l.Launches) != 1 || l.Launches[0].Alias != "opus" {
		t.Fatalf("%+v", l)
	}
	if n := testing.AllocsPerRun(3, func() { ClaudeLine(claudeCtx, line) }); n > 100 {
		t.Errorf("allocs %v", n)
	}
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	ClaudeLine(claudeCtx, line)
	runtime.ReadMemStats(&b)
	if d := b.TotalAlloc - a.TotalAlloc; d > size/8 {
		t.Errorf("allocated %d bytes for an %d byte line", d, size)
	}
}

func TestClaudeSidecar(t *testing.T) {
	ctx := event.FileContext{Harness: event.Claude, Session: "s1", Agent: "ag1"}
	s, err := ClaudeSidecar(ctx, []byte(`{"model":"opus","agentType":"general","effort":"high","toolUseId":"toolu_1","spawnDepth":2,"description":"PLACEHOLDER"}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Harness != event.Claude || s.Session != "s1" || s.Agent != "ag1" || s.Alias != "opus" || s.AgentType != "general" ||
		s.Effort != "high" || s.ToolUseID != "toolu_1" || !eqp(s.Depth, i64(2)) || s.RequestedModel != "" || s.ResolvedModel != "" {
		t.Errorf("%+v", s)
	}
	s, err = ClaudeSidecar(ctx, []byte(`{}`))
	if err != nil || s.Depth != nil || s.Alias != "" {
		t.Errorf("empty: %+v %v", s, err)
	}
	for _, b := range []string{``, `[]`, `"x"`, `{"model":`, `null`} {
		if _, err := ClaudeSidecar(ctx, []byte(b)); err != ErrSidecar {
			t.Errorf("%q: %v", b, err)
		}
	}
}
