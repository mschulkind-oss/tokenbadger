package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// KeyInfo summarizes account key details from GET /api/v1/key.
type KeyInfo struct {
	Label          string     `json:"label,omitempty"`
	UsageUSD       float64    `json:"usage_usd"`
	LimitUSD       *float64   `json:"limit_usd,omitempty"`
	LimitRemaining *float64   `json:"limit_remaining_usd,omitempty"`
	IsFreeTier     bool       `json:"is_free_tier"`
	RateLimit      *RateLimit `json:"rate_limit,omitempty"`
}

// RateLimit describes upstream query constraints.
type RateLimit struct {
	Requests int    `json:"requests"`
	Interval string `json:"interval"`
}

// ActivityDay represents daily aggregate model usage from GET /api/v1/activity.
type ActivityDay struct {
	Date     string  `json:"date"`
	Model    string  `json:"model,omitempty"`
	UsageUSD float64 `json:"usage_usd"`
	Requests int64   `json:"requests"`
}

// UpstreamGeneration represents a generation record from POST /api/v1/analytics/query.
type UpstreamGeneration struct {
	GenerationID     string    `json:"generation_id"`
	Model            string    `json:"model"`
	Provider         string    `json:"provider"`
	SessionID        string    `json:"session_id"`
	TokensPrompt     int64     `json:"tokens_prompt"`
	TokensCompletion int64     `json:"tokens_completion"`
	CachedTokens     int64     `json:"cached_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	Cost             float64   `json:"cost"`
	CreatedAt        time.Time `json:"created_at"`
	// CacheCountsKnown reports whether this record's prompt-cache counts can
	// be trusted: both keys are present, and either the record carries
	// CacheCountsReported or neither persisted value is zero. It is set at the
	// analytics boundary (where key presence is known) and by UnmarshalJSON
	// (internal/provider/upstream.go), and never serialized: a record without
	// either count is unknown, never a recorded zero.
	CacheCountsKnown bool `json:"-"`
	// CacheCountsReported records that the analytics row carried both
	// tokens_prompt and cached_tokens. It is written beside the counts so a
	// persisted zero can be told apart from the zero the old writer stored for
	// an unreported metric; a record without it predates that distinction, so
	// its zeros read unknown.
	CacheCountsReported bool `json:"cache_counts_reported,omitempty"`
	// tokensPromptAbsent and cachedTokensAbsent mark a count the analytics row
	// did not carry; MarshalJSON omits the key so the value stays unknown on
	// re-read instead of becoming a recorded zero.
	tokensPromptAbsent bool
	cachedTokensAbsent bool
}

// promptTokensKnown reports whether this record's prompt-token count can be
// trusted in an account total. The analytics row must have carried
// tokens_prompt (tokensPromptAbsent is false, also on re-read from the log),
// and a persisted zero must carry the write-time marker: without it a zero
// cannot be told from the zero the old writer stored for an unreported
// metric. A nonzero value can only have come from the metric.
func (g *UpstreamGeneration) promptTokensKnown() bool {
	return !g.tokensPromptAbsent && (g.TokensPrompt != 0 || g.CacheCountsReported)
}

// ProviderAdherence tracks routing adherence (e.g. StreamLake :floor pinning).
// AdherenceRate is nil (JSON null) when no floor requests exist; 0/0 is
// never reported as 100%.
type ProviderAdherence struct {
	TotalFloorRequests int      `json:"total_floor_requests"`
	StreamLakeCount    int      `json:"streamlake_count"`
	UnexpectedHops     int      `json:"unexpected_hops"`
	AdherenceRate      *float64 `json:"adherence_rate"`
	Violations         []string `json:"violations,omitempty"`
}

// TurnReconciliation records comparison results for one turn or generation.
type TurnReconciliation struct {
	GenerationID string    `json:"generation_id"`
	SessionID    string    `json:"session_id,omitempty"`
	Model        string    `json:"model"`
	Provider     string    `json:"provider"`
	MatchMethod  string    `json:"match_method"` // "generation_id", "session_id", "timestamp_window", "backfilled", "unmatched"
	LocalCost    float64   `json:"local_cost"`
	UpstreamCost float64   `json:"upstream_cost"`
	CostVariance float64   `json:"cost_variance"`
	Timestamp    time.Time `json:"timestamp"`
	Adherent     bool      `json:"adherent"`
}

// ReconciliationResult provides overall comparison and backfill metrics.
type ReconciliationResult struct {
	TotalUpstreamGenerations int                  `json:"total_upstream_generations"`
	MatchedTurns             int                  `json:"matched_turns"`
	UnmatchedUpstream        int                  `json:"unmatched_upstream"`
	BackfilledTurns          int                  `json:"backfilled_turns"`
	TotalLocalEstimatedCost  float64              `json:"total_local_estimated_cost"`
	TotalUpstreamBilledCost  float64              `json:"total_upstream_billed_cost"`
	CostVarianceUSD          float64              `json:"cost_variance_usd"`
	CostVariancePercent      float64              `json:"cost_variance_percent"`
	AdherenceStats           ProviderAdherence    `json:"adherence_stats"`
	Details                  []TurnReconciliation `json:"details,omitempty"`
}

// SyncSummary aggregates the complete upstream fetch, sync, and reconciliation state.
type SyncSummary struct {
	// SyncedAt is the timestamp of the last successful data sync. A failed
	// attempt preserves the previous value so a retry window is never moved
	// forward by a failure.
	SyncedAt         time.Time     `json:"synced_at"`
	Since            time.Time     `json:"since"`
	Status           string        `json:"status"`
	KeyInfo          *KeyInfo      `json:"key_info,omitempty"`
	Activity         []ActivityDay `json:"activity,omitempty"`
	GenerationsCount int           `json:"generations_count"`
	TotalCostUSD     float64       `json:"total_cost_usd"`
	// TotalTokensPrompt is the account-level prompt-token total over the
	// generations log. It is nil, and the key absent, as soon as any
	// contributing record's prompt count is unknowable: that record's prompt
	// volume is unrecorded, not zero, so a sum over the log would understate
	// the account by an unknown amount. PromptTokensUnknownRecords says how
	// many records made it unknown.
	TotalTokensPrompt *int64 `json:"total_tokens_prompt,omitempty"`
	TotalTokensComp   int64  `json:"total_tokens_completion"`
	// TotalCachedTokens is the account-level cached-token total over the
	// generations log. It is nil, and the key absent, as soon as any
	// contributing record's cache counts are unknowable: that record's cache
	// volume is unrecorded, not zero, so a sum over the log would understate
	// the account by an unknown amount. CachedTokensUnknownRecords says how
	// many records made it unknown.
	TotalCachedTokens *int64 `json:"total_cached_tokens,omitempty"`
	// CachedTokensUnknownRecords counts the generations whose prompt-cache
	// counts cannot be known (CacheCountsKnown false). They contribute nothing
	// to TotalCachedTokens, which is therefore absent while this is nonzero;
	// it is omitted when every contributing record reported its counts.
	CachedTokensUnknownRecords int `json:"cached_tokens_unknown_records,omitempty"`
	// PromptTokensUnknownRecords counts the generations whose prompt-token
	// count cannot be known (promptTokensKnown false). They contribute nothing
	// to TotalTokensPrompt, which is therefore absent while this is nonzero;
	// it is omitted when every contributing record reported its prompt count.
	PromptTokensUnknownRecords int                   `json:"prompt_tokens_unknown_records,omitempty"`
	GenerationsFile            string                `json:"generations_file"`
	Reconciliation             *ReconciliationResult `json:"reconciliation,omitempty"`

	// Health is the sanitized account-sync health persisted beside the data.
	// LastAttemptAt advances on every attempt; LastSuccessAt only advances when
	// analytics data was fetched completely. LastErrorCategory/Component hold a
	// stable enum, never raw error text, credentials, or response IDs.
	LastAttemptAt       time.Time  `json:"last_attempt_at,omitempty"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	LastErrorCategory   string     `json:"last_error_category,omitempty"`
	LastErrorComponent  string     `json:"last_error_component,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures,omitempty"`
	Incomplete          bool       `json:"incomplete,omitempty"`
	Truncated           bool       `json:"truncated,omitempty"`
}

// SyncOptions configures the sync engine.
type SyncOptions struct {
	Since         time.Time
	Reconcile     bool
	DurableDir    string
	Observations  []local.Observation
	OpenRouterURL string
	APIKey        string
	ManagementKey string
	Lookup        func(string) string
	Client        HTTPClient
}

// ParseDotEnv reads environment variables from a .env file.
func ParseDotEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	res := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.TrimSpace(parts[0])
		v := strings.TrimSpace(parts[1])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		res[k] = v
	}
	return res, scanner.Err()
}

// ResolveOpenRouterKeys resolves OpenRouter credentials from the process environment lookup only.
func ResolveOpenRouterKeys(lookup func(string) string, _ ...string) (apiKey, mgmtKey string) {
	if lookup == nil {
		lookup = os.Getenv
	}
	apiKey = lookup("OPENROUTER_API_KEY")
	mgmtKey = lookup("OPENROUTER_MANAGEMENT_KEY")

	if apiKey == "" {
		apiKey = mgmtKey
	}
	if mgmtKey == "" {
		mgmtKey = apiKey
	}
	return apiKey, mgmtKey
}

// parseIntMetricPresent parses an optional integer metric and reports whether
// the analytics row carried it. A missing key and an explicit null both mean
// the metric was not reported, which is unknown, not zero.
func parseIntMetricPresent(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	return parseIntMetric(v), true
}

func parseIntMetric(v any) int64 {
	if v == nil {
		return 0
	}
	switch val := v.(type) {
	case int:
		return int64(val)
	case int64:
		return val
	case float64:
		return int64(val)
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i
		}
		if f, err := val.Float64(); err == nil {
			return int64(f)
		}
	case string:
		if i, err := strconv.ParseInt(val, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func parseFloatMetric(v any) float64 {
	if v == nil {
		return 0
	}
	switch val := v.(type) {
	case float64:
		return val
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case json.Number:
		if f, err := val.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			return f
		}
	}
	return 0
}

// Sync error categories are stable, sanitized classifications safe to persist
// and print. They never embed raw error text, response bodies, credentials, or
// response IDs.
const (
	SyncErrorMissingKey      = "missing_key"
	SyncErrorAuth            = "auth"
	SyncErrorRateLimited     = "rate_limited"
	SyncErrorHTTPStatus      = "http_status"
	SyncErrorTimeout         = "timeout"
	SyncErrorNetwork         = "network"
	SyncErrorInvalidResponse = "invalid_response"
	SyncErrorTruncated       = "truncated"
	SyncErrorInvalidRequest  = "invalid_request"
	SyncErrorWrite           = "write_error"
	SyncErrorUnknown         = "unknown"
)

// Sync error components identify which account-sync endpoint failed.
const (
	SyncComponentKey       = "key"
	SyncComponentActivity  = "activity"
	SyncComponentAnalytics = "analytics"
)

// HTTPStatusError carries the HTTP status code of a failed upstream request.
type HTTPStatusError struct {
	StatusCode int
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("http error: status %d", e.StatusCode)
}

// ErrAnalyticsTruncated reports that an analytics query hit the row limit and
// bounded range splitting could not produce a complete result. Callers must
// treat the sync as incomplete rather than complete.
var ErrAnalyticsTruncated = errors.New("analytics response truncated")

// ClassifySyncError maps an error to a stable sanitized category.
func ClassifySyncError(err error) string {
	if err == nil {
		return ""
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		if statusErr.StatusCode == http.StatusUnauthorized || statusErr.StatusCode == http.StatusForbidden {
			return SyncErrorAuth
		}
		if statusErr.StatusCode == http.StatusTooManyRequests {
			return SyncErrorRateLimited
		}
		return SyncErrorHTTPStatus
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return SyncErrorTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return SyncErrorTimeout
	}
	if errors.Is(err, ErrAnalyticsTruncated) {
		return SyncErrorTruncated
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no OpenRouter API key found"):
		return SyncErrorMissingKey
	case strings.HasPrefix(msg, "invalid request:"):
		return SyncErrorInvalidRequest
	case strings.HasPrefix(msg, "request failed:"):
		return SyncErrorNetwork
	case strings.Contains(msg, "invalid key response format"),
		strings.Contains(msg, "invalid activity response format"),
		strings.Contains(msg, "incomplete analytics"),
		strings.Contains(msg, "missing data"),
		strings.Contains(msg, "invalid json"),
		strings.Contains(msg, "unexpected end of JSON"):
		return SyncErrorInvalidResponse
	case strings.Contains(msg, "failed writing"):
		return SyncErrorWrite
	}
	return SyncErrorUnknown
}

func makeHTTPRequest(ctx context.Context, client HTTPClient, method, targetURL, key string, body []byte, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPStatusError{StatusCode: resp.StatusCode}
	}

	dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	dec.UseNumber()
	return dec.Decode(dst)
}

// FetchKeyInfo queries GET /api/v1/key.
func FetchKeyInfo(ctx context.Context, client HTTPClient, baseURL, key string) (*KeyInfo, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/key"
	var payload map[string]any
	if err := makeHTTPRequest(ctx, client, "GET", u, key, nil, &payload); err != nil {
		return nil, err
	}

	data, ok := payload["data"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid key response format")
	}

	ki := &KeyInfo{
		UsageUSD: parseFloatMetric(data["usage"]),
	}
	if lbl, ok := data["label"].(string); ok {
		ki.Label = lbl
	}
	if free, ok := data["is_free_tier"].(bool); ok {
		ki.IsFreeTier = free
	}
	if lim := data["limit"]; lim != nil {
		val := parseFloatMetric(lim)
		ki.LimitUSD = &val
	}
	if rem := data["limit_remaining"]; rem != nil {
		val := parseFloatMetric(rem)
		ki.LimitRemaining = &val
	}
	if rl, ok := data["rate_limit"].(map[string]any); ok {
		ki.RateLimit = &RateLimit{
			Requests: int(parseIntMetric(rl["requests"])),
		}
		if iv, ok := rl["interval"].(string); ok {
			ki.RateLimit.Interval = iv
		}
	}
	return ki, nil
}

// FetchActivity queries GET /api/v1/activity.
func FetchActivity(ctx context.Context, client HTTPClient, baseURL, key string, since time.Time) ([]ActivityDay, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/activity"
	var payload map[string]any
	if err := makeHTTPRequest(ctx, client, "GET", u, key, nil, &payload); err != nil {
		return nil, err
	}

	rows, ok := payload["data"].([]any)
	if !ok {
		return nil, errors.New("invalid activity response format")
	}

	var results []ActivityDay
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		rawDate, _ := row["date"].(string)
		date := activityDate(rawDate)
		if !since.IsZero() {
			if d, err := time.Parse("2006-01-02", date); err == nil {
				if d.Before(since.UTC().Truncate(24 * time.Hour)) {
					continue
				}
			}
		}

		model, _ := row["model"].(string)
		usage := parseFloatMetric(row["usage"])
		reqs := parseIntMetric(row["requests"])

		results = append(results, ActivityDay{
			Date:     date,
			Model:    model,
			UsageUSD: usage,
			Requests: reqs,
		})
	}
	sort.Slice(results, func(i, j int) bool {
		return results[i].Date < results[j].Date
	})
	return results, nil
}

const (
	analyticsQueryLimit     = 10000
	maxAnalyticsSplitDepth  = 8
	maxAnalyticsRequests    = 512
	maxAnalyticsQueryWindow = 30 * 24 * time.Hour
	minAnalyticsSplitWindow = time.Minute
)

type analyticsFetchBudget struct {
	remaining int
}

func (b *analyticsFetchBudget) take() bool {
	if b.remaining <= 0 {
		return false
	}
	b.remaining--
	return true
}

// analyticsResponseTruncated inspects the API metadata plus the row limit. A
// response is incomplete when the endpoint says it truncated, when it returns
// the 10,000-row page limit, or when metadata row_count disagrees with the
// rows actually carried. Missing metadata is treated as compatible complete
// data unless the row limit itself proves truncation.
func analyticsResponseTruncated(data map[string]any, rowCount int) bool {
	if rowCount >= analyticsQueryLimit {
		return true
	}
	meta, ok := data["metadata"].(map[string]any)
	if !ok {
		return false
	}
	if v, exists := meta["truncated"]; exists {
		truncated, ok := v.(bool)
		if !ok || truncated {
			return true
		}
	}
	if v, exists := meta["row_count"]; exists {
		if parseIntMetric(v) != int64(rowCount) {
			return true
		}
	}
	return false
}

// FetchAnalyticsGenerations queries POST /api/v1/analytics/query. When the
// response is truncated at the API row limit it splits the time range into
// bounded halves and unions the complete leaves; if that cannot converge it
// returns an error wrapping ErrAnalyticsTruncated so callers expose an
// explicit incomplete state instead of persisting a partial snapshot.
func FetchAnalyticsGenerations(ctx context.Context, client HTTPClient, baseURL, key string, since, until time.Time) ([]*UpstreamGeneration, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/analytics/query"
	budget := &analyticsFetchBudget{remaining: maxAnalyticsRequests}
	byID := make(map[string]*UpstreamGeneration)
	if err := fetchAnalyticsRange(ctx, client, u, key, since, until, 0, budget, byID); err != nil {
		return nil, err
	}
	gens := make([]*UpstreamGeneration, 0, len(byID))
	for _, g := range byID {
		gens = append(gens, g)
	}
	sort.Slice(gens, func(i, j int) bool {
		return gens[i].GenerationID < gens[j].GenerationID
	})
	return gens, nil
}

func fetchAnalyticsRange(ctx context.Context, client HTTPClient, targetURL, key string, since, until time.Time, depth int, budget *analyticsFetchBudget, out map[string]*UpstreamGeneration) error {
	// Generation queries reject ranges longer than 31 days outright. Split
	// those before asking so historical backfill never depends on a server
	// error to make progress.
	if until.Sub(since) > maxAnalyticsQueryWindow {
		mid := since.Add(until.Sub(since) / 2)
		if err := fetchAnalyticsRange(ctx, client, targetURL, key, since, mid, depth+1, budget, out); err != nil {
			return err
		}
		return fetchAnalyticsRange(ctx, client, targetURL, key, mid, until, depth+1, budget, out)
	}
	timeRange := map[string]string{
		"start": since.UTC().Format(time.RFC3339),
		"end":   until.UTC().Format(time.RFC3339),
	}

	gens, truncated, err := requestAnalyticsMultiDim(ctx, client, targetURL, key, timeRange, budget)
	if err != nil && errors.Is(err, ErrAnalyticsTruncated) {
		return err
	}
	if err != nil || (!truncated && len(gens) == 0) {
		// Pairwise fallback if multi-dimension query is unsupported by the endpoint.
		pgens, ptruncated, perr := requestAnalyticsPairwise(ctx, client, targetURL, key, timeRange, budget)
		if perr != nil {
			return perr
		}
		gens, truncated, err = pgens, ptruncated, nil
	}
	if err != nil {
		return err
	}
	if !truncated {
		for _, g := range gens {
			if g != nil && g.GenerationID != "" {
				out[g.GenerationID] = g
			}
		}
		return nil
	}

	if depth >= maxAnalyticsSplitDepth || until.Sub(since) < minAnalyticsSplitWindow {
		return fmt.Errorf("%w: range split bound exhausted", ErrAnalyticsTruncated)
	}
	mid := since.Add(until.Sub(since) / 2)
	if !mid.After(since) || !mid.Before(until) {
		return fmt.Errorf("%w: range cannot be split further", ErrAnalyticsTruncated)
	}
	if err := fetchAnalyticsRange(ctx, client, targetURL, key, since, mid, depth+1, budget, out); err != nil {
		return err
	}
	return fetchAnalyticsRange(ctx, client, targetURL, key, mid, until, depth+1, budget, out)
}

func requestAnalyticsMultiDim(ctx context.Context, client HTTPClient, targetURL, key string, timeRange map[string]string, budget *analyticsFetchBudget) ([]*UpstreamGeneration, bool, error) {
	if !budget.take() {
		return nil, false, fmt.Errorf("%w: request budget exhausted", ErrAnalyticsTruncated)
	}
	reqBody := map[string]any{
		"metrics":     []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"},
		"dimensions":  []string{"generation_id", "model", "provider", "session_id"},
		"granularity": "day",
		"limit":       analyticsQueryLimit,
		"time_range":  timeRange,
	}
	b, _ := json.Marshal(reqBody)
	var response map[string]any
	if err := makeHTTPRequest(ctx, client, "POST", targetURL, key, b, &response); err != nil {
		return nil, false, err
	}
	return parseAnalyticsMultiDimResponse(response)
}

func parseAnalyticsMultiDimResponse(response map[string]any) ([]*UpstreamGeneration, bool, error) {
	data, ok := response["data"].(map[string]any)
	if !ok {
		return nil, false, errors.New("missing data in response")
	}
	rows, ok := data["data"].([]any)
	if !ok {
		return nil, false, errors.New("missing data rows")
	}
	truncated := analyticsResponseTruncated(data, len(rows))

	var gens []*UpstreamGeneration
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		genID, _ := row["generation_id"].(string)
		if genID == "" {
			continue
		}
		model, _ := row["model"].(string)
		provider, _ := row["provider"].(string)
		sessionID, _ := row["session_id"].(string)

		prompt, promptOK := parseIntMetricPresent(row["tokens_prompt"])
		comp := parseIntMetric(row["tokens_completion"])
		cached, cachedOK := parseIntMetricPresent(row["cached_tokens"])
		cost := parseFloatMetric(row["total_usage"])

		var createdAt time.Time
		if stamp, ok := row["created_at"].(string); ok && stamp != "" {
			if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
				createdAt = t.UTC()
			} else if t, err := time.Parse(time.RFC3339, stamp); err == nil {
				createdAt = t.UTC()
			}
		}
		if createdAt.IsZero() {
			if dayStamp, ok := row["created_at__day"].(string); ok && dayStamp != "" {
				if t, err := time.Parse("2006-01-02", activityDate(dayStamp)); err == nil {
					createdAt = t.UTC()
				}
			}
		}
		if createdAt.IsZero() {
			if dayStamp, ok := row["date__day"].(string); ok && dayStamp != "" {
				if t, err := time.Parse("2006-01-02", activityDate(dayStamp)); err == nil {
					createdAt = t.UTC()
				}
			}
		}

		gens = append(gens, &UpstreamGeneration{
			GenerationID:        genID,
			Model:               model,
			Provider:            provider,
			SessionID:           sessionID,
			TokensPrompt:        prompt,
			TokensCompletion:    comp,
			CachedTokens:        cached,
			TotalTokens:         prompt + comp,
			Cost:                cost,
			CreatedAt:           createdAt,
			CacheCountsKnown:    promptOK && cachedOK,
			CacheCountsReported: promptOK && cachedOK,
			tokensPromptAbsent:  !promptOK,
			cachedTokensAbsent:  !cachedOK,
		})
	}
	return gens, truncated, nil
}

func requestAnalyticsPairwise(ctx context.Context, client HTTPClient, targetURL, key string, timeRange map[string]string, budget *analyticsFetchBudget) ([]*UpstreamGeneration, bool, error) {
	dims := []string{"provider", "model", "session_id"}
	sets := make([]map[string]map[string]any, 3)

	for n, dim := range dims {
		if !budget.take() {
			return nil, false, fmt.Errorf("%w: request budget exhausted", ErrAnalyticsTruncated)
		}
		reqBody := map[string]any{
			"metrics":     []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"},
			"dimensions":  []string{"generation_id", dim},
			"granularity": "day",
			"limit":       analyticsQueryLimit,
			"time_range":  timeRange,
		}
		b, _ := json.Marshal(reqBody)
		var resp map[string]any
		if err := makeHTTPRequest(ctx, client, "POST", targetURL, key, b, &resp); err != nil {
			return nil, false, err
		}

		data, ok := resp["data"].(map[string]any)
		if !ok {
			return nil, false, errors.New("incomplete analytics data")
		}
		rows, ok := data["data"].([]any)
		if !ok {
			return nil, false, errors.New("incomplete analytics rows")
		}
		if analyticsResponseTruncated(data, len(rows)) {
			return nil, true, nil
		}

		set := make(map[string]map[string]any)
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id, _ := row["generation_id"].(string)
			if id != "" {
				set[id] = row
			}
		}
		sets[n] = set
	}

	// Pairwise dimensions must describe the same generation set. A mismatch is
	// incomplete data, never a silent drop.
	for id := range sets[0] {
		if _, okM := sets[1][id]; !okM {
			return nil, true, nil
		}
		if _, okS := sets[2][id]; !okS {
			return nil, true, nil
		}
	}
	if len(sets[0]) != len(sets[1]) || len(sets[0]) != len(sets[2]) {
		return nil, true, nil
	}

	var gens []*UpstreamGeneration
	for id, p := range sets[0] {
		m, okM := sets[1][id]
		s, okS := sets[2][id]
		if !okM || !okS {
			return nil, true, nil
		}

		model, _ := m["model"].(string)
		provider, _ := p["provider"].(string)
		sessionID, _ := s["session_id"].(string)

		prompt, promptOK := parseIntMetricPresent(p["tokens_prompt"])
		comp := parseIntMetric(p["tokens_completion"])
		cached, cachedOK := parseIntMetricPresent(p["cached_tokens"])
		cost := parseFloatMetric(p["total_usage"])

		var createdAt time.Time
		if stamp, ok := p["created_at"].(string); ok && stamp != "" {
			if t, err := time.Parse(time.RFC3339, stamp); err == nil {
				createdAt = t.UTC()
			}
		}
		if createdAt.IsZero() {
			if dayStamp, ok := p["created_at__day"].(string); ok && dayStamp != "" {
				if t, err := time.Parse("2006-01-02", activityDate(dayStamp)); err == nil {
					createdAt = t.UTC()
				}
			}
		}

		gens = append(gens, &UpstreamGeneration{
			GenerationID:        id,
			Model:               model,
			Provider:            provider,
			SessionID:           sessionID,
			TokensPrompt:        prompt,
			TokensCompletion:    comp,
			CachedTokens:        cached,
			TotalTokens:         prompt + comp,
			Cost:                cost,
			CreatedAt:           createdAt,
			CacheCountsKnown:    promptOK && cachedOK,
			CacheCountsReported: promptOK && cachedOK,
			tokensPromptAbsent:  !promptOK,
			cachedTokensAbsent:  !cachedOK,
		})
	}

	sort.Slice(gens, func(i, j int) bool {
		return gens[i].GenerationID < gens[j].GenerationID
	})
	return gens, false, nil
}

// ExtractSessionID retrieves the logical session UUID from a session trace path.
func ExtractSessionID(path string) string {
	if strings.HasPrefix(path, "openrouter://upstream/") {
		return strings.TrimPrefix(path, "openrouter://upstream/")
	}
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, ".jsonl")
	if idx := strings.LastIndex(base, "_"); idx >= 0 {
		return base[idx+1:]
	}
	return base
}

// ModelMatches determines whether local and upstream model identifiers represent the same model or alias.
func ModelMatches(localModel, upstreamModel string) bool {
	lm := strings.ToLower(localModel)
	um := strings.ToLower(upstreamModel)
	if lm == um {
		return true
	}
	// Strip namespaces
	if idx := strings.LastIndex(lm, "/"); idx >= 0 {
		lm = lm[idx+1:]
	}
	if idx := strings.LastIndex(um, "/"); idx >= 0 {
		um = um[idx+1:]
	}
	if lm == um {
		return true
	}
	// Prioritized provider pinning floor aliases
	if (strings.Contains(lm, "floor") || strings.Contains(lm, "deepseek-floor")) &&
		(strings.Contains(um, "floor") || strings.Contains(um, "deepseek-floor")) {
		return true
	}
	if strings.Contains(lm, "deepseek-v4.1-flash") && strings.Contains(um, "deepseek-v4.1-flash") {
		return true
	}
	if strings.Contains(lm, "deepseek-v4-pro") && strings.Contains(um, "deepseek-v4-pro") {
		return true
	}
	return false
}

func obsLocalCost(o local.Observation) float64 {
	if o.ActualUSD == nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(*o.ActualUSD), 64)
	if err != nil {
		return 0
	}
	return v
}

// ReconcileSessions reconciles upstream generation records with local.Scan observations.
func ReconcileSessions(gens []*UpstreamGeneration, obs []local.Observation) (*ReconciliationResult, error) {
	matchedLocal := make([]bool, len(obs))
	matchedGens := make(map[string]bool)

	res := &ReconciliationResult{
		TotalUpstreamGenerations: len(gens),
		Details:                  make([]TurnReconciliation, 0, len(gens)),
	}

	// Step 1: Match by Generation ID
	for _, gen := range gens {
		if gen.GenerationID == "" {
			continue
		}
		for idx, o := range obs {
			if matchedLocal[idx] {
				continue
			}
			if o.ID != "" && o.ID == gen.GenerationID {
				matchedLocal[idx] = true
				matchedGens[gen.GenerationID] = true
				res.MatchedTurns++
				localCost := obsLocalCost(o)
				res.TotalLocalEstimatedCost += localCost
				res.TotalUpstreamBilledCost += gen.Cost

				adherent := isProviderAdherent(gen)
				recordAdherence(&res.AdherenceStats, gen, adherent)

				res.Details = append(res.Details, TurnReconciliation{
					GenerationID: gen.GenerationID,
					SessionID:    gen.SessionID,
					Model:        gen.Model,
					Provider:     gen.Provider,
					MatchMethod:  "generation_id",
					LocalCost:    localCost,
					UpstreamCost: gen.Cost,
					CostVariance: localCost - gen.Cost,
					Timestamp:    gen.CreatedAt,
					Adherent:     adherent,
				})
				break
			}
		}
	}

	// Step 2: Match by Session ID (closest observation timestamp within matching session)
	for _, gen := range gens {
		if matchedGens[gen.GenerationID] || gen.SessionID == "" {
			continue
		}

		bestIdx := -1
		var bestDelta time.Duration = time.Duration(math.MaxInt64)

		for idx, o := range obs {
			if matchedLocal[idx] {
				continue
			}
			sessID := o.Session
			if sessID == "" {
				sessID = ExtractSessionID(o.Source)
			}
			if sessID == gen.SessionID || strings.Contains(o.Source, gen.SessionID) {
				if ModelMatches(o.Model, gen.Model) {
					delta := o.Time.Sub(gen.CreatedAt)
					if delta < 0 {
						delta = -delta
					}
					if delta < bestDelta {
						bestDelta = delta
						bestIdx = idx
					}
				}
			}
		}

		if bestIdx >= 0 {
			bestObs := obs[bestIdx]
			matchedLocal[bestIdx] = true
			matchedGens[gen.GenerationID] = true
			res.MatchedTurns++
			localCost := obsLocalCost(bestObs)
			res.TotalLocalEstimatedCost += localCost
			res.TotalUpstreamBilledCost += gen.Cost

			adherent := isProviderAdherent(gen)
			recordAdherence(&res.AdherenceStats, gen, adherent)

			res.Details = append(res.Details, TurnReconciliation{
				GenerationID: gen.GenerationID,
				SessionID:    gen.SessionID,
				Model:        gen.Model,
				Provider:     gen.Provider,
				MatchMethod:  "session_id",
				LocalCost:    localCost,
				UpstreamCost: gen.Cost,
				CostVariance: localCost - gen.Cost,
				Timestamp:    gen.CreatedAt,
				Adherent:     adherent,
			})
		}
	}

	// Step 3: Match by Timestamp Window (within 2 minutes with matching model)
	const window = 2 * time.Minute
	for _, gen := range gens {
		if matchedGens[gen.GenerationID] || gen.CreatedAt.IsZero() {
			continue
		}

		bestIdx := -1
		var bestDelta time.Duration = time.Duration(math.MaxInt64)

		for idx, o := range obs {
			if matchedLocal[idx] {
				continue
			}
			if ModelMatches(o.Model, gen.Model) {
				delta := o.Time.Sub(gen.CreatedAt)
				if delta < 0 {
					delta = -delta
				}
				if delta <= window && delta < bestDelta {
					bestDelta = delta
					bestIdx = idx
				}
			}
		}

		if bestIdx >= 0 {
			bestObs := obs[bestIdx]
			matchedLocal[bestIdx] = true
			matchedGens[gen.GenerationID] = true
			res.MatchedTurns++
			localCost := obsLocalCost(bestObs)
			res.TotalLocalEstimatedCost += localCost
			res.TotalUpstreamBilledCost += gen.Cost

			adherent := isProviderAdherent(gen)
			recordAdherence(&res.AdherenceStats, gen, adherent)

			res.Details = append(res.Details, TurnReconciliation{
				GenerationID: gen.GenerationID,
				SessionID:    gen.SessionID,
				Model:        gen.Model,
				Provider:     gen.Provider,
				MatchMethod:  "timestamp_window",
				LocalCost:    localCost,
				UpstreamCost: gen.Cost,
				CostVariance: localCost - gen.Cost,
				Timestamp:    gen.CreatedAt,
				Adherent:     adherent,
			})
		}
	}

	// Step 4: Record Unmatched Generations (no local session cache mutation)
	for _, gen := range gens {
		if matchedGens[gen.GenerationID] {
			continue
		}

		res.UnmatchedUpstream++
		res.TotalUpstreamBilledCost += gen.Cost

		adherent := isProviderAdherent(gen)
		recordAdherence(&res.AdherenceStats, gen, adherent)

		res.Details = append(res.Details, TurnReconciliation{
			GenerationID: gen.GenerationID,
			SessionID:    gen.SessionID,
			Model:        gen.Model,
			Provider:     gen.Provider,
			MatchMethod:  "unmatched",
			LocalCost:    0.0,
			UpstreamCost: gen.Cost,
			CostVariance: -gen.Cost,
			Timestamp:    gen.CreatedAt,
			Adherent:     adherent,
		})
	}

	res.CostVarianceUSD = res.TotalLocalEstimatedCost - res.TotalUpstreamBilledCost
	if res.TotalUpstreamBilledCost > 0 {
		res.CostVariancePercent = (res.CostVarianceUSD / res.TotalUpstreamBilledCost) * 100.0
	}

	// Finalize adherence rate: 0/0 stays nil (JSON null, text n/a), never 100%.
	if res.AdherenceStats.TotalFloorRequests > 0 {
		rate := float64(res.AdherenceStats.StreamLakeCount) / float64(res.AdherenceStats.TotalFloorRequests)
		res.AdherenceStats.AdherenceRate = &rate
	} else {
		res.AdherenceStats.AdherenceRate = nil
	}

	return res, nil
}

func isProviderAdherent(gen *UpstreamGeneration) bool {
	isFloor := strings.Contains(strings.ToLower(gen.Model), "floor")
	if !isFloor {
		return true
	}
	return strings.EqualFold(gen.Provider, "StreamLake") || strings.Contains(strings.ToLower(gen.Provider), "streamlake")
}

func recordAdherence(stats *ProviderAdherence, gen *UpstreamGeneration, adherent bool) {
	isFloor := strings.Contains(strings.ToLower(gen.Model), "floor")
	if !isFloor {
		return
	}
	stats.TotalFloorRequests++
	if adherent {
		stats.StreamLakeCount++
	} else {
		stats.UnexpectedHops++
		stats.Violations = append(stats.Violations,
			fmt.Sprintf("Generation %s (model: %s, session: %s) routed to %q instead of StreamLake",
				gen.GenerationID, gen.Model, gen.SessionID, gen.Provider))
	}
}

// SyncOpenRouter executes complete synchronization and optional reconciliation.
func resolveProviderDurableDir(explicit string) string {
	var cfg *config.UserConfig
	if path, err := config.DefaultConfigPath(); err == nil {
		if loaded, err := config.LoadUserConfig(path); err == nil {
			cfg = loaded
		}
	}
	dir, _ := config.ResolveDurableDir(explicit, cfg)
	return dir
}

const (
	syncSummaryFilename = "openrouter_sync.json"
	generationsFilename = "openrouter_generations.jsonl"
)

func priorSuccessTime(prior *SyncSummary) *time.Time {
	if prior == nil {
		return nil
	}
	if prior.LastSuccessAt != nil {
		t := *prior.LastSuccessAt
		return &t
	}
	if !prior.SyncedAt.IsZero() && prior.Status != "error" && prior.Status != "incomplete" && prior.Status != "running" {
		t := prior.SyncedAt
		return &t
	}
	return nil
}

// readSyncSummaryFile loads the persisted sync summary, if present. Old
// summaries without the split health fields derive last-success from the
// timestamp they recorded on a successful write.
func readSyncSummaryFile(dir string) *SyncSummary {
	data, err := os.ReadFile(filepath.Join(dir, syncSummaryFilename))
	if err != nil {
		return nil
	}
	var summary SyncSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		return nil
	}
	if summary.LastSuccessAt == nil {
		summary.LastSuccessAt = priorSuccessTime(&summary)
	}
	return &summary
}

// preservePriorSyncData copies the previous successful data snapshot onto a
// failed attempt so a failed refresh never erases the last good account data.
func preservePriorSyncData(dst, prior *SyncSummary) {
	if dst == nil || prior == nil {
		return
	}
	if dst.KeyInfo == nil {
		dst.KeyInfo = prior.KeyInfo
	}
	if dst.Activity == nil {
		dst.Activity = prior.Activity
	}
	dst.GenerationsCount = prior.GenerationsCount
	dst.TotalCostUSD = prior.TotalCostUSD
	dst.TotalTokensPrompt = prior.TotalTokensPrompt
	dst.TotalTokensComp = prior.TotalTokensComp
	dst.TotalCachedTokens = prior.TotalCachedTokens
	dst.CachedTokensUnknownRecords = prior.CachedTokensUnknownRecords
	dst.PromptTokensUnknownRecords = prior.PromptTokensUnknownRecords
	if dst.GenerationsFile == "" {
		dst.GenerationsFile = prior.GenerationsFile
	}
	dst.Reconciliation = prior.Reconciliation
	if !prior.Since.IsZero() {
		dst.Since = prior.Since
	}
	if !prior.SyncedAt.IsZero() {
		dst.SyncedAt = prior.SyncedAt
	}
}

// persistSyncFailure writes a sanitized failure/incomplete health summary
// while preserving the prior successful data snapshot, and returns the summary
// with the sanitized cause.
func persistSyncFailure(dir string, summary, prior *SyncSummary, started time.Time, category, component, status string, incomplete bool, cause error) (*SyncSummary, error) {
	summary.Status = status
	summary.LastAttemptAt = started
	summary.LastErrorCategory = category
	summary.LastErrorComponent = component
	summary.Incomplete = incomplete
	summary.Truncated = incomplete && category == SyncErrorTruncated
	summary.LastSuccessAt = priorSuccessTime(prior)
	if prior != nil {
		summary.ConsecutiveFailures = prior.ConsecutiveFailures + 1
		if !prior.SyncedAt.IsZero() {
			summary.SyncedAt = prior.SyncedAt
		} else {
			summary.SyncedAt = started
		}
	} else {
		summary.ConsecutiveFailures = 1
		if summary.SyncedAt.IsZero() {
			summary.SyncedAt = started
		}
	}
	preservePriorSyncData(summary, prior)
	if err := atomicWriteJSON(dir, syncSummaryFilename, summary); err != nil {
		werr := fmt.Errorf("failed writing sync summary: %w", err)
		if cause != nil {
			return summary, errors.Join(cause, werr)
		}
		return summary, werr
	}
	return summary, cause
}

type syncComponentError struct {
	component string
	category  string
	err       error
}

func (e syncComponentError) Error() string {
	return fmt.Sprintf("%s fetch failed: %v", e.component, e.err)
}

func (e syncComponentError) Unwrap() error {
	return e.err
}

func SyncOpenRouter(ctx context.Context, opts SyncOptions) (*SyncSummary, error) {
	if opts.Lookup == nil {
		opts.Lookup = os.Getenv
	}
	opts.DurableDir = resolveProviderDurableDir(opts.DurableDir)
	if opts.OpenRouterURL == "" {
		opts.OpenRouterURL = "https://openrouter.ai"
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: 30 * time.Second}
	}

	now := time.Now().UTC()
	since := opts.Since
	if since.IsZero() {
		since = now.AddDate(0, 0, -30)
	}
	prior := readSyncSummaryFile(opts.DurableDir)
	genFile := filepath.Join(opts.DurableDir, generationsFilename)

	apiKey, mgmtKey := ResolveOpenRouterKeys(opts.Lookup, opts.DurableDir)
	if opts.APIKey != "" {
		apiKey = opts.APIKey
	}
	if opts.ManagementKey != "" {
		mgmtKey = opts.ManagementKey
	}
	if apiKey == "" && mgmtKey == "" {
		err := errors.New("no OpenRouter API key found; please set OPENROUTER_MANAGEMENT_KEY or OPENROUTER_API_KEY in environment or .env")
		summary := &SyncSummary{SyncedAt: now, Since: since, GenerationsFile: genFile}
		return persistSyncFailure(opts.DurableDir, summary, prior, now, SyncErrorMissingKey, SyncComponentKey, "error", false, err)
	}

	summary := &SyncSummary{
		SyncedAt:        now,
		Since:           since,
		Status:          "running",
		LastAttemptAt:   now,
		GenerationsFile: genFile,
	}

	var componentFailures []syncComponentError
	recordComponentFailure := func(component string, err error) {
		if err == nil {
			return
		}
		componentFailures = append(componentFailures, syncComponentError{
			component: component,
			category:  ClassifySyncError(err),
			err:       err,
		})
	}

	// 1. GET /api/v1/key
	keyAuth := apiKey
	if keyAuth == "" {
		keyAuth = mgmtKey
	}
	if keyInfo, err := FetchKeyInfo(ctx, opts.Client, opts.OpenRouterURL, keyAuth); err == nil {
		summary.KeyInfo = keyInfo
	} else {
		recordComponentFailure(SyncComponentKey, err)
		if prior != nil {
			summary.KeyInfo = prior.KeyInfo
		}
	}

	// 2. GET /api/v1/activity
	actAuth := mgmtKey
	if actAuth == "" {
		actAuth = apiKey
	}
	if activity, err := FetchActivity(ctx, opts.Client, opts.OpenRouterURL, actAuth, since); err == nil {
		summary.Activity = activity
	} else {
		recordComponentFailure(SyncComponentActivity, err)
		if prior != nil {
			summary.Activity = prior.Activity
		}
	}

	// 3. POST /api/v1/analytics/query
	gens, err := FetchAnalyticsGenerations(ctx, opts.Client, opts.OpenRouterURL, actAuth, since, now)
	if err != nil {
		category := ClassifySyncError(err)
		status := "error"
		incomplete := false
		cause := fmt.Errorf("analytics query failed: %w", err)
		if errors.Is(err, ErrAnalyticsTruncated) {
			status = "incomplete"
			incomplete = true
			cause = fmt.Errorf("analytics query incomplete: %w", err)
		}
		return persistSyncFailure(opts.DurableDir, summary, prior, now, category, SyncComponentAnalytics, status, incomplete, cause)
	}

	// Merge with any existing generations
	summary.GenerationsFile = genFile
	existingGens := readExistingGenerations(genFile)

	allGensMap := make(map[string]*UpstreamGeneration)
	for _, g := range existingGens {
		allGensMap[g.GenerationID] = g
	}
	for _, g := range gens {
		allGensMap[g.GenerationID] = g
	}

	// A record whose prompt or cache counts are unknowable must not add the
	// persisted zero to the account total: that zero is the old writer's
	// placeholder for an unreported metric, so summing it understates the
	// account by an unknown amount. Such a record makes that total unknown
	// instead.
	var promptTokensTotal int64
	promptTokensUnknown := 0
	var cachedTokensTotal int64
	cachedTokensUnknown := 0
	mergedGens := make([]*UpstreamGeneration, 0, len(allGensMap))
	for _, g := range allGensMap {
		mergedGens = append(mergedGens, g)
		summary.TotalCostUSD += g.Cost
		summary.TotalTokensComp += g.TokensCompletion
		if g.promptTokensKnown() {
			promptTokensTotal += g.TokensPrompt
		} else {
			promptTokensUnknown++
		}
		if !g.CacheCountsKnown {
			cachedTokensUnknown++
			continue
		}
		cachedTokensTotal += g.CachedTokens
	}
	if promptTokensUnknown == 0 {
		summary.TotalTokensPrompt = &promptTokensTotal
	} else {
		summary.PromptTokensUnknownRecords = promptTokensUnknown
	}
	if cachedTokensUnknown == 0 {
		summary.TotalCachedTokens = &cachedTokensTotal
	} else {
		summary.CachedTokensUnknownRecords = cachedTokensUnknown
	}
	sort.Slice(mergedGens, func(i, j int) bool {
		if mergedGens[i].CreatedAt.Equal(mergedGens[j].CreatedAt) {
			return mergedGens[i].GenerationID < mergedGens[j].GenerationID
		}
		return mergedGens[i].CreatedAt.Before(mergedGens[j].CreatedAt)
	})
	summary.GenerationsCount = len(mergedGens)

	// Atomically write openrouter_generations.jsonl
	if err := atomicWriteJSONL(opts.DurableDir, generationsFilename, mergedGens); err != nil {
		cause := fmt.Errorf("failed writing generations: %w", err)
		return persistSyncFailure(opts.DurableDir, summary, prior, now, ClassifySyncError(cause), "storage", "error", false, cause)
	}

	// 4. Session Reconciliation if requested
	if opts.Reconcile {
		obs := opts.Observations
		if obs == nil {
			obs = local.Scan(local.Options{Since: opts.Since}).Observations
		}
		recon, err := ReconcileSessions(mergedGens, obs)
		if err == nil {
			summary.Reconciliation = recon
		}
	}

	successAt := now
	summary.LastAttemptAt = now
	summary.LastSuccessAt = &successAt
	summary.ConsecutiveFailures = 0
	summary.Incomplete = false
	summary.Truncated = false
	if len(componentFailures) > 0 {
		// Key/activity failures are non-fatal to the generations sync, as
		// before, but are no longer silent: the sanitized category and partial
		// status are persisted and surfaced.
		summary.Status = "partial_error"
		summary.LastErrorCategory = componentFailures[0].category
		summary.LastErrorComponent = componentFailures[0].component
	} else {
		summary.Status = "success"
		summary.LastErrorCategory = ""
		summary.LastErrorComponent = ""
	}

	// Atomically write openrouter_sync.json
	if err := atomicWriteJSON(opts.DurableDir, syncSummaryFilename, summary); err != nil {
		return summary, fmt.Errorf("failed writing sync summary: %w", err)
	}

	return summary, nil
}

func readExistingGenerations(path string) []*UpstreamGeneration {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var res []*UpstreamGeneration
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var g UpstreamGeneration
		if err := json.Unmarshal(line, &g); err == nil && g.GenerationID != "" {
			res = append(res, &g)
		}
	}
	return res
}

func atomicWriteJSONL(dir, filename string, items []*UpstreamGeneration) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	targetPath := filepath.Join(dir, filename)

	tmp, err := os.CreateTemp(dir, fmt.Sprintf(".%s-tmp-*", filename))
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	w := bufio.NewWriter(tmp)
	for _, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			continue
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), targetPath)
}

func atomicWriteJSON(dir, filename string, v any) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	targetPath := filepath.Join(dir, filename)

	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, fmt.Sprintf(".%s-tmp-*", filename))
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), targetPath)
}

// SyncHealth is the sanitized health of background account sync. Status is
// one of never, ok, stale, incomplete, or error. It never carries raw error
// text, credentials, or response IDs.
type SyncHealth struct {
	Status              string     `json:"status"`
	LastAttemptAt       *time.Time `json:"last_attempt_at,omitempty"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	LastErrorCategory   string     `json:"last_error_category,omitempty"`
	LastErrorComponent  string     `json:"last_error_component,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures,omitempty"`
	Incomplete          bool       `json:"incomplete,omitempty"`
}

// AutoSyncer manages continuous, non-blocking upstream synchronization.
type AutoSyncer struct {
	mu                  sync.Mutex
	opts                SyncOptions
	interval            time.Duration
	lastSync            time.Time
	lastAttempt         time.Time
	lastErrorCategory   string
	lastErrorComponent  string
	consecutiveFailures int
	incomplete          bool
	syncing             bool
	lastResult          *SyncSummary
	resultHandler       func(*SyncSummary, error)
}

// NewAutoSyncer creates an AutoSyncer with the given options and cadence.
func NewAutoSyncer(opts SyncOptions, interval time.Duration) *AutoSyncer {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	return &AutoSyncer{
		opts:     opts,
		interval: interval,
	}
}

// SetResultHandler registers an optional observer for sync outcomes. It is
// called outside the auto-syncer lock with already-sanitized summary/error
// values, so command wiring can surface non-success states in daemon logs.
func (s *AutoSyncer) SetResultHandler(fn func(*SyncSummary, error)) {
	s.mu.Lock()
	s.resultHandler = fn
	s.mu.Unlock()
}

func (s *AutoSyncer) loadPersistedHealthLocked() {
	if !s.lastAttempt.IsZero() || !s.lastSync.IsZero() || s.lastResult != nil {
		return
	}
	dir := resolveProviderDurableDir(s.opts.DurableDir)
	if summary := readSyncSummaryFile(dir); summary != nil {
		s.applySummaryLocked(summary)
	}
}

func (s *AutoSyncer) applySummaryLocked(summary *SyncSummary) {
	s.lastResult = summary
	if !summary.LastAttemptAt.IsZero() {
		s.lastAttempt = summary.LastAttemptAt
	} else if !summary.SyncedAt.IsZero() {
		s.lastAttempt = summary.SyncedAt
	}
	if summary.LastSuccessAt != nil {
		s.lastSync = *summary.LastSuccessAt
	} else if !summary.SyncedAt.IsZero() && summary.Status != "error" && summary.Status != "incomplete" {
		s.lastSync = summary.SyncedAt
	}
	s.lastErrorCategory = summary.LastErrorCategory
	s.lastErrorComponent = summary.LastErrorComponent
	s.consecutiveFailures = summary.ConsecutiveFailures
	s.incomplete = summary.Incomplete
}

// LastSyncTime returns when the last successful sync occurred. When this
// process has not synced yet it reads the persisted summary so a restart does
// not forget the last known good fresh instant.
func (s *AutoSyncer) LastSyncTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadPersistedHealthLocked()
	return s.lastSync
}

// LastResult returns the most recent sync summary, including a failure summary
// that records sanitized error health while preserving prior successful data.
func (s *AutoSyncer) LastResult() *SyncSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadPersistedHealthLocked()
	return s.lastResult
}

// Health returns the current sanitized sync health. A failed attempt is
// reported as error; a last success older than two intervals is reported as
// stale instead of being silently treated as fresh.
func (s *AutoSyncer) Health(now time.Time) SyncHealth {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadPersistedHealthLocked()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	h := SyncHealth{
		LastErrorCategory:   s.lastErrorCategory,
		LastErrorComponent:  s.lastErrorComponent,
		ConsecutiveFailures: s.consecutiveFailures,
		Incomplete:          s.incomplete,
	}
	if !s.lastAttempt.IsZero() {
		t := s.lastAttempt
		h.LastAttemptAt = &t
	}
	if !s.lastSync.IsZero() {
		t := s.lastSync
		h.LastSuccessAt = &t
	}
	switch {
	case s.lastAttempt.IsZero() && s.lastSync.IsZero() && s.lastErrorCategory == "":
		h.Status = "never"
	case s.incomplete:
		h.Status = "incomplete"
	case s.lastErrorCategory != "":
		h.Status = "error"
	case s.lastSync.IsZero() || (!s.lastAttempt.IsZero() && s.lastAttempt.After(s.lastSync)):
		h.Status = "error"
	case now.Sub(s.lastSync) > 2*s.interval:
		h.Status = "stale"
	default:
		h.Status = "ok"
	}
	return h
}

// SyncAsync triggers an asynchronous background sync if not already running and if due (or force=true).
// It returns immediately without blocking.
func (s *AutoSyncer) SyncAsync(ctx context.Context, force bool) bool {
	s.mu.Lock()
	if s.syncing {
		s.mu.Unlock()
		return false
	}
	if !force && !s.lastSync.IsZero() && time.Since(s.lastSync) < s.interval {
		s.mu.Unlock()
		return false
	}
	s.syncing = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.syncing = false
			s.mu.Unlock()
		}()

		opts := s.opts
		opts.Reconcile = true

		durableDir := resolveProviderDurableDir(opts.DurableDir)
		if prev := readSyncSummaryFile(durableDir); prev != nil {
			if last := priorSuccessTime(prev); last != nil && !last.IsZero() {
				opts.Since = last.Add(-2 * time.Hour)
			}
		}

		syncCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		res, err := SyncOpenRouter(syncCtx, opts)
		s.mu.Lock()
		if res != nil {
			s.applySummaryLocked(res)
		} else if err != nil {
			s.lastAttempt = time.Now().UTC()
			s.lastErrorCategory = ClassifySyncError(err)
			s.consecutiveFailures++
		}
		handler := s.resultHandler
		s.mu.Unlock()
		if handler != nil && (err != nil || (res != nil && res.Status != "success")) {
			handler(res, err)
		}
	}()

	return true
}

// StartAutoLoop starts a background goroutine that continually syncs at the configured interval.
// Returns a stop function.
func (s *AutoSyncer) StartAutoLoop(ctx context.Context) func() {
	s.SyncAsync(ctx, true)

	ticker := time.NewTicker(s.interval)
	stopCh := make(chan struct{})

	go func() {
		for {
			select {
			case <-ticker.C:
				s.SyncAsync(ctx, false)
			case <-stopCh:
				ticker.Stop()
				return
			case <-ctx.Done():
				ticker.Stop()
				return
			}
		}
	}()

	return func() {
		close(stopCh)
	}
}
