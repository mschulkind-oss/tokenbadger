package derive

import (
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// CacheDenominator is the one cache-hit denominator (catalog entry 6): the
// cached share of input that includes it. The rival aggregate accumulation
// (input + output + cache_read) is a different number and is not replaced
// here; R4/R6 remove it.
const CacheDenominator = "cached/(input+cached)"

// CacheHitRate is one window's cache hit rate. A row whose input or cached
// token field is unavailable is excluded and counted, never treated as zero.
type CacheHitRate struct {
	Pct              *float64 `json:"pct"`
	Cached           *int64   `json:"cached"`
	Input            *int64   `json:"input"`
	Denominator      string   `json:"denominator"`
	Units            int      `json:"units"`
	UnitsUnavailable int      `json:"units_unavailable"`
	NullReason       string   `json:"null_reason,omitempty"`
}

// CacheRateNullReasons name why a rate is null instead of invented.
const (
	CacheNullNoUnits         = "no_units_with_token_fields"
	CacheNullZeroDenominator = "zero_denominator"
	// CacheNullMultiTag replaces the window rate when the scope names more
	// than one tag: differently-tagged regimes are never blended into one
	// stability number (PA-6).
	CacheNullMultiTag = "multi_tag_scope"
)

// cacheSums accumulates the one denominator over additive rows: cached and
// input tokens from rows where both are known. A row with either unknown is
// excluded and counted, never treated as zero.
type cacheSums struct {
	cached, input      int64
	units, unavailable int
	mixedGrains        bool
}

func cacheSumsOf(rows []local.Observation) cacheSums {
	var s cacheSums
	if rowsHaveMixedGrains(rows) {
		s.mixedGrains = true
		return s
	}
	for _, o := range rows {
		if o.Tokens.Input.Value == nil || o.Tokens.CacheRead.Value == nil {
			s.unavailable++
			continue
		}
		s.cached += *o.Tokens.CacheRead.Value
		s.input += *o.Tokens.Input.Value
		s.units++
	}
	return s
}

// rate is the one spelling of the denominator: cached ÷ (input + cached),
// with the two null reasons and no mean-of-buckets shortcut.
func (s cacheSums) rate() CacheHitRate {
	out := CacheHitRate{Denominator: CacheDenominator, Units: s.units, UnitsUnavailable: s.unavailable}
	if s.mixedGrains {
		out.NullReason = "mixed_grains_not_pooled"
		return out
	}
	if s.units == 0 {
		out.NullReason = CacheNullNoUnits
		return out
	}
	cached, input := s.cached, s.input
	out.Cached, out.Input = &cached, &input
	denom := input + cached
	if denom == 0 {
		out.NullReason = CacheNullZeroDenominator
		return out
	}
	pct := float64(cached) / float64(denom) * 100
	out.Pct = &pct
	return out
}

// CacheRate is catalog entry 6: the canonical cache hit rate over a filter's
// matched rows. Every consumer (Brief, R4's trend) reads this one number.
func CacheRate(res local.Result, f Filter) CacheHitRate {
	return cacheSumsOf(additiveRows(res, f)).rate()
}

// Input conventions a row's tokens can follow. Additive transcript
// observations report input including cached; SDK evidence normalizes to
// excludes_cached and is a separate nonadditive series that never enters a
// bucket, so a bucket can only mix them if a row set does.
const (
	InputIncludesCached = "includes_cached"
	InputExcludesCached = "excludes_cached"
)

// cacheInputConvention labels one row's input convention from its grain; it
// never re-derives tokens.
func cacheInputConvention(o local.Observation) string {
	if len(o.Grain) >= 3 && o.Grain[:3] == "sdk" {
		return InputExcludesCached
	}
	return InputIncludesCached
}

// CacheBucket is one bucket of the hit-rate trend and, unchanged, one bar of
// the total-vs-uncached split: one struct, one pass, so the split's total
// cannot drift from the line's denominator (PA-5).
type CacheBucket struct {
	Start            string   `json:"start"`
	End              string   `json:"end"`
	Cached           *int64   `json:"cached_input_tokens"`
	Input            *int64   `json:"uncached_input_tokens"`
	HitRatePct       *float64 `json:"hit_rate_pct"`
	Denominator      string   `json:"denominator"`
	Units            int      `json:"units"`
	UnitsUnavailable int      `json:"units_unavailable"`
	NullReason       string   `json:"null_reason,omitempty"`
	InputConvention  string   `json:"input_convention,omitempty"`
	MixedConventions bool     `json:"mixed_conventions,omitempty"`
}

// TagAggregate is one named tag regime's own window rate: the multi-tag
// answer, side by side with its siblings, never blended into one number.
type TagAggregate struct {
	Slug  string       `json:"slug"`
	Label string       `json:"label,omitempty"`
	Since string       `json:"since,omitempty"`
	Until string       `json:"until,omitempty"`
	Rate  CacheHitRate `json:"rate"`
}

// CacheTrendPayload is catalog entry 6 over one window: the trend line, the
// split's bars (the same buckets), the token-weighted window rate and, for a
// multi-tag scope, one aggregate per tag.
type CacheTrendPayload struct {
	BucketWidth string         `json:"bucket_width"`
	Denominator string         `json:"denominator"`
	Buckets     []CacheBucket  `json:"buckets"`
	Split       []CacheBucket  `json:"split"`
	Window      CacheHitRate   `json:"window"`
	PerTag      []TagAggregate `json:"per_tag,omitempty"`
	// Bands are the trend's shaded tag ranges, and Window is the axis they
	// and the buckets share (the payload states its own bounds, so a band's
	// layout never needs the client's clock).
	Bands []TagBand `json:"bands"`
	Axis  Window    `json:"axis"`
	Empty bool      `json:"empty"`

	matched int
}

// MatchedRows is the number of additive rows the trend examined.
func (t CacheTrendPayload) MatchedRows() int { return t.matched }

// CacheTrend buckets the additive rows with R3's one bucketing rule and reads
// the window rate from all of them, never from a mean of bucket rates.
func CacheTrend(res local.Result, f Filter) CacheTrendPayload {
	return cacheTrendOf(additiveRows(res, f), f)
}

// cacheTrendOf is CacheTrend over rows the assembler already filtered, so the
// assembler makes exactly one additive pass.
func cacheTrendOf(rows []local.Observation, f Filter) CacheTrendPayload {
	width, widthName := bucketWidth(f)
	out := CacheTrendPayload{
		BucketWidth: widthName, Denominator: CacheDenominator,
		Buckets: []CacheBucket{}, Split: []CacheBucket{},
		Bands: []TagBand{}, Axis: windowOf(f),
		Window: cacheSumsOf(rows).rate(), matched: len(rows),
	}
	if f.Since.IsZero() || f.AsOf.IsZero() || !f.Since.Before(f.AsOf) {
		out.Empty = len(rows) == 0
		return out
	}
	byStart := map[time.Time][]local.Observation{}
	starts := make([]time.Time, 0, len(rows))
	for _, o := range rows {
		start := bucketStart(o.Time, width)
		if _, ok := byStart[start]; !ok {
			starts = append(starts, start)
		}
		byStart[start] = append(byStart[start], o)
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
	for _, start := range starts {
		bucketRows := byStart[start]
		sums := cacheSumsOf(bucketRows)
		rate := sums.rate()
		b := CacheBucket{
			Start: formatInstant(start), End: formatInstant(bucketEnd(start, width, f)),
			Cached: rate.Cached, Input: rate.Input, HitRatePct: rate.Pct,
			Denominator: CacheDenominator, Units: sums.units, UnitsUnavailable: sums.unavailable,
			NullReason: rate.NullReason,
		}
		conventions := map[string]int{}
		for _, o := range bucketRows {
			conventions[cacheInputConvention(o)]++
		}
		switch len(conventions) {
		case 1:
			for name := range conventions {
				b.InputConvention = name
			}
		default:
			b.MixedConventions = len(conventions) > 1
		}
		out.Buckets = append(out.Buckets, b)
	}
	// The split is the same buckets: one accumulation, two renderings.
	out.Split = out.Buckets
	out.Empty = len(out.Buckets) == 0
	return out
}

// tagAggregate is one tag's own window rate over the assembler's rows. The
// tag's range is clipped to the resolved window, and only that tag's rows
// join its sum.
func tagAggregate(rows []local.Observation, f Filter, tag TagRef) TagAggregate {
	since, until := f.Since, f.AsOf
	if tag.Since.After(since) {
		since = tag.Since
	}
	if tag.Until != nil && (until.IsZero() || tag.Until.Before(until)) {
		until = *tag.Until
	}
	var inTag []local.Observation
	for _, o := range rows {
		if !since.IsZero() && o.Time.Before(since) {
			continue
		}
		if !until.IsZero() && o.Time.After(until) {
			continue
		}
		inTag = append(inTag, o)
	}
	out := TagAggregate{Slug: tag.Slug, Label: tag.Label, Rate: cacheSumsOf(inTag).rate()}
	if !since.IsZero() {
		out.Since = formatInstant(since)
	}
	if !until.IsZero() {
		out.Until = formatInstant(until)
	}
	return out
}
