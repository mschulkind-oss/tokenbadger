package pricing

import "math"

// CandidateCard is a rate card used for counterfactual repricing (§7.2).
// Rate fields are pointers so missing/unpublished rates remain nil and trigger
// rate_unknown instead of being coerced to zero.
type CandidateCard struct {
	Version        string   `json:"version"`
	Route          string   `json:"route"`
	Provider       string   `json:"provider,omitempty"`
	ScheduleKind   string   `json:"schedule_kind,omitempty"`
	InputPerM      *float64 `json:"input_per_m"`
	OutputPerM     *float64 `json:"output_per_m"`
	CacheReadPerM  *float64 `json:"cache_read_per_m"`
	CacheWritePerM *float64 `json:"cache_write_per_m,omitempty"`
}

// ToCandidateCard converts a pinned metered Card into a CandidateCard.
func (c Card) ToCandidateCard() CandidateCard {
	in := c.InputPerM
	out := c.OutputPerM
	cr := c.CacheReadPerM
	return CandidateCard{
		Version:       c.Version,
		Route:         c.Route,
		Provider:      c.Route,
		ScheduleKind:  ScheduleKindFlat,
		InputPerM:     &in,
		OutputPerM:    &out,
		CacheReadPerM: &cr,
	}
}

// DefaultCandidateCards returns the built-in candidate cards for counterfactual
// comparison: the pinned marketplace cards plus DeepSeek direct off-peak/peak.
func DefaultCandidateCards() []CandidateCard {
	sl, _ := ResolveCard("streamlake-floor@2026-10-21")
	kilo, _ := ResolveCard("kilo@2026-10-21")
	return []CandidateCard{
		sl.ToCandidateCard(),
		kilo.ToCandidateCard(),
		{
			Version:       "deepseek-direct-offpeak@2026-10-21",
			Route:         "deepseek-direct-offpeak",
			Provider:      "deepseek",
			ScheduleKind:  ScheduleKindWindowedSurcharge,
			InputPerM:     f64(0.150),
			OutputPerM:    f64(0.600),
			CacheReadPerM: f64(0.003),
		},
		{
			Version:       "deepseek-direct-peak@2026-10-21",
			Route:         "deepseek-direct-peak",
			Provider:      "deepseek",
			ScheduleKind:  ScheduleKindWindowedSurcharge,
			InputPerM:     f64(0.300),
			OutputPerM:    f64(1.200),
			CacheReadPerM: f64(0.006),
		},
	}
}

// CounterfactualResult is one candidate card's evaluation of a workload at a
// settled parity cache hit rate.
type CounterfactualResult struct {
	CardVersion          string   `json:"card_version"`
	Route                string   `json:"route"`
	Provider             string   `json:"provider,omitempty"`
	ScheduleKind         string   `json:"schedule_kind,omitempty"`
	ParityCacheHitRate   *float64 `json:"parity_cache_hit_rate"`
	TotalCostUSD         *float64 `json:"total_cost_usd"`
	ActiveCostUSD        *float64 `json:"active_cost_usd"`
	CacheCostUSD         *float64 `json:"cache_cost_usd"`
	BlendedPerMUSD       *float64 `json:"blended_per_m_usd"`
	ActiveBlendedPerMUSD *float64 `json:"active_blended_per_m_usd"`
	VsBaselinePct        *float64 `json:"vs_baseline_pct"`
	ActiveVsBaselinePct  *float64 `json:"active_vs_baseline_pct"`
	SavingsUSD           *float64 `json:"savings_usd"`
	UnpricedFields       []string `json:"unpriced_fields,omitempty"`
	NullReason           string   `json:"null_reason,omitempty"`
}

// CounterfactualSuite holds the baseline evaluation and all candidate card
// evaluations for a workload at one settled parity cache hit rate.
type CounterfactualSuite struct {
	BaselineCard       string                 `json:"baseline_card"`
	ParityCacheHitRate *float64               `json:"parity_cache_hit_rate"`
	ParityBasis        string                 `json:"parity_basis"`
	Workload           WorkloadShape          `json:"workload"`
	Baseline           CounterfactualResult   `json:"baseline"`
	Candidates         []CounterfactualResult `json:"candidates"`
	NullReason         string                 `json:"null_reason,omitempty"`
}

// ObservedCacheHitRate returns CacheRead / (Input + CacheRead) when
// Input + CacheRead > 0, or nil otherwise.
func ObservedCacheHitRate(shape WorkloadShape) *float64 {
	denom := shape.Input + shape.CacheRead
	if denom <= 0 || math.IsNaN(denom) || math.IsInf(denom, 0) {
		return nil
	}
	r := shape.CacheRead / denom
	return &r
}

// RepriceCounterfactual evaluates shape on candidate at parityCacheHitRate (in
// [0, 1]). When parityCacheHitRate is nil, the workload's observed cache hit
// rate is used. Missing rates on any non-zero token slice yield nil costs with
// NullReason = ReasonRateUnknown and list the unpriced fields.
func RepriceCounterfactual(shape WorkloadShape, candidate CandidateCard, parityCacheHitRate *float64) CounterfactualResult {
	res := CounterfactualResult{
		CardVersion:  candidate.Version,
		Route:        candidate.Route,
		Provider:     candidate.Provider,
		ScheduleKind: candidate.ScheduleKind,
	}

	totalTokens := shape.TotalTokens()
	if totalTokens <= 0 || math.IsNaN(totalTokens) || math.IsInf(totalTokens, 0) ||
		shape.Input < 0 || shape.Output < 0 || shape.CacheRead < 0 || shape.CacheWrite < 0 {
		res.NullReason = ReasonTokensUnknown
		return res
	}

	var parity float64
	if parityCacheHitRate != nil {
		p := *parityCacheHitRate
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			res.NullReason = "invalid_parity_cache_hit_rate"
			return res
		}
		parity = p
	} else if obs := ObservedCacheHitRate(shape); obs != nil {
		parity = *obs
	}
	res.ParityCacheHitRate = f64(parity)

	totalInput := shape.Input + shape.CacheRead
	parityCacheRead := parity * totalInput
	parityUncachedInput := (1.0 - parity) * totalInput

	var unpriced []string
	if parityUncachedInput > 0 && candidate.InputPerM == nil {
		unpriced = append(unpriced, "input")
	}
	if shape.Output > 0 && candidate.OutputPerM == nil {
		unpriced = append(unpriced, "output")
	}
	if parityCacheRead > 0 && candidate.CacheReadPerM == nil {
		unpriced = append(unpriced, "cache_read")
	}
	var cwRate float64
	if shape.CacheWrite > 0 {
		switch {
		case candidate.CacheWritePerM != nil:
			cwRate = *candidate.CacheWritePerM
		case candidate.InputPerM != nil:
			cwRate = *candidate.InputPerM
		default:
			unpriced = append(unpriced, "cache_write")
		}
	}

	if len(unpriced) > 0 {
		res.UnpricedFields = unpriced
		res.NullReason = ReasonRateUnknown
		return res
	}

	var activeCost float64
	if parityUncachedInput > 0 {
		activeCost += parityUncachedInput * (*candidate.InputPerM) / 1e6
	}
	if shape.Output > 0 {
		activeCost += shape.Output * (*candidate.OutputPerM) / 1e6
	}

	var cacheCost float64
	if parityCacheRead > 0 {
		cacheCost += parityCacheRead * (*candidate.CacheReadPerM) / 1e6
	}
	if shape.CacheWrite > 0 {
		cacheCost += shape.CacheWrite * cwRate / 1e6
	}

	totalCost := activeCost + cacheCost
	res.ActiveCostUSD = f64(activeCost)
	res.CacheCostUSD = f64(cacheCost)
	res.TotalCostUSD = f64(totalCost)
	res.BlendedPerMUSD = f64(totalCost / totalTokens * 1e6)

	activeTokens := parityUncachedInput + shape.Output
	if activeTokens > 0 {
		res.ActiveBlendedPerMUSD = f64(activeCost / activeTokens * 1e6)
	}
	return res
}

// CompareCounterfactuals evaluates shape on baseline and each candidate at a
// settled parity cache hit rate, computing all-in and active-token deltas.
func CompareCounterfactuals(shape WorkloadShape, baseline CandidateCard, candidates []CandidateCard, parityCacheHitRate *float64) CounterfactualSuite {
	basis := "observed_cache_hit_rate"
	effectiveParity := parityCacheHitRate
	if effectiveParity != nil {
		basis = "pinned_parity_cache_hit_rate"
	} else {
		effectiveParity = ObservedCacheHitRate(shape)
	}

	baseRes := RepriceCounterfactual(shape, baseline, effectiveParity)
	suite := CounterfactualSuite{
		BaselineCard:       baseline.Version,
		ParityCacheHitRate: baseRes.ParityCacheHitRate,
		ParityBasis:        basis,
		Workload:           shape,
		Baseline:           baseRes,
		Candidates:         make([]CounterfactualResult, 0, len(candidates)),
		NullReason:         baseRes.NullReason,
	}

	for _, cand := range candidates {
		cr := RepriceCounterfactual(shape, cand, effectiveParity)
		if cr.NullReason == "" && baseRes.NullReason == "" {
			if baseRes.BlendedPerMUSD != nil && *baseRes.BlendedPerMUSD > 0 && cr.BlendedPerMUSD != nil {
				pct := (*cr.BlendedPerMUSD - *baseRes.BlendedPerMUSD) / *baseRes.BlendedPerMUSD * 100
				cr.VsBaselinePct = f64(pct)
			}
			if baseRes.ActiveBlendedPerMUSD != nil && *baseRes.ActiveBlendedPerMUSD > 0 && cr.ActiveBlendedPerMUSD != nil {
				apct := (*cr.ActiveBlendedPerMUSD - *baseRes.ActiveBlendedPerMUSD) / *baseRes.ActiveBlendedPerMUSD * 100
				cr.ActiveVsBaselinePct = f64(apct)
			}
			if baseRes.TotalCostUSD != nil && cr.TotalCostUSD != nil {
				sav := *baseRes.TotalCostUSD - *cr.TotalCostUSD
				cr.SavingsUSD = f64(sav)
			}
		}
		suite.Candidates = append(suite.Candidates, cr)
	}
	return suite
}
