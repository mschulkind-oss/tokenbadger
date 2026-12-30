package derive

import (
	"sort"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// SpeedRow is one model-family x requested-provider cell in a single
// grain's boundary. Medians require MinMedianN timed rows; smaller
// cells report counts with nil summaries (insufficient_n), never a rank.
type SpeedRow struct {
	ModelFamily       string       `json:"model_family"`
	RequestedProvider string       `json:"requested_provider"`
	Grain             string       `json:"grain"`
	Boundary          string       `json:"boundary"`
	NTimed            int          `json:"n_timed"`
	NTotal            int          `json:"n_total"`
	NDiscardedInvalid int          `json:"n_discarded_invalid"`
	CompletionMS      QuantilePair `json:"completion_ms"`
	FirstContentMS    QuantilePair `json:"first_content_ms"`
	OutputPerS        QuantilePair `json:"output_tokens_per_s"`
	TokenWeightedPerS *float64     `json:"token_weighted_output_per_s"`
	InsufficientN     bool         `json:"insufficient_n"`
}

// SpeedProfile is analysis A: per-cell speed summaries with per-grain
// coverage denominators. Status is ok, or not_available_for_grain when the
// requested grain has no local rows (or-upstream lives in matrix instead).
type SpeedProfile struct {
	SchemaVersion int                  `json:"schema_version"`
	Status        string               `json:"status"` // ok | not_available_for_grain
	Reason        string               `json:"reason,omitempty"`
	Coverage      []SpeedGrainCoverage `json:"coverage"`
	Rows          []SpeedRow           `json:"rows"`
	Caveats       []string             `json:"caveats"`
}

// BuildSpeedProfile computes analysis A over local.Result. Pure: no
// network, no disk. Grain=all yields one row set per grain, never pooled.
func BuildSpeedProfile(res local.Result, f Filter) (SpeedProfile, error) {
	if err := f.ValidateSpeed(); err != nil {
		return SpeedProfile{}, err
	}
	p := SpeedProfile{SchemaVersion: PerformanceSchemaVersion, Status: "ok", Rows: []SpeedRow{}, Caveats: []string{}}
	if f.SpeedGrain() == SpeedGrainUpstream {
		p.Status = "not_available_for_grain"
		p.Reason = "or-upstream timing needs the OpenRouter analytics fetch; no local rows exist at this boundary (see matrix section)"
		p.Coverage = []SpeedGrainCoverage{}
		p.Caveats = append(p.Caveats, "or-upstream speed lives in the matrix section, never in local rows")
		return p, nil
	}
	seen := map[string]bool{}
	for _, grain := range selectedGrains(f.SpeedGrain()) {
		rows := collectGrain(res, grain)
		cov := SpeedGrainCoverage{Grain: grain, Boundary: speedBoundary(grain)}
		groups := map[string][]speedSample{}
		for _, s := range rows {
			if !f.matchesSpeedSample(s) {
				continue
			}
			cov.NTotal++
			if s.invalid {
				cov.NDiscardedInvalid++
				continue
			}
			if s.completion != nil && *s.completion > 0 {
				cov.NTimed++
			}
			k := pricing.ModelFamily(s.model) + "\x00" + s.provider
			groups[k] = append(groups[k], s)
		}
		p.Coverage = append(p.Coverage, cov)
		keys := make([]string, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p.Rows = append(p.Rows, speedRow(groups[k], grain))
		}
		for _, c := range speedCaveats(grain) {
			if !seen[c] {
				seen[c] = true
				p.Caveats = append(p.Caveats, c)
			}
		}
	}
	if p.Coverage == nil {
		p.Coverage = []SpeedGrainCoverage{}
	}
	return p, nil
}

func speedRow(ss []speedSample, grain string) SpeedRow {
	r := SpeedRow{ModelFamily: pricing.ModelFamily(ss[0].model), RequestedProvider: ss[0].provider,
		Grain: grain, Boundary: speedBoundary(grain), NTotal: len(ss)}
	completion, first, rate := []float64{}, []float64{}, []float64{}
	var tokSum, msSum float64
	for _, s := range ss {
		if s.invalid {
			r.NDiscardedInvalid++
			continue
		}
		if s.completion == nil || *s.completion <= 0 {
			continue
		}
		r.NTimed++
		completion = append(completion, *s.completion)
		if s.firstContent != nil && *s.firstContent >= 0 {
			first = append(first, *s.firstContent)
		}
		if v := outputRate(s.output, s.completion); v != nil {
			rate = append(rate, *v)
		}
		if s.output != nil && *s.output >= 0 {
			tokSum += *s.output
			msSum += *s.completion
		}
	}
	if r.NTimed < MinMedianN {
		r.InsufficientN = true
		return r
	}
	r.CompletionMS = speedPair(completion)
	if len(first) >= MinMedianN {
		r.FirstContentMS = speedPair(first)
	}
	if len(rate) >= MinMedianN {
		r.OutputPerS = speedPair(rate)
	}
	if msSum > 0 {
		v := tokSum * 1000 / msSum
		r.TokenWeightedPerS = &v
	}
	return r
}
