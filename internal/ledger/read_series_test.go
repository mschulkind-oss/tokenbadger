package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// channelLedger holds copilotRun's pi session (one Bedrock response, three sent to GitHub Copilot of which
// one is unpriced, one sent to the faux provider) and one Claude Code subscription response seven minutes on.
func channelLedger(t *testing.T) *Reader {
	t.Helper()
	s, r := ledgerPair(t)
	copilotRun(t, s)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws2", "s", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s", ""), id: "m1", model: fable, at: t0.Add(7 * time.Minute), out: ip(10),
		terminal: true, firstParty: true}.ev()))
	checkFold(t, s)
	return r
}

func seriesQuery(bucket, groupBy, layout string, buckets int) wire.SeriesQuery {
	from := t0.Truncate(wire.BucketStep(bucket))
	return wire.SeriesQuery{From: from, To: from.Add(time.Duration(buckets) * wire.BucketStep(bucket)), Bucket: bucket,
		Zone: time.UTC, ZoneName: "UTC", GroupBy: groupBy, Layout: layout}
}

// total adds every counter of every group and bucket of an objects-layout series.
func total(t *testing.T, s wire.Series) (responses, subResponses, output, subOutput int64, groups []string) {
	t.Helper()
	for _, g := range s.Groups {
		groups = append(groups, g.Key)
		if len(g.Values) != len(s.Buckets) || g.Columns != nil {
			t.Fatalf("group %q: %d values for %d buckets", g.Key, len(g.Values), len(s.Buckets))
		}
		for _, v := range g.Values {
			responses += v.Responses
			subResponses += v.Subscription.Responses
			output += v.Tokens.Output
			subOutput += v.Subscription.Tokens.Output
		}
	}
	return
}

func TestSeriesGroupsByChannelFromFacts(t *testing.T) {
	ctx := context.Background()
	r := channelLedger(t)
	got, err := r.Series(ctx, seriesQuery("5min", "channel", "", 3))
	if err != nil {
		t.Fatal(err)
	}
	if got.Layout != "objects" || got.GroupBy != "channel" || got.Bucket != "5min" || len(got.Buckets) != 3 {
		t.Fatalf("header %+v", got)
	}
	responses, subResponses, output, subOutput, groups := total(t, got)
	if want := []string{"metered", "subscription", "subscription:faux", "subscription:github-copilot"}; !reflect.DeepEqual(groups, want) {
		t.Fatalf("groups %v", groups)
	}
	metered, plan, faux, copilot := got.Groups[0].Values, got.Groups[1].Values, got.Groups[2].Values, got.Groups[3].Values
	first := int(t0.Sub(t0.Truncate(5*time.Minute)) / (5 * time.Minute)) // t0's bucket is the first
	later := int(t0.Add(7*time.Minute).Sub(t0.Truncate(5*time.Minute)) / (5 * time.Minute))
	if metered[first].Responses != 1 || metered[first].Subscription.Responses != 0 || metered[first].KnownCostUSD == "0" {
		t.Errorf("metered %+v", metered[first])
	}
	if plan[later].Subscription.Responses != 1 || plan[first].Subscription.Responses != 0 || plan[later].Responses != 0 ||
		plan[later].Subscription.Priced != 0 {
		t.Errorf("plan subscription %+v", plan)
	}
	if faux[first].Subscription.Responses != 1 || faux[first].Subscription.KnownCostUSD != "0" {
		t.Errorf("faux %+v", faux[first])
	}
	c := copilot[first].Subscription
	if c.Responses != 3 || c.Priced != 2 || c.Unpriced != 1 || c.KnownCostUSD == "0" || c.CostUSD != nil || copilot[first].KnownCostUSD != "0" {
		t.Errorf("copilot %+v", copilot[first])
	}

	// The same range grouped from the per-minute rollup adds up to the same counters.
	byModel, err := r.Series(ctx, seriesQuery("5min", "model", "", 3))
	if err != nil {
		t.Fatal(err)
	}
	r2, s2, o2, so2, _ := total(t, byModel)
	if responses != r2 || subResponses != s2 || output != o2 || subOutput != so2 || responses != 1 || subResponses != 5 {
		t.Errorf("channel totals %d %d %d %d, model totals %d %d %d %d", responses, subResponses, output, subOutput, r2, s2, o2, so2)
	}

	// One workspace only.
	q := seriesQuery("5min", "channel", "", 3)
	q.Workspace = "ws2"
	if got, err = r.Series(ctx, q); err != nil || len(got.Groups) != 1 || got.Groups[0].Key != "subscription" {
		t.Errorf("workspace filter %+v %v", got.Groups, err)
	}
}

// billedCostUSD is what was charged: metered cost plus the cost of a subscription provider that bills by token
// (Copilot), never a Claude plan response. billedUnpriced counts the responses of either kind with no price.
func TestSeriesBilledColumnsAddMeteredAndPerTokenSubscription(t *testing.T) {
	r := channelLedger(t)
	got, err := r.Series(context.Background(), seriesQuery("15min", "none", "columns", 1))
	if err != nil || len(got.Groups) != 1 {
		t.Fatal(got.Groups, err)
	}
	c := got.Groups[0].Columns
	sum := new(big.Rat)
	for _, s := range []string{c.KnownCostUSD[0], c.SubscriptionKnownCostUSD[0]} {
		v, ok := new(big.Rat).SetString(s)
		if !ok || v.Sign() <= 0 {
			t.Fatalf("cost %q", s)
		}
		sum.Add(sum, v)
	}
	if len(c.BilledCostUSD) != 1 || c.BilledCostUSD[0] != price.FormatUSD(ratPico(sum)) {
		t.Errorf("billed %v, metered %v + subscription %v", c.BilledCostUSD, c.KnownCostUSD, c.SubscriptionKnownCostUSD)
	}
	if want := []int64{c.SubscriptionUnpriced[0]}; c.Unpriced != nil || !reflect.DeepEqual(c.BilledUnpriced, want) {
		t.Errorf("billedUnpriced %v, unpriced %v + %v", c.BilledUnpriced, c.Unpriced, c.SubscriptionUnpriced)
	}

	// The Claude plan alone carries nothing billed.
	q := seriesQuery("15min", "none", "columns", 1)
	q.Workspace = "ws2"
	if got, err = r.Series(context.Background(), q); err != nil || got.Groups[0].Columns.BilledCostUSD != nil ||
		got.Groups[0].Columns.BilledUnpriced != nil {
		t.Errorf("plan billed %+v %v", got.Groups[0].Columns, err)
	}
}

// ratPico converts a USD amount to the ledger's integer picodollars.
func ratPico(usd *big.Rat) int64 {
	return new(big.Rat).Mul(usd, big.NewRat(1e12, 1)).Num().Int64()
}

func TestSeriesCombinesDimensions(t *testing.T) {
	r := channelLedger(t)
	got, err := r.Series(context.Background(), seriesQuery("15min", "harness,channel,model", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	var keys [][]string
	for _, g := range got.Groups {
		keys = append(keys, g.Keys)
	}
	want := [][]string{
		{"claude", "subscription", fable},
		{"pi", "metered", fable},
		{"pi", "subscription:faux", "claude-opus-5.5"},
		{"pi", "subscription:github-copilot", "gemini-4-carbon"},
		{"pi", "subscription:github-copilot", "gpt-6.1-sol"},
		{"pi", "subscription:github-copilot", "mystery-9"},
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys %v", keys)
	}
	if got.Groups[1].Key != "pi | metered | "+fable {
		t.Errorf("key %q", got.Groups[1].Key)
	}
	// Dimensions the rollup keeps are read from it, with the same keys shape.
	got, err = r.Series(context.Background(), seriesQuery("15min", "harness,workspace", "", 1))
	if err != nil || len(got.Groups) != 2 || !reflect.DeepEqual(got.Groups[0].Keys, []string{"claude", "ws2"}) ||
		!reflect.DeepEqual(got.Groups[1].Keys, []string{"pi", "ws"}) || got.Groups[1].Values[0].Subscription.Responses != 4 {
		t.Errorf("rollup dimensions %+v %v", got.Groups, err)
	}
}

func TestSeriesColumnsLayout(t *testing.T) {
	r := channelLedger(t)
	got, err := r.Series(context.Background(), seriesQuery("minute", "channel", "columns", 10))
	if err != nil {
		t.Fatal(err)
	}
	if got.Layout != "columns" || len(got.Buckets) != 10 || len(got.Groups) != 4 {
		t.Fatalf("header %+v", got)
	}
	for _, g := range got.Groups {
		if g.Values != nil || g.Columns == nil {
			t.Fatalf("group %q has values", g.Key)
		}
	}
	m := got.Groups[0].Columns
	if !reflect.DeepEqual(m.Responses, []int64{1, 0, 0, 0, 0, 0, 0, 0, 0, 0}) || len(m.Output) != 10 || m.Output[0] != 10 ||
		len(m.KnownCostUSD) != 10 || m.KnownCostUSD[0] == "0" || m.KnownCostUSD[1] != "0" {
		t.Errorf("metered columns %+v", m)
	}
	// A counter that is zero in every bucket is left out.
	if m.SubscriptionResponses != nil || m.SubscriptionKnownCostUSD != nil || m.Unpriced != nil || m.CacheWrite != nil {
		t.Errorf("metered group carries empty columns %+v", m)
	}
	plan := got.Groups[1].Columns
	if plan.Responses != nil || plan.KnownCostUSD != nil || plan.SubscriptionKnownCostUSD != nil ||
		!reflect.DeepEqual(plan.SubscriptionResponses, []int64{0, 0, 0, 0, 0, 0, 0, 1, 0, 0}) || plan.SubscriptionOutput[7] != 10 {
		t.Errorf("plan columns %+v", plan)
	}
	c := got.Groups[3].Columns
	// Three responses of 1,000 output tokens and 500 unsplit cache-write tokens each.
	if c.SubscriptionResponses[0] != 3 || c.SubscriptionOutput[0] != 3000 || c.SubscriptionCacheWrite[0] != 1500 ||
		c.SubscriptionUnpriced[0] != 1 || c.SubscriptionKnownCostUSD[0] == "0" {
		t.Errorf("copilot columns %+v", c)
	}
}

func TestSeriesRefusesTooManyGroups(t *testing.T) {
	s, r := ledgerPair(t)
	k := claudeKey("s", "")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	groups := wire.MaxCells/wire.MaxBuckets + 1
	lines := make([]event.Line, groups)
	for i := range lines {
		lines[i] = rl(rsp{run: k, id: fmt.Sprintf("m%d", i), model: fmt.Sprintf("model-%03d", i), at: t0, out: ip(1), terminal: true}.ev())
	}
	apply(t, s, c, lines...)
	_, err := r.Series(context.Background(), seriesQuery("minute", "model", "", wire.MaxBuckets))
	wantErr(t, err, 400, "too-many-groups")
	if got, err := r.Series(context.Background(), seriesQuery("minute", "model", "columns", wire.MaxBuckets-10)); err != nil || len(got.Groups) != groups {
		t.Errorf("under the limit: %v", err)
	}
	q := seriesQuery("minute", "model", "rows", 1)
	_, err = r.Series(context.Background(), q)
	wantErr(t, err, 400, "invalid-layout")
}

func TestSeriesTotalAndFilters(t *testing.T) {
	ctx := context.Background()
	r := channelLedger(t)
	q := seriesQuery("15min", "none", "", 1)
	got, err := r.Series(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Groups) != 1 || got.Groups[0].Key != "" || got.Groups[0].Keys == nil || len(got.Groups[0].Keys) != 0 || got.Filters != nil {
		t.Fatalf("total %+v", got.Groups)
	}
	if u := got.Groups[0].Values[0]; u.Responses != 1 || u.Subscription.Responses != 5 || u.Subscription.Priced != 2 {
		t.Errorf("total %+v", u)
	}
	if got.LastCommitAt == nil {
		t.Error("no lastCommitAt on a written ledger")
	}
	// The total is the sum of the groups of the same range.
	grouped, err := r.Series(ctx, seriesQuery("15min", "model,channel", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	responses, subResponses, output, subOutput, _ := total(t, grouped)
	if u := got.Groups[0].Values[0]; u.Responses != responses || u.Subscription.Responses != subResponses ||
		u.Tokens.Output != output || u.Subscription.Tokens.Output != subOutput {
		t.Errorf("total %+v, grouped %d %d %d %d", u, responses, subResponses, output, subOutput)
	}

	for _, tc := range []struct {
		name         string
		set          func(*wire.SeriesQuery)
		metered, sub int64
		filters      map[string]string
	}{
		{"channel copilot", func(q *wire.SeriesQuery) { q.Channel = "subscription:github-copilot" }, 0, 3, map[string]string{"channel": "subscription:github-copilot"}},
		{"channel metered", func(q *wire.SeriesQuery) { q.Channel = "metered" }, 1, 0, map[string]string{"channel": "metered"}},
		{"channel plan", func(q *wire.SeriesQuery) { q.Channel = "subscription" }, 0, 1, map[string]string{"channel": "subscription"}},
		{"model from the rollup", func(q *wire.SeriesQuery) { q.Model = fable }, 1, 1, map[string]string{"model": fable}},
		{"model and channel", func(q *wire.SeriesQuery) { q.Model, q.Channel = fable, "subscription" }, 0, 1, map[string]string{"model": fable, "channel": "subscription"}},
		{"harness", func(q *wire.SeriesQuery) { q.Harness = "pi" }, 1, 4, map[string]string{"harness": "pi"}},
		{"role", func(q *wire.SeriesQuery) { q.Role = "main" }, 1, 5, map[string]string{"role": "main"}},
		{"workspace and harness", func(q *wire.SeriesQuery) { q.Workspace, q.Harness = "ws2", "claude" }, 0, 1, map[string]string{"workspace": "ws2", "harness": "claude"}},
		{"a value nothing has", func(q *wire.SeriesQuery) { q.Channel = "subscription:nobody" }, 0, 0, map[string]string{"channel": "subscription:nobody"}},
		{"an unknown model", func(q *wire.SeriesQuery) { q.Model = "(unknown)" }, 0, 0, map[string]string{"model": "(unknown)"}},
	} {
		q := seriesQuery("15min", "none", "", 1)
		tc.set(&q)
		got, err := r.Series(ctx, q)
		if err != nil || len(got.Groups) != 1 {
			t.Fatalf("%s: %+v %v", tc.name, got.Groups, err)
		}
		if u := got.Groups[0].Values[0]; u.Responses != tc.metered || u.Subscription.Responses != tc.sub || !reflect.DeepEqual(got.Filters, tc.filters) {
			t.Errorf("%s: metered %d subscription %d filters %v", tc.name, u.Responses, u.Subscription.Responses, got.Filters)
		}
	}
	// A filter narrows a grouped series too, and a grouped series with nothing in it has no groups.
	q = seriesQuery("15min", "model", "", 1)
	q.Channel = "subscription:github-copilot"
	if got, err = r.Series(ctx, q); err != nil || len(got.Groups) != 3 {
		t.Errorf("filtered groups %+v %v", got.Groups, err)
	}
	q.Channel = "subscription:nobody"
	if got, err = r.Series(ctx, q); err != nil || len(got.Groups) != 0 {
		t.Errorf("empty filtered groups %+v %v", got.Groups, err)
	}
}

func TestSeriesOpenBucketRequestedRangeAndColumns(t *testing.T) {
	ctx := context.Background()
	r := channelLedger(t)
	// genAt is 15:04:05.123, so of the five-minute buckets from 14:55 only 15:00 and later are open.
	from := time.Date(2026, 11, 16, 14, 55, 0, 0, time.UTC)
	q := wire.SeriesQuery{From: from, To: from.Add(15 * time.Minute), Bucket: "5min", Zone: time.UTC, ZoneName: "UTC", GroupBy: "none"}
	got, err := r.Series(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if got.Buckets[0].State != "" || got.Buckets[1].State != "open" || got.Buckets[2].State != "open" || got.Range.Requested != nil {
		t.Errorf("states %+v requested %+v", got.Buckets, got.Range.Requested)
	}
	// A parsed query echoes the instants it named, and null for an end it left out.
	asked := time.Date(2026, 11, 16, 14, 56, 30, 0, time.UTC)
	q.Asked, q.RequestedFrom = true, &asked
	if got, err = r.Series(ctx, q); err != nil || got.Range.Requested == nil || got.Range.Requested.To != nil ||
		!time.Time(*got.Range.Requested.From).Equal(asked) || !time.Time(*got.Range.From).Equal(from) {
		t.Errorf("requested %+v %v", got.Range, err)
	}
	// Column selection keeps the named counters and nothing else.
	q = seriesQuery("15min", "channel", "columns", 1)
	q.Columns = []string{"subscriptionKnownCostUSD", "subscriptionUnpriced"}
	got, err = r.Series(ctx, q)
	if err != nil || len(got.Groups) != 4 {
		t.Fatal(got.Groups, err)
	}
	full, err := r.Series(ctx, seriesQuery("15min", "channel", "columns", 1))
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range got.Groups {
		want := *full.Groups[i].Columns
		want.Keep(q.Columns)
		if !reflect.DeepEqual(*g.Columns, want) || g.Columns.SubscriptionResponses != nil || g.Columns.Responses != nil {
			t.Errorf("group %s columns %+v", g.Key, g.Columns)
		}
	}
	if c := got.Groups[3].Columns; c.SubscriptionKnownCostUSD == nil || c.SubscriptionUnpriced[0] != 1 {
		t.Errorf("copilot %+v", c)
	}
	q.Columns = []string{"cost"}
	_, err = r.Series(ctx, q)
	wantErr(t, err, 400, "invalid-columns")
	q.Columns, q.Layout = []string{"output"}, "objects"
	_, err = r.Series(ctx, q)
	wantErr(t, err, 400, "invalid-columns")
}

// A Claude Code subscription response is estimated as a share of the Claude plan's two quota bars: its tokens
// at list rates times the fitted weight of its model. Copilot and metered responses add nothing.
func TestSeriesEstimatesQuotaPercent(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	copilotRun(t, s)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws2", "s", "", false)
	k := claudeKey("s", "")
	plan := func(id, model string, at time.Duration) event.Line {
		return rl(rsp{run: k, id: id, model: model, at: t0.Add(at), out: ip(10), terminal: true, firstParty: true}.ev())
	}
	// Defaults are 10 input and 100 cache-read tokens. Fable: (80 + 400 + 20) / 1e6 = $0.0005, so 2% and 0.5%.
	// Opus: (40 + 200 + 20) / 1e6 = $0.00026, weekly only at 500, so 0.13%. Sonnet has no weights at all.
	apply(t, s, c, plan("f1", fable, 7*time.Minute), plan("f2", fable, 8*time.Minute), plan("o1", "claude-opus-5-5", 8*time.Minute),
		plan("s1", "claude-sonnet-5-5", 12*time.Minute),
		rl(rsp{run: k, id: "b1", model: fable, at: t0.Add(8 * time.Minute), out: ip(10), terminal: true}.ev()))
	checkFold(t, s)

	for _, groupBy := range []string{"none", "channel"} { // the rollup path and the facts path
		got, err := r.Series(ctx, seriesQuery("5min", groupBy, "columns", 3))
		if err != nil {
			t.Fatal(err)
		}
		var col *wire.SeriesColumns
		for _, g := range got.Groups {
			if g.Key == "" || g.Key == "subscription" {
				col = g.Columns
			} else if g.Columns.SubscriptionWeeklyPercent != nil || g.Columns.SubscriptionFiveHourPercent != nil ||
				g.Columns.SubscriptionWeeklyUnweighted != nil || g.Columns.SubscriptionPlanListUSD != nil ||
				g.Columns.SubscriptionPlanUnpriced != nil {
				t.Errorf("%s: group %s carries a quota estimate: %+v", groupBy, g.Key, g.Columns)
			}
		}
		if col == nil {
			t.Fatalf("%s: no plan group in %+v", groupBy, got.Groups)
		}
		if !reflect.DeepEqual(col.SubscriptionFiveHourPercent, []float64{0, 4, 0}) ||
			!reflect.DeepEqual(col.SubscriptionWeeklyPercent, []float64{0, 1.13, 0}) ||
			!reflect.DeepEqual(col.SubscriptionFiveHourUnweighted, []int64{0, 1, 1}) ||
			!reflect.DeepEqual(col.SubscriptionWeeklyUnweighted, []int64{0, 0, 1}) {
			t.Errorf("%s: %+v", groupBy, col)
		}
		// The same responses at list rates: two Fable at $0.0005 and one Opus at $0.00026; Sonnet has no rates.
		if !reflect.DeepEqual(col.SubscriptionPlanListUSD, []string{"0", "0.00126", "0"}) ||
			!reflect.DeepEqual(col.SubscriptionPlanUnpriced, []int64{0, 0, 1}) {
			t.Errorf("%s: plan list cost %v, unpriced %v", groupBy, col.SubscriptionPlanListUSD, col.SubscriptionPlanUnpriced)
		}
		w := got.QuotaWeights
		if w == nil || w.Generated != "2026-11-16T15:00:00Z" || w.SeatPriceUSDPerMonth != 100 || *w.FittedThrough != "2026-11-16T14:45:00Z" ||
			*w.PercentPerUSD[fable].Weekly != 1000 || w.PercentPerUSD["claude-opus-5-5"].FiveHour != nil {
			t.Errorf("%s: weights %+v", groupBy, w)
		}
	}
	// By model, each model's share is its own; the columns can be selected; the objects layout has neither.
	q := seriesQuery("15min", "model", "columns", 1)
	q.Columns = []string{"subscriptionWeeklyPercent", "subscriptionWeeklyUnweighted"}
	q.Harness = "claude"
	got, err := r.Series(ctx, q)
	if err != nil || len(got.Groups) != 3 {
		t.Fatal(got.Groups, err)
	}
	want := map[string]wire.SeriesColumns{fable: {SubscriptionWeeklyPercent: []float64{1}},
		"claude-opus-5-5":   {SubscriptionWeeklyPercent: []float64{0.13}},
		"claude-sonnet-5-5": {SubscriptionWeeklyUnweighted: []int64{1}}}
	for _, g := range got.Groups {
		if !reflect.DeepEqual(*g.Columns, want[g.Key]) {
			t.Errorf("%s: %+v", g.Key, g.Columns)
		}
	}
	if got, err = r.Series(ctx, seriesQuery("15min", "model", "", 1)); err != nil || got.QuotaWeights != nil {
		t.Errorf("objects layout carries weights: %+v %v", got.QuotaWeights, err)
	}
}

var updateFixtures = flag.Bool("update-fixtures", false, "rewrite docs/reference/ledger-v1-fixtures")

// The published series fixtures are what this reader answers for synthetic ledgers. Run
// go test ./internal/ledger -run TestSeriesFixtures -update-fixtures after an intended change.
func TestSeriesFixtures(t *testing.T) {
	ctx := context.Background()
	ny, _ := time.LoadLocation("America/New_York")
	// The writer stamps a commit with the real clock, so a fixture carries a fixed instant just before the
	// answer was generated instead.
	pin := func(got wire.Series, err error) wire.Series {
		if err != nil {
			t.Fatal(err)
		}
		if got.LastCommitAt != nil {
			at := wire.Instant(genAt.Add(-7 * time.Second))
			got.LastCommitAt = &at
		}
		return got
	}
	day := func(r *Reader, from, to time.Time) wire.Series {
		return pin(r.Series(ctx, wire.SeriesQuery{From: from, To: to, Bucket: "day", Zone: ny, ZoneName: "America/New_York",
			GroupBy: "none", Layout: "columns"}))
	}
	series := func(r *Reader, q wire.SeriesQuery) wire.Series { return pin(r.Series(ctx, q)) }
	fixtures := map[string]any{}
	_, empty := ledgerPair(t)
	fixtures["series-empty"] = series(empty, seriesQuery("5min", "model", "columns", 3))
	fixtures["series-zero-only"] = series(empty, seriesQuery("5min", "none", "columns", 3))

	r := channelLedger(t)
	fixtures["series-subscription"] = series(r, seriesQuery("5min", "channel", "columns", 3))
	unpriced := seriesQuery("5min", "model", "columns", 3)
	unpriced.Channel = "subscription:github-copilot"
	fixtures["series-unpriced"] = series(r, unpriced)
	fixtures["series-objects"] = series(r, seriesQuery("15min", "harness,channel", "", 1))
	quota := seriesQuery("5min", "model", "columns", 3)
	quota.Channel = "subscription"
	quota.Columns = []string{"subscriptionResponses", "subscriptionFiveHourPercent", "subscriptionFiveHourUnweighted",
		"subscriptionWeeklyPercent", "subscriptionWeeklyUnweighted"}
	fixtures["series-quota-percent"] = series(r, quota)

	// One response in each of three New York days around each clock change: 2026-03-08 has 23 hours and
	// 2026-11-01 has 25.
	s, dst := ledgerPair(t)
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	k := claudeKey("s", "")
	var lines []event.Line
	for i, at := range []time.Time{
		time.Date(2026, 3, 7, 12, 0, 0, 0, ny), time.Date(2026, 3, 8, 12, 0, 0, 0, ny), time.Date(2026, 3, 9, 12, 0, 0, 0, ny),
		time.Date(2026, 10, 31, 12, 0, 0, 0, ny), time.Date(2026, 11, 1, 12, 0, 0, 0, ny), time.Date(2026, 11, 2, 12, 0, 0, 0, ny),
	} {
		lines = append(lines, rl(rsp{run: k, id: fmt.Sprintf("d%d", i), model: fable, at: at, out: ip(1000), terminal: true}.ev()))
	}
	apply(t, s, c, lines...)
	fixtures["series-dst-23-hour-day"] = day(dst, time.Date(2026, 3, 7, 0, 0, 0, 0, ny), time.Date(2026, 3, 10, 0, 0, 0, 0, ny))
	fixtures["series-dst-25-hour-day"] = day(dst, time.Date(2026, 10, 31, 0, 0, 0, 0, ny), time.Date(2026, 11, 3, 0, 0, 0, 0, ny))

	// The same query before and after a response dated in an old bucket is read late.
	s, late := ledgerPair(t)
	c = fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: k, id: "l1", model: fable, at: t0.Add(11 * time.Minute), out: ip(1000), terminal: true}.ev()))
	c.Consumed++ // the first line is behind the cursor
	lq := seriesQuery("5min", "model", "columns", 3)
	fixtures["series-late-correction-before"] = series(late, lq)
	apply(t, s, c, rl(rsp{run: k, id: "l0", model: fable, at: t0.Add(time.Minute), out: ip(500), terminal: true}.ev()))
	fixtures["series-late-correction-after"] = series(late, lq)

	_, err := empty.Series(ctx, seriesQuery("minute", "model", "columns", wire.MaxBuckets+1))
	wantErr(t, err, 400, "too-many-buckets")
	fixtures["error-too-many-buckets"] = map[string]string{"error": "too-many-buckets"}
	fixtures["capabilities"] = wire.Describe()

	// A range that reaches past the moment of the answer: the bucket holding it and the one after are open.
	open := wire.SeriesQuery{From: genAt.Truncate(5 * time.Minute).Add(-5 * time.Minute), To: genAt.Truncate(5 * time.Minute).Add(10 * time.Minute),
		Bucket: "5min", Zone: time.UTC, ZoneName: "UTC", GroupBy: "none", Layout: "columns", Columns: []string{"knownCostUSD", "unpriced"},
		Asked: true}
	askedFrom, askedTo := open.From.Add(90*time.Second), genAt
	open.RequestedFrom, open.RequestedTo = &askedFrom, &askedTo
	fixtures["series-open-bucket"] = series(r, open)

	dir := filepath.Join("..", "..", "docs", "reference", "ledger-v1-fixtures")
	for name, v := range fixtures {
		var want bytes.Buffer
		enc := json.NewEncoder(&want)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name+".json")
		if *updateFixtures {
			if err := os.WriteFile(path, want.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%s differs from what the reader answers; rerun with -update-fixtures if intended (%v)", path, err)
		}
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(names) != len(fixtures) {
		t.Errorf("%d fixture files for %d fixtures: %v", len(names), len(fixtures), err)
	}
	if n := len(fixtures["series-dst-23-hour-day"].(wire.Series).Buckets); n != 3 {
		t.Errorf("dst fixture has %d buckets", n)
	}
	b := fixtures["series-dst-23-hour-day"].(wire.Series).Buckets[1]
	if d := time.Time(b.End).Sub(time.Time(b.Start)); d != 23*time.Hour {
		t.Errorf("spring day is %v", d)
	}
	b = fixtures["series-dst-25-hour-day"].(wire.Series).Buckets[1]
	if d := time.Time(b.End).Sub(time.Time(b.Start)); d != 25*time.Hour {
		t.Errorf("fall day is %v", d)
	}
}
