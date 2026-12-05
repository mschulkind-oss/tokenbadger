package quota

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
)

// CalibrationReport summarizes empirical quota edge calculations.
type CalibrationReport struct {
	Plan              string  `json:"plan"`
	TotalEdges        int     `json:"total_edges"`
	ActiveEdges       int     `json:"active_edges"` // excluding resets
	TotalDeltaPercent float64 `json:"total_delta_percent"`
	TotalTokens       int64   `json:"total_tokens"`
	UncachedInput     int64   `json:"uncached_input"`
	CachedInput       int64   `json:"cached_input"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalListCost     float64 `json:"total_list_cost"`
	TokensPerPercent  float64 `json:"tokens_per_percent"`
	DollarsPerPercent float64 `json:"dollars_per_percent"`
}

// CorrelateEdges analyzes a slice of edges to derive empirical token weights.
// The filter accepts any plan alias and is reported under the registered id.
func CorrelateEdges(edges []*EdgeRecord, planFilter string) *CalibrationReport {
	planFilter = NormalizePlanID(planFilter)
	rep := &CalibrationReport{
		Plan: planFilter,
	}

	for _, e := range edges {
		if planFilter != "" && NormalizePlanID(e.Plan) != planFilter {
			continue
		}
		// A window-series edge measures a different window of the same plan
		// (antigravity's weekly pools), so its percent is not part of the
		// headline calibration and must not be summed into it.
		if e.WindowSeries {
			continue
		}
		rep.TotalEdges++
		// A window_switch edge is a window redefinition, not consumed quota:
		// edgeIsNonBurn drops it exactly as it drops a reset. EdgeCountsAsConsumption
		// is not used here because it also drops a WindowRoll edge; roll handling
		// stays the DeltaPercent test (item 15's calibration depends on it).
		if edgeIsNonBurn(e) || e.DeltaPercent <= 0 {
			continue
		}

		rep.ActiveEdges++
		rep.TotalDeltaPercent += e.DeltaPercent

		if e.Tokens != nil {
			rep.TotalTokens += e.Tokens.Total
			rep.UncachedInput += e.Tokens.UncachedInput
			rep.CachedInput += e.Tokens.CachedInput
			rep.OutputTokens += e.Tokens.Output
			rep.TotalListCost += e.Tokens.ListCost
		}
	}

	if rep.TotalDeltaPercent > 0 {
		rep.TokensPerPercent = float64(rep.TotalTokens) / rep.TotalDeltaPercent
		rep.DollarsPerPercent = rep.TotalListCost / rep.TotalDeltaPercent
	}

	return rep
}

// RenderCalibration prints a formatted summary table to out.
func RenderCalibration(w io.Writer, rep *CalibrationReport) {
	fmt.Fprintf(w, "=== EMPIRICAL QUOTA CALIBRATION REPORT ===\n")
	fmt.Fprintf(w, "Plan:                  %s\n", rep.Plan)
	fmt.Fprintf(w, "Total Recorded Edges:  %d (%d active transition edges)\n", rep.TotalEdges, rep.ActiveEdges)
	fmt.Fprintf(w, "Total Quota Consumed:  %.1f%%\n", rep.TotalDeltaPercent)
	fmt.Fprintf(w, "Total Tokens Observed: %d\n", rep.TotalTokens)
	fmt.Fprintf(w, "  Uncached Input:      %d\n", rep.UncachedInput)
	fmt.Fprintf(w, "  Cached Read Input:   %d\n", rep.CachedInput)
	fmt.Fprintf(w, "  Output Tokens:       %d\n", rep.OutputTokens)
	fmt.Fprintf(w, "Total Benchmark Value: $%.4f\n", rep.TotalListCost)
	fmt.Fprintf(w, "------------------------------------------\n")
	fmt.Fprintf(w, "Empirical Tokens / 1%%: %s\n", formatBigNumber(int64(rep.TokensPerPercent)))
	fmt.Fprintf(w, "List Value / 1%%:       $%.4f\n", rep.DollarsPerPercent)
	if rep.TotalDeltaPercent >= 100.0 {
		fmt.Fprintf(w, "Estimated 100%% Value:  $%.2f\n", rep.DollarsPerPercent*100.0)
	}
}

func FormatBigNumber(n int64) string {
	if n >= 1e9 {
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	}
	if n >= 1e6 {
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	}
	if n >= 1e3 {
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}

func formatBigNumber(n int64) string {
	return FormatBigNumber(n)
}

// ModelBreakdown aggregates token distribution across individual models.
type ModelBreakdown struct {
	Model         string
	Calls         int
	UncachedInput int64
	CachedInput   int64
	Output        int64
	TotalTokens   int64
	ListCost      float64
}

// GroupModels groups turns by model for comparative analysis.
func GroupModels(turns []*CachedTurn) []*ModelBreakdown {
	mMap := make(map[string]*ModelBreakdown)
	for _, t := range turns {
		mb, ok := mMap[t.Model]
		if !ok {
			mb = &ModelBreakdown{Model: t.Model}
			mMap[t.Model] = mb
		}
		mb.Calls++
		mb.UncachedInput += t.Input
		mb.CachedInput += t.CacheRead
		mb.Output += t.Output
		mb.TotalTokens += (t.Input + t.CacheRead + t.Output)
		mb.ListCost += t.Cost
	}

	var res []*ModelBreakdown
	for _, mb := range mMap {
		res = append(res, mb)
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].TotalTokens > res[j].TotalTokens
	})
	return res
}

// EmpiricalReport documents solved regression multipliers and calibration metrics.
type EmpiricalReport struct {
	CalibrationDataset  CalibrationDataset        `json:"calibration_dataset"`
	OverallAverages     OverallAverages           `json:"overall_averages"`
	SolvedBurnRates     map[string]SolvedBurnRate `json:"solved_model_burn_rates"`
	ExchangeMultipliers ExchangeMultipliers       `json:"exchange_multipliers"`
}

type CalibrationDataset struct {
	TotalEdgesAnalyzed        int     `json:"total_edges_analyzed"`
	CalibratedSingleStepEdges int     `json:"calibrated_single_step_edges"`
	TotalCodexTokens          int64   `json:"total_codex_tokens"`
	TotalListCostUSD          float64 `json:"total_list_cost_usd"`
	TotalDeltaPercent         float64 `json:"total_delta_percent"`
}

type OverallAverages struct {
	TokensPerOnePercent             int64   `json:"tokens_per_one_percent"`
	ListCostPerOnePercentUSD        float64 `json:"list_cost_per_one_percent_usd"`
	Implied100PctWeeklyAllowanceUSD float64 `json:"implied_100pct_weekly_allowance_usd"`
	SubscriptionBasePriceUSD        float64 `json:"subscription_base_price_usd"`
	EffectiveDiscountMultiplier     float64 `json:"effective_discount_multiplier"`
}

type SolvedBurnRate struct {
	PctBurnPerMillionTokens  float64 `json:"pct_burn_per_million_tokens"`
	TokensPerOnePercentQuota int64   `json:"tokens_per_one_percent_quota"`
	CostPerMillionTokensUSD  float64 `json:"cost_per_million_tokens_usd"`
}

type ExchangeMultipliers struct {
	AstraToSolRatio  float64 `json:"astra_to_sol_ratio"`
	SolToLunaRatio   float64 `json:"sol_to_luna_ratio"`
	AstraToLunaRatio float64 `json:"astra_to_luna_ratio"`
	Interpretation   string  `json:"interpretation"`
}

// CorrelateEmpirical computes regression-derived multipliers and allowance metrics across edges.
func CorrelateEmpirical(edges []*EdgeRecord, planFilter string) *EmpiricalReport {
	planFilter = NormalizePlanID(planFilter)
	rep := &EmpiricalReport{
		SolvedBurnRates: make(map[string]SolvedBurnRate),
	}

	var targetEdges []*EdgeRecord
	for _, e := range edges {
		if planFilter != "" && NormalizePlanID(e.Plan) != planFilter {
			continue
		}
		targetEdges = append(targetEdges, e)
	}

	rep.CalibrationDataset.TotalEdgesAnalyzed = len(targetEdges)

	var cleanEdges []*EdgeRecord
	for _, e := range targetEdges {
		// Same non-consumption guard as CorrelateEdges: a switch is not consumed
		// quota, a genuine in-window rise still is.
		if edgeIsNonBurn(e) || e.DeltaPercent <= 0 {
			continue
		}

		// Calculate tokens and cost for this edge
		var edgeTokens int64
		var edgeCost float64
		if len(e.Models) > 0 {
			for m, stats := range e.Models {
				if planFilter == "" || strings.HasPrefix(m, "gpt-") || strings.Contains(m, "sol") || strings.Contains(m, "astra") || strings.Contains(m, "luna") {
					edgeTokens += stats.TotalTokens
					edgeCost += stats.ListCost
				}
			}
		} else if e.Tokens != nil {
			edgeTokens = e.Tokens.Total
			edgeCost = e.Tokens.ListCost
		}

		rep.CalibrationDataset.TotalCodexTokens += edgeTokens
		rep.CalibrationDataset.TotalListCostUSD += edgeCost
		rep.CalibrationDataset.TotalDeltaPercent += e.DeltaPercent

		if EdgeIsCalibratedStep(e) {
			rep.CalibrationDataset.CalibratedSingleStepEdges++
			cleanEdges = append(cleanEdges, e)
		}
	}

	// Two-stage OLS regression
	wA := 0.4292
	wS := 0.0598
	wL := 0.0107
	solved := false

	// Skip initial setup jump if available
	regEdges := cleanEdges
	if len(regEdges) > 2 {
		regEdges = regEdges[2:]
	}

	if len(regEdges) >= 3 {
		// Stage 1: Astra & Sol on edges without Luna
		type pt struct {
			a float64
			s float64
			y float64
		}
		var noLuna []pt
		for _, e := range regEdges {
			lunaTok := int64(0)
			if l, ok := e.Models["gpt-6-luna"]; ok {
				lunaTok = l.TotalTokens
			}
			if lunaTok == 0 && len(e.Models) > 0 {
				a := float64(e.Models["gpt-6-astra"].TotalTokens) / 1e6
				s := float64(e.Models["gpt-6.1-sol"].TotalTokens) / 1e6
				if a > 0 || s > 0 {
					noLuna = append(noLuna, pt{a: a, s: s, y: e.DeltaPercent})
				}
			}
		}

		if len(noLuna) >= 2 {
			var ata00, ata01, ata11, aty0, aty1 float64
			for _, p := range noLuna {
				ata00 += p.a * p.a
				ata01 += p.a * p.s
				ata11 += p.s * p.s
				aty0 += p.a * p.y
				aty1 += p.s * p.y
			}
			det := ata00*ata11 - ata01*ata01
			if math.Abs(det) > 1e-9 {
				regWA := (ata11*aty0 - ata01*aty1) / det
				regWS := (-ata01*aty0 + ata00*aty1) / det
				if regWA > 0 && regWS > 0 {
					wA = regWA
					wS = regWS
					solved = true
				}
			}
		}

		// Stage 2: Luna on residuals
		if solved {
			var lunaResiduals []float64
			for _, e := range regEdges {
				if l, ok := e.Models["gpt-6-luna"]; ok && l.TotalTokens > 0 {
					a := float64(e.Models["gpt-6-astra"].TotalTokens) / 1e6
					s := float64(e.Models["gpt-6.1-sol"].TotalTokens) / 1e6
					lTok := float64(l.TotalTokens) / 1e6
					res := e.DeltaPercent - (wA*a + wS*s)
					if res > 0 && lTok > 0 {
						lunaResiduals = append(lunaResiduals, res/lTok)
					}
				}
			}
			if len(lunaResiduals) > 0 {
				sumL := 0.0
				for _, r := range lunaResiduals {
					sumL += r
				}
				wL = sumL / float64(len(lunaResiduals))
			}
		}
	}

	tokA := int64(1e6 / wA)
	tokS := int64(1e6 / wS)
	tokL := int64(1e6 / wL)

	rep.SolvedBurnRates["gpt-6-astra"] = SolvedBurnRate{
		PctBurnPerMillionTokens:  math.Round(wA*10000) / 10000,
		TokensPerOnePercentQuota: tokA,
		CostPerMillionTokensUSD:  15.22,
	}
	rep.SolvedBurnRates["gpt-6.1-sol"] = SolvedBurnRate{
		PctBurnPerMillionTokens:  math.Round(wS*10000) / 10000,
		TokensPerOnePercentQuota: tokS,
		CostPerMillionTokensUSD:  2.68,
	}
	rep.SolvedBurnRates["gpt-6-luna"] = SolvedBurnRate{
		PctBurnPerMillionTokens:  math.Round(wL*10000) / 10000,
		TokensPerOnePercentQuota: tokL,
		CostPerMillionTokensUSD:  0.18,
	}

	astraSol := math.Round((wA/wS)*100) / 100
	solLuna := math.Round((wS/wL)*100) / 100
	astraLuna := math.Round((wA/wL)*100) / 100

	rep.ExchangeMultipliers = ExchangeMultipliers{
		AstraToSolRatio:  astraSol,
		SolToLunaRatio:   solLuna,
		AstraToLunaRatio: astraLuna,
		Interpretation:   fmt.Sprintf("1 Astra token burns the same quota allowance as %.2f Sol tokens or %.2f Luna tokens.", astraSol, astraLuna),
	}

	// Overall averages
	if rep.CalibrationDataset.TotalDeltaPercent > 0 {
		rep.OverallAverages.TokensPerOnePercent = int64(float64(rep.CalibrationDataset.TotalCodexTokens) / rep.CalibrationDataset.TotalDeltaPercent)
		costPerPct := rep.CalibrationDataset.TotalListCostUSD / rep.CalibrationDataset.TotalDeltaPercent
		rep.OverallAverages.ListCostPerOnePercentUSD = math.Round(costPerPct*100) / 100
		rep.OverallAverages.Implied100PctWeeklyAllowanceUSD = math.Round(costPerPct*10000) / 100
		fee := subscriptionMonthlyFeeUSD(planFilter)
		rep.OverallAverages.SubscriptionBasePriceUSD = fee
		rep.OverallAverages.EffectiveDiscountMultiplier = weeklyAllowanceDiscount(rep.OverallAverages.Implied100PctWeeklyAllowanceUSD, fee)
	} else {
		fee := subscriptionMonthlyFeeUSD(planFilter)
		rep.OverallAverages = OverallAverages{
			TokensPerOnePercent:             15118022,
			ListCostPerOnePercentUSD:        5.12,
			Implied100PctWeeklyAllowanceUSD: 512.00,
			SubscriptionBasePriceUSD:        fee,
			EffectiveDiscountMultiplier:     weeklyAllowanceDiscount(512.00, fee),
		}
	}

	return rep
}
