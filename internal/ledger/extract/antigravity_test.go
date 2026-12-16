package extract

import (
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func TestAntigravityLine(t *testing.T) {
	var carry event.Carried
	ctx := event.FileContext{
		Harness: event.Antigravity,
		Session: "a5e2bd54-2351-49d5-842c-3910d42c8610",
		Carry:   &carry,
	}

	// Non-metered USER_INPUT with Model Selection updates carry without emitting a response.
	selLine := `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-16T18:05:45Z","content":"Model Selection from None to Gemini 4 Argon (Medium). No need to comment."}`
	got := AntigravityLine(ctx, []byte(selLine))
	if got.Skip != event.SkipNone || len(got.Responses) != 0 {
		t.Fatalf("model selection line = %+v, want empty Line", got)
	}
	if carry.Model != "Gemini 4 Argon" || carry.OtherProvider != "antigravity" {
		t.Fatalf("carry after selection = %+v", carry)
	}

	// Metered line with explicit model overrides carried model.
	respLine := `{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:46Z","model":"gemini-4-neon-medium","input_tokens":17667,"cache_read_tokens":25719,"output_tokens":645}`
	got = AntigravityLine(ctx, []byte(respLine))
	if got.Skip != event.SkipNone || len(got.Responses) != 1 {
		t.Fatalf("explicit response line = %+v, want 1 response", got)
	}
	r := got.Responses[0]
	if r.ID != "a5e2bd54-2351-49d5-842c-3910d42c8610:step:1" {
		t.Fatalf("r.ID = %q, want step:1", r.ID)
	}
	if r.Run != (event.RunKey{Harness: event.Antigravity, Session: "a5e2bd54-2351-49d5-842c-3910d42c8610"}) {
		t.Fatalf("r.Run = %+v", r.Run)
	}
	if r.Model != "gemini-4-neon-medium" || r.ModelInferred {
		t.Fatalf("r.Model = %q inferred=%v, want gemini-4-neon-medium inferred=false", r.Model, r.ModelInferred)
	}
	if r.OtherProvider != "antigravity" || r.Bedrock || !r.Terminal {
		t.Fatalf("r provider/terminal = %+v", r)
	}
	if !r.HasTime || r.At.Format("2006-01-02T15:04:05Z") != "2026-12-16T18:05:46Z" {
		t.Fatalf("r.At = %v (HasTime=%v)", r.At, r.HasTime)
	}
	if r.Tokens.Input == nil || *r.Tokens.Input != 17667 ||
		r.Tokens.CacheRead == nil || *r.Tokens.CacheRead != 25719 ||
		r.Tokens.Output == nil || *r.Tokens.Output != 645 {
		t.Fatalf("r.Tokens = %+v", r.Tokens)
	}

	// Metered line without explicit model inherits carried model with ModelInferred=true.
	inferredLine := `{"step_index":6,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:52Z","input_tokens":8053,"cache_read_tokens":17668,"output_tokens":1200}`
	got = AntigravityLine(ctx, []byte(inferredLine))
	if len(got.Responses) != 1 || got.Responses[0].Model != "gemini-4-neon-medium" || !got.Responses[0].ModelInferred {
		t.Fatalf("inferred response = %+v", got)
	}

	// Malformed JSON returns SkipMalformed.
	if bad := AntigravityLine(ctx, []byte("{not json")); bad.Skip != event.SkipMalformed {
		t.Fatalf("malformed skip = %v, want SkipMalformed", bad.Skip)
	}
}
