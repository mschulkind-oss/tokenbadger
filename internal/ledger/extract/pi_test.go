package extract

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

var piCtx = event.FileContext{Harness: event.Pi, Session: "sess-1"}

func TestPiHeader(t *testing.T) {
	l := PiLine(piCtx, []byte(`{"type":"session","id":"sess-1","cwd":"/w","parentSession":"/home/u/.pi/sessions/2026_parent-uuid.jsonl"}`))
	want := event.Header{Session: "sess-1", Cwd: "/w", ParentSession: "/home/u/.pi/sessions/2026_parent-uuid.jsonl"}
	if l.Header == nil || *l.Header != want || l.Cwd != "/w" || len(l.Responses) != 0 {
		t.Errorf("%+v", l)
	}
	l = PiLine(piCtx, []byte(`{"type":"session","id":"x"}`))
	if l.Header == nil || l.Header.ParentSession != "" || l.Header.Cwd != "" {
		t.Errorf("%+v", l)
	}
}

func TestPiMessageRow(t *testing.T) {
	const line = `{"type":"message","id":"r1","timestamp":"2026-11-01T10:00:00Z","message":{"role":"assistant","model":"m-1","provider":"amazon-bedrock","stopReason":"stop","timestamp":1793527200123,"content":"PLACEHOLDER","usage":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4}}}`
	l := PiLine(piCtx, []byte(line))
	if len(l.Responses) != 1 {
		t.Fatalf("%+v", l)
	}
	r := l.Responses[0]
	if r.ID != "sess-1:r1" || r.Run != (event.RunKey{Harness: event.Pi, Session: "sess-1"}) || r.Model != "m-1" ||
		!r.Bedrock || !r.Terminal || r.Tier != "" || r.WireModel != "" {
		t.Errorf("%+v", r)
	}
	if !r.HasTime || !r.At.Equal(time.UnixMilli(1793527200123)) {
		t.Errorf("time %v", r.At)
	}
	tk := r.Tokens
	if !eqp(tk.Input, i64(1)) || !eqp(tk.Output, i64(2)) || !eqp(tk.CacheRead, i64(3)) || !eqp(tk.CacheWriteUnsplit, i64(4)) ||
		tk.CacheWrite5m != nil || tk.CacheWrite1h != nil {
		t.Errorf("tokens %+v", tk)
	}
}

func TestPiMessageRowNonTerminalAndFilters(t *testing.T) {
	l := PiLine(piCtx, []byte(`{"type":"message","id":"r","message":{"role":"assistant","usage":{"output":1}}}`))
	if len(l.Responses) != 1 || l.Responses[0].Terminal || l.Responses[0].HasTime || l.Responses[0].Bedrock {
		t.Errorf("%+v", l)
	}
	for _, s := range []string{
		`{"type":"message","id":"r","message":{"role":"user","usage":{"output":1}}}`,
		`{"type":"message","id":"r","message":{"role":"assistant"}}`,
		`{"type":"tool","id":"r","usage":{"output":1}}`,
		`{"type":"usage","id":"r"}`,
	} {
		if l := PiLine(piCtx, []byte(s)); len(l.Responses) != 0 || l.Skip != event.SkipNone {
			t.Errorf("%s: %+v", s, l)
		}
	}
}

func TestPiNonMessageRows(t *testing.T) {
	for _, typ := range []string{"usage", "compaction", "branch_summary"} {
		t.Run(typ, func(t *testing.T) {
			line := `{"type":"` + typ + `","id":"r9","timestamp":"2026-11-01T10:00:00Z","model":"m-2","usage":{"input":5,"output":6}}`
			l := PiLine(piCtx, []byte(line))
			if len(l.Responses) != 1 {
				t.Fatalf("%+v", l)
			}
			r := l.Responses[0]
			if r.ID != "sess-1:r9" || r.Model != "m-2" || !r.Terminal || !r.HasTime || !eqp(r.Tokens.Input, i64(5)) || r.Tokens.CacheRead != nil {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestPiMalformedAndPrefilter(t *testing.T) {
	if l := PiLine(piCtx, []byte(`{"type":"message","message":{"role":"assistant","usage":{"output":1}}}`)); l.Skip != event.SkipMalformed || len(l.Responses) != 0 {
		t.Errorf("no row id: %+v", l)
	}
	for _, s := range []string{`[{"usage":1}]`, `{"usage":`} {
		if l := PiLine(piCtx, []byte(s)); l.Skip != event.SkipMalformed {
			t.Errorf("%s: %+v", s, l)
		}
	}
	for _, s := range []string{``, `{"type":"message","message":{"role":"user"}}`, `garbage`} {
		if l := PiLine(piCtx, []byte(s)); l.Skip != event.SkipNone || l.Responses != nil || l.Header != nil {
			t.Errorf("%q: %+v", s, l)
		}
	}
}

func TestPiCacheWrite1hSplit(t *testing.T) {
	line := func(model, usage string) string {
		return `{"type":"message","id":"r","message":{"role":"assistant","model":"` + model + `","provider":"amazon-bedrock","stopReason":"stop","usage":` + usage + `}}`
	}
	for _, tc := range []struct {
		name, model, usage string
		w5, w1, un         *int64
	}{
		{"claude split", "global.anthropic.claude-fable-5-2", `{"cacheWrite":10,"cacheWrite1h":7}`, i64(3), i64(7), nil},
		{"claude all one-hour", "global.anthropic.claude-fable-5-2", `{"cacheWrite":10,"cacheWrite1h":10}`, i64(0), i64(10), nil},
		{"claude zero one-hour", "global.anthropic.claude-fable-5-2", `{"cacheWrite":10,"cacheWrite1h":0}`, i64(10), i64(0), nil},
		{"claude without the subset", "global.anthropic.claude-fable-5-2", `{"cacheWrite":10}`, nil, nil, i64(10)},
		{"subset larger than total", "global.anthropic.claude-fable-5-2", `{"cacheWrite":10,"cacheWrite1h":11}`, nil, nil, i64(10)},
		{"not claude", "global.openai.gpt-6.1-sol", `{"cacheWrite":10,"cacheWrite1h":0}`, nil, nil, i64(10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := PiLine(piCtx, []byte(line(tc.model, tc.usage)))
			if len(l.Responses) != 1 {
				t.Fatalf("%+v", l)
			}
			tk := l.Responses[0].Tokens
			if !eqp(tk.CacheWrite5m, tc.w5) || !eqp(tk.CacheWrite1h, tc.w1) || !eqp(tk.CacheWriteUnsplit, tc.un) {
				t.Errorf("tokens %+v", tk)
			}
		})
	}
}

// piSummary is a compaction, branch summary or usage row as pi writes it: usage, but no model and no provider.
func piSummary(kind, id, usage string) []byte {
	return []byte(`{"type":"` + kind + `","id":"` + id + `","timestamp":"2026-11-06T12:00:00.000Z","usage":` + usage + `}`)
}

func piMessage(id, model, provider string) []byte {
	return []byte(`{"type":"message","id":"` + id + `","message":{"role":"assistant","model":"` + model + `","provider":"` + provider +
		`","stopReason":"stop","usage":{"input":1,"output":1}}}`)
}

// A pi response with no model takes the model and provider of the nearest earlier response of its file
// that recorded a model, and says so; one with its own model or provider keeps it.
func TestPiCarriedModel(t *testing.T) {
	carry := &event.Carried{}
	ctx := piCtx
	ctx.Carry = carry
	type want struct {
		model    string
		inferred bool
		bedrock  bool
		other    string
	}
	steps := []struct {
		name string
		line []byte
		want want
	}{
		{"no predecessor yet", piSummary("compaction", "c0", `{"input":1}`), want{"", false, false, ""}},
		{"bedrock message", piMessage("m1", "gpt-6.1-sol", "amazon-bedrock"), want{"gpt-6.1-sol", false, true, ""}},
		{"compaction", piSummary("compaction", "c1", `{"input":1}`), want{"gpt-6.1-sol", true, true, ""}},
		{"branch summary", piSummary("branch_summary", "b1", `{"input":1}`), want{"gpt-6.1-sol", true, true, ""}},
		{"a user message changes nothing", []byte(`{"type":"message","id":"u","message":{"role":"user","usage":{"input":1}}}`), want{model: "-"}},
		{"model switch", piMessage("m2", "gpt-6-luna", "github-copilot"), want{"gpt-6-luna", false, false, "github-copilot"}},
		{"after the switch", piSummary("usage", "u1", `{"input":1}`), want{"gpt-6-luna", true, false, "github-copilot"}},
		{"own provider wins", []byte(`{"type":"compaction","id":"c2","provider":"amazon-bedrock","usage":{"input":1}}`),
			want{"gpt-6-luna", true, true, ""}},
		{"own model wins", []byte(`{"type":"compaction","id":"c3","model":"m-own","usage":{"input":1}}`), want{"m-own", false, false, ""}},
		{"the own model is carried on", piSummary("compaction", "c4", `{"input":1}`), want{"m-own", true, false, ""}},
		{"a blank model is no model", piMessage("m3", "  ", ""), want{"m-own", true, false, ""}},
	}
	for _, s := range steps {
		l := PiLine(ctx, s.line)
		if s.want.model == "-" { // no response
			if len(l.Responses) != 0 {
				t.Errorf("%s: %+v", s.name, l)
			}
			continue
		}
		if len(l.Responses) != 1 {
			t.Fatalf("%s: %+v", s.name, l)
		}
		r := l.Responses[0]
		if got := (want{r.Model, r.ModelInferred, r.Bedrock, r.OtherProvider}); got != s.want {
			t.Errorf("%s: got %+v want %+v", s.name, got, s.want)
		}
	}
	if *carry != (event.Carried{Model: "m-own"}) {
		t.Errorf("carried %+v", *carry)
	}

	// Without a carry the reader keeps no state: a summary row stays without a model.
	l := PiLine(piCtx, piSummary("compaction", "c", `{"input":1}`))
	if r := l.Responses[0]; r.Model != "" || r.ModelInferred {
		t.Errorf("no carry: %+v", r)
	}
}

func piModelChange(provider, model string) []byte {
	return []byte(`{"type":"model_change","id":"mc","parentId":null,"timestamp":"2026-11-06T12:00:00.000Z","provider":"` + provider +
		`","modelId":"` + model + `"}`)
}

// A model_change row (the user switched models) sets the carried model and yields no response; a summary
// row after it runs on the new model, not on the one the last reply used.
func TestPiModelChangeRowCarries(t *testing.T) {
	carry := &event.Carried{}
	ctx := piCtx
	ctx.Carry = carry
	PiLine(ctx, piMessage("m1", "gpt-6-luna", "github-copilot"))
	if l := PiLine(ctx, piModelChange("amazon-bedrock", "gpt-6.1-sol")); len(l.Responses) != 0 || l.Skip != event.SkipNone {
		t.Fatalf("model_change yielded %+v", l)
	}
	if *carry != (event.Carried{Model: "gpt-6.1-sol", Bedrock: true}) {
		t.Fatalf("carried %+v", *carry)
	}
	r := PiLine(ctx, piSummary("compaction", "c1", `{"input":1}`)).Responses[0]
	if r.Model != "gpt-6.1-sol" || !r.ModelInferred || !r.Bedrock || r.OtherProvider != "" {
		t.Errorf("after the switch %+v", r)
	}
	// A blank model id changes nothing; without a carry the row is ignored as before.
	PiLine(ctx, piModelChange("github-copilot", " "))
	if carry.Model != "gpt-6.1-sol" {
		t.Errorf("a blank model_change replaced the carry: %+v", *carry)
	}
	if l := PiLine(piCtx, piModelChange("github-copilot", "gpt-6-luna")); len(l.Responses) != 0 || l.Skip != event.SkipNone {
		t.Errorf("no carry: %+v", l)
	}
}

// A summary row that records its own Bedrock-named custom provider keeps it: it is neither Bedrock nor
// another provider, so it does not take a carried github-copilot and stays metered.
func TestPiOwnBedrockNamedProviderIsNotInherited(t *testing.T) {
	ctx := piCtx
	ctx.Carry = &event.Carried{Model: "gpt-6-luna", OtherProvider: "github-copilot"}
	r := PiLine(ctx, []byte(`{"type":"compaction","id":"c","provider":"bedrock-mantle","usage":{"input":1}}`)).Responses[0]
	if r.Model != "gpt-6-luna" || !r.ModelInferred || r.Bedrock || r.OtherProvider != "" {
		t.Errorf("%+v", r)
	}
}

// An inherited Claude model splits the summary's cache writes as the model's own row would.
func TestPiCarriedModelSplitsCacheWrites(t *testing.T) {
	ctx := piCtx
	ctx.Carry = &event.Carried{Model: "global.anthropic.claude-fable-5-2", Bedrock: true}
	l := PiLine(ctx, piSummary("compaction", "c", `{"input":1,"cacheWrite":10,"cacheWrite1h":7}`))
	r := l.Responses[0]
	if r.Model != "global.anthropic.claude-fable-5-2" || !r.ModelInferred || !r.Bedrock {
		t.Fatalf("%+v", r)
	}
	if tk := r.Tokens; !eqp(tk.CacheWrite5m, i64(3)) || !eqp(tk.CacheWrite1h, i64(7)) || tk.CacheWriteUnsplit != nil {
		t.Errorf("tokens %+v", tk)
	}
}

func TestPiProviderResponseRequestID(t *testing.T) {
	line := []byte(`{"type":"message","id":"m1","timestamp":"2026-12-10T12:00:00Z","message":{"role":"assistant","provider":"github-copilot","model":"gemini-4-neon","stopReason":"stop","usage":{"input":100,"output":20,"cacheRead":900},"providerResponse":{"captured":true,"status":200,"headers":{"x-request-id":"00000-b22b9ae0-8824-4920-87f5-c661df276764"}}}}`)
	l := PiLine(piCtx, line)
	if len(l.Responses) != 1 {
		t.Fatalf("responses = %d, want 1", len(l.Responses))
	}
	if got := l.Responses[0].RequestID; got != "00000-b22b9ae0-8824-4920-87f5-c661df276764" {
		t.Fatalf("RequestID = %q, want 00000-b22b9ae0-8824-4920-87f5-c661df276764", got)
	}

	// Case-insensitive header name fallback.
	line2 := []byte(`{"type":"message","id":"m2","timestamp":"2026-12-10T12:00:01Z","message":{"role":"assistant","provider":"anthropic","model":"claude-sonnet-4-5","stopReason":"stop","usage":{"input":10,"output":5},"providerResponse":{"headers":{"Request-Id":"req_abc123"}}}}`)
	l2 := PiLine(piCtx, line2)
	if len(l2.Responses) != 1 || l2.Responses[0].RequestID != "req_abc123" {
		t.Fatalf("case-insensitive RequestID = %+v, want req_abc123", l2.Responses)
	}
}

// A current-Codex session's compaction rows are distinct operations: the completed compaction row
// (type=compaction) and the failed usage row (type=usage, kind=compaction_failed) each carry the
// session's carried model and provider while staying distinguishable from each other and from assistant replies.
func TestPiCodexCompactionKindsAndCarry(t *testing.T) {
	carry := &event.Carried{}
	ctx := piCtx
	ctx.Carry = carry
	lines := []struct {
		line []byte
		kind string
		inf  bool
	}{
		{piMessage("m1", "gpt-6.3-astra", "openai-codex"), event.ResponseKindAssistant, false},
		{[]byte(`{"type":"compaction","id":"c1","timestamp":"2026-11-06T12:00:01.000Z","usage":{"input":218697,"output":15620,"cacheRead":0,"cacheWrite":0}}`), event.ResponseKindCompaction, true},
		{[]byte(`{"type":"usage","id":"f1","kind":"compaction_failed","timestamp":"2026-11-06T12:00:02.000Z","usage":{"input":200358,"output":15478,"cacheRead":0,"cacheWrite":0}}`), event.ResponseKindCompactionFailed, true},
		{[]byte(`{"type":"usage","id":"u1","kind":"cache_warm","timestamp":"2026-11-06T12:00:03.000Z","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":10}}`), "cache_warm", true},
	}
	for i, tc := range lines {
		l := PiLine(ctx, tc.line)
		if len(l.Responses) != 1 {
			t.Fatalf("line %d: %+v", i, l)
		}
		r := l.Responses[0]
		if r.Kind != tc.kind || r.Model != "gpt-6.3-astra" || r.ModelInferred != tc.inf || r.OtherProvider != "openai-codex" || r.Bedrock || !r.Terminal {
			t.Errorf("line %d: %+v", i, r)
		}
	}
}

func piAssistantWithResponseID(id, provider, responseIDJSON, headersJSON string) []byte {
	responsePart := ""
	if responseIDJSON != "" {
		responsePart = `,"responseId":` + responseIDJSON
	}
	headersPart := `{"headers":{}}`
	if headersJSON != "" {
		headersPart = `{"headers":` + headersJSON + `}`
	}
	return []byte(`{"type":"message","id":"` + id + `","timestamp":"2026-12-10T12:00:00Z","message":{"role":"assistant","provider":"` + provider + `","model":"deepseek/deepseek-v4.1-flash-1214","stopReason":"stop","usage":{"input":100,"output":20}` + responsePart + `,"providerResponse":` + headersPart + `}}`)
}

func TestPiOpenRouterResponseIDFallback(t *testing.T) {
	const gen = "gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt"
	const gen2 = "gen-1765000100-ZyXwVu9876543210TsRqPoNmLkJiHg"
	const historical = "gen_01M32Q1FWH86W71VR8YDEKDCRX"

	cases := []struct {
		name, provider, responseID, headers, want string
	}{
		{"openrouter body id with empty headers", "openrouter", `"` + gen + `"`, `{}`, gen},
		{"openrouter body id wins over header", "openrouter", `"` + gen2 + `"`, `{"x-request-id":"hdr-1"}`, gen2},
		{"openrouter historical gen_<ULID>", "openrouter", `"` + historical + `"`, `{}`, historical},
		{"openrouter case-insensitive provider", "OpenRouter", `"` + gen + `"`, `{}`, gen},
		{"openrouter missing responseId falls back to header", "openrouter", "", `{"x-request-id":"hdr-2"}`, "hdr-2"},
		{"openrouter empty responseId falls back to header", "openrouter", `""`, `{"x-request-id":"hdr-3"}`, "hdr-3"},
		{"openrouter null responseId falls back to header", "openrouter", `null`, `{"x-request-id":"hdr-4"}`, "hdr-4"},
		{"openrouter number responseId falls back to header", "openrouter", `123`, `{"x-request-id":"hdr-5"}`, "hdr-5"},
		{"openrouter object responseId falls back to header", "openrouter", `{"id":"` + gen + `"}`, `{"x-request-id":"hdr-6"}`, "hdr-6"},
		{"openrouter array responseId ignored", "openrouter", `["` + gen + `"]`, `{}`, ""},
		{"openrouter wrong prefix falls back to header", "openrouter", `"req-abc123"`, `{"x-request-id":"hdr-7"}`, "hdr-7"},
		{"openrouter whitespace rejected", "openrouter", `" ` + gen + `"`, `{"x-request-id":"hdr-8"}`, "hdr-8"},
		{"openrouter trailing newline rejected", "openrouter", `"` + gen + `\n"`, `{}`, ""},
		{"openrouter gen- no suffix rejected", "openrouter", `"gen-"`, `{}`, ""},
		{"openrouter underscore in suffix rejected", "openrouter", `"gen_abc_def"`, `{}`, ""},
		{"openrouter overlong rejected", "openrouter", `"gen-` + strings.Repeat("a", 125) + `"`, `{"x-request-id":"hdr-9"}`, "hdr-9"},
		{"openrouter max 128 accepted", "openrouter", `"gen-` + strings.Repeat("a", 124) + `"`, `{}`, "gen-" + strings.Repeat("a", 124)},
		{"non-openrouter gen-shaped responseId ignored", "github-copilot", `"` + gen + `"`, `{"x-request-id":"hdr-10"}`, "hdr-10"},
		{"non-openrouter gen-shaped responseId without header ignored", "anthropic", `"` + gen + `"`, `{}`, ""},
		{"openrouter no id and no header", "openrouter", "", `{}`, ""},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line := piAssistantWithResponseID("m"+strconv.Itoa(i), tc.provider, tc.responseID, tc.headers)
			l := PiLine(piCtx, line)
			if len(l.Responses) != 1 {
				t.Fatalf("responses = %d, want 1 (%+v)", len(l.Responses), l)
			}
			r := l.Responses[0]
			if r.RequestID != tc.want {
				t.Errorf("RequestID = %q, want %q", r.RequestID, tc.want)
			}
			if r.Model != "deepseek/deepseek-v4.1-flash-1214" || !r.Terminal || !eqp(r.Tokens.Input, i64(100)) {
				t.Errorf("unexpected response fields: %+v", r)
			}
		})
	}
}

func TestPiUsageAndCompactionProviderResponseRequestID(t *testing.T) {
	cases := []struct {
		name string
		line string
		want string
		kind string
	}{
		{
			name: "usage entry with x-request-id",
			line: `{"type":"usage","id":"u1","kind":"title_helper","timestamp":"2026-12-16T06:00:00Z","provider":"github-copilot","model":"mai-code-2-flash","usage":{"input":400,"output":20},"providerResponse":{"captured":true,"status":200,"headers":{"x-request-id":"00000-usage-1"}}}`,
			want: "00000-usage-1",
			kind: "title_helper",
		},
		{
			name: "compaction entry with x-request-id",
			line: `{"type":"compaction","id":"c1","timestamp":"2026-12-16T06:01:00Z","provider":"github-copilot","model":"claude-haiku-5.5","usage":{"input":32000,"output":1800},"providerResponse":{"captured":true,"status":200,"headers":{"x-request-id":"00000-compact-1"}}}`,
			want: "00000-compact-1",
			kind: event.ResponseKindCompaction,
		},
		{
			name: "branch_summary entry with openrouter responseId",
			line: `{"type":"branch_summary","id":"b1","timestamp":"2026-12-16T06:02:00Z","provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","usage":{"input":500,"output":50},"responseId":"gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt"}`,
			want: "gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt",
			kind: event.ResponseKindBranchSummary,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := PiLine(piCtx, []byte(tc.line))
			if len(l.Responses) != 1 {
				t.Fatalf("responses = %d, want 1 (%+v)", len(l.Responses), l)
			}
			r := l.Responses[0]
			if r.RequestID != tc.want {
				t.Errorf("RequestID = %q, want %q", r.RequestID, tc.want)
			}
			if r.Kind != tc.kind {
				t.Errorf("Kind = %q, want %q", r.Kind, tc.kind)
			}
		})
	}
}

func TestPiCompactionMultiRequestIDs(t *testing.T) {
	piCtx := event.FileContext{Session: "sess-multi"}
	cases := []struct {
		name      string
		line      string
		wantFirst string
		wantExtra []string
	}{
		{
			name:      "providerResponses array with final providerResponse deduplicated",
			line:      `{"type":"compaction","id":"2c7b6e38","timestamp":"2026-12-21T02:03:10Z","provider":"github-copilot","model":"gemini-4-neon","usage":{"input":187237,"output":4411,"cacheRead":0,"cacheWrite":0},"providerResponse":{"captured":true,"status":200,"headers":{"x-request-id":"00000-final"}},"providerResponses":[{"captured":true,"status":200,"headers":{"x-request-id":"00000-stage-1"}},{"captured":true,"status":200,"headers":{"x-request-id":"00000-final"}}]}`,
			wantFirst: "00000-final",
			wantExtra: []string{"00000-stage-1"},
		},
		{
			name:      "requestIds array alongside providerResponse",
			line:      `{"type":"compaction","id":"c2","timestamp":"2026-12-21T02:04:00Z","provider":"github-copilot","model":"gemini-4-neon","usage":{"input":50000,"output":2000},"providerResponse":{"captured":true,"status":200,"headers":{"x-request-id":"req-2"}},"requestIds":["req-1","req-2","req-3"]}`,
			wantFirst: "req-2",
			wantExtra: []string{"req-1", "req-3"},
		},
		{
			name:      "single request has nil ExtraRequestIDs",
			line:      `{"type":"compaction","id":"c3","timestamp":"2026-12-21T02:05:00Z","provider":"github-copilot","model":"gemini-4-neon","usage":{"input":10000,"output":500},"providerResponse":{"captured":true,"status":200,"headers":{"x-request-id":"req-only"}}}`,
			wantFirst: "req-only",
			wantExtra: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := PiLine(piCtx, []byte(tc.line))
			if len(l.Responses) != 1 {
				t.Fatalf("responses = %d, want 1", len(l.Responses))
			}
			r := l.Responses[0]
			if r.RequestID != tc.wantFirst {
				t.Errorf("RequestID = %q, want %q", r.RequestID, tc.wantFirst)
			}
			if len(r.ExtraRequestIDs) != len(tc.wantExtra) {
				t.Fatalf("ExtraRequestIDs = %v, want %v", r.ExtraRequestIDs, tc.wantExtra)
			}
			for i := range tc.wantExtra {
				if r.ExtraRequestIDs[i] != tc.wantExtra[i] {
					t.Errorf("ExtraRequestIDs[%d] = %q, want %q", i, r.ExtraRequestIDs[i], tc.wantExtra[i])
				}
			}
		})
	}
}

func TestPiUsageSubagentSummarySkipped(t *testing.T) {
	// Parent-session usage rows with kind="subagent" are aggregated rollups of child
	// subagent runs whose own session.jsonl turns are already ingested; extracting them
	// would double-bill every subagent turn.
	subagentRollup := `{"type":"usage","id":"u-sub","kind":"subagent","timestamp":"2026-12-21T03:53:35Z","model":"mai-code-2-flash","provider":"github-copilot","usage":{"input":321022,"output":9334,"cacheRead":748544}}`
	l := PiLine(piCtx, []byte(subagentRollup))
	if l.Skip != event.SkipOther || len(l.Responses) != 0 {
		t.Fatalf("subagent usage rollup = {Skip:%v Responses:%d}, want SkipOther and 0 responses", l.Skip, len(l.Responses))
	}

	// Non-subagent usage rows (e.g. compaction_failed or ordinary usage) must still be extracted.
	compFailed := `{"type":"usage","id":"u-cf","kind":"compaction_failed","timestamp":"2026-12-21T03:54:00Z","model":"gpt-6.1-sol","provider":"amazon-bedrock","usage":{"input":1000,"output":50}}`
	l2 := PiLine(piCtx, []byte(compFailed))
	if len(l2.Responses) != 1 || l2.Responses[0].Kind != "compaction_failed" {
		t.Fatalf("compaction_failed usage row = %+v, want 1 response with kind=compaction_failed", l2)
	}
}
