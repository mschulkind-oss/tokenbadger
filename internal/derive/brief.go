package derive

import (
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// Brief is catalog entry 11: the one windowed brief. `GET /api/v1/brief` and
// `tokenbadger brief` both call it; neither computes.
// The payload type is BriefPayload rather than Brief: Go cannot have a
// function and a type with one name, and the catalog entry names the function.
func Brief(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, in BriefInputs) BriefPayload {
	out := BriefPayload{
		Window:           windowOf(f),
		DeltaBasis:       DeltaBasisTrailingMedian,
		TrailingWindows:  TrailingWindows,
		ShareLabel:       "known_cost",
		CacheDenominator: CacheDenominator,
		IntervalSource:   SessionIntervalSource,
		Events:           []BriefEvent{},
		EventsOmitted:    []BriefOmission{},
		TopSessions:      []BriefSession{},
	}

	roll := PriceRollup(res, f, card, subs)
	out.matched, out.grain, out.cost = roll.Matched, roll.Grain, roll.Cost
	out.Totals.BlendedCost = BriefCost{Blended: roll.Blended, Actual: roll.Actual, Shadow: roll.Shadow}
	out.Totals.Rows = roll.Matched

	rows := matchedRows(res, f)
	out.Totals.Sessions, out.Totals.RowsWithoutSession = sessionStats(rows)
	out.Totals.Tokens, out.Totals.TokensNullReason = sumToken(rows, func(o local.Observation) *int64 {
		if o.Tokens.Input.Value == nil || o.Tokens.CacheRead.Value == nil {
			return nil
		}
		n := *o.Tokens.Input.Value + *o.Tokens.CacheRead.Value
		return &n
	})
	out.Totals.TokensOutput, out.Totals.OutputNullReason = sumToken(rows, func(o local.Observation) *int64 {
		return o.Tokens.Output.Value
	})

	// Trailing windows: the same filter shifted back one width at a time, so
	// every pass carries the tag bounds and excludes the same population.
	priors, outsideTag := priorTotals(res, f, card, subs)
	out.Totals.PriorsKnown = len(priors)
	out.Totals.PriorsOutsideTag = outsideTag
	out.Totals.TrailingMedianCost = median(priors)
	if m := out.Totals.TrailingMedianCost; m != nil && roll.Blended != nil {
		out.Totals.Multiple = ratio(*roll.Blended, *m)
		if len(priors) >= MinPriors && *m != 0 {
			delta := (*roll.Blended - *m) / *m * 100
			out.Totals.Delta = &delta
		}
	}
	if out.Totals.Delta == nil {
		// The reason names the gap that actually stopped the delta: an
		// unknown window total is not a shortage of priors, and the
		// explain block names the null dollars separately.
		switch {
		case roll.Blended == nil:
			out.Totals.DeltaNullReason = DeltaNullUnknownCost
		case out.Totals.TrailingMedianCost != nil && *out.Totals.TrailingMedianCost == 0:
			out.Totals.DeltaNullReason = DeltaNullZeroPreviousCost
		default:
			out.Totals.DeltaNullReason = DeltaNullFewerPriors
		}
	}

	// Cache rate and its trailing median, on the one stated denominator.
	out.Totals.CacheHitRate = CacheRate(res, f)
	priorRates := []float64{}
	for k := 1; k <= TrailingWindows; k++ {
		window := shiftedWindow(f, k)
		if window == nil {
			continue
		}
		r := CacheRate(res, *window)
		if r.Pct != nil {
			priorRates = append(priorRates, *r.Pct)
		}
	}
	out.Totals.MedianPriorHitRate = median(priorRates)

	// Top projects are R1's rows, truncated: one ranking, no re-sort.
	ranking := Projects(res, f, card, subs)
	out.KnownCost, out.UnknownRows = ranking.KnownCost, ranking.UnknownRows
	out.TopProjects = ranking.Rows
	if len(out.TopProjects) > 3 {
		out.TopProjects = out.TopProjects[:3]
	}

	out.TopSessions, out.SessionsWithoutKey = topSessions(rows, card, subs)
	out.PeakConcurrency, out.SessionsWithoutInterval = peakConcurrency(rows, f)
	out.SessionsWithoutProvider = sessionsWithoutProvider(rows)

	out.Events = briefEvents(out, res, rows, in, f, len(priorRates))
	out.EventsOmitted = eventOmissions(rows, in)
	return out
}

// BriefInputs carries what local.Result does not hold. The caller maps the
// generations log, tag store, and quota continuity sentinels into these typed
// values, so this package never reads a file or a store.
type BriefInputs struct {
	Generations     []GenerationDay
	Tags            []TagRef
	TagSlugs        []string // the requested tag scope, for labels and links
	GenerationsPath string   // set when the caller resolved a log path
	TagStoreError   string   // non-empty reason code when the store was unreadable
	QuotaSentinels  []QuotaSentinelRef
}

// QuotaSentinelRef is one unreset/oscillation sentinel event mapped from
// quota_sentinels.jsonl by the caller.
type QuotaSentinelRef struct {
	Plan             string
	Window           string
	Kind             string
	PrePercent       float64
	TransientPercent float64
	RecoveredPercent float64
	DetectedAt       time.Time
	HysteresisSecs   float64
}

// GenerationDay is one generations-log record at its day precision.
type GenerationDay struct {
	Provider, Model string
	Day             time.Time
	// Tokens is the record's prompt+completion total, nil when the log did
	// not carry it. Catalog 9 shares it; the brief ignores it.
	Tokens *int64
}

// TagRef is one current tag record.
type TagRef struct {
	Slug, Label string
	Since       time.Time
	CreatedAt   time.Time
	Until       *time.Time
}

// DeltaBasisTrailingMedian is the only basis the brief's Δ states; the card
// prints it from the payload rather than on its own authority.
const DeltaBasisTrailingMedian = "trailing_same_length_windows"

// DeltaNullFewerPriors names the design's "fewer than 3 prior windows".
const DeltaNullFewerPriors = "fewer_than_3_prior_windows"

// SessionIntervalSource labels where peak concurrency came from: intervals
// derived from observation timestamps, the only interval evidence the tree
// carries today (PA-4).
const SessionIntervalSource = "session_intervals_v1"

// Event type names, the closed taxonomy (design Events feed).
const (
	EventCostAnomaly           = "cost_anomaly"
	EventCacheDrop             = "cache_drop"
	EventQueueStall            = "queue_stall"
	EventQuotaOscillation      = "quota_oscillation"
	EventNewProviderFirst      = "new_provider_first_seen"
	EventMultiProvider         = "multi_provider_session"
	EventTagCreated            = "tag_created"
	EventCompactionPrefixBreak = "compaction_prefix_break"
	EventPeakScheduleExposure  = "peak_schedule_exposure"
)

// Event source labels: every row says which evidence produced it.
const (
	SourceWindowRollup           = "window_rollup"
	SourceGenerationsLogDay      = "generations_log_day"
	SourceObservationsProvider   = "observations_provider"
	SourceObservationsCompaction = "observations_compaction"
	SourceTimingObservations     = "timing_observations"
	SourceObservationsSchedule   = "observations_schedule"
	SourceTagStore               = "tag_store"
	SourceQuotaSentinels         = "quota_sentinels"
)

// Omission reasons name why a taxonomy type could not be computed.
const (
	OmitGenerationsUnavailable = "generations_log_unavailable"
	OmitTagStoreUnreadable     = "tag_store_unreadable"
	OmitNoSessionKeys          = "no_session_keys"
)

// BriefPayload is the payload both consumers serialize. Envelope facts (as_of,
// coverage, partial, stale) are the R0 envelope's and are not repeated here.
type BriefPayload struct {
	Window          Window          `json:"window"`
	Totals          BriefTotals     `json:"totals"`
	TopProjects     []ProjectRow    `json:"top_projects"`
	TopSessions     []BriefSession  `json:"top_sessions"`
	PeakConcurrency PeakConcurrency `json:"peak_concurrency"`
	Events          []BriefEvent    `json:"events"`
	EventsOmitted   []BriefOmission `json:"events_omitted"`

	DeltaBasis              string  `json:"delta_basis"`
	TrailingWindows         int     `json:"trailing_windows"`
	ShareLabel              string  `json:"share_label"`
	KnownCost               float64 `json:"known_cost"`
	UnknownRows             int     `json:"unknown_rows"`
	SessionsWithoutKey      int     `json:"sessions_without_key"`
	SessionsWithoutInterval int     `json:"sessions_without_interval"`
	SessionsWithoutProvider int     `json:"sessions_without_provider"`
	CacheDenominator        string  `json:"cache_denominator"`
	IntervalSource          string  `json:"interval_source"`

	matched int
	grain   string
	cost    pricing.Cost
}

// MatchedRows is the number of additive observations the window priced.
func (b BriefPayload) MatchedRows() int { return b.matched }

// EvidenceGrain is the grain PriceRollup named for the same window.
func (b BriefPayload) EvidenceGrain() string { return b.grain }

// Priced is the window total's priced components, so a consumer can attach
// the explain block without repricing.
func (b BriefPayload) Priced() pricing.Cost { return b.cost }

// AttachExplain sets the window total's explain block. The card and the
// reproducing URL are the caller's, so both consumers call this identically.
func (b *BriefPayload) AttachExplain(e pricing.Explain) {
	b.Totals.BlendedCost.Explain = &e
}

// BriefWindow is the window the brief covered, with its width so a consumer
// never recomputes one from two timestamps.
type BriefWindow struct {
	Since        string `json:"since,omitempty"`
	AsOf         string `json:"as_of,omitempty"`
	WidthSeconds int64  `json:"width_seconds"`
}

// BriefTotals is the window summary card's data.
type BriefTotals struct {
	BlendedCost        BriefCost    `json:"blended_cost"`
	TrailingMedianCost *float64     `json:"trailing_median_cost"`
	Multiple           *float64     `json:"multiple"`
	Delta              *float64     `json:"delta"`
	DeltaNullReason    string       `json:"delta_null_reason,omitempty"`
	Tokens             *int64       `json:"tokens"`
	TokensNullReason   string       `json:"tokens_null_reason,omitempty"`
	TokensOutput       *int64       `json:"tokens_output"`
	OutputNullReason   string       `json:"output_null_reason,omitempty"`
	Sessions           int          `json:"sessions"`
	Rows               int          `json:"rows"`
	RowsWithoutSession int          `json:"rows_without_session"`
	PriorsKnown        int          `json:"priors_known"`
	PriorsOutsideTag   int          `json:"priors_outside_tag"`
	CacheHitRate       CacheHitRate `json:"cache_hit_rate"`
	MedianPriorHitRate *float64     `json:"median_prior_hit_rate"`
}

// BriefCost is the window total's three dollars; blended is the canonical
// number, actual + shadow its disjoint split.
type BriefCost struct {
	Blended *float64         `json:"blended"`
	Actual  *float64         `json:"actual"`
	Shadow  *float64         `json:"shadow"`
	Explain *pricing.Explain `json:"explain,omitempty"`
}

// BriefSession is one ranked session. Key is hashed: the payload never
// carries a raw session id.
type BriefSession struct {
	Key          string   `json:"key"`
	Project      string   `json:"project"`
	Model        *string  `json:"model"`
	Start        string   `json:"start"`
	BlendedCost  *float64 `json:"blended_cost"`
	ActualCost   *float64 `json:"actual_cost"`
	ShadowCost   *float64 `json:"shadow_cost"`
	TokensOutput *int64   `json:"tokens_output"`
	NullReason   string   `json:"null_reason,omitempty"`
}

// PeakConcurrency is the concurrency card: peak, its earliest instant, the
// interval source, and the one sparkline's bins (null where no interval).
type PeakConcurrency struct {
	Peak   int    `json:"peak"`
	At     string `json:"at,omitempty"`
	Source string `json:"source"`
	Bins   []*int `json:"bins"`
}

// BriefEvent is one feed row. Time is RFC3339, or a date for day-precision
// types; the row says which through DayPrecision.
type BriefEvent struct {
	Type              string   `json:"type"`
	Key               string   `json:"key"`
	Time              string   `json:"time"`
	DayPrecision      bool     `json:"day_precision,omitempty"`
	Source            string   `json:"source"`
	Text              string   `json:"text"`
	Link              string   `json:"link"`
	Multiple          *float64 `json:"multiple,omitempty"`
	DropPoints        *float64 `json:"drop_points,omitempty"`
	TTFTMS            *float64 `json:"ttft_ms,omitempty"`
	DecodeMS          *float64 `json:"decode_ms,omitempty"`
	StallCount        int      `json:"stall_count,omitempty"`
	Grain             string   `json:"grain,omitempty"`
	PeakSharePct      *float64 `json:"peak_share_pct,omitempty"`
	Provider          string   `json:"provider,omitempty"`
	Model             string   `json:"model,omitempty"`
	Plan              string   `json:"plan,omitempty"`
	Window            string   `json:"window,omitempty"`
	SessionKey        string   `json:"session_key,omitempty"`
	Tag               string   `json:"tag,omitempty"`
	Classification    string   `json:"classification,omitempty"`
	ColdPrefillTokens *int64   `json:"cold_prefill_tokens,omitempty"`
	LatencyCostMS     *float64 `json:"latency_cost_ms,omitempty"`
}

// BriefOmission names a taxonomy type this run could not compute.
type BriefOmission struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
}

// matchedRows is the additive observation set every pass reads, with the one
// exclusion rule PriceRollup applies.
func matchedRows(res local.Result, f Filter) []local.Observation {
	out := make([]local.Observation, 0, len(res.Observations))
	for _, o := range res.Observations {
		if !f.matches(o) || o.Disposition == "ambiguous_identity" {
			continue
		}
		out = append(out, o)
	}
	return out
}

func sessionStats(rows []local.Observation) (sessions, without int) {
	set := map[string]struct{}{}
	for _, o := range rows {
		if o.Session == "" {
			without++
			continue
		}
		set[o.Session] = struct{}{}
	}
	return len(set), without
}

// sumToken sums one token projection; an unavailable contributor nulls the
// sum rather than presenting a partial total as complete.
func sumToken(rows []local.Observation, get func(local.Observation) *int64) (*int64, string) {
	var sum int64
	for _, o := range rows {
		v := get(o)
		if v == nil {
			return nil, "token_field_unavailable"
		}
		sum += *v
	}
	if len(rows) == 0 {
		return nil, "no_rows"
	}
	return &sum, ""
}

// shiftedWindow returns the k-th trailing window of the same width, or nil
// for an open window (no width to mirror).
func shiftedWindow(f Filter, k int) *Filter {
	if f.Since.IsZero() || f.AsOf.IsZero() || !f.Since.Before(f.AsOf) {
		return nil
	}
	width := f.AsOf.Sub(f.Since)
	prev := f
	prev.AsOf = f.Since.Add(-time.Duration(k-1) * width).Add(-time.Nanosecond)
	prev.Since = f.Since.Add(-time.Duration(k) * width)
	return &prev
}

// priorTotals prices each trailing window with its own mixes. A window with
// no in-scope rows is not a known total: under tag scope it is counted in
// outsideTag, otherwise it is simply unknown and excluded from the median.
func priorTotals(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) ([]float64, int) {
	known := []float64{}
	outsideTag := 0
	tagged := !f.TagSince.IsZero() || !f.TagUntil.IsZero()
	for k := 1; k <= TrailingWindows; k++ {
		window := shiftedWindow(f, k)
		if window == nil {
			continue
		}
		roll := PriceRollup(res, *window, card, subs)
		if roll.Blended == nil {
			if tagged && roll.Matched == 0 {
				outsideTag++
			}
			continue
		}
		known = append(known, *roll.Blended)
	}
	return known, outsideTag
}

// median is the middle known value; an even count averages the two middles.
func median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	var out float64
	if len(sorted)%2 == 1 {
		out = sorted[mid]
	} else {
		out = (sorted[mid-1] + sorted[mid]) / 2
	}
	return &out
}

func ratio(v, of float64) *float64 {
	if of == 0 {
		return nil
	}
	r := v / of
	return &r
}

// topSessions ranks the matched rows by session: blended cost desc, output
// tokens desc, hashed key asc. An unknown cost sorts below every known one.
func topSessions(rows []local.Observation, card *pricing.Card, subs []pricing.Subscription) ([]BriefSession, int) {
	type group struct {
		raw      string
		project  string
		rows     []local.Observation
		mixes    []pricing.Mix
		start    time.Time
		output   *int64
		outputOK bool
	}
	groups := map[string]*group{}
	without := 0
	for _, o := range rows {
		if o.Session == "" {
			without++
			continue
		}
		g, ok := groups[o.Session]
		if !ok {
			g = &group{raw: o.Session, project: o.Repo, start: o.Time, outputOK: true}
			groups[o.Session] = g
		}
		if o.Time.Before(g.start) {
			g.start = o.Time
		}
		if o.Repo != "" {
			g.project = o.Repo
		}
		g.rows = append(g.rows, o)
		g.mixes = append(g.mixes, MixOf(o))
		if o.Tokens.Output.Value == nil {
			g.outputOK = false
		} else if g.outputOK {
			if g.output == nil {
				n := *o.Tokens.Output.Value
				g.output = &n
			} else {
				n := *g.output + *o.Tokens.Output.Value
				g.output = &n
			}
		}
	}

	out := make([]BriefSession, 0, len(groups))
	for _, g := range groups {
		roll := rollupObservations(g.rows, card, subs)
		mixed := rowsHaveMixedGrains(g.rows)
		row := BriefSession{
			Key:         HashedSessionKey(g.raw),
			Project:     g.project,
			Model:       dominantModel(g.mixes, card, subs),
			Start:       g.start.UTC().Format(time.RFC3339),
			BlendedCost: roll.Blended,
			ActualCost:  roll.Actual,
			ShadowCost:  roll.Shadow,
		}
		if g.outputOK && !mixed {
			row.TokensOutput = g.output
		}
		if roll.Blended == nil {
			for _, reason := range roll.Unknown {
				row.NullReason = reason
				break
			}
			if row.NullReason == "" {
				row.NullReason = "unknown_cost"
			}
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.BlendedCost == nil) != (b.BlendedCost == nil) {
			return a.BlendedCost != nil
		}
		if a.BlendedCost != nil && *a.BlendedCost != *b.BlendedCost {
			return *a.BlendedCost > *b.BlendedCost
		}
		ta, tb := int64(-1), int64(-1)
		if a.TokensOutput != nil {
			ta = *a.TokensOutput
		}
		if b.TokensOutput != nil {
			tb = *b.TokensOutput
		}
		if ta != tb {
			return ta > tb
		}
		return a.Key < b.Key
	})
	if len(out) > 3 {
		out = out[:3]
	}
	return out, without
}

// SessionKey is the only session identifier a payload carries or a route
// accepts: the collector's key, so an agent's session_key from collect
// resolves here and a brief row key, a models waste key, a cache cold-heavy
// key and an SDK session_key are the same 24-hex string (plan §2.1).
func SessionKey(raw string) string { return local.SessionKey(raw) }

// HashedSessionKey is the pre-R5 spelling of SessionKey. It stays because
// three landed derivations call it; R6 retires the name, not this slice.
func HashedSessionKey(raw string) string { return SessionKey(raw) }

// peakConcurrency sweeps per-session intervals [min,max). A single-row
// session is a zero-length interval and still counts as one concurrent
// session at its instant (PA-5); `at` is the earliest instant at the peak.
func peakConcurrency(rows []local.Observation, f Filter) (PeakConcurrency, int) {
	byKey := map[string]*sessionInterval{}
	without := 0
	for _, o := range rows {
		if o.Session == "" {
			without++
			continue
		}
		iv, ok := byKey[o.Session]
		if !ok {
			byKey[o.Session] = &sessionInterval{start: o.Time, end: o.Time}
			continue
		}
		if o.Time.Before(iv.start) {
			iv.start = o.Time
		}
		if o.Time.After(iv.end) {
			iv.end = o.Time
		}
	}
	intervals := make([]sessionInterval, 0, len(byKey))
	for _, iv := range byKey {
		intervals = append(intervals, *iv)
	}
	out := PeakConcurrency{Source: SessionIntervalSource, Bins: make([]*int, SparklineBins)}

	peak, at := 0, time.Time{}
	consider := func(t time.Time) {
		n := countAt(intervals, t)
		if n > peak || (n == peak && n > 0 && (at.IsZero() || t.Before(at))) {
			peak, at = n, t
		}
	}
	for _, iv := range intervals {
		consider(iv.start)
		consider(iv.end)
	}
	if peak > 0 {
		out.Peak = peak
		out.At = at.UTC().Format(time.RFC3339)
	}

	if !f.Since.IsZero() && !f.AsOf.IsZero() && f.Since.Before(f.AsOf) {
		width := f.AsOf.Sub(f.Since) / SparklineBins
		for i := 0; i < SparklineBins; i++ {
			from := f.Since.Add(time.Duration(i) * width)
			to := from.Add(width)
			if i == SparklineBins-1 {
				to = f.AsOf
			}
			best := 0
			touched := false
			for _, iv := range intervals {
				if iv.start.Equal(iv.end) {
					if iv.start.Before(from) || !iv.start.Before(to) {
						continue
					}
				} else if !iv.start.Before(to) || !iv.end.After(from) {
					continue
				}
				touched = true
				if iv.start.After(from) {
					if n := countAt(intervals, iv.start); n > best {
						best = n
					}
				} else if n := countAt(intervals, from); n > best {
					best = n
				}
			}
			if touched && best > 0 {
				n := best
				out.Bins[i] = &n
			}
		}
	}
	return out, without
}

// countAt counts intervals active at instant t. A zero-length interval is
// active at its own instant.
type sessionInterval struct{ start, end time.Time }

func countAt(intervals []sessionInterval, t time.Time) int {
	n := 0
	for _, iv := range intervals {
		if iv.start.Equal(iv.end) {
			if iv.start.Equal(t) {
				n++
			}
			continue
		}
		if !t.Before(iv.start) && t.Before(iv.end) {
			n++
		}
	}
	return n
}

// multiProviderCount counts sessions carrying both a key and two or more
// distinct non-empty providers: the candidate this evidence supports.
func sessionsWithoutProvider(rows []local.Observation) int {
	keys := map[string]struct{}{}
	withProvider := map[string]struct{}{}
	for _, o := range rows {
		if o.Session == "" {
			continue
		}
		keys[o.Session] = struct{}{}
		if o.Provider != "" {
			withProvider[o.Session] = struct{}{}
		}
	}
	n := 0
	for k := range keys {
		if _, ok := withProvider[k]; !ok {
			n++
		}
	}
	return n
}
