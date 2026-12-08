package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

func TestChannelOf(t *testing.T) {
	for _, tt := range []struct {
		harness string
		bedrock bool
		other   string
		want    string
	}{
		{"claude", false, "", chanSubscription},
		{"claude", true, "", chanMetered},
		{"pi", false, "", chanMetered},
		{"pi", true, "", chanMetered},
		{"pi", false, "github-copilot", chanSubscription},
		{"pi", false, providerUnnamed, chanSubscription},
		{"pi", true, "github-copilot", chanMetered},
	} {
		if got := channelOf(tt.harness, tt.bedrock, tt.other); got != tt.want {
			t.Errorf("channelOf(%s, %v, %q) = %s, want %s", tt.harness, tt.bedrock, tt.other, got, tt.want)
		}
	}
}

func TestSubscriptionFactIsNeverPriced(t *testing.T) {
	cat := embedded(t)
	f := fact{harness: "claude", sel: modelSel{model: fable}, at: some(t0.UnixMilli()), tok: [nTok]nint{some(10), some(10), some(100), some(0), some(0), {}}}
	f.reprice(cat)
	if f.channel != chanSubscription || f.priced || f.cost != 0 || f.reason != "" || f.rateID != "" || f.routeAssumed ||
		f.revision != cat.Revision() {
		t.Errorf("subscription fact %+v", f)
	}
	f.bedrock = true
	f.reprice(cat)
	if f.channel != chanMetered || !f.priced || f.cost == 0 || f.reason != "" {
		t.Errorf("metered fact %+v", f)
	}
	// A subscription response with a missing counter is still not unpriced.
	f = fact{harness: "claude", sel: modelSel{model: "mystery"}, at: some(t0.UnixMilli())}
	f.reprice(cat)
	if c := contribOf(&f); c.v[cUnpriced] != 0 || c.v[cSubResponses] != 1 || c.v[cProviderUnknown] != 0 || c.v[cCost] != 0 {
		t.Errorf("subscription contribution %+v", c.v)
	}
}

// mixedRun writes one coordinator with two metered and two subscription responses and one worker on each channel.
func mixedRun(t *testing.T, s *Store) { mixedRunAs(t, s, true) }

// mixedRunAs with firstParty false gives every response Bedrock evidence, as schema 1 effectively priced them.
func mixedRunAs(t *testing.T, s *Store, firstParty bool) {
	t.Helper()
	main, w := claudeKey("s", ""), claudeKey("s", "a")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c,
		rl(rsp{run: main, id: "msg_bdrk_1", model: fable, at: t0, out: ip(10), terminal: true}.ev()),
		rl(rsp{run: main, id: "msg_01a", model: fable, at: t0.Add(time.Second), in: ip(7), out: ip(3), cr: ip(50),
			w5: ip(4), w1: ip(2), terminal: true, firstParty: firstParty}.ev()),
		rl(rsp{run: main, id: "msg_01b", model: fable, at: t0.Add(2 * time.Second), out: ip(5), firstParty: firstParty}.ev()),
		rl(rsp{run: main, id: "msg_bdrk_2", model: fable, at: t0.Add(3 * time.Second), out: ip(10), terminal: true}.ev()),
		event.Line{Launches: []event.Launch{{Parent: main, ToolUseID: "tu", Alias: "haiku", At: t0, HasTime: true}},
			Results: []event.LaunchResult{{Parent: main, ToolUseID: "tu", ChildAgent: "a"}}},
	)
	cw := fileCursor(t, s, event.Claude, "/p/s/subagents/agent-a.jsonl", "ws", "s", "a", true)
	apply(t, s, cw,
		rl(rsp{run: w, id: "msg_01w", model: "claude-haiku-5-5", at: t0.Add(4 * time.Second), out: ip(20), terminal: true, firstParty: firstParty}.ev()),
		rl(rsp{run: w, id: "msg_bdrk_w", model: "claude-haiku-5-5", at: t0.Add(5 * time.Second), out: ip(10), terminal: true}.ev()))
}

func TestMixedChannelsRollUpApart(t *testing.T) {
	s, r := ledgerPair(t)
	mixedRun(t, s)
	checkFold(t, s)
	v, err := r.Verify(context.Background())
	if err != nil || !v.OK {
		t.Fatalf("verify %+v %v", v, err)
	}

	// Recounted by hand: rsp fills input 10 and cache read 100 when absent; fable is 8/40/0.2, haiku 0.1/0.5/0.01 per million.
	coordMetered := withSub(use(2, 20, 20, 200, 0, 0, 0, "0.001", 0, 0, 0, 2, 0, 0), 2, 17, 8, 150, 4, 2, 0, 1, 0)
	worker := withSub(use(1, 10, 10, 100, 0, 0, 0, haikuResp, 0, 0, 0, 1, 0, 0), 1, 10, 20, 100, 0, 0, 0, 0, 0)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, "coordinator", got.Totals.Coordinator, coordMetered)
	jsonEq(t, "worker", got.Runs[1].InRange, worker)
	if got.Totals.Sum.CostUSD == nil || got.Totals.Sum.Subscription.Responses != 3 || got.Coverage.Responses.Subscription != 3 ||
		got.Coverage.Responses.Unpriced != 0 || len(got.Coverage.UnpricedReasons) != 0 {
		t.Errorf("sum %+v coverage %+v", got.Totals.Sum, got.Coverage)
	}
	if len(got.Segments) != 1 || got.Segments[0].Responses != 4 || got.Segments[0].Subscription != 2 || got.Segments[0].CostUSD == nil {
		t.Errorf("segments %+v", got.Segments)
	}
	if !reflect.DeepEqual(got.Runs[0].ObservedModels, []string{fable}) {
		t.Errorf("models %+v", got.Runs[0].ObservedModels)
	}

	co, err := r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	if err != nil || len(co.Sessions) != 1 {
		t.Fatalf("coordinators %+v %v", co, err)
	}
	jsonEq(t, "coordinators coordinator", co.Sessions[0].Coordinator.Usage, coordMetered)
	jsonEq(t, "coordinators workers", co.Sessions[0].Workers.Usage, worker)
	// The coordinator keeps all four responses in its time bounds, both channels.
	if co.Sessions[0].WorkerCount != 1 || time.Time(*co.Sessions[0].LastResponseAt) != t0.Add(5*time.Second) {
		t.Errorf("session %+v", co.Sessions[0])
	}

	series, err := r.Series(context.Background(), wire.SeriesQuery{From: t0.Truncate(time.Hour), To: t0.Truncate(time.Hour).Add(time.Hour),
		Bucket: "hour", Zone: time.UTC, ZoneName: "UTC", GroupBy: "role"})
	if err != nil || len(series.Groups) != 2 {
		t.Fatalf("series %+v %v", series, err)
	}
	for _, g := range series.Groups {
		want := map[string]int64{"main": 2, "subagent": 1}[g.Key]
		if v := g.Values[0]; v.Responses != want || v.Subscription.Responses != want || v.CostUSD == nil {
			t.Errorf("series %s %+v", g.Key, v)
		}
	}

	// Re-applying the same lines changes nothing.
	before := snap(t, s)
	mixedRun(t, s)
	if after := snap(t, s); !reflect.DeepEqual(before.Facts, after.Facts) || !reflect.DeepEqual(before.Minutes, after.Minutes) ||
		!reflect.DeepEqual(before.Totals, after.Totals) {
		t.Errorf("re-merge changed rollups")
	}
	if v, err := r.Verify(context.Background()); err != nil || !v.OK {
		t.Errorf("verify after re-merge %+v %v", v, err)
	}
}

func TestKnownZeroSubscription(t *testing.T) {
	s, r := ledgerPair(t)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s", ""), id: "msg_bdrk_1", model: fable, at: t0, out: ip(10), terminal: true}.ev()))
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	sub := got.Totals.Sum.Subscription
	if sub.CostUSD == nil || *sub.CostUSD != "0" {
		t.Errorf("subscription cost %+v", sub)
	}
	sub.CostUSD = nil
	if sub != (wire.Subscription{KnownCostUSD: "0"}) || got.Coverage.Responses.Subscription != 0 {
		t.Errorf("subscription %+v", got.Totals.Sum.Subscription)
	}
	b, _ := json.Marshal(got.Totals.Sum)
	if !strings.Contains(string(b), `"subscription":{"responses":0,"tokens":{"input":0`) ||
		!strings.Contains(string(b), `"knownCostUSD":"0","costUSD":"0","priced":0,"unpriced":0}`) {
		t.Errorf("known zero not on the wire: %s", b)
	}
}

func TestBedrockEvidenceMovesResponseToMetered(t *testing.T) {
	s, r := ledgerPair(t)
	k := claudeKey("s", "")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: k, id: "m", model: fable, at: t0, out: ip(10), firstParty: true}.ev()))
	if got := q1(t, s, `SELECT channel || '|' || priced || '|' || cost_pico FROM facts`); got != "subscription|0|0" {
		t.Fatalf("first line %s", got)
	}
	apply(t, s, c, rl(rsp{run: k, id: "m", model: fable, at: t0, out: ip(10), terminal: true}.ev()))
	if got := q1(t, s, `SELECT channel || '|' || priced || '|' || cost_pico FROM facts`); got != "metered|1|500000000" {
		t.Errorf("after Bedrock evidence %s", got)
	}
	checkFold(t, s)
	if v, err := r.Verify(context.Background()); err != nil || !v.OK {
		t.Errorf("verify %+v %v", v, err)
	}
}

func TestScenarioExcludesSubscription(t *testing.T) {
	s, r := ledgerPair(t)
	mixedRun(t, s)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", RepriceAs: "claude-haiku-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	sc := got.Scenario
	// Three metered responses of the default tokens at haiku rates; the three subscription responses are left out.
	if sc == nil || sc.Excluded != 3 || sc.Unpriced != 0 || sc.CostUSD == nil || *sc.CostUSD != "0.000021" ||
		sc.Label != wire.ScenarioLabel || !strings.Contains(sc.Label, "metered") {
		t.Errorf("scenario %+v", sc)
	}
}

// v1Sums and v1Cols fold facts the way schema 1 did: every response in one set of columns.
const (
	v1Cols = `responses, input, output, cache_read, cw5m, cw1h, cw_unsplit, cost_pico, unpriced, non_terminal,
 unknown_counter, route_assumed, duration_inferred, provider_unknown`
	v1Sums = `count(*), coalesce(sum(input), 0), coalesce(sum(output), 0), coalesce(sum(cache_read), 0),
 coalesce(sum(cw5m), 0), coalesce(sum(cw1h), 0), coalesce(sum(CASE WHEN cw5m IS NULL AND cw1h IS NULL THEN cw_unsplit END), 0),
 coalesce(sum(CASE WHEN priced = 1 THEN cost_pico END), 0), coalesce(sum(priced = 0), 0), coalesce(sum(terminal = 0), 0),
 coalesce(sum(unknown_counter), 0), coalesce(sum(route_assumed), 0), coalesce(sum(duration_inferred), 0),
 coalesce(sum(bedrock = 0), 0)`
)

var firstPartyIDs = []string{"msg_01a", "msg_01b", "msg_01w", "msg_01u"}

// buildV1 writes a schema-1 ledger as the old code left it: first-party Claude facts priced at Bedrock list, the undated one unpriced.
func buildV1(t *testing.T) string {
	t.Helper()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	mixedRunAs(t, s, false)
	c := fileCursor(t, s, event.Claude, "/p/u.jsonl", "ws", "u", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("u", ""), id: "msg_01u", model: fable, undated: true, out: ip(3), terminal: true}.ev()))
	cp := fileCursor(t, s, event.Pi, "/p/pi.jsonl", "ws", "pi", "", false)
	apply(t, s, cp, rl(rsp{run: event.RunKey{Harness: event.Pi, Session: "pi"}, id: "p1", model: fable, at: t0, out: ip(10),
		terminal: true, firstParty: true}.ev()))
	if got := q1(t, s, `SELECT count(*) FROM facts WHERE priced = 1 AND cost_pico > 0`); got != "7" {
		t.Fatalf("all facts should start priced: %s %v", got, rows(t, s.db, `SELECT response_id, priced, reason FROM facts`))
	}
	s.Close()
	stmts := append(dropV3(), `UPDATE facts SET bedrock = 0 WHERE response_id IN ('`+strings.Join(firstPartyIDs, "', '")+`')`,
		`ALTER TABLE facts DROP COLUMN channel`)
	for _, table := range []string{"minute_usage", "run_totals"} {
		for _, col := range strings.Fields(strings.ReplaceAll(subRollupCols, ",", "")) {
			stmts = append(stmts, `ALTER TABLE `+table+` DROP COLUMN `+col)
		}
	}
	stmts = append(stmts, `DELETE FROM minute_usage`, `DELETE FROM run_totals`,
		`INSERT INTO minute_usage (minute, workspace, harness, model, role, `+v1Cols+`) SELECT at_ms / 60000, workspace, harness,
		  model, role, `+v1Sums+` FROM facts WHERE at_ms IS NOT NULL GROUP BY 1, 2, 3, 4, 5`,
		`INSERT INTO run_totals (run_id, `+v1Cols+`, undated, first_ms, last_ms) SELECT run_id, `+v1Sums+`,
		  sum(at_ms IS NULL), min(at_ms), max(at_ms) FROM facts GROUP BY run_id`,
		`PRAGMA user_version = 1`)
	rawDB(t, filepath.Join(dir, FileName), stmts...)
	return dir
}

func rawQ(t *testing.T, path, q string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var out string
	if err := db.QueryRow(q).Scan(&out); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return out
}

func TestMigrateV1MovesSubscriptionOutOfPricing(t *testing.T) {
	ctx := context.Background()
	dir := buildV1(t)
	path := filepath.Join(dir, FileName)
	oldCost := rawQ(t, path, `SELECT sum(cost_pico) FROM run_totals`)
	meteredCost := rawQ(t, path, `SELECT sum(cost_pico) FROM facts WHERE bedrock = 1 OR harness = 'pi'`)
	if oldCost == meteredCost {
		t.Fatalf("fixture must carry subscription cost: %s", oldCost)
	}
	oldGen := rawQ(t, path, `SELECT value FROM meta WHERE key = 'generation'`)
	if _, err := OpenReadOnly(ctx, dir, embedded(t)); !errors.Is(err, ErrMigration) {
		t.Fatalf("reader before migration: %v", err)
	} else if !strings.Contains(err.Error(), "on-disk schema v1") || !strings.Contains(err.Error(), "tokenbadger ledger sync") {
		t.Fatalf("reader before migration error should name version and recovery path: %v", err)
	}

	s := openAt(t, dir, embedded(t))
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Errorf("user_version %s", got)
	}
	if got := q1(t, s, `SELECT group_concat(response_id, ',') FROM (SELECT response_id FROM facts WHERE channel = 'subscription'
	  AND priced = 0 AND cost_pico = 0 AND reason IS NULL AND rate_id IS NULL AND route_assumed = 0 ORDER BY 1)`); got != "msg_01a,msg_01b,msg_01u,msg_01w" {
		t.Errorf("subscription facts %s", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM facts WHERE channel = 'metered' AND priced = 1`); got != "4" {
		t.Errorf("metered facts %s", got)
	}
	if got := q1(t, s, `SELECT sum(cost_pico) FROM run_totals`); got != meteredCost {
		t.Errorf("rollup cost %s, want %s", got, meteredCost)
	}
	if got := q1(t, s, `SELECT sum(sub_responses) || '|' || sum(sub_output) || '|' || sum(undated) || '|' || sum(provider_unknown) || '|' ||
	  sum(unpriced) FROM run_totals`); got != "4|31|1|1|0" {
		t.Errorf("subscription totals %s", got)
	}
	checkFold(t, s)
	g := gen(t, s)
	if fmt.Sprint(g-int64(SchemaVersion-1)) != oldGen { // one bump per migration from 1 to SchemaVersion
		t.Errorf("generation %d after %s", g, oldGen)
	}
	r, err := OpenReadOnly(ctx, dir, embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := r.Verify(ctx); err != nil || !v.OK {
		t.Errorf("verify %+v %v", v, err)
	}
	r.Close()
	before := snap(t, s)
	s.Close()

	again := openAt(t, dir, embedded(t))
	if gen(t, again) != g || !reflect.DeepEqual(snap(t, again), before) {
		t.Errorf("second open changed the ledger")
	}
}

func TestMigrationFailureLeavesV1(t *testing.T) {
	ctx := context.Background()
	dir := buildV1(t)
	path := filepath.Join(dir, FileName)
	cost := rawQ(t, path, `SELECT sum(cost_pico) FROM facts`)
	// The last column the migration adds already exists, so it fails after every earlier step ran.
	rawDB(t, path, `ALTER TABLE run_totals ADD COLUMN sub_unknown_counter INTEGER`)
	if _, err := Open(ctx, dir, embedded(t)); !errors.Is(err, ErrMigration) {
		t.Fatalf("open: %v", err)
	}
	if got := rawQ(t, path, `PRAGMA user_version`); got != "1" {
		t.Errorf("user_version %s", got)
	}
	if got := rawQ(t, path, `SELECT count(*) FROM pragma_table_info('facts') WHERE name = 'channel'`); got != "0" {
		t.Errorf("channel column survived the rollback")
	}
	if got := rawQ(t, path, `SELECT sum(cost_pico) FROM facts`); got != cost {
		t.Errorf("facts cost %s, want %s", got, cost)
	}
	rawDB(t, path, `ALTER TABLE run_totals DROP COLUMN sub_unknown_counter`)
	s := openAt(t, dir, embedded(t))
	checkFold(t, s)
}
