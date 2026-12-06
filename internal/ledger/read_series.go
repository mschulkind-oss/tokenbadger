package ledger

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// bucketStarts steps from from to to in zone; daylight-saving days have 23 or 25 hourly buckets.
func bucketStarts(from, to time.Time, bucket string, zone *time.Location) ([]time.Time, error) {
	var out []time.Time
	t := from.In(zone)
	for t.Before(to) {
		if len(out) == wire.MaxBuckets {
			return nil, refusal(400, "too-many-buckets")
		}
		out = append(out, t)
		t = wire.NextBucket(t, bucket)
	}
	return append(out, to), nil
}

// channelSQL names a fact's billing channel for grouping: metered, subscription for a response with no
// named provider, and subscription:<provider> for one sent to a named provider such as github-copilot.
const channelSQL = `CASE WHEN channel = 'metered' THEN 'metered' WHEN other_provider = '' THEN 'subscription'
 ELSE 'subscription:' || other_provider END`

// Series answers the bucketed time series.
func (r *Reader) Series(ctx context.Context, q wire.SeriesQuery) (wire.Series, error) {
	if !slices.Contains(wire.Buckets, q.Bucket) {
		return wire.Series{}, refusal(400, "invalid-bucket")
	}
	dims, ok := wire.SplitGroupBy(q.GroupBy)
	if !ok {
		return wire.Series{}, refusal(400, "invalid-group")
	}
	if q.Layout == "" {
		q.Layout = "objects"
	}
	if !slices.Contains(wire.Layouts, q.Layout) {
		return wire.Series{}, refusal(400, "invalid-layout")
	}
	for _, c := range q.Columns {
		if q.Layout != "columns" || !slices.Contains(wire.ColumnNames, c) {
			return wire.Series{}, refusal(400, "invalid-columns")
		}
	}
	zone := q.Zone
	if zone == nil {
		z, err := time.LoadLocation(q.ZoneName)
		if err != nil || q.ZoneName == "" {
			return wire.Series{}, refusal(400, "invalid-timezone")
		}
		zone = z
	}
	edges, err := bucketStarts(q.From, q.To, q.Bucket, zone)
	if err != nil {
		return wire.Series{}, err
	}
	weights := r.weights
	if weights == nil {
		if weights, err = quotaweights.Embedded(); err != nil {
			return wire.Series{}, readErr(err)
		}
	}
	a, err := r.begin(ctx)
	if err != nil {
		return wire.Series{}, err
	}
	defer a.close()
	out, err := a.series(q, dims, edges, weights)
	return out, readErr(err)
}

// cell is one group's sums in one bucket, with the estimated share of the Claude plan's quota bars its Claude
// Code subscription responses consumed and the responses that estimate leaves out.
type cell struct {
	sums
	fiveHour, weekly                     float64
	fiveHourUnweighted, weeklyUnweighted int64
	// planList is the plan responses at their model's list rates in pico-dollars; planUnpriced counts those
	// whose model has none.
	planList, planUnpriced int64
}

func (a *answer) series(q wire.SeriesQuery, dims []string, edges []time.Time, weights *quotaweights.Weights) (wire.Series, error) {
	n := len(edges) - 1
	out := wire.Series{Bucket: q.Bucket, Timezone: q.ZoneName, GroupBy: q.GroupBy, Layout: q.Layout,
		Buckets: []wire.BucketBound{}, Groups: []wire.SeriesGroup{}}
	// A minute belongs to the bucket holding its start.
	mins := make([]int64, len(edges))
	for i, e := range edges {
		mins[i] = -floorDiv(-e.UnixMilli(), 60000)
		if i < n {
			b := wire.BucketBound{Start: wire.Instant(e.UTC()), End: wire.Instant(edges[i+1].UTC())}
			if edges[i+1].After(a.now) {
				b.State = "open"
			}
			out.Buckets = append(out.Buckets, b)
		}
	}
	ws := []string{q.Workspace}
	if q.Workspace == "" {
		var err error
		if ws, err = a.allWorkspaces(); err != nil {
			return out, err
		}
	}
	const sep = "\x1f"
	groups := map[string][]cell{}
	if len(dims) == 0 {
		groups[""] = make([]cell, n) // one total, present even when nothing was counted
	}
	filters := map[string]string{}
	for dim, v := range map[string]string{"workspace": q.Workspace, "model": q.Model, "harness": q.Harness, "role": q.Role, "channel": q.Channel} {
		if v != "" {
			filters[dim] = v
		}
	}
	if len(filters) > 0 {
		out.Filters = filters
	}
	if n > 0 {
		var m sums
		var minute int64
		var harness, rowModel string
		keys := make([]string, len(dims))
		dst := []any{&minute}
		for i := range keys {
			dst = append(dst, &keys[i])
		}
		dst = append(append(dst, &harness, &rowModel), m.ptrs()...)
		add := func(rs *sql.Rows) error {
			if err := rs.Scan(dst...); err != nil {
				return err
			}
			i := sort.Search(n, func(i int) bool { return mins[i+1] > minute })
			for d, dim := range dims {
				if dim == "model" && keys[d] == "" {
					keys[d] = "(unknown)"
				}
			}
			key := strings.Join(keys, sep)
			g := groups[key]
			if g == nil {
				if (len(groups)+1)*n > wire.MaxCells {
					return refusal(400, "too-many-groups")
				}
				g = make([]cell, n)
				groups[key] = g
			}
			g[i].add(m)
			// A Claude Code subscription response is use of the Claude plan; nothing else moves its bars.
			if harness == "claude" && m[cSubResponses] > 0 {
				tok := quotaweights.Tokens{Input: m[cSubIn], Output: m[cSubOut], CacheRead: m[cSubCR],
					CacheWrite5m: m[cSubW5], CacheWrite1h: m[cSubW1], CacheWriteUnsplit: m[cSubUn]}
				if usd, ok := weights.USD(rowModel, tok); ok {
					g[i].planList += int64(math.Round(usd * 1e12))
				} else {
					g[i].planUnpriced += m[cSubResponses]
				}
				if p, ok := weights.Percent(quotaweights.FiveHour, rowModel, tok); ok {
					g[i].fiveHour += p
				} else {
					g[i].fiveHourUnweighted += m[cSubResponses]
				}
				if p, ok := weights.Percent(quotaweights.Weekly, rowModel, tok); ok {
					g[i].weekly += p
				} else {
					g[i].weeklyUnweighted += m[cSubResponses]
				}
			}
			return nil
		}
		// The model, harness and role filters are the same columns in the rollup and in facts.
		model := q.Model
		if model == "(unknown)" {
			model = ""
		}
		where := ` AND (?4 = '' OR model = ?5) AND (?6 = '' OR harness = ?6) AND (?7 = '' OR role = ?7)`
		args := func(first ...any) []any { return append(first, q.Model, model, q.Harness, q.Role) }
		cols := ""
		for _, d := range dims {
			cols += d + ", "
		}
		var err error
		if slices.Contains(dims, "channel") || q.Channel != "" {
			// The rollup does not keep the billing channel, so these sums fold the facts themselves, one
			// workspace at a time to stay on the (workspace, at_ms) index.
			group := ""
			for i := 0; i < len(dims)+2; i++ {
				group += ", " + strconv.Itoa(i+2)
			}
			factQ := `SELECT (at_ms - ((at_ms % 60000) + 60000) % 60000) / 60000, ` + strings.ReplaceAll(cols, "channel", channelSQL) +
				`harness, model, ` + factSums + ` FROM facts WHERE workspace = ?1 AND at_ms >= ?2 AND at_ms < ?3` + where +
				` AND (?8 = '' OR ` + channelSQL + ` = ?8) GROUP BY 1` + group
			for _, w := range ws {
				if err = a.each(factQ, append(args(w, mins[0]*60000, mins[n]*60000), q.Channel), add); err != nil {
					break
				}
			}
		} else {
			err = a.each(`SELECT minute, `+cols+`harness, model, `+rollupCols+` FROM minute_usage WHERE minute >= ?1 AND minute < ?2
			  AND (?3 = '' OR workspace = ?3)`+where, args(mins[0], mins[n], q.Workspace), add)
		}
		if err != nil {
			return out, err
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts := []string{}
		if len(dims) > 0 {
			parts = strings.Split(k, sep)
		}
		g := wire.SeriesGroup{Key: strings.Join(parts, " | "), Keys: parts}
		if q.Layout == "columns" {
			g.Columns = columns(groups[k])
			if q.Columns != nil {
				g.Columns.Keep(q.Columns)
			}
		} else {
			g.Values = make([]wire.Usage, n)
			for i, c := range groups[k] {
				g.Values[i] = c.usage()
			}
		}
		out.Groups = append(out.Groups, g)
	}
	s := span{some(q.From.UnixMilli()), some(q.To.UnixMilli())}
	cov, err := a.coverage(ws, s)
	if err != nil {
		return out, err
	}
	out.Header = a.header(rangeOf(s, "explicit"), cov)
	if q.Asked {
		inst := func(t *time.Time) *wire.Instant {
			if t == nil {
				return nil
			}
			i := wire.Instant(t.UTC())
			return &i
		}
		out.Range.Requested = &wire.Requested{From: inst(q.RequestedFrom), To: inst(q.RequestedTo)}
	}
	if q.Layout == "columns" {
		qw := &wire.QuotaWeights{Generated: weights.Generated, FittedFrom: weights.FittedFrom, FittedThrough: weights.FittedThrough,
			SeatPriceUSDPerMonth: weights.SeatPrice, PercentPerUSD: map[string]wire.QuotaWeight{}}
		for id, m := range weights.Models {
			qw.PercentPerUSD[id] = wire.QuotaWeight{FiveHour: m.PercentPerUSD[quotaweights.FiveHour], Weekly: m.PercentPerUSD[quotaweights.Weekly]}
		}
		out.QuotaWeights = qw
	}
	last, err := a.lastCommit()
	out.LastCommitAt = instantOf(last)
	return out, err
}

// columns turns one group's buckets into arrays, leaving out a counter that is zero throughout.
func columns(buckets []cell) *wire.SeriesColumns {
	ints := func(pos ...int) []int64 {
		out := make([]int64, len(buckets))
		nonzero := false
		for i, c := range buckets {
			for _, p := range pos {
				out[i] += c.sums[p]
			}
			nonzero = nonzero || out[i] != 0
		}
		if !nonzero {
			return nil
		}
		return out
	}
	usd := func(pos ...int) []string {
		if ints(pos...) == nil {
			return nil
		}
		out := make([]string, len(buckets))
		for i, c := range buckets {
			var pico int64
			for _, p := range pos {
				pico += c.sums[p]
			}
			out[i] = price.FormatUSD(pico)
		}
		return out
	}
	// An estimate is rounded to four decimal places of a percent; a counter that is zero throughout is left out.
	percents := func(of func(cell) float64) []float64 {
		out := make([]float64, len(buckets))
		nonzero := false
		for i, c := range buckets {
			out[i] = math.Round(of(c)*1e4) / 1e4
			nonzero = nonzero || out[i] != 0
		}
		if !nonzero {
			return nil
		}
		return out
	}
	counts := func(of func(cell) int64) []int64 {
		out := make([]int64, len(buckets))
		nonzero := false
		for i, c := range buckets {
			out[i] = of(c)
			nonzero = nonzero || out[i] != 0
		}
		if !nonzero {
			return nil
		}
		return out
	}
	dollars := func(of func(cell) int64) []string {
		if counts(of) == nil {
			return nil
		}
		out := make([]string, len(buckets))
		for i, c := range buckets {
			out[i] = price.FormatUSD(of(c))
		}
		return out
	}
	c := &wire.SeriesColumns{
		Input: ints(cIn), Output: ints(cOut), CacheRead: ints(cCR), CacheWrite: ints(cW5, cW1, cUn),
		KnownCostUSD: usd(cCost), Unpriced: ints(cUnpriced),
		SubscriptionResponses: ints(cSubResponses), SubscriptionInput: ints(cSubIn), SubscriptionOutput: ints(cSubOut),
		SubscriptionCacheRead: ints(cSubCR), SubscriptionCacheWrite: ints(cSubW5, cSubW1, cSubUn),
		SubscriptionKnownCostUSD: usd(cSubCost), SubscriptionUnpriced: ints(cSubUnpriced),
		SubscriptionFiveHourPercent:    percents(func(c cell) float64 { return c.fiveHour }),
		SubscriptionFiveHourUnweighted: counts(func(c cell) int64 { return c.fiveHourUnweighted }),
		SubscriptionWeeklyPercent:      percents(func(c cell) float64 { return c.weekly }),
		SubscriptionWeeklyUnweighted:   counts(func(c cell) int64 { return c.weeklyUnweighted }),
		SubscriptionPlanListUSD:        dollars(func(c cell) int64 { return c.planList }),
		SubscriptionPlanUnpriced:       counts(func(c cell) int64 { return c.planUnpriced }),
		BilledCostUSD:                  usd(cCost, cSubCost),
		BilledUnpriced:                 ints(cUnpriced, cSubUnpriced),
	}
	// responses counts both channels in the rollup; the metered count is the difference.
	metered := make([]int64, len(buckets))
	nonzero := false
	for i, c := range buckets {
		metered[i] = c.sums[cResponses] - c.sums[cSubResponses]
		nonzero = nonzero || metered[i] != 0
	}
	if nonzero {
		c.Responses = metered
	}
	return c
}
