package derive

import (
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func streamlakeCard(t *testing.T) pricing.Card {
	t.Helper()
	c, err := pricing.ResolveCard("streamlake-floor@2026-10-21")
	if err != nil {
		t.Fatalf("ResolveCard: %v", err)
	}
	return c
}

func near(t *testing.T, got *float64, want float64, what string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", what, want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", what, *got, want)
	}
}

// TestPriceRollupPricedResult: the fixture prices to disjoint components,
// counts the unclassifiable row, and names the provenance.
func TestPriceRollupPricedResult(t *testing.T) {
	card := streamlakeCard(t)
	subs := []pricing.Subscription{localfixture.Subscription()}
	res := localfixture.PricedResult()

	got := PriceRollup(res, Filter{}, &card, subs)
	if got.Matched != len(res.Observations) {
		t.Fatalf("matched = %d, want %d", got.Matched, len(res.Observations))
	}
	if got.CardVersion != card.Version || got.SubscriptionModelVersion != pricing.SubscriptionModelVersion {
		t.Fatalf("versions = %q/%q", got.CardVersion, got.SubscriptionModelVersion)
	}
	if got.RegimeUnknownN != 1 {
		t.Fatalf("regime_unknown_n = %d, want 1", got.RegimeUnknownN)
	}
	if got.CostUnknownN != 0 {
		t.Fatalf("cost_unknown_n = %d, want 0", got.CostUnknownN)
	}
	if got.Actual == nil || got.Shadow == nil {
		t.Fatalf("components = %+v, want both priced", got.Totals)
	}
	// The unclassifiable row nulls blended rather than being guessed.
	if got.Blended != nil {
		t.Fatalf("blended = %v, want null while a row's regime is unknown", *got.Blended)
	}
	// The subscription row prices to tokens × fee ÷ capacity.
	wantShadow := float64(2_500_000) * (200.0 / 721_000_000)
	near(t, got.Shadow, wantShadow, "shadow")

	// Actual is the card-priced metered rows plus the reported bill; the
	// per-row arithmetic is TestPriceRollupTokenOnlyResult's job.
	if *got.Actual <= 0.0012 {
		t.Fatalf("actual = %v, want the bill plus card-priced metered rows", *got.Actual)
	}
}

// TestPriceRollupTokenOnlyResult: with no subscription usage the actual is
// the whole answer and shadow is not_applicable, not zero.
func TestPriceRollupTokenOnlyResult(t *testing.T) {
	card := streamlakeCard(t)
	got := PriceRollup(localfixture.Result(), Filter{}, &card, nil)
	// At rollup level a window with no subscription usage has no shadow to
	// report: none_by_regime, never zero. (A single metered row says
	// not_applicable_by_regime.)
	if got.Shadow != nil || got.ShadowNull != pricing.ReasonNoneByRegime {
		t.Fatalf("shadow = %v/%q", got.Shadow, got.ShadowNull)
	}
	if got.Blended == nil || *got.Blended != *got.Actual {
		t.Fatalf("blended = %v, want actual %v", got.Blended, got.Actual)
	}
	// 4 rows: input 10, output 5, cache-read 4 each on the streamlake card.
	want := 4 * (10*0.150 + 5*0.600 + 4*0.003) / 1e6
	near(t, got.Actual, want, "actual")
}

// TestPriceRollupFilterWindow: the filter is the window and the dimensions,
// and it excludes ambiguous-identity views like the token totals do.
func TestPriceRollupFilterWindow(t *testing.T) {
	card := streamlakeCard(t)
	res := localfixture.Result()
	since, _ := time.Parse(time.RFC3339, "2026-10-11T00:00:00Z")
	got := PriceRollup(res, Filter{Since: since}, &card, nil)
	if got.Matched != 1 {
		t.Fatalf("matched = %d, want the one row after since", got.Matched)
	}
	byRepo := PriceRollup(res, Filter{Projects: []string{"beta"}}, &card, nil)
	if byRepo.Matched != 1 {
		t.Fatalf("repo filter matched = %d, want 1", byRepo.Matched)
	}
	ambiguous := localfixture.Result()
	ambiguous.Observations[0].Disposition = "ambiguous_identity"
	if n := PriceRollup(ambiguous, Filter{}, &card, nil).Matched; n != 3 {
		t.Fatalf("ambiguous view counted: matched = %d, want 3", n)
	}
}

// TestRollupCountsNullsByReason: a metered window with no card prices to
// null with a named reason and counts the rows it could not price.
func TestRollupCountsNullsByReason(t *testing.T) {
	got := PriceRollup(localfixture.Result(), Filter{}, nil, nil)
	if got.CostUnknownN != 4 {
		t.Fatalf("cost_unknown_n = %d, want 4", got.CostUnknownN)
	}
	if got.Blended != nil || got.ActualNull != pricing.ReasonRateUnknown {
		t.Fatalf("rollup = %+v, want null blended with rate_unknown", got.Totals)
	}
	if len(got.CostUnknownModels) != 2 {
		t.Fatalf("cost_unknown_models = %v", got.CostUnknownModels)
	}
}

// TestPriceRollupSeparatesMixedGrains: mixed grains are never pooled into
// one dollar total or relabeled with the most-populated grain.
func TestPriceRollupSeparatesMixedGrains(t *testing.T) {
	card := streamlakeCard(t)
	res := localfixture.Result()
	res.Observations[0].Grain = "sdk_stream_invocation"
	res.Observations[1].Grain = "sdk_stream_invocation"
	res.Observations[2].Grain = "core"
	res.Observations[3].Grain = "core"

	got := PriceRollup(res, Filter{}, &card, nil)
	if got.Grain != "mixed_grains_not_pooled" {
		t.Fatalf("grain = %q, want mixed_grains_not_pooled", got.Grain)
	}
	if got.Blended != nil || got.Actual != nil || got.ActualNull != "mixed_grains_not_pooled" {
		t.Fatalf("mixed-grain totals must not pool: %+v", got.Totals)
	}
	if len(got.ByGrain) != 2 {
		t.Fatalf("by_grain len = %d, want 2: %+v", len(got.ByGrain), got.ByGrain)
	}
	perRow := (10*0.150 + 5*0.600 + 4*0.003) / 1e6
	for _, g := range got.ByGrain {
		if g.Matched != 2 {
			t.Fatalf("grain %q matched = %d, want 2", g.Grain, g.Matched)
		}
		near(t, g.Actual, 2*perRow, "grain "+g.Grain+" actual")
	}
}

// TestMixOfClassification keeps the partition in one place.
func TestMixOfClassification(t *testing.T) {
	res := localfixture.PricedResult()
	regimes := map[pricing.Regime]int{}
	for _, o := range res.Observations {
		regimes[MixOf(o).Regime]++
	}
	if regimes[pricing.RegimeSubscription] != 1 || regimes[pricing.RegimeUnknown] != 1 {
		t.Fatalf("regimes = %v", regimes)
	}
	if regimes[pricing.RegimeMarketplace]+regimes[pricing.RegimeMetered] != 5 {
		t.Fatalf("metered/marketplace rows = %v", regimes)
	}
}
