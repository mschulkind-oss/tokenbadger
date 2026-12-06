package ledger

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

// catRow is one catalog entry; extra is appended JSON members, which override earlier ones.
func catRow(model, route, input, extra string) string {
	return fmt.Sprintf(`{"model":%q,"route":%q,"tier":"standard","effective_from":null,"input":%q,"output":"2",
	 "cache_read":"1","cache_write":{"5m":"1","1h":"2"},"long_context_threshold":null,"rate_id":"%s:%s"%s}`,
		model, route, input, model, route, extra)
}

func catalogOf(t testing.TB, revision string, rows ...string) *price.Catalog {
	t.Helper()
	return providerCatalogOf(t, revision, rows, nil)
}

// providerCatalogOf is catalogOf with provider_entries rows, the rates of providers other than Bedrock.
func providerCatalogOf(t testing.TB, revision string, rows, provider []string) *price.Catalog {
	t.Helper()
	c, err := price.Load([]byte(fmt.Sprintf(`{"revision":%q,"per_tokens":1000000,"entries":[%s],"provider_entries":[%s]}`,
		revision, strings.Join(rows, ","), strings.Join(provider, ","))))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const (
	mAlpha = "anthropic.claude-alpha-1" // its rate changes
	mBeta  = "anthropic.claude-beta-1"  // only cosmetic fields change
	mGamma = "anthropic.claude-gamma-1" // its long-context threshold changes
	mDelta = "anthropic.claude-delta-1" // unchanged
	mGPT   = "openai.gpt-9"             // unchanged
	mEps   = "anthropic.claude-eps-1"   // its effective bound moves
	mZeta  = "anthropic.claude-zeta-1"  // only its long-context multiplier changes
)

const (
	epsEarly = `,"rate_id":"eps:early","effective_before":%q`
	epsLate  = `,"rate_id":"eps:late","effective_from":%q`
)

func advanceOld(t testing.TB) *price.Catalog {
	return catalogOf(t, "r1",
		catRow(mAlpha, "global", "1", ""),
		catRow(mBeta, "global", "1", `,"source_url":"https://example.invalid/a","checked_on":"2026-01-01","confidence":"high"`),
		catRow(mGamma, "global", "1", `,"long_context_threshold":1000,"long_multipliers":{"input":"2"}`),
		catRow(mDelta, "global", "1", ""),
		catRow(mDelta, "us_geo", "2", ""),
		catRow(mGPT, "global", "1", ""),
		catRow(mEps, "global", "1", fmt.Sprintf(epsEarly, "2026-11-16T12:10:00Z")),
		catRow(mEps, "global", "2", fmt.Sprintf(epsLate, "2026-11-16T12:10:00Z")),
		catRow(mZeta, "global", "1", `,"long_context_threshold":1000,"long_multipliers":{"input":"2"}`))
}

// advanceNew adds a model existing facts use (a), changes a rate (b), only cosmetic fields (c), a long-context
// threshold (d), and leaves the rest alone (e). It also adds vendor.zed, which moves one delta fact's route,
// moves eps's effective bound and changes zeta's long-context multiplier.
func advanceNew(t testing.TB, revision string) *price.Catalog {
	return catalogOf(t, revision,
		catRow(mAlpha, "global", "3", ""),
		catRow(mBeta, "global", "1", `,"source_url":"https://example.invalid/b","checked_on":"2026-11-18","confidence":"low","note":"moved"`),
		catRow(mGamma, "global", "1", `,"long_context_threshold":100000,"long_multipliers":{"input":"2"}`),
		catRow(mDelta, "global", "1", ""),
		catRow(mDelta, "us_geo", "2", ""),
		catRow(mGPT, "global", "1", ""),
		catRow("anthropic.claude-new-1", "global", "4", ""),
		catRow("vendor.zed", "us_geo", "5", ""),
		catRow(mEps, "global", "1", fmt.Sprintf(epsEarly, "2026-11-16T12:20:00Z")),
		catRow(mEps, "global", "2", fmt.Sprintf(epsLate, "2026-11-16T12:20:00Z")),
		catRow(mZeta, "global", "1", `,"long_context_threshold":1000,"long_multipliers":{"input":"3"}`))
}

// seedAdvance writes facts of every kind the fast advance must sort and returns the ids it may advance.
func seedAdvance(t testing.TB, s *Store) []string {
	t.Helper()
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	k := claudeKey("s", "")
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 90 * time.Second) }
	rs := []rsp{
		{id: "a1", model: "claude-alpha-1"}, {id: "a2", model: "claude-alpha-1", wire: "global.anthropic.claude-alpha-1"},
		{id: "b1", model: "claude-beta-1"}, {id: "b2", model: "claude-beta-1", tier: "standard"},
		{id: "c1", model: "claude-gamma-1", in: ip(5000)}, {id: "c2", model: "claude-gamma-1"},
		{id: "d1", model: "claude-delta-1"}, {id: "d2", model: "claude-delta-1-20260101"},
		{id: "d3", model: "claude-delta-1", wire: "us.anthropic.claude-delta-1"},
		{id: "d4", model: "claude-delta-1", wire: "us.vendor.zed"}, // the old catalog had no vendor.zed: route assumed
		{id: "d5", model: "claude-delta-1", tier: "flex"},          // unpriced: tier-not-in-catalog
		{id: "d6", model: "claude-delta-1"},                        // moved to an older revision below
		{id: "d7", model: "claude-delta-1", undated: true},         // unpriced: timestamp-unknown
		{id: "g1", model: "gpt-9"},
		{id: "n1", model: "claude-new-1"}, {id: "n2", model: "claude-new-1", in: ip(7)},
		{id: "x1", model: "claude-mystery-1"},
		{id: "s1", model: "claude-alpha-1", firstParty: true}, {id: "s2", model: "claude-new-1", firstParty: true},
		{id: "e1", model: "claude-eps-1", at: t0.Add(15 * time.Minute)}, {id: "e2", model: "claude-eps-1", at: t0.Add(5 * time.Minute)},
		{id: "z1", model: "claude-zeta-1", in: ip(5000)}, {id: "z2", model: "claude-zeta-1"},
	}
	var lines []event.Line
	for i, r := range rs {
		if r.at.IsZero() {
			r.at = at(i)
		}
		r.run, r.terminal, r.out = k, true, ip(int64(10+i))
		lines = append(lines, rl(r.ev()))
	}
	apply(t, s, c, lines...)
	if _, err := s.db.Exec(`UPDATE facts SET catalog_revision = 'r0' WHERE response_id = 'd6'`); err != nil {
		t.Fatal(err)
	}
	checkFold(t, s)
	return []string{"b1", "b2", "d1", "d2", "d3", "g1", "s1", "s2"}
}

// allFacts is the number of facts seedAdvance writes.
const allFacts = 23

func copyLedger(t testing.TB, from, to string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(filepath.Join(from, FileName+suffix))
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, FileName+suffix), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func repriceAll(t testing.TB, s *Store) {
	t.Helper()
	for steps := 0; ; steps++ {
		n, err := s.Reprice(context.Background(), 3)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		if steps > 100 {
			t.Fatal("reprice does not converge")
		}
	}
}

const (
	pricedFactsQ = `SELECT id, response_id, channel, priced, cost_pico, rate_id, reason, catalog_revision, route, route_assumed,
	 duration_inferred, long_context FROM facts`
	minuteTableQ = `SELECT * FROM minute_usage`
	runTableQ    = `SELECT * FROM run_totals`
)

func dropFingerprints(t testing.TB, s *Store) {
	t.Helper()
	if _, err := s.db.Exec(`DELETE FROM meta WHERE key LIKE ?`, fingerprintKey("%")); err != nil {
		t.Fatal(err)
	}
}

func staleIDs(t testing.TB, s *Store, rev string) []string {
	return rows(t, s.db, `SELECT response_id FROM facts WHERE catalog_revision != ?`, rev)
}

// TestFastAdvanceEqualsFullReprice is the correctness bar: the fast advance plus the batched reprice leave
// facts and both rollups exactly as a full reprice of every fact does.
func TestFastAdvanceEqualsFullReprice(t *testing.T) {
	t.Run("one chunk", func(t *testing.T) { fastEqualsFull(t, advanceChunk) })
	// Two ids per transaction: every chunk boundary falls between facts that must and must not move.
	t.Run("many chunks", func(t *testing.T) { fastEqualsFull(t, 2) })
}

func fastEqualsFull(t *testing.T, chunk int64) {
	defer func(c int64) { advanceChunk = c }(advanceChunk)
	advanceChunk = chunk
	ctx := context.Background()
	fast, full := stateDir(t), stateDir(t)
	s := openAt(t, fast, advanceOld(t))
	advanced := seedAdvance(t, s)
	minutesBefore, runsBefore := rows(t, s.db, minuteTableQ), rows(t, s.db, runTableQ)
	const movedQ = `SELECT response_id, cost_pico, route_assumed FROM facts WHERE response_id IN ('a1', 'c1', 'd4', 'e1', 'z1')`
	movedBefore := rows(t, s.db, movedQ)
	g := gen(t, s)
	s.Close()
	copyLedger(t, fast, full)

	// The full reprice: a ledger with no fingerprints falls back to re-pricing everything.
	f := openAt(t, full, advanceOld(t))
	dropFingerprints(t, f)
	f.Close()
	f = openAt(t, full, advanceNew(t, "r2"))
	if n, err := f.RepriceRemaining(ctx); err != nil || n != allFacts {
		t.Fatalf("full: remaining %d %v, want every fact", n, err)
	}
	repriceAll(t, f)

	s = openAt(t, fast, advanceNew(t, "r2"))
	if got := gen(t, s); got <= g || (chunk >= allFacts && got != g+1) {
		t.Errorf("fast advance generation %d -> %d, want one bump per chunk that moved facts", g, got)
	}
	if got, want := rows(t, s.db, minuteTableQ), minutesBefore; !reflect.DeepEqual(got, want) {
		t.Errorf("fast advance changed minute_usage:\n%v\n%v", got, want)
	}
	if got, want := rows(t, s.db, runTableQ), runsBefore; !reflect.DeepEqual(got, want) {
		t.Errorf("fast advance changed run_totals:\n%v\n%v", got, want)
	}
	if got := rows(t, s.db, `SELECT response_id FROM facts WHERE catalog_revision = 'r2'`); !reflect.DeepEqual(got, advanced) {
		t.Errorf("advanced %v, want %v", got, advanced)
	}
	want := []string{"a1", "a2", "c1", "c2", "d4", "d5", "d6", "d7", "e1", "e2", "n1", "n2", "x1", "z1", "z2"}
	if got := staleIDs(t, s, "r2"); !reflect.DeepEqual(got, want) {
		t.Errorf("stale %v, want %v", got, want)
	}
	if n, err := s.RepriceRemaining(ctx); err != nil || n != int64(len(want)) {
		t.Errorf("remaining %d %v", n, err)
	}
	checkFold(t, s)
	repriceAll(t, s)

	for _, q := range []string{pricedFactsQ, minuteTableQ, runTableQ} {
		if got, want := rows(t, s.db, q), rows(t, f.db, q); !reflect.DeepEqual(got, want) {
			t.Errorf("%s differs from a full reprice:\nfast %v\nfull %v", q, got, want)
		}
	}
	// The catalog change did move prices: the comparison is not between two untouched ledgers.
	for i, after := range rows(t, s.db, movedQ) {
		if after == movedBefore[i] {
			t.Errorf("price unchanged by the catalog change: %s", after)
		}
	}
	if got := q1(t, s, `SELECT count(*) FROM facts WHERE response_id IN ('a1', 'c1', 'd4', 'e1', 'n1', 'z1') AND priced = 1 AND catalog_revision = 'r2'`); got != "6" {
		t.Errorf("repriced facts %s", got)
	}
	s.Close()
	r, err := OpenReadOnly(ctx, fast, advanceNew(t, "r2"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil || !v.OK {
		t.Errorf("verify %+v %v", v, err)
	}
	st, err := r.Status(ctx)
	if err != nil || st.Catalog.RepriceRemaining != 0 || st.Catalog.MixedPrices {
		t.Errorf("status catalog %+v %v", st.Catalog, err)
	}
}

// TestFastAdvanceFallsBackWithoutFingerprints: a ledger from before fingerprints re-prices everything, records
// the new revision's fingerprints, and takes the fast advance on the next change.
func TestFastAdvanceFallsBackWithoutFingerprints(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, advanceOld(t))
	seedAdvance(t, s)
	dropFingerprints(t, s)
	g := gen(t, s)
	s.Close()

	s = openAt(t, dir, advanceNew(t, "r2"))
	if n, err := s.RepriceRemaining(ctx); err != nil || n != allFacts {
		t.Errorf("fallback remaining %d %v, want every fact", n, err)
	}
	if gen(t, s) != g {
		t.Errorf("fallback bumped the generation %d -> %d", g, gen(t, s))
	}
	if got := rows(t, s.db, `SELECT key FROM meta WHERE key LIKE ?`, fingerprintKey("%")); !reflect.DeepEqual(got, []string{fingerprintKey("r2")}) {
		t.Errorf("fingerprint rows %v", got)
	}
	repriceAll(t, s)
	s.Close()

	// r3 differs from r2 only in its revision: every fact whose model is in the catalog and was priced advances.
	s = openAt(t, dir, advanceNew(t, "r3"))
	want := []string{"d5", "d7", "x1"}
	if got := staleIDs(t, s, "r3"); !reflect.DeepEqual(got, want) {
		t.Errorf("stale after r3 %v, want %v", got, want)
	}
	if got := rows(t, s.db, `SELECT key FROM meta WHERE key LIKE ?`, fingerprintKey("%")); !reflect.DeepEqual(got, []string{fingerprintKey("r2"), fingerprintKey("r3")}) {
		t.Errorf("fingerprint rows %v: r2 is still referenced by stale facts", got)
	}
	repriceAll(t, s)
	checkFold(t, s)
	s.Close()
	s = openAt(t, dir, advanceNew(t, "r3"))
	if got := rows(t, s.db, `SELECT key FROM meta WHERE key LIKE ?`, fingerprintKey("%")); !reflect.DeepEqual(got, []string{fingerprintKey("r3")}) {
		t.Errorf("fingerprint rows %v: r2 is no longer referenced", got)
	}
}

// TestFastAdvanceDistrustsAReusedRevision: a catalog whose content changed under the same revision string
// leaves that revision's fingerprints unusable, so the next change re-prices everything.
func TestFastAdvanceDistrustsAReusedRevision(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, advanceOld(t))
	seedAdvance(t, s)
	s.Close()
	changed := catalogOf(t, "r1", catRow(mDelta, "global", "9", ""))
	s = openAt(t, dir, changed)
	if got := q1(t, s, `SELECT value FROM meta WHERE key = ?`, fingerprintKey("r1")); !strings.Contains(got, `"untrusted":true`) {
		t.Errorf("reused revision recorded as %s", got)
	}
	s.Close()
	s = openAt(t, dir, advanceNew(t, "r2"))
	if n, err := s.RepriceRemaining(ctx); err != nil || n != allFacts {
		t.Errorf("remaining %d %v, want every fact", n, err)
	}
}

// TestFastAdvanceKeepsUnchangedFactsWithoutReprice: when nothing a fact's price depends on changed, the new
// revision costs one transaction and no batch at all.
func TestFastAdvanceKeepsUnchangedFactsWithoutReprice(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, advanceNew(t, "r2"))
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s", ""), id: "d", model: "claude-delta-1", at: t0, out: ip(1), terminal: true}.ev()),
		rl(rsp{run: claudeKey("s", ""), id: "s", model: "claude-delta-1", at: t0, out: ip(1), firstParty: true}.ev()))
	before := rows(t, s.db, pricedFactsQ)
	g := gen(t, s)
	s.Close()
	s = openAt(t, dir, advanceNew(t, "r3"))
	if n, err := s.RepriceRemaining(ctx); err != nil || n != 0 {
		t.Errorf("remaining %d %v", n, err)
	}
	if gen(t, s) != g+1 {
		t.Errorf("generation %d -> %d", g, gen(t, s))
	}
	after := rows(t, s.db, pricedFactsQ)
	for i := range before {
		if strings.Replace(before[i], "|r2|", "|r3|", 1) != after[i] {
			t.Errorf("fact changed beyond its revision:\n%s\n%s", before[i], after[i])
		}
	}
	checkFold(t, s)
	s.Close()
	// Reopening at the same revision changes nothing.
	s = openAt(t, dir, advanceNew(t, "r3"))
	if gen(t, s) != g+1 {
		t.Errorf("reopen generation %d", gen(t, s))
	}
}

// TestFastAdvanceNeverVouchesForFactsItDidNotPrice: an open that records the current revision's fingerprints
// while facts already carry that revision cannot know which rules priced them, so it records them untrusted
// and the next catalog change re-prices every fact.
func TestFastAdvanceNeverVouchesForFactsItDidNotPrice(t *testing.T) {
	for name, tamper := range map[string]string{
		"rules version changed":    `UPDATE meta SET value = '{"v":0,"models":{}}' WHERE key = ?`,
		"unreadable row":           `UPDATE meta SET value = 'not json' WHERE key = ?`,
		"ledger from before rules": `DELETE FROM meta WHERE key = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := stateDir(t)
			s := openAt(t, dir, advanceOld(t))
			seedAdvance(t, s)
			if _, err := s.db.Exec(tamper, fingerprintKey("r1")); err != nil {
				t.Fatal(err)
			}
			s.Close()
			s = openAt(t, dir, advanceOld(t)) // the same revision, reopened by code that did not price its facts
			if got := q1(t, s, `SELECT value FROM meta WHERE key = ?`, fingerprintKey("r1")); !strings.Contains(got, `"untrusted":true`) {
				t.Errorf("r1 recorded as %s", got)
			}
			s.Close()
			s = openAt(t, dir, advanceNew(t, "r2"))
			if n, err := s.RepriceRemaining(ctx); err != nil || n != allFacts {
				t.Errorf("remaining %d %v, want every fact", n, err)
			}
			// No fact carried r2 when it was adopted, so r2 itself is trusted.
			if got := q1(t, s, `SELECT value FROM meta WHERE key = ?`, fingerprintKey("r2")); strings.Contains(got, "untrusted") {
				t.Errorf("r2 recorded as %s", got)
			}
		})
	}
}

// TestFastAdvanceSettlesOnceAndFollowsAlternation: an open at a revision already advanced into does not scan
// the old revision's stale facts again, and a revision adopted again (two binaries taking turns) is advanced
// from afresh, including facts written at it since.
func TestFastAdvanceSettlesOnceAndFollowsAlternation(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, advanceNew(t, "r2"))
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	write := func(id, model string) {
		apply(t, s, c, rl(rsp{run: claudeKey("s", ""), id: id, model: model, at: t0, out: ip(1), terminal: true}.ev()))
		c.Consumed++
	}
	write("p1", "claude-delta-1")
	write("u1", "claude-mystery-1")
	s.Close()

	s = openAt(t, dir, advanceNew(t, "r3"))
	if got := staleIDs(t, s, "r3"); !reflect.DeepEqual(got, []string{"u1"}) {
		t.Errorf("stale %v", got)
	}
	if got := q1(t, s, `SELECT value FROM meta WHERE key = ?`, fingerprintKey("r2")); !strings.Contains(got, `"settled":"r3"`) {
		t.Errorf("r2 recorded as %s", got)
	}
	g := gen(t, s)
	meta := rows(t, s.db, `SELECT key, value FROM meta`)
	s.Close()
	s = openAt(t, dir, advanceNew(t, "r3"))
	if got := rows(t, s.db, `SELECT key, value FROM meta`); gen(t, s) != g || !reflect.DeepEqual(got, meta) {
		t.Errorf("a settled reopen wrote: generation %d -> %d\n%v\n%v", g, gen(t, s), meta, got)
	}
	s.Close()

	s = openAt(t, dir, advanceNew(t, "r2")) // the other binary takes its turn
	if got := staleIDs(t, s, "r2"); !reflect.DeepEqual(got, []string{}) && got != nil {
		t.Errorf("stale at r2 %v", got)
	}
	write("p2", "claude-delta-1")
	s.Close()
	s = openAt(t, dir, advanceNew(t, "r3"))
	if got := staleIDs(t, s, "r3"); !reflect.DeepEqual(got, []string{"u1"}) {
		t.Errorf("stale after the turn back %v", got)
	}
	checkFold(t, s)
}

// TestFastAdvanceChannelAgreesWithChannelOf: the advance's SQL channel test matches channelOf for every
// harness, Bedrock evidence and recorded provider. A copy of a priced metered fact and of a subscription
// fact is stored under each combination with its stored channel unchanged; a fact moves only when its
// stored channel is the one channelOf gives, since a reprice would otherwise change it, and it is not a
// subscription fact of a per-token provider, whose price any catalog change may move.
func TestFastAdvanceChannelAgreesWithChannelOf(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, advanceNew(t, "r2"))
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s", ""), id: "m", model: "claude-delta-1", at: t0, out: ip(1), terminal: true}.ev()),
		rl(rsp{run: claudeKey("s", ""), id: "s", model: "claude-delta-1", at: t0, out: ip(1), firstParty: true}.ev()))
	if got := rows(t, s.db, `SELECT response_id, channel, priced FROM facts`); !reflect.DeepEqual(got, []string{"m|metered|1", "s|subscription|0"}) {
		t.Fatalf("seed %v", got)
	}
	cols := strings.Split(factValueCols, ",")
	want := map[string]bool{}
	for _, h := range []event.Harness{event.Claude, event.Pi} {
		for _, bedrock := range []bool{false, true} {
			for _, other := range []string{"", "github-copilot", providerUnnamed} {
				ch := channelOf(string(h), bedrock, other)
				for _, src := range []string{"m", "s"} {
					id := fmt.Sprintf("%s|%s|%v|%s", src, h, bedrock, other)
					sel := make([]string, len(cols))
					for i, col := range cols {
						switch col = strings.TrimSpace(col); col {
						case "harness", "response_id", "bedrock", "other_provider":
							sel[i] = "?"
						default:
							sel[i] = col
						}
					}
					var args []any
					for _, col := range cols {
						switch strings.TrimSpace(col) {
						case "harness":
							args = append(args, string(h))
						case "response_id":
							args = append(args, id)
						case "bedrock":
							args = append(args, b2i(bedrock))
						case "other_provider":
							args = append(args, other)
						}
					}
					args = append(args, src)
					if _, err := s.db.Exec(`INSERT INTO facts (`+factValueCols+`) SELECT `+strings.Join(sel, ", ")+
						` FROM facts WHERE response_id = ?`, args...); err != nil {
						t.Fatal(err)
					}
					stored := chanMetered
					if src == "s" {
						stored = chanSubscription
					}
					// A per-token provider's subscription fact is never advanced: Reprice prices it.
					_, perToken := perTokenProviders[other]
					want[id] = stored == ch && !(ch == chanSubscription && perToken)
				}
			}
		}
	}
	s.Close()
	s = openAt(t, dir, advanceNew(t, "r3"))
	for _, r := range rows(t, s.db, `SELECT response_id, catalog_revision FROM facts WHERE response_id LIKE '%|%'`) {
		i := strings.LastIndex(r, "|")
		id, moved := r[:i], r[i+1:] == "r3"
		if moved != want[id] {
			t.Errorf("%s: moved %v, want %v (channelOf %s)", id, moved, want[id], channelOf(strings.Split(id, "|")[1], strings.Split(id, "|")[2] == "true", strings.Split(id, "|")[3]))
		}
	}
}
