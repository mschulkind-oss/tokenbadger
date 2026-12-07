package derive

import (
	"sort"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// ModelSpeed is catalog entry 5 for the Models ledger: completion tok/s
// p50/p90 per model family within ONE named grain. grain=="" resolves by
// PickGrain over the grain populations (PD: one grain, all rows).
//
// No pooling: exactly one grain's samples are collected, so no row can carry
// a second grain's evidence and grain=all never concatenates.
func ModelSpeed(res local.Result, f Filter, grain string) ModelSpeedPayload {
	populations := modelSpeedPopulations(res, f)
	resolved, n := PickGrain(populations)
	tied := tiedGrains(populations, n)

	if grain == "" || grain == SpeedGrainAll {
		grain = resolved
	} else if grain == SpeedGrainSDK {
		var sdkPops []GrainPopulation
		for _, p := range populations {
			if p.Grain == SpeedGrainSDKStream || p.Grain == SpeedGrainSDKMessage {
				sdkPops = append(sdkPops, p)
			}
		}
		if g, _ := PickGrain(sdkPops); g != "" {
			grain = g
		} else {
			grain = SpeedGrainSDKStream
		}
	}
	out := ModelSpeedPayload{Populations: populations, Rows: []ModelSpeedRow{}}
	if len(tied) > 1 {
		out.TiedGrains = tied
	}
	if grain == "" {
		out.Status = "not_available_for_grain"
		out.Reason = "no timed rows in any grain for this window"
		return out
	}
	if grain != SpeedGrainSDKStream && grain != SpeedGrainSDKMessage && grain != SpeedGrainTokstats && grain != SpeedGrainLegacy && grain != SpeedGrainCore {
		out.Status = "not_available_for_grain"
		out.Reason = "or-upstream timing lives in the matrix section; no local rows exist at this boundary"
		return out
	}
	out.Grain = grain
	out.Caveat = speedBoundary(grain)
	if grain == SpeedGrainLegacy {
		// The legacy boundary is not a completion boundary this ledger can
		// claim: the section states the reason and emits no cells.
		out.Status = "unsupported_legacy_completion_boundary"
		out.Reason = speedBoundary(SpeedGrainLegacy)
		return out
	}

	groups := map[string][]speedSample{}
	for _, s := range collectGrain(res, grain) {
		if !f.matchesSpeedSample(s) || s.invalid {
			continue
		}
		if s.completion == nil || *s.completion <= 0 {
			continue
		}
		fam := pricing.ModelFamily(s.model)
		groups[fam] = append(groups[fam], s)
	}
	families := make([]string, 0, len(groups))
	for fam := range groups {
		families = append(families, fam)
	}
	sort.Strings(families)
	for _, fam := range families {
		out.Rows = append(out.Rows, modelSpeedRow(fam, grain, groups[fam]))
	}
	return out
}

// modelSpeedPopulations counts each local grain's timed rows for the window,
// which is what PickGrain ranks.
func modelSpeedPopulations(res local.Result, f Filter) []GrainPopulation {
	out := []GrainPopulation{}
	for _, grain := range selectedGrains(SpeedGrainAll) {
		timed := 0
		for _, s := range collectGrain(res, grain) {
			if !f.matchesSpeedSample(s) || s.invalid {
				continue
			}
			if s.completion != nil && *s.completion > 0 {
				timed++
			}
		}
		out = append(out, GrainPopulation{Grain: grain, N: timed})
	}
	return out
}

// tiedGrains names every grain sharing the chosen population, so the
// tie-break that decided the surface is visible rather than implied.
func tiedGrains(populations []GrainPopulation, n int) []string {
	if n == 0 {
		return nil
	}
	var out []string
	for _, p := range populations {
		if p.N == n {
			out = append(out, p.Grain)
		}
	}
	return out
}

// modelSpeedRow is one family's completion tok/s cells at the grain's own
// boundary. Below MinMedianN the quantiles are null and the row is
// flagged, never ranked and never printed as a number.
func modelSpeedRow(family, grain string, ss []speedSample) ModelSpeedRow {
	row := ModelSpeedRow{Family: family, Grain: grain, Boundary: speedBoundary(grain),
		Caveat: speedBoundary(grain), ThinkingKnown: grain != SpeedGrainSDK && grain != SpeedGrainSDKStream && grain != SpeedGrainSDKMessage}
	rate, first := []float64{}, []float64{}
	for _, s := range ss {
		if v := outputRate(s.output, s.completion); v != nil {
			rate = append(rate, *v)
		}
		if s.firstContent != nil && *s.firstContent >= 0 {
			first = append(first, *s.firstContent)
		}
	}
	row.N = len(rate)
	if row.N < MinMedianN {
		row.InsufficientN = true
		return row
	}
	pair := speedPair(rate)
	row.P50, row.P90 = pair.P50, pair.P90
	if len(first) >= MinMedianN {
		fc := speedPair(first)
		row.FirstContentP50, row.FirstContentP90 = fc.P50, fc.P90
	}
	return row
}
