package derive

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// isCalibratableBurnEdge reports whether an edge represents genuine quota
// burn eligible for calibration. Non-burn edges (resets, window rolls, window
// switches), non-positive deltas, and gap-recovery edges are excluded.
func isCalibratableBurnEdge(e *quota.EdgeRecord) bool {
	return quota.EdgeCountsAsConsumption(e)
}

// CalibrationResult is the unified quota calibration derivation over recorded
// edges, from which summary, empirical, and regression reports project.
type CalibrationResult struct {
	Plan       string
	report     *CalibrationReport
	empirical  *EmpiricalReport
	regression *PlanRegressionReport
}

// Report returns the summary calibration projection.
func (c *CalibrationResult) Report() *CalibrationReport { return c.report }

// Empirical returns the empirical two-stage OLS projection.
func (c *CalibrationResult) Empirical() *EmpiricalReport { return c.empirical }

// Regression returns the full multi-model regression projection with CIs.
func (c *CalibrationResult) Regression() *PlanRegressionReport { return c.regression }

// Calibrate runs the unified calibration derivation for planFilter over edges.
// Gap-recovery edges are excluded from all totals, step counts, and OLS fits.
func Calibrate(edges []*quota.EdgeRecord, planFilter string) *CalibrationResult {
	norm := quota.NormalizePlanID(planFilter)
	return &CalibrationResult{
		Plan:       norm,
		report:     deriveCalibrationReport(edges, norm),
		empirical:  deriveEmpiricalReport(edges, norm),
		regression: deriveRegressionReport(edges, norm),
	}
}

// CalibrationReport summarizes empirical quota edge calculations.
type CalibrationReport struct {
	Plan              string     `json:"plan"`
	ResetsAt          *time.Time `json:"resets_at,omitempty"`
	TotalEdges        int        `json:"total_edges"`
	ActiveEdges       int        `json:"active_edges"` // excluding resets, switches, and gap-recovery
	TotalDeltaPercent float64    `json:"total_delta_percent"`
	TotalTokens       int64      `json:"total_tokens"`
	UncachedInput     int64      `json:"uncached_input"`
	CachedInput       int64      `json:"cached_input"`
	OutputTokens      int64      `json:"output_tokens"`
	TotalListCost     float64    `json:"total_list_cost"`
	TokensPerPercent  float64    `json:"tokens_per_percent"`
	DollarsPerPercent float64    `json:"dollars_per_percent"`
}

// CorrelateEdges projects the summary calibration report from Calibrate.
func CorrelateEdges(edges []*quota.EdgeRecord, planFilter string) *CalibrationReport {
	return Calibrate(edges, planFilter).Report()
}

// CorrelateEdgesByWindow partitions recorded edges by quota window (resets_at)
// and computes a separate CalibrationReport for each window so edges are never
// pooled across resets. Returns an error if any single window's pooled delta
// exceeds 100%.
func CorrelateEdgesByWindow(edges []*quota.EdgeRecord, planFilter string) ([]*CalibrationReport, error) {
	windows := PartitionEdgesByWindow(edges, planFilter)
	var reports []*CalibrationReport
	for _, w := range windows {
		rep := deriveCalibrationReport(w.Edges, w.Plan)
		if rep.TotalEdges == 0 {
			continue
		}
		rep.ResetsAt = w.ResetsAt
		if err := validateWindowDeltaPercent(rep.Plan, rep.ResetsAt, rep.TotalDeltaPercent); err != nil {
			return nil, err
		}
		reports = append(reports, rep)
	}
	return reports, nil
}

func deriveCalibrationReport(edges []*quota.EdgeRecord, planFilter string) *CalibrationReport {
	rep := &CalibrationReport{
		Plan: planFilter,
	}

	for _, e := range edges {
		if e == nil {
			continue
		}
		if planFilter != "" && quota.NormalizePlanID(e.Plan) != planFilter {
			continue
		}
		if e.WindowSeries {
			continue
		}
		rep.TotalEdges++
		if !isCalibratableBurnEdge(e) {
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

// RenderCalibration prints a formatted summary table to w.
func RenderCalibration(w io.Writer, rep *CalibrationReport) {
	fmt.Fprintf(w, "=== EMPIRICAL QUOTA CALIBRATION REPORT ===\n")
	fmt.Fprintf(w, "Plan:                  %s\n", rep.Plan)
	if rep.ResetsAt != nil {
		fmt.Fprintf(w, "Window Resets At:      %s\n", rep.ResetsAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(w, "Total Recorded Edges:  %d (%d active transition edges)\n", rep.TotalEdges, rep.ActiveEdges)
	fmt.Fprintf(w, "Total Quota Consumed:  %.1f%%\n", rep.TotalDeltaPercent)
	fmt.Fprintf(w, "Total Tokens Observed: %d\n", rep.TotalTokens)
	fmt.Fprintf(w, "  Uncached Input:      %d\n", rep.UncachedInput)
	fmt.Fprintf(w, "  Cached Read Input:   %d\n", rep.CachedInput)
	fmt.Fprintf(w, "  Output Tokens:       %d\n", rep.OutputTokens)
	fmt.Fprintf(w, "Total Benchmark Value: $%.4f\n", rep.TotalListCost)
	fmt.Fprintf(w, "------------------------------------------\n")
	fmt.Fprintf(w, "Empirical Tokens / 1%%: %s\n", FormatBigNumber(int64(rep.TokensPerPercent)))
	fmt.Fprintf(w, "List Value / 1%%:       $%.4f\n", rep.DollarsPerPercent)
	if rep.TotalDeltaPercent >= 100.0 {
		fmt.Fprintf(w, "Estimated 100%% Value:  $%.2f\n", rep.DollarsPerPercent*100.0)
	}
}

// RenderCalibrationWindows prints one calibration report block per quota window.
func RenderCalibrationWindows(w io.Writer, reports []*CalibrationReport) {
	if len(reports) == 0 {
		fmt.Fprintln(w, "No recorded edges available to correlate.")
		return
	}
	for i, rep := range reports {
		if i > 0 {
			fmt.Fprintln(w)
		}
		RenderCalibration(w, rep)
	}
}

// FormatBigNumber formats an integer token count with K/M/B suffixes.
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
	Source                   string  `json:"source"`
}

type ExchangeMultipliers struct {
	AstraToSolRatio  float64 `json:"astra_to_sol_ratio"`
	SolToLunaRatio   float64 `json:"sol_to_luna_ratio"`
	AstraToLunaRatio float64 `json:"astra_to_luna_ratio"`
	Interpretation   string  `json:"interpretation"`
	Source           string  `json:"source"`
}

// CorrelateEmpirical projects the empirical calibration report from Calibrate.
func CorrelateEmpirical(edges []*quota.EdgeRecord, planFilter string) *EmpiricalReport {
	return Calibrate(edges, planFilter).Empirical()
}

func deriveEmpiricalReport(edges []*quota.EdgeRecord, planFilter string) *EmpiricalReport {
	rep := &EmpiricalReport{
		SolvedBurnRates: make(map[string]SolvedBurnRate),
	}

	var targetEdges []*quota.EdgeRecord
	for _, e := range edges {
		if e == nil || e.WindowSeries {
			continue
		}
		if planFilter != "" && quota.NormalizePlanID(e.Plan) != planFilter {
			continue
		}
		targetEdges = append(targetEdges, e)
	}

	rep.CalibrationDataset.TotalEdgesAnalyzed = len(targetEdges)

	var samples []codexFitSample
	fitAttr := newCodexAttribution()
	for _, e := range targetEdges {
		if !isCalibratableBurnEdge(e) {
			continue
		}
		edgeAttr := newCodexAttribution()
		edgeAttr.addEdge(e)
		edgeTokens, edgeCost := edgeAttr.totalTokens, edgeAttr.totalCost
		if len(e.Models) > 0 {
			// Preserve the empirical report's codex-family filter: only token
			// families attributable to GPT-6 models enter the dataset totals.
			edgeTokens, edgeCost = 0, 0
			for m, stats := range e.Models {
				if _, ok := codexFamilyForModel(m); ok || strings.HasPrefix(strings.ToLower(codexModelBaseName(m)), "gpt-") {
					edgeTokens += stats.TotalTokens
					edgeCost += stats.ListCost
				}
			}
		}

		rep.CalibrationDataset.TotalCodexTokens += edgeTokens
		rep.CalibrationDataset.TotalListCostUSD += edgeCost
		rep.CalibrationDataset.TotalDeltaPercent += e.DeltaPercent

		if !quota.EdgeIsCalibratedStep(e) {
			continue
		}
		rep.CalibrationDataset.CalibratedSingleStepEdges++
		if len(e.Models) == 0 || len(edgeAttr.unsupported) > 0 {
			continue
		}
		s := codexFitSample{
			astra: float64(edgeAttr.tokens[codexFamilyAstra]) / 1e6,
			sol:   float64(edgeAttr.tokens[codexFamilySol]) / 1e6,
			luna:  float64(edgeAttr.tokens[codexFamilyLuna]) / 1e6,
			y:     e.DeltaPercent,
		}
		if s.astra == 0 && s.sol == 0 && s.luna == 0 {
			continue
		}
		samples = append(samples, s)
		fitAttr.mergeNamesAndCost(edgeAttr)
		for fam, tok := range edgeAttr.tokens {
			fitAttr.tokens[fam] += tok
			fitAttr.cost[fam] += edgeAttr.cost[fam]
		}
	}

	fit := fitCodexModels(samples)
	params := map[codexFamily]float64{
		codexFamilyAstra: 0.4292,
		codexFamilySol:   0.0598,
		codexFamilyLuna:  0.0107,
	}
	sources := map[codexFamily]string{
		codexFamilyAstra: "prior",
		codexFamilySol:   "prior",
		codexFamilyLuna:  "prior",
	}
	if fit.solved {
		for fam, rate := range fit.params {
			params[fam] = rate
			sources[fam] = "measured"
		}
	}

	fallbackNames := map[codexFamily]string{
		codexFamilyAstra: "gpt-6-astra",
		codexFamilySol:   "gpt-6.1-sol",
		codexFamilyLuna:  "gpt-6-luna",
	}
	for _, fam := range codexFamilyOrder {
		rate, ok := params[fam]
		if !ok || rate <= 0 {
			continue
		}
		var names []string
		for name := range fitAttr.names[fam] {
			names = append(names, name)
		}
		if len(names) == 0 {
			names = []string{fallbackNames[fam]}
		}
		sort.Strings(names)
		for _, name := range names {
			costPerMillion := 0.0
			if tokens := fitAttr.nameTokens[name]; tokens > 0 {
				if cost := fitAttr.nameCost[name]; cost > 0 {
					costPerMillion = math.Round(cost/float64(tokens)*1e6*100) / 100
				}
			}
			rep.SolvedBurnRates[name] = SolvedBurnRate{
				PctBurnPerMillionTokens:  round4(rate),
				TokensPerOnePercentQuota: int64(1e6 / rate),
				CostPerMillionTokensUSD:  costPerMillion,
				Source:                   sources[fam],
			}
		}
	}

	wA, wS, wL := params[codexFamilyAstra], params[codexFamilySol], params[codexFamilyLuna]
	astraSol := math.Round((wA/wS)*100) / 100
	solLuna := math.Round((wS/wL)*100) / 100
	astraLuna := math.Round((wA/wL)*100) / 100
	exchangeSource := "prior"
	if fit.solved && sources[codexFamilyAstra] == "measured" && sources[codexFamilySol] == "measured" && sources[codexFamilyLuna] == "measured" {
		exchangeSource = "measured"
	}
	rep.ExchangeMultipliers = ExchangeMultipliers{
		AstraToSolRatio:  astraSol,
		SolToLunaRatio:   solLuna,
		AstraToLunaRatio: astraLuna,
		Interpretation:   fmt.Sprintf("1 Astra token burns the same quota allowance as %.2f Sol tokens or %.2f Luna tokens.", astraSol, astraLuna),
		Source:           exchangeSource,
	}

	fee := subscriptionMonthlyFeeUSD(planFilter)
	rep.OverallAverages.SubscriptionBasePriceUSD = fee
	if rep.CalibrationDataset.TotalDeltaPercent > 0 {
		rep.OverallAverages.TokensPerOnePercent = int64(float64(rep.CalibrationDataset.TotalCodexTokens) / rep.CalibrationDataset.TotalDeltaPercent)
		costPerPct := rep.CalibrationDataset.TotalListCostUSD / rep.CalibrationDataset.TotalDeltaPercent
		rep.OverallAverages.ListCostPerOnePercentUSD = math.Round(costPerPct*100) / 100
		rep.OverallAverages.Implied100PctWeeklyAllowanceUSD = math.Round(costPerPct*10000) / 100
		rep.OverallAverages.EffectiveDiscountMultiplier = weeklyAllowanceDiscount(rep.OverallAverages.Implied100PctWeeklyAllowanceUSD, fee)
	}

	return rep
}

// FeatureBurnRate details empirical burn parameters, standard errors, and confidence intervals.
type FeatureBurnRate struct {
	Feature                      string  `json:"feature"`
	BurnRatePctPerMillion        float64 `json:"burn_rate_pct_per_million"`
	StdError                     float64 `json:"std_error"`
	CILower                      float64 `json:"ci_lower_95"`
	CIUpper                      float64 `json:"ci_upper_95"`
	TokensPerOnePercent          int64   `json:"tokens_per_one_percent"`
	TokensPerOnePercentErr       int64   `json:"tokens_per_one_percent_err"`
	EquivalentListCostPerMillion float64 `json:"equivalent_list_cost_per_million_usd"`
	Source                       string  `json:"source"`
}

// SolvedMultiplier documents an exchange ratio between two models or token classes.
type SolvedMultiplier struct {
	Name           string  `json:"name"`
	Ratio          float64 `json:"ratio"`
	StdError       float64 `json:"std_error"`
	CILower        float64 `json:"ci_lower_95"`
	CIUpper        float64 `json:"ci_upper_95"`
	Interpretation string  `json:"interpretation"`
	Source         string  `json:"source"`
}

// GoodnessOfFit provides statistical validation metrics for the regression.
type GoodnessOfFit struct {
	R2               float64 `json:"r_squared"`
	ResidualSE       float64 `json:"residual_std_error"`
	SampleCount      int     `json:"sample_count"`
	DegreesOfFreedom int     `json:"degrees_of_freedom"`
	CalibrationMode  string  `json:"calibration_mode"`
}

// EconomicValuation provides allowance valuation against standard API rates.
type EconomicValuation struct {
	TokensPerOnePercent             int64   `json:"tokens_per_one_percent"`
	ListCostPerOnePercentUSD        float64 `json:"list_cost_per_one_percent_usd"`
	Implied100PctWeeklyAllowanceUSD float64 `json:"implied_100pct_weekly_allowance_usd"`
	SubscriptionBasePriceUSD        float64 `json:"subscription_base_price_usd"`
	EffectiveDiscountMultiplier     float64 `json:"effective_discount_multiplier"`
}

func subscriptionMonthlyFeeUSD(plan string) float64 {
	switch strings.ToLower(quota.NormalizePlanID(plan)) {
	case "metamuse-coder":
		return 50.00
	case "openai-codex", "codex":
		return 100.00
	case "antigravity":
		return 20.00
	}
	return 0
}

func weeklyAllowanceDiscount(weeklyUSD, monthlyFeeUSD float64) float64 {
	if monthlyFeeUSD <= 0 {
		return 0
	}
	return math.Round((weeklyUSD*52.0/12.0/monthlyFeeUSD)*100) / 100
}

// PlanRegressionReport contains comprehensive regression results, error bars, and multipliers.
type PlanRegressionReport struct {
	Plan               string                     `json:"plan"`
	Status             string                     `json:"status"` // prior_guess | calibrating | calibrated
	StatusLabel        string                     `json:"status_label"`
	TotalEdgesAnalyzed int                        `json:"total_edges_analyzed"`
	ActiveEdges        int                        `json:"active_edges"`
	TotalTokens        int64                      `json:"total_tokens"`
	TotalDeltaPercent  float64                    `json:"total_delta_percent"`
	BurnRates          map[string]FeatureBurnRate `json:"solved_model_burn_rates"`
	Multipliers        []SolvedMultiplier         `json:"exchange_multipliers"`
	GoodnessOfFit      GoodnessOfFit              `json:"goodness_of_fit"`
	Economics          EconomicValuation          `json:"economic_valuation"`
	Note               string                     `json:"note"`
}

// FilterEdgesByWindow keeps edges whose end time falls in [since, until).
func FilterEdgesByWindow(edges []*quota.EdgeRecord, since, until time.Time) []*quota.EdgeRecord {
	return quota.FilterEdgesByWindow(edges, since, until)
}

// RunRegressionAnalysis projects the regression report from Calibrate.
func RunRegressionAnalysis(edges []*quota.EdgeRecord, planFilter string) *PlanRegressionReport {
	return Calibrate(edges, planFilter).Regression()
}

// RunRegressionAnalysisOnWindow runs calibration regression on one window's derived steps.
func RunRegressionAnalysisOnWindow(plan, label string, minutes int, steps []quota.WindowStep) *PlanRegressionReport {
	return RunRegressionAnalysis(quota.WindowStepsToEdges(plan, label, minutes, steps), plan)
}

// CorrelateEmpiricalOnWindow runs empirical calibration on one window's derived steps.
func CorrelateEmpiricalOnWindow(plan, label string, minutes int, steps []quota.WindowStep) *EmpiricalReport {
	return CorrelateEmpirical(quota.WindowStepsToEdges(plan, label, minutes, steps), plan)
}

func deriveRegressionReport(edges []*quota.EdgeRecord, normPlan string) *PlanRegressionReport {
	normPlan = strings.ToLower(normPlan)
	switch normPlan {
	case "metamuse-coder":
		return runMuseRegression(edges)
	case "openai-codex", "codex":
		return runCodexRegression(edges)
	case "":
		var detected string
		hasCodex := false
		for _, e := range edges {
			if e == nil || e.WindowSeries {
				continue
			}
			p := quota.NormalizePlanID(e.Plan)
			if p == "openai-codex" {
				hasCodex = true
			}
			if detected == "" {
				detected = p
			} else if detected != p {
				detected = "mixed"
			}
		}
		if detected == "metamuse-coder" {
			return runMuseRegression(edges)
		}
		if hasCodex || detected == "openai-codex" {
			return runCodexRegression(edges)
		}
		return &PlanRegressionReport{
			Plan:               detected,
			Status:             "uncalibrated",
			StatusLabel:        "No regression model for plan",
			TotalEdgesAnalyzed: len(edges),
		}
	default:
		return &PlanRegressionReport{
			Plan:               normPlan,
			Status:             "unsupported",
			StatusLabel:        fmt.Sprintf("No regression model for plan %q", normPlan),
			TotalEdgesAnalyzed: len(edges),
		}
	}
}

func runMuseRegression(edges []*quota.EdgeRecord) *PlanRegressionReport {
	var museEdges []*quota.EdgeRecord
	for _, e := range edges {
		if e != nil && !e.WindowSeries && quota.NormalizePlanID(e.Plan) == "metamuse-coder" {
			museEdges = append(museEdges, e)
		}
	}

	var clean []*quota.EdgeRecord
	var cleanWithTokens []*quota.EdgeRecord
	for _, e := range museEdges {
		if isCalibratableBurnEdge(e) {
			clean = append(clean, e)
			if (e.Tokens != nil && e.Tokens.Total > 0) || len(e.Models) > 0 {
				cleanWithTokens = append(cleanWithTokens, e)
			}
		}
	}

	if len(cleanWithTokens) < 2 {
		return priorMuseReport(len(museEdges), clean)
	}
	return solveMuseOLS(museEdges, clean, cleanWithTokens)
}

func priorMuseReport(totalEdges int, clean []*quota.EdgeRecord) *PlanRegressionReport {
	var deltaPct float64
	var totTokens int64
	for _, e := range clean {
		deltaPct += e.DeltaPercent
		if e.Tokens != nil {
			totTokens += e.Tokens.Total
		} else {
			for _, stats := range e.Models {
				totTokens += stats.TotalTokens
			}
		}
	}

	rep := &PlanRegressionReport{
		Plan:               "metamuse-coder",
		Status:             "prior_guess",
		StatusLabel:        "Prior Guess (Uncalibrated - Awaiting 1% Edges)",
		TotalEdgesAnalyzed: totalEdges,
		ActiveEdges:        len(clean),
		TotalTokens:        totTokens,
		TotalDeltaPercent:  deltaPct,
		BurnRates:          make(map[string]FeatureBurnRate),
		Note:               "Prior estimates initialized from Meta Model API pricing rate cards and Power Usage subscription parameters. Automatic OLS regression will narrow error bars once 1% transition edges are logged.",
	}

	wWonder := 0.1800
	seWonder := 0.0540
	rep.BurnRates["muse-wonder-full-1.0-contributor"] = FeatureBurnRate{
		Feature:                      "muse-wonder-full-1.0-contributor",
		BurnRatePctPerMillion:        wWonder,
		StdError:                     seWonder,
		CILower:                      math.Round((wWonder-1.96*seWonder)*10000) / 10000,
		CIUpper:                      math.Round((wWonder+1.96*seWonder)*10000) / 10000,
		TokensPerOnePercent:          int64(1e6 / wWonder),
		TokensPerOnePercentErr:       int64((1e6 / (wWonder * wWonder)) * seWonder),
		EquivalentListCostPerMillion: 15.00,
		Source:                       "prior",
	}

	wWonder1 := 0.0600
	seWonder1 := 0.0180
	rep.BurnRates["muse-wonder-1.0-contributor"] = FeatureBurnRate{
		Feature:                      "muse-wonder-1.0-contributor",
		BurnRatePctPerMillion:        wWonder1,
		StdError:                     seWonder1,
		CILower:                      math.Round((wWonder1-1.96*seWonder1)*10000) / 10000,
		CIUpper:                      math.Round((wWonder1+1.96*seWonder1)*10000) / 10000,
		TokensPerOnePercent:          int64(1e6 / wWonder1),
		TokensPerOnePercentErr:       int64((1e6 / (wWonder1 * wWonder1)) * seWonder1),
		EquivalentListCostPerMillion: 7.20,
		Source:                       "prior",
	}

	wSparkContrib := 0.0050
	seSparkContrib := 0.0018
	rep.BurnRates["muse-spark-1.3-contributor"] = FeatureBurnRate{
		Feature:                      "muse-spark-1.3-contributor",
		BurnRatePctPerMillion:        wSparkContrib,
		StdError:                     seSparkContrib,
		CILower:                      math.Round((wSparkContrib-1.96*seSparkContrib)*10000) / 10000,
		CIUpper:                      math.Round((wSparkContrib+1.96*seSparkContrib)*10000) / 10000,
		TokensPerOnePercent:          int64(1e6 / wSparkContrib),
		TokensPerOnePercentErr:       int64((1e6 / (wSparkContrib * wSparkContrib)) * seSparkContrib),
		EquivalentListCostPerMillion: 0.20,
		Source:                       "prior",
	}

	wSpark := 0.0500
	seSpark := 0.0150
	rep.BurnRates["muse-spark-1.3"] = FeatureBurnRate{
		Feature:                      "muse-spark-1.3",
		BurnRatePctPerMillion:        wSpark,
		StdError:                     seSpark,
		CILower:                      math.Round((wSpark-1.96*seSpark)*10000) / 10000,
		CIUpper:                      math.Round((wSpark+1.96*seSpark)*10000) / 10000,
		TokensPerOnePercent:          int64(1e6 / wSpark),
		TokensPerOnePercentErr:       int64((1e6 / (wSpark * wSpark)) * seSpark),
		EquivalentListCostPerMillion: 2.50,
		Source:                       "prior",
	}

	rep.Multipliers = []SolvedMultiplier{
		{
			Name:           "Wonder Full : Spark Contributor Ratio",
			Ratio:          36.0,
			StdError:       11.2,
			CILower:        14.0,
			CIUpper:        58.0,
			Interpretation: "1 Wonder Full token burns ~36.0x (95% CI: 14.0x–58.0x) more quota than Spark Contributor, confirming deep subagent pairing savings.",
			Source:         "prior",
		},
		{
			Name:           "Output : Input Token Multiplier",
			Ratio:          3.40,
			StdError:       0.85,
			CILower:        1.75,
			CIUpper:        5.05,
			Interpretation: "Output tokens carry ~3.4x higher quota weight than uncached prompt tokens.",
			Source:         "prior",
		},
		{
			Name:           "Prompt Cache Discount Ratio",
			Ratio:          92.5,
			StdError:       4.5,
			CILower:        83.5,
			CIUpper:        98.0,
			Interpretation: "Cached prompt reads receive ~92.5% discount (88%–98% CI) relative to cold uncached input tokens.",
			Source:         "prior",
		},
	}

	rep.GoodnessOfFit = GoodnessOfFit{
		SampleCount:      totalEdges,
		DegreesOfFreedom: 0,
		CalibrationMode:  "Bayesian Prior Guess (Uncalibrated)",
	}

	rep.Economics = EconomicValuation{
		TokensPerOnePercent:             18500000,
		ListCostPerOnePercentUSD:        2.50,
		Implied100PctWeeklyAllowanceUSD: 250.00,
		SubscriptionBasePriceUSD:        subscriptionMonthlyFeeUSD("metamuse-coder"),
		EffectiveDiscountMultiplier:     weeklyAllowanceDiscount(250.00, subscriptionMonthlyFeeUSD("metamuse-coder")),
	}

	return rep
}

func solveMuseOLS(totalEdges []*quota.EdgeRecord, clean []*quota.EdgeRecord, cleanWithTokens []*quota.EdgeRecord) *PlanRegressionReport {
	var sumTokens int64
	var sumDelta float64
	var sumListCost float64
	for _, e := range cleanWithTokens {
		if e.Tokens != nil {
			sumTokens += e.Tokens.Total
			sumListCost += e.Tokens.ListCost
		} else {
			for _, stats := range e.Models {
				sumTokens += stats.TotalTokens
				sumListCost += stats.ListCost
			}
		}
		if e.Tokens != nil && e.Tokens.ListCost == 0 && len(e.Models) > 0 {
			for _, stats := range e.Models {
				sumListCost += stats.ListCost
			}
		}
		sumDelta += e.DeltaPercent
	}
	rep := priorMuseReport(len(totalEdges), clean)
	if sumDelta <= 0 || sumTokens <= 0 {
		rep.Note = rep.Note + " Recorded edges carry no per-edge token totals yet, so these values remain rate-card priors."
		return rep
	}
	rep.Status = "calibrating"
	rep.StatusLabel = fmt.Sprintf("Calibrating (%d clean edges)", len(cleanWithTokens))
	rep.GoodnessOfFit.CalibrationMode = "Empirical OLS (In Progress)"
	rep.GoodnessOfFit.SampleCount = len(cleanWithTokens)
	rep.GoodnessOfFit.DegreesOfFreedom = len(cleanWithTokens) - 2

	avgBurn := (sumDelta / float64(sumTokens)) * 1e6
	se := avgBurn * (1.0 / math.Sqrt(float64(len(cleanWithTokens))))

	rep.Economics.TokensPerOnePercent = int64(float64(sumTokens) / sumDelta)
	if sumListCost > 0 {
		costPerPct := sumListCost / sumDelta
		weekly := math.Round(costPerPct*10000) / 100
		rep.Economics.ListCostPerOnePercentUSD = math.Round(costPerPct*100) / 100
		rep.Economics.Implied100PctWeeklyAllowanceUSD = weekly
		rep.Economics.EffectiveDiscountMultiplier = weeklyAllowanceDiscount(weekly, rep.Economics.SubscriptionBasePriceUSD)
	}

	var hasModels bool
	type mAcc struct {
		tokens int64
		calls  int
	}
	mStats := make(map[string]*mAcc)

	for _, e := range cleanWithTokens {
		if len(e.Models) > 0 {
			hasModels = true
			for m, stats := range e.Models {
				mNorm := strings.TrimSuffix(m, "[200k]")
				mNorm = strings.TrimSuffix(mNorm, "[1m]")
				if mStats[mNorm] == nil {
					mStats[mNorm] = &mAcc{}
				}
				mStats[mNorm].tokens += stats.TotalTokens
				mStats[mNorm].calls += stats.Calls
			}
		}
	}

	if !hasModels {
		rep.BurnRates["muse-wonder-full-1.0-contributor"] = FeatureBurnRate{
			Feature:                      "muse-wonder-full-1.0-contributor",
			BurnRatePctPerMillion:        math.Round(avgBurn*10000) / 10000,
			StdError:                     math.Round(se*10000) / 10000,
			CILower:                      math.Round(math.Max(0.001, avgBurn-1.96*se)*10000) / 10000,
			CIUpper:                      math.Round((avgBurn+1.96*se)*10000) / 10000,
			TokensPerOnePercent:          int64(1e6 / avgBurn),
			TokensPerOnePercentErr:       int64((1e6 / (avgBurn * avgBurn)) * se),
			EquivalentListCostPerMillion: 15.00,
			Source:                       "measured",
		}
		ys := make([]float64, len(cleanWithTokens))
		preds := make([]float64, len(cleanWithTokens))
		for i, e := range cleanWithTokens {
			ys[i] = e.DeltaPercent
			if e.Tokens != nil {
				preds[i] = avgBurn * float64(e.Tokens.Total) / 1e6
			}
		}
		setCalibrationFitStats(rep, ys, preds, 1)
		return rep
	}

	type museModelSpec struct {
		name     string
		listCost float64
	}
	knownSpecs := []museModelSpec{
		{name: "muse-spark-1.3-contributor", listCost: 0.20},
		{name: "muse-wonder-1.0-contributor", listCost: 7.20},
		{name: "muse-wonder-full-1.0-contributor", listCost: 15.00},
	}
	var activeSpecs []museModelSpec
	specIdx := make(map[string]int)
	for _, spec := range knownSpecs {
		if acc := mStats[spec.name]; acc != nil && acc.tokens > 0 {
			specIdx[spec.name] = len(activeSpecs)
			activeSpecs = append(activeSpecs, spec)
		}
	}

	if len(activeSpecs) > 0 {
		var rows [][]float64
		var ys []float64
		for _, e := range cleanWithTokens {
			row := make([]float64, len(activeSpecs))
			hasActive := false
			for m, stats := range e.Models {
				mNorm := strings.TrimSuffix(m, "[200k]")
				mNorm = strings.TrimSuffix(mNorm, "[1m]")
				if idx, ok := specIdx[mNorm]; ok && stats.TotalTokens > 0 {
					row[idx] += float64(stats.TotalTokens) / 1e6
					hasActive = true
				}
			}
			if hasActive {
				rows = append(rows, row)
				ys = append(ys, e.DeltaPercent)
			}
		}
		if beta, inv, ok := solveNormalEquations(rows, ys); ok {
			allPositive := true
			for _, b := range beta {
				if b <= 0 {
					allPositive = false
					break
				}
			}
			if allPositive {
				df := len(rows) - len(activeSpecs)
				var sse float64
				if df > 0 {
					for i, row := range rows {
						pred := 0.0
						for j := range activeSpecs {
							pred += beta[j] * row[j]
						}
						r := ys[i] - pred
						sse += r * r
					}
				}
				for j, spec := range activeSpecs {
					bRate := beta[j]
					var bSE float64
					if df > 0 {
						if v := (sse / float64(df)) * inv[j][j]; v > 0 {
							bSE = math.Sqrt(v)
						}
					} else {
						bSE = bRate * (1.0 / math.Sqrt(float64(len(cleanWithTokens))))
					}
					rep.BurnRates[spec.name] = FeatureBurnRate{
						Feature:                      spec.name,
						BurnRatePctPerMillion:        math.Round(bRate*10000) / 10000,
						StdError:                     math.Round(bSE*10000) / 10000,
						CILower:                      math.Round(math.Max(0.0001, bRate-1.96*bSE)*10000) / 10000,
						CIUpper:                      math.Round((bRate+1.96*bSE)*10000) / 10000,
						TokensPerOnePercent:          int64(1e6 / bRate),
						TokensPerOnePercentErr:       int64((1e6 / (bRate * bRate)) * bSE),
						EquivalentListCostPerMillion: spec.listCost,
						Source:                       "measured",
					}
				}
			}
		}
	}

	sBR := rep.BurnRates["muse-spark-1.3-contributor"]
	wfBR := rep.BurnRates["muse-wonder-full-1.0-contributor"]
	w1BR := rep.BurnRates["muse-wonder-1.0-contributor"]

	if sBR.Source == "measured" && wfBR.Source == "measured" && sBR.BurnRatePctPerMillion > 0 && wfBR.BurnRatePctPerMillion > 0 {
		sBurn, wfBurn := sBR.BurnRatePctPerMillion, wfBR.BurnRatePctPerMillion
		sSE, wfSE := sBR.StdError, wfBR.StdError
		wfRatio := math.Round((wfBurn/sBurn)*10) / 10
		ratioSE := (wfBurn / sBurn) * math.Sqrt((wfSE/wfBurn)*(wfSE/wfBurn)+(sSE/sBurn)*(sSE/sBurn))
		for i := range rep.Multipliers {
			if rep.Multipliers[i].Name == "Wonder Full : Spark Contributor Ratio" {
				rep.Multipliers[i].Ratio = wfRatio
				rep.Multipliers[i].StdError = math.Round(ratioSE*10) / 10
				rep.Multipliers[i].CILower = math.Round(math.Max(0, wfRatio-1.96*ratioSE)*10) / 10
				rep.Multipliers[i].CIUpper = math.Round((wfRatio+1.96*ratioSE)*10) / 10
				rep.Multipliers[i].Source = "measured"
				rep.Multipliers[i].Interpretation = fmt.Sprintf("1 Wonder Full token burns ~%.1fx more quota than Spark Contributor, confirming deep subagent pairing savings.", wfRatio)
			}
		}
	}
	if sBR.Source == "measured" && w1BR.Source == "measured" && sBR.BurnRatePctPerMillion > 0 && w1BR.BurnRatePctPerMillion > 0 {
		sBurn, w1Burn := sBR.BurnRatePctPerMillion, w1BR.BurnRatePctPerMillion
		sSE, w1SE := sBR.StdError, w1BR.StdError
		w1Ratio := math.Round((w1Burn/sBurn)*10) / 10
		ratioSE := (w1Burn / sBurn) * math.Sqrt((w1SE/w1Burn)*(w1SE/w1Burn)+(sSE/sBurn)*(sSE/sBurn))
		rep.Multipliers = append([]SolvedMultiplier{
			{
				Name:           "Wonder 1.0 : Spark Contributor Ratio",
				Ratio:          w1Ratio,
				StdError:       math.Round(ratioSE*10) / 10,
				CILower:        math.Round(math.Max(0, w1Ratio-1.96*ratioSE)*10) / 10,
				CIUpper:        math.Round((w1Ratio+1.96*ratioSE)*10) / 10,
				Interpretation: fmt.Sprintf("1 Wonder 1.0 Architect token burns ~%.1fx more quota than Spark Contributor.", w1Ratio),
				Source:         "measured",
			},
		}, rep.Multipliers...)
	}

	ys := make([]float64, len(cleanWithTokens))
	preds := make([]float64, len(cleanWithTokens))
	for i, e := range cleanWithTokens {
		ys[i] = e.DeltaPercent
		for m, stats := range e.Models {
			mNorm := strings.TrimSuffix(m, "[200k]")
			mNorm = strings.TrimSuffix(mNorm, "[1m]")
			if br, ok := rep.BurnRates[mNorm]; ok && br.Source == "measured" {
				preds[i] += br.BurnRatePctPerMillion * float64(stats.TotalTokens) / 1e6
			}
		}
	}
	measuredModels := 0
	for _, br := range rep.BurnRates {
		if br.Source == "measured" {
			measuredModels++
		}
	}
	setCalibrationFitStats(rep, ys, preds, measuredModels)

	return rep
}

// setCalibrationFitStats computes R² and residual standard error from actual
// observations and predictions; it never supplies a fixed fit score when no
// regression was solved.
func setCalibrationFitStats(rep *PlanRegressionReport, ys, preds []float64, params int) {
	n := len(ys)
	if n == 0 || len(preds) != n {
		rep.GoodnessOfFit.R2 = 0
		rep.GoodnessOfFit.ResidualSE = 0
		rep.GoodnessOfFit.SampleCount = n
		rep.GoodnessOfFit.DegreesOfFreedom = 0
		return
	}
	var sse, sst, mean float64
	for _, y := range ys {
		mean += y
	}
	mean /= float64(n)
	for i := range ys {
		r := ys[i] - preds[i]
		sse += r * r
		d := ys[i] - mean
		sst += d * d
	}
	switch {
	case sst > 0:
		rep.GoodnessOfFit.R2 = 1 - sse/sst
	case sse <= 1e-12:
		rep.GoodnessOfFit.R2 = 1
	default:
		rep.GoodnessOfFit.R2 = 0
	}
	df := n - params
	if df < 0 {
		df = 0
	}
	rep.GoodnessOfFit.SampleCount = n
	rep.GoodnessOfFit.DegreesOfFreedom = df
	if df > 0 {
		rep.GoodnessOfFit.ResidualSE = math.Sqrt(sse / float64(df))
	} else {
		rep.GoodnessOfFit.ResidualSE = 0
	}
}

type codexFamily string

const (
	codexFamilyAstra codexFamily = "astra"
	codexFamilySol   codexFamily = "sol"
	codexFamilyLuna  codexFamily = "luna"
)

var codexFamilyOrder = []codexFamily{codexFamilyAstra, codexFamilySol, codexFamilyLuna}

// codexModelBaseName strips context-window suffixes such as "[1m]" so the
// same observed identity folds to one feature name.
func codexModelBaseName(model string) string {
	m := strings.TrimSpace(model)
	if i := strings.Index(m, "["); i > 0 {
		m = strings.TrimSpace(m[:i])
	}
	return m
}

// codexFamilyForModel maps current and legacy GPT-6 Codex model identities to
// the model family whose quota burn the regression solves. Unknown or future
// model families are not folded into a known coefficient.
func codexFamilyForModel(model string) (codexFamily, bool) {
	m := strings.ToLower(codexModelBaseName(model))
	if !strings.HasPrefix(m, "gpt-6") {
		return "", false
	}
	switch {
	case strings.HasSuffix(m, "-astra"):
		return codexFamilyAstra, true
	case strings.HasSuffix(m, "-sol"):
		return codexFamilySol, true
	case strings.HasSuffix(m, "-luna"):
		return codexFamilyLuna, true
	}
	return "", false
}

type codexAttribution struct {
	totalTokens int64
	totalCost   float64
	tokens      map[codexFamily]int64
	cost        map[codexFamily]float64
	names       map[codexFamily]map[string]struct{}
	nameTokens  map[string]int64
	nameCost    map[string]float64
	unsupported map[string]int64
}

func newCodexAttribution() *codexAttribution {
	return &codexAttribution{
		tokens:      make(map[codexFamily]int64),
		cost:        make(map[codexFamily]float64),
		names:       make(map[codexFamily]map[string]struct{}),
		nameTokens:  make(map[string]int64),
		nameCost:    make(map[string]float64),
		unsupported: make(map[string]int64),
	}
}

func (a *codexAttribution) addEdge(e *quota.EdgeRecord) {
	if e == nil {
		return
	}
	if len(e.Models) > 0 {
		for rawModel, stats := range e.Models {
			a.totalTokens += stats.TotalTokens
			a.totalCost += stats.ListCost
			name := codexModelBaseName(rawModel)
			family, ok := codexFamilyForModel(rawModel)
			if !ok {
				if stats.TotalTokens > 0 || stats.ListCost > 0 {
					a.unsupported[name] += stats.TotalTokens
				}
				continue
			}
			if a.names[family] == nil {
				a.names[family] = make(map[string]struct{})
			}
			a.names[family][name] = struct{}{}
			a.tokens[family] += stats.TotalTokens
			a.cost[family] += stats.ListCost
			a.nameTokens[name] += stats.TotalTokens
			a.nameCost[name] += stats.ListCost
		}
		return
	}
	if e.Tokens != nil {
		a.totalTokens += e.Tokens.Total
		a.totalCost += e.Tokens.ListCost
	}
}

func (a *codexAttribution) mergeNamesAndCost(other *codexAttribution) {
	for family := range other.tokens {
		for name := range other.names[family] {
			if a.names[family] == nil {
				a.names[family] = make(map[string]struct{})
			}
			a.names[family][name] = struct{}{}
		}
	}
	for name, tok := range other.nameTokens {
		a.nameTokens[name] += tok
	}
	for name, cost := range other.nameCost {
		a.nameCost[name] += cost
	}
}

func (a *codexAttribution) unsupportedNames() []string {
	names := make([]string, 0, len(a.unsupported))
	for name := range a.unsupported {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

type codexFitSample struct {
	astra float64 // million tokens
	sol   float64
	luna  float64
	y     float64 // delta percent
}

type codexFit struct {
	solved           bool
	params           map[codexFamily]float64
	se               map[codexFamily]float64
	r2               float64
	residualSE       float64
	df               int
	sampleCount      int
	fittedModelCount int
}

// invertSmallMatrix returns the inverse of a square matrix via Gauss-Jordan
// elimination with partial pivoting.
func invertSmallMatrix(m [][]float64) ([][]float64, bool) {
	n := len(m)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i], m[i])
		aug[i][n+i] = 1
	}
	for col := 0; col < n; col++ {
		pivot := col
		for row := col + 1; row < n; row++ {
			if math.Abs(aug[row][col]) > math.Abs(aug[pivot][col]) {
				pivot = row
			}
		}
		if math.Abs(aug[pivot][col]) < 1e-12 {
			return nil, false
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		p := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= p
		}
		for row := 0; row < n; row++ {
			if row == col {
				continue
			}
			factor := aug[row][col]
			if factor == 0 {
				continue
			}
			for j := 0; j < 2*n; j++ {
				aug[row][j] -= factor * aug[col][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, true
}

// solveNormalEquations solves X*beta=y through the normal equations and
// returns beta together with (X'X)^-1 for standard errors.
func solveNormalEquations(rows [][]float64, y []float64) ([]float64, [][]float64, bool) {
	if len(rows) == 0 || len(rows) != len(y) {
		return nil, nil, false
	}
	k := len(rows[0])
	if k == 0 {
		return nil, nil, false
	}
	xtx := make([][]float64, k)
	for i := range xtx {
		xtx[i] = make([]float64, k)
	}
	xty := make([]float64, k)
	for r, row := range rows {
		if len(row) != k {
			return nil, nil, false
		}
		for i := 0; i < k; i++ {
			xty[i] += row[i] * y[r]
			for j := 0; j < k; j++ {
				xtx[i][j] += row[i] * row[j]
			}
		}
	}
	inv, ok := invertSmallMatrix(xtx)
	if !ok {
		return nil, nil, false
	}
	beta := make([]float64, k)
	for i := 0; i < k; i++ {
		for j := 0; j < k; j++ {
			beta[i] += inv[i][j] * xty[j]
		}
	}
	return beta, inv, true
}

// fitCodexModels solves the current-era Codex burn rates from attributed
// calibrated single-step edges. Astra and Sol are solved together on
// Luna-free samples; Luna is then estimated from the residual of samples that
// report it. A fit is marked solved only when it has residual degrees of
// freedom and all solved coefficients are positive.
func fitCodexModels(samples []codexFitSample) codexFit {
	fit := codexFit{params: make(map[codexFamily]float64), se: make(map[codexFamily]float64), sampleCount: len(samples)}
	if len(samples) == 0 {
		return fit
	}

	var noLuna []codexFitSample
	hasAstra, hasSol := false, false
	for _, s := range samples {
		if s.luna > 0 {
			continue
		}
		if s.astra == 0 && s.sol == 0 {
			continue
		}
		noLuna = append(noLuna, s)
		if s.astra > 0 {
			hasAstra = true
		}
		if s.sol > 0 {
			hasSol = true
		}
	}

	var families []codexFamily
	if hasAstra {
		families = append(families, codexFamilyAstra)
	}
	if hasSol {
		families = append(families, codexFamilySol)
	}

	if len(families) > 0 {
		rows := make([][]float64, len(noLuna))
		ys := make([]float64, len(noLuna))
		for i, s := range noLuna {
			row := make([]float64, len(families))
			for j, fam := range families {
				switch fam {
				case codexFamilyAstra:
					row[j] = s.astra
				case codexFamilySol:
					row[j] = s.sol
				}
			}
			rows[i] = row
			ys[i] = s.y
		}
		if beta, inv, ok := solveNormalEquations(rows, ys); ok {
			positive := true
			for _, b := range beta {
				if b <= 0 {
					positive = false
					break
				}
			}
			if positive && len(noLuna) > len(families) {
				df := len(noLuna) - len(families)
				var sse float64
				for i, s := range noLuna {
					pred := 0.0
					for j := range families {
						pred += beta[j] * rows[i][j]
					}
					r := s.y - pred
					sse += r * r
				}
				s2 := sse / float64(df)
				for j, fam := range families {
					fit.params[fam] = beta[j]
					if v := s2 * inv[j][j]; v > 0 {
						fit.se[fam] = math.Sqrt(v)
					}
				}
				fit.solved = true
			}
		}
	}

	// Estimate Luna from the residual left by the Astra/Sol fit.
	if fit.solved {
		var ratios []float64
		for _, s := range samples {
			if s.luna <= 0 {
				continue
			}
			pred := fit.params[codexFamilyAstra]*s.astra + fit.params[codexFamilySol]*s.sol
			res := s.y - pred
			ratios = append(ratios, res/s.luna)
		}
		if len(ratios) > 0 {
			mean := 0.0
			for _, r := range ratios {
				mean += r
			}
			mean /= float64(len(ratios))
			if mean > 0 {
				fit.params[codexFamilyLuna] = mean
				if len(ratios) > 1 {
					var v float64
					for _, r := range ratios {
						d := r - mean
						v += d * d
					}
					fit.se[codexFamilyLuna] = math.Sqrt(v/float64(len(ratios)-1)) / math.Sqrt(float64(len(ratios)))
				}
			}
		}
	}

	// A Luna-only series still has a one-variable rate if enough samples exist.
	if !fit.solved {
		var lunaSamples []codexFitSample
		for _, s := range samples {
			if s.astra == 0 && s.sol == 0 && s.luna > 0 {
				lunaSamples = append(lunaSamples, s)
			}
		}
		if len(lunaSamples) > 1 {
			rows := make([][]float64, len(lunaSamples))
			ys := make([]float64, len(lunaSamples))
			for i, s := range lunaSamples {
				rows[i] = []float64{s.luna}
				ys[i] = s.y
			}
			if beta, inv, ok := solveNormalEquations(rows, ys); ok && beta[0] > 0 {
				var sse float64
				for i, s := range lunaSamples {
					r := s.y - beta[0]*rows[i][0]
					sse += r * r
				}
				df := len(lunaSamples) - 1
				if df > 0 {
					fit.params[codexFamilyLuna] = beta[0]
					if v := (sse / float64(df)) * inv[0][0]; v > 0 {
						fit.se[codexFamilyLuna] = math.Sqrt(v)
					}
					fit.solved = true
				}
			}
		}
	}

	if !fit.solved {
		fit.params = make(map[codexFamily]float64)
		fit.se = make(map[codexFamily]float64)
		return fit
	}

	fit.fittedModelCount = len(fit.params)
	fit.df = len(samples) - fit.fittedModelCount
	if fit.df < 1 {
		fit.solved = false
		fit.params = make(map[codexFamily]float64)
		fit.se = make(map[codexFamily]float64)
		fit.df = 0
		return fit
	}
	var sse, sst float64
	var meanY float64
	for _, s := range samples {
		meanY += s.y
	}
	meanY /= float64(len(samples))
	for _, s := range samples {
		pred := fit.params[codexFamilyAstra]*s.astra + fit.params[codexFamilySol]*s.sol + fit.params[codexFamilyLuna]*s.luna
		r := s.y - pred
		sse += r * r
		d := s.y - meanY
		sst += d * d
	}
	switch {
	case sst > 0:
		fit.r2 = 1 - sse/sst
	case sse <= 1e-12:
		fit.r2 = 1
	default:
		fit.r2 = 0
	}
	fit.residualSE = math.Sqrt(sse / float64(fit.df))
	return fit
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func runCodexRegression(edges []*quota.EdgeRecord) *PlanRegressionReport {
	var targetEdges []*quota.EdgeRecord
	for _, e := range edges {
		if e == nil || e.WindowSeries {
			continue
		}
		if e.Plan == "" || strings.EqualFold(e.Plan, "openai-codex") || strings.EqualFold(e.Plan, "codex") {
			targetEdges = append(targetEdges, e)
		}
	}

	allAttr := newCodexAttribution()
	fitAttr := newCodexAttribution()
	var clean []*quota.EdgeRecord
	var samples []codexFitSample

	for _, e := range targetEdges {
		if !isCalibratableBurnEdge(e) {
			continue
		}
		edgeAttr := newCodexAttribution()
		edgeAttr.addEdge(e)
		allAttr.totalTokens += edgeAttr.totalTokens
		allAttr.totalCost += edgeAttr.totalCost
		for name, tok := range edgeAttr.unsupported {
			allAttr.unsupported[name] += tok
		}
		if !quota.EdgeIsCalibratedStep(e) {
			continue
		}
		clean = append(clean, e)
		if len(e.Models) == 0 || len(edgeAttr.unsupported) > 0 {
			continue
		}
		s := codexFitSample{
			astra: float64(edgeAttr.tokens[codexFamilyAstra]) / 1e6,
			sol:   float64(edgeAttr.tokens[codexFamilySol]) / 1e6,
			luna:  float64(edgeAttr.tokens[codexFamilyLuna]) / 1e6,
			y:     e.DeltaPercent,
		}
		if s.astra == 0 && s.sol == 0 && s.luna == 0 {
			continue
		}
		samples = append(samples, s)
		fitAttr.mergeNamesAndCost(edgeAttr)
		for fam, tok := range edgeAttr.tokens {
			fitAttr.tokens[fam] += tok
			fitAttr.cost[fam] += edgeAttr.cost[fam]
		}
	}

	fit := fitCodexModels(samples)
	rep := &PlanRegressionReport{
		Plan:               "openai-codex",
		TotalEdgesAnalyzed: len(targetEdges),
		ActiveEdges:        len(clean),
		TotalTokens:        allAttr.totalTokens,
		TotalDeltaPercent:  0,
		BurnRates:          make(map[string]FeatureBurnRate),
	}
	for _, e := range targetEdges {
		if isCalibratableBurnEdge(e) {
			rep.TotalDeltaPercent += e.DeltaPercent
		}
	}

	unsupported := allAttr.unsupportedNames()
	switch {
	case fit.solved:
		rep.Status = "calibrated"
		rep.StatusLabel = fmt.Sprintf("Empirical OLS (Calibrated, n=%d)", fit.sampleCount)
		rep.GoodnessOfFit = GoodnessOfFit{
			R2:               fit.r2,
			ResidualSE:       fit.residualSE,
			SampleCount:      fit.sampleCount,
			DegreesOfFreedom: fit.df,
			CalibrationMode:  "Empirical OLS (Calibrated)",
		}
		rep.Note = "OLS regression solved across calibrated single-step edges with attributable current model identities."
	case allAttr.totalTokens > 0:
		rep.Status = "calibrating"
		rep.StatusLabel = "Calibrating (Insufficient Attributed Evidence)"
		rep.GoodnessOfFit = GoodnessOfFit{
			SampleCount:      fit.sampleCount,
			DegreesOfFreedom: 0,
			CalibrationMode:  "Not fitted (Insufficient Attributed Evidence)",
		}
		rep.Note = "Attributed tokens are present but insufficient to solve the regression; no burn rates or exchange ratios are reported."
	default:
		rep.Status = "prior_guess"
		rep.StatusLabel = "Uncalibrated (No Attributed Tokens)"
		rep.GoodnessOfFit = GoodnessOfFit{
			SampleCount:      fit.sampleCount,
			DegreesOfFreedom: 0,
			CalibrationMode:  "Not fitted (No Attributed Tokens)",
		}
		rep.Note = "No attributed tokens are available for calibrated single-step edges; no burn rates or exchange ratios are reported."
	}
	if len(unsupported) > 0 {
		rep.Note += " Ignored unsupported model identities: " + strings.Join(unsupported, ", ") + "."
	}

	if fit.solved {
		for _, fam := range codexFamilyOrder {
			rate, ok := fit.params[fam]
			if !ok || rate <= 0 {
				continue
			}
			se, hasSE := fit.se[fam]
			hasSE = hasSE && se > 0
			namesSet := fitAttr.names[fam]
			if len(namesSet) == 0 {
				continue
			}
			names := make([]string, 0, len(namesSet))
			for name := range namesSet {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				tokens := fitAttr.nameTokens[name]
				cost := fitAttr.nameCost[name]
				equivCost := 0.0
				if tokens > 0 && cost > 0 {
					equivCost = math.Round(cost/float64(tokens)*1e6*100) / 100
				}
				entry := FeatureBurnRate{
					Feature:                      name,
					BurnRatePctPerMillion:        round4(rate),
					TokensPerOnePercent:          int64(1e6 / rate),
					EquivalentListCostPerMillion: equivCost,
					Source:                       "measured",
				}
				if hasSE {
					entry.StdError = round4(se)
					entry.CILower = round4(math.Max(0, rate-1.96*se))
					entry.CIUpper = round4(rate + 1.96*se)
					entry.TokensPerOnePercentErr = int64((1e6 / (rate * rate)) * se)
				}
				rep.BurnRates[name] = entry
			}
		}

		addRatio := func(name string, num, den codexFamily, numLabel, denLabel string) {
			nRate, nOK := fit.params[num]
			dRate, dOK := fit.params[den]
			if !nOK || !dOK || nRate <= 0 || dRate <= 0 {
				return
			}
			nSE, nHasSE := fit.se[num]
			dSE, dHasSE := fit.se[den]
			ratio := nRate / dRate
			m := SolvedMultiplier{
				Name:   name,
				Ratio:  math.Round(ratio*100) / 100,
				Source: "measured",
			}
			if nHasSE && dHasSE && nSE > 0 && dSE > 0 {
				seRatio := ratio * math.Sqrt((nSE/nRate)*(nSE/nRate)+(dSE/dRate)*(dSE/dRate))
				m.StdError = math.Round(seRatio*100) / 100
				m.CILower = math.Round(math.Max(0, ratio-1.96*seRatio)*100) / 100
				m.CIUpper = math.Round((ratio+1.96*seRatio)*100) / 100
				m.Interpretation = fmt.Sprintf("1 %s token burns the same quota allowance as %.2f %s tokens (95%% CI: %.2f–%.2f).", numLabel, ratio, denLabel, math.Max(0, ratio-1.96*seRatio), ratio+1.96*seRatio)
			} else {
				m.Interpretation = fmt.Sprintf("1 %s token burns the same quota allowance as %.2f %s tokens (95%% CI unavailable).", numLabel, ratio, denLabel)
			}
			rep.Multipliers = append(rep.Multipliers, m)
		}
		addRatio("Astra : Sol Exchange Ratio", codexFamilyAstra, codexFamilySol, "Astra", "Sol")
		addRatio("Sol : Luna Exchange Ratio", codexFamilySol, codexFamilyLuna, "Sol", "Luna")
		addRatio("Astra : Luna Exchange Ratio", codexFamilyAstra, codexFamilyLuna, "Astra", "Luna")
	}

	fee := subscriptionMonthlyFeeUSD("openai-codex")
	rep.Economics = EconomicValuation{SubscriptionBasePriceUSD: fee}
	if rep.TotalDeltaPercent > 0 {
		costPerPct := allAttr.totalCost / rep.TotalDeltaPercent
		weekly := math.Round(costPerPct*10000) / 100
		rep.Economics.TokensPerOnePercent = int64(float64(allAttr.totalTokens) / rep.TotalDeltaPercent)
		rep.Economics.ListCostPerOnePercentUSD = math.Round(costPerPct*100) / 100
		rep.Economics.Implied100PctWeeklyAllowanceUSD = weekly
		rep.Economics.EffectiveDiscountMultiplier = weeklyAllowanceDiscount(weekly, fee)
	}
	return rep
}
