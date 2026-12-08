package ledger

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const copilotModel = "gpt-6.1-sol"

func i64(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// copilot is a pi response pi recorded as sent to a provider other than Bedrock.
func copilot(run event.RunKey, id string, at time.Time, out int64) event.Response {
	r := rsp{run: run, id: id, model: copilotModel, at: at, out: ip(out), terminal: true, firstParty: true}.ev()
	r.OtherProvider = "github-copilot"
	return r
}

// piMixed writes one pi session: a Bedrock response, a bare gpt- response with no recorded provider
// (metered, route assumed) and two responses pi recorded as sent to GitHub Copilot; and one child
// session, linked by its header, with one more Copilot response.
func piMixed(t *testing.T, s *Store) {
	t.Helper()
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/--w--/2026-11-16_p.jsonl", "ws", "p", "", false)
	apply(t, s, c, event.Line{Header: &event.Header{Session: "p"}},
		rl(rsp{run: k, id: "p:b", model: fable, at: t0, out: ip(10), terminal: true, bedrock: true}.ev()),
		rl(rsp{run: k, id: "p:g", model: copilotModel, at: t0.Add(time.Second), out: ip(10), terminal: true, firstParty: true}.ev()),
		rl(copilot(k, "p:c1", t0.Add(2*time.Second), 7)),
		rl(copilot(k, "p:c2", t0.Add(3*time.Second), 5)))
	ck := event.RunKey{Harness: event.Pi, Session: "pc"}
	cc := fileCursor(t, s, event.Pi, "/q/--w--/2026-11-16_p/child.jsonl", "ws", "pc", "", true)
	apply(t, s, cc, event.Line{Header: &event.Header{Session: "pc", ParentSession: "/x/--w--/2026-11-16_p.jsonl"}},
		rl(copilot(ck, "pc:c", t0.Add(4*time.Second), 3)))
}

// A Copilot response stays subscription and is priced at Copilot's published rates on the copilot route,
// apart from metered cost.
func TestOtherProviderPiFactIsSubscription(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	piMixed(t, s)
	got := rows(t, s.db, `SELECT response_id, channel, priced, cost_pico > 0, coalesce(reason, ''), rate_id IS NULL, route,
	  route_assumed, duration_inferred, other_provider FROM facts`)
	want := []string{
		"p:b|metered|1|1||0|global|1|0|",
		"p:c1|subscription|1|1||0|copilot|0|0|github-copilot",
		"p:c2|subscription|1|1||0|copilot|0|0|github-copilot",
		// A bare gpt- id with no recorded provider keeps the assumed Bedrock route.
		"p:g|metered|1|1||0|global|1|0|",
		"pc:c|subscription|1|1||0|copilot|0|0|github-copilot",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts\n%v\nwant\n%v", got, want)
	}
	checkFold(t, s)
	if v, err := r.Verify(ctx); err != nil || !v.OK {
		t.Fatalf("verify %+v %v", v, err)
	}

	sess, err := r.Session(ctx, wire.SessionQuery{Session: "p"})
	if err != nil {
		t.Fatal(err)
	}
	sum := sess.Totals.Sum
	if sum.Responses != 2 || sum.Tokens.Output != 20 || sum.Unpriced != 0 || sum.CostUSD == nil || sum.ProviderUnknown != 1 ||
		sum.Subscription.Responses != 3 || sum.Subscription.Tokens.Output != 15 || sum.Subscription.Tokens.Input != 30 {
		t.Errorf("session sum %+v", sum)
	}
	if sess.Coverage.Responses.Subscription != 3 || sess.Coverage.Responses.Unpriced != 0 || len(sess.Coverage.UnpricedReasons) != 0 {
		t.Errorf("session coverage %+v", sess.Coverage)
	}
	meteredUSD := price.FormatUSD(i64(t, q1(t, s, `SELECT sum(cost_pico) FROM facts WHERE channel = 'metered'`)))
	subCost := price.FormatUSD(i64(t, q1(t, s, `SELECT sum(cost_pico) FROM facts WHERE channel = 'subscription'`)))
	if sum.KnownCostUSD != meteredUSD || subCost == "0" || sum.Subscription.KnownCostUSD != subCost || sum.Subscription.CostUSD == nil ||
		*sum.Subscription.CostUSD != subCost || sum.Subscription.Priced != 3 || sum.Subscription.Unpriced != 0 {
		t.Errorf("session sum keeps Copilot cost beside subscription tokens, apart from metered %s: %+v", meteredUSD, sum)
	}

	co, err := r.Coordinators(ctx, wire.CoordinatorsQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	if err != nil || len(co.Sessions) != 1 {
		t.Fatalf("coordinators %+v %v", co, err)
	}
	if u := co.Sessions[0].Coordinator.Usage; u.Responses != 2 || u.Subscription.Responses != 2 || u.Unpriced != 0 ||
		u.CostUSD == nil || *u.CostUSD != *sess.Totals.Coordinator.CostUSD {
		t.Errorf("coordinator %+v", u)
	}
	if u := co.Sessions[0].Workers.Usage; co.Sessions[0].WorkerCount != 1 || u.Responses != 0 || u.Subscription.Responses != 1 ||
		u.Subscription.Tokens.Output != 3 || u.KnownCostUSD != "0" || u.Unpriced != 0 {
		t.Errorf("workers %+v", u)
	}

	cov, err := r.Coverage(ctx, wire.CoverageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if cov.Coverage.Responses.Subscription != 3 || cov.Coverage.Responses.Unpriced != 0 {
		t.Errorf("coverage %+v", cov.Coverage)
	}

	ur, err := r.UsageRows(ctx, []int64{t0.Unix()/60 - 1, t0.Unix()/60 + 60})
	if err != nil {
		t.Fatal(err)
	}
	var metered, sub int64
	for _, c := range ur.Cells {
		if c.Model == copilotModel {
			metered += c.Responses
			sub += c.Subscription.Responses
			if c.Subscription.Responses > 0 && (c.Subscription.Unpriced != 0 || c.Subscription.CostPico == 0 ||
				c.Subscription.Priced != c.Subscription.Responses) {
				t.Errorf("subscription cell not priced at Copilot's rates %+v", c)
			}
		}
	}
	if metered != 1 || sub != 3 {
		t.Errorf("usage rows %s metered %d subscription %d: %+v", copilotModel, metered, sub, ur.Cells)
	}
}

// A response first seen with no recorded provider and later with one moves to subscription, and back is not possible.
func TestRecordedOtherProviderMovesFactToSubscription(t *testing.T) {
	s, r := ledgerPair(t)
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	plain := rsp{run: k, id: "p:c", model: copilotModel, at: t0, out: ip(10), terminal: true, firstParty: true}.ev()
	apply(t, s, c, rl(plain))
	if got := q1(t, s, `SELECT channel || '|' || priced FROM facts`); got != "metered|1" {
		t.Fatalf("first line %s", got)
	}
	apply(t, s, c, rl(copilot(k, "p:c", t0, 10)))
	// Copilot's gpt-6.1-sol rates: 10 input at $2, 10 output at $10 and 100 cache read at $0.10 per million.
	if got := q1(t, s, `SELECT channel || '|' || priced || '|' || cost_pico || '|' || route || '|' || other_provider FROM facts`); got != "subscription|1|130000000|copilot|github-copilot" {
		t.Errorf("after recorded provider %s", got)
	}
	apply(t, s, c, rl(plain))
	if got := q1(t, s, `SELECT channel || '|' || other_provider FROM facts`); got != "subscription|github-copilot" {
		t.Errorf("a line without a provider undid the recorded one: %s", got)
	}
	checkFold(t, s)
	if v, err := r.Verify(context.Background()); err != nil || !v.OK {
		t.Errorf("verify %+v %v", v, err)
	}
	// Repricing under another revision keeps the channel.
	if _, err := s.db.Exec(`UPDATE facts SET catalog_revision = 'old'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reprice(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if got := q1(t, s, `SELECT channel || '|' || priced || '|' || cost_pico FROM facts`); got != "subscription|1|130000000" {
		t.Errorf("after reprice %s", got)
	}
	checkFold(t, s)
}

func TestStoredProviderIsBounded(t *testing.T) {
	for in, want := range map[string]string{"": "", "github-copilot": "github-copilot", "?": "?",
		"GitHub Copilot": "?", "free text: a prompt?": "?", strings.Repeat("a", 65): "?"} {
		if got := boundProvider(in); got != want {
			t.Errorf("boundProvider(%q) = %q, want %q", in, got, want)
		}
	}
	s := openTest(t)
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	r := copilot(k, "p:c", t0, 1)
	r.OtherProvider = strings.Repeat("free text ", 20)
	apply(t, s, c, rl(r))
	if got := q1(t, s, `SELECT channel || '|' || other_provider FROM facts`); got != "subscription|?" {
		t.Errorf("unbounded provider stored as %s", got)
	}
}

// inferred is a pi summary row's response as read with its file's carried model.
func inferred(r event.Response, model string) event.Response {
	r.Model, r.ModelInferred = model, true
	return r
}

// A fact whose model was carried from the session is attributed and priced like any other and counted as
// model-inferred; a fact first stored without a model takes the carried one, and a model observed on the
// response's own line wins over a carried one.
func TestInferredModelFact(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	bare := rsp{run: k, id: "p:c", at: t0, out: ip(10), terminal: true, firstParty: true}.ev()
	factQ := `SELECT model || '|' || channel || '|' || priced || '|' || coalesce(reason, '') || '|' || model_inferred FROM facts WHERE response_id = 'p:c'`
	apply(t, s, c, rl(bare))
	if got := q1(t, s, factQ); got != "|metered|0|model-not-in-catalog|0" {
		t.Fatalf("read without a model %s", got)
	}
	bedrockInf := inferred(bare, copilotModel)
	bedrockInf.Bedrock = true
	apply(t, s, c, rl(bedrockInf))
	if got := q1(t, s, factQ); got != copilotModel+"|metered|1||1" {
		t.Errorf("re-read with the carried model %s", got)
	}
	apply(t, s, c, rl(bare))
	if got := q1(t, s, factQ); got != copilotModel+"|metered|1||1" {
		t.Errorf("a line without a model undid the carried one: %s", got)
	}
	// A response inheriting a Copilot model is subscription, and still counted as inferred.
	apply(t, s, c, rl(inferred(copilot(k, "p:s", t0.Add(time.Second), 4), copilotModel)))
	checkFold(t, s)
	if v, err := r.Verify(ctx); err != nil || !v.OK {
		t.Fatalf("verify %+v %v", v, err)
	}
	if got := q1(t, s, `SELECT sum(model_inferred) || '|' || sum(sub_responses) FROM run_totals`); got != "2|1" {
		t.Errorf("run totals %s", got)
	}
	cov, err := r.Coverage(ctx, wire.CoverageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cov.Coverage.Responses; got.ModelInferred != 2 || got.Subscription != 1 || got.Unpriced != 0 {
		t.Errorf("coverage %+v", got)
	}

	own := bare
	own.Model, own.Bedrock = fable, true
	apply(t, s, c, rl(own))
	if got := q1(t, s, factQ); got != fable+"|metered|1||0" {
		t.Errorf("own model %s", got)
	}
	apply(t, s, c, rl(bedrockInf))
	if got := q1(t, s, factQ); got != fable+"|metered|1||0" {
		t.Errorf("a carried model replaced the observed one: %s", got)
	}
	checkFold(t, s)
	if v, err := r.Verify(ctx); err != nil || !v.OK {
		t.Fatalf("verify %+v %v", v, err)
	}
}

// A stored model of only spaces is no model, so a carried one replaces it.
func TestInferredModelReplacesBlankModel(t *testing.T) {
	s := openTest(t)
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	blank := rsp{run: k, id: "p:c", model: "   ", at: t0, out: ip(10), terminal: true, firstParty: true}.ev()
	apply(t, s, c, rl(blank))
	inf := inferred(blank, copilotModel)
	inf.Bedrock = true
	apply(t, s, c, rl(inf))
	if got := q1(t, s, `SELECT model || '|' || priced || '|' || model_inferred FROM facts`); got != copilotModel+"|1|1" {
		t.Errorf("fact %s", got)
	}
	checkFold(t, s)
}

// factAfter applies each response as its own batch, in the given order, to a fresh ledger and returns the fact.
func factAfter(t *testing.T, rs []event.Response, order []int) string {
	t.Helper()
	s := openTest(t)
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	for _, i := range order {
		apply(t, s, c, rl(rs[i]))
	}
	checkFold(t, s)
	return q1(t, s, `SELECT model || '|' || model_terminal || '|' || model_inferred || '|' || bedrock || '|' || other_provider || '|' ||
	  channel || '|' || priced FROM facts`)
}

// The model fields a fact keeps do not depend on the order its lines arrive in: a model observed on a line
// beats a carried one, which beats none, whatever their terminal flags.
func TestModelSelectionIsOrderFree(t *testing.T) {
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	observed := rsp{run: k, id: "p:c", model: fable, at: t0, out: ip(10), bedrock: true}.ev() // not terminal
	none := rsp{run: k, id: "p:c", at: t0.Add(time.Second), out: ip(10), terminal: true, firstParty: true}.ev()
	carried := inferred(rsp{run: k, id: "p:c", at: t0.Add(2 * time.Second), out: ip(10), terminal: true, firstParty: true}.ev(), copilotModel)
	carried.OtherProvider = "github-copilot"
	rs := []event.Response{observed, none, carried}
	for _, sub := range [][]int{{0, 1, 2}, {1, 2}, {0, 2}} {
		var group []event.Response
		for _, i := range sub {
			group = append(group, rs[i])
		}
		want := ""
		for _, order := range permutations(len(group)) {
			got := factAfter(t, group, order)
			if want == "" {
				want = got
			} else if got != want {
				t.Errorf("lines %v in order %v give %s, other orders %s", sub, order, got, want)
			}
		}
		if sub[0] == 0 && !strings.HasPrefix(want, fable+"|0|0|1||metered|") {
			t.Errorf("lines %v: the observed model should win, got %s", sub, want)
		}
		if sub[0] == 1 && want != copilotModel+"|1|1|0|github-copilot|subscription|1" {
			t.Errorf("lines %v: the carried model should win, got %s", sub, want)
		}
	}
}

// Two carried models for one response do not mix: the provider comes with the model that wins, in either order.
func TestDisagreeingInferencesDoNotMix(t *testing.T) {
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	base := rsp{run: k, id: "p:c", at: t0, out: ip(10), terminal: true, firstParty: true}.ev()
	luna := inferred(base, "gpt-6-luna")
	luna.OtherProvider = "github-copilot"
	sol := inferred(base, copilotModel)
	sol.Bedrock = true
	lunaBedrock := inferred(base, "gpt-6-luna")
	lunaBedrock.Bedrock = true
	for _, tt := range []struct {
		name string
		rs   []event.Response
	}{{"different models", []event.Response{luna, sol}}, {"same model, different providers", []event.Response{luna, lunaBedrock}}} {
		a, b := factAfter(t, tt.rs, []int{0, 1}), factAfter(t, tt.rs, []int{1, 0})
		if a != b {
			t.Errorf("%s: order changes the fact: %s vs %s", tt.name, a, b)
		}
		if f := strings.Split(a, "|"); f[3] == "1" && f[4] != "" {
			t.Errorf("%s: mixed fact %s", tt.name, a)
		}
	}
	if got := factAfter(t, []event.Response{luna, sol}, []int{0, 1}); got != copilotModel+"|1|1|1||metered|1" {
		t.Errorf("winner %s", got)
	}
}

// A cursor keeps its file's carried model, so a later pass resumes with it.
func TestCursorKeepsCarriedModel(t *testing.T) {
	s := openTest(t)
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	c.Carried = event.Carried{Model: copilotModel, OtherProvider: "github-copilot"}
	apply(t, s, c)
	curs, err := s.Cursors(context.Background())
	if err != nil || len(curs) != 1 || curs[0].Carried != c.Carried {
		t.Fatalf("cursors %+v %v", curs, err)
	}
	c = curs[0]
	c.Carried = event.Carried{Model: fable, Bedrock: true}
	if _, _, err := s.PutCursor(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if curs, err = s.Cursors(context.Background()); err != nil || curs[0].Carried != c.Carried {
		t.Fatalf("after PutCursor %+v %v", curs, err)
	}
}

// Schema 4 to 5 sends every pi cursor that still exists back to byte 0 so summary rows learn their carried
// model; facts and rollups are untouched until the re-read, and Claude cursors stay.
func TestMigrateV4ResetsPiCursors(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	ct := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	apply(t, s, ct, rl(rsp{run: claudeKey("s1", ""), id: "m1", model: fable, at: t0, out: ip(5), terminal: true}.ev()))
	pk := event.RunKey{Harness: event.Pi, Session: "p1"}
	for i, state := range []string{"current", "gone", "error"} {
		c := fileCursor(t, s, event.Pi, "/q/"+state+".jsonl", "ws", "p1", "", false)
		apply(t, s, c, rl(rsp{run: pk, id: "p1:" + state, at: t0.Add(time.Duration(i) * time.Minute), out: ip(5),
			terminal: true, firstParty: true}.ev()), event.Line{Skip: event.SkipMalformed})
		if _, err := s.db.Exec(`UPDATE files SET state = ? WHERE id = ?`, state, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	before := snap(t, s)
	g := gen(t, s)
	s.Close()
	rawDB(t, filepath.Join(dir, FileName), append(dropV5(), `PRAGMA user_version = 4`)...)
	if _, err := OpenReadOnly(context.Background(), dir, embedded(t)); err == nil {
		t.Fatal("reader opened a schema 4 ledger")
	}
	s = openAt(t, dir, embedded(t))
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Errorf("user_version %s", got)
	}
	got := rows(t, s.db, `SELECT path, consumed, state, head_len, skip_malformed, carried_model FROM files`)
	want := []string{"/p/s1.jsonl|1|current|0|0|", "/q/current.jsonl|0|behind|0|0|", "/q/error.jsonl|0|error|0|0|", "/q/gone.jsonl|2|gone|0|1|"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cursors %v", got)
	}
	// Each migration from 4 to SchemaVersion bumps the generation once.
	if after := snap(t, s); !reflect.DeepEqual(after, before) || gen(t, s) != g+int64(SchemaVersion-4) {
		t.Errorf("the migration changed facts or rollups, or did not bump the generation once each")
	}
	checkFold(t, s)
	if _, err := os.Stat(filepath.Join(dir, FileName+".bak-v4")); err != nil {
		t.Errorf("backup: %v", err)
	}
}

// Schema 3 to 4 sends every pi cursor, in any state, back to byte 0 and clears its skip counts; Claude cursors stay.
func TestMigrateV3ResetsPiCursors(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	ct := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	apply(t, s, ct, rl(rsp{run: claudeKey("s1", ""), id: "m1", model: fable, at: t0, out: ip(5), terminal: true}.ev()))
	pk := event.RunKey{Harness: event.Pi, Session: "p1"}
	for i, state := range []string{"current", "gone", "error"} {
		c := fileCursor(t, s, event.Pi, "/q/"+state+".jsonl", "ws", "p1", "", false)
		apply(t, s, c, rl(rsp{run: pk, id: "p1:" + state, model: copilotModel, at: t0.Add(time.Duration(i) * time.Minute), out: ip(5),
			terminal: true, firstParty: true}.ev()), event.Line{Skip: event.SkipMalformed})
		if _, err := s.db.Exec(`UPDATE files SET state = ? WHERE id = ?`, state, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	before := snap(t, s)
	g := gen(t, s)
	s.Close()
	rawDB(t, filepath.Join(dir, FileName), append(dropV4(), `PRAGMA user_version = 3`)...)
	if _, err := OpenReadOnly(context.Background(), dir, embedded(t)); err == nil {
		t.Fatal("reader opened a schema 3 ledger")
	}
	s = openAt(t, dir, embedded(t))
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Errorf("user_version %s", got)
	}
	got := rows(t, s.db, `SELECT path, consumed, state, head_len, skip_malformed FROM files`)
	want := []string{"/p/s1.jsonl|1|current|0|0", "/q/current.jsonl|0|behind|0|0", "/q/error.jsonl|0|error|0|0", "/q/gone.jsonl|2|gone|0|1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cursors %v", got)
	}
	// Each migration from 3 to SchemaVersion bumps the generation once.
	if after := snap(t, s); !reflect.DeepEqual(after, before) || gen(t, s) != g+int64(SchemaVersion-3) {
		t.Errorf("the migrations changed facts or rollups, or did not bump the generation once each")
	}
	checkFold(t, s)
	if _, err := os.Stat(filepath.Join(dir, FileName+".bak-v3")); err != nil {
		t.Errorf("backup: %v", err)
	}
}
