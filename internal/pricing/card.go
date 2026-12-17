// Package pricing is the only place tokens become dollars (parent §7.2
// "Reprice", design §3). It is pure and clock-free: tokens + a pinned card +
// a configured capacity in, a Cost out. It imports stdlib only.
package pricing

import (
	"fmt"
	"sort"
)

// Regime is a row's billing regime. It is never the pre/post-pinning era
// split: there is no era boundary here.
type Regime string

const (
	RegimeMetered      Regime = "metered"
	RegimeMarketplace  Regime = "marketplace"
	RegimeSubscription Regime = "subscription"
	RegimeUnknown      Regime = "unknown"
)

// Card prices METERED usage only. A card is never applied to
// subscription-covered tokens (design §3: "not repriced as if metered").
type Card struct {
	Version       string // "<route>@<date>", e.g. "streamlake-floor@2026-10-21"
	Route         string // "streamlake-floor" | "kilo"
	Regime        Regime // "metered" | "marketplace"
	InputPerM     float64
	OutputPerM    float64
	CacheReadPerM float64
}

// Card versions are pinned in cards.go, not read from
// data/rate-cards/latest.json: that artifact is a fetched marketplace dump
// with no stable identity and no subscription rows, and a deep link must be
// able to pin a card.
var cards = map[string]Card{
	"streamlake-floor@2026-10-21": {
		Version: "streamlake-floor@2026-10-21", Route: "streamlake-floor", Regime: RegimeMarketplace,
		InputPerM: 0.150, OutputPerM: 0.600, CacheReadPerM: 0.003,
	},
	"kilo@2026-10-21": {
		Version: "kilo@2026-10-21", Route: "kilo", Regime: RegimeMarketplace,
		InputPerM: 0.300, OutputPerM: 1.200, CacheReadPerM: 0.006,
	},
}

// CardVersions lists the pinned versions, sorted, for a picker or a test.
func CardVersions() []string {
	out := make([]string, 0, len(cards))
	for v := range cards {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// ResolveCard returns the pinned card for an explicit version. Empty or
// unknown versions return an error: callers that allow an omitted card should
// use ResolveOptionalCard instead.
func ResolveCard(version string) (Card, error) {
	c, ok := cards[version]
	if !ok {
		return Card{}, fmt.Errorf("card_version_unknown: %s", version)
	}
	return c, nil
}

// ResolveOptionalCard resolves a pinned card when version is non-empty, or
// returns (nil, nil) when version is omitted so callers fall back to the
// unified catalog.
func ResolveOptionalCard(version string) (*Card, error) {
	if version == "" {
		return nil, nil
	}
	c, err := ResolveCard(version)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// CardVersion returns card.Version, or "" when card is nil.
func CardVersion(card *Card) string {
	if card == nil {
		return ""
	}
	return card.Version
}
