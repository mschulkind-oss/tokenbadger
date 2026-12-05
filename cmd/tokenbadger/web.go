package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/cmd/tokenbadger/web"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

// WebServerOptions configures the HTTP server and prober dependencies.
type WebServerOptions struct {
	Host         string
	Port         int
	Registry     *quota.Registry
	Prober       quota.Prober
	Tracker      *quota.Tracker
	SessionCache *quota.SessionCache
	Hub          *DeltaHub
	// StaticDir serves dashboard assets from a disk directory instead of
	// the embedded bundle (just dev live-reload). Empty means embedded.
	StaticDir string
	// DevMode arms the hub's one-shot reload-on-connect for live-reload.
	DevMode bool
	// BackgroundRefresh eagerly rescans the evidence snapshots in the
	// background so interactive requests never pay a cold full scan.
	// Set only by the long-running web server path (runWeb), never by
	// tests or one-shot handlers.
	BackgroundRefresh bool
	// EdgeAttributionPath is the derived edge attribution artifact read for
	// reconstructed provenance. Empty falls back to
	// <durable_dir>/edge_attribution.json; a missing file means no
	// reconstructed provenance (not an error).
	EdgeAttributionPath string
	// TagsPath is the tag store read by the cost endpoint and
	// /api/v1/tags. Empty falls back to config tags.path, then
	// <durable_dir>/tag_annotations.jsonl. It is a read path only: the
	// server never writes tags (the CLI does).
	TagsPath string
	// WatchIntervalSec is the daemon's effective quota watch poll interval
	// (`quota watch --interval`); 0 means derive it from the registry
	// config (Registry.IntervalSec), falling back to the 30s default.
	WatchIntervalSec int
}

// tagsReadPath is the one read-time resolution of the tag store: an explicit
// option, then config tags.path, then the durable dir's default. The config
// file is only read when nothing explicit was supplied, so a caller that
// names a path never touches (or creates) the user config.
func tagsReadPath(explicit, dbDir string) string {
	configured := ""
	if explicit == "" {
		if _, cfg, err := config.EnsureUserConfig(); err == nil && cfg != nil {
			configured = cfg.Tags.Path
		}
	}
	return tags.Resolve(explicit, configured, dbDir)
}

// PlanPacing reflects burn status and velocity metrics.
type PlanPacing struct {
	ElapsedWindowPct      float64 `json:"elapsed_window_pct"`
	BurnStatus            string  `json:"burn_status"`
	VelocityPctPerHour    float64 `json:"velocity_pct_per_hour"`
	ProjectedExhaustionAt *string `json:"projected_exhaustion_at,omitempty"`
}

// quotaLivenessDefaultInterval is the quota watch poll interval assumed
// when neither the daemon flag nor the registry config configures one.
const quotaLivenessDefaultInterval = 30 * time.Second

// effectiveWatchInterval resolves the poll interval liveness is judged
// against: an explicit daemon override (`quota watch --interval`, plumbed
// via WebServerOptions/DeltaHubOptions) wins, then the registry config as
// loaded from disk (Registry.IntervalSec), then the 30s default.
func effectiveWatchInterval(reg *quota.Registry, overrideSec int) time.Duration {
	if overrideSec > 0 {
		return time.Duration(overrideSec) * time.Second
	}
	if reg != nil && reg.IntervalSec() > 0 {
		return time.Duration(reg.IntervalSec()) * time.Second
	}
	return quotaLivenessDefaultInterval
}

// quotaLivenessStaleAfterFor derives the per-plan liveness staleness
// threshold: a plan is "stale" when its newest successful snapshot is
// older than 3x the effective quota watch poll interval. It is exposed on
// the wire as stale_after_seconds so clients never hard-code their own.
func quotaLivenessStaleAfterFor(interval time.Duration) time.Duration {
	if interval <= 0 {
		interval = quotaLivenessDefaultInterval
	}
	return 3 * interval
}

// PlanLiveness is the additive B1 per-plan liveness block on PlanStatusView
// (docs/design/web-dashboard-ux-redesign.md §7 B1: "Expose last-seen time
// and prober status/reason per registered plan").
type PlanLiveness struct {
	// Status is "fresh", "stale", or "never_probed". It is judged on the
	// age of the last REAL reading (see LastSeen), so a probe-failure
	// sentinel cannot make a plan look fresh: "never_probed" means no
	// reading has ever been observed, which includes a plan whose every
	// probe so far returned no reading.
	Status string `json:"status"`
	// LastSeen is the RFC3339 UTC timestamp of the plan's newest REAL
	// reading: the live probe result when this request's probe carried a
	// reading, otherwise the newest TrackerState.LastSnapshots entry for the
	// plan (written by the watch daemon on each successful Tick). It is null
	// when the plan has never carried a reading — never a fabricated epoch
	// zero and never the instant of a non-reading row, which records that a
	// probe ran, not that the plan was seen.
	LastSeen *string `json:"last_seen"`
	// LastSeenAgeSeconds is now-LastSeen at response time, clamped at 0;
	// null exactly when LastSeen is null.
	LastSeenAgeSeconds *float64 `json:"last_seen_age_seconds"`
	// StaleAfterSeconds is the threshold Status was judged against.
	StaleAfterSeconds float64 `json:"stale_after_seconds"`
	// ProberStatus is "ok" (this request's probe succeeded and carried a
	// reading), "cached" (the probe failed or returned no reading; LastSeen
	// comes from tracker state), "error" (probe failed and no snapshot
	// exists), or "no_reading" (no probe attempted, or the probe returned a
	// no-reading row and no real reading is on record).
	ProberStatus string `json:"prober_status"`
	// ProberReason is a fixed-vocabulary probe failure kind (see
	// proberReason); raw probe error text never reaches the wire.
	ProberReason string `json:"prober_reason,omitempty"`
}

// proberReason maps a probe error to the fixed wire vocabulary:
// "probe_timeout" (deadline/timeout), "no_reading" (unsupported plan or
// missing tool — probers return quota.ErrUnsupportedPlan/ErrToolNotFound
// and the composite prober's "no suitable probe"), and "probe_error"
// for every other failure. Composite probers join sub-errors as strings,
// so kinds are matched on both errors.Is and stable message fragments.
func proberReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "probe_timeout"
	}
	if errors.Is(err, quota.ErrUnsupportedPlan) || errors.Is(err, quota.ErrToolNotFound) {
		return "no_reading"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "timeout"), strings.Contains(msg, "timed out"):
		return "probe_timeout"
	case strings.Contains(msg, "unsupported plan"), strings.Contains(msg, "underlying tool not found"), strings.Contains(msg, "no suitable probe"):
		return "no_reading"
	default:
		return "probe_error"
	}
}

// planLiveness derives PlanLiveness for one plan. snap is the snapshot the
// response is built from (nil if none); lastReading is the newest REAL reading
// on record for the plan from TrackerState.LastSnapshots (nil if none), used
// when snap is not a quota reading; probeErr is this request's probe
// error before any cached-state fallback; fromCache says snap came from
// TrackerState.LastSnapshots rather than the live probe.
//
// Liveness is judged on the last REAL reading, never on a non-reading row: a
// probe that runs and returns no reading proves a tick, not that the plan was
// seen, so its instant must not become last_seen and it must not report fresh.
func planLiveness(now time.Time, snap, lastReading *quota.QuotaSnapshot, probeErr error, fromCache bool, staleAfter time.Duration) PlanLiveness {
	lv := PlanLiveness{
		Status:            "never_probed",
		StaleAfterSeconds: staleAfter.Seconds(),
		ProberStatus:      "no_reading",
	}
	if probeErr != nil {
		lv.ProberStatus = "error"
		lv.ProberReason = proberReason(probeErr)
	}
	reading := snap
	if !quota.IsQuotaReading(reading) {
		reading = lastReading
		if !quota.IsQuotaReading(reading) {
			reading = nil
		}
		fromCache = reading != nil
	}
	if reading == nil || reading.Timestamp.IsZero() {
		return lv
	}
	ts := reading.Timestamp.UTC()
	// Clamp at the response instant: probers stamp during the probe, after
	// now was captured, and a future last_seen would contradict the
	// response Timestamp (kept as the request instant, not post-probe).
	if ts.After(now) {
		ts = now.UTC()
	}
	tsStr := ts.Format(time.RFC3339)
	lv.LastSeen = &tsStr
	age := now.Sub(ts).Seconds()
	if age < 0 {
		age = 0
	}
	lv.LastSeenAgeSeconds = &age
	if now.Sub(ts) > staleAfter {
		lv.Status = "stale"
	} else {
		lv.Status = "fresh"
	}
	if fromCache {
		lv.ProberStatus = "cached"
	} else if probeErr == nil {
		lv.ProberStatus = "ok"
	}
	return lv
}

// PlanStatusView represents an enriched plan status response for the web frontend.
type PlanStatusView struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Vendor      string  `json:"vendor"`
	PlanType    string  `json:"plan_type"`
	UsedPercent float64 `json:"used_percent"`
	// UsedPercentKnown is false when used_percent is not a measurement: this
	// response carries no reading (the probe failed, or it returned a row that
	// is not a quota reading -- quota.IsQuotaReading). used_percent is then only
	// its zero value, and a renderer must show the absence instead of a
	// measured 0.0%. A genuine 0% reading keeps it true. Always present, so a
	// client never has to infer it.
	UsedPercentKnown     bool        `json:"used_percent_known"`
	ResetsIn             string      `json:"resets_in,omitempty"`
	ResetsAt             *string     `json:"resets_at,omitempty"`
	ResetCredit          string      `json:"reset_credit,omitempty"`
	CreditBalanceUSD     *float64    `json:"credit_balance_usd,omitempty"`
	Source               string      `json:"source"`
	Pacing               *PlanPacing `json:"pacing"`
	LastProbeDurationSec float64     `json:"last_probe_duration_secs"`
	Error                string      `json:"error,omitempty"`
	// Liveness is additive (B1): pre-B1 consumers ignore it; every
	// pre-existing field above is unchanged in name, type, and meaning.
	Liveness PlanLiveness `json:"liveness"`
}

// CurrentQuotaResponse is the JSON model for GET /api/v1/quota/current.
type CurrentQuotaResponse struct {
	Timestamp string           `json:"timestamp"`
	Plans     []PlanStatusView `json:"plans"`
	// ExcludedPlans names the known plans the ai-usagebar config excludes from
	// collection (sorted, empty when nothing is excluded). Additive: contains
	// no plan-quality data, so legacy consumers ignore it. Plans alone cannot
	// convey this, because a subscription-projected response may hold one plan
	// (absence is then indistinguishable from a filtered view), and plan_health
	// withholds excluded plans by design. The web tier reads this to mark a
	// historical-only plan instead of presenting it as live, and to clear the
	// marking when the config enables the vendor again.
	ExcludedPlans []string `json:"excluded_plans"`
}

// EdgeResponseItem represents an edge transition entry in GET /api/v1/quota/edges.
type EdgeResponseItem struct {
	Index           int     `json:"index"`
	Timestamp       string  `json:"timestamp"`
	PreviousPercent float64 `json:"previous_percent"`
	NewPercent      float64 `json:"new_percent"`
	DeltaPercent    float64 `json:"delta_percent"`
	StartTimestamp  string  `json:"start_timestamp"`
	DurationSeconds float64 `json:"duration_seconds"`
	// TotalTokens and TotalListCost are pointers so an edge with no observed
	// evidence omits both fields entirely (absent, never a measured-looking
	// 0), while an edge whose measured window genuinely totalled zero
	// carries an explicit 0. Presence, together with Provenance, is the
	// absent-vs-zero distinction: nil means no observation was recorded.
	TotalTokens        *int64   `json:"total_tokens,omitempty"`
	TotalListCost      *float64 `json:"total_list_cost,omitempty"`
	StepClassification string   `json:"step_classification"`
	Plan               string   `json:"plan"`
	WindowRoll         bool     `json:"window_roll"`
	// WindowSwitch marks a headline window redefinition (a same-minutes pool
	// flip or a vanished window), distinct from a resets_at window roll; both
	// are non-burn.
	WindowSwitch bool `json:"window_switch"`
	// GapRecovery marks an edge whose delta accumulated over a collection hole
	// rather than over one poll interval: unobserved usage, so non-burn. The
	// edges table needs it to badge and exclude the row exactly as the server's
	// EdgeCountsAsConsumption does.
	GapRecovery bool `json:"gap_recovery"`
	// HeadlineWindowLabel/HeadlineWindowRule name the window the new percent was
	// measured against.
	HeadlineWindowLabel string                          `json:"headline_window_label,omitempty"`
	HeadlineWindowRule  string                          `json:"headline_window_rule,omitempty"`
	ResetsAt            string                          `json:"resets_at,omitempty"`
	Models              map[string]quota.EdgeModelStats `json:"models,omitempty"`
	// Provenance labels where the token/model attribution came from: "observed"
	// (measured and recorded in the append-only edge log at capture time),
	// "reconstructed" (re-derived after the fact from session transcripts by
	// 'quota backfill'), or "none" (no evidence; stays empty, never zero).
	Provenance string `json:"provenance"`
	// Reconstructed carries the derived attribution when a backfill artifact
	// covers this edge. It is kept in its own field so a re-derived value can
	// never overwrite a measured one; the observed fields above stay authoritative.
	Reconstructed *EdgeAttribution `json:"reconstructed,omitempty"`
}

// EdgesResponse is the JSON model for GET /api/v1/quota/edges.
type EdgesResponse struct {
	TotalEdges    int                `json:"total_edges"`
	FilteredCount int                `json:"filtered_count"`
	Edges         []EdgeResponseItem `json:"edges"`
	// AttributionWarning is non-empty when a configured edge attribution artifact
	// exists but could not be read or parsed. Reconstructed provenance is then
	// omitted; observed values are unaffected.
	AttributionWarning string `json:"attribution_warning,omitempty"`
	// PlanHealth carries the per-plan probe health (ok|failing|stale with the
	// newest telemetry instant, the last successful reading instant, and the
	// redacted error) for every plan the API knows, derived from durable
	// state/telemetry/gap/debug evidence without probing. last_telemetry_at
	// is the newest row (sentinel included) for data-recency consumers;
	// last_success_at is the newest non-sentinel reading and is what any
	// success claim (e.g. the stale banner) must use. Additive: pre-existing
	// fields are unchanged in name, type, and meaning.
	PlanHealth []quota.PlanHealth `json:"plan_health,omitempty"`
	// Windows carries the telemetry-derived percent series per quota window
	// for the requested plan (plan query required; unfiltered responses omit
	// it rather than pay for a telemetry scan). Each series is decimated to
	// at most quota.MaxWindowSeriesPoints points (stride, newest always
	// kept). A series with single_window=true was synthesized from headline
	// snapshot fields because the source reports one window (e.g.
	// metamuse-coder); its window_minutes is that headline value.
	Windows []quota.PlanWindowSeries `json:"windows,omitempty"`
}

// RepoModelStats aggregates model usage within a repository.
type RepoModelStats struct {
	Model    string  `json:"model"`
	Provider string  `json:"provider"`
	Turns    int     `json:"turns"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
}

// RepoSessionItem represents one session file within a repository drilldown.
type RepoSessionItem struct {
	Path        string   `json:"path"`
	ID          string   `json:"id"`
	LastTurn    string   `json:"last_turn"`
	Turns       int      `json:"turns"`
	TotalTokens int64    `json:"total_tokens"`
	Cost        float64  `json:"cost"`
	Models      []string `json:"models"`
	Roles       []string `json:"roles"`
}

// RepoDetailResponse is the response model for GET /api/v1/sessions/repo.
type RepoDetailResponse struct {
	Repo            string            `json:"repo"`
	TotalSessions   int               `json:"total_sessions"`
	TotalTurns      int               `json:"total_turns"`
	TotalTokens     int64             `json:"total_tokens"`
	CacheReadTokens int64             `json:"cache_read_tokens"`
	CacheHitRatePct float64           `json:"cache_hit_rate_pct"`
	ByRole          map[string]int    `json:"by_role"`
	Models          []RepoModelStats  `json:"models"`
	Sessions        []RepoSessionItem `json:"sessions"`
}

// InferenceSourceSummary describes an observed model provider across session histories.
type InferenceSourceSummary struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Vendor             string   `json:"vendor"`
	ActiveInAIUsageBar bool     `json:"active_in_ai_usage_bar"`
	Status             string   `json:"status"` // "active" | "past"
	TotalTurns         int      `json:"total_turns"`
	TotalTokens        int64    `json:"total_tokens"`
	InputTokens        int64    `json:"input_tokens"`
	OutputTokens       int64    `json:"output_tokens"`
	CacheReadTokens    int64    `json:"cache_read_tokens"`
	CacheHitRatePct    float64  `json:"cache_hit_rate_pct"`
	TotalCostUSD       float64  `json:"total_cost_usd"`
	FirstSeen          string   `json:"first_seen,omitempty"`
	LastSeen           string   `json:"last_seen,omitempty"`
	Models             []string `json:"models"`
	Repos              []string `json:"repos"`
}

// InferenceSourcesResponse is the JSON model for GET /api/v1/quota/sources.
type InferenceSourcesResponse struct {
	TotalSources   int                      `json:"total_sources"`
	ActiveSources  int                      `json:"active_sources"`
	PastSources    int                      `json:"past_sources"`
	Sources        []InferenceSourceSummary `json:"sources"`
	AIUsageBarPath string                   `json:"ai_usagebar_path,omitempty"`
}

// ProberCache debounces live prober queries to prevent process thrashing.
type ProberCache struct {
	mu           sync.Mutex
	lastSnapshot *CurrentQuotaResponse
	lastFetch    time.Time
}

// NewWebHandler configures and returns an http.Handler with all routes and security middleware.
func NewWebHandler(opts WebServerOptions) http.Handler {
	mux := http.NewServeMux()

	reg := opts.Registry
	if reg == nil {
		reg, _ = quota.NewRegistry("")
	}
	prober := opts.Prober
	if prober == nil {
		prober = quota.NewDefaultProber(reg.WindowMinutes)
	}
	sessionIdx := opts.SessionCache
	if sessionIdx == nil {
		sessionIdx, _ = quota.NewSessionCache("")
	}
	tracker := opts.Tracker
	if tracker == nil {
		tracker, _ = quota.NewTracker(reg, prober, sessionIdx)
	}

	proberCache := &ProberCache{}

	hub := opts.Hub
	if hub == nil {
		hub = NewDeltaHub(DeltaHubOptions{
			Registry:         reg,
			Prober:           prober,
			Tracker:          tracker,
			SessionCache:     sessionIdx,
			DurableDir:       reg.DurableDir(),
			WatchIntervalSec: opts.WatchIntervalSec,
		})
	}
	if opts.DevMode {
		hub.SetDevMode(true)
	}

	// Read-time join of the derived backfill artifact for reconstructed
	// provenance. Uses the same single resolution the 'quota backfill' writer
	// uses, so an unconfigured reader still finds the default artifact instead of
	// computing its own default. A missing file is a normal no-backfill state,
	// never an error.
	edgeAttributionPath := resolveEdgeAttributionPath(opts.EdgeAttributionPath, nil, reg.DurableDir())

	// GET /api/v1/ws (WebSocket real-time delta stream)
	mux.HandleFunc("/api/v1/ws", func(w http.ResponseWriter, r *http.Request) {
		hub.ServeWS(w, r)
	})

	// GET /healthz
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"time":   time.Now().UTC().Format(time.RFC3339),
		})
	})

	// GET /api/v1/system/doctor
	mux.HandleFunc("/api/v1/system/doctor", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		rep := buildDoctorReport(false)
		_ = json.NewEncoder(w).Encode(rep)
	})

	// GET /api/v1/quota/current
	mux.HandleFunc("/api/v1/quota/current", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		resp := buildCurrentQuotaResponseWithInterval(ctx, reg, prober, tracker, proberCache, opts.WatchIntervalSec)
		_ = json.NewEncoder(w).Encode(resp)
	})

	// GET /api/v1/quota/edges
	mux.HandleFunc("/api/v1/quota/edges", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		query := r.URL.Query()
		planFilter := query.Get("plan")
		stepType := query.Get("step_type")
		sinceStr := query.Get("since")
		limit := 50
		if lStr := query.Get("limit"); lStr != "" {
			if lVal, err := strconv.Atoi(lStr); err == nil {
				limit = lVal
			}
		}

		var sinceTime time.Time
		if sinceStr != "" {
			if t, err := time.Parse(time.RFC3339, sinceStr); err == nil {
				sinceTime = t
			}
		}

		resp, err := buildEdgesResponse(tracker, planFilter, stepType, sinceTime, limit, loadEdgeAttributionLookup(edgeAttributionPath))
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to read edges: %v"}`, err), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	// GET /api/v1/quota/correlate
	mux.HandleFunc("/api/v1/quota/correlate", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		planFilter := r.URL.Query().Get("plan")
		edges, err := tracker.ReadEdges(0, planFilter)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to read edges: %v"}`, err), http.StatusInternalServerError)
			return
		}

		lookup := loadEdgeAttributionLookup(edgeAttributionPath)
		attachReconstructedAttribution(edges, lookup)
		report := quota.CorrelateEmpirical(edges, planFilter)
		_ = json.NewEncoder(w).Encode(report)
	})

	// GET /api/v1/quota/analysis
	mux.HandleFunc("/api/v1/quota/analysis", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		planFilter := r.URL.Query().Get("plan")
		if planFilter == "" {
			planFilter = "metamuse-coder"
		}
		edges, err := tracker.ReadEdges(0, planFilter)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to read edges: %v"}`, err), http.StatusInternalServerError)
			return
		}
		// Optional window: the edges log is append-only history, so any
		// window can be re-solved retroactively for drift analysis.
		if sinceStr := r.URL.Query().Get("since"); sinceStr != "" {
			since, err := time.Parse(time.RFC3339, sinceStr)
			if err != nil {
				http.Error(w, fmt.Sprintf(`{"error":"bad since: %v"}`, err), http.StatusBadRequest)
				return
			}
			var until time.Time
			if untilStr := r.URL.Query().Get("until"); untilStr != "" {
				until, err = time.Parse(time.RFC3339, untilStr)
				if err != nil {
					http.Error(w, fmt.Sprintf(`{"error":"bad until: %v"}`, err), http.StatusBadRequest)
					return
				}
			}
			edges = quota.FilterEdgesByWindow(edges, since, until)
		}

		lookup := loadEdgeAttributionLookup(edgeAttributionPath)
		attachReconstructedAttribution(edges, lookup)
		report := quota.RunRegressionAnalysis(edges, planFilter)
		_ = json.NewEncoder(w).Encode(report)
	})

	// GET /api/v1/quota/cache-lifetimes
	mux.HandleFunc("/api/v1/quota/cache-lifetimes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		vendorFilter := r.URL.Query().Get("vendor")
		if vendorFilter == "" {
			vendorFilter = "meta"
		}
		modelFilter := r.URL.Query().Get("model")

		summary := quota.AnalyzeCacheLifetimes(sessionIdx, vendorFilter, modelFilter)
		_ = json.NewEncoder(w).Encode(summary)
	})

	// GET /api/v1/sessions/summary
	mux.HandleFunc("/api/v1/sessions/summary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		query := r.URL.Query()
		repoFilter := query.Get("repo")
		roleFilter := query.Get("role")
		sinceStr := query.Get("since")

		q := quota.QueryFilter{
			Repo: repoFilter,
			Role: roleFilter,
		}
		if sinceStr != "" {
			if t, err := time.Parse(time.RFC3339, sinceStr); err == nil {
				q.Since = t
			}
		}

		summary := sessionIdx.Summarize(q)
		_ = json.NewEncoder(w).Encode(summary)
	})

	// GET /api/v1/sessions/query
	mux.HandleFunc("/api/v1/sessions/query", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		query := r.URL.Query()
		q := quota.QueryFilter{
			Repo:     query.Get("repo"),
			Role:     query.Get("role"),
			Provider: query.Get("provider"),
			Model:    query.Get("model"),
		}
		if sinceStr := query.Get("since"); sinceStr != "" {
			if t, err := time.Parse(time.RFC3339, sinceStr); err == nil {
				q.Since = t
			}
		}

		result := sessionIdx.Query(q)
		_ = json.NewEncoder(w).Encode(result)
	})

	// GET /api/v1/sessions/repo?repo=...
	mux.HandleFunc("/api/v1/sessions/repo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		repoTarget := r.URL.Query().Get("repo")
		if repoTarget == "" {
			http.Error(w, `{"error":"missing repo parameter"}`, http.StatusBadRequest)
			return
		}
		// exact=1 disables the legacy substring fallback so a short
		// filter cannot bleed turns across repos (web.go:380 trap).
		exactOnly := r.URL.Query().Get("exact") == "1" || r.URL.Query().Get("exact") == "true"
		repoMatch := func(have string) bool {
			if have == repoTarget {
				return true
			}
			return !exactOnly && strings.Contains(have, repoTarget)
		}

		allFiles := sessionIdx.Files()
		res := RepoDetailResponse{
			Repo:     repoTarget,
			ByRole:   map[string]int{"coordinator": 0, "worker": 0},
			Models:   []RepoModelStats{},
			Sessions: []RepoSessionItem{},
		}

		modelMap := make(map[string]*RepoModelStats)
		var sessionItems []RepoSessionItem

		for path, meta := range allFiles {
			if meta == nil || len(meta.Turns) == 0 {
				continue
			}

			matches := false
			for _, t := range meta.Turns {
				if repoMatch(t.Repo) {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}

			res.TotalSessions++
			sessTurns := 0
			var sessTokens int64
			var sessCost float64
			sessModels := make(map[string]struct{})
			sessRoles := make(map[string]struct{})
			var lastTurnTime time.Time

			for _, t := range meta.Turns {
				if !repoMatch(t.Repo) {
					continue
				}

				res.TotalTurns++
				toks := t.Input + t.Output + t.CacheRead
				res.TotalTokens += toks
				res.CacheReadTokens += t.CacheRead

				sessTurns++
				sessTokens += toks
				sessCost += t.Cost

				if t.Role != "" {
					res.ByRole[t.Role]++
					sessRoles[t.Role] = struct{}{}
				}
				if t.Model != "" {
					sessModels[t.Model] = struct{}{}
					mKey := t.Provider + "/" + t.Model
					mStats, exists := modelMap[mKey]
					if !exists {
						mStats = &RepoModelStats{
							Model:    t.Model,
							Provider: t.Provider,
						}
						modelMap[mKey] = mStats
					}
					mStats.Turns++
					mStats.Tokens += toks
					mStats.Cost += t.Cost
				}

				if t.Timestamp.After(lastTurnTime) {
					lastTurnTime = t.Timestamp
				}
			}

			if sessTurns > 0 {
				var mList []string
				for m := range sessModels {
					mList = append(mList, m)
				}
				sort.Strings(mList)

				var rList []string
				for rl := range sessRoles {
					rList = append(rList, rl)
				}
				sort.Strings(rList)

				base := filepath.Base(path)
				id := strings.TrimSuffix(base, filepath.Ext(base))

				sessionItems = append(sessionItems, RepoSessionItem{
					Path:        path,
					ID:          id,
					LastTurn:    lastTurnTime.Format(time.RFC3339),
					Turns:       sessTurns,
					TotalTokens: sessTokens,
					Cost:        sessCost,
					Models:      mList,
					Roles:       rList,
				})
			}
		}

		if res.TotalTokens > 0 {
			res.CacheHitRatePct = math.Round((float64(res.CacheReadTokens)/float64(res.TotalTokens))*1000) / 10
		}

		for _, ms := range modelMap {
			res.Models = append(res.Models, *ms)
		}
		sort.Slice(res.Models, func(i, j int) bool {
			return res.Models[i].Tokens > res.Models[j].Tokens
		})

		sort.Slice(sessionItems, func(i, j int) bool {
			return sessionItems[i].LastTurn > sessionItems[j].LastTurn
		})
		if len(sessionItems) > 30 {
			sessionItems = sessionItems[:30]
		}
		res.Sessions = sessionItems

		_ = json.NewEncoder(w).Encode(res)
	})

	// GET /api/v1/sessions/time-breakdown
	mux.HandleFunc("/api/v1/sessions/time-breakdown", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		query := r.URL.Query()
		q := quota.TimeBreakdownFilter{
			Granularity: query.Get("granularity"),
			Repo:        query.Get("repo"),
			Model:       query.Get("model"),
			ModelType:   query.Get("model_type"),
			Provider:    query.Get("provider"),
		}
		if s := query.Get("since"); s != "" {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				q.Since = t
			}
		}
		if u := query.Get("until"); u != "" {
			if t, err := time.Parse(time.RFC3339, u); err == nil {
				q.Until = t
			}
		}
		if l := query.Get("limit"); l != "" {
			if n, err := strconv.Atoi(l); err == nil {
				q.Limit = n
			}
		}

		resp := sessionIdx.TimeBreakdown(q)
		_ = json.NewEncoder(w).Encode(resp)
	})

	// GET /api/v1/sessions/time-increment-detail
	mux.HandleFunc("/api/v1/sessions/time-increment-detail", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		query := r.URL.Query()
		period := query.Get("period")
		if period == "" {
			http.Error(w, `{"error":"missing period parameter"}`, http.StatusBadRequest)
			return
		}
		q := quota.TimeBreakdownFilter{
			Granularity: query.Get("granularity"),
			Repo:        query.Get("repo"),
			Model:       query.Get("model"),
			ModelType:   query.Get("model_type"),
			Provider:    query.Get("provider"),
		}
		resp := sessionIdx.TimeIncrementDetail(period, q)
		_ = json.NewEncoder(w).Encode(resp)
	})

	// GET /api/v1/quota/sources (Historical inference sources browser)
	mux.HandleFunc("/api/v1/quota/sources", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		resp := buildInferenceSourcesResponse(sessionIdx, reg)
		_ = json.NewEncoder(w).Encode(resp)
	})

	// Explore drilldown on the shared aggregation core (S3):
	// W1/W2/W3 breakdown + W4 insights. Handlers live in explore.go.
	// One snapshot cache (and one background scan) serves both Explore
	// and Performance: they read the same local.Result, and duplicate
	// warmers doubled the multi-minute cold build on first view.
	snapshotCache := newExploreSnapshotCache(reg.DurableDir())
	tagsPath := tagsReadPath(opts.TagsPath, reg.DurableDir())
	registerExploreRoutes(mux, snapshotCache, tagsPath)
	registerPerformanceRoutes(mux, snapshotCache, reg.DurableDir(), tagsPath)
	registerCostRoutes(mux, snapshotCache, tagsPath, costSubscriptions)
	registerProjectRoutes(mux, snapshotCache, tagsPath, costSubscriptions)
	registerBriefRoutes(mux, snapshotCache, tagsPath, filepath.Join(reg.DurableDir(), "openrouter_generations.jsonl"), costSubscriptions)
	registerModelRoutes(mux, snapshotCache, tagsPath, filepath.Join(reg.DurableDir(), "openrouter_generations.jsonl"), costSubscriptions)
	registerCacheRoutes(mux, snapshotCache, tagsPath, filepath.Join(reg.DurableDir(), "openrouter_generations.jsonl"), costSubscriptions)
	registerDrillRoutes(mux, snapshotCache, tagsPath, costSubscriptions)
	registerTagsRoutes(mux, tagsPath)
	if opts.BackgroundRefresh {
		notify := func(oldUnits, newUnits int) { hub.BroadcastExploreUpdated() }
		hubCtx := context.Background()
		// The refresh interval comes from the cache's own captured TTL (set by
		// newExploreSnapshotCache), not a second read of the package var.
		snapshotCache.startBackgroundRefresh(hubCtx, snapshotCache.ttl, hub.HasClients, notify)
		// Warm the telemetry summary the Edges/doctor reads derive from, so
		// the request that would otherwise trigger the ~1.4s cold scan +
		// snapshot persist does not pay it inline; the warmer re-persists
		// later in its own goroutine. Both run under the cache mutex, so a
		// request arriving mid-warm or mid-persist still waits for it (and
		// then gets the complete summary, never a partial one). A failed warm
		// is not fatal (the request path recomputes), and an unwritable cache
		// dir degrades to an in-memory summary.
		if opts.Tracker != nil {
			quota.StartBackgroundTelemetryWarm(hubCtx, opts.Tracker.TelemetryLogPath())
		}
		hub.onFirstClient = func() {
			snapshotCache.RefreshNow()
		}
	}

	// Static Assets: index.html, style.css, app.js (disk dir in dev mode,
	// embedded bundle otherwise).
	staticHandler := http.FileServer(http.FS(web.FS()))
	if opts.StaticDir != "" {
		staticHandler = http.FileServer(http.Dir(opts.StaticDir))
	}
	mux.Handle("/", staticHandler)

	return securityHeaders(mux)
}

// securityHeaders enforces strict read-only methods and security headers.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed: tokenbadger web server is strictly read-only", http.StatusMethodNotAllowed)
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none';")
		w.Header().Set("Cache-Control", "no-store")

		next.ServeHTTP(w, r)
	})
}

// runWeb executes the web dashboard CLI subcommand.
func runWeb(args []string, out, diag io.Writer) int {
	_, userCfg, _ := config.EnsureUserConfig()
	defaultPort := config.DefaultPort
	defaultHost := config.DefaultHost
	if userCfg != nil {
		if userCfg.Web.Port > 0 {
			defaultPort = userCfg.Web.Port
		}
		if userCfg.Web.Host != "" {
			defaultHost = userCfg.Web.Host
		}
	}

	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	port := fs.Int("port", defaultPort, "server listening port")
	host := fs.String("host", defaultHost, "server binding network host interface")
	staticDir := fs.String("static-dir", "", "serve dashboard static assets from disk directory instead of embedded bundle (dev live-reload)")
	devMode := fs.Bool("dev", false, "enable dev live-reload behavior (one-shot reload-on-connect)")
	noAutoSync := fs.Bool("no-autosync", false, "disable continuous OpenRouter background sync even when enabled in user config")
	tagsPathFlag := fs.String("tags-path", "", "tag store read path (default: config tags.path, then <db_dir>/tag_annotations.jsonl); read-only, the server never writes tags")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	reg, err := quota.NewRegistry("")
	if err != nil {
		fmt.Fprintf(diag, "warning: registry init: %v\n", err)
	}

	prober := quota.NewDefaultProber(reg.WindowMinutes)
	sessionIdx, err := quota.NewSessionCache("")
	if err != nil {
		fmt.Fprintf(diag, "warning: session cache init: %v\n", err)
	}

	tracker, err := quota.NewTracker(reg, prober, sessionIdx)
	if err != nil {
		fmt.Fprintf(diag, "warning: tracker init: %v\n", err)
	}

	hubCtx, cancelHub := context.WithCancel(context.Background())
	defer cancelHub()

	hub := NewDeltaHub(DeltaHubOptions{
		Registry:            reg,
		Prober:              prober,
		Tracker:             tracker,
		SessionCache:        sessionIdx,
		DurableDir:          reg.DurableDir(),
		RollupWindow:        500 * time.Millisecond,
		EdgeAttributionPath: edgeAttributionReadPath(userCfg, reg.DurableDir()),
	})
	go hub.Run(hubCtx)

	// Start continuous OpenRouter background sync if enabled. The dev
	// server passes --no-autosync because SyncOpenRouter writes shared
	// durable logs (openrouter_sync.json, generation records); a second
	// parallel server must stay read-only toward shared state.
	// NOTE: `tokenbadger web` starts no indexer or daemon process — only
	// the registry/prober/session-cache/tracker objects above, the delta
	// hub goroutine, the optional autosync loop, and the HTTP server below.
	if !*noAutoSync && userCfg != nil && userCfg.OpenRouter.AutoSync {
		interval := time.Duration(userCfg.OpenRouter.SyncIntervalMinutes) * time.Minute
		if interval <= 0 {
			interval = 15 * time.Minute
		}
		autoSyncer := provider.NewAutoSyncer(provider.SyncOptions{
			DurableDir: reg.DurableDir(),
			Reconcile:  userCfg.OpenRouter.ReconcileOnSync,
		}, interval)
		stopSyncer := autoSyncer.StartAutoLoop(context.Background())
		defer stopSyncer()
	}

	handler := NewWebHandler(WebServerOptions{
		Host:         *host,
		Port:         *port,
		Registry:     reg,
		Prober:       prober,
		Tracker:      tracker,
		SessionCache: sessionIdx,
		Hub:          hub,
		StaticDir:    *staticDir,
		DevMode:      *devMode,
		// Config-driven (default <db_dir>/edge_attribution.json) so the
		// read-time join matches where 'quota backfill' writes the artifact.
		EdgeAttributionPath: edgeAttributionReadPath(userCfg, reg.DurableDir()),
		TagsPath:            *tagsPathFlag,
		// Eager snapshot warming: interactive Explore/Performance
		// requests must never pay a ~26s cold scan (measured) when the
		// ~0.3s warm aggregation is available. Test and one-shot
		// callers leave this false.
		BackgroundRefresh: true,
	})

	// Dev live-reload: poll the disk static dir for changes and push
	// dev_reload over client WebSockets (static edits need no restart).
	if *devMode && *staticDir != "" {
		go startDevLivePoller(hubCtx, hub, *staticDir)
	}

	addr := fmt.Sprintf("%s:%d", *host, *port)
	server := &http.Server{
		Addr:    addr,
		Handler: handler,
	}

	fmt.Fprintf(out, "🦡 tokenbadger web dashboard listening on http://%s\n", addr)
	fmt.Fprintln(out, "   Endpoints: /api/v1/quota/current, /api/v1/quota/edges, /api/v1/ws, /api/v1/sessions/summary, /healthz, /api/v1/explore/breakdown, /api/v1/explore/insights, /api/v1/costs/price, /api/v1/tags")
	fmt.Fprintln(out, "   Press Ctrl+C to stop.")

	serverErrCh := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErrCh:
		fmt.Fprintf(diag, "web server error: %v\n", err)
		return 1
	case sig := <-sigCh:
		fmt.Fprintf(out, "\nReceived signal %v; gracefully shutting down tokenbadger web server...\n", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			fmt.Fprintf(diag, "shutdown error: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, "Server stopped gracefully.")
		return 0
	}
}

// buildCurrentQuotaResponseWithInterval is buildCurrentQuotaResponse with
// an explicit daemon watch interval override (0 = registry config/default).
func buildCurrentQuotaResponseWithInterval(ctx context.Context, reg *quota.Registry, prober quota.Prober, tracker *quota.Tracker, proberCache *ProberCache, watchIntervalSec int) CurrentQuotaResponse {
	return buildCurrentQuotaResponseAtWithInterval(ctx, reg, prober, tracker, proberCache, time.Now().UTC(), watchIntervalSec)
}

// buildCurrentQuotaResponseAt is buildCurrentQuotaResponse with an explicit
// now, so liveness freshness/staleness is computed (and tested) against a
// fixed clock instead of the wall clock. The HTTP handler and the WS hub
// both go through buildCurrentQuotaResponse, so REST and WS payloads carry
// identical liveness by construction.
func buildCurrentQuotaResponseAt(ctx context.Context, reg *quota.Registry, prober quota.Prober, tracker *quota.Tracker, proberCache *ProberCache, now time.Time) CurrentQuotaResponse {
	return buildCurrentQuotaResponseAtWithInterval(ctx, reg, prober, tracker, proberCache, now, 0)
}

func buildCurrentQuotaResponseAtWithInterval(ctx context.Context, reg *quota.Registry, prober quota.Prober, tracker *quota.Tracker, proberCache *ProberCache, now time.Time, watchIntervalSec int) CurrentQuotaResponse {
	staleAfter := quotaLivenessStaleAfterFor(effectiveWatchInterval(reg, watchIntervalSec))
	if proberCache != nil {
		proberCache.mu.Lock()
		if proberCache.lastSnapshot != nil && time.Since(proberCache.lastFetch) < 3*time.Second {
			cached := *proberCache.lastSnapshot
			proberCache.mu.Unlock()
			return cached
		}
		proberCache.mu.Unlock()
	}

	var targets []*quota.Plan
	if reg != nil {
		targets = reg.EnabledPlans()
	}
	if len(targets) == 0 {
		defaults := quota.DefaultPlans()
		for _, p := range defaults {
			targets = append(targets, p)
		}
	}

	hasOpenRouter := false
	for _, p := range targets {
		if p.ID == "openrouter" {
			hasOpenRouter = true
			break
		}
	}
	if !hasOpenRouter && reg != nil {
		if orPlan, ok := reg.Get("openrouter"); ok {
			targets = append(targets, orPlan)
		} else if orPlan, ok := quota.DefaultPlans()["openrouter"]; ok {
			targets = append(targets, orPlan)
		}
	}

	// Filter targets by AI Usage Bar configuration: only subscriptions currently
	// enabled in AI Usage Bar exist, and a config that excludes every target
	// yields no targets here exactly as it does in the daemon, in plan health,
	// and in 'quota status' (fail-shut through the single resolution point,
	// quota.PlanCollectionFor). Serving the unfiltered list instead would show
	// plans the daemon is not collecting. A nil/unreadable config keeps every
	// target (fail-safe). The excluded complement is carried additively so the
	// client can name it (see CurrentQuotaResponse.ExcludedPlans).
	collection := quota.PlanCollectionFor(targets)
	targets = collection.Collectable
	excludedPlans := make([]string, 0, len(collection.Excluded))
	for _, p := range collection.Excluded {
		excludedPlans = append(excludedPlans, p.ID)
	}
	sort.Strings(excludedPlans)

	resp := CurrentQuotaResponse{
		Timestamp:     now.UTC().Format(time.RFC3339),
		Plans:         []PlanStatusView{},
		ExcludedPlans: excludedPlans,
	}

	var cachedState *quota.TrackerState
	if reg != nil {
		if st, err := quota.LoadTrackerState(reg.DurableDir()); err == nil && st != nil {
			cachedState = st
		}
	}
	// Collapse legacy aliases (muse-code/muse) onto the registered plan id so
	// the fallback reads the freshest reading for the one subscription.
	var cachedSnaps map[string]*quota.QuotaSnapshot
	if cachedState != nil {
		cachedSnaps = quota.CanonicalSnapshotMap(cachedState.LastSnapshots)
	}

	for _, p := range targets {
		start := time.Now()
		var snap *quota.QuotaSnapshot
		var err error
		if prober != nil {
			snap, err = prober.Probe(ctx, p)
		}
		dur := time.Since(start).Seconds()

		probeErr := err
		fromCache := false
		if (err != nil || snap == nil) && cachedSnaps != nil {
			if bestSnap, ok := cachedSnaps[p.ID]; ok && bestSnap != nil {
				snap = bestSnap
				err = nil
				fromCache = true
			}
		}

		// One predicate decides whether this response measured a percent: the
		// same IsQuotaReading the ingest funnel applies. A sentinel row or a
		// bare percent with no window identity carries no reading, so its zero
		// is not a measurement and no pace can be derived from it.
		noReading := !quota.IsQuotaReading(snap)

		// Liveness is judged on the last REAL reading: planLiveness applies the
		// same reading predicate to snap and to this fallback, so a no-reading
		// tick keeps last_seen at the newest recorded reading, or reports
		// never_probed when that fallback is not a reading either.
		var lastReading *quota.QuotaSnapshot
		if cachedSnaps != nil {
			lastReading = cachedSnaps[p.ID]
		}

		pv := PlanStatusView{
			ID:                   p.ID,
			Name:                 p.Name,
			Vendor:               p.Vendor,
			PlanType:             p.PlanType,
			LastProbeDurationSec: dur,
			Liveness:             planLiveness(now, snap, lastReading, probeErr, fromCache, staleAfter),
		}

		if p.ID == "openrouter" || p.PlanType == "credits" {
			bal := 42.18
			pv.CreditBalanceUSD = &bal
			pv.Source = "streamlake-floor (pinned)"
			pv.UsedPercent = 0.0
		}

		if err != nil {
			pv.Error = err.Error()
			if pv.Source == "" {
				pv.Source = "prober-timeout"
			}
		} else if snap != nil {
			pv.UsedPercent = snap.UsedPercent
			if snap.BalanceUSD != nil {
				pv.CreditBalanceUSD = snap.BalanceUSD
			}
			pv.ResetsIn = snap.ResetsIn
			if snap.ResetsAt != nil {
				s := snap.ResetsAt.Format(time.RFC3339)
				pv.ResetsAt = &s
			}
			pv.ResetCredit = snap.ResetCredit
			pv.Source = snap.Source
			if snap.DurationSecs > 0 {
				pv.LastProbeDurationSec = snap.DurationSecs
			}

			if !noReading && p.WindowMinutes > 0 && snap.UsedPercent >= 0 {
				pacing := &PlanPacing{}
				winDuration := time.Duration(p.WindowMinutes) * time.Minute

				if snap.ResetsAt != nil && !snap.ResetsAt.IsZero() {
					winStart := snap.ResetsAt.Add(-winDuration)
					elapsed := now.Sub(winStart)
					if elapsed < 0 {
						elapsed = 0
					}
					elapsedPct := (elapsed.Seconds() / winDuration.Seconds()) * 100.0
					if elapsedPct > 100.0 {
						elapsedPct = 100.0
					}
					pacing.ElapsedWindowPct = math.Round(elapsedPct*10) / 10

					if elapsed.Hours() > 0 {
						pacing.VelocityPctPerHour = math.Round((snap.UsedPercent/elapsed.Hours())*100) / 100
					}
				} else {
					pacing.ElapsedWindowPct = 50.0
				}

				if snap.UsedPercent < pacing.ElapsedWindowPct {
					pacing.BurnStatus = "under_budget"
				} else if snap.UsedPercent <= pacing.ElapsedWindowPct+10.0 {
					pacing.BurnStatus = "nominal"
				} else if snap.UsedPercent > pacing.ElapsedWindowPct+20.0 {
					pacing.BurnStatus = "over_burn"
				} else {
					pacing.BurnStatus = "at_risk"
				}

				if pacing.VelocityPctPerHour > 0 && snap.UsedPercent < 100.0 {
					remHours := (100.0 - snap.UsedPercent) / pacing.VelocityPctPerHour
					exAt := now.Add(time.Duration(remHours * float64(time.Hour))).Format(time.RFC3339)
					pacing.ProjectedExhaustionAt = &exAt
				}

				pv.Pacing = pacing
			}
		}
		pv.UsedPercentKnown = err == nil && snap != nil && !noReading

		resp.Plans = append(resp.Plans, pv)
	}

	if proberCache != nil {
		proberCache.mu.Lock()
		proberCache.lastSnapshot = &resp
		proberCache.lastFetch = time.Now()
		proberCache.mu.Unlock()
	}

	return resp
}

// formatEdgeItem formats an EdgeRecord into EdgeResponseItem.
func formatEdgeItem(e *quota.EdgeRecord, idx int) EdgeResponseItem {
	isReset := e.IsReset || e.DeltaPercent < 0
	isSingle := quota.EdgeIsCalibratedStep(e)
	classification := "multi_step"
	if isReset {
		classification = "reset"
	} else if e.WindowSwitch {
		classification = "window_switch"
	} else if e.WindowRoll {
		classification = "window_roll"
	} else if isSingle {
		classification = "calibrated_single_step"
	}

	// e.Tokens present means the window was measured, even when its total
	// is genuinely zero: AggregateInterval returns nil only when no turn
	// matched, so a non-nil breakdown with Total 0 is an observation, not
	// missing evidence. Copy into locals so the item owns its pointers.
	var totalTok *int64
	var listCost *float64
	provenance := provenanceNone
	if e.Tokens != nil {
		tok := e.Tokens.Total
		cost := e.Tokens.ListCost
		totalTok = &tok
		listCost = &cost
		provenance = provenanceObserved
	}

	tStamp := e.EndTime.Format(time.RFC3339)
	sStamp := e.StartTime.Format(time.RFC3339)

	return EdgeResponseItem{
		Index:               idx,
		Timestamp:           tStamp,
		PreviousPercent:     e.FromPercent,
		NewPercent:          e.ToPercent,
		DeltaPercent:        e.DeltaPercent,
		StartTimestamp:      sStamp,
		DurationSeconds:     e.DurationSecs,
		TotalTokens:         totalTok,
		TotalListCost:       listCost,
		StepClassification:  classification,
		Plan:                e.Plan,
		Models:              e.Models,
		WindowRoll:          e.WindowRoll,
		WindowSwitch:        e.WindowSwitch,
		GapRecovery:         e.GapRecovery,
		HeadlineWindowLabel: e.HeadlineWindowLabel,
		HeadlineWindowRule:  e.HeadlineWindowRule,
		ResetsAt:            formatEdgeItemResetsAt(e),
		Provenance:          provenance,
	}
}

// formatEdgeItemResetsAt renders the edge window reset instant for the wire.
func formatEdgeItemResetsAt(e *quota.EdgeRecord) string {
	if e.ResetsAt == nil {
		return ""
	}
	return e.ResetsAt.Format(time.RFC3339)
}

// buildEdgesResponse compiles edges from tracker matching filter parameters.
// attr is the read-time reconstructed attribution join; a zero lookup disables it.
func buildEdgesResponse(tracker *quota.Tracker, planFilter, stepType string, sinceTime time.Time, limit int, attr edgeAttributionLookup) (EdgesResponse, error) {
	if tracker == nil {
		return EdgesResponse{}, nil
	}

	allEdges, err := tracker.ReadEdges(0, planFilter)
	if err != nil {
		return EdgesResponse{}, err
	}

	// Reconstruct window rollovers the record-time marker predates; see
	// MarkWindowRolls. True same-plan neighbors only, never across gaps.
	quota.MarkWindowRolls(allEdges)

	var filtered []EdgeResponseItem
	for idx, e := range allEdges {
		if !sinceTime.IsZero() && e.EndTime.Before(sinceTime) {
			continue
		}

		isReset := e.IsReset || e.DeltaPercent < 0
		isSingle := quota.EdgeIsCalibratedStep(e)
		isMulti := !isReset && math.Abs(e.DeltaPercent-1.0) > 0.05

		if stepType == "single_step" && !isSingle {
			continue
		}
		if stepType == "multi_step" && !isMulti {
			continue
		}
		if stepType == "reset" && !isReset {
			continue
		}

		item := formatEdgeItem(e, idx+1)
		applyReconstructed(&item, e, attr)
		filtered = append(filtered, item)
	}

	totalCount := len(allEdges)
	filteredCount := len(filtered)
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}

	resp := EdgesResponse{
		TotalEdges:         totalCount,
		FilteredCount:      filteredCount,
		Edges:              filtered,
		AttributionWarning: attr.warning,
	}
	if tracker != nil {
		// Health covers every known plan regardless of the plan filter;
		// it reads durable evidence only, never probes. Read from the
		// durable directory per request (like the quota endpoint and
		// doctor): the web tier never Ticks, so the tracker's in-memory
		// snapshot state is frozen at process start while the watch
		// daemon keeps writing quota_state.json every ~30s. Serving the
		// in-memory copy froze the Edges DATA badge (ITEM 12C) even
		// though the 30s frontend poll fired and re-rendered.
		resp.PlanHealth = quota.PlanHealthForDir(tracker.DurableDir(), time.Now().UTC())
		if planFilter != "" {
			// Served from the shared telemetry scan cache (see
			// quota.TelemetryScanCache): a cold read full-scans once and each
			// 30s poll only reads appended bytes. The cache keys on the cleaned
			// telemetry path, so this read and the PlanHealthForDir read above
			// (which spells the same file with a "/" join) share one scan.
			if series, err := quota.WindowSeriesForPlan(tracker.TelemetryLogPath(), planFilter, sinceTime, quota.MaxWindowSeriesPoints); err == nil {
				resp.Windows = series
			}
		}
	}
	return resp, nil
}

// buildInferenceSourcesResponse compiles all historical and active inference sources across sessions and AI Usage Bar.
func buildInferenceSourcesResponse(sessionIdx *quota.SessionCache, reg *quota.Registry) InferenceSourcesResponse {
	aiUsageBarCfg, _ := quota.LoadAIUsageBarConfig()
	sourceMap := make(map[string]*InferenceSourceSummary)

	// Pre-populate registered plans
	if reg != nil {
		for _, p := range reg.List() {
			vKey := quota.MapPlanToAIUsageBarVendor(p.ID, p.Vendor)
			isActive := quota.IsPlanEnabledInAIUsageBar(p.ID, p.Vendor, aiUsageBarCfg)
			status := "past"
			if isActive {
				status = "active"
			}
			sourceMap[vKey] = &InferenceSourceSummary{
				ID:                 p.ID,
				Name:               p.Name,
				Vendor:             p.Vendor,
				ActiveInAIUsageBar: isActive,
				Status:             status,
				Models:             []string{},
				Repos:              []string{},
			}
		}
	}

	if sessionIdx != nil {
		allTurns := sessionIdx.AllTurns()
		type srcAccum struct {
			turns     int
			input     int64
			output    int64
			cache     int64
			cost      float64
			firstSeen time.Time
			lastSeen  time.Time
			modelsSet map[string]struct{}
			reposSet  map[string]struct{}
		}
		accums := make(map[string]*srcAccum)

		for _, st := range allTurns {
			if st.Turn == nil {
				continue
			}
			t := st.Turn
			vKey := quota.MapPlanToAIUsageBarVendor(t.Provider, t.Provider)
			sa, ok := accums[vKey]
			if !ok {
				sa = &srcAccum{
					modelsSet: make(map[string]struct{}),
					reposSet:  make(map[string]struct{}),
					firstSeen: t.Timestamp,
					lastSeen:  t.Timestamp,
				}
				accums[vKey] = sa
			}
			sa.turns++
			sa.input += t.Input
			sa.output += t.Output
			sa.cache += t.CacheRead
			sa.cost += t.Cost
			if t.Model != "" {
				sa.modelsSet[t.Model] = struct{}{}
			}
			if t.Repo != "" {
				sa.reposSet[t.Repo] = struct{}{}
			}
			if t.Timestamp.Before(sa.firstSeen) {
				sa.firstSeen = t.Timestamp
			}
			if t.Timestamp.After(sa.lastSeen) {
				sa.lastSeen = t.Timestamp
			}
		}

		for vKey, sa := range accums {
			s, exists := sourceMap[vKey]
			if !exists {
				isActive := quota.IsPlanEnabledInAIUsageBar(vKey, vKey, aiUsageBarCfg)
				status := "past"
				if isActive {
					status = "active"
				}
				displayName := vKey
				if vKey != "" {
					displayName = strings.ToUpper(vKey[:1]) + vKey[1:]
				}
				switch vKey {
				case "openai":
					displayName = "OpenAI Codex"
				case "muse", "metamuse", "muse-code":
					displayName = "Meta Muse Coder"
				case "openrouter":
					displayName = "OpenRouter"
				case "anthropic":
					displayName = "Anthropic Claude"
				case "antigravity":
					displayName = "Google Antigravity"
				case "deepseek":
					displayName = "DeepSeek Direct"
				}

				s = &InferenceSourceSummary{
					ID:                 vKey,
					Name:               displayName,
					Vendor:             vKey,
					ActiveInAIUsageBar: isActive,
					Status:             status,
				}
				sourceMap[vKey] = s
			}

			s.TotalTurns = sa.turns
			s.InputTokens = sa.input
			s.OutputTokens = sa.output
			s.CacheReadTokens = sa.cache
			totTok := sa.input + sa.output + sa.cache
			s.TotalTokens = totTok
			if totTok > 0 {
				s.CacheHitRatePct = math.Round((float64(sa.cache)/float64(totTok))*1000) / 10
			}
			s.TotalCostUSD = math.Round(sa.cost*10000) / 10000
			if !sa.firstSeen.IsZero() {
				s.FirstSeen = sa.firstSeen.UTC().Format(time.RFC3339)
			}
			if !sa.lastSeen.IsZero() {
				s.LastSeen = sa.lastSeen.UTC().Format(time.RFC3339)
			}

			var mList []string
			for m := range sa.modelsSet {
				mList = append(mList, m)
			}
			sort.Strings(mList)
			s.Models = mList

			var rList []string
			for r := range sa.reposSet {
				rList = append(rList, r)
			}
			sort.Strings(rList)
			s.Repos = rList
		}
	}

	var res InferenceSourcesResponse
	if aiUsageBarCfg != nil {
		res.AIUsageBarPath = aiUsageBarCfg.SourcePath
	}

	for _, s := range sourceMap {
		if s.Status == "active" {
			res.ActiveSources++
		} else {
			res.PastSources++
		}
		res.Sources = append(res.Sources, *s)
	}

	sort.Slice(res.Sources, func(i, j int) bool {
		if res.Sources[i].ActiveInAIUsageBar != res.Sources[j].ActiveInAIUsageBar {
			return res.Sources[i].ActiveInAIUsageBar
		}
		return res.Sources[i].TotalTurns > res.Sources[j].TotalTurns
	})
	res.TotalSources = len(res.Sources)
	return res
}
