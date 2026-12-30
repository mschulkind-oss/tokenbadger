// Architecture and invariants: docs/reference/performance-analytics.md
//
// Upstream provider analytics.
//
// Timing rows come from the OpenRouter analytics API (management key only,
// never printed or stored). Switching and matrix views are pure functions so
// CLI and future consumers share one implementation. Era split is mandatory:
// Era 1 (before 2026-10-07T18:12:00Z) and Era 2 are never merged.
package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// EraCutoff separates unpinned Era 1 routing from pinned :floor Era 2 routing.
// See docs/reference/provider-routing-eras.md. Era 2 is the default view for
// any stability claim.
var EraCutoff = time.Date(2026, time.October, 7, 18, 12, 0, 0, time.UTC)

// EraFilter selects which routing era a view covers. The zero value is
// invalid; callers must pass era1, era2, or all explicitly.
type EraFilter string

const (
	Era1   EraFilter = "era1"
	Era2   EraFilter = "era2"
	EraAll EraFilter = "all"
)

// InEra reports whether t falls in the era. Zero times match no era.
func (e EraFilter) InEra(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	switch e {
	case Era1:
		return t.UTC().Before(EraCutoff)
	case Era2:
		return !t.UTC().Before(EraCutoff)
	case EraAll:
		return true
	}
	return false
}

// ParseEraFilter validates the --era flag value.
func ParseEraFilter(s string) (EraFilter, error) {
	switch EraFilter(strings.ToLower(strings.TrimSpace(s))) {
	case Era1, Era2, EraAll:
		return EraFilter(strings.ToLower(strings.TrimSpace(s))), nil
	}
	return "", fmt.Errorf("invalid era %q: want era1|era2|all", s)
}

// NoUpstreamKeyError is the typed no-auth degrade path. The CLI renders it as
// upstream_timing: not_fetched plus the exact command to run.
type NoUpstreamKeyError struct {
	// Command is the exact operator command that would fetch the data.
	Command string
}

func (e *NoUpstreamKeyError) Error() string {
	return "upstream_timing: not_fetched (no OpenRouter management key; run: " + e.Command + ")"
}

// TimingLogFile is the durable timing log name, stored beside the
// generations log (internal/provider/sync.go convention).
const TimingLogFile = "or-analytics-timing.jsonl"

// UpstreamTimingRow is one provider x model x day aggregate from the
// analytics API. Values holds the meta-selected timing metrics keyed by
// upstream metric name; Requests is the row request count. CacheHitRate is
// the upstream prompt-cache reuse ratio (0-1) for the row; nil means the
// record predates this field or carried no cache value (unknown), never zero.
type UpstreamTimingRow struct {
	Provider     string             `json:"provider"`
	Model        string             `json:"model"`
	Day          string             `json:"day"`
	Requests     int64              `json:"requests"`
	Values       map[string]float64 `json:"values"`
	CacheHitRate *float64           `json:"cache_hit_rate,omitempty"`
}

// CacheRate returns the row's upstream cache ratio and whether one was
// recorded. The typed field is preferred; a row written before it existed
// still carries the value in Values under the meta-selected metric name,
// which parseUpstreamTiming only stores after the analytics response reported
// the metric, so a stored value is a genuine upstream reading. Absent from
// both is unknown, never zero.
func (r UpstreamTimingRow) CacheRate(sel TimingMetricSelection) (float64, bool) {
	if r.CacheHitRate != nil {
		return *r.CacheHitRate, true
	}
	v, ok := r.Values[sel.CacheHitRate]
	return v, ok
}

// TimingMetricSelection holds the upstream metric names chosen from
// GET /api/v1/analytics/meta, by measurement class.
type TimingMetricSelection struct {
	// Throughput is the tokens/sec metric (avg or p50, whichever meta offers).
	Throughput string `json:"throughput"`
	// TTFT is the time-to-first-token metric.
	TTFT string `json:"ttft"`
	// GenerationTime is the generation-phase duration metric.
	GenerationTime string `json:"generation_time"`
	// CacheHitRate is the prompt-cache reuse metric.
	CacheHitRate string `json:"cache_hit_rate"`
}

// Metrics returns the selected names as a query metric list.
func (s TimingMetricSelection) Metrics() []string {
	return []string{s.Throughput, s.TTFT, s.GenerationTime, s.CacheHitRate}
}

// normalizeMetricName lowercases and strips separators for name matching.
func normalizeMetricName(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

// selectFromCandidates returns the first available metric whose normalized
// name equals a normalized candidate.
func selectFromCandidates(available []string, candidates ...string) string {
	norm := make(map[string]string, len(available))
	for _, a := range available {
		norm[normalizeMetricName(a)] = a
	}
	for _, c := range candidates {
		if orig, ok := norm[normalizeMetricName(c)]; ok {
			return orig
		}
	}
	return ""
}

// SelectTimingMetrics chooses throughput/TTFT/generation-time/cache-hit-rate
// metric names from the meta-advertised list by name. It fails soft with a
// clear error naming the missing class when meta offers no equivalent.
func SelectTimingMetrics(available []string) (TimingMetricSelection, error) {
	var sel TimingMetricSelection
	var missing []string
	sel.Throughput = selectFromCandidates(available,
		"throughput_p50", "p50_throughput", "tokens_per_second_p50", "tps_p50",
		"median_throughput", "avg_throughput", "throughput_avg",
		"mean_throughput", "tokens_per_second_avg", "throughput",
		"tokens_per_second", "generation_throughput")
	if sel.Throughput == "" {
		missing = append(missing, "throughput (avg/p50)")
	}
	sel.TTFT = selectFromCandidates(available,
		"p50_total_time_to_first_token", "avg_total_time_to_first_token",
		"p50_time_to_first_token", "avg_time_to_first_token",
		"time_to_first_token", "total_time_to_first_token", "ttft",
		"avg_ttft", "p50_ttft", "median_ttft", "mean_ttft",
		"first_token_latency", "avg_time_to_first_token")
	if sel.TTFT == "" {
		missing = append(missing, "time_to_first_token")
	}
	sel.GenerationTime = selectFromCandidates(available,
		"generation_time", "total_generation_time", "avg_generation_time",
		"median_generation_time", "p50_generation_time", "mean_generation_time",
		"generation_latency", "avg_latency", "latency_p50")
	if sel.GenerationTime == "" {
		missing = append(missing, "generation_time")
	}
	sel.CacheHitRate = selectFromCandidates(available,
		"cache_hit_rate", "avg_cache_hit_rate", "cache_hit_ratio",
		"cached_ratio", "prompt_cache_hit_rate", "cache_discount_rate")
	if sel.CacheHitRate == "" {
		missing = append(missing, "cache_hit_rate")
	}
	if len(missing) > 0 {
		return TimingMetricSelection{}, fmt.Errorf("analytics meta offers no timing metric for: %s (available: %s)",
			strings.Join(missing, ", "), strings.Join(available, ", "))
	}
	return sel, nil
}

// InferTimingSelection recovers a TimingMetricSelection from stored timing
// log rows by unioning their value keys and running the meta selection
// over them. Offline views (performance matrix) have no live meta call, so
// the stored keys stand in for the advertised list. It fails when no rows
// carry values or no metric class matches.
func InferTimingSelection(rows []UpstreamTimingRow) (TimingMetricSelection, error) {
	seen := map[string]bool{}
	var available []string
	for _, r := range rows {
		for k := range r.Values {
			if !seen[k] {
				seen[k] = true
				available = append(available, k)
			}
		}
	}
	if len(available) == 0 {
		return TimingMetricSelection{}, errors.New("no timing values stored")
	}
	return SelectTimingMetrics(available)
}

// FetchAnalyticsMeta discovers the metric names GET /api/v1/analytics/meta
// advertises. It returns the flat available metric names plus the raw payload
// for diagnostics. Credential values are never included in errors.
func FetchAnalyticsMeta(ctx context.Context, client HTTPClient, baseURL, key string) ([]string, map[string]any, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/analytics/meta"
	var payload map[string]any
	if err := makeHTTPRequest(ctx, client, "GET", u, key, nil, &payload); err != nil {
		return nil, nil, err
	}
	return ParseAnalyticsMeta(payload)
}

// ParseAnalyticsMeta extracts advertised metric names from a meta payload.
// It accepts metrics as plain strings or objects carrying a name/id/key
// field, nested under data.metrics, data.available_metrics, metrics, or a
// top-level list.
func ParseAnalyticsMeta(payload map[string]any) ([]string, map[string]any, error) {
	candidates := []any{}
	if data, ok := payload["data"].(map[string]any); ok {
		for _, k := range []string{"metrics", "available_metrics", "metric_names"} {
			if v, ok := data[k].([]any); ok {
				candidates = append(candidates, v...)
			}
		}
	}
	for _, k := range []string{"metrics", "available_metrics"} {
		if v, ok := payload[k].([]any); ok {
			candidates = append(candidates, v...)
		}
	}
	if len(candidates) == 0 {
		return nil, payload, errors.New("analytics meta lists no metrics")
	}
	var names []string
	for _, raw := range candidates {
		switch v := raw.(type) {
		case string:
			if v != "" {
				names = append(names, v)
			}
		case map[string]any:
			for _, k := range []string{"name", "id", "key", "metric"} {
				if s, ok := v[k].(string); ok && s != "" {
					names = append(names, s)
					break
				}
			}
		}
	}
	if len(names) == 0 {
		return nil, payload, errors.New("analytics meta lists no metrics")
	}
	sort.Strings(names)
	return names, payload, nil
}

// FetchUpstreamTiming queries POST /api/v1/analytics/query for provider x
// model x day timing aggregates using the meta-selected metric names.
// Strictness mirrors the generations join: truncated must be false and
// row_count must equal len(rows).
func FetchUpstreamTiming(ctx context.Context, client HTTPClient, baseURL, key string, sel TimingMetricSelection, since, until time.Time) ([]UpstreamTimingRow, error) {
	u := strings.TrimRight(baseURL, "/") + "/api/v1/analytics/query"
	metrics := append([]string{"request_count"}, sel.Metrics()...)
	reqBody := map[string]any{
		"metrics":     metrics,
		"dimensions":  []string{"provider", "model"},
		"granularity": "day",
		"limit":       10000,
		"time_range": map[string]string{
			"start": since.UTC().Format(time.RFC3339),
			"end":   until.UTC().Format(time.RFC3339),
		},
	}
	b, _ := json.Marshal(reqBody)
	var response map[string]any
	if err := makeHTTPRequest(ctx, client, "POST", u, key, b, &response); err != nil {
		return nil, err
	}
	return parseUpstreamTiming(response, sel)
}

func parseUpstreamTiming(response map[string]any, sel TimingMetricSelection) ([]UpstreamTimingRow, error) {
	data, ok := response["data"].(map[string]any)
	if !ok {
		return nil, errors.New("incomplete_provider_data")
	}
	meta, ok := data["metadata"].(map[string]any)
	if !ok {
		return nil, errors.New("incomplete_provider_data")
	}
	truncated, ok := meta["truncated"].(bool)
	if !ok || truncated {
		return nil, errors.New("incomplete_provider_data")
	}
	rows, ok := data["data"].([]any)
	if !ok || len(rows) >= 10000 {
		return nil, errors.New("incomplete_provider_data")
	}
	if count := parseIntMetric(meta["row_count"]); count != int64(len(rows)) {
		return nil, errors.New("incomplete_provider_data")
	}
	out := make([]UpstreamTimingRow, 0, len(rows))
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("incomplete_provider_data")
		}
		prov, ok := row["provider"].(string)
		if !ok || prov == "" {
			return nil, errors.New("incomplete_provider_data")
		}
		model, ok := row["model"].(string)
		if !ok || model == "" {
			return nil, errors.New("incomplete_provider_data")
		}
		stamp, ok := row["created_at__day"].(string)
		if !ok {
			stamp, ok = row["date__day"].(string)
		}
		if !ok {
			return nil, errors.New("incomplete_provider_data")
		}
		day := activityDate(stamp)
		if _, err := time.Parse("2006-01-02", day); err != nil {
			return nil, errors.New("incomplete_provider_data")
		}
		values := make(map[string]float64, len(sel.Metrics()))
		for _, m := range sel.Metrics() {
			v, ok := row[m]
			if !ok || v == nil {
				return nil, errors.New("incomplete_provider_data")
			}
			values[m] = parseFloatMetric(v)
		}
		// The cache ratio is retained typed, so downstream views read it
		// without re-deriving the metric name; Values keeps the raw map for
		// older readers.
		cacheRate := values[sel.CacheHitRate]
		out = append(out, UpstreamTimingRow{
			Provider:     prov,
			Model:        model,
			Day:          day,
			Requests:     parseIntMetric(row["request_count"]),
			Values:       values,
			CacheHitRate: &cacheRate,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		if out[i].Model != out[j].Model {
			return out[i].Model < out[j].Model
		}
		return out[i].Day < out[j].Day
	})
	return out, nil
}

// TimingSyncOptions configures the timing fetch+store pass. Lookup resolves
// credentials via ResolveOpenRouterKeys unchanged.
type TimingSyncOptions struct {
	Since         time.Time
	Days          int
	DurableDir    string
	OpenRouterURL string
	Lookup        func(string) string
	Client        HTTPClient
}

// TimingSyncSummary is the JSON summary the CLI prints with --json.
type TimingSyncSummary struct {
	SyncedAt      time.Time             `json:"synced_at"`
	Since         time.Time             `json:"since"`
	Metrics       TimingMetricSelection `json:"metrics"`
	MetaAvailable []string              `json:"meta_available_metrics"`
	RowsFetched   int                   `json:"rows_fetched"`
	RowsStored    int                   `json:"rows_stored"`
	TimingFile    string                `json:"timing_file"`
	Switching     *SwitchingStats       `json:"switching,omitempty"`
}

// SyncUpstreamTiming discovers timing metrics via analytics/meta, fetches
// provider x model x day aggregates, and merges them into the durable timing
// log (read-merge by provider x model x day, sorted, atomic rewrite).
// Missing credentials return *NoUpstreamKeyError carrying the exact command.
func SyncUpstreamTiming(ctx context.Context, opts TimingSyncOptions) (*TimingSyncSummary, error) {
	lookup := opts.Lookup
	if lookup == nil {
		lookup = os.Getenv
	}
	durableDir := resolveProviderDurableDir(opts.DurableDir)
	baseURL := opts.OpenRouterURL
	if baseURL == "" {
		baseURL = "https://openrouter.ai"
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	_, mgmtKey := ResolveOpenRouterKeys(lookup, durableDir)
	if mgmtKey == "" {
		return nil, &NoUpstreamKeyError{Command: "tokenbadger openrouter timing --days 3"}
	}
	now := time.Now().UTC()
	since := opts.Since
	if since.IsZero() {
		days := opts.Days
		if days <= 0 {
			days = 7
		}
		since = now.AddDate(0, 0, -days)
	}
	available, _, err := FetchAnalyticsMeta(ctx, client, baseURL, mgmtKey)
	if err != nil {
		return nil, fmt.Errorf("analytics meta failed: %w", err)
	}
	sel, err := SelectTimingMetrics(available)
	if err != nil {
		return nil, err
	}
	rows, err := FetchUpstreamTiming(ctx, client, baseURL, mgmtKey, sel, since, now)
	if err != nil {
		return nil, fmt.Errorf("analytics timing query failed: %w", err)
	}
	stored, err := mergeTimingLog(durableDir, rows)
	if err != nil {
		return nil, fmt.Errorf("failed writing timing log: %w", err)
	}
	return &TimingSyncSummary{
		SyncedAt:      now,
		Since:         since,
		Metrics:       sel,
		MetaAvailable: available,
		RowsFetched:   len(rows),
		RowsStored:    stored,
		TimingFile:    filepath.Join(durableDir, TimingLogFile),
	}, nil
}

// timingKey is the natural merge key: provider x model x day.
func timingKey(r UpstreamTimingRow) string {
	return r.Provider + "\x00" + r.Model + "\x00" + r.Day
}

// readTimingLog reads the durable timing log; missing file yields no rows.
func readTimingLog(path string) ([]UpstreamTimingRow, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var res []UpstreamTimingRow
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var r UpstreamTimingRow
		if err := json.Unmarshal(line, &r); err == nil && r.Provider != "" && r.Model != "" && r.Day != "" {
			res = append(res, r)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// mergeTimingLog merges fetched rows into the durable log by provider x
// model x day, sorts, and atomically rewrites with private file permissions.
// It returns the total stored row count.
func mergeTimingLog(durableDir string, fetched []UpstreamTimingRow) (int, error) {
	if err := os.MkdirAll(durableDir, 0700); err != nil {
		return 0, err
	}
	path := filepath.Join(durableDir, TimingLogFile)
	existing, err := readTimingLog(path)
	if err != nil {
		return 0, err
	}
	merged := make(map[string]UpstreamTimingRow)
	for _, r := range existing {
		merged[timingKey(r)] = r
	}
	for _, r := range fetched {
		merged[timingKey(r)] = r
	}
	rows := make([]UpstreamTimingRow, 0, len(merged))
	for _, r := range merged {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Provider != rows[j].Provider {
			return rows[i].Provider < rows[j].Provider
		}
		if rows[i].Model != rows[j].Model {
			return rows[i].Model < rows[j].Model
		}
		return rows[i].Day < rows[j].Day
	})
	tmp, err := os.CreateTemp(durableDir, ".or-analytics-timing.jsonl-tmp-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return 0, err
	}
	w := bufio.NewWriter(tmp)
	for i := range rows {
		b, err := json.Marshal(rows[i])
		if err != nil {
			continue
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			tmp.Close()
			return 0, err
		}
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Chmod(tmp.Name(), 0600); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return 0, err
	}
	return len(rows), nil
}

// ReadTimingLog reads the durable timing log for analysis views.
func ReadTimingLog(durableDir string) []UpstreamTimingRow {
	durableDir = resolveProviderDurableDir(durableDir)
	rows, _ := readTimingLog(filepath.Join(durableDir, TimingLogFile))
	return rows
}

// UnmarshalJSON decodes a persisted generation record and decides whether its
// prompt-cache counts can be trusted. TokensPrompt and CachedTokens are plain
// int64 fields, so without this a record written before the counts existed
// would be indistinguishable from a genuine zero; analysis views read
// CacheCountsKnown to keep absent data unknown instead of zero.
//
// Key presence alone is not enough. The writer that predates
// CacheCountsReported stored a zero for a metric the analytics row never
// reported, so a persisted zero without that marker cannot be told from a
// fabricated one and reads unknown. A marked record was written after
// presence was captured, so its zero is a genuine value.
func (g *UpstreamGeneration) UnmarshalJSON(b []byte) error {
	type plain UpstreamGeneration
	var v plain
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return err
	}
	*g = UpstreamGeneration(v)
	_, hasPrompt := keys["tokens_prompt"]
	_, hasCached := keys["cached_tokens"]
	g.tokensPromptAbsent = !hasPrompt
	g.cachedTokensAbsent = !hasCached
	g.CacheCountsKnown = hasPrompt && hasCached &&
		(g.CacheCountsReported || (g.TokensPrompt != 0 && g.CachedTokens != 0))
	return nil
}

// MarshalJSON writes the record with its prompt-cache provenance and omits a
// count the analytics row never reported, so an unreported metric stays
// unknown on re-read instead of becoming a recorded zero. A record decoded
// from the log keeps the keys it was written with; records produced from an
// analytics row carry CacheCountsReported, which is what makes a genuine zero
// distinguishable from a historical fabrication.
func (g UpstreamGeneration) MarshalJSON() ([]byte, error) {
	type plain UpstreamGeneration
	if !g.tokensPromptAbsent && !g.cachedTokensAbsent {
		return json.Marshal(plain(g))
	}
	blob, err := json.Marshal(plain(g))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(blob, &fields); err != nil {
		return nil, err
	}
	if g.tokensPromptAbsent {
		delete(fields, "tokens_prompt")
	}
	if g.cachedTokensAbsent {
		delete(fields, "cached_tokens")
	}
	return json.Marshal(fields)
}

// ReadGenerationsLog reads the durable generations log for analysis views.
// A missing file yields no records.
func ReadGenerationsLog(durableDir string) []*UpstreamGeneration {
	durableDir = resolveProviderDurableDir(durableDir)
	gens, _ := readExistingGenerations(filepath.Join(durableDir, "openrouter_generations.jsonl"))
	return gens
}

// ProviderShareCell is one provider's share of requests/cost for a day x model.
type ProviderShareCell struct {
	Day      string  `json:"day"`
	Model    string  `json:"model"`
	Provider string  `json:"provider"`
	N        int64   `json:"n"`
	Share    float64 `json:"share"`
	CostUSD  float64 `json:"cost_usd"`
}

// SwitchesOrderCaveat labels TotalSwitches as an order-dependent lower bound
// whenever the view contains day-precision records: same-midnight ordering
// falls back to generation-id order, so switches may be undercounted.
const SwitchesOrderCaveat = "order-dependent lower-bound"

// isDayPrecision reports whether t looks like a created_at__day fallback:
// the generations fetch stores day-granularity rows at day-midnight UTC
// when created_at is absent. Exact-midnight genuine requests are rare and
// conservatively counted here; the caveat wording names the heuristic.

// SwitchingStats summarizes per-session provider sequences for one era view.
// Records with an empty session id are excluded from switching counts and
// reported in EmptySessionCount. SessionsWithMultipleProviders is order-free
// and leads every rendering; TotalSwitches is order-dependent (see
// SwitchesCaveat). SpanningSessions counts sessions with records on both
// sides of EraCutoff (split across era views); it is computed over the full
// input regardless of the requested era.
type SwitchingStats struct {
	Era                           string              `json:"era"`
	Sessions                      int64               `json:"sessions"`
	SessionsWithMultipleProviders int64               `json:"sessions_with_multiple_providers"`
	TotalSwitches                 int64               `json:"total_switches"`
	SwitchesPerSession            float64             `json:"switches_per_session"`
	EmptySessionCount             int64               `json:"empty_session_count"`
	DayPrecisionRecords           int64               `json:"day_precision_records"`
	SpanningSessions              int64               `json:"spanning_sessions"`
	SwitchesCaveat                string              `json:"switches_caveat,omitempty"`
	Adherence                     ProviderAdherence   `json:"adherence"`
	ProviderShare                 []ProviderShareCell `json:"provider_share,omitempty"`
}

// AnalyzeSwitching builds per-session ordered provider sequences and counts
// adjacent provider switches. Era 1 and Era 2 are separate views; pass EraAll
// only when the caller explicitly requests a mixed view.
func AnalyzeSwitching(gens []*UpstreamGeneration, era EraFilter) SwitchingStats {
	stats := SwitchingStats{Era: string(era)}
	stats.SpanningSessions = countSpanningSessions(gens)
	var eraRecords, dayPrecision int64
	bySession := make(map[string][]*UpstreamGeneration)
	for _, g := range gens {
		if g == nil {
			continue
		}
		if !era.InEra(g.CreatedAt) {
			continue
		}
		eraRecords++
		if isDayPrecision(g.CreatedAt) {
			dayPrecision++
		}
		if g.SessionID == "" {
			stats.EmptySessionCount++
			continue
		}
		bySession[g.SessionID] = append(bySession[g.SessionID], g)
		recordAdherence(&stats.Adherence, g, isProviderAdherent(g))
	}
	stats.DayPrecisionRecords = dayPrecision
	if eraRecords > 0 && dayPrecision > 0 {
		stats.SwitchesCaveat = SwitchesOrderCaveat +
			fmt.Sprintf(" (%d/%d records day-precision; same-midnight order falls back to generation id)", dayPrecision, eraRecords)
	}
	if stats.Adherence.TotalFloorRequests > 0 {
		rate := float64(stats.Adherence.StreamLakeCount) / float64(stats.Adherence.TotalFloorRequests)
		stats.Adherence.AdherenceRate = &rate
	} else {
		stats.Adherence.AdherenceRate = nil
	}
	type shareKey struct {
		day, model, provider string
	}
	shareN := make(map[shareKey]int64)
	shareCost := make(map[shareKey]float64)
	for sess, seq := range bySession {
		_ = sess
		sort.Slice(seq, func(i, j int) bool {
			if seq[i].CreatedAt.Equal(seq[j].CreatedAt) {
				return seq[i].GenerationID < seq[j].GenerationID
			}
			return seq[i].CreatedAt.Before(seq[j].CreatedAt)
		})
		stats.Sessions++
		switches := int64(0)
		for i := 1; i < len(seq); i++ {
			if !strings.EqualFold(seq[i].Provider, seq[i-1].Provider) {
				switches++
			}
		}
		stats.TotalSwitches += switches
		if distinctProviders(seq) > 1 {
			stats.SessionsWithMultipleProviders++
		}
		for _, g := range seq {
			day := "unknown"
			if !g.CreatedAt.IsZero() {
				day = g.CreatedAt.UTC().Format("2006-01-02")
			}
			k := shareKey{day: day, model: g.Model, provider: g.Provider}
			shareN[k]++
			shareCost[k] += g.Cost
		}
	}
	if stats.Sessions > 0 {
		stats.SwitchesPerSession = float64(stats.TotalSwitches) / float64(stats.Sessions)
	}
	totals := make(map[string]int64)
	for k, n := range shareN {
		totals[k.day+"\x00"+k.model] += n
	}
	for k, n := range shareN {
		share := 0.0
		if totals[k.day+"\x00"+k.model] > 0 {
			share = float64(n) / float64(totals[k.day+"\x00"+k.model])
		}
		stats.ProviderShare = append(stats.ProviderShare, ProviderShareCell{
			Day: k.day, Model: k.model, Provider: k.provider,
			N: n, Share: share, CostUSD: shareCost[k],
		})
	}
	sort.Slice(stats.ProviderShare, func(i, j int) bool {
		if stats.ProviderShare[i].Day != stats.ProviderShare[j].Day {
			return stats.ProviderShare[i].Day < stats.ProviderShare[j].Day
		}
		if stats.ProviderShare[i].Model != stats.ProviderShare[j].Model {
			return stats.ProviderShare[i].Model < stats.ProviderShare[j].Model
		}
		return stats.ProviderShare[i].Provider < stats.ProviderShare[j].Provider
	})
	return stats
}

func isDayPrecision(t time.Time) bool {
	u := t.UTC()
	return !t.IsZero() && u.Hour() == 0 && u.Minute() == 0 && u.Second() == 0 && u.Nanosecond() == 0
}

// countSpanningSessions counts distinct non-empty sessions with at least one
// record strictly before EraCutoff and one at/after it. Zero-time records
// carry no era position and are ignored.
func countSpanningSessions(gens []*UpstreamGeneration) int64 {
	before, after := map[string]bool{}, map[string]bool{}
	for _, g := range gens {
		if g == nil || g.SessionID == "" || g.CreatedAt.IsZero() {
			continue
		}
		if g.CreatedAt.UTC().Before(EraCutoff) {
			before[g.SessionID] = true
		} else {
			after[g.SessionID] = true
		}
	}
	var n int64
	for sess := range before {
		if after[sess] {
			n++
		}
	}
	return n
}

func distinctProviders(seq []*UpstreamGeneration) int {
	seen := make(map[string]bool)
	for _, g := range seq {
		seen[strings.ToLower(g.Provider)] = true
	}
	return len(seen)
}

// UpstreamMatrixCell is one model-family x OR-provider cell. Timing and
// generations sources stay labeled separately and are never blended into one
// number. Cells below minN carry Status insufficient_data.
type UpstreamMatrixCell struct {
	ModelFamily string          `json:"model_family"`
	Provider    string          `json:"provider"`
	Status      string          `json:"status"` // ok | insufficient_data
	Timing      *TimingCell     `json:"timing,omitempty"`
	Generations *GenerationCell `json:"generation_cell,omitempty"`
	// CacheTokens is the generations-grain prompt-cache token split; null when
	// no record in the cell reported both counts (unknown, never zero). It is a
	// sibling of GenerationCell, not a field inside it, so no cache ratio can
	// be pooled with the timing cell's upstream rate.
	CacheTokens *GenerationCacheTokens `json:"cache_tokens"`
}

// TimingAggregationNote labels every TimingCell aggregate: daily upstream
// aggregates are combined with an unweighted median, never pooled or
// request-weighted. Rendered in JSON (aggregation) and text output.
const TimingAggregationNote = "median-of-daily-aggregates (unweighted)"

// CacheAggregationNote names the cache combine rule in the JSON payload: each
// day's upstream ratio weighted by that day's request count.
const CacheAggregationNote = "request-weighted-mean-of-daily-ratios"

// CacheHitRateNote labels the cache value's grain and combine rule: it is the
// upstream analytics ratio for this cell, combined as a request-weighted mean
// of daily upstream ratios (each day weighted by its request count, so a
// high-volume day dominates), not the locally derived session hit rate, and
// it is never pooled with sdk/tokstats/legacy_tokrate/core grains.
const CacheHitRateNote = "upstream-reported cache_hit_rate (request-weighted mean of daily upstream ratios, each day weighted by its request count; not the local session hit rate)"

// CacheDayRate is one day's upstream cache hit rate inside a TimingCell. A
// day whose rows alias to one family folds into one value; Requests is that
// day's weight in the cell headline, so the weighting is auditable.
type CacheDayRate struct {
	Day          string  `json:"day"`
	CacheHitRate float64 `json:"cache_hit_rate"`
	Requests     int64   `json:"requests"`
}

// TimingCell aggregates the timing log for one cell. ThroughputP50 and
// TTFTAgg are medians of daily aggregates (unweighted); see Aggregation.
// CacheHitRate uses a different rule, named by CacheAggregation: a
// request-weighted mean of the daily upstream ratios. It is nil when no row
// carried a ratio or none carried a request count to weight it by (unknown),
// never zero. CacheDays lists one value per day behind it, so the headline is
// never mistaken for full coverage and its weighting can be checked.
type TimingCell struct {
	Source string `json:"source"` // openrouter-upstream timing log
	// Aggregation names the combine rule: median-of-daily-aggregates (unweighted).
	Aggregation      string         `json:"aggregation"`
	ThroughputP50    float64        `json:"throughput_p50"`
	TTFTAgg          float64        `json:"ttft_agg"`
	Requests         int64          `json:"requests"`
	DaysCovered      int            `json:"days_covered"`
	ThroughputMetric string         `json:"throughput_metric"`
	TTFTMetric       string         `json:"ttft_metric"`
	CacheMetric      string         `json:"cache_metric"`
	CacheAggregation string         `json:"cache_aggregation"`
	CacheHitRate     *float64       `json:"cache_hit_rate"`
	CacheDays        []CacheDayRate `json:"cache_days,omitempty"`
}

// FormatCacheHitRate renders an upstream cache ratio as a percentage, or
// "unknown" when no value was recorded. Unknown is never 0% or 100%.
func FormatCacheHitRate(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.1f%%", *v*100.0)
}

// GenerationCell aggregates synced generations for one cell.
type GenerationCell struct {
	Source       string  `json:"source"` // synced generations
	N            int64   `json:"n"`
	RequestShare float64 `json:"request_share"`
	CostUSD      float64 `json:"cost_usd"`
}

// CacheTokensNote labels the generation-derived prompt-cache token split's
// source: the synced generations log, i.e. a generations sync, not a live
// analytics fetch. The log can lag the analytics API (the shared mount's
// generations log is stale while its quota data is current), so the label
// travels with the value in JSON, CLI text and the web panel.
const CacheTokensNote = "synced generations log (a generations sync, not a live analytics fetch)"

// CacheDayTokens is one day's prompt-cache token split inside a
// GenerationCacheTokens block.
type CacheDayTokens struct {
	Day                  string `json:"day"`
	Records              int64  `json:"records"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CachedTokens         int64  `json:"cached_tokens"`
	UncachedPromptTokens int64  `json:"uncached_prompt_tokens"`
}

// finalize derives the uncached remainder from the summed counts.
func (d *CacheDayTokens) finalize() {
	d.UncachedPromptTokens = d.PromptTokens - d.CachedTokens
}

// GenerationCacheTokens is one matrix cell's prompt-cache token volume, from
// the synced generations records that reported both tokens_prompt and
// cached_tokens. CachedTokens is never presented as the prompt total:
// PromptTokens is the total and UncachedPromptTokens the implied remainder.
// Records without both counts are excluded and counted in UnknownRecords,
// never imputed. A cell with no such record carries no block at all
// (unknown, serialized as null); CachedShare is nil when the prompt sum is
// zero (n/a, never 0% or 100%). This is the generations grain: it is never
// pooled with the timing cell's upstream cache_hit_rate.
type GenerationCacheTokens struct {
	Source               string           `json:"source"`
	Records              int64            `json:"records"`
	UnknownRecords       int64            `json:"unknown_records"`
	PromptTokens         int64            `json:"prompt_tokens"`
	CachedTokens         int64            `json:"cached_tokens"`
	UncachedPromptTokens int64            `json:"uncached_prompt_tokens"`
	CachedShare          *float64         `json:"cached_share"`
	Days                 []CacheDayTokens `json:"days,omitempty"`
}

// finalize derives the uncached remainder and the cached share from the
// summed counts. The remainder is prompt minus cached, so a total is never
// presented as cached; the share is nil (n/a) when the prompt sum is zero.
func (ct *GenerationCacheTokens) finalize() {
	ct.UncachedPromptTokens = ct.PromptTokens - ct.CachedTokens
	if ct.PromptTokens > 0 {
		share := float64(ct.CachedTokens) / float64(ct.PromptTokens)
		ct.CachedShare = &share
	}
}

// FormatCachedShare renders the generations-grain cached share of prompt
// tokens, or "n/a" when the prompt sum is zero.
func FormatCachedShare(v *float64) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", *v*100.0)
}

// upstreamModelAliases maps exact upstream model slugs (lowercased) to
// model families. Matching is exact-map lookup only, never substring: a slug
// merely containing a family name must pass through unchanged. The table is
// a local copy rather than shared with internal/report or internal/aggregate
// because those helpers are unexported and provider cannot import aggregate
// (aggregate imports provider for the performance section envelopes: a cycle).
// Keep in sync with report.modelFamily / aggregate.speedModelFamily intent.
var upstreamModelAliases = map[string]string{
	"deepseek-flash":                        "deepseek-v4.1-flash",
	"deepseek-v4.1-flash":                   "deepseek-v4.1-flash",
	"deepseek/deepseek-v4.1-flash":          "deepseek-v4.1-flash",
	"deepseek/deepseek-v4.1-flash-20260910": "deepseek-v4.1-flash",
	"deepseek/deepseek-v4.1-flash:floor":    "deepseek-v4.1-flash",
	"deepseek-floor":                        "deepseek-v4.1-flash",
	"deepseek/deepseek-v4":                  "deepseek-v4",
	"deepseek/deepseek-v4-pro":              "deepseek-v4",
}

// upstreamModelFamily maps upstream model slugs to explicit families via
// exact alias lookup; unknown slugs pass through unchanged.
func upstreamModelFamily(model string) string {
	if fam, ok := upstreamModelAliases[strings.ToLower(strings.TrimSpace(model))]; ok {
		return fam
	}
	return model
}

// nearestRankMedian duplicates the internal/report quantile convention
// (compare.go nearest-rank sorted[ceil(q*n)-1]) without inverting the
// report->provider import direction.
func nearestRankMedian(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	idx := (len(cp) + 1) / 2 // ceil(0.5*n)
	return cp[idx-1]
}

// CutoffDay is the calendar day containing EraCutoff. Era-filtered matrix
// views exclude this day on both sources (it straddles both eras) and count
// the exclusion; the unfiltered EraAll view keeps it.
const CutoffDay = "2026-10-07"

// UpstreamMatrixResult is the era-aware matrix view: cells plus the
// cutoff-day exclusion counts for the timing and generations sides.
type UpstreamMatrixResult struct {
	Era                          string               `json:"era"`
	Cells                        []UpstreamMatrixCell `json:"cells"`
	ExcludedCutoffDayRows        int                  `json:"excluded_cutoff_day_rows"`
	ExcludedCutoffDayGenerations int                  `json:"excluded_cutoff_day_generations"`
}

// cacheWeight accumulates one cell-day's upstream cache ratios for the
// request-weighted headline: rateSum is Σ(ratio x requests) and requests is
// the weight total.
type cacheWeight struct {
	rateSum  float64
	requests int64
}

// BuildUpstreamMatrix builds model-family x OR-provider cells from the timing
// log (p50 throughput, TTFT agg, request-weighted upstream cache hit rate,
// n/request_count, days covered) and from synced generations (request share,
// cost, cached vs uncached prompt tokens). minN gates the timing side on total
// requests; generation cells report raw counts regardless.
func BuildUpstreamMatrix(timing []UpstreamTimingRow, gens []*UpstreamGeneration, sel TimingMetricSelection, era EraFilter, minN int64) UpstreamMatrixResult {
	if minN <= 0 {
		minN = 5
	}
	res := UpstreamMatrixResult{Era: string(era), Cells: []UpstreamMatrixCell{}}
	type cellKey struct{ family, provider string }
	type dayMetricAccum struct {
		sum    float64
		weight float64
	}
	tDayVals := make(map[cellKey]map[string]*dayMetricAccum)
	ttDayVals := make(map[cellKey]map[string]*dayMetricAccum)
	cDays := make(map[cellKey]map[string]*cacheWeight)
	tReq := make(map[cellKey]int64)
	tDays := make(map[cellKey]map[string]bool)
	tProv := make(map[cellKey]string)
	addDayMetric := func(dst map[cellKey]map[string]*dayMetricAccum, k cellKey, day string, v float64, req int64) {
		if dst[k] == nil {
			dst[k] = make(map[string]*dayMetricAccum)
		}
		acc := dst[k][day]
		if acc == nil {
			acc = &dayMetricAccum{}
			dst[k][day] = acc
		}
		w := float64(req)
		if w <= 0 {
			w = 1
		}
		acc.sum += v * w
		acc.weight += w
	}
	for _, r := range timing {
		if era != EraAll && r.Day == CutoffDay {
			res.ExcludedCutoffDayRows++
			continue
		}
		if d, err := time.Parse("2006-01-02", r.Day); err != nil || !era.InEra(dayEnd(d)) {
			continue
		}
		k := cellKey{family: upstreamModelFamily(r.Model), provider: r.Provider}
		tProv[k] = r.Provider
		if v, ok := r.Values[sel.Throughput]; ok {
			addDayMetric(tDayVals, k, r.Day, v, r.Requests)
		}
		if v, ok := r.Values[sel.TTFT]; ok {
			addDayMetric(ttDayVals, k, r.Day, v, r.Requests)
		}
		// The cache headline is a request-weighted mean of daily upstream
		// ratios: a day with 60,000 requests moves it far more than a day with
		// 50, which is what a reader means by hit rate. Only the upstream
		// timing row feeds it, so no other grain is pooled in. A row without a
		// recorded ratio, or without a request count to weight it by,
		// contributes nothing (unknown, never zero). Rows that alias to one
		// family on one day fold into that day's value, so the per-day list
		// and DaysCovered count days, never rows.
		if rate, ok := r.CacheRate(sel); ok && r.Requests > 0 {
			if cDays[k] == nil {
				cDays[k] = make(map[string]*cacheWeight)
			}
			w := cDays[k][r.Day]
			if w == nil {
				w = &cacheWeight{}
				cDays[k][r.Day] = w
			}
			w.rateSum += rate * float64(r.Requests)
			w.requests += r.Requests
		}
		tReq[k] += r.Requests
		if tDays[k] == nil {
			tDays[k] = make(map[string]bool)
		}
		tDays[k][r.Day] = true
	}
	gN := make(map[cellKey]int64)
	gCost := make(map[cellKey]float64)
	gProv := make(map[cellKey]string)
	famN := make(map[string]int64)
	gCache := make(map[cellKey]*GenerationCacheTokens)
	gCacheDays := make(map[cellKey]map[string]*CacheDayTokens)
	gUnknown := make(map[cellKey]int64)
	for _, g := range gens {
		if g == nil {
			continue
		}
		// The cutoff calendar day straddles both eras and the timing side
		// excludes it, so the generations side does too rather than folding a
		// half-era day into one cell. The check precedes the era filter so the
		// count names the day rule, not the instant rule. Excluded records are
		// counted, never silently dropped.
		if era != EraAll && g.CreatedAt.UTC().Format("2006-01-02") == CutoffDay {
			res.ExcludedCutoffDayGenerations++
			continue
		}
		if !era.InEra(g.CreatedAt) {
			continue
		}
		k := cellKey{family: upstreamModelFamily(g.Model), provider: g.Provider}
		gProv[k] = g.Provider
		gN[k]++
		gCost[k] += g.Cost
		famN[k.family]++
		// A record without both counts contributes nothing to the split and is
		// counted as unknown: its cache volume is not zero, it is unrecorded.
		if !g.CacheCountsKnown {
			gUnknown[k]++
			continue
		}
		ct := gCache[k]
		if ct == nil {
			ct = &GenerationCacheTokens{Source: CacheTokensNote}
			gCache[k] = ct
		}
		if gCacheDays[k] == nil {
			gCacheDays[k] = make(map[string]*CacheDayTokens)
		}
		day := g.CreatedAt.UTC().Format("2006-01-02")
		d := gCacheDays[k][day]
		if d == nil {
			d = &CacheDayTokens{Day: day}
			gCacheDays[k][day] = d
		}
		ct.Records++
		ct.PromptTokens += g.TokensPrompt
		ct.CachedTokens += g.CachedTokens
		d.Records++
		d.PromptTokens += g.TokensPrompt
		d.CachedTokens += g.CachedTokens
	}
	keys := make(map[cellKey]bool)
	for k := range tReq {
		keys[k] = true
	}
	for k := range gN {
		keys[k] = true
	}
	cells := make([]UpstreamMatrixCell, 0, len(keys))
	for k := range keys {
		cell := UpstreamMatrixCell{ModelFamily: k.family, Status: "ok"}
		if p, ok := tProv[k]; ok {
			cell.Provider = p
		} else {
			cell.Provider = gProv[k]
		}
		foldDaily := func(m map[string]*dayMetricAccum) []float64 {
			if len(m) == 0 {
				return nil
			}
			out := make([]float64, 0, len(m))
			for _, acc := range m {
				if acc.weight > 0 {
					out = append(out, acc.sum/acc.weight)
				}
			}
			return out
		}
		if vals := foldDaily(tDayVals[k]); len(vals) > 0 {
			tc := &TimingCell{
				Source:           "openrouter-upstream timing log",
				Aggregation:      TimingAggregationNote,
				ThroughputP50:    nearestRankMedian(vals),
				TTFTAgg:          nearestRankMedian(foldDaily(ttDayVals[k])),
				Requests:         tReq[k],
				DaysCovered:      len(tDays[k]),
				ThroughputMetric: sel.Throughput,
				TTFTMetric:       sel.TTFT,
				CacheMetric:      sel.CacheHitRate,
				CacheAggregation: CacheAggregationNote,
			}
			if weights, ok := cDays[k]; ok && len(weights) > 0 {
				days := make([]CacheDayRate, 0, len(weights))
				var rateSum float64
				var requests int64
				for day, w := range weights {
					days = append(days, CacheDayRate{Day: day, CacheHitRate: w.rateSum / float64(w.requests), Requests: w.requests})
					rateSum += w.rateSum
					requests += w.requests
				}
				sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })
				rate := rateSum / float64(requests)
				tc.CacheHitRate = &rate
				tc.CacheDays = days
			}
			cell.Timing = tc
			if tReq[k] < minN {
				cell.Status = "insufficient_data"
			}
		}
		if n, ok := gN[k]; ok {
			share := 0.0
			if famN[k.family] > 0 {
				share = float64(n) / float64(famN[k.family])
			}
			cell.Generations = &GenerationCell{
				Source:       "synced generations",
				N:            n,
				RequestShare: share,
				CostUSD:      gCost[k],
			}
		}
		if ct, ok := gCache[k]; ok {
			ct.UnknownRecords = gUnknown[k]
			ct.finalize()
			days := make([]CacheDayTokens, 0, len(gCacheDays[k]))
			for _, d := range gCacheDays[k] {
				d.finalize()
				days = append(days, *d)
			}
			sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })
			ct.Days = days
			cell.CacheTokens = ct
		}
		if cell.Timing == nil && cell.Generations == nil {
			cell.Status = "insufficient_data"
		}
		cells = append(cells, cell)
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].ModelFamily != cells[j].ModelFamily {
			return cells[i].ModelFamily < cells[j].ModelFamily
		}
		return cells[i].Provider < cells[j].Provider
	})
	res.Cells = cells
	return res
}

// dayEnd maps a YYYY-MM-DD day to an era-comparable instant (end of day UTC).
func dayEnd(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, time.UTC)
}
