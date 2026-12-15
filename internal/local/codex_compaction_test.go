package local

import (
	"path/filepath"
	"testing"
)

// Current Codex compaction rows: a completed compaction (type=compaction) and a failed usage
// row (type=usage, kind=compaction_failed) each count once under the session's carried model,
// stay distinguishable from the assistant reply and from each other, and an artifact copy is
// deduplicated rather than added a second time.
func TestPiCodexCompactionRowsAndArtifactCopy(t *testing.T) {
	const (
		sess   = "33333333-3333-4333-8333-333333333333"
		header = `{"type":"session","id":"` + sess + `","version":3}`
		msg    = `{"type":"message","id":"m1","timestamp":"2026-12-15T01:00:00.000Z","message":{"role":"assistant","model":"gpt-6.3-astra","provider":"openai-codex","responseId":"resp-m1","stopReason":"stop","timestamp":1797296400000,"usage":{"input":1000,"output":100,"cacheRead":0,"cacheWrite":0}}}`
		comp   = `{"type":"compaction","id":"c1","timestamp":"2026-12-15T01:10:00.000Z","usage":{"input":218697,"output":15620,"cacheRead":0,"cacheWrite":0}}`
		fail   = `{"type":"usage","id":"f1","kind":"compaction_failed","timestamp":"2026-12-15T01:20:00.000Z","usage":{"input":200358,"output":15478,"cacheRead":0,"cacheWrite":0}}`
	)
	d := t.TempDir()
	put(t, d, "pi/agent/sessions/codex.jsonl", header+"\n"+msg+"\n"+comp+"\n"+fail+"\n")
	// Artifact copy repeats the same session rows without the header, as the collector sees them.
	put(t, d, filepath.Join("pi/agent/sessions/subagent-artifacts", sess+"_worker_transcript.jsonl"), msg+"\n"+comp+"\n"+fail+"\n")

	for _, cache := range []string{"", filepath.Join(d, "cache")} {
		r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: cache})
		if len(r.Observations) != 3 || r.Duplicates != 3 {
			t.Fatalf("cache %q: observations %d duplicates %d %+v", cache, len(r.Observations), r.Duplicates, r.Observations)
		}
		byKind := map[string]Observation{}
		for _, o := range r.Observations {
			byKind[o.Kind] = o
		}
		assistant, compObs, failObs := byKind[""], byKind["compaction"], byKind["compaction_failed"]
		if assistant.Model != "gpt-6.3-astra" || assistant.Provider != "openai-codex" || assistant.Tokens.Input.Value == nil || *assistant.Tokens.Input.Value != 1000 {
			t.Errorf("cache %q: assistant %+v", cache, assistant)
		}
		if compObs.Model != "gpt-6.3-astra" || compObs.Provider != "openai-codex" || compObs.Tokens.Input.Value == nil || *compObs.Tokens.Input.Value != 218697 || *compObs.Tokens.Output.Value != 15620 {
			t.Errorf("cache %q: compaction %+v", cache, compObs)
		}
		if failObs.Model != "gpt-6.3-astra" || failObs.Provider != "openai-codex" || failObs.Tokens.Input.Value == nil || *failObs.Tokens.Input.Value != 200358 || *failObs.Tokens.Output.Value != 15478 {
			t.Errorf("cache %q: failed compaction %+v", cache, failObs)
		}
	}
}
