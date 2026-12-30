package derive

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

// TTFTRow decomposes one model-family x requested-provider cell into
// first-content time (TTFT proxy at the grain boundary) and the
// generation phase (completion minus first content per output token).
type TTFTRow struct {
	ModelFamily       string       `json:"model_family"`
	RequestedProvider string       `json:"requested_provider"`
	Grain             string       `json:"grain"`
	Boundary          string       `json:"boundary"`
	N                 int          `json:"n"`
	NTimed            int          `json:"n_timed"`
	NDiscardedInvalid int          `json:"n_discarded_invalid"`
	TTFTMS            QuantilePair `json:"first_content_ms"`
	GenMSPerOutputTok QuantilePair `json:"generation_ms_per_output_tok"`
	FirstContentShare *float64     `json:"first_content_share_p50"`
	InsufficientN     bool         `json:"insufficient_n"`
}

// TTFTGrain is one grain's decomposition view, or a not-available view
// with the reason (P1: only or-upstream is unavailable).
type TTFTGrain struct {
	Grain    string              `json:"grain"`
	Status   string              `json:"status"`
	Reason   string              `json:"reason,omitempty"`
	Rows     []TTFTRow           `json:"rows,omitempty"`
	Coverage *SpeedGrainCoverage `json:"coverage,omitempty"`
}

// TTFTDecomposition is analysis C.
type TTFTDecomposition struct {
	SchemaVersion int         `json:"schema_version"`
	Grains        []TTFTGrain `json:"grains"`
	Caveats       []string    `json:"caveats"`
}

// BuildTTFTDecomposition computes analysis C over local.Result. Pure: no
// network, no disk. Grains are never pooled.
func BuildTTFTDecomposition(res local.Result, f Filter) (TTFTDecomposition, error) {
	if err := f.ValidateSpeed(); err != nil {
		return TTFTDecomposition{}, err
	}
	d := TTFTDecomposition{SchemaVersion: PerformanceSchemaVersion, Grains: []TTFTGrain{}, Caveats: []string{}}
	if f.SpeedGrain() == SpeedGrainUpstream {
		d.Grains = append(d.Grains, TTFTGrain{Grain: SpeedGrainUpstream, Status: "not_available_for_grain",
			Reason: "or-upstream timing needs the P2 OpenRouter analytics fetch; no local rows exist at this boundary"})
		d.Caveats = append(d.Caveats, "or-upstream TTFT is unavailable until P2 provider analytics land")
		return d, nil
	}
	seen := map[string]bool{}
	addCaveats := func(grain string) {
		for _, c := range speedCaveats(grain) {
			if !seen[c] {
				seen[c] = true
				d.Caveats = append(d.Caveats, c)
			}
		}
	}
	for _, grain := range selectedGrains(f.SpeedGrain()) {
		g := TTFTGrain{Grain: grain, Status: "ok", Rows: []TTFTRow{}}
		cov := SpeedGrainCoverage{Grain: grain, Boundary: speedBoundary(grain)}
		groups := map[string][]speedSample{}
		for _, s := range collectGrain(res, grain) {
			if !f.matchesSpeedSample(s) {
				continue
			}
			cov.NTotal++
			if s.invalid {
				cov.NDiscardedInvalid++
				continue
			}
			if s.completion != nil && *s.completion > 0 && s.firstContent != nil && *s.firstContent >= 0 {
				if *s.firstContent > *s.completion {
					cov.NDiscardedInvalid++
				} else {
					cov.NTimed++
				}
			}
			k := pricing.ModelFamily(s.model) + "\x00" + s.provider
			groups[k] = append(groups[k], s)
		}
		g.Coverage = &cov
		keys := make([]string, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			g.Rows = append(g.Rows, ttftRow(groups[k], grain))
		}
		// Plausibility note (reporting-only): first content dominating
		// completion makes the TTFT proxy suspect; flag, don't drop.
		var implausible []string
		for _, row := range g.Rows {
			if !row.InsufficientN && row.FirstContentShare != nil && *row.FirstContentShare > 0.9 {
				implausible = append(implausible, row.ModelFamily+"x"+row.RequestedProvider)
			}
		}
		if len(implausible) > 0 {
			sort.Strings(implausible)
			d.Caveats = append(d.Caveats, "grain="+grain+" first-content share p50 > 0.9 in "+strings.Join(implausible, ", ")+"; TTFT proxy implausible there (reporting-only, rows kept)")
		}
		d.Grains = append(d.Grains, g)
		addCaveats(grain)
	}
	return d, nil
}

func ttftRow(ss []speedSample, grain string) TTFTRow {
	r := TTFTRow{ModelFamily: pricing.ModelFamily(ss[0].model), RequestedProvider: ss[0].provider,
		Grain: grain, Boundary: speedBoundary(grain), N: len(ss)}
	ttft, gen, share := []float64{}, []float64{}, []float64{}
	for _, s := range ss {
		if s.invalid {
			r.NDiscardedInvalid++
			continue
		}
		if s.completion == nil || *s.completion <= 0 || s.firstContent == nil || *s.firstContent < 0 {
			continue
		}
		genMS := *s.completion - *s.firstContent
		if genMS < 0 {
			r.NDiscardedInvalid++
			continue
		}
		r.NTimed++
		ttft = append(ttft, *s.firstContent)
		share = append(share, *s.firstContent / *s.completion)
		if s.output != nil && *s.output > 0 {
			gen = append(gen, genMS / *s.output)
		}
	}
	if r.NTimed < MinMedianN {
		r.InsufficientN = true
		return r
	}
	r.TTFTMS = speedPair(ttft)
	if len(gen) >= MinMedianN {
		r.GenMSPerOutputTok = speedPair(gen)
	}
	if len(share) >= MinMedianN {
		r.FirstContentShare = quantile(share, 0.5)
	}
	return r
}

// UnavailableSection is the JSON-stable placeholder shape for provider
// sections that could not be built (structured not_fetched with the reason
// and the exact fetch command). Fields already emitted stay stable.
type UnavailableSection struct {
	SchemaVersion int               `json:"schema_version"`
	Section       string            `json:"section"`
	Status        string            `json:"status"`
	Reason        string            `json:"reason"`
	Filters       map[string]string `json:"filters"`
}

// ProvidersSection is the providers view: switching + adherence + shares
// from the generations log (era-aware). Status is ok or not_fetched; the
// not_fetched shape preserves the UnavailableSection fields plus Command.
type ProvidersSection struct {
	SchemaVersion int                      `json:"schema_version"`
	Section       string                   `json:"section"`
	Status        string                   `json:"status"` // ok | not_fetched
	Reason        string                   `json:"reason,omitempty"`
	Command       string                   `json:"command,omitempty"`
	Filters       map[string]string        `json:"filters,omitempty"`
	Switching     *provider.SwitchingStats `json:"switching,omitempty"`
}

// MatrixSection is the cross-provider matrix view: upstream TimingCells plus
// synced GenerationCells and their cached/uncached prompt-token split,
// separate and labeled, never blended. Status is ok or not_fetched; the
// not_fetched shape preserves the UnavailableSection fields plus Command.
type MatrixSection struct {
	SchemaVersion                int                           `json:"schema_version"`
	Section                      string                        `json:"section"`
	Status                       string                        `json:"status"` // ok | not_fetched
	Reason                       string                        `json:"reason,omitempty"`
	Command                      string                        `json:"command,omitempty"`
	Filters                      map[string]string             `json:"filters,omitempty"`
	Era                          string                        `json:"era,omitempty"`
	Cells                        []provider.UpstreamMatrixCell `json:"cells,omitempty"`
	ExcludedCutoffDayRows        int                           `json:"excluded_cutoff_day_rows"`
	ExcludedCutoffDayGenerations int                           `json:"excluded_cutoff_day_generations"`
}

// UpstreamInputs carries already-read upstream logs for the providers and
// matrix sections. BuildPerformance stays pure (no network, no disk): the
// CLI reads the durable logs and passes them in.
type UpstreamInputs struct {
	Era         provider.EraFilter
	Generations []*provider.UpstreamGeneration
	Timing      []provider.UpstreamTimingRow
}

// PerformanceReport is the versioned performance CLI envelope. Sections
// not requested stay nil.
type PerformanceReport struct {
	SchemaVersion int                `json:"schema_version"`
	Section       string             `json:"section"`
	Filters       map[string]string  `json:"filters"`
	Speed         *SpeedProfile      `json:"speed,omitempty"`
	Context       *ContextEffect     `json:"context,omitempty"`
	TTFT          *TTFTDecomposition `json:"ttft,omitempty"`
	Providers     *ProvidersSection  `json:"providers,omitempty"`
	Matrix        *MatrixSection     `json:"matrix,omitempty"`
	Caveats       []string           `json:"caveats"`
}

// BuildProvidersSection builds the providers view from the generations log
// (era-aware, --era applies). A missing or empty log yields a structured
// not_fetched section with the exact sync command, exit code unchanged (0).
func BuildProvidersSection(gens []*provider.UpstreamGeneration, era provider.EraFilter, filters map[string]string) ProvidersSection {
	p := ProvidersSection{SchemaVersion: PerformanceSchemaVersion, Section: "providers", Filters: filters}
	if len(gens) == 0 {
		p.Status = "not_fetched"
		p.Reason = "no generations log; upstream generations not synced"
		p.Command = "tokenbadger openrouter sync"
		return p
	}
	stats := provider.AnalyzeSwitching(gens, era)
	p.Status = "ok"
	p.Switching = &stats
	return p
}

// BuildMatrixSection builds the matrix view: upstream TimingCells plus
// synced GenerationCells, separate and labeled. A missing timing log yields
// not_fetched with the exact timing command; a missing generations log
// still yields an ok timing-only view. Metric names are inferred from the
// stored timing rows (no live meta call offline).
func BuildMatrixSection(timing []provider.UpstreamTimingRow, gens []*provider.UpstreamGeneration, era provider.EraFilter, filters map[string]string) MatrixSection {
	m := MatrixSection{SchemaVersion: PerformanceSchemaVersion, Section: "matrix", Filters: filters, Era: string(era)}
	if len(timing) == 0 {
		m.Status = "not_fetched"
		m.Reason = "no upstream timing log; upstream timing not fetched"
		m.Command = "tokenbadger openrouter timing --days 3"
		return m
	}
	sel, err := provider.InferTimingSelection(timing)
	if err != nil {
		m.Status = "not_fetched"
		m.Reason = "stored timing rows carry no recognized throughput/TTFT metrics: " + err.Error()
		m.Command = "tokenbadger openrouter timing --days 3"
		return m
	}
	res := provider.BuildUpstreamMatrix(timing, gens, sel, era, 0)
	m.Status = "ok"
	m.Cells = res.Cells
	m.ExcludedCutoffDayRows = res.ExcludedCutoffDayRows
	m.ExcludedCutoffDayGenerations = res.ExcludedCutoffDayGenerations
	return m
}

// BuildPerformance dispatches one section (or all) over local.Result.
// Pure: no network, no disk.
func BuildPerformance(res local.Result, section string, f Filter, filters map[string]string, up UpstreamInputs) (PerformanceReport, error) {
	switch section {
	case "all", "speed", "context", "ttft", "providers", "matrix":
	default:
		return PerformanceReport{}, fmt.Errorf("invalid section %q: want speed|context|ttft|providers|matrix|all", section)
	}
	if err := f.ValidateSpeed(); err != nil {
		return PerformanceReport{}, err
	}
	r := PerformanceReport{SchemaVersion: PerformanceSchemaVersion, Section: section, Filters: filters, Caveats: []string{
		"observational only: no causal speed winner; grains never pooled",
		"local rows are client-derived; timing boundaries not independently verified",
	}}
	need := func(name string) bool { return section == "all" || section == name }
	if need("speed") {
		p, err := BuildSpeedProfile(res, f)
		if err != nil {
			return PerformanceReport{}, err
		}
		r.Speed = &p
	}
	if need("context") {
		c, err := BuildContextEffect(res, f)
		if err != nil {
			return PerformanceReport{}, err
		}
		r.Context = &c
	}
	if need("ttft") {
		d, err := BuildTTFTDecomposition(res, f)
		if err != nil {
			return PerformanceReport{}, err
		}
		r.TTFT = &d
	}
	if need("providers") {
		p := BuildProvidersSection(up.Generations, up.Era, filters)
		r.Providers = &p
	}
	if need("matrix") {
		m := BuildMatrixSection(up.Timing, up.Generations, up.Era, filters)
		r.Matrix = &m
	}
	return r, nil
}
