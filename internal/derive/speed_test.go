package derive

import (
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func sdkRow(model, provider string, tm time.Time, prompt, output, cacheRead, completed, first int64) local.SDKObservation {
	return local.SDKObservation{
		Provider: provider, Model: model, Repo: "r", Time: tm,
		Outcome: "success", Pairing: "paired",
		Grain: "sdk_stream_invocation",
		Tokens: local.Tokens{
			Input:      local.Token{Value: i64(prompt), Fidelity: "observed"},
			Output:     local.Token{Value: i64(output), Fidelity: "observed"},
			CacheRead:  local.Token{Value: i64(cacheRead), Fidelity: "observed"},
			CacheWrite: local.Token{Value: i64(0), Fidelity: "observed"},
		},
		CompletedMS:    f64(float64(completed)),
		FirstContentMS: f64(float64(first)),
	}
}

// Known-slope recovery: completion = 2000 + 0.4*prompt + 25*output +
// 0.05*cached with tiny deterministic noise. Prefill tax 400 ms/1k,
// output coefficient 25 ms/tok -> marginal 40 tok/s.
func TestSpeedKnownSlopeRegression(t *testing.T) {
	res := local.Result{}
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 40; i++ {
		prompt := int64(1000 + i*700)
		output := int64(50 + (i%7)*30)
		cacheRead := int64((i % 5) * 100)
		cached := float64(cacheRead)
		ms := int64(2000 + 0.4*float64(prompt) + 25*float64(output) + 0.05*cached + float64(i%3))
		res.SDKObservations = append(res.SDKObservations, sdkRow("m", "p", tm.Add(time.Duration(i)*time.Minute), prompt, output, cacheRead, ms, 500))
	}
	e, err := BuildContextEffect(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Cohorts) != 1 {
		t.Fatalf("cohorts: %+v", e.Cohorts)
	}
	r := e.Cohorts[0].Regression
	if r.Status != "ok" || r.MSPer1KPromptTok == nil || r.MSPerOutputTok == nil {
		t.Fatalf("regression: %+v", r)
	}
	if math.Abs(*r.MSPer1KPromptTok-400) > 15 {
		t.Fatalf("prefill tax %v, want ~400", *r.MSPer1KPromptTok)
	}
	if math.Abs(*r.MSPerOutputTok-25) > 1.5 {
		t.Fatalf("output coef %v, want ~25", *r.MSPerOutputTok)
	}
	if r.MarginalTokS == nil || math.Abs(*r.MarginalTokS-40) > 3 {
		t.Fatalf("marginal tok/s %v, want ~40", r.MarginalTokS)
	}
	if r.MSPer1KPromptTokSE == nil || *r.MSPer1KPromptTokSE <= 0 || r.RSquared == nil || *r.RSquared < 0.99 {
		t.Fatalf("ses/r2: %+v", r)
	}
	if r.SpearmanRho == nil || *r.SpearmanRho < 0.85 {
		t.Fatalf("spearman: %v", *r.SpearmanRho)
	}
}

func TestSpeedGatesAndGrainsNeverPooled(t *testing.T) {
	res := local.Result{}
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	// 3 SDK rows: below median min-n 5.
	for i := 0; i < 3; i++ {
		res.SDKObservations = append(res.SDKObservations, sdkRow("m", "p", tm, 1000, 50, 0, 2000, 500))
	}
	// 6 tokstats rows with distinct model so views stay separable.
	for i := 0; i < 6; i++ {
		res.Observations = append(res.Observations, local.Observation{
			Agent: "pi", Model: "tm", Provider: "p", Repo: "r", Time: tm,
			Tokens: local.Tokens{
				Input: local.Token{Value: i64(int64(2000 + i*500))}, Output: local.Token{Value: i64(int64(100 + i*17 + (i*i%5)*11))},
				CacheRead: local.Token{Value: i64(int64((i % 3) * 200))}, CacheWrite: local.Token{Value: i64(0)},
				Reasoning: local.Token{Value: i64(int64(5 + i*2 + (i%2)*7))},
			},
			TokStats: &local.TokStats{Schema: 1, WaitMS: i64(100), E2EMS: i64(int64(3000 + i*400 + (i%2)*150)), FirstDeltaMS: f64(float64(900 + i*60))},
		})
	}
	// One epoch-invalid tokstats row: counted, never timed.
	res.Observations = append(res.Observations, local.Observation{
		Agent: "pi", Model: "tm", Provider: "p", Repo: "r", Time: tm,
		Tokens:   local.Tokens{Output: local.Token{Value: i64(10)}},
		TokStats: &local.TokStats{Schema: 1, FirstDeltaInvalid: true},
	})
	p, err := BuildSpeedProfile(res, Filter{Grain: SpeedGrainAll})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Coverage) != 5 {
		t.Fatalf("grain=all must carry 5 separate coverages: %+v", p.Coverage)
	}
	byGrain := map[string]SpeedGrainCoverage{}
	for _, c := range p.Coverage {
		byGrain[c.Grain] = c
	}
	if byGrain[SpeedGrainSDKStream].NTimed != 3 || byGrain[SpeedGrainSDKStream].NTotal != 3 {
		t.Fatalf("sdk_stream_invocation coverage: %+v", byGrain[SpeedGrainSDKStream])
	}
	if byGrain[SpeedGrainSDKMessage].NTimed != 0 || byGrain[SpeedGrainSDKMessage].NTotal != 0 {
		t.Fatalf("sdk_assistant_message coverage: %+v", byGrain[SpeedGrainSDKMessage])
	}
	if byGrain[SpeedGrainTokstats].NTimed != 6 || byGrain[SpeedGrainTokstats].NTotal != 7 || byGrain[SpeedGrainTokstats].NDiscardedInvalid != 1 {
		t.Fatalf("tokstats coverage: %+v", byGrain[SpeedGrainTokstats])
	}
	// SDK-only view yields separate series for each producer SDK grain, excluding tokstats.
	p, err = BuildSpeedProfile(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Coverage) != 2 || p.Coverage[0].Grain != SpeedGrainSDKStream || p.Coverage[0].NTotal != 3 || p.Coverage[1].Grain != SpeedGrainSDKMessage || p.Coverage[1].NTotal != 0 {
		t.Fatalf("sdk-only view pooled or wrong: %+v", p.Coverage)
	}
	for _, r := range p.Rows {
		if !r.InsufficientN || r.CompletionMS.P50 != nil {
			t.Fatalf("below-min-n cell summarized: %+v", r)
		}
	}
	// Regression below fit size: insufficient_n with nil coefficients, one cohort per SDK producer grain.
	e, err := BuildContextEffect(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Cohorts) != 1 || e.Cohorts[0].Grain != SpeedGrainSDKStream || e.Cohorts[0].Regression.Status != "insufficient_n" || e.Cohorts[0].Regression.MSPer1KPromptTok != nil {
		t.Fatalf("small-n regression: %+v", e.Cohorts)
	}
	// Tokstats cohort (6 rows, 4 regressors): coefficients without SEs.
	e, err = BuildContextEffect(res, Filter{Grain: SpeedGrainTokstats})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Cohorts) != 1 || e.Cohorts[0].Regression.Status != "ok_no_ses" || e.Cohorts[0].Regression.MSPer1KPromptTokSE != nil {
		t.Fatalf("mid-n regression: %+v", e.Cohorts)
	}
	// Bins print the explicit constants.
	if len(e.Cohorts[0].Bins) != 5 || e.Cohorts[0].Bins[0].Bin != "<10k" || e.Cohorts[0].Bins[4].Bin != "200k+" {
		t.Fatalf("bins: %+v", e.Cohorts[0].Bins)
	}
}

func TestSpeedTTFTDecomposition(t *testing.T) {
	res := local.Result{}
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		// completion 2000, first 500, output 100 -> gen 15 ms/tok, share 0.25.
		res.SDKObservations = append(res.SDKObservations, sdkRow("m", "p", tm, 1000, 100, 0, 2000, 500))
	}
	d, err := BuildTTFTDecomposition(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Grains) != 2 || d.Grains[0].Grain != SpeedGrainSDKStream || len(d.Grains[0].Rows) != 1 || d.Grains[1].Grain != SpeedGrainSDKMessage || len(d.Grains[1].Rows) != 0 {
		t.Fatalf("ttft: %+v", d)
	}
	r := d.Grains[0].Rows[0]
	if r.TTFTMS.P50 == nil || *r.TTFTMS.P50 != 500 || r.GenMSPerOutputTok.P50 == nil || *r.GenMSPerOutputTok.P50 != 15 {
		t.Fatalf("ttft row: %+v", r)
	}
	if r.FirstContentShare == nil || math.Abs(*r.FirstContentShare-0.25) > 1e-9 {
		t.Fatalf("share: %+v", r.FirstContentShare)
	}
	// or-upstream is not available in P1, with the reason.
	d, err = BuildTTFTDecomposition(res, Filter{Grain: SpeedGrainUpstream})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Grains) != 1 || d.Grains[0].Status != "not_available_for_grain" || d.Grains[0].Reason == "" {
		t.Fatalf("upstream ttft: %+v", d)
	}
}

func TestSpeedQuantileAndSpearman(t *testing.T) {
	if v := quantile([]float64{3, 1, 2}, 0.5); v == nil || *v != 2 {
		t.Fatalf("quantile: %+v", v)
	}
	if v := quantile(nil, 0.5); v != nil {
		t.Fatal("empty quantile not nil")
	}
	if v := spearman([]float64{1, 2, 3, 4}, []float64{10, 20, 30, 40}); v == nil || math.Abs(*v-1) > 1e-9 {
		t.Fatalf("spearman: %+v", v)
	}
	if v := spearman([]float64{1, 1, 1}, []float64{1, 2, 3}); v != nil {
		t.Fatal("zero-variance spearman not nil")
	}
	if got := pricing.ModelFamily("deepseek/deepseek-v4.1-flash"); got != "deepseek-v4.1-flash" {
		t.Fatalf("family: %q", got)
	}
	if got := pricing.ModelFamily("other-model"); got != "other-model" {
		t.Fatalf("family passthrough: %q", got)
	}
}

func TestSpeedInvalidFilter(t *testing.T) {
	if _, err := BuildSpeedProfile(local.Result{}, Filter{Grain: "bogus"}); err == nil {
		t.Fatal("bad grain accepted")
	}
	if _, err := BuildContextEffect(local.Result{}, Filter{Grain: "bogus"}); err == nil {
		t.Fatal("bad grain accepted")
	}
	if _, err := BuildTTFTDecomposition(local.Result{}, Filter{Grain: "bogus"}); err == nil {
		t.Fatal("bad grain accepted")
	}
	if err := (Filter{Tags: []string{"sprint-1"}}).ValidateSpeed(); err == nil {
		t.Fatal("Filter.Tags without resolved window accepted by ValidateSpeed")
	}
	if _, err := BuildPerformance(local.Result{}, "unknown-section", Filter{}, nil, UpstreamInputs{}); err == nil {
		t.Fatal("unknown section accepted by BuildPerformance")
	}
}

func TestEraWindowForLocal(t *testing.T) {
	cutoff := time.Date(2026, time.October, 7, 18, 12, 0, 0, time.UTC)
	// era2 with no explicit since starts at the cutoff.
	since, asOf, err := EraWindowForLocal("era2", time.Time{}, time.Time{})
	if err != nil || !since.Equal(cutoff) || !asOf.IsZero() {
		t.Fatalf("era2 window: %v %v %v", since, asOf, err)
	}
	// era1 with no explicit as-of ends 1ns before the cutoff so the cutoff instant belongs only to era2.
	since, asOf, err = EraWindowForLocal("era1", time.Time{}, time.Time{})
	if err != nil || !since.IsZero() || !asOf.Equal(cutoff.Add(-time.Nanosecond)) {
		t.Fatalf("era1 window: %v %v %v", since, asOf, err)
	}
	// Explicit bounds intersect, never widen.
	early := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	late := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	if s, _, _ := EraWindowForLocal("era2", late, time.Time{}); !s.Equal(late) {
		t.Fatalf("era2 must keep a later explicit since: %v", s)
	}
	if _, a, _ := EraWindowForLocal("era1", time.Time{}, early); !a.Equal(early) {
		t.Fatalf("era1 must keep an earlier explicit as-of: %v", a)
	}
	if _, _, err := EraWindowForLocal("all", early, late); err != nil {
		t.Fatal(err)
	} else {
		s, a, _ := EraWindowForLocal("all", early, late)
		if !s.Equal(early) || !a.Equal(late) {
			t.Fatalf("all must leave the window unchanged: %v %v", s, a)
		}
	}
	if _, _, err := EraWindowForLocal("era9", time.Time{}, time.Time{}); err == nil {
		t.Fatal("invalid era must error")
	}
}

func TestSpeedOrUpstreamNotAvailable(t *testing.T) {
	p, err := BuildSpeedProfile(local.Result{}, Filter{Grain: SpeedGrainUpstream})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != "not_available_for_grain" || p.Reason == "" {
		t.Fatalf("or-upstream speed must be a not_available view: %+v", p)
	}
	if len(p.Rows) != 0 {
		t.Fatalf("not_available view must carry no rows: %+v", p.Rows)
	}
	ce, err := BuildContextEffect(local.Result{}, Filter{Grain: SpeedGrainUpstream})
	if err != nil {
		t.Fatal(err)
	}
	if ce.Status != "not_available_for_grain" || ce.Reason == "" {
		t.Fatalf("or-upstream context effect must be not_available_for_grain: %+v", ce)
	}
}

func TestTTFTFirstContentSharePlausibilityNote(t *testing.T) {
	res := local.Result{}
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		// First content 1900 of 2000 completion: share 0.95, implausible.
		res.SDKObservations = append(res.SDKObservations, sdkRow("m", "p", tm, 1000, 100, 0, 2000, 1900))
	}
	d, err := BuildTTFTDecomposition(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range d.Caveats {
		if len(c) > 0 && strContains(c, "> 0.9") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected first-content plausibility caveat, got %+v", d.Caveats)
	}
	if len(d.Grains[0].Rows) != 1 || d.Grains[0].Rows[0].InsufficientN {
		t.Fatalf("reporting-only note must keep rows: %+v", d.Grains[0].Rows)
	}
}

func TestSDKSpeedNeverPoolsProducerGrains(t *testing.T) {
	res := local.Result{}
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		// sdk_stream_invocation: 100 output tokens in 1000ms -> 100 tok/s, TTFT 200ms
		stream := sdkRow("m", "p", tm, 1000, 100, 0, 1000, 200)
		stream.Grain = SpeedGrainSDKStream
		res.SDKObservations = append(res.SDKObservations, stream)
		// sdk_assistant_message: 100 output tokens in 2000ms -> 50 tok/s, TTFT 800ms
		msg := sdkRow("m", "p", tm, 1000, 100, 0, 2000, 800)
		msg.Grain = SpeedGrainSDKMessage
		res.SDKObservations = append(res.SDKObservations, msg)
	}

	p, err := BuildSpeedProfile(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Coverage) != 2 || len(p.Rows) != 2 {
		t.Fatalf("expected 2 separate SDK grain series, got coverage=%+v rows=%+v", p.Coverage, p.Rows)
	}
	byGrain := map[string]SpeedRow{}
	for _, r := range p.Rows {
		byGrain[r.Grain] = r
	}
	if byGrain[SpeedGrainSDKStream].OutputPerS.P50 == nil || *byGrain[SpeedGrainSDKStream].OutputPerS.P50 != 100 {
		t.Fatalf("sdk_stream_invocation rate = %+v, want 100", byGrain[SpeedGrainSDKStream].OutputPerS)
	}
	if byGrain[SpeedGrainSDKMessage].OutputPerS.P50 == nil || *byGrain[SpeedGrainSDKMessage].OutputPerS.P50 != 50 {
		t.Fatalf("sdk_assistant_message rate = %+v, want 50", byGrain[SpeedGrainSDKMessage].OutputPerS)
	}

	d, err := BuildTTFTDecomposition(res, Filter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Grains) != 2 {
		t.Fatalf("expected 2 TTFT grain views, got %+v", d.Grains)
	}
	if *d.Grains[0].Rows[0].TTFTMS.P50 != 200 || *d.Grains[1].Rows[0].TTFTMS.P50 != 800 {
		t.Fatalf("TTFT pooled across SDK producer grains: %+v", d.Grains)
	}
}

func TestCoreSpeedRows_RFC3339PurposeBoundaryAndConvention(t *testing.T) {
	since := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{
		CoreEvidence: local.CoreEvidence{
			Attempts: []local.CoreRecord{
				{
					"grain":              "transport_generation_attempt",
					"time":               "2026-10-10T01:00:00Z",
					"selected_model":     "claude-sonnet-4-5",
					"requested_provider": "anthropic",
					"repo":               "alpha",
					"agent":              "claude",
					"purpose":            "assistant",
					"outcome":            "success",
					"timing": map[string]any{
						"completion_boundary":     "adapter_terminal",
						"completed_offset_ms":     1000.0,
						"first_content_offset_ms": 200.0,
					},
					"usage": map[string]any{
						"input":                  100.0,
						"cache_read":             200.0,
						"cache_write":            50.0,
						"output":                 40.0,
						"input_count_convention": "unknown",
					},
				},
				{
					"grain":              "transport_generation_attempt",
					"time":               "2026-10-10T01:05:00Z",
					"selected_model":     "claude-sonnet-4-5",
					"requested_provider": "anthropic",
					"repo":               "alpha",
					"purpose":            "title",
					"outcome":            "success",
					"timing": map[string]any{
						"completion_boundary": "adapter_terminal",
						"completed_offset_ms": 500.0,
					},
				},
				{
					"grain":              "transport_generation_attempt",
					"time":               "2026-10-10T01:10:00Z",
					"selected_model":     "claude-sonnet-4-5",
					"requested_provider": "anthropic",
					"repo":               "alpha",
					"purpose":            "assistant",
					"outcome":            "success",
					"timing": map[string]any{
						"completion_boundary": "stream_chunk",
						"completed_offset_ms": 500.0,
					},
				},
			},
		},
	}

	rows := coreSpeedRows(res)
	if len(rows) != 3 {
		t.Fatalf("coreSpeedRows = %d, want 3", len(rows))
	}
	f := Filter{Since: since}
	if rows[0].time.IsZero() || !f.matchesSpeedSample(rows[0]) {
		t.Fatalf("RFC3339 string timestamp was not parsed: %v", rows[0].time)
	}
	if rows[0].prompt != nil || rows[0].cache != nil {
		t.Fatalf("unknown input_count_convention should leave prompt/cache nil, got prompt=%v cache=%v", rows[0].prompt, rows[0].cache)
	}
	if !rows[1].invalid {
		t.Fatalf("non-assistant purpose should be marked invalid")
	}
	if !rows[2].invalid {
		t.Fatalf("non-adapter_terminal boundary should be marked invalid")
	}
}

func TestTokstatsAndLegacySpeedRows_ExcludeAmbiguousIdentity(t *testing.T) {
	dur := int64(1000)
	start := int64(1000)
	end := int64(2000)
	res := local.Result{
		Observations: []local.Observation{
			{
				Disposition: "ambiguous_identity",
				Grain:       "tokstats",
				TokStats:    &local.TokStats{DurationMS: &dur},
			},
			{
				Disposition: "ambiguous_identity",
				Grain:       "legacy_tokrate",
				Performance: &local.Performance{RatesFrom: "usage", AnchoredBy: "turn_start", TurnStartedAt: &start, EndedAt: &end},
			},
		},
	}
	for _, s := range tokstatsSpeedRows(res) {
		if !s.invalid || s.completion != nil {
			t.Fatalf("ambiguous_identity tokstats row should be invalid with nil completion: %+v", s)
		}
	}
	for _, s := range legacySpeedRows(res) {
		if !s.invalid || s.completion != nil {
			t.Fatalf("ambiguous_identity legacy row should be invalid with nil completion: %+v", s)
		}
	}
}
