package derive

// R4 Cache surface cases: savings (catalog 7), flapping (catalog 8),
// first-seen reuse and the cold-heavy ranking. Every expectation is either a
// relation the plan names or a value recomputed from these fixture rows; no
// rate, dollar or percentage is typed in as the payload's own answer.

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func cacheWindow() Filter {
	return Filter{Since: briefAt("2026-10-10T00:00:00Z"), AsOf: briefAt("2026-10-12T00:00:00Z")}
}

// TestCacheSavingsRateDelta: savings equal the test's own Σcached ×
// (uncached − cached) ÷ 1e6 at the payload's own card version.
func TestCacheSavingsRateDelta(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 400_000),
		row("2026-10-10T02:00:00Z", "alpha", "s2", marketRoute, marketModel, 500_000, 0, 100_000),
	}}
	card := streamlakeCard(t)
	got := CacheSavings(additiveRows(res, cacheWindow()), &card, nil)
	if got.RateCardVersion == "" {
		t.Fatal("rate_card_version is empty")
	}
	resolved, err := pricing.ResolveCard(got.RateCardVersion)
	if err != nil {
		t.Fatalf("payload card version does not resolve: %v", err)
	}
	want := (400_000.0*(resolved.InputPerM-resolved.CacheReadPerM) +
		100_000.0*(resolved.InputPerM-resolved.CacheReadPerM)) / 1e6
	if got.ActualUSD == nil || math.Abs(*got.ActualUSD-want) > 1e-12 {
		t.Fatalf("actual savings = %v, want %v", got.ActualUSD, want)
	}
	if got.CachedTokens != 500_000 {
		t.Fatalf("cached_tokens = %d, want 500000", got.CachedTokens)
	}
	if got.ShadowUSD != nil {
		t.Fatalf("shadow savings = %v, want nil under the capacity model", *got.ShadowUSD)
	}
	if got.ShadowNullReason != ShadowNullNoCacheRate {
		t.Fatalf("shadow_null_reason = %q", got.ShadowNullReason)
	}
}

// TestCacheSavingsExcludesUnknownRate: an unknown-rate model is excluded from
// the sum, named, counted and never rendered as $0.
func TestCacheSavingsExcludesUnknownRate(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 400_000),
		row("2026-10-10T02:00:00Z", "beta", "s2", "", "mystery-model", 1_000, 0, 1_000),
	}}
	card := streamlakeCard(t)
	got := CacheSavings(additiveRows(res, cacheWindow()), &card, nil)
	if got.ExcludedCachedTokens != 1_000 {
		t.Fatalf("excluded_cached_tokens = %d, want the unknown model's 1000", got.ExcludedCachedTokens)
	}
	if len(got.ExcludedModels) != 1 || got.ExcludedModels[0] != "mystery-model" {
		t.Fatalf("excluded_models = %v, want [mystery-model]", got.ExcludedModels)
	}
	want := 400_000.0 * (card.InputPerM - card.CacheReadPerM) / 1e6
	if got.ActualUSD == nil || math.Abs(*got.ActualUSD-want) > 1e-12 {
		t.Fatalf("actual savings = %v, want the known row only (%v)", got.ActualUSD, want)
	}
	if !strings.Contains(got.Caption, "rate unknown") {
		t.Fatalf("caption %q does not name the unknown rate", got.Caption)
	}
	if got.CachedTokens != 400_000 {
		t.Fatalf("cached_tokens = %d, want the known row only", got.CachedTokens)
	}
}

// TestCacheSavingsReportedBillExcluded: a bill already reflects caching, so
// it contributes no card delta and is counted.
func TestCacheSavingsReportedBillExcluded(t *testing.T) {
	bill := "0.0012"
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 400_000),
		{
			IdentityKey: "billed", Disposition: "included", Repo: "alpha",
			Model: marketModel, Provider: marketRoute, Time: briefAt("2026-10-10T02:00:00Z"),
			ActualUSD: &bill,
			Tokens:    local.Tokens{Input: local.Token{Value: i64(1_000_000)}, CacheRead: local.Token{Value: i64(900_000)}},
		},
	}}
	card := streamlakeCard(t)
	got := CacheSavings(additiveRows(res, cacheWindow()), &card, nil)
	if got.ExcludedReportedRows != 1 {
		t.Fatalf("excluded_reported_rows = %d, want 1", got.ExcludedReportedRows)
	}
	if got.CachedTokens != 400_000 {
		t.Fatalf("cached_tokens = %d, want only the card-priced row", got.CachedTokens)
	}
}

// TestCacheSavingsShadowNull: subscription rows never take the card rate, so
// the shadow figure is null with the capacity-model reason (PA-2).
func TestCacheSavingsShadowNull(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "s1", "codex", "gpt-5.1-codex", 2_000_000, 0, 1_000_000),
	}}
	card := streamlakeCard(t)
	got := CacheSavings(additiveRows(res, cacheWindow()), &card, nil)
	if got.ShadowUSD != nil || got.ShadowNullReason != ShadowNullNoCacheRate {
		t.Fatalf("shadow = %v reason %q, want nil with %q", got.ShadowUSD, got.ShadowNullReason, ShadowNullNoCacheRate)
	}
	if got.SubscriptionRows != 1 {
		t.Fatalf("subscription_rows = %d, want 1", got.SubscriptionRows)
	}
	if got.CachedTokens != 0 {
		t.Fatalf("cached_tokens = %d, want no card delta on subscription tokens", got.CachedTokens)
	}
}

// flappingStatsOf maps provider's switching analysis into the typed input the
// same way the caller does: five fields, no second derivation.
func flappingStatsOf(gens []*provider.UpstreamGeneration) FlappingStats {
	s := provider.AnalyzeSwitching(gens, provider.EraAll)
	return FlappingStats{
		Sessions: s.Sessions, SessionsMulti: s.SessionsWithMultipleProviders,
		Switches: s.TotalSwitches, SwitchesPerSession: s.SwitchesPerSession,
		EmptySessionCount: s.EmptySessionCount, DayPrecisionRecords: s.DayPrecisionRecords,
		Caveat: s.SwitchesCaveat,
	}
}

// TestCacheFlappingLeadAndLowerBound: the order-free multi-provider count
// leads, the adjacent switch count is the test's own lower bound, and the
// caveat names both the lower bound and the day precision.
func TestCacheFlappingLeadAndLowerBound(t *testing.T) {
	day := briefAt("2026-10-10T00:00:00Z")
	gens := []*provider.UpstreamGeneration{
		{GenerationID: "1", SessionID: "s1", Provider: "alpha", Model: "m", CreatedAt: day},
		{GenerationID: "2", SessionID: "s2", Provider: "alpha", Model: "m", CreatedAt: day},
		{GenerationID: "3", SessionID: "s2", Provider: "beta", Model: "m", CreatedAt: day},
		{GenerationID: "4", SessionID: "", Provider: "alpha", Model: "m", CreatedAt: day},
	}
	in := CacheInputs{Upstream: true, Flapping: flappingStatsOf(gens)}
	got := CacheFlapping(nil, cacheWindow(), in)
	if got.SessionsTotal != 2 || got.SessionsMultiProvider != 1 {
		t.Fatalf("sessions total/multi = %d/%d, want 2/1", got.SessionsTotal, got.SessionsMultiProvider)
	}
	if got.MultiRatioPct == nil || math.Abs(*got.MultiRatioPct-50) > 1e-9 {
		t.Fatalf("multi_ratio_pct = %v, want 50", got.MultiRatioPct)
	}
	if got.SwitchesLowerBound != 1 {
		t.Fatalf("switches_lower_bound = %d, want the one adjacent change", got.SwitchesLowerBound)
	}
	if got.EmptySessionCount != 1 {
		t.Fatalf("empty_session_count = %d, want 1", got.EmptySessionCount)
	}
	// The caveat is provider's own string, never reworded: it names the
	// order-dependent lower bound and the day-precision share.
	if !strings.Contains(got.SwitchesCaveat, provider.SwitchesOrderCaveat) || !strings.Contains(got.SwitchesCaveat, "day-precision") {
		t.Fatalf("caveat %q does not carry provider's lower-bound wording and day precision", got.SwitchesCaveat)
	}
	if !strings.Contains(got.SwitchesLabel, "lower bound") || !strings.Contains(got.SwitchesLabel, "day-precision") {
		t.Fatalf("label %q does not name the lower bound and day precision", got.SwitchesLabel)
	}
	// Field order: the lead metric sorts before the labeled lower bound.
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	lead, bound := strings.Index(text, `"sessions_multi_provider"`), strings.Index(text, `"switches_lower_bound"`)
	if lead < 0 || bound < 0 || lead > bound {
		t.Fatalf("payload order puts the lower bound before the lead metric: %s", text)
	}
}

// TestCacheFlappingZeroSessions: zero keyed sessions is a null ratio with its
// reason; an unreadable log is an omission with its reason, never zeros.
func TestCacheFlappingZeroSessions(t *testing.T) {
	got := CacheFlapping(nil, cacheWindow(), CacheInputs{Upstream: true})
	if got.MultiRatioPct != nil || got.NullReason != CacheNullNoSessions {
		t.Fatalf("zero sessions = %+v, want a null ratio with %q", got, CacheNullNoSessions)
	}
	unreadable := CacheFlapping(nil, cacheWindow(), CacheInputs{})
	if unreadable.Omitted != CacheOmitGenerationsUnreadable {
		t.Fatalf("omitted = %q, want %q", unreadable.Omitted, CacheOmitGenerationsUnreadable)
	}
	if unreadable.MultiRatioPct != nil {
		t.Fatalf("unreadable log invented a ratio: %v", *unreadable.MultiRatioPct)
	}
}

// TestCacheCandidatesNote: the tier-2 note is the design's sentence verbatim
// and nothing in R4 claims an impact.
func TestCacheCandidatesNote(t *testing.T) {
	got := CacheFlapping(nil, cacheWindow(), CacheInputs{Upstream: true})
	if got.CandidatesNote != CandidatesNote {
		t.Fatalf("candidates_note = %q", got.CandidatesNote)
	}
	if !strings.Contains(got.CandidatesNote, "suggest, not prove") {
		t.Fatalf("candidates_note is not the design sentence: %q", got.CandidatesNote)
	}
	if got.ImpactClaimable || got.ImpactReason != ImpactReasonNoSessionRoute {
		t.Fatalf("impact = %v/%q, want false/%q", got.ImpactClaimable, got.ImpactReason, ImpactReasonNoSessionRoute)
	}
}

// TestCacheFirstSeenReusesBriefDerivation: Cache's list and Brief's
// new-provider event agree on keys and days for the same generations.
func TestCacheFirstSeenReusesBriefDerivation(t *testing.T) {
	f := cacheWindow()
	gens := []GenerationDay{
		{Provider: "old", Model: "m", Day: briefAt("2026-10-05T00:00:00Z")},
		{Provider: "old", Model: "m", Day: briefAt("2026-10-10T00:00:00Z")},
		{Provider: "new", Model: "m2", Day: briefAt("2026-10-11T00:00:00Z")},
	}
	rows := FirstSeenProviders(gens, f)
	if len(rows) != 1 || rows[0].Provider != "new" || rows[0].Model != "m2" || !rows[0].DayPrecision {
		t.Fatalf("first seen = %+v, want only new|m2", rows)
	}
	card := streamlakeCard(t)
	brief := Brief(local.Result{}, f, &card, nil, BriefInputs{Generations: gens})
	var events []BriefEvent
	for _, e := range brief.Events {
		if e.Type == EventNewProviderFirst {
			events = append(events, e)
		}
	}
	if len(events) != len(rows) {
		t.Fatalf("brief events = %d, cache rows = %d", len(events), len(rows))
	}
	for i, e := range events {
		if e.Key != rows[i].Provider+"|"+rows[i].Model || e.Time != rows[i].Day {
			t.Fatalf("event %+v disagrees with cache row %+v", e, rows[i])
		}
	}
}

// TestColdHeavyFloor: the PD output floor is read from the constant, sessions
// below it or with unknown output are counted and never ranked, and the order
// is rate asc, cached desc, key asc.
func TestColdHeavyFloor(t *testing.T) {
	atFloor := row("2026-10-10T01:00:00Z", "alpha", "atfloor", marketRoute, marketModel, 100, MinOutputTokens, 10)
	high := row("2026-10-10T02:00:00Z", "alpha", "high", marketRoute, marketModel, 100, 2_000, 90)
	low := row("2026-10-10T03:00:00Z", "alpha", "low", marketRoute, marketModel, 100, MinOutputTokens-1, 0)
	unknown := row("2026-10-10T04:00:00Z", "alpha", "unk", marketRoute, marketModel, 100, 5_000, 0)
	unknown.Tokens.Output = local.Token{Value: nil}
	noSession := row("2026-10-10T05:00:00Z", "alpha", "", marketRoute, marketModel, 100, 5_000, 0)
	rows := additiveRows(local.Result{Observations: []local.Observation{atFloor, high, low, unknown, noSession}}, cacheWindow())
	got := coldHeavy(rows, cacheWindow(), nil)
	if got.FloorTokens != MinOutputTokens {
		t.Fatalf("floor = %d, want the PD constant %d", got.FloorTokens, MinOutputTokens)
	}
	if got.BelowFloor != 1 || got.OutputUnknown != 1 || got.RowsWithoutSession != 1 {
		t.Fatalf("counts below/unknown/no-session = %d/%d/%d, want 1/1/1",
			got.BelowFloor, got.OutputUnknown, got.RowsWithoutSession)
	}
	if len(got.Rows) != 2 {
		t.Fatalf("ranked rows = %d, want atfloor and high", len(got.Rows))
	}
	if got.Rows[0].Key != HashedSessionKey("atfloor") || got.Rows[1].Key != HashedSessionKey("high") {
		t.Fatalf("order = %s,%s, want atfloor then high (rate asc)", got.Rows[0].Key, got.Rows[1].Key)
	}
	for _, row := range got.Rows {
		if row.Key == HashedSessionKey("unk") || row.Key == HashedSessionKey("low") {
			t.Fatalf("unrankable session %s ranked", row.Key)
		}
		if row.Link == "" || !strings.HasPrefix(row.Link, "#/sessions") {
			t.Fatalf("row link = %q, want the canonical #/sessions scope", row.Link)
		}
	}
}

// TestColdHeavyMultiProviderSession: a session touching two providers names
// both, sorted, and is never attributed to one.
func TestColdHeavyMultiProviderSession(t *testing.T) {
	rows := additiveRows(local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "multi", "zeta-provider", marketModel, 100, 2_000, 10),
		row("2026-10-10T02:00:00Z", "alpha", "multi", "alpha-provider", marketModel, 100, 2_000, 10),
	}}, cacheWindow())
	got := coldHeavy(rows, cacheWindow(), nil)
	if len(got.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(got.Rows))
	}
	row := got.Rows[0]
	if row.Provider != nil {
		t.Fatalf("provider = %q, want null for a multi-provider session", *row.Provider)
	}
	if len(row.Providers) != 2 || row.Providers[0] != "alpha-provider" || row.Providers[1] != "zeta-provider" {
		t.Fatalf("providers = %v, want both sorted", row.Providers)
	}
}

// TestCacheBandsClippedToWindow: a band is one current record clipped to the
// window, an empty clipped range produces no band, and overlapping tags stay
// two regions in slug order.
func TestCacheBandsClippedToWindow(t *testing.T) {
	f := cacheWindow()
	inside := briefAt("2026-10-11T06:00:00Z")
	closed := briefAt("2026-10-11T12:00:00Z")
	before := briefAt("2026-10-09T00:00:00Z")
	after := briefAt("2026-10-13T00:00:00Z")
	tags := []TagRef{
		{Slug: "zeta", Label: "Zeta", Since: briefAt("2026-10-10T12:00:00Z")},
		{Slug: "alpha", Label: "Alpha", Since: before, Until: &closed},
		{Slug: "gone", Label: "Gone", Since: before, Until: &before},
		{Slug: "future", Label: "Future", Since: after},
		{Slug: "overlap", Label: "Overlap", Since: inside, Until: &after},
	}
	got := CacheBands(tags, f)
	if len(got) != 3 {
		t.Fatalf("bands = %d (%+v), want 3: zeta, alpha, overlap", len(got), got)
	}
	if got[0].Slug != "alpha" || got[1].Slug != "overlap" || got[2].Slug != "zeta" {
		t.Fatalf("order = %s,%s,%s, want slug order", got[0].Slug, got[1].Slug, got[2].Slug)
	}
	// A record opening before the window is clipped to the window's start.
	if got[0].Since != "2026-10-10T00:00:00Z" || got[0].Until != "2026-10-11T12:00:00Z" {
		t.Fatalf("alpha band = %s..%s, want the window start and the record's until", got[0].Since, got[0].Until)
	}
	// A record closing after the window is clipped to the window's end.
	if got[1].Since != "2026-10-11T06:00:00Z" || got[1].Until != "2026-10-12T00:00:00Z" {
		t.Fatalf("overlap band = %s..%s, want the record's since and the window end", got[1].Since, got[1].Until)
	}
	// An open record is clipped to the window end.
	if got[2].Since != "2026-10-10T12:00:00Z" || got[2].Until != "2026-10-12T00:00:00Z" {
		t.Fatalf("zeta band = %s..%s, want the record's since and the window end", got[2].Since, got[2].Until)
	}
	for _, band := range got {
		if band.Slug == "gone" || band.Slug == "future" {
			t.Fatalf("empty clipped range produced band %s", band.Slug)
		}
	}
}

// TestCachePayloadStatesItsAxis: the trend's axis is the resolved window, so a
// band's layout never needs the client's clock.
func TestCachePayloadStatesItsAxis(t *testing.T) {
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000, 10, 400),
	}}
	p := Cache(res, cacheWindow(), nil, nil, CacheInputs{})
	if p.Axis.Since != "2026-10-10T00:00:00Z" || p.Axis.AsOf != "2026-10-12T00:00:00Z" {
		t.Fatalf("axis = %+v, want the filter's bounds", p.Axis)
	}
	if p.Bands == nil {
		t.Fatal("bands is nil; the wire shape must carry an empty array, not null")
	}
}

// TestCacheSavingsCountsUnknownRegimeRows: an unclassifiable row is counted
// whether or not its cached tokens are known. Before this counter the
// nil-token row left no trace, so the dispositions stopped adding up to
// matched (live: 113,395 ≠ the counted buckets).
func TestCacheSavingsCountsUnknownRegimeRows(t *testing.T) {
	unknownNoTokens := local.Observation{
		IdentityKey: "unknown-nil", Disposition: "included", Repo: "alpha",
		Model: "mystery-model", Time: briefAt("2026-10-10T03:00:00Z"),
		Tokens: local.Tokens{
			Input:  local.Token{Value: i64(1_000_000)},
			Output: local.Token{Value: i64(1_000)},
		},
	}
	res := local.Result{Observations: []local.Observation{
		row("2026-10-10T01:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 400_000),
		row("2026-10-10T02:00:00Z", "beta", "s2", "", "mystery-model", 1_000, 0, 1_000),
		unknownNoTokens,
	}}
	card := streamlakeCard(t)
	got := CacheSavings(additiveRows(res, cacheWindow()), &card, nil)
	if got.ExcludedRegimeUnknownRows != 2 {
		t.Fatalf("excluded_regime_unknown_rows = %d, want 2 (one with cache tokens, one without)", got.ExcludedRegimeUnknownRows)
	}
	if got.ExcludedCachedTokens != 1_000 {
		t.Fatalf("excluded_cached_tokens = %d, want only the row whose tokens are known", got.ExcludedCachedTokens)
	}
	if got.MatchedRows() != 3 {
		t.Fatalf("matched = %d, want the 3 rows the window examined", got.MatchedRows())
	}
	if len(got.ExcludedModels) != 1 || got.ExcludedModels[0] != "mystery-model" {
		t.Fatalf("excluded_models = %v, want [mystery-model]", got.ExcludedModels)
	}
}

func TestCacheFailoverTraps(t *testing.T) {
	diObs := row("2026-10-10T01:00:00Z", "alpha", "s-failover", "deepinfra", marketModel, 1000, 500, 0)
	diObs.Grain = "tokstats"
	okTTFT := 1_200.0
	okE2E := int64(5_000)
	diObs.TokStats = &local.TokStats{FirstDeltaMS: &okTTFT, E2EMS: &okE2E}

	cfObs := row("2026-10-10T01:05:00Z", "alpha", "s-failover", "cloudflare", marketModel, 1000, 500, 0)
	cfObs.Grain = "tokstats"
	stallTTFT := 140_000.0
	stallE2E := int64(145_000)
	cfObs.TokStats = &local.TokStats{FirstDeltaMS: &stallTTFT, E2EMS: &stallE2E}

	sdkTTFT := 95_000.0
	sdkCompleted := 100_000.0
	res := local.Result{
		Observations: []local.Observation{diObs, cfObs},
		SDKObservations: []local.SDKObservation{
			{
				Key:            "sdk-trap",
				RunKey:         "run-trap",
				Repo:           "alpha",
				Provider:       "cloudflare",
				Model:          marketModel,
				Outcome:        "success",
				Time:           briefAt("2026-10-10T01:10:00Z"),
				FirstContentMS: &sdkTTFT,
				CompletedMS:    &sdkCompleted,
			},
		},
	}
	c := streamlakeCard(t)
	got := Cache(res, cacheWindow(), &c, nil, CacheInputs{Upstream: true})
	if len(got.Flapping.FailoverTraps) != 2 {
		t.Fatalf("failover_traps = %d (%+v), want 2 (tokstats + sdk, never pooled)", len(got.Flapping.FailoverTraps), got.Flapping.FailoverTraps)
	}
	first := got.Flapping.FailoverTraps[0]
	if first.Type != EventFailoverTrap || !first.MultiProviderSession {
		t.Fatalf("first trap = %+v, want failover_trap with MultiProviderSession=true", first)
	}
	if first.TTFTMS != 140_000.0 || first.DecodeMS == nil || *first.DecodeMS != 5_000.0 {
		t.Fatalf("first trap timing = ttft %v decode %v, want 140000 / 5000", first.TTFTMS, first.DecodeMS)
	}
}

func TestCacheCompactionPrefixBreakSeparateFromFlapping(t *testing.T) {
	turnRow := func(ts, sess, prov string, inTok, outTok, cacheRead int64, turnMS float64) local.Observation {
		r := row(ts, "alpha", sess, prov, marketModel, inTok, outTok, cacheRead)
		r.Grain = "sdk"
		r.Performance = &local.Performance{TurnMS: &turnMS}
		return r
	}
	res := local.Result{Observations: []local.Observation{
		// Same-provider compaction prefix break: warm -> 540k cold prefill -> warm continuation.
		turnRow("2026-10-10T01:00:00Z", "s-compact", marketRoute, 10_000, 500, 500_000, 4_000),
		turnRow("2026-10-10T01:10:00Z", "s-compact", marketRoute, 540_000, 3_000, 0, 610_000),
		turnRow("2026-10-10T01:12:00Z", "s-compact", marketRoute, 4_000, 500, 120_000, 5_000),
		// Provider flapping session: provider switch causes cached_tokens == 0.
		// Must NOT be classified as compaction prefix break.
		turnRow("2026-10-10T02:00:00Z", "s-flap", marketRoute, 10_000, 500, 300_000, 3_000),
		turnRow("2026-10-10T02:05:00Z", "s-flap", "deepseek", 320_000, 1_500, 0, 40_000),
	}}
	card := streamlakeCard(t)
	in := CacheInputs{
		Upstream: true,
		Flapping: FlappingStats{Sessions: 2, SessionsMulti: 1, Switches: 1, SwitchesPerSession: 0.5},
	}
	got := Cache(res, cacheWindow(), &card, nil, in)

	// Flapping remains strictly the provider-switching count.
	if got.Flapping.SessionsMultiProvider != 1 || got.Flapping.SwitchesLowerBound != 1 {
		t.Fatalf("flapping = %+v, want 1 multi-provider session / 1 switch", got.Flapping)
	}
	// Compaction prefix breaks are listed separately and classified as architectural_prefix_break.
	if len(got.CompactionPrefixBreaks) != 1 {
		t.Fatalf("compaction_prefix_breaks = %d, want 1: %+v", len(got.CompactionPrefixBreaks), got.CompactionPrefixBreaks)
	}
	ev := got.CompactionPrefixBreaks[0]
	if ev.SessionKey != HashedSessionKey("s-compact") {
		t.Fatalf("session_key = %q, want %q", ev.SessionKey, HashedSessionKey("s-compact"))
	}
	if ev.Classification != ClassificationArchitecturalPrefixBreak {
		t.Fatalf("classification = %q, want %q", ev.Classification, ClassificationArchitecturalPrefixBreak)
	}
	if ev.ColdPrefillTokens != 540_000 || ev.PriorCachedTokens != 500_000 {
		t.Fatalf("tokens = cold %d / prior %d, want 540000 / 500000", ev.ColdPrefillTokens, ev.PriorCachedTokens)
	}
	if ev.ColdPrefillMS == nil || *ev.ColdPrefillMS != 610_000 {
		t.Fatalf("cold_prefill_ms = %v, want 610000", ev.ColdPrefillMS)
	}
	if ev.WarmContinuationMS == nil || *ev.WarmContinuationMS != 5_000 {
		t.Fatalf("warm_continuation_ms = %v, want 5000", ev.WarmContinuationMS)
	}
	if ev.LatencyCostMS == nil || *ev.LatencyCostMS != 605_000 {
		t.Fatalf("latency_cost_ms = %v, want 605000", ev.LatencyCostMS)
	}
	if !strings.Contains(ev.Link, "#/sessions/"+HashedSessionKey("s-compact")) {
		t.Fatalf("link = %q, want session detail link", ev.Link)
	}
}

func TestMergeSDKFailoverTraps_SeparatesGrains(t *testing.T) {
	t0 := briefAt("2026-10-10T01:00:00Z")
	ttft := 75_000.0
	done := 80_000.0
	sdk := []local.SDKObservation{
		{
			Key: "s1", RunKey: "r1", Grain: SpeedGrainSDKStream, Provider: "anthropic", Model: "claude-sonnet-4-5",
			Repo: "alpha", Time: t0, FirstContentMS: &ttft, CompletedMS: &done,
		},
		{
			Key: "s2", RunKey: "r1", Grain: SpeedGrainSDKMessage, Provider: "anthropic", Model: "claude-sonnet-4-5",
			Repo: "alpha", Time: t0, FirstContentMS: &ttft, CompletedMS: &done,
		},
	}
	got := mergeSDKFailoverTraps(nil, sdk, Filter{})
	if len(got) != 2 {
		t.Fatalf("expected 2 separate grain failover trap events, got %d (%+v)", len(got), got)
	}
	if got[0].StallCount != 1 || got[1].StallCount != 1 {
		t.Fatalf("expected StallCount=1 per grain, got %d and %d", got[0].StallCount, got[1].StallCount)
	}
}
