package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

func TestExportMergeIdempotentAndVerify(t *testing.T) {
	ctx := context.Background()
	cat := embedded(t)

	// Machine A (laptop): has main session s1 with resp-1 (non-terminal 100 out) and resp-2 (terminal 200 out), plus subagent s1/a1 with resp-3.
	dirA := stateDir(t)
	sA := openAt(t, dirA, cat)
	cA1 := fileCursor(t, sA, event.Claude, "/a/s1.jsonl", "/ws", "s1", "", false)
	cA2 := fileCursor(t, sA, event.Claude, "/a/s1/subagents/agent-a1.jsonl", "/ws", "s1", "a1", true)
	apply(t, sA, cA1,
		rl(event.Response{
			Run:       event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:        "resp-1",
			RequestID: "req-1",
			At:        t0,
			HasTime:   true,
			Model:     "claude-sonnet-4-5-20250929",
			Bedrock:   true,
			Tokens:    price.Tokens{Input: ip(1000), Output: ip(100), CacheRead: ip(500)},
		}),
		rl(event.Response{
			Run:       event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:        "resp-2",
			RequestID: "req-2",
			At:        t0.Add(time.Minute),
			HasTime:   true,
			Model:     "claude-sonnet-4-5-20250929",
			Bedrock:   false,
			Terminal:  true,
			Tokens:    price.Tokens{Input: ip(2000), Output: ip(200)},
		}),
	)
	apply(t, sA, cA2,
		rl(event.Response{
			Run:      event.RunKey{Harness: event.Claude, Session: "s1", Agent: "a1"},
			ID:       "resp-3",
			At:       t0.Add(2 * time.Minute),
			HasTime:  true,
			Model:    "claude-sonnet-4-5-20250929",
			Bedrock:  true,
			Terminal: true,
			Tokens:   price.Tokens{Input: ip(500), Output: ip(50)},
		}),
	)

	// Machine B (workstation): overlapping resp-1 (with terminal 150 out), overlapping resp-2, and unique resp-4 (Pi/Copilot).
	dirB := stateDir(t)
	sB := openAt(t, dirB, cat)
	cB1 := fileCursor(t, sB, event.Claude, "/b/s1.jsonl", "/ws", "s1", "", false)
	cB2 := fileCursor(t, sB, event.Pi, "/b/s2.jsonl", "/ws", "s2", "", false)
	apply(t, sB, cB1,
		rl(event.Response{
			Run:       event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:        "resp-1",
			RequestID: "req-1",
			At:        t0,
			HasTime:   true,
			Model:     "claude-sonnet-4-5-20250929",
			Bedrock:   true,
			Terminal:  true,
			Tokens:    price.Tokens{Input: ip(1000), Output: ip(150), CacheRead: ip(500)},
		}),
		rl(event.Response{
			Run:       event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:        "resp-2",
			RequestID: "req-2",
			At:        t0.Add(time.Minute),
			HasTime:   true,
			Model:     "claude-sonnet-4-5-20250929",
			Bedrock:   false,
			Terminal:  true,
			Tokens:    price.Tokens{Input: ip(2000), Output: ip(200)},
		}),
	)
	apply(t, sB, cB2,
		rl(event.Response{
			Run:           event.RunKey{Harness: event.Pi, Session: "s2"},
			ID:            "resp-4",
			At:            t0.Add(3 * time.Minute),
			HasTime:       true,
			Model:         "gpt-4o",
			OtherProvider: "github-copilot",
			Terminal:      true,
			Tokens:        price.Tokens{Input: ip(300), Output: ip(80)},
		}),
	)

	// Export from A via ReadOnly Reader.
	rA, err := OpenReadOnly(ctx, dirA, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer rA.Close()
	var bufA bytes.Buffer
	expA, err := rA.Export(ctx, &bufA, ExportOptions{Now: func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	if expA.Runs != 2 || expA.Facts != 3 {
		t.Fatalf("unexpected expA: %+v", expA)
	}

	// Export from B via Store.
	var bufB bytes.Buffer
	expB, err := sB.Export(ctx, &bufB, ExportOptions{Now: func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	if expB.Runs != 2 || expB.Facts != 3 {
		t.Fatalf("unexpected expB: %+v", expB)
	}

	// Target ledger T.
	dirT := stateDir(t)
	sT := openAt(t, dirT, cat)

	// Dry-run merge of A should report inserts without modifying T.
	dryStats, err := sT.MergeBundle(ctx, bytes.NewReader(bufA.Bytes()), MergeOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dryStats.RunsInserted != 2 || dryStats.FactsInserted != 3 || dryStats.GenerationAfter != dryStats.GenerationBefore {
		t.Fatalf("unexpected dryStats: %+v", dryStats)
	}
	var cnt int64
	if err := sT.db.QueryRowContext(ctx, `SELECT count(*) FROM facts`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("dry-run modified facts: cnt=%d err=%v", cnt, err)
	}

	// Merge A then B.
	stA, err := sT.MergeBundle(ctx, bytes.NewReader(bufA.Bytes()), MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if stA.RunsInserted != 2 || stA.FactsInserted != 3 {
		t.Fatalf("unexpected stA: %+v", stA)
	}

	stB, err := sT.MergeBundle(ctx, bytes.NewReader(bufB.Bytes()), MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if stB.RunsInserted != 1 || stB.FactsInserted != 1 || stB.FactsUpdated != 1 || stB.FactsSkipped != 1 {
		t.Fatalf("unexpected stB: %+v", stB)
	}

	// Verify rollups match facts.
	rT, err := OpenReadOnly(ctx, dirT, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer rT.Close()
	v1, err := rT.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !v1.OK || len(v1.Differences) > 0 {
		t.Fatalf("verify failed after merge: %+v", v1)
	}

	// Capture series totals after first merge pass.
	ser1, err := rT.Series(ctx, wire.SeriesQuery{From: t0, To: t0.Add(time.Hour), Bucket: "minute", GroupBy: "none", Zone: time.UTC, ZoneName: "UTC"})
	if err != nil {
		t.Fatal(err)
	}

	var factCount1, runCount1, minCount1, rtCount1 int64
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM facts`).Scan(&factCount1)
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM runs`).Scan(&runCount1)
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM minute_usage`).Scan(&minCount1)
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM run_totals`).Scan(&rtCount1)
	if factCount1 != 4 || runCount1 != 3 {
		t.Fatalf("unexpected row counts: facts=%d runs=%d", factCount1, runCount1)
	}

	// Merge A and B a SECOND time: must be 100% idempotent with zero changes.
	stA2, err := sT.MergeBundle(ctx, bytes.NewReader(bufA.Bytes()), MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if stA2.FactsInserted != 0 || stA2.FactsUpdated != 0 || stA2.GenerationAfter != stA2.GenerationBefore {
		t.Fatalf("second merge of A was not a no-op: %+v", stA2)
	}
	stB2, err := sT.MergeBundle(ctx, bytes.NewReader(bufB.Bytes()), MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if stB2.FactsInserted != 0 || stB2.FactsUpdated != 0 || stB2.GenerationAfter != stB2.GenerationBefore {
		t.Fatalf("second merge of B was not a no-op: %+v", stB2)
	}

	var factCount2, runCount2, minCount2, rtCount2 int64
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM facts`).Scan(&factCount2)
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM runs`).Scan(&runCount2)
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM minute_usage`).Scan(&minCount2)
	_ = sT.db.QueryRowContext(ctx, `SELECT count(*) FROM run_totals`).Scan(&rtCount2)
	if factCount1 != factCount2 || runCount1 != runCount2 || minCount1 != minCount2 || rtCount1 != rtCount2 {
		t.Fatalf("row counts changed on re-merge: (%d,%d,%d,%d) vs (%d,%d,%d,%d)",
			factCount1, runCount1, minCount1, rtCount1, factCount2, runCount2, minCount2, rtCount2)
	}

	ser2, err := rT.Series(ctx, wire.SeriesQuery{From: t0, To: t0.Add(time.Hour), Bucket: "minute", GroupBy: "none", Zone: time.UTC, ZoneName: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ser1.Buckets) != len(ser2.Buckets) {
		t.Fatalf("series bucket count changed: %d vs %d", len(ser1.Buckets), len(ser2.Buckets))
	}
	if !reflect.DeepEqual(ser1.Groups, ser2.Groups) {
		t.Fatalf("series groups changed on re-merge:\n%#v\nvs\n%#v", ser1.Groups, ser2.Groups)
	}

	// Verify resp-1 has output=150 (max of 100 and 150).
	var resp1Out int64
	if err := sT.db.QueryRowContext(ctx, `SELECT output FROM facts WHERE response_id = 'resp-1'`).Scan(&resp1Out); err != nil {
		t.Fatal(err)
	}
	if resp1Out != 150 {
		t.Fatalf("resp-1 output = %d, want 150", resp1Out)
	}
}

func TestExportSinceFilter(t *testing.T) {
	ctx := context.Background()
	cat := embedded(t)
	dir := stateDir(t)
	s := openAt(t, dir, cat)

	c1 := fileCursor(t, s, event.Claude, "/a/s1.jsonl", "/ws", "s1", "", false)
	c2 := fileCursor(t, s, event.Claude, "/a/s2.jsonl", "/ws", "s2", "", false)
	apply(t, s, c1,
		rl(event.Response{
			Run:      event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:       "old-resp",
			At:       t0,
			HasTime:  true,
			Model:    "claude-sonnet-4-5-20250929",
			Bedrock:  true,
			Terminal: true,
			Tokens:   price.Tokens{Input: ip(100), Output: ip(10)},
		}),
	)
	apply(t, s, c2,
		rl(event.Response{
			Run:      event.RunKey{Harness: event.Claude, Session: "s2"},
			ID:       "new-resp",
			At:       t0.Add(24 * time.Hour),
			HasTime:  true,
			Model:    "claude-sonnet-4-5-20250929",
			Bedrock:  true,
			Terminal: true,
			Tokens:   price.Tokens{Input: ip(200), Output: ip(20)},
		}),
	)

	var buf bytes.Buffer
	stats, err := s.Export(ctx, &buf, ExportOptions{Since: t0.Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Facts != 1 || stats.Runs != 1 {
		t.Fatalf("unexpected since-filtered stats: %+v", stats)
	}
	out := buf.String()
	if strings.Contains(out, "old-resp") || !strings.Contains(out, "new-resp") {
		t.Fatalf("since filter did not isolate new-resp: %s", out)
	}
}

// Reader.Export works against a genuine schema 13 ledger whose facts table predates response_kind:
// its facts export with no kind, while a schema 14 ledger keeps each fact's kind.
func TestExportSchemaV13WithoutResponseKind(t *testing.T) {
	ctx := context.Background()
	cat := embedded(t)
	dir := stateDir(t)
	s := openAt(t, dir, cat)
	c := fileCursor(t, s, event.Pi, "/p/s1.jsonl", "/ws", "s1", "", false)
	apply(t, s, c,
		rl(event.Response{
			Run:      event.RunKey{Harness: event.Pi, Session: "s1"},
			ID:       "s1:m1",
			At:       t0,
			HasTime:  true,
			Model:    "claude-sonnet-4-5-20250929",
			Bedrock:  true,
			Terminal: true,
			Kind:     event.ResponseKindAssistant,
			Tokens:   price.Tokens{Input: ip(1000), Output: ip(100)},
		}),
		rl(event.Response{
			Run:      event.RunKey{Harness: event.Pi, Session: "s1"},
			ID:       "s1:f1",
			At:       t0.Add(time.Minute),
			HasTime:  true,
			Model:    "claude-sonnet-4-5-20250929",
			Bedrock:  true,
			Terminal: true,
			Kind:     event.ResponseKindCompactionFailed,
			Tokens:   price.Tokens{Input: ip(2000), Output: ip(200)},
		}),
	)

	exportKinds := func(t *testing.T) map[string]*string {
		t.Helper()
		r, err := OpenReadOnly(ctx, dir, cat)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var buf bytes.Buffer
		if _, err := r.Export(ctx, &buf, ExportOptions{Now: func() time.Time { return t0 }}); err != nil {
			t.Fatalf("Export: %v", err)
		}
		kinds := map[string]*string{}
		for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var line struct {
				Kind         string  `json:"kind"`
				ResponseID   string  `json:"responseId"`
				ResponseKind *string `json:"responseKind"`
			}
			if err := json.Unmarshal([]byte(raw), &line); err != nil {
				t.Fatalf("decode export line %q: %v", raw, err)
			}
			if line.Kind == "fact" {
				kinds[line.ResponseID] = line.ResponseKind
			}
		}
		return kinds
	}

	// Positive control: the schema 14 export carries the stored kinds.
	kinds14 := exportKinds(t)
	if len(kinds14) != 2 || kinds14["s1:m1"] == nil || *kinds14["s1:m1"] != event.ResponseKindAssistant ||
		kinds14["s1:f1"] == nil || *kinds14["s1:f1"] != event.ResponseKindCompactionFailed {
		t.Fatalf("v%d exported kinds = %v", SchemaVersion, kinds14)
	}

	s.Close()
	path := filepath.Join(dir, FileName)
	// Missing response_kind column at SchemaVersion-1: Export must still succeed without responseKind.
	rawDB(t, path, `ALTER TABLE facts DROP COLUMN response_kind`, fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion-1))

	kinds13 := exportKinds(t)
	if len(kinds13) != 2 {
		t.Fatalf("v13 exported %d facts, want 2", len(kinds13))
	}
	for id, kind := range kinds13 {
		if kind != nil {
			t.Errorf("v13 fact %s exported responseKind %q, want none", id, *kind)
		}
	}
}

func TestMergeBundleBackgroundVsTwinnedBidirectional(t *testing.T) {
	ctx := context.Background()
	cat := embedded(t)

	// Direction 1: target holds an untwinned background fact + request,
	// incoming bundle holds the twinned transcript fact + request.
	t.Run("target_background_incoming_twinned", func(t *testing.T) {
		dirT := stateDir(t)
		sT := openAt(t, dirT, cat)
		cuT := fileCursor(t, sT, event.Claude, "/t/.cloud-usage/claude-v2/c.jsonl", "/ws", "", "", false)
		apply(t, sT, cuT, cloudRec{
			id:      "req-1",
			session: "s1",
			qs:      "repl_main_thread",
			at:      t0,
			bedrock: true,
			in:      100,
			out:     50,
			cr:      20,
			cw:      10,
		}.line())

		dirSrc := stateDir(t)
		sSrc := openAt(t, dirSrc, cat)
		tlSrc := fileCursor(t, sSrc, event.Claude, "/src/s1.jsonl", "/ws", "s1", "", false)
		apply(t, sSrc, tlSrc, rl(event.Response{
			Run:       event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:        "resp-1",
			RequestID: "req-1",
			At:        t0,
			HasTime:   true,
			Model:     fable,
			Bedrock:   true,
			Terminal:  true,
			Tokens:    price.Tokens{Input: ip(100), Output: ip(50), CacheRead: ip(20), CacheWrite5m: ip(10)},
		}))

		var buf bytes.Buffer
		if _, err := sSrc.Export(ctx, &buf, ExportOptions{Now: func() time.Time { return t0 }}); err != nil {
			t.Fatalf("Export: %v", err)
		}

		if _, err := sT.MergeBundle(ctx, bytes.NewReader(buf.Bytes()), MergeOptions{}); err != nil {
			t.Fatalf("MergeBundle: %v", err)
		}

		if got := rows(t, sT.db, `SELECT response_id, input, output FROM facts`); !reflect.DeepEqual(got, []string{"resp-1|100|50"}) {
			t.Fatalf("facts = %v, want [resp-1|100|50]", got)
		}
		if got := rows(t, sT.db, `SELECT q.request_id, f.response_id, q.twin, q.recorded FROM requests q JOIN facts f ON f.id = q.fact_id`); !reflect.DeepEqual(got, []string{"req-1|resp-1|1|1"}) {
			t.Fatalf("requests = %v, want [req-1|resp-1|1|1]", got)
		}
		if got := q1(t, sT, `SELECT coalesce(sum(output), 0) FROM run_totals`); got != "50" {
			t.Fatalf("run_totals output = %s, want 50", got)
		}

		rT, err := OpenReadOnly(ctx, dirT, cat)
		if err != nil {
			t.Fatal(err)
		}
		defer rT.Close()
		v, err := rT.Verify(ctx)
		if err != nil || !v.OK {
			t.Fatalf("Verify failed: ok=%v err=%v diffs=%+v", v.OK, err, v.Differences)
		}

		st2, err := sT.MergeBundle(ctx, bytes.NewReader(buf.Bytes()), MergeOptions{})
		if err != nil {
			t.Fatalf("second MergeBundle: %v", err)
		}
		if st2.FactsInserted != 0 || st2.FactsUpdated != 0 || st2.RequestsMerged != 0 || st2.GenerationAfter != st2.GenerationBefore {
			t.Fatalf("second MergeBundle not idempotent: %+v", st2)
		}
	})

	// Direction 2: target holds a twinned transcript fact + request,
	// incoming bundle holds the untwinned background fact + request.
	t.Run("target_twinned_incoming_background", func(t *testing.T) {
		dirT := stateDir(t)
		sT := openAt(t, dirT, cat)
		tlT := fileCursor(t, sT, event.Claude, "/t/s1.jsonl", "/ws", "s1", "", false)
		apply(t, sT, tlT, rl(event.Response{
			Run:       event.RunKey{Harness: event.Claude, Session: "s1"},
			ID:        "resp-1",
			RequestID: "req-1",
			At:        t0,
			HasTime:   true,
			Model:     fable,
			Bedrock:   true,
			Terminal:  true,
			Tokens:    price.Tokens{Input: ip(100), Output: ip(50), CacheRead: ip(20), CacheWrite5m: ip(10)},
		}))

		dirSrc := stateDir(t)
		sSrc := openAt(t, dirSrc, cat)
		cuSrc := fileCursor(t, sSrc, event.Claude, "/src/.cloud-usage/claude-v2/c.jsonl", "/ws", "", "", false)
		apply(t, sSrc, cuSrc, cloudRec{
			id:      "req-1",
			session: "s1",
			qs:      "repl_main_thread",
			at:      t0,
			bedrock: true,
			in:      100,
			out:     50,
			cr:      20,
			cw:      10,
		}.line())

		var buf bytes.Buffer
		if _, err := sSrc.Export(ctx, &buf, ExportOptions{Now: func() time.Time { return t0 }}); err != nil {
			t.Fatalf("Export: %v", err)
		}

		if _, err := sT.MergeBundle(ctx, bytes.NewReader(buf.Bytes()), MergeOptions{}); err != nil {
			t.Fatalf("MergeBundle: %v", err)
		}

		if got := rows(t, sT.db, `SELECT response_id, input, output FROM facts`); !reflect.DeepEqual(got, []string{"resp-1|100|50"}) {
			t.Fatalf("facts = %v, want [resp-1|100|50]", got)
		}
		if got := rows(t, sT.db, `SELECT q.request_id, f.response_id, q.twin, q.recorded, q.query_source FROM requests q JOIN facts f ON f.id = q.fact_id`); !reflect.DeepEqual(got, []string{"req-1|resp-1|1|1|repl_main_thread"}) {
			t.Fatalf("requests = %v, want [req-1|resp-1|1|1|repl_main_thread]", got)
		}
		if got := q1(t, sT, `SELECT coalesce(sum(output), 0) FROM run_totals`); got != "50" {
			t.Fatalf("run_totals output = %s, want 50", got)
		}

		rT, err := OpenReadOnly(ctx, dirT, cat)
		if err != nil {
			t.Fatal(err)
		}
		defer rT.Close()
		v, err := rT.Verify(ctx)
		if err != nil || !v.OK {
			t.Fatalf("Verify failed: ok=%v err=%v diffs=%+v", v.OK, err, v.Differences)
		}

		st2, err := sT.MergeBundle(ctx, bytes.NewReader(buf.Bytes()), MergeOptions{})
		if err != nil {
			t.Fatalf("second MergeBundle: %v", err)
		}
		if st2.FactsInserted != 0 || st2.FactsUpdated != 0 || st2.RequestsMerged != 0 || st2.GenerationAfter != st2.GenerationBefore {
			t.Fatalf("second MergeBundle not idempotent: %+v", st2)
		}
	})
}
