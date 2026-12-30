package quota

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	// DefaultExperimentMaxRequests is the OQ-PM7 default spend cap.
	DefaultExperimentMaxRequests = 36
	// HardCeilingExperimentMaxWindows is the OQ-PM7 hard ceiling of 1 window.
	HardCeilingExperimentMaxWindows = 1
	// DefaultContaminationThreshold is the default fraction drift between
	// consecutive window reads that indicates outside traffic on the account.
	DefaultContaminationThreshold = 1e-6
	// DefaultUnexpectedJumpThreshold is the default single-probe delta fraction
	// that indicates an unexpected quota jump / re-weighting mid-experiment.
	DefaultUnexpectedJumpThreshold = 0.50
	// FullWindowBurnFraction marks a window as burned (failed/aborted).
	FullWindowBurnFraction = 0.999
)

// ArmKind identifies one arm of the §6.2 matched-pair experiment protocol.
type ArmKind string

const (
	ArmWarmRead      ArmKind = "warm_read"
	ArmColdWrite     ArmKind = "cold_write"
	ArmOutputControl ArmKind = "output_control"
)

// ExperimentStatus is the terminal state of a cache-quota experiment run.
type ExperimentStatus string

const (
	ExperimentStatusCompleted ExperimentStatus = "completed"
	ExperimentStatusAborted   ExperimentStatus = "aborted"
	ExperimentStatusFailed    ExperimentStatus = "failed"
	ExperimentStatusDryRun    ExperimentStatus = "dry_run"
)

// WindowState is one reading from a provider's per-request window-state channel.
type WindowState struct {
	AccountID    string    `json:"account_id"`
	WindowID     string    `json:"window_id,omitempty"`
	Fraction     float64   `json:"fraction"` // consumption fraction s in [0, 1]
	ResetsAt     time.Time `json:"resets_at,omitempty"`
	ObservedAt   time.Time `json:"observed_at"`
	Quantization float64   `json:"quantization,omitempty"`
}

// WindowStateReader reads the current window consumption fraction s for an account.
type WindowStateReader interface {
	ReadWindowState(ctx context.Context, accountID string) (WindowState, error)
}

// ProbeRequest describes one controlled probe request in the matched-pair protocol.
type ProbeRequest struct {
	AccountID       string  `json:"account_id"`
	SessionID       string  `json:"session_id"`
	Arm             ArmKind `json:"arm"`
	PromptTokens    int64   `json:"prompt_tokens"`
	MaxOutputTokens int64   `json:"max_output_tokens"`
	Model           string  `json:"model,omitempty"`
	Endpoint        string  `json:"endpoint,omitempty"`
	Warmup          bool    `json:"warmup,omitempty"`
}

// ProbeResponse reports the observed token counts and routing metadata for a probe.
type ProbeResponse struct {
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	ModelRequested   string `json:"model_requested,omitempty"`
	ModelServed      string `json:"model_served,omitempty"`
	Endpoint         string `json:"endpoint,omitempty"`
}

// ProbeRunner executes one controlled probe request.
type ProbeRunner interface {
	RunProbe(ctx context.Context, req ProbeRequest) (ProbeResponse, error)
}

// ExperimentConfig configures an opt-in cache-quota matched-pair experiment.
type ExperimentConfig struct {
	AccountID               string  `json:"account_id"`
	Model                   string  `json:"model,omitempty"`
	Endpoint                string  `json:"endpoint,omitempty"`
	PromptSizes             []int64 `json:"prompt_sizes,omitempty"`
	OutputSizes             []int64 `json:"output_sizes,omitempty"`
	BaseOutputTokens        int64   `json:"base_output_tokens,omitempty"`
	MaxRequests             int     `json:"max_requests"`
	MaxWindows              int     `json:"max_windows"`
	ContaminationThreshold  float64 `json:"contamination_threshold"`
	UnexpectedJumpThreshold float64 `json:"unexpected_jump_threshold"`
	DryRun                  bool    `json:"dry_run,omitempty"`
}

// Validate normalizes defaults and enforces OQ-PM7 spend bounds.
func (c *ExperimentConfig) Validate() error {
	c.AccountID = strings.TrimSpace(c.AccountID)
	if c.AccountID == "" {
		return errors.New("cache experiment: explicit target account is required")
	}
	if c.MaxRequests == 0 {
		c.MaxRequests = DefaultExperimentMaxRequests
	}
	if c.MaxRequests < 0 {
		return fmt.Errorf("cache experiment: max_requests must be > 0, got %d", c.MaxRequests)
	}
	if c.MaxWindows == 0 {
		c.MaxWindows = HardCeilingExperimentMaxWindows
	}
	if c.MaxWindows < 0 || c.MaxWindows > HardCeilingExperimentMaxWindows {
		return fmt.Errorf("cache experiment: max_windows hard ceiling is %d, got %d", HardCeilingExperimentMaxWindows, c.MaxWindows)
	}
	if len(c.PromptSizes) == 0 {
		c.PromptSizes = []int64{4000, 16000, 32000}
	}
	for _, p := range c.PromptSizes {
		if p <= 0 {
			return fmt.Errorf("cache experiment: prompt size must be > 0, got %d", p)
		}
	}
	if len(c.OutputSizes) == 0 {
		c.OutputSizes = []int64{64, 512}
	}
	for _, o := range c.OutputSizes {
		if o <= 0 {
			return fmt.Errorf("cache experiment: output size must be > 0, got %d", o)
		}
	}
	if c.BaseOutputTokens <= 0 {
		c.BaseOutputTokens = c.OutputSizes[0]
	}
	if c.ContaminationThreshold < 0 {
		return fmt.Errorf("cache experiment: contamination_threshold must be >= 0, got %v", c.ContaminationThreshold)
	}
	if c.ContaminationThreshold == 0 {
		c.ContaminationThreshold = DefaultContaminationThreshold
	}
	if c.UnexpectedJumpThreshold < 0 {
		return fmt.Errorf("cache experiment: unexpected_jump_threshold must be >= 0, got %v", c.UnexpectedJumpThreshold)
	}
	if c.UnexpectedJumpThreshold == 0 {
		c.UnexpectedJumpThreshold = DefaultUnexpectedJumpThreshold
	}
	return nil
}

// PlannedRequests returns the deterministic sequence of matched-pair probe requests.
func (c ExperimentConfig) PlannedRequests() []ProbeRequest {
	var plan []ProbeRequest
	for i, p := range c.PromptSizes {
		warmSession := fmt.Sprintf("exp-%s-warm-%d-%d", c.AccountID, p, i)
		coldSession := fmt.Sprintf("exp-%s-cold-%d-%d", c.AccountID, p, i)

		// Arm A warmup: primes cache in warmSession.
		plan = append(plan, ProbeRequest{
			AccountID:       c.AccountID,
			SessionID:       warmSession,
			Arm:             ArmWarmRead,
			PromptTokens:    p,
			MaxOutputTokens: c.BaseOutputTokens,
			Model:           c.Model,
			Endpoint:        c.Endpoint,
			Warmup:          true,
		})
		// Arm A warm read: cache_read ≈ P, cache_write ≈ 0.
		plan = append(plan, ProbeRequest{
			AccountID:       c.AccountID,
			SessionID:       warmSession,
			Arm:             ArmWarmRead,
			PromptTokens:    p,
			MaxOutputTokens: c.BaseOutputTokens,
			Model:           c.Model,
			Endpoint:        c.Endpoint,
		})
		// Arm B cold write: fresh session, cache_read ≈ 0, cache_write ≈ P.
		plan = append(plan, ProbeRequest{
			AccountID:       c.AccountID,
			SessionID:       coldSession,
			Arm:             ArmColdWrite,
			PromptTokens:    p,
			MaxOutputTokens: c.BaseOutputTokens,
			Model:           c.Model,
			Endpoint:        c.Endpoint,
		})
		// Arm C output control: same warm prefix, vary output length.
		for _, outTokens := range c.OutputSizes {
			plan = append(plan, ProbeRequest{
				AccountID:       c.AccountID,
				SessionID:       warmSession,
				Arm:             ArmOutputControl,
				PromptTokens:    p,
				MaxOutputTokens: outTokens,
				Model:           c.Model,
				Endpoint:        c.Endpoint,
			})
		}
	}
	return plan
}

// ProbeObservation records one executed probe with before/after window state.
type ProbeObservation struct {
	Index       int           `json:"index"`
	Request     ProbeRequest  `json:"request"`
	Response    ProbeResponse `json:"response"`
	BeforeState WindowState   `json:"before_state"`
	AfterState  WindowState   `json:"after_state"`
	DeltaS      float64       `json:"delta_s"`
}

// WeightEstimate is one fitted quota weight a[token_kind] with standard error.
type WeightEstimate struct {
	Weight        float64 `json:"weight"`
	StandardError float64 `json:"standard_error"`
}

// QuotaWeightsFit holds the fitted quota weights a[...] and fit diagnostics.
type QuotaWeightsFit struct {
	State            string          `json:"state"` // "measured" or "unmeasured"
	UnmeasuredReason string          `json:"unmeasured_reason,omitempty"`
	Branch           string          `json:"branch"` // "branch_a", "branch_b", or "unmeasured"
	Input            *WeightEstimate `json:"a_input,omitempty"`
	Output           *WeightEstimate `json:"a_output,omitempty"`
	CacheRead        *WeightEstimate `json:"a_cache_read,omitempty"`
	CacheWrite       *WeightEstimate `json:"a_cache_write,omitempty"`
	RMSE             float64         `json:"rmse,omitempty"`
	R2               float64         `json:"r2,omitempty"`
	DegreesOfFreedom int             `json:"degrees_of_freedom,omitempty"`
}

// ExperimentResult is the complete outcome of a cache-quota matched-pair experiment.
type ExperimentResult struct {
	AccountID        string             `json:"account_id"`
	Status           ExperimentStatus   `json:"status"`
	AbortReason      string             `json:"abort_reason,omitempty"`
	RequestsExecuted int                `json:"requests_executed"`
	RequestsPlanned  int                `json:"requests_planned"`
	MaxRequests      int                `json:"max_requests"`
	MaxWindows       int                `json:"max_windows"`
	WindowID         string             `json:"window_id,omitempty"`
	StartFraction    float64            `json:"start_fraction"`
	EndFraction      float64            `json:"end_fraction"`
	Observations     []ProbeObservation `json:"observations,omitempty"`
	Fit              QuotaWeightsFit    `json:"fit"`
	Confounds        []string           `json:"confounds,omitempty"`
}

// RunCacheQuotaExperiment executes the §6.2 matched-pair protocol against injectable
// WindowStateReader and ProbeRunner interfaces while enforcing OQ-PM7 spend bounds.
func RunCacheQuotaExperiment(
	ctx context.Context,
	cfg ExperimentConfig,
	reader WindowStateReader,
	runner ProbeRunner,
) (ExperimentResult, error) {
	if err := cfg.Validate(); err != nil {
		return ExperimentResult{}, err
	}

	plan := cfg.PlannedRequests()
	result := ExperimentResult{
		AccountID:       cfg.AccountID,
		RequestsPlanned: len(plan),
		MaxRequests:     cfg.MaxRequests,
		MaxWindows:      cfg.MaxWindows,
		Fit: QuotaWeightsFit{
			State:  "unmeasured",
			Branch: "unmeasured",
		},
	}

	if cfg.DryRun {
		result.Status = ExperimentStatusDryRun
		result.Fit.UnmeasuredReason = "dry_run"
		return result, nil
	}
	if reader == nil {
		return ExperimentResult{}, errors.New("cache experiment: WindowStateReader is required")
	}
	if runner == nil {
		return ExperimentResult{}, errors.New("cache experiment: ProbeRunner is required")
	}

	var (
		hasPrevState  bool
		prevState     WindowState
		seenConfounds = map[string]bool{}
	)
	addConfound := func(c string) {
		if c != "" && !seenConfounds[c] {
			seenConfounds[c] = true
			result.Confounds = append(result.Confounds, c)
		}
	}

	for i, req := range plan {
		if err := ctx.Err(); err != nil {
			result.Status = ExperimentStatusAborted
			result.AbortReason = fmt.Sprintf("context_cancelled: %v", err)
			break
		}
		if result.RequestsExecuted >= cfg.MaxRequests {
			result.Status = ExperimentStatusAborted
			result.AbortReason = "max_requests_cap_reached"
			break
		}

		before, err := reader.ReadWindowState(ctx, cfg.AccountID)
		if err != nil {
			result.Status = ExperimentStatusFailed
			result.AbortReason = fmt.Sprintf("read_before_state: %v", err)
			break
		}
		if err := validateWindowState(before); err != nil {
			result.Status = ExperimentStatusFailed
			result.AbortReason = fmt.Sprintf("invalid_before_state: %v", err)
			break
		}

		if i == 0 {
			result.WindowID = before.WindowID
			result.StartFraction = before.Fraction
			result.EndFraction = before.Fraction
		}

		if before.Fraction >= FullWindowBurnFraction {
			result.EndFraction = before.Fraction
			result.Status = ExperimentStatusFailed
			result.AbortReason = "full_window_burn"
			break
		}

		if hasPrevState {
			if reason := checkBetweenRequestContamination(prevState, before, cfg.ContaminationThreshold); reason != "" {
				result.EndFraction = before.Fraction
				result.Status = ExperimentStatusAborted
				result.AbortReason = reason
				break
			}
		}

		resp, err := runner.RunProbe(ctx, req)
		result.RequestsExecuted++
		if err != nil {
			result.Status = ExperimentStatusFailed
			result.AbortReason = fmt.Sprintf("probe_error: %v", err)
			break
		}

		if resp.ModelRequested != "" && resp.ModelServed != "" && resp.ModelRequested != resp.ModelServed {
			addConfound(fmt.Sprintf("model_routing_mismatch:%s->%s", resp.ModelRequested, resp.ModelServed))
		}
		if cfg.Endpoint != "" && resp.Endpoint != "" && cfg.Endpoint != resp.Endpoint {
			addConfound(fmt.Sprintf("endpoint_mismatch:%s->%s", cfg.Endpoint, resp.Endpoint))
		}

		after, err := reader.ReadWindowState(ctx, cfg.AccountID)
		if err != nil {
			result.Status = ExperimentStatusFailed
			result.AbortReason = fmt.Sprintf("read_after_state: %v", err)
			break
		}
		if err := validateWindowState(after); err != nil {
			result.Status = ExperimentStatusFailed
			result.AbortReason = fmt.Sprintf("invalid_after_state: %v", err)
			break
		}
		result.EndFraction = after.Fraction

		if reason := checkDuringRequestAnomaly(before, after, cfg.UnexpectedJumpThreshold); reason != "" {
			result.Status = ExperimentStatusAborted
			result.AbortReason = reason
			break
		}

		deltaS := after.Fraction - before.Fraction
		obs := ProbeObservation{
			Index:       i,
			Request:     req,
			Response:    resp,
			BeforeState: before,
			AfterState:  after,
			DeltaS:      deltaS,
		}
		result.Observations = append(result.Observations, obs)
		prevState = after
		hasPrevState = true

		if after.Fraction >= FullWindowBurnFraction {
			result.Status = ExperimentStatusFailed
			result.AbortReason = "full_window_burn"
			break
		}
	}

	if result.Status == "" {
		result.Status = ExperimentStatusCompleted
	}

	if result.Status == ExperimentStatusCompleted {
		result.Fit = fitQuotaWeights(result.Observations)
	} else {
		reason := result.AbortReason
		if reason == "" {
			reason = string(result.Status)
		}
		result.Fit = QuotaWeightsFit{
			State:            "unmeasured",
			Branch:           "unmeasured",
			UnmeasuredReason: reason,
		}
	}
	return result, nil
}

func validateWindowState(s WindowState) error {
	if math.IsNaN(s.Fraction) || math.IsInf(s.Fraction, 0) {
		return fmt.Errorf("non-finite fraction %v", s.Fraction)
	}
	if s.Fraction < 0 || s.Fraction > 1 {
		return fmt.Errorf("fraction %v out of [0,1]", s.Fraction)
	}
	return nil
}

func checkBetweenRequestContamination(prev, curr WindowState, threshold float64) string {
	if prev.WindowID != "" && curr.WindowID != "" && prev.WindowID != curr.WindowID {
		return "window_changed"
	}
	if !prev.ResetsAt.IsZero() && !curr.ResetsAt.IsZero() && !prev.ResetsAt.Equal(curr.ResetsAt) {
		return "window_reset"
	}
	if curr.Fraction < prev.Fraction-threshold {
		return "window_reset"
	}
	if curr.Fraction-prev.Fraction > threshold {
		return "window_contamination_outside_traffic"
	}
	return ""
}

func checkDuringRequestAnomaly(before, after WindowState, jumpThreshold float64) string {
	if before.WindowID != "" && after.WindowID != "" && before.WindowID != after.WindowID {
		return "window_changed"
	}
	if !before.ResetsAt.IsZero() && !after.ResetsAt.IsZero() && !before.ResetsAt.Equal(after.ResetsAt) {
		return "window_reset"
	}
	delta := after.Fraction - before.Fraction
	if delta < -1e-9 {
		return "window_reset"
	}
	if delta > jumpThreshold {
		return "unexpected_quota_jump"
	}
	return ""
}

// fitQuotaWeights fits Δs = a[input]*in + a[output]*out + a[cache_read]*cr + a[cache_write]*cw
// via ordinary least squares and computes standard errors for each parameter.
func fitQuotaWeights(obs []ProbeObservation) QuotaWeightsFit {
	const numParams = 4
	if len(obs) <= numParams {
		return QuotaWeightsFit{
			State:            "unmeasured",
			Branch:           "unmeasured",
			UnmeasuredReason: "insufficient_observations",
		}
	}

	var totalDelta float64
	for _, o := range obs {
		totalDelta += o.DeltaS
	}
	if totalDelta <= 1e-12 {
		return QuotaWeightsFit{
			State:            "unmeasured",
			Branch:           "unmeasured",
			UnmeasuredReason: "no_window_state_movement",
		}
	}

	n := len(obs)
	X := make([][numParams]float64, n)
	y := make([]float64, n)
	for i, o := range obs {
		X[i] = [numParams]float64{
			float64(o.Response.InputTokens),
			float64(o.Response.OutputTokens),
			float64(o.Response.CacheReadTokens),
			float64(o.Response.CacheWriteTokens),
		}
		y[i] = o.DeltaS
	}

	var xtx [numParams][numParams]float64
	var xty [numParams]float64
	for i := 0; i < n; i++ {
		for r := 0; r < numParams; r++ {
			xty[r] += X[i][r] * y[i]
			for c := 0; c < numParams; c++ {
				xtx[r][c] += X[i][r] * X[i][c]
			}
		}
	}

	inv, ok := invert4x4(xtx)
	if !ok {
		return QuotaWeightsFit{
			State:            "unmeasured",
			Branch:           "unmeasured",
			UnmeasuredReason: "underdetermined_design_matrix",
		}
	}

	var beta [numParams]float64
	for r := 0; r < numParams; r++ {
		for c := 0; c < numParams; c++ {
			beta[r] += inv[r][c] * xty[c]
		}
	}

	var rss, meanY float64
	for _, v := range y {
		meanY += v
	}
	meanY /= float64(n)

	var tss float64
	for i := 0; i < n; i++ {
		var pred float64
		for r := 0; r < numParams; r++ {
			pred += X[i][r] * beta[r]
		}
		res := y[i] - pred
		rss += res * res
		dy := y[i] - meanY
		tss += dy * dy
	}

	rmse := math.Sqrt(rss / float64(n))
	r2 := 0.0
	if tss > 0 {
		r2 = 1.0 - rss/tss
	}

	df := n - numParams
	var se [numParams]float64
	if df > 0 {
		sigma2 := rss / float64(df)
		for j := 0; j < numParams; j++ {
			v := sigma2 * inv[j][j]
			if v > 0 {
				se[j] = math.Sqrt(v)
			}
		}
	}

	branch := "branch_b"
	// Classify Branch A when a[cache_read] is positively and significantly > 0.
	if beta[2] > 1e-12 && beta[2] > 2*se[2] {
		branch = "branch_a"
	}

	return QuotaWeightsFit{
		State:            "measured",
		Branch:           branch,
		Input:            &WeightEstimate{Weight: beta[0], StandardError: se[0]},
		Output:           &WeightEstimate{Weight: beta[1], StandardError: se[1]},
		CacheRead:        &WeightEstimate{Weight: beta[2], StandardError: se[2]},
		CacheWrite:       &WeightEstimate{Weight: beta[3], StandardError: se[3]},
		RMSE:             rmse,
		R2:               r2,
		DegreesOfFreedom: df,
	}
}

func invert4x4(m [4][4]float64) ([4][4]float64, bool) {
	var aug [4][8]float64
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			aug[i][j] = m[i][j]
		}
		aug[i][4+i] = 1
	}

	for col := 0; col < 4; col++ {
		pivot := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < 4; row++ {
			if v := math.Abs(aug[row][col]); v > maxVal {
				maxVal = v
				pivot = row
			}
		}
		if maxVal < 1e-18 {
			return [4][4]float64{}, false
		}
		if pivot != col {
			aug[col], aug[pivot] = aug[pivot], aug[col]
		}
		div := aug[col][col]
		for j := 0; j < 8; j++ {
			aug[col][j] /= div
		}
		for row := 0; row < 4; row++ {
			if row == col {
				continue
			}
			factor := aug[row][col]
			for j := 0; j < 8; j++ {
				aug[row][j] -= factor * aug[col][j]
			}
		}
	}

	var inv [4][4]float64
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			inv[i][j] = aug[i][4+j]
		}
	}
	return inv, true
}
