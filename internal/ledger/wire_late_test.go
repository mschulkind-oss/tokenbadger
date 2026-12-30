package ledger

import (
	"fmt"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func TestReconcileWireEventsFirstFact(t *testing.T) {
	for _, tc := range []struct {
		name, wireRequestID, factRequestID string
		checked, competitor                bool
		want                               string
	}{
		{"late exact", "req", "req", true, false, "target:request_id"},
		{"late heuristic", "req", "", true, false, "target:heuristic"},
		{"late exact before new heuristic", "req", "req", true, true, "target:request_id"},
		{"late conflicting IDs", "other", "req", true, false, ""},
		{"new conflicting IDs", "other", "req", false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
			defer s.Close()
			insertWire := func(id, requestID string) {
				t.Helper()
				_, err := s.db.ExecContext(t.Context(), `INSERT INTO wire_events
(event_id, at_ms, provider, model, request_id, input_tokens, output_tokens, timing_grain, ingested_at_ms)
VALUES (?, ?, 'anthropic', 'claude-test-1', ?, 100, 10, 'ebpf_wire', ?)`, id, t0.UnixMilli(), requestID, t0.UnixMilli())
				if err != nil {
					t.Fatal(err)
				}
			}
			insertWire("target", tc.wireRequestID)
			if tc.checked {
				if _, err := s.ReconcileWireEvents(t.Context()); err != nil {
					t.Fatal(err)
				}
				if got := q1(t, s, `SELECT reconcile_checked FROM wire_events`); got != "1" {
					t.Fatalf("checked = %s", got)
				}
			}
			if tc.competitor {
				insertWire("competitor", "")
			}
			c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
			ev := rsp{run: claudeKey("s1", ""), id: "m1", model: "claude-test-1", at: t0, in: ip(100), out: ip(10), terminal: true}.ev()
			ev.RequestID = tc.factRequestID
			apply(t, s, c, rl(ev))
			if _, err := s.ReconcileWireEvents(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := q1(t, s, `SELECT COALESCE(group_concat(event_id || ':' || match_method), '') FROM wire_events WHERE matched_fact_id IS NOT NULL`); got != tc.want {
				t.Fatalf("matched event:method = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReconcileWireEvents_InPlaceFactUpdateAndLateRequestLink(t *testing.T) {
	t.Run("in_place_fact_completion", func(t *testing.T) {
		s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
		defer s.Close()

		c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
		// Initial partial streaming fact (output=0, non-terminal).
		apply(t, s, c, rl(rsp{run: claudeKey("s1", ""), id: "m1", model: "claude-test-1", at: t0, in: ip(100), out: ip(0), terminal: false}.ev()))
		if _, err := s.db.ExecContext(t.Context(), `INSERT INTO wire_events
(event_id, at_ms, provider, model, request_id, input_tokens, output_tokens, timing_grain, ingested_at_ms)
VALUES ('w1', ?, 'anthropic', 'claude-test-1', '', 100, 44, 'ebpf_wire', ?)`, t0.UnixMilli(), t0.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconcileWireEvents(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w1'`); got != "0" {
			t.Fatalf("expected unmatched before fact completes, got %s", got)
		}

		// Later streaming line updates the same fact in place (preserving facts.id).
		apply(t, s, c, rl(rsp{run: claudeKey("s1", ""), id: "m1", model: "claude-test-1", at: t0, in: ip(100), out: ip(44), terminal: true}.ev()))
		rec, err := s.ReconcileWireEvents(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if rec.MatchedHeuristic != 1 {
			t.Fatalf("MatchedHeuristic = %d, want 1", rec.MatchedHeuristic)
		}
		if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w1'`); got != "1" {
			t.Fatalf("matched_fact_id = %s, want 1", got)
		}
	})

	t.Run("late_request_id_linkage", func(t *testing.T) {
		s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
		defer s.Close()

		c := fileCursor(t, s, event.Claude, "/p/b.jsonl", "ws", "s2", "", false)
		apply(t, s, c, rl(rsp{run: claudeKey("s2", ""), id: "m2", model: "claude-test-1", at: t0, in: ip(100), out: ip(20), terminal: true}.ev()))
		if _, err := s.db.ExecContext(t.Context(), `INSERT INTO wire_events
(event_id, at_ms, provider, model, request_id, input_tokens, output_tokens, timing_grain, ingested_at_ms)
VALUES ('w2', ?, 'anthropic', 'claude-test-1', 'req-late-link', 999, 99, 'ebpf_wire', ?)`, t0.UnixMilli(), t0.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconcileWireEvents(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w2'`); got != "0" {
			t.Fatalf("expected unmatched before request_id link, got %s", got)
		}

		// Later observed line links request_id='req-late-link' to existing fact id=1.
		ev := rsp{run: claudeKey("s2", ""), id: "m2", model: "claude-test-1", at: t0, in: ip(100), out: ip(20), terminal: true}.ev()
		ev.RequestID = "req-late-link"
		apply(t, s, c, rl(ev))
		rec, err := s.ReconcileWireEvents(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if rec.MatchedRequestID != 1 {
			t.Fatalf("MatchedRequestID = %d, want 1", rec.MatchedRequestID)
		}
		if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w2'`); got != "1" {
			t.Fatalf("matched_fact_id = %s, want 1", got)
		}
	})
}

func TestReconcileWireEvents_MoreThan500DirtyFacts(t *testing.T) {
	s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
	defer s.Close()

	const total = 520
	c := fileCursor(t, s, event.Claude, "/p/bulk.jsonl", "ws", "s-bulk", "", false)
	initial := make([]event.Response, 0, total)
	for i := range total {
		at := t0.Add(time.Duration(i) * time.Second)
		initial = append(initial, rsp{
			run: claudeKey("s-bulk", ""), id: fmt.Sprintf("m-%d", i), model: "claude-test-1",
			at: at, in: ip(100), out: ip(0), terminal: false,
		}.ev())
	}
	apply(t, s, c, rl(initial...))

	// Wire events targeting the earliest facts (id=1 via heuristic, id=2 via request_id),
	// which fall outside the last 500 dirty fact IDs when all 520 facts are updated.
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO wire_events
(event_id, at_ms, provider, model, request_id, input_tokens, output_tokens, timing_grain, ingested_at_ms)
VALUES
('w-early-heur', ?, 'anthropic', 'claude-test-1', '', 100, 44, 'ebpf_wire', ?),
('w-early-req', ?, 'anthropic', 'claude-test-1', 'req-early-2', 999, 99, 'ebpf_wire', ?)`,
		t0.UnixMilli(), t0.UnixMilli(),
		t0.Add(time.Second).UnixMilli(), t0.Add(time.Second).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconcileWireEvents(t.Context()); err != nil {
		t.Fatal(err)
	}

	updates := make([]event.Response, 0, total)
	for i := range total {
		at := t0.Add(time.Duration(i) * time.Second)
		outTok := int64(10)
		if i == 0 {
			outTok = 44
		}
		ev := rsp{
			run: claudeKey("s-bulk", ""), id: fmt.Sprintf("m-%d", i), model: "claude-test-1",
			at: at, in: ip(100), out: ip(outTok), terminal: true,
		}.ev()
		if i == 1 {
			ev.RequestID = "req-early-2"
		}
		updates = append(updates, ev)
	}
	apply(t, s, c, rl(updates...))

	rec, err := s.ReconcileWireEvents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rec.MatchedRequestID != 1 {
		t.Fatalf("MatchedRequestID = %d, want 1", rec.MatchedRequestID)
	}
	if rec.MatchedHeuristic != 1 {
		t.Fatalf("MatchedHeuristic = %d, want 1", rec.MatchedHeuristic)
	}
	if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w-early-heur'`); got != "1" {
		t.Fatalf("w-early-heur matched_fact_id = %s, want 1", got)
	}
	if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w-early-req'`); got != "2" {
		t.Fatalf("w-early-req matched_fact_id = %s, want 2", got)
	}
	if got := q1(t, s, `SELECT COUNT(*) FROM meta WHERE key = ?`, wireReconcileDirtyFactsMeta); got != "0" {
		t.Fatalf("dirty facts meta count = %s, want 0", got)
	}
}
