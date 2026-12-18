package reconcile

import (
	"testing"
)

func TestParseBedrockCloudWatchModelIDs(t *testing.T) {
	raw := []byte(`{
		"Metrics": [
			{"Namespace": "AWS/Bedrock", "MetricName": "Invocations", "Dimensions": [{"Name": "ModelId", "Value": "global.openai.gpt-6.2-sol"}]},
			{"Namespace": "AWS/Bedrock", "MetricName": "Invocations", "Dimensions": [{"Name": "ProjectId", "Value": "default"}, {"Name": "ModelId", "Value": "global.openai.gpt-6.2-sol"}]},
			{"Namespace": "AWS/Bedrock", "MetricName": "Invocations", "Dimensions": [{"Name": "ModelId", "Value": "global.amazon.ergo-1.0"}]},
			{"Namespace": "AWS/Bedrock", "MetricName": "Invocations", "Dimensions": []}
		]
	}`)
	models, err := ParseBedrockCloudWatchModelIDs(raw)
	if err != nil {
		t.Fatalf("ParseBedrockCloudWatchModelIDs: %v", err)
	}
	if len(models) != 2 || models[0] != "global.amazon.ergo-1.0" || models[1] != "global.openai.gpt-6.2-sol" {
		t.Fatalf("unexpected models: %#v", models)
	}
}

func TestParseBedrockCloudWatchMetricDataJSON(t *testing.T) {
	raw := []byte(`{
		"MetricDataResults": [
			{
				"Id": "q0",
				"Label": "global.openai.gpt-6.1-sol|Invocations",
				"Timestamps": ["2026-12-18T02:55:00Z", "2026-12-18T03:00:00Z"],
				"Values": [10, 5]
			},
			{
				"Id": "q1",
				"Label": "global.openai.gpt-6.1-sol|InputTokenCount",
				"Timestamps": ["2026-12-18T02:55:00Z"],
				"Values": [30]
			},
			{
				"Id": "q2",
				"Label": "global.openai.gpt-6.1-sol|CacheReadInputTokenCount",
				"Timestamps": ["2026-12-18T02:55:00Z"],
				"Values": [781316]
			},
			{
				"Id": "q3",
				"Label": "global.openai.gpt-6.1-sol|CacheWriteInputTokenCount",
				"Timestamps": ["2026-12-18T02:55:00Z"],
				"Values": [89682]
			},
			{
				"Id": "q4",
				"Label": "global.openai.gpt-6.1-sol|OutputTokenCount",
				"Timestamps": ["2026-12-18T02:55:00Z"],
				"Values": [7826]
			}
		]
	}`)
	buckets, err := ParseBedrockCloudWatchMetricDataJSON(raw)
	if err != nil {
		t.Fatalf("ParseBedrockCloudWatchMetricDataJSON: %v", err)
	}
	if len(buckets) != 1 {
		t.Fatalf("expected 1 bucket, got %d: %#v", len(buckets), buckets)
	}
	b := buckets[0]
	if b.Day != "2026-12-18" || b.Provider != "bedrock" || b.Model != "gpt-6.1-sol" {
		t.Fatalf("unexpected bucket identity: %#v", b)
	}
	wantTokens := int64(30 + 781316 + 89682 + 7826)
	if b.Tokens == nil || *b.Tokens != wantTokens {
		t.Fatalf("unexpected bucket tokens: got %v, want %d", b.Tokens, wantTokens)
	}
}
