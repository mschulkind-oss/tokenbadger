package activity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	// claude429RetryAfterCap bounds extreme/malformed Retry-After headers so a
	// single response cannot block all processes indefinitely.
	claude429BaseBackoff   = 5 * time.Minute
	claude429MaxBackoff    = 30 * time.Minute
	claude429RetryAfterCap = 1 * time.Hour
	claudeCoordEntryTTL    = 24 * time.Hour

	claudeCoordLockFile  = "claude_usage.lock"
	claudeCoordCacheFile = "claude_usage_cache.json"
)

// ClaudeCoordOptions configures cross-process Claude usage deduplication and
// optional passive inspection of yolo-jail's claude-oauth-broker cache.
//
// Note: Passive cache inspection avoids competing upstream calls whenever the
// broker cache is fresh or in an active backoff_until cooldown for the same
// token_hash. When the broker cache is stale or absent, TokenBadger falls back
// to its own flock-serialized cache/backoff; full whole-host delegation when
// stale requires an active broker RPC contract with yolo-jail.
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
// calls across all TokenBadger processes on the host via flock + shared cache
// (failing closed if coordination state cannot be locked or persisted), and
// reuses yolo-jail's claude-oauth-broker usage-cache.json when fresh or backed
// off for the same token_hash.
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

	// 1. Passive broker cache check: reuse fresh payload or active 429 cooldown
	// for the same token_hash without making any upstream HTTP call.
	brokerPath := resolveBrokerCachePath(opts.BrokerCache)
	if brokerPath != "" {
		if resp, ok := readBrokerUsageCache(brokerPath, token, now, brokerTTL); ok {
			return resp, nil
		}
	}

	// 2. Serialize across TokenBadger processes (tokenbadger.service,
	// tokenbadger-activity.service, and one-shot CLI calls) via bounded flock.
	// Fail closed on any lock/cache setup error so we never poll uncoordinated.
	cacheDir := resolveCoordCacheDir(opts.CacheDir)
	if cacheDir == "" {
		return ClaudeUsageResponse{}, errors.New("claude usage coordination cache directory unavailable")
	}
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		return ClaudeUsageResponse{}, fmt.Errorf("claude usage coordination cache unavailable: %w", err)
	}
	lockPath := filepath.Join(cacheDir, claudeCoordLockFile)
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return ClaudeUsageResponse{}, fmt.Errorf("claude usage coordination lock unavailable: %w", err)
	}
	if err := acquireCoordLock(ctx, lockFile); err != nil {
		_ = lockFile.Close()
		return ClaudeUsageResponse{}, fmt.Errorf("claude usage coordination lock failed: %w", err)
	}
	defer func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}()

	tokenKey := hashTokenKey(token)
	cachePath := filepath.Join(cacheDir, claudeCoordCacheFile)
	state := loadCoordState(cachePath)
	if entry, ok := state.Entries[tokenKey]; ok {
		if entry.BackoffUntil.After(now) {
			rem := entry.BackoffUntil.Sub(now).Seconds()
			return ClaudeUsageResponse{
				Status:     http.StatusTooManyRequests,
				RetryAfter: &rem,
			}, nil
		}
		if entry.NextAllowedAt.After(now) && len(entry.RawBody) > 0 {
			if parsed, err := parseClaude(entry.RawBody); err == nil && !anyWindowPastReset(parsed.windows, now) {
				return ClaudeUsageResponse{
					Status:              http.StatusOK,
					Windows:             parsed.windows,
					Extra:               parsed.extra,
					IgnoredKeys:         parsed.ignoredKeys,
					IgnoredKeysOmitted:  parsed.ignoredKeysOmitted,
					IgnoredShape:        parsed.ignoredShape,
					IgnoredShapeOmitted: parsed.ignoredShapeOmitted,
					RawBody:             append([]byte(nil), entry.RawBody...),
				}, nil
			}
		}
	}

	// 3. Preflight-verify coordination state persistence before calling upstream.
	// This rejects known-unwritable cache paths with 0 upstream HTTP calls and
	// prevents repeated uncoordinated requests when shared state cannot be saved.
	// (An unavoidable post-request I/O failure mid-flight still surfaces an error.)
	pruneCoordState(&state, now)
	if err := saveCoordState(cachePath, state); err != nil {
		return ClaudeUsageResponse{}, fmt.Errorf("claude usage coordination cache unwritable: %w", err)
	}

	// 4. Perform at most one upstream HTTP request and persist shared state.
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
		pruneCoordState(&state, now)
		if err := saveCoordState(cachePath, state); err != nil {
			return ClaudeUsageResponse{}, fmt.Errorf("persist claude usage coordination backoff: %w", err)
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
		pruneCoordState(&state, now)
		if err := saveCoordState(cachePath, state); err != nil {
			return ClaudeUsageResponse{}, fmt.Errorf("persist claude usage coordination cache: %w", err)
		}
	}
	return resp, nil
}

func acquireCoordLock(ctx context.Context, f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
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
		if ra > claude429RetryAfterCap {
			ra = claude429RetryAfterCap
		}
		if ra > backoff {
			backoff = ra
		}
	}
	return backoff
}

func pruneCoordState(state *claudeCoordState, now time.Time) {
	if state == nil || len(state.Entries) == 0 {
		return
	}
	for k, e := range state.Entries {
		nextExpired := e.NextAllowedAt.IsZero() || now.Sub(e.NextAllowedAt) > claudeCoordEntryTTL
		backoffExpired := e.BackoffUntil.IsZero() || now.Sub(e.BackoffUntil) > claudeCoordEntryTTL
		obsExpired := e.ObservedAt.IsZero() || now.Sub(e.ObservedAt) > claudeCoordEntryTTL
		if nextExpired && backoffExpired && obsExpired {
			delete(state.Entries, k)
		}
	}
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
// If the broker entry matches token (when token_hash is present) and is in an
// active 429 cooldown or holds a fresh usage payload, TokenBadger reuses that
// state without making any upstream HTTP call.
func readBrokerUsageCache(path, token string, now time.Time, ttl time.Duration) (ClaudeUsageResponse, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 || info.Size() > maxProviderBody*4 {
		return ClaudeUsageResponse{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ClaudeUsageResponse{}, false
	}
	var doc struct {
		TokenHash       string          `json:"token_hash"`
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

	// Never reuse another account's quota payload or 429 cooldown.
	if doc.TokenHash != "" && !tokenHashMatches(doc.TokenHash, token) {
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
		parsed, err := parseClaude(payload)
		if err != nil || len(parsed.windows) == 0 {
			continue
		}
		if anyWindowPastReset(parsed.windows, now) {
			return ClaudeUsageResponse{}, false
		}
		return ClaudeUsageResponse{
			Status:              http.StatusOK,
			Windows:             parsed.windows,
			Extra:               parsed.extra,
			IgnoredKeys:         parsed.ignoredKeys,
			IgnoredKeysOmitted:  parsed.ignoredKeysOmitted,
			IgnoredShape:        parsed.ignoredShape,
			IgnoredShapeOmitted: parsed.ignoredShapeOmitted,
			RawBody:             payload,
		}, true
	}
	return ClaudeUsageResponse{}, false
}

func tokenHashMatches(brokerHash, token string) bool {
	h := strings.ToLower(strings.TrimSpace(brokerHash))
	if len(h) < 8 || token == "" {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	full := hex.EncodeToString(sum[:])
	return strings.HasPrefix(full, h)
}

func unwrapRawJSON(raw json.RawMessage) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed)
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil
		}
		st := strings.TrimSpace(s)
		if strings.HasPrefix(st, "{") {
			return []byte(st)
		}
		// Go's encoding/json marshals []byte (such as yolo-jail's diskUsageSnapshot.Body)
		// as a standard base64 JSON string.
		if decoded, err := base64.StdEncoding.DecodeString(st); err == nil {
			dt := strings.TrimSpace(string(decoded))
			if strings.HasPrefix(dt, "{") {
				return []byte(dt)
			}
		}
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

func saveCoordState(path string, state claudeCoordState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
