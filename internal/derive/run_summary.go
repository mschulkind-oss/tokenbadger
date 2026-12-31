// Architecture and invariants: docs/reference/run-summary-cli.md
package derive

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// RunSummarySchemaVersion is the schema_version emitted by BuildRunSummary.
const RunSummarySchemaVersion = 1

// RunSummaryOptions configures BuildRunSummary without performing I/O.
type RunSummaryOptions struct {
	Homes        []string
	Defaults     bool
	Agent        string // "all", "pi", "claude", "claude-projects", "codex", "copilot", "gemini", "agy"
	Since        time.Time
	AsOf         time.Time
	GeneratedAt  time.Time
	PPIShapeMode string                 // "run" | "none" | "shape_file"
	PPIShape     *pricing.WorkloadShape // non-nil when PPIShapeMode == "shape_file"
	PPIAnchor    pricing.PPIAnchor      // defaults to pricing.UnitPPIAnchor() if zero
	Catalog      *pricing.UnifiedCatalog
	Card         *pricing.Card // nil unless --card-version specified
	CardVersion  *string
}

// RunSummary is the schema_version: 1 one-shot run summary payload.
type RunSummary struct {
	SchemaVersion int                `json:"schema_version"`
	GeneratedAt   time.Time          `json:"generated_at"`
	Scope         RunSummaryScope    `json:"scope"`
	Observations  int                `json:"observations"`
	Tokens        RunSummaryTokens   `json:"tokens"`
	Cache         RunSummaryCache    `json:"cache"`
	Activity      RunSummaryActivity `json:"activity"`
	Pricing       RunSummaryPricing  `json:"pricing"`
	ByModel       []RunSummaryModel  `json:"by_model"`
	NullReasons   map[string]string  `json:"null_reasons"`
	Coverage      []local.Coverage   `json:"coverage"`
	Warnings      []local.Warning    `json:"warnings"`
}

// RunSummaryScope records the resolved scan scope and options.
type RunSummaryScope struct {
	Homes          []string   `json:"homes"`
	Defaults       bool       `json:"defaults"`
	Agent          string     `json:"agent"`
	PPIShapeSource string     `json:"ppi_shape_source"`
	PPIAnchor      string     `json:"ppi_anchor"`
	CardVersion    *string    `json:"card_version"`
	Since          *time.Time `json:"since"`
	AsOf           time.Time  `json:"as_of"`
}

// RunSummaryTokens holds summed observed token counts across additive rows.
type RunSummaryTokens struct {
	Input      *int64 `json:"input"`
	CacheRead  *int64 `json:"cache_read"`
	CacheWrite *int64 `json:"cache_write"`
	Output     *int64 `json:"output"`
	Reasoning  *int64 `json:"reasoning"`
	Total      *int64 `json:"total"`
}

// RunSummaryCache holds canonical cache hit rate and <5m cold-drop counts.
type RunSummaryCache struct {
	CacheHitPct          *float64 `json:"cache_hit_pct"`
	Denominator          string   `json:"denominator"`
	ColdDrops            *int64   `json:"cold_drops"`
	EligiblePairsUnder5m *int64   `json:"eligible_pairs_under_5m"`
}

// RunSummaryActivity holds turn count, wall time, and unpooled TTFT quantiles.
type RunSummaryActivity struct {
	Turns     *int64   `json:"turns"`
	ToolCalls *int64   `json:"tool_calls"`
	WallMS    *int64   `json:"wall_ms"`
	TTFTGrain *string  `json:"ttft_grain"`
	TTFTMSP50 *float64 `json:"ttft_ms_p50"`
	TTFTMSP90 *float64 `json:"ttft_ms_p90"`
}

// RunSummaryPricing holds actual/shadow/blended USD and user-derived PPI metrics.
type RunSummaryPricing struct {
	ActualUSD              *float64               `json:"actual_usd"`
	ShadowUSD              *float64               `json:"shadow_usd"`
	BlendedUSD             *float64               `json:"blended_usd"`
	PPIAnchor              string                 `json:"ppi_anchor"`
	PPIShapeSource         string                 `json:"ppi_shape_source"`
	PPIShape               *pricing.WorkloadShape `json:"ppi_shape"`
	PPICostUSD             *float64               `json:"ppi_cost_usd"`
	PPIEffectiveUSDPerMTok *float64               `json:"ppi_effective_usd_per_mtok"`
	PPIIndex               *float64               `json:"ppi_index"`
}

// RunSummaryModel holds per-(model, provider, agent) rollups and PPI metrics.
type RunSummaryModel struct {
	Model                  string            `json:"model"`
	Provider               string            `json:"provider"`
	Agent                  string            `json:"agent"`
	Observations           int               `json:"observations"`
	Tokens                 RunSummaryTokens  `json:"tokens"`
	CacheHitPct            *float64          `json:"cache_hit_pct"`
	ColdDrops              *int64            `json:"cold_drops"`
	Turns                  *int64            `json:"turns"`
	ActualUSD              *float64          `json:"actual_usd"`
	ShadowUSD              *float64          `json:"shadow_usd"`
	BlendedUSD             *float64          `json:"blended_usd"`
	PPICostUSD             *float64          `json:"ppi_cost_usd"`
	PPIEffectiveUSDPerMTok *float64          `json:"ppi_effective_usd_per_mtok"`
	PPIIndex               *float64          `json:"ppi_index"`
	NullReasons            map[string]string `json:"null_reasons"`
}

// BuildRunSummary derives a schema_version: 1 RunSummary from res without
// performing disk, clock, or network I/O.
func BuildRunSummary(res local.Result, opts RunSummaryOptions) (RunSummary, error) {
	if !opts.Since.IsZero() && !opts.AsOf.IsZero() && opts.Since.After(opts.AsOf) {
		return RunSummary{}, fmt.Errorf("derive: since (%s) must not be after as-of (%s)", opts.Since.UTC().Format(time.RFC3339), opts.AsOf.UTC().Format(time.RFC3339))
	}
	shapeMode := opts.PPIShapeMode
	if shapeMode == "" {
		shapeMode = "run"
	}
	switch shapeMode {
	case "run", "none", "shape_file":
	default:
		return RunSummary{}, fmt.Errorf("derive: invalid ppi shape mode %q", shapeMode)
	}
	if shapeMode == "shape_file" {
		if opts.PPIShape == nil {
			return RunSummary{}, errors.New("derive: ppi shape_file mode requires non-nil PPIShape")
		}
		if err := opts.PPIShape.Validate(); err != nil {
			return RunSummary{}, err
		}
	}

	anchor := opts.PPIAnchor
	if anchor.ReferenceIndex <= 0 {
		anchor = pricing.UnitPPIAnchor()
	}
	cat := opts.Catalog
	if cat == nil && shapeMode != "none" {
		loaded, err := pricing.DefaultUnifiedCatalog()
		if err != nil {
			return RunSummary{}, err
		}
		cat = loaded
	}

	agentScope := opts.Agent
	if agentScope == "" {
		agentScope = "all"
	}

	homes := make([]string, len(opts.Homes))
	copy(homes, opts.Homes)

	var sincePtr *time.Time
	if !opts.Since.IsZero() {
		u := opts.Since.UTC()
		sincePtr = &u
	}
	asOf := opts.AsOf.UTC()
	genAt := opts.GeneratedAt.UTC()

	cov := make([]local.Coverage, len(res.Coverage))
	copy(cov, res.Coverage)
	warns := make([]local.Warning, len(res.Warnings))
	copy(warns, res.Warnings)

	summary := RunSummary{
		SchemaVersion: RunSummarySchemaVersion,
		GeneratedAt:   genAt,
		Scope: RunSummaryScope{
			Homes:          homes,
			Defaults:       opts.Defaults,
			Agent:          agentScope,
			PPIShapeSource: shapeMode,
			PPIAnchor:      anchor.ModelKey,
			CardVersion:    opts.CardVersion,
			Since:          sincePtr,
			AsOf:           asOf,
		},
		Cache: RunSummaryCache{
			Denominator: CacheDenominator,
		},
		Pricing: RunSummaryPricing{
			PPIAnchor:      anchor.ModelKey,
			PPIShapeSource: shapeMode,
		},
		ByModel:     []RunSummaryModel{},
		NullReasons: map[string]string{},
		Coverage:    cov,
		Warnings:    warns,
	}

	filteredRes, f := filterResultForRunSummary(res, opts.Since, opts.AsOf, agentScope)
	rows := additiveRows(filteredRes, f)
	summary.Observations = len(rows)

	if len(rows) == 0 {
		populateZeroObservationReasons(&summary, shapeMode)
		return summary, nil
	}

	// Tokens
	summary.Tokens = sumRunTokens(rows, summary.NullReasons)

	// Cache hit rate + <5m cold drops
	cacheRate := CacheRate(filteredRes, f)
	summary.Cache.CacheHitPct = cacheRate.Pct
	if summary.Cache.CacheHitPct == nil {
		reason := cacheRate.NullReason
		if reason == "" {
			reason = CacheNullNoUnits
		}
		summary.NullReasons["cache.cache_hit_pct"] = reason
	}
	coldDrops, eligiblePairs := countColdDropsUnder5m(rows)
	summary.Cache.EligiblePairsUnder5m = &eligiblePairs
	if eligiblePairs > 0 {
		summary.Cache.ColdDrops = &coldDrops
	} else {
		summary.NullReasons["cache.cold_drops"] = "no_eligible_pairs_under_5m"
	}

	// Activity: turns, tool_calls, wall_ms, unpooled TTFT
	turns, turnsReason := sumRunTurns(rows)
	summary.Activity.Turns = turns
	if turns == nil {
		summary.NullReasons["activity.turns"] = turnsReason
	}
	summary.Activity.ToolCalls = nil
	summary.NullReasons["activity.tool_calls"] = "not_extracted_by_local_scanner"

	wallMS, wallReason := computeWallMS(rows)
	summary.Activity.WallMS = wallMS
	if wallMS == nil {
		summary.NullReasons["activity.wall_ms"] = wallReason
	}

	ttftGrain, ttftP50, ttftP90, ttftReason, err := selectUnpooledTTFT(filteredRes, f)
	if err != nil {
		return RunSummary{}, err
	}
	summary.Activity.TTFTGrain = ttftGrain
	summary.Activity.TTFTMSP50 = ttftP50
	summary.Activity.TTFTMSP90 = ttftP90
	if ttftGrain == nil {
		summary.NullReasons["activity.ttft_grain"] = ttftReason
	}
	if ttftP50 == nil {
		summary.NullReasons["activity.ttft_ms_p50"] = ttftReason
	}
	if ttftP90 == nil {
		summary.NullReasons["activity.ttft_ms_p90"] = ttftReason
	}

	// Top-level pricing rollup (delegated to derive.PriceRollup)
	rollup := PriceRollup(filteredRes, f, opts.Card, nil)
	applyRollupToPricing(&summary.Pricing.ActualUSD, &summary.Pricing.ShadowUSD, &summary.Pricing.BlendedUSD, rollup, summary.NullReasons)

	// Per-model groups sorted deterministically by (model, provider, agent)
	summary.ByModel = buildByModelSummaries(rows, opts.Card, shapeMode, opts.PPIShape, anchor, cat, asOf)

	// Top-level PPI
	computeTopLevelPPI(&summary, shapeMode, opts.PPIShape, anchor)

	pruneNullReasons(&summary)
	return summary, nil
}

func filterResultForRunSummary(res local.Result, since, asOf time.Time, agentScope string) (local.Result, Filter) {
	f := Filter{
		Since: since,
		AsOf:  asOf,
	}
	if agentScope == "" || agentScope == "all" {
		return res, f
	}
	if agentScope != "agy" {
		f.Agent = agentScope
		return res, f
	}
	// --agent agy: scan gemini store, filter observations to gemini_antigravity_brain.
	filteredObs := make([]local.Observation, 0, len(res.Observations))
	for _, o := range res.Observations {
		if o.Agent == "gemini" && o.SourceKind == "gemini_antigravity_brain" {
			filteredObs = append(filteredObs, o)
		}
	}
	out := res
	out.Observations = filteredObs
	// SDKObservations are not produced by antigravity brain transcripts; clear them so
	// unrelated gemini SDK rows cannot leak into agy TTFT.
	out.SDKObservations = nil
	return out, f
}

func populateZeroObservationReasons(s *RunSummary, shapeMode string) {
	keys := []string{
		"tokens.input", "tokens.cache_read", "tokens.cache_write",
		"tokens.output", "tokens.reasoning", "tokens.total",
		"cache.cache_hit_pct", "cache.cold_drops", "cache.eligible_pairs_under_5m",
		"activity.turns", "activity.wall_ms",
		"activity.ttft_grain", "activity.ttft_ms_p50", "activity.ttft_ms_p90",
		"pricing.actual_usd", "pricing.shadow_usd", "pricing.blended_usd",
	}
	for _, k := range keys {
		s.NullReasons[k] = "no_observations"
	}
	s.NullReasons["activity.tool_calls"] = "not_extracted_by_local_scanner"
	ppiReason := "no_observations"
	if shapeMode == "none" {
		ppiReason = "ppi_disabled"
	}
	s.NullReasons["pricing.ppi_cost_usd"] = ppiReason
	s.NullReasons["pricing.ppi_effective_usd_per_mtok"] = ppiReason
	s.NullReasons["pricing.ppi_index"] = ppiReason
}

func sumRunTokens(rows []local.Observation, nullReasons map[string]string) RunSummaryTokens {
	if rowsHaveMixedGrains(rows) {
		for _, k := range []string{"tokens.input", "tokens.cache_read", "tokens.cache_write", "tokens.output", "tokens.reasoning", "tokens.total"} {
			nullReasons[k] = "mixed_grains_not_pooled"
		}
		return RunSummaryTokens{}
	}
	type acc struct {
		sum     int64
		has     bool
		missing bool
	}
	var in, cr, cw, out, reas, tot acc
	add := func(t local.Token, a *acc) {
		if t.Value == nil {
			a.missing = true
			return
		}
		a.sum += *t.Value
		a.has = true
	}
	for _, o := range rows {
		add(o.Tokens.Input, &in)
		add(o.Tokens.CacheRead, &cr)
		add(o.Tokens.CacheWrite, &cw)
		add(o.Tokens.Output, &out)
		add(o.Tokens.Reasoning, &reas)
		add(o.Tokens.Total, &tot)
	}
	ptrOrReason := func(a acc, key string) *int64 {
		if !a.has {
			nullReasons[key] = "no_units_with_field"
			return nil
		}
		if a.missing {
			nullReasons[key] = "token_field_unavailable"
			return nil
		}
		v := a.sum
		return &v
	}
	return RunSummaryTokens{
		Input:      ptrOrReason(in, "tokens.input"),
		CacheRead:  ptrOrReason(cr, "tokens.cache_read"),
		CacheWrite: ptrOrReason(cw, "tokens.cache_write"),
		Output:     ptrOrReason(out, "tokens.output"),
		Reasoning:  ptrOrReason(reas, "tokens.reasoning"),
		Total:      ptrOrReason(tot, "tokens.total"),
	}
}

func countColdDropsUnder5m(rows []local.Observation) (drops int64, eligible int64) {
	bySession := make(map[string][]local.Observation)
	for _, o := range rows {
		key := o.Session
		if key == "" {
			key = o.Source
		}
		if key == "" {
			key = "_default"
		}
		bySession[key] = append(bySession[key], o)
	}
	for _, group := range bySession {
		if len(group) < 2 {
			continue
		}
		sorted := make([]local.Observation, len(group))
		copy(sorted, group)
		sort.SliceStable(sorted, func(i, j int) bool {
			return sorted[i].Time.Before(sorted[j].Time)
		})
		for i := 1; i < len(sorted); i++ {
			prev := sorted[i-1]
			curr := sorted[i]
			if prev.Time.IsZero() || curr.Time.IsZero() {
				continue
			}
			deltaSec := curr.Time.Sub(prev.Time).Seconds()
			if deltaSec < 0 || deltaSec >= 300 {
				continue
			}
			if curr.Tokens.CacheRead.Value == nil {
				continue
			}
			currIn := obsTokenVal(curr.Tokens.Input)
			currCR := *curr.Tokens.CacheRead.Value
			if currIn+currCR < 1024 {
				continue
			}
			eligible++
			if currCR == 0 {
				drops++
			}
		}
	}
	return drops, eligible
}

func sumRunTurns(rows []local.Observation) (*int64, string) {
	var total int64
	for _, o := range rows {
		if o.Grain == "session" {
			switch {
			case o.MeteredResponses != nil:
				total += *o.MeteredResponses
			case o.Steps != nil:
				total += *o.Steps
			default:
				return nil, "session_grain_turn_count_unavailable"
			}
			continue
		}
		total++
	}
	return &total, ""
}

func computeWallMS(rows []local.Observation) (*int64, string) {
	var minT, maxT time.Time
	nonZero := 0
	for _, o := range rows {
		if o.Time.IsZero() {
			continue
		}
		if nonZero == 0 || o.Time.Before(minT) {
			minT = o.Time
		}
		if nonZero == 0 || o.Time.After(maxT) {
			maxT = o.Time
		}
		nonZero++
	}
	if nonZero >= 2 && maxT.After(minT) {
		ms := maxT.Sub(minT).Milliseconds()
		return &ms, ""
	}
	if len(rows) == 1 {
		o := rows[0]
		if o.Performance != nil {
			if o.Performance.TurnMS != nil && *o.Performance.TurnMS > 0 {
				ms := int64(math.Round(*o.Performance.TurnMS))
				return &ms, ""
			}
			if o.Performance.DecodeSpanMS != nil && *o.Performance.DecodeSpanMS > 0 {
				ms := int64(math.Round(*o.Performance.DecodeSpanMS))
				return &ms, ""
			}
		}
		if o.TokStats != nil {
			if o.TokStats.E2EMS != nil && *o.TokStats.E2EMS > 0 {
				ms := *o.TokStats.E2EMS
				return &ms, ""
			}
			if o.TokStats.DurationMS != nil && *o.TokStats.DurationMS > 0 {
				ms := *o.TokStats.DurationMS
				return &ms, ""
			}
		}
	}
	return nil, "insufficient_timestamps"
}

func selectUnpooledTTFT(res local.Result, f Filter) (*string, *float64, *float64, string, error) {
	decomp, err := BuildTTFTDecomposition(res, f)
	if err != nil {
		return nil, nil, nil, "", err
	}
	candidates := make([]GrainPopulation, 0, len(decomp.Grains))
	for _, g := range decomp.Grains {
		if g.Coverage != nil && g.Coverage.NTimed > 0 {
			candidates = append(candidates, GrainPopulation{Grain: g.Grain, N: g.Coverage.NTimed})
		}
	}
	picked, _ := PickGrain(candidates)
	if picked == "" {
		return nil, nil, nil, "no_timed_observations", nil
	}
	var ttft []float64
	for _, s := range collectGrain(res, picked) {
		if !f.matchesSpeedSample(s) || s.invalid {
			continue
		}
		if s.completion != nil && *s.completion > 0 && s.firstContent != nil && *s.firstContent >= 0 && *s.firstContent <= *s.completion {
			ttft = append(ttft, *s.firstContent)
		}
	}
	if len(ttft) == 0 {
		return nil, nil, nil, "no_timed_observations", nil
	}
	pair := speedPair(ttft)
	return &picked, pair.P50, pair.P90, "", nil
}

func applyRollupToPricing(actualDst, shadowDst, blendedDst **float64, rollup Rollup, nullReasons map[string]string) {
	*actualDst = rollup.Actual
	*shadowDst = rollup.Shadow
	*blendedDst = rollup.Blended
	if rollup.Actual == nil {
		reason := rollup.ActualNull
		if reason == "" {
			reason = "not_applicable_by_regime"
		}
		nullReasons["pricing.actual_usd"] = reason
	}
	if rollup.Shadow == nil {
		reason := rollup.ShadowNull
		if reason == "" {
			reason = "not_applicable_by_regime"
		}
		nullReasons["pricing.shadow_usd"] = reason
	}
	if rollup.Blended == nil {
		reason := rollup.ActualNull
		if reason == "" {
			reason = rollup.ShadowNull
		}
		if reason == "" && len(rollup.Unknown) > 0 {
			reason = rollup.Unknown[0]
		}
		if reason == "" {
			reason = "not_applicable_by_regime"
		}
		nullReasons["pricing.blended_usd"] = reason
	}
}

func resolveCatalogRate(cat *pricing.UnifiedCatalog, card *pricing.Card, model, provider string, asOf time.Time) (pricing.NormalizedRate, bool) {
	if card != nil && card.Route != "" && pricing.RegimeOf(provider, model) == pricing.RegimeMetered &&
		(provider == card.Route || model == card.Route || pricing.ModelFamily(model) == card.Route) {
		return pricing.FromCard(*card), true
	}
	if cat == nil {
		return pricing.NormalizedRate{}, false
	}
	var atPtr *time.Time
	if !asOf.IsZero() {
		u := asOf.UTC()
		atPtr = &u
	}
	raw := cat.Lookup("", model, "", "", atPtr)
	candidates := make([]pricing.NormalizedRate, 0, len(raw))
	for _, r := range raw {
		if r.HasEffectiveRates() {
			candidates = append(candidates, r)
		}
	}
	if len(candidates) == 0 {
		return pricing.NormalizedRate{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		aExact := strings.EqualFold(a.Provider, provider)
		bExact := strings.EqualFold(b.Provider, provider)
		if aExact != bExact {
			return aExact
		}
		aStd := a.Tier == "standard"
		bStd := b.Tier == "standard"
		if aStd != bStd {
			return aStd
		}
		aMetered := a.Regime == pricing.RegimeMetered || a.Source == pricing.SourceBedrock
		bMetered := b.Regime == pricing.RegimeMetered || b.Source == pricing.SourceBedrock
		if aMetered != bMetered {
			return aMetered
		}
		return a.ID < b.ID
	})
	return candidates[0], true
}

type modelGroupKey struct {
	model, provider, agent string
}

func buildByModelSummaries(
	rows []local.Observation,
	card *pricing.Card,
	shapeMode string,
	extShape *pricing.WorkloadShape,
	anchor pricing.PPIAnchor,
	cat *pricing.UnifiedCatalog,
	asOf time.Time,
) []RunSummaryModel {
	groups := make(map[modelGroupKey][]local.Observation)
	for _, o := range rows {
		k := modelGroupKey{model: o.Model, provider: o.Provider, agent: o.Agent}
		groups[k] = append(groups[k], o)
	}
	keys := make([]modelGroupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].model != keys[j].model {
			return keys[i].model < keys[j].model
		}
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		return keys[i].agent < keys[j].agent
	})

	out := make([]RunSummaryModel, 0, len(keys))
	for _, k := range keys {
		gRows := groups[k]
		gRes := local.Result{Observations: gRows}
		nr := map[string]string{}

		toks := sumRunTokens(gRows, nr)
		cr := CacheRate(gRes, Filter{})
		if cr.Pct == nil {
			reason := cr.NullReason
			if reason == "" {
				reason = CacheNullNoUnits
			}
			nr["cache.cache_hit_pct"] = reason
		}

		drops, elig := countColdDropsUnder5m(gRows)
		var coldDrops *int64
		if elig > 0 {
			coldDrops = &drops
		} else {
			nr["cache.cold_drops"] = "no_eligible_pairs_under_5m"
		}

		turns, turnsReason := sumRunTurns(gRows)
		if turns == nil {
			nr["activity.turns"] = turnsReason
		}

		entry := RunSummaryModel{
			Model:        k.model,
			Provider:     k.provider,
			Agent:        k.agent,
			Observations: len(gRows),
			Tokens:       toks,
			CacheHitPct:  cr.Pct,
			ColdDrops:    coldDrops,
			Turns:        turns,
			NullReasons:  nr,
		}

		rollup := PriceRollup(gRes, Filter{}, card, nil)
		applyRollupToPricing(&entry.ActualUSD, &entry.ShadowUSD, &entry.BlendedUSD, rollup, nr)

		applyModelPPI(&entry, shapeMode, extShape, anchor, cat, card, asOf)
		pruneModelNullReasons(&entry)
		out = append(out, entry)
	}
	return out
}

func shapeFromTokens(t RunSummaryTokens) pricing.WorkloadShape {
	val := func(p *int64) float64 {
		if p == nil {
			return 0
		}
		return float64(*p)
	}
	return pricing.WorkloadShape{
		Input:      val(t.Input),
		Output:     val(t.Output),
		CacheRead:  val(t.CacheRead),
		CacheWrite: val(t.CacheWrite),
	}
}

func setPPINull(nr map[string]string, reason string) {
	nr["pricing.ppi_cost_usd"] = reason
	nr["pricing.ppi_effective_usd_per_mtok"] = reason
	nr["pricing.ppi_index"] = reason
}

func applyModelPPI(
	entry *RunSummaryModel,
	shapeMode string,
	extShape *pricing.WorkloadShape,
	anchor pricing.PPIAnchor,
	cat *pricing.UnifiedCatalog,
	card *pricing.Card,
	asOf time.Time,
) {
	if shapeMode == "none" {
		setPPINull(entry.NullReasons, "ppi_disabled")
		return
	}
	var shape pricing.WorkloadShape
	if shapeMode == "shape_file" {
		shape = *extShape
	} else {
		shape = shapeFromTokens(entry.Tokens)
		if shape.Validate() != nil {
			setPPINull(entry.NullReasons, "no_tokens_for_ppi_shape")
			return
		}
	}
	rate, ok := resolveCatalogRate(cat, card, entry.Model, entry.Provider, asOf)
	if !ok {
		setPPINull(entry.NullReasons, "rate_unknown")
		return
	}
	cmp, err := rate.Compare(shape, anchor)
	if err != nil {
		setPPINull(entry.NullReasons, "rate_unknown")
		return
	}
	cost := cmp.EffectiveCostUSD
	effPerM := cmp.EffectivePerMUSD
	idx := cmp.PPI
	entry.PPICostUSD = &cost
	entry.PPIEffectiveUSDPerMTok = &effPerM
	entry.PPIIndex = &idx
}

func computeTopLevelPPI(
	s *RunSummary,
	shapeMode string,
	extShape *pricing.WorkloadShape,
	anchor pricing.PPIAnchor,
) {
	if shapeMode == "none" {
		setPPINull(s.NullReasons, "ppi_disabled")
		return
	}
	if shapeMode == "shape_file" {
		cp := *extShape
		s.Pricing.PPIShape = &cp
		if len(s.ByModel) == 1 {
			m := s.ByModel[0]
			s.Pricing.PPICostUSD = m.PPICostUSD
			s.Pricing.PPIEffectiveUSDPerMTok = m.PPIEffectiveUSDPerMTok
			s.Pricing.PPIIndex = m.PPIIndex
			if m.PPICostUSD == nil {
				setPPINull(s.NullReasons, m.NullReasons["pricing.ppi_cost_usd"])
			}
			return
		}
		setPPINull(s.NullReasons, "multi_model_shape_file_ambiguity")
		return
	}

	// shapeMode == "run"
	runShape := shapeFromTokens(s.Tokens)
	if runShape.Validate() != nil {
		setPPINull(s.NullReasons, "no_tokens_for_ppi_shape")
		return
	}
	s.Pricing.PPIShape = &runShape
	if len(s.ByModel) == 0 {
		setPPINull(s.NullReasons, "no_observations")
		return
	}
	var sumCost float64
	for _, m := range s.ByModel {
		if m.PPICostUSD == nil {
			setPPINull(s.NullReasons, "unpriced_model_in_run")
			return
		}
		sumCost += *m.PPICostUSD
	}
	totalToks := runShape.TotalTokens()
	effPerM := sumCost / totalToks * 1e6
	anchorCost := anchor.Rates.CostForShape(runShape)
	if anchorCost <= 0 || math.IsNaN(anchorCost) || math.IsInf(anchorCost, 0) {
		setPPINull(s.NullReasons, "anchor_cost_unavailable")
		return
	}
	anchorEffPerM := anchorCost / totalToks * 1e6
	idx := anchor.ReferenceIndex * (effPerM / anchorEffPerM)
	s.Pricing.PPICostUSD = &sumCost
	s.Pricing.PPIEffectiveUSDPerMTok = &effPerM
	s.Pricing.PPIIndex = &idx
}

func pruneNullReasons(s *RunSummary) {
	delIf := func(present bool, key string) {
		if present {
			delete(s.NullReasons, key)
		}
	}
	delIf(s.Tokens.Input != nil, "tokens.input")
	delIf(s.Tokens.CacheRead != nil, "tokens.cache_read")
	delIf(s.Tokens.CacheWrite != nil, "tokens.cache_write")
	delIf(s.Tokens.Output != nil, "tokens.output")
	delIf(s.Tokens.Reasoning != nil, "tokens.reasoning")
	delIf(s.Tokens.Total != nil, "tokens.total")
	delIf(s.Cache.CacheHitPct != nil, "cache.cache_hit_pct")
	delIf(s.Cache.ColdDrops != nil, "cache.cold_drops")
	delIf(s.Cache.EligiblePairsUnder5m != nil, "cache.eligible_pairs_under_5m")
	delIf(s.Activity.Turns != nil, "activity.turns")
	delIf(s.Activity.ToolCalls != nil, "activity.tool_calls")
	delIf(s.Activity.WallMS != nil, "activity.wall_ms")
	delIf(s.Activity.TTFTGrain != nil, "activity.ttft_grain")
	delIf(s.Activity.TTFTMSP50 != nil, "activity.ttft_ms_p50")
	delIf(s.Activity.TTFTMSP90 != nil, "activity.ttft_ms_p90")
	delIf(s.Pricing.ActualUSD != nil, "pricing.actual_usd")
	delIf(s.Pricing.ShadowUSD != nil, "pricing.shadow_usd")
	delIf(s.Pricing.BlendedUSD != nil, "pricing.blended_usd")
	delIf(s.Pricing.PPICostUSD != nil, "pricing.ppi_cost_usd")
	delIf(s.Pricing.PPIEffectiveUSDPerMTok != nil, "pricing.ppi_effective_usd_per_mtok")
	delIf(s.Pricing.PPIIndex != nil, "pricing.ppi_index")
}

func pruneModelNullReasons(m *RunSummaryModel) {
	delIf := func(present bool, key string) {
		if present {
			delete(m.NullReasons, key)
		}
	}
	delIf(m.Tokens.Input != nil, "tokens.input")
	delIf(m.Tokens.CacheRead != nil, "tokens.cache_read")
	delIf(m.Tokens.CacheWrite != nil, "tokens.cache_write")
	delIf(m.Tokens.Output != nil, "tokens.output")
	delIf(m.Tokens.Reasoning != nil, "tokens.reasoning")
	delIf(m.Tokens.Total != nil, "tokens.total")
	delIf(m.CacheHitPct != nil, "cache.cache_hit_pct")
	delIf(m.ColdDrops != nil, "cache.cold_drops")
	delIf(m.Turns != nil, "activity.turns")
	delIf(m.ActualUSD != nil, "pricing.actual_usd")
	delIf(m.ShadowUSD != nil, "pricing.shadow_usd")
	delIf(m.BlendedUSD != nil, "pricing.blended_usd")
	delIf(m.PPICostUSD != nil, "pricing.ppi_cost_usd")
	delIf(m.PPIEffectiveUSDPerMTok != nil, "pricing.ppi_effective_usd_per_mtok")
	delIf(m.PPIIndex != nil, "pricing.ppi_index")
}
