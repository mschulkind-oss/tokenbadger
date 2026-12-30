package reconcile

import (
	"testing"
)

func TestReconcileThreeStreamsUTCDayTokenDriftAndEpsilon(t *testing.T) {
	i100 := int64(100)
	i1000 := int64(1000)
	c1 := 1.00
	c098 := 0.98

	// 1. RFC3339 timestamp should normalize to UTC YYYY-MM-DD and join with YYYY-MM-DD.
	// 2. Float boundary: 1.0 vs 0.98 with 0.02 threshold (diff is 0.020000000000000018).
	res := ReconcileThreeStreams(
		[]ObservedBucket{{Provider: "openai", Day: "2026-09-20T23:30:00-02:00", Model: "gpt-5", Tokens: &i100, ShadowCostUSD: &c1}},
		[]ObservedBucket{{Provider: "openai", Day: "2026-09-21", Model: "gpt-5", Tokens: &i100, ShadowCostUSD: &c098}},
		[]BilledBucket{{Provider: "openai", Day: "2026-09-21", Model: "gpt-5", Tokens: &i100, CostUSD: &c1}},
		Options{Threshold: 0.02},
	)
	if len(res.Buckets) != 1 || res.Buckets[0].Class != ClassAligned {
		t.Fatalf("expected 1 aligned bucket across UTC day normalization and epsilon boundary, got %+v", res.Buckets)
	}

	// 3. Cost-only agreement must not hide 10x token drift when both sides have tokens.
	resDrift := ReconcileThreeStreams(
		[]ObservedBucket{{Provider: "openai", Day: "2026-09-21", Model: "gpt-5", Tokens: &i100, ShadowCostUSD: &c1}},
		[]ObservedBucket{{Provider: "openai", Day: "2026-09-21", Model: "gpt-5", Tokens: &i100, ShadowCostUSD: &c1}},
		[]BilledBucket{{Provider: "openai", Day: "2026-09-21", Model: "gpt-5", Tokens: &i1000, CostUSD: &c1}},
		Options{Threshold: 0.02},
	)
	if len(resDrift.Buckets) != 1 || resDrift.Buckets[0].Class == ClassAligned {
		t.Fatalf("expected token drift with matching cost NOT to be ClassAligned, got %+v", resDrift.Buckets)
	}
}

func TestAggregateBedrockCloudWatchIgnoresInvocationsOnlyDay(t *testing.T) {
	got := AggregateBedrockCloudWatchResults([]CloudWatchMetricDataResult{
		{
			Label:      "global.openai.gpt-6.1-sol|Invocations",
			Timestamps: []string{"2026-12-18T02:55:00Z"},
			Values:     []float64{5},
		},
	})
	if len(got) != 0 {
		t.Fatalf("expected no zero-token bucket for Invocations-only day, got %+v", got)
	}
	for _, m := range bedrockCWMetricNames {
		if m == "Invocations" {
			t.Fatalf("expected Invocations to be removed from bedrockCWMetricNames")
		}
	}
}
