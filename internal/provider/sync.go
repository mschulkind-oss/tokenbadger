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

// Fetch provenance source and completeness/coverage labels. They are stable
// string values so persisted JSONL and sync summaries can be read by older and
// newer binaries alike: an absent label means unknown coverage, never complete.
const (
	FetchSourceOpenRouterAnalytics = "openrouter_analytics_query"
	CoverageComplete               = "complete"
	CoverageIncomplete             = "incomplete"
	CoverageTruncated              = "truncated"
	CoverageMismatch               = "id_set_mismatch"
	CoverageInconsistent           = "inconsistent"
	CoverageUnknown                = "unknown"
)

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
	// FetchSource, FetchCoverage, and FetchedAt label the analytics fetch
	// that produced this row. They are optional and additive: records
	// persisted before this provenance existed carry no labels and mean
	// unknown coverage, never a fabricated complete fetch.
	FetchSource   string     `json:"fetch_source,omitempty"`
	FetchCoverage string     `json:"fetch_coverage,omitempty"`
	FetchedAt     *time.Time `json:"fetched_at,omitempty"`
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
	// PromptTokensReported records that the analytics row carried tokens_prompt
	// even if cached_tokens was absent, so a genuine zero prompt count is not
	// discarded by promptTokensKnown.
	PromptTokensReported bool `json:"prompt_tokens_reported,omitempty"`
	CacheCountsReported  bool `json:"cache_counts_reported,omitempty"`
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
	return !g.tokensPromptAbsent && (g.TokensPrompt != 0 || g.PromptTokensReported || g.CacheCountsReported)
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
	TotalUpstreamGenerations int `json:"total_upstream_generations"`
	MatchedTurns             int `json:"matched_turns"`
	// NormalMatchedTurns counts exact generation-ID matches whose local
	// observation carries nonzero usage or cost.
	NormalMatchedTurns int `json:"normal_matched_turns,omitempty"`
	// ZeroLocalUsageMatches counts exact generation-ID matches where no
	// nonzero local usage or cost was observed, including observations whose
	// counters or cost are absent/unavailable (for example, a provider-billed
	// abort recorded locally without usage).
	ZeroLocalUsageMatches int `json:"zero_local_usage_matches,omitempty"`
	// ZeroLocalUsageMatchCostUSD is the upstream billed cost of those
	// zero-local-usage matches.
	ZeroLocalUsageMatchCostUSD float64 `json:"zero_local_usage_match_cost_usd,omitempty"`
	// ProviderOnlyUnmatched mirrors UnmatchedUpstream with an explicit
	// provider-only classification for consumers. It must be incremented
	// wherever UnmatchedUpstream is incremented; ClassificationConsistent
	// verifies the duplicate.
	ProviderOnlyUnmatched   int                  `json:"provider_only_unmatched,omitempty"`
	UnmatchedUpstream       int                  `json:"unmatched_upstream"`
	BackfilledTurns         int                  `json:"backfilled_turns"`
	TotalLocalEstimatedCost float64              `json:"total_local_estimated_cost"`
	TotalUpstreamBilledCost float64              `json:"total_upstream_billed_cost"`
	CostVarianceUSD         float64              `json:"cost_variance_usd"`
	CostVariancePercent     float64              `json:"cost_variance_percent"`
	AdherenceStats          ProviderAdherence    `json:"adherence_stats"`
	Details                 []TurnReconciliation `json:"details,omitempty"`
}

// ClassificationConsistent reports whether the classification counts agree
// with the base match/unmatched counts. Summaries written before the
// classification fields existed unmarshal with zeroed classification counts
// and fail this check whenever any match or unmatched row exists, so text
// output can omit the breakdown instead of printing invented zeros.
func (r *ReconciliationResult) ClassificationConsistent() bool {
	if r == nil {
		return false
	}
	return r.NormalMatchedTurns+r.ZeroLocalUsageMatches == r.MatchedTurns &&
		r.ProviderOnlyUnmatched == r.UnmatchedUpstream
}

// AnalyticsQueryMetadata records the completeness and fetch provenance fields
// for one POST /api/v1/analytics/query request. Optional fields stay nil when
// the upstream response did not report them, so an absent value is never
// rendered as a reassuring false or zero. TotalRequestCount is the upstream
// total_request_count (all attempts, including failed attempts with no
// generation row) when the response or row carries it; absent means unknown.
type AnalyticsQueryMetadata struct {
	Start             time.Time  `json:"start"`
	End               time.Time  `json:"end"`
	Dimension         string     `json:"dimension,omitempty"`
	RowCount          *int       `json:"row_count,omitempty"`
	Truncated         *bool      `json:"truncated,omitempty"`
	IDSetMatch        *bool      `json:"id_set_match,omitempty"`
	QueryTimeMS       *int64     `json:"query_time_ms,omitempty"`
	TotalRequestCount *int64     `json:"total_request_count,omitempty"`
	FetchedAt         *time.Time `json:"fetched_at,omitempty"`
	FetchSource       string     `json:"fetch_source,omitempty"`
	Coverage          string     `json:"coverage,omitempty"`
}

// AnalyticsAttemptsMetadata records the best-effort total_request_count
// provenance query for one analytics window. It is additive: failure to fetch
// it never changes sync status or prior data, and an absent block means the
// attempt denominator is unknown.
type AnalyticsAttemptsMetadata struct {
	Start             time.Time  `json:"start"`
	End               time.Time  `json:"end"`
	RowCount          *int       `json:"row_count,omitempty"`
	Truncated         *bool      `json:"truncated,omitempty"`
	TotalRequestCount *int64     `json:"total_request_count,omitempty"`
	FetchedAt         *time.Time `json:"fetched_at,omitempty"`
	FetchSource       string     `json:"fetch_source,omitempty"`
	Coverage          string     `json:"coverage,omitempty"`
}

// AnalyticsSyncMetadata records the requested analytics window, per-query
// completeness, and fetch provenance for one sync attempt. WindowComplete is
// nil (and Coverage is unknown) on summaries written before this metadata
// existed and false (incomplete) when the analytics fetch failed or was
// incomplete.
type AnalyticsSyncMetadata struct {
	WindowStart    time.Time                  `json:"window_start"`
	WindowEnd      time.Time                  `json:"window_end"`
	Queries        []AnalyticsQueryMetadata   `json:"queries,omitempty"`
	TotalFetched   int                        `json:"total_fetched"`
	WindowComplete *bool                      `json:"window_complete,omitempty"`
	FetchedAt      *time.Time                 `json:"fetched_at,omitempty"`
	FetchSource    string                     `json:"fetch_source,omitempty"`
	Coverage       string                     `json:"coverage,omitempty"`
	Attempts       *AnalyticsAttemptsMetadata `json:"attempts,omitempty"`
}

// analyticsQueryCoverageLabel derives the explicit coverage label for one
// query from its upstream completeness flags. Absent flags stay unknown.
func analyticsQueryCoverageLabel(q AnalyticsQueryMetadata) string {
	if q.Truncated != nil && *q.Truncated {
		return CoverageTruncated
	}
	if q.IDSetMatch != nil && !*q.IDSetMatch {
		return CoverageMismatch
	}
	if q.Truncated != nil && !*q.Truncated && q.IDSetMatch != nil && *q.IDSetMatch {
		return CoverageComplete
	}
	return CoverageUnknown
}

// timePtr returns a pointer to t for optional JSON timestamps, so a zero
// value is omitted instead of serialized as a misleading year-0001 instant.
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// analyticsSyncCoverageLabel maps WindowComplete to its explicit label.
func analyticsSyncCoverageLabel(complete *bool) string {
	if complete == nil {
		return CoverageUnknown
	}
	if *complete {
		return CoverageComplete
	}
	return CoverageIncomplete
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
	// ComponentErrors preserves every failed component of the attempt, sorted
	// deterministically; LastErrorCategory/Component name the primary failure.
	LastAttemptAt       time.Time              `json:"last_attempt_at,omitempty"`
	LastSuccessAt       *time.Time             `json:"last_success_at,omitempty"`
	LastErrorCategory   string                 `json:"last_error_category,omitempty"`
	LastErrorComponent  string                 `json:"last_error_component,omitempty"`
	ComponentErrors     []SyncComponentFailure `json:"component_errors,omitempty"`
	ConsecutiveFailures int                    `json:"consecutive_failures,omitempty"`
	Incomplete          bool                   `json:"incomplete,omitempty"`
	Truncated           bool                   `json:"truncated,omitempty"`

	// AnalyticsMetadata records the requested analytics window, per-query row
	// counts/truncation/ID-set match/query time, and total generations fetched
	// by this sync attempt. It is omitted on summaries written before the
	// metadata existed; readers must treat that absence as unknown coverage,
	// not as a complete window.
	AnalyticsMetadata *AnalyticsSyncMetadata `json:"analytics_metadata,omitempty"`
}

// DefaultSyncTimeout bounds one sync attempt when the caller does not set a
// shorter context deadline or SyncOptions.Timeout. Historical backfills need
// several minutes, so this stays well above a single request timeout while
// still bounding worker execution.
const DefaultSyncTimeout = 10 * time.Minute

// SyncOptions configures the sync engine.
type SyncOptions struct {
	Since          time.Time
	ReconcileSince time.Time
	Reconcile      bool
	DurableDir     string
	Observations   []local.Observation
	ScanOptions    *local.Options
	OpenRouterURL  string
	APIKey         string
	ManagementKey  string
	Lookup         func(string) string
	Client         HTTPClient
	// Timeout bounds the whole SyncOpenRouter attempt. Zero uses the caller's
	// context alone for direct callers, while AutoSyncer substitutes
	// DefaultSyncTimeout so background syncs are never unbounded.
	Timeout time.Duration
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
// apiKey falls back to a management key (management keys are accepted where an
// ordinary key is), but mgmtKey never falls back to OPENROUTER_API_KEY: the
// activity and analytics endpoints require an explicit management key, and
// inferring one from an ordinary key would turn a missing capability into an
// auth error.
func ResolveOpenRouterKeys(lookup func(string) string, _ ...string) (apiKey, mgmtKey string) {
	if lookup == nil {
		lookup = os.Getenv
	}
	apiKey = lookup("OPENROUTER_API_KEY")
	mgmtKey = lookup("OPENROUTER_MANAGEMENT_KEY")

	if apiKey == "" {
		apiKey = mgmtKey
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
	SyncComponentStorage   = "storage"
)

// SyncComponentFailure is one sanitized failed component of an account-sync
// attempt. It never carries raw error text, credentials, or response IDs.
type SyncComponentFailure struct {
	Component string `json:"component"`
	Category  string `json:"category"`
}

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

// errMissingManagementKey reports that a management-only endpoint was not
// called because OPENROUTER_MANAGEMENT_KEY is unset. It classifies as
// missing_key rather than auth so a missing capability is not reported as a
// rejected credential.
var errMissingManagementKey = errors.New("no OpenRouter management key found; set OPENROUTER_MANAGEMENT_KEY")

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
	if errors.Is(err, errMissingManagementKey) {
		return SyncErrorMissingKey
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
	gens, _, err := FetchAnalyticsGenerationsWithMetadata(ctx, client, baseURL, key, since, until)
	return gens, err
}

// FetchAnalyticsGenerationsWithMetadata is FetchAnalyticsGenerations plus the
// query completeness metadata for the attempt. Metadata is returned even on
// error so callers can persist what was requested and how far the fetch got.
func FetchAnalyticsGenerationsWithMetadata(ctx context.Context, client HTTPClient, baseURL, key string, since, until time.Time) ([]*UpstreamGeneration, *AnalyticsSyncMetadata, error) {
	return fetchAnalyticsGenerationsWithProgress(ctx, client, baseURL, key, since, until, nil, nil)
}

// analyticsLeafCallback observes each fully joined leaf in chronological order
// so a caller can persist completed progress before the next leaf is queried.
type analyticsLeafCallback func(start, end time.Time, gens []*UpstreamGeneration) error

func fetchAnalyticsGenerationsWithProgress(ctx context.Context, client HTTPClient, baseURL, key string, since, until time.Time, seed map[string]*UpstreamGeneration, onLeaf analyticsLeafCallback) ([]*UpstreamGeneration, *AnalyticsSyncMetadata, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/analytics/query"
	budget := &analyticsFetchBudget{remaining: maxAnalyticsRequests}
	byID := make(map[string]*UpstreamGeneration)
	for id, g := range seed {
		if g != nil && g.GenerationID != "" {
			byID[id] = g
		}
	}
	meta := &AnalyticsSyncMetadata{
		WindowStart:  since.UTC(),
		WindowEnd:    until.UTC(),
		TotalFetched: len(byID),
		FetchSource:  FetchSourceOpenRouterAnalytics,
	}
	if err := fetchAnalyticsRange(ctx, client, u, key, since, until, 0, budget, byID, meta, onLeaf); err != nil {
		complete := false
		meta.WindowComplete = &complete
		meta.Coverage = analyticsSyncCoverageLabel(meta.WindowComplete)
		fetchedAt := time.Now().UTC()
		meta.FetchedAt = &fetchedAt
		return nil, meta, err
	}
	gens := make([]*UpstreamGeneration, 0, len(byID))
	for _, g := range byID {
		gens = append(gens, g)
	}
	sort.Slice(gens, func(i, j int) bool {
		return gens[i].GenerationID < gens[j].GenerationID
	})
	complete := true
	meta.WindowComplete = &complete
	meta.Coverage = analyticsSyncCoverageLabel(meta.WindowComplete)
	fetchedAt := time.Now().UTC()
	meta.FetchedAt = &fetchedAt
	meta.TotalFetched = len(gens)
	return gens, meta, nil
}

// fetchAnalyticsAttempts queries the upstream total_request_count metric
// family for the sync window. It is best-effort provenance: errors return nil
// and never affect sync status, while a truncated window returns a metadata
// block explicitly labeled truncated with no partial total.
func fetchAnalyticsAttempts(ctx context.Context, client HTTPClient, baseURL, key string, since, until time.Time) *AnalyticsAttemptsMetadata {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/analytics/query"
	budget := &analyticsFetchBudget{remaining: maxAnalyticsRequests}
	meta := &AnalyticsAttemptsMetadata{
		Start:       since.UTC(),
		End:         until.UTC(),
		FetchSource: FetchSourceOpenRouterAnalytics,
	}
	var total int64
	var rowCount int
	var walk func(s, e time.Time) error
	walk = func(s, e time.Time) error {
		if e.Sub(s) > maxAnalyticsQueryWindow {
			mid := s.Add(e.Sub(s) / 2)
			if err := walk(s, mid); err != nil {
				return err
			}
			return walk(mid, e)
		}
		if !budget.take() {
			return errors.New("request budget exhausted")
		}
		reqBody := map[string]any{
			"metrics":     []string{"total_request_count"},
			"dimensions":  []string{"model", "provider"},
			"granularity": "day",
			"limit":       analyticsQueryLimit,
			"time_range": map[string]string{
				"start": s.UTC().Format(time.RFC3339),
				"end":   e.UTC().Format(time.RFC3339),
			},
		}
		b, _ := json.Marshal(reqBody)
		var resp map[string]any
		if err := makeHTTPRequest(ctx, client, "POST", u, key, b, &resp); err != nil {
			return err
		}
		data, ok := resp["data"].(map[string]any)
		if !ok {
			return errors.New("incomplete analytics data")
		}
		rawRows, ok := data["data"].([]any)
		if !ok {
			return errors.New("incomplete analytics rows")
		}
		rc, truncated := analyticsQueryCompleteness(data, len(rawRows))
		if truncated != nil && *truncated {
			return ErrAnalyticsTruncated
		}
		if rc == nil || truncated == nil {
			return errors.New("unknown analytics completeness")
		}
		for _, raw := range rawRows {
			row, ok := raw.(map[string]any)
			if !ok {
				return errors.New("invalid analytics row")
			}
			v, exists := row["total_request_count"]
			if !exists {
				return errors.New("analytics row missing total_request_count")
			}
			n, ok := parseIntMetricPresent(v)
			if !ok {
				return errors.New("invalid total_request_count")
			}
			total += n
		}
		rowCount += *rc
		return nil
	}
	err := walk(since, until)
	fetchedAt := time.Now().UTC()
	meta.FetchedAt = &fetchedAt
	if err != nil {
		if errors.Is(err, ErrAnalyticsTruncated) {
			t := true
			meta.Truncated = &t
			meta.Coverage = CoverageTruncated
			return meta
		}
		return nil
	}
	f := false
	meta.Truncated = &f
	meta.RowCount = &rowCount
	meta.TotalRequestCount = &total
	meta.Coverage = CoverageComplete
	return meta
}

func fetchAnalyticsRange(ctx context.Context, client HTTPClient, targetURL, key string, since, until time.Time, depth int, budget *analyticsFetchBudget, out map[string]*UpstreamGeneration, meta *AnalyticsSyncMetadata, onLeaf analyticsLeafCallback) error {
	// Generation queries reject ranges longer than 31 days outright. Split
	// those before asking so historical backfill never depends on a server
	// error to make progress.
	if until.Sub(since) > maxAnalyticsQueryWindow {
		mid := since.Add(until.Sub(since) / 2)
		if err := fetchAnalyticsRange(ctx, client, targetURL, key, since, mid, depth, budget, out, meta, onLeaf); err != nil {
			return err
		}
		return fetchAnalyticsRange(ctx, client, targetURL, key, mid, until, depth, budget, out, meta, onLeaf)
	}

	// The API accepts at most three dimensions. Fetch generation_id paired with
	// each of provider/model/session_id and join only when all three agree.
	gens, truncated, err := requestAnalyticsPairwiseTracked(ctx, client, targetURL, key, since, until, budget, meta)
	if err != nil {
		return err
	}
	if !truncated {
		for _, g := range gens {
			if g != nil && g.GenerationID != "" {
				out[g.GenerationID] = g
			}
		}
		meta.TotalFetched = len(out)
		if onLeaf != nil {
			if err := onLeaf(since, until, gens); err != nil {
				return err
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
	if err := fetchAnalyticsRange(ctx, client, targetURL, key, since, mid, depth+1, budget, out, meta, onLeaf); err != nil {
		return err
	}
	return fetchAnalyticsRange(ctx, client, targetURL, key, mid, until, depth+1, budget, out, meta, onLeaf)
}

func analyticsMetricsAgree(a, b map[string]any) bool {
	for _, key := range []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"} {
		av, aok := a[key]
		bv, bok := b[key]
		if aok != bok {
			return false
		}
		if !aok {
			continue
		}
		if key == "total_usage" {
			if math.Abs(parseFloatMetric(av)-parseFloatMetric(bv)) > 1e-12 {
				return false
			}
		} else if parseIntMetric(av) != parseIntMetric(bv) {
			return false
		}
	}
	return true
}

// analyticsQueryCompleteness extracts the upstream completeness fields for one
// query. RowCount is the rows actually returned; Truncated is nil when the
// response carries neither an explicit truncated flag nor a row_count check.
func analyticsQueryCompleteness(data map[string]any, rowCount int) (rows *int, truncated *bool) {
	rc := rowCount
	rows = &rc
	meta, ok := data["metadata"].(map[string]any)
	if !ok {
		if rowCount >= analyticsQueryLimit {
			t := true
			return rows, &t
		}
		return rows, nil
	}
	known := false
	t := false
	if v, exists := meta["truncated"]; exists {
		known = true
		b, ok := v.(bool)
		if !ok || b {
			t = true
		}
	}
	if v, exists := meta["row_count"]; exists {
		known = true
		if parseIntMetric(v) != int64(rowCount) {
			t = true
		}
	}
	if rowCount >= analyticsQueryLimit {
		known = true
		t = true
	}
	if !known {
		return rows, nil
	}
	return rows, &t
}

// analyticsQueryTotalRequestCount extracts the upstream total_request_count
// (all attempts, including failures without a generation row) from response
// metadata or from the rows themselves. It returns nil when the response did
// not report a trustworthy value, so absence stays unknown rather than zero.
func analyticsQueryTotalRequestCount(data map[string]any, rows []any) *int64 {
	if meta, ok := data["metadata"].(map[string]any); ok {
		if v, exists := meta["total_request_count"]; exists {
			if n, ok := parseIntMetricPresent(v); ok {
				return &n
			}
		}
	}
	var total int64
	present, missing := 0, 0
	invalid := false
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			missing++
			continue
		}
		v, exists := row["total_request_count"]
		if !exists || v == nil {
			missing++
			continue
		}
		n, ok := parseIntMetricPresent(v)
		if !ok {
			invalid = true
			continue
		}
		total += n
		present++
	}
	if present == 0 || missing > 0 || invalid {
		return nil
	}
	return &total
}

// requestAnalyticsPairwise preserves the original internal helper signature for
// callers that only need rows and completeness.
func requestAnalyticsPairwise(ctx context.Context, client HTTPClient, targetURL, key string, timeRange map[string]string, budget *analyticsFetchBudget) ([]*UpstreamGeneration, bool, error) {
	since, _ := time.Parse(time.RFC3339, timeRange["start"])
	until, _ := time.Parse(time.RFC3339, timeRange["end"])
	return requestAnalyticsPairwiseTracked(ctx, client, targetURL, key, since, until, budget, &AnalyticsSyncMetadata{
		WindowStart: since,
		WindowEnd:   until,
		FetchSource: FetchSourceOpenRouterAnalytics,
	})
}

func requestAnalyticsPairwiseTracked(ctx context.Context, client HTTPClient, targetURL, key string, since, until time.Time, budget *analyticsFetchBudget, tracker *AnalyticsSyncMetadata) ([]*UpstreamGeneration, bool, error) {
	dims := []string{"provider", "model", "session_id"}
	sets := make([]map[string]map[string]any, 3)
	timeRange := map[string]string{
		"start": since.UTC().Format(time.RFC3339),
		"end":   until.UTC().Format(time.RFC3339),
	}
	firstQueryIdx := len(tracker.Queries)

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
		tracker.Queries = append(tracker.Queries, AnalyticsQueryMetadata{
			Start:       since.UTC(),
			End:         until.UTC(),
			Dimension:   dim,
			FetchSource: FetchSourceOpenRouterAnalytics,
		})
		entryIdx := len(tracker.Queries) - 1
		var resp map[string]any
		queryStarted := time.Now()
		err := makeHTTPRequest(ctx, client, "POST", targetURL, key, b, &resp)
		queryMS := time.Since(queryStarted).Milliseconds()
		tracker.Queries[entryIdx].QueryTimeMS = &queryMS
		queryFetchedAt := time.Now().UTC()
		tracker.Queries[entryIdx].FetchedAt = &queryFetchedAt
		if err != nil {
			tracker.Queries[entryIdx].Coverage = analyticsQueryCoverageLabel(tracker.Queries[entryIdx])
			return nil, false, err
		}

		data, ok := resp["data"].(map[string]any)
		if !ok {
			tracker.Queries[entryIdx].Coverage = CoverageIncomplete
			return nil, false, errors.New("incomplete analytics data")
		}
		rows, ok := data["data"].([]any)
		if !ok {
			tracker.Queries[entryIdx].Coverage = CoverageIncomplete
			return nil, false, errors.New("incomplete analytics rows")
		}
		rowCount, truncatedFlag := analyticsQueryCompleteness(data, len(rows))
		tracker.Queries[entryIdx].RowCount = rowCount
		tracker.Queries[entryIdx].Truncated = truncatedFlag
		tracker.Queries[entryIdx].TotalRequestCount = analyticsQueryTotalRequestCount(data, rows)
		if analyticsResponseTruncated(data, len(rows)) {
			tracker.Queries[entryIdx].Coverage = analyticsQueryCoverageLabel(tracker.Queries[entryIdx])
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
	idSetsMatch := true
	for id := range sets[0] {
		if _, okM := sets[1][id]; !okM {
			idSetsMatch = false
			break
		}
		if _, okS := sets[2][id]; !okS {
			idSetsMatch = false
			break
		}
	}
	if idSetsMatch && (len(sets[0]) != len(sets[1]) || len(sets[0]) != len(sets[2])) {
		idSetsMatch = false
	}
	for i := firstQueryIdx; i < firstQueryIdx+len(dims) && i < len(tracker.Queries); i++ {
		tracker.Queries[i].IDSetMatch = &idSetsMatch
		tracker.Queries[i].Coverage = analyticsQueryCoverageLabel(tracker.Queries[i])
	}
	if !idSetsMatch {
		return nil, true, nil
	}

	var gens []*UpstreamGeneration
	fetchedAt := time.Now().UTC()
	for id, p := range sets[0] {
		m, okM := sets[1][id]
		s, okS := sets[2][id]
		if !okM || !okS || !analyticsMetricsAgree(p, m) || !analyticsMetricsAgree(p, s) {
			// The three pairwise queries agreed on IDs but disagreed on
			// metrics. Label the leaf inconsistent so the split reason is
			// visible rather than reported as a complete match.
			for i := firstQueryIdx; i < firstQueryIdx+len(dims) && i < len(tracker.Queries); i++ {
				tracker.Queries[i].Coverage = CoverageInconsistent
			}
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
			} else if dayStamp, ok := p["date__day"].(string); ok && dayStamp != "" {
				if t, err := time.Parse("2006-01-02", activityDate(dayStamp)); err == nil {
					createdAt = t.UTC()
				}
			}
		}

		gens = append(gens, &UpstreamGeneration{
			GenerationID:         id,
			Model:                model,
			Provider:             provider,
			SessionID:            sessionID,
			TokensPrompt:         prompt,
			TokensCompletion:     comp,
			CachedTokens:         cached,
			TotalTokens:          prompt + comp,
			Cost:                 cost,
			CreatedAt:            createdAt,
			FetchSource:          FetchSourceOpenRouterAnalytics,
			FetchCoverage:        CoverageComplete,
			FetchedAt:            &fetchedAt,
			CacheCountsKnown:     promptOK && cachedOK,
			PromptTokensReported: promptOK,
			CacheCountsReported:  promptOK && cachedOK,
			tokensPromptAbsent:   !promptOK,
			cachedTokensAbsent:   !cachedOK,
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

func obsLocalCost(o *local.Observation) float64 {
	if o.ActualUSD == nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(*o.ActualUSD), 64)
	if err != nil {
		return 0
	}
	return v
}

// obsLocalUsageZero reports whether no nonzero local usage counter was
// observed. Absent/unavailable counters are treated as unobserved rather than
// as proven zero, so they do not disqualify a row whose local cost is also
// zero or unavailable.
func obsLocalUsageZero(o *local.Observation) bool {
	for _, tok := range []local.Token{
		o.Tokens.Input, o.Tokens.Output, o.Tokens.CacheRead,
		o.Tokens.CacheWrite, o.Tokens.Reasoning, o.Tokens.Total,
	} {
		if tok.Value != nil && *tok.Value != 0 {
			return false
		}
	}
	return true
}

// observationIndex maps an exact protected observation ID to the first
// not-yet-consumed observation index, chaining duplicate IDs through next.
type observationIndex struct {
	head map[string]int // non-empty protected ID -> smallest observation index in chain
	next []int          // len(obs); -1 when no duplicate follows
}

// matchIdentity projects a local observation ID or raw upstream generation ID
// into the same one-way identity space used by local.Scan. Both sides use this
// key so raw upstream generation IDs match locally projected observations
// without storing raw IDs in caches or reconciliation output.
func matchIdentity(id string) string {
	return local.ProtectedIdentity(id)
}

// buildObservationIndex indexes observations in reverse so that duplicate IDs
// are consumed in ascending slice order, matching a forward linear scan.
func buildObservationIndex(obs []local.Observation) *observationIndex {
	idx := &observationIndex{
		head: make(map[string]int, len(obs)),
		next: make([]int, len(obs)),
	}
	for i := len(obs) - 1; i >= 0; i-- {
		id := matchIdentity(obs[i].ID)
		if id == "" {
			idx.next[i] = -1
			continue
		}
		if prev, ok := idx.head[id]; ok {
			idx.next[i] = prev
		} else {
			idx.next[i] = -1
		}
		idx.head[id] = i
	}
	return idx
}

// take consumes and returns the first unmatched observation with the exact
// non-empty projected ID, or nil when none remains.
func (idx *observationIndex) take(obs []local.Observation, id string) *local.Observation {
	id = matchIdentity(id)
	i, ok := idx.head[id]
	if !ok {
		return nil
	}
	if next := idx.next[i]; next >= 0 {
		idx.head[id] = next
	} else {
		delete(idx.head, id)
	}
	return &obs[i]
}

func earliestGenerationScanSince(gens []*UpstreamGeneration, fallback time.Time) time.Time {
	var earliest time.Time
	for _, g := range gens {
		if g == nil || g.CreatedAt.IsZero() {
			continue
		}
		if earliest.IsZero() || g.CreatedAt.Before(earliest) {
			earliest = g.CreatedAt
		}
	}
	if earliest.IsZero() {
		return fallback
	}
	return earliest.UTC().Add(-24 * time.Hour)
}

// ReconcileSessions reconciles upstream generation records with local.Scan observations.
func ReconcileSessions(gens []*UpstreamGeneration, obs []local.Observation) (*ReconciliationResult, error) {
	idx := buildObservationIndex(obs)
	matchedGens := make(map[string]bool)

	res := &ReconciliationResult{
		TotalUpstreamGenerations: len(gens),
		Details:                  make([]TurnReconciliation, 0, len(gens)),
	}

	// Step 1: Match by Generation ID
	for _, gen := range gens {
		if gen == nil || gen.GenerationID == "" {
			continue
		}
		o := idx.take(obs, gen.GenerationID)
		if o == nil {
			continue
		}
		matchedGens[matchIdentity(gen.GenerationID)] = true
		res.MatchedTurns++
		localCost := obsLocalCost(o)
		if localCost == 0 && obsLocalUsageZero(o) {
			res.ZeroLocalUsageMatches++
			res.ZeroLocalUsageMatchCostUSD += gen.Cost
		} else {
			res.NormalMatchedTurns++
		}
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
	}

	// Record unmatched generations without heuristic pairing (no local cache mutation).
	for _, gen := range gens {
		if gen == nil || matchedGens[matchIdentity(gen.GenerationID)] {
			continue
		}

		res.UnmatchedUpstream++
		res.ProviderOnlyUnmatched++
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
	syncSummaryFilename      = "openrouter_sync.json"
	generationsFilename      = "openrouter_generations.jsonl"
	syncProgressFilename     = "openrouter_sync_progress.json"
	syncProgressRowsFilename = "openrouter_sync_progress.jsonl"

	// DefaultGenerationsLogMaxBytes caps the active openrouter_generations.jsonl
	// file before older generations rotate to archive files.
	DefaultGenerationsLogMaxBytes int64 = 32 << 20
	// DefaultGenerationsLogMaxArchives bounds rotated
	// openrouter_generations.jsonl.N archive files retained on disk.
	DefaultGenerationsLogMaxArchives = 2
)

// syncProgress records the end of the last fully fetched analytics leaf. Rows
// for completed leaves are appended to syncProgressRowsFilename before this
// cursor advances, so an interrupted backfill resumes at the cursor instead of
// restarting from the requested since timestamp.
type syncProgress struct {
	WindowStart time.Time `json:"window_start"`
	Cursor      time.Time `json:"cursor"`
}

func readSyncProgress(dir string) *syncProgress {
	data, err := os.ReadFile(filepath.Join(dir, syncProgressFilename))
	if err != nil {
		return nil
	}
	var progress syncProgress
	if err := json.Unmarshal(data, &progress); err != nil {
		return nil
	}
	if progress.WindowStart.IsZero() || progress.Cursor.IsZero() {
		return nil
	}
	return &progress
}

func appendSyncProgressRows(dir string, gens []*UpstreamGeneration) error {
	if len(gens) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, syncProgressRowsFilename), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, g := range gens {
		if g == nil || g.GenerationID == "" {
			continue
		}
		b, err := json.Marshal(g)
		if err != nil {
			continue
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func clearSyncProgress(dir string) {
	_ = os.Remove(filepath.Join(dir, syncProgressFilename))
	_ = os.Remove(filepath.Join(dir, syncProgressRowsFilename))
}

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
// with the sanitized cause. Every component failure of the attempt is retained
// in ComponentErrors; the deterministic primary one fills
// LastErrorCategory/Component.
func persistSyncFailure(dir string, summary, prior *SyncSummary, started time.Time, failures []syncComponentError, status string, incomplete bool, cause error) (*SyncSummary, error) {
	category, component := primaryComponentFailure(failures)
	summary.Status = status
	summary.LastAttemptAt = started
	summary.LastErrorCategory = category
	summary.LastErrorComponent = component
	summary.ComponentErrors = componentFailureList(failures)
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
	if err := atomicWriteJSON(dir, syncSummaryFilename, compactSyncSummaryForDisk(summary)); err != nil {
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

func syncComponentOrder(component string) int {
	switch component {
	case SyncComponentKey:
		return 0
	case SyncComponentActivity:
		return 1
	case SyncComponentAnalytics:
		return 2
	case SyncComponentStorage:
		return 3
	default:
		return 4
	}
}

func syncComponentPrimaryRank(component string) int {
	switch component {
	case SyncComponentAnalytics, SyncComponentStorage:
		return 0
	case SyncComponentKey:
		return 1
	case SyncComponentActivity:
		return 2
	default:
		return 3
	}
}

// componentFailureList returns the sanitized, deterministically ordered list of
// component failures for persistence and health reporting.
func componentFailureList(failures []syncComponentError) []SyncComponentFailure {
	if len(failures) == 0 {
		return nil
	}
	ordered := append([]syncComponentError(nil), failures...)
	sort.SliceStable(ordered, func(i, j int) bool {
		iOrder, jOrder := syncComponentOrder(ordered[i].component), syncComponentOrder(ordered[j].component)
		if iOrder != jOrder {
			return iOrder < jOrder
		}
		if ordered[i].component != ordered[j].component {
			return ordered[i].component < ordered[j].component
		}
		return ordered[i].category < ordered[j].category
	})
	out := make([]SyncComponentFailure, 0, len(ordered))
	for _, failure := range ordered {
		out = append(out, SyncComponentFailure{Component: failure.component, Category: failure.category})
	}
	return out
}

func primaryComponentFailure(failures []syncComponentError) (category, component string) {
	if len(failures) == 0 {
		return "", ""
	}
	primary := failures[0]
	primaryRank := syncComponentPrimaryRank(primary.component)
	for _, failure := range failures[1:] {
		rank := syncComponentPrimaryRank(failure.component)
		if rank < primaryRank || (rank == primaryRank && syncComponentOrder(failure.component) < syncComponentOrder(primary.component)) {
			primary = failure
			primaryRank = rank
		}
	}
	return primary.category, primary.component
}

func SyncOpenRouter(ctx context.Context, opts SyncOptions) (*SyncSummary, error) {
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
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
		complete := false
		summary := &SyncSummary{
			SyncedAt:        now,
			Since:           since,
			GenerationsFile: genFile,
			AnalyticsMetadata: &AnalyticsSyncMetadata{
				WindowStart:    since.UTC(),
				WindowEnd:      now.UTC(),
				WindowComplete: &complete,
				Coverage:       analyticsSyncCoverageLabel(&complete),
				FetchedAt:      timePtr(now.UTC()),
				FetchSource:    FetchSourceOpenRouterAnalytics,
			},
		}
		failures := []syncComponentError{{component: SyncComponentKey, category: SyncErrorMissingKey, err: err}}
		return persistSyncFailure(opts.DurableDir, summary, prior, now, failures, "error", false, err)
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

	// 2. GET /api/v1/activity (management key only)
	if mgmtKey == "" {
		recordComponentFailure(SyncComponentActivity, errMissingManagementKey)
		if prior != nil {
			summary.Activity = prior.Activity
		}
	} else if activity, err := FetchActivity(ctx, opts.Client, opts.OpenRouterURL, mgmtKey, since); err == nil {
		summary.Activity = activity
	} else {
		recordComponentFailure(SyncComponentActivity, err)
		if prior != nil {
			summary.Activity = prior.Activity
		}
	}

	// 3. POST /api/v1/analytics/query (management key only)
	var gens []*UpstreamGeneration
	var analyticsErr error
	if mgmtKey == "" {
		analyticsErr = errMissingManagementKey
		complete := false
		summary.AnalyticsMetadata = &AnalyticsSyncMetadata{
			WindowStart:    since.UTC(),
			WindowEnd:      now.UTC(),
			WindowComplete: &complete,
			Coverage:       analyticsSyncCoverageLabel(&complete),
			FetchedAt:      timePtr(now.UTC()),
			FetchSource:    FetchSourceOpenRouterAnalytics,
		}
	} else {
		// Resume an interrupted historical backfill only when the saved window
		// start matches the requested start and the cursor still precedes the
		// new end. A later (narrower) since may fall inside the saved window;
		// resuming then would seed rows that predate the requested start, so
		// any mismatched window discards stale progress instead of mixing it in.
		seed := make(map[string]*UpstreamGeneration)
		fetchSince := since
		progressStart := since.UTC()
		if progress := readSyncProgress(opts.DurableDir); progress != nil {
			rows, err := readExistingGenerations(filepath.Join(opts.DurableDir, syncProgressRowsFilename))
			if err == nil && since.Equal(progress.WindowStart) && since.Before(progress.Cursor) &&
				progress.Cursor.Before(now) && len(rows) > 0 {
				for _, g := range rows {
					if g != nil && g.GenerationID != "" {
						seed[g.GenerationID] = g
					}
				}
				fetchSince = progress.Cursor
				progressStart = progress.WindowStart.UTC()
			} else {
				clearSyncProgress(opts.DurableDir)
			}
		} else {
			_ = os.Remove(filepath.Join(opts.DurableDir, syncProgressRowsFilename))
		}
		onLeaf := func(_, leafEnd time.Time, leafGens []*UpstreamGeneration) error {
			if err := appendSyncProgressRows(opts.DurableDir, leafGens); err != nil {
				return fmt.Errorf("failed persisting analytics progress: %w", err)
			}
			return atomicWriteJSON(opts.DurableDir, syncProgressFilename, syncProgress{
				WindowStart: progressStart,
				Cursor:      leafEnd.UTC(),
			})
		}
		var analyticsMeta *AnalyticsSyncMetadata
		gens, analyticsMeta, analyticsErr = fetchAnalyticsGenerationsWithProgress(ctx, opts.Client, opts.OpenRouterURL, mgmtKey, fetchSince, now, seed, onLeaf)
		if analyticsMeta != nil {
			analyticsMeta.WindowStart = since.UTC()
		}
		summary.AnalyticsMetadata = analyticsMeta
	}
	if analyticsErr != nil {
		recordComponentFailure(SyncComponentAnalytics, analyticsErr)
		status := "error"
		incomplete := false
		cause := fmt.Errorf("analytics query failed: %w", analyticsErr)
		if errors.Is(analyticsErr, ErrAnalyticsTruncated) {
			status = "incomplete"
			incomplete = true
			cause = fmt.Errorf("analytics query incomplete: %w", analyticsErr)
		}
		return persistSyncFailure(opts.DurableDir, summary, prior, now, componentFailures, status, incomplete, cause)
	}
	if summary.AnalyticsMetadata != nil && mgmtKey != "" {
		// Attempts provenance is additive: a missing or failed attempts query
		// leaves the generations sync successful and the field absent/unknown.
		summary.AnalyticsMetadata.Attempts = fetchAnalyticsAttempts(ctx, opts.Client, opts.OpenRouterURL, mgmtKey, since, now)
	}

	// Merge with any existing generations
	summary.GenerationsFile = genFile
	existingGens, readErr := readExistingGenerations(genFile)
	if readErr != nil {
		cause := fmt.Errorf("failed reading existing generations: %w", readErr)
		componentFailures = append(componentFailures, syncComponentError{
			component: SyncComponentStorage,
			category:  ClassifySyncError(cause),
			err:       cause,
		})
		return persistSyncFailure(opts.DurableDir, summary, prior, now, componentFailures, "error", false, cause)
	}

	allGensMap := make(map[string]*UpstreamGeneration)
	for _, g := range existingGens {
		allGensMap[g.GenerationID] = g
	}
	gensChanged := false
	for _, g := range gens {
		if g == nil || g.GenerationID == "" {
			continue
		}
		if prev, exists := allGensMap[g.GenerationID]; !exists || !generationDataEqual(prev, g) {
			gensChanged = true
		}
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

	// Atomically write openrouter_generations.jsonl only when generations
	// changed, the file is missing, or the active log needs rotation.
	needsGenerationsWrite := gensChanged
	if !needsGenerationsWrite && len(mergedGens) > 0 {
		if fi, statErr := os.Stat(genFile); statErr != nil || (DefaultGenerationsLogMaxBytes > 0 && fi.Size() >= DefaultGenerationsLogMaxBytes) {
			needsGenerationsWrite = true
		}
	}
	if needsGenerationsWrite {
		if err := atomicWriteJSONL(opts.DurableDir, generationsFilename, mergedGens); err != nil {
			cause := fmt.Errorf("failed writing generations: %w", err)
			componentFailures = append(componentFailures, syncComponentError{
				component: SyncComponentStorage,
				category:  ClassifySyncError(cause),
				err:       cause,
			})
			return persistSyncFailure(opts.DurableDir, summary, prior, now, componentFailures, "error", false, cause)
		}
	}

	// 4. Session Reconciliation if requested
	if opts.Reconcile {
		if opts.Observations == nil && !gensChanged && prior != nil && prior.Reconciliation != nil {
			summary.Reconciliation = prior.Reconciliation
		} else {
			obs := opts.Observations
			if obs == nil {
				reconcileSince := opts.ReconcileSince
				if reconcileSince.IsZero() {
					reconcileSince = earliestGenerationScanSince(mergedGens, opts.Since)
				}
				scanOpts := local.Options{Since: reconcileSince}
				if opts.ScanOptions != nil {
					scanOpts = *opts.ScanOptions
					scanOpts.Since = reconcileSince
				}
				obs = local.Scan(scanOpts).Observations
			}
			recon, err := ReconcileSessions(mergedGens, obs)
			if err == nil {
				summary.Reconciliation = recon
			}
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
		// before, but are no longer silent: every sanitized component category
		// is persisted and surfaced, with a deterministic primary failure.
		summary.Status = "partial_error"
		summary.LastErrorCategory, summary.LastErrorComponent = primaryComponentFailure(componentFailures)
		summary.ComponentErrors = componentFailureList(componentFailures)
	} else {
		summary.Status = "success"
		summary.LastErrorCategory = ""
		summary.LastErrorComponent = ""
		summary.ComponentErrors = nil
	}

	// Atomically write openrouter_sync.json (compact: omit per-turn Details).
	if err := atomicWriteJSON(opts.DurableDir, syncSummaryFilename, compactSyncSummaryForDisk(summary)); err != nil {
		return summary, fmt.Errorf("failed writing sync summary: %w", err)
	}
	// The merged generations and summary are durable; a stale resume cursor
	// would only re-cover the same window on the next sync.
	clearSyncProgress(opts.DurableDir)

	return summary, nil
}

func generationDataEqual(a, b *UpstreamGeneration) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.GenerationID == b.GenerationID &&
		a.Model == b.Model &&
		a.Provider == b.Provider &&
		a.SessionID == b.SessionID &&
		a.TokensPrompt == b.TokensPrompt &&
		a.TokensCompletion == b.TokensCompletion &&
		a.CachedTokens == b.CachedTokens &&
		a.TotalTokens == b.TotalTokens &&
		a.Cost == b.Cost &&
		a.CreatedAt.Equal(b.CreatedAt) &&
		a.FetchSource == b.FetchSource &&
		a.FetchCoverage == b.FetchCoverage &&
		a.CacheCountsKnown == b.CacheCountsKnown &&
		a.CacheCountsReported == b.CacheCountsReported &&
		a.tokensPromptAbsent == b.tokensPromptAbsent &&
		a.cachedTokensAbsent == b.cachedTokensAbsent
}

func readExistingGenerations(path string) ([]*UpstreamGeneration, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var res []*UpstreamGeneration
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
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
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

func compactSyncSummaryForDisk(summary *SyncSummary) *SyncSummary {
	if summary == nil {
		return nil
	}
	cp := *summary
	if summary.Reconciliation != nil {
		rec := *summary.Reconciliation
		rec.Details = nil
		rec.AdherenceStats.Violations = nil
		cp.Reconciliation = &rec
	}
	return &cp
}

func atomicWriteJSONL(dir, filename string, items []*UpstreamGeneration) error {
	return atomicWriteJSONLWithLimits(dir, filename, items, DefaultGenerationsLogMaxBytes, DefaultGenerationsLogMaxArchives)
}

func atomicWriteJSONLWithLimits(dir, filename string, items []*UpstreamGeneration, maxBytes int64, maxArchives int) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	targetPath := filepath.Join(dir, filename)

	lines := make([][]byte, 0, len(items))
	for _, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			continue
		}
		lines = append(lines, append(b, '\n'))
	}

	splitIdx := 0
	if maxBytes > 0 && len(lines) > 0 {
		var activeBytes int64
		splitIdx = len(lines)
		for i := len(lines) - 1; i >= 0; i-- {
			lineBytes := int64(len(lines[i]))
			if splitIdx < len(lines) && activeBytes+lineBytes > maxBytes {
				break
			}
			activeBytes += lineBytes
			splitIdx = i
		}
	}

	activeLines := lines[splitIdx:]
	overflowLines := lines[:splitIdx]
	if len(overflowLines) > 0 {
		if err := rotateGenerationsOverflow(dir, filename, targetPath, overflowLines, maxBytes, maxArchives); err != nil {
			return err
		}
	}

	return atomicWriteLines(dir, filename, targetPath, activeLines)
}

func rotateGenerationsOverflow(dir, filename, targetPath string, overflowLines [][]byte, maxBytes int64, maxArchives int) error {
	if maxArchives <= 0 {
		pruneGenerationsArchives(targetPath, 0)
		return nil
	}

	// Partition overflow from newest to oldest into <= maxBytes chunks, keeping
	// at most maxArchives chunks.
	var chunks [][][]byte
	end := len(overflowLines)
	for end > 0 && len(chunks) < maxArchives {
		var chunkBytes int64
		start := end
		for i := end - 1; i >= 0; i-- {
			lb := int64(len(overflowLines[i]))
			if start < end && chunkBytes+lb > maxBytes {
				break
			}
			chunkBytes += lb
			start = i
		}
		chunks = append(chunks, overflowLines[start:end])
		end = start
	}

	shift := len(chunks)
	if shift == 0 {
		return nil
	}
	if shift == 1 && maxBytes > 0 {
		var overflowBytes int64
		for _, line := range overflowLines {
			overflowBytes += int64(len(line))
		}
		archive1Name := fmt.Sprintf("%s.1", filename)
		archive1Path := fmt.Sprintf("%s.1", targetPath)
		if existing1, err := os.ReadFile(archive1Path); err == nil {
			extraNewline := int64(0)
			if len(existing1) > 0 && existing1[len(existing1)-1] != '\n' {
				extraNewline = 1
			}
			if int64(len(existing1))+extraNewline+overflowBytes <= maxBytes {
				combined := make([][]byte, 0, len(overflowLines)+2)
				if len(existing1) > 0 {
					combined = append(combined, existing1)
					if extraNewline == 1 {
						combined = append(combined, []byte{'\n'})
					}
				}
				combined = append(combined, overflowLines...)
				if err := atomicWriteLines(dir, archive1Name, archive1Path, combined); err != nil {
					return err
				}
				pruneGenerationsArchives(targetPath, maxArchives)
				return nil
			}
		}
	}
	pruneGenerationsArchives(targetPath, maxArchives-shift)
	for i := maxArchives - shift; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", targetPath, i)
		dst := fmt.Sprintf("%s.%d", targetPath, i+shift)
		if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for idx, chunk := range chunks {
		archiveName := fmt.Sprintf("%s.%d", filename, idx+1)
		archivePath := fmt.Sprintf("%s.%d", targetPath, idx+1)
		if err := atomicWriteLines(dir, archiveName, archivePath, chunk); err != nil {
			return err
		}
	}
	pruneGenerationsArchives(targetPath, maxArchives)
	return nil
}

func pruneGenerationsArchives(targetPath string, maxArchives int) {
	dir := filepath.Dir(targetPath)
	prefix := filepath.Base(targetPath) + "."
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range ents {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, prefix))
		if err != nil || n <= 0 {
			continue
		}
		if n > maxArchives {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func atomicWriteLines(dir, filename, targetPath string, lines [][]byte) error {
	tmp, err := os.CreateTemp(dir, fmt.Sprintf(".%s-tmp-*", filename))
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	w := bufio.NewWriter(tmp)
	for _, line := range lines {
		if _, err := w.Write(line); err != nil {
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
	Status              string                 `json:"status"`
	LastAttemptAt       *time.Time             `json:"last_attempt_at,omitempty"`
	LastSuccessAt       *time.Time             `json:"last_success_at,omitempty"`
	LastErrorCategory   string                 `json:"last_error_category,omitempty"`
	LastErrorComponent  string                 `json:"last_error_component,omitempty"`
	ComponentErrors     []SyncComponentFailure `json:"component_errors,omitempty"`
	ConsecutiveFailures int                    `json:"consecutive_failures,omitempty"`
	Incomplete          bool                   `json:"incomplete,omitempty"`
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
	componentErrors     []SyncComponentFailure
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
	s.componentErrors = append([]SyncComponentFailure(nil), summary.ComponentErrors...)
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
		ComponentErrors:     append([]SyncComponentFailure(nil), s.componentErrors...),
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
// It returns immediately without blocking. The caller's context bounds the sync
// as does SyncOptions.Timeout (DefaultSyncTimeout when unset), so a worker can
// never run unbounded and canceling the context aborts in-flight requests.
func (s *AutoSyncer) SyncAsync(ctx context.Context, force bool) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	s.mu.Lock()
	s.loadPersistedHealthLocked()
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
		if opts.Timeout <= 0 {
			opts.Timeout = DefaultSyncTimeout
		}

		durableDir := resolveProviderDurableDir(opts.DurableDir)
		if prev := readSyncSummaryFile(durableDir); prev != nil {
			if last := priorSuccessTime(prev); last != nil && !last.IsZero() {
				opts.Since = last.Add(-2 * time.Hour)
			}
		}

		res, err := SyncOpenRouter(ctx, opts)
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
	var stopOnce sync.Once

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
		stopOnce.Do(func() {
			close(stopCh)
		})
	}
}
