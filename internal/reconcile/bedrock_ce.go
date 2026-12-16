package reconcile

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// CostExplorerResponse models the subset of AWS Cost Explorer
// `aws ce get-cost-and-usage --output json` fields needed for Bedrock billing reconciliation.
type CostExplorerResponse struct {
	ResultsByTime []CostExplorerPeriod `json:"ResultsByTime"`
}

// CostExplorerPeriod is one daily bucket from AWS Cost Explorer.
type CostExplorerPeriod struct {
	TimePeriod struct {
		Start string `json:"Start"`
		End   string `json:"End"`
	} `json:"TimePeriod"`
	Total  map[string]CostExplorerMetric `json:"Total"`
	Groups []CostExplorerGroup           `json:"Groups"`
}

// CostExplorerGroup is one dimension group (e.g., USAGE_TYPE) within a day.
type CostExplorerGroup struct {
	Keys    []string                      `json:"Keys"`
	Metrics map[string]CostExplorerMetric `json:"Metrics"`
}

// CostExplorerMetric is an AWS Cost Explorer amount + unit pair.
type CostExplorerMetric struct {
	Amount string `json:"Amount"`
	Unit   string `json:"Unit"`
}

// ParseBedrockCostExplorerJSON converts an AWS Cost Explorer GetCostAndUsage JSON
// payload (filtered to Amazon Bedrock, grouped by USAGE_TYPE, SERVICE, or ungrouped)
// into normalized daily BilledBucket rows for provider "bedrock".
func ParseBedrockCostExplorerJSON(raw []byte) ([]BilledBucket, error) {
	var resp CostExplorerResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse bedrock cost explorer json: %w", err)
	}
	if len(resp.ResultsByTime) == 0 {
		return nil, nil
	}

	type acc struct {
		costUSD   float64
		hasCost   bool
		tokens    int64
		hasTokens bool
	}
	buckets := make(map[string]*acc) // key: day + "\x00" + model

	add := func(day, model string, cost float64, hasCost bool, tokens int64, hasTokens bool) {
		k := day + "\x00" + model
		a := buckets[k]
		if a == nil {
			a = &acc{}
			buckets[k] = a
		}
		if hasCost {
			a.costUSD += cost
			a.hasCost = true
		}
		if hasTokens {
			a.tokens += tokens
			a.hasTokens = true
		}
	}

	for _, period := range resp.ResultsByTime {
		day := strings.TrimSpace(period.TimePeriod.Start)
		if day == "" {
			continue
		}
		if len(period.Groups) == 0 {
			cost, hasCost := parseCEMetricFloat(period.Total, "UnblendedCost", "NetUnblendedCost", "BlendedCost")
			if hasCost {
				add(day, "*", cost, true, 0, false)
			}
			continue
		}
		for _, g := range period.Groups {
			key := ""
			if len(g.Keys) > 0 {
				key = strings.TrimSpace(g.Keys[0])
			}
			cost, hasCost := parseCEMetricFloat(g.Metrics, "UnblendedCost", "NetUnblendedCost", "BlendedCost")
			qty, hasQty := parseCEMetricFloat(g.Metrics, "UsageQuantity")
			model, mult, isTokenUsage := normalizeBedrockUsageType(key)
			var tokens int64
			hasTokens := false
			if hasQty && isTokenUsage && qty >= 0 {
				tokens = int64(math.Round(qty * mult))
				hasTokens = true
			}
			if !hasCost && !hasTokens {
				continue
			}
			add(day, model, cost, hasCost, tokens, hasTokens)
		}
	}

	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]BilledBucket, 0, len(keys))
	for _, k := range keys {
		parts := strings.SplitN(k, "\x00", 2)
		a := buckets[k]
		b := BilledBucket{
			Provider: "bedrock",
			Day:      parts[0],
			Model:    parts[1],
		}
		if a.hasCost {
			c := math.Round(a.costUSD*1e6) / 1e6
			b.CostUSD = &c
		}
		if a.hasTokens {
			t := a.tokens
			b.Tokens = &t
		}
		out = append(out, b)
	}
	return out, nil
}

func parseCEMetricFloat(m map[string]CostExplorerMetric, names ...string) (float64, bool) {
	if len(m) == 0 {
		return 0, false
	}
	for _, name := range names {
		if v, ok := m[name]; ok && strings.TrimSpace(v.Amount) != "" {
			f, err := strconv.ParseFloat(strings.TrimSpace(v.Amount), 64)
			if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f, true
			}
		}
	}
	return 0, false
}

// normalizeBedrockUsageType maps an AWS Bedrock Cost Explorer USAGE_TYPE string
// (e.g. "USE1-ClaudeSonnet5-5-input-tokens", "Global-ClaudeOpus5-5-cache-read-input-tokens-1K")
// into a normalized model label (or "*" for ungrouped/non-model charges) plus a
// token multiplier (1, 1000, or 1_000_000) when the usage type represents tokens.
func normalizeBedrockUsageType(usageType string) (model string, tokenMult float64, isTokenUsage bool) {
	u := strings.TrimSpace(usageType)
	if u == "" || strings.EqualFold(u, "Amazon Bedrock") || strings.EqualFold(u, "NoUsageType") {
		return "*", 1, false
	}

	// Strip common AWS regional/routing prefixes like USE1-, USW2-, EUC1-, Global-, Regional-.
	if idx := strings.IndexByte(u, '-'); idx > 0 && idx <= 10 {
		prefix := strings.ToUpper(u[:idx])
		if isBedrockUsagePrefix(prefix) {
			u = u[idx+1:]
		}
	}

	lower := strings.ToLower(u)
	tokenMult = 1
	if strings.Contains(lower, "token") {
		isTokenUsage = true
		switch {
		case strings.HasSuffix(lower, "-1m") || strings.Contains(lower, "million"):
			tokenMult = 1_000_000
		case strings.HasSuffix(lower, "-1k") || strings.Contains(lower, "thousand") || strings.Contains(lower, "ktoken"):
			tokenMult = 1_000
		}
	}

	// Strip trailing token-class suffixes to group input/output/cache-read/cache-write
	// lines under a single model slug for daily reconciliation.
	for _, suffix := range []string{
		"-cache-read-input-tokens-1m",
		"-cache-read-input-tokens-1k",
		"-cache-read-input-tokens",
		"-cache-write-input-tokens-1m",
		"-cache-write-input-tokens-1k",
		"-cache-write-input-tokens",
		"-cache-creation-input-tokens",
		"-input-tokens-1m",
		"-input-tokens-1k",
		"-input-tokens",
		"-output-tokens-1m",
		"-output-tokens-1k",
		"-output-tokens",
		"-inputtoken-count",
		"-outputtoken-count",
		"-tokens",
	} {
		if strings.HasSuffix(lower, suffix) {
			u = u[:len(u)-len(suffix)]
			break
		}
	}

	u = strings.Trim(u, "-_ ")
	if u == "" {
		return "*", tokenMult, isTokenUsage
	}
	return strings.ToLower(u), tokenMult, isTokenUsage
}

func isBedrockUsagePrefix(p string) bool {
	if p == "GLOBAL" || p == "REGIONAL" || p == "US" || p == "EU" || p == "AP" {
		return true
	}
	// AWS 3-letter region + digit (USE1, USW2, EUC1, APN1, etc.)
	if len(p) == 4 && p[3] >= '0' && p[3] <= '9' {
		for i := 0; i < 3; i++ {
			if p[i] < 'A' || p[i] > 'Z' {
				return false
			}
		}
		return true
	}
	return false
}

// FetchBedrockCostExplorer invokes the AWS CLI (`aws ce get-cost-and-usage`) for
// Amazon Bedrock daily spend and usage between startDate (inclusive, YYYY-MM-DD)
// and endDate (exclusive, YYYY-MM-DD). It never reads credential files directly.
func FetchBedrockCostExplorer(ctx context.Context, startDate, endDate string) ([]BilledBucket, error) {
	if strings.TrimSpace(startDate) == "" || strings.TrimSpace(endDate) == "" {
		return nil, fmt.Errorf("bedrock cost explorer requires startDate and endDate (YYYY-MM-DD)")
	}
	filterJSON := `{"Dimensions":{"Key":"SERVICE","Values":["Amazon Bedrock"]}}`
	cmd := exec.CommandContext(ctx, "aws", "ce", "get-cost-and-usage",
		"--time-period", fmt.Sprintf("Start=%s,End=%s", startDate, endDate),
		"--granularity", "DAILY",
		"--metrics", "UnblendedCost", "UsageQuantity",
		"--group-by", "Type=DIMENSION,Key=USAGE_TYPE",
		"--filter", filterJSON,
		"--output", "json",
	)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			msg := strings.TrimSpace(string(ee.Stderr))
			if msg != "" {
				return nil, fmt.Errorf("aws ce get-cost-and-usage failed: %s", msg)
			}
		}
		return nil, fmt.Errorf("aws ce get-cost-and-usage: %w", err)
	}
	return ParseBedrockCostExplorerJSON(out)
}
