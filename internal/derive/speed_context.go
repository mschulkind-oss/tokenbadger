package derive

import (
	"math"
	"sort"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// speedContextBin assigns a prompt-token count to one of the printed
// SpeedContextBins constants.
func speedContextBin(prompt *float64) string {
	if prompt == nil || *prompt < 0 {
		return "unknown"
	}
	p := *prompt
	switch {
	case p < 10000:
		return "<10k"
	case p < 50000:
		return "10-50k"
	case p < 100000:
		return "50-100k"
	case p < 200000:
		return "100-200k"
	default:
		return "200k+"
	}
}

// ContextBinCell holds binned medians for one bin in one cohort cell.
// Cells below MinMedianN report counts with nil summaries.
type ContextBinCell struct {
	Bin             string   `json:"bin"`
	N               int      `json:"n"`
	CompletionMSP50 *float64 `json:"completion_ms_p50"`
	OutputPerSP50   *float64 `json:"output_tokens_per_s_p50"`
	InsufficientN   bool     `json:"insufficient_n"`
}

// ContextRegression is the OLS fit completion_ms ~ prompt + output +
// cached (+ reasoning on the tokstats grain) for one cohort cell.
// Coefficients render as ms per 1k prompt tokens ("prefill tax") and ms
// per output token (with implied marginal tok/s). Robust (HC0) standard
// errors report at n >= SpeedRegressionMinN; below that coefficients and
// R² report without SEs; below fit size the cell is insufficient_n.
type ContextRegression struct {
	ModelFamily        string   `json:"model_family"`
	RequestedProvider  string   `json:"requested_provider"`
	Grain              string   `json:"grain"`
	N                  int      `json:"n"`
	Status             string   `json:"status"`
	MSPer1KPromptTok   *float64 `json:"ms_per_1k_prompt_tok"`
	MSPer1KPromptTokSE *float64 `json:"ms_per_1k_prompt_tok_se"`
	MSPerOutputTok     *float64 `json:"ms_per_output_tok"`
	MSPerOutputTokSE   *float64 `json:"ms_per_output_tok_se"`
	MarginalTokS       *float64 `json:"marginal_output_tokens_per_s"`
	RSquared           *float64 `json:"r_squared"`
	SpearmanRho        *float64 `json:"spearman_prompt_completion_rho"`
	UsesReasoning      bool     `json:"uses_reasoning_regressor"`
}

// ContextCohort groups one model-family x requested-provider cell.
type ContextCohort struct {
	ModelFamily       string            `json:"model_family"`
	RequestedProvider string            `json:"requested_provider"`
	Grain             string            `json:"grain"`
	Bins              []ContextBinCell  `json:"bins"`
	Regression        ContextRegression `json:"regression"`
}

// ContextEffect is analysis B: binned medians plus OLS with robust SEs.
type ContextEffect struct {
	SchemaVersion int                  `json:"schema_version"`
	Status        string               `json:"status"` // ok | not_available_for_grain
	Reason        string               `json:"reason,omitempty"`
	Bins          []string             `json:"bins"`
	Coverage      []SpeedGrainCoverage `json:"coverage"`
	Cohorts       []ContextCohort      `json:"cohorts"`
	Caveats       []string             `json:"caveats"`
}

// BuildContextEffect computes analysis B over local.Result. Pure: no
// network, no disk. Grain=all yields per-grain cohorts, never pooled.
func BuildContextEffect(res local.Result, f Filter) (ContextEffect, error) {
	if err := f.ValidateSpeed(); err != nil {
		return ContextEffect{}, err
	}
	e := ContextEffect{SchemaVersion: PerformanceSchemaVersion, Status: "ok", Bins: SpeedContextBins,
		Coverage: []SpeedGrainCoverage{}, Cohorts: []ContextCohort{}, Caveats: []string{}}
	if f.SpeedGrain() == SpeedGrainUpstream {
		e.Status = "not_available_for_grain"
		e.Reason = "or-upstream timing needs the OpenRouter analytics fetch; no local rows exist at this boundary (see matrix section)"
		e.Caveats = append(e.Caveats, "or-upstream context effect is unavailable; no local rows exist at this boundary")
		return e, nil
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
		e.Coverage = append(e.Coverage, cov)
		keys := make([]string, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			e.Cohorts = append(e.Cohorts, contextCohort(groups[k], grain))
		}
		for _, c := range speedCaveats(grain) {
			if !seen[c] {
				seen[c] = true
				e.Caveats = append(e.Caveats, c)
			}
		}
	}
	return e, nil
}

func contextCohort(ss []speedSample, grain string) ContextCohort {
	c := ContextCohort{ModelFamily: pricing.ModelFamily(ss[0].model), RequestedProvider: ss[0].provider, Grain: grain}
	byBin := map[string][]speedSample{}
	for _, s := range ss {
		if s.invalid || s.completion == nil || *s.completion <= 0 || s.prompt == nil {
			continue
		}
		byBin[speedContextBin(s.prompt)] = append(byBin[speedContextBin(s.prompt)], s)
	}
	for _, b := range SpeedContextBins {
		cell := ContextBinCell{Bin: b, N: len(byBin[b])}
		if cell.N < MinMedianN {
			cell.InsufficientN = true
			c.Bins = append(c.Bins, cell)
			continue
		}
		ms, rate := []float64{}, []float64{}
		for _, s := range byBin[b] {
			ms = append(ms, *s.completion)
			if v := outputRate(s.output, s.completion); v != nil {
				rate = append(rate, *v)
			}
		}
		if len(ms) >= MinMedianN {
			cell.CompletionMSP50 = quantile(ms, 0.5)
		}
		if len(rate) >= MinMedianN {
			cell.OutputPerSP50 = quantile(rate, 0.5)
		}
		c.Bins = append(c.Bins, cell)
	}
	c.Regression = olsRegression(ss, grain)
	return c
}

// olsRegression fits completion_ms ~ prompt + output + cached (+ reasoning
// on the tokstats grain) with HC0 heteroscedasticity-robust standard
// errors. Rows missing any regressor are excluded from the fit.
func olsRegression(ss []speedSample, grain string) ContextRegression {
	useReasoning := grain == SpeedGrainTokstats
	r := ContextRegression{ModelFamily: pricing.ModelFamily(ss[0].model),
		RequestedProvider: ss[0].provider, Grain: grain, Status: "insufficient_n", UsesReasoning: useReasoning}
	rows := []olsRow{}
	prompts, completions := []float64{}, []float64{}
	for _, s := range ss {
		if s.invalid || s.completion == nil || *s.completion <= 0 || s.prompt == nil || s.output == nil || s.cache == nil {
			continue
		}
		cached := *s.cache * *s.prompt
		xs := []float64{*s.prompt, *s.output, cached}
		if useReasoning {
			if s.reasoning == nil {
				continue
			}
			xs = append(xs, *s.reasoning)
		}
		rows = append(rows, olsRow{y: *s.completion, x: xs})
		prompts = append(prompts, *s.prompt)
		completions = append(completions, *s.completion)
	}
	r.N = len(rows)
	if len(rows) > 1 {
		r.SpearmanRho = spearman(prompts, completions)
	}
	k := 3
	if useReasoning {
		k = 4
	}
	if len(rows) < k+1 {
		return r
	}
	beta, se, r2, ok := olsHC0(rows, k)
	if !ok {
		return r
	}
	pt := beta[1] * 1000
	r.MSPer1KPromptTok = &pt
	ot := beta[2]
	r.MSPerOutputTok = &ot
	if beta[2] > 0 {
		m := 1000 / beta[2]
		r.MarginalTokS = &m
	}
	r2v := r2
	r.RSquared = &r2v
	if len(rows) >= SpeedRegressionMinN {
		r.Status = "ok"
		pse := se[1] * 1000
		r.MSPer1KPromptTokSE = &pse
		ose := se[2]
		r.MSPerOutputTokSE = &ose
	} else {
		r.Status = "ok_no_ses"
	}
	return r
}

// olsRow is one regression observation: completion_ms with its regressors.
type olsRow struct {
	y float64
	x []float64
}

// olsHC0 solves (X'X)b = X'y by standardizing/centering regressors before
// Gaussian elimination with partial pivoting and returns coefficients, HC0
// robust standard errors, and R².
func olsHC0(rows []olsRow, k int) (beta, se []float64, r2 float64, ok bool) {
	n := len(rows)
	p := k + 1
	if n == 0 {
		return nil, nil, 0, false
	}

	means := make([]float64, k)
	for _, r := range rows {
		for j := 0; j < k; j++ {
			means[j] += r.x[j]
		}
	}
	for j := 0; j < k; j++ {
		means[j] /= float64(n)
	}
	scales := make([]float64, k)
	for _, r := range rows {
		for j := 0; j < k; j++ {
			d := r.x[j] - means[j]
			scales[j] += d * d
		}
	}
	for j := 0; j < k; j++ {
		scales[j] = math.Sqrt(scales[j])
		if scales[j] == 0 || math.IsNaN(scales[j]) || math.IsInf(scales[j], 0) {
			return nil, nil, 0, false
		}
	}

	ztz := make([][]float64, p)
	for i := range ztz {
		ztz[i] = make([]float64, p)
	}
	zty := make([]float64, p)
	zRows := make([][]float64, n)
	for ri, r := range rows {
		z := make([]float64, p)
		z[0] = 1
		for j := 0; j < k; j++ {
			z[j+1] = (r.x[j] - means[j]) / scales[j]
		}
		zRows[ri] = z
		for i := 0; i < p; i++ {
			zty[i] += z[i] * r.y
			for j := 0; j < p; j++ {
				ztz[i][j] += z[i] * z[j]
			}
		}
	}
	invZ, ok := invert(ztz)
	if !ok {
		return nil, nil, 0, false
	}
	gamma := make([]float64, p)
	for i := 0; i < p; i++ {
		for j := 0; j < p; j++ {
			gamma[i] += invZ[i][j] * zty[j]
		}
	}

	// Transform coefficients back from standardized coordinates: beta = T * gamma.
	beta = make([]float64, p)
	beta[0] = gamma[0]
	for j := 0; j < k; j++ {
		beta[j+1] = gamma[j+1] / scales[j]
		beta[0] -= beta[j+1] * means[j]
	}

	meatZ := make([][]float64, p)
	for i := range meatZ {
		meatZ[i] = make([]float64, p)
	}
	var sse, sum float64
	for ri, r := range rows {
		z := zRows[ri]
		var fit float64
		for i := 0; i < p; i++ {
			fit += gamma[i] * z[i]
		}
		e := r.y - fit
		sse += e * e
		sum += r.y
		for i := 0; i < p; i++ {
			for j := 0; j < p; j++ {
				meatZ[i][j] += e * e * z[i] * z[j]
			}
		}
	}
	mean := sum / float64(n)
	var sst float64
	for _, r := range rows {
		sst += (r.y - mean) * (r.y - mean)
	}
	if sst > 0 {
		r2 = 1 - sse/sst
	}

	// Compute cov_gamma = invZ * meatZ * invZ, then cov_beta = T * cov_gamma * T'.
	tmp := make([][]float64, p)
	for i := 0; i < p; i++ {
		tmp[i] = make([]float64, p)
		for j := 0; j < p; j++ {
			for a := 0; a < p; a++ {
				tmp[i][j] += invZ[i][a] * meatZ[a][j]
			}
		}
	}
	covGamma := make([][]float64, p)
	for i := 0; i < p; i++ {
		covGamma[i] = make([]float64, p)
		for j := 0; j < p; j++ {
			for b := 0; b < p; b++ {
				covGamma[i][j] += tmp[i][b] * invZ[b][j]
			}
		}
	}

	tMat := make([][]float64, p)
	for i := range tMat {
		tMat[i] = make([]float64, p)
	}
	tMat[0][0] = 1
	for j := 0; j < k; j++ {
		tMat[0][j+1] = -means[j] / scales[j]
		tMat[j+1][j+1] = 1 / scales[j]
	}

	se = make([]float64, p)
	for i := 0; i < p; i++ {
		var v float64
		for a := 0; a < p; a++ {
			if tMat[i][a] == 0 {
				continue
			}
			for b := 0; b < p; b++ {
				if tMat[i][b] == 0 {
					continue
				}
				v += tMat[i][a] * covGamma[a][b] * tMat[i][b]
			}
		}
		if v < 0 {
			v = 0
		}
		se[i] = math.Sqrt(v)
	}
	if math.IsNaN(r2) || math.IsInf(r2, 0) {
		return nil, nil, 0, false
	}
	for i := 0; i < p; i++ {
		if math.IsNaN(beta[i]) || math.IsInf(beta[i], 0) || math.IsNaN(se[i]) || math.IsInf(se[i], 0) {
			return nil, nil, 0, false
		}
	}
	return beta, se, r2, true
}

func invert(a [][]float64) ([][]float64, bool) {
	n := len(a)
	var maxNorm float64
	m := make([][]float64, n)
	for i := range m {
		m[i] = append(append([]float64(nil), a[i]...), make([]float64, n)...)
		m[i][n+i] = 1
		for j := 0; j < n; j++ {
			if v := math.Abs(a[i][j]); v > maxNorm {
				maxNorm = v
			}
		}
	}
	if maxNorm == 0 || math.IsNaN(maxNorm) || math.IsInf(maxNorm, 0) {
		return nil, false
	}
	tol := 1e-10 * maxNorm
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(m[r][col]) > math.Abs(m[piv][col]) {
				piv = r
			}
		}
		if math.Abs(m[piv][col]) < tol {
			return nil, false
		}
		m[col], m[piv] = m[piv], m[col]
		d := m[col][col]
		for j := 0; j < 2*n; j++ {
			m[col][j] /= d
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := m[r][col]
			for j := 0; j < 2*n; j++ {
				m[r][j] -= f * m[col][j]
			}
		}
	}
	out := make([][]float64, n)
	for i := range out {
		out[i] = append([]float64(nil), m[i][n:]...)
		for _, v := range out[i] {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, false
			}
		}
	}
	return out, true
}

// spearman returns the rank correlation of x and y with averaged tied
// ranks; nil when undefined (n < 2 or zero variance).
func spearman(x, y []float64) *float64 {
	n := len(x)
	if n != len(y) || n < 2 {
		return nil
	}
	rx, ry := ranks(x), ranks(y)
	var mx, my float64
	for i := range rx {
		mx += rx[i]
		my += ry[i]
	}
	mx /= float64(n)
	my /= float64(n)
	var num, dx, dy float64
	for i := range rx {
		num += (rx[i] - mx) * (ry[i] - my)
		dx += (rx[i] - mx) * (rx[i] - mx)
		dy += (ry[i] - my) * (ry[i] - my)
	}
	if dx <= 0 || dy <= 0 {
		return nil
	}
	v := num / math.Sqrt(dx*dy)
	return &v
}

func ranks(v []float64) []float64 {
	n := len(v)
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return v[idx[a]] < v[idx[b]] })
	r := make([]float64, n)
	for i := 0; i < n; {
		j := i
		for j+1 < n && v[idx[j+1]] == v[idx[i]] {
			j++
		}
		avg := float64(i+j)/2 + 1
		for k := i; k <= j; k++ {
			r[idx[k]] = avg
		}
		i = j + 1
	}
	return r
}
