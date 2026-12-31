package derive

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// Models is catalog entries 3, 4, 5 and 9 for one window: the one payload
// `GET /api/v1/models` and `tokenbadger models` both serialize. Neither
// consumer computes.
//
// Every dollar is pricing.Rollup's, every row set is additiveRows', the grain
// is derive.PickGrain's and every readiness count is the shipped
// report.Readiness's (mapped by the caller): this function orders and labels,
// it never derives a second number for one concept.
func Models(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, in ModelsInputs) ModelsPayload {
	roll := PriceRollup(res, f, card, subs)
	mix := ModelMix(res, f, card, subs)

	known := 0.0
	for _, fam := range mix.Families {
		if fam.Cost != nil {
			known += *fam.Cost
		}
	}

	rows := additiveRows(res, f)
	out := ModelsPayload{
		Window:                windowOf(f),
		BucketWidth:           mix.BucketWidth,
		Mix:                   mix,
		Ledger:                modelLedger(res, f, card, subs, in.Speed),
		EndpointHealth:        endpointHealthOf(in.EndpointHealth),
		Waste:                 WasteRanking(res, f, card, subs, in.Sense),
		Providers:             ProviderChoice(res, f, card, subs, ProviderChoiceInput{Generations: in.Generations, Adherence: in.Adherence, Upstream: in.Upstream, Tags: in.Tags}),
		Counterfactuals:       CounterfactualsFromObservations(rows, card, in.CandidateCards, in.ParityCacheHitRate),
		PeakScheduleExposures: PeakScheduleExposuresFromObservations(rows),
		WindowCost:            ModelCost{Blended: roll.Blended, Actual: roll.Actual, Shadow: roll.Shadow},
		KnownCost:             known,
		CostUnknownModels:     strings0(roll.CostUnknownModels),
		Sources:               panelSources(in.Sources),
		Empty:                 len(mix.Buckets) == 0,
		matched:               roll.Matched,
		grain:                 roll.Grain,
		cost:                  roll.Cost,
	}
	out.Readiness = ComparisonReadiness(ReadinessInputs{
		Compared:    readinessPair(out.Ledger),
		Shipped:     in.Readiness,
		Upstream:    in.Upstream,
		Since:       f.Since,
		AsOf:        f.AsOf,
		CostUnknown: roll.CostUnknownModels,
	})
	return out
}

// ModelsInputs carries what local.Result does not hold. The caller maps the
// generations log, the tag store and the shipped readiness into these typed
// values, so this package never reads a file, a store or a report.
type ModelsInputs struct {
	Generations        []GenerationDay        // provider.ReadGenerationsLog, mapped by the caller
	Adherence          []ProviderAdherence    // provider.ProviderStats.Adherence, mapped by the caller
	Upstream           bool                   // a generations log was readable
	Speed              ModelSpeedPayload      // aggregate.ModelSpeed, passed in (PA-1)
	EndpointHealth     EndpointHealthPayload  // aggregate.EndpointHealth, passed in (S11)
	Tags               []TagRef               // tags.Current, mapped by the caller (R2's type)
	Sources            map[string]PanelSource // per-panel CLI/endpoint pairs, built by the caller
	Readiness          ShippedReadiness       // report.CaptureReadiness, mapped by the caller
	Sense              string                 // waste ranking sense: shadow (default) or actual
	CandidateCards     []pricing.CandidateCard
	ParityCacheHitRate *float64
}

// PanelSource is serve.AgentLink's two strings. derive cannot import serve
// (serve imports derive), so the caller maps the same builder output into both.
type PanelSource struct {
	CLI      string `json:"cli"`
	Endpoint string `json:"endpoint"`
}

// ModelsPayload is the wire shape. Each field has exactly one producer.
type ModelsPayload struct {
	Window                Window                         `json:"window"`
	BucketWidth           string                         `json:"bucket_width"`
	Mix                   MixPayload                     `json:"mix"`
	Ledger                []ModelRow                     `json:"ledger"`
	EndpointHealth        EndpointHealthPayload          `json:"endpoint_health"`
	Waste                 WastePayload                   `json:"waste"`
	Providers             ProviderPayload                `json:"providers"`
	Counterfactuals       pricing.CounterfactualSuite    `json:"counterfactuals"`
	PeakScheduleExposures []pricing.PeakScheduleExposure `json:"peak_schedule_exposures"`
	Readiness             ReadinessPayload               `json:"readiness"`
	WindowCost            ModelCost                      `json:"window_cost"`
	KnownCost             float64                        `json:"known_cost"`
	CostUnknownModels     []string                       `json:"cost_unknown_models"`
	Sources               map[string]PanelSource         `json:"sources"`
	Empty                 bool                           `json:"empty"`

	matched int
	grain   string
	cost    pricing.Cost
}

// MatchedRows is the number of additive observations the window priced.
func (m ModelsPayload) MatchedRows() int { return m.matched }

// EvidenceGrain is the grain PriceRollup named for the same window.
func (m ModelsPayload) EvidenceGrain() string { return m.grain }

// Priced is the window total's priced components, so a consumer can attach
// the explain block without repricing.
func (m ModelsPayload) Priced() pricing.Cost { return m.cost }

// AttachExplain sets the window total's explain block. Both consumers call it
// with the same card and reproducing URL.
func (m *ModelsPayload) AttachExplain(e pricing.Explain) { m.WindowCost.Explain = &e }

// ModelCost is the window's three dollars; blended is the canonical number,
// actual + shadow its disjoint split.
type ModelCost struct {
	Blended *float64         `json:"blended_usd"`
	Actual  *float64         `json:"actual_usd"`
	Shadow  *float64         `json:"shadow_usd"`
	Explain *pricing.Explain `json:"explain,omitempty"`
}

func strings0(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func panelSources(in map[string]PanelSource) map[string]PanelSource {
	out := make(map[string]PanelSource, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ---------------------------------------------------------------------------
// Catalog 3: model mix share per bucket

// MixPayload is catalog entry 3: per-bucket totals, the top-8 + Other series,
// and the window-wide family shares the ledger prints.
type MixPayload struct {
	BucketWidth        string      `json:"bucket_width"`
	ShareTopN          int         `json:"share_top_n"`
	Buckets            []MixBucket `json:"buckets"`
	Series             []MixSeries `json:"series"`
	Families           []MixFamily `json:"families"`
	TokenUnknownRows   int         `json:"token_unknown_rows"`
	RowsWithoutSession int         `json:"rows_without_session"`
	Empty              bool        `json:"empty"`
}

// MixBucket is one bucket's known totals. Tokens is null when any
// contributing row's token field is unavailable: a partial sum is never
// presented as complete.
type MixBucket struct {
	Start            string   `json:"start"`
	End              string   `json:"end"`
	Width            string   `json:"width"`
	Tokens           *int64   `json:"tokens"`
	Cost             *float64 `json:"cost"`
	Sessions         int      `json:"sessions"`
	TokenUnknownRows int      `json:"token_unknown_rows"`
}

// MixPoint is one family's absolute totals and three shares in one bucket.
// A null share means the bucket's denominator is not claimable, never zero.
type MixPoint struct {
	Start           string   `json:"start"`
	Tokens          *int64   `json:"tokens"`
	Cost            *float64 `json:"cost"`
	Sessions        int      `json:"sessions"`
	TokenSharePct   *float64 `json:"token_share_pct"`
	CostSharePct    *float64 `json:"cost_share_pct"`
	SessionSharePct *float64 `json:"session_share_pct"`
}

// MixSeries is one trend series: a top-N family, or the "Other" fold.
type MixSeries struct {
	Family string     `json:"family"`
	Other  bool       `json:"other"`
	Points []MixPoint `json:"points"`
}

// MixFamily is one family's window aggregate and its three shares. The
// ledger lists every family, so the top-8 fold loses no model.
type MixFamily struct {
	Family          string   `json:"family"`
	Tokens          *int64   `json:"tokens"`
	Cost            *float64 `json:"cost"`
	Sessions        int      `json:"sessions"`
	Rows            int      `json:"rows"`
	TokenSharePct   *float64 `json:"token_share_pct"`
	CostSharePct    *float64 `json:"cost_share_pct"`
	SessionSharePct *float64 `json:"session_share_pct"`
}

// familyAgg is one family's additive rows and known totals.
type familyAgg struct {
	rows      []local.Observation
	mixes     []pricing.Mix
	sessions  map[string]struct{}
	count     int
	tokens    *int64
	tokensBad bool
}

// bucketAgg is one bucket's additive rows and known totals.
type bucketAgg struct {
	rows      []local.Observation
	mixes     []pricing.Mix
	sessions  map[string]struct{}
	tokens    *int64
	tokensBad bool
	unknown   int
}

// mixBuilder is the one pass ModelMix makes: families and buckets, then the
// priced rolls every share divides.
type mixBuilder struct {
	f         Filter
	card      *pricing.Card
	subs      []pricing.Subscription
	width     time.Duration
	widthName string
	order     []string
	families  map[string]*familyAgg
	starts    []time.Time
	buckets   map[time.Time]*bucketAgg
	// famBucket and famSessions keep each family's per-bucket evidence so a
	// series point is priced from its own rows, never by differencing totals.
	famBucket   map[string]map[time.Time][]local.Observation
	famSessions map[string]map[time.Time]map[string]struct{}
	out         MixPayload
}

// ModelMix is catalog entry 3: per-model share of tokens, cost and sessions
// per bucket. Bucket = hour when the window is under 48h, else day.
func ModelMix(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) MixPayload {
	width, widthName := bucketWidth(f)
	m := &mixBuilder{f: f, card: card, subs: subs, width: width, widthName: widthName,
		families: map[string]*familyAgg{}, buckets: map[time.Time]*bucketAgg{},
		famBucket:   map[string]map[time.Time][]local.Observation{},
		famSessions: map[string]map[time.Time]map[string]struct{}{},
		out: MixPayload{BucketWidth: widthName, ShareTopN: ShareTopN,
			Buckets: []MixBucket{}, Series: []MixSeries{}, Families: []MixFamily{}}}
	rows := additiveRows(res, f)
	if len(rows) == 0 {
		m.out.Empty = true
		return m.out
	}
	for _, o := range rows {
		m.add(o)
	}
	m.finish()
	return m.out
}

func (m *mixBuilder) add(o local.Observation) {
	fam := pricing.ModelFamily(o.Model)
	agg, ok := m.families[fam]
	if !ok {
		agg = &familyAgg{sessions: map[string]struct{}{}}
		m.families[fam] = agg
		m.order = append(m.order, fam)
	}
	start := bucketStart(o.Time, m.width)
	bagg, ok := m.buckets[start]
	if !ok {
		bagg = &bucketAgg{sessions: map[string]struct{}{}}
		m.buckets[start] = bagg
		m.starts = append(m.starts, start)
	}
	mix := MixOf(o)
	agg.rows = append(agg.rows, o)
	agg.mixes = append(agg.mixes, mix)
	agg.count++
	bagg.rows = append(bagg.rows, o)
	bagg.mixes = append(bagg.mixes, mix)
	if m.famBucket[fam] == nil {
		m.famBucket[fam] = map[time.Time][]local.Observation{}
	}
	m.famBucket[fam][start] = append(m.famBucket[fam][start], o)

	tokens := totalTokens(o)
	if tokens == nil {
		agg.tokensBad = true
		bagg.tokensBad = true
		bagg.unknown++
		m.out.TokenUnknownRows++
	} else {
		agg.tokens, _ = addToken(agg.tokens, tokens, false)
		bagg.tokens, _ = addToken(bagg.tokens, tokens, false)
	}
	if o.Session == "" {
		m.out.RowsWithoutSession++
		return
	}
	agg.sessions[o.Session] = struct{}{}
	bagg.sessions[o.Session] = struct{}{}
	if m.famSessions[fam] == nil {
		m.famSessions[fam] = map[time.Time]map[string]struct{}{}
	}
	if m.famSessions[fam][start] == nil {
		m.famSessions[fam][start] = map[string]struct{}{}
	}
	m.famSessions[fam][start][o.Session] = struct{}{}
}

// roll prices one row set through the one grain-safe repricer.
func (m *mixBuilder) roll(rows []local.Observation) *float64 {
	if len(rows) == 0 {
		return nil
	}
	return rollupObservations(rows, m.card, m.subs).Blended
}

func (m *mixBuilder) finish() {
	sort.Slice(m.starts, func(i, j int) bool { return m.starts[i].Before(m.starts[j]) })

	famCost := map[string]*float64{}
	famSessions := map[string]int{}
	knownCost := 0.0
	knownTokens := int64(0)
	tokensKnown := 0
	sessionsTotal := 0
	for _, fam := range m.order {
		agg := m.families[fam]
		c := m.roll(agg.rows)
		famCost[fam] = c
		if c != nil {
			knownCost += *c
		}
		if rowsHaveMixedGrains(agg.rows) {
			agg.tokensBad = true
		}
		if !agg.tokensBad && agg.tokens != nil {
			knownTokens += *agg.tokens
			tokensKnown++
		}
		famSessions[fam] = len(agg.sessions)
		sessionsTotal += len(agg.sessions)
	}
	for _, fam := range m.order {
		agg := m.families[fam]
		row := MixFamily{Family: fam, Cost: famCost[fam], Sessions: famSessions[fam], Rows: agg.count}
		if !agg.tokensBad {
			row.Tokens = agg.tokens
		}
		if tokensKnown == len(m.order) && row.Tokens != nil {
			row.TokenSharePct = pct(float64(*row.Tokens), float64(knownTokens))
		}
		if row.Cost != nil {
			row.CostSharePct = pct(*row.Cost, knownCost)
		}
		if sessionsTotal != 0 {
			row.SessionSharePct = pct(float64(row.Sessions), float64(sessionsTotal))
		}
		m.out.Families = append(m.out.Families, row)
	}

	// Bucket totals and their denominators.
	bucketKnownCost := map[time.Time]float64{}
	for _, start := range m.starts {
		b := m.buckets[start]
		var tokens *int64
		if !b.tokensBad && !rowsHaveMixedGrains(b.rows) {
			tokens = b.tokens
		}
		for _, fam := range m.order {
			if c := m.roll(m.famBucket[fam][start]); c != nil {
				bucketKnownCost[start] += *c
			}
		}
		m.out.Buckets = append(m.out.Buckets, MixBucket{
			Start:            start.UTC().Format(time.RFC3339),
			End:              bucketEnd(start, m.width, m.f).UTC().Format(time.RFC3339),
			Width:            m.widthName,
			Tokens:           tokens,
			Cost:             m.roll(b.rows),
			Sessions:         len(b.sessions),
			TokenUnknownRows: b.unknown,
		})
	}

	// Series: the top ShareTopN families by window blended cost, then Other.
	ranked := append([]string(nil), m.order...)
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := famCost[ranked[i]], famCost[ranked[j]]
		if (a == nil) != (b == nil) {
			return a != nil
		}
		if a != nil && *a != *b {
			return *a > *b
		}
		return ranked[i] < ranked[j]
	})
	named := ranked
	if len(named) > ShareTopN {
		named = named[:ShareTopN]
	}
	rest := ranked[len(named):]
	for _, fam := range named {
		m.out.Series = append(m.out.Series, m.series(fam, false, []string{fam}, bucketKnownCost))
	}
	if len(rest) > 0 {
		m.out.Series = append(m.out.Series, m.series("Other", true, rest, bucketKnownCost))
	}
	bucketSeriesSessions := map[string]int{}
	for _, s := range m.out.Series {
		for _, pt := range s.Points {
			bucketSeriesSessions[pt.Start] += pt.Sessions
		}
	}
	for si := range m.out.Series {
		for pi := range m.out.Series[si].Points {
			pt := &m.out.Series[si].Points[pi]
			if denom := bucketSeriesSessions[pt.Start]; denom != 0 {
				pt.SessionSharePct = pct(float64(pt.Sessions), float64(denom))
			}
		}
	}
}

// series is one trend series. The "Other" fold combines its members' rows per
// bucket and unions their sessions; it is a display fold of the trend, never a
// hidden model (the ledger lists every family).
func (m *mixBuilder) series(name string, other bool, members []string, bucketKnownCost map[time.Time]float64) MixSeries {
	out := MixSeries{Family: name, Other: other, Points: []MixPoint{}}
	for _, start := range m.starts {
		point := MixPoint{Start: start.UTC().Format(time.RFC3339)}
		sessions := map[string]struct{}{}
		for _, fam := range members {
			for key := range m.famSessions[fam][start] {
				sessions[key] = struct{}{}
			}
		}
		rows := m.bucketRows(members, start)
		cost := m.roll(rows)
		var tokens *int64
		tokensBad := rowsHaveMixedGrains(rows)
		if !tokensBad {
			for _, o := range rows {
				mix := MixOf(o)
				if mix.Input == nil || mix.Output == nil || mix.CacheRead == nil {
					tokensBad = true
					break
				}
				tokens, _ = addToken(tokens, ptrI64(*mix.Input+*mix.Output+*mix.CacheRead), false)
			}
		}
		if tokensBad {
			tokens = nil
		}
		point.Cost = cost
		point.Tokens = tokens
		point.Sessions = len(sessions)
		if tokens != nil {
			point.TokenSharePct = pct(float64(*tokens), float64(m.bucketTokens(start)))
		}
		if cost != nil {
			point.CostSharePct = pct(*cost, bucketKnownCost[start])
		}
		out.Points = append(out.Points, point)
	}
	return out
}

func (m *mixBuilder) bucketRows(members []string, start time.Time) []local.Observation {
	var out []local.Observation
	for _, fam := range members {
		out = append(out, m.famBucket[fam][start]...)
	}
	return out
}

// bucketTokens is the bucket's known token total; zero when any row's token
// field was unavailable, which nulls every token share in that bucket.
func (m *mixBuilder) bucketTokens(start time.Time) int64 {
	b := m.buckets[start]
	if b == nil || b.tokensBad || b.tokens == nil {
		return 0
	}
	return *b.tokens
}

func ptrI64(v int64) *int64 { return &v }

// bucketWidth is the one bucketing rule (PA-5): hour under 48h, else day.
// CostPerOutput reuses it, so the trend and the sparkline cannot disagree.
func bucketWidth(f Filter) (time.Duration, string) {
	if !f.Since.IsZero() && !f.AsOf.IsZero() && f.AsOf.Sub(f.Since) < 48*time.Hour {
		return time.Hour, "hour"
	}
	return 24 * time.Hour, "day"
}

// bucketStart truncates an instant to its bucket, in UTC.
func bucketStart(t time.Time, width time.Duration) time.Time {
	if width == 24*time.Hour {
		return dayStart(t)
	}
	return t.UTC().Truncate(width)
}

// bucketEnd is the bucket's exclusive end, clipped at as_of so the last
// bucket never claims time the window does not cover.
func bucketEnd(start time.Time, width time.Duration, f Filter) time.Time {
	end := start.Add(width)
	if !f.AsOf.IsZero() && f.AsOf.Before(end) {
		return f.AsOf
	}
	return end
}

// totalTokens is the one total-token definition catalog 3 and 4 share:
// input + output + cache_read, nil when any field is unavailable.
func totalTokens(o local.Observation) *int64 {
	if o.Tokens.Input.Value == nil || o.Tokens.Output.Value == nil || o.Tokens.CacheRead.Value == nil {
		return nil
	}
	n := *o.Tokens.Input.Value + *o.Tokens.Output.Value + *o.Tokens.CacheRead.Value
	return &n
}

// pct is one share over its named denominator; a zero denominator is null,
// never a division by zero or a presented 0%.
func pct(part, total float64) *float64 {
	if total == 0 {
		return nil
	}
	v := part / total * 100
	return &v
}

// ---------------------------------------------------------------------------
// Catalog 4: effective $/Mtok

// EffectiveRow is one family's (or one provider's) cache-adjusted rate. A
// null rate always carries its reason; nothing unavailable becomes zero.
type EffectiveRow struct {
	PerMtok    *float64 `json:"per_mtok"`
	NullReason string   `json:"null_reason,omitempty"`
	Blended    *float64 `json:"blended_usd"`
	Actual     *float64 `json:"actual_usd"`
	Shadow     *float64 `json:"shadow_usd"`
	Tokens     *int64   `json:"tokens"`
	Rows       int      `json:"rows"`

	cost pricing.Cost
}

// Priced is the row's priced components with null reasons, so a consumer can
// attach the explain block without repricing.
func (r EffectiveRow) Priced() pricing.Cost { return r.cost }

// Null reasons this derivation states.
const (
	NullRateUnknown   = "rate_unknown"
	NullRegimeUnknown = "regime_unknown"
	NullTokensUnknown = "tokens_unknown"
	NullNoTokens      = "no_tokens"
)

// EffectiveRate is catalog entry 4: cache-adjusted cost per million total
// tokens for one model family, from the same repricer as every other dollar.
func EffectiveRate(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, family string) EffectiveRow {
	var rows []local.Observation
	for _, o := range additiveRows(res, f) {
		if pricing.ModelFamily(o.Model) == family {
			rows = append(rows, o)
		}
	}
	return effectiveFor(rows, card, subs)
}

// effectiveFor is the one effective-rate arithmetic: the numerator is
// pricing.Rollup's blended dollar over these rows, the denominator is their
// recorded input + output + cache_read, because cache tokens are priced at
// the cached rate -- that is what "cache-adjusted" means here.
func effectiveFor(rows []local.Observation, card *pricing.Card, subs []pricing.Subscription) EffectiveRow {
	out := EffectiveRow{Rows: len(rows)}
	mixes := make([]pricing.Mix, 0, len(rows))
	var tokens *int64
	tokensBad := len(rows) == 0
	for _, o := range rows {
		mixes = append(mixes, MixOf(o))
		t := totalTokens(o)
		if t == nil {
			tokensBad = true
			continue
		}
		tokens, _ = addToken(tokens, t, false)
	}
	roll := rollupObservations(rows, card, subs)
	out.Blended, out.Actual, out.Shadow = roll.Blended, roll.Actual, roll.Shadow
	out.cost = roll.Cost
	if rowsHaveMixedGrains(rows) {
		out.NullReason = "mixed_grains_not_pooled"
		return out
	}
	if tokensBad {
		out.NullReason = NullTokensUnknown
		return out
	}
	out.Tokens = tokens
	switch {
	case roll.Blended == nil:
		out.NullReason = NullRateUnknown
		for _, reason := range roll.Unknown {
			if reason != "" {
				out.NullReason = reason
				break
			}
		}
	case tokens == nil || *tokens == 0:
		out.NullReason = NullNoTokens
	default:
		v := *roll.Blended / float64(*tokens) * 1e6
		out.PerMtok = &v
	}
	return out
}

// ---------------------------------------------------------------------------
// Catalog 4's trend: cost per output token per bucket (PA-12)

// CostPerOutput is the ledger's cost-per-output sparkline: one value per
// bucket from the same bucketWidth, shadow cost divided by recorded output
// tokens. A bucket with no recorded output is null, never zero.
func CostPerOutput(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, family string) []*float64 {
	width, _ := bucketWidth(f)
	type agg struct {
		rows   []local.Observation
		output *int64
		bad    bool
	}
	buckets := map[time.Time]*agg{}
	var starts []time.Time
	for _, o := range additiveRows(res, f) {
		if pricing.ModelFamily(o.Model) != family {
			continue
		}
		start := bucketStart(o.Time, width)
		a, ok := buckets[start]
		if !ok {
			a = &agg{}
			buckets[start] = a
			starts = append(starts, start)
		}
		a.rows = append(a.rows, o)
		if o.Tokens.Output.Value == nil {
			a.bad = true
			continue
		}
		a.output, _ = addToken(a.output, o.Tokens.Output.Value, false)
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
	out := make([]*float64, 0, len(starts))
	for _, start := range starts {
		a := buckets[start]
		var value *float64
		if !a.bad && !rowsHaveMixedGrains(a.rows) && a.output != nil && *a.output > 0 {
			if cost := rollupObservations(a.rows, card, subs).Blended; cost != nil {
				v := *cost / float64(*a.output)
				value = &v
			}
		}
		out = append(out, value)
	}
	return out
}

// ---------------------------------------------------------------------------
// The ledger

// ModelRow is one family's ledger row: catalog 3's three shares, catalog 4's
// rate, catalog 5's speed cells and the cost-per-output sparkline.
type ModelRow struct {
	Family      string        `json:"family"`
	Tokens      *int64        `json:"tokens"`
	Cost        *float64      `json:"cost"`
	Sessions    int           `json:"sessions"`
	Rows        int           `json:"rows"`
	TokensPct   *float64      `json:"tokens_pct"`
	CostPct     *float64      `json:"cost_pct"`
	SessionsPct *float64      `json:"sessions_pct"`
	Effective   EffectiveRow  `json:"effective"`
	Speed       ModelSpeedRow `json:"speed"`
	Sparkline   []*float64    `json:"sparkline"`
}

// modelLedger lists every family, sorted by blended cost desc (unknown last,
// family asc), so the ledger is the exhaustive view the top-8 fold is not.
func modelLedger(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, speed ModelSpeedPayload) []ModelRow {
	mix := ModelMix(res, f, card, subs)
	byFamily := map[string]ModelSpeedRow{}
	for _, row := range speed.Rows {
		byFamily[row.Family] = row
	}
	out := make([]ModelRow, 0, len(mix.Families))
	for _, fam := range mix.Families {
		cell, ok := byFamily[fam.Family]
		if !ok {
			cell = ModelSpeedRow{Family: fam.Family, Grain: speed.Grain,
				InsufficientN: true, Caveat: speed.Caveat}
		}
		out = append(out, ModelRow{
			Family: fam.Family, Tokens: fam.Tokens, Cost: fam.Cost,
			Sessions: fam.Sessions, Rows: fam.Rows,
			TokensPct: fam.TokenSharePct, CostPct: fam.CostSharePct, SessionsPct: fam.SessionSharePct,
			Effective: EffectiveRate(res, f, card, subs, fam.Family),
			Speed:     cell,
			Sparkline: CostPerOutput(res, f, card, subs, fam.Family),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Cost == nil) != (b.Cost == nil) {
			return a.Cost != nil
		}
		if a.Cost != nil && *a.Cost != *b.Cost {
			return *a.Cost > *b.Cost
		}
		return a.Family < b.Family
	})
	return out
}

// ---------------------------------------------------------------------------
// Catalog 5's payload (filled by aggregate.ModelSpeed, PA-1)

// ModelSpeedPayload is catalog entry 5 for the ledger: one grain, its
// populations, and one row per family. aggregate.ModelSpeed fills it; derive
// declares it because derive.Models carries it and derive cannot import
// aggregate.
type ModelSpeedPayload struct {
	Grain       string            `json:"grain"`
	Populations []GrainPopulation `json:"populations"`
	TiedGrains  []string          `json:"tied_grains"`
	Caveat      string            `json:"caveat"`
	Rows        []ModelSpeedRow   `json:"rows"`
	Status      string            `json:"status,omitempty"`
	Reason      string            `json:"reason,omitempty"`
}

// ModelSpeedRow is one family's completion tok/s p50/p90 within the one
// resolved grain. InsufficientN means the quantiles are null and the row is
// never ranked.
type ModelSpeedRow struct {
	Family          string   `json:"family"`
	Grain           string   `json:"grain"`
	Boundary        string   `json:"boundary"`
	P50             *float64 `json:"p50"`
	P90             *float64 `json:"p90"`
	FirstContentP50 *float64 `json:"first_content_p50"`
	FirstContentP90 *float64 `json:"first_content_p90"`
	N               int      `json:"n"`
	InsufficientN   bool     `json:"insufficient_n"`
	Caveat          string   `json:"caveat,omitempty"`
	ThinkingKnown   bool     `json:"thinking_known"`
}

// ---------------------------------------------------------------------------
// S11: per-endpoint health & degradation breakdown (filled by aggregate.EndpointHealth)

// EndpointHealthPayload is the per-endpoint health and degradation breakdown
// within ONE named grain (never pooled): separating TTFT queue stalls
// (> QueueStallTTFTMS) from decode bandwidth degradation under prompt
// context depth (consuming aggregate.BuildTTFTDecomposition and
// aggregate.BuildContextEffect).
type EndpointHealthPayload struct {
	Grain       string              `json:"grain"`
	Populations []GrainPopulation   `json:"populations,omitempty"`
	Status      string              `json:"status,omitempty"`
	Reason      string              `json:"reason,omitempty"`
	Caveat      string              `json:"caveat,omitempty"`
	Rows        []EndpointHealthRow `json:"rows"`
}

// EndpointHealthRow is one model_family x provider cell's health, queue-stall,
// and context-depth decode degradation metrics on a single named grain.
type EndpointHealthRow struct {
	ModelFamily          string               `json:"model_family"`
	Provider             string               `json:"provider"`
	Grain                string               `json:"grain"`
	Boundary             string               `json:"boundary,omitempty"`
	N                    int                  `json:"n"`
	NTimed               int                  `json:"n_timed"`
	NSuccess             int                  `json:"n_success"`
	UptimePct            *float64             `json:"uptime_pct"`
	QueueStallCount      int                  `json:"queue_stall_count"`
	QueueStallPct        *float64             `json:"queue_stall_pct"`
	TTFTP50MS            *float64             `json:"ttft_p50_ms"`
	TTFTP90MS            *float64             `json:"ttft_p90_ms"`
	TTFTMaxMS            *float64             `json:"ttft_max_ms"`
	DecodeGenMSPerTokP50 *float64             `json:"decode_gen_ms_per_tok_p50"`
	BaselineTokS         *float64             `json:"baseline_tok_s"`
	DeepContextTokS      *float64             `json:"deep_context_tok_s"`
	DeepContextBin       string               `json:"deep_context_bin,omitempty"`
	DecodeRatio          *float64             `json:"decode_ratio"`
	DecodeDegraded       bool                 `json:"decode_degraded"`
	SpearmanRho          *float64             `json:"spearman_rho,omitempty"`
	ContextBins          []EndpointContextBin `json:"context_bins,omitempty"`
	InsufficientN        bool                 `json:"insufficient_n"`
}

// EndpointContextBin is one context-depth bin's median output tok/s for an
// endpoint cell.
type EndpointContextBin struct {
	Bin           string   `json:"bin"`
	N             int      `json:"n"`
	OutputTokSP50 *float64 `json:"output_tok_s_p50"`
	InsufficientN bool     `json:"insufficient_n"`
}

func endpointHealthOf(in EndpointHealthPayload) EndpointHealthPayload {
	if in.Rows == nil {
		in.Rows = []EndpointHealthRow{}
	}
	return in
}

// ---------------------------------------------------------------------------
// PA-3: waste ranking

// WastePayload ranks sessions by cost per output token within one cost
// sense. Cache-write volume is not waste and never enters.
type WastePayload struct {
	Sense              string     `json:"sense"`
	FloorTokens        int64      `json:"floor_tokens"`
	TopN               int        `json:"top_n"`
	Rows               []WasteRow `json:"rows"`
	BelowFloor         int        `json:"below_floor"`
	RowsWithoutSession int        `json:"rows_without_session"`
	CostUnknown        int        `json:"cost_unknown"`
	OutputUnknown      int        `json:"output_unknown"`
}

// WasteRow is one ranked session. Key is hashed: the payload never carries a
// raw session id.
type WasteRow struct {
	Key           string   `json:"key"`
	Project       string   `json:"project"`
	Model         *string  `json:"model"`
	Start         string   `json:"start"`
	OutputTokens  *int64   `json:"output_tokens"`
	Cost          *float64 `json:"cost"`
	CostPerOutput *float64 `json:"cost_per_output"`
	Sense         string   `json:"sense"`
}

// Waste senses: one ranking never mixes them (PA-7).
const (
	WasteSenseShadow = "shadow"
	WasteSenseActual = "actual"
)

// WasteRanking ranks sessions by cost per output token within ONE cost sense,
// with the PD 1k output floor. Cache-write volume is not waste and never
// enters.
func WasteRanking(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, sense string) WastePayload {
	if sense == "" {
		sense = WasteSenseShadow
	}
	out := WastePayload{Sense: sense, FloorTokens: MinOutputTokens, TopN: WasteTopN, Rows: []WasteRow{}}
	type group struct {
		raw    string
		repo   string
		start  time.Time
		rows   []local.Observation
		mixes  []pricing.Mix
		output *int64
		bad    bool
	}
	groups := map[string]*group{}
	for _, o := range additiveRows(res, f) {
		if o.Session == "" {
			out.RowsWithoutSession++
			continue
		}
		g, ok := groups[o.Session]
		if !ok {
			g = &group{raw: o.Session, repo: o.Repo, start: o.Time}
			groups[o.Session] = g
		}
		if o.Time.Before(g.start) {
			g.start = o.Time
		}
		if o.Repo != "" {
			g.repo = o.Repo
		}
		g.rows = append(g.rows, o)
		g.mixes = append(g.mixes, MixOf(o))
		if o.Tokens.Output.Value == nil {
			g.bad = true
			continue
		}
		g.output, _ = addToken(g.output, o.Tokens.Output.Value, false)
	}

	for _, g := range groups {
		if g.bad || g.output == nil {
			out.OutputUnknown++
			continue
		}
		if *g.output < MinOutputTokens {
			out.BelowFloor++
			continue
		}
		roll := rollupObservations(g.rows, card, subs)
		cost := roll.Shadow
		if sense == WasteSenseActual {
			cost = roll.Actual
		}
		if cost == nil || *g.output == 0 {
			out.CostUnknown++
			continue
		}
		ratio := *cost / float64(*g.output)
		out.Rows = append(out.Rows, WasteRow{
			Key:           HashedSessionKey(g.raw),
			Project:       g.repo,
			Model:         dominantModel(g.mixes, card, subs),
			Start:         g.start.UTC().Format(time.RFC3339),
			OutputTokens:  g.output,
			Cost:          cost,
			CostPerOutput: &ratio,
			Sense:         sense,
		})
	}
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if *a.CostPerOutput != *b.CostPerOutput {
			return *a.CostPerOutput > *b.CostPerOutput
		}
		if *a.OutputTokens != *b.OutputTokens {
			return *a.OutputTokens > *b.OutputTokens
		}
		return a.Key < b.Key
	})
	if len(out.Rows) > WasteTopN {
		out.Rows = out.Rows[:WasteTopN]
	}
	return out
}

// ---------------------------------------------------------------------------
// Catalog 9: provider choice

// ProviderAdherence is one provider's floor adherence, mapped by the caller
// from provider.ProviderStats.Adherence. Rate is nil at zero floor requests.
type ProviderAdherence struct {
	Provider      string
	FloorRequests int64
	Adherent      int64
	Rate          *float64
}

// ProviderChoiceInput carries the typed inputs catalog 9 reads.
type ProviderChoiceInput struct {
	Generations []GenerationDay
	Adherence   []ProviderAdherence
	Upstream    bool
	Tags        []TagRef
}

// ProviderPrecision is the generations log's own precision: switches and
// per-provider sequences are a day-precision lower bound (R4 owns those).
const ProviderPrecision = "day"

// ProviderCaveat is the panel's day-precision caveat, stated once.
const ProviderCaveat = "provider sequences are day-precision; switches are a lower bound — see Cache"

// ProviderPayload is catalog entry 9: provider share, its shadow-cost
// consequence and floor adherence (n/a at zero floor requests).
type ProviderPayload struct {
	Rows                []ProviderRow `json:"rows"`
	Generations         int           `json:"generations"`
	Tokens              *int64        `json:"tokens"`
	Precision           string        `json:"precision"`
	NewestGenerationDay string        `json:"newest_generation_day,omitempty"`
	Caveat              string        `json:"caveat"`
	FloorRequests       int64         `json:"floor_requests"`
	Adherent            int64         `json:"adherent"`
	AdherenceRate       *float64      `json:"adherence_rate"`
	AdherenceText       string        `json:"adherence_text"`
	Upstream            bool          `json:"upstream"`
	Omitted             string        `json:"omitted,omitempty"`
	Bands               []TagBand     `json:"bands"`
}

// ProviderRow is one provider's share, rate and consequence.
type ProviderRow struct {
	Provider           string                        `json:"provider"`
	Generations        int                           `json:"generations"`
	Tokens             *int64                        `json:"tokens"`
	GenerationSharePct *float64                      `json:"generation_share_pct"`
	TokenSharePct      *float64                      `json:"token_share_pct"`
	Effective          EffectiveRow                  `json:"effective"`
	CostConsequence    *float64                      `json:"cost_consequence_usd"`
	NullReason         string                        `json:"null_reason,omitempty"`
	FloorRequests      int64                         `json:"floor_requests"`
	AdherenceRate      *float64                      `json:"adherence_rate"`
	PeakSchedule       *pricing.PeakScheduleExposure `json:"peak_schedule,omitempty"`
}

// TagBand is one named tag range the panel shades.
type TagBand struct {
	Slug  string `json:"slug"`
	Label string `json:"label"`
	Since string `json:"since,omitempty"`
	Until string `json:"until,omitempty"`
}

// ProviderChoice is catalog entry 9: provider share of generations and tokens,
// the shadow-cost consequence of the choice, and floor adherence (n/a at zero).
func ProviderChoice(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, in ProviderChoiceInput) ProviderPayload {
	out := ProviderPayload{Precision: ProviderPrecision, Caveat: ProviderCaveat,
		Rows: []ProviderRow{}, Bands: []TagBand{}, Upstream: in.Upstream,
		AdherenceText: "n/a"}
	if !in.Upstream || len(in.Generations) == 0 {
		out.Omitted = "generations_log_unreadable"
		if in.Upstream {
			out.Omitted = "no_generations_in_window"
		}
	}

	type genAgg struct {
		n      int
		tokens *int64
		bad    bool
	}
	byProvider := map[string]*genAgg{}
	var order []string
	total := 0
	newest := time.Time{}
	for _, g := range in.Generations {
		if g.Provider == "" || g.Day.IsZero() || !generationInWindow(g, f) {
			continue
		}
		a, ok := byProvider[g.Provider]
		if !ok {
			a = &genAgg{}
			byProvider[g.Provider] = a
			order = append(order, g.Provider)
		}
		a.n++
		total++
		if g.Tokens == nil {
			a.bad = true
		} else {
			a.tokens, _ = addToken(a.tokens, g.Tokens, false)
		}
		if g.Day.After(newest) {
			newest = g.Day
		}
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := byProvider[order[i]].n, byProvider[order[j]].n
		if a != b {
			return a > b
		}
		return order[i] < order[j]
	})

	var tokensTotal *int64
	tokensBad := false
	for _, p := range order {
		a := byProvider[p]
		if a.bad {
			tokensBad = true
			continue
		}
		tokensTotal, _ = addToken(tokensTotal, a.tokens, false)
	}

	adherence := map[string]ProviderAdherence{}
	var floorRequests, adherent int64
	for _, a := range in.Adherence {
		adherence[a.Provider] = a
		floorRequests += a.FloorRequests
		adherent += a.Adherent
	}

	for _, p := range order {
		a := byProvider[p]
		row := ProviderRow{Provider: p, Generations: a.n}
		if !a.bad {
			row.Tokens = a.tokens
		}
		if total != 0 {
			row.GenerationSharePct = pct(float64(a.n), float64(total))
		}
		if !tokensBad && tokensTotal != nil && row.Tokens != nil {
			row.TokenSharePct = pct(float64(*row.Tokens), float64(*tokensTotal))
		}
		var rows []local.Observation
		for _, o := range additiveRows(res, f) {
			if o.Provider == p {
				rows = append(rows, o)
			}
		}
		row.Effective = effectiveFor(rows, card, subs)
		switch {
		case row.Effective.PerMtok == nil:
			row.NullReason = row.Effective.NullReason
		case row.Tokens == nil:
			row.NullReason = NullTokensUnknown
		default:
			v := *row.Effective.PerMtok * float64(*row.Tokens) / 1e6
			row.CostConsequence = &v
		}
		if ad, ok := adherence[p]; ok {
			row.FloorRequests = ad.FloorRequests
			row.AdherenceRate = ad.Rate
		}
		timestamps := make([]time.Time, 0, len(rows))
		for _, o := range rows {
			timestamps = append(timestamps, o.Time)
		}
		exp := pricing.EvaluatePeakSchedule(p, timestamps)
		row.PeakSchedule = &exp
		out.Rows = append(out.Rows, row)
	}

	out.Generations = total
	if in.Upstream && total == 0 {
		out.Omitted = "no_generations_in_window"
	}
	if !tokensBad {
		out.Tokens = tokensTotal
	}
	if !newest.IsZero() {
		out.NewestGenerationDay = newest.UTC().Format(time.RFC3339)
	}
	out.FloorRequests, out.Adherent = floorRequests, adherent
	if floorRequests > 0 {
		v := float64(adherent) / float64(floorRequests)
		out.AdherenceRate = &v
		out.AdherenceText = fmt.Sprintf("%.1f%% of %d floor requests", v*100, floorRequests)
	}
	out.Bands = CacheBands(in.Tags, f)
	return out
}

// generationInWindow applies the one filter to a day-precision record: the
// day must fall inside the window and the tag bounds, and the record's model
// and provider must satisfy the scope.
func generationInWindow(g GenerationDay, f Filter) bool {
	if !f.Since.IsZero() && g.Day.Before(dayStart(f.Since)) {
		return false
	}
	if !f.AsOf.IsZero() && g.Day.After(f.AsOf) {
		return false
	}
	if !f.TagSince.IsZero() && g.Day.Before(dayStart(f.TagSince)) {
		return false
	}
	if !f.TagUntil.IsZero() && g.Day.After(f.TagUntil) {
		return false
	}
	if len(f.Providers) > 0 && !contains(f.Providers, g.Provider) {
		return false
	}
	if len(f.Models) > 0 && !contains(f.Models, g.Model) {
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// Comparison readiness: a state, not a number

// ReadinessInputs is what the slot reads. Nothing here is a count this
// package derives: Shipped is the mapped report.Readiness, and Compared names
// the ledger pair whose ranking claim the slot gates.
type ReadinessInputs struct {
	Compared    []ReadinessCohort
	Shipped     ShippedReadiness
	Upstream    bool
	Since, AsOf time.Time
	CostUnknown []string
	// LeftProvider/RightProvider/ModelFamily name the compare command's flags
	// when the caller knows them; an empty value is omitted from the command.
	LeftProvider, RightProvider, ModelFamily string
}

// ReadinessCohort is one side of the gated pair. RequestedMatch is looked up
// in Shipped.Cohorts by family and never recomputed here.
type ReadinessCohort struct {
	Family                         string
	N                              int
	ThinkingKnown, ThinkingUniform bool
	RequestedMatch                 bool
}

// ShippedReadiness is report.CaptureReadiness mapped by the caller: the
// requested-thinking counts, the upstream status, the denominator, the gaps
// verbatim and the shipped cohorts' requested-settings flag.
type ShippedReadiness struct {
	Thinking    ReadinessCounts
	Upstream    string
	Denominator int
	Gaps        []ReadinessGap
	Cohorts     []ReadinessCohort
}

// ReadinessCounts is one field's shipped known/unknown/conflict counts.
type ReadinessCounts struct{ Known, Unknown, Conflict int }

// ReadinessGap is one shipped gap, copied: field, affected, denominator,
// action. This package never derives its numbers.
type ReadinessGap struct {
	Field       string `json:"field"`
	Affected    int    `json:"affected"`
	Denominator int    `json:"denominator"`
	Action      string `json:"action"`
}

// ReadinessPayload is the slot: a state with its missing field, its n, the
// text and the compare command. It carries no head-to-head number.
type ReadinessPayload struct {
	Claimable bool           `json:"claimable"`
	Field     string         `json:"field,omitempty"`
	N         int            `json:"n,omitempty"`
	Text      string         `json:"text,omitempty"`
	Action    string         `json:"action,omitempty"`
	Compare   string         `json:"compare,omitempty"`
	Gaps      []ReadinessGap `json:"gaps"`
}

// Readiness conditions, in the order the slot tries them.
const (
	ReadinessUnknownThinking  = "unknown_thinking"
	ReadinessUnmatchedCohorts = "unmatched_cohorts"
	ReadinessInsufficientN    = "insufficient_n"
	ReadinessMissingUpstream  = "missing_upstream_attribution"
	ReadinessUnknownRate      = "unknown_rate"
	ReadinessNotComputed      = "not_computed"
)

// ComparisonReadiness says why a head-to-head is not claimable, naming the
// missing field and n. It never replaces a descriptive cell, only a ranking
// claim, and it derives no readiness count: every shipped gap's n is the
// shipped report.ReadinessGap.Affected.
func ComparisonReadiness(in ReadinessInputs) ReadinessPayload {
	out := ReadinessPayload{Claimable: true, Gaps: []ReadinessGap{}}
	if len(in.Compared) < 2 {
		return ReadinessPayload{Claimable: false, Field: ReadinessNotComputed,
			Text: "No head-to-head: fewer than two cost-effective models in this window.",
			Gaps: []ReadinessGap{}}
	}
	cohorts := append([]ReadinessCohort(nil), in.Compared...)
	// RequestedMatch comes from the shipped cohort for the same family; a
	// family the shipped cohorts do not cover has no requested-settings
	// evidence, so the condition fires rather than being assumed true.
	for i := range cohorts {
		found := false
		allMatch := true
		for _, shipped := range in.Shipped.Cohorts {
			if shipped.Family == cohorts[i].Family {
				found = true
				if !shipped.RequestedMatch {
					allMatch = false
				}
			}
		}
		cohorts[i].RequestedMatch = found && allMatch
	}
	n := cohorts[0].N
	if cohorts[1].N < n {
		n = cohorts[1].N
	}

	switch {
	case in.Shipped.Thinking.Unknown+in.Shipped.Thinking.Conflict > 0:
		out.Claimable = false
		out.Field = ReadinessUnknownThinking
		out.N = shippedAffected(in.Shipped.Gaps, shippedField(out.Field))
		out.Action = shippedAction(in.Shipped.Gaps, shippedField(out.Field))
	case !cohorts[0].RequestedMatch || !cohorts[1].RequestedMatch:
		out.Claimable = false
		out.Field = ReadinessUnmatchedCohorts
		out.N = n
		out.Action = "the pair's requested settings are not the shipped requested_thinking:…:pi_parent_ancestry:known: match; requested settings are not server-applied parity."
	case n < MinMedianN:
		out.Claimable = false
		out.Field = ReadinessInsufficientN
		out.N = n
		out.Action = fmt.Sprintf("each side needs at least %d timed rows in one grain; the smaller side has %d.", MinMedianN, n)
	case in.Shipped.Upstream != "known":
		out.Claimable = false
		out.Field = ReadinessMissingUpstream
		out.N = shippedAffected(in.Shipped.Gaps, shippedField(out.Field))
		out.Action = shippedAction(in.Shipped.Gaps, shippedField(out.Field))
	case len(in.CostUnknown) > 0:
		out.Claimable = false
		out.Field = ReadinessUnknownRate
		out.N = len(in.CostUnknown)
		out.Action = "the window has models with an unknown rate (" + joinComma(in.CostUnknown) + "); a rate claim needs a known rate on both sides."
	}
	if out.Claimable {
		return out
	}
	if out.Action == "" {
		out.Action = "run the compare command below and read its readiness block."
	}
	out.Compare = compareCommand(in)
	out.Text = fmt.Sprintf("No head-to-head: %s (n=%d). %s %s", out.Field, out.N, out.Action, out.Compare)
	// The emitted gap copies the shipped gap's denominator when that field has
	// one; a cohort-derived condition (unmatched/n) reports the shipped
	// denominator instead. No count is derived here.
	denominator := in.Shipped.Denominator
	if d := shippedDenominator(in.Shipped.Gaps, shippedField(out.Field)); d > 0 {
		denominator = d
	}
	out.Gaps = append(out.Gaps, ReadinessGap{Field: out.Field, Affected: out.N, Denominator: denominator, Action: out.Action})
	return out
}

// shippedField maps a slot condition to the shipped readiness field whose
// gap it reports: the slot names the condition, the report names the field.
func shippedField(condition string) string {
	switch condition {
	case ReadinessUnknownThinking:
		return "requested_thinking"
	case ReadinessMissingUpstream:
		return "upstream_attribution"
	}
	return condition
}

func shippedAffected(gaps []ReadinessGap, field string) int {
	for _, g := range gaps {
		if g.Field == field {
			return g.Affected
		}
	}
	return 0
}

func shippedDenominator(gaps []ReadinessGap, field string) int {
	for _, g := range gaps {
		if g.Field == field {
			return g.Denominator
		}
	}
	return 0
}

func shippedAction(gaps []ReadinessGap, field string) string {
	for _, g := range gaps {
		if g.Field == field {
			return g.Action
		}
	}
	return ""
}

// compareCommand builds the reproducing command from the flags `compare`
// defines, so the link cannot name a flag that does not exist.
func compareCommand(in ReadinessInputs) string {
	parts := []string{"tokenbadger", "compare", "--grain", "all"}
	if !in.Since.IsZero() {
		parts = append(parts, "--since", in.Since.UTC().Format(time.RFC3339))
	}
	if !in.AsOf.IsZero() {
		parts = append(parts, "--as-of", in.AsOf.UTC().Format(time.RFC3339))
	}
	if in.LeftProvider != "" {
		parts = append(parts, "--left-provider", in.LeftProvider)
	}
	if in.RightProvider != "" {
		parts = append(parts, "--right-provider", in.RightProvider)
	}
	if in.ModelFamily != "" {
		parts = append(parts, "--model-family", in.ModelFamily)
	}
	return "run `" + joinSpace(parts) + "`"
}

func joinSpace(parts []string) string { return strings.Join(parts, " ") }

func joinComma(parts []string) string { return strings.Join(parts, ", ") }

// readinessPair is the ledger's most and least cost-effective pair, the only
// pair whose ordering the slot gates.
func readinessPair(ledger []ModelRow) []ReadinessCohort {
	var rows []ModelRow
	for _, row := range ledger {
		if row.Effective.PerMtok != nil {
			rows = append(rows, row)
		}
	}
	if len(rows) < 2 {
		return nil
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if *rows[i].Effective.PerMtok != *rows[j].Effective.PerMtok {
			return *rows[i].Effective.PerMtok < *rows[j].Effective.PerMtok
		}
		return rows[i].Family < rows[j].Family
	})
	cohort := func(row ModelRow) ReadinessCohort {
		return ReadinessCohort{Family: row.Family, N: row.Speed.N,
			ThinkingKnown: row.Speed.ThinkingKnown, ThinkingUniform: row.Speed.ThinkingKnown}
	}
	return []ReadinessCohort{cohort(rows[0]), cohort(rows[len(rows)-1])}
}

// CounterfactualsFromObservations aggregates rows into a WorkloadShape and
// evaluates baseCard against candidates at parityCacheHitRate (§7.2). Both
// ModelsPayload and `compare` CLI call this single function.
func CounterfactualsFromObservations(rows []local.Observation, baseCard *pricing.Card, candidates []pricing.CandidateCard, parityCacheHitRate *float64) pricing.CounterfactualSuite {
	var resolvedBase pricing.CandidateCard
	if baseCard != nil {
		resolvedBase = baseCard.ToCandidateCard()
	}
	if len(candidates) == 0 {
		candidates = pricing.DefaultCandidateCards()
	}

	if len(rows) == 0 {
		return pricing.CompareCounterfactuals(pricing.WorkloadShape{}, resolvedBase, candidates, parityCacheHitRate)
	}

	var shape pricing.WorkloadShape
	for _, o := range rows {
		if o.Tokens.Input.Value == nil || o.Tokens.Output.Value == nil || o.Tokens.CacheRead.Value == nil {
			return pricing.CompareCounterfactuals(pricing.WorkloadShape{}, resolvedBase, candidates, parityCacheHitRate)
		}
		shape.Input += float64(*o.Tokens.Input.Value)
		shape.Output += float64(*o.Tokens.Output.Value)
		shape.CacheRead += float64(*o.Tokens.CacheRead.Value)
		if o.Tokens.CacheWrite.Value != nil {
			shape.CacheWrite += float64(*o.Tokens.CacheWrite.Value)
		}
	}
	return pricing.CompareCounterfactuals(shape, resolvedBase, candidates, parityCacheHitRate)
}

// PeakScheduleExposuresFromObservations evaluates peak-schedule surcharge
// exposure per provider across rows (§7.2). Both ModelsPayload and `compare`
// CLI call this single function.
func PeakScheduleExposuresFromObservations(rows []local.Observation) []pricing.PeakScheduleExposure {
	byProvider := map[string][]time.Time{}
	for _, o := range rows {
		if o.Provider == "" || o.Time.IsZero() {
			continue
		}
		byProvider[o.Provider] = append(byProvider[o.Provider], o.Time)
	}
	providers := make([]string, 0, len(byProvider))
	for p := range byProvider {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	out := make([]pricing.PeakScheduleExposure, 0, len(providers))
	for _, p := range providers {
		out = append(out, pricing.EvaluatePeakSchedule(p, byProvider[p]))
	}
	return out
}
