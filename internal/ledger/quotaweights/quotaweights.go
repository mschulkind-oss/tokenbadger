// Package quotaweights holds the fitted weights that turn Claude Code subscription usage into an estimated
// share of the Claude plan's quota bars.
//
// A weight is the percent of a bar that one API-equivalent US dollar consumes: the recorded tokens of a
// subscription response at the model's list rates, times the weight of its model. The weights are fitted by
// tools/pricing_index.py from the owner's own quota readings (docs/research/pricing-index.md) and embedded
// here, so an estimate is only as current as weights.json.
package quotaweights

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

//go:embed weights.json
var embedded []byte

// Window ids, as the quota journal names the two bars.
const (
	FiveHour = "five_hour"
	Weekly   = "seven_day"
)

// Weights is weights.json.
type Weights struct {
	Generated     string           `json:"generated"`
	FittedFrom    *string          `json:"fitted_from"`
	FittedThrough *string          `json:"fitted_through"`
	SeatPrice     float64          `json:"seat_price_usd_per_month"`
	Intervals     map[string]int   `json:"intervals"`
	Models        map[string]Model `json:"models"`
}

// Model is one model's list rates and weights. A null weight is one the fit could not identify.
type Model struct {
	Name          string              `json:"name"`
	Rates         Rates               `json:"usd_per_million_tokens"`
	PercentPerUSD map[string]*float64 `json:"percent_per_usd"`
}

// Rates are USD per million tokens.
type Rates struct {
	Input        float64 `json:"input"`
	Output       float64 `json:"output"`
	CacheRead    float64 `json:"cache_read"`
	CacheWrite   float64 `json:"cache_write"`
	CacheWrite1h float64 `json:"cache_write_1h"`
}

// Tokens are one sum of subscription token counters.
type Tokens struct{ Input, Output, CacheRead, CacheWrite5m, CacheWrite1h, CacheWriteUnsplit int64 }

// Parse reads and checks a weights document.
func Parse(b []byte) (*Weights, error) {
	var w Weights
	if err := json.Unmarshal(b, &w); err != nil {
		return nil, err
	}
	if w.Generated == "" || len(w.Models) == 0 {
		return nil, errors.New("quota weights: no models")
	}
	for id, m := range w.Models {
		r := m.Rates
		if r.Input <= 0 || r.Output <= 0 || r.CacheRead < 0 || r.CacheWrite < 0 || r.CacheWrite1h < 0 {
			return nil, fmt.Errorf("quota weights: %s has invalid rates", id)
		}
		for window, v := range m.PercentPerUSD {
			if window != FiveHour && window != Weekly || (v != nil && *v <= 0) {
				return nil, fmt.Errorf("quota weights: %s has an invalid %s weight", id, window)
			}
		}
	}
	return &w, nil
}

var load = sync.OnceValues(func() (*Weights, error) { return Parse(embedded) })

// Embedded returns the weights this build carries.
func Embedded() (*Weights, error) { return load() }

// USD is the API-equivalent cost of t on model: the tokens at the model's list rates, with a cache write of
// unrecorded lifetime at the five-minute rate, as the fit counts it. ok is false for a model with no rates.
func (w *Weights) USD(model string, t Tokens) (usd float64, ok bool) {
	m, ok := w.Models[model]
	if !ok {
		return 0, false
	}
	r := m.Rates
	return (float64(t.Input)*r.Input + float64(t.Output)*r.Output + float64(t.CacheRead)*r.CacheRead +
		float64(t.CacheWrite5m+t.CacheWriteUnsplit)*r.CacheWrite + float64(t.CacheWrite1h)*r.CacheWrite1h) / 1e6, true
}

// Percent is the estimated percent of a window's bar that t on model consumed. ok is false when the model has
// no identified weight for the window.
func (w *Weights) Percent(window, model string, t Tokens) (percent float64, ok bool) {
	usd, ok := w.USD(model, t)
	if !ok {
		return 0, false
	}
	weight := w.Models[model].PercentPerUSD[window]
	if weight == nil {
		return 0, false
	}
	return usd * *weight, true
}
