package derive

import (
	"fmt"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// Cache is catalog entries 6, 7 and 8 for one window: the one payload
// `GET /api/v1/cache` and `tokenbadger cache` both serialize. Neither
// consumer computes, and no widget restates the denominator.
//
// One additive pass: the assembler filters once and hands the same rows to
// every sub-function, so no bucket and no ranking sees a different
// population.
func Cache(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, in CacheInputs) CachePayload {
	rows := additiveRows(res, f)
	trend := cacheTrendOf(rows, f)
	flapping := CacheFlapping(rows, f, in)
	flapping.FailoverTraps = mergeSDKFailoverTraps(flapping.FailoverTraps, res.SDKObservations, f)
	if len(in.TagSlugs) > 1 {
		// Differently-tagged regimes are never blended (PA-6): no single
		// window rate, one aggregate per named tag instead.
		trend.Window = CacheHitRate{
			Denominator: CacheDenominator, Units: trend.Window.Units,
			UnitsUnavailable: trend.Window.UnitsUnavailable, NullReason: CacheNullMultiTag,
		}
		for _, slug := range in.TagSlugs {
			for _, tag := range in.Tags {
				if tag.Slug == slug {
					trend.PerTag = append(trend.PerTag, tagAggregate(rows, f, tag))
					break
				}
			}
		}
	}
	trend.Bands = CacheBands(in.Tags, f)
	return CachePayload{
		CacheTrendPayload:      trend,
		Savings:                CacheSavings(rows, card, subs),
		Flapping:               flapping,
		CompactionPrefixBreaks: detectCompactionPrefixBreaks(rows, f, in.TagSlugs),
		Sources:                panelSources(in.Sources),
		matched:                len(rows),
	}
}

// CacheBands is the trend's shaded tag ranges: one band per current tag
// record, clipped to the window and sorted by slug so the layout is
// deterministic. A record whose clipped range is empty produces no band, and
// overlapping tags stay overlapping regions — a merge would be the blended
// regime the invariants forbid.
func CacheBands(tags []TagRef, f Filter) []TagBand {
	out := make([]TagBand, 0, len(tags))
	for _, tag := range tags {
		since := tag.Since
		if since.IsZero() || (!f.Since.IsZero() && f.Since.After(since)) {
			since = f.Since
		}
		until := tag.Until
		if !f.AsOf.IsZero() && (until == nil || f.AsOf.Before(*until)) {
			bound := f.AsOf
			until = &bound
		}
		if !since.IsZero() && until != nil && !since.Before(*until) {
			continue
		}
		band := TagBand{Slug: tag.Slug, Label: tag.Label}
		if !since.IsZero() {
			band.Since = since.UTC().Format(time.RFC3339)
		}
		if until != nil {
			band.Until = until.UTC().Format(time.RFC3339)
		}
		out = append(out, band)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// CacheInputs carries what local.Result does not hold. The caller maps the
// generations log, the tag store and the panel sources into these typed
// values, so this package never reads a file, a store or a report.
type CacheInputs struct {
	Flapping          FlappingStats            // provider.AnalyzeSwitching over the window-filtered generations
	FlappingByTag     map[string]FlappingStats // one per requested slug, for the multi-tag answer
	Generations       []GenerationDay          // provider.ReadGenerationsLog, mapped by the caller (R2's type)
	Tags              []TagRef                 // tags.Current, mapped by the caller (R2's type)
	TagSlugs          []string                 // the requested tag scope, for per-tag aggregates and links
	Sources           map[string]PanelSource   // per-panel CLI/endpoint pairs, built by the caller
	Upstream          bool                     // a generations log was readable
	GenerationsNewest *time.Time               // the log's newest day, for the freshness strip
}

// FlappingStats is provider.SwitchingStats' fields Cache reads, mapped by the
// caller. Adherence and provider share belong to Models (R3) and are not
// carried: a second reader of the same log would be a second derivation.
type FlappingStats struct {
	Sessions, SessionsMulti, Switches      int64
	SwitchesPerSession                     float64
	EmptySessionCount, DayPrecisionRecords int64
	Caveat                                 string
}

// CachePayload is the wire shape. Each field has exactly one producer.
type CachePayload struct {
	CacheTrendPayload
	Savings                SavingsPayload               `json:"savings"`
	Flapping               FlappingPayload              `json:"flapping"`
	CompactionPrefixBreaks []CompactionPrefixBreakEvent `json:"compaction_prefix_breaks"`
	Sources                map[string]PanelSource       `json:"sources"`

	matched int
}

// MatchedRows is the number of additive observations the window examined.
func (p CachePayload) MatchedRows() int { return p.matched }

// ---------------------------------------------------------------------------
// Catalog 7: savings

// ShadowNullNoCacheRate names why the subscription figure is null: the
// shipped capacity model prices cached and uncached tokens alike, so there is
// no cache delta to report (PA-2).
const ShadowNullNoCacheRate = "capacity_model_has_no_cache_rate"

// SavingsNullNoMeteredRows names a savings figure with no row to price.
const SavingsNullNoMeteredRows = "no_metered_rows_with_known_cache"

// SavingsPayload is catalog entry 7: cached tokens × (uncached − cached rate)
// at the pinned card. The two figures are always labeled separately; unknown
// is null with a reason, never $0.
type SavingsPayload struct {
	ActualUSD                 *float64 `json:"savings_actual_usd"`
	ShadowUSD                 *float64 `json:"savings_shadow_usd"`
	ActualNullReason          string   `json:"actual_null_reason,omitempty"`
	ShadowNullReason          string   `json:"shadow_null_reason,omitempty"`
	RateCardVersion           string   `json:"rate_card_version"`
	UncachedRatePerM          *float64 `json:"uncached_rate_per_m"`
	CachedRatePerM            *float64 `json:"cached_rate_per_m"`
	CachedTokens              int64    `json:"cached_tokens"`
	ExcludedModels            []string `json:"excluded_models"`
	ExcludedCachedTokens      int64    `json:"excluded_cached_tokens"`
	ExcludedReportedRows      int      `json:"excluded_reported_rows"`
	ExcludedTokenUnknownRows  int      `json:"excluded_token_unknown_rows"`
	ExcludedRegimeUnknownRows int      `json:"excluded_regime_unknown_rows"`
	SubscriptionRows          int      `json:"subscription_rows"`
	Caption                   string   `json:"caption"`

	matched int
}

// MatchedRows is the number of additive rows the savings figure examined.
func (p SavingsPayload) MatchedRows() int { return p.matched }

// CacheSavings is catalog entry 7. A reported bill already reflects caching
// and cannot be split into a cache delta, so it is excluded and counted
// (PA-7); a model whose regime has no rate is excluded, named and counted;
// subscription tokens are never repriced with the card (PA-2).
func CacheSavings(rows []local.Observation, card *pricing.Card, subs []pricing.Subscription) SavingsPayload {
	out := SavingsPayload{
		ExcludedModels: []string{}, RateCardVersion: "", matched: len(rows),
	}
	if card != nil {
		out.RateCardVersion = card.Version
		uncached, cached := card.InputPerM, card.CacheReadPerM
		out.UncachedRatePerM, out.CachedRatePerM = &uncached, &cached
	}
	if rowsHaveMixedGrains(rows) {
		out.ActualNullReason = "mixed_grains_not_pooled"
		out.ShadowNullReason = "mixed_grains_not_pooled"
		return out
	}
	excluded := map[string]bool{}
	actual := 0.0
	included := 0
	for _, o := range rows {
		cachedTokens := o.Tokens.CacheRead.Value
		mix := MixOf(o)
		price := pricing.Price(mix, card, subs)
		switch mix.Regime {
		case pricing.RegimeMetered, pricing.RegimeMarketplace:
			if price.ActualBasis == pricing.BasisReported {
				out.ExcludedReportedRows++
				continue
			}
			if cachedTokens == nil {
				out.ExcludedTokenUnknownRows++
				continue
			}
			if card == nil || price.ActualNull == pricing.ReasonRateUnknown ||
				price.ActualNull == pricing.ReasonRegimeUnknown {
				excluded[o.Model] = true
				out.ExcludedCachedTokens += *cachedTokens
				continue
			}
			actual += float64(*cachedTokens) * (card.InputPerM - card.CacheReadPerM) / 1e6
			out.CachedTokens += *cachedTokens
			included++
		case pricing.RegimeSubscription:
			// The capacity model has no cache rate: nothing to price, and
			// the card is never applied to subscription-covered tokens.
			out.SubscriptionRows++
		default:
			// An unclassifiable regime is a rate unknown: excluded, named
			// and counted, never $0. The count does not depend on the row's
			// cached tokens being known — otherwise such a row leaves no
			// trace and the dispositions stop adding up to matched.
			out.ExcludedRegimeUnknownRows++
			if o.Model != "" {
				excluded[o.Model] = true
			}
			if cachedTokens != nil {
				out.ExcludedCachedTokens += *cachedTokens
			}
		}
	}
	for model := range excluded {
		out.ExcludedModels = append(out.ExcludedModels, model)
	}
	sort.Strings(out.ExcludedModels)
	if included > 0 {
		out.ActualUSD = &actual
	} else {
		out.ActualNullReason = SavingsNullNoMeteredRows
	}
	out.ShadowNullReason = ShadowNullNoCacheRate
	out.Caption = savingsCaption(out, included)
	return out
}

func savingsCaption(s SavingsPayload, included int) string {
	card := s.RateCardVersion
	if card == "" {
		card = "no card"
	}
	return fmt.Sprintf(
		"card %s: $%s uncached / $%s cached per Mtok over %d metered row(s), %d cached tokens; excl. %d model(s), rate unknown (%d cached tokens); excl. %d reported-bill row(s); shadow n/a — the capacity model prices cached and uncached tokens alike (%s)",
		card, rateText(s.UncachedRatePerM), rateText(s.CachedRatePerM), included, s.CachedTokens,
		len(s.ExcludedModels), s.ExcludedCachedTokens, s.ExcludedReportedRows,
		pricing.SubscriptionModelVersion)
}

func rateText(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return trimFloat(*v)
}

// ---------------------------------------------------------------------------
// Catalog 8: flapping

// SwitchesLabel labels the switch count as the lower bound it is: the
// generations log carries day-precision records, so adjacent ordering can
// undercount switches.
const SwitchesLabel = "lower bound — generations log is day-precision"

// CacheOmitGenerationsUnreadable names an unreadable generations log: the
// flapping section is an omission with a reason, never zeros.
const CacheOmitGenerationsUnreadable = "generations_log_unreadable"

// CacheNullNoSessions names a ratio with no keyed session to divide by.
const CacheNullNoSessions = "no_sessions_in_window"

// ImpactReasonNoSessionRoute is the tier-2 honesty label: the route log
// carries no session key, so no miss↔switch join is claimable (PA-3).
const ImpactReasonNoSessionRoute = "session_keyed_route_log_absent"

// CandidatesNote is the design's static tier-2 sentence (§1.5), verbatim.
const CandidatesNote = "Correlation candidates — impact rows suggest, not prove, cache impact until session-keyed route logging exists (Open Q6). No miss↔switch join is claimed."

// NewProviderRow is one provider+model pair first seen inside the window at
// the generations log's day precision.
type NewProviderRow struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Day          string `json:"day"`
	DayPrecision bool   `json:"day_precision"`
}

// TagFlapping is one tag regime's own flapping lead, so a multi-tag scope
// never produces one blended stability number (PA-6).
type TagFlapping struct {
	Slug                  string   `json:"slug"`
	SessionsTotal         int64    `json:"sessions_total"`
	SessionsMultiProvider int64    `json:"sessions_multi_provider"`
	MultiRatioPct         *float64 `json:"multi_ratio_pct"`
	NullReason            string   `json:"null_reason,omitempty"`
	SwitchesLowerBound    int64    `json:"switches_lower_bound"`
}

// ColdHeavyRow is one session's own cache rate, ranked coldest first.
type ColdHeavyRow struct {
	Key         string   `json:"key"`
	Project     string   `json:"project"`
	Provider    *string  `json:"provider"`
	Providers   []string `json:"providers"`
	Start       string   `json:"start"`
	HitRatePct  *float64 `json:"hit_rate_pct"`
	Cached      *int64   `json:"cached_input_tokens"`
	Input       *int64   `json:"uncached_input_tokens"`
	Output      *int64   `json:"output_tokens"`
	Denominator string   `json:"denominator"`
	Link        string   `json:"link"`
}

// ColdHeavyPayload ranks the sessions with the lowest cache rate over the PD
// output floor; a session below the floor or with unknown output is counted,
// never ranked.
type ColdHeavyPayload struct {
	Rows               []ColdHeavyRow `json:"rows"`
	FloorTokens        int64          `json:"floor_tokens"`
	TopN               int            `json:"top_n"`
	RowsWithoutSession int            `json:"rows_without_session"`
	BelowFloor         int            `json:"below_floor"`
	OutputUnknown      int            `json:"output_unknown"`
	TokensUnknown      int            `json:"tokens_unknown"`
}

// FlappingPayload is catalog entry 8: the order-free lead metric first, the
// order-dependent switch count as a labeled lower bound second, then
// first-seen providers and the coldest sessions. Field order is the row
// order every rendering follows.
type FlappingPayload struct {
	SessionsTotal         int64               `json:"sessions_total"`
	SessionsMultiProvider int64               `json:"sessions_multi_provider"`
	MultiRatioPct         *float64            `json:"multi_ratio_pct"`
	NullReason            string              `json:"null_reason,omitempty"`
	SwitchesLowerBound    int64               `json:"switches_lower_bound"`
	SwitchesPerSession    *float64            `json:"switches_per_session"`
	SwitchesLabel         string              `json:"switches_label"`
	SwitchesCaveat        string              `json:"switches_caveat,omitempty"`
	Precision             string              `json:"precision"`
	GenerationsAsOf       string              `json:"generations_as_of,omitempty"`
	EmptySessionCount     int64               `json:"empty_session_count"`
	DayPrecisionRecords   int64               `json:"day_precision_records"`
	Omitted               string              `json:"omitted,omitempty"`
	FirstSeen             []NewProviderRow    `json:"first_seen"`
	ColdHeavy             ColdHeavyPayload    `json:"cold_heavy"`
	FailoverTraps         []FailoverTrapEvent `json:"failover_traps"`
	PerTag                []TagFlapping       `json:"per_tag,omitempty"`
	ImpactClaimable       bool                `json:"impact_claimable"`
	ImpactReason          string              `json:"impact_reason"`
	CandidatesNote        string              `json:"candidates_note"`

	matched int
}

// MatchedRows is the number of additive rows the flapping payload examined.
func (p FlappingPayload) MatchedRows() int { return p.matched }

// CacheFlapping is catalog entry 8. The lead metric is provider's own
// order-free count; switches are provider's own lower bound with its caveat
// string; no miss↔switch join is computed.
func CacheFlapping(rows []local.Observation, f Filter, in CacheInputs) FlappingPayload {
	out := FlappingPayload{
		SwitchesLabel: SwitchesLabel, Precision: "day",
		ImpactClaimable: false, ImpactReason: ImpactReasonNoSessionRoute,
		CandidatesNote: CandidatesNote, FirstSeen: []NewProviderRow{},
		FailoverTraps: failoverTrapsFromRows(rows),
		matched:       len(rows),
	}
	if !in.Upstream {
		out.Omitted = CacheOmitGenerationsUnreadable
	}
	stats := in.Flapping
	out.SessionsTotal = stats.Sessions
	out.SessionsMultiProvider = stats.SessionsMulti
	out.SwitchesLowerBound = stats.Switches
	out.SwitchesCaveat = stats.Caveat
	out.EmptySessionCount = stats.EmptySessionCount
	out.DayPrecisionRecords = stats.DayPrecisionRecords
	if stats.Sessions > 0 {
		ratio := float64(stats.SessionsMulti) / float64(stats.Sessions) * 100
		perSession := stats.SwitchesPerSession
		out.MultiRatioPct, out.SwitchesPerSession = &ratio, &perSession
	} else if in.Upstream {
		out.NullReason = CacheNullNoSessions
	}
	if in.GenerationsNewest != nil {
		out.GenerationsAsOf = formatInstant(*in.GenerationsNewest)
	}
	out.FirstSeen = FirstSeenProviders(in.Generations, f)
	out.ColdHeavy = coldHeavy(rows, f, in.TagSlugs)
	if len(in.TagSlugs) > 1 {
		for _, slug := range in.TagSlugs {
			tag := TagFlapping{Slug: slug}
			if s, ok := in.FlappingByTag[slug]; ok {
				tag.SessionsTotal = s.Sessions
				tag.SessionsMultiProvider = s.SessionsMulti
				tag.SwitchesLowerBound = s.Switches
				if s.Sessions > 0 {
					ratio := float64(s.SessionsMulti) / float64(s.Sessions) * 100
					tag.MultiRatioPct = &ratio
				} else {
					tag.NullReason = CacheNullNoSessions
				}
			} else {
				tag.NullReason = CacheNullNoSessions
			}
			out.PerTag = append(out.PerTag, tag)
		}
	}
	return out
}

// FirstSeenProviders is the one spelling of "new provider": a provider+model
// pair whose earliest generation day inside the window has no record in the
// trailing horizon before it. The horizon lives inside, so a caller cannot
// spell "new" a second way; Brief's new-provider event and Cache's list read
// this function and cannot disagree.
func FirstSeenProviders(gens []GenerationDay, f Filter) []NewProviderRow {
	if len(gens) == 0 {
		return []NewProviderRow{}
	}
	if f.Since.IsZero() || f.AsOf.IsZero() || !f.Since.Before(f.AsOf) {
		return []NewProviderRow{}
	}
	// Day precision: the log's own grain. A generation is in-window when its
	// calendar day is touched by the window, and prior evidence when its day
	// precedes the window but not the horizon.
	windowStartDay := dayStart(f.Since)
	horizonStart := dayStart(f.Since.Add(-time.Duration(TrailingWindows) * f.AsOf.Sub(f.Since)))
	prior := map[string]bool{}
	earliest := map[string]time.Time{}
	label := map[string]string{}
	for _, g := range gens {
		key := g.Provider + "|" + g.Model
		if g.Day.Before(windowStartDay) {
			if !g.Day.Before(horizonStart) {
				prior[key] = true
			}
			continue
		}
		if g.Day.After(f.AsOf) {
			continue
		}
		if cur, ok := earliest[key]; !ok || g.Day.Before(cur) {
			earliest[key] = g.Day
		}
		label[key] = g.Provider + "\x00" + g.Model
	}
	keys := make([]string, 0, len(earliest))
	for k := range earliest {
		if !prior[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]NewProviderRow, 0, len(keys))
	for _, k := range keys {
		provider, model := splitPair(label[k])
		out = append(out, NewProviderRow{
			Provider: provider, Model: model,
			Day: earliest[k].UTC().Format("2006-01-02"), DayPrecision: true,
		})
	}
	return out
}

// coldHeavy ranks sessions by their own cache rate over the PD output floor.
// Order: rate asc, then cached desc, then hashed key asc; top ColdHeavyTopN.
func coldHeavy(rows []local.Observation, f Filter, tagSlugs []string) ColdHeavyPayload {
	out := ColdHeavyPayload{
		Rows: []ColdHeavyRow{}, FloorTokens: MinOutputTokens, TopN: ColdHeavyTopN,
	}
	type session struct {
		cached, input int64
		output        int64
		outputKnown   bool
		tokensKnown   bool
		grain         string
		hasGrain      bool
		mixed         bool
		providers     map[string]struct{}
		repos         map[string]struct{}
		start         time.Time
	}
	byKey := map[string]*session{}
	order := []string{}
	for _, o := range rows {
		if o.Session == "" {
			out.RowsWithoutSession++
			continue
		}
		s := byKey[o.Session]
		if s == nil {
			s = &session{grain: o.Grain, hasGrain: true, providers: map[string]struct{}{}, repos: map[string]struct{}{}, start: o.Time}
			byKey[o.Session] = s
			order = append(order, o.Session)
		} else if s.hasGrain && o.Grain != s.grain {
			s.mixed = true
		}
		if o.Time.Before(s.start) {
			s.start = o.Time
		}
		if o.Provider != "" {
			s.providers[o.Provider] = struct{}{}
		}
		if o.Repo != "" {
			s.repos[o.Repo] = struct{}{}
		}
		if o.Tokens.Input.Value != nil && o.Tokens.CacheRead.Value != nil {
			s.input += *o.Tokens.Input.Value
			s.cached += *o.Tokens.CacheRead.Value
			s.tokensKnown = true
		}
		if o.Tokens.Output.Value != nil {
			s.output += *o.Tokens.Output.Value
			s.outputKnown = true
		}
	}
	type ranked struct {
		row    ColdHeavyRow
		rate   float64
		cached int64
	}
	candidates := make([]ranked, 0, len(order))
	for _, raw := range order {
		s := byKey[raw]
		if s.mixed || !s.tokensKnown || s.input+s.cached == 0 {
			out.TokensUnknown++
			continue
		}
		if !s.outputKnown {
			out.OutputUnknown++
			continue
		}
		if s.output < MinOutputTokens {
			out.BelowFloor++
			continue
		}
		cached, input, output := s.cached, s.input, s.output
		rate := float64(cached) / float64(input+cached) * 100
		providers := sortedKeys(s.providers)
		var provider *string
		if len(providers) == 1 {
			provider = &providers[0]
		}
		candidates = append(candidates, ranked{
			cached: cached, rate: rate,
			row: ColdHeavyRow{
				Key: HashedSessionKey(raw), Project: firstKey(s.repos), Provider: provider,
				Providers: providers, Start: formatInstant(s.start),
				HitRatePct: &rate, Cached: &cached, Input: &input, Output: &output,
				Denominator: CacheDenominator,
				Link:        briefLink("sessions", f, f.Since, f.AsOf, tagSlugs),
			},
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.rate != b.rate {
			return a.rate < b.rate
		}
		if a.cached != b.cached {
			return a.cached > b.cached
		}
		return a.row.Key < b.row.Key
	})
	if len(candidates) > ColdHeavyTopN {
		candidates = candidates[:ColdHeavyTopN]
	}
	for _, c := range candidates {
		out.Rows = append(out.Rows, c.row)
	}
	return out
}

// ClassificationArchitecturalPrefixBreak classifies S13 compaction cold-prefill
// spikes as architectural prefix breaks (e.g. prompt template reformatting),
// distinct from provider cache invalidation / flapping (S13 Decision Ledger).
const ClassificationArchitecturalPrefixBreak = "architectural_prefix_break"

// CompactionPrefixBreakEvent is one S13 compaction cold-prefill event:
// sudden cached_tokens == 0 on a context-swollen turn on the same provider
// following warm cached context, classified as an architectural prefix break
// rather than provider cache invalidation.
type CompactionPrefixBreakEvent struct {
	SessionKey         string   `json:"session_key"`
	Time               string   `json:"time"`
	Provider           string   `json:"provider"`
	Model              string   `json:"model"`
	Grain              string   `json:"grain"`
	Classification     string   `json:"classification"`
	ColdPrefillTokens  int64    `json:"cold_prefill_tokens"`
	PriorCachedTokens  int64    `json:"prior_cached_tokens"`
	ReasoningTokens    *int64   `json:"reasoning_tokens,omitempty"`
	ColdPrefillMS      *float64 `json:"cold_prefill_ms,omitempty"`
	WarmContinuationMS *float64 `json:"warm_continuation_ms,omitempty"`
	LatencyCostMS      *float64 `json:"latency_cost_ms,omitempty"`
	Link               string   `json:"link,omitempty"`
}

// detectCompactionPrefixBreaks scans each keyed session's chronologically
// ordered request series (on its single primary grain, never pooling grains)
// for S13 compaction prefix breaks.
func detectCompactionPrefixBreaks(rows []local.Observation, f Filter, tagSlugs []string) []CompactionPrefixBreakEvent {
	bySession := map[string][]local.Observation{}
	keys := []string{}
	for _, o := range rows {
		if o.Session == "" {
			continue
		}
		if _, ok := bySession[o.Session]; !ok {
			keys = append(keys, o.Session)
		}
		bySession[o.Session] = append(bySession[o.Session], o)
	}
	out := []CompactionPrefixBreakEvent{}
	for _, raw := range keys {
		sessRows := bySession[raw]
		grain := grainOf(sessRows)
		events, _ := detectSessionCompactionBreaks(sessRows, grain, f, tagSlugs)
		out = append(out, events...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Time != out[j].Time {
			return out[i].Time > out[j].Time
		}
		if out[i].ColdPrefillTokens != out[j].ColdPrefillTokens {
			return out[i].ColdPrefillTokens > out[j].ColdPrefillTokens
		}
		return out[i].SessionKey < out[j].SessionKey
	})
	return out
}

// filterAndSortSessionRows filters a session's observations to one grain and
// sorts them chronologically with deterministic tie-breaking. Both
// detectSessionCompactionBreaks and requestRows use this exact ordering so
// turn indices match 1-to-1.
func filterAndSortSessionRows(rows []local.Observation, grain string) []local.Observation {
	filtered := make([]local.Observation, 0, len(rows))
	for _, o := range rows {
		if grain != "" && o.Grain != "" && o.Grain != grain {
			continue
		}
		filtered = append(filtered, o)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].Time.Equal(filtered[j].Time) {
			return filtered[i].Model < filtered[j].Model
		}
		return filtered[i].Time.Before(filtered[j].Time)
	})
	return filtered
}

// detectSessionCompactionBreaks detects S13 compaction prefix breaks on a
// single session's observations filtered to one grain. It returns the ordered
// list of events and a map keyed by index in the filtered-and-sorted slice.
func detectSessionCompactionBreaks(sessRows []local.Observation, grain string, f Filter, tagSlugs []string) ([]CompactionPrefixBreakEvent, map[int]CompactionPrefixBreakEvent) {
	ordered := filterAndSortSessionRows(sessRows, grain)
	events := []CompactionPrefixBreakEvent{}
	byIndex := map[int]CompactionPrefixBreakEvent{}
	for i := 1; i < len(ordered); i++ {
		prev := ordered[i-1]
		cur := ordered[i]
		// Provider switch is provider cache invalidation / flapping, never an
		// architectural compaction prefix break (S13 Decision Ledger).
		if prev.Provider != cur.Provider {
			continue
		}
		// Preceding turn must have warm cached context.
		if prev.Tokens.CacheRead.Value == nil || *prev.Tokens.CacheRead.Value <= 0 {
			continue
		}
		// Current turn must be a sudden cached_tokens == 0 (never coerce nil).
		if cur.Tokens.CacheRead.Value == nil || *cur.Tokens.CacheRead.Value != 0 {
			continue
		}
		// Current turn must be context-swollen at or above the PD cold-prefill floor.
		if cur.Tokens.Input.Value == nil || *cur.Tokens.Input.Value < CompactionColdPrefillFloor {
			continue
		}

		coldTokens := *cur.Tokens.Input.Value
		priorCached := *prev.Tokens.CacheRead.Value
		coldMS := requestCompletedMS(cur)
		var warmMS *float64
		for j := i + 1; j < len(ordered); j++ {
			next := ordered[j]
			if next.Provider != cur.Provider {
				continue
			}
			if next.Tokens.CacheRead.Value != nil && *next.Tokens.CacheRead.Value > 0 {
				warmMS = requestCompletedMS(next)
				break
			}
		}
		var latencyCostMS *float64
		if coldMS != nil && warmMS != nil {
			cost := *coldMS - *warmMS
			latencyCostMS = &cost
		}

		sKey := HashedSessionKey(cur.Session)
		var link string
		if sKey != "" && !f.Since.IsZero() && !f.AsOf.IsZero() {
			link = sessionDetailLink(sKey, f, tagSlugs)
		}
		ev := CompactionPrefixBreakEvent{
			SessionKey:         sKey,
			Time:               formatInstant(cur.Time),
			Provider:           cur.Provider,
			Model:              cur.Model,
			Grain:              cur.Grain,
			Classification:     ClassificationArchitecturalPrefixBreak,
			ColdPrefillTokens:  coldTokens,
			PriorCachedTokens:  priorCached,
			ReasoningTokens:    cur.Tokens.Reasoning.Value,
			ColdPrefillMS:      coldMS,
			WarmContinuationMS: warmMS,
			LatencyCostMS:      latencyCostMS,
			Link:               link,
		}
		events = append(events, ev)
		byIndex[i] = ev
	}
	return events, byIndex
}

// sortedKeys returns a sorted slice of map keys.
func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// firstKey is the deterministic project label for a session that may span
// repos: the lexicographically smallest non-empty one.
func firstKey(set map[string]struct{}) string {
	keys := sortedKeys(set)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// EventFailoverTrap is the event type for S11 failover queue-stall traps
// surfaced on Cache (distinct from provider cache invalidation / flapping).
const EventFailoverTrap = "failover_trap"

// FailoverTrapEvent surfaces a queue-stall tail-latency trap (TTFT > QueueStallTTFTMS)
// per named grain, separating queue wait from decode time and noting
// multi-provider failover sessions (S11).
type FailoverTrapEvent struct {
	Type                 string   `json:"type"`
	Key                  string   `json:"key"`
	Time                 string   `json:"time"`
	SessionKey           string   `json:"session_key,omitempty"`
	Provider             string   `json:"provider"`
	Model                string   `json:"model"`
	Grain                string   `json:"grain"`
	TTFTMS               float64  `json:"ttft_ms"`
	DecodeMS             *float64 `json:"decode_ms,omitempty"`
	StallCount           int      `json:"stall_count"`
	MultiProviderSession bool     `json:"multi_provider_session"`
	Text                 string   `json:"text"`
}

type failoverTrapGroup struct {
	grain      string
	sessionKey string
	provider   string
	model      string
	maxTTFT    float64
	decodeMS   *float64
	latest     time.Time
	count      int
	multi      bool
}

func failoverTrapsFromRows(rows []local.Observation) []FailoverTrapEvent {
	sessionProviders := map[string]map[string]struct{}{}
	for _, o := range rows {
		if o.Session == "" || o.Provider == "" {
			continue
		}
		k := HashedSessionKey(o.Session)
		if sessionProviders[k] == nil {
			sessionProviders[k] = map[string]struct{}{}
		}
		sessionProviders[k][o.Provider] = struct{}{}
	}
	groups := map[string]*failoverTrapGroup{}
	for _, o := range rows {
		ttft, decode := obsTTFTAndDecode(o)
		if ttft == nil || *ttft <= QueueStallTTFTMS {
			continue
		}
		sk := ""
		multi := false
		if o.Session != "" {
			sk = HashedSessionKey(o.Session)
			multi = len(sessionProviders[sk]) >= 2
		}
		recordFailoverTrap(groups, o.Grain, sk, o.Provider, o.Model, o.Time, *ttft, decode, multi)
	}
	return finalizeFailoverTraps(groups)
}

func mergeSDKFailoverTraps(existing []FailoverTrapEvent, sdkRows []local.SDKObservation, f Filter) []FailoverTrapEvent {
	if len(sdkRows) == 0 {
		return existing
	}
	runProviders := map[string]map[string]struct{}{}
	for _, x := range sdkRows {
		if !sdkMatchesFilter(x, f) || x.Disposition == "excluded_conflict" || x.Pairing == "conflict" {
			continue
		}
		if x.RunKey == "" || x.Provider == "" {
			continue
		}
		if runProviders[x.RunKey] == nil {
			runProviders[x.RunKey] = map[string]struct{}{}
		}
		runProviders[x.RunKey][x.Provider] = struct{}{}
	}
	groups := map[string]*failoverTrapGroup{}
	for _, x := range sdkRows {
		if !sdkMatchesFilter(x, f) || x.Disposition == "excluded_conflict" || x.Pairing == "conflict" {
			continue
		}
		if x.FirstContentMS == nil || *x.FirstContentMS <= QueueStallTTFTMS {
			continue
		}
		var decode *float64
		if x.CompletedMS != nil && *x.CompletedMS >= *x.FirstContentMS {
			d := *x.CompletedMS - *x.FirstContentMS
			decode = &d
		}
		sk := ""
		multi := false
		if x.RunKey != "" {
			sk = HashedSessionKey(x.RunKey)
			multi = len(runProviders[x.RunKey]) >= 2
		}
		grain := x.Grain
		if grain == "" {
			grain = "sdk"
		}
		recordFailoverTrap(groups, grain, sk, x.Provider, x.Model, x.Time, *x.FirstContentMS, decode, multi)
	}
	if len(groups) == 0 {
		return existing
	}
	merged := append([]FailoverTrapEvent{}, existing...)
	merged = append(merged, finalizeFailoverTraps(groups)...)
	sortFailoverTraps(merged)
	return merged
}

func recordFailoverTrap(groups map[string]*failoverTrapGroup, grain, sessionKey, provider, model string, t time.Time, ttft float64, decode *float64, multi bool) {
	k := grain + "\x00" + sessionKey + "\x00" + provider + "\x00" + model
	g := groups[k]
	if g == nil {
		g = &failoverTrapGroup{grain: grain, sessionKey: sessionKey, provider: provider, model: model, multi: multi}
		groups[k] = g
	}
	g.count++
	if multi {
		g.multi = true
	}
	if t.After(g.latest) {
		g.latest = t
	}
	if ttft >= g.maxTTFT {
		g.maxTTFT = ttft
		g.decodeMS = decode
	}
}

func finalizeFailoverTraps(groups map[string]*failoverTrapGroup) []FailoverTrapEvent {
	out := make([]FailoverTrapEvent, 0, len(groups))
	for _, g := range groups {
		prov := g.provider
		if prov == "" {
			prov = "unknown"
		}
		mod := g.model
		if mod == "" {
			mod = "unknown"
		}
		key := g.grain + "|" + g.provider + "|" + g.model
		if g.sessionKey != "" {
			key = g.grain + "|" + g.sessionKey + "|" + g.provider + "|" + g.model
		}
		prefix := "Failover queue trap"
		if g.multi {
			prefix = "Multi-provider failover queue trap"
		}
		out = append(out, FailoverTrapEvent{
			Type:                 EventFailoverTrap,
			Key:                  key,
			Time:                 formatInstant(g.latest),
			SessionKey:           g.sessionKey,
			Provider:             g.provider,
			Model:                g.model,
			Grain:                g.grain,
			TTFTMS:               g.maxTTFT,
			DecodeMS:             g.decodeMS,
			StallCount:           g.count,
			MultiProviderSession: g.multi,
			Text: fmt.Sprintf("%s on %s (%s, grain=%s): TTFT %ss (>%ss) across %d request(s).",
				prefix, prov, mod, g.grain, trimFloat(g.maxTTFT/1000.0), trimFloat(QueueStallTTFTMS/1000.0), g.count),
		})
	}
	sortFailoverTraps(out)
	return out
}

func sortFailoverTraps(rows []FailoverTrapEvent) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].MultiProviderSession != rows[j].MultiProviderSession {
			return rows[i].MultiProviderSession
		}
		if rows[i].TTFTMS != rows[j].TTFTMS {
			return rows[i].TTFTMS > rows[j].TTFTMS
		}
		return rows[i].Key < rows[j].Key
	})
}
