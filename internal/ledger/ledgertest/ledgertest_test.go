package ledgertest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

var t0 = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)

func requireJSONLine(t *testing.T, b []byte) map[string]any {
	t.Helper()
	if bytes.ContainsAny(b, "\n") {
		t.Fatalf("line contains a newline")
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	return m
}

func TestClaudeLinesBlocks(t *testing.T) {
	five, hour := int64(5), int64(7)
	lines := ClaudeLines("s", "a", "/c", Resp{
		ID: "m1", Model: "claude-x", Wire: "global.anthropic.claude-x", Tier: "standard", At: t0,
		Blocks: 3, Input: 10, Output: 100, CacheRead: 20, CW5m: &five, CW1h: &hour, Terminal: true,
	})
	if len(lines) != 3 {
		t.Fatalf("got %d lines", len(lines))
	}
	var prev float64
	for i, l := range lines {
		m := requireJSONLine(t, l)
		msg := m["message"].(map[string]any)
		u := msg["usage"].(map[string]any)
		if u["input_tokens"] != 10.0 || u["cache_read_input_tokens"] != 20.0 || u["cache_creation_input_tokens"] != 12.0 {
			t.Errorf("line %d usage %v", i, u)
		}
		if u["cache_creation"].(map[string]any)["ephemeral_1h_input_tokens"] != 7.0 {
			t.Errorf("split missing")
		}
		out := u["output_tokens"].(float64)
		if out < prev {
			t.Errorf("output shrank")
		}
		prev = out
		if last := i == 2; (msg["stop_reason"] != nil) != last {
			t.Errorf("line %d stop_reason %v", i, msg["stop_reason"])
		}
		if m["agentId"] != "a" || m["requestedModel"] != "global.anthropic.claude-x" || m["timestamp"] == nil {
			t.Errorf("top-level keys %v", m)
		}
	}
	if prev != 100 {
		t.Errorf("final output %v", prev)
	}
}

func TestClaudeLinesVariants(t *testing.T) {
	u := int64(9)
	five := int64(4)
	tests := []struct {
		name  string
		r     Resp
		check func(t *testing.T, m map[string]any)
	}{
		{"unsplit", Resp{ID: "m", Unsplit: &u}, func(t *testing.T, m map[string]any) {
			us := m["message"].(map[string]any)["usage"].(map[string]any)
			if us["cache_creation_input_tokens"] != 9.0 || us["cache_creation"] != nil {
				t.Errorf("usage %v", us)
			}
		}},
		{"unsplit ignored with split", Resp{ID: "m", Unsplit: &u, CW5m: &five}, func(t *testing.T, m map[string]any) {
			us := m["message"].(map[string]any)["usage"].(map[string]any)
			cc := us["cache_creation"].(map[string]any)
			if us["cache_creation_input_tokens"] != 4.0 || cc["ephemeral_1h_input_tokens"] != nil {
				t.Errorf("usage %v", us)
			}
		}},
		{"no time", Resp{ID: "m", NoTime: true, At: t0}, func(t *testing.T, m map[string]any) {
			if _, ok := m["timestamp"]; ok {
				t.Errorf("timestamp present")
			}
		}},
		{"synthetic", Resp{ID: "m", Model: "x", Synthetic: true}, func(t *testing.T, m map[string]any) {
			if m["message"].(map[string]any)["model"] != "<synthetic>" {
				t.Errorf("model")
			}
		}},
		{"api error", Resp{ID: "m", APIError: true}, func(t *testing.T, m map[string]any) {
			if m["isApiErrorMessage"] != true {
				t.Errorf("flag")
			}
		}},
		{"main thread", Resp{ID: "m"}, func(t *testing.T, m map[string]any) {
			if _, ok := m["agentId"]; ok {
				t.Errorf("agentId present")
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			agent := "a"
			if tc.name == "main thread" {
				agent = ""
			}
			ls := ClaudeLines("s", agent, "/c", tc.r)
			tc.check(t, requireJSONLine(t, ls[0]))
		})
	}
}

func TestSingleLineHelpers(t *testing.T) {
	launch := ClaudeLaunch("s", "", t0, "tu1", "sonnet", "gp", "high", 5000)
	m := requireJSONLine(t, launch)
	item := m["message"].(map[string]any)["content"].([]any)[0].(map[string]any)
	in := item["input"].(map[string]any)
	if item["name"] != "Agent" || item["id"] != "tu1" || len(in["prompt"].(string)) != 5000 || in["model"] != "sonnet" {
		t.Errorf("launch %v", item)
	}
	res := requireJSONLine(t, ClaudeLaunchResult("s", t0, "tu1", "ag", "claude-sonnet-5-5"))
	if res["type"] != "user" || res["toolUseResult"].(map[string]any)["agentId"] != "ag" {
		t.Errorf("result %v", res)
	}
	sc := requireJSONLine(t, ClaudeSidecar("haiku", "gp", "low", "tu1", 2))
	if sc["model"] != "haiku" || sc["spawnDepth"] != 2.0 || sc["toolUseId"] != "tu1" {
		t.Errorf("sidecar %v", sc)
	}
	n := Noise("s", 1000)
	requireJSONLine(t, n)
	if len(n) != 1000 {
		t.Errorf("noise size %d", len(n))
	}
	h := requireJSONLine(t, PiHeader("id", "/c", "/p/x.jsonl", t0))
	if h["type"] != "session" || h["parentSession"] != "/p/x.jsonl" || h["version"] != 3.0 {
		t.Errorf("header %v", h)
	}
	if _, ok := requireJSONLine(t, PiHeader("id", "/c", "", t0))["parentSession"]; ok {
		t.Errorf("empty parent written")
	}
	pm := requireJSONLine(t, PiResponse("message", "r1", t0, "m", "amazon-bedrock", 1, 2, 3, 4, "stop"))
	msg := pm["message"].(map[string]any)
	if msg["role"] != "assistant" || msg["timestamp"] != float64(t0.UnixMilli()) || msg["usage"].(map[string]any)["cacheWrite"] != 4.0 {
		t.Errorf("pi message %v", pm)
	}
	for _, kind := range []string{"usage", "compaction", "branch_summary"} {
		r := requireJSONLine(t, PiResponse(kind, "r", t0, "m", "p", 1, 2, 3, 4, ""))
		if r["type"] != kind || r["model"] != "m" || r["usage"].(map[string]any)["input"] != 1.0 {
			t.Errorf("pi %s %v", kind, r)
		}
	}
}

func readLines(t *testing.T, path string) [][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		out = append(out, append([]byte{}, sc.Bytes()...))
	}
	return out
}

func TestWriteClaudeTree(t *testing.T) {
	tree := WriteClaudeTree(t, t.TempDir(), t0)
	if len(tree.Agents) != 3 {
		t.Fatalf("agents %v", tree.Agents)
	}
	for _, l := range readLines(t, tree.Main) {
		requireJSONLine(t, l)
	}
	wantModels := map[string]bool{"sonnet": false, "haiku": false, "opus": false}
	for id, p := range tree.Agents {
		if filepath.Dir(p) != filepath.Join(tree.Project, tree.Session, "subagents") {
			t.Errorf("agent path %s", p)
		}
		for _, l := range readLines(t, p) {
			requireJSONLine(t, l)
		}
		var meta map[string]any
		b, err := os.ReadFile(strings.TrimSuffix(p, ".jsonl") + ".meta.json")
		if err != nil || json.Unmarshal(b, &meta) != nil {
			t.Fatalf("sidecar for %s: %v", id, err)
		}
		wantModels[meta["model"].(string)] = true
	}
	for a, ok := range wantModels {
		if !ok {
			t.Errorf("no %s worker", a)
		}
	}
	again := WriteClaudeTree(t, t.TempDir(), t0)
	a, _ := os.ReadFile(tree.Main)
	b, _ := os.ReadFile(again.Main)
	if !bytes.Equal(a, b) {
		t.Error("tree is not deterministic")
	}
}

func TestWritePiTree(t *testing.T) {
	root := t.TempDir()
	parent, child := WritePiTree(t, root, t0)
	pl, cl := readLines(t, parent), readLines(t, child)
	for _, l := range append(append([][]byte{}, pl...), cl...) {
		requireJSONLine(t, l)
	}
	if h := requireJSONLine(t, cl[0]); h["parentSession"] != parent {
		t.Errorf("child parent %v", h["parentSession"])
	}
	if h := requireJSONLine(t, pl[0]); h["parentSession"] != nil {
		t.Errorf("parent has parent")
	}
	if !strings.HasSuffix(child, filepath.Join("run-0", "session.jsonl")) {
		t.Errorf("child path %s", child)
	}
	art := filepath.Join(filepath.Dir(parent), "subagent-artifacts")
	for _, p := range []string{
		filepath.Join(art, "22222222-2222-4222-8222-222222222222_worker_transcript.jsonl"),
		filepath.Join(art, "22222222-2222-4222-8222-222222222222_worker_meta.json"),
		parent + ".recap-usage.jsonl",
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s", p)
		}
	}
}

func TestAppend(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.jsonl")
	Append(t, p, []byte(`{"a":1}`), []byte(`{"b":2}`))
	Append(t, p, []byte(`{"c":3}`))
	if got := string(mustRead(t, p)); got != "{\"a\":1}\n{\"b\":2}\n{\"c\":3}\n" {
		t.Errorf("got %q", got)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMillionBatches(t *testing.T) {
	ids := map[string]bool{}
	total, batches := 0, 0
	MillionBatches(2300, 2, 3, t0)(func(ctx event.FileContext, ls []event.Line) bool {
		batches++
		for _, l := range ls {
			r := l.Responses[0]
			if ids[r.ID] || r.Run.Session != ctx.Session || r.Run.Agent != ctx.Agent || r.Tokens.Input == nil {
				t.Fatalf("bad response %+v", r)
			}
			ids[r.ID] = true
			total++
		}
		return true
	})
	if total != 2300 || batches < 8 {
		t.Errorf("total %d batches %d", total, batches)
	}
	stopped := 0
	MillionBatches(2300, 2, 3, t0)(func(event.FileContext, []event.Line) bool { stopped++; return false })
	if stopped != 1 {
		t.Errorf("yield after false: %d", stopped)
	}
}

func TestRecountOracle(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	script, err := filepath.Abs("../../../tools/ledger_recount.py")
	if err != nil {
		t.Fatal(err)
	}
	tree := WriteClaudeTree(t, t.TempDir(), t0)
	out, err := exec.Command(py, "-I", script, "--projects-dir", tree.Project,
		"--session", tree.Session, "--format", "json").Output()
	if err != nil {
		t.Fatalf("recount: %v", err)
	}
	var res struct {
		Runs []struct {
			Run   string
			Total struct{ Responses, Input, Output int64 }
		}
		Seen int `json:"responsesSeenInSeveralFiles"`
		Bad  int `json:"malformedLines"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	workers := 0
	for _, r := range res.Runs {
		if strings.HasPrefix(r.Run, "agent-") {
			workers++
			if r.Total.Responses == 0 {
				t.Errorf("%s has no responses", r.Run)
			}
		}
	}
	if workers != 3 || res.Seen != 1 || res.Bad != 0 {
		t.Errorf("workers %d shared %d malformed %d", workers, res.Seen, res.Bad)
	}
}
