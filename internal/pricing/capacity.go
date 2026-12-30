package pricing

import (
	"sort"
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
	BasisMixed             = "mixed"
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
	var matchedRoute bool
	var anyValid bool
	var firstInvalidReason string
	for i := range subs {
		if subs[i].Route != route {
			continue
		}
		matchedRoute = true
		if reason := subs[i].Valid(); reason != "" {
			if firstInvalidReason == "" {
				firstInvalidReason = reason
			}
			continue
		}
		anyValid = true
		// A capacity measured on one model mix does not transfer to another.
		for _, m := range subs[i].Models {
			if m == model {
				return &subs[i], ""
			}
		}
	}
	if !matchedRoute {
		return nil, ReasonCapacityUnknown
	}
	if anyValid {
		return nil, ReasonCapacityUnknownForMix
	}
	return nil, firstInvalidReason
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

// AccountPoolAlias maps one or more distinct credential identifiers onto a
// single shared capacity pool (price-model §5.1, OQ-PM5).
type AccountPoolAlias struct {
	PoolID      string   `json:"pool_id"`
	Credentials []string `json:"credentials"`
	Description string   `json:"description,omitempty"`
}

// ResolvedAccountPool identifies the capacity pool for a credential (OQ-PM5).
// By default, each distinct credential maps to its own unshared pool; when
// configured in AccountPools, aliased credentials merge into one explicitly
// flagged shared pool.
type ResolvedAccountPool struct {
	PoolID      string   `json:"pool_id"`
	Credential  string   `json:"credential"`
	Shared      bool     `json:"shared"`
	Credentials []string `json:"credentials,omitempty"`
	Description string   `json:"description,omitempty"`
}

// ResolveAccountPool resolves credential against configured shared-account
// pool aliases. Unmatched credentials default to a non-shared pool keyed by
// the credential itself.
func ResolveAccountPool(credential string, aliases []AccountPoolAlias) ResolvedAccountPool {
	cred := strings.TrimSpace(credential)
	for _, a := range aliases {
		poolID := strings.TrimSpace(a.PoolID)
		if poolID == "" {
			continue
		}
		for _, c := range a.Credentials {
			if strings.TrimSpace(c) == cred && cred != "" {
				creds := make([]string, 0, len(a.Credentials))
				seen := make(map[string]struct{}, len(a.Credentials))
				for _, item := range a.Credentials {
					trimmed := strings.TrimSpace(item)
					if trimmed == "" {
						continue
					}
					if _, ok := seen[trimmed]; ok {
						continue
					}
					seen[trimmed] = struct{}{}
					creds = append(creds, trimmed)
				}
				sort.Strings(creds)
				return ResolvedAccountPool{
					PoolID:      poolID,
					Credential:  cred,
					Shared:      true,
					Credentials: creds,
					Description: a.Description,
				}
			}
		}
	}
	if cred == "" {
		return ResolvedAccountPool{Shared: false}
	}
	return ResolvedAccountPool{
		PoolID:      cred,
		Credential:  cred,
		Shared:      false,
		Credentials: []string{cred},
	}
}

// ProjectWindowUsage is one project's observed usage in a subscription window.
type ProjectWindowUsage struct {
	ProjectID           string  `json:"project_id"`
	ObservedQuotaWeight float64 `json:"observed_quota_weight"`
	ObservedTokens      int64   `json:"observed_tokens"`
	// UnweightedTokens are tokens in this project whose model/field had no
	// measured quota weight, reducing coverage for the project's share.
	UnweightedTokens int64 `json:"unweighted_tokens,omitempty"`
}

// WindowAmortizationInput describes a subscription window and per-project
// quota-weight observations for OQ-PM3 amortization.
type WindowAmortizationInput struct {
	WindowID       string               `json:"window_id,omitempty"`
	Pool           ResolvedAccountPool  `json:"pool"`
	FeeUSD         *float64             `json:"fee_usd"`
	CapacityTokens *int64               `json:"capacity_tokens,omitempty"`
	CapacityQuota  *float64             `json:"capacity_quota,omitempty"`
	Projects       []ProjectWindowUsage `json:"projects"`
}

// ProjectAmortization is one project's estimated allocation of window
// capacity and fee by observed quota-weight share (OQ-PM3). It is never
// actual spend and is nil wherever capacity is unmeasured.
type ProjectAmortization struct {
	ProjectID               string        `json:"project_id"`
	Fidelity                FieldFidelity `json:"fidelity"` // always "estimated"
	IsActualSpend           bool          `json:"is_actual_spend"`
	Share                   float64       `json:"share"`
	Coverage                float64       `json:"coverage"`
	ObservedQuotaWeight     float64       `json:"observed_quota_weight"`
	ObservedTokens          int64         `json:"observed_tokens"`
	UnweightedTokens        int64         `json:"unweighted_tokens,omitempty"`
	AllocatedCapacityTokens *float64      `json:"allocated_capacity_tokens,omitempty"`
	AllocatedCapacityQuota  *float64      `json:"allocated_capacity_quota,omitempty"`
	AmortizedCostUSD        *float64      `json:"amortized_cost_usd"`
	NullReason              string        `json:"null_reason,omitempty"`
}

// WindowAmortization is the canonical fleet-level window capacity plus
// per-project estimated allocations (OQ-PM3).
type WindowAmortization struct {
	WindowID               string                `json:"window_id,omitempty"`
	Pool                   ResolvedAccountPool   `json:"pool"`
	Fidelity               FieldFidelity         `json:"fidelity"` // always "estimated"
	IsActualSpend          bool                  `json:"is_actual_spend"`
	FeeUSD                 *float64              `json:"fee_usd"`
	CapacityTokens         *int64                `json:"capacity_tokens,omitempty"`
	CapacityQuota          *float64              `json:"capacity_quota,omitempty"`
	AmortizedRateUSDPerTok *float64              `json:"amortized_rate_usd_per_token"`
	Coverage               float64               `json:"coverage"`
	NullReason             string                `json:"null_reason,omitempty"`
	Projects               []ProjectAmortization `json:"projects"`
}

// AmortizeByProject allocates window capacity across projects by observed
// quota-weight share per window (price-model §5.1, OQ-PM3). Allocations are
// labelled "estimated" with coverage, never presented as actual spend, and
// return nil amortized cost wherever capacity (or fee) is unmeasured.
func AmortizeByProject(in WindowAmortizationInput) WindowAmortization {
	out := WindowAmortization{
		WindowID:       in.WindowID,
		Pool:           in.Pool,
		Fidelity:       FidelityEstimated,
		IsActualSpend:  false,
		FeeUSD:         in.FeeUSD,
		CapacityTokens: in.CapacityTokens,
		CapacityQuota:  in.CapacityQuota,
		Projects:       make([]ProjectAmortization, 0, len(in.Projects)),
	}

	hasCapTokens := in.CapacityTokens != nil && *in.CapacityTokens > 0
	hasCapQuota := in.CapacityQuota != nil && *in.CapacityQuota > 0
	hasFee := in.FeeUSD != nil && *in.FeeUSD > 0

	var nullReason string
	if !hasCapTokens && !hasCapQuota {
		nullReason = ReasonCapacityUnknown
	} else if !hasFee {
		nullReason = ReasonFeeUnknown
	}
	out.NullReason = nullReason

	if hasCapTokens && hasFee {
		r := *in.FeeUSD / float64(*in.CapacityTokens)
		out.AmortizedRateUSDPerTok = &r
	}

	var totalWeight float64
	var totalObservedTokens, totalAllTokens int64
	for _, p := range in.Projects {
		if p.ObservedQuotaWeight > 0 {
			totalWeight += p.ObservedQuotaWeight
		}
		if p.ObservedTokens > 0 {
			totalObservedTokens += p.ObservedTokens
			totalAllTokens += p.ObservedTokens
		}
		if p.UnweightedTokens > 0 {
			totalAllTokens += p.UnweightedTokens
		}
	}

	if totalAllTokens > 0 {
		out.Coverage = float64(totalObservedTokens) / float64(totalAllTokens)
	} else if totalWeight > 0 {
		out.Coverage = 1.0
	}

	for _, p := range in.Projects {
		pa := ProjectAmortization{
			ProjectID:           p.ProjectID,
			Fidelity:            FidelityEstimated,
			IsActualSpend:       false,
			ObservedQuotaWeight: p.ObservedQuotaWeight,
			ObservedTokens:      p.ObservedTokens,
			UnweightedTokens:    p.UnweightedTokens,
		}

		pTotal := p.ObservedTokens + p.UnweightedTokens
		if pTotal > 0 {
			pa.Coverage = float64(p.ObservedTokens) / float64(pTotal)
		} else if p.ObservedQuotaWeight > 0 {
			pa.Coverage = 1.0
		}

		if totalWeight > 0 && p.ObservedQuotaWeight > 0 {
			pa.Share = p.ObservedQuotaWeight / totalWeight
		}

		if nullReason != "" {
			pa.NullReason = nullReason
			out.Projects = append(out.Projects, pa)
			continue
		}

		if totalWeight <= 0 {
			pa.NullReason = ReasonTokensUnknown
			out.Projects = append(out.Projects, pa)
			continue
		}

		cost := *in.FeeUSD * pa.Share
		pa.AmortizedCostUSD = &cost
		if hasCapTokens {
			capTok := float64(*in.CapacityTokens) * pa.Share
			pa.AllocatedCapacityTokens = &capTok
		}
		if hasCapQuota {
			capQ := *in.CapacityQuota * pa.Share
			pa.AllocatedCapacityQuota = &capQ
		}
		out.Projects = append(out.Projects, pa)
	}

	return out
}
