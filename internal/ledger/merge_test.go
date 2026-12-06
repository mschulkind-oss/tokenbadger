package ledger

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

type fileLine struct {
	file int // index into the files of a scenario
	line event.Line
}

type scenarioFile struct {
	path, session, agent string
	subagent             bool
	workspace            string
}

var mergeFiles = []scenarioFile{
	{"/p/s1.jsonl", "s1", "", false, "ws"},
	{"/p/s1/subagents/agent-a1.jsonl", "s1", "a1", true, "ws"},
}

func mergeLines() []fileLine {
	main, child := claudeKey("s1", ""), claudeKey("s1", "a1")
	return []fileLine{
		// m1: three blocks out of timestamp order, the terminal one in the middle.
		{0, rl(rsp{run: main, id: "m1", model: fable, at: t0.Add(2 * time.Second), out: ip(5)}.ev())},
		{0, rl(rsp{run: main, id: "m1", model: fable, at: t0.Add(time.Second), out: ip(50), terminal: true}.ev())},
		{0, rl(rsp{run: main, id: "m1", model: "claude-haiku-5-5", at: t0.Add(3 * time.Second), out: ip(20)}.ev())},
		// m1 is also claimed by the child, earlier: the child owns it.
		{1, rl(rsp{run: child, id: "m1", model: fable, at: t0, out: ip(1)}.ev())},
		// m2: undated, with output never seen.
		{0, rl(rsp{run: main, id: "m2", model: fable, undated: true, noDefaultCounters: true, in: ip(3), cr: ip(4), un: ip(5)}.ev())},
		// m3: the split on one line, the unsplit total on another, across a minute boundary.
		{1, rl(rsp{run: child, id: "m3", model: fable, at: t0.Add(61 * time.Second), out: ip(9), w5: ip(100), w1: ip(10), terminal: true, bedrock: true}.ev())},
		{1, rl(rsp{run: child, id: "m3", model: fable, at: t0.Add(59 * time.Second), out: ip(9), noDefaultCounters: true, in: ip(10), cr: ip(100), un: ip(110)}.ev())},
	}
}

func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := 0; i <= len(p); i++ {
			q := append(append(append([]int{}, p[:i]...), n-1), p[i:]...)
			out = append(out, q)
		}
	}
	return out
}

func insertAt(s []int, i, v int) []int {
	return append(append(append([]int{}, s[:i]...), v), s[i:]...)
}

// runScenario applies lines in the given order, one batch per line, optionally duplicating some.
func runScenario(t *testing.T, files []scenarioFile, lines []fileLine, order []int, dup bool) snapshot {
	t.Helper()
	s := openTest(t)
	curs := make([]Cursor, len(files))
	for i, f := range files {
		curs[i] = fileCursor(t, s, event.Claude, f.path, f.workspace, f.session, f.agent, f.subagent)
	}
	seq := order
	if dup {
		seq = append(append([]int{}, order...), order[len(order)/2:]...)
		seq = append(seq, order[0])
	}
	for _, i := range seq {
		l := lines[i]
		apply(t, s, curs[l.file], l.line)
	}
	checkFold(t, s)
	return snap(t, s)
}

func TestMergePermutationAndDuplicationInvariance(t *testing.T) {
	lines := mergeLines()
	ref := runScenario(t, mergeFiles, lines, []int{0, 1, 2, 3, 4, 5, 6}, false)

	// The reference itself has the merged values the rule demands.
	m1 := ref.Facts[0]
	wantM1 := []string{"claude", "m1", "s1", "a1", "ws", "subagent", fmt.Sprint(t0.UnixMilli()), fable}
	if !strings.HasPrefix(m1, strings.Join(wantM1, "|")+"|") {
		t.Errorf("m1 fact %s", m1)
	}
	if !strings.Contains(m1, fmt.Sprintf("|1|%d|", t0.Add(time.Second).UnixMilli())) || !strings.HasSuffix(m1, "|2|metered|0") {
		t.Errorf("m1 model fields or claims wrong: %s", m1)
	}

	// Exhaustive over all of m1's lines and one of m3's; the other two lines rotate through every position.
	movable := []int{0, 1, 2, 3, 5}
	t.Run("orders", func(t *testing.T) {
		for i, p := range permutations(len(movable)) {
			order := make([]int, 0, len(lines))
			for _, j := range p {
				order = append(order, movable[j])
			}
			order = insertAt(order, i%(len(order)+1), 6)
			order = insertAt(order, (i/6)%(len(order)+1), 4)
			dup := i%2 == 1
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				if got := runScenario(t, mergeFiles, lines, order, dup); !reflect.DeepEqual(got, ref) {
					t.Fatalf("order %v dup %v:\ngot  %+v\nwant %+v", order, dup, got, ref)
				}
			})
		}
	})

	// All of one file's lines in one batch gives the same result too.
	s := openTest(t)
	var curs []Cursor
	for _, f := range mergeFiles {
		curs = append(curs, fileCursor(t, s, event.Claude, f.path, f.workspace, f.session, f.agent, f.subagent))
	}
	for fi := len(mergeFiles) - 1; fi >= 0; fi-- {
		var batch []event.Line
		for _, l := range lines {
			if l.file == fi {
				batch = append(batch, l.line, l.line)
			}
		}
		apply(t, s, curs[fi], batch...)
	}
	checkFold(t, s)
	if got := snap(t, s); !reflect.DeepEqual(got, ref) {
		t.Fatalf("whole batches:\ngot  %+v\nwant %+v", got, ref)
	}
}

func TestSplitPlusUnsplitPricedOnce(t *testing.T) {
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	k := claudeKey("s", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "a", model: fable, at: t0, out: ip(1), w5: ip(100), w1: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "a", model: fable, at: t0, out: ip(1), noDefaultCounters: true, in: ip(10), cr: ip(100), un: ip(110)}.ev()),
		rl(rsp{run: k, id: "b", model: fable, at: t0, out: ip(1), noDefaultCounters: true, in: ip(10), cr: ip(100), un: ip(110), terminal: true}.ev()),
	)
	checkFold(t, s)
	// Fable 5.2 global: 8 input, 40 output, 0.20 cache read, 10 (5m) and 16 (1h) per million.
	base := int64(10*8_000_000 + 1*40_000_000 + 100*200_000)
	wantA := base + 100*10_000_000 + 10*16_000_000
	wantB := base + 110*10_000_000
	got := rows(t, s.db, `SELECT response_id, cw5m, cw1h, cw_unsplit, priced, cost_pico, duration_inferred, unknown_counter FROM facts`)
	want := []string{
		fmt.Sprintf("a|100|10|110|1|%d|0|0", wantA),
		fmt.Sprintf("b|NULL|NULL|110|1|%d|1|0", wantB),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts %v want %v", got, want)
	}
	if got := q1(t, s, `SELECT cw5m, cw1h, cw_unsplit, cost_pico, duration_inferred FROM minute_usage`); got != fmt.Sprintf("100|10|110|%d|1", wantA+wantB) {
		t.Errorf("minute row %s", got)
	}
}

func TestUnknownCounters(t *testing.T) {
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	k := claudeKey("s", "")
	apply(t, s, c,
		// output never seen
		rl(rsp{run: k, id: "no-out", model: fable, at: t0, noDefaultCounters: true, in: ip(10), cr: ip(100), w5: ip(1), w1: ip(2), terminal: true}.ev()),
		// exactly one split count
		rl(rsp{run: k, id: "half-split", model: fable, at: t0, out: ip(3), w5: ip(7), terminal: true}.ev()),
		// no cache write count at all
		rl(rsp{run: k, id: "no-write", model: fable, at: t0, out: ip(3), noDefaultCounters: true, in: ip(10), cr: ip(100), terminal: true}.ev()),
		// known everywhere
		rl(rsp{run: k, id: "known", model: fable, at: t0, out: ip(3), terminal: true}.ev()),
	)
	checkFold(t, s)
	got := rows(t, s.db, `SELECT response_id, priced, reason, unknown_counter, cost_pico FROM facts`)
	want := []string{
		"half-split|0|missing-token-count|1|0",
		fmt.Sprintf("known|1|NULL|0|%d", 10*8_000_000+3*40_000_000+100*200_000),
		"no-out|0|missing-token-count|1|0",
		"no-write|0|missing-token-count|1|0",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts %v want %v", got, want)
	}
	if got := q1(t, s, `SELECT responses, input, output, cache_read, cw5m, cw1h, cw_unsplit, unpriced, unknown_counter FROM minute_usage`); got != "4|40|9|400|8|2|0|3|3" {
		t.Errorf("minute row %s", got)
	}
}

func TestUndatedFact(t *testing.T) {
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	k := claudeKey("s", "")
	apply(t, s, c, rl(rsp{run: k, id: "u", model: fable, undated: true, out: ip(4), terminal: true}.ev()))
	checkFold(t, s)
	if n := rows(t, s.db, `SELECT * FROM minute_usage`); len(n) != 0 {
		t.Errorf("undated fact in minute rows: %v", n)
	}
	if got := q1(t, s, `SELECT responses, undated, output, first_ms, last_ms, unpriced FROM run_totals`); got != "1|1|4|NULL|NULL|1" {
		t.Errorf("run totals %s", got)
	}
	if got := q1(t, s, `SELECT reason FROM facts`); got != "timestamp-unknown" {
		t.Errorf("reason %s", got)
	}
	// A dated line for the same response moves it into a minute row.
	apply(t, s, c, rl(rsp{run: k, id: "u", model: fable, at: t0, out: ip(4)}.ev()))
	checkFold(t, s)
	if got := q1(t, s, `SELECT responses, undated, first_ms, last_ms, unpriced FROM run_totals`); got != fmt.Sprintf("1|0|%d|%d|0", t0.UnixMilli(), t0.UnixMilli()) {
		t.Errorf("run totals after dating %s", got)
	}
	if got := q1(t, s, `SELECT minute, responses FROM minute_usage`); got != fmt.Sprintf("%d|1", t0.UnixMilli()/60000) {
		t.Errorf("minute %s", got)
	}
}

func TestOwnershipMovesUpdateBothRuns(t *testing.T) {
	s := openTest(t)
	// Two sessions in two workspaces repeat one response.
	ca := fileCursor(t, s, event.Claude, "/w1/a.jsonl", "w1", "sa", "", false)
	cb := fileCursor(t, s, event.Claude, "/w2/b.jsonl", "w2", "sb", "", false)
	ka, kb := claudeKey("sa", ""), claudeKey("sb", "")
	t1, t2, t3 := t0, t0.Add(10*time.Minute), t0.Add(20*time.Minute)
	apply(t, s, cb,
		rl(rsp{run: kb, id: "x", model: fable, at: t2, out: ip(5), terminal: true}.ev()),
		rl(rsp{run: kb, id: "y", model: fable, at: t3, out: ip(5), terminal: true}.ev()),
	)
	checkFold(t, s)
	if got := q1(t, s, `SELECT first_ms, last_ms, responses FROM run_totals`); got != fmt.Sprintf("%d|%d|2", t2.UnixMilli(), t3.UnixMilli()) {
		t.Fatalf("b bounds %s", got)
	}
	// The same response from session a, with an earlier line timestamp, takes ownership.
	apply(t, s, ca, rl(rsp{run: ka, id: "x", model: fable, at: t1, out: ip(5), terminal: true}.ev()))
	checkFold(t, s)
	got := rows(t, s.db, `SELECT r.session_id, t.responses, t.first_ms, t.last_ms FROM run_totals t JOIN runs r ON r.id = t.run_id`)
	want := []string{fmt.Sprintf("sa|1|%d|%d", t1.UnixMilli(), t1.UnixMilli()), fmt.Sprintf("sb|1|%d|%d", t3.UnixMilli(), t3.UnixMilli())}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("run totals %v want %v", got, want)
	}
	if got := q1(t, s, `SELECT workspace, claims, at_ms FROM facts WHERE response_id = 'x'`); got != fmt.Sprintf("w1|2|%d", t1.UnixMilli()) {
		t.Errorf("fact x %s", got)
	}
	if got := rows(t, s.db, `SELECT workspace, responses FROM minute_usage`); !reflect.DeepEqual(got, []string{"w1|1", "w2|1"}) {
		t.Errorf("minute rows %v", got)
	}

	// Equal first timestamps: the smaller session id owns, in either order.
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		s := openTest(t)
		cs := []Cursor{
			fileCursor(t, s, event.Claude, "/w/z.jsonl", "w", "zz", "", false),
			fileCursor(t, s, event.Claude, "/w/a.jsonl", "w", "aa", "", false),
		}
		keys := []event.RunKey{claudeKey("zz", ""), claudeKey("aa", "")}
		for _, i := range order {
			apply(t, s, cs[i], rl(rsp{run: keys[i], id: "tie", model: fable, at: t0, out: ip(1)}.ev()))
		}
		checkFold(t, s)
		if got := q1(t, s, `SELECT r.session_id FROM facts f JOIN runs r ON r.id = f.run_id`); got != "aa" {
			t.Errorf("order %v: owner %s", order, got)
		}
	}
}

func TestRunRoleFixedAtCreation(t *testing.T) {
	s := openTest(t)
	c := fileCursor(t, s, event.Claude, "/p/s/subagents/agent-a.jsonl", "ws", "s", "a", true)
	apply(t, s, c, rl(rsp{run: claudeKey("s", "a"), id: "r", model: fable, at: t0, out: ip(1)}.ev()))
	pc := fileCursor(t, s, event.Pi, "/pi/child.jsonl", "ws", "pc", "", true)
	apply(t, s, pc, event.Line{Header: &event.Header{Session: "pc", ParentSession: "/x/parent.jsonl"}},
		rl(rsp{run: event.RunKey{Harness: event.Pi, Session: "pc"}, id: "pc:1", model: fable, at: t0, out: ip(1)}.ev()))
	got := rows(t, s.db, `SELECT harness, session_id, agent_id, role, workspace FROM runs`)
	want := []string{"claude|s|a|subagent|ws", "pi|pc||subagent|ws"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("runs %v want %v", got, want)
	}
	if got := rows(t, s.db, `SELECT role FROM minute_usage`); !reflect.DeepEqual(got, []string{"subagent", "subagent"}) {
		t.Errorf("minute roles %v", got)
	}
}

func TestUnsplitCacheWriteDurationByHarness(t *testing.T) {
	s := openTest(t)
	cc := fileCursor(t, s, event.Claude, "/p/c.jsonl", "ws", "c", "", false)
	pc := fileCursor(t, s, event.Pi, "/pi/p.jsonl", "ws", "p", "", false)
	zero := func(r rsp) rsp {
		r.in, r.cr, r.out, r.un, r.at, r.bedrock = ip(0), ip(0), ip(0), ip(1000), t0, true
		return r
	}
	apply(t, s, cc, rl(zero(rsp{run: claudeKey("c", ""), id: "c1", model: fable}).ev()))
	apply(t, s, pc, rl(zero(rsp{run: event.RunKey{Harness: event.Pi, Session: "p"}, id: "p:1", model: "global.anthropic." + fable}).ev()),
		rl(zero(rsp{run: event.RunKey{Harness: event.Pi, Session: "p"}, id: "p:2", model: "global.openai.gpt-6.1-sol"}).ev()))
	got := rows(t, s.db, `SELECT harness, response_id, cost_pico, duration_inferred FROM facts`)
	// Fable 5.2 global writes cost 10 (5m) or 16 (1h) dollars per million; GPT-6.1 Sol has only 30m at 2.5.
	want := []string{"claude|c1|10000000000|1", "pi|p:1|16000000000|1", "pi|p:2|2500000000|1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts %v want %v", got, want)
	}
}

func TestPiKimiPricedAtFlexOnceTheExtensionSentIt(t *testing.T) {
	s := openTest(t)
	pc := fileCursor(t, s, event.Pi, "/pi/k.jsonl", "ws", "k", "", false)
	cc := fileCursor(t, s, event.Claude, "/p/k.jsonl", "ws", "c", "", false)
	pi := event.RunKey{Harness: event.Pi, Session: "k"}
	resp := func(run event.RunKey, id string, at time.Time) rsp {
		return rsp{run: run, id: id, model: "global.moonshotai.kimi-k3.1", in: ip(1000000), cr: ip(0), out: ip(0), un: ip(0), at: at, bedrock: true}
	}
	since := time.Date(2026, 11, 10, 22, 9, 40, 0, time.UTC)
	apply(t, s, pc, rl(resp(pi, "k:1", since.Add(-time.Second)).ev()), rl(resp(pi, "k:2", since).ev()))
	apply(t, s, cc, rl(resp(claudeKey("c", ""), "c1", since).ev()))
	got := rows(t, s.db, `SELECT response_id, priced, cost_pico, reason FROM facts ORDER BY response_id`)
	// The billed flex input rate is 2 dollars per million; no standard row is billed in full.
	want := []string{"c1|0|0|tier-not-in-catalog", "k:1|0|0|tier-not-in-catalog", "k:2|1|2000000000000|NULL"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts %v want %v", got, want)
	}
}
