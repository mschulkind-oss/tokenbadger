package quota

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/agy"
	"github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
)

const (
	nativePerVendorTimeout      = 10 * time.Second
	nativeProbeAllTimeout       = 30 * time.Second
	nativeMaxBodyBytes          = 64 << 10
	nativeMaxConcurrency        = 6
	nativeBaseBackoff           = 60 * time.Second
	nativeMaxBackoff            = 900 * time.Second
	anthropic429BaseBackoff     = 5 * time.Minute
	anthropic429MaxBackoff      = 30 * time.Minute
	anthropicActivePollInterval = 5 * time.Minute
	anthropicIdlePollInterval   = 10 * time.Minute
)

// ErrUnavailable indicates a native vendor collector cannot probe because
// credentials or local telemetry are missing or unconfigured.
var ErrUnavailable = errors.New("quota source unavailable")

// UnavailableError is a structured error returned when a native vendor
// collector has no credentials or local telemetry.
type UnavailableError struct {
	PlanID string
	Vendor string
	Reason string
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("plan %s (vendor %s) unavailable: %s", e.PlanID, e.Vendor, e.Reason)
}

func (e *UnavailableError) Is(target error) bool {
	return target == ErrUnavailable
}

type inflightProbe struct {
	done chan struct{}
	snap *QuotaSnapshot
	err  error
}

type vendorBackoff struct {
	nextAttemptAt  time.Time
	currentBackoff time.Duration
	lastReason     string
	lastWas429     bool
}

// NativeProber probes all 6 tracked LLM quota vendors directly from host
// credentials (process environment, plus read-only Claude OAuth discovery)
// and local Antigravity telemetry without invoking ai-usagebar.
type NativeProber struct {
	resolveWindow WindowResolver
	registry      *Registry
	client        *http.Client
	envLookup     func(string) string
	metaResolver  *MetaAuthResolver
	claudeOpts    activity.Options
	now           func() time.Time

	// Optional endpoint/path overrides for testing.
	AnthropicUsageURL   string
	OpenRouterBaseURL   string
	DeepSeekBaseURL     string
	MetamuseUsageURL    string
	OpenAICodexUsageURL string
	OpenAICodexTokenURL string
	// agyUsage runs `agy usage --json` and returns its stdout; nil uses the
	// real binary. Tests inject a fake.
	agyUsage             func(context.Context) ([]byte, error)
	agyLookPath          func(string) (string, error)
	AgyLoadCodeAssistURL string
	agyTokenLookup       func(context.Context) string

	DisableBackoff bool
	// AnthropicMinPollInterval overrides the adaptive spacing between live
	// Anthropic /api/oauth/usage requests (default 5m active / 10m steady or
	// at 0%/100% with ±15% jitter when DisableBackoff is false).
	AnthropicMinPollInterval time.Duration
	// AnthropicCoordCacheDir overrides the cross-process Claude usage cache
	// directory (used by tests).
	AnthropicCoordCacheDir string
	// AnthropicBrokerCache overrides the yolo-jail claude-oauth-broker
	// usage-cache.json path (used by tests).
	AnthropicBrokerCache string

	// jitterFn returns a value in [-1, 1] for ±15% jitter (defaults to
	// pseudo-random clock-based jitter; nil in tests uses default).
	jitterFn func() float64

	mu                  sync.Mutex
	backoff             map[string]*vendorBackoff
	inflight            map[string]*inflightProbe
	anthropicCache      *QuotaSnapshot
	anthropicCacheAt    time.Time
	anthropicNextPollAt time.Time
	anthropicLastPct    float64
	anthropicHasLastPct bool
	agyPlan             string
	agyPlanAt           time.Time
}

// NewNativeProber constructs a NativeProber with bounded HTTP hygiene (no
// redirects, 10s per-vendor timeout, TLS 1.2+) and read-only env credential lookup.
func NewNativeProber(resolveWindow WindowResolver) *NativeProber {
	return &NativeProber{
		resolveWindow: resolveWindow,
		client:        newNativeHTTPClient(nativePerVendorTimeout),
		envLookup:     os.Getenv,
		now:           time.Now,
		backoff:       make(map[string]*vendorBackoff),
	}
}

// NewNativeProberWithRegistry constructs a NativeProber bound to a Registry so
// ProbeAll probes only Registry.EnabledPlans().
func NewNativeProberWithRegistry(reg *Registry) *NativeProber {
	var rw WindowResolver
	if reg != nil {
		rw = reg.WindowMinutes
	}
	p := NewNativeProber(rw)
	p.registry = reg
	return p
}

func newNativeHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (n *NativeProber) getenv(key string) string {
	if n.envLookup != nil {
		return n.envLookup(key)
	}
	return os.Getenv(key)
}

func (n *NativeProber) currentTime() time.Time {
	if n.now != nil {
		return n.now().UTC()
	}
	return time.Now().UTC()
}

func (n *NativeProber) httpClient() *http.Client {
	if n.client != nil {
		return n.client
	}
	return newNativeHTTPClient(nativePerVendorTimeout)
}

func (n *NativeProber) metaAuthResolver() *MetaAuthResolver {
	if n.metaResolver != nil {
		return n.metaResolver
	}
	r := NewDefaultMetaAuthResolver()
	if n.envLookup != nil {
		r.EnvLookup = n.envLookup
	}
	return r
}

// ResetBackoff clears all in-memory per-vendor backoff state.
func (n *NativeProber) ResetBackoff() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.backoff = make(map[string]*vendorBackoff)
}

func (n *NativeProber) checkBackoff(vendor string, now time.Time) (time.Time, string, bool) {
	if n.DisableBackoff {
		return time.Time{}, "", false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.backoff[vendor]
	if b == nil || !now.Before(b.nextAttemptAt) {
		return time.Time{}, "", false
	}
	return b.nextAttemptAt, b.lastReason, true
}

func (n *NativeProber) jitterDuration(d time.Duration, pct float64) time.Duration {
	if d <= 0 || pct <= 0 {
		return d
	}
	var unit float64
	if n.jitterFn != nil {
		unit = n.jitterFn()
	} else {
		// Deterministic-free spread in [-1, 1] without importing math/rand.
		ns := time.Now().UnixNano()
		if ns < 0 {
			ns = -ns
		}
		unit = (float64(ns%2001) / 1000.0) - 1.0
	}
	if unit < -1 {
		unit = -1
	} else if unit > 1 {
		unit = 1
	}
	factor := 1.0 + unit*pct
	return time.Duration(float64(d) * factor)
}

func (n *NativeProber) recordSuccess(vendor string) {
	if n.DisableBackoff {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.backoff[vendor]
	if b == nil {
		return
	}
	if b.lastWas429 {
		b.currentBackoff /= 2
		if b.currentBackoff < nativeBaseBackoff {
			delete(n.backoff, vendor)
			return
		}
		return
	}
	delete(n.backoff, vendor)
}

func (n *NativeProber) recordMissingCredentials(vendor string, now time.Time, reason string) {
	if n.DisableBackoff {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.backoff[vendor] = &vendorBackoff{
		nextAttemptAt:  now.Add(nativeMaxBackoff),
		currentBackoff: nativeMaxBackoff,
		lastReason:     reason,
	}
}

func (n *NativeProber) recordFailure(vendor string, now time.Time, status int, retryAfter *float64, reason string) {
	if n.DisableBackoff {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.backoff[vendor]
	if b == nil {
		b = &vendorBackoff{}
		n.backoff[vendor] = b
	}
	baseBackoff := nativeBaseBackoff
	maxBackoff := nativeMaxBackoff
	if vendor == "anthropic" && status == http.StatusTooManyRequests {
		baseBackoff = anthropic429BaseBackoff
		maxBackoff = anthropic429MaxBackoff
	}
	// Gentler 1.5x exponential backoff with ±15% jitter so multiple
	// services/hosts do not synchronize retries.
	next := b.currentBackoff * 3 / 2
	if next < baseBackoff {
		next = baseBackoff
	}
	if next > maxBackoff {
		next = maxBackoff
	}
	jittered := n.jitterDuration(next, 0.15)
	if jittered < baseBackoff {
		jittered = baseBackoff
	}
	if jittered > maxBackoff {
		jittered = maxBackoff
	}
	// Always honor Retry-After as a strict minimum floor (never retry earlier).
	if retryAfter != nil && *retryAfter > 0 {
		ra := time.Duration(*retryAfter * float64(time.Second))
		if ra > maxBackoff {
			ra = maxBackoff
		}
		if ra > jittered {
			jittered = ra
		}
		if ra > next {
			next = ra
		}
	}
	b.currentBackoff = next
	b.nextAttemptAt = now.Add(jittered)
	b.lastReason = reason
	b.lastWas429 = status == http.StatusTooManyRequests
}

// ProbeAll probes all enabled plans in Registry (or DefaultPlans if no Registry
// is attached) concurrently with bounded concurrency (maxConcurrency = 6) and
// returns snapshots in canonical plan-ID order.
func (n *NativeProber) ProbeAll(ctx context.Context) ([]*QuotaSnapshot, error) {
	plans := n.enabledPlans()
	if len(plans) == 0 {
		return nil, &UnavailableError{Reason: "no enabled plans"}
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, nativeProbeAllTimeout)
		defer cancel()
	}

	type outcome struct {
		snap *QuotaSnapshot
		err  error
	}
	results := make([]outcome, len(plans))
	sem := make(chan struct{}, nativeMaxConcurrency)
	var wg sync.WaitGroup

	for i, p := range plans {
		wg.Add(1)
		go func(idx int, plan *Plan) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = outcome{err: ctx.Err()}
				return
			}
			snap, err := n.Probe(ctx, plan)
			results[idx] = outcome{snap: snap, err: err}
		}(i, p)
	}
	wg.Wait()

	var snaps []*QuotaSnapshot
	var errs []error
	for _, r := range results {
		if r.err == nil && r.snap != nil {
			snaps = append(snaps, r.snap)
		} else if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	if len(snaps) > 0 {
		return snaps, nil
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return nil, &UnavailableError{Reason: "all enabled plans returned empty"}
}

// ProbeAllWithDebug implements DebugAllProber for NativeProber so the verbose
// debug log retains the full untruncated (redacted) provider payloads.
func (n *NativeProber) ProbeAllWithDebug(ctx context.Context) ([]*QuotaSnapshot, *BulkProbeDebug, error) {
	start := time.Now()
	snaps, err := n.ProbeAll(ctx)
	dur := time.Since(start).Seconds()

	payloads := make(map[string]json.RawMessage, len(snaps))
	found := make([]string, 0, len(snaps))
	foundSet := make(map[string]struct{}, len(snaps))
	for _, s := range snaps {
		if s == nil {
			continue
		}
		found = append(found, s.Plan)
		if norm := NormalizePlanID(s.Plan); norm != "" {
			foundSet[norm] = struct{}{}
		}
		full := s.rawPayloadFull
		if full == "" {
			full = s.RawPayload
		}
		if full == "" {
			continue
		}
		if json.Valid([]byte(full)) {
			payloads[s.Plan] = json.RawMessage(full)
		} else if b, merr := json.Marshal(full); merr == nil {
			payloads[s.Plan] = b
		}
	}
	var missing []string
	for _, p := range n.enabledPlans() {
		if p == nil {
			continue
		}
		id := NormalizePlanID(p.ID)
		if id == "" {
			continue
		}
		if _, ok := foundSet[id]; !ok {
			missing = append(missing, id)
		}
	}
	var raw string
	if len(payloads) > 0 {
		if b, merr := json.Marshal(payloads); merr == nil {
			raw = string(b)
		}
	}
	dbg := &BulkProbeDebug{
		Command:      "native",
		RawPayload:   raw,
		DurationSecs: dur,
		Success:      err == nil && len(snaps) > 0,
		StdoutBytes:  len(raw),
		PlansFound:   found,
		PlansMissing: missing,
	}
	if err != nil {
		dbg.Error = err.Error()
		dbg.ExitCode = 1
	}
	return snaps, dbg, err
}

func (n *NativeProber) enabledPlans() []*Plan {
	if n.registry != nil {
		return n.registry.EnabledPlans()
	}
	var out []*Plan
	for _, p := range DefaultPlans() {
		if p != nil && p.Enabled {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

// Probe queries a single plan using its native vendor collector.
func (n *NativeProber) Probe(ctx context.Context, plan *Plan) (*QuotaSnapshot, error) {
	if plan == nil {
		return nil, ErrUnsupportedPlan
	}
	planID := NormalizePlanID(plan.ID)
	vendor := canonicalVendorForPlan(planID, plan.Vendor)
	if vendor == "" {
		return nil, ErrUnsupportedPlan
	}

	now := n.currentTime()
	if until, reason, backedOff := n.checkBackoff(vendor, now); backedOff {
		return nil, &UnavailableError{
			PlanID: planID,
			Vendor: vendor,
			Reason: fmt.Sprintf("backed off until %s (%s)", until.Format(time.RFC3339), reason),
		}
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, nativePerVendorTimeout)
		defer cancel()
	}

	// Deduplicate concurrent probes for the same vendor so overlapping ticks
	// or manual CLI calls do not pile up duplicate upstream HTTP requests.
	n.mu.Lock()
	if n.inflight == nil {
		n.inflight = make(map[string]*inflightProbe)
	}
	if call, ok := n.inflight[vendor]; ok {
		n.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			return cloneQuotaSnapshot(call.snap), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inflightProbe{done: make(chan struct{})}
	n.inflight[vendor] = call
	n.mu.Unlock()

	defer func() {
		n.mu.Lock()
		delete(n.inflight, vendor)
		n.mu.Unlock()
		close(call.done)
	}()

	start := time.Now()
	var (
		snap *QuotaSnapshot
		err  error
	)
	switch vendor {
	case "anthropic":
		snap, err = n.probeAnthropic(ctx, planID, now)
	case "openrouter":
		snap, err = n.probeOpenRouter(ctx, planID, now)
	case "deepseek":
		snap, err = n.probeDeepSeek(ctx, planID, now)
	case "metamuse":
		snap, err = n.probeMetamuse(ctx, planID, now)
	case "antigravity":
		snap, err = n.probeAntigravity(ctx, planID, now)
	case "openai":
		snap, err = n.probeOpenAICodex(ctx, planID, now)
	default:
		call.err = ErrUnsupportedPlan
		return nil, ErrUnsupportedPlan
	}

	if err != nil {
		call.err = err
		return nil, err
	}
	snap.DurationSecs = time.Since(start).Seconds()
	snap.Source = "native:" + vendor
	if len(snap.Windows) > 0 {
		applyHeadlineWindow(snap, planID, n.resolveWindow)
		snap.BindingWindow, _ = SelectBindingWindow(snap.Windows)
	}
	call.snap = cloneQuotaSnapshot(snap)
	return snap, nil
}

func cloneQuotaSnapshot(s *QuotaSnapshot) *QuotaSnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	if len(s.Windows) > 0 {
		cp.Windows = append([]QuotaWindow(nil), s.Windows...)
	}
	if s.BindingWindow != nil {
		bw := *s.BindingWindow
		cp.BindingWindow = &bw
	}
	return &cp
}

func canonicalVendorForPlan(planID, vendor string) string {
	switch planID {
	case "anthropic-claude":
		return "anthropic"
	case "openrouter":
		return "openrouter"
	case "deepseek":
		return "deepseek"
	case "metamuse-coder":
		return "metamuse"
	case "antigravity":
		return "antigravity"
	case "openai-codex":
		return "openai"
	default:
		switch strings.ToLower(vendor) {
		case "anthropic", "openrouter", "deepseek", "metamuse", "antigravity", "openai":
			return strings.ToLower(vendor)
		default:
			return ""
		}
	}
}

func configuredWindowMinutes(planID string, resolveWindow WindowResolver) int {
	if resolveWindow != nil {
		if m := resolveWindow(planID); m > 0 {
			return m
		}
	}
	return builtinWindowMinutes(planID)
}

func applyHeadlineWindow(snap *QuotaSnapshot, planID string, resolveWindow WindowResolver) {
	if snap == nil || len(snap.Windows) == 0 {
		return
	}
	idx, rule := chooseHeadlineWindow(snap.Windows, configuredWindowMinutes(planID, resolveWindow))
	if idx < 0 || idx >= len(snap.Windows) {
		return
	}
	w := snap.Windows[idx]
	snap.UsedPercent = w.UsedPercent
	snap.WindowMinutes = w.WindowMinutes
	snap.ResetsAt = w.ResetsAt
	snap.ResetsIn = w.ResetsIn
	snap.HeadlineWindowLabel = w.Label
	snap.HeadlineWindowGroup = w.Group
	snap.HeadlineWindowRule = rule
}

// ---------------------------------------------------------------------------
// 1. Anthropic Claude (anthropic-claude)
// ---------------------------------------------------------------------------

func (n *NativeProber) resolveAnthropicToken(now time.Time) (string, string) {
	for _, key := range []string{"ANTHROPIC_OAUTH_TOKEN", "CLAUDE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if tok := strings.TrimSpace(n.getenv(key)); tok != "" {
			return tok, "env:" + key
		}
	}
	tok, status := activity.ReadClaudeCredentials(n.claudeOpts, now)
	if status == "ok" && tok != "" {
		return tok, "credentials_file"
	}
	if status == "" {
		status = "credentials_missing"
	}
	return "", status
}

func (n *NativeProber) cachedAnthropicSnapshot(now time.Time) *QuotaSnapshot {
	if n.DisableBackoff {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.anthropicCache == nil || !now.Before(n.anthropicNextPollAt) {
		return nil
	}
	// Bypass cache immediately once any window has crossed its resets_at so
	// we fetch a fresh post-reset reading on the first tick after reset.
	for _, w := range n.anthropicCache.Windows {
		if w.ResetsAt != nil && !w.ResetsAt.IsZero() && now.After(*w.ResetsAt) {
			return nil
		}
	}
	if n.anthropicCache.ResetsAt != nil && !n.anthropicCache.ResetsAt.IsZero() && now.After(*n.anthropicCache.ResetsAt) {
		return nil
	}
	return cloneQuotaSnapshot(n.anthropicCache)
}

func (n *NativeProber) storeAnthropicCache(snap *QuotaSnapshot, now time.Time) {
	if snap == nil {
		return
	}
	cp := cloneQuotaSnapshot(snap)
	curPct := snap.UsedPercent
	if bw, ok := SelectBindingWindow(snap.Windows); ok {
		curPct = bw.UsedPercent
	}

	n.mu.Lock()
	changed := n.anthropicHasLastPct && curPct != n.anthropicLastPct
	n.anthropicLastPct = curPct
	n.anthropicHasLastPct = true

	var interval time.Duration
	if n.AnthropicMinPollInterval > 0 {
		interval = n.AnthropicMinPollInterval
	} else if changed && curPct > 0 && curPct < 100 {
		interval = n.jitterDuration(anthropicActivePollInterval, 0.15)
	} else {
		// Steady/unchanged or pinned at 0%/100%: poll slower to stay well
		// below Anthropic's rate limits.
		interval = n.jitterDuration(anthropicIdlePollInterval, 0.15)
	}
	n.anthropicCache = cp
	n.anthropicCacheAt = now
	n.anthropicNextPollAt = now.Add(interval)
	n.mu.Unlock()
}

func (n *NativeProber) probeAnthropic(ctx context.Context, planID string, now time.Time) (*QuotaSnapshot, error) {
	if cached := n.cachedAnthropicSnapshot(now); cached != nil {
		return cached, nil
	}
	token, credStatus := n.resolveAnthropicToken(now)
	if token == "" {
		n.recordMissingCredentials("anthropic", now, credStatus)
		return nil, &UnavailableError{PlanID: planID, Vendor: "anthropic", Reason: credStatus}
	}

	endpoint := n.AnthropicUsageURL
	if endpoint == "" {
		endpoint = activity.ClaudeEndpoint
	}
	var resp activity.ClaudeUsageResponse
	var err error
	useCoord := !n.DisableBackoff && (n.AnthropicUsageURL == "" || n.AnthropicCoordCacheDir != "" || n.AnthropicBrokerCache != "")
	if useCoord {
		resp, err = activity.FetchClaudeUsageCoordinated(ctx, endpoint, token, now, n.httpClient(), activity.ClaudeCoordOptions{
			CacheDir:    n.AnthropicCoordCacheDir,
			BrokerCache: n.AnthropicBrokerCache,
			MinInterval: n.AnthropicMinPollInterval,
		})
	} else {
		resp, err = activity.FetchClaudeUsage(ctx, endpoint, token, now, n.httpClient())
	}
	if err != nil {
		n.recordFailure("anthropic", now, resp.Status, resp.RetryAfter, err.Error())
		return nil, err
	}
	if resp.Status < 200 || resp.Status >= 300 {
		reason := fmt.Sprintf("http %d", resp.Status)
		n.recordFailure("anthropic", now, resp.Status, resp.RetryAfter, reason)
		if resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden {
			return nil, &UnavailableError{PlanID: planID, Vendor: "anthropic", Reason: reason}
		}
		return nil, fmt.Errorf("anthropic usage %s", reason)
	}

	snap, err := parseAnthropicWindows(planID, now, resp.Windows, resp.RawBody)
	if err != nil {
		n.recordFailure("anthropic", now, resp.Status, nil, err.Error())
		return nil, err
	}
	n.recordSuccess("anthropic")
	n.storeAnthropicCache(snap, now)
	return snap, nil
}

func parseAnthropicWindows(planID string, now time.Time, actWindows []activity.Window, rawBody []byte) (*QuotaSnapshot, error) {
	if len(actWindows) == 0 {
		return nil, errors.New("anthropic usage response contained no windows")
	}
	windows := make([]QuotaWindow, 0, len(actWindows))
	for _, aw := range actWindows {
		label, winMin := mapAnthropicWindowMeta(aw.ID, aw.Label)
		qw := QuotaWindow{
			Label:         label,
			WindowMinutes: winMin,
			ResetsAt:      aw.ResetsAt,
		}
		if aw.UtilizationPercent != nil {
			qw.UsedPercent = *aw.UtilizationPercent
		} else {
			qw.NoPercent = true
		}
		windows = append(windows, qw)
	}
	if !anyWindowReportsPercent(windows) {
		return nil, errors.New("anthropic usage response contained no percent readings")
	}
	return &QuotaSnapshot{
		Plan:           planID,
		Timestamp:      now,
		Windows:        windows,
		RawPayload:     truncateRawPayload(string(rawBody)),
		rawPayloadFull: string(rawBody),
	}, nil
}

func mapAnthropicWindowMeta(id, fallbackLabel string) (string, int) {
	switch id {
	case "five_hour":
		return "Session (5h)", 300
	case "seven_day":
		return "Weekly (7d)", 10080
	default:
		winMin := 0
		if strings.HasPrefix(id, "five_hour") {
			winMin = 300
		} else if strings.HasPrefix(id, "seven_day") {
			winMin = 10080
		}
		label := fallbackLabel
		if label == "" {
			label = id
		}
		return label, winMin
	}
}

// ---------------------------------------------------------------------------
// 2. OpenRouter (openrouter)
// ---------------------------------------------------------------------------

func (n *NativeProber) probeOpenRouter(ctx context.Context, planID string, now time.Time) (*QuotaSnapshot, error) {
	apiKey := strings.TrimSpace(n.getenv("OPENROUTER_API_KEY"))
	mgmtKey := strings.TrimSpace(n.getenv("OPENROUTER_MANAGEMENT_KEY"))
	if apiKey == "" && mgmtKey == "" {
		n.recordMissingCredentials("openrouter", now, "missing OPENROUTER_API_KEY / OPENROUTER_MANAGEMENT_KEY")
		return nil, &UnavailableError{PlanID: planID, Vendor: "openrouter", Reason: "missing OPENROUTER_API_KEY / OPENROUTER_MANAGEMENT_KEY"}
	}

	base := strings.TrimRight(n.OpenRouterBaseURL, "/")
	if base == "" {
		base = "https://openrouter.ai"
	}

	creditsKey := mgmtKey
	if creditsKey == "" {
		creditsKey = apiKey
	}
	keyToken := apiKey
	if keyToken == "" {
		keyToken = mgmtKey
	}

	var creditsBody, keyBody []byte
	var creditsStatus, keyStatus int
	var creditsRetry, keyRetry *float64
	var creditsErr, keyErr error

	creditsBody, creditsStatus, creditsRetry, creditsErr = n.doGet(ctx, base+"/api/v1/credits", creditsKey, nil)
	keyBody, keyStatus, keyRetry, keyErr = n.doGet(ctx, base+"/api/v1/key", keyToken, nil)

	snap, parseErr := parseOpenRouter(planID, now, creditsBody, keyBody)
	if parseErr != nil {
		status := creditsStatus
		retry := creditsRetry
		if status == 0 || (keyStatus >= 400 && status < 400) {
			status = keyStatus
			retry = keyRetry
		}
		reason := parseErr.Error()
		if creditsErr != nil {
			reason = creditsErr.Error()
		} else if keyErr != nil {
			reason = keyErr.Error()
		}
		n.recordFailure("openrouter", now, status, retry, reason)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, &UnavailableError{PlanID: planID, Vendor: "openrouter", Reason: fmt.Sprintf("http %d", status)}
		}
		return nil, fmt.Errorf("openrouter probe failed: %s", reason)
	}

	n.recordSuccess("openrouter")
	return snap, nil
}

func parseOpenRouter(planID string, now time.Time, creditsBody, keyBody []byte) (*QuotaSnapshot, error) {
	var totalCredits, totalUsage, keyUsage, keyLimit, keyRemaining *float64

	if len(creditsBody) > 0 {
		var resp struct {
			Data *struct {
				TotalCredits *float64 `json:"total_credits"`
				TotalUsage   *float64 `json:"total_usage"`
			} `json:"data"`
		}
		if err := json.Unmarshal(creditsBody, &resp); err == nil && resp.Data != nil {
			totalCredits = resp.Data.TotalCredits
			totalUsage = resp.Data.TotalUsage
		}
	}

	if len(keyBody) > 0 {
		var resp struct {
			Data *struct {
				Usage          *float64 `json:"usage"`
				Limit          *float64 `json:"limit"`
				LimitRemaining *float64 `json:"limit_remaining"`
			} `json:"data"`
		}
		if err := json.Unmarshal(keyBody, &resp); err == nil && resp.Data != nil {
			keyUsage = resp.Data.Usage
			keyLimit = resp.Data.Limit
			keyRemaining = resp.Data.LimitRemaining
		}
	}

	snap := &QuotaSnapshot{
		Plan:      planID,
		Timestamp: now,
		Currency:  "USD",
	}

	if totalCredits != nil {
		snap.LimitUSD = totalCredits
	} else if keyLimit != nil {
		snap.LimitUSD = keyLimit
	}

	if totalUsage != nil {
		snap.UsedUSD = totalUsage
	} else if keyUsage != nil {
		snap.UsedUSD = keyUsage
	}

	if totalCredits != nil && totalUsage != nil {
		bal := *totalCredits - *totalUsage
		snap.BalanceUSD = &bal
	} else if keyRemaining != nil {
		snap.BalanceUSD = keyRemaining
	}

	if snap.BalanceUSD == nil && snap.UsedUSD == nil && snap.LimitUSD == nil {
		return nil, errors.New("no openrouter credit or key data")
	}

	if snap.LimitUSD != nil && *snap.LimitUSD > 0 && snap.UsedUSD != nil {
		pct := (*snap.UsedUSD / *snap.LimitUSD) * 100.0
		if pct < 0 {
			pct = 0
		}
		snap.Windows = []QuotaWindow{{Label: "Credits", UsedPercent: pct}}
	} else {
		snap.Windows = []QuotaWindow{{Label: "Credits", NoPercent: true}}
	}

	switch {
	case len(creditsBody) > 0:
		snap.RawPayload = truncateRawPayload(string(creditsBody))
		snap.rawPayloadFull = string(creditsBody)
	case len(keyBody) > 0:
		snap.RawPayload = truncateRawPayload(string(keyBody))
		snap.rawPayloadFull = string(keyBody)
	}
	return snap, nil
}

// ---------------------------------------------------------------------------
// 3. DeepSeek (deepseek)
// ---------------------------------------------------------------------------

func (n *NativeProber) probeDeepSeek(ctx context.Context, planID string, now time.Time) (*QuotaSnapshot, error) {
	apiKey := strings.TrimSpace(n.getenv("DEEPSEEK_API_KEY"))
	if apiKey == "" {
		n.recordMissingCredentials("deepseek", now, "missing DEEPSEEK_API_KEY")
		return nil, &UnavailableError{PlanID: planID, Vendor: "deepseek", Reason: "missing DEEPSEEK_API_KEY"}
	}

	base := strings.TrimRight(n.DeepSeekBaseURL, "/")
	if base == "" {
		base = "https://api.deepseek.com"
	}

	body, status, retryAfter, err := n.doGet(ctx, base+"/user/balance", apiKey, nil)
	if err != nil {
		n.recordFailure("deepseek", now, status, retryAfter, err.Error())
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, &UnavailableError{PlanID: planID, Vendor: "deepseek", Reason: fmt.Sprintf("http %d", status)}
		}
		return nil, err
	}

	snap, err := parseDeepSeekQuota(planID, now, body)
	if err != nil {
		n.recordFailure("deepseek", now, status, nil, err.Error())
		return nil, err
	}
	n.recordSuccess("deepseek")
	return snap, nil
}

func parseDeepSeekQuota(planID string, now time.Time, body []byte) (*QuotaSnapshot, error) {
	var resp struct {
		IsAvailable  bool `json:"is_available"`
		BalanceInfos []struct {
			Currency        string          `json:"currency"`
			TotalBalance    json.RawMessage `json:"total_balance"`
			GrantedBalance  json.RawMessage `json:"granted_balance"`
			ToppedUpBalance json.RawMessage `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid deepseek balance json: %w", err)
	}
	if len(resp.BalanceInfos) == 0 {
		return nil, errors.New("deepseek balance_infos empty")
	}

	chosen := resp.BalanceInfos[0]
	for _, info := range resp.BalanceInfos {
		if strings.EqualFold(info.Currency, "USD") {
			chosen = info
			break
		}
	}
	bal, err := parseFlexibleFloat(chosen.TotalBalance)
	if err != nil {
		return nil, fmt.Errorf("invalid deepseek total_balance: %w", err)
	}
	cur := chosen.Currency
	if cur == "" {
		cur = "USD"
	}
	var balUSD *float64
	if strings.EqualFold(cur, "USD") {
		balUSD = &bal
	}

	return &QuotaSnapshot{
		Plan:           planID,
		Timestamp:      now,
		BalanceUSD:     balUSD,
		Currency:       cur,
		Windows:        []QuotaWindow{{Label: "Balance", NoPercent: true}},
		RawPayload:     truncateRawPayload(string(body)),
		rawPayloadFull: string(body),
	}, nil
}

// ---------------------------------------------------------------------------
// 4. Meta Muse Coder (metamuse-coder)
// ---------------------------------------------------------------------------

func (n *NativeProber) probeMetamuse(ctx context.Context, planID string, now time.Time) (*QuotaSnapshot, error) {
	auth, err := n.metaAuthResolver().Resolve()
	if err != nil {
		n.recordMissingCredentials("metamuse", now, err.Error())
		return nil, &UnavailableError{PlanID: planID, Vendor: "metamuse", Reason: err.Error()}
	}

	endpoint := n.MetamuseUsageURL
	if endpoint == "" {
		endpoint = strings.TrimSpace(n.getenv("METAMUSE_API_URL"))
	}
	if endpoint == "" {
		endpoint = "https://api.metamuse.ai/v1/user/quota"
	}

	body, status, retryAfter, err := n.doGet(ctx, endpoint, auth.Token, nil)
	if err != nil {
		n.recordFailure("metamuse", now, status, retryAfter, err.Error())
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, &UnavailableError{PlanID: planID, Vendor: "metamuse", Reason: fmt.Sprintf("http %d", status)}
		}
		return nil, err
	}

	snap, err := parseMetamuse(planID, now, body)
	if err != nil {
		n.recordFailure("metamuse", now, status, nil, err.Error())
		return nil, err
	}
	n.recordSuccess("metamuse")
	return snap, nil
}

func parseMetamuse(planID string, now time.Time, body []byte) (*QuotaSnapshot, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("invalid metamuse quota json: %w", err)
	}

	// Unwrap {"data": {...}} if present.
	if dataRaw, ok := raw["data"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(dataRaw, &inner) == nil && len(inner) > 0 {
			raw = inner
		}
	}

	snap := &QuotaSnapshot{
		Plan:           planID,
		Timestamp:      now,
		RawPayload:     truncateRawPayload(string(body)),
		rawPayloadFull: string(body),
	}

	if pt := stringFromMap(raw, "plan_type", "plan", "tier"); pt != "" {
		snap.PlanType = pt
	}

	var windows []QuotaWindow

	// Check explicit windows/metrics arrays.
	for _, arrayKey := range []string{"windows", "metrics"} {
		if arrRaw, ok := raw[arrayKey]; ok {
			var items []map[string]json.RawMessage
			if json.Unmarshal(arrRaw, &items) == nil {
				for _, item := range items {
					if w, ok := parseGenericWindow(item); ok {
						windows = append(windows, w)
					}
				}
			}
		}
	}

	// Check named window objects.
	for _, named := range []struct {
		key     string
		label   string
		minutes int
	}{
		{"five_hour", "Session (5h)", 300},
		{"session", "Session (5h)", 300},
		{"seven_day", "Weekly (7d)", 10080},
		{"weekly", "Weekly (7d)", 10080},
	} {
		if objRaw, ok := raw[named.key]; ok {
			var obj map[string]json.RawMessage
			if json.Unmarshal(objRaw, &obj) == nil && len(obj) > 0 {
				if w, ok := parseGenericWindow(obj); ok {
					if w.Label == "" {
						w.Label = named.label
					}
					if w.WindowMinutes == 0 {
						w.WindowMinutes = named.minutes
					}
					windows = append(windows, w)
				}
			}
		}
	}

	// Top-level percent fallback.
	if len(windows) == 0 {
		if w, ok := parseGenericWindow(raw); ok {
			if w.Label == "" {
				w.Label = "Session (5h)"
			}
			if w.WindowMinutes == 0 {
				w.WindowMinutes = 300
			}
			windows = append(windows, w)
		}
	}

	if bal, ok := floatFromMap(raw, "balance_usd", "balance"); ok {
		snap.BalanceUSD = &bal
		snap.Currency = "USD"
	}
	if used, ok := floatFromMap(raw, "used_usd"); ok {
		snap.UsedUSD = &used
		snap.Currency = "USD"
	}
	if lim, ok := floatFromMap(raw, "limit_usd"); ok {
		snap.LimitUSD = &lim
		snap.Currency = "USD"
	}

	if len(windows) == 0 && snap.BalanceUSD == nil && snap.UsedUSD == nil && snap.LimitUSD == nil {
		return nil, errors.New("metamuse quota response contained no recognized quota fields")
	}

	snap.Windows = windows
	return snap, nil
}

// ---------------------------------------------------------------------------
// 5. Antigravity (antigravity)
// ---------------------------------------------------------------------------

type antigravityEdgeKey struct {
	modelID string
	pool    string
	window  string
}

type antigravityBucketEntry struct {
	edge     agy.QuotaEdge
	resetsAt *time.Time
	group    string
	label    string
	winMin   int
}

func resolveAntigravityResetAt(e agy.QuotaEdge) *time.Time {
	if e.ResetTime != nil {
		return e.ResetTime
	}
	if e.ResetInSeconds != nil && e.ObservedAt != nil {
		t := e.ObservedAt.Add(time.Duration(*e.ResetInSeconds * float64(time.Second))).UTC()
		return &t
	}
	return nil
}

func normalizeAntigravityBucket(bucket, window, modelID string) (key antigravityEdgeKey, group, label string, winMin int) {
	b := strings.ToLower(strings.TrimSpace(bucket))
	w := strings.ToLower(strings.TrimSpace(window))
	if w == "unknown" {
		w = ""
	}
	switch b {
	case "gemini-5h":
		return antigravityEdgeKey{pool: "gemini", window: "5h"}, "Gemini Models", "5-Hour", 300
	case "gemini-weekly":
		return antigravityEdgeKey{pool: "gemini", window: "weekly"}, "Gemini Models", "Weekly", 10080
	case "3p-5h":
		return antigravityEdgeKey{pool: "3p", window: "5h"}, "Claude & GPT Models", "5-Hour", 300
	case "3p-weekly":
		return antigravityEdgeKey{pool: "3p", window: "weekly"}, "Claude & GPT Models", "Weekly", 10080
	}

	if w == "" {
		switch {
		case strings.HasSuffix(b, "-5h"):
			w = "5h"
		case strings.HasSuffix(b, "-weekly"):
			w = "weekly"
		}
	}
	switch w {
	case "5h":
		winMin = 300
	case "weekly":
		winMin = 10080
	}

	if b != "" {
		return antigravityEdgeKey{pool: b, window: w}, "", strings.TrimSpace(bucket), winMin
	}
	label = strings.TrimSpace(modelID)
	if label == "" {
		label = "Quota"
	}
	return antigravityEdgeKey{modelID: modelID, window: w}, "", label, winMin
}

func shouldReplaceAntigravityEdge(prev, cand agy.QuotaEdge) bool {
	if cand.ObservedAt != nil && prev.ObservedAt != nil {
		return !cand.ObservedAt.Before(*prev.ObservedAt)
	}
	if cand.ObservedAt != nil && prev.ObservedAt == nil {
		return true
	}
	if cand.ObservedAt == nil && prev.ObservedAt != nil {
		return false
	}
	return true
}

func antigravityGroupRank(group string) int {
	switch group {
	case "Gemini Models":
		return 0
	case "Claude & GPT Models":
		return 1
	case "":
		return 2
	default:
		return 3
	}
}

func parseAntigravityResult(planID string, now time.Time, res agy.Result) (*QuotaSnapshot, error) {
	latest := make(map[antigravityEdgeKey]antigravityBucketEntry)
	var planTier string
	for _, e := range res.QuotaEdges {
		if e.RemainingFraction == nil {
			continue
		}
		resetsAt := resolveAntigravityResetAt(e)
		if !e.Disabled && resetsAt != nil && !resetsAt.IsZero() && resetsAt.Before(now) {
			continue
		}
		k, group, label, winMin := normalizeAntigravityBucket(e.Bucket, e.Window, e.ModelID)
		if prev, exists := latest[k]; exists && !shouldReplaceAntigravityEdge(prev.edge, e) {
			continue
		}
		latest[k] = antigravityBucketEntry{
			edge:     e,
			resetsAt: resetsAt,
			group:    group,
			label:    label,
			winMin:   winMin,
		}
		if e.PlanTier != "" {
			planTier = e.PlanTier
		}
	}
	if len(latest) == 0 {
		return nil, errors.New("no antigravity quota observations in telemetry")
	}

	windows := make([]QuotaWindow, 0, len(latest))
	for _, entry := range latest {
		usedPct := (1.0 - *entry.edge.RemainingFraction) * 100.0
		if usedPct < 0 {
			usedPct = 0
		} else if usedPct > 100 {
			usedPct = 100
		}
		w := QuotaWindow{
			Label:         entry.label,
			Group:         entry.group,
			UsedPercent:   usedPct,
			WindowMinutes: entry.winMin,
			ResetsAt:      entry.resetsAt,
		}
		if entry.edge.Disabled {
			w.UsedPercent, w.ResetsAt = 0, nil
			w.NoPercent, w.Disabled = true, true
		}
		windows = append(windows, w)
	}

	sort.Slice(windows, func(i, j int) bool {
		ri, rj := antigravityGroupRank(windows[i].Group), antigravityGroupRank(windows[j].Group)
		if ri != rj {
			return ri < rj
		}
		if windows[i].Group != windows[j].Group {
			return windows[i].Group < windows[j].Group
		}
		if windows[i].WindowMinutes != windows[j].WindowMinutes {
			return windows[i].WindowMinutes < windows[j].WindowMinutes
		}
		return windows[i].Label < windows[j].Label
	})

	return &QuotaSnapshot{
		Plan:      planID,
		Timestamp: now,
		PlanType:  planTier,
		Windows:   windows,
	}, nil
}

// ---------------------------------------------------------------------------
// 6. OpenAI Codex (openai-codex)
// ---------------------------------------------------------------------------

func (n *NativeProber) probeOpenAICodex(ctx context.Context, planID string, now time.Time) (*QuotaSnapshot, error) {
	// An explicit Yolo subscription grant pins both the account and endpoint
	// and wins over any environment token. A broker failure fails visibly: it
	// never falls back to environment tokens or Codex credential files.
	broker := n.getenv(codexBrokerSocket) != ""
	token := strings.TrimSpace(n.getenv("OPENAI_CODEX_ACCESS_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(n.getenv("CODEX_ACCESS_TOKEN"))
	}
	accountID := strings.TrimSpace(n.getenv("OPENAI_CODEX_ACCOUNT_ID"))
	if !broker && token == "" {
		// No grant and no explicit token: nothing to read. The Codex CLI's
		// own login files are never read or refreshed here.
		reason := "no OpenAI subscription grant (YOLO_OPENAI_ACCESS_SOCKET); launch under `yolo host --credentials-only --with-credentials all,openai-codex`"
		n.recordMissingCredentials("openai", now, reason)
		return nil, &UnavailableError{PlanID: planID, Vendor: "openai", Reason: reason}
	}

	endpoint := n.OpenAICodexUsageURL
	if endpoint == "" {
		endpoint = strings.TrimSpace(n.getenv("OPENAI_CODEX_USAGE_URL"))
	}
	if endpoint == "" {
		endpoint = codexUsageURL
	}

	request := func() ([]byte, int, *float64, error) {
		if broker {
			var err error
			token, accountID, err = n.brokerCodexAccess(ctx)
			if err != nil {
				return nil, 0, nil, err
			}
			endpoint = codexUsageURL
		}
		var extraHeaders map[string]string
		if accountID != "" {
			extraHeaders = map[string]string{"ChatGPT-Account-Id": accountID}
		}
		return n.doGet(ctx, endpoint, token, extraHeaders)
	}
	body, status, retryAfter, err := request()
	if broker && status == http.StatusUnauthorized && ctx.Err() == nil {
		body, status, retryAfter, err = request()
	}
	if err != nil {
		n.recordFailure("openai", now, status, retryAfter, err.Error())
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, &UnavailableError{PlanID: planID, Vendor: "openai", Reason: fmt.Sprintf("http %d", status)}
		}
		return nil, err
	}

	snap, err := parseOpenAICodex(planID, now, body)
	if err != nil {
		n.recordFailure("openai", now, status, nil, err.Error())
		return nil, err
	}
	n.recordSuccess("openai")
	return snap, nil
}

type codexRateWindow struct {
	UsedPercent        *float64        `json:"used_percent"`
	LimitWindowSeconds *int            `json:"limit_window_seconds"`
	ResetAfterSeconds  *float64        `json:"reset_after_seconds"`
	ResetAt            json.RawMessage `json:"reset_at"`
}

func parseOpenAICodex(planID string, now time.Time, body []byte) (*QuotaSnapshot, error) {
	var resp struct {
		PlanType  string `json:"plan_type"`
		RateLimit *struct {
			PrimaryWindow   *codexRateWindow `json:"primary_window"`
			SecondaryWindow *codexRateWindow `json:"secondary_window"`
		} `json:"rate_limit"`
		CodeReviewRateLimit *struct {
			PrimaryWindow *codexRateWindow `json:"primary_window"`
		} `json:"code_review_rate_limit"`
		Credits *struct {
			HasCredits bool            `json:"has_credits"`
			Unlimited  bool            `json:"unlimited"`
			Balance    json.RawMessage `json:"balance"`
		} `json:"credits"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid openai-codex usage json: %w", err)
	}

	var windows []QuotaWindow
	if resp.RateLimit != nil {
		if w, ok := convertCodexWindow(resp.RateLimit.PrimaryWindow, "Session (5h)", now); ok {
			windows = append(windows, w)
		}
		if w, ok := convertCodexWindow(resp.RateLimit.SecondaryWindow, "Weekly (7d)", now); ok {
			windows = append(windows, w)
		}
	}
	if resp.CodeReviewRateLimit != nil {
		if w, ok := convertCodexWindow(resp.CodeReviewRateLimit.PrimaryWindow, "Code Review", now); ok {
			windows = append(windows, w)
		}
	}

	var balPtr *float64
	var currency string
	if resp.Credits != nil && len(resp.Credits.Balance) > 0 && string(resp.Credits.Balance) != "null" {
		if bal, err := parseFlexibleFloat(resp.Credits.Balance); err == nil {
			balPtr = &bal
			currency = "USD"
		}
	}

	if len(windows) == 0 && balPtr == nil {
		return nil, errors.New("openai-codex usage response contained no windows or balance")
	}

	return &QuotaSnapshot{
		Plan:           planID,
		Timestamp:      now,
		PlanType:       resp.PlanType,
		Windows:        windows,
		BalanceUSD:     balPtr,
		Currency:       currency,
		RawPayload:     truncateRawPayload(string(body)),
		rawPayloadFull: string(body),
	}, nil
}

func convertCodexWindow(cw *codexRateWindow, defaultLabel string, now time.Time) (QuotaWindow, bool) {
	if cw == nil || cw.UsedPercent == nil {
		return QuotaWindow{}, false
	}
	winMin := 0
	if cw.LimitWindowSeconds != nil && *cw.LimitWindowSeconds > 0 {
		winMin = *cw.LimitWindowSeconds / 60
	}
	label := defaultLabel
	if label == "Session (5h)" && winMin == 10080 {
		label = "Weekly (7d)"
	}
	var resetsAt *time.Time
	if len(cw.ResetAt) > 0 && string(cw.ResetAt) != "null" {
		if ts, ok := parseFlexibleTime(cw.ResetAt); ok {
			resetsAt = &ts
		}
	} else if cw.ResetAfterSeconds != nil && *cw.ResetAfterSeconds >= 0 {
		t := now.Add(time.Duration(*cw.ResetAfterSeconds * float64(time.Second))).UTC()
		resetsAt = &t
	}
	return QuotaWindow{
		Label:         label,
		UsedPercent:   *cw.UsedPercent,
		WindowMinutes: winMin,
		ResetsAt:      resetsAt,
	}, true
}

// ---------------------------------------------------------------------------
// Shared HTTP & JSON helpers
// ---------------------------------------------------------------------------

func (n *NativeProber) doGet(ctx context.Context, endpoint, bearerToken string, extraHeaders map[string]string) ([]byte, int, *float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "tokenbadger-quota/1")
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := n.httpClient().Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()

	retryAfter := parseHTTPRetryAfter(resp.Header.Get("Retry-After"), n.currentTime())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never read or persist non-2xx error bodies.
		return nil, resp.StatusCode, retryAfter, fmt.Errorf("http %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, nativeMaxBodyBytes+1))
	if err != nil {
		return nil, resp.StatusCode, retryAfter, err
	}
	if len(body) > nativeMaxBodyBytes {
		return nil, resp.StatusCode, retryAfter, fmt.Errorf("response body exceeded %d bytes", nativeMaxBodyBytes)
	}
	return body, resp.StatusCode, retryAfter, nil
}

func parseHTTPRetryAfter(value string, now time.Time) *float64 {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if secs, err := strconv.ParseFloat(value, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) && secs >= 0 {
		return &secs
	}
	if t, err := http.ParseTime(value); err == nil {
		secs := t.Sub(now).Seconds()
		if secs < 0 {
			secs = 0
		}
		return &secs
	}
	return nil
}

func parseFlexibleFloat(raw json.RawMessage) (float64, error) {
	if len(raw) == 0 {
		return 0, errors.New("empty")
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, errors.New("non-finite float")
		}
		return f, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return 0, err
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, errors.New("non-finite float")
		}
		return v, nil
	}
	return 0, errors.New("not numeric")
}

func parseFlexibleTime(raw json.RawMessage) (time.Time, bool) {
	var unix float64
	if err := json.Unmarshal(raw, &unix); err == nil && unix > 0 {
		if unix > 1e12 {
			unix /= 1000
		}
		sec := int64(unix)
		nsec := int64((unix - float64(sec)) * 1e9)
		return time.Unix(sec, nsec).UTC(), true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

func stringFromMap(m map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil && s != "" {
				return s
			}
		}
	}
	return ""
}

func floatFromMap(m map[string]json.RawMessage, keys ...string) (float64, bool) {
	for _, k := range keys {
		if raw, ok := m[k]; ok && string(raw) != "null" {
			if f, err := parseFlexibleFloat(raw); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func parseGenericWindow(m map[string]json.RawMessage) (QuotaWindow, bool) {
	pct, ok := floatFromMap(m, "used_percent", "percent", "utilization")
	if !ok {
		return QuotaWindow{}, false
	}
	w := QuotaWindow{
		Label:       stringFromMap(m, "label", "name"),
		UsedPercent: pct,
	}
	if wm, ok := floatFromMap(m, "window_minutes"); ok && wm > 0 {
		w.WindowMinutes = int(wm)
	} else if ws, ok := floatFromMap(m, "window_secs", "limit_window_seconds"); ok && ws > 0 {
		w.WindowMinutes = int(ws / 60)
	}
	if raw, ok := m["resets_at"]; ok && string(raw) != "null" {
		if t, ok := parseFlexibleTime(raw); ok {
			w.ResetsAt = &t
		}
	}
	return w, true
}

// VendorCredentialStatus describes the credential or local telemetry
// provenance for one of the six native quota vendors.
type VendorCredentialStatus struct {
	PlanID    string `json:"plan_id"`
	Vendor    string `json:"vendor"`
	Available bool   `json:"available"`
	Source    string `json:"source,omitempty"`
	Fallback  bool   `json:"fallback,omitempty"`
	Detail    string `json:"detail"`
}

// CredentialProvenance inspects process env (injected by yolo host) and,
// for Anthropic/Claude only, read-only .credentials.json fallback without
// making any network call or refreshing tokens.
func (n *NativeProber) CredentialProvenance(now time.Time) []VendorCredentialStatus {
	if now.IsZero() {
		now = n.currentTime()
	}
	out := make([]VendorCredentialStatus, 0, 6)

	// 1. anthropic-claude
	tok, claudeSrc := n.resolveAnthropicToken(now)
	switch {
	case tok != "" && strings.HasPrefix(claudeSrc, "env:"):
		out = append(out, VendorCredentialStatus{
			PlanID:    "anthropic-claude",
			Vendor:    "anthropic",
			Available: true,
			Source:    claudeSrc,
			Detail:    claudeSrc + " (yolo host env)",
		})
	case tok != "" && claudeSrc == "credentials_file":
		out = append(out, VendorCredentialStatus{
			PlanID:    "anthropic-claude",
			Vendor:    "anthropic",
			Available: true,
			Source:    "credentials_file",
			Fallback:  true,
			Detail:    "read-only .credentials.json fallback (no token refresh; prefer yolo env ANTHROPIC_OAUTH_TOKEN)",
		})
	default:
		out = append(out, VendorCredentialStatus{
			PlanID:    "anthropic-claude",
			Vendor:    "anthropic",
			Available: false,
			Detail:    "missing env (ANTHROPIC_OAUTH_TOKEN/CLAUDE_OAUTH_TOKEN/CLAUDE_CODE_OAUTH_TOKEN) and .credentials.json (" + claudeSrc + ")",
		})
	}

	// 2. openrouter
	if k := strings.TrimSpace(n.getenv("OPENROUTER_API_KEY")); k != "" {
		out = append(out, VendorCredentialStatus{
			PlanID:    "openrouter",
			Vendor:    "openrouter",
			Available: true,
			Source:    "env:OPENROUTER_API_KEY",
			Detail:    "env:OPENROUTER_API_KEY (yolo host env)",
		})
	} else if k := strings.TrimSpace(n.getenv("OPENROUTER_MANAGEMENT_KEY")); k != "" {
		out = append(out, VendorCredentialStatus{
			PlanID:    "openrouter",
			Vendor:    "openrouter",
			Available: true,
			Source:    "env:OPENROUTER_MANAGEMENT_KEY",
			Detail:    "env:OPENROUTER_MANAGEMENT_KEY (yolo host env)",
		})
	} else {
		out = append(out, VendorCredentialStatus{
			PlanID:    "openrouter",
			Vendor:    "openrouter",
			Available: false,
			Detail:    "missing env (OPENROUTER_API_KEY / OPENROUTER_MANAGEMENT_KEY)",
		})
	}

	// 3. deepseek
	if k := strings.TrimSpace(n.getenv("DEEPSEEK_API_KEY")); k != "" {
		out = append(out, VendorCredentialStatus{
			PlanID:    "deepseek",
			Vendor:    "deepseek",
			Available: true,
			Source:    "env:DEEPSEEK_API_KEY",
			Detail:    "env:DEEPSEEK_API_KEY (yolo host env)",
		})
	} else {
		out = append(out, VendorCredentialStatus{
			PlanID:    "deepseek",
			Vendor:    "deepseek",
			Available: false,
			Detail:    "missing env (DEEPSEEK_API_KEY)",
		})
	}

	// 4. metamuse-coder
	if auth, err := n.metaAuthResolver().Resolve(); err == nil && auth != nil && auth.Token != "" {
		out = append(out, VendorCredentialStatus{
			PlanID:    "metamuse-coder",
			Vendor:    "metamuse",
			Available: true,
			Source:    auth.Source,
			Detail:    auth.Source + " (yolo host env)",
		})
	} else {
		out = append(out, VendorCredentialStatus{
			PlanID:    "metamuse-coder",
			Vendor:    "metamuse",
			Available: false,
			Detail:    "missing env (METAMUSE_API_KEY / METAMUSE_TOKEN)",
		})
	}

	// 5. antigravity (`agy usage --json`)
	if path, err := n.lookAgy(); err == nil {
		out = append(out, VendorCredentialStatus{
			PlanID:    "antigravity",
			Vendor:    "antigravity",
			Available: true,
			Source:    "cli:agy",
			Detail:    "agy usage --json (" + path + ")",
		})
	} else {
		out = append(out, VendorCredentialStatus{
			PlanID:    "antigravity",
			Vendor:    "antigravity",
			Available: false,
			Detail:    "missing `agy` binary on PATH (quota is read with `agy usage --json`)",
		})
	}

	// 6. openai-codex
	if n.getenv(codexBrokerSocket) != "" {
		out = append(out, VendorCredentialStatus{PlanID: "openai-codex", Vendor: "openai", Available: true, Source: "yolo:openai-codex", Detail: "Yolo renewable OpenAI access grant (live probe confirms availability)"})
	} else if k := strings.TrimSpace(n.getenv("OPENAI_CODEX_ACCESS_TOKEN")); k != "" {
		out = append(out, VendorCredentialStatus{
			PlanID:    "openai-codex",
			Vendor:    "openai",
			Available: true,
			Source:    "env:OPENAI_CODEX_ACCESS_TOKEN",
			Detail:    "env:OPENAI_CODEX_ACCESS_TOKEN (yolo host env)",
		})
	} else if k := strings.TrimSpace(n.getenv("CODEX_ACCESS_TOKEN")); k != "" {
		out = append(out, VendorCredentialStatus{
			PlanID:    "openai-codex",
			Vendor:    "openai",
			Available: true,
			Source:    "env:CODEX_ACCESS_TOKEN",
			Detail:    "env:CODEX_ACCESS_TOKEN (yolo host env)",
		})
	} else {
		out = append(out, VendorCredentialStatus{
			PlanID:    "openai-codex",
			Vendor:    "openai",
			Available: false,
			Detail:    "no OpenAI subscription grant: launch under `yolo host --credentials-only --with-credentials all,openai-codex` (or set OPENAI_CODEX_ACCESS_TOKEN)",
		})
	}

	return out
}
