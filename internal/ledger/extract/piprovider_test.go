package extract

import (
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

func TestPiRecordedProvider(t *testing.T) {
	for _, tt := range []struct {
		name, provider, model string
		bedrock               bool
		other                 string
	}{
		{"copilot", "github-copilot", "gpt-6.1-sol", false, "github-copilot"},
		{"mixed case", "GitHub-Copilot", "gpt-6.1-sol", false, "github-copilot"},
		{"bedrock", "amazon-bedrock", "gpt-6.1-sol", true, ""},
		{"bedrock mixed case", "Amazon-Bedrock", "claude-fable-5-2", true, ""},
		{"absent bare gpt", "", "gpt-6.1-sol", false, ""},
		// A recorded provider wins over a model id that looks like a Bedrock profile.
		{"copilot with profile id", "github-copilot", "global.openai.gpt-6.1-sol", false, "github-copilot"},
		// A custom provider name for a Bedrock endpoint is neither the standard route nor another provider.
		{"custom bedrock name", "bedrock-mantle", "openai.gpt-5.5", false, ""},
		{"whitespace only", "   ", "gpt-6.1-sol", false, ""},
		{"unnamed", "Copilot (beta)!", "gpt-6.1-sol", false, providerUnnamed},
		{"too long", strings.Repeat("a", 65), "gpt-6.1-sol", false, providerUnnamed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, kind := range []string{"message", "usage", "compaction", "branch_summary"} {
				l := PiLine(piCtx, ledgertest.PiResponse(kind, "r1", auxAt, tt.model, tt.provider, 1, 1, 0, 0, "stop"))
				if len(l.Responses) != 1 {
					t.Fatalf("%s: %+v", kind, l)
				}
				if r := l.Responses[0]; r.Bedrock != tt.bedrock || r.OtherProvider != tt.other {
					t.Errorf("%s: bedrock %v other %q", kind, r.Bedrock, r.OtherProvider)
				}
			}
		})
	}
}

func TestPiAuxiliaryRecordedProvider(t *testing.T) {
	am := event.FileContext{Harness: event.Pi, Session: "s1", Source: event.SourceAutoMode}
	copilotAM := strings.Replace(autoModeMsg, `"role":"assistant",`, `"role":"assistant","provider":"github-copilot",`, 1)
	recap := func(provider, model string) string {
		return `{"phase":"settled","attemptId":"a1","sessionId":"s1","timestamp":"2026-11-06T12:00:00.000Z","model":"` + model +
			`","provider":"` + provider + `","usage":{"input":3,"output":2}}`
	}
	wc := func(provider, model string) string {
		return `{"purpose":"session-name","sessionId":"s1","requestStartedAt":1793966400000,"attempts":[{"model":"` + model +
			`","provider":"` + provider + `","usage":{"input":1,"output":1}}]}`
	}
	for _, tt := range []struct {
		name    string
		l       event.Line
		bedrock bool
		other   string
	}{
		// Auto mode and recap fall back to the model id only when no provider is recorded.
		{"automode copilot profile id", PiAutoModeLine(am, []byte(copilotAM)), false, "github-copilot"},
		{"automode absent profile id", PiAutoModeLine(am, []byte(autoModeMsg)), true, ""},
		{"recap copilot", PiRecapLine(am, []byte(recap("GitHub-Copilot", "global.openai.gpt-6.1-sol"))), false, "github-copilot"},
		{"recap absent profile id", PiRecapLine(am, []byte(recap("", "global.openai.gpt-6.1-sol"))), true, ""},
		{"recap bedrock", PiRecapLine(am, []byte(recap("amazon-bedrock", "claude-fable-5-2"))), true, ""},
		{"work-control copilot", PiWorkControlLine(am, []byte(wc("github-copilot", "github-copilot/gpt-6.1-sol"))), false, "github-copilot"},
		{"work-control absent", PiWorkControlLine(am, []byte(wc("", "gpt-6.1-sol"))), false, ""},
		{"work-control bedrock", PiWorkControlLine(am, []byte(wc("amazon-bedrock", "global.openai.gpt-6.1-sol"))), true, ""},
	} {
		if len(tt.l.Responses) != 1 {
			t.Fatalf("%s: %+v", tt.name, tt.l)
		}
		if r := tt.l.Responses[0]; r.Bedrock != tt.bedrock || r.OtherProvider != tt.other {
			t.Errorf("%s: bedrock %v other %q", tt.name, r.Bedrock, r.OtherProvider)
		}
	}
	if l := PiWorkControlLine(am, []byte(wc("github-copilot", "github-copilot/gpt-6.1-sol"))); l.Responses[0].Model != "gpt-6.1-sol" {
		t.Errorf("work-control model %q", l.Responses[0].Model)
	}
}
