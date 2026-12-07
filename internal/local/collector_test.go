package local

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestNullCounterUnavailable(t *testing.T) {
	if field(obj([]byte(`{"input":null}`)), "input") != nil {
		t.Fatal("null became observed zero")
	}
}
func TestAbsentAutomaticHome(t *testing.T) {
	r := Scan(Options{Homes: []Home{{Path: filepath.Join(t.TempDir(), "absent"), Label: "auto"}}, NoDefaults: true})
	for _, w := range r.Warnings {
		if w.Code == "source_failure" {
			t.Fatal(w)
		}
	}
}
func TestLegacyWorkflowCollected(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/projects/p/runs")
	os.MkdirAll(p, 0700)
	os.WriteFile(filepath.Join(p, "r.json"), []byte(`{"runId":"r","agents":[{"callId":"c","model":"m","status":"error","tokenUsage":{"input":10,"output":20}}]}`), 0600)
	r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true})
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"workflow_agent"`) {
		t.Fatal("aggregate missing")
	}
}

func journalFixture(t testing.TB, entries []string) (string, Home) {
	t.Helper()
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/projects/p/runs/r.json")
	os.MkdirAll(filepath.Dir(p), 0700)
	previous := ""
	log := []byte{}
	for i, delta := range entries {
		line, _ := json.Marshal(map[string]any{"generation": "g", "sequence": i + 1, "previous": previous, "delta": json.RawMessage(delta)})
		sum := sha256.Sum256(line)
		previous = hex.EncodeToString(sum[:])
		log = append(log, append(line, '\n')...)
	}
	head, _ := json.Marshal(map[string]any{"format": "pi-workflow-run-v2", "generation": "g", "bytes": len(log), "sequence": len(entries), "hash": previous, "index": map[string]string{"runId": "r"}})
	os.WriteFile(p, head, 0600)
	os.WriteFile(p+".events.jsonl", log, 0600)
	return p, Home{Path: d, Label: "fixture", Repo: "fixture"}
}
func TestWorkflowJournalLatestAndDamage(t *testing.T) {
	p, h := journalFixture(t, []string{`{"set":{"runId":"r"},"arrays":{"agents":{"length":2,"set":[[0,{"callId":"c","status":"running","tokenUsage":{"input":1,"output":2}}],[1,{"callId":"discarded","tokenUsage":{"output":90}}]]}}}`, `{"arrays":{"agents":{"length":1,"set":[[0,{"callId":"c","status":"error","tokenUsage":{"input":3,"output":4}}]]}}}`})
	a, e := workflow(p, h)
	if e != nil || len(a) != 1 || *a[0].Tokens.Output.Value != 4 {
		t.Fatalf("latest: %+v %v", a, e)
	}
	f, _ := os.OpenFile(p+".events.jsonl", os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString(`uncommitted`)
	f.Close()
	if _, e = workflow(p, h); e != nil {
		t.Fatal("tail must be ignored", e)
	}
	b, _ := os.ReadFile(p + ".events.jsonl")
	b[5] = '!'
	os.WriteFile(p+".events.jsonl", b, 0600)
	if _, e = workflow(p, h); e == nil {
		t.Fatal("broken chain accepted")
	}
}
func TestWorkflowMissingJournalAndUnsupported(t *testing.T) {
	p, h := journalFixture(t, []string{`{"set":{"runId":"r","agents":[]}}`})
	os.Rename(p+".events.jsonl", p+".hold")
	if _, e := workflow(p, h); e == nil {
		t.Fatal("missing journal")
	}
	os.WriteFile(p, []byte(`{"format":"future"}`), 0600)
	if _, e := workflow(p, h); e == nil {
		t.Fatal("future format")
	}
}
func TestCacheInvalidationAndPrivacy(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	os.MkdirAll(filepath.Dir(p), 0700)
	header := `{"type":"session","id":"s"}` + "\n"
	msg := func(id string, n int) string {
		return fmt.Sprintf(`{"type":"message","id":"%s","timestamp":"2026-10-02T00:00:00Z","message":{"role":"assistant","model":"m","provider":"p","responseId":"%s","content":[{"text":"PRIVATE SENTINEL"}],"usage":{"input":1,"output":%d,"cacheRead":0,"cacheWrite":0}}}`+"\n", id, id, n)
	}
	os.WriteFile(p, []byte(header+msg("one", 2)), 0600)
	cache := filepath.Join(d, "cache")
	o := Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: cache}
	r := Scan(o)
	if len(r.Observations) != 1 {
		t.Fatal(r)
	}
	r = Scan(o)
	if r.Collection.PartialsReused != 1 || r.Collection.Reused != 0 {
		t.Fatal(r.Collection)
	}
	entries, _ := os.ReadDir(cache)
	for _, entry := range entries {
		b, _ := os.ReadFile(filepath.Join(cache, entry.Name()))
		if strings.Contains(string(b), "PRIVATE SENTINEL") {
			t.Fatal("content cached")
		}
		st, _ := entry.Info()
		if st.Mode().Perm() != 0600 {
			t.Fatal("cache permissions")
		}
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString(msg("two", 3))
	f.Close()
	if r = Scan(o); len(r.Observations) != 2 || r.Collection.Parsed != 1 {
		t.Fatal("append", r)
	}
	os.WriteFile(p, []byte(header+msg("three", 4)), 0600)
	if r = Scan(o); len(r.Observations) != 1 || *r.Observations[0].Tokens.Output.Value != 4 {
		t.Fatal("truncate", r)
	}
	os.Rename(p, p+".old")
	os.WriteFile(p, []byte(header+msg("four", 5)), 0600)
	if r = Scan(o); *r.Observations[0].Tokens.Output.Value != 5 {
		t.Fatal("replacement")
	}
	os.Rename(p, p+".removed")
	if r = Scan(o); len(r.Observations) != 0 {
		t.Fatal("deleted cache resurrected")
	}
}
func TestWorkflowOverlapConservative(t *testing.T) {
	r := Result{Observations: []Observation{{Agent: "pi", Session: "s", Tokens: Tokens{Input: observed(ptr(1)), Output: observed(ptr(2)), CacheRead: observed(ptr(0)), CacheWrite: observed(ptr(0))}}}, WorkflowAgents: []WorkflowAgent{{AgentKey: "a", Session: "s", Status: "done", Tokens: Tokens{Input: observed(ptr(9)), Output: observed(ptr(2)), CacheRead: observed(ptr(0)), CacheWrite: observed(ptr(0))}}}}
	warnings := 0
	reconcileWorkflows(&r, func(string, string) { warnings++ }, Options{})
	if warnings != 1 || r.WorkflowAgents[0].Disposition != "ambiguous_overlap" {
		t.Fatal(r)
	}
}

func TestArtifactMatchesRawWithoutDoubleCounting(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions")
	os.MkdirAll(filepath.Join(p, "subagent-artifacts"), 0700)
	message := `{"role":"assistant","model":"m","provider":"p","responseId":"response","usage":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0},"tokRate":{"schema":1,"decodeRate":5}}`
	os.WriteFile(filepath.Join(p, "raw.jsonl"), []byte(`{"type":"session","id":"s"}`+"\n"+`{"type":"message","id":"entry","timestamp":"2026-10-02T00:00:00Z","message":`+message+"}\n"), 0600)
	os.WriteFile(filepath.Join(p, "subagent-artifacts/a_transcript.jsonl"), []byte(`{"version":1,"recordType":"message","timestamp":"2026-10-02T00:00:00Z","message":`+message+"}\n"), 0600)
	for _, cache := range []string{"", filepath.Join(d, "cache")} {
		r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: cache})
		if len(r.Observations) != 1 || r.Duplicates != 1 || r.Observations[0].Session != ProtectedIdentity("s") || r.Observations[0].Performance == nil {
			t.Fatal(r)
		}
	}
}
func TestPartialTailCompletion(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	os.MkdirAll(filepath.Dir(p), 0700)
	data := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","timestamp":"2026-10-02T00:00:00Z","message":{"role":"assistant","responseId":"r","usage":{"input":1,"output":2}}}`
	os.WriteFile(p, []byte(data), 0600)
	o := Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: filepath.Join(d, "cache")}
	r := Scan(o)
	if len(r.Observations) != 0 || len(r.Warnings) == 0 {
		t.Fatal("partial tail included")
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString("\n")
	f.Close()
	r = Scan(o)
	if len(r.Observations) != 1 || r.Collection.Parsed != 1 {
		t.Fatal("tail completion", r)
	}
}
func TestExplicitMissingAndSymlink(t *testing.T) {
	d := t.TempDir()
	r := Scan(Options{Homes: []Home{{Path: filepath.Join(d, "missing"), Explicit: true}}, NoDefaults: true})
	if len(r.Warnings) != 1 || r.Warnings[0].Code != "source_failure" {
		t.Fatal(r)
	}
	os.Symlink(d, filepath.Join(d, "alias"))
	r = Scan(Options{Homes: []Home{{Path: filepath.Join(d, "alias"), Explicit: true}}, NoDefaults: true})
	if len(r.Observations) != 0 || len(r.Warnings) != 1 {
		t.Fatal(r)
	}
}

func TestWorkflowMutationsAndSettlement(t *testing.T) {
	p, h := journalFixture(t, []string{`{"set":{"runId":"r","agents":[{"callId":"old","tokenUsage":{"output":99}}],"obsolete":true,"status":"running"},"objects":{"meta":{"set":{"one":1},"remove":[]}}}`, `{"remove":["agents","obsolete"],"objects":{"meta":{"set":{"two":2},"remove":["one"]}},"arrays":{"agents":{"length":1,"set":[[0,{"callId":"new","status":"running","tokenUsage":{"output":2}}]]}}}`, `{"settleAgentsAt":"2026-10-02T00:00:00Z","set":{"updatedAt":"2026-10-02T00:00:00Z"}}`})
	a, e := workflow(p, h)
	if e != nil || len(a) != 1 || a[0].Status != "skipped" || *a[0].Tokens.Output.Value != 2 {
		t.Fatalf("mutations %+v %v", a, e)
	}
}
func TestWorkflowBadCommitVariants(t *testing.T) {
	for _, change := range []string{"sequence", "generation", "hash", "bytes"} {
		t.Run(change, func(t *testing.T) {
			p, h := journalFixture(t, []string{`{"set":{"runId":"r","agents":[]}}`})
			b, _ := os.ReadFile(p)
			var head map[string]any
			json.Unmarshal(b, &head)
			switch change {
			case "sequence":
				head[change] = 2
			case "generation":
				head[change] = "other"
			case "hash":
				head[change] = "wrong"
			case "bytes":
				head[change] = head[change].(float64) + 1
			}
			b, _ = json.Marshal(head)
			os.WriteFile(p, b, 0600)
			if _, e := workflow(p, h); e == nil {
				t.Fatal("bad commit accepted")
			}
		})
	}
}

func TestWorkflowCallsScopedByRun(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/runs")
	os.MkdirAll(p, 0700)
	for i := 0; i < 2; i++ {
		b := fmt.Sprintf(`{"runId":"r%d","agents":[{"callId":"0","status":"done","tokenUsage":{"output":%d}}]}`, i, i+1)
		os.WriteFile(filepath.Join(p, fmt.Sprintf("r%d.json", i)), []byte(b), 0600)
	}
	r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true})
	if len(r.WorkflowAgents) != 2 {
		t.Fatal("run-local call collision", r)
	}
}

func TestRepeatedLogicalCallIsNonadditive(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/runs")
	os.MkdirAll(p, 0700)
	os.WriteFile(filepath.Join(p, "r.json"), []byte(`{"runId":"r","agents":[{"callId":"c","tokenUsage":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0}},{"callId":"c","tokenUsage":{"input":2,"output":4,"cacheRead":0,"cacheWrite":0}}]}`), 0600)
	r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true})
	if len(r.WorkflowAgents) != 2 {
		t.Fatal("lost conflicting views")
	}
	for _, a := range r.WorkflowAgents {
		if a.Disposition != "ambiguous_call_overlap" {
			t.Fatal(a)
		}
	}
	if len(r.Warnings) != 2 || r.Warnings[1].Code != "workflow_call_overlap" || r.Warnings[0].Code != "sdk_recording_unobserved" {
		t.Fatal(r.Warnings)
	}
}

func TestPermissionLossNeverUsesCache(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	os.MkdirAll(filepath.Dir(p), 0700)
	os.WriteFile(p, []byte(`{"type":"session","id":"s"}`+"\n"+`{"type":"message","timestamp":"2026-10-02T00:00:00Z","message":{"role":"assistant","responseId":"r","usage":{"output":2}}}`+"\n"), 0600)
	o := Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: filepath.Join(d, "cache")}
	if len(Scan(o).Observations) != 1 {
		t.Fatal("fixture")
	}
	os.Chmod(p, 0000)
	defer os.Chmod(p, 0600)
	if f, e := os.Open(p); e == nil {
		f.Close()
		t.Skip("process can bypass permissions")
	}
	r := Scan(o)
	if len(r.Observations) != 0 || len(r.Warnings) == 0 || r.Warnings[0].Code != "source_failure" {
		t.Fatal("stale permission fallback", r)
	}
}
func TestConcurrentPrivateCacheReaders(t *testing.T) {
	d := t.TempDir()
	p, h := journalFixture(t, []string{`{"set":{"runId":"r","agents":[{"callId":"c","tokenUsage":{"output":2}}]}}`})
	_ = p
	o := Options{Homes: []Home{h}, NoDefaults: true, CacheDir: filepath.Join(d, "cache")}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := Scan(o)
			if len(r.WorkflowAgents) != 1 {
				t.Error("concurrent cache", r)
			}
		}()
	}
	wg.Wait()
}

func TestWorkflowRecognizedFileBudget(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			d := t.TempDir()
			for i := 0; i < 3; i++ {
				put(t, d, fmt.Sprintf("pi/workflows/runs/%d.json", i), fmt.Sprintf(`{"runId":"r%d","agents":[]}`, i))
			}
			if mixed {
				put(t, d, "pi/agent/sessions/a.jsonl", `{"type":"session","id":"s"}`+"\n")
			}
			r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, MaxFiles: 2})
			if len(r.Coverage) != 1 || r.Coverage[0].Read != 2 || r.Collection.Parsed != 2 || r.Coverage[0].Status != "partial" {
				t.Fatalf("file budget bypassed: coverage=%+v collection=%+v", r.Coverage, r.Collection)
			}
			found := false
			for _, w := range r.Warnings {
				if w.Code == "discovery_bound" {
					found = true
				}
			}
			if !found {
				t.Fatal("missing discovery_bound")
			}
		})
	}
}

func TestConflictedRawSessionCannotProveWorkflowCrossCheck(t *testing.T) {
	r := Result{Observations: []Observation{
		{Agent: "pi", Session: "s", Disposition: "ambiguous_identity", Tokens: Tokens{Input: observed(ptr(1)), Output: observed(ptr(2)), CacheRead: observed(ptr(0)), CacheWrite: observed(ptr(0))}},
		{Agent: "pi", Session: "s", Disposition: "ambiguous_identity", Tokens: Tokens{Input: observed(ptr(1)), Output: observed(ptr(4)), CacheRead: observed(ptr(0)), CacheWrite: observed(ptr(0))}},
	}, WorkflowAgents: []WorkflowAgent{{AgentKey: "a", Session: "s", Status: "done", Disposition: "included", Tokens: Tokens{Input: observed(ptr(2)), Output: observed(ptr(6)), CacheRead: observed(ptr(0)), CacheWrite: observed(ptr(0))}}}}
	warnings := 0
	reconcileWorkflows(&r, func(string, string) { warnings++ }, Options{})
	if len(r.WorkflowAgents) != 1 || r.WorkflowAgents[0].Disposition != "ambiguous_overlap" || warnings != 1 {
		t.Fatal("conflicted evidence proved raw coverage", r)
	}
}

func TestReasoningCounterConflict(t *testing.T) {
	if !tokenConflict(Tokens{Reasoning: observed(ptr(2))}, Tokens{Reasoning: observed(ptr(4))}) {
		t.Fatal("reasoning disagreement ignored")
	}
}

func TestCollectionModeFromCounts(t *testing.T) {
	emptyDir := t.TempDir()
	emptyRes := Scan(Options{Homes: []Home{{Path: emptyDir, Label: "empty"}}, NoDefaults: true})
	if emptyRes.Collection.Mode != "empty" {
		t.Fatalf("empty scan mode = %q, want empty", emptyRes.Collection.Mode)
	}

	d := t.TempDir()
	cache := filepath.Join(t.TempDir(), "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"message","id":"m1","timestamp":"2026-10-10T00:00:00Z","message":{"role":"assistant","responseId":"r1","model":"m","provider":"p","usage":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0}}}` + "\n"
	put(t, d, "pi/agent/sessions/a.jsonl", `{"type":"session","id":"s1"}`+"\n"+line)
	put(t, d, "pi/agent/sessions/b.jsonl", `{"type":"session","id":"s2"}`+"\n"+line)

	o := Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: cache}
	cold := Scan(o)
	if cold.Collection.Mode != "fresh" || cold.Collection.Parsed != 2 {
		t.Fatalf("cold scan mode = %q (%+v), want fresh", cold.Collection.Mode, cold.Collection)
	}

	warm := Scan(o)
	if warm.Collection.Mode != "cached" || warm.Collection.PartialsReused != 2 || warm.Collection.Parsed != 0 {
		t.Fatalf("warm scan mode = %q (%+v), want cached", warm.Collection.Mode, warm.Collection)
	}

	// Modify one file so one is parsed and one is reused -> incremental.
	put(t, d, "pi/agent/sessions/b.jsonl", `{"type":"session","id":"s2"}`+"\n"+line+`{"type":"message","id":"m2","timestamp":"2026-10-10T00:01:00Z","message":{"role":"assistant","responseId":"r2","model":"m","provider":"p","usage":{"input":3,"output":4,"cacheRead":0,"cacheWrite":0}}}`+"\n")
	inc := Scan(o)
	if inc.Collection.Mode != "incremental" || inc.Collection.Parsed != 1 || inc.Collection.PartialsReused != 1 {
		t.Fatalf("incremental scan mode = %q (%+v), want incremental", inc.Collection.Mode, inc.Collection)
	}
}
