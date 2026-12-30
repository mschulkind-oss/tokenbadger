package ledger

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// A GitHub Copilot response is priced at Copilot's published rates on the copilot route and stays in the
// subscription channel: its cost goes to the subscription price positions, never to metered cost. Any other
// subscription response keeps no price and is neither priced nor unpriced.
func TestCopilotFactPricedApartFromMetered(t *testing.T) {
	cat := embedded(t)
	tok := [nTok]nint{some(1e6), some(1e6), some(1e6), nint{}, nint{}, some(1e6)}
	f := fact{harness: string(event.Pi), otherProvider: "github-copilot", sel: modelSel{model: "claude-opus-5.5"}, at: some(t0.UnixMilli()), tok: tok}
	f.reprice(cat)
	// $4 input + $20 output + $0.20 cache read + $5 cache write, one million tokens each.
	if f.channel != chanSubscription || !f.priced || f.cost != 29_200_000_000_000 || f.reason != "" || f.route != "copilot" ||
		f.rateID == "" || f.routeAssumed || !f.inferred || f.longContext || f.revision != cat.Revision() {
		t.Errorf("copilot fact %+v", f)
	}
	c := contribOf(&f)
	if c.v[cSubCost] != f.cost || c.v[cSubPriced] != 1 || c.v[cSubUnpriced] != 0 || c.v[cCost] != 0 || c.v[cUnpriced] != 0 ||
		c.v[cSubResponses] != 1 || c.v[cRouteAssumed] != 0 || c.v[cInferred] != 0 {
		t.Errorf("copilot contribution %+v", c.v)
	}

	// Bedrock's spelling of the model is not Copilot's: unpriced, with the reason kept, and counted unpriced.
	f.sel.model = "claude-opus-5-5"
	f.reprice(cat)
	if f.priced || f.cost != 0 || f.reason != "model-not-in-catalog" || f.route != "copilot" {
		t.Errorf("unpriceable copilot fact %+v", f)
	}
	if c := contribOf(&f); c.v[cSubCost] != 0 || c.v[cSubPriced] != 0 || c.v[cSubUnpriced] != 1 || c.v[cUnpriced] != 0 {
		t.Errorf("unpriceable copilot contribution %+v", c.v)
	}

	// With Bedrock evidence the same response is metered and priced at Bedrock's rates.
	f.sel.model, f.bedrock = "global.anthropic.claude-opus-5-5", true
	f.reprice(cat)
	if f.channel != chanMetered || f.route != "global" || f.rateID == "" {
		t.Errorf("bedrock fact %+v", f)
	}

	for _, plain := range []fact{
		{harness: string(event.Pi), otherProvider: "faux", sel: modelSel{model: "claude-opus-5.5"}},
		{harness: string(event.Pi), otherProvider: "local", sel: modelSel{model: "gpt-6.1-sol"}},
		{harness: string(event.Pi), otherProvider: providerUnnamed, sel: modelSel{model: "gpt-6.1-sol"}},
		{harness: string(event.Claude), sel: modelSel{model: "claude-opus-5-5"}},
	} {
		plain.at, plain.tok = some(t0.UnixMilli()), tok
		plain.reprice(cat)
		c := contribOf(&plain)
		if plain.channel != chanSubscription || plain.priced || plain.reason != "" || plain.route != "" || plain.rateID != "" ||
			c.v[cSubCost] != 0 || c.v[cSubPriced] != 0 || c.v[cSubUnpriced] != 0 {
			t.Errorf("plain subscription %+v contribution %+v", plain, c.v)
		}
	}
}

// copilotRun writes one pi session with a Bedrock response, two priced Copilot responses, one Copilot response
// whose model Copilot does not price, and one response sent to the faux provider.
func copilotRun(t *testing.T, s *Store) {
	t.Helper()
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/--w--/2026-11-16_p.jsonl", "ws", "p", "", false)
	other := func(id, model, provider string, at time.Time) event.Response {
		r := rsp{run: k, id: id, model: model, at: at, out: ip(1000), un: ip(500), terminal: true, firstParty: true}.ev()
		r.OtherProvider = provider
		return r
	}
	apply(t, s, c, event.Line{Header: &event.Header{Session: "p"}},
		rl(rsp{run: k, id: "p:b", model: fable, at: t0, out: ip(10), terminal: true, bedrock: true}.ev()),
		rl(other("p:c1", "gpt-6.1-sol", "github-copilot", t0.Add(time.Second))),
		rl(other("p:c2", "gemini-4-carbon", "github-copilot", t0.Add(2*time.Second))),
		rl(other("p:cx", "mystery-9", "github-copilot", t0.Add(3*time.Second))),
		rl(other("p:f", "claude-opus-5.5", "faux", t0.Add(4*time.Second))))
}

func TestCopilotCostReadBesideSubscriptionTokens(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	copilotRun(t, s)
	checkFold(t, s)
	if v, err := r.Verify(ctx); err != nil || !v.OK {
		t.Fatalf("verify %+v %v", v, err)
	}
	got := rows(t, s.db, `SELECT response_id, channel, priced, cost_pico, coalesce(reason, ''), route, duration_inferred FROM facts`)
	// gpt-6.1-sol: 10 input at $2, 1000 output at $10, 100 cache read at $0.10 and 500 cache write at $2.50 per million.
	// gemini-4-carbon's promotional rates: $2, $10, $0.10 and no cache-write charge.
	want := []string{"p:b|metered|1|500000000||global|0", "p:c1|subscription|1|11280000000||copilot|1",
		"p:c2|subscription|1|10030000000||copilot|1", "p:cx|subscription|0|0|model-not-in-catalog|copilot|0",
		"p:f|subscription|0|0|||0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts\n%v\nwant\n%v", got, want)
	}

	sess, err := r.Session(ctx, wire.SessionQuery{Session: "p"})
	if err != nil {
		t.Fatal(err)
	}
	sum := sess.Totals.Sum
	sub := sum.Subscription
	if sum.Responses != 1 || sum.KnownCostUSD != "0.0005" || sum.CostUSD == nil || *sum.CostUSD != "0.0005" || sum.Unpriced != 0 ||
		sub.Responses != 4 || sub.KnownCostUSD != "0.02131" || sub.CostUSD != nil || sub.Priced != 2 || sub.Unpriced != 1 {
		t.Errorf("session sum %+v", sum)
	}
	if cov := sess.Coverage; cov.Responses.Unpriced != 0 || len(cov.UnpricedReasons) != 0 || cov.Responses.Subscription != 4 {
		t.Errorf("coverage counts an unpriced Copilot response as metered: %+v", cov)
	}
	cov, err := r.Coverage(ctx, wire.CoverageQuery{})
	if err != nil || cov.Coverage.Responses.Unpriced != 0 || len(cov.Coverage.UnpricedReasons) != 0 {
		t.Errorf("coverage %+v %v", cov.Coverage, err)
	}

	series, err := r.Series(ctx, wire.SeriesQuery{From: t0.Truncate(time.Hour), To: t0.Truncate(time.Hour).Add(time.Hour),
		Bucket: "hour", Zone: time.UTC, ZoneName: "UTC", GroupBy: "model"})
	if err != nil {
		t.Fatal(err)
	}
	bySeries := map[string]wire.Subscription{}
	for _, g := range series.Groups {
		bySeries[g.Key] = g.Values[0].Subscription
	}
	if g := bySeries["gpt-6.1-sol"]; g.KnownCostUSD != "0.01128" || g.CostUSD == nil || *g.CostUSD != "0.01128" || g.Priced != 1 {
		t.Errorf("series gpt-6.1-sol %+v", g)
	}
	if g := bySeries["mystery-9"]; g.KnownCostUSD != "0" || g.CostUSD != nil || g.Unpriced != 1 {
		t.Errorf("series mystery-9 %+v", g)
	}
	if g := bySeries["claude-opus-5.5"]; g.Responses != 1 || g.CostUSD == nil || *g.CostUSD != "0" || g.Priced != 0 || g.Unpriced != 0 {
		t.Errorf("series faux %+v", g)
	}

	ur, err := r.UsageRows(ctx, []int64{t0.Unix()/60 - 1, t0.Unix()/60 + 60})
	if err != nil {
		t.Fatal(err)
	}
	var cost, priced, unpriced, meteredUnpriced int64
	for _, c := range ur.Cells {
		cost += c.Subscription.CostPico
		priced += c.Subscription.Priced
		unpriced += c.Subscription.Unpriced
		meteredUnpriced += c.Unpriced
		if c.Model == "mystery-9" {
			if len(c.Reasons) != 0 {
				t.Errorf("an unpriced Copilot response's reason reached the metered reasons: %+v", c)
			}
			if !reflect.DeepEqual(c.Subscription.Reasons, map[string]int64{"model-not-in-catalog": 1}) {
				t.Errorf("subscription reasons = %+v, want model-not-in-catalog: 1", c.Subscription.Reasons)
			}
		}
	}
	if cost != 21_310_000_000 || priced != 2 || unpriced != 1 || meteredUnpriced != 0 {
		t.Errorf("usage rows subscription cost %d priced %d unpriced %d metered unpriced %d", cost, priced, unpriced, meteredUnpriced)
	}
}

// Copilot facts are never fast-advanced: a priced one and an unpriceable one stay on the old revision when the
// catalog changes and Reprice prices them at the new one, with rollup differences.
func TestCopilotFactsAreNotFastAdvanced(t *testing.T) {
	dir := stateDir(t)
	rows1 := []string{catRow(mDelta, "global", "1", "")}
	old := providerCatalogOf(t, "r1", rows1, []string{catRow("gpt-9", "copilot", "1", `,"cache_write":{"5m":"1"}`)})
	s := openAt(t, dir, old)
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/x_p.jsonl", "ws", "p", "", false)
	other := func(id, model string) event.Response {
		r := rsp{run: k, id: id, model: model, at: t0, out: ip(10), terminal: true, firstParty: true}.ev()
		r.OtherProvider = "github-copilot"
		return r
	}
	faux := rsp{run: k, id: "f", model: "gpt-9", at: t0, out: ip(10), terminal: true, firstParty: true}.ev()
	faux.OtherProvider = "faux"
	apply(t, s, c, rl(rsp{run: k, id: "m", model: "claude-delta-1", at: t0, out: ip(10), terminal: true, bedrock: true}.ev()),
		rl(other("c", "gpt-9")), rl(other("x", "gpt-10")), rl(faux))
	if got := rows(t, s.db, `SELECT response_id, priced, coalesce(reason, '') FROM facts`); !reflect.DeepEqual(got,
		[]string{"c|1|", "f|0|", "m|1|", "x|0|model-not-in-catalog"}) {
		t.Fatalf("seed %v", got)
	}
	s.Close()
	// r2 changes only Copilot's rates and adds the model gpt-10: every Bedrock fingerprint is unchanged.
	next := providerCatalogOf(t, "r2", rows1, []string{catRow("gpt-9", "copilot", "3", `,"cache_write":{"5m":"1"}`),
		catRow("gpt-10", "copilot", "1", `,"cache_write":{"5m":"1"}`)})
	s = openAt(t, dir, next)
	if got := rows(t, s.db, `SELECT response_id, catalog_revision FROM facts`); !reflect.DeepEqual(got, []string{"c|r1", "f|r2", "m|r2", "x|r1"}) {
		t.Errorf("after the fast advance %v", got)
	}
	checkFold(t, s)
	if left, err := s.Reprice(context.Background(), 0); err != nil || left != 0 {
		t.Fatalf("reprice %d %v", left, err)
	}
	if got := rows(t, s.db, `SELECT response_id, catalog_revision, priced, cost_pico FROM facts WHERE other_provider = 'github-copilot'`); !reflect.DeepEqual(got,
		[]string{"c|r2|1|150000000", "x|r2|1|130000000"}) {
		t.Errorf("after reprice %v", got)
	}
	checkFold(t, s)
}

// Schema 5 to 6 adds the subscription price columns and sends the Copilot facts schema 5 stored unpriced to
// Reprice; once it is done, facts and rollups equal a ledger that priced them on first read.
func TestMigrateV5PricesCopilotFacts(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	copilotRun(t, s)
	fresh := snap(t, s)
	g := gen(t, s)
	s.Close()
	path := filepath.Join(dir, FileName)
	rawDB(t, path, append(dropV6(),
		// schema 5's reprice cleared every subscription fact's price fields
		`UPDATE facts SET priced = 0, cost_pico = 0, reason = NULL, rate_id = NULL, route = '', route_assumed = 0,
		  duration_inferred = 0, long_context = 0 WHERE channel = 'subscription'`,
		`PRAGMA user_version = 5`)...)
	if _, err := OpenReadOnly(ctx, dir, embedded(t)); err == nil {
		t.Fatal("reader opened a schema 5 ledger")
	}
	s = openAt(t, dir, embedded(t))
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Errorf("user_version %s", got)
	}
	if got := rows(t, s.db, `SELECT response_id, catalog_revision FROM facts WHERE catalog_revision != ?`, s.cat.Revision()); !reflect.DeepEqual(got,
		[]string{"p:c1|" + staleRevision, "p:c2|" + staleRevision, "p:cx|" + staleRevision}) {
		t.Errorf("facts sent to reprice %v", got)
	}
	// Each migration from 5 to SchemaVersion bumps the generation once.
	if wantGen := g + int64(SchemaVersion-5); gen(t, s) != wantGen {
		t.Errorf("generation %d, want %d", gen(t, s), wantGen)
	}
	// Before the reprice the rollups already agree with the stored facts: three unpriced Copilot responses.
	checkFold(t, s)
	if got := q1(t, s, `SELECT sum(sub_unpriced) || '|' || sum(sub_priced) || '|' || sum(sub_cost_pico) FROM run_totals`); got != "3|0|0" {
		t.Errorf("migrated run totals %s", got)
	}
	if n, err := s.RepriceRemaining(ctx); err != nil || n != 3 {
		t.Errorf("reprice remaining %d %v", n, err)
	}
	if left, err := s.Reprice(ctx, 0); err != nil || left != 0 {
		t.Fatalf("reprice %d %v", left, err)
	}
	checkFold(t, s)
	after := snap(t, s)
	if !reflect.DeepEqual(after.Facts, fresh.Facts) || !reflect.DeepEqual(after.Minutes, fresh.Minutes) ||
		!reflect.DeepEqual(after.Totals, fresh.Totals) {
		t.Errorf("after reprice\n%+v\nfresh\n%+v", after, fresh)
	}
	r, err := OpenReadOnly(ctx, dir, embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if v, err := r.Verify(ctx); err != nil || !v.OK {
		t.Errorf("verify %+v %v", v, err)
	}
}
