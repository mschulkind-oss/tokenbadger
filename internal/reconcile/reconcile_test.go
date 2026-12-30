package reconcile

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func i64(v int64) *int64     { return &v }
func f64(v float64) *float64 { return &v }

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestReconcile_CleanMatchEmitsZeroFindings(t *testing.T) {
	observed := []ObservedBucket{
		// Two records in the same (provider, UTC day, model) bucket, one with RFC3339 offset.
		{Provider: "openrouter", Day: "2026-12-06T22:30:00-05:00", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(500), ShadowCostUSD: f64(0.50)},
		{Provider: "openrouter", Day: "2026-12-07", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(510), ShadowCostUSD: f64(0.51)},
		// Exact boundary: 2% drift on both tokens and cost.
		{Provider: "bedrock", Day: "2026-12-07", Model: "anthropic.claude-sonnet-4", Tokens: i64(1020), ShadowCostUSD: f64(1.02)},
	}
	billed := []BilledBucket{
		{Provider: "openrouter", Day: "2026-12-07", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(1000), CostUSD: f64(1.00)},
		{Provider: "bedrock", Day: "2026-12-07", Model: "anthropic.claude-sonnet-4", Tokens: i64(1000), CostUSD: f64(1.00)},
	}

	res := Reconcile(observed, billed, []ProviderStatus{{Provider: "openrouter", Status: ProviderAvailable}}, Options{})
	if res.Threshold != DefaultThreshold {
		t.Fatalf("expected default threshold %.2f, got %v", DefaultThreshold, res.Threshold)
	}
	if res.BucketsChecked != 2 {
		t.Fatalf("expected 2 buckets checked, got %d", res.BucketsChecked)
	}
	if res.BucketsMatched != 2 {
		t.Fatalf("expected 2 buckets matched, got %d", res.BucketsMatched)
	}
	if len(res.Findings) != 0 {
		t.Fatalf("expected 0 findings on clean run, got %+v", res.Findings)
	}
}

func TestReconcile_ReasonClasses(t *testing.T) {
	tests := []struct {
		name           string
		observed       []ObservedBucket
		billed         []BilledBucket
		statuses       []ProviderStatus
		opts           Options
		wantReason     ReasonClass
		wantCount      int
		wantTokenDrift *int64
		wantCostDrift  *float64
		wantDriftRatio *float64
	}{
		{
			name: "price_mismatch when tokens match within threshold but cost drifts",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), ShadowCostUSD: f64(1.50)},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), CostUSD: f64(1.00)},
			},
			wantReason:     ReasonPriceMismatch,
			wantCount:      1,
			wantTokenDrift: i64(0),
			wantCostDrift:  f64(0.50),
			wantDriftRatio: f64(0.50),
		},
		{
			name: "missing_events when billed tokens exceed observed",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(800), ShadowCostUSD: f64(0.80)},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), CostUSD: f64(1.00)},
			},
			wantReason:     ReasonMissingEvents,
			wantCount:      1,
			wantTokenDrift: i64(-200),
			wantCostDrift:  f64(-0.20),
			wantDriftRatio: f64(-0.20),
		},
		{
			name:     "missing_events when observed bucket is completely absent",
			observed: nil,
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), CostUSD: f64(1.00)},
			},
			wantReason: ReasonMissingEvents,
			wantCount:  1,
		},
		{
			name: "double_count when observed tokens exceed billed beyond threshold",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1200), ShadowCostUSD: f64(1.20)},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), CostUSD: f64(1.00)},
			},
			wantReason:     ReasonDoubleCount,
			wantCount:      1,
			wantTokenDrift: i64(200),
			wantCostDrift:  f64(0.20),
			wantDriftRatio: f64(0.20),
		},
		{
			name: "double_count when billed bucket is completely absent",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(500), ShadowCostUSD: f64(0.50)},
			},
			billed:     nil,
			wantReason: ReasonDoubleCount,
			wantCount:  1,
		},
		{
			name: "no_provider_api emitted once per provider and suppresses per-bucket drift",
			observed: []ObservedBucket{
				{Provider: "kilo", Day: "2026-12-07", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(1000), ShadowCostUSD: f64(0.50)},
				{Provider: "kilo", Day: "2026-12-08", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(2000), ShadowCostUSD: f64(1.00)},
			},
			statuses: []ProviderStatus{
				{Provider: "kilo", Status: ProviderNoAPI, Detail: "no usage endpoint"},
				{Provider: "kilo", Status: ProviderNoAPI, Detail: "duplicate status"},
			},
			wantReason: ReasonNoProviderAPI,
			wantCount:  1,
		},
		{
			name: "provider_unreachable emitted once per provider and never silent zero",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), ShadowCostUSD: f64(1.00)},
			},
			statuses: []ProviderStatus{
				{Provider: "openrouter", Status: ProviderUnreachable, Detail: "http 503"},
			},
			wantReason: ReasonProviderUnreachable,
			wantCount:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := Reconcile(tc.observed, tc.billed, tc.statuses, tc.opts)
			if len(res.Findings) != tc.wantCount {
				t.Fatalf("expected %d findings, got %d: %+v", tc.wantCount, len(res.Findings), res.Findings)
			}
			f := res.Findings[0]
			if f.ReasonClass != tc.wantReason {
				t.Fatalf("expected reason %q, got %q", tc.wantReason, f.ReasonClass)
			}
			if tc.wantTokenDrift != nil {
				if f.TokenDrift == nil || *f.TokenDrift != *tc.wantTokenDrift {
					t.Fatalf("expected token_drift %d, got %v", *tc.wantTokenDrift, f.TokenDrift)
				}
			}
			if tc.wantCostDrift != nil {
				if f.CostDriftUSD == nil || !approxEqual(*f.CostDriftUSD, *tc.wantCostDrift) {
					t.Fatalf("expected cost_drift %v, got %v", *tc.wantCostDrift, f.CostDriftUSD)
				}
			}
			if tc.wantDriftRatio != nil {
				if f.DriftRatio == nil || !approxEqual(*f.DriftRatio, *tc.wantDriftRatio) {
					t.Fatalf("expected drift_ratio %v, got %v", *tc.wantDriftRatio, f.DriftRatio)
				}
			}
		})
	}
}

func TestReconcile_BucketMisalignment(t *testing.T) {
	observed := []ObservedBucket{
		{Provider: "openrouter", Day: "2026-12-06", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(1000), ShadowCostUSD: f64(1.00)},
		{Provider: "openrouter", Day: "2026-12-07", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(500), ShadowCostUSD: f64(0.50)},
	}
	billed := []BilledBucket{
		{Provider: "openrouter", Day: "2026-12-06", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(500), CostUSD: f64(0.50)},
		{Provider: "openrouter", Day: "2026-12-07", Model: "deepseek/deepseek-v4.1-flash", Tokens: i64(1000), CostUSD: f64(1.00)},
	}

	res := Reconcile(observed, billed, nil, Options{})
	if res.BucketsChecked != 2 || res.BucketsMatched != 0 {
		t.Fatalf("expected 2 checked / 0 matched, got %d / %d", res.BucketsChecked, res.BucketsMatched)
	}
	if len(res.Findings) != 2 {
		t.Fatalf("expected 2 bucket_misalignment findings, got %d: %+v", len(res.Findings), res.Findings)
	}
	for _, f := range res.Findings {
		if f.ReasonClass != ReasonBucketMisalignment {
			t.Fatalf("expected %q, got %q", ReasonBucketMisalignment, f.ReasonClass)
		}
	}
}

func TestReconcile_NullSafeDriftRatioAndZeroSafety(t *testing.T) {
	tests := []struct {
		name     string
		observed []ObservedBucket
		billed   []BilledBucket
		wantNil  bool
	}{
		{
			name: "billed_cost zero yields nil drift_ratio and JSON null",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "free-model", Tokens: i64(1000), ShadowCostUSD: f64(0.25)},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "free-model", Tokens: i64(1000), CostUSD: f64(0)},
			},
			wantNil: true,
		},
		{
			name: "billed_cost negative yields nil drift_ratio",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "credit-model", Tokens: i64(1000), ShadowCostUSD: f64(0.25)},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "credit-model", Tokens: i64(1000), CostUSD: f64(-0.10)},
			},
			wantNil: true,
		},
		{
			name: "missing shadow cost yields nil drift_ratio and nil cost_drift",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "unpriced-model", Tokens: i64(1000), ShadowCostUSD: nil},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "unpriced-model", Tokens: i64(1000), CostUSD: f64(0.50)},
			},
			wantNil: true,
		},
		{
			name: "billed_tokens zero with non-zero observed tokens does not panic",
			observed: []ObservedBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "zero-billed-tok", Tokens: i64(100), ShadowCostUSD: f64(0.10)},
			},
			billed: []BilledBucket{
				{Provider: "openrouter", Day: "2026-12-07", Model: "zero-billed-tok", Tokens: i64(0), CostUSD: f64(0)},
			},
			wantNil: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := Reconcile(tc.observed, tc.billed, nil, Options{})
			if len(res.Findings) != 1 {
				t.Fatalf("expected 1 finding, got %d", len(res.Findings))
			}
			f := res.Findings[0]
			if tc.wantNil && f.DriftRatio != nil {
				t.Fatalf("expected nil drift_ratio, got %v", *f.DriftRatio)
			}
			raw, err := json.Marshal(f)
			if err != nil {
				t.Fatalf("json marshal failed: %v", err)
			}
			if tc.wantNil && !strings.Contains(string(raw), `"drift_ratio":null`) {
				t.Fatalf("expected JSON null drift_ratio, got %s", string(raw))
			}
		})
	}
}

func TestReconcile_CustomThresholds(t *testing.T) {
	observed := []ObservedBucket{
		{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1030), ShadowCostUSD: f64(1.03)},
	}
	billed := []BilledBucket{
		{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1000), CostUSD: f64(1.00)},
	}

	// Default 0.02 rejects 3% drift.
	resDefault := Reconcile(observed, billed, nil, Options{})
	if len(resDefault.Findings) != 1 {
		t.Fatalf("expected 1 finding under default 0.02 threshold, got %d", len(resDefault.Findings))
	}

	// Custom 0.05 accepts 3% drift.
	resLoose := Reconcile(observed, billed, nil, Options{Threshold: 0.05})
	if len(resLoose.Findings) != 0 {
		t.Fatalf("expected 0 findings under 0.05 threshold, got %d", len(resLoose.Findings))
	}

	// Custom 0.01 rejects 1.5% drift.
	obsTight := []ObservedBucket{
		{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(1015), ShadowCostUSD: f64(1.015)},
	}
	resTight := Reconcile(obsTight, billed, nil, Options{Threshold: 0.01})
	if len(resTight.Findings) != 1 {
		t.Fatalf("expected 1 finding under 0.01 threshold, got %d", len(resTight.Findings))
	}
}

func TestReconcile_DeterministicSort(t *testing.T) {
	observed := []ObservedBucket{
		{Provider: "z-prov", Day: "2026-12-08", Model: "m2", Tokens: i64(200), ShadowCostUSD: f64(0.2)},
		{Provider: "a-prov", Day: "2026-12-08", Model: "m2", Tokens: i64(200), ShadowCostUSD: f64(0.2)},
		{Provider: "a-prov", Day: "2026-12-07", Model: "m2", Tokens: i64(200), ShadowCostUSD: f64(0.2)},
		{Provider: "a-prov", Day: "2026-12-07", Model: "m1", Tokens: i64(200), ShadowCostUSD: f64(0.2)},
	}

	res := Reconcile(observed, nil, nil, Options{})
	if len(res.Findings) != 4 {
		t.Fatalf("expected 4 findings, got %d", len(res.Findings))
	}
	wantOrder := []struct{ p, d, m string }{
		{"a-prov", "2026-12-07", "m1"},
		{"a-prov", "2026-12-07", "m2"},
		{"a-prov", "2026-12-08", "m2"},
		{"z-prov", "2026-12-08", "m2"},
	}
	for i, w := range wantOrder {
		f := res.Findings[i]
		if f.Provider != w.p || f.Day != w.d || f.Model != w.m {
			t.Fatalf("finding %d = (%s, %s, %s), want (%s, %s, %s)", i, f.Provider, f.Day, f.Model, w.p, w.d, w.m)
		}
	}
}

func TestReconcile_ProviderStatusCanonicalization(t *testing.T) {
	observed := []ObservedBucket{
		{Provider: "openrouter", Day: "2026-12-07", Model: "gpt-4.1", Tokens: i64(100), ShadowCostUSD: f64(0.1)},
		{Provider: "bedrock", Day: "2026-12-07", Model: "claude-opus-5-5", Tokens: i64(100), ShadowCostUSD: f64(0.2)},
	}
	statuses := []ProviderStatus{
		{Provider: "OpenRouter", Status: ProviderUnreachable, Detail: "timeout"},
		{Provider: "openrouter-200k", Status: ProviderUnreachable, Detail: "dup"},
		{Provider: "Bedrock", Status: ProviderNoAPI, Detail: "disabled"},
	}
	res := Reconcile(observed, nil, statuses, Options{})
	if len(res.Findings) != 2 {
		t.Fatalf("expected 2 deduplicated status findings (no bucket findings), got %d: %+v", len(res.Findings), res.Findings)
	}
	for _, f := range res.Findings {
		if f.ReasonClass != ReasonProviderUnreachable && f.ReasonClass != ReasonNoProviderAPI {
			t.Fatalf("unexpected non-status finding: %+v", f)
		}
	}
}

func TestReconcile_TokenOnlyAndCostOnlyBucketsMatch(t *testing.T) {
	t.Run("token-only match and mismatch", func(t *testing.T) {
		obs := []ObservedBucket{
			{Provider: "bedrock", Day: "2026-12-07", Model: "m1", Tokens: i64(1000), ShadowCostUSD: nil},
			{Provider: "bedrock", Day: "2026-12-07", Model: "m2", Tokens: i64(1000), ShadowCostUSD: nil},
		}
		bill := []BilledBucket{
			{Provider: "bedrock", Day: "2026-12-07", Model: "m1", Tokens: i64(1000), CostUSD: nil},
			{Provider: "bedrock", Day: "2026-12-07", Model: "m2", Tokens: i64(1500), CostUSD: nil},
		}
		res := Reconcile(obs, bill, nil, Options{})
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 finding (m2 token mismatch), got %d: %+v", len(res.Findings), res.Findings)
		}
		if res.Findings[0].Model != "m2" || res.Findings[0].ReasonClass != ReasonMissingEvents {
			t.Fatalf("unexpected finding: %+v", res.Findings[0])
		}
	})

	t.Run("cost-only match and mismatch", func(t *testing.T) {
		obs := []ObservedBucket{
			{Provider: "bedrock", Day: "2026-12-07", Model: "m1", Tokens: nil, ShadowCostUSD: f64(1.50)},
			{Provider: "bedrock", Day: "2026-12-07", Model: "m2", Tokens: nil, ShadowCostUSD: f64(1.50)},
		}
		bill := []BilledBucket{
			{Provider: "bedrock", Day: "2026-12-07", Model: "m1", Tokens: nil, CostUSD: f64(1.50)},
			{Provider: "bedrock", Day: "2026-12-07", Model: "m2", Tokens: nil, CostUSD: f64(2.50)},
		}
		res := Reconcile(obs, bill, nil, Options{})
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 finding (m2 cost mismatch), got %d: %+v", len(res.Findings), res.Findings)
		}
		if res.Findings[0].Model != "m2" || res.Findings[0].ReasonClass != ReasonPriceMismatch {
			t.Fatalf("unexpected finding: %+v", res.Findings[0])
		}
	})
}
