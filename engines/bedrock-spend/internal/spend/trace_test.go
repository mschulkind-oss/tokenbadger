package spend

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestAdvanceTracePreservesAccountingAndLocatesSources(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	path := filepath.Join(repo, ".yolo/home/pi/agent/sessions/trace.jsonl")
	writeRows(t, path, testHeader("trace", repo, ""), testPi("trace-response", 2))
	var mu sync.Mutex
	var events []TraceEvent
	state, err := e.Advance(testContext, cfg, AdvanceOptions{OnTrace: func(e TraceEvent) { mu.Lock(); defer mu.Unlock(); events = append(events, e) }})
	if err != nil || !state.Complete {
		t.Fatal(state, err)
	}
	seen := map[string]bool{}
	sourceSeen := false
	for _, event := range events {
		seen[event.Event] = true
		if event.Event == "source.started" && event.Path == path && event.Size > 0 {
			sourceSeen = true
		}
	}
	for _, name := range []string{"batch.started", "phase.started", "source.finished", "batch.finished"} {
		if !seen[name] {
			t.Error("missing", name)
		}
	}
	if !sourceSeen {
		t.Fatal("source cursor/path not traced", events)
	}
	before := state.BytesCommitted
	state, err = e.Advance(testContext, cfg, AdvanceOptions{OnTrace: func(TraceEvent) { panic("observer failure must not affect accounting") }})
	if err != nil || !state.Complete || state.BytesCommitted != before {
		t.Fatal("observer altered accounting", state, err)
	}
}
