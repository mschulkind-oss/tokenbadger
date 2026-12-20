package activity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// DefaultClaudePollInterval is the minimum standalone spacing between
	// upstream /api/oauth/usage calls (~12 req/hr, safely below Anthropic's
	// ~28-30 req/hr rolling 60-minute window).
	DefaultClaudePollInterval = 5 * time.Minute

	// defaultBrokerCacheTTL bounds how long a yolo-jail claude-oauth-broker
	// cached payload is reused without calling Anthropic directly.
	defaultBrokerCacheTTL = 10 * time.Minute

	// claude429BaseBackoff and claude429MaxBackoff enforce a coordinated
	// cooldown floor on HTTP 429 even when Anthropic returns Retry-After: 0.
	claude429BaseBackoff = 5 * time.Minute
	claude429MaxBackoff  = 30 * time.Minute

	claudeCoordLockFile  = "claude_usage.lock"
	claudeCoordCacheFile = "claude_usage_cache.json"
)

// ClaudeCoordOptions configures cross-process Claude usage deduplication and
// optional external broker cache delegation.
type ClaudeCoordOptions struct {
	// CacheDir stores claude_usage.lock and claude_usage_cache.json.
	// Empty defaults to os.UserCacheDir()/tokenbadger/quota.
	CacheDir string
	// BrokerCache overrides the yolo-jail claude-oauth-broker usage-cache.json
	// path. Empty checks TOKENBADGER_CLAUDE_BROKER_CACHE, then XDG data dir.
	BrokerCache string
	// MinInterval is the minimum spacing between upstream 200 OK calls.
	// Zero defaults to DefaultClaudePollInterval (5m).
	MinInterval time.Duration
	// BrokerTTL bounds how long a fresh broker cache payload is reused.
	// Zero defaults to defaultBrokerCacheTTL (10m).
	BrokerTTL time.Duration
}

type claudeCoordState struct {
	Entries map[string]claudeCoordEntry `json:"entries"`
}

type claudeCoordEntry struct {
	ObservedAt      time.Time       `json:"observed_at,omitempty"`
	NextAllowedAt   time.Time       `json:"next_allowed_at,omitempty"`
	BackoffUntil    time.Time       `json:"backoff_until,omitempty"`
	Consecutive429s int             `json:"consecutive_429s,omitempty"`
	RawBody         json.RawMessage `json:"raw_body,omitempty"`
}

// FetchClaudeUsageCoordinated serializes and deduplicates Claude /api/oauth/usage
// calls across all TokenBadger processes on the host and defers to an active
// yolo-jail claude-oauth-broker cache/backoff file when present.
func FetchClaudeUsageCoordinated(
	ctx context.Context,
	endpoint, token string,
	now time.Time,
	client *http.Client,
	opts ClaudeCoordOptions,
) (ClaudeUsageResponse, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	minInterval := opts.MinInterval
	if minInterval <= 0 {
		minInterval = DefaultClaudePollInterval
	}
	brokerTTL := opts.BrokerTTL
	if brokerTTL <= 0 {
		brokerTTL = defaultBrokerCacheTTL
	}

	// 1. Delegate to yolo-jail's claude-oauth-broker shared cache/backoff when present.
	brokerPath := resolveBrokerCachePath(opts.BrokerCache)
	if brokerPath != "" {
		if resp, ok := readBrokerUsageCache(brokerPath, now, brokerTTL); ok {
			return resp, nil
		}
	}

	// 2. Serialize across TokenBadger processes (tokenbadger.service,
	// tokenbadger-activity.service, and one-shot CLI calls) via flock.
	cacheDir := resolveCoordCacheDir(opts.CacheDir)
	var lockFile *os.File
	if cacheDir != "" {
		if err := os.MkdirAll(cacheDir, 0700); err == nil {
			if lf, err := os.OpenFile(filepath.Join(cacheDir, claudeCoordLockFile), os.O_CREATE|os.O_RDWR, 0600); err == nil {
				if syscall.Flock(int(lf.Fd()), syscall.LOCK_EX) == nil {
					lockFile = lf
					defer func() {
						_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
						_ = lockFile.Close()
					}()
				} else {
					_ = lf.Close()
				}
			}
		}
	}

	tokenKey := hashTokenKey(token)
	cachePath := ""
	state := claudeCoordState{Entries: map[string]claudeCoordEntry{}}
	if cacheDir != "" {
		cachePath = filepath.Join(cacheDir, claudeCoordCacheFile)
		state = loadCoordState(cachePath)
		if entry, ok := state.Entries[tokenKey]; ok {
			if entry.BackoffUntil.After(now) {
				rem := entry.BackoffUntil.Sub(now).Seconds()
				return ClaudeUsageResponse{
					Status:     http.StatusTooManyRequests,
					RetryAfter: &rem,
				}, nil
			}
			if entry.NextAllowedAt.After(now) && len(entry.RawBody) > 0 {
				if windows, extra, err := ParseClaudeUsage(entry.RawBody); err == nil && !anyWindowPastReset(windows, now) {
					return ClaudeUsageResponse{
						Status:  http.StatusOK,
						Windows: windows,
						Extra:   extra,
						RawBody: append([]byte(nil), entry.RawBody...),
					}, nil
				}
			}
		}
	}

	// 3. Perform at most one upstream HTTP request and persist shared state.
	resp, err := FetchClaudeUsage(ctx, endpoint, token, now, client)
	if err != nil {
		return resp, err
	}

	if resp.Status == http.StatusTooManyRequests {
		entry := state.Entries[tokenKey]
		entry.Consecutive429s++
		backoff := computeClaude429Backoff(entry.Consecutive429s, resp.RetryAfter)
		entry.ObservedAt = now
		entry.BackoffUntil = now.Add(backoff)
		state.Entries[tokenKey] = entry
		if cachePath != "" {
			saveCoordState(cachePath, state)
		}
		sec := backoff.Seconds()
		resp.RetryAfter = &sec
		return resp, nil
	}

	if resp.Status >= 200 && resp.Status < 300 && len(resp.RawBody) > 0 {
		state.Entries[tokenKey] = claudeCoordEntry{
			ObservedAt:      now,
			NextAllowedAt:   now.Add(minInterval),
			Consecutive429s: 0,
			RawBody:         append([]byte(nil), resp.RawBody...),
		}
		if cachePath != "" {
			saveCoordState(cachePath, state)
		}
	}
	return resp, nil
}

func computeClaude429Backoff(consecutive int, retryAfter *float64) time.Duration {
	if consecutive < 1 {
		consecutive = 1
	}
	backoff := claude429BaseBackoff
	for i := 1; i < consecutive && backoff < claude429MaxBackoff; i++ {
		backoff = backoff * 3 / 2
		if backoff > claude429MaxBackoff {
			backoff = claude429MaxBackoff
		}
	}
	if retryAfter != nil && *retryAfter > 0 {
		ra := durationFromSeconds(*retryAfter)
		if ra > backoff {
			backoff = ra
		}
	}
	return backoff
}

func resolveCoordCacheDir(override string) string {
	if strings.TrimSpace(override) != "" {
		return override
	}
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		return ""
	}
	return filepath.Join(cache, "tokenbadger", "quota")
}

func resolveBrokerCachePath(override string) string {
	if strings.TrimSpace(override) != "" {
		return override
	}
	if env := strings.TrimSpace(os.Getenv("TOKENBADGER_CLAUDE_BROKER_CACHE")); env != "" {
		return env
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "yolo-jail", "state", "claude-oauth-broker", "usage-cache.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "yolo-jail", "state", "claude-oauth-broker", "usage-cache.json")
}

// readBrokerUsageCache inspects yolo-jail's claude-oauth-broker usage-cache.json.
// If the broker is in an active 429 cooldown or holds a fresh usage payload,
// TokenBadger reuses that state without making any upstream HTTP call.
func readBrokerUsageCache(path string, now time.Time, ttl time.Duration) (ClaudeUsageResponse, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 || info.Size() > maxProviderBody*4 {
		return ClaudeUsageResponse{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ClaudeUsageResponse{}, false
	}
	var doc struct {
		ObservedAt      string          `json:"observed_at"`
		BackoffUntil    string          `json:"backoff_until"`
		Consecutive429s int             `json:"consecutive_429s"`
		Body            json.RawMessage `json:"body"`
		RawBody         json.RawMessage `json:"raw_body"`
		Payload         json.RawMessage `json:"payload"`
		Usage           json.RawMessage `json:"usage"`
		Response        json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ClaudeUsageResponse{}, false
	}

	// Active broker 429 cooldown: never fire upstream during broker backoff.
	if doc.BackoffUntil != "" {
		if until, err := time.Parse(time.RFC3339Nano, doc.BackoffUntil); err == nil && until.After(now) {
			rem := until.Sub(now).Seconds()
			return ClaudeUsageResponse{
				Status:     http.StatusTooManyRequests,
				RetryAfter: &rem,
			}, true
		}
	}

	// Fresh broker payload: reuse without calling Anthropic directly.
	var observedAt time.Time
	if doc.ObservedAt != "" {
		if ts, err := time.Parse(time.RFC3339Nano, doc.ObservedAt); err == nil {
			observedAt = ts
		}
	}
	if observedAt.IsZero() {
		observedAt = info.ModTime().UTC()
	}
	if now.Sub(observedAt) > ttl {
		return ClaudeUsageResponse{}, false
	}

	for _, cand := range []json.RawMessage{doc.Body, doc.RawBody, doc.Payload, doc.Usage, doc.Response, raw} {
		payload := unwrapRawJSON(cand)
		if len(payload) == 0 {
			continue
		}
		windows, extra, err := ParseClaudeUsage(payload)
		if err != nil || len(windows) == 0 {
			continue
		}
		if anyWindowPastReset(windows, now) {
			return ClaudeUsageResponse{}, false
		}
		return ClaudeUsageResponse{
			Status:  http.StatusOK,
			Windows: windows,
			Extra:   extra,
			RawBody: payload,
		}, true
	}
	return ClaudeUsageResponse{}, false
}

func unwrapRawJSON(raw json.RawMessage) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil && strings.HasPrefix(strings.TrimSpace(s), "{") {
			return []byte(s)
		}
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed)
	}
	return nil
}

func anyWindowPastReset(windows []Window, now time.Time) bool {
	for _, w := range windows {
		if w.ResetsAt != nil && !w.ResetsAt.IsZero() && now.After(*w.ResetsAt) {
			return true
		}
	}
	return false
}

func hashTokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:8])
}

func loadCoordState(path string) claudeCoordState {
	state := claudeCoordState{Entries: map[string]claudeCoordEntry{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		return state
	}
	if err := json.Unmarshal(raw, &state); err != nil || state.Entries == nil {
		state.Entries = map[string]claudeCoordEntry{}
	}
	return state
}

func saveCoordState(path string, state claudeCoordState) {
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}
