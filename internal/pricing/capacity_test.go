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

func TestResolveAccountPool(t *testing.T) {
	aliases := []AccountPoolAlias{
		{
			PoolID:      "claude-shared-team",
			Credentials: []string{"acct-alpha", "acct-beta"},
			Description: "shared Claude Max credentials",
		},
	}

	// Default: unaliased credential gets its own non-shared pool.
	unaliased := ResolveAccountPool("acct-gamma", aliases)
	if unaliased.Shared {
		t.Fatalf("expected unaliased credential to be non-shared, got %+v", unaliased)
	}
	if unaliased.PoolID != "acct-gamma" || unaliased.Credential != "acct-gamma" {
		t.Fatalf("unexpected default pool: %+v", unaliased)
	}

	// Aliased credentials merge into one explicitly flagged shared pool.
	pA := ResolveAccountPool("acct-alpha", aliases)
	pB := ResolveAccountPool("acct-beta", aliases)
	if !pA.Shared || !pB.Shared {
		t.Fatalf("expected shared=true for aliased credentials: %+v, %+v", pA, pB)
	}
	if pA.PoolID != "claude-shared-team" || pB.PoolID != "claude-shared-team" {
		t.Fatalf("expected merged pool_id claude-shared-team, got %q and %q", pA.PoolID, pB.PoolID)
	}
	if len(pA.Credentials) != 2 || pA.Credentials[0] != "acct-alpha" || pA.Credentials[1] != "acct-beta" {
		t.Fatalf("unexpected pool credentials: %+v", pA.Credentials)
	}
}

func TestAmortizeByProject(t *testing.T) {
	pool := ResolveAccountPool("acct-alpha", []AccountPoolAlias{
		{PoolID: "shared-pool", Credentials: []string{"acct-alpha", "acct-beta"}},
	})
	capTokens := int64(1_000_000)
	capQuota := 100.0
	fee := 200.0

	res := AmortizeByProject(WindowAmortizationInput{
		WindowID:       "win-2026-12-07",
		Pool:           pool,
		FeeUSD:         &fee,
		CapacityTokens: &capTokens,
		CapacityQuota:  &capQuota,
		Projects: []ProjectWindowUsage{
			{
				ProjectID:           "proj-a",
				ObservedQuotaWeight: 75.0,
				ObservedTokens:      750_000,
			},
			{
				ProjectID:           "proj-b",
				ObservedQuotaWeight: 25.0,
				ObservedTokens:      200_000,
				UnweightedTokens:    50_000,
			},
		},
	})

	if res.Fidelity != FidelityEstimated || res.IsActualSpend {
		t.Fatalf("expected estimated non-actual allocation, got fidelity=%q actual=%v", res.Fidelity, res.IsActualSpend)
	}
	if !res.Pool.Shared || res.Pool.PoolID != "shared-pool" {
		t.Fatalf("expected shared pool metadata preserved, got %+v", res.Pool)
	}
	near(t, res.AmortizedRateUSDPerTok, 200.0/1_000_000.0, "amortized_rate")
	// Fleet coverage: (750k + 200k) / (750k + 200k + 50k) = 0.95.
	if res.Coverage < 0.9499 || res.Coverage > 0.9501 {
		t.Fatalf("window coverage = %v, want 0.95", res.Coverage)
	}
	if len(res.Projects) != 2 {
		t.Fatalf("expected 2 projects, got %d", len(res.Projects))
	}

	pa := res.Projects[0]
	if pa.Fidelity != FidelityEstimated || pa.IsActualSpend {
		t.Fatalf("project a must be estimated and not actual spend: %+v", pa)
	}
	if pa.Share != 0.75 || pa.Coverage != 1.0 {
		t.Fatalf("project a share/coverage = %v/%v, want 0.75/1.0", pa.Share, pa.Coverage)
	}
	near(t, pa.AmortizedCostUSD, 150.0, "proj-a amortized cost")
	near(t, pa.AllocatedCapacityTokens, 750_000.0, "proj-a allocated tokens")

	pb := res.Projects[1]
	if pb.Share != 0.25 || pb.Coverage < 0.7999 || pb.Coverage > 0.8001 {
		t.Fatalf("project b share/coverage = %v/%v, want 0.25/0.80", pb.Share, pb.Coverage)
	}
	near(t, pb.AmortizedCostUSD, 50.0, "proj-b amortized cost")
}

func TestAmortizeByProjectUnmeasuredCapacityYieldsNil(t *testing.T) {
	fee := 200.0
	res := AmortizeByProject(WindowAmortizationInput{
		WindowID: "win-unmeasured",
		Pool:     ResolveAccountPool("acct-solo", nil),
		FeeUSD:   &fee,
		// CapacityTokens and CapacityQuota both nil => unmeasured capacity.
		Projects: []ProjectWindowUsage{
			{ProjectID: "proj-a", ObservedQuotaWeight: 60.0, ObservedTokens: 600_000},
		},
	})
	if res.AmortizedRateUSDPerTok != nil {
		t.Fatalf("expected nil amortized rate for unmeasured capacity, got %v", *res.AmortizedRateUSDPerTok)
	}
	if res.NullReason != ReasonCapacityUnknown {
		t.Fatalf("null_reason = %q, want %q", res.NullReason, ReasonCapacityUnknown)
	}
	if len(res.Projects) != 1 || res.Projects[0].AmortizedCostUSD != nil {
		t.Fatalf("expected nil project amortized cost for unmeasured capacity, got %+v", res.Projects)
	}
	if res.Projects[0].AllocatedCapacityTokens != nil || res.Projects[0].AllocatedCapacityQuota != nil {
		t.Fatalf("expected nil allocated capacity for unmeasured capacity, got %+v", res.Projects[0])
	}
}

func TestAuditP2S9_ResolveSubscriptionSharedRoute(t *testing.T) {
	fee := 200.0
	capA := int64(1_000_000)
	capB := int64(500_000)
	measured := mustTime(t, "2026-10-01T00:00:00Z")
	subs := []Subscription{
		{
			Route:          "claude-max",
			FeeUSD:         &fee,
			Period:         "30d",
			CapacityTokens: &capA,
			Models:         []string{"claude-sonnet-4"},
			MeasuredAt:     &measured,
		},
		{
			Route:          "claude-max",
			FeeUSD:         &fee,
			Period:         "30d",
			CapacityTokens: &capB,
			Models:         []string{"claude-opus-4"},
			MeasuredAt:     &measured,
		},
	}

	sub, reason := ResolveSubscription(subs, "claude-max", "claude-opus-4")
	if reason != "" || sub == nil {
		t.Fatalf("expected second subscription to match claude-opus-4, got sub=%v reason=%q", sub, reason)
	}
	if sub.CapacityTokens == nil || *sub.CapacityTokens != capB {
		t.Fatalf("expected second subscription capacity %d, got %+v", capB, sub.CapacityTokens)
	}

	if _, reason := ResolveSubscription(subs, "claude-max", "claude-haiku-4"); reason != ReasonCapacityUnknownForMix {
		t.Fatalf("expected %q for unconfigured model, got %q", ReasonCapacityUnknownForMix, reason)
	}
}
