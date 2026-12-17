package pricing

import (
	"errors"
	"fmt"
	"math"
)

// TokenRates holds per-1,000,000-token list or metered prices in USD.
//
// CacheWritePerM is the short-lived (5m or 30m) cache-write rate. When nil,
// the provider charges no separate write premium, so PPI shape costing prices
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
// PPI workload-shape costing: *CacheWritePerM when explicitly set, or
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
	if err := shape.Validate(); err != nil {
		return 0, err
	}
	return r.CostForShape(shape) / shape.TotalTokens() * 1e6, nil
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

// Validate checks that all token counts are finite, non-negative, and sum to a positive total.
func (s WorkloadShape) Validate() error {
	for _, v := range []float64{s.Input, s.Output, s.CacheRead, s.CacheWrite} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return errors.New("pricing: workload shape contains negative or non-finite token count")
		}
	}
	total := s.TotalTokens()
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return errors.New("pricing: workload shape has no positive token total")
	}
	return nil
}

// PPIAnchor defines the reference model and index value for the Personal
// Pricing Index (PPI).
type PPIAnchor struct {
	ModelKey       string     `json:"model_key"`
	ReferenceIndex float64    `json:"reference_index"`
	Rates          TokenRates `json:"rates"`
}

// UnitPPIAnchor returns the model-neutral $1 / $5 / $0.05 / $1.25 unit anchor
// with ReferenceIndex = 1.0.
func UnitPPIAnchor() PPIAnchor {
	cw := 1.25
	return PPIAnchor{
		ModelKey:       "unit-1x-5x-0.05x-1.25x",
		ReferenceIndex: 1.0,
		Rates: TokenRates{
			InputPerM:      1.0,
			OutputPerM:     5.0,
			CacheReadPerM:  0.05,
			CacheWritePerM: &cw,
		},
	}
}

// ComputePPI computes the Personal Pricing Index (PPI) of rates against anchor
// at shape: anchor.ReferenceIndex * CostForShape(rates) / CostForShape(anchor).
func ComputePPI(rates TokenRates, shape WorkloadShape, anchor PPIAnchor) (float64, error) {
	if err := shape.Validate(); err != nil {
		return 0, err
	}
	if anchor.ReferenceIndex <= 0 || math.IsNaN(anchor.ReferenceIndex) || math.IsInf(anchor.ReferenceIndex, 0) {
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
