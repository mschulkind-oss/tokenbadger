// Package aggregate is the shared Token Badger aggregation core (S2).
// It is a pure, side-effect-free function of local.Result plus a Filter:
// no network, no disk. Web handlers and CLI commands project from it
// so parity holds by construction (design D3/P6).
//
// Additive totals cover transcript observations only. Conflicting
// (ambiguous_identity) views are excluded and counted; SDK request
// observations are nonadditive cross-checks, excluded and counted.
// Token fields mirror the report.Field shape so unavailable-vs-zero
// survives aggregation.
package aggregate

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	"github.com/mschulkind-oss/tokenbadger/internal/report"
)

// SchemaVersion versions the breakdown/insights JSON contract. Version 2
// changed `cost.usd` from actual-spend-only to the canonical blended dollar
// and added the additive components: a consumer that read `usd` as spend now
// reads blended, and the version is the only honest signal for that. Version
// 3 removed the `cache` key: its rate used a rival denominator
// (input + output + cache_read), and the one cache rate is now
// derive.CacheRate, served by `tokenbadger cache` and GET /api/v1/cache.
const SchemaVersion = 3

// EraSplitBoundary is the OpenRouter Era 1 / Era 2 cutover: samples from
// the two eras are never mixed in one rate claim (see AGENTS.md).
const EraSplitBoundary = "2026-10-07T18:12:00Z"

// Filter selects and slices evidence. Empty Repo/Model/Provider/Agent/
// Role/ModelType means all; matches are exact (substring matching is a
// known bleed vector and is not offered here). Role compares against the
// same role bucketing group-by uses (transcript observations bucket as
// "unassigned"); ModelType compares against the shared
// quota.ClassifyModelType path group-by uses.
type Filter struct {
	Since     time.Time
	AsOf      time.Time
	Repo      string
	Model     string
	Provider  string
	Agent     string
	Role      string
	ModelType string
	// Tags is the tag scope the caller already resolved into Since/AsOf; it
	// is echoed in Filters, never re-resolved here (the store is the
	// caller's to read).
	Tags []string
	// CardVersion pins the card the per-bucket dollars are priced with.
	// Empty means the default card.
	CardVersion   string
	Subscriptions []pricing.Subscription
	Granularity   string // month|day|hour|minute
	GroupBy       string // repo|model|provider|agent|role|model-type
	ThenBy        string // optional second dimension, same values, must differ from GroupBy
}

var validGranularities = map[string]bool{"month": true, "day": true, "hour": true, "minute": true}
var validGroupBys = map[string]bool{
	"repo": true, "model": true, "provider": true,
	"agent": true, "role": true, "model-type": true,
}

// Validate rejects an unusable filter before any aggregate is presented.
func (f Filter) Validate() error {
	if !validGranularities[f.Granularity] {
		return fmt.Errorf("invalid granularity %q: want month|day|hour|minute", f.Granularity)
	}
	if !validGroupBys[f.GroupBy] {
		return fmt.Errorf("invalid group-by %q: want repo|model|provider|agent|role|model-type", f.GroupBy)
	}
	if f.ThenBy != "" {
		if !validGroupBys[f.ThenBy] {
			return fmt.Errorf("invalid then-by %q: want repo|model|provider|agent|role|model-type", f.ThenBy)
		}
		if f.ThenBy == f.GroupBy {
			return fmt.Errorf("invalid then-by %q: must differ from group-by %q", f.ThenBy, f.GroupBy)
		}
	}
	if !f.AsOf.IsZero() && f.Since.After(f.AsOf) {
		return fmt.Errorf("inverted window: since is after as-of")
	}
	return nil
}

// FiltersEcho renders the active filters for output envelopes.
func (f Filter) FiltersEcho() map[string]string {
	out := map[string]string{}
	if !f.Since.IsZero() {
		out["since"] = f.Since.UTC().Format(time.RFC3339)
	}
	if !f.AsOf.IsZero() {
		out["as-of"] = f.AsOf.UTC().Format(time.RFC3339)
	}
	if f.Repo != "" {
		out["repo"] = f.Repo
	}
	if f.Model != "" {
		out["model"] = f.Model
	}
	if f.Provider != "" {
		out["provider"] = f.Provider
	}
	if f.Agent != "" {
		out["agent"] = f.Agent
	}
	if f.Role != "" {
		out["role"] = f.Role
	}
	if f.ModelType != "" {
		out["model-type"] = f.ModelType
	}
	if len(f.Tags) > 0 {
		out["tag"] = strings.Join(f.Tags, ",")
	}
	if f.CardVersion != "" {
		out["card-version"] = f.CardVersion
	}
	return out
}

func (f Filter) matches(o local.Observation) bool {
	if !f.Since.IsZero() && o.Time.Before(f.Since) {
		return false
	}
	if !f.AsOf.IsZero() && o.Time.After(f.AsOf) {
		return false
	}
	if f.Repo != "" && o.Repo != f.Repo {
		return false
	}
	if f.Model != "" && o.Model != f.Model {
		return false
	}
	if f.Provider != "" && o.Provider != f.Provider {
		return false
	}
	if f.Agent != "" && o.Agent != f.Agent {
		return false
	}
	if f.Role != "" && groupKey(o, "role") != f.Role {
		return false
	}
	if f.ModelType != "" && quota.ClassifyModelType(o.Model) != f.ModelType {
		return false
	}
	return true
}

// groupKey resolves the group-by dimension. Transcript observations carry
// no coordinator/worker role, so role always buckets as "unassigned"
// rather than inventing attribution. Model-type reuses the shared
// quota.ClassifyModelType classifier (quota tests stay green; no fork).
func groupKey(o local.Observation, dim string) string {
	switch dim {
	case "repo":
		if o.Repo == "" {
			return "unknown"
		}
		return o.Repo
	case "model":
		if o.Model == "" {
			return "unknown"
		}
		return o.Model
	case "provider":
		if o.Provider == "" {
			return "unknown"
		}
		return o.Provider
	case "agent":
		if o.Agent == "" {
			return "unknown"
		}
		return o.Agent
	case "role":
		return "unassigned"
	case "model-type":
		return quota.ClassifyModelType(o.Model)
	}
	return "unknown"
}

func accumulate(f *report.Field, v *int64) {
	if v == nil {
		f.Unavailable++
		return
	}
	if f.Value == nil {
		f.Value = new(int64)
	}
	*f.Value += *v
	f.Units++
}

// TokenTotals mirrors report.Field per token stream so unavailable-vs-zero
// survives aggregation: a nil Value with Unavailable > 0 means unknown,
// a non-nil Value of 0 means observed zero.
type TokenTotals struct {
	Input      report.Field `json:"input"`
	Output     report.Field `json:"output"`
	CacheRead  report.Field `json:"cache_read"`
	CacheWrite report.Field `json:"cache_write"`
	Reasoning  report.Field `json:"reasoning"`
	Total      report.Field `json:"total"`
}

func (t *TokenTotals) add(o local.Observation) {
	accumulate(&t.Input, o.Tokens.Input.Value)
	accumulate(&t.Output, o.Tokens.Output.Value)
	accumulate(&t.CacheRead, o.Tokens.CacheRead.Value)
	accumulate(&t.CacheWrite, o.Tokens.CacheWrite.Value)
	accumulate(&t.Reasoning, o.Tokens.Reasoning.Value)
	accumulate(&t.Total, o.Tokens.Total.Value)
}

func (t TokenTotals) grandTotal() int64 {
	if t.Total.Value == nil {
		return 0
	}
	return *t.Total.Value
}

// CostTotal is one bucket's priced dollar. `usd` is the canonical blended
// component (internal/pricing), with the additive actual/shadow beside it
// and a named null reason when a contributing row is unknown. Nothing
// unavailable becomes 0: an unpriced bucket is null with its reason.
type CostTotal struct {
	USD         *float64              `json:"usd"`
	ActualUSD   *float64              `json:"actual_usd"`
	ShadowUSD   *float64              `json:"shadow_usd"`
	NullReason  string                `json:"null_reason,omitempty"`
	Grain       string                `json:"grain,omitempty"`
	ByGrain     map[string]*CostTotal `json:"by_grain,omitempty"`
	Units       int                   `json:"units"`
	Unavailable int                   `json:"unavailable"`

	actualSum, shadowSum     float64
	actualKnown, shadowKnown bool
	actualBad, shadowBad     string
	poisoned                 bool
	byGrain                  map[string]*CostTotal
}

// add prices one observation through the one implementation and accumulates
// the disjoint components per grain. Observations from distinct grains are
// never pooled into one dollar total.
func (c *CostTotal) add(o local.Observation, card *pricing.Card, subs []pricing.Subscription) {
	g := o.Grain
	if g == "" {
		g = "transcript"
	}
	if c.byGrain == nil {
		c.byGrain = map[string]*CostTotal{}
	}
	gc := c.byGrain[g]
	if gc == nil {
		gc = &CostTotal{Grain: g}
		c.byGrain[g] = gc
	}
	gc.addSingle(o, card, subs)
	c.addSingle(o, card, subs)
}

func (c *CostTotal) addSingle(o local.Observation, card *pricing.Card, subs []pricing.Subscription) {
	mix := derive.MixOf(o)
	cost := pricing.Price(mix, card, subs)
	switch mix.Regime {
	case pricing.RegimeMetered, pricing.RegimeMarketplace:
		if cost.Actual == nil {
			c.Unavailable++
			if c.actualBad == "" {
				c.actualBad = cost.ActualNull
			}
			break
		}
		c.actualSum += *cost.Actual
		c.actualKnown = true
		c.Units++
	case pricing.RegimeSubscription:
		if cost.Shadow == nil {
			c.Unavailable++
			if c.shadowBad == "" {
				c.shadowBad = cost.ShadowNull
			}
			break
		}
		c.shadowSum += *cost.Shadow
		c.shadowKnown = true
		c.Units++
	default:
		c.Unavailable++
		c.poisoned = true
	}
	c.finish()
}

// finish recomputes the exposed pointers from the accumulators.
func (c *CostTotal) finish() {
	if len(c.byGrain) > 1 {
		c.Grain = "mixed_grains_not_pooled"
		c.ByGrain = c.byGrain
		c.ActualUSD = nil
		c.ShadowUSD = nil
		c.USD = nil
		c.NullReason = "mixed_grains_not_pooled"
		return
	}
	if len(c.byGrain) == 1 {
		for g := range c.byGrain {
			c.Grain = g
		}
		c.ByGrain = nil
	}
	c.ActualUSD, c.ShadowUSD = nil, nil
	if c.actualKnown {
		c.ActualUSD = new(float64)
		*c.ActualUSD = c.actualSum
	}
	if c.shadowKnown {
		c.ShadowUSD = new(float64)
		*c.ShadowUSD = c.shadowSum
	}
	c.USD, c.NullReason = nil, ""
	switch {
	case c.poisoned:
		c.NullReason = pricing.ReasonRegimeUnknown
	case c.actualBad != "":
		c.NullReason = c.actualBad
	case c.shadowBad != "":
		c.NullReason = c.shadowBad
	case c.ActualUSD != nil || c.ShadowUSD != nil:
		sum := 0.0
		if c.ActualUSD != nil {
			sum += *c.ActualUSD
		}
		if c.ShadowUSD != nil {
			sum += *c.ShadowUSD
		}
		c.USD = new(float64)
		*c.USD = sum
	}
}

// caveats attaches the honest-numbers block (design P9) to every output.
func caveats(res local.Result, units, excluded int) []string {
	return []string{
		fmt.Sprintf("coverage: %d additive units, %d excluded conflict views, %d duplicates, %d conflicted identities", units, excluded, res.Duplicates, len(conflicted(res))),
		fmt.Sprintf("nonadditive SDK request evidence excluded from additive totals: %d views (cross-check only)", len(res.SDKObservations)),
		fmt.Sprintf("OpenRouter Era 1 (before %s) and Era 2 samples are never mixed in one rate claim; this output makes no per-provider rate claim", EraSplitBoundary),
		`role grouping: transcript observations carry no coordinator/worker role and bucket as "unassigned"`,
	}
}

func conflicted(res local.Result) map[string]bool {
	out := map[string]bool{}
	for _, o := range res.Observations {
		if o.Disposition == "ambiguous_identity" && o.IdentityKey != "" {
			out[o.IdentityKey] = true
		}
	}
	return out
}

// additive returns matched observations in insertion order.
func additive(res local.Result, f Filter) ([]local.Observation, int) {
	obs := []local.Observation{}
	excluded := 0
	for _, o := range res.Observations {
		if !f.matches(o) {
			continue
		}
		if o.Disposition == "ambiguous_identity" {
			excluded++
			continue
		}
		obs = append(obs, o)
	}
	return obs, excluded
}

func bucketBounds(ts time.Time, granularity string) (period, start, end string) {
	t := ts.UTC()
	switch granularity {
	case "month":
		s := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		return s.Format("2006-01"), s.Format(time.RFC3339), s.AddDate(0, 1, 0).Format(time.RFC3339)
	case "hour":
		s := t.Truncate(time.Hour)
		return s.Format("2006-01-02 15:00"), s.Format(time.RFC3339), s.Add(time.Hour).Format(time.RFC3339)
	case "minute":
		s := t.Truncate(time.Minute)
		return s.Format("2006-01-02 15:04"), s.Format(time.RFC3339), s.Add(time.Minute).Format(time.RFC3339)
	default: // day
		s := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return s.Format("2006-01-02"), s.Format(time.RFC3339), s.Add(24 * time.Hour).Format(time.RFC3339)
	}
}

// GroupRow is one dimension row inside a bucket. SubGroups is present
// only on a two-level (ThenBy) breakdown: each subgroup carries the
// second dimension's key, so a parent row plus a subgroup row together
// carry both keys. Omitted (omitempty) for single-dimension results.
type GroupRow struct {
	Key       string      `json:"key"`
	Units     int         `json:"units"`
	Tokens    TokenTotals `json:"tokens"`
	Cost      CostTotal   `json:"cost"`
	SubGroups []GroupRow  `json:"subgroups,omitempty"`
}

// Bucket is one period cell with its dimension split.
type Bucket struct {
	Period string      `json:"period"`
	Start  string      `json:"start"`
	End    string      `json:"end"`
	Units  int         `json:"units"`
	Tokens TokenTotals `json:"tokens"`
	Cost   CostTotal   `json:"cost"`
	Groups []GroupRow  `json:"groups"`
}

// Breakdown is the W1/W2/W3 CLI+web contract: period table (W1) with a
// per-bucket dimension split (W2); --repo filtering narrows to detail (W3).
type Breakdown struct {
	SchemaVersion         int               `json:"schema_version"`
	Granularity           string            `json:"granularity"`
	GroupBy               string            `json:"group_by"`
	ThenBy                string            `json:"then_by,omitempty"`
	Filters               map[string]string `json:"filters"`
	Buckets               []Bucket          `json:"buckets"`
	Units                 int               `json:"units"`
	ExcludedConflictViews int               `json:"excluded_conflict_views"`
	SDKViewsExcluded      int               `json:"sdk_views_excluded"`
	Caveats               []string          `json:"caveats"`
}

func sortGroupRows(rows []GroupRow) {
	sort.Slice(rows, func(i, j int) bool {
		ti, tj := rows[i].Tokens.grandTotal(), rows[j].Tokens.grandTotal()
		if ti != tj {
			return ti > tj
		}
		return rows[i].Key < rows[j].Key
	})
}

// BuildBreakdown computes buckets and dimension rows from res.
func BuildBreakdown(res local.Result, f Filter) (Breakdown, error) {
	if err := f.Validate(); err != nil {
		return Breakdown{}, err
	}
	card, err := pricing.ResolveCard(f.CardVersion)
	if err != nil {
		return Breakdown{}, err
	}
	obs, excluded := additive(res, f)
	type groupAccum struct {
		row  *GroupRow
		subs map[string]*GroupRow
	}
	type accum struct {
		period, start, end string
		units              int
		tokens             TokenTotals
		cost               CostTotal
		groups             map[string]*groupAccum
	}
	buckets := map[string]*accum{}
	order := []string{}
	for _, o := range obs {
		p, s, e := bucketBounds(o.Time, f.Granularity)
		b := buckets[p]
		if b == nil {
			b = &accum{period: p, start: s, end: e, groups: map[string]*groupAccum{}}
			buckets[p] = b
			order = append(order, p)
		}
		b.units++
		b.tokens.add(o)
		b.cost.add(o, &card, f.Subscriptions)
		k := groupKey(o, f.GroupBy)
		ga := b.groups[k]
		if ga == nil {
			ga = &groupAccum{row: &GroupRow{Key: k}, subs: map[string]*GroupRow{}}
			b.groups[k] = ga
		}
		g := ga.row
		g.Units++
		g.Tokens.add(o)
		g.Cost.add(o, &card, f.Subscriptions)
		if f.ThenBy != "" {
			sk := groupKey(o, f.ThenBy)
			sg := ga.subs[sk]
			if sg == nil {
				sg = &GroupRow{Key: sk}
				ga.subs[sk] = sg
			}
			sg.Units++
			sg.Tokens.add(o)
			sg.Cost.add(o, &card, f.Subscriptions)
		}
	}
	sort.Strings(order)
	out := Breakdown{
		SchemaVersion:         SchemaVersion,
		Granularity:           f.Granularity,
		GroupBy:               f.GroupBy,
		ThenBy:                f.ThenBy,
		Filters:               f.FiltersEcho(),
		Buckets:               []Bucket{},
		Units:                 len(obs),
		ExcludedConflictViews: excluded,
		SDKViewsExcluded:      len(res.SDKObservations),
	}
	for _, p := range order {
		b := buckets[p]
		groups := make([]GroupRow, 0, len(b.groups))
		for _, ga := range b.groups {
			row := *ga.row
			if f.ThenBy != "" {
				subs := make([]GroupRow, 0, len(ga.subs))
				for _, sg := range ga.subs {
					subs = append(subs, *sg)
				}
				sortGroupRows(subs)
				row.SubGroups = subs
			}
			groups = append(groups, row)
		}
		sortGroupRows(groups)
		out.Buckets = append(out.Buckets, Bucket{
			Period: b.period, Start: b.start, End: b.end,
			Units: b.units, Tokens: b.tokens, Cost: b.cost, Groups: groups,
		})
	}
	out.Caveats = caveats(res, len(obs), excluded)
	return out, nil
}

// Driver ranks one repo or model by additive total tokens.
type Driver struct {
	Key         string   `json:"key"`
	Units       int      `json:"units"`
	TotalTokens *int64   `json:"total_tokens"`
	SharePct    *float64 `json:"share_pct"`
}

// MixPoint is one bucket's top-dimension shares.
type MixPoint struct {
	Period string             `json:"period"`
	Shares map[string]float64 `json:"shares"`
}

// AnomalyDay flags a day whose additive total is at least twice the
// trailing median of up to 7 prior known days (minimum 3 priors).
type AnomalyDay struct {
	Day            string  `json:"day"`
	TotalTokens    int64   `json:"total_tokens"`
	TrailingMedian int64   `json:"trailing_median"`
	Ratio          float64 `json:"ratio"`
}

// ExpensiveSession ranks session groups by additive total tokens. Refs
// are rank ordinals ("session-N"): raw session identities are internal
// matching keys and are never serialized.
type ExpensiveSession struct {
	Ref         string   `json:"ref"`
	Repo        string   `json:"repo"`
	Models      []string `json:"models"`
	Units       int      `json:"units"`
	TotalTokens int64    `json:"total_tokens"`
	CostUSD     *float64 `json:"cost_usd"`
}

// Insights is the W4 contract: five analyses, each with caveats inline.
type Insights struct {
	SchemaVersion         int                `json:"schema_version"`
	GroupBy               string             `json:"group_by"`
	Filters               map[string]string  `json:"filters"`
	TopRepos              []Driver           `json:"top_repos"`
	TopModels             []Driver           `json:"top_models"`
	ModelMix              []MixPoint         `json:"model_mix"`
	ProviderMix           []MixPoint         `json:"provider_mix"`
	AnomalyDays           []AnomalyDay       `json:"anomaly_days"`
	ExpensiveSessions     []ExpensiveSession `json:"expensive_sessions"`
	Units                 int                `json:"units"`
	ExcludedConflictViews int                `json:"excluded_conflict_views"`
	SDKViewsExcluded      int                `json:"sdk_views_excluded"`
	Caveats               []string           `json:"caveats"`
}

func drivers(obs []local.Observation, dim string, grand int64) []Driver {
	type acc struct {
		units int
		total int64
		known bool
	}
	m := map[string]*acc{}
	for _, o := range obs {
		k := groupKey(o, dim)
		a := m[k]
		if a == nil {
			a = &acc{}
			m[k] = a
		}
		a.units++
		if o.Tokens.Total.Value != nil {
			a.total += *o.Tokens.Total.Value
			a.known = true
		}
	}
	out := []Driver{}
	for k, a := range m {
		d := Driver{Key: k, Units: a.units}
		if a.known {
			v := a.total
			d.TotalTokens = &v
			if grand > 0 {
				s := float64(a.total) / float64(grand) * 100.0
				d.SharePct = &s
			}
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := int64(-1), int64(-1)
		if out[i].TotalTokens != nil {
			ti = *out[i].TotalTokens
		}
		if out[j].TotalTokens != nil {
			tj = *out[j].TotalTokens
		}
		if ti != tj {
			return ti > tj
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

func median(vals []int64) int64 {
	cp := append([]int64{}, vals...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return cp[(len(cp)-1)/2]
}

// BuildInsights computes the five W4 analyses from res.
func BuildInsights(res local.Result, f Filter) (Insights, error) {
	if err := f.Validate(); err != nil {
		return Insights{}, err
	}
	if f.ThenBy != "" {
		return Insights{}, fmt.Errorf("then-by %q is only supported for breakdown, not insights", f.ThenBy)
	}
	obs, excluded := additive(res, f)
	out := Insights{
		SchemaVersion:         SchemaVersion,
		GroupBy:               f.GroupBy,
		Filters:               f.FiltersEcho(),
		TopRepos:              []Driver{},
		TopModels:             []Driver{},
		ModelMix:              []MixPoint{},
		ProviderMix:           []MixPoint{},
		AnomalyDays:           []AnomalyDay{},
		ExpensiveSessions:     []ExpensiveSession{},
		Units:                 len(obs),
		ExcludedConflictViews: excluded,
		SDKViewsExcluded:      len(res.SDKObservations),
	}
	var grand int64
	for _, o := range obs {
		if o.Tokens.Total.Value != nil {
			grand += *o.Tokens.Total.Value
		}
	}
	out.TopRepos = drivers(obs, "repo", grand)
	out.TopModels = drivers(obs, "model", grand)

	dayTotals := map[string]int64{}
	dayKnown := map[string]bool{}
	dayOrder := []string{}
	seen := map[string]bool{}
	for _, o := range obs {
		d := o.Time.UTC().Format("2006-01-02")
		if !seen[d] {
			seen[d] = true
			dayOrder = append(dayOrder, d)
		}
		if o.Tokens.Total.Value != nil {
			dayTotals[d] += *o.Tokens.Total.Value
			dayKnown[d] = true
		}
	}
	sort.Strings(dayOrder)
	for i, d := range dayOrder {
		if !dayKnown[d] {
			continue
		}
		var priors []int64
		for j := i - 1; j >= 0 && len(priors) < 7; j-- {
			if dayKnown[dayOrder[j]] {
				priors = append(priors, dayTotals[dayOrder[j]])
			}
		}
		if len(priors) < 3 {
			continue
		}
		m := median(priors)
		if m > 0 && float64(dayTotals[d]) >= 2*float64(m) {
			out.AnomalyDays = append(out.AnomalyDays, AnomalyDay{
				Day:            d,
				TotalTokens:    dayTotals[d],
				TrailingMedian: m,
				Ratio:          float64(dayTotals[d]) / float64(m),
			})
		}
	}

	type sess struct {
		repo   string
		models map[string]bool
		units  int
		total  int64
		known  bool
		cost   float64
		costOK bool
	}
	sm := map[string]*sess{}
	for _, o := range obs {
		if o.Session == "" {
			continue
		}
		s := sm[o.Session]
		if s == nil {
			s = &sess{models: map[string]bool{}}
			sm[o.Session] = s
		}
		if s.repo == "" {
			s.repo = o.Repo
		}
		if o.Model != "" {
			s.models[o.Model] = true
		}
		s.units++
		if o.Tokens.Total.Value != nil {
			s.total += *o.Tokens.Total.Value
			s.known = true
		}
		if o.ActualUSD != nil {
			if v, err := strconv.ParseFloat(*o.ActualUSD, 64); err == nil {
				s.cost += v
				s.costOK = true
			}
		}
	}
	type ranked struct {
		repo   string
		models []string
		units  int
		total  int64
		cost   *float64
	}
	var rank []ranked
	for _, s := range sm {
		if !s.known {
			continue
		}
		ms := []string{}
		for m := range s.models {
			ms = append(ms, m)
		}
		sort.Strings(ms)
		if len(ms) > 3 {
			ms = ms[:3]
		}
		r := ranked{repo: s.repo, models: ms, units: s.units, total: s.total}
		if s.costOK {
			v := s.cost
			r.cost = &v
		}
		rank = append(rank, r)
	}
	sort.Slice(rank, func(i, j int) bool {
		if rank[i].total != rank[j].total {
			return rank[i].total > rank[j].total
		}
		if rank[i].repo != rank[j].repo {
			return rank[i].repo < rank[j].repo
		}
		return len(rank[i].models) > 0 && len(rank[j].models) > 0 && rank[i].models[0] < rank[j].models[0]
	})
	if len(rank) > 5 {
		rank = rank[:5]
	}
	for i, r := range rank {
		out.ExpensiveSessions = append(out.ExpensiveSessions, ExpensiveSession{
			Ref:         fmt.Sprintf("session-%d", i+1),
			Repo:        r.repo,
			Models:      r.models,
			Units:       r.units,
			TotalTokens: r.total,
			CostUSD:     r.cost,
		})
	}

	mix := func(dim string) []MixPoint {
		bm, err := BuildBreakdown(res, Filter{
			Since: f.Since, AsOf: f.AsOf, Repo: f.Repo, Model: f.Model,
			Provider: f.Provider, Agent: f.Agent,
			Granularity: f.Granularity, GroupBy: dim,
		})
		if err != nil {
			return []MixPoint{}
		}
		pts := []MixPoint{}
		for _, b := range bm.Buckets {
			var tot int64
			for _, g := range b.Groups {
				if g.Tokens.Total.Value != nil {
					tot += *g.Tokens.Total.Value
				}
			}
			if tot <= 0 {
				continue
			}
			top := append([]GroupRow{}, b.Groups...)
			sort.Slice(top, func(i, j int) bool { return top[i].Tokens.grandTotal() > top[j].Tokens.grandTotal() })
			if len(top) > 3 {
				top = top[:3]
			}
			sh := map[string]float64{}
			for _, g := range top {
				sh[g.Key] = float64(g.Tokens.grandTotal()) / float64(tot) * 100.0
			}
			pts = append(pts, MixPoint{Period: b.Period, Shares: sh})
		}
		return pts
	}
	out.ModelMix = mix("model")
	out.ProviderMix = mix("provider")

	out.Caveats = caveats(res, len(obs), excluded)
	return out, nil
}
