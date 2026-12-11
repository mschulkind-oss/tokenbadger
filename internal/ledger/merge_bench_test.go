package ledger

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func BenchmarkStoreApplyMultiTx(b *testing.B) {
	ctx := context.Background()
	dir := stateDir(b)
	cat := embedded(b)
	s, err := Open(ctx, dir, cat)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer s.Close()

	c, _, err := s.PutCursor(ctx, Cursor{
		Dev: 1, Ino: 1, Path: "/bench/session.jsonl", Root: "/bench",
		Workspace: "/ws/bench", Harness: event.Pi, Kind: Transcript, State: Behind, Session: "bench-s1",
	})
	if err != nil {
		b.Fatalf("PutCursor: %v", err)
	}

	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		at := base.Add(time.Duration(i) * time.Second)
		in, out, cr := int64(1000+i%100), int64(250+i%50), int64(8000+i%500)
		ev := rsp{
			run:      event.RunKey{Harness: event.Pi, Session: "bench-s1"},
			id:       fmt.Sprintf("bench-s1:m%d", i),
			model:    "gpt-6.1-sol",
			at:       at,
			in:       &in,
			out:      &out,
			cr:       &cr,
			terminal: true,
		}.ev()
		ev.OtherProvider = "github-copilot"
		ev.RequestID = fmt.Sprintf("req-%d", i)
		c.Consumed += 128
		if _, err := s.Apply(ctx, Batch{Cursor: c, Lines: []event.Line{rl(ev)}}); err != nil {
			b.Fatalf("Apply(%d): %v", i, err)
		}
	}
}

func TestStoreHotStmtsCacheReusedAcrossTransactions(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := embedded(t)
	s, err := Open(ctx, dir, cat)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	c, _, err := s.PutCursor(ctx, Cursor{
		Dev: 1, Ino: 1, Path: "/cache-test/session.jsonl", Root: "/cache-test",
		Workspace: "/ws/cache", Harness: event.Pi, Kind: Transcript, State: Behind, Session: "cache-s1",
	})
	if err != nil {
		t.Fatalf("PutCursor: %v", err)
	}

	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for i := range 3 {
		in, out := int64(100*(i+1)), int64(25*(i+1))
		ev := rsp{
			run:      event.RunKey{Harness: event.Pi, Session: "cache-s1"},
			id:       fmt.Sprintf("cache-s1:m%d", i),
			model:    "gpt-6.1-sol",
			at:       base.Add(time.Duration(i) * time.Minute),
			in:       &in,
			out:      &out,
			terminal: true,
		}.ev()
		ev.OtherProvider = "github-copilot"
		ev.RequestID = fmt.Sprintf("cache-req-%d", i)
		c.Consumed += 64
		if _, err := s.Apply(ctx, Batch{Cursor: c, Lines: []event.Line{rl(ev)}}); err != nil {
			t.Fatalf("Apply(%d): %v", i, err)
		}
	}

	// Update an existing fact to exercise selectClaimsByFactQ via applier.query.
	in2, out2 := int64(150), int64(40)
	evUpdate := rsp{
		run:      event.RunKey{Harness: event.Pi, Session: "cache-s1"},
		id:       "cache-s1:m0",
		model:    "gpt-6.1-sol",
		at:       base,
		in:       &in2,
		out:      &out2,
		terminal: true,
	}.ev()
	evUpdate.OtherProvider = "github-copilot"
	c.Consumed += 64
	if _, err := s.Apply(ctx, Batch{Cursor: c, Lines: []event.Line{rl(evUpdate)}}); err != nil {
		t.Fatalf("Apply(update): %v", err)
	}

	s.stmtMu.Lock()
	cached := len(s.stmts)
	s.stmtMu.Unlock()
	if cached != len(hotApplySQL) {
		t.Fatalf("cached hot statements = %d, want %d", cached, len(hotApplySQL))
	}

	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !v.OK {
		t.Fatalf("Verify diffs = %+v", v.Differences)
	}
}
