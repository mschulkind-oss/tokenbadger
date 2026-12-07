package aggregate

import (
	"sort"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// EndpointHealthPayload and EndpointHealthRow are derive's Models-surface
// S11 health/degradation types: derive.Models carries them and derive cannot
// import aggregate, so the payload's home is derive and this package fills it.
type EndpointHealthPayload = derive.EndpointHealthPayload
type EndpointHealthRow = derive.EndpointHealthRow
type EndpointContextBin = derive.EndpointContextBin

// EndpointHealth computes per-endpoint health, queue-stall (TTFT > QueueStallTTFTMS),
// and decode-bandwidth degradation (output tok/s collapse vs prompt context depth)
// within ONE named grain by consuming BuildTTFTDecomposition and BuildContextEffect.
// Grains are never pooled.
func EndpointHealth(res local.Result, f SpeedFilter, grain string) EndpointHealthPayload {
	populations := modelSpeedPopulations(res, f)
	resolved, _ := derive.PickGrain(populations)
	if grain == "" || grain == SpeedGrainAll {
		grain = resolved
	} else if grain == SpeedGrainSDK {
		var sdkPops []derive.GrainPopulation
		for _, p := range populations {
			if p.Grain == SpeedGrainSDKStream || p.Grain == SpeedGrainSDKMessage {
				sdkPops = append(sdkPops, p)
			}
		}
		if g, _ := derive.PickGrain(sdkPops); g != "" {
			grain = g
		} else {
			grain = SpeedGrainSDKStream
		}
	}
	out := EndpointHealthPayload{
		Populations: populations,
		Rows:        []EndpointHealthRow{},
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

	gf := f
	gf.Grain = grain

	ttftDec, err := BuildTTFTDecomposition(res, gf)
	if err != nil {
		out.Status = "error"
		out.Reason = err.Error()
		return out
	}
	ctxEff, err := BuildContextEffect(res, gf)
	if err != nil {
		out.Status = "error"
		out.Reason = err.Error()
		return out
	}

	type cellStats struct {
		family    string
		provider  string
		n         int
		nSuccess  int
		nTTFT     int
		stalls    int
		maxTTFT   *float64
		ttftRow   *TTFTRow
		ctxCohort *ContextCohort
	}
	cells := map[string]*cellStats{}
	ensureCell := func(fam, prov string) *cellStats {
		k := fam + "\x00" + prov
		c := cells[k]
		if c == nil {
			c = &cellStats{family: fam, provider: prov}
			cells[k] = c
		}
		return c
	}

	for _, g := range ttftDec.Grains {
		if g.Grain != grain {
			continue
		}
		for i := range g.Rows {
			r := g.Rows[i]
			c := ensureCell(r.ModelFamily, r.RequestedProvider)
			c.ttftRow = &r
		}
	}
	for i := range ctxEff.Cohorts {
		coh := ctxEff.Cohorts[i]
		if coh.Grain != grain {
			continue
		}
		c := ensureCell(coh.ModelFamily, coh.RequestedProvider)
		c.ctxCohort = &coh
	}

	// Scan the single grain's samples for queue-stall counts, max TTFT, and
	// uptime/success counts.
	for _, s := range collectGrain(res, grain) {
		if !gf.matches(s) || s.invalid {
			continue
		}
		c := ensureCell(speedModelFamily(s.model), s.provider)
		c.n++
		if s.completion != nil && *s.completion > 0 {
			c.nSuccess++
		}
		if s.firstContent != nil && *s.firstContent >= 0 {
			c.nTTFT++
			if *s.firstContent > derive.QueueStallTTFTMS {
				c.stalls++
			}
			if c.maxTTFT == nil || *s.firstContent > *c.maxTTFT {
				v := *s.firstContent
				c.maxTTFT = &v
			}
		}
	}

	keys := make([]string, 0, len(cells))
	for k := range cells {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		c := cells[k]
		row := EndpointHealthRow{
			ModelFamily:     c.family,
			Provider:        c.provider,
			Grain:           grain,
			Boundary:        speedBoundary(grain),
			N:               c.n,
			NSuccess:        c.nSuccess,
			QueueStallCount: c.stalls,
			TTFTMaxMS:       c.maxTTFT,
			InsufficientN:   true,
		}
		if c.n > 0 {
			up := float64(c.nSuccess) / float64(c.n) * 100
			row.UptimePct = &up
		}
		if c.nTTFT > 0 {
			pct := float64(c.stalls) / float64(c.nTTFT) * 100
			row.QueueStallPct = &pct
		}
		if c.ttftRow != nil {
			row.NTimed = c.ttftRow.NTimed
			row.TTFTP50MS = c.ttftRow.TTFTMS.P50
			row.TTFTP90MS = c.ttftRow.TTFTMS.P90
			row.DecodeGenMSPerTokP50 = c.ttftRow.GenMSPerOutputTok.P50
			row.InsufficientN = c.ttftRow.InsufficientN
		}
		if c.ctxCohort != nil {
			row.SpearmanRho = c.ctxCohort.Regression.SpearmanRho
			bins := make([]EndpointContextBin, 0, len(c.ctxCohort.Bins))
			baseIdx := -1
			for i, b := range c.ctxCohort.Bins {
				bins = append(bins, EndpointContextBin{
					Bin:           b.Bin,
					N:             b.N,
					OutputTokSP50: b.OutputPerSP50,
					InsufficientN: b.InsufficientN,
				})
				if !b.InsufficientN && b.OutputPerSP50 != nil && *b.OutputPerSP50 > 0 {
					if baseIdx == -1 {
						baseIdx = i
						v := *b.OutputPerSP50
						row.BaselineTokS = &v
					} else {
						v := *b.OutputPerSP50
						row.DeepContextTokS = &v
						row.DeepContextBin = b.Bin
					}
				}
			}
			row.ContextBins = bins
			if row.BaselineTokS != nil && *row.BaselineTokS > 0 && row.DeepContextTokS != nil {
				ratio := *row.DeepContextTokS / *row.BaselineTokS
				row.DecodeRatio = &ratio
				row.DecodeDegraded = ratio <= derive.DecodeCollapseRatio
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}
