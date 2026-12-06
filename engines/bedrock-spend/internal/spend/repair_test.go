package spend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepairFairScheduling(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	dir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	a := []map[string]any{testHeader("a", repo, "")}
	for i := 0; i < 20; i++ {
		a = append(a, testPi(strings.Repeat("a", i+1), 1))
	}
	writeRows(t, filepath.Join(dir, "a.jsonl"), a...)
	writeRows(t, filepath.Join(dir, "b.jsonl"), testHeader("b", repo, ""), testPi("b", 1))
	for i := 0; i < 4; i++ {
		if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1}); err != nil {
			t.Fatal(err)
		}
	}
	events, err := e.Events(testContext)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if str(ev.SessionID) == "b" {
			found = true
		}
	}
	if !found {
		t.Fatal("later healthy source starved by first pending source")
	}
}
func TestRepairGiantFrameBound(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "giant.jsonl")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 2<<20)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	r := parseSource(testContext, parseJob{Source: source{Path: p, Agent: "pi", Meta: metadataOf(st)}, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 10}})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if r.Stats.BytesRead > 4096 || r.Source.Cursor != 4096 {
		t.Fatalf("unbounded frame bytes=%d cursor=%d", r.Stats.BytesRead, r.Source.Cursor)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	resumed := parseSource(ctx, parseJob{Source: source{Path: p, Agent: "pi", Meta: metadataOf(st)}, Old: &r.Source, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 10}})
	if resumed.Err != context.Canceled {
		t.Fatal(resumed.Err)
	}
}
func TestRepairClientCost(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	row := testPi("response", 1)
	object(object(row["message"])["usage"])["cost"] = map[string]any{"total": 0.125}
	compact := map[string]any{"type": "compaction", "id": "compact", "timestamp": "2026-10-08T12:00:00Z", "usage": map[string]any{"input": 1, "output": 2, "cacheRead": 0, "cacheWrite": 0, "cost": map[string]any{"total": 0.25}}}
	writeRows(t, filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl"), testHeader("s", repo, ""), row, compact)
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{}); err != nil {
		t.Fatal(err)
	}
	costs := map[string]string{}
	if err := e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.ClientCostUSD != nil {
			costs[r.Event.Kind] = *r.ClientCostUSD
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if costs["message"] != "0.125" || costs["compaction"] != "0.25" {
		t.Fatal("client costs lost", costs)
	}
}
