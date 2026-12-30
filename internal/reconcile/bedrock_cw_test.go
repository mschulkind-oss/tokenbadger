package reconcile

import (
	"context"
	"slices"
	"testing"
	"time"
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

func TestAWSCLIOutputJSONAndCostExplorerPagination(t *testing.T) {
	orig := runAWSCLI
	defer func() { runAWSCLI = orig }()

	var calls [][]string
	runAWSCLI = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		hasOutputJSON := false
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--output" && args[i+1] == "json" {
				hasOutputJSON = true
				break
			}
		}
		if !hasOutputJSON {
			t.Fatalf("aws cli call missing --output json: %v", args)
		}
		if len(args) >= 2 && args[0] == "ce" && args[1] == "get-dimension-values" {
			if slices.Contains(args, "tok-dim-2") {
				return []byte(`{"DimensionValues":[{"Value":"Claude Opus 5.5 (Amazon Bedrock Edition)"}]}`), nil
			}
			return []byte(`{"DimensionValues":[{"Value":"Amazon Bedrock"}],"NextPageToken":"tok-dim-2"}`), nil
		}
		if len(args) >= 2 && args[0] == "ce" && args[1] == "get-cost-and-usage" {
			if slices.Contains(args, "tok-ce-2") {
				return []byte(`{"ResultsByTime":[{"TimePeriod":{"Start":"2026-12-07","End":"2026-12-08"},"Total":{"UnblendedCost":{"Amount":"2.50","Unit":"USD"}}}]}`), nil
			}
			return []byte(`{"ResultsByTime":[{"TimePeriod":{"Start":"2026-12-06","End":"2026-12-07"},"Total":{"UnblendedCost":{"Amount":"1.25","Unit":"USD"}}}],"NextPageToken":"tok-ce-2"}`), nil
		}
		if len(args) >= 2 && args[0] == "cloudwatch" && args[1] == "list-metrics" {
			return []byte(`{"Metrics":[{"Namespace":"AWS/Bedrock","MetricName":"Invocations","Dimensions":[{"Name":"ModelId","Value":"global.openai.gpt-6.2-sol"}]}]}`), nil
		}
		if len(args) >= 2 && args[0] == "cloudwatch" && args[1] == "get-metric-data" {
			return []byte(`{"MetricDataResults":[]}`), nil
		}
		t.Fatalf("unexpected aws cli args: %v", args)
		return nil, nil
	}

	buckets, err := FetchBedrockCostExplorer(context.Background(), "2026-12-06", "2026-12-08")
	if err != nil {
		t.Fatalf("FetchBedrockCostExplorer: %v", err)
	}
	if len(buckets) != 2 {
		t.Fatalf("expected 2 paginated buckets, got %d: %+v", len(buckets), buckets)
	}

	_, err = FetchBedrockCloudWatch(context.Background(), time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FetchBedrockCloudWatch: %v", err)
	}
	if len(calls) != 6 {
		t.Fatalf("expected 6 aws cli calls (2 dim + 2 ce + 2 cw), got %d", len(calls))
	}
}
