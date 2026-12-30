package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// dropV4 turns a fresh ledger's tables back into schema 3's.
func dropV4() []string { return append(dropV5(), `ALTER TABLE facts DROP COLUMN other_provider`) }

// dropV6 turns a fresh ledger's tables back into schema 5's.
func dropV6() []string {
	out := []string{
		`DROP TABLE IF EXISTS verdicts`,
		`DROP TABLE IF EXISTS reconciliation_findings`,
		`DROP TABLE IF EXISTS fact_price_history`,
		`ALTER TABLE facts DROP COLUMN response_kind`,
	}
	for _, table := range []string{"minute_usage", "run_totals"} {
		for _, col := range strings.Fields(strings.ReplaceAll(subPriceCols, ",", "")) {
			out = append(out, `ALTER TABLE `+table+` DROP COLUMN `+col)
		}
	}
	return out
}

// dropV5 turns a fresh ledger's tables back into schema 4's.
func dropV5() []string {
	return append(dropV6(), `ALTER TABLE facts DROP COLUMN model_inferred`, `ALTER TABLE minute_usage DROP COLUMN model_inferred`,
		`ALTER TABLE run_totals DROP COLUMN model_inferred`, `ALTER TABLE files DROP COLUMN carried_model`,
		`ALTER TABLE files DROP COLUMN carried_bedrock`, `ALTER TABLE files DROP COLUMN carried_provider`)
}

// dropV3 turns a fresh ledger's tables back into schema 2's.
func dropV3() []string {
	return append(dropV4(), `DROP TABLE requests`, `DROP INDEX facts_legacy`, `ALTER TABLE facts DROP COLUMN request_named`,
		`ALTER TABLE files DROP COLUMN skip_incomplete`, `ALTER TABLE files DROP COLUMN skip_other`)
}

func withRequest(r event.Response, id string) event.Response {
	r.RequestID = id
	return r
}

type cloudRec struct {
	id, session, qs string
	at              time.Time
	bedrock         bool
	in, out, cr, cw int64
	model           string
}

func (c cloudRec) line() event.Line {
	if c.model == "" {
		c.model = fable
	}
	return event.Line{Records: []event.Record{{RequestID: c.id, Session: c.session, At: c.at, HasTime: true,
		Model: c.model, WireModel: "global.anthropic." + c.model, Bedrock: c.bedrock, QuerySource: c.qs,
		Tokens: price.Tokens{Input: ip(c.in), Output: ip(c.out), CacheRead: ip(c.cr), CacheWriteUnsplit: ip(c.cw)}}}}
}

const requestsQ = `SELECT q.request_id, f.response_id, q.twin, q.recorded, q.query_source, q.session, q.bedrock,
 q.token_mismatch, q.channel_mismatch FROM requests q JOIN facts f ON f.id = q.fact_id`

type reqFixture struct {
	s              *Store
	dir            string
	transcript, cu Cursor
}

func newReqFixture(t *testing.T) reqFixture {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	return reqFixture{s, dir,
		fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false),
		fileCursor(t, s, event.Claude, "/p/.cloud-usage/claude-v2/c.jsonl", "ws", "", "", false)}
}

// both applies the transcript lines and the record lines in the given order.
func (f reqFixture) both(t *testing.T, recordFirst bool, tl []event.Line, rec []event.Line) {
	t.Helper()
	if recordFirst {
		apply(t, f.s, f.cu, rec...)
		apply(t, f.s, f.transcript, tl...)
		return
	}
	apply(t, f.s, f.transcript, tl...)
	apply(t, f.s, f.cu, rec...)
}

func TestRequestOneFactEitherOrder(t *testing.T) {
	main := claudeKey("s1", "")
	tl := []event.Line{
		rl(withRequest(rsp{run: main, id: "m1", model: fable, at: t0, out: ip(1), w5: ip(100), w1: ip(0)}.ev(), "req_1")),
		rl(withRequest(rsp{run: main, id: "m1", model: fable, at: t0.Add(time.Second), out: ip(50), w5: ip(100), w1: ip(0),
			terminal: true}.ev(), "req_1")),
	}
	rec := []event.Line{cloudRec{id: "req_1", session: "s1", qs: "repl_main_thread", at: t0.Add(2 * time.Second),
		bedrock: true, in: 10, out: 50, cr: 100, cw: 100}.line()}
	var snaps []snapshot
	var reqs [][]string
	for _, recordFirst := range []bool{false, true} {
		f := newReqFixture(t)
		f.both(t, recordFirst, tl, rec)
		apply(t, f.s, f.cu, rec...)
		checkFold(t, f.s)
		if got := q1(t, f.s, `SELECT count(*) || '|' || response_id || '|' || output || '|' || cw5m FROM facts`); got != "1|m1|50|100" {
			t.Errorf("record first %v: facts %s", recordFirst, got)
		}
		snaps = append(snaps, snap(t, f.s))
		reqs = append(reqs, rows(t, f.s.db, requestsQ))
	}
	if !reflect.DeepEqual(snaps[0], snaps[1]) || !reflect.DeepEqual(reqs[0], reqs[1]) {
		t.Errorf("read order changed the ledger:\n%v\n%v\n%v\n%v", snaps[0], snaps[1], reqs[0], reqs[1])
	}
	if want := []string{"req_1|m1|1|1|repl_main_thread|s1|1|0|0"}; !reflect.DeepEqual(reqs[0], want) {
		t.Errorf("requests %v", reqs[0])
	}
}

func TestRequestWithoutTwinIsBackgroundFact(t *testing.T) {
	f := newReqFixture(t)
	apply(t, f.s, f.cu, cloudRec{id: "req_bg", session: "s1", qs: "agent_summary", at: t0, in: 7, out: 3, cr: 0, cw: 0}.line(),
		cloudRec{id: "req_bd", session: "s1", qs: "compact", at: t0, bedrock: true, in: 7, out: 3, cr: 0, cw: 0}.line())
	checkFold(t, f.s)
	got := rows(t, f.s.db, `SELECT f.response_id, r.session_id, r.agent_id, f.role, f.channel, f.priced, f.terminal, f.output
	  FROM facts f JOIN runs r ON r.id = f.run_id`)
	want := []string{"request:req_bd|s1||main|metered|1|1|3", "request:req_bg|s1||main|subscription|0|1|3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("background facts %v", got)
	}
	if got := rows(t, f.s.db, `SELECT request_id, twin, query_source FROM requests`); !reflect.DeepEqual(got,
		[]string{"req_bd|0|compact", "req_bg|0|agent_summary"}) {
		t.Errorf("requests %v", got)
	}
}

func TestRequestBedrockDisagreementKeepsTranscript(t *testing.T) {
	main := claudeKey("s1", "")
	tl := []event.Line{rl(withRequest(rsp{run: main, id: "msg_01x", model: fable, at: t0, out: ip(5), terminal: true,
		firstParty: true}.ev(), "req_x"))}
	rec := []event.Line{cloudRec{id: "req_x", session: "s1", at: t0, bedrock: true, in: 10, out: 5, cr: 100}.line()}
	for _, recordFirst := range []bool{false, true} {
		f := newReqFixture(t)
		f.both(t, recordFirst, tl, rec)
		checkFold(t, f.s)
		if got := q1(t, f.s, `SELECT count(*) || '|' || response_id || '|' || bedrock || '|' || channel FROM facts`); got != "1|msg_01x|0|subscription" {
			t.Errorf("record first %v: facts %s", recordFirst, got)
		}
		if got := q1(t, f.s, `SELECT channel_mismatch || '|' || token_mismatch FROM requests`); got != "1|0" {
			t.Errorf("record first %v: mismatch %s", recordFirst, got)
		}
		r, err := OpenReadOnly(context.Background(), f.dir, embedded(t))
		if err != nil {
			t.Fatal(err)
		}
		st, err := r.Status(context.Background())
		r.Close()
		if err != nil || st.Requests.ChannelMismatch != 1 || st.Requests.Twinned != 1 || st.Requests.Background != 0 {
			t.Errorf("status %+v %v", st.Requests, err)
		}
	}
}

func TestRequestTokenMismatch(t *testing.T) {
	main := claudeKey("s1", "")
	streamed := rl(withRequest(rsp{run: main, id: "m1", model: fable, at: t0, out: ip(5), w5: ip(100), w1: ip(0)}.ev(), "req_1"))
	final := rl(withRequest(rsp{run: main, id: "m1", model: fable, at: t0.Add(time.Second), out: ip(58), w5: ip(100), w1: ip(0),
		terminal: true}.ev(), "req_1"))
	rec := cloudRec{id: "req_1", session: "s1", at: t0, bedrock: true, in: 10, out: 60, cr: 100, cw: 100}.line()

	t.Run("non-terminal transcript takes the record's counters", func(t *testing.T) {
		for _, recordFirst := range []bool{false, true} {
			f := newReqFixture(t)
			f.both(t, recordFirst, []event.Line{streamed}, []event.Line{rec})
			checkFold(t, f.s)
			if got := q1(t, f.s, `SELECT output || '|' || terminal || '|' || cw5m || '|' || coalesce(cw_unsplit, '-') FROM facts`); got != "60|1|100|-" {
				t.Errorf("record first %v: fact %s", recordFirst, got)
			}
			if got := q1(t, f.s, `SELECT token_mismatch FROM requests`); got != "1" {
				t.Errorf("mismatch not counted: %s", got)
			}
			apply(t, f.s, f.transcript, final)
			checkFold(t, f.s)
			if got := q1(t, f.s, `SELECT output || '|' || terminal FROM facts`); got != "58|1" {
				t.Errorf("record first %v: terminal transcript should win: %s", recordFirst, got)
			}
		}
	})
	t.Run("terminal transcript keeps its counters", func(t *testing.T) {
		f := newReqFixture(t)
		f.both(t, false, []event.Line{streamed, final}, []event.Line{rec})
		if got := q1(t, f.s, `SELECT output FROM facts`); got != "58" {
			t.Errorf("fact output %s", got)
		}
		if got := q1(t, f.s, `SELECT token_mismatch FROM requests`); got != "1" {
			t.Errorf("mismatch %s", got)
		}
	})
	t.Run("cache split kept only when the totals agree", func(t *testing.T) {
		f := newReqFixture(t)
		f.both(t, false, []event.Line{streamed}, []event.Line{cloudRec{id: "req_1", session: "s1", at: t0, bedrock: true,
			in: 10, out: 60, cr: 100, cw: 120}.line()})
		checkFold(t, f.s)
		if got := q1(t, f.s, `SELECT coalesce(cw5m, '-') || '|' || coalesce(cw1h, '-') || '|' || cw_unsplit FROM facts`); got != "-|-|120" {
			t.Errorf("cache writes %s", got)
		}
	})
}

func TestRecordSkipsCounted(t *testing.T) {
	f := newReqFixture(t)
	apply(t, f.s, f.cu, event.Line{Skip: event.SkipIncomplete}, event.Line{Skip: event.SkipOther},
		event.Line{Skip: event.SkipOther})
	if got := q1(t, f.s, `SELECT skip_incomplete || '|' || skip_other FROM files WHERE id = ?`, f.cu.ID); got != "1|2" {
		t.Errorf("skips %s", got)
	}
}

func TestMigrateV2ResetsClaudeAndAutoModeCursors(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	main := claudeKey("s1", "")
	ct := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	apply(t, s, ct, rl(rsp{run: main, id: "m1", model: fable, at: t0, out: ip(5), terminal: true}.ev()))
	pk := event.RunKey{Harness: event.Pi, Session: "p1"}
	ps := fileCursor(t, s, event.Pi, "/q/x_p1.jsonl", "ws", "p1", "", false)
	apply(t, s, ps, rl(rsp{run: pk, id: "p1:r1", model: fable, at: t0, out: ip(5), terminal: true}.ev()))
	am := fileCursor(t, s, event.Pi, "/q/x_p1-pi-automode.jsonl", "ws", "p1", "", false)
	apply(t, s, am, event.Line{Skip: event.SkipMalformed})
	before := rows(t, s.db, factsQ)
	s.Close()
	rawDB(t, filepath.Join(dir, FileName), append(dropV3(), `PRAGMA user_version = 2`)...)
	if _, err := OpenReadOnly(ctx, dir, embedded(t)); err == nil {
		t.Fatal("reader opened a schema 2 ledger")
	}

	s = openAt(t, dir, embedded(t))
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Errorf("user_version %s", got)
	}
	// Schema 4 then sends every pi cursor back to byte 0 as well.
	got := rows(t, s.db, `SELECT path, consumed, state, head_len, skip_malformed FROM files`)
	want := []string{"/p/s1.jsonl|0|behind|0|0", "/q/x_p1-pi-automode.jsonl|0|behind|0|0", "/q/x_p1.jsonl|0|behind|0|0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cursors %v", got)
	}
	if !reflect.DeepEqual(rows(t, s.db, factsQ), before) {
		t.Errorf("facts changed by the migration")
	}
	checkFold(t, s)
	apply(t, s, ct, rl(withRequest(rsp{run: main, id: "m1", model: fable, at: t0, out: ip(5), terminal: true}.ev(), "req_1")))
	if got := q1(t, s, `SELECT count(*) || '|' || min(twin) FROM requests`); got != "1|1" {
		t.Errorf("re-read did not learn the request id: %s", got)
	}
	if !reflect.DeepEqual(rows(t, s.db, factsQ), before) {
		t.Errorf("re-read changed the facts")
	}
}

func TestMigrateV2ResetsGoneAndErroredTranscripts(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	main := claudeKey("s1", "")
	for i, state := range []string{"gone", "error"} {
		c := fileCursor(t, s, event.Claude, "/p/"+state+".jsonl", "ws", "s1", "", false)
		apply(t, s, c, rl(rsp{run: main, id: "m" + state, model: fable, at: t0.Add(time.Duration(i) * time.Minute), out: ip(5), terminal: true}.ev()))
		if _, err := s.db.Exec(`UPDATE files SET state = ? WHERE id = ?`, state, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	rawDB(t, filepath.Join(dir, FileName), append(dropV3(), `PRAGMA user_version = 2`)...)
	s = openAt(t, dir, embedded(t))
	got := rows(t, s.db, `SELECT path, consumed, state, head_len FROM files ORDER BY path`)
	want := []string{"/p/error.jsonl|0|error|0", "/p/gone.jsonl|0|gone|0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cursors %v", got)
	}
}

// legacyFact is a transcript response that never named its request, as one whose file is gone.
func legacyFact(id string, at time.Time, out int64) event.Line {
	return rl(rsp{run: claudeKey("s1", ""), id: id, model: fable, at: at, in: ip(10), out: ip(out), cr: ip(100),
		w5: ip(100), w1: ip(0), terminal: true}.ev())
}

func requestStatus(t *testing.T, dir string) (st struct{ unmatched, ambiguous, background, twinned int64 }) {
	t.Helper()
	r, err := OpenReadOnly(context.Background(), dir, embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := r.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st.unmatched, st.ambiguous, st.background, st.twinned = got.Requests.Unmatched, got.Requests.Ambiguous,
		got.Requests.Background, got.Requests.Twinned
	return st
}

func TestRecordMatchesLegacyFactByTokens(t *testing.T) {
	tl := []event.Line{legacyFact("m1", t0, 50)}
	rec := []event.Line{
		cloudRec{id: "req_1", session: "s1", qs: "repl_main_thread", at: t0.Add(3 * time.Second), bedrock: true, in: 10, out: 50, cr: 100, cw: 100}.line(),
		cloudRec{id: "req_2", session: "s1", qs: "agent_summary", at: t0.Add(4 * time.Second), bedrock: true, in: 7, out: 3}.line(),
	}
	var snaps []snapshot
	for _, recordFirst := range []bool{false, true} {
		f := newReqFixture(t)
		f.both(t, recordFirst, tl, rec)
		checkFold(t, f.s)
		if got := rows(t, f.s.db, `SELECT response_id, output FROM facts`); !reflect.DeepEqual(got, []string{"m1|50"}) {
			t.Errorf("record first %v: facts %v", recordFirst, got)
		}
		if got := rows(t, f.s.db, `SELECT request_id, twin, coalesce(fact_id, 0) != 0, held FROM requests ORDER BY 1`); !reflect.DeepEqual(got,
			[]string{"req_1|1|1|0", "req_2|0|0|1"}) {
			t.Errorf("record first %v: requests %v", recordFirst, got)
		}
		if st := requestStatus(t, f.dir); st.unmatched != 1 || st.twinned != 1 || st.background != 0 {
			t.Errorf("record first %v: status %+v", recordFirst, st)
		}
		snaps = append(snaps, snap(t, f.s))
	}
	if !reflect.DeepEqual(snaps[0], snaps[1]) {
		t.Errorf("read order changed the ledger:\n%v\n%v", snaps[0], snaps[1])
	}
}

func TestMigratedGoneTranscriptDoesNotDoubleCount(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	ct := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	apply(t, s, ct, legacyFact("m1", t0, 50))
	s.Close()
	rawDB(t, filepath.Join(dir, FileName), append(dropV3(), `UPDATE files SET state = 'gone'`, `PRAGMA user_version = 2`)...)
	s = openAt(t, dir, embedded(t))
	cu := fileCursor(t, s, event.Claude, "/p/.cloud-usage/claude-v2/c.jsonl", "ws", "", "", false)
	apply(t, s, cu, cloudRec{id: "req_1", session: "s1", at: t0.Add(2 * time.Second), bedrock: true, in: 10, out: 50, cr: 100, cw: 100}.line())
	checkFold(t, s)
	if got := q1(t, s, `SELECT count(*) || '|' || group_concat(response_id) FROM facts`); got != "1|m1" {
		t.Errorf("facts %s", got)
	}
}

func TestAmbiguousLegacyMatchIsHeld(t *testing.T) {
	tl := []event.Line{legacyFact("m1", t0, 50), legacyFact("m2", t0.Add(time.Second), 50)}
	rec := []event.Line{cloudRec{id: "req_1", session: "s1", at: t0.Add(3 * time.Second), bedrock: true, in: 10, out: 50, cr: 100, cw: 100}.line()}
	for _, recordFirst := range []bool{false, true} {
		f := newReqFixture(t)
		f.both(t, recordFirst, tl, rec)
		checkFold(t, f.s)
		if got := rows(t, f.s.db, `SELECT response_id FROM facts ORDER BY 1`); !reflect.DeepEqual(got, []string{"m1", "m2"}) {
			t.Errorf("record first %v: facts %v", recordFirst, got)
		}
		if st := requestStatus(t, f.dir); st.unmatched != 1 || st.ambiguous != 1 || st.twinned != 0 {
			t.Errorf("record first %v: status %+v", recordFirst, st)
		}
	}
}

func TestRecordFarFromLegacyResponsesIsBackground(t *testing.T) {
	tl := []event.Line{legacyFact("m1", t0, 50)}
	rec := []event.Line{
		cloudRec{id: "req_near", session: "s1", qs: "agent_summary", at: t0.Add(time.Minute), bedrock: true, in: 3, out: 4}.line(),
		cloudRec{id: "req_far", session: "s1", qs: "agent_summary", at: t0.Add(time.Hour), bedrock: true, in: 5, out: 6}.line(),
		cloudRec{id: "req_before", session: "s1", qs: "agent_summary", at: t0.Add(-time.Minute), bedrock: true, in: 7, out: 8}.line(),
		cloudRec{id: "req_other", session: "s1", qs: "agent_summary", at: t0.Add(time.Minute), bedrock: true, in: 9, out: 1,
			model: "claude-haiku-5-5"}.line(),
	}
	for _, recordFirst := range []bool{false, true} {
		f := newReqFixture(t)
		f.both(t, recordFirst, tl, rec)
		checkFold(t, f.s)
		if got := rows(t, f.s.db, `SELECT response_id FROM facts ORDER BY 1`); !reflect.DeepEqual(got,
			[]string{"m1", "request:req_before", "request:req_far", "request:req_other"}) {
			t.Errorf("record first %v: facts %v", recordFirst, got)
		}
		if st := requestStatus(t, f.dir); st.unmatched != 1 || st.background != 3 {
			t.Errorf("record first %v: status %+v", recordFirst, st)
		}
	}
}

func TestRequestNamedByTwoResponsesFoldsIntoOne(t *testing.T) {
	main := claudeKey("s1", "")
	tl := []event.Line{
		rl(withRequest(rsp{run: main, id: "m1", model: fable, at: t0, out: ip(5)}.ev(), "req_1")),
		rl(withRequest(rsp{run: main, id: "m2", model: fable, at: t0.Add(time.Second), out: ip(7)}.ev(), "req_1")),
	}
	rec := []event.Line{cloudRec{id: "req_1", session: "s1", at: t0.Add(2 * time.Second), bedrock: true, in: 10, out: 60, cr: 100}.line()}
	for _, recordFirst := range []bool{false, true} {
		f := newReqFixture(t)
		f.both(t, recordFirst, tl, rec)
		checkFold(t, f.s)
		if got := rows(t, f.s.db, `SELECT response_id, output FROM facts ORDER BY 1`); !reflect.DeepEqual(got, []string{"m1|60", "m2|7"}) {
			t.Errorf("record first %v: facts %v", recordFirst, got)
		}
		r, err := OpenReadOnly(context.Background(), f.dir, embedded(t))
		if err != nil {
			t.Fatal(err)
		}
		st, err := r.Status(context.Background())
		r.Close()
		if err != nil || st.Requests.IDConflict != 1 {
			t.Errorf("record first %v: status %+v %v", recordFirst, st.Requests, err)
		}
	}
}

func TestBackgroundFactTakesItsSessionsLabel(t *testing.T) {
	var snaps []snapshot
	for _, recordFirst := range []bool{false, true} {
		dir := stateDir(t)
		s := openAt(t, dir, embedded(t))
		ct := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
		cu := fileCursor(t, s, event.Claude, "/p/.cloud-usage/claude-v2/c.jsonl", "", "", "", false)
		tl := rl(withRequest(rsp{run: claudeKey("s1", ""), id: "m1", model: fable, at: t0, out: ip(5), terminal: true}.ev(), "req_1"))
		rec := []event.Line{cloudRec{id: "req_bg", session: "s1", qs: "compact", at: t0, bedrock: true, in: 7, out: 3}.line(),
			cloudRec{id: "req_other", session: "s9", qs: "compact", at: t0, bedrock: true, in: 7, out: 3}.line()}
		if recordFirst {
			apply(t, s, cu, rec...)
			apply(t, s, ct, tl)
		} else {
			apply(t, s, ct, tl)
			apply(t, s, cu, rec...)
		}
		checkFold(t, s)
		got := rows(t, s.db, `SELECT f.response_id, f.workspace FROM facts f ORDER BY 1`)
		if want := []string{"m1|ws", "request:req_bg|ws", "request:req_other|"}; !reflect.DeepEqual(got, want) {
			t.Errorf("record first %v: labels %v", recordFirst, got)
		}
		snaps = append(snaps, snap(t, s))
	}
	if !reflect.DeepEqual(snaps[0].Facts, snaps[1].Facts) || !reflect.DeepEqual(snaps[0].Minutes, snaps[1].Minutes) {
		t.Errorf("read order changed the ledger:\n%v\n%v", snaps[0], snaps[1])
	}
}

func TestAgentBackgroundCallIsAnUnlinkedWorker(t *testing.T) {
	f := newReqFixture(t)
	apply(t, f.s, f.transcript, rl(withRequest(rsp{run: claudeKey("s1", ""), id: "m1", model: fable, at: t0, out: ip(5),
		terminal: true}.ev(), "req_1")))
	apply(t, f.s, f.cu, cloudRec{id: "req_a", session: "s1", qs: "agent:builtin:general-purpose", at: t0.Add(time.Second),
		bedrock: true, in: 7, out: 3}.line(), cloudRec{id: "req_s", session: "s1", qs: "agent_summary", at: t0.Add(time.Second),
		bedrock: true, in: 7, out: 3}.line())
	checkFold(t, f.s)
	got := rows(t, f.s.db, `SELECT f.response_id, r.agent_id, f.role, coalesce(r.parent_run_id, '-'), coalesce(r.link_evidence, '-')
	  FROM facts f JOIN runs r ON r.id = f.run_id ORDER BY 1`)
	want := []string{"m1||main|-|-", "request:req_a|" + UnlinkedWorkerAgent + "|subagent|-|-", "request:req_s||main|-|-"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("runs %v", got)
	}
	r, err := OpenReadOnly(context.Background(), f.dir, embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	st, err := r.Status(context.Background())
	if err != nil || st.Requests.UnlinkedWorker != 1 || st.Requests.Background != 2 {
		t.Errorf("status %+v %v", st.Requests, err)
	}
	sess, err := r.Session(context.Background(), wire.SessionQuery{Session: "s1"})
	if err != nil || sess.UnlinkedWorkerCalls.Responses != 1 || sess.Totals.Coordinator.Responses != 2 || len(sess.Runs) != 1 {
		t.Errorf("session %+v %+v %v", sess.UnlinkedWorkerCalls, sess.Totals, err)
	}
	v, err := r.Verify(context.Background())
	if err != nil || !v.OK {
		t.Errorf("verify %+v %v", v, err)
	}
}

func TestMigrationBacksUpOnce(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	s.Close()
	rawDB(t, filepath.Join(dir, FileName), append(dropV3(), `PRAGMA user_version = 2`)...)
	s = openAt(t, dir, embedded(t))
	s.Close()
	bak := filepath.Join(dir, FileName+".bak-v2")
	db, err := sql.Open("sqlite", "file:"+bak+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	if got := rows(t, db, `PRAGMA user_version`); !reflect.DeepEqual(got, []string{"2"}) {
		t.Errorf("backup version %v", got)
	}
	db.Close()
	fi, err := os.Stat(bak)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup %v %v", fi, err)
	}
	rawDB(t, filepath.Join(dir, FileName), append(dropV3(), `PRAGMA user_version = 2`)...)
	if err := os.WriteFile(bak, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	openAt(t, dir, embedded(t)).Close()
	if b, _ := os.ReadFile(bak); string(b) != "kept" {
		t.Errorf("a second migration from version 2 replaced the backup")
	}
}

func TestVerifyFindsDoubleCountedRequest(t *testing.T) {
	f := newReqFixture(t)
	apply(t, f.s, f.cu, cloudRec{id: "req_bg", session: "s1", qs: "compact", at: t0, bedrock: true, in: 7, out: 3}.line())
	apply(t, f.s, f.transcript, legacyFact("m1", t0, 50))
	if _, err := f.s.db.Exec(`INSERT INTO requests (harness, request_id, fact_id, recorded, session)
	  SELECT 'claude', 'req_dup', id, 1, 's1' FROM facts WHERE response_id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE requests SET held = 0 WHERE request_id = 'req_bg'`); err != nil {
		t.Fatal(err)
	}
	r, err := OpenReadOnly(context.Background(), f.dir, embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	v, err := r.Verify(context.Background())
	if err != nil || v.OK || len(v.Differences) != 2 || v.Differences[0].Key != "req_bg" ||
		v.Differences[0].Column != "background-near-legacy-response" || v.Differences[1].Key != "req_dup" ||
		v.Differences[1].Column != "fact-not-background" {
		t.Errorf("verify %+v %v", v, err)
	}
}

func TestWriteFact_RepricesWhenOtherProviderChanges(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, coldCacheTestCatalog(t))
	defer s.Close()

	c := fileCursor(t, s, event.Pi, "/p/op.jsonl", "ws", "s-op", "", false)
	k := event.RunKey{Harness: event.Pi, Session: "s-op"}

	ev1 := rsp{run: k, id: "m1", model: "gpt-9", at: t0, in: ip(1000000), cr: ip(0), out: ip(0), terminal: true, firstParty: true}.ev()
	ev1.ModelInferred = true
	ev1.OtherProvider = "antigravity"
	apply(t, s, c, rl(ev1))

	if got := q1(t, s, `SELECT priced || ':' || cost_pico FROM facts WHERE response_id = 'm1'`); got != "0:0" {
		t.Fatalf("before otherProvider change = %s, want 0:0", got)
	}

	// Same model, tokens, and channel ("subscription"), only OtherProvider changes to github-copilot.
	ev2 := rsp{run: k, id: "m1", model: "gpt-9", at: t0, in: ip(1000000), cr: ip(0), out: ip(0), terminal: true, firstParty: true}.ev()
	ev2.OtherProvider = "github-copilot"
	apply(t, s, c, rl(ev2))

	if got := q1(t, s, `SELECT other_provider || ':' || channel || ':' || priced || ':' || cost_pico || ':' || COALESCE(reason, '') FROM facts WHERE response_id = 'm1'`); got != "github-copilot:subscription:1:2000000000000:" {
		t.Fatalf("after otherProvider change = %s, want github-copilot:subscription:1:2000000000000:", got)
	}
}
