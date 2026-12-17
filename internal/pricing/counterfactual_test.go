package pricing

import (
	"math"
	"testing"
)

func approxEq(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestRepriceCounterfactualParityAndActiveIsolation(t *testing.T) {
	// Workload A: 100M total input (2M uncached + 98M cached => 98% observed), 10M output.
	shape := WorkloadShape{
		Input:     2e6,
		Output:    10e6,
		CacheRead: 98e6,
	}
	baseCard := CandidateCard{
		Version:       "baseline@2026-10-21",
		Route:         "kilo",
		ScheduleKind:  ScheduleKindFlat,
		InputPerM:     f64(0.300),
		OutputPerM:    f64(1.200),
		CacheReadPerM: f64(0.006),
	}
	// Candidate B halves active input & output rates, keeps cache read identical.
	candB := CandidateCard{
		Version:       "cand-active-half@2026-10-21",
		Route:         "deepinfra-promo",
		ScheduleKind:  ScheduleKindFlat,
		InputPerM:     f64(0.150),
		OutputPerM:    f64(0.600),
		CacheReadPerM: f64(0.006),
	}

	parity := 0.9814
	suite := CompareCounterfactuals(shape, baseCard, []CandidateCard{candB}, &parity)
	if suite.NullReason != "" {
		t.Fatalf("unexpected NullReason: %s", suite.NullReason)
	}
	if suite.ParityBasis != "pinned_parity_cache_hit_rate" {
		t.Fatalf("ParityBasis = %q, want pinned_parity_cache_hit_rate", suite.ParityBasis)
	}
	if suite.ParityCacheHitRate == nil || !approxEq(*suite.ParityCacheHitRate, parity, 1e-9) {
		t.Fatalf("ParityCacheHitRate = %v, want %v", suite.ParityCacheHitRate, parity)
	}

	res := suite.Candidates[0]
	if res.NullReason != "" {
		t.Fatalf("candidate NullReason = %s", res.NullReason)
	}
	// Active rates are exactly 50% lower while cache_read rate is unchanged.
	if res.ActiveVsBaselinePct == nil || !approxEq(*res.ActiveVsBaselinePct, -50.0, 1e-6) {
		t.Fatalf("ActiveVsBaselinePct = %v, want -50.0", res.ActiveVsBaselinePct)
	}
	// All-in savings should be strictly less than 50% because cache_read is unchanged.
	if res.VsBaselinePct == nil || *res.VsBaselinePct <= -50.0 || *res.VsBaselinePct >= 0 {
		t.Fatalf("VsBaselinePct = %v, want between -50 and 0", res.VsBaselinePct)
	}
	if res.SavingsUSD == nil || *res.SavingsUSD <= 0 {
		t.Fatalf("SavingsUSD = %v, want > 0", res.SavingsUSD)
	}
}

func TestRepriceCounterfactualMissingRateIsRateUnknownNeverZero(t *testing.T) {
	shape := WorkloadShape{Input: 5000, Output: 1000, CacheRead: 100000, CacheWrite: 0}
	missingCacheCard := CandidateCard{
		Version:       "missing-cache@2026-10-21",
		Route:         "openrouter:unknown",
		InputPerM:     f64(0.150),
		OutputPerM:    f64(0.600),
		CacheReadPerM: nil, // unpublished cache read rate
	}

	res := RepriceCounterfactual(shape, missingCacheCard, nil)
	if res.NullReason != ReasonRateUnknown {
		t.Fatalf("NullReason = %q, want %q", res.NullReason, ReasonRateUnknown)
	}
	if res.TotalCostUSD != nil || res.BlendedPerMUSD != nil || res.ActiveBlendedPerMUSD != nil || res.CacheCostUSD != nil {
		t.Fatalf("expected all cost fields nil on rate_unknown, got %+v", res)
	}
	if len(res.UnpricedFields) != 1 || res.UnpricedFields[0] != "cache_read" {
		t.Fatalf("UnpricedFields = %v, want [cache_read]", res.UnpricedFields)
	}
}

func TestRepriceCounterfactualEmptyWorkloadIsTokensUnknown(t *testing.T) {
	cards := DefaultCandidateCards()
	res := RepriceCounterfactual(WorkloadShape{}, cards[0], nil)
	if res.NullReason != ReasonTokensUnknown {
		t.Fatalf("NullReason = %q, want %q", res.NullReason, ReasonTokensUnknown)
	}
	if res.TotalCostUSD != nil {
		t.Fatalf("expected nil TotalCostUSD, got %v", *res.TotalCostUSD)
	}
}
