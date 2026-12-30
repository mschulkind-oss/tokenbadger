package local

import (
	"path/filepath"
	"testing"
)

// museSession is a retained_frame line (children carry record_json strings)
// followed by a plain record line and a non-model event. The two
// model_completed events must become two observations; the third is ignored.
const museSession = `{"retained_frame":"session_permission_transaction","frame_schema_version":1,"outer_log_ordinal":1,"transaction_id":"t1","children":[{"child_index":0,"record_json":"{\"schema_version\":1,\"id\":\"rec-1\",\"stream\":{\"kind\":\"session\",\"id\":\"sess-1\"},\"recorded_at\":1794379006588564,\"payload_type\":\"runtime.session\",\"payload\":{\"event\":{\"kind\":\"model_completed\",\"model\":\"muse-ember-1.0-contributor\",\"duration_ms\":2945,\"estimated_prompt_tokens\":51038,\"usage\":{\"input_tokens\":50770,\"output_tokens\":15,\"reasoning_tokens\":5,\"cache_read_tokens\":0,\"cached_tokens\":0,\"cache_write_tokens\":0}}}}"}]}` + "\n" +
	`{"schema_version":1,"id":"rec-2","stream":{"kind":"session","id":"sess-1"},"recorded_at":1794379007000000,"payload_type":"runtime.session","payload":{"event":{"kind":"model_completed","model":"muse-ember-1.0-contributor","duration_ms":1000,"estimated_prompt_tokens":4000,"usage":{"input_tokens":3702,"output_tokens":153,"reasoning_tokens":52,"cache_read_tokens":3700,"cached_tokens":3700,"cache_write_tokens":0}}}}` + "\n" +
	`{"schema_version":1,"id":"rec-3","stream":{"kind":"session","id":"sess-1"},"recorded_at":1794379008000000,"payload_type":"runtime.session","payload":{"event":{"kind":"model_response_created","response_id":"resp-1"}}}` + "\n"

func musePath(session string) string {
	return filepath.Join("local", "share", "muse", "sessions", "2026", "11", "11", session, "session.jsonl")
}

func TestMuseSessionModelCompleted(t *testing.T) {
	d := t.TempDir()
	put(t, d, musePath("sess-1"), museSession)
	r := Scan(Options{NoDefaults: true, Homes: []Home{{Path: d, Repo: "projects/sample", Label: "fixture", Explicit: true}}})
	if len(r.Observations) != 2 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	byID := map[string]Observation{}
	for _, x := range r.Observations {
		byID[x.ID] = x
	}
	a, ok := byID[ProtectedIdentity("rec-1")]
	if !ok {
		t.Fatalf("missing retained_frame child observation: %+v", r.Observations)
	}
	if a.Agent != "muse" || a.Provider != "meta" || a.Model != "muse-ember-1.0-contributor" || a.Session != ProtectedIdentity("sess-1") {
		t.Fatalf("identity: %+v", a)
	}
	if *a.Tokens.Input.Value != 50770 || *a.Tokens.Output.Value != 15 || *a.Tokens.CacheRead.Value != 0 {
		t.Fatalf("tokens: %+v", a.Tokens)
	}
	// input_tokens includes cache_read_tokens, so Total is input+output only.
	if *a.Tokens.Total.Value != 50785 {
		t.Fatalf("total must be input+output, got %d", *a.Tokens.Total.Value)
	}
	if a.Time.IsZero() {
		t.Fatalf("time must come from recorded_at: %+v", a)
	}
	b := byID[ProtectedIdentity("rec-2")]
	if *b.Tokens.Input.Value != 3702 || *b.Tokens.CacheRead.Value != 3700 || *b.Tokens.Output.Value != 153 {
		t.Fatalf("tokens: %+v", b.Tokens)
	}
	// 3702 + 153, never 3702 + 3700 + 153.
	if *b.Tokens.Total.Value != 3855 {
		t.Fatalf("total must not double-count cache: got %d", *b.Tokens.Total.Value)
	}
	var cov *Coverage
	for i := range r.Coverage {
		if r.Coverage[i].Agent == "muse" {
			cov = &r.Coverage[i]
		}
	}
	if cov == nil || cov.Units != 2 || cov.Files != 1 {
		t.Fatalf("coverage: %+v", cov)
	}
}
