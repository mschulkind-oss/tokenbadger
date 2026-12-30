package local

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// Muse Code client sessions (the `muse` CLI / MSP host) record one
// `model_completed` event per model call under
// <home>/local/share/muse/sessions/<yyyy>/<mm>/<dd>/<session>/session.jsonl.
// The file mixes two line shapes: a retained_frame line whose `children`
// carry the real records as JSON strings in `record_json`, and plain record
// lines. Both are handled here.
//
// Token semantics, verified against the live store on 2026-11-11:
//   - input_tokens INCLUDES cached tokens. Sum(input_tokens) tracks
//     sum(estimated_prompt_tokens) at ~0.99, while sum(input+cache) is ~1.93x.
//   - cache_read_tokens and cached_tokens are the same number.
//   - cache_write_tokens is always 0 in the observed corpus.
//
// So Total is input+output only; adding cache_read would double-count the
// cached prefix. Cache hit rate is cache_read/input, not cache_read/(input+cache).

// museObservation parses one record (a plain line or a retained_frame child)
// and returns an observation when it is a model_completed event.
func museObservation(m map[string]json.RawMessage, session string) (Observation, bool) {
	if m == nil {
		return Observation{}, false
	}
	if s := str(obj(m["stream"]), "id"); s != "" {
		session = ProtectedIdentity(s)
	}
	p := obj(m["payload"])
	ev := obj(p["event"])
	if str(ev, "kind") != "model_completed" {
		return Observation{}, false
	}
	u := obj(ev["usage"])
	if len(u) == 0 {
		return Observation{}, false
	}
	in := field(u, "input_tokens")
	cr := field(u, "cache_read_tokens")
	out := field(u, "output_tokens")
	reason := field(u, "reasoning_tokens")
	id := str(m, "id")
	if id == "" {
		id = str(ev, "response_id")
	}
	if id == "" {
		return Observation{}, false
	}
	x := Observation{
		Agent:    "muse",
		ID:       ProtectedIdentity(id),
		Session:  ProtectedIdentity(session),
		Time:     museMicros(field(m, "recorded_at")),
		Model:    label(str(ev, "model")),
		Provider: "meta",
	}
	x.Tokens = Tokens{
		Input:      observed(in),
		Output:     observed(out),
		CacheRead:  observed(cr),
		CacheWrite: observed(nil),
		Reasoning:  observed(reason),
	}
	// input_tokens already includes cache_read_tokens.
	x.Tokens.Total = total(x.Tokens.Input, x.Tokens.Output)
	return x, true
}

// museMicros converts a microsecond epoch (the muse record clock) to UTC.
func museMicros(n *int64) time.Time {
	if n == nil {
		return time.Time{}
	}
	return time.UnixMicro(*n).UTC()
}

// museSessionFromRel derives a session id from a session.jsonl path when the
// record itself carries no stream id. The parent directory is the session id
// for both top-level and subagent sessions.
func museSessionFromRel(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) >= 2 {
		return ProtectedIdentity(parts[len(parts)-2])
	}
	return ""
}
