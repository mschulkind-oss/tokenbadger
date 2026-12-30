package pricing

import (
	"sort"
	"strings"
	"sync"
)

var (
	defaultCatOnce sync.Once
	defaultCat     *UnifiedCatalog
)

func defaultCatalog() *UnifiedCatalog {
	defaultCatOnce.Do(func() {
		cat, err := DefaultUnifiedCatalog()
		if err == nil {
			defaultCat = cat
		}
	})
	return defaultCat
}

// Labels are the only display names for the three components (design §3):
// actual is metered, shadow is subscription priced by fee ÷ capacity, and
// blended is never rendered unlabeled.
const (
	LabelActual  = "metered"
	LabelShadow  = "subscription (fee ÷ capacity)"
	LabelBlended = "blended"
)

// Mix is one regime's tokens. A row is priced through exactly one Mix:
// metered/marketplace tokens and subscription tokens never share one, so
// the two components always describe different usage.
type Mix struct {
	Regime Regime
	// Route is the subscription route ("codex", "claude-max") for a
	// subscription row, or the card route for a metered one.
	Route string
	// Model is the row's model: the capacity mix check and the
	// cost_unknown_models list read it.
	Model                    string
	Input, Output, CacheRead *int64   // nil = unknown, never 0
	ReportedUSD              *float64 // parseable provider-reported dollars, nil = none
}

func (m Mix) totalTokens() (int64, string) {
	if m.Input == nil || m.Output == nil || m.CacheRead == nil {
		return 0, ReasonTokensUnknown
	}
	return *m.Input + *m.Output + *m.CacheRead, ""
}

// Cost is one row's (or one rollup's) dollars. Every field is nil when it
// is unknown or does not apply; nothing unavailable becomes 0.
type Cost struct {
	Actual  *float64 `json:"actual_usd"`
	Shadow  *float64 `json:"shadow_usd"`
	Blended *float64 `json:"blended_usd"`
	// ActualBasis is "reported" (a bill) or "card" (a card-priced metered
	// estimate); ShadowBasis is "capacity_amortized" and nothing else.
	ActualBasis string `json:"actual_basis,omitempty"`
	ShadowBasis string `json:"shadow_basis,omitempty"`
	// ActualNull/ShadowNull carry the reason when that component is nil.
	ActualNull string `json:"actual_null_reason,omitempty"`
	ShadowNull string `json:"shadow_null_reason,omitempty"`
	// Unknown lists this row's null reasons so a null is explainable from
	// the payload alone.
	Unknown []string `json:"unknown,omitempty"`
}

func f64(v float64) *float64 { return &v }

func (c *Cost) noteReason(reason string) {
	if reason == "" {
		return
	}
	for _, r := range c.Unknown {
		if r == reason {
			return
		}
	}
	c.Unknown = append(c.Unknown, reason)
}

// Price prices one row through exactly one Mix:
//
//	metered/marketplace → actual = reported bill, else card list rate; shadow does not apply
//	subscription        → shadow = tokens × fee ÷ capacity;          actual does not apply
//	unknown             → neither component; blended null
//
// blended = actual(metered) + shadow(subscription) over disjoint usage. A
// component that does not apply to the row's regime contributes nothing; a
// component whose data is missing makes blended null.
//
// card is the row's route card (ResolveCard pins the route); which models a
// route serves is the caller's concern, so a metered row with no card is
// rate_unknown rather than silently unpriced.
func Price(m Mix, card *Card, subs []Subscription) Cost {
	c := Cost{}
	switch m.Regime {
	case RegimeMetered, RegimeMarketplace:
		c.ShadowNull = ReasonNotApplicableByRegime
		switch {
		case m.ReportedUSD != nil:
			// The reported bill is the actual; the card is not added on top.
			c.Actual, c.ActualBasis = f64(*m.ReportedUSD), BasisReported
		case m.Input == nil || m.Output == nil || m.CacheRead == nil:
			c.ActualNull = ReasonTokensUnknown
		case card != nil:
			v := (float64(*m.Input)*card.InputPerM +
				float64(*m.Output)*card.OutputPerM +
				float64(*m.CacheRead)*card.CacheReadPerM) / 1e6
			c.Actual, c.ActualBasis = f64(v), BasisCard
		default:
			rates, ok := defaultCatalog().ResolveMeteredRate(m.Model, m.Route, nil)
			if !ok {
				c.ActualNull = ReasonRateUnknown
				break
			}
			v := (float64(*m.Input)*rates.InputPerM +
				float64(*m.Output)*rates.OutputPerM +
				float64(*m.CacheRead)*rates.CacheReadPerM) / 1e6
			c.Actual, c.ActualBasis = f64(v), BasisCard
		}
		c.Blended = c.Actual
	case RegimeSubscription:
		c.ActualNull = ReasonNoneByRegime
		sub, reason := ResolveSubscription(subs, m.Route, m.Model)
		if reason != "" {
			c.ShadowNull = reason
			break
		}
		shadow, reason := ShadowFromCapacity(m, sub)
		if reason != "" {
			c.ShadowNull = reason
			break
		}
		c.Shadow, c.ShadowBasis = shadow, BasisCapacityAmortized
		c.Blended = c.Shadow
	default:
		c.ActualNull = ReasonRegimeUnknown
		c.ShadowNull = ReasonRegimeUnknown
	}
	c.noteReason(c.ActualNull)
	c.noteReason(c.ShadowNull)
	return c
}

// Totals is a rollup: the components summed over the rows where they apply,
// the unknown rows counted by reason. A total never silently covers fewer
// rows than it claims.
type Totals struct {
	Cost
	Rows              int      `json:"rows"`
	CostUnknownN      int      `json:"cost_unknown_n"`
	CostUnknownModels []string `json:"cost_unknown_models"`
	RegimeUnknownN    int      `json:"regime_unknown_n"`
}

// Rollup prices every row and sums each component over the rows where it
// applies. An unknown contributing row nulls the component it should have
// filled, and blended with it.
func Rollup(rows []Mix, card *Card, subs []Subscription) Totals {
	t := Totals{Rows: len(rows)}
	var actual, shadow float64
	actualBad, shadowBad := "", ""
	actualApplicable, shadowApplicable := false, false
	actualBasis := ""
	unknownModels := map[string]bool{}

	for _, m := range rows {
		c := Price(m, card, subs)
		switch m.Regime {
		case RegimeMetered, RegimeMarketplace:
			actualApplicable = true
			if c.Actual != nil {
				actual += *c.Actual
				if c.ActualBasis != "" {
					if actualBasis == "" {
						actualBasis = c.ActualBasis
					} else if actualBasis != c.ActualBasis {
						actualBasis = BasisMixed
					}
				}
			} else {
				if actualBad == "" {
					actualBad = c.ActualNull
				}
				t.CostUnknownN++
				unknownModels[m.Model] = true
			}
		case RegimeSubscription:
			shadowApplicable = true
			if c.Shadow != nil {
				shadow += *c.Shadow
			} else {
				if shadowBad == "" {
					shadowBad = c.ShadowNull
				}
				t.CostUnknownN++
				unknownModels[m.Model] = true
			}
		default:
			// Unknown regime contributes to neither component and poisons
			// blended rather than being guessed into one.
			t.RegimeUnknownN++
			unknownModels[m.Model] = true
		}
	}

	switch {
	case !actualApplicable:
		// No metered usage in the window: this component has nothing to
		// describe, so it contributes nothing rather than claiming $0.
		t.ActualNull = ReasonNotApplicableByRegime
	case actualBad != "":
		// A contributing row is unknown: the total may not cover fewer rows
		// than it claims.
		t.ActualNull = actualBad
	default:
		t.Actual = f64(actual)
		t.ActualBasis = actualBasis
	}
	switch {
	case !shadowApplicable:
		t.ShadowNull = ReasonNoneByRegime
	case shadowBad != "":
		t.ShadowNull = shadowBad
	default:
		t.Shadow = f64(shadow)
		t.ShadowBasis = BasisCapacityAmortized
	}

	poisoned := actualBad != "" || shadowBad != "" || t.RegimeUnknownN > 0
	switch {
	case poisoned:
		t.Blended = nil
		if t.RegimeUnknownN > 0 {
			t.noteReason(ReasonRegimeUnknown)
		}
	case t.Actual != nil || t.Shadow != nil:
		sum := 0.0
		if t.Actual != nil {
			sum += *t.Actual
		}
		if t.Shadow != nil {
			sum += *t.Shadow
		}
		t.Blended = f64(sum)
	}
	t.noteReason(t.ActualNull)
	t.noteReason(t.ShadowNull)
	t.CostUnknownModels = sortedKeys(unknownModels)
	return t
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		if k == "" {
			continue
		}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Explain is the payload behind a derived number (design §4.3): the
// component never recomputes, it formats components and prints formula.
type Explain struct {
	Formula                  string            `json:"formula"`
	Components               ExplainComponents `json:"components"`
	ComponentBasis           map[string]string `json:"component_basis"`
	CardVersion              string            `json:"card_version,omitempty"`
	SubscriptionModelVersion string            `json:"subscription_model_version"`
	Capacity                 *ExplainCapacity  `json:"capacity,omitempty"`
	NullReasons              map[string]string `json:"null_reasons"`
	Inputs                   string            `json:"inputs"`
}

// ExplainComponents are the three dollars as the wire shape names them.
type ExplainComponents struct {
	ActualUSD  *float64 `json:"actual_usd"`
	ShadowUSD  *float64 `json:"shadow_usd"`
	BlendedUSD *float64 `json:"blended_usd"`
}

// ExplainCapacity is the configured capacity entry that priced the shadow
// side, echoed so the counterfactual is auditable.
type ExplainCapacity struct {
	Route          string   `json:"route"`
	FeeUSD         *float64 `json:"fee_usd"`
	Period         string   `json:"period"`
	CapacityTokens *int64   `json:"capacity_tokens"`
	Models         []string `json:"models,omitempty"`
	MeasuredAt     string   `json:"measured_at,omitempty"`
}

// ExplainFormula is the disjoint-usage formula, stated once.
const ExplainFormula = "blended = actual(metered) + shadow(subscription), disjoint usage"

// ExplainCost renders the explanation block for a cost and the card and
// capacity that priced it. inputs reproduces the rollup as a URL.
func ExplainCost(c Cost, card *Card, sub *Subscription, inputs string) Explain {
	e := Explain{
		Formula: ExplainFormula,
		Components: ExplainComponents{
			ActualUSD: c.Actual, ShadowUSD: c.Shadow, BlendedUSD: c.Blended,
		},
		ComponentBasis:           map[string]string{},
		SubscriptionModelVersion: SubscriptionModelVersion,
		NullReasons:              map[string]string{},
		Inputs:                   inputs,
	}
	if card != nil {
		e.CardVersion = card.Version
	}
	if c.ActualBasis != "" {
		e.ComponentBasis["actual"] = c.ActualBasis
	}
	if c.ShadowBasis != "" {
		e.ComponentBasis["shadow"] = c.ShadowBasis
	}
	if c.ActualNull != "" {
		e.NullReasons["actual"] = c.ActualNull
	}
	if c.ShadowNull != "" {
		e.NullReasons["shadow"] = c.ShadowNull
	}
	if sub != nil {
		entry := &ExplainCapacity{
			Route: sub.Route, FeeUSD: sub.FeeUSD, Period: sub.Period,
			CapacityTokens: sub.CapacityTokens, Models: sub.Models,
		}
		if sub.MeasuredAt != nil {
			entry.MeasuredAt = sub.MeasuredAt.UTC().Format("2006-01-02T15:04:05Z")
		}
		e.Capacity = entry
	}
	return e
}

// RegimeLabel renders a regime for a provenance line without inventing one.
func RegimeLabel(r Regime) string {
	s := string(r)
	if s == "" {
		return string(RegimeUnknown)
	}
	return strings.ToLower(s)
}
