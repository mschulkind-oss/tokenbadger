package ledger

import (
	"testing"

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
