package local

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func dictRecords(records ...string) json.RawMessage {
	m := map[string]json.RawMessage{}
	for i, s := range records {
		m[fmt.Sprint(i)] = json.RawMessage(s)
	}
	b, _ := json.Marshal(m)
	return b
}
func TestSDKPairingUsageAndKinds(t *testing.T) {
	start, closed := evidenceRecord("one", "started"), evidenceRecord("one", "closed")
	tests := []struct {
		name                 string
		records              []string
		n                    int
		pair                 string
		replays, diagnostics int
	}{
		{"reordered", []string{closed, start}, 1, "paired", 0, 0},
		{"duplicate phases", []string{closed, start, closed, start}, 1, "paired", 0, 0},
		{"open", []string{start}, 1, "open", 0, 0},
		{"missing start", []string{closed}, 1, "close_only", 0, 0},
		{"conflict", []string{start, closed, strings.Replace(closed, `"value":20`, `"value":21`, 1)}, 1, "conflict", 0, 1},
		{"clock conflict", []string{start, strings.Replace(closed, "private-clock", "different-clock", 1)}, 1, "conflict", 0, 1},
		{"unsupported", []string{strings.Replace(closed, `"schemaVersion":1`, `"schemaVersion":2`, 1)}, 0, "", 0, 1},
		{"negative offset", []string{strings.Replace(closed, `"completedOffsetMs":1000`, `"completedOffsetMs":-1`, 1)}, 0, "", 0, 1},
		{"negative count", []string{strings.Replace(closed, `"value":20`, `"value":-1`, 1)}, 0, "", 0, 1},
		{"replay", []string{`{"schemaVersion":1,"source":"pi-dynamic-workflows","recordKind":"workflow_request_replay","accountingRole":"non_request_provenance","recordId":"private-replay"}`}, 0, "", 1, 0},
		{"message fallback", []string{strings.ReplaceAll(closed, "sdk_stream_invocation", "sdk_assistant_message")}, 0, "", 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, replays, d := projectSDKEvidence(dictRecords(tt.records...), Home{Repo: "r"}, "private-run", "pi-workflow-run-v2")
			if len(rows) != tt.n || len(replays) != tt.replays || len(d) != tt.diagnostics {
				t.Fatalf("%+v replay %d diagnostics %v", rows, len(replays), d)
			}
			if tt.n > 0 && rows[0].Pairing != tt.pair {
				t.Fatal(rows[0])
			}
		})
	}
	rows, _, _ := projectSDKEvidence(dictRecords(start, closed), Home{}, "r", "v2")
	x := rows[0]
	if x.Tokens.CacheRead.Value != nil || x.Tokens.Reasoning.Value == nil || *x.Tokens.Reasoning.Value != 0 || x.Tokens.Output.Value == nil {
		t.Fatal("unknown versus normalized optional zero", x.Tokens)
	}
	zero := strings.Replace(closed, `"value":20`, `"value":0`, 1)
	rows, _, _ = projectSDKEvidence(dictRecords(zero), Home{}, "r", "v2")
	if rows[0].Tokens.Output.Value != nil {
		t.Fatal("required SDK zero became known")
	}
	observer := strings.Replace(closed, "sdk_stream_result", "observer_close", 1)
	rows, _, _ = projectSDKEvidence(dictRecords(observer), Home{}, "r", "v2")
	if rows[0].CompletedMS != nil {
		t.Fatal("observer close became completion")
	}
}
func TestSDKMetadataOnlyCommittedRemoveAndCache(t *testing.T) {
	p, h := journalFixture(t, []string{`{"set":{"runId":"r"}}`, `{"objects":{"requestObservations":{"set":{"a":` + evidenceRecord("one", "started") + `,"b":` + evidenceRecord("one", "closed") + `,"discard":` + evidenceRecord("discard", "closed") + `}}}}`, `{"objects":{"requestObservations":{"remove":["discard"]}}}`})
	o := Options{Homes: []Home{h}, NoDefaults: true, CacheDir: filepath.Join(t.TempDir(), "cache")}
	cold := Scan(o)
	warm := Scan(o)
	o.Revalidate = true
	full := Scan(o)
	if len(cold.SDKObservations) != 1 || warm.Collection.Reused != 1 || !reflect.DeepEqual(cold.SDKObservations, warm.SDKObservations) || !reflect.DeepEqual(cold.Evidence, full.Evidence) {
		t.Fatalf("cold/warm/full mismatch: %+v %+v", cold, warm)
	}
	entries, _ := os.ReadDir(o.CacheDir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(o.CacheDir, e.Name()))
		for _, secret := range []string{"private-session", "private-clock", "inv-one", p, h.Path} {
			if strings.Contains(string(b), secret) {
				t.Fatal("cache privacy", secret)
			}
		}
	}
	cachePath := filepath.Join(o.CacheDir, hashKey(p)+"-workflow.json")
	o.Revalidate = false
	for _, version := range []int{5, 6} {
		os.WriteFile(cachePath, []byte(fmt.Sprintf(`{"Version":%d,"Stamp":"%s","Agents":[]}`, version, workflowStamp(p))), 0600)
		if r := Scan(o); len(r.SDKObservations) != 1 || r.Collection.Parsed != 1 || r.SDKObservations[0].StartedAtMonotonicMS == nil {
			t.Fatalf("v%d hid corrected evidence: %+v", version, r)
		}
	}
	// A valid commit with a changed head invalidates the cache, even without transcripts.
	head, _ := os.ReadFile(p)
	var m map[string]json.RawMessage
	json.Unmarshal(head, &m)
	m["sequence"] = json.RawMessage(`999`)
	head, _ = json.Marshal(m)
	os.WriteFile(p, head, 0600)
	if r := Scan(o); len(r.SDKObservations) != 0 || len(r.Warnings) == 0 {
		t.Fatal("damaged commit fallback", r)
	}
}
func TestSDKLegacyRetryDedupWindowAndOverlap(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/runs")
	os.MkdirAll(p, 0700)
	a := evidenceRecord("one", "started")
	b := evidenceRecord("one", "closed")
	retry := strings.Replace(evidenceRecord("two", "closed"), `"sdkInvocationId":"inv-two"`, `"sdkInvocationId":"inv-two","retryOfObservationId":"one"`, 1)
	raw := `{"runId":"r","agents":[{"sessionId":"private-session","status":"done","tokenUsage":{"input":10,"output":20,"cacheRead":0,"cacheWrite":0}}],"requestObservations":` + string(dictRecords(a, b, retry)) + `}`
	os.WriteFile(filepath.Join(p, "a.json"), []byte(raw), 0600)
	os.WriteFile(filepath.Join(p, "b.json"), []byte(raw), 0600)
	q := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	os.MkdirAll(filepath.Dir(q), 0700)
	os.WriteFile(q, []byte(`{"type":"session","id":"private-session"}`+"\n"+`{"type":"message","id":"entry","timestamp":"2026-10-03T00:00:00Z","message":{"role":"assistant","model":"m","provider":"p","usage":{"input":10,"output":20,"cacheRead":0,"cacheWrite":0}}}`+"\n"), 0600)
	r := Scan(Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: filepath.Join(t.TempDir(), "cache")})
	if len(r.SDKObservations) != 2 || r.Evidence.Duplicates != 2 || len(r.Observations) != 1 || len(r.WorkflowAgents) != 1 || r.WorkflowAgents[0].Disposition != "ambiguous_overlap" {
		t.Fatalf("nonadditive overlap/retry %+v", r)
	}
	for _, x := range r.SDKObservations {
		if x.Key == hashKey("two") && x.RetryKey != hashKey("one") {
			t.Fatal("retry relation lost")
		}
	}
	at, _ := time.Parse(time.RFC3339, "2026-10-03T00:00:00Z")
	o := Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, Since: at, AsOf: at}
	if len(Scan(o).SDKObservations) != 2 {
		t.Fatal("inclusive UTC window")
	}
	o.Since = at.Add(time.Nanosecond)
	o.AsOf = time.Time{}
	if len(Scan(o).SDKObservations) != 0 {
		t.Fatal("window filter")
	}
}
func TestSDKInvocationConflictAndSplitPhases(t *testing.T) {
	a, _, _ := projectSDKEvidence(dictRecords(evidenceRecord("one", "started")), Home{}, "r", "v2")
	b, _, _ := projectSDKEvidence(dictRecords(evidenceRecord("one", "closed")), Home{}, "r", "v2")
	r := Result{SDKObservations: append(a, b...)}
	reconcileSDK(&r, Options{}, func(string, string) {})
	if len(r.SDKObservations) != 1 || r.SDKObservations[0].Pairing != "paired" {
		t.Fatal(r)
	}
	c := b[0]
	c.Key = hashKey("another-observation")
	r = Result{SDKObservations: append(b, c)}
	reconcileSDK(&r, Options{}, func(string, string) {})
	if len(r.SDKObservations) != 1 || r.SDKObservations[0].Disposition != "excluded_conflict" {
		t.Fatal("same invocation counted twice", r)
	}
}
func BenchmarkCommittedSDKAppendHydration(b *testing.B) {
	// Append-only dictionaries must not re-marshal the growing dictionary per event.
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			entries := []string{`{"set":{"runId":"r"}}`}
			for i := 0; i < n; i++ {
				entries = append(entries, fmt.Sprintf(`{"objects":{"requestObservations":{"set":{"%d":%s}}}}`, i, evidenceRecord(fmt.Sprint(i), "closed")))
			}
			p, h := journalFixture(b, entries)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, e := readWorkflow(p, h); e != nil {
					b.Fatal(e)
				}
			}
		})
	}
}

func TestSDKFallbackAndTopLevelRemovalIsolation(t *testing.T) {
	var m map[string]json.RawMessage
	json.Unmarshal([]byte(evidenceRecord("fallback", "closed")), &m)
	m["granularity"] = json.RawMessage(`"sdk_assistant_message"`)
	m["sdkInvocationId"] = json.RawMessage(`null`)
	timing := obj(m["timing"])
	timing["startBoundary"] = json.RawMessage(`"sdk_message_start"`)
	timing["completionBoundary"] = json.RawMessage(`"sdk_message_end"`)
	m["timing"], _ = json.Marshal(timing)
	b, _ := json.Marshal(m)
	rows, _, diagnostics := projectSDKEvidence(dictRecords(string(b)), Home{}, "r", "v2")
	if len(rows) != 1 || len(diagnostics) != 0 || rows[0].Grain != "sdk_assistant_message" || rows[0].InvocationKey != "" {
		t.Fatal(rows, diagnostics)
	}
	_, h := journalFixture(t, []string{`{"set":{"runId":"r"},"objects":{"requestObservations":{"set":{"a":` + evidenceRecord("one", "started") + `}}}}`, `{"remove":["a"],"objects":{"requestObservations":{"set":{"b":` + evidenceRecord("one", "closed") + `}}}}`})
	r := Scan(Options{Homes: []Home{h}, NoDefaults: true})
	if len(r.SDKObservations) != 1 || r.SDKObservations[0].Pairing != "paired" {
		t.Fatal("top-level remove leaked into object patch", r)
	}
}

func TestSDKMonotonicOriginIdentityRegression(t *testing.T) {
	start, close := evidenceRecord("one", "started"), evidenceRecord("one", "closed")
	changed := strings.Replace(close, `"startedAtMonotonicMs":100`, `"startedAtMonotonicMs":101`, 1)
	for _, records := range [][]string{{start, changed}, {close, changed}} {
		rows, _, _ := projectSDKEvidence(dictRecords(records...), Home{}, "r", "v2")
		if len(rows) != 1 || rows[0].Pairing != "conflict" || rows[0].Disposition != "excluded_conflict" {
			t.Fatal("monotonic origin mismatch accepted", rows)
		}
	}
	for _, invalid := range []string{strings.Replace(close, `"startedAtMonotonicMs":100,`, "", 1), strings.Replace(close, `"startedAtMonotonicMs":100`, `"startedAtMonotonicMs":null`, 1), strings.Replace(close, `"startedAtMonotonicMs":100`, `"startedAtMonotonicMs":-1`, 1), strings.Replace(close, `"startedAtMonotonicMs":100`, `"startedAtMonotonicMs":1e999`, 1)} {
		rows, _, d := projectSDKEvidence(dictRecords(invalid), Home{}, "r", "v2")
		if len(rows) != 0 || len(d) != 1 {
			t.Fatal("invalid monotonic origin accepted", rows, d)
		}
	}
}
func TestSDKSnapshotConflictStickyRegression(t *testing.T) {
	start, close := evidenceRecord("one", "started"), evidenceRecord("one", "closed")
	valid, _, _ := projectSDKEvidence(dictRecords(start, close), Home{}, "r", "v2")
	conflict, _, _ := projectSDKEvidence(dictRecords(strings.Replace(start, "private-clock", "other-clock", 1), close), Home{}, "r", "v2")
	for _, rows := range [][]SDKObservation{{valid[0], conflict[0], valid[0]}, {conflict[0], valid[0], valid[0]}} {
		r := Result{SDKObservations: rows}
		reconcileSDK(&r, Options{}, func(string, string) {})
		if len(r.SDKObservations) != 1 || r.SDKObservations[0].Pairing != "conflict" || r.SDKObservations[0].Disposition != "excluded_conflict" || r.Evidence.Conflicts != 1 || r.Evidence.Paired != 0 {
			t.Fatal("snapshot conflict cleared", r)
		}
	}
}
func TestSDKReplaySnapshotDedupRegression(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/runs")
	os.MkdirAll(p, 0700)
	replay := `{"schemaVersion":1,"source":"pi-dynamic-workflows","recordKind":"workflow_request_replay","accountingRole":"non_request_provenance","recordId":"private-replay"}`
	raw := `{"runId":"r","requestObservations":` + string(dictRecords(replay, replay)) + `}`
	for _, name := range []string{"a.json", "b.json"} {
		os.WriteFile(filepath.Join(p, name), []byte(raw), 0600)
	}
	o := Options{Homes: []Home{{Path: d, Label: "fixture"}}, NoDefaults: true, CacheDir: filepath.Join(t.TempDir(), "cache")}
	for _, mode := range []string{"cold", "warm", "revalidate"} {
		o.Revalidate = mode == "revalidate"
		r := Scan(o)
		if r.Evidence.Replays != 1 || len(r.SDKObservations) != 0 {
			t.Fatal(mode, "duplicate replay provenance", r)
		}
	}
}

func TestSDKReplayCacheIdentityPrivacy(t *testing.T) {
	_, h := journalFixture(t, []string{`{"set":{"runId":"r","requestObservations":{"replay":{"schemaVersion":1,"source":"pi-dynamic-workflows","recordKind":"workflow_request_replay","accountingRole":"non_request_provenance","recordId":"private-replay-id"}}}}`})
	cache := filepath.Join(t.TempDir(), "cache")
	r := Scan(Options{Homes: []Home{h}, NoDefaults: true, CacheDir: cache})
	if r.Evidence.Replays != 1 {
		t.Fatal(r)
	}
	files, _ := os.ReadDir(cache)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(cache, f.Name()))
		if strings.Contains(string(b), "private-replay-id") {
			t.Fatal("raw replay identity cached")
		}
		if !strings.Contains(string(b), hashKey("private-replay-id")) {
			t.Fatal("replay identity missing from cache")
		}
	}
}
