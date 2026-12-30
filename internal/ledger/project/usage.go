// Package project answers the public usage v1 shape from the usage ledger.
package project

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
)

// PricingScope replaces usagev1.PricingScope: metered responses are priced at Bedrock list rates, provider recorded or not.
const PricingScope = "Bedrock list-price estimates for metered responses, including those with no recorded provider; never an invoice. Subscription responses, which the harness recorded as not going to Bedrock, are counted in tokens and reported separately; those sent to GitHub Copilot are estimated at Copilot's published rates there, never in this price."

const (
	maxSafe   int64 = 1<<53 - 1
	maxGroups       = 128 // per dimension, the unknown group included
	unknown         = "(unknown)"
)

var technicalID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$`)

// reasonKeys are the ledger's unpriced reason codes that may reach the wire.
var reasonKeys = map[string]bool{
	"model-not-in-catalog": true, "tier-not-in-catalog": true, "timestamp-unknown": true,
	"effective-rate-unknown": true, "effective-rate-ambiguous": true, "missing-token-count": true,
	"invalid-token-count": true, "cache-duration-not-in-catalog": true, "cost-out-of-range": true,
	"failed-attempt": true,
}

type cacheKey struct {
	r         *ledger.Reader
	gen, end  int64 // generation and the exclusive end minute of every window
	zone      string
	zoneIdent *time.Location
}

var (
	mu     sync.Mutex
	cached struct {
		key  cacheKey
		snap usage.Snapshot
		ok   bool
	}
	loads atomic.Int64 // UsageRows reads, for tests
)

// Snapshot answers usage v1 at now with windows in loc; it is cached by generation and end minute.
// The returned snapshot shares maps with the cache and must not be modified.
func Snapshot(ctx context.Context, r *ledger.Reader, now time.Time, loc *time.Location) (usage.Snapshot, error) {
	if r == nil || loc == nil {
		return usage.Snapshot{}, errors.New("usage-projection-misconfigured")
	}
	b := boundsAt(now, loc)
	gen, err := r.Generation(ctx)
	if err != nil {
		return usage.Snapshot{}, err
	}
	key := cacheKey{r: r, gen: gen, end: b.end, zone: loc.String(), zoneIdent: loc}
	mu.Lock()
	defer mu.Unlock()
	stamp := now.UTC()
	if cached.ok && cached.key == key {
		s := cached.snap
		s.GeneratedAt = &stamp
		return s, nil
	}
	loads.Add(1)
	rows, err := r.UsageRows(ctx, b.edges)
	if err != nil {
		return usage.Snapshot{}, err
	}
	s := build(rows, b, loc)
	key.gen = rows.Generation
	cached.key, cached.snap, cached.ok = key, s, true
	s.GeneratedAt = &stamp
	return s, nil
}

// span is a half-open range of UTC minute numbers.
type span struct{ lo, hi int64 }

type day struct {
	span
	date       string
	start, end time.Time
}

type bounds struct {
	end                             int64 // first minute after now's minute
	endAt                           time.Time
	today, lastHour, month, allTime span
	todayAt, monthAt, epochAt       time.Time
	days                            []day
	edges                           []int64
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && a < 0 {
		q--
	}
	return q
}

func minuteOf(t time.Time) int64 { return -floorDiv(-t.UnixMilli(), 60000) }

// boundsAt reproduces the old report's windows, ending at the minute boundary after now so the current minute is included.
func boundsAt(now time.Time, loc *time.Location) bounds {
	local := now.In(loc)
	b := bounds{end: floorDiv(now.UnixMilli(), 60000) + 1}
	b.endAt = time.UnixMilli(b.end * 60000).In(loc)
	b.todayAt = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	b.monthAt = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	b.epochAt = time.Unix(0, 0).In(loc)
	b.today = span{minuteOf(b.todayAt), b.end}
	b.lastHour = span{b.end - 60, b.end}
	b.month = span{minuteOf(b.monthAt), b.end}
	b.allTime = span{0, b.end}
	edges := []int64{math.MinInt64, 0, b.end - 60, b.end, math.MaxInt64}
	for d := b.monthAt; !d.After(b.todayAt); d = d.AddDate(0, 0, 1) {
		next := d.AddDate(0, 0, 1)
		hi := min(minuteOf(next), b.end)
		endAt := next
		if hi == b.end {
			endAt = b.endAt
		}
		b.days = append(b.days, day{span{minuteOf(d), hi}, d.Format("2006-01-02"), d, endAt})
		edges = append(edges, minuteOf(d), hi)
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i] < edges[j] })
	for _, e := range edges {
		if len(b.edges) == 0 || b.edges[len(b.edges)-1] != e {
			b.edges = append(b.edges, e)
		}
	}
	return b
}

type diags map[string]int64

func (d diags) add(code string, n int64) {
	if n > 0 && d != nil {
		d[code] = min(maxSafe, d[code]+n)
	}
}

func (d diags) list() []usage.Diagnostic {
	out := []usage.Diagnostic{}
	for k, v := range d {
		out = append(out, usage.Diagnostic{Code: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// base starts a snapshot from the ledger's file counts; stale means some files are behind or errored.
func base(rows ledger.UsageRows, loc *time.Location) (out usage.Snapshot, stale bool) {
	out = usage.Initial("live", "ready")
	out.Timezone = loc.String()
	out.PricingScope = PricingScope
	out.UndatedEvents = rows.Undated
	f := rows.Files
	stale = f.Behind > 0 || f.Errored > 0
	if f.Behind > 0 {
		out.Status = "updating"
	}
	cd := diags{}
	cd.add("ledger-files-error", f.Errored)
	cd.add("ledger-files-gone", f.Gone)
	cd.add("ledger-bytes-behind", f.BytesBehind)
	out.Cache = &usage.Cache{Phase: out.Status, Complete: !stale, Stale: stale, LastSuccessAt: rows.LastCommitAt,
		UpdatedAt: rows.LastCommitAt, FilesCompleted: f.Current, FilesPending: f.Behind, BytesCommitted: f.BytesConsumed,
		Diagnostics: cd.list()}
	return out, stale
}

func build(rows ledger.UsageRows, b bounds, loc *time.Location) usage.Snapshot {
	out, stale := base(rows, loc)
	d := diags{}
	d.add("history-undated", rows.Undated)
	var outside int64
	for _, c := range rows.Cells {
		if lo := b.edges[c.Segment]; lo < 0 || lo >= b.end {
			outside += c.Responses + c.Subscription.Responses
		}
	}
	d.add("history-dated-outside-windows", outside)
	mk := func(s span, start, end time.Time, date string, primary bool) usage.Window {
		wd := diags{}
		w := window(rows.Cells, b.edges, s, stale, wd)
		w.Start, w.End, w.Date = start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano), date
		if primary {
			for k, v := range wd {
				d.add(k, v)
			}
		}
		return w
	}
	all := mk(b.allTime, b.epochAt, b.endAt, "", true)
	out.Windows = &usage.Windows{
		Today:       mk(b.today, b.todayAt, b.endAt, "", false),
		LastHour:    mk(b.lastHour, b.endAt.Add(-time.Hour), b.endAt, "", false),
		MonthToDate: mk(b.month, b.monthAt, b.endAt, "", false),
		AllTime:     all,
	}
	for _, dy := range b.days {
		out.Daily = append(out.Daily, mk(dy.span, dy.start, dy.end, dy.date, false))
	}
	addTotals(d, rows.Cells, b.edges, b.allTime)
	out.Diagnostics = d.list()
	return out
}

// addTotals adds the quality diagnostics of a span; counter gaps cover both channels.
func addTotals(d diags, cells []ledger.UsageCell, edges []int64, s span) {
	t, sub := total(cells, edges, s)
	d.add("ledger-non-terminal", t.NonTerminal+sub.NonTerminal)
	d.add("ledger-unknown-counter", t.UnknownCounter+sub.UnknownCounter)
	d.add("ledger-route-assumed", t.RouteAssumed)
	d.add("ledger-duration-inferred", t.DurationInferred)
	d.add("ledger-provider-unknown", t.ProviderUnknown)
}

func inSpan(edges []int64, seg int, s span) bool { return edges[seg] >= s.lo && edges[seg+1] <= s.hi }

func addCounts(dst *ledger.UsageCounts, src ledger.UsageCounts) {
	dst.Responses += src.Responses
	dst.Input += src.Input
	dst.Output += src.Output
	dst.CacheRead += src.CacheRead
	dst.CacheWrite5m += src.CacheWrite5m
	dst.CacheWrite1h += src.CacheWrite1h
	dst.CacheWriteUnsplit += src.CacheWriteUnsplit
	dst.CostPico += src.CostPico
	dst.Priced += src.Priced
	dst.Unpriced += src.Unpriced
	dst.NonTerminal += src.NonTerminal
	dst.UnknownCounter += src.UnknownCounter
	dst.RouteAssumed += src.RouteAssumed
	dst.DurationInferred += src.DurationInferred
	dst.ProviderUnknown += src.ProviderUnknown
	dst.MissingInput += src.MissingInput
	dst.MissingOutput += src.MissingOutput
	dst.MissingCacheRead += src.MissingCacheRead
	dst.MissingCacheWrite += src.MissingCacheWrite
	if dst.Reasons == nil {
		dst.Reasons = map[string]int64{}
	}
	for k, v := range src.Reasons {
		dst.Reasons[k] += v
	}
}

func total(cells []ledger.UsageCell, edges []int64, s span) (metered, sub ledger.UsageCounts) {
	for _, c := range cells {
		if inSpan(edges, c.Segment, s) {
			addCounts(&metered, c.UsageCounts)
			addCounts(&sub, c.Subscription)
		}
	}
	return metered, sub
}

// both is one group's metered and subscription counts.
type both struct{ m, s ledger.UsageCounts }

func (b *both) add(c ledger.UsageCell) {
	addCounts(&b.m, c.UsageCounts)
	addCounts(&b.s, c.Subscription)
}

type identity struct{ key, name string }

func modelID(m string, d diags, n int64) identity {
	if m != "" && technicalID.MatchString(m) {
		return identity{m, m}
	}
	if m != "" {
		d.add("history-model-unknown", n)
	}
	return identity{unknown, "Unknown model"}
}

func harnessID(h string) identity {
	switch h {
	case "pi":
		return identity{"pi", "Pi"}
	case "claude":
		return identity{"claude", "Claude"}
	case "antigravity":
		return identity{"antigravity", "Antigravity"}
	}
	return identity{unknown, "Unknown harness"}
}

// workspaceID keeps absolute path labels; native project-directory labels are not paths and stay unknown.
func workspaceID(w string) identity {
	if !filepath.IsAbs(w) || len(w) > 4096 || !utf8.ValidString(w) || strings.ContainsFunc(w, isControl) {
		return identity{unknown, "Other / unknown"}
	}
	name := filepath.Base(w)
	for len(name) > 160 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return identity{w, name}
}

func isControl(r rune) bool { return r <= 31 || r == 127 }

func window(cells []ledger.UsageCell, edges []int64, s span, stale bool, d diags) usage.Window {
	var t both
	dims := [3]map[identity]*both{{}, {}, {}}
	for _, c := range cells {
		if !inSpan(edges, c.Segment, s) {
			continue
		}
		t.add(c)
		n := c.Responses + c.Subscription.Responses
		for i, id := range [3]identity{modelID(c.Model, d, n), harnessID(c.Harness), workspaceID(c.Workspace)} {
			g := dims[i][id]
			if g == nil {
				g = &both{}
				dims[i][id] = g
			}
			g.add(c)
		}
	}
	w := usage.Window{Observed: observed(t.m, d), Pricing: pricing(t.m, stale, d), Subscription: subscription(t.s, stale, d)}
	lists := [3]*[]usage.Group{&w.ByModel, &w.ByAgent, &w.ByWorkspace}
	for i, m := range dims {
		*lists[i] = groups(m, stale, d)
	}
	return w
}

// groups sorts by key and merges groups past the cap into one unknown group.
func groups(m map[identity]*both, stale bool, d diags) []usage.Group {
	ids := make([]identity, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].key != ids[j].key {
			return ids[i].key < ids[j].key
		}
		return ids[i].name < ids[j].name
	})
	merged := map[string]*both{}
	names := map[string]string{}
	var order []string
	for _, id := range ids {
		key, name := id.key, id.name
		if merged[key] == nil && len(order) >= maxGroups-1 && key != unknown {
			key, name = unknown, "Other / unknown"
			d.add("history-group-limit", m[id].m.Responses+m[id].s.Responses)
		}
		if merged[key] == nil {
			merged[key] = &both{}
			names[key] = name
			order = append(order, key)
		} else if names[key] != name {
			names[key] = "Other / unknown"
		}
		addCounts(&merged[key].m, m[id].m)
		addCounts(&merged[key].s, m[id].s)
	}
	sort.Strings(order)
	out := make([]usage.Group, 0, len(order))
	for _, k := range order {
		c := *merged[k]
		out = append(out, usage.Group{Key: k, Name: names[k], Observed: observed(c.m, d), Pricing: pricing(c.m, stale, nil),
			Subscription: subscription(c.s, stale, d)})
	}
	return out
}

// known is a token sum, or nil when no response recorded the component or the sum is unsafe.
func known(sum, events, missing int64, d diags) *int64 {
	if events-missing <= 0 {
		return nil
	}
	if sum < 0 || sum > maxSafe {
		d.add("history-counter-overflow", 1)
		return nil
	}
	return &sum
}

func observed(c ledger.UsageCounts, d diags) usage.Observed {
	write := c.CacheWrite5m + c.CacheWrite1h + c.CacheWriteUnsplit
	o := usage.Observed{Events: c.Responses,
		Tokens: usage.Tokens{
			Input:      known(c.Input, c.Responses, c.MissingInput, d),
			Output:     known(c.Output, c.Responses, c.MissingOutput, d),
			CacheRead:  known(c.CacheRead, c.Responses, c.MissingCacheRead, d),
			CacheWrite: known(write, c.Responses, c.MissingCacheWrite, d),
		},
		Missing: usage.Missing{Input: c.MissingInput, Output: c.MissingOutput, CacheRead: c.MissingCacheRead,
			CacheWrite: c.MissingCacheWrite},
		Writes: map[string]int64{},
	}
	for k, v := range map[string]int64{"5m": c.CacheWrite5m, "1h": c.CacheWrite1h, "unknown": c.CacheWriteUnsplit} {
		if v > 0 && v <= maxSafe {
			o.Writes[k] = v
		}
	}
	return o
}

// subscription is observed for subscription responses, with a per-token provider's cost beside it; with none,
// every token class is a known zero. costUSD is null, as pricing's is, while any per-token provider's response
// is unpriced or a source is still unread.
func subscription(c ledger.UsageCounts, stale bool, d diags) *usage.Subscription {
	o := observed(c, d)
	if c.Responses == 0 {
		var zero int64
		o.Tokens = usage.Tokens{Input: &zero, Output: &zero, CacheRead: &zero, CacheWrite: &zero}
	}
	k := price.FormatUSD(c.CostPico)
	sub := &usage.Subscription{Observed: o, KnownCostUSD: k, PricedEvents: c.Priced, UnpricedEvents: c.Unpriced}
	if c.Unpriced == 0 && !stale {
		sub.CostUSD = &k
	}
	return sub
}

// pricing leaves costUSD null whenever any response is unpriced or a source is still unread.
func pricing(c ledger.UsageCounts, stale bool, d diags) usage.Pricing {
	k := price.FormatUSD(c.CostPico)
	p := usage.Pricing{Currency: "USD", ListEstimate: true, KnownCostUSD: k, Partial: c.Unpriced > 0 || stale,
		PricedEvents: c.Responses - c.Unpriced, UnpricedEvents: c.Unpriced, Reasons: map[string]int64{}}
	if !p.Partial {
		p.CostUSD = &k
	}
	for r, n := range c.Reasons {
		if reasonKeys[r] {
			p.Reasons[r] = n
		} else {
			d.add("history-pricing-reason-unknown", n)
		}
	}
	return p
}
