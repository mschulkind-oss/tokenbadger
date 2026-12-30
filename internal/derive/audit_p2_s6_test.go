package derive

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// Finding 1: Antigravity unsorted burn in accumulation-window loop & duplicate EdgeIDs.
func TestAuditP2S6_AntigravitySortingAndDedupe(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(10 * time.Minute)
	t2 := t0.Add(20 * time.Minute)
	// Supply burn edges out of chronological order AND with a duplicate EdgeID.
	edges := []*quota.EdgeRecord{
		{
			EdgeID: "e2", Plan: "antigravity", HeadlineWindowLabel: "Gemini", WindowMinutes: 300,
			StartTime: t2.Add(-1 * time.Minute), EndTime: t2, DeltaPercent: 5,
		},
		{
			EdgeID: "e1", Plan: "antigravity", HeadlineWindowLabel: "Gemini", WindowMinutes: 300,
			StartTime: t0, EndTime: t1, DeltaPercent: 3,
		},
		{
			EdgeID: "e2", Plan: "antigravity", HeadlineWindowLabel: "Gemini", WindowMinutes: 300,
			StartTime: t2.Add(-1 * time.Minute), EndTime: t2, DeltaPercent: 5,
		},
	}
	// Segment sits in the plateau (t1, t2) — after t1+lag and before t2+lag.
	seg := local.AntigravitySegment{
		Session: "s1", Model: "gemini-3-flash", Repo: "app",
		First: t1.Add(1 * time.Minute).Add(-antigravityQuotaLag),
		Last:  t1.Add(2 * time.Minute).Add(-antigravityQuotaLag),
		Input: i64p(1000), Output: i64p(200),
	}
	rep := AttributeAntigravity(edges, []local.AntigravitySegment{seg})
	if rep.ConsumptionEdges != 2 {
		t.Fatalf("ConsumptionEdges = %d, want 2 (deduplicated)", rep.ConsumptionEdges)
	}
	if math.Abs(rep.TotalDeltaPercent-8) > 1e-9 {
		t.Fatalf("TotalDeltaPercent = %v, want 8", rep.TotalDeltaPercent)
	}
	if rep.AttributedTokens != 1200 {
		t.Fatalf("AttributedTokens = %d, want 1200 (accumulation window matched)", rep.AttributedTokens)
	}
	if rep.UnattributedEdges != 1 {
		t.Fatalf("UnattributedEdges = %d, want 1", rep.UnattributedEdges)
	}
	if rep.NoSessionEvidence {
		t.Fatal("NoSessionEvidence = true, want false")
	}
}

// Finding 2: selectAntigravityTimeWindow aligns effSince/effUntil with [since, until).
func TestAuditP2S6_AntigravityTimeWindowHalfOpen(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	reset := &quota.EdgeRecord{EdgeID: "r1", Plan: "antigravity", EndTime: base, IsReset: true}
	e1 := &quota.EdgeRecord{EdgeID: "e1", Plan: "antigravity", EndTime: base.Add(5 * time.Minute), DeltaPercent: 2}
	e2 := &quota.EdgeRecord{EdgeID: "e2", Plan: "antigravity", EndTime: base.Add(10 * time.Minute), DeltaPercent: 3}
	series := []*quota.EdgeRecord{reset, e1, e2}

	out, effSince, effUntil := selectAntigravityTimeWindow(series, "5h", time.Time{}, time.Time{})
	if len(out) != 2 || effSince == nil || effUntil == nil {
		t.Fatalf("unexpected auto window: len=%d since=%v until=%v", len(out), effSince, effUntil)
	}
	// Passing effSince/effUntil back as explicit [since, until) must yield the exact same edges.
	roundTrip := quota.FilterEdgesByWindow(series, *effSince, *effUntil)
	if len(roundTrip) != 2 || roundTrip[0].EdgeID != "e1" || roundTrip[1].EdgeID != "e2" {
		t.Fatalf("roundTrip = %+v, want [e1, e2]", roundTrip)
	}

	// Also verify no-reset fallback window includes lastTime in [effSince, effUntil).
	noReset := []*quota.EdgeRecord{e1, e2}
	out2, s2, u2 := selectAntigravityTimeWindow(noReset, "5h", time.Time{}, time.Time{})
	rt2 := quota.FilterEdgesByWindow(noReset, *s2, *u2)
	if len(out2) != 2 || len(rt2) != 2 {
		t.Fatalf("no-reset roundTrip len = %d, want 2", len(rt2))
	}
}

// Finding 3: shiftedWindow boundary, peakConcurrency half-open bins, Sessions half-open at.
func TestAuditP2S6_BriefAndSessionBoundaries(t *testing.T) {
	since := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	asOf := since.Add(1 * time.Hour)
	f := Filter{Since: since, AsOf: asOf}

	prev := shiftedWindow(f, 1)
	if prev == nil {
		t.Fatal("shiftedWindow returned nil")
	}
	if !prev.AsOf.Equal(since.Add(-time.Nanosecond)) {
		t.Fatalf("prev.AsOf = %v, want %v", prev.AsOf, since.Add(-time.Nanosecond))
	}
	if prev.matches(local.Observation{Time: since}) {
		t.Fatal("prev window matched observation at exact f.Since boundary")
	}

	// Sessions(..., at, ...) uses half-open [start, end) matching countAt.
	obs := []local.Observation{
		{Session: "ended", Repo: "r", Model: "m", Time: since},
		{Session: "ended", Repo: "r", Model: "m", Time: since.Add(10 * time.Minute)},
		{Session: "active", Repo: "r", Model: "m", Time: since.Add(10 * time.Minute)},
		{Session: "active", Repo: "r", Model: "m", Time: since.Add(20 * time.Minute)},
	}
	res := local.Result{Observations: obs}
	sess := Sessions(res, Filter{}, since.Add(10*time.Minute), nil, nil)
	if len(sess.Rows) != 1 || sess.Rows[0].Key != SessionKey("active") {
		t.Fatalf("Sessions at boundary = %+v, want only active", sess.Rows)
	}
}

// Finding 4: EventCacheDrop requires MinPriors & briefEvents does not mutate in.TagSlugs.
func TestAuditP2S6_BriefCacheDropMinPriorsAndTagSliceCopy(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := Filter{Since: t0, AsOf: t0.Add(time.Hour)}
	// Only 1 prior window (80% hit) + current window (0% hit): below MinPriors (3).
	res := local.Result{Observations: []local.Observation{
		{Repo: "r", Model: "claude-sonnet-4-5", Provider: "anthropic", Grain: "request", Time: t0.Add(-30 * time.Minute),
			Tokens: local.Tokens{Input: local.Token{Value: i64p(200)}, CacheRead: local.Token{Value: i64p(800)}, Output: local.Token{Value: i64p(10)}}},
		{Repo: "r", Model: "claude-sonnet-4-5", Provider: "anthropic", Grain: "request", Time: t0.Add(30 * time.Minute),
			Tokens: local.Tokens{Input: local.Token{Value: i64p(1000)}, CacheRead: local.Token{Value: i64p(0)}, Output: local.Token{Value: i64p(10)}}},
	}}
	tagSlugs := make([]string, 1, 4)
	tagSlugs[0] = "existing"
	in := BriefInputs{
		TagSlugs: tagSlugs,
		Tags:     []TagRef{{Slug: "new-tag", Label: "New", CreatedAt: t0.Add(10 * time.Minute)}},
	}
	b := Brief(res, f, nil, nil, in)
	for _, ev := range b.Events {
		if ev.Type == EventCacheDrop {
			t.Fatalf("EventCacheDrop fired with < MinPriors prior windows: %+v", ev)
		}
	}
	if tagSlugs[:2][1] != "" {
		t.Fatalf("in.TagSlugs backing array was mutated: %q", tagSlugs[:2][1])
	}
}

// Finding 5: projects attachDelta copies Agent, Role, ModelType onto prevFilter.
func TestAuditP2S6_ProjectsAttachDeltaCopiesFilters(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	obs := []local.Observation{
		// Previous window: matching agent = $0.10, other agent = $0.90.
		{Repo: "r", Agent: "pi", Provider: "openrouter", Model: "claude-sonnet-4-5", Time: t0.Add(-30 * time.Minute), ActualUSD: strp("0.10")},
		{Repo: "r", Agent: "codex", Provider: "openrouter", Model: "claude-sonnet-4-5", Time: t0.Add(-30 * time.Minute), ActualUSD: strp("0.90")},
		// Current window: matching agent = $0.20 (+100% vs $0.10).
		{Repo: "r", Agent: "pi", Provider: "openrouter", Model: "claude-sonnet-4-5", Time: t0.Add(30 * time.Minute), ActualUSD: strp("0.20")},
	}
	res := local.Result{Observations: obs}
	f := Filter{Since: t0, AsOf: t0.Add(time.Hour), Agent: "pi"}
	p := Projects(res, f, nil, nil)
	if len(p.Rows) != 1 || p.Rows[0].DeltaPct == nil {
		t.Fatalf("Projects rows = %+v", p.Rows)
	}
	if math.Abs(*p.Rows[0].DeltaPct-100.0) > 1e-6 {
		t.Fatalf("DeltaPct = %v, want 100 (filtered prev window)", *p.Rows[0].DeltaPct)
	}
}

// Finding 6: BuildInsights mix helper preserves Role, ModelType, TagSince, etc.
func TestAuditP2S6_BuildInsightsPreservesFilter(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	res := local.Result{Observations: []local.Observation{
		{Repo: "r", Agent: "pi", Model: "m1", Provider: "p1", Time: t0.Add(-2 * time.Hour), Tokens: local.Tokens{Total: local.Token{Value: i64p(900)}}},
		{Repo: "r", Agent: "pi", Model: "m2", Provider: "p2", Time: t0, Tokens: local.Tokens{Total: local.Token{Value: i64p(100)}}},
	}}
	ins, err := BuildInsights(res, Filter{TagSince: t0.Add(-time.Minute), Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ins.ModelMix) != 1 || len(ins.ModelMix[0].Shares) != 1 || ins.ModelMix[0].Shares["m2"] != 100 {
		t.Fatalf("ModelMix = %+v, want only m2=100%%", ins.ModelMix)
	}
	if len(ins.ProviderMix) != 1 || len(ins.ProviderMix[0].Shares) != 1 || ins.ProviderMix[0].Shares["p2"] != 100 {
		t.Fatalf("ProviderMix = %+v, want only p2=100%%", ins.ProviderMix)
	}
}

// Finding 7: ModelMix Series.SessionSharePct sums to 100; ProviderChoice Omitted/Bands/Models; ComparisonReadiness copy & combine.
func TestAuditP2S6_ModelsFixes(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	res := local.Result{Observations: []local.Observation{
		{Session: "s1", Model: "claude-opus-4-1", Provider: "anthropic", Time: t0, Tokens: local.Tokens{Input: local.Token{Value: i64p(10)}, Output: local.Token{Value: i64p(10)}, CacheRead: local.Token{Value: i64p(0)}}},
		{Session: "s1", Model: "gpt-5", Provider: "openai", Time: t0.Add(time.Minute), Tokens: local.Tokens{Input: local.Token{Value: i64p(10)}, Output: local.Token{Value: i64p(10)}, CacheRead: local.Token{Value: i64p(0)}}},
	}}
	mix := ModelMix(res, Filter{Since: t0.Add(-time.Minute), AsOf: t0.Add(10 * time.Minute)}, nil, nil)
	var sum float64
	for _, s := range mix.Series {
		if len(s.Points) > 0 && s.Points[0].SessionSharePct != nil {
			sum += *s.Points[0].SessionSharePct
		}
	}
	if math.Abs(sum-100) > 1e-6 {
		t.Fatalf("bucket series SessionSharePct sum = %v, want 100", sum)
	}

	// ProviderChoice: generations outside window sets Omitted = "no_generations_in_window".
	pc := ProviderChoice(local.Result{}, Filter{Since: t0.Add(time.Hour), AsOf: t0.Add(2 * time.Hour)}, nil, nil, ProviderChoiceInput{
		Upstream:    true,
		Generations: []GenerationDay{{Provider: "anthropic", Model: "claude-opus-4-1", Day: t0.Add(-24 * time.Hour)}},
	})
	if pc.Omitted != "no_generations_in_window" {
		t.Fatalf("ProviderChoice Omitted = %q, want no_generations_in_window", pc.Omitted)
	}

	// ComparisonReadiness: does not mutate in.Compared and combines multiple cohorts for same family.
	in := ReadinessInputs{
		Compared: []ReadinessCohort{
			{Family: "A", N: 10, RequestedMatch: true},
			{Family: "B", N: 10, RequestedMatch: true},
		},
		Shipped: ShippedReadiness{
			Upstream: "known",
			Cohorts: []ReadinessCohort{
				{Family: "A", RequestedMatch: false},
				{Family: "A", RequestedMatch: true},
				{Family: "B", RequestedMatch: true},
			},
		},
	}
	rd := ComparisonReadiness(in)
	if rd.Claimable || rd.Field != ReadinessUnmatchedCohorts {
		t.Fatalf("ComparisonReadiness = %+v, want unmatched_cohorts", rd)
	}
	if !in.Compared[0].RequestedMatch {
		t.Fatal("ComparisonReadiness mutated caller's in.Compared slice")
	}
}

// Finding 8: sub-metric MinMedianN gating & BuildTTFTDecomposition coverage consistency.
func TestAuditP2S6_SpeedSubMetricMinMedianNAndTTFTCoverage(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sdks := make([]local.SDKObservation, 5)
	for i := range sdks {
		sdks[i] = local.SDKObservation{
			Model: "claude-opus-4-1", Provider: "openrouter", Grain: "sdk_stream_invocation", Pairing: "paired", Outcome: "success",
			Time:        t0.Add(time.Duration(i) * time.Minute),
			Tokens:      local.Tokens{Input: local.Token{Value: i64p(100)}, Output: local.Token{Value: i64p(50)}},
			CompletedMS: f64p(1000),
		}
		if i == 0 {
			sdks[i].FirstContentMS = f64p(100) // only 1 row has FirstContentMS (< MinMedianN=5)
		}
	}
	prof, err := BuildSpeedProfile(local.Result{SDKObservations: sdks}, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(prof.Rows) != 1 || prof.Rows[0].FirstContentMS.P50 != nil {
		t.Fatalf("FirstContentMS should be nil when < MinMedianN, got %+v", prof.Rows)
	}

	// BuildTTFTDecomposition: impossible firstContent > completion must be counted in NDiscardedInvalid, not NTimed.
	sdks[0].FirstContentMS = f64p(2000) // > CompletedMS (1000)
	ttft, err := BuildTTFTDecomposition(local.Result{SDKObservations: sdks}, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if ttft.Grains[0].Coverage.NTimed != 0 || ttft.Grains[0].Coverage.NDiscardedInvalid != 1 {
		t.Fatalf("TTFT coverage = %+v, want NTimed=0 NDiscardedInvalid=1", ttft.Grains[0].Coverage)
	}
}

// Finding 9: olsHC0 rejects collinear regressors and produces finite JSON-safe results.
func TestAuditP2S6_OLSCollinearAndFinite(t *testing.T) {
	rows := make([]olsRow, 10)
	for i := range rows {
		p := float64(100000 + i*1000)
		rows[i] = olsRow{y: float64(500 + i*10), x: []float64{p, float64(100 + i), p}}
	}
	beta, se, r2, ok := olsHC0(rows, 3)
	if ok {
		b, err := json.Marshal(struct {
			Beta, SE []float64
			R2       float64
		}{beta, se, r2})
		t.Fatalf("expected collinear olsHC0 to return ok=false, got ok=true json=%s err=%v", string(b), err)
	}
}

// Finding 10: run_summary fixes (Since <= AsOf, partial tokens, nil CacheRead, impossible TTFT, card.Route).
func TestAuditP2S6_RunSummaryFixes(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_, err := BuildRunSummary(local.Result{}, RunSummaryOptions{
		Since:        t0.Add(time.Hour),
		AsOf:         t0,
		PPIShapeMode: "none",
	})
	if err == nil {
		t.Fatal("expected error for Since > AsOf")
	}

	// Partial tokens + nil CacheRead in cold-drop check.
	res := local.Result{Observations: []local.Observation{
		{Session: "s1", Model: "claude-sonnet-4-5", Provider: "anthropic", Grain: "request", Time: t0,
			Tokens: local.Tokens{Input: local.Token{Value: i64p(2000)}, CacheRead: local.Token{Value: i64p(500)}, Output: local.Token{Value: i64p(100)}}},
		{Session: "s1", Model: "claude-sonnet-4-5", Provider: "anthropic", Grain: "request", Time: t0.Add(time.Minute),
			Tokens: local.Tokens{Input: local.Token{Value: i64p(2000)}, CacheRead: local.Token{Value: nil}, Output: local.Token{Value: i64p(100)}}},
	}}
	sum, err := BuildRunSummary(res, RunSummaryOptions{PPIShapeMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Tokens.CacheRead != nil || sum.NullReasons["tokens.cache_read"] != "token_field_unavailable" {
		t.Fatalf("partial CacheRead = %v reason=%q, want nil / token_field_unavailable", sum.Tokens.CacheRead, sum.NullReasons["tokens.cache_read"])
	}
	if sum.Cache.EligiblePairsUnder5m == nil || *sum.Cache.EligiblePairsUnder5m != 0 {
		t.Fatalf("EligiblePairsUnder5m = %v, want 0 when CacheRead is nil", sum.Cache.EligiblePairsUnder5m)
	}

	// resolveCatalogRate must not apply streamlake-floor card to unrelated metered models.
	card := &pricing.Card{Version: "streamlake-floor@2026-10-21", Route: "streamlake-floor", Regime: pricing.RegimeMarketplace, InputPerM: 0.15}
	rate, ok := resolveCatalogRate(nil, card, "claude-sonnet-4-5", "anthropic", t0)
	if ok {
		t.Fatalf("resolveCatalogRate applied unrelated card: %+v", rate)
	}
}

// Finding 11: deriveRegressionReport dispatch & fitCodexModels Luna SE/CI.
func TestAuditP2S6_CalibrationDispatchAndLunaSE(t *testing.T) {
	rep := deriveRegressionReport([]*quota.EdgeRecord{{Plan: "antigravity"}}, "antigravity")
	if rep.Plan != "antigravity" || rep.Status != "unsupported" {
		t.Fatalf("antigravity regression report = %+v, want plan=antigravity status=unsupported", rep)
	}
	repEmpty := deriveRegressionReport(nil, "")
	if repEmpty.Plan != "" || repEmpty.Status != "uncalibrated" {
		t.Fatalf("empty regression report = %+v, want plan='' status=uncalibrated", repEmpty)
	}

	// fitCodexModels: 1 Luna sample -> SE withheld (0, not zero-width CI on rate);
	// non-positive residual is included (not discarded).
	samples := []codexFitSample{
		{y: 1.0, astra: 1.0, sol: 0},
		{y: 2.0, astra: 2.0, sol: 0},
		{y: 3.1, astra: 3.0, sol: 0},
		{y: 1.5, astra: 1.0, sol: 0, luna: 1.0}, // residual = ~0.5
	}
	fit := fitCodexModels(samples)
	if !fit.solved {
		t.Fatal("expected fit.solved=true")
	}
	if _, hasSE := fit.se[codexFamilyLuna]; hasSE {
		t.Fatalf("expected Luna SE to be withheld when len(ratios)==1, got %v", fit.se[codexFamilyLuna])
	}

	// Two Luna samples where one has negative residual (-0.1) and one has +0.5 -> mean = 0.2 (not 0.5).
	samples2 := append(samples, codexFitSample{y: 0.9, astra: 1.0, sol: 0, luna: 1.0})
	fit2 := fitCodexModels(samples2)
	if fit2.params[codexFamilyLuna] >= 0.4 {
		t.Fatalf("expected Luna mean to include negative residual, got %v", fit2.params[codexFamilyLuna])
	}
}

// Finding 12: compareCost/schedule exclude ambiguous_identity, stats guards Inf, Compare rejects Since > AsOf.
func TestAuditP2S6_CompareFixes(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_, _, err := Compare(local.ComparisonInput{Schema: 3}, CompareOptions{
		Left: "a", Right: "b", Min: 1, PromptBin: 1000, OutputBin: 100, CacheBin: 0.1, Grain: "sdk",
		Since: t0.Add(time.Hour), AsOf: t0,
	})
	if err == nil {
		t.Fatal("expected error for Since > AsOf in Compare")
	}

	in := local.ComparisonInput{
		Requests: []local.ComparisonRequest{
			{Observation: local.Observation{
				Disposition: "ambiguous_identity",
				Model:       "m", Time: t0, ActualUSD: strp("99.00"),
			}},
		},
	}
	cost, _, _ := compareCost(in, CompareOptions{})
	if cost.Blended != nil {
		t.Fatalf("compareCost included ambiguous_identity: %+v", cost)
	}

	inf := math.Inf(1)
	rs := stats([]sample{{output: f64p(100), completed: &inf}})
	if rs.WeightedRate != nil {
		t.Fatalf("WeightedRate = %v, want nil when completed=+Inf", *rs.WeightedRate)
	}
}

// Finding 13: NaN/Inf rejected in reportedUSD, BuildInsights, reconcileProviders.
func TestAuditP2S6_ParseFloatRejectsNonFinite(t *testing.T) {
	for _, s := range []string{"NaN", "Inf", "-Inf"} {
		if got := reportedUSD(strp(s)); got != nil {
			t.Fatalf("reportedUSD(%q) = %v, want nil", s, *got)
		}
	}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ins, err := BuildInsights(local.Result{Observations: []local.Observation{
		{Session: "s1", Repo: "r", Model: "m", Provider: "p", Time: t0, ActualUSD: strp("NaN"),
			Tokens: local.Tokens{Total: local.Token{Value: i64p(100)}}},
	}}, Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ins.ExpensiveSessions) != 1 || ins.ExpensiveSessions[0].CostUSD != nil {
		t.Fatalf("ExpensiveSessions = %+v, want CostUSD=nil when ActualUSD=NaN", ins.ExpensiveSessions)
	}
}

// Finding 14: Era1 and Era2 do not overlap at EraCutoff.
func TestAuditP2S6_EraCutoffDisjoint(t *testing.T) {
	_, asOf1, err := EraWindowForLocal("era1", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	since2, _, err := EraWindowForLocal("era2", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !asOf1.Before(since2) {
		t.Fatalf("era1 asOf (%v) must be strictly before era2 since (%v)", asOf1, since2)
	}
	f1 := Filter{Since: time.Time{}, AsOf: asOf1}
	f2 := Filter{Since: since2, AsOf: time.Time{}}
	atCutoff := speedSample{time: provider.EraCutoff}
	if f1.matchesSpeedSample(atCutoff) {
		t.Fatal("era1 matched observation at exact EraCutoff")
	}
	if !f2.matchesSpeedSample(atCutoff) {
		t.Fatal("era2 did not match observation at exact EraCutoff")
	}
}
