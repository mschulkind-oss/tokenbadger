package pricing

import (
	"testing"
	"time"
)

func mustTime(t *testing.T, v string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatalf("parse %q: %v", v, err)
	}
	return ts.UTC()
}

func subRow() Mix {
	return Mix{
		Regime: RegimeSubscription, Route: "codex", Model: "gpt-5.1-codex",
		Input: pi(600_000_000), Output: pi(121_000_000), CacheRead: pi(0),
	}
}

// TestSubscriptionShadowFromConfiguredCapacity proves the configuration
// path, not just the code: a configured capacity prices a subscription row
// to tokens × fee / capacity.
func TestSubscriptionShadowFromConfiguredCapacity(t *testing.T) {
	c := Price(subRow(), nil, codexSub(t))
	want := float64(721_000_000) * (200.0 / 721_000_000)
	near(t, c.Shadow, want, "shadow")
	near(t, c.Blended, want, "blended")
	if c.ShadowBasis != BasisCapacityAmortized || c.ShadowNull != "" {
		t.Fatalf("basis/reason = %q/%q", c.ShadowBasis, c.ShadowNull)
	}
}

// TestSubscriptionUnconfiguredShadowNull: unconfigured is a first-class
// state — null with a named reason, never a list-rate stand-in, never 0.
func TestSubscriptionUnconfiguredShadowNull(t *testing.T) {
	c := Price(subRow(), nil, nil)
	if c.Shadow != nil || c.ShadowNull != ReasonCapacityUnknown || c.Blended != nil {
		t.Fatalf("unconfigured shadow = %+v, want null/capacity_unknown", c)
	}
}

// TestNoCardOnSubscriptionTokens: a card matching the model does not change
// the shadow, and removing it does not either.
func TestNoCardOnSubscriptionTokens(t *testing.T) {
	card := streamlake(t)
	withCard := Price(subRow(), &card, codexSub(t))
	without := Price(subRow(), nil, codexSub(t))
	near(t, withCard.Shadow, *without.Shadow, "shadow is fee ÷ capacity either way")
	if withCard.Actual != nil {
		t.Fatalf("card priced subscription tokens: actual = %v", *withCard.Actual)
	}
}

// TestResolveSubscriptionReasons names each unconfigured field.
func TestResolveSubscriptionReasons(t *testing.T) {
	measured := mustTime(t, "2026-10-01T00:00:00Z")
	base := Subscription{
		Route: "codex", FeeUSD: pf(200), Period: "30d",
		CapacityTokens: pi(721_000_000), Models: []string{"gpt-5.1-codex"},
		MeasuredAt: &measured,
	}
	cases := []struct {
		name  string
		mut   func(*Subscription)
		route string
		model string
		want  string
	}{
		{"no entry", func(*Subscription) {}, "claude-max", "claude-x", ReasonCapacityUnknown},
		{"fee unknown", func(s *Subscription) { s.FeeUSD = nil }, "codex", "gpt-5.1-codex", ReasonFeeUnknown},
		{"period unknown", func(s *Subscription) { s.Period = "" }, "codex", "gpt-5.1-codex", ReasonPeriodUnknown},
		{"capacity unknown", func(s *Subscription) { s.CapacityTokens = nil }, "codex", "gpt-5.1-codex", ReasonCapacityUnknown},
		{"outside measured mix", func(*Subscription) {}, "codex", "gpt-6-astra", ReasonCapacityUnknownForMix},
		{"measured_at missing", func(s *Subscription) { s.MeasuredAt = nil }, "codex", "gpt-5.1-codex", ReasonCapacityUnknown},
	}
	for _, c := range cases {
		s := base
		c.mut(&s)
		if _, got := ResolveSubscription([]Subscription{s}, c.route, c.model); got != c.want {
			t.Fatalf("%s: reason = %q, want %q", c.name, got, c.want)
		}
	}
	if _, got := ResolveSubscription([]Subscription{base}, "codex", "gpt-5.1-codex"); got != "" {
		t.Fatalf("configured entry resolved to reason %q", got)
	}
}
