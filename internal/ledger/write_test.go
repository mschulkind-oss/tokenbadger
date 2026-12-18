package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

var (
	t0              = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	embeddedOnce    sync.Once
	embeddedCatalog *price.Catalog
	embeddedErr     error
)

func ip(n int64) *int64 { return &n }

func embedded(t testing.TB) *price.Catalog {
	t.Helper()
	embeddedOnce.Do(func() {
		embeddedCatalog, embeddedErr = price.Load(nil)
	})
	if embeddedErr != nil {
		t.Fatal(embeddedErr)
	}
	return embeddedCatalog
}

func stateDir(t testing.TB) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func openAt(t testing.TB, dir string, cat *price.Catalog) *Store {
	t.Helper()
	s, err := Open(context.Background(), dir, cat)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func openTest(t testing.TB) *Store {
	t.Helper()
	return openAt(t, stateDir(t), embedded(t))
}

var nextIno atomic.Uint64

// fileCursor stores a new transcript cursor for a synthetic path.
func fileCursor(t testing.TB, s *Store, h event.Harness, path, workspace, session, agent string, subagent bool) Cursor {
	t.Helper()
	c := Cursor{Dev: 1, Ino: nextIno.Add(1), Path: path, Root: "/root", Workspace: workspace, Harness: h,
		Kind: Transcript, State: Behind, Session: session, Agent: agent, Subagent: subagent}
	got, committed, err := s.PutCursor(context.Background(), c)
	if err != nil || !committed || got.ID == 0 {
		t.Fatalf("put cursor: %+v %v %v", got, committed, err)
	}
	return got
}

func sidecarCursor(t testing.TB, s *Store, path, workspace string) Cursor {
	t.Helper()
	c := fileCursor(t, s, event.Claude, path, workspace, "", "", false)
	c.Kind = SidecarKind
	got, _, err := s.PutCursor(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func apply(t testing.TB, s *Store, c Cursor, lines ...event.Line) Applied {
	t.Helper()
	c.Consumed += int64(len(lines))
	c.Size = c.Consumed
	c.State = Current
	a, err := s.Apply(context.Background(), Batch{Cursor: c, Lines: lines})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return a
}

func rl(rs ...event.Response) event.Line { return event.Line{Responses: rs} }

type rsp struct {
	run               event.RunKey
	id, model         string
	at                time.Time
	undated           bool
	terminal, bedrock bool
	firstParty        bool // no Bedrock evidence: a Claude response becomes subscription
	in, out, cr       *int64
	w5, w1, un        *int64
	wire, tier        string
	noDefaultCounters bool // leave nil counters absent instead of filling defaults
}

func (r rsp) ev() event.Response {
	e := event.Response{Run: r.run, ID: r.id, Model: r.model, WireModel: r.wire, Tier: r.tier,
		Terminal: r.terminal, Bedrock: r.bedrock || !r.firstParty}
	if !r.undated {
		e.At, e.HasTime = r.at, true
	}
	e.Tokens = price.Tokens{Input: r.in, Output: r.out, CacheRead: r.cr, CacheWrite5m: r.w5, CacheWrite1h: r.w1, CacheWriteUnsplit: r.un}
	if !r.noDefaultCounters {
		if e.Tokens.Input == nil {
			e.Tokens.Input = ip(10)
		}
		if e.Tokens.CacheRead == nil {
			e.Tokens.CacheRead = ip(100)
		}
		if e.Tokens.CacheWrite5m == nil && e.Tokens.CacheWrite1h == nil && e.Tokens.CacheWriteUnsplit == nil {
			e.Tokens.CacheWrite5m, e.Tokens.CacheWrite1h = ip(0), ip(0)
		}
	}
	return e
}

const fable = "claude-fable-5-2"

func claudeKey(session, agent string) event.RunKey {
	return event.RunKey{Harness: event.Claude, Session: session, Agent: agent}
}

// rows renders a query's rows as sorted strings so tables compare without ids.
func rows(t testing.TB, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rs, err := db.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rs.Close()
	cols, _ := rs.Columns()
	var out []string
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			switch x := v.(type) {
			case nil:
				parts[i] = "NULL"
			case []byte:
				parts[i] = fmt.Sprintf("%x", x)
			default:
				parts[i] = fmt.Sprint(x)
			}
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

const factsQ = `SELECT f.harness, f.response_id, r.session_id, r.agent_id, f.workspace, f.role, f.at_ms,
 f.model, f.wire_model, f.tier, f.model_terminal, f.model_at_ms, f.bedrock, f.terminal, f.input, f.output,
 f.cache_read, f.cw5m, f.cw1h, f.cw_unsplit, f.priced, f.cost_pico, f.reason, f.rate_id, f.catalog_revision,
 f.route, f.route_assumed, f.duration_inferred, f.long_context, f.unknown_counter, f.claims, f.channel,
 f.model_inferred FROM facts f JOIN runs r ON r.id = f.run_id`

const claimsQ = `SELECT f.response_id, r.session_id, r.agent_id, c.first_ms, c.session
 FROM response_claims c JOIN facts f ON f.id = c.fact_id JOIN runs r ON r.id = c.run_id`

const minutesQ = `SELECT minute, workspace, harness, model, role, responses, input, output, cache_read, cw5m, cw1h,
 cw_unsplit, cost_pico, unpriced, non_terminal, unknown_counter, route_assumed, duration_inferred, provider_unknown,
 sub_responses, sub_input, sub_output, sub_cache_read, sub_cw5m, sub_cw1h, sub_cw_unsplit, sub_non_terminal,
 sub_unknown_counter, model_inferred, sub_cost_pico, sub_priced, sub_unpriced FROM minute_usage`

const runTotalsQ = `SELECT r.harness, r.session_id, r.agent_id, t.responses, t.input, t.output, t.cache_read, t.cw5m,
 t.cw1h, t.cw_unsplit, t.cost_pico, t.unpriced, t.non_terminal, t.unknown_counter, t.route_assumed,
 t.duration_inferred, t.provider_unknown, t.undated, t.first_ms, t.last_ms, t.sub_responses, t.sub_input,
 t.sub_output, t.sub_cache_read, t.sub_cw5m, t.sub_cw1h, t.sub_cw_unsplit, t.sub_non_terminal, t.sub_unknown_counter,
 t.model_inferred, t.sub_cost_pico, t.sub_priced, t.sub_unpriced FROM run_totals t JOIN runs r ON r.id = t.run_id`

const runsQ = `SELECT r.harness, r.session_id, r.agent_id, r.role, r.workspace, p.session_id, p.agent_id,
 r.link_evidence, r.parent_ref, r.launch_tool_use_id, r.requested_alias, r.agent_type, r.requested_effort,
 r.resolved_model, r.depth, r.has_request FROM runs r LEFT JOIN runs p ON p.id = r.parent_run_id`

// Test-local fold: both rollups recomputed from facts, metered and subscription columns apart.
const foldMetered = `count(*), sum(CASE WHEN m THEN coalesce(input, 0) ELSE 0 END),
 sum(CASE WHEN m THEN coalesce(output, 0) ELSE 0 END), sum(CASE WHEN m THEN coalesce(cache_read, 0) ELSE 0 END),
 sum(CASE WHEN m THEN coalesce(cw5m, 0) ELSE 0 END), sum(CASE WHEN m THEN coalesce(cw1h, 0) ELSE 0 END),
 sum(CASE WHEN m AND cw5m IS NULL AND cw1h IS NULL THEN coalesce(cw_unsplit, 0) ELSE 0 END),
 sum(CASE WHEN m AND priced = 1 THEN cost_pico ELSE 0 END), sum(m AND priced = 0), sum(m AND terminal = 0),
 sum(CASE WHEN m THEN unknown_counter ELSE 0 END), sum(CASE WHEN m THEN route_assumed ELSE 0 END),
 sum(CASE WHEN m THEN duration_inferred ELSE 0 END), sum(m AND bedrock = 0)`

const foldSub = `sum(NOT m), sum(CASE WHEN m THEN 0 ELSE coalesce(input, 0) END),
 sum(CASE WHEN m THEN 0 ELSE coalesce(output, 0) END), sum(CASE WHEN m THEN 0 ELSE coalesce(cache_read, 0) END),
 sum(CASE WHEN m THEN 0 ELSE coalesce(cw5m, 0) END), sum(CASE WHEN m THEN 0 ELSE coalesce(cw1h, 0) END),
 sum(CASE WHEN NOT m AND cw5m IS NULL AND cw1h IS NULL THEN coalesce(cw_unsplit, 0) ELSE 0 END),
 sum(NOT m AND terminal = 0), sum(CASE WHEN m THEN 0 ELSE unknown_counter END), sum(model_inferred),
 sum(CASE WHEN NOT m AND pt THEN cost_pico ELSE 0 END), sum(NOT m AND pt AND priced = 1), sum(NOT m AND pt AND priced = 0)`

// The channel is recomputed from harness, bedrock and other_provider, independently of the stored column;
// pt marks a per-token provider (GitHub Copilot), whose subscription facts carry a price.
const foldFacts = `(SELECT *, NOT (bedrock = 0 AND (harness = 'claude' OR other_provider != '')) AS m,
 other_provider = 'github-copilot' AS pt FROM facts)`

var foldMinutesQ = `SELECT at_ms / 60000, workspace, harness, model, role, ` + foldMetered + `, ` + foldSub + `
 FROM ` + foldFacts + ` WHERE at_ms IS NOT NULL GROUP BY 1, 2, 3, 4, 5`

var foldRunsQ = `SELECT r.harness, r.session_id, r.agent_id, ` + foldMetered + `, sum(at_ms IS NULL), min(at_ms), max(at_ms), ` +
	foldSub + ` FROM ` + foldFacts + ` f JOIN runs r ON r.id = f.run_id GROUP BY f.run_id`

// checkFold fails unless both rollups equal the fold of facts.
func checkFold(t testing.TB, s *Store) {
	t.Helper()
	if got, want := rows(t, s.db, minutesQ), rows(t, s.db, foldMinutesQ); !reflect.DeepEqual(got, want) {
		t.Errorf("minute_usage differs from fold:\nstored %v\nfold   %v", got, want)
	}
	if got, want := rows(t, s.db, runTotalsQ), rows(t, s.db, foldRunsQ); !reflect.DeepEqual(got, want) {
		t.Errorf("run_totals differs from fold:\nstored %v\nfold   %v", got, want)
	}
	var bad int
	if err := s.db.QueryRow(`SELECT count(*) FROM facts f WHERE f.claims != (SELECT count(*) FROM response_claims c WHERE c.fact_id = f.id)
	  OR f.workspace != (SELECT workspace FROM runs WHERE id = f.run_id) OR f.role != (SELECT role FROM runs WHERE id = f.run_id)`).Scan(&bad); err != nil || bad != 0 {
		t.Errorf("facts disagree with claims or owning run: %d %v", bad, err)
	}
}

type snapshot struct{ Facts, Claims, Minutes, Runs, Totals []string }

func snap(t testing.TB, s *Store) snapshot {
	t.Helper()
	return snapshot{rows(t, s.db, factsQ), rows(t, s.db, claimsQ), rows(t, s.db, minutesQ), rows(t, s.db, runsQ), rows(t, s.db, runTotalsQ)}
}

func gen(t testing.TB, s *Store) int64 {
	t.Helper()
	g, err := s.Generation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func q1(t testing.TB, s *Store, q string, args ...any) string {
	t.Helper()
	r := rows(t, s.db, q, args...)
	if len(r) != 1 {
		t.Fatalf("%s: %d rows %v", q, len(r), r)
	}
	return r[0]
}

func TestReapplyIsIdempotentAndBumpsGeneration(t *testing.T) {
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	lines := []event.Line{
		rl(rsp{run: k, id: "m1", model: fable, at: t0, out: ip(5)}.ev()),
		rl(rsp{run: k, id: "m1", model: fable, at: t0.Add(time.Second), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: fable, at: t0.Add(time.Minute), out: ip(7), terminal: true}.ev()),
	}
	a := apply(t, s, c, lines...)
	if a.Facts != 2 {
		t.Errorf("facts changed = %d, want 2", a.Facts)
	}
	before, g := snap(t, s), gen(t, s)
	b := Batch{Cursor: c, Lines: lines}
	b.Cursor.Consumed, b.Cursor.Size, b.Cursor.State = 3, 3, Current
	a2, err := s.Apply(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	if a2.Facts != 0 || a2.Generation != g+1 || gen(t, s) != g+1 {
		t.Errorf("re-apply: %+v, generation %d -> %d", a2, g, gen(t, s))
	}
	if after := snap(t, s); !reflect.DeepEqual(before, after) {
		t.Errorf("re-apply changed state:\n%v\n%v", before, after)
	}
	checkFold(t, s)
}

func TestPutCursorCommitsOnlyOnChange(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if gen(t, s) != 0 {
		t.Fatal("new ledger generation not 0")
	}
	c := Cursor{Dev: 7, Ino: 9, Path: "/p/a.jsonl", Root: "/p", Workspace: "ws", Harness: event.Claude, Kind: Transcript,
		State: Behind, Size: 10, MtimeNS: 1, HeadHash: []byte{1, 2}, HeadLen: 2}
	st, committed, err := s.PutCursor(ctx, c)
	if err != nil || !committed || st.ID == 0 || gen(t, s) != 1 {
		t.Fatalf("insert: %+v %v %v gen %d", st, committed, err, gen(t, s))
	}
	steps := []struct {
		name   string
		change func(*Cursor)
		commit bool
	}{
		{"identical", func(*Cursor) {}, false},
		{"identical by dev:inode without id", func(c *Cursor) { c.ID = 0 }, false},
		{"mtime only", func(c *Cursor) { c.MtimeNS = 99 }, false},
		{"size", func(c *Cursor) { c.Size = 20 }, true},
		{"consumed", func(c *Cursor) { c.Consumed = 20 }, true},
		{"state", func(c *Cursor) { c.State = Current }, true},
		{"head", func(c *Cursor) { c.HeadHash = []byte{3} }, true},
		{"head length", func(c *Cursor) { c.HeadLen = 1 }, true},
		{"inode", func(c *Cursor) { c.Ino = 10 }, true},
		{"same again", func(*Cursor) {}, false},
	}
	cur := st
	for _, step := range steps {
		g := gen(t, s)
		next := cur
		step.change(&next)
		got, committed, err := s.PutCursor(ctx, next)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if committed != step.commit {
			t.Errorf("%s: committed = %v", step.name, committed)
		}
		want := g
		if step.commit {
			want++
		}
		if gen(t, s) != want {
			t.Errorf("%s: generation %d, want %d", step.name, gen(t, s), want)
		}
		if got.ID != st.ID {
			t.Errorf("%s: id %d", step.name, got.ID)
		}
		cur = got
	}
	if cs, err := s.Cursors(ctx); err != nil || len(cs) != 1 || cs[0].Ino != 10 || cs[0].Workspace != "ws" {
		t.Fatalf("cursors %+v %v", cs, err)
	}
	// The workspace label is fixed once set.
	relabel := cur
	relabel.Workspace, relabel.Size = "other", 30
	if got, _, _ := s.PutCursor(ctx, relabel); got.Workspace != "ws" {
		t.Errorf("workspace relabeled to %q", got.Workspace)
	}
}

func TestMarkGoneAndErrorCommitOnlyOnChange(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	g := gen(t, s)
	if g2, err := s.MarkGone(ctx, []int64{c.ID}); err != nil || g2 != g+1 {
		t.Fatalf("gone: %d %v", g2, err)
	}
	if g3, err := s.MarkGone(ctx, []int64{c.ID}); err != nil || g3 != g+1 {
		t.Fatalf("gone again: %d %v", g3, err)
	}
	if g4, err := s.MarkError(ctx, c.ID, "source-unreadable"); err != nil || g4 != g+2 {
		t.Fatalf("error: %d %v", g4, err)
	}
	if g5, err := s.MarkError(ctx, c.ID, "source-unreadable"); err != nil || g5 != g+2 {
		t.Fatalf("error again: %d %v", g5, err)
	}
	cs, _ := s.Cursors(ctx)
	if cs[0].State != Errored || cs[0].ErrorCode != "source-unreadable" {
		t.Errorf("%+v", cs[0])
	}
}

func TestSkipCountsAndReset(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	lines := []event.Line{{Skip: event.SkipSynthetic}, {Skip: event.SkipAPIError}, {Skip: event.SkipMalformed}, {Skip: event.SkipOversize}, {Skip: event.SkipMalformed}}
	apply(t, s, c, lines...)
	apply(t, s, c, lines[:1]...)
	cs, _ := s.Cursors(ctx)
	if want := (Skips{Synthetic: 2, APIError: 1, Malformed: 2, Oversize: 1}); cs[0].Skips != want {
		t.Errorf("skips %+v want %+v", cs[0].Skips, want)
	}
	b := Batch{Cursor: cs[0], Reset: true, Lines: lines}
	if _, err := s.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	cs, _ = s.Cursors(ctx)
	if want := (Skips{Synthetic: 1, APIError: 1, Malformed: 2, Oversize: 1}); cs[0].Skips != want {
		t.Errorf("after reset %+v want %+v", cs[0].Skips, want)
	}
	// A cursor returned to 0 without facts restarts its skips too.
	zero := cs[0]
	zero.Consumed, zero.State = 0, Behind
	got, committed, err := s.PutCursor(ctx, zero)
	if err != nil || !committed || got.Skips != (Skips{}) {
		t.Errorf("put at 0: %+v %v %v", got.Skips, committed, err)
	}
}

func TestApplyRefusesUnknownCursor(t *testing.T) {
	s := openTest(t)
	_, err := s.Apply(context.Background(), Batch{Cursor: Cursor{ID: 0}})
	if err == nil {
		t.Fatal("apply with zero id succeeded")
	}
	_, err = s.Apply(context.Background(), Batch{Cursor: Cursor{ID: 42, Harness: event.Claude, Kind: Transcript, State: Current}})
	if err == nil || !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("apply with unknown id: %v", err)
	}
	if strings.Contains(err.Error(), "/") {
		t.Errorf("error carries a path: %v", err)
	}
}

func TestSidecarRowReplacedForFile(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	c := sidecarCursor(t, s, "/p/s/subagents/agent-a.meta.json", "ws")
	for _, alias := range []string{"sonnet", "haiku"} {
		sc := &event.Sidecar{Harness: event.Claude, Session: "s", Agent: "a", ToolUseID: "tu", Alias: alias, Depth: ip(1)}
		if _, err := s.Apply(ctx, Batch{Cursor: c, Sidecar: sc}); err != nil {
			t.Fatal(err)
		}
	}
	if got := rows(t, s.db, `SELECT session_id, agent_id, tool_use_id, alias, depth FROM sidecars`); !reflect.DeepEqual(got, []string{"s|a|tu|haiku|1"}) {
		t.Errorf("sidecars %v", got)
	}
}

func TestGeneratedBatchesFoldAndReapply(t *testing.T) {
	s := openTest(t)
	curs := map[event.RunKey]Cursor{}
	feed := func() {
		for ctx, lines := range ledgertest.MillionBatches(3000, 3, 2, t0) {
			k := event.RunKey{Harness: ctx.Harness, Session: ctx.Session, Agent: ctx.Agent}
			c, ok := curs[k]
			if !ok {
				c = fileCursor(t, s, ctx.Harness, "/p/"+ctx.Session+"/"+ctx.Agent+".jsonl", "ws", ctx.Session, ctx.Agent, ctx.Subagent)
			}
			c.Consumed += int64(len(lines))
			c.Size, c.State = c.Consumed, Current
			if _, err := s.Apply(context.Background(), Batch{Cursor: c, Lines: lines}); err != nil {
				t.Fatal(err)
			}
			curs[k] = c
		}
	}
	feed()
	checkFold(t, s)
	before := snap(t, s)
	if got := q1(t, s, `SELECT sum(responses), sum(unpriced) FROM run_totals`); got != "3000|0" {
		t.Errorf("totals %s", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM runs WHERE role = 'subagent' AND link_evidence = 'path'`); got != "6" {
		t.Errorf("path-linked workers %s", got)
	}
	feed()
	if after := snap(t, s); !reflect.DeepEqual(before, after) {
		t.Error("re-reading every batch changed the ledger")
	}
}

func TestPeriodicWALCheckpointTruncate(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	walPath := dir + "/" + FileName + "-wal"

	// Open() runs create() and syncRevision(), advancing writeCount.
	if got := s.writeCount.Load(); got == 0 {
		t.Fatalf("initial writeCount = 0, want > 0")
	}

	// No-op PutCursor (unchanged) must not advance writeCount.
	c := fileCursor(t, s, event.Claude, "/p/wal.jsonl", "ws", "s-wal", "", false)
	afterCursor := s.writeCount.Load()
	if _, committed, err := s.PutCursor(ctx, c); err != nil || committed {
		t.Fatalf("no-op PutCursor committed=%v err=%v", committed, err)
	}
	if got := s.writeCount.Load(); got != afterCursor {
		t.Fatalf("no-op PutCursor incremented writeCount: %d -> %d", afterCursor, got)
	}

	// Perform writes up to just before walCheckpointInterval; the WAL should be non-empty.
	k := claudeKey("s-wal", "")
	i := 0
	for s.writeCount.Load() < walCheckpointInterval-1 {
		i++
		c.Consumed++
		c.Size = c.Consumed
		c.State = Current
		if _, err := s.Apply(ctx, Batch{
			Cursor: c,
			Lines:  []event.Line{rl(rsp{run: k, id: fmt.Sprintf("m-%d", i), model: fable, at: t0.Add(time.Duration(i) * time.Second), out: ip(1)}.ev())},
		}); err != nil {
			t.Fatalf("apply %d: %v", i, err)
		}
	}
	stBefore, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal before checkpoint: %v", err)
	}
	if stBefore.Size() == 0 {
		t.Fatalf("expected non-empty WAL before checkpoint interval, got 0 bytes")
	}

	// The walCheckpointInterval-th committed write triggers PRAGMA wal_checkpoint(TRUNCATE).
	i++
	c.Consumed++
	c.Size = c.Consumed
	if _, err := s.Apply(ctx, Batch{
		Cursor: c,
		Lines:  []event.Line{rl(rsp{run: k, id: fmt.Sprintf("m-%d", i), model: fable, at: t0.Add(time.Duration(i) * time.Second), out: ip(1)}.ev())},
	}); err != nil {
		t.Fatalf("apply %d: %v", i, err)
	}
	if got := s.writeCount.Load(); got != walCheckpointInterval {
		t.Fatalf("writeCount = %d, want %d", got, walCheckpointInterval)
	}
	stAfter, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal after checkpoint: %v", err)
	}
	if stAfter.Size() != 0 {
		t.Fatalf("WAL size after periodic checkpoint = %d, want 0", stAfter.Size())
	}
}

func TestPiRecapTwinDeduplication(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir() + "/state"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := openAt(t, dir, embedded(t))

	c1 := fileCursor(t, s, event.Pi, "/p/s1.jsonl", "w", "s1", "", false)
	c2 := fileCursor(t, s, event.Pi, "/p/s1.jsonl.recap-usage.jsonl", "w", "s1", "", false)

	k := event.RunKey{Harness: event.Pi, Session: "s1"}
	t0 := time.Date(2026, 12, 18, 15, 35, 1, 541_000_000, time.UTC)

	// Order 1: inline response_kind='recap' arrives first, then sidecar ':recap:' twin 2ms later.
	inline1 := rsp{run: k, id: "s1:83ca9b25", model: "gemini-4-neon", at: t0, terminal: true, in: ip(774), out: ip(256)}.ev()
	inline1.Kind = "recap"
	sidecar1 := rsp{run: k, id: "s1:recap:e490ee72", model: "gemini-4-neon", at: t0.Add(2 * time.Millisecond), terminal: true, in: ip(774), out: ip(256)}.ev()

	if _, err := s.Apply(ctx, Batch{Cursor: c1, Lines: []event.Line{rl(inline1)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, Batch{Cursor: c2, Lines: []event.Line{rl(sidecar1)}}); err != nil {
		t.Fatal(err)
	}

	// Order 2: sidecar ':recap:' arrives first for a second recap 60s later, then inline twin.
	t1 := t0.Add(60 * time.Second)
	sidecar2 := rsp{run: k, id: "s1:recap:aabbccdd", model: "gemini-4-neon", at: t1, terminal: true, in: ip(626), out: ip(256)}.ev()
	inline2 := rsp{run: k, id: "s1:f2983e3e", model: "gemini-4-neon", at: t1.Add(3 * time.Millisecond), terminal: true, in: ip(626), out: ip(256)}.ev()
	inline2.Kind = "recap"

	if _, err := s.Apply(ctx, Batch{Cursor: c2, Lines: []event.Line{rl(sidecar2)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, Batch{Cursor: c1, Lines: []event.Line{rl(inline2)}}); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM facts WHERE harness = 'pi'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("facts count = %d, want 2 (1 per distinct recap, deduplicated across inline/sidecar twins)", count)
	}
}
