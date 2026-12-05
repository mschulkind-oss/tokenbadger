package pricing

import (
	"strconv"
	"strings"
	"time"
)

// SubscriptionModelVersion names the shadow formula (PA-2): fee ÷ capacity
// at 100% utilization, a counterfactual floor labeled as such.
const SubscriptionModelVersion = "fee_over_capacity-v1"

// Null reasons. A null is always explainable from the payload alone; no
// unavailable field ever becomes 0.
const (
	ReasonNotApplicableByRegime = "not_applicable_by_regime"
	ReasonNoneByRegime          = "none_by_regime"
	ReasonRateUnknown           = "rate_unknown"
	ReasonTokensUnknown         = "tokens_unknown"
	ReasonRegimeUnknown         = "regime_unknown"
	ReasonFeeUnknown            = "fee_unknown"
	ReasonPeriodUnknown         = "period_unknown"
	ReasonCapacityUnknown       = "capacity_unknown"
	ReasonCapacityUnknownForMix = "capacity_unknown_for_mix"
)

// Component bases. ShadowBasis has exactly one legal value in R0: a metered
// card is never substituted for it, and "list_rate" is forbidden for
// subscription tokens.
const (
	BasisReported          = "reported"
	BasisCard              = "card"
	BasisCapacityAmortized = "capacity_amortized"
)

// Subscription is the configured capacity for one subscription route
// (price-model §5.1: fee / capacity_tokens at 100% utilization). Every
// field is required; a missing one is a named null reason, never a default.
// The values come from the config file's pricing.subscriptions, never from
// Go literals.
type Subscription struct {
	Route          string     `json:"route"`
	FeeUSD         *float64   `json:"fee_usd"`
	Period         string     `json:"period"`
	CapacityTokens *int64     `json:"capacity_tokens"`
	Models         []string   `json:"models"`
	MeasuredAt     *time.Time `json:"measured_at"`
	Source         string     `json:"source,omitempty"`
}

// Valid reports the first missing or malformed field as a null reason, and
// "" when the entry can price usage.
func (s *Subscription) Valid() string {
	if s == nil {
		return ReasonCapacityUnknown
	}
	if s.FeeUSD == nil || *s.FeeUSD <= 0 {
		return ReasonFeeUnknown
	}
	if periodHours(s.Period) <= 0 {
		return ReasonPeriodUnknown
	}
	if s.CapacityTokens == nil || *s.CapacityTokens <= 0 {
		return ReasonCapacityUnknown
	}
	if len(s.Models) == 0 {
		return ReasonCapacityUnknownForMix
	}
	if s.MeasuredAt == nil {
		return ReasonCapacityUnknown
	}
	return ""
}

// periodHours parses a period like "30d", "7d" or "24h". The period is
// provenance for the fee, not a divisor; it is validated because a period
// that cannot be read is a configuration error, not a zero.
func periodHours(period string) float64 {
	p := strings.TrimSpace(period)
	if p == "" {
		return 0
	}
	unit := p[len(p)-1]
	n, err := strconv.ParseFloat(p[:len(p)-1], 64)
	if err != nil || n <= 0 {
		return 0
	}
	switch unit {
	case 'd':
		return n * 24
	case 'h':
		return n
	case 'm':
		return n / 60
	}
	return 0
}

// ResolveSubscription finds the configured entry for a route and model.
// The second return is the named reason when no entry can price the row.
func ResolveSubscription(subs []Subscription, route, model string) (*Subscription, string) {
	if route == "" {
		return nil, ReasonCapacityUnknown
	}
	var found *Subscription
	for i := range subs {
		if subs[i].Route == route {
			found = &subs[i]
			break
		}
	}
	if found == nil {
		return nil, ReasonCapacityUnknown
	}
	if reason := found.Valid(); reason != "" {
		return nil, reason
	}
	// A capacity measured on one model mix does not transfer to another.
	inMix := false
	for _, m := range found.Models {
		if m == model {
			inMix = true
			break
		}
	}
	if !inMix {
		return nil, ReasonCapacityUnknownForMix
	}
	return found, ""
}

// ShadowFromCapacity is the subscription side of the blended dollar:
// tokens × (fee_usd / capacity_tokens). A metered card is never substituted
// for it.
func ShadowFromCapacity(m Mix, sub *Subscription) (*float64, string) {
	if sub == nil {
		return nil, ReasonCapacityUnknown
	}
	if reason := sub.Valid(); reason != "" {
		return nil, reason
	}
	tokens, reason := m.totalTokens()
	if reason != "" {
		return nil, reason
	}
	v := float64(tokens) * (*sub.FeeUSD / float64(*sub.CapacityTokens))
	return &v, ""
}
