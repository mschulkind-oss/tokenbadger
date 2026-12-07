package pricing

import (
	"errors"
	"fmt"
	"math"
)

// TokenRates holds per-1,000,000-token list or metered prices in USD.
//
// CacheWritePerM is the short-lived (5m or 30m) cache-write rate. When nil,
// the provider charges no separate write premium, so MPI shape costing prices
// cache-write tokens at InputPerM (matching tools/pricing_index.py). An
// explicit 0.0 means cache writes are free (e.g. implicit prefix caching).
type TokenRates struct {
	InputPerM        float64  `json:"input_per_m"`
	OutputPerM       float64  `json:"output_per_m"`
	CacheReadPerM    float64  `json:"cache_read_per_m"`
	CacheWritePerM   *float64 `json:"cache_write_per_m,omitempty"`
	CacheWrite1hPerM *float64 `json:"cache_write_1h_per_m,omitempty"`
}

// EffectiveCacheWritePerM returns the rate applied to cache-write tokens in
// MPI workload-shape costing: *CacheWritePerM when explicitly set, or
// InputPerM when nil.
func (r TokenRates) EffectiveCacheWritePerM() float64 {
	if r.CacheWritePerM != nil {
		return *r.CacheWritePerM
	}
	return r.InputPerM
}

// Scale returns a copy of r with every rate multiplied by factor.
func (r TokenRates) Scale(factor float64) TokenRates {
	out := TokenRates{
		InputPerM:     r.InputPerM * factor,
		OutputPerM:    r.OutputPerM * factor,
		CacheReadPerM: r.CacheReadPerM * factor,
	}
	if r.CacheWritePerM != nil {
		v := *r.CacheWritePerM * factor
		out.CacheWritePerM = &v
	}
	if r.CacheWrite1hPerM != nil {
		v := *r.CacheWrite1hPerM * factor
		out.CacheWrite1hPerM = &v
	}
	return out
}

// CostForShape returns the total USD cost of shape at r's per-million rates.
func (r TokenRates) CostForShape(shape WorkloadShape) float64 {
	return (shape.Input*r.InputPerM +
		shape.Output*r.OutputPerM +
		shape.CacheRead*r.CacheReadPerM +
		shape.CacheWrite*r.EffectiveCacheWritePerM()) / 1e6
}

// EffectivePerM returns the blended USD per 1,000,000 total tokens for shape.
func (r TokenRates) EffectivePerM(shape WorkloadShape) (float64, error) {
	total := shape.TotalTokens()
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return 0, errors.New("pricing: workload shape has no positive token total")
	}
	return r.CostForShape(shape) / total * 1e6, nil
}

// WorkloadShape is a token mix (counts or proportional weights) used to
// evaluate different rate cards on one comparable scale.
type WorkloadShape struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

// TotalTokens returns the sum of all token classes in the shape.
func (s WorkloadShape) TotalTokens() float64 {
	return s.Input + s.Output + s.CacheRead + s.CacheWrite
}

// DefaultWorkhorseShape returns the 7-day DeepSeek workhorse baseline from
// docs/reference/personal-pricing-index.md (2026-11-13: 54.74M input,
// 11.88M output, 2053.55M cache_read, 0 cache_write).
func DefaultWorkhorseShape() WorkloadShape {
	return WorkloadShape{
		Input:      54.74e6,
		Output:     11.88e6,
		CacheRead:  2053.55e6,
		CacheWrite: 0,
	}
}

// DefaultCorpusShape returns the two-week corpus shape from
// docs/research/pricing-index-subscription.md (2026-11-05 to 2026-11-19).
func DefaultCorpusShape() WorkloadShape {
	return WorkloadShape{
		Input:      144_975_863,
		Output:     185_265_123,
		CacheRead:  34_422_402_590,
		CacheWrite: 1_763_639_214,
	}
}

// MPIAnchor defines the reference model and index value for Matt's Pricing
// Index (MPI). The standard anchor is Sol 6.1 at list rates with index 2.0.
type MPIAnchor struct {
	ModelKey       string     `json:"model_key"`
	ReferenceIndex float64    `json:"reference_index"`
	Rates          TokenRates `json:"rates"`
}

// DefaultMPIAnchor returns the standard Sol 6.1 list-rate anchor (index 2.0).
func DefaultMPIAnchor() MPIAnchor {
	cw := 2.5
	return MPIAnchor{
		ModelKey:       "sol-6.1",
		ReferenceIndex: 2.0,
		Rates: TokenRates{
			InputPerM:      2.0,
			OutputPerM:     10.0,
			CacheReadPerM:  0.1,
			CacheWritePerM: &cw,
		},
	}
}

// ComputeMPI computes the Personal Pricing Index (MPI) of rates against anchor
// at shape: anchor.ReferenceIndex * CostForShape(rates) / CostForShape(anchor).
func ComputeMPI(rates TokenRates, shape WorkloadShape, anchor MPIAnchor) (float64, error) {
	if shape.TotalTokens() <= 0 {
		return 0, errors.New("pricing: workload shape has no positive token total")
	}
	if anchor.ReferenceIndex <= 0 {
		return 0, fmt.Errorf("pricing: invalid anchor reference index %v", anchor.ReferenceIndex)
	}
	anchorCost := anchor.Rates.CostForShape(shape)
	if anchorCost <= 0 || math.IsNaN(anchorCost) || math.IsInf(anchorCost, 0) {
		return 0, errors.New("pricing: anchor cost on workload shape must be positive")
	}
	return anchor.ReferenceIndex * (rates.CostForShape(shape) / anchorCost), nil
}

// ToTokenRates converts a pinned metered/marketplace Card to TokenRates.
// Card does not model a separate cache-write rate, so CacheWritePerM is nil.
func (c Card) ToTokenRates() TokenRates {
	return TokenRates{
		InputPerM:     c.InputPerM,
		OutputPerM:    c.OutputPerM,
		CacheReadPerM: c.CacheReadPerM,
	}
}
