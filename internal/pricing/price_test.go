package pricing

import (
	"math"
	"testing"
)

func pi(n int64) *int64     { return &n }
func pf(v float64) *float64 { return &v }

func near(t *testing.T, got *float64, want float64, what string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", what, want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", what, *got, want)
	}
}

func streamlake(t *testing.T) Card {
	t.Helper()
	c, err := ResolveCard("streamlake-floor@2026-10-21")
	if err != nil {
		t.Fatalf("ResolveCard: %v", err)
	}
	return c
}

func codexSub(t *testing.T) []Subscription {
	t.Helper()
	measured := mustTime(t, "2026-10-01T00:00:00Z")
	return []Subscription{{
		Route: "codex", FeeUSD: pf(200), Period: "30d",
		CapacityTokens: pi(721_000_000), Models: []string{"gpt-5.1-codex"},
		MeasuredAt: &measured, Source: "owner",
	}}
}

// TestMeteredAndShadowAreDisjoint is the whole cost model in one test:
// metered usage prices to actual (never shadow), subscription usage prices
// to shadow (never actual, never a card), and blended adds the two over
// different usage.
func TestMeteredAndShadowAreDisjoint(t *testing.T) {
	card := streamlake(t)

	metered := Mix{Regime: RegimeMetered, Input: pi(1_000_000), Output: pi(1_000_000), CacheRead: pi(0)}
	c := Price(metered, &card, nil)
	near(t, c.Actual, 0.150+0.600, "metered actual")
	if c.Shadow != nil || c.ShadowNull != ReasonNotApplicableByRegime {
		t.Fatalf("metered shadow = %v/%q, want nil/not_applicable_by_regime", c.Shadow, c.ShadowNull)
	}
	near(t, c.Blended, 0.75, "metered blended")

	// A reported bill is the actual; the card is not added on top.
	billed := metered
	billed.ReportedUSD = pf(1.00)
	c = Price(billed, &card, nil)
	near(t, c.Actual, 1.00, "billed actual")
	near(t, c.Blended, 1.00, "billed blended (not 1.75)")
	if c.ActualBasis != BasisReported {
		t.Fatalf("actual basis = %q, want reported", c.ActualBasis)
	}

	// Subscription usage prices to shadow, from fee ÷ capacity.
	subs := codexSub(t)
	subscription := Mix{
		Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex",
		Input: pi(10_000_000), Output: pi(2_000_000), CacheRead: pi(0),
	}
	c = Price(subscription, &card, subs)
	want := float64(12_000_000) * (200.0 / 721_000_000)
	near(t, c.Shadow, want, "subscription shadow")
	if c.Actual != nil || c.ActualNull != ReasonNoneByRegime {
		t.Fatalf("subscription actual = %v/%q, want nil/none_by_regime", c.Actual, c.ActualNull)
	}
	if c.ShadowBasis != BasisCapacityAmortized {
		t.Fatalf("shadow basis = %q", c.ShadowBasis)
	}
	near(t, c.Blended, want, "subscription blended")

	// The mixed rollup is exactly actual(metered) + shadow(subscription).
	tot := Rollup([]Mix{metered, subscription}, &card, subs)
	near(t, tot.Actual, 0.75, "rollup actual")
	near(t, tot.Shadow, want, "rollup shadow")
	near(t, tot.Blended, 0.75+want, "rollup blended")
	if tot.Rows != 2 || tot.CostUnknownN != 0 || tot.RegimeUnknownN != 0 {
		t.Fatalf("rollup counts = %+v", tot)
	}
}

// TestUnknownModelPricesNull: no bill and no card is a null with a named
// reason, counted — never $0.
func TestUnknownModelPricesNull(t *testing.T) {
	c := Price(Mix{Regime: RegimeMetered, Model: "mystery-1", Input: pi(5), Output: pi(5), CacheRead: pi(0)}, nil, nil)
	if c.Actual != nil || c.Blended != nil || c.ActualNull != ReasonRateUnknown {
		t.Fatalf("unknown model cost = %+v, want null/rate_unknown", c)
	}
	tot := Rollup([]Mix{
		{Regime: RegimeMetered, Model: "mystery-1", Input: pi(5), Output: pi(5), CacheRead: pi(0)},
	}, nil, nil)
	if tot.Blended != nil || tot.CostUnknownN != 1 {
		t.Fatalf("rollup = %+v, want null blended and one unknown", tot)
	}
	if len(tot.CostUnknownModels) != 1 || tot.CostUnknownModels[0] != "mystery-1" {
		t.Fatalf("cost_unknown_models = %v", tot.CostUnknownModels)
	}
}

// TestRegimeUnknownPoisonsBlended: a row the table cannot classify lands in
// neither subset, is counted, and nulls blended rather than being guessed.
func TestRegimeUnknownPoisonsBlended(t *testing.T) {
	card := streamlake(t)
	c := Price(Mix{Regime: RegimeUnknown, Model: "x", Input: pi(1), Output: pi(1), CacheRead: pi(0)}, &card, nil)
	if c.Actual != nil || c.Shadow != nil || c.Blended != nil {
		t.Fatalf("unknown regime priced a component: %+v", c)
	}
	tot := Rollup([]Mix{
		{Regime: RegimeMetered, Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0)},
		{Regime: RegimeUnknown, Model: "x", Input: pi(1), Output: pi(1), CacheRead: pi(0)},
	}, &card, nil)
	if tot.RegimeUnknownN != 1 || tot.Blended != nil {
		t.Fatalf("rollup = %+v, want regime_unknown_n 1 and null blended", tot)
	}
	near(t, tot.Actual, 0.150, "actual survives beside an unknown regime row")
}

// TestNilTokenFieldNullsShadow: a nil token field is unknown, never 0.
func TestNilTokenFieldNullsShadow(t *testing.T) {
	subs := codexSub(t)
	c := Price(Mix{
		Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex",
		Input: pi(10), Output: nil, CacheRead: pi(0),
	}, nil, subs)
	if c.Shadow != nil || c.ShadowNull != ReasonTokensUnknown || c.Blended != nil {
		t.Fatalf("nil token field = %+v, want null shadow/tokens_unknown", c)
	}
}

// TestZeroTokenMixIsZero: a measured zero-token mix is 0, the only legal
// zero.
func TestZeroTokenMixIsZero(t *testing.T) {
	card := streamlake(t)
	c := Price(Mix{Regime: RegimeMetered, Input: pi(0), Output: pi(0), CacheRead: pi(0)}, &card, nil)
	near(t, c.Actual, 0, "zero-token actual")
	near(t, c.Blended, 0, "zero-token blended")
}

// TestRollupCountsNullsByReason keeps a total from silently covering fewer
// rows than it claims.
func TestRollupCountsNullsByReason(t *testing.T) {
	subs := codexSub(t)
	tot := Rollup([]Mix{
		{Regime: RegimeMetered, Model: "mystery-2", Input: pi(1), Output: pi(1), CacheRead: pi(0)},
		{Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex", Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0)},
		{Regime: RegimeSubscription, Route: "claude-max", Model: "claude-x", Input: pi(1), Output: pi(1), CacheRead: pi(0)},
	}, nil, subs)
	if tot.Blended != nil {
		t.Fatalf("blended = %v, want null while a contributing row is unknown", *tot.Blended)
	}
	if tot.CostUnknownN != 2 {
		t.Fatalf("cost_unknown_n = %d, want 2", tot.CostUnknownN)
	}
	if tot.ActualNull != ReasonRateUnknown {
		t.Fatalf("actual null reason = %q, want rate_unknown", tot.ActualNull)
	}
	if tot.ShadowNull != ReasonCapacityUnknown {
		t.Fatalf("shadow null reason = %q, want capacity_unknown", tot.ShadowNull)
	}
	if got := tot.CostUnknownModels; len(got) != 2 || got[0] != "claude-x" || got[1] != "mystery-2" {
		t.Fatalf("cost_unknown_models = %v", got)
	}
}

// TestRollupAllSubscriptionHasNoActual: a component with no applicable rows
// contributes nothing, and blended is the applicable component.
func TestRollupAllSubscriptionHasNoActual(t *testing.T) {
	subs := codexSub(t)
	tot := Rollup([]Mix{{
		Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex",
		Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0),
	}}, nil, subs)
	if tot.Actual != nil || tot.ActualNull != ReasonNotApplicableByRegime {
		t.Fatalf("actual = %v/%q", tot.Actual, tot.ActualNull)
	}
	near(t, tot.Blended, float64(1_000_000)*(200.0/721_000_000), "blended = shadow")
}

// TestExplainCarriesDisjointFormulaAndCapacity: the explain block formats
// the components and never recomputes them.
func TestExplainCarriesDisjointFormulaAndCapacity(t *testing.T) {
	card := streamlake(t)
	subs := codexSub(t)
	sub, _ := ResolveSubscription(subs, "codex", "gpt-5.1-codex")
	c := Price(Mix{Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex",
		Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0)}, &card, subs)
	e := ExplainCost(c, &card, sub, "/api/v1/costs/price?range=24h")
	if e.Formula != ExplainFormula || e.Components.BlendedUSD == nil || *e.Components.BlendedUSD != *c.Blended {
		t.Fatalf("explain = %+v", e)
	}
	if e.ComponentBasis["shadow"] != BasisCapacityAmortized {
		t.Fatalf("component_basis = %v", e.ComponentBasis)
	}
	if e.CardVersion != card.Version || e.SubscriptionModelVersion != SubscriptionModelVersion {
		t.Fatalf("versions = %q/%q", e.CardVersion, e.SubscriptionModelVersion)
	}
	if e.Capacity == nil || e.Capacity.Route != "codex" || e.Capacity.MeasuredAt == "" {
		t.Fatalf("capacity = %+v", e.Capacity)
	}
	if e.NullReasons["actual"] != ReasonNoneByRegime {
		t.Fatalf("null_reasons = %v", e.NullReasons)
	}
}

func TestPriceCatalogFallbackWithoutCard(t *testing.T) {
	// Known catalog model resolves active rates when card == nil.
	known := Mix{
		Regime: RegimeMetered, Route: "bedrock", Model: "openai.gpt-6.1-sol",
		Input: pi(1_000_000), Output: pi(1_000_000), CacheRead: pi(0),
	}
	c := Price(known, nil, nil)
	if c.Actual == nil || c.Blended == nil {
		t.Fatalf("expected catalog-priced actual for known model, got %+v", c)
	}
	near(t, c.Actual, 2.0+10.0, "catalog fallback actual for openai.gpt-6.1-sol")

	// Known catalog model with missing tokens still returns tokens_unknown (no nil deref).
	missingTok := Mix{
		Regime: RegimeMetered, Route: "bedrock", Model: "openai.gpt-6.1-sol",
		Input: pi(1_000_000), Output: nil, CacheRead: pi(0),
	}
	mt := Price(missingTok, nil, nil)
	if mt.Actual != nil || mt.ActualNull != ReasonTokensUnknown {
		t.Fatalf("expected nil/tokens_unknown for missing tokens, got %+v", mt)
	}

	// Unknown model still yields null with rate_unknown.
	unknown := Mix{
		Regime: RegimeMetered, Model: "mystery-1",
		Input: pi(1_000_000), Output: pi(1_000_000), CacheRead: pi(0),
	}
	u := Price(unknown, nil, nil)
	if u.Actual != nil || u.Blended != nil || u.ActualNull != ReasonRateUnknown {
		t.Fatalf("expected nil/rate_unknown for unmapped model, got %+v", u)
	}
}

func TestRollupPopulatesBases(t *testing.T) {
	card := streamlake(t)
	subs := codexSub(t)

	// Uniform card-priced metered rollup -> ActualBasis = BasisCard, ShadowBasis = "".
	cardRoll := Rollup([]Mix{
		{Regime: RegimeMetered, Model: "deepseek-v4.1-flash", Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0)},
	}, &card, subs)
	if cardRoll.ActualBasis != BasisCard || cardRoll.ShadowBasis != "" {
		t.Fatalf("cardRoll bases = (%q, %q), want (%q, %q)", cardRoll.ActualBasis, cardRoll.ShadowBasis, BasisCard, "")
	}
	expCard := ExplainCost(cardRoll.Cost, &card, nil, "/api/v1/costs")
	if expCard.ComponentBasis["actual"] != BasisCard {
		t.Fatalf("cardRoll explain component_basis = %v, want actual=%q", expCard.ComponentBasis, BasisCard)
	}

	// Uniform reported metered rollup -> ActualBasis = BasisReported.
	rep := 1.25
	repRoll := Rollup([]Mix{
		{Regime: RegimeMetered, Model: "deepseek-v4.1-flash", ReportedUSD: &rep},
	}, &card, subs)
	if repRoll.ActualBasis != BasisReported {
		t.Fatalf("repRoll ActualBasis = %q, want %q", repRoll.ActualBasis, BasisReported)
	}

	// Mixed reported + card metered + subscription -> ActualBasis = BasisMixed, ShadowBasis = BasisCapacityAmortized.
	mixedRoll := Rollup([]Mix{
		{Regime: RegimeMetered, Model: "deepseek-v4.1-flash", ReportedUSD: &rep},
		{Regime: RegimeMetered, Model: "deepseek-v4.1-flash", Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0)},
		{Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex", Input: pi(1_000_000), Output: pi(0), CacheRead: pi(0)},
	}, &card, subs)
	if mixedRoll.ActualBasis != BasisMixed || mixedRoll.ShadowBasis != BasisCapacityAmortized {
		t.Fatalf("mixedRoll bases = (%q, %q), want (%q, %q)", mixedRoll.ActualBasis, mixedRoll.ShadowBasis, BasisMixed, BasisCapacityAmortized)
	}
	expMixed := ExplainCost(mixedRoll.Cost, &card, nil, "/api/v1/costs")
	if expMixed.ComponentBasis["actual"] != BasisMixed || expMixed.ComponentBasis["shadow"] != BasisCapacityAmortized {
		t.Fatalf("mixedRoll explain component_basis = %v", expMixed.ComponentBasis)
	}
}
