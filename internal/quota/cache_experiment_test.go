package quota

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

type fakeExperimentEnv struct {
	accountID   string
	windowID    string
	fraction    float64
	resetsAt    time.Time
	weights     [4]float64 // input, output, cache_read, cache_write
	modelServed string
	endpoint    string
	probeCount  int
	onProbe     func(idx int, req ProbeRequest, env *fakeExperimentEnv)
	onRead      func(readIdx int, env *fakeExperimentEnv)
	readCount   int
}

func (f *fakeExperimentEnv) ReadWindowState(_ context.Context, accountID string) (WindowState, error) {
	f.readCount++
	if f.onRead != nil {
		f.onRead(f.readCount, f)
	}
	return WindowState{
		AccountID:  accountID,
		WindowID:   f.windowID,
		Fraction:   f.fraction,
		ResetsAt:   f.resetsAt,
		ObservedAt: time.Unix(1700000000+int64(f.readCount), 0).UTC(),
	}, nil
}

func (f *fakeExperimentEnv) RunProbe(_ context.Context, req ProbeRequest) (ProbeResponse, error) {
	f.probeCount++
	var resp ProbeResponse
	resp.ModelRequested = req.Model
	resp.ModelServed = req.Model
	if f.modelServed != "" {
		resp.ModelServed = f.modelServed
	}
	resp.Endpoint = req.Endpoint
	if f.endpoint != "" {
		resp.Endpoint = f.endpoint
	}

	switch req.Arm {
	case ArmWarmRead:
		if req.Warmup {
			resp.InputTokens = 12
			resp.OutputTokens = req.MaxOutputTokens
			resp.CacheWriteTokens = req.PromptTokens
		} else {
			resp.InputTokens = 12
			resp.OutputTokens = req.MaxOutputTokens
			resp.CacheReadTokens = req.PromptTokens
		}
	case ArmColdWrite:
		resp.InputTokens = 12
		resp.OutputTokens = req.MaxOutputTokens
		resp.CacheWriteTokens = req.PromptTokens
	case ArmOutputControl:
		resp.InputTokens = 12
		resp.OutputTokens = req.MaxOutputTokens
		resp.CacheReadTokens = req.PromptTokens
	}

	delta := float64(resp.InputTokens)*f.weights[0] +
		float64(resp.OutputTokens)*f.weights[1] +
		float64(resp.CacheReadTokens)*f.weights[2] +
		float64(resp.CacheWriteTokens)*f.weights[3]
	f.fraction += delta
	if f.fraction > 1.0 {
		f.fraction = 1.0
	}

	if f.onProbe != nil {
		f.onProbe(f.probeCount, req, f)
	}
	return resp, nil
}

func TestCacheExperimentConfigValidation(t *testing.T) {
	if _, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{}, nil, nil); err == nil || !strings.Contains(err.Error(), "account") {
		t.Fatalf("expected missing account error, got %v", err)
	}

	cfg := ExperimentConfig{AccountID: "acct-1", MaxWindows: 2}
	if _, err := RunCacheQuotaExperiment(context.Background(), cfg, nil, nil); err == nil || !strings.Contains(err.Error(), "hard ceiling") {
		t.Fatalf("expected max_windows ceiling error, got %v", err)
	}

	cfg = ExperimentConfig{AccountID: "acct-1"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected validate error: %v", err)
	}
	if cfg.MaxRequests != DefaultExperimentMaxRequests {
		t.Fatalf("MaxRequests = %d, want %d", cfg.MaxRequests, DefaultExperimentMaxRequests)
	}
	if cfg.MaxWindows != HardCeilingExperimentMaxWindows {
		t.Fatalf("MaxWindows = %d, want %d", cfg.MaxWindows, HardCeilingExperimentMaxWindows)
	}
}

func TestCacheExperimentBranchADetection(t *testing.T) {
	// True weights: input=1e-6, output=5e-6, cache_read=1e-7, cache_write=1.25e-6
	env := &fakeExperimentEnv{
		accountID: "acct-isolated-a",
		windowID:  "win-1",
		weights:   [4]float64{1e-6, 5e-6, 1e-7, 1.25e-6},
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-isolated-a",
		Model:     "claude-sonnet-4-6",
		Endpoint:  "anthropic-direct",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.Status != ExperimentStatusCompleted {
		t.Fatalf("status = %q, want completed (abort=%q)", res.Status, res.AbortReason)
	}
	if res.RequestsExecuted != 15 {
		t.Fatalf("RequestsExecuted = %d, want 15", res.RequestsExecuted)
	}
	if res.Fit.State != "measured" {
		t.Fatalf("Fit.State = %q, want measured (%s)", res.Fit.State, res.Fit.UnmeasuredReason)
	}
	if res.Fit.Branch != "branch_a" {
		t.Fatalf("Fit.Branch = %q, want branch_a", res.Fit.Branch)
	}

	assertNear := func(name string, got *WeightEstimate, want float64) {
		t.Helper()
		if got == nil {
			t.Fatalf("%s is nil", name)
		}
		if math.Abs(got.Weight-want) > 1e-9 {
			t.Fatalf("%s = %g, want %g (se=%g)", name, got.Weight, want, got.StandardError)
		}
	}
	assertNear("a[input]", res.Fit.Input, 1e-6)
	assertNear("a[output]", res.Fit.Output, 5e-6)
	assertNear("a[cache_read]", res.Fit.CacheRead, 1e-7)
	assertNear("a[cache_write]", res.Fit.CacheWrite, 1.25e-6)
}

func TestCacheExperimentBranchBDetection(t *testing.T) {
	// Branch B: cache_read = 0, cache_write and output consume quota.
	env := &fakeExperimentEnv{
		accountID: "acct-isolated-b",
		windowID:  "win-2",
		weights:   [4]float64{1e-6, 5e-6, 0, 1.25e-6},
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-isolated-b",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.Status != ExperimentStatusCompleted {
		t.Fatalf("status = %q, want completed", res.Status)
	}
	if res.Fit.Branch != "branch_b" {
		t.Fatalf("Fit.Branch = %q, want branch_b", res.Fit.Branch)
	}
	if res.Fit.CacheRead == nil || math.Abs(res.Fit.CacheRead.Weight) > 1e-9 {
		t.Fatalf("a[cache_read] = %+v, want ~0", res.Fit.CacheRead)
	}
}

func TestCacheExperimentMaxRequestsCap(t *testing.T) {
	env := &fakeExperimentEnv{
		accountID: "acct-cap",
		windowID:  "win-cap",
		weights:   [4]float64{1e-6, 5e-6, 1e-7, 1.25e-6},
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID:   "acct-cap",
		PromptSizes: []int64{1000, 2000, 4000, 8000, 16000, 32000, 64000, 128000}, // 40 planned requests
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.RequestsExecuted != DefaultExperimentMaxRequests {
		t.Fatalf("RequestsExecuted = %d, want default cap %d", res.RequestsExecuted, DefaultExperimentMaxRequests)
	}
	if res.Status != ExperimentStatusAborted || res.AbortReason != "max_requests_cap_reached" {
		t.Fatalf("got status=%q reason=%q, want aborted/max_requests_cap_reached", res.Status, res.AbortReason)
	}
}

func TestCacheExperimentContaminationAbort(t *testing.T) {
	env := &fakeExperimentEnv{
		accountID: "acct-shared",
		windowID:  "win-shared",
		weights:   [4]float64{1e-6, 5e-6, 1e-7, 1.25e-6},
		onRead: func(readIdx int, e *fakeExperimentEnv) {
			// Inject outside traffic before the 3rd probe's before-read (readIdx == 5).
			if readIdx == 5 {
				e.fraction += 0.05
			}
		},
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-shared",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.Status != ExperimentStatusAborted {
		t.Fatalf("status = %q, want aborted", res.Status)
	}
	if res.AbortReason != "window_contamination_outside_traffic" {
		t.Fatalf("abort_reason = %q, want window_contamination_outside_traffic", res.AbortReason)
	}
	if res.RequestsExecuted != 2 {
		t.Fatalf("RequestsExecuted = %d, want 2 (aborted before 3rd probe)", res.RequestsExecuted)
	}
}

func TestCacheExperimentUnexpectedJumpAbort(t *testing.T) {
	env := &fakeExperimentEnv{
		accountID: "acct-jump",
		windowID:  "win-jump",
		weights:   [4]float64{1e-6, 5e-6, 1e-7, 1.25e-6},
		onProbe: func(idx int, _ ProbeRequest, e *fakeExperimentEnv) {
			if idx == 2 {
				e.fraction += 0.60 // > DefaultUnexpectedJumpThreshold (0.50)
			}
		},
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-jump",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.Status != ExperimentStatusAborted || res.AbortReason != "unexpected_quota_jump" {
		t.Fatalf("got status=%q reason=%q, want aborted/unexpected_quota_jump", res.Status, res.AbortReason)
	}
}

func TestCacheExperimentFullWindowBurnMarksFailed(t *testing.T) {
	env := &fakeExperimentEnv{
		accountID: "acct-burn",
		windowID:  "win-burn",
		fraction:  0.90,
		weights:   [4]float64{1e-6, 5e-6, 1e-7, 5e-5}, // 4000 * 5e-5 = 0.20 -> burns to 1.0 on probe 1
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-burn",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.Status != ExperimentStatusFailed {
		t.Fatalf("status = %q, want failed (never completed on full-window burn)", res.Status)
	}
	if res.AbortReason != "full_window_burn" {
		t.Fatalf("abort_reason = %q, want full_window_burn", res.AbortReason)
	}
	if res.RequestsExecuted != 1 {
		t.Fatalf("RequestsExecuted = %d, want 1", res.RequestsExecuted)
	}
}

func TestCacheExperimentCoarseQuantizationUnmeasured(t *testing.T) {
	env := &fakeExperimentEnv{
		accountID: "acct-coarse",
		windowID:  "win-coarse",
		weights:   [4]float64{0, 0, 0, 0}, // no movement in s
	}

	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-coarse",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if res.Status != ExperimentStatusCompleted {
		t.Fatalf("status = %q, want completed", res.Status)
	}
	if res.Fit.State != "unmeasured" || res.Fit.UnmeasuredReason != "no_window_state_movement" {
		t.Fatalf("got fit=%+v, want unmeasured/no_window_state_movement", res.Fit)
	}
}

func TestCacheExperimentDryRunAndConfounds(t *testing.T) {
	res, err := RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-dry",
		DryRun:    true,
	}, nil, nil)
	if err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if res.Status != ExperimentStatusDryRun || res.RequestsExecuted != 0 {
		t.Fatalf("unexpected dry run result: %+v", res)
	}

	env := &fakeExperimentEnv{
		accountID:   "acct-confound",
		windowID:    "win-confound",
		weights:     [4]float64{1e-6, 5e-6, 1e-7, 1.25e-6},
		modelServed: "glm-5.3-flash",
	}
	res, err = RunCacheQuotaExperiment(context.Background(), ExperimentConfig{
		AccountID: "acct-confound",
		Model:     "glm-4.6",
	}, env, env)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment failed: %v", err)
	}
	if len(res.Confounds) == 0 || !strings.Contains(res.Confounds[0], "model_routing_mismatch") {
		t.Fatalf("expected model_routing_mismatch confound, got %v", res.Confounds)
	}
}
