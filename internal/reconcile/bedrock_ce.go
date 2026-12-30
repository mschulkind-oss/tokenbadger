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
	NextPageToken string               `json:"NextPageToken"`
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

// CostExplorerDimensionValuesResponse models `aws ce get-dimension-values --output json`.
type CostExplorerDimensionValuesResponse struct {
	DimensionValues []struct {
		Value string `json:"Value"`
	} `json:"DimensionValues"`
	NextPageToken string `json:"NextPageToken"`
}

var runAWSCLI = func(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "aws", args...)
	return cmd.Output()
}

// ParseBedrockCEServiceDimensions extracts all Bedrock-related SERVICE names from
// an `aws ce get-dimension-values --dimension SERVICE --output json` payload,
// including "Amazon Bedrock" and third-party marketplace editions such as
// "Claude Opus 5.5 (Amazon Bedrock Edition)" and "OpenAI GPT-6.1 Sol (Amazon Bedrock Edition)".
func ParseBedrockCEServiceDimensions(raw []byte) ([]string, error) {
	var resp CostExplorerDimensionValuesResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse bedrock cost explorer dimension values: %w", err)
	}
	return extractBedrockCEServiceDimensions(resp), nil
}

func extractBedrockCEServiceDimensions(resp CostExplorerDimensionValuesResponse) []string {
	seen := make(map[string]struct{}, len(resp.DimensionValues))
	out := make([]string, 0, len(resp.DimensionValues))
	for _, dv := range resp.DimensionValues {
		v := strings.TrimSpace(dv.Value)
		if v == "" || !isBedrockCEService(v) {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func isBedrockCEService(service string) bool {
	lower := strings.ToLower(strings.TrimSpace(service))
	return lower == "amazon bedrock" || strings.Contains(lower, "amazon bedrock edition") || strings.Contains(lower, "amazon bedrock")
}

// ParseBedrockCostExplorerJSON converts an AWS Cost Explorer GetCostAndUsage JSON
// payload (filtered to Amazon Bedrock services, grouped by USAGE_TYPE, SERVICE,
// [SERVICE, USAGE_TYPE], or ungrouped) into normalized daily BilledBucket rows
// for provider "bedrock".
func ParseBedrockCostExplorerJSON(raw []byte) ([]BilledBucket, error) {
	var resp CostExplorerResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse bedrock cost explorer json: %w", err)
	}
	return parseBedrockCostExplorerResponse(resp)
}

func parseBedrockCostExplorerResponse(resp CostExplorerResponse) ([]BilledBucket, error) {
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
			var serviceName, usageType string
			switch len(g.Keys) {
			case 0:
				// ungrouped
			case 1:
				k := strings.TrimSpace(g.Keys[0])
				if isBedrockCEService(k) {
					serviceName = k
				} else {
					usageType = k
				}
			default:
				serviceName = strings.TrimSpace(g.Keys[0])
				usageType = strings.TrimSpace(g.Keys[1])
			}
			cost, hasCost := parseCEMetricFloat(g.Metrics, "UnblendedCost", "NetUnblendedCost", "BlendedCost")
			qty, qtyUnit, hasQty := parseCEMetricFloatWithUnit(g.Metrics, "UsageQuantity")
			model, mult, isTokenUsage := normalizeBedrockUsageType(usageType)
			if unitMult, ok := tokenUnitMultiplier(qtyUnit); ok {
				mult = unitMult
				isTokenUsage = true
			}
			if serviceName != "" {
				if svcModel := normalizeBedrockServiceName(serviceName); svcModel != "*" {
					model = svcModel
				}
			}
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
	v, _, ok := parseCEMetricFloatWithUnit(m, names...)
	return v, ok
}

func parseCEMetricFloatWithUnit(m map[string]CostExplorerMetric, names ...string) (float64, string, bool) {
	if len(m) == 0 {
		return 0, "", false
	}
	for _, name := range names {
		if v, ok := m[name]; ok && strings.TrimSpace(v.Amount) != "" {
			f, err := strconv.ParseFloat(strings.TrimSpace(v.Amount), 64)
			if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f, strings.TrimSpace(v.Unit), true
			}
		}
	}
	return 0, "", false
}

func tokenUnitMultiplier(unit string) (float64, bool) {
	u := strings.ToLower(strings.TrimSpace(unit))
	if u == "" || !strings.Contains(u, "token") {
		return 0, false
	}
	switch {
	case strings.Contains(u, "1m") || strings.Contains(u, "million"):
		return 1_000_000, true
	case strings.Contains(u, "1k") || strings.Contains(u, "thousand"):
		return 1_000, true
	default:
		return 1, true
	}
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
		"cache-read-input-tokens-1m",
		"cache-read-input-tokens-1k",
		"cache-read-input-tokens",
		"cache-write-input-tokens-1m",
		"cache-write-input-tokens-1k",
		"cache-write-input-tokens",
		"cache-creation-input-tokens",
		"input-tokens-1m",
		"input-tokens-1k",
		"input-tokens",
		"output-tokens-1m",
		"output-tokens-1k",
		"output-tokens",
		"inputtoken-count",
		"outputtoken-count",
		"tokens",
	} {
		if lower == suffix {
			u = ""
			break
		}
		if strings.HasSuffix(lower, "-"+suffix) {
			u = u[:len(u)-len(suffix)-1]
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

// normalizeBedrockServiceName maps a Cost Explorer SERVICE string such as
// "Claude Opus 5.5 (Amazon Bedrock Edition)" or "OpenAI GPT-6.1 Sol (Amazon Bedrock Edition)"
// into a compact lowercase model slug (or "*" for generic "Amazon Bedrock").
func normalizeBedrockServiceName(service string) string {
	s := strings.TrimSpace(service)
	if s == "" || strings.EqualFold(s, "Amazon Bedrock") {
		return "*"
	}
	lower := strings.ToLower(s)
	if idx := strings.Index(lower, "(amazon bedrock"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if s == "" {
		return "*"
	}
	fields := strings.Fields(strings.ToLower(s))
	return strings.Join(fields, "-")
}

// DiscoverBedrockCEServices queries `aws ce get-dimension-values --dimension SERVICE`
// for the given date window and returns all Bedrock services ("Amazon Bedrock" plus
// any "*(Amazon Bedrock Edition)" third-party model services).
func DiscoverBedrockCEServices(ctx context.Context, startDate, endDate string) ([]string, error) {
	var combined CostExplorerDimensionValuesResponse
	seenTokens := make(map[string]bool)
	nextToken := ""
	for {
		args := []string{
			"ce", "get-dimension-values",
			"--output", "json",
			"--time-period", fmt.Sprintf("Start=%s,End=%s", startDate, endDate),
			"--dimension", "SERVICE",
		}
		if nextToken != "" {
			args = append(args, "--next-page-token", nextToken)
		}
		out, err := runAWSCLI(ctx, args...)
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				msg := strings.TrimSpace(string(ee.Stderr))
				if msg != "" {
					return nil, fmt.Errorf("aws ce get-dimension-values failed: %s", msg)
				}
			}
			return nil, fmt.Errorf("aws ce get-dimension-values: %w", err)
		}
		var page CostExplorerDimensionValuesResponse
		if err := json.Unmarshal(out, &page); err != nil {
			return nil, fmt.Errorf("parse bedrock cost explorer dimension values: %w", err)
		}
		combined.DimensionValues = append(combined.DimensionValues, page.DimensionValues...)
		if page.NextPageToken == "" || seenTokens[page.NextPageToken] {
			break
		}
		seenTokens[page.NextPageToken] = true
		nextToken = page.NextPageToken
	}
	services := extractBedrockCEServiceDimensions(combined)
	if len(services) == 0 {
		return []string{"Amazon Bedrock"}, nil
	}
	return services, nil
}

// FetchBedrockCostExplorer invokes the AWS CLI (`aws ce get-dimension-values` +
// `aws ce get-cost-and-usage`) for Amazon Bedrock daily spend and usage between
// startDate (inclusive, YYYY-MM-DD) and endDate (exclusive, YYYY-MM-DD).
// Third-party Bedrock models are billed in Cost Explorer under separate
// "<Model> (Amazon Bedrock Edition)" SERVICE values, so we discover all Bedrock
// services first and group by both SERVICE and USAGE_TYPE.
// It never reads credential files directly.
func FetchBedrockCostExplorer(ctx context.Context, startDate, endDate string) ([]BilledBucket, error) {
	if strings.TrimSpace(startDate) == "" || strings.TrimSpace(endDate) == "" {
		return nil, fmt.Errorf("bedrock cost explorer requires startDate and endDate (YYYY-MM-DD)")
	}
	services, err := DiscoverBedrockCEServices(ctx, startDate, endDate)
	if err != nil {
		return nil, err
	}
	filterPayload := map[string]any{
		"Dimensions": map[string]any{
			"Key":    "SERVICE",
			"Values": services,
		},
	}
	filterBytes, err := json.Marshal(filterPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal bedrock cost explorer filter: %w", err)
	}
	var combined CostExplorerResponse
	seenTokens := make(map[string]bool)
	nextToken := ""
	for {
		args := []string{
			"ce", "get-cost-and-usage",
			"--output", "json",
			"--time-period", fmt.Sprintf("Start=%s,End=%s", startDate, endDate),
			"--granularity", "DAILY",
			"--metrics", "UnblendedCost", "UsageQuantity",
			"--group-by", "Type=DIMENSION,Key=SERVICE", "Type=DIMENSION,Key=USAGE_TYPE",
			"--filter", string(filterBytes),
		}
		if nextToken != "" {
			args = append(args, "--next-page-token", nextToken)
		}
		out, err := runAWSCLI(ctx, args...)
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				msg := strings.TrimSpace(string(ee.Stderr))
				if msg != "" {
					return nil, fmt.Errorf("aws ce get-cost-and-usage failed: %s", msg)
				}
			}
			return nil, fmt.Errorf("aws ce get-cost-and-usage: %w", err)
		}
		var page CostExplorerResponse
		if err := json.Unmarshal(out, &page); err != nil {
			return nil, fmt.Errorf("parse bedrock cost explorer json: %w", err)
		}
		combined.ResultsByTime = append(combined.ResultsByTime, page.ResultsByTime...)
		if page.NextPageToken == "" || seenTokens[page.NextPageToken] {
			break
		}
		seenTokens[page.NextPageToken] = true
		nextToken = page.NextPageToken
	}
	return parseBedrockCostExplorerResponse(combined)
}
