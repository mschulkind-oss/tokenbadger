package pricing

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	bedrockspend "github.com/mschulkind-oss/bedrock-spend"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
)

// WeeksPerMonth is the standard 52/12 conversion used by MPI subscription
// amortization (docs/reference/personal-pricing-index.md §6, tools/pricing_index.py).
const WeeksPerMonth = 52.0 / 12.0

// SourceKind identifies where a normalized rate entry originated.
type SourceKind string

const (
	SourceBedrock            SourceKind = "bedrock"
	SourceCopilot            SourceKind = "copilot"
	SourceOpenRouter         SourceKind = "openrouter"
	SourceRateCard           SourceKind = "rate_card"
	SourceClaudeSubscription SourceKind = "claude_subscription"
)

// LongContextMultipliers holds catalog long-context multipliers above a token threshold.
type LongContextMultipliers struct {
	Input      float64  `json:"input"`
	Output     float64  `json:"output"`
	CacheRead  float64  `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
}

// QuotaBarMetrics holds Claude subscription quota-bar weight conversion for
// one window ("five_hour" or "seven_day"). Nil pointers indicate an
// unidentified weight (never coerced to 0).
type QuotaBarMetrics struct {
	Window             string   `json:"window"`
	PercentPerUSD      *float64 `json:"percent_per_usd,omitempty"`
	ListUSDPer1PctBar  *float64 `json:"list_usd_per_1pct_bar,omitempty"`
	ListUSDPerFullBar  *float64 `json:"list_usd_per_full_bar,omitempty"`
	SubscriptionFactor *float64 `json:"subscription_factor,omitempty"`
}

// SubscriptionQuota holds Claude subscription seat pricing and quota-bar
// conversions for one model.
type SubscriptionQuota struct {
	SeatPriceUSDPerMonth float64          `json:"seat_price_usd_per_month"`
	WeeklySeatUSD        float64          `json:"weekly_seat_usd"`
	FiveHour             *QuotaBarMetrics `json:"five_hour,omitempty"`
	Weekly               *QuotaBarMetrics `json:"weekly,omitempty"`
}

// NormalizedRate is a single pricing entry from Bedrock, Copilot, OpenRouter,
// a pinned internal/pricing Card, or Claude subscription quota weights,
// represented on one comparable per-million-token scale.
type NormalizedRate struct {
	ID                   string                  `json:"id"`
	Source               SourceKind              `json:"source"`
	Provider             string                  `json:"provider"`
	Model                string                  `json:"model"`
	DisplayName          string                  `json:"display_name,omitempty"`
	Route                string                  `json:"route,omitempty"`
	Tier                 string                  `json:"tier,omitempty"`
	Regime               Regime                  `json:"regime"`
	EffectiveFrom        *time.Time              `json:"effective_from,omitempty"`
	EffectiveBefore      *time.Time              `json:"effective_before,omitempty"`
	ListRates            TokenRates              `json:"list_rates"`
	EffectiveRates       *TokenRates             `json:"effective_rates,omitempty"`
	Subscription         *SubscriptionQuota      `json:"subscription,omitempty"`
	LongContextThreshold *int64                  `json:"long_context_threshold,omitempty"`
	LongMultipliers      *LongContextMultipliers `json:"long_multipliers,omitempty"`
	SourceURL            string                  `json:"source_url,omitempty"`
	Confidence           string                  `json:"confidence,omitempty"`
	CheckedOn            string                  `json:"checked_on,omitempty"`
}

// IsActiveAt reports whether r is effective at timestamp t.
func (r NormalizedRate) IsActiveAt(t time.Time) bool {
	if r.EffectiveFrom != nil && t.Before(*r.EffectiveFrom) {
		return false
	}
	if r.EffectiveBefore != nil && !t.Before(*r.EffectiveBefore) {
		return false
	}
	return true
}

// HasEffectiveRates reports whether r has valid effective rates (always true
// for metered/card entries; true for subscription entries when weekly quota
// weight is identified).
func (r NormalizedRate) HasEffectiveRates() bool {
	return r.EffectiveRates != nil
}

// NormalizedComparison is the result of evaluating a NormalizedRate on a
// WorkloadShape and PPIAnchor, placing all sources on one comparable scale.
type NormalizedComparison struct {
	ID                 string     `json:"id"`
	Source             SourceKind `json:"source"`
	Provider           string     `json:"provider"`
	Model              string     `json:"model"`
	Route              string     `json:"route,omitempty"`
	Tier               string     `json:"tier,omitempty"`
	Regime             Regime     `json:"regime"`
	ListCostUSD        float64    `json:"list_cost_usd"`
	EffectiveCostUSD   float64    `json:"effective_cost_usd"`
	ListPerMUSD        float64    `json:"list_per_m_usd"`
	EffectivePerMUSD   float64    `json:"effective_per_m_usd"`
	PPI                float64    `json:"ppi_index"`
	VsAnchorRatio      float64    `json:"vs_anchor_ratio"`
	DiscountFactor     *float64   `json:"discount_factor,omitempty"`
	WeeklyUSDPer1Pct   *float64   `json:"weekly_usd_per_1pct,omitempty"`
	FiveHourUSDPer1Pct *float64   `json:"five_hour_usd_per_1pct,omitempty"`
}

// Compare evaluates r at shape against anchor. Returns an error if shape is
// empty, anchor is invalid, or r has an unidentified subscription weight.
func (r NormalizedRate) Compare(shape WorkloadShape, anchor PPIAnchor) (NormalizedComparison, error) {
	if r.EffectiveRates == nil {
		return NormalizedComparison{}, fmt.Errorf("pricing: %s has no identified effective rates", r.ID)
	}
	listPerM, err := r.ListRates.EffectivePerM(shape)
	if err != nil {
		return NormalizedComparison{}, err
	}
	effPerM, err := r.EffectiveRates.EffectivePerM(shape)
	if err != nil {
		return NormalizedComparison{}, err
	}
	ppi, err := ComputePPI(*r.EffectiveRates, shape, anchor)
	if err != nil {
		return NormalizedComparison{}, err
	}
	listCost := r.ListRates.CostForShape(shape)
	effCost := r.EffectiveRates.CostForShape(shape)

	out := NormalizedComparison{
		ID:               r.ID,
		Source:           r.Source,
		Provider:         r.Provider,
		Model:            r.Model,
		Route:            r.Route,
		Tier:             r.Tier,
		Regime:           r.Regime,
		ListCostUSD:      listCost,
		EffectiveCostUSD: effCost,
		ListPerMUSD:      listPerM,
		EffectivePerMUSD: effPerM,
		PPI:              ppi,
		VsAnchorRatio:    ppi / anchor.ReferenceIndex,
	}
	if effCost > 0 && listCost > 0 {
		d := listCost / effCost
		out.DiscountFactor = &d
	}
	if r.Subscription != nil {
		if r.Subscription.Weekly != nil && r.Subscription.Weekly.ListUSDPer1PctBar != nil {
			v := *r.Subscription.Weekly.ListUSDPer1PctBar
			out.WeeklyUSDPer1Pct = &v
		}
		if r.Subscription.FiveHour != nil && r.Subscription.FiveHour.ListUSDPer1PctBar != nil {
			v := *r.Subscription.FiveHour.ListUSDPer1PctBar
			out.FiveHourUSDPer1Pct = &v
		}
	}
	return out, nil
}

type rawBedrockCatalog struct {
	Revision        string          `json:"revision"`
	PerTokens       int64           `json:"per_tokens"`
	Entries         []rawBedrockRow `json:"entries"`
	ProviderEntries []rawBedrockRow `json:"provider_entries"`
}

type rawBedrockRow struct {
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	Route           string            `json:"route"`
	Tier            string            `json:"tier"`
	EffectiveFrom   *string           `json:"effective_from"`
	EffectiveBefore *string           `json:"effective_before"`
	Input           string            `json:"input"`
	Output          string            `json:"output"`
	CacheRead       string            `json:"cache_read"`
	CacheWrite      map[string]string `json:"cache_write"`
	LongThreshold   *int64            `json:"long_context_threshold"`
	LongMultipliers map[string]string `json:"long_multipliers"`
	RateID          string            `json:"rate_id"`
	SourceURL       string            `json:"source_url"`
	Confidence      string            `json:"confidence"`
	CheckedOn       string            `json:"checked_on"`
}

// LoadBedrockCatalog parses engines/bedrock-spend/catalog.json (or embedded
// bedrockspend.Catalog when data is nil/empty) into NormalizedRate entries for
// both Bedrock metered entries and Copilot provider entries.
func LoadBedrockCatalog(data []byte) ([]NormalizedRate, error) {
	if len(data) == 0 {
		data = bedrockspend.Catalog
	}
	var raw rawBedrockCatalog
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pricing: invalid bedrock catalog JSON: %w", err)
	}
	if raw.PerTokens <= 0 {
		return nil, fmt.Errorf("pricing: bedrock catalog per_tokens must be positive, got %d", raw.PerTokens)
	}
	if len(raw.Entries) == 0 {
		return nil, errors.New("pricing: bedrock catalog has no entries")
	}
	scale := 1_000_000.0 / float64(raw.PerTokens)

	out := make([]NormalizedRate, 0, len(raw.Entries)+len(raw.ProviderEntries))
	for _, row := range raw.Entries {
		nr, err := parseCatalogRow(row, SourceBedrock, "bedrock", scale)
		if err != nil {
			return nil, err
		}
		out = append(out, nr)
	}
	for _, row := range raw.ProviderEntries {
		prov := row.Provider
		if prov == "" {
			prov = "unknown"
		}
		src := SourceBedrock
		if prov == "github-copilot" || row.Route == "copilot" {
			src = SourceCopilot
		}
		nr, err := parseCatalogRow(row, src, prov, scale)
		if err != nil {
			return nil, err
		}
		out = append(out, nr)
	}
	return out, nil
}

func parseCatalogRow(row rawBedrockRow, src SourceKind, defaultProvider string, scale float64) (NormalizedRate, error) {
	inRate, err := strconv.ParseFloat(row.Input, 64)
	if err != nil {
		return NormalizedRate{}, fmt.Errorf("pricing: catalog %s input rate %q: %w", row.RateID, row.Input, err)
	}
	outRate, err := strconv.ParseFloat(row.Output, 64)
	if err != nil {
		return NormalizedRate{}, fmt.Errorf("pricing: catalog %s output rate %q: %w", row.RateID, row.Output, err)
	}
	crRate, err := strconv.ParseFloat(row.CacheRead, 64)
	if err != nil {
		return NormalizedRate{}, fmt.Errorf("pricing: catalog %s cache_read rate %q: %w", row.RateID, row.CacheRead, err)
	}

	rates := TokenRates{
		InputPerM:     inRate * scale,
		OutputPerM:    outRate * scale,
		CacheReadPerM: crRate * scale,
	}
	if shortStr, ok := row.CacheWrite["5m"]; ok {
		v, err := strconv.ParseFloat(shortStr, 64)
		if err != nil {
			return NormalizedRate{}, fmt.Errorf("pricing: catalog %s cache_write 5m %q: %w", row.RateID, shortStr, err)
		}
		scaled := v * scale
		rates.CacheWritePerM = &scaled
	} else if shortStr, ok := row.CacheWrite["30m"]; ok {
		v, err := strconv.ParseFloat(shortStr, 64)
		if err != nil {
			return NormalizedRate{}, fmt.Errorf("pricing: catalog %s cache_write 30m %q: %w", row.RateID, shortStr, err)
		}
		scaled := v * scale
		rates.CacheWritePerM = &scaled
	}
	if h1Str, ok := row.CacheWrite["1h"]; ok {
		v, err := strconv.ParseFloat(h1Str, 64)
		if err != nil {
			return NormalizedRate{}, fmt.Errorf("pricing: catalog %s cache_write 1h %q: %w", row.RateID, h1Str, err)
		}
		scaled := v * scale
		rates.CacheWrite1hPerM = &scaled
	}

	effFrom, err := parseCatalogTime(row.EffectiveFrom)
	if err != nil {
		return NormalizedRate{}, fmt.Errorf("pricing: catalog %s effective_from: %w", row.RateID, err)
	}
	effBefore, err := parseCatalogTime(row.EffectiveBefore)
	if err != nil {
		return NormalizedRate{}, fmt.Errorf("pricing: catalog %s effective_before: %w", row.RateID, err)
	}

	var longMult *LongContextMultipliers
	if len(row.LongMultipliers) > 0 {
		lm := &LongContextMultipliers{}
		if s, ok := row.LongMultipliers["input"]; ok {
			if lm.Input, err = strconv.ParseFloat(s, 64); err != nil {
				return NormalizedRate{}, fmt.Errorf("pricing: catalog %s long_multipliers.input: %w", row.RateID, err)
			}
		}
		if s, ok := row.LongMultipliers["output"]; ok {
			if lm.Output, err = strconv.ParseFloat(s, 64); err != nil {
				return NormalizedRate{}, fmt.Errorf("pricing: catalog %s long_multipliers.output: %w", row.RateID, err)
			}
		}
		if s, ok := row.LongMultipliers["cache_read"]; ok {
			if lm.CacheRead, err = strconv.ParseFloat(s, 64); err != nil {
				return NormalizedRate{}, fmt.Errorf("pricing: catalog %s long_multipliers.cache_read: %w", row.RateID, err)
			}
		}
		if s, ok := row.LongMultipliers["cache_write"]; ok {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return NormalizedRate{}, fmt.Errorf("pricing: catalog %s long_multipliers.cache_write: %w", row.RateID, err)
			}
			lm.CacheWrite = &v
		}
		longMult = lm
	}

	prov := row.Provider
	if prov == "" {
		prov = defaultProvider
	}
	id := row.RateID
	if id == "" {
		id = fmt.Sprintf("%s:%s:%s:%s", prov, row.Model, row.Route, row.Tier)
	}
	effRates := rates
	return NormalizedRate{
		ID:                   id,
		Source:               src,
		Provider:             prov,
		Model:                row.Model,
		Route:                row.Route,
		Tier:                 row.Tier,
		Regime:               RegimeMetered,
		EffectiveFrom:        effFrom,
		EffectiveBefore:      effBefore,
		ListRates:            rates,
		EffectiveRates:       &effRates,
		LongContextThreshold: row.LongThreshold,
		LongMultipliers:      longMult,
		SourceURL:            row.SourceURL,
		Confidence:           row.Confidence,
		CheckedOn:            row.CheckedOn,
	}, nil
}

func parseCatalogTime(raw *string) (*time.Time, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	s := strings.TrimSpace(*raw)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	return nil, fmt.Errorf("unrecognized timestamp %q", s)
}

// LoadClaudeSubscriptionRates converts quotaweights.Weights (or the embedded
// weights when w is nil) into NormalizedRate entries with list-equivalent USD
// per 1% weekly/5h bar and 100%-utilization amortized effective rates.
func LoadClaudeSubscriptionRates(w *quotaweights.Weights) ([]NormalizedRate, error) {
	if w == nil {
		var err error
		w, err = quotaweights.Embedded()
		if err != nil {
			return nil, fmt.Errorf("pricing: load embedded quota weights: %w", err)
		}
	}
	if w.SeatPrice <= 0 {
		return nil, fmt.Errorf("pricing: invalid Claude subscription seat price %v", w.SeatPrice)
	}
	weeklySeatUSD := w.SeatPrice / WeeksPerMonth

	ids := make([]string, 0, len(w.Models))
	for id := range w.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]NormalizedRate, 0, len(ids))
	for _, id := range ids {
		m := w.Models[id]
		cw := m.Rates.CacheWrite
		cw1h := m.Rates.CacheWrite1h
		listRates := TokenRates{
			InputPerM:        m.Rates.Input,
			OutputPerM:       m.Rates.Output,
			CacheReadPerM:    m.Rates.CacheRead,
			CacheWritePerM:   &cw,
			CacheWrite1hPerM: &cw1h,
		}

		fiveHour := buildQuotaBarMetrics(quotaweights.FiveHour, m.PercentPerUSD[quotaweights.FiveHour], weeklySeatUSD, false)
		weekly := buildQuotaBarMetrics(quotaweights.Weekly, m.PercentPerUSD[quotaweights.Weekly], weeklySeatUSD, true)

		var effRates *TokenRates
		if weekly != nil && weekly.SubscriptionFactor != nil {
			scaled := listRates.Scale(*weekly.SubscriptionFactor)
			effRates = &scaled
		}

		out = append(out, NormalizedRate{
			ID:             "claude-sub:" + id,
			Source:         SourceClaudeSubscription,
			Provider:       "anthropic",
			Model:          id,
			DisplayName:    m.Name,
			Route:          "claude-max",
			Tier:           "subscription",
			Regime:         RegimeSubscription,
			ListRates:      listRates,
			EffectiveRates: effRates,
			Subscription: &SubscriptionQuota{
				SeatPriceUSDPerMonth: w.SeatPrice,
				WeeklySeatUSD:        weeklySeatUSD,
				FiveHour:             fiveHour,
				Weekly:               weekly,
			},
			CheckedOn: w.Generated,
		})
	}
	return out, nil
}

func buildQuotaBarMetrics(window string, pctPerUSD *float64, weeklySeatUSD float64, includeSubFactor bool) *QuotaBarMetrics {
	if pctPerUSD == nil || *pctPerUSD <= 0 {
		return &QuotaBarMetrics{Window: window}
	}
	p := *pctPerUSD
	usdPer1Pct := 1.0 / p
	usdPerFullBar := 100.0 / p
	m := &QuotaBarMetrics{
		Window:            window,
		PercentPerUSD:     &p,
		ListUSDPer1PctBar: &usdPer1Pct,
		ListUSDPerFullBar: &usdPerFullBar,
	}
	if includeSubFactor {
		factor := weeklySeatUSD / usdPerFullBar
		m.SubscriptionFactor = &factor
	}
	return m
}

// FromCard converts a pinned internal/pricing.Card into a NormalizedRate.
func FromCard(c Card) NormalizedRate {
	rates := c.ToTokenRates()
	effRates := rates
	return NormalizedRate{
		ID:             "card:" + c.Version,
		Source:         SourceRateCard,
		Provider:       c.Route,
		Model:          c.Route,
		Route:          c.Route,
		Tier:           "standard",
		Regime:         c.Regime,
		ListRates:      rates,
		EffectiveRates: &effRates,
	}
}

// FromPPIRateCard constructs a NormalizedRate for an OpenRouter or custom PPI
// rate card on the unified scale.
func FromPPIRateCard(id string, source SourceKind, provider, model, route string, rates TokenRates) NormalizedRate {
	effRates := rates
	regime := RegimeMetered
	if source == SourceOpenRouter || source == SourceRateCard {
		regime = RegimeMarketplace
	}
	return NormalizedRate{
		ID:             id,
		Source:         source,
		Provider:       provider,
		Model:          model,
		Route:          route,
		Tier:           "standard",
		Regime:         regime,
		ListRates:      rates,
		EffectiveRates: &effRates,
	}
}

// UnifiedCatalog combines Bedrock catalog rates, Copilot provider rates,
// Claude subscription quota-bar rates, and pinned internal/pricing rate cards
// into one queryable and comparable collection.
type UnifiedCatalog struct {
	rates []NormalizedRate
}

// DefaultUnifiedCatalog loads the embedded Bedrock/Copilot catalog, embedded
// Claude subscription quota weights, and all pinned internal/pricing Cards.
func DefaultUnifiedCatalog() (*UnifiedCatalog, error) {
	catRates, err := LoadBedrockCatalog(nil)
	if err != nil {
		return nil, err
	}
	subRates, err := LoadClaudeSubscriptionRates(nil)
	if err != nil {
		return nil, err
	}
	versions := CardVersions()
	cardRates := make([]NormalizedRate, 0, len(versions))
	for _, v := range versions {
		c, err := ResolveCard(v)
		if err != nil {
			return nil, err
		}
		cardRates = append(cardRates, FromCard(c))
	}

	all := make([]NormalizedRate, 0, len(catRates)+len(subRates)+len(cardRates))
	all = append(all, catRates...)
	all = append(all, subRates...)
	all = append(all, cardRates...)
	return &UnifiedCatalog{rates: all}, nil
}

// NewUnifiedCatalog creates a UnifiedCatalog from explicit NormalizedRate entries.
func NewUnifiedCatalog(rates ...NormalizedRate) *UnifiedCatalog {
	cp := make([]NormalizedRate, len(rates))
	copy(cp, rates)
	return &UnifiedCatalog{rates: cp}
}

// Add appends additional NormalizedRate entries (such as OpenRouter/PPI cards).
func (u *UnifiedCatalog) Add(rates ...NormalizedRate) {
	u.rates = append(u.rates, rates...)
}

// Rates returns a copy of all entries in the catalog.
func (u *UnifiedCatalog) Rates() []NormalizedRate {
	out := make([]NormalizedRate, len(u.rates))
	copy(out, u.rates)
	return out
}

// Lookup filters entries by optional source, model, route, tier, and active time.
// Empty string parameters match all values; nil at skips time filtering.
func (u *UnifiedCatalog) Lookup(source SourceKind, model, route, tier string, at *time.Time) []NormalizedRate {
	var out []NormalizedRate
	for _, r := range u.rates {
		if source != "" && r.Source != source {
			continue
		}
		if model != "" && r.Model != model {
			continue
		}
		if route != "" && r.Route != route {
			continue
		}
		if tier != "" && r.Tier != tier {
			continue
		}
		if at != nil && !r.IsActiveAt(*at) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ResolveAnchor looks up an active metered catalog entry for model and
// returns a PPIAnchor whose ReferenceIndex is the model's list input price
// (or 1.0 if InputPerM <= 0). Multi-route/tier matches break ties
// deterministically: route == "global", tier == "standard", then lowest ID.
func (u *UnifiedCatalog) ResolveAnchor(model string, at *time.Time) (PPIAnchor, error) {
	if model == "" {
		return PPIAnchor{}, fmt.Errorf("pricing: anchor model must not be empty (or omit --anchor for %s)", UnitPPIAnchor().ModelKey)
	}
	var candidates []NormalizedRate
	availSet := make(map[string]struct{})
	for _, r := range u.rates {
		if r.Regime != RegimeMetered {
			continue
		}
		if at != nil && !r.IsActiveAt(*at) {
			continue
		}
		availSet[r.Model] = struct{}{}
		if r.Model == model {
			candidates = append(candidates, r)
		}
	}
	if len(candidates) == 0 {
		avail := make([]string, 0, len(availSet))
		for m := range availSet {
			avail = append(avail, m)
		}
		sort.Strings(avail)
		if len(avail) > 8 {
			avail = append(avail[:8], "...")
		}
		return PPIAnchor{}, fmt.Errorf("pricing: unknown anchor model %q (omit --anchor for %s; available metered models include: %v)",
			model, UnitPPIAnchor().ModelKey, avail)
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		aGlobal, bGlobal := a.Route == "global", b.Route == "global"
		if aGlobal != bGlobal {
			return aGlobal
		}
		aStd, bStd := a.Tier == "standard", b.Tier == "standard"
		if aStd != bStd {
			return aStd
		}
		return a.ID < b.ID
	})
	best := candidates[0]
	refIdx := best.ListRates.InputPerM
	if refIdx <= 0 {
		refIdx = 1.0
	}
	return PPIAnchor{
		ModelKey:       best.Model,
		ReferenceIndex: refIdx,
		Rates:          best.ListRates,
	}, nil
}

func stripVendorPrefix(model string) string {
	for _, p := range []string{"anthropic.", "openai."} {
		if strings.HasPrefix(model, p) {
			return strings.TrimPrefix(model, p)
		}
	}
	return model
}

// ResolveMeteredRate looks up an active metered catalog entry for model (and
// optional route), returning its TokenRates. Exact model matches take precedence;
// if none match, common vendor prefixes ("anthropic.", "openai.") are stripped
// and compared. Ties break deterministically: exact route, "global" route,
// "standard" tier, open-ended effective window, then lowest ID.
func (u *UnifiedCatalog) ResolveMeteredRate(model, route string, at *time.Time) (TokenRates, bool) {
	if u == nil || model == "" {
		return TokenRates{}, false
	}
	var exact, stripped []NormalizedRate
	normModel := stripVendorPrefix(model)
	for _, r := range u.rates {
		if r.Regime != RegimeMetered || r.Model == "" {
			continue
		}
		if at != nil && !r.IsActiveAt(*at) {
			continue
		}
		if r.Model == model {
			exact = append(exact, r)
		} else if stripVendorPrefix(r.Model) == normModel {
			stripped = append(stripped, r)
		}
	}
	candidates := exact
	if len(candidates) == 0 {
		candidates = stripped
	}
	if len(candidates) == 0 {
		return TokenRates{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if route != "" {
			aExactRoute, bExactRoute := a.Route == route, b.Route == route
			if aExactRoute != bExactRoute {
				return aExactRoute
			}
		}
		aGlobal, bGlobal := a.Route == "global", b.Route == "global"
		if aGlobal != bGlobal {
			return aGlobal
		}
		aStd, bStd := a.Tier == "standard", b.Tier == "standard"
		if aStd != bStd {
			return aStd
		}
		aOpen, bOpen := a.EffectiveBefore == nil, b.EffectiveBefore == nil
		if aOpen != bOpen {
			return aOpen
		}
		return a.ID < b.ID
	})
	return candidates[0].ListRates, true
}

// CompareAll evaluates every rate entry that has identified effective rates
// (and is active at `at`, if non-nil) on shape and anchor, returning results
// sorted by PPI ascending, then ID ascending.
func (u *UnifiedCatalog) CompareAll(shape WorkloadShape, anchor PPIAnchor, at *time.Time) ([]NormalizedComparison, error) {
	if err := shape.Validate(); err != nil {
		return nil, err
	}
	out := make([]NormalizedComparison, 0, len(u.rates))
	for _, r := range u.rates {
		if at != nil && !r.IsActiveAt(*at) {
			continue
		}
		if !r.HasEffectiveRates() {
			continue
		}
		cmp, err := r.Compare(shape, anchor)
		if err != nil {
			return nil, err
		}
		out = append(out, cmp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PPI != out[j].PPI {
			return out[i].PPI < out[j].PPI
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
