package reconcile

import (
	"testing"
)

func TestParseBedrockCostExplorerJSON_GroupedUsageTypes(t *testing.T) {
	raw := []byte(`{
		"ResultsByTime": [
			{
				"TimePeriod": {"Start": "2026-12-15", "End": "2026-12-16"},
				"Groups": [
					{
						"Keys": ["USE1-ClaudeSonnet5-5-input-tokens"],
						"Metrics": {
							"UnblendedCost": {"Amount": "1.20", "Unit": "USD"},
							"UsageQuantity": {"Amount": "400000", "Unit": "Count"}
						}
					},
					{
						"Keys": ["Global-ClaudeSonnet5-5-output-tokens-1K"],
						"Metrics": {
							"UnblendedCost": {"Amount": "0.75", "Unit": "USD"},
							"UsageQuantity": {"Amount": "50", "Unit": "1K"}
						}
					},
					{
						"Keys": ["Amazon Bedrock"],
						"Metrics": {
							"UnblendedCost": {"Amount": "0.10", "Unit": "USD"}
						}
					}
				]
			}
		]
	}`)

	buckets, err := ParseBedrockCostExplorerJSON(raw)
	if err != nil {
		t.Fatalf("ParseBedrockCostExplorerJSON: %v", err)
	}
	if len(buckets) != 2 {
		t.Fatalf("len(buckets) = %d, want 2: %+v", len(buckets), buckets)
	}
	if buckets[0].Model != "*" || buckets[0].CostUSD == nil || *buckets[0].CostUSD != 0.10 {
		t.Fatalf("bucket[0] = %+v, want model=* cost=0.10", buckets[0])
	}
	if buckets[1].Model != "claudesonnet5-5" || buckets[1].CostUSD == nil || *buckets[1].CostUSD != 1.95 {
		t.Fatalf("bucket[1] = %+v, want model=claudesonnet5-5 cost=1.95", buckets[1])
	}
	if buckets[1].Tokens == nil || *buckets[1].Tokens != 450000 {
		t.Fatalf("bucket[1].Tokens = %v, want 450000", buckets[1].Tokens)
	}
}

func TestParseBedrockCostExplorerJSON_UngroupedTotal(t *testing.T) {
	raw := []byte(`{
		"ResultsByTime": [
			{
				"TimePeriod": {"Start": "2026-12-15", "End": "2026-12-16"},
				"Total": {
					"UnblendedCost": {"Amount": "42.50", "Unit": "USD"}
				}
			}
		]
	}`)
	buckets, err := ParseBedrockCostExplorerJSON(raw)
	if err != nil {
		t.Fatalf("ParseBedrockCostExplorerJSON: %v", err)
	}
	if len(buckets) != 1 || buckets[0].Model != "*" || *buckets[0].CostUSD != 42.50 {
		t.Fatalf("buckets = %+v, want 1 day-total bucket of 42.50", buckets)
	}
}

func TestReconcileThreeStreams_Classifications(t *testing.T) {
	sessions := []ObservedBucket{
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-aligned", Tokens: i64(10000), ShadowCostUSD: f64(10.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-blindspot", Tokens: i64(10000), ShadowCostUSD: f64(10.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-unlogged", Tokens: i64(2000), ShadowCostUSD: f64(2.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-price", Tokens: i64(10000), ShadowCostUSD: f64(10.00)},
		// 2-stream Copilot cases (no billing)
		{Provider: "github-copilot", Day: "2026-12-15", Model: "gemini-4-neon", Tokens: i64(50000), ShadowCostUSD: f64(5.00)},
		{Provider: "github-copilot", Day: "2026-12-15", Model: "only-session", Tokens: i64(1000), ShadowCostUSD: f64(0.50)},
	}
	wire := []ObservedBucket{
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-aligned", Tokens: i64(10050), ShadowCostUSD: f64(10.05)},
		// m-blindspot missing from wire
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-unlogged", Tokens: i64(10000), ShadowCostUSD: f64(10.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-price", Tokens: i64(10000), ShadowCostUSD: f64(10.00)},
		// 2-stream Copilot cases
		{Provider: "github-copilot", Day: "2026-12-15", Model: "gemini-4-neon", Tokens: i64(50100), ShadowCostUSD: f64(5.01)},
		{Provider: "github-copilot", Day: "2026-12-15", Model: "only-wire", Tokens: i64(2000), ShadowCostUSD: f64(0.20)},
	}
	billed := []BilledBucket{
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-aligned", Tokens: i64(10000), CostUSD: f64(10.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-blindspot", Tokens: i64(10000), CostUSD: f64(10.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-unlogged", Tokens: i64(10000), CostUSD: f64(10.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m-price", Tokens: i64(10000), CostUSD: f64(12.50)},
	}

	res := ReconcileThreeStreams(sessions, wire, billed, Options{Threshold: 0.02})
	got := make(map[string]ThreeStreamClass, len(res.Buckets))
	for _, b := range res.Buckets {
		got[b.Provider+"/"+b.Model] = b.Class
	}

	want := map[string]ThreeStreamClass{
		"bedrock/m-aligned":            ClassAligned,
		"bedrock/m-blindspot":          ClassEBPFBlindSpot,
		"bedrock/m-unlogged":           ClassUnloggedCaller,
		"bedrock/m-price":              ClassPricingOrLagDrift,
		"github-copilot/gemini-4-neon": ClassTwoStreamAligned,
		"github-copilot/only-session":  ClassWireCaptureGap,
		"github-copilot/only-wire":     ClassUnloggedWireOnly,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: got %q, want %q", k, got[k], w)
		}
	}
}

func TestReconcileThreeStreams_DayLevelBillingRollup(t *testing.T) {
	sessions := []ObservedBucket{
		{Provider: "bedrock", Day: "2026-12-15", Model: "m1", ShadowCostUSD: f64(12.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m2", ShadowCostUSD: f64(8.00)},
	}
	wire := []ObservedBucket{
		{Provider: "bedrock", Day: "2026-12-15", Model: "m1", ShadowCostUSD: f64(12.00)},
		{Provider: "bedrock", Day: "2026-12-15", Model: "m2", ShadowCostUSD: f64(7.90)},
	}
	billed := []BilledBucket{
		{Provider: "bedrock", Day: "2026-12-15", Model: "*", CostUSD: f64(20.00)},
	}

	res := ReconcileThreeStreams(sessions, wire, billed, Options{Threshold: 0.02})
	if len(res.Buckets) != 1 {
		t.Fatalf("len(Buckets) = %d, want 1 day-rolled bucket", len(res.Buckets))
	}
	if res.Buckets[0].Class != ClassAligned {
		t.Fatalf("Class = %q, want %q (%+v)", res.Buckets[0].Class, ClassAligned, res.Buckets[0])
	}
}

func TestReconcileThreeStreams_OpenRouterProviderAndModelNormalization(t *testing.T) {
	sessions := []ObservedBucket{
		{Provider: "openrouter-200k", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-1214:floor@300k", Tokens: i64(10000), ShadowCostUSD: f64(5.00)},
		{Provider: "openrouter", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-1214:morph-fp8", Tokens: i64(10000), ShadowCostUSD: f64(5.00)},
		{Provider: "openrouter", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-1017:floor", Tokens: i64(4000), ShadowCostUSD: f64(2.00)},
	}
	wire := []ObservedBucket{
		{Provider: "openrouter", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-1214", Tokens: i64(20000), ShadowCostUSD: f64(10.00)},
		{Provider: "openrouter", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-1017", Tokens: i64(4000), ShadowCostUSD: f64(2.00)},
	}
	billed := []BilledBucket{
		{Provider: "openrouter", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-20261214", Tokens: i64(20000), CostUSD: f64(10.00)},
		{Provider: "openrouter", Day: "2026-12-15", Model: "deepseek/deepseek-v4.1-flash-20261017", Tokens: i64(4000), CostUSD: f64(2.00)},
	}

	res := ReconcileThreeStreams(sessions, wire, billed, Options{Threshold: 0.02})
	if res.Summary.TotalBuckets != 2 {
		t.Fatalf("TotalBuckets = %d, want 2: %+v", res.Summary.TotalBuckets, res.Buckets)
	}
	for _, b := range res.Buckets {
		if b.Class != ClassAligned {
			t.Errorf("bucket %s/%s/%s: Class = %q, want %q (%+v)", b.Provider, b.Day, b.Model, b.Class, ClassAligned, b)
		}
	}
}
