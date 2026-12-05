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
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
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
}

// SyncOptions configures the sync engine.
type SyncOptions struct {
	Since         time.Time
	Reconcile     bool
	DurableDir    string
	CacheFile     string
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

// ResolveOpenRouterKeys resolves credentials from environment or .env files.
func ResolveOpenRouterKeys(lookup func(string) string, customDirs ...string) (apiKey, mgmtKey string) {
	isCustomLookup := lookup != nil
	if lookup == nil {
		lookup = os.Getenv
	}
	apiKey = lookup("OPENROUTER_API_KEY")
	mgmtKey = lookup("OPENROUTER_MANAGEMENT_KEY")

	if apiKey != "" && mgmtKey != "" {
		return apiKey, mgmtKey
	}

	var files []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		files = append(files,
			filepath.Join(home, ".config", "tokenbadger", "env"),
		)
	}

	var dirs []string
	if len(customDirs) > 0 {
		dirs = append(dirs, customDirs...)
	} else if !isCustomLookup {
		dirs = append(dirs, ".")
		if out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
			gitRoot := strings.TrimSpace(string(out))
			if gitRoot != "" {
				dirs = append(dirs, gitRoot)
			}
		}
		dirs = append(dirs, "/workspace")
	}

	for _, d := range dirs {
		files = append(files, filepath.Join(d, ".env"))
	}

	for _, envPath := range files {
		if fi, err := os.Stat(envPath); err == nil && !fi.IsDir() {
			if envMap, err := ParseDotEnv(envPath); err == nil {
				if apiKey == "" {
					apiKey = envMap["OPENROUTER_API_KEY"]
				}
				if mgmtKey == "" {
					mgmtKey = envMap["OPENROUTER_MANAGEMENT_KEY"]
				}
				if apiKey != "" && mgmtKey != "" {
					break
				}
			}
		}
	}

	// Also check ~/.config/tokenbadger/config.json if keys are still empty
	if (apiKey == "" || mgmtKey == "") && !isCustomLookup {
		if cfgPath, err := config.DefaultConfigPath(); err == nil {
			if userCfg, err := config.LoadUserConfig(cfgPath); err == nil && userCfg != nil {
				if apiKey == "" && userCfg.OpenRouter.APIKey != "" {
					apiKey = userCfg.OpenRouter.APIKey
				}
				if mgmtKey == "" && userCfg.OpenRouter.ManagementKey != "" {
					mgmtKey = userCfg.OpenRouter.ManagementKey
				}
			}
		}
	}

	// Also check Pi agent auth.json if keys are still empty
	if (apiKey == "" || mgmtKey == "") && !isCustomLookup {
		for _, piAuthPath := range candidatePiAuthFiles() {
			if data, err := os.ReadFile(piAuthPath); err == nil {
				var authObj map[string]any
				if err := json.Unmarshal(data, &authObj); err == nil {
					if providers, ok := authObj["providers"].(map[string]any); ok {
						if orObj, ok := providers["openrouter"].(map[string]any); ok {
							if k, ok := orObj["apiKey"].(string); ok && k != "" {
								if apiKey == "" {
									apiKey = k
								}
								if mgmtKey == "" {
									mgmtKey = k
								}
							}
						}
					}
				}
			}
		}
	}

	if apiKey == "" {
		apiKey = mgmtKey
	}
	if mgmtKey == "" {
		mgmtKey = apiKey
	}
	return apiKey, mgmtKey
}

func candidatePiAuthFiles() []string {
	var files []string
	if piDir := os.Getenv("PI_AGENT_DIR"); piDir != "" {
		files = append(files, filepath.Join(piDir, "auth.json"))
	}
	files = append(files, "/ctx/.pi/agent/auth.json")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		files = append(files, filepath.Join(home, ".pi", "agent", "auth.json"))
	}
	return files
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
		return fmt.Errorf("http error: status %d", resp.StatusCode)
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

// FetchAnalyticsGenerations queries POST /api/v1/analytics/query.
func FetchAnalyticsGenerations(ctx context.Context, client HTTPClient, baseURL, key string, since, until time.Time) ([]*UpstreamGeneration, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/analytics/query"

	timeRange := map[string]string{
		"start": since.UTC().Format(time.RFC3339),
		"end":   until.UTC().Format(time.RFC3339),
	}

	reqBody := map[string]any{
		"metrics":     []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"},
		"dimensions":  []string{"generation_id", "model", "provider", "session_id"},
		"granularity": "day",
		"limit":       10000,
		"time_range":  timeRange,
	}

	b, _ := json.Marshal(reqBody)
	var response map[string]any
	err := makeHTTPRequest(ctx, client, "POST", u, key, b, &response)
	if err == nil {
		gens, parseErr := parseAnalyticsMultiDim(response)
		if parseErr == nil && len(gens) > 0 {
			return gens, nil
		}
	}

	// Pairwise fallback if multi-dimension query is unsupported by endpoint
	return fetchAnalyticsPairwise(ctx, client, u, key, timeRange)
}

func parseAnalyticsMultiDim(response map[string]any) ([]*UpstreamGeneration, error) {
	data, ok := response["data"].(map[string]any)
	if !ok {
		return nil, errors.New("missing data in response")
	}
	rows, ok := data["data"].([]any)
	if !ok {
		return nil, errors.New("missing data rows")
	}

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
	return gens, nil
}

func fetchAnalyticsPairwise(ctx context.Context, client HTTPClient, targetURL, key string, timeRange map[string]string) ([]*UpstreamGeneration, error) {
	dims := []string{"provider", "model", "session_id"}
	sets := make([]map[string]map[string]any, 3)

	for n, dim := range dims {
		reqBody := map[string]any{
			"metrics":     []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"},
			"dimensions":  []string{"generation_id", dim},
			"granularity": "day",
			"limit":       10000,
			"time_range":  timeRange,
		}
		b, _ := json.Marshal(reqBody)
		var resp map[string]any
		if err := makeHTTPRequest(ctx, client, "POST", targetURL, key, b, &resp); err != nil {
			return nil, err
		}

		data, ok := resp["data"].(map[string]any)
		if !ok {
			return nil, errors.New("incomplete analytics data")
		}
		rows, ok := data["data"].([]any)
		if !ok {
			return nil, errors.New("incomplete analytics rows")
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

	var gens []*UpstreamGeneration
	for id, p := range sets[0] {
		m, okM := sets[1][id]
		s, okS := sets[2][id]
		if !okM || !okS {
			continue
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
	return gens, nil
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

// ReconcileSessions reconciles upstream generation records with local session traces.
func ReconcileSessions(gens []*UpstreamGeneration, cache *quota.SessionCache) (*ReconciliationResult, error) {
	if cache == nil {
		return nil, errors.New("nil session cache")
	}

	allTurns := cache.AllTurns()

	matchedLocal := make(map[*quota.CachedTurn]bool)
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
		for _, st := range allTurns {
			if matchedLocal[st.Turn] {
				continue
			}
			if st.Turn.ID != "" && st.Turn.ID == gen.GenerationID {
				matchedLocal[st.Turn] = true
				matchedGens[gen.GenerationID] = true
				res.MatchedTurns++
				res.TotalLocalEstimatedCost += st.Turn.Cost
				res.TotalUpstreamBilledCost += gen.Cost

				adherent := isProviderAdherent(gen)
				recordAdherence(&res.AdherenceStats, gen, adherent)

				res.Details = append(res.Details, TurnReconciliation{
					GenerationID: gen.GenerationID,
					SessionID:    gen.SessionID,
					Model:        gen.Model,
					Provider:     gen.Provider,
					MatchMethod:  "generation_id",
					LocalCost:    st.Turn.Cost,
					UpstreamCost: gen.Cost,
					CostVariance: st.Turn.Cost - gen.Cost,
					Timestamp:    gen.CreatedAt,
					Adherent:     adherent,
				})
				break
			}
		}
	}

	// Step 2: Match by Session ID (closest turn timestamp within matching session)
	for _, gen := range gens {
		if matchedGens[gen.GenerationID] || gen.SessionID == "" {
			continue
		}

		var bestTurn *quota.CachedTurn
		var bestDelta time.Duration = time.Duration(math.MaxInt64)

		for _, st := range allTurns {
			if matchedLocal[st.Turn] {
				continue
			}
			sessID := ExtractSessionID(st.File.Path)
			if sessID == gen.SessionID || strings.Contains(st.File.Path, gen.SessionID) {
				if ModelMatches(st.Turn.Model, gen.Model) {
					delta := st.Turn.Timestamp.Sub(gen.CreatedAt)
					if delta < 0 {
						delta = -delta
					}
					if delta < bestDelta {
						bestDelta = delta
						bestTurn = st.Turn
					}
				}
			}
		}

		if bestTurn != nil {
			matchedLocal[bestTurn] = true
			matchedGens[gen.GenerationID] = true
			res.MatchedTurns++
			res.TotalLocalEstimatedCost += bestTurn.Cost
			res.TotalUpstreamBilledCost += gen.Cost

			adherent := isProviderAdherent(gen)
			recordAdherence(&res.AdherenceStats, gen, adherent)

			res.Details = append(res.Details, TurnReconciliation{
				GenerationID: gen.GenerationID,
				SessionID:    gen.SessionID,
				Model:        gen.Model,
				Provider:     gen.Provider,
				MatchMethod:  "session_id",
				LocalCost:    bestTurn.Cost,
				UpstreamCost: gen.Cost,
				CostVariance: bestTurn.Cost - gen.Cost,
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

		var bestTurn *quota.CachedTurn
		var bestDelta time.Duration = time.Duration(math.MaxInt64)

		for _, st := range allTurns {
			if matchedLocal[st.Turn] {
				continue
			}
			if ModelMatches(st.Turn.Model, gen.Model) {
				delta := st.Turn.Timestamp.Sub(gen.CreatedAt)
				if delta < 0 {
					delta = -delta
				}
				if delta <= window && delta < bestDelta {
					bestDelta = delta
					bestTurn = st.Turn
				}
			}
		}

		if bestTurn != nil {
			matchedLocal[bestTurn] = true
			matchedGens[gen.GenerationID] = true
			res.MatchedTurns++
			res.TotalLocalEstimatedCost += bestTurn.Cost
			res.TotalUpstreamBilledCost += gen.Cost

			adherent := isProviderAdherent(gen)
			recordAdherence(&res.AdherenceStats, gen, adherent)

			res.Details = append(res.Details, TurnReconciliation{
				GenerationID: gen.GenerationID,
				SessionID:    gen.SessionID,
				Model:        gen.Model,
				Provider:     gen.Provider,
				MatchMethod:  "timestamp_window",
				LocalCost:    bestTurn.Cost,
				UpstreamCost: gen.Cost,
				CostVariance: bestTurn.Cost - gen.Cost,
				Timestamp:    gen.CreatedAt,
				Adherent:     adherent,
			})
		}
	}

	// Step 4: Backfill Unmatched Generations
	for _, gen := range gens {
		if matchedGens[gen.GenerationID] {
			continue
		}

		res.UnmatchedUpstream++
		res.TotalUpstreamBilledCost += gen.Cost

		// Backfill into SessionCache only when the record's cache counts are
		// known: CachedTurn has no "cache read unknown" state, so writing
		// CacheRead for an unknowable record would enter the local session
		// hit rate as a genuine miss. The record stays unmatched and is
		// reported, but it never masquerades as a zero-read turn.
		method := "unmatched"
		if gen.CacheCountsKnown {
			backfilledTurn := &quota.CachedTurn{
				Timestamp: gen.CreatedAt,
				Repo:      "upstream/openrouter",
				Role:      "coordinator",
				Provider:  gen.Provider,
				Model:     gen.Model,
				Input:     gen.TokensPrompt,
				Output:    gen.TokensCompletion,
				CacheRead: gen.CachedTokens,
				Cost:      gen.Cost,
				ID:        gen.GenerationID,
			}

			if cache.BackfillTurn(gen.SessionID, backfilledTurn) {
				res.BackfilledTurns++
				method = "backfilled"
			}
		}

		adherent := isProviderAdherent(gen)
		recordAdherence(&res.AdherenceStats, gen, adherent)

		res.Details = append(res.Details, TurnReconciliation{
			GenerationID: gen.GenerationID,
			SessionID:    gen.SessionID,
			Model:        gen.Model,
			Provider:     gen.Provider,
			MatchMethod:  method,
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

	_ = cache.Save()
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
func SyncOpenRouter(ctx context.Context, opts SyncOptions) (*SyncSummary, error) {
	if opts.Lookup == nil {
		opts.Lookup = os.Getenv
	}
	if opts.DurableDir == "" {
		opts.DurableDir = quota.DefaultDurableDir()
	}
	if opts.CacheFile == "" {
		opts.CacheFile = filepath.Join(opts.DurableDir, "quota_session_cache.json")
	}
	if opts.OpenRouterURL == "" {
		opts.OpenRouterURL = "https://openrouter.ai"
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: 30 * time.Second}
	}

	apiKey, mgmtKey := ResolveOpenRouterKeys(opts.Lookup, opts.DurableDir)
	if opts.APIKey != "" {
		apiKey = opts.APIKey
	}
	if opts.ManagementKey != "" {
		mgmtKey = opts.ManagementKey
	}
	if apiKey == "" && mgmtKey == "" {
		return nil, errors.New("no OpenRouter API key found; please set OPENROUTER_MANAGEMENT_KEY or OPENROUTER_API_KEY in environment or .env")
	}

	now := time.Now().UTC()
	since := opts.Since
	if since.IsZero() {
		since = now.AddDate(0, 0, -30)
	}

	summary := &SyncSummary{
		SyncedAt: now,
		Since:    since,
		Status:   "running",
	}

	// 1. GET /api/v1/key
	keyAuth := apiKey
	if keyAuth == "" {
		keyAuth = mgmtKey
	}
	if keyInfo, err := FetchKeyInfo(ctx, opts.Client, opts.OpenRouterURL, keyAuth); err == nil {
		summary.KeyInfo = keyInfo
	}

	// 2. GET /api/v1/activity
	actAuth := mgmtKey
	if actAuth == "" {
		actAuth = apiKey
	}
	if activity, err := FetchActivity(ctx, opts.Client, opts.OpenRouterURL, actAuth, since); err == nil {
		summary.Activity = activity
	}

	// 3. POST /api/v1/analytics/query
	gens, err := FetchAnalyticsGenerations(ctx, opts.Client, opts.OpenRouterURL, actAuth, since, now)
	if err != nil {
		summary.Status = "partial_error"
		return summary, fmt.Errorf("analytics query failed: %w", err)
	}

	// Merge with any existing generations
	genFile := filepath.Join(opts.DurableDir, "openrouter_generations.jsonl")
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
	if err := atomicWriteJSONL(opts.DurableDir, "openrouter_generations.jsonl", mergedGens); err != nil {
		return summary, fmt.Errorf("failed writing generations: %w", err)
	}

	// 4. Session Reconciliation if requested
	if opts.Reconcile {
		sessionCache, err := quota.NewSessionCache(opts.CacheFile)
		if err == nil {
			recon, err := ReconcileSessions(mergedGens, sessionCache)
			if err == nil {
				summary.Reconciliation = recon
			}
		}
	}

	summary.Status = "success"

	// Atomically write openrouter_sync.json
	if err := atomicWriteJSON(opts.DurableDir, "openrouter_sync.json", summary); err != nil {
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

// AutoSyncer manages continuous, non-blocking upstream synchronization.
type AutoSyncer struct {
	mu         sync.Mutex
	opts       SyncOptions
	interval   time.Duration
	lastSync   time.Time
	syncing    bool
	lastResult *SyncSummary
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

// LastSyncTime returns when the last successful sync occurred.
func (s *AutoSyncer) LastSyncTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSync
}

// LastResult returns the most recent sync summary.
func (s *AutoSyncer) LastResult() *SyncSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastResult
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

		durableDir := opts.DurableDir
		if durableDir == "" {
			durableDir = quota.DefaultDurableDir()
		}
		syncFile := filepath.Join(durableDir, "openrouter_sync.json")
		if data, err := os.ReadFile(syncFile); err == nil {
			var prev SyncSummary
			if err := json.Unmarshal(data, &prev); err == nil && !prev.SyncedAt.IsZero() {
				opts.Since = prev.SyncedAt.Add(-2 * time.Hour)
			}
		}

		syncCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		res, err := SyncOpenRouter(syncCtx, opts)
		if err == nil && res != nil {
			s.mu.Lock()
			s.lastSync = res.SyncedAt
			s.lastResult = res
			s.mu.Unlock()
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
