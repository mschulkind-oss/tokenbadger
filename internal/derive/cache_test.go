package derive

import (
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// TestCacheRateDenominator pins the one denominator: cached ÷ (input +
// cached), with unavailable-token rows counted rather than zeroed.
func TestCacheRateDenominator(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 4_000_000),
		row("2026-10-11T18:00:00Z", "alpha", "s2", marketRoute, marketModel, 3_000_000, 0, 0),
		// An unpriceable-token row: excluded and counted, never a zero.
		{IdentityKey: "id-null", Disposition: "included", Repo: "alpha",
			Time: briefAt("2026-10-11T19:00:00Z"),
			Tokens: local.Tokens{
				Input:     local.Token{Value: nil},
				CacheRead: local.Token{Value: i64(7)},
			}},
	}}
	got := CacheRate(res, briefWindowBounds())
	if got.Units != 2 || got.UnitsUnavailable != 1 {
		t.Fatalf("units = %d unavailable = %d, want 2/1", got.Units, got.UnitsUnavailable)
	}
	want := float64(4_000_000) / float64(1_000_000+3_000_000+4_000_000) * 100
	if got.Pct == nil || math.Abs(*got.Pct-want) > 1e-9 {
		t.Fatalf("pct = %v, want %v", got.Pct, want)
	}
	if got.Denominator != CacheDenominator {
		t.Fatalf("denominator = %q, want %q", got.Denominator, CacheDenominator)
	}
}

// TestCacheRateNulls names the two null cases instead of reporting 0%.
func TestCacheRateNulls(t *testing.T) {
	got := CacheRate(local.Result{}, briefWindowBounds())
	if got.Pct != nil || got.NullReason != CacheNullNoUnits {
		t.Fatalf("empty window = %+v, want null with %q", got, CacheNullNoUnits)
	}
	got = CacheRate(local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 0, 0, 0),
	}}, briefWindowBounds())
	if got.Pct != nil || got.NullReason != CacheNullZeroDenominator {
		t.Fatalf("zero-token window = %+v, want null with %q", got, CacheNullZeroDenominator)
	}
}

// TestCacheRateTagScopeExcluded checks the tag bounds reach the rate too.
func TestCacheRateTagScopeExcluded(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T09:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000_000, 0, 9_000_000),
	}}
	f := briefWindowBounds()
	f.TagSince = briefAt("2026-10-11T16:00:00Z")
	got := CacheRate(res, f)
	if got.Pct == nil || *got.Pct != 0 {
		t.Fatalf("pct = %v, want 0 over in-tag rows only", got.Pct)
	}
}

func cacheTimePtr(ts string) *time.Time {
	v := briefAt(ts)
	return &v
}

// cacheTrendFixture is the unequal-volume trend fixture: two rows in one
// hour bucket (denominators 20 and 100) and one in the next (1000), plus a
// second day's row for the day-bucket window. A mean-of-buckets rate is
// visibly different from the token-weighted window rate.
func cacheTrendFixture(t *testing.T) (local.Result, Filter) {
	t.Helper()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T00:10:00Z", "alpha", "s1", marketRoute, marketModel, 10, 0, 10),
		row("2026-10-10T00:20:00Z", "alpha", "s2", marketRoute, marketModel, 90, 0, 10),
		row("2026-10-10T01:10:00Z", "alpha", "s3", marketRoute, marketModel, 1_000, 0, 0),
		row("2026-10-11T05:00:00Z", "beta", "s4", marketRoute, marketModel, 500, 0, 500),
		// An unavailable-token row: excluded and counted, never zeroed.
		{IdentityKey: "id-null", Disposition: "included", Repo: "alpha",
			Time:   briefAt("2026-10-10T00:30:00Z"),
			Tokens: local.Tokens{Input: local.Token{Value: nil}, CacheRead: local.Token{Value: i64(7)}}},
	}}
	f := Filter{Since: briefAt("2026-10-10T00:00:00Z"), AsOf: briefAt("2026-10-11T00:00:00Z")}
	return res, f
}

// TestCacheTrendOneDenominator: per bucket the rate is the test's own
// division, the window is the token-weighted division over all rows (not the
// mean of the bucket rates), and the bucket sums are the window sums.
func TestCacheTrendOneDenominator(t *testing.T) {
	res, f := cacheTrendFixture(t)
	got := CacheTrend(res, f)
	if got.BucketWidth != "hour" || len(got.Buckets) != 2 {
		t.Fatalf("bucket_width=%q buckets=%d, want hour/2", got.BucketWidth, len(got.Buckets))
	}
	if got.Denominator != CacheDenominator {
		t.Fatalf("denominator = %q, want %q", got.Denominator, CacheDenominator)
	}
	var cached, input int64
	for _, b := range got.Buckets {
		if b.Cached == nil || b.Input == nil {
			t.Fatalf("bucket %s has nil token sums: %+v", b.Start, b)
		}
		want := float64(*b.Cached) / float64(*b.Cached+*b.Input) * 100
		if b.HitRatePct == nil || math.Abs(*b.HitRatePct-want) > 1e-9 {
			t.Fatalf("bucket %s rate = %v, want %v", b.Start, b.HitRatePct, want)
		}
		if b.Denominator != CacheDenominator {
			t.Fatalf("bucket %s denominator = %q", b.Start, b.Denominator)
		}
		cached += *b.Cached
		input += *b.Input
	}
	if got.Window.Cached == nil || got.Window.Input == nil || *got.Window.Cached != cached || *got.Window.Input != input {
		t.Fatalf("window sums = %+v, want cached %d input %d", got.Window, cached, input)
	}
	wantWindow := float64(cached) / float64(cached+input) * 100
	if got.Window.Pct == nil || math.Abs(*got.Window.Pct-wantWindow) > 1e-9 {
		t.Fatalf("window rate = %v, want %v", got.Window.Pct, wantWindow)
	}
	mean := (float64(20)/120*100 + 0) / 2
	if math.Abs(*got.Window.Pct-mean) < 1e-9 {
		t.Fatalf("window rate equals the mean of buckets (%v): mean-of-buckets implementation", mean)
	}
	if got.Window.Units != 3 || got.Window.UnitsUnavailable != 1 {
		t.Fatalf("window units = %d unavailable = %d, want 3/1", got.Window.Units, got.Window.UnitsUnavailable)
	}

	// The 72h day-bucket window: two days, still token-weighted.
	dayFilter := Filter{Since: briefAt("2026-10-10T00:00:00Z"), AsOf: briefAt("2026-10-13T00:00:00Z")}
	day := CacheTrend(res, dayFilter)
	if day.BucketWidth != "day" || len(day.Buckets) != 2 {
		t.Fatalf("72h bucket_width=%q buckets=%d, want day/2", day.BucketWidth, len(day.Buckets))
	}
	dayWant := float64(20+500) / float64(20+500+1_000+90+10+500) * 100
	if day.Window.Pct == nil || math.Abs(*day.Window.Pct-dayWant) > 1e-9 {
		t.Fatalf("day window rate = %v, want %v", day.Window.Pct, dayWant)
	}
}

// TestCacheTrendBucketingRule pins the shared rule: hour under 48h, day at
// 48h, UTC truncation, the last bucket clipped at as_of, and the same starts
// as the Models mix trend for the same window.
func TestCacheTrendBucketingRule(t *testing.T) {
	res, _ := cacheTrendFixture(t)
	base := briefAt("2026-10-10T00:00:00Z")
	card := streamlakeCard(t)
	subs := []pricing.Subscription{}

	hour := Filter{Since: base, AsOf: base.Add(47*time.Hour + 59*time.Minute)}
	if got := CacheTrend(res, hour).BucketWidth; got != "hour" {
		t.Fatalf("47h59m bucket_width = %q, want hour", got)
	}
	day := Filter{Since: base, AsOf: base.Add(48 * time.Hour)}
	trend, mix := CacheTrend(res, day), ModelMix(res, day, &card, subs)
	if trend.BucketWidth != "day" {
		t.Fatalf("48h bucket_width = %q, want day", trend.BucketWidth)
	}
	if len(trend.Buckets) != len(mix.Buckets) {
		t.Fatalf("trend buckets = %d, mix buckets = %d", len(trend.Buckets), len(mix.Buckets))
	}
	for i := range trend.Buckets {
		if trend.Buckets[i].Start != mix.Buckets[i].Start {
			t.Fatalf("bucket %d start = %q, mix = %q", i, trend.Buckets[i].Start, mix.Buckets[i].Start)
		}
	}
	clipped := Filter{Since: base, AsOf: base.Add(90 * time.Minute)}
	cm := CacheTrend(res, clipped)
	if len(cm.Buckets) != 2 || cm.Buckets[1].End != "2026-10-10T01:30:00Z" {
		t.Fatalf("clipped buckets = %+v, want last end at as_of", cm.Buckets)
	}
}

// TestCacheSplitSharesTrendAxis: the split carries exactly the trend's
// buckets in order, and each bar's two token sums are its denominator.
func TestCacheSplitSharesTrendAxis(t *testing.T) {
	res, f := cacheTrendFixture(t)
	trend := CacheTrend(res, f)
	if len(trend.Split) != len(trend.Buckets) {
		t.Fatalf("split bars = %d, trend buckets = %d", len(trend.Split), len(trend.Buckets))
	}
	for i := range trend.Buckets {
		bar, bucket := trend.Split[i], trend.Buckets[i]
		if bar.Start != bucket.Start || bar.End != bucket.End {
			t.Fatalf("bar %d bounds %s..%s, trend %s..%s", i, bar.Start, bar.End, bucket.Start, bucket.End)
		}
		if bar.Cached == nil || bar.Input == nil || bucket.Cached == nil || bucket.Input == nil {
			t.Fatalf("bar %d has nil sums", i)
		}
		if *bar.Cached+*bar.Input != *bucket.Cached+*bucket.Input {
			t.Fatalf("bar %d total %d != trend denominator %d", i,
				*bar.Cached+*bar.Input, *bucket.Cached+*bucket.Input)
		}
	}
	// The last bucket is clipped at as_of on both renderings.
	clipped := Filter{Since: briefAt("2026-10-10T00:00:00Z"), AsOf: briefAt("2026-10-10T01:30:00Z")}
	cm := CacheTrend(res, clipped)
	last := cm.Split[len(cm.Split)-1]
	if last.End != "2026-10-10T01:30:00Z" {
		t.Fatalf("split last end = %q, want as_of", last.End)
	}
}

// TestCacheTagScopeRecomputes: one tag's bounds reach every bucket and the
// window rate is the in-tag rows only.
func TestCacheTagScopeRecomputes(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T09:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000, 0, 0),
		row("2026-10-11T17:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000, 0, 9_000),
	}}
	f := Filter{Since: briefAt("2026-10-11T00:00:00Z"), AsOf: briefAt("2026-10-11T23:00:00Z"),
		TagSince: briefAt("2026-10-11T16:00:00Z"), TagUntil: briefAt("2026-10-11T23:00:00Z")}
	got := CacheTrend(res, f)
	if len(got.Buckets) != 1 {
		t.Fatalf("buckets = %d, want the one in-tag bucket", len(got.Buckets))
	}
	if got.Buckets[0].Start != "2026-10-11T17:00:00Z" {
		t.Fatalf("bucket start = %q, want the in-tag row's bucket", got.Buckets[0].Start)
	}
	if got.Window.Pct == nil || *got.Window.Pct != 90 {
		t.Fatalf("window rate = %v, want 90 over the in-tag row only", got.Window.Pct)
	}
}

// TestCacheMultiTagNeverBlends: two tags produce no single window rate and
// one aggregate per tag, each over its own rows.
func TestCacheMultiTagNeverBlends(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T09:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000, 0, 0),
		row("2026-10-11T17:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000, 0, 9_000),
	}}
	card := streamlakeCard(t)
	f := Filter{Since: briefAt("2026-10-11T00:00:00Z"), AsOf: briefAt("2026-10-11T23:00:00Z"),
		TagSince: briefAt("2026-10-11T08:00:00Z"), TagUntil: briefAt("2026-10-11T23:00:00Z")}
	in := CacheInputs{
		TagSlugs: []string{"cold", "hot"},
		Tags: []TagRef{
			{Slug: "cold", Since: briefAt("2026-10-11T08:00:00Z"), Until: cacheTimePtr("2026-10-11T12:00:00Z")},
			{Slug: "hot", Since: briefAt("2026-10-11T16:00:00Z"), Until: cacheTimePtr("2026-10-11T23:00:00Z")},
		},
		FlappingByTag: map[string]FlappingStats{
			"cold": {Sessions: 2, SessionsMulti: 0, Switches: 0},
			"hot":  {Sessions: 3, SessionsMulti: 2, Switches: 1},
		},
	}
	got := Cache(res, f, &card, nil, in)
	if got.Window.Pct != nil || got.Window.NullReason != CacheNullMultiTag {
		t.Fatalf("window = %+v, want nil with %q", got.Window, CacheNullMultiTag)
	}
	if len(got.PerTag) != 2 {
		t.Fatalf("per_tag = %d, want one entry per slug", len(got.PerTag))
	}
	bySlug := map[string]TagAggregate{}
	for _, tag := range got.PerTag {
		bySlug[tag.Slug] = tag
	}
	if r := bySlug["cold"].Rate; r.Pct == nil || *r.Pct != 0 {
		t.Fatalf("cold rate = %+v, want 0 over its own row", r)
	}
	if r := bySlug["hot"].Rate; r.Pct == nil || *r.Pct != 90 {
		t.Fatalf("hot rate = %+v, want 90 over its own row", r)
	}
	if len(got.Flapping.PerTag) != 2 {
		t.Fatalf("flapping per_tag = %d, want one per slug", len(got.Flapping.PerTag))
	}
	for _, tag := range got.Flapping.PerTag {
		if tag.Slug == "hot" && (tag.SessionsTotal != 3 || tag.SessionsMultiProvider != 2) {
			t.Fatalf("hot flapping = %+v", tag)
		}
	}
}

// TestCacheAssemblerOnePass: every sub-payload examined the assembler's one
// additive row set, so no sub-function re-filters a different population.
func TestCacheAssemblerOnePass(t *testing.T) {
	res, f := cacheTrendFixture(t)
	card := streamlakeCard(t)
	got := Cache(res, f, &card, nil, CacheInputs{})
	want := got.MatchedRows()
	if want != 4 {
		t.Fatalf("assembler matched = %d, want the four additive rows", want)
	}
	if got.CacheTrendPayload.MatchedRows() != want || got.Savings.MatchedRows() != want || got.Flapping.MatchedRows() != want {
		t.Fatalf("sub-payload matched = trend %d savings %d flapping %d, want %d",
			got.CacheTrendPayload.MatchedRows(), got.Savings.MatchedRows(), got.Flapping.MatchedRows(), want)
	}
}
