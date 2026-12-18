package reconcile

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// CloudWatchListMetricsResponse models `aws cloudwatch list-metrics` JSON output.
type CloudWatchListMetricsResponse struct {
	Metrics []struct {
		Namespace  string `json:"Namespace"`
		MetricName string `json:"MetricName"`
		Dimensions []struct {
			Name  string `json:"Name"`
			Value string `json:"Value"`
		} `json:"Dimensions"`
	} `json:"Metrics"`
}

// CloudWatchMetricDataResponse models `aws cloudwatch get-metric-data` JSON output.
type CloudWatchMetricDataResponse struct {
	MetricDataResults []CloudWatchMetricDataResult `json:"MetricDataResults"`
}

// CloudWatchMetricDataResult is one series returned by GetMetricData.
type CloudWatchMetricDataResult struct {
	ID         string    `json:"Id"`
	Label      string    `json:"Label"`
	Timestamps []string  `json:"Timestamps"`
	Values     []float64 `json:"Values"`
}

// CloudWatchMetricQuery is one entry in `--metric-data-queries`.
type CloudWatchMetricQuery struct {
	ID         string `json:"Id"`
	Label      string `json:"Label,omitempty"`
	ReturnData bool   `json:"ReturnData"`
	MetricStat struct {
		Metric struct {
			Namespace  string `json:"Namespace"`
			MetricName string `json:"MetricName"`
			Dimensions []struct {
				Name  string `json:"Name"`
				Value string `json:"Value"`
			} `json:"Dimensions"`
		} `json:"Metric"`
		Period int    `json:"Period"`
		Stat   string `json:"Stat"`
	} `json:"MetricStat"`
}

var bedrockCWMetricNames = []string{
	"Invocations",
	"InputTokenCount",
	"OutputTokenCount",
	"CacheReadInputTokenCount",
	"CacheWriteInputTokenCount",
}

// ParseBedrockCloudWatchModelIDs extracts sorted unique ModelId dimension values
// from an `aws cloudwatch list-metrics --namespace AWS/Bedrock` payload.
// Only single-dimension ModelId metrics are selected to avoid double-counting
// with multi-dimension (ProjectId + ModelId) series.
func ParseBedrockCloudWatchModelIDs(raw []byte) ([]string, error) {
	var resp CloudWatchListMetricsResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse bedrock cloudwatch list-metrics: %w", err)
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, m := range resp.Metrics {
		if len(m.Dimensions) != 1 || m.Dimensions[0].Name != "ModelId" {
			continue
		}
		v := strings.TrimSpace(m.Dimensions[0].Value)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out, nil
}

// ParseBedrockCloudWatchMetricDataJSON converts an `aws cloudwatch get-metric-data`
// JSON payload (where each result's Label is "<model>|<MetricName>") into daily
// BilledBucket rows for provider "bedrock" with Source "bedrock_cw".
func ParseBedrockCloudWatchMetricDataJSON(raw []byte) ([]BilledBucket, error) {
	var resp CloudWatchMetricDataResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse bedrock cloudwatch get-metric-data: %w", err)
	}
	return AggregateBedrockCloudWatchResults(resp.MetricDataResults), nil
}

// AggregateBedrockCloudWatchResults rolls GetMetricData series (Label "<model>|<MetricName>")
// into normalized daily BilledBucket rows.
func AggregateBedrockCloudWatchResults(results []CloudWatchMetricDataResult) []BilledBucket {
	type key struct {
		day   string
		model string
	}
	byKey := make(map[key]*BilledBucket)
	for _, r := range results {
		parts := strings.SplitN(r.Label, "|", 2)
		if len(parts) != 2 {
			continue
		}
		model := canonicalBedrockModel(parts[0])
		metricName := strings.TrimSpace(parts[1])
		if model == "" || metricName == "" {
			continue
		}
		n := len(r.Values)
		if len(r.Timestamps) < n {
			n = len(r.Timestamps)
		}
		for i := 0; i < n; i++ {
			v := int64(math.Round(r.Values[i]))
			if v <= 0 {
				continue
			}
			ts, err := time.Parse(time.RFC3339, r.Timestamps[i])
			if err != nil {
				if len(r.Timestamps[i]) >= 10 {
					ts, err = time.Parse("2006-01-02", r.Timestamps[i][:10])
				}
				if err != nil {
					continue
				}
			}
			day := ts.UTC().Format("2006-01-02")
			k := key{day: day, model: model}
			b := byKey[k]
			if b == nil {
				zero := int64(0)
				b = &BilledBucket{
					Day:      day,
					Provider: "bedrock",
					Model:    model,
					Tokens:   &zero,
				}
				byKey[k] = b
			}
			switch metricName {
			case "InputTokenCount", "CacheReadInputTokenCount", "CacheWriteInputTokenCount", "OutputTokenCount":
				*b.Tokens += v
			}
		}
	}
	out := make([]BilledBucket, 0, len(byKey))
	for _, b := range byKey {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Day != out[j].Day {
			return out[i].Day < out[j].Day
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// FetchBedrockCloudWatch invokes `aws cloudwatch list-metrics` and
// `aws cloudwatch get-metric-data` under namespace AWS/Bedrock (compatible with
// aws-broker) and returns daily BilledBucket rows for [startTime, endTime).
func FetchBedrockCloudWatch(ctx context.Context, startTime, endTime time.Time) ([]BilledBucket, error) {
	if !endTime.After(startTime) {
		return nil, fmt.Errorf("fetch bedrock cloudwatch: end time %s must be after start time %s", endTime.Format(time.RFC3339), startTime.Format(time.RFC3339))
	}
	listCmd := exec.CommandContext(ctx, "aws", "cloudwatch", "list-metrics",
		"--namespace", "AWS/Bedrock",
		"--metric-name", "Invocations",
	)
	listOut, err := listCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("aws cloudwatch list-metrics failed: %w", err)
	}
	models, err := ParseBedrockCloudWatchModelIDs(listOut)
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, nil
	}

	// Pick a 300s period for windows <= 3 days, 3600s for longer windows (CW limit).
	period := 300
	if endTime.Sub(startTime) > 72*time.Hour {
		period = 3600
	}

	queries := make([]CloudWatchMetricQuery, 0, len(models)*len(bedrockCWMetricNames))
	qidx := 0
	for _, model := range models {
		for _, mname := range bedrockCWMetricNames {
			var q CloudWatchMetricQuery
			q.ID = fmt.Sprintf("q%d", qidx)
			q.Label = model + "|" + mname
			q.ReturnData = true
			q.MetricStat.Metric.Namespace = "AWS/Bedrock"
			q.MetricStat.Metric.MetricName = mname
			q.MetricStat.Metric.Dimensions = []struct {
				Name  string `json:"Name"`
				Value string `json:"Value"`
			}{{Name: "ModelId", Value: model}}
			q.MetricStat.Period = period
			q.MetricStat.Stat = "Sum"
			queries = append(queries, q)
			qidx++
		}
	}

	startISO := startTime.UTC().Format(time.RFC3339)
	endISO := endTime.UTC().Format(time.RFC3339)
	var allResults []CloudWatchMetricDataResult
	const maxQueriesPerCall = 400
	for i := 0; i < len(queries); i += maxQueriesPerCall {
		end := i + maxQueriesPerCall
		if end > len(queries) {
			end = len(queries)
		}
		qJSON, merr := json.Marshal(queries[i:end])
		if merr != nil {
			return nil, fmt.Errorf("marshal cloudwatch metric queries: %w", merr)
		}
		cmd := exec.CommandContext(ctx, "aws", "cloudwatch", "get-metric-data",
			"--start-time", startISO,
			"--end-time", endISO,
			"--metric-data-queries", string(qJSON),
		)
		out, cerr := cmd.Output()
		if cerr != nil {
			return nil, fmt.Errorf("aws cloudwatch get-metric-data failed: %w", cerr)
		}
		var resp CloudWatchMetricDataResponse
		if uerr := json.Unmarshal(out, &resp); uerr != nil {
			return nil, fmt.Errorf("parse aws cloudwatch get-metric-data: %w", uerr)
		}
		allResults = append(allResults, resp.MetricDataResults...)
	}
	return AggregateBedrockCloudWatchResults(allResults), nil
}
