package derive

import (
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// Filter is the resolved window and dimensions a derivation covers.
// The URL grammar that produces it lives in internal/uistate; tag windows
// are resolved before the derivation, so this package never reads a tag store.
type Filter struct {
	Since, AsOf                 time.Time
	Projects, Models, Providers []string
	// TagSince/TagUntil are the resolved tag-union bounds (tags.Window over
	// the request's slugs, resolved by the caller). Zero means no tag scope.
	// Every bucketed pass carries the same bounds, so a tagged prior cannot
	// leak into an untagged median.
	TagSince, TagUntil time.Time
	// Breakdown / insights / speed / performance dimensions:
	Agent     string
	Role      string
	ModelType string
	// Tags is echoed in FiltersEcho only; Filter.matches does not evaluate tag
	// slugs directly and relies on callers resolving them into TagSince/TagUntil
	// (or Since/AsOf) before invoking derive.
	Tags          []string
	CardVersion   string
	Subscriptions []pricing.Subscription
	Granularity   string // month|day|hour|minute
	GroupBy       string // repo|model|provider|agent|role|model-type
	ThenBy        string // optional second dimension, same values, must differ from GroupBy
	Grain         string // sdk|sdk_stream_invocation|sdk_assistant_message|tokstats|legacy_tokrate|core|or-upstream|all|""
}

func (f Filter) matches(o local.Observation) bool {
	if !f.Since.IsZero() && o.Time.Before(f.Since) {
		return false
	}
	if !f.AsOf.IsZero() && o.Time.After(f.AsOf) {
		return false
	}
	if !f.TagSince.IsZero() && o.Time.Before(f.TagSince) {
		return false
	}
	if !f.TagUntil.IsZero() && o.Time.After(f.TagUntil) {
		return false
	}
	if len(f.Projects) > 0 && !contains(f.Projects, o.Repo) {
		return false
	}
	if len(f.Models) > 0 && !contains(f.Models, o.Model) {
		return false
	}
	if len(f.Providers) > 0 && !contains(f.Providers, o.Provider) {
		return false
	}
	if f.Agent != "" && o.Agent != f.Agent {
		return false
	}
	if f.Role != "" && groupKey(o, "role") != f.Role {
		return false
	}
	if f.ModelType != "" && pricing.ClassifyModelType(o.Model) != f.ModelType {
		return false
	}
	return true
}

func contains(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

// GrainRollup is one evidence grain's priced totals.
type GrainRollup struct {
	Grain string `json:"grain"`
	pricing.Totals
	Matched int `json:"matched"`
}

// PriceRollup is the R0 Derive function: the one place a window's dollars
// are computed, called by both the CLI and the web handlers (they may parse
// and serialize; they may not compute). It prices every matched row through
// pricing.Price and sums the disjoint components, naming the card and the
// subscription model that produced them.
type Rollup struct {
	pricing.Totals
	Matched                  int           `json:"matched"`
	Grain                    string        `json:"grain"`
	ByGrain                  []GrainRollup `json:"by_grain,omitempty"`
	AsOf                     time.Time     `json:"as_of"`
	CardVersion              string        `json:"rate_card_version,omitempty"`
	SubscriptionModelVersion string        `json:"subscription_model_version"`
}

// additiveRows is the one additive-evidence predicate: a row is priced when
// the filter matches it and it is not an ambiguous-identity view. Every
// priced pass reads it, so no derivation restates the exclusion rule.
func additiveRows(res local.Result, f Filter) []local.Observation {
	out := make([]local.Observation, 0, len(res.Observations))
	for _, o := range res.Observations {
		if !f.matches(o) || o.Disposition == "ambiguous_identity" {
			continue
		}
		out = append(out, o)
	}
	return out
}

// PriceRollup prices the additive observations in a filter's window.
// Ambiguous-identity views are excluded, exactly as the token totals
// exclude them: one number, one evidence rule. Observations from distinct
// grains are never pooled into one dollar total.
func PriceRollup(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) Rollup {
	out := Rollup{
		AsOf:                     f.AsOf,
		SubscriptionModelVersion: pricing.SubscriptionModelVersion,
	}
	if card != nil {
		out.CardVersion = card.Version
	}
	rows := additiveRows(res, f)
	byGrain := map[string][]pricing.Mix{}
	for _, o := range rows {
		byGrain[o.Grain] = append(byGrain[o.Grain], MixOf(o))
	}
	grains := make([]string, 0, len(byGrain))
	for g := range byGrain {
		grains = append(grains, g)
	}
	sort.Strings(grains)
	for _, g := range grains {
		mixes := byGrain[g]
		out.ByGrain = append(out.ByGrain, GrainRollup{
			Grain:   g,
			Totals:  pricing.Rollup(mixes, card, subs),
			Matched: len(mixes),
		})
	}
	switch len(out.ByGrain) {
	case 0:
		out.Totals = pricing.Rollup(nil, card, subs)
	case 1:
		out.Grain = out.ByGrain[0].Grain
		out.Totals = out.ByGrain[0].Totals
		out.Matched = out.ByGrain[0].Matched
	default:
		out.Grain = "mixed_grains_not_pooled"
		out.Matched = len(rows)
		out.Totals = pricing.Totals{
			Cost: pricing.Cost{
				ActualNull: "mixed_grains_not_pooled",
				ShadowNull: "mixed_grains_not_pooled",
				Unknown:    []string{"mixed_grains_not_pooled"},
			},
		}
	}
	return out
}

// rowsHaveMixedGrains reports whether rows span more than one observation grain.
func rowsHaveMixedGrains(rows []local.Observation) bool {
	if len(rows) < 2 {
		return false
	}
	first := rows[0].Grain
	for _, o := range rows[1:] {
		if o.Grain != first {
			return true
		}
	}
	return false
}

// rollupObservations prices additive observations through pricing.Rollup while
// refusing to pool distinct grains. When rows span more than one grain, it
// returns mixed_grains_not_pooled with nil dollar totals.
func rollupObservations(rows []local.Observation, card *pricing.Card, subs []pricing.Subscription) pricing.Totals {
	if len(rows) == 0 {
		return pricing.Rollup(nil, card, subs)
	}
	if rowsHaveMixedGrains(rows) {
		return pricing.Totals{
			Cost: pricing.Cost{
				ActualNull: "mixed_grains_not_pooled",
				ShadowNull: "mixed_grains_not_pooled",
				Unknown:    []string{"mixed_grains_not_pooled"},
			},
		}
	}
	mixes := make([]pricing.Mix, 0, len(rows))
	for _, o := range rows {
		mixes = append(mixes, MixOf(o))
	}
	return pricing.Rollup(mixes, card, subs)
}

// MixOf turns one observation into its pricing input. Regime is classified
// here and nowhere else; the provider is the route a subscription is
// configured under.
func MixOf(o local.Observation) pricing.Mix {
	return pricing.Mix{
		Regime:      pricing.RegimeOf(o.Provider, o.Model),
		Route:       o.Provider,
		Model:       o.Model,
		Input:       o.Tokens.Input.Value,
		Output:      o.Tokens.Output.Value,
		CacheRead:   o.Tokens.CacheRead.Value,
		ReportedUSD: reportedUSD(o.ActualUSD),
	}
}

// reportedUSD parses a provider-reported dollar string; an unparseable one
// is no bill, never zero.
func reportedUSD(raw *string) *float64 {
	if raw == nil {
		return nil
	}
	v, err := strconv.ParseFloat(*raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}
