package extract

import (
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

var auxAt = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func TestCloudUsageRecord(t *testing.T) {
	line := ledgertest.CloudUsageLine(ledgertest.CloudRecord{RequestID: "req_1", Session: "s1", Model: "claude-fable-5-2",
		Configured: "global.anthropic.claude-fable-5-2", QuerySource: "agent:builtin:general-purpose", At: auxAt, Bedrock: true,
		Input: 10, Output: 20, CacheRead: 30, CacheWrite: 40})
	l := CloudUsageLine(event.FileContext{Harness: event.Claude, Source: event.SourceCloudUsage}, line)
	if l.Skip != "" || len(l.Records) != 1 {
		t.Fatalf("line %+v", l)
	}
	r := l.Records[0]
	if r.RequestID != "req_1" || r.Session != "s1" || r.Model != "claude-fable-5-2" || r.WireModel != "global.anthropic.claude-fable-5-2" ||
		!r.Bedrock || r.QuerySource != "agent:builtin:general-purpose" || !r.HasTime || !r.At.Equal(auxAt) ||
		*r.Tokens.Input != 10 || *r.Tokens.Output != 20 || *r.Tokens.CacheRead != 30 || *r.Tokens.CacheWriteUnsplit != 40 {
		t.Errorf("record %+v", r)
	}
}

func TestCloudUsageSkips(t *testing.T) {
	fc := event.FileContext{Harness: event.Claude, Source: event.SourceCloudUsage}
	for name, tc := range map[string]struct {
		line []byte
		want event.Skip
	}{
		"no request id":   {ledgertest.CloudUsageLine(ledgertest.CloudRecord{Session: "s1", At: auxAt}), event.SkipIncomplete},
		"no session":      {ledgertest.CloudUsageLine(ledgertest.CloudRecord{RequestID: "r", At: auxAt}), event.SkipIncomplete},
		"other type":      {ledgertest.CloudUsageOther("turn.step", auxAt), event.SkipOther},
		"named elsewhere": {[]byte(`{"source":"turn.step","note":"collector.api_request"}`), event.SkipOther},
		"malformed":       {[]byte(`{"source":"collector.api_request"`), event.SkipMalformed},
	} {
		if got := CloudUsageLine(fc, tc.line); got.Skip != tc.want || len(got.Records) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestLabelBounded(t *testing.T) {
	for in, want := range map[string]string{"": "", "repl_main_thread": "repl_main_thread", "agent:custom": "agent:custom",
		"has space": "other", strings.Repeat("a", 65): "other"} {
		if got := Label(in); got != want {
			t.Errorf("Label(%q) = %q", in, got)
		}
	}
}

func TestClaudeLineRequestID(t *testing.T) {
	lines := ledgertest.ClaudeLines("s1", "", "/w", ledgertest.Resp{ID: "msg_1", Model: "claude-fable-5-2", At: auxAt,
		Input: 1, Output: 1, Terminal: true, RequestID: "req_9"})
	l := ClaudeLine(event.FileContext{Harness: event.Claude, Session: "s1"}, lines[0])
	if len(l.Responses) != 1 || l.Responses[0].RequestID != "req_9" {
		t.Fatalf("line %+v", l)
	}
}

const autoModeMsg = `{"type":"message","timestamp":"2026-11-06T12:00:00.000Z","message":{"role":"assistant","model":"global.openai.gpt-6.1-sol","usage":{"input":10,"output":5,"cacheRead":0,"cacheWrite":0,"totalTokens":15}}}`

func TestPiAutoModeKeyedByContent(t *testing.T) {
	fc := event.FileContext{Harness: event.Pi, Session: "s1", Source: event.SourceAutoMode}
	a, b := PiAutoModeLine(fc, []byte(autoModeMsg)), PiAutoModeLine(fc, []byte(autoModeMsg))
	other := PiAutoModeLine(fc, []byte(strings.Replace(autoModeMsg, `"output":5`, `"output":6`, 1)))
	if len(a.Responses) != 1 || len(other.Responses) != 1 {
		t.Fatalf("lines %+v %+v", a, other)
	}
	r := a.Responses[0]
	if r.ID != b.Responses[0].ID || r.ID == other.Responses[0].ID || !strings.HasPrefix(r.ID, "s1:automode:") ||
		r.Run.Session != "s1" || !r.Terminal || !r.Bedrock || !r.At.Equal(auxAt) || *r.Tokens.Output != 5 {
		t.Errorf("response %+v", r)
	}
	for _, line := range []string{`{"type":"decision","sessionId":"s1"}`, `{"type":"classifier","attempts":[{"response":{"usage":{"input":1}}}]}`} {
		if got := PiAutoModeLine(fc, []byte(line)); got.Skip != event.SkipOther {
			t.Errorf("%s: %+v", line, got)
		}
	}
}

func TestPiRecapSettled(t *testing.T) {
	fc := event.FileContext{Harness: event.Pi, Session: "file", Source: event.SourceRecap}
	l := PiRecapLine(fc, []byte(`{"phase":"settled","attemptId":"a1","sessionId":"s1","timestamp":"2026-11-06T12:00:00.000Z",`+
		`"model":"global.anthropic.claude-fable-5-2","provider":"amazon-bedrock","kind":"recap_auxiliary","usage":{"input":3,"output":2,"cacheRead":0,"cacheWrite":0}}`))
	if len(l.Responses) != 1 || l.Responses[0].ID != "s1:recap:a1" || l.Responses[0].Run.Session != "s1" || !l.Responses[0].Bedrock {
		t.Fatalf("line %+v", l)
	}
	if got := PiRecapLine(fc, []byte(`{"phase":"started","attemptId":"a1","sessionId":"s1"}`)); got.Skip != event.SkipOther {
		t.Errorf("started: %+v", got)
	}
	if got := PiRecapLine(fc, []byte(`{"phase":"settled","sessionId":"s1"}`)); got.Skip != event.SkipIncomplete {
		t.Errorf("no usage: %+v", got)
	}
}

func TestPiWorkControlAttempts(t *testing.T) {
	fc := event.FileContext{Harness: event.Pi, Source: event.SourceWorkControl}
	line := `{"version":1,"purpose":"session-name","sessionId":"s1","ts":1793966400500,"requestStartedAt":1793966400000,` +
		`"request":{"text":"placeholder"},"usage":{"input":30,"output":3},"attempts":[` +
		`{"model":"amazon-bedrock/global.openai.gpt-6.1-sol","provider":"amazon-bedrock","ok":false,"usage":{"input":10,"output":1,"cacheRead":0,"cacheWrite":0}},` +
		`{"model":"amazon-bedrock/global.openai.gpt-6.1-sol","provider":"amazon-bedrock","ok":true,"usage":{"input":20,"output":2,"cacheRead":0,"cacheWrite":0}}]}`
	l := PiWorkControlLine(fc, []byte(line))
	if len(l.Responses) != 2 {
		t.Fatalf("line %+v", l)
	}
	r0, r1 := l.Responses[0], l.Responses[1]
	if r0.ID == r1.ID || r0.Model != "global.openai.gpt-6.1-sol" || r0.Run.Session != "s1" || !r0.Bedrock ||
		!r0.At.Equal(time.UnixMilli(1793966400000).UTC()) || *r1.Tokens.Input != 20 {
		t.Errorf("responses %+v %+v", r0, r1)
	}
	if got := PiWorkControlLine(fc, []byte(strings.Replace(line, `"sessionId":"s1"`, `"sessionId":null`, 1))); got.Skip != event.SkipIncomplete {
		t.Errorf("no session: %+v", got)
	}
}

func TestPiForkRowsKeyedByParent(t *testing.T) {
	row := ledgertest.PiResponse("message", "r1", auxAt, "claude-fable-5-2", "amazon-bedrock", 1, 1, 0, 0, "stop")
	l := PiLine(event.FileContext{Harness: event.Pi, Session: "fork", IDPrefix: "parent"}, row)
	if len(l.Responses) != 1 || l.Responses[0].ID != "parent:r1" || l.Responses[0].Run.Session != "fork" {
		t.Fatalf("line %+v", l)
	}
}
