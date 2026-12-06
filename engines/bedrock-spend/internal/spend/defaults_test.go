package spend

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestAdvanceResumeAndWindow(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", repo, ""), testPi("a", 1), testPi("b", 2))
	state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
	if err != nil || state.Complete {
		t.Fatal(state, err)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if _, err = e.Advance(ctx, cfg, AdvanceOptions{MaxLines: 1}); err == nil {
		t.Fatal("cancel ignored")
	}
	for i := 0; i < 5 && !state.Complete; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !state.Complete {
		t.Fatal(state)
	}
	count := func(q UsageQuery) int {
		n := 0
		if err := e.VisitUsage(testContext, q, func(UsageRow) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(UsageQuery{WorkspaceRoots: []string{repo}}); n != 2 {
		t.Fatal(n)
	}
	end := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	if n := count(UsageQuery{To: &end}); n != 0 {
		t.Fatal("exclusive upper", n)
	}
	start := end.Add(time.Microsecond)
	if n := count(UsageQuery{From: &start}); n != 0 {
		t.Fatal("fractional lower", n)
	}
	before := state.BytesCommitted
	state, err = e.Advance(testContext, cfg, AdvanceOptions{})
	if err != nil || state.BytesCommitted != before {
		t.Fatal("warm cache reparsed", state, err)
	}
	appendRow(t, p, testPi("c", 3))
	state, err = e.Advance(testContext, cfg, AdvanceOptions{})
	if err != nil || !state.Complete || count(UsageQuery{}) != 3 {
		t.Fatal(state, err)
	}
}
