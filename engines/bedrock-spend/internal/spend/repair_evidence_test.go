package spend

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepairProducerEmittedV2(t *testing.T) {
	data, err := os.ReadFile("testdata/cloud-v2-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 65536), 65536)
	records := 0
	for scanner.Scan() {
		records++
		o, code := parseV2(scanner.Bytes())
		if code != "" {
			t.Fatalf("emitted row %d (%s): %s", records, o.Source, code)
		}
		if o.Event.Provider != nil || o.Event.Route != nil || o.Event.Tier != nil {
			t.Fatal("intent became transport", records)
		}
	}
	if err = scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if records != 34 {
		t.Fatal(records)
	}
	e, cfg, repo, _ := testEngine(t, 1)
	path := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/a.jsonl")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var state UpdateState
	for i := 0; i < 40; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 2})
		if err != nil {
			t.Fatal(err)
		}
		if state.Complete {
			break
		}
	}
	if !state.Complete {
		t.Fatal(state)
	}
	count := 0
	roles := map[string]int{}
	if err = e.VisitUsage(testContext, UsageQuery{WorkspaceRoots: []string{repo}}, func(r UsageRow) error {
		count++
		roles[r.EvidenceRole]++
		if r.Price.CostUSD != nil {
			t.Fatal("inferred price")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 34 || roles["independent-operation"] != 18 || roles["summary"] != 10 || roles["diagnostic"] != 6 {
		t.Fatal("operation/alternative projection duplicated or lost evidence", count, roles)
	}
}
func TestRepairMetadataCancellationAndBoundedFrames(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jsonl")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 200000)+"\n{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	s := source{Path: p, Agent: "cloud-usage-v2", Meta: metadataOf(st)}
	r := parseMetadataSource(testContext, parseJob{Source: s, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 1}})
	if r.Err != nil || r.Stats.BytesRead > 4096 || r.Source.Cursor != 4096 {
		t.Fatal(r.Stats, r.Source.Cursor, r.Err)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	cancelled := parseMetadataSource(ctx, parseJob{Source: s, Old: &r.Source, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 1}})
	if cancelled.Err != context.Canceled {
		t.Fatal(cancelled.Err)
	}
	for i := 0; i < 60 && r.Source.Cursor < s.Meta.Size; i++ {
		old := r.Source
		r = parseMetadataSource(testContext, parseJob{Source: s, Old: &old, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 1}})
		if r.Err != nil || r.Stats.BytesRead > 4096 {
			t.Fatal(r.Err, r.Stats)
		}
	}
	if r.Source.Cursor != s.Meta.Size {
		t.Fatal("did not resume", r.Source.Cursor)
	}
}
func TestRepairClientCostValidation(t *testing.T) {
	for _, text := range []string{"-1", "NaN", "Infinity", "null", "\"0.1\"", "1e999"} {
		row, _ := parseRow([]byte(`{"type":"message","id":"x","message":{"role":"assistant","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"cost":{"total":` + text + `}}}}`))
		ev := extract(row, "pi", map[string]any{"id": "s"})
		if ev.ClientCostUSD != nil {
			t.Fatal(text, ev.ClientCostUSD)
		}
		if !strings.Contains(strings.Join(ev.Warnings, ","), "invalid-client-cost") {
			t.Fatal("missing diagnosis", text, ev.Warnings)
		}
	}
	if got := clientCost(json.Number("1e-7")); got == nil || *got != "0.0000001" {
		t.Fatal(got)
	}
}
