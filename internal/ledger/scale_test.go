package ledger

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// TestScaleMillionResponses is done-condition 7; opt in with LEDGER_SCALE=1.
func TestScaleMillionResponses(t *testing.T) {
	if os.Getenv("LEDGER_SCALE") != "1" {
		t.Skip("set LEDGER_SCALE=1")
	}
	const (
		responses = 1_000_000
		sessions  = 2000
		workers   = 2
		limit     = 50 * time.Millisecond
	)
	ctx := context.Background()
	s, r := ledgerPair(t)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	built := time.Now()
	curs := map[event.RunKey]Cursor{}
	for fc, lines := range ledgertest.MillionBatches(responses, sessions, workers, start) {
		k := event.RunKey{Harness: fc.Harness, Session: fc.Session, Agent: fc.Agent}
		c, ok := curs[k]
		if !ok {
			c = fileCursor(t, s, fc.Harness, "/scale/"+fc.Session+"/"+fc.Agent+".jsonl", "ws", fc.Session, fc.Agent, fc.Subagent)
		}
		c.Consumed += int64(len(lines))
		c.Size, c.State = c.Consumed, Current
		if _, err := s.Apply(ctx, Batch{Cursor: c, Lines: lines}); err != nil {
			t.Fatal(err)
		}
		curs[k] = c
	}
	t.Logf("built %d responses over %d sessions in %v", responses, sessions, time.Since(built).Round(time.Second))
	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	end := start.Add(responses * time.Second)
	median := func(name string, f func() error) time.Duration {
		var ds []time.Duration
		for range 20 {
			t0 := time.Now()
			if err := f(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			ds = append(ds, time.Since(t0))
		}
		slices.Sort(ds)
		m := ds[len(ds)/2]
		t.Logf("%s: median %v, min %v, max %v", name, m, ds[0], ds[len(ds)-1])
		return m
	}
	var listed int
	mc := median("Coordinators 24h", func() error {
		got, err := r.Coordinators(ctx, wire.CoordinatorsQuery{From: end.Add(-24 * time.Hour), To: end})
		listed = len(got.Sessions)
		return err
	})
	mid := fmt.Sprintf("s%06d", sessions/2)
	var runs int
	ms := median("Session", func() error {
		got, err := r.Session(ctx, wire.SessionQuery{Session: mid})
		runs = len(got.Runs)
		return err
	})
	t.Logf("coordinators listed %d sessions; session %s has %d runs", listed, mid, runs)
	if listed == 0 || runs != 1+workers {
		t.Fatalf("unexpected answers: %d sessions, %d runs", listed, runs)
	}
	if mc >= limit || ms >= limit {
		for _, q := range []string{
			`SELECT ` + factSums + ` FROM facts WHERE run_id = 1 AND at_ms >= 0 AND at_ms < 1`,
			`SELECT DISTINCT model FROM facts WHERE run_id = 1`,
			`SELECT at_ms, model, priced, cost_pico FROM facts WHERE run_id = 1 AND at_ms IS NOT NULL ORDER BY at_ms, response_id`,
			`SELECT ` + factSums + ` FROM facts WHERE workspace IN ('ws') AND at_ms >= 0 AND at_ms < 1`,
		} {
			t.Logf("plan %s:\n%s", q[:min(len(q), 60)], strings.Join(rows(t, r.db, `EXPLAIN QUERY PLAN `+q), "\n"))
		}
		t.Errorf("median over %v: coordinators %v, session %v", limit, mc, ms)
	}
}
