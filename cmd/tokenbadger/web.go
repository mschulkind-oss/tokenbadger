package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/procstat"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	activityquota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/server"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
	webassets "github.com/mschulkind-oss/tokenbadger/web"
)

const convergedDefaultWebPort = 8310

// WebServerOptions configures the read-only HTTP server dependencies.
type WebServerOptions struct {
	Context       context.Context
	Host          string
	Port          int
	Registry      *quota.Registry
	SnapshotCache *exploreSnapshotCache
	Observations  []local.Observation
	// Assets overrides the served static asset filesystem (defaults to web.Assets()).
	Assets fs.FS
	// DemoMode serves deterministic synthetic data from localfixture.DemoResult
	// without reading local agent stores, user tags, or personal state.
	DemoMode bool
	// Offline starts the server in explicit offline capability mode with SSE,
	// quota probing, and background refresh/auto-sync unconditionally disabled.
	Offline bool
	// SnapshotPath is an optional offline snapshot directory or JSON file.
	SnapshotPath string
	// LedgerPath is an optional offline ledger.sqlite or state directory.
	LedgerPath string
	// Subscriptions overrides costSubscriptions when non-nil (used by DemoMode
	// and tests).
	Subscriptions func() []pricing.Subscription
	// BackgroundRefresh eagerly rescans the evidence snapshots in the
	// background so interactive requests never pay a cold full scan.
	// Set only by the long-running live web server path, never by
	// tests, offline mode, or one-shot handlers.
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

	// Converged internal/server dependencies.
	Hosts           []string
	Origins         []string
	ActivityHub     *server.Hub
	Ledger          wire.Reader
	LedgerZone      string
	DefaultProfile  string
	Profiles        func() ([]config.ProfileInfo, error)
	Freshness       func() server.CapabilitiesFreshness
	TodayBrief      func(ctx context.Context, scope uistate.Scope) (*server.TodayBriefData, error)
	UsageSnapshot   func() []byte
	QuotaSnapshot   func() []byte
	QuotaHistory    func() []byte
	ProcessSnapshot func() []byte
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

func tagsReadPathReadOnly(explicit, dbDir string) string {
	configured := ""
	if explicit == "" {
		if cfgPath, err := config.DefaultConfigPath(); err == nil && cfgPath != "" {
			if _, statErr := os.Stat(cfgPath); statErr == nil {
				if cfg, loadErr := config.LoadUserConfig(cfgPath); loadErr == nil && cfg != nil {
					configured = cfg.Tags.Path
				}
			}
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
// via WebServerOptions) wins, then the registry config as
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
	Timestamp       string           `json:"timestamp"`
	StateUpdated    *string          `json:"state_updated,omitempty"`
	StateAgeSeconds *float64         `json:"state_age_seconds,omitempty"`
	StateError      string           `json:"state_error,omitempty"`
	Plans           []PlanStatusView `json:"plans"`
	ExcludedPlans   []string         `json:"excluded_plans"`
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

// InferenceSourceSummary describes an observed model provider across session histories.
type InferenceSourceSummary struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Vendor          string   `json:"vendor"`
	Status          string   `json:"status"` // "active" | "past"
	TotalTurns      int      `json:"total_turns"`
	TotalTokens     int64    `json:"total_tokens"`
	InputTokens     int64    `json:"input_tokens"`
	OutputTokens    int64    `json:"output_tokens"`
	CacheReadTokens int64    `json:"cache_read_tokens"`
	CacheHitRatePct float64  `json:"cache_hit_rate_pct"`
	TotalCostUSD    float64  `json:"total_cost_usd"`
	FirstSeen       string   `json:"first_seen,omitempty"`
	LastSeen        string   `json:"last_seen,omitempty"`
	Models          []string `json:"models"`
	Repos           []string `json:"repos"`
}

// InferenceSourcesResponse is the JSON model for GET /api/v1/quota/sources.
type InferenceSourcesResponse struct {
	TotalSources  int                      `json:"total_sources"`
	ActiveSources int                      `json:"active_sources"`
	PastSources   int                      `json:"past_sources"`
	Sources       []InferenceSourceSummary `json:"sources"`
}

// NewWebHandler configures and returns an http.Handler with all routes and security middleware.
func NewWebHandler(opts WebServerOptions) http.Handler {
	mux := http.NewServeMux()

	reg := opts.Registry
	if opts.DemoMode {
		reg = nil
	} else if reg == nil {
		reg, _ = quota.NewRegistry("")
	}
	durableDir := ""
	if reg != nil {
		durableDir = reg.DurableDir()
	}
	edgesPath := ""
	if durableDir != "" {
		edgesPath = filepath.Join(durableDir, "quota_edges.jsonl")
	}
	snapshotCache := opts.SnapshotCache
	if snapshotCache == nil {
		cacheRoot := ""
		if !opts.DemoMode {
			cacheRoot, _ = config.ResolveCacheDir("")
		}
		snapshotCache = newExploreSnapshotCache(cacheRoot)
		if opts.DemoMode {
			demoAt := time.Now().UTC()
			demoRes := localfixture.DemoResult(demoAt)
			snapshotCache.scan = func(string) local.Result {
				return demoRes
			}
		} else if opts.Observations != nil {
			obs := opts.Observations
			snapshotCache.scan = func(string) local.Result {
				return local.Result{Observations: obs}
			}
		}
	}

	// Read-time join of the derived backfill artifact for reconstructed
	// provenance. Uses the same single resolution the 'quota backfill' writer
	// uses, so an unconfigured reader still finds the default artifact instead of
	// computing its own default. A missing file is a normal no-backfill state,
	// never an error.
	edgeAttributionPath := ""
	if !opts.DemoMode {
		if reg != nil {
			edgeAttributionPath = resolveEdgeAttributionPath(opts.EdgeAttributionPath, nil, reg.DurableDir())
		} else if opts.EdgeAttributionPath != "" {
			edgeAttributionPath = opts.EdgeAttributionPath
		}
	}

	writeWebJSONError := func(w http.ResponseWriter, status int, msg string) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}

	// GET /api/v1/system/doctor
	mux.HandleFunc("/api/v1/system/doctor", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if opts.DemoMode {
			rep := DoctorReport{
				Timestamp: time.Now().UTC().Format(time.RFC3339),
				Summary:   "0 passed, 0 warnings, 0 failed (demo mode)",
				Checks:    []DoctorCheckResult{},
			}
			env := serve.Build(rep, serve.Params{
				AsOf:      time.Now().UTC(),
				Grain:     "diagnostic",
				N:         0,
				NUnit:     "checks",
				AgentLink: &serve.AgentLink{CLI: "tokenbadger doctor --json", Endpoint: "/api/v1/system/doctor"},
			})
			_ = json.NewEncoder(w).Encode(env)
			return
		}
		rep := buildDoctorReport(false)
		env := serve.Build(rep, serve.Params{
			AsOf:      time.Now().UTC(),
			Grain:     "diagnostic",
			N:         len(rep.Checks),
			NUnit:     "checks",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger doctor --json", Endpoint: "/api/v1/system/doctor"},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	// GET /api/v1/quota/current
	mux.HandleFunc("/api/v1/quota/current", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		resp := buildCurrentQuotaResponseWithInterval(reg, opts.WatchIntervalSec)
		asOf := time.Now().UTC()
		if parsed, err := time.Parse(time.RFC3339, resp.Timestamp); err == nil {
			asOf = parsed.UTC()
		}
		env := serve.Build(resp, serve.Params{
			AsOf:      asOf,
			Grain:     "quota",
			N:         len(resp.Plans),
			NUnit:     "plans",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger quota status --json", Endpoint: "/api/v1/quota/current"},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	// GET /api/v1/quota/edges
	mux.HandleFunc("/api/v1/quota/edges", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if opts.DemoMode {
			env := serve.Build(EdgesResponse{Edges: []EdgeResponseItem{}}, serve.Params{
				AsOf:      time.Now().UTC(),
				Matched:   0,
				Grain:     "quota_edge",
				N:         0,
				NUnit:     "edges",
				AgentLink: &serve.AgentLink{CLI: "tokenbadger quota edges --json", Endpoint: r.URL.RequestURI()},
			})
			_ = json.NewEncoder(w).Encode(env)
			return
		}
		query := r.URL.Query()
		planFilter := query.Get("plan")
		stepType := query.Get("step_type")
		if stepType != "" && stepType != "single_step" && stepType != "multi_step" && stepType != "reset" {
			writeWebJSONError(w, http.StatusBadRequest, fmt.Sprintf("bad step_type: %q", stepType))
			return
		}
		sinceStr := query.Get("since")
		limit := 50
		if lStr := query.Get("limit"); lStr != "" {
			lVal, err := strconv.Atoi(lStr)
			if err != nil || lVal < 0 {
				writeWebJSONError(w, http.StatusBadRequest, fmt.Sprintf("bad limit: %q", lStr))
				return
			}
			limit = lVal
		}

		var sinceTime time.Time
		if sinceStr != "" {
			t, err := time.Parse(time.RFC3339, sinceStr)
			if err != nil {
				writeWebJSONError(w, http.StatusBadRequest, fmt.Sprintf("bad since: %v", err))
				return
			}
			sinceTime = t
		}

		resp, err := buildEdgesResponse(edgesPath, planFilter, stepType, sinceTime, limit, loadEdgeAttributionLookup(edgeAttributionPath))
		if err != nil {
			writeWebJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to read edges: %v", err))
			return
		}
		env := serve.Build(resp, serve.Params{
			AsOf:      time.Now().UTC(),
			Matched:   resp.FilteredCount,
			Grain:     "quota_edge",
			N:         len(resp.Edges),
			NUnit:     "edges",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger quota edges --json", Endpoint: r.URL.RequestURI()},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	// GET /api/v1/quota/correlate
	mux.HandleFunc("/api/v1/quota/correlate", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		planFilter := r.URL.Query().Get("plan")
		if opts.DemoMode {
			report := derive.CorrelateEmpirical(nil, planFilter)
			env := serve.Build(report, serve.Params{
				AsOf:      time.Now().UTC(),
				Matched:   0,
				Grain:     "quota_edge",
				N:         0,
				NUnit:     "edges",
				AgentLink: &serve.AgentLink{CLI: "tokenbadger quota correlate", Endpoint: r.URL.RequestURI()},
			})
			_ = json.NewEncoder(w).Encode(env)
			return
		}
		edges, err := quota.ReadEdgesFile(edgesPath, 0, planFilter)
		if err != nil {
			writeWebJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to read edges: %v", err))
			return
		}

		lookup := loadEdgeAttributionLookup(edgeAttributionPath)
		attachReconstructedAttribution(edges, lookup)
		report := derive.CorrelateEmpirical(edges, planFilter)
		env := serve.Build(report, serve.Params{
			AsOf:      time.Now().UTC(),
			Matched:   len(edges),
			Grain:     "quota_edge",
			N:         len(edges),
			NUnit:     "edges",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger quota correlate", Endpoint: r.URL.RequestURI()},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	// GET /api/v1/quota/analysis
	mux.HandleFunc("/api/v1/quota/analysis", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		planFilter := r.URL.Query().Get("plan")
		if planFilter == "" {
			planFilter = "metamuse-coder"
		}
		if opts.DemoMode {
			report := derive.RunRegressionAnalysis(nil, planFilter)
			env := serve.Build(report, serve.Params{
				AsOf:      time.Now().UTC(),
				Matched:   0,
				Grain:     "quota_edge",
				N:         0,
				NUnit:     "edges",
				AgentLink: &serve.AgentLink{CLI: "tokenbadger quota analyze --json", Endpoint: r.URL.RequestURI()},
			})
			_ = json.NewEncoder(w).Encode(env)
			return
		}
		edges, err := quota.ReadEdgesFile(edgesPath, 0, planFilter)
		if err != nil {
			writeWebJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to read edges: %v", err))
			return
		}
		// Optional window: the edges log is append-only history, so any
		// window can be re-solved retroactively for drift analysis.
		var since, until time.Time
		if sinceStr := r.URL.Query().Get("since"); sinceStr != "" {
			since, err = time.Parse(time.RFC3339, sinceStr)
			if err != nil {
				writeWebJSONError(w, http.StatusBadRequest, fmt.Sprintf("bad since: %v", err))
				return
			}
		}
		if untilStr := r.URL.Query().Get("until"); untilStr != "" {
			until, err = time.Parse(time.RFC3339, untilStr)
			if err != nil {
				writeWebJSONError(w, http.StatusBadRequest, fmt.Sprintf("bad until: %v", err))
				return
			}
		}
		if !since.IsZero() || !until.IsZero() {
			edges = derive.FilterEdgesByWindow(edges, since, until)
		}

		lookup := loadEdgeAttributionLookup(edgeAttributionPath)
		attachReconstructedAttribution(edges, lookup)
		report := derive.RunRegressionAnalysis(edges, planFilter)
		env := serve.Build(report, serve.Params{
			AsOf:      time.Now().UTC(),
			Matched:   len(edges),
			Grain:     "quota_edge",
			N:         len(edges),
			NUnit:     "edges",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger quota analyze --json", Endpoint: r.URL.RequestURI()},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	// GET /api/v1/quota/cache-lifetimes
	mux.HandleFunc("/api/v1/quota/cache-lifetimes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")

		vendorFilter := r.URL.Query().Get("vendor")
		if vendorFilter == "" {
			vendorFilter = "meta"
		}
		modelFilter := r.URL.Query().Get("model")

		res, at := snapshotCache.getWithTime()
		summary := derive.AnalyzeCacheLifetimes(res.Observations, vendorFilter, modelFilter)
		env := serve.Build(summary, serve.Params{
			Coverage:  res.Coverage,
			Warnings:  res.Warnings,
			Matched:   len(res.Observations),
			Limited:   res.Limited || res.GapLimited,
			AsOf:      at,
			Grain:     "transcript",
			N:         summary.TotalCacheableTurns,
			NUnit:     "turns",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger quota cache-lifetime --json", Endpoint: r.URL.RequestURI()},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	// GET /api/v1/quota/sources (Historical inference sources browser)
	mux.HandleFunc("/api/v1/quota/sources", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		snapRes, at := snapshotCache.getWithTime()
		resp := buildInferenceSourcesResponse(snapRes.Observations, reg)
		env := serve.Build(resp, serve.Params{
			Coverage:  snapRes.Coverage,
			Warnings:  snapRes.Warnings,
			Matched:   len(snapRes.Observations),
			Limited:   snapRes.Limited || snapRes.GapLimited,
			AsOf:      at,
			Grain:     "transcript",
			N:         len(resp.Sources),
			NUnit:     "sources",
			AgentLink: &serve.AgentLink{CLI: "tokenbadger sources", Endpoint: "/api/v1/quota/sources"},
		})
		_ = json.NewEncoder(w).Encode(env)
	})

	offline := opts.Offline || opts.SnapshotPath != "" || opts.LedgerPath != ""
	subsFn := opts.Subscriptions
	if subsFn == nil {
		if opts.DemoMode {
			demoSubs := localfixture.DemoSubscriptions(time.Now().UTC())
			subsFn = func() []pricing.Subscription { return demoSubs }
		} else if offline {
			subsFn = func() []pricing.Subscription {
				p, err := config.DefaultConfigPath()
				if err != nil {
					return nil
				}
				cfg, err := config.LoadUserConfig(p)
				if err != nil || cfg == nil {
					return nil
				}
				return cfg.Pricing.Subscriptions
			}
		} else {
			subsFn = costSubscriptions
		}
	}
	tagsPath := ""
	generationsPath := ""
	if opts.DemoMode {
		if opts.TagsPath != "" {
			tagsPath = opts.TagsPath
		} else {
			tagsPath = filepath.Join(os.TempDir(), "tokenbadger-demo-tags-nonexistent.jsonl")
		}
	} else if offline {
		// Offline mode must never trigger EnsureUserConfig() writes.
		tagsPath = tags.Resolve(opts.TagsPath, "", durableDir)
		if durableDir != "" {
			generationsPath = filepath.Join(durableDir, "openrouter_generations.jsonl")
		}
	} else {
		tagsPath = tagsReadPathReadOnly(opts.TagsPath, durableDir)
		generationsPath = filepath.Join(durableDir, "openrouter_generations.jsonl")
	}
	registerCostRoutes(mux, snapshotCache, tagsPath, subsFn)
	registerProjectRoutes(mux, snapshotCache, tagsPath, subsFn)
	registerBriefRoutes(mux, snapshotCache, tagsPath, generationsPath, subsFn)
	registerModelRoutes(mux, snapshotCache, tagsPath, generationsPath, subsFn)
	registerCacheRoutes(mux, snapshotCache, tagsPath, generationsPath, subsFn)
	activityHub := opts.ActivityHub
	if activityHub == nil {
		mode := "live"
		if offline {
			mode = "offline"
		} else if opts.DemoMode {
			mode = "demo"
		}
		snap := activity.Empty(time.Now().UTC())
		snap.Mode = mode
		activityHub = server.NewHub(snap)
	}

	registerDrillRoutes(mux, snapshotCache, tagsPath, subsFn)
	registerTagsRoutes(mux, tagsPath)
	if opts.BackgroundRefresh && !offline {
		notify := func(oldUnits, newUnits int) {
			activityHub.PublishEvent(server.EventExploreUpdated, map[string]int{"old_units": oldUnits, "new_units": newUnits})
		}
		hubCtx := opts.Context
		if hubCtx == nil {
			hubCtx = context.Background()
		}
		// The refresh interval comes from the cache's own captured TTL (set by
		// newExploreSnapshotCache), not a second read of the package var.
		snapshotCache.startBackgroundRefresh(hubCtx, snapshotCache.ttl, activityHub.HasClients, notify)
		// Warm the telemetry summary the Edges/doctor reads derive from, so
		// the request that would otherwise trigger the ~1.4s cold scan +
		// snapshot persist does not pay it inline; the warmer re-persists
		// later in its own goroutine. Both run under the cache mutex, so a
		// request arriving mid-warm or mid-persist still waits for it (and
		// then gets the complete summary, never a partial one). A failed warm
		// is not fatal (the request path recomputes), and an unwritable cache
		// dir degrades to an in-memory summary.
		if durableDir != "" {
			quota.StartBackgroundTelemetryWarm(hubCtx, filepath.Join(durableDir, "quota_telemetry.jsonl"))
		}
	}

	assets := opts.Assets
	if assets == nil {
		assets = webassets.Assets()
	}

	port := opts.Port
	if port <= 0 {
		port = convergedDefaultWebPort
	}
	portStr := strconv.Itoa(port)
	hosts, origins := server.LocalAuthorities(portStr, opts.Hosts)
	if opts.Host != "" {
		if ip := net.ParseIP(opts.Host); ip != nil && !ip.IsUnspecified() {
			hp := net.JoinHostPort(opts.Host, portStr)
			hosts = append(hosts, hp)
			origins = append(origins, "http://"+hp)
		}
	}
	origins = append(origins, opts.Origins...)

	todayBrief := opts.TodayBrief
	if todayBrief == nil {
		todayBrief = func(ctx context.Context, scope uistate.Scope) (*server.TodayBriefData, error) {
			res, at := snapshotCache.getWithTime()
			since, asOf, err := derive.ScopeWindow(scope, nil, at)
			if err != nil {
				return nil, err
			}
			card, err := pricing.ResolveOptionalCard("")
			if err != nil {
				return nil, err
			}
			brief, _, warnings, partial, code := buildBrief(res, scope, since, asOf, card, subsFn(), tagsPath, generationsPath)
			if code != "" {
				return &server.TodayBriefData{Warnings: warnings, Partial: partial}, nil
			}
			return &server.TodayBriefData{
				Events:          brief.Events,
				EventsOmitted:   brief.EventsOmitted,
				PeakConcurrency: &brief.PeakConcurrency,
				Warnings:        warnings,
				Partial:         partial,
			}, nil
		}
	}

	mode := "live"
	if offline {
		mode = "offline"
	} else if opts.DemoMode {
		mode = "demo"
	}

	usageSnapshot := opts.UsageSnapshot
	quotaSnapshot := opts.QuotaSnapshot
	quotaHistory := opts.QuotaHistory
	ledgerReader := opts.Ledger
	profilesFn := opts.Profiles
	if opts.DemoMode {
		usageSnapshot = nil
		quotaSnapshot = nil
		quotaHistory = nil
		ledgerReader = nil
		profilesFn = demoProfiles
	}

	return server.Handler(activityHub, server.Config{
		Hosts:            hosts,
		Origins:          origins,
		Assets:           assets,
		UsageSnapshot:    usageSnapshot,
		QuotaSnapshot:    quotaSnapshot,
		QuotaHistory:     quotaHistory,
		ProcessSnapshot:  opts.ProcessSnapshot,
		Ledger:           ledgerReader,
		LedgerZone:       opts.LedgerZone,
		Offline:          offline,
		Mode:             mode,
		DefaultProfile:   opts.DefaultProfile,
		Profiles:         profilesFn,
		Freshness:        opts.Freshness,
		TodayBrief:       todayBrief,
		AnalyticsHandler: mux,
	})
}

type webOptions struct {
	host             string
	port             int
	listen           string
	allowNonLoopback bool
	offline          bool
	snapshotPath     string
	ledgerPath       string
	demoMode         bool
	noAutoSync       bool
	tagsPath         string
	profile          string
}

func resolveWebBindDefaults(configPath string, offline bool) (string, int, *config.UserConfig) {
	defaultHost := config.DefaultHost
	defaultPort := convergedDefaultWebPort
	if configPath == "" {
		configPath, _ = config.DefaultConfigPath()
	}

	var userCfg *config.UserConfig
	if configPath != "" {
		if data, err := os.ReadFile(configPath); err == nil {
			userCfg, _ = config.LoadUserConfig(configPath)
			var raw struct {
				Web *struct {
					Host *string `json:"host"`
					Port *int    `json:"port"`
				} `json:"web"`
			}
			if json.Unmarshal(data, &raw) == nil && raw.Web != nil {
				if raw.Web.Port != nil && *raw.Web.Port > 0 && *raw.Web.Port <= 65535 {
					defaultPort = *raw.Web.Port
				}
				if raw.Web.Host != nil && *raw.Web.Host != "" {
					defaultHost = *raw.Web.Host
				}
			}
		}
	}
	if userCfg == nil {
		userCfg = config.DefaultUserConfig()
	}
	return defaultHost, defaultPort, userCfg
}

func parseWebOptions(args []string, defaultHost string, defaultPort int, out io.Writer) (webOptions, error) {
	var o webOptions
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	if out != nil {
		fs.SetOutput(out)
	}
	fs.IntVar(&o.port, "port", defaultPort, "server listening port")
	fs.StringVar(&o.host, "host", defaultHost, "server binding network host interface")
	fs.StringVar(&o.listen, "listen", "", "listen address IP:PORT (overrides --host/--port; non-loopback requires --allow-non-loopback)")
	fs.BoolVar(&o.allowNonLoopback, "allow-non-loopback", false, "explicitly permit non-loopback bind")
	fs.BoolVar(&o.offline, "offline", false, "start in offline capability mode (disables SSE, quota probing, and auto-sync)")
	fs.StringVar(&o.snapshotPath, "snapshot", "", "path to offline snapshot directory or JSON file (implies --offline)")
	fs.StringVar(&o.ledgerPath, "ledger", "", "path to offline ledger.sqlite or state directory (implies --offline)")
	fs.BoolVar(&o.demoMode, "demo", false, "serve deterministic synthetic demo data (no local store scan or personal files read)")
	fs.BoolVar(&o.noAutoSync, "no-autosync", false, "disable continuous OpenRouter background sync even when enabled in user config")
	fs.StringVar(&o.tagsPath, "tags-path", "", "tag store read path (default: config tags.path, then <db_dir>/tag_annotations.jsonl); read-only, the server never writes tags")
	fs.StringVar(&o.profile, "profile", "", "durable profile name or path")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() != 0 {
		return o, errors.New("unexpected positional arguments")
	}
	if o.snapshotPath != "" || o.ledgerPath != "" {
		o.offline = true
	}
	if o.listen == "" {
		o.listen = net.JoinHostPort(o.host, strconv.Itoa(o.port))
	}
	host, portStr, err := net.SplitHostPort(o.listen)
	if err != nil {
		return o, errors.New("listen must be IP:PORT")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return o, errors.New("listen must use a literal IP address")
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 0 || p > 65535 {
		return o, errors.New("invalid listen port")
	}
	if !ip.IsLoopback() && !o.allowNonLoopback {
		return o, errors.New("non-loopback bind requires explicit --allow-non-loopback")
	}
	o.host = host
	o.port = p
	return o, nil
}

func openOfflineOrLiveLedger(ctx context.Context, explicitLedger, snapshotDir, stateDir string, required bool) (*ledger.Reader, error) {
	targetDir := stateDir
	if explicitLedger != "" {
		info, err := os.Stat(explicitLedger)
		if err != nil {
			return nil, fmt.Errorf("ledger path %q: %w", explicitLedger, err)
		}
		if info.IsDir() {
			targetDir = explicitLedger
		} else {
			if filepath.Base(explicitLedger) != ledger.FileName {
				return nil, fmt.Errorf("ledger file must be named %s: %s", ledger.FileName, explicitLedger)
			}
			targetDir = filepath.Dir(explicitLedger)
		}
	} else if snapshotDir != "" {
		dbPath := filepath.Join(snapshotDir, ledger.FileName)
		if _, err := os.Stat(dbPath); err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, err
		}
		targetDir = snapshotDir
	}
	if targetDir == "" {
		if required {
			return nil, errors.New("ledger path is empty")
		}
		return nil, nil
	}
	cat, err := price.Load(nil)
	if err != nil {
		return nil, err
	}
	r, err := ledger.OpenReadOnly(ctx, targetDir, cat)
	if err != nil {
		if !required && errors.Is(err, ledger.ErrMissing) {
			return nil, nil
		}
		return nil, err
	}
	return r, nil
}

func hasOfflineFlag(args []string) bool {
	for _, a := range args {
		trimmed := strings.TrimPrefix(a, "--")
		if trimmed == a {
			trimmed = strings.TrimPrefix(a, "-")
		}
		if trimmed == a {
			continue
		}
		if trimmed == "offline" || strings.HasPrefix(trimmed, "offline=") ||
			trimmed == "snapshot" || strings.HasPrefix(trimmed, "snapshot=") ||
			trimmed == "ledger" || strings.HasPrefix(trimmed, "ledger=") {
			return true
		}
	}
	return false
}

func demoProfiles() ([]config.ProfileInfo, error) {
	return []config.ProfileInfo{{Name: "default", Default: true, Exists: true}}, nil
}

func hasDemoFlag(args []string) bool {
	active := false
	for _, a := range args {
		if a == "--" {
			break
		}
		trimmed := strings.TrimPrefix(a, "--")
		if trimmed == a {
			trimmed = strings.TrimPrefix(a, "-")
		}
		if trimmed == a {
			continue
		}
		if trimmed == "demo" {
			active = true
		} else if val, ok := strings.CutPrefix(trimmed, "demo="); ok {
			if b, err := strconv.ParseBool(val); err == nil {
				active = b
			}
		}
	}
	return active
}

// prepareWebRuntime parses web CLI flags and wires runtime dependencies.
// When --demo is active, it short-circuits all personal config, profile,
// quota registry, ledger, cache, retained quota, and edge-attribution reads.
func prepareWebRuntime(args []string, diag io.Writer) (webOptions, WebServerOptions, func(), int) {
	noop := func() {}
	defaultHost, defaultPort, userCfg := config.DefaultHost, convergedDefaultWebPort, config.DefaultUserConfig()
	if !hasDemoFlag(args) {
		defaultHost, defaultPort, userCfg = resolveWebBindDefaults("", hasOfflineFlag(args))
	}

	o, err := parseWebOptions(args, defaultHost, defaultPort, diag)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return o, WebServerOptions{}, noop, 0
		}
		fmt.Fprintf(diag, "web flag error: %v\n", err)
		return o, WebServerOptions{}, noop, 1
	}

	var (
		reg                 *quota.Registry
		ledgerReader        *ledger.Reader
		wireLedger          wire.Reader
		snapshotCache       *exploreSnapshotCache
		quotaSnapshotFn     func() []byte
		quotaHistoryFn      func() []byte
		profilesFn          func() ([]config.ProfileInfo, error)
		edgeAttributionPath string
		ledgerZone          string
		defaultProfileName  string
		snapshotActivity    activity.Snapshot
	)

	if o.demoMode {
		snapshotActivity = activity.Demo(time.Now().UTC())
		snapshotCache = newExploreSnapshotCache("")
		demoAt := time.Now().UTC()
		demoRes := localfixture.DemoResult(demoAt)
		snapshotCache.scan = func(string) local.Result {
			return demoRes
		}
		defaultProfileName = "default"
		profilesFn = demoProfiles
	} else {
		profile, err := config.Load(o.profile)
		if err != nil {
			fmt.Fprintf(diag, "profile error: %v\n", err)
			return o, WebServerOptions{}, noop, 1
		}

		regCfgPath := ""
		snapshotDir := ""
		snapshotActivity = activity.Empty(time.Now().UTC())
		if o.offline {
			snapshotActivity.Mode = "offline"
		} else {
			snapshotActivity.Mode = "live"
		}

		if o.snapshotPath != "" {
			info, statErr := os.Stat(o.snapshotPath)
			if statErr != nil {
				fmt.Fprintf(diag, "snapshot error: %v\n", statErr)
				return o, WebServerOptions{}, noop, 1
			}
			if info.IsDir() {
				snapshotDir = o.snapshotPath
				candidateQuotaCfg := filepath.Join(snapshotDir, "quota_config.json")
				if _, stErr := os.Stat(candidateQuotaCfg); stErr == nil {
					regCfgPath = candidateQuotaCfg
				}
			} else {
				raw, readErr := os.ReadFile(o.snapshotPath)
				if readErr != nil {
					fmt.Fprintf(diag, "snapshot read error: %v\n", readErr)
					return o, WebServerOptions{}, noop, 1
				}
				var parsed activity.Snapshot
				if jsonErr := json.Unmarshal(raw, &parsed); jsonErr != nil {
					fmt.Fprintf(diag, "snapshot decode error: %v\n", jsonErr)
					return o, WebServerOptions{}, noop, 1
				}
				parsed.Mode = "offline"
				snapshotActivity = parsed
				snapshotDir = filepath.Dir(o.snapshotPath)
			}
		}

		reg, err = quota.NewRegistry(regCfgPath)
		if err != nil {
			fmt.Fprintf(diag, "warning: registry init: %v\n", err)
		}

		durableDir := ""
		if snapshotDir != "" {
			durableDir = snapshotDir
		} else if reg != nil {
			durableDir = reg.DurableDir()
		}

		stateDir := profile.StateDir
		if snapshotDir != "" {
			stateDir = snapshotDir
		}

		ctx := context.Background()
		ledgerReader, err = openOfflineOrLiveLedger(ctx, o.ledgerPath, snapshotDir, stateDir, o.ledgerPath != "")
		if err != nil {
			fmt.Fprintf(diag, "ledger error: %v\n", err)
			return o, WebServerOptions{}, noop, 1
		}
		if ledgerReader != nil {
			wireLedger = ledgerReader
		}

		cacheRoot, _ := config.ResolveCacheDir("")
		snapshotCache = newExploreSnapshotCache(cacheRoot)

		quotaDir := filepath.Join(stateDir, "quota")
		if _, stErr := os.Stat(quotaDir); stErr == nil {
			quotaSnapshotFn = func() []byte {
				s, _ := activityquota.ReadRetained(quotaDir, time.Now())
				if o.offline {
					s.Mode = "offline"
				}
				b, _ := json.Marshal(s)
				return b
			}
			quotaHistoryFn = func() []byte {
				_, h := activityquota.ReadRetained(quotaDir, time.Now())
				if o.offline {
					h.Mode = "offline"
				}
				b, _ := json.Marshal(h)
				return b
			}
		}

		if profile.Timezone != "Local" {
			ledgerZone = profile.Timezone
		}
		defaultProfileName = o.profile
		if defaultProfileName == "" {
			defaultProfileName = "default"
		}
		edgeAttributionPath = edgeAttributionReadPath(userCfg, durableDir)
	}

	// OpenRouter auto-sync and quota probing are unconditionally disabled in
	// offline mode and in the read-only web server.
	_ = o.noAutoSync

	recorder := procstat.NewRecorder(procstat.SystemReader{}, os.Getpid(), time.Now().UTC(), 30*time.Second)
	recorder.Sample(time.Now().UTC())
	processJSON := func() []byte {
		b, _ := json.Marshal(recorder.Snapshot(time.Now().UTC()))
		return b
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	if !o.demoMode && !o.offline {
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-bgCtx.Done():
					return
				case t := <-ticker.C:
					recorder.Sample(t.UTC())
				}
			}
		}()
	}

	activityHub := server.NewHub(snapshotActivity)
	cleanup := func() {
		bgCancel()
		if ledgerReader != nil {
			ledgerReader.Close()
		}
	}

	opts := WebServerOptions{
		Context:             bgCtx,
		Host:                o.host,
		Port:                o.port,
		Registry:            reg,
		SnapshotCache:       snapshotCache,
		ActivityHub:         activityHub,
		DemoMode:            o.demoMode,
		Offline:             o.offline,
		SnapshotPath:        o.snapshotPath,
		LedgerPath:          o.ledgerPath,
		Ledger:              wireLedger,
		LedgerZone:          ledgerZone,
		DefaultProfile:      defaultProfileName,
		Profiles:            profilesFn,
		QuotaSnapshot:       quotaSnapshotFn,
		QuotaHistory:        quotaHistoryFn,
		ProcessSnapshot:     processJSON,
		EdgeAttributionPath: edgeAttributionPath,
		TagsPath:            o.tagsPath,
		// Eager snapshot warming: interactive Explore/Performance
		// requests must never pay a ~26s cold scan (measured) when the
		// ~0.3s warm aggregation is available. Test, demo, offline, and
		// one-shot callers leave this false.
		BackgroundRefresh: !o.demoMode && !o.offline,
	}
	return o, opts, cleanup, -1
}

// runWeb executes the web dashboard CLI subcommand.
func runWeb(args []string, out, diag io.Writer) int {
	o, serverOpts, cleanup, exitCode := prepareWebRuntime(args, diag)
	if exitCode >= 0 {
		return exitCode
	}
	defer cleanup()

	listener, err := net.Listen("tcp", o.listen)
	if err != nil {
		fmt.Fprintf(diag, "web server listen error: %v\n", err)
		return 1
	}
	defer listener.Close()
	_, actualPortStr, _ := net.SplitHostPort(listener.Addr().String())
	actualPort, _ := strconv.Atoi(actualPortStr)
	serverOpts.Port = actualPort

	handler := NewWebHandler(serverOpts)

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	fmt.Fprintf(out, "🦡 tokenbadger web dashboard listening on http://%s\n", listener.Addr().String())
	if o.offline {
		fmt.Fprintln(out, "   Mode: offline (SSE, quota probing, and auto-sync disabled)")
	} else if o.demoMode {
		fmt.Fprintln(out, "   Mode: demo (synthetic data; no local stores read)")
	}
	fmt.Fprintln(out, "   Endpoints: /api/v1/capabilities, /api/v1/today, /api/v1/events, /api/v1/brief, /api/v1/projects/summary, /api/v1/models, /api/v1/cache, /api/v1/coordination/rollups, /api/v1/sessions, /api/v1/costs/price, /api/v1/tags, /api/v1/quota/current, /api/v1/quota/edges, /api/v1/health")
	fmt.Fprintln(out, "   Press Ctrl+C to stop.")

	serverErrCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case err := <-serverErrCh:
		fmt.Fprintf(diag, "web server error: %v\n", err)
		return 1
	case sig := <-sigCh:
		fmt.Fprintf(out, "\nReceived signal %v; gracefully shutting down tokenbadger web server...\n", sig)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(diag, "shutdown error: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, "Server stopped gracefully.")
		return 0
	}
}

// buildCurrentQuotaResponseWithInterval is buildCurrentQuotaResponse with
// an explicit daemon watch interval override (0 = registry config/default).
func buildCurrentQuotaResponseWithInterval(reg *quota.Registry, watchIntervalSec int) CurrentQuotaResponse {
	return buildCurrentQuotaResponseAtWithInterval(reg, time.Now().UTC(), watchIntervalSec)
}

// buildCurrentQuotaResponseAt is buildCurrentQuotaResponse with an explicit
// now, so liveness freshness/staleness is computed (and tested) against a
// fixed clock instead of the wall clock. The HTTP handler and the WS hub
// both go through buildCurrentQuotaResponse, so REST and WS payloads carry
// identical liveness by construction.
func buildCurrentQuotaResponseAt(reg *quota.Registry, now time.Time) CurrentQuotaResponse {
	return buildCurrentQuotaResponseAtWithInterval(reg, now, 0)
}

func buildCurrentQuotaResponseAtWithInterval(reg *quota.Registry, now time.Time, watchIntervalSec int) CurrentQuotaResponse {
	staleAfter := quotaLivenessStaleAfterFor(effectiveWatchInterval(reg, watchIntervalSec))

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

	resp := CurrentQuotaResponse{
		Timestamp:     now.UTC().Format(time.RFC3339),
		Plans:         []PlanStatusView{},
		ExcludedPlans: []string{},
	}

	var cachedState *quota.TrackerState
	if reg != nil {
		st, err := quota.LoadTrackerState(reg.DurableDir())
		if err != nil {
			if !os.IsNotExist(err) {
				resp.StateError = err.Error()
			}
		} else if st != nil {
			cachedState = st
			if !st.Updated.IsZero() {
				u := st.Updated.UTC().Format(time.RFC3339)
				resp.StateUpdated = &u
				age := now.Sub(st.Updated.UTC()).Seconds()
				if age < 0 {
					age = 0
				}
				resp.StateAgeSeconds = &age
			}
		}
	}
	// Collapse legacy aliases (muse-code/muse) onto the registered plan id so
	// the reader uses the freshest reading for the one subscription.
	var cachedSnaps map[string]*quota.QuotaSnapshot
	if cachedState != nil {
		cachedSnaps = quota.CanonicalSnapshotMap(cachedState.LastSnapshots)
	}

	for _, p := range targets {
		var snap *quota.QuotaSnapshot
		var err error
		if cachedSnaps != nil {
			if bestSnap, ok := cachedSnaps[canonicalExportPlanID(p)]; ok && bestSnap != nil {
				snap = normalizeExpiredSnapshot(bestSnap, now)
			}
		}
		if resp.StateError != "" && snap == nil {
			err = fmt.Errorf("quota_state.json error: %s", resp.StateError)
		}

		fromCache := snap != nil

		// One predicate decides whether this response measured a percent: the
		// same IsQuotaReading the ingest funnel applies. A sentinel row or a
		// bare percent with no window identity carries no reading, so its zero
		// is not a measurement and no pace can be derived from it.
		noReading := !quota.IsQuotaReading(snap)

		// Liveness is judged on the last REAL reading: planLiveness applies the
		// same reading predicate to snap and to this fallback, so a no-reading
		// row keeps last_seen at the newest recorded reading, or reports
		// never_probed when no reading is on record.
		pv := PlanStatusView{
			ID:       p.ID,
			Name:     p.Name,
			Vendor:   p.Vendor,
			PlanType: p.PlanType,
			Liveness: planLiveness(now, snap, snap, err, fromCache, staleAfter),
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

			if !noReading && p.WindowMinutes > 0 && snap.UsedPercent >= 0 && snap.ResetsAt != nil && !snap.ResetsAt.IsZero() {
				pacing := &PlanPacing{}
				winDuration := time.Duration(p.WindowMinutes) * time.Minute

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

// buildEdgesResponse compiles edges from edgesLogPath matching filter parameters.
// attr is the read-time reconstructed attribution join; a zero lookup disables it.
func buildEdgesResponse(edgesLogPath, planFilter, stepType string, sinceTime time.Time, limit int, attr edgeAttributionLookup) (EdgesResponse, error) {
	if edgesLogPath == "" {
		return EdgesResponse{}, nil
	}

	allEdges, err := quota.ReadEdgesFile(edgesLogPath, 0, planFilter)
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
		isMulti := !isReset && !e.WindowSwitch && !e.WindowRoll && !e.GapRecovery && !isSingle && e.DeltaPercent > 0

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
	if durableDir := filepath.Dir(edgesLogPath); durableDir != "" && durableDir != "." {
		resp.PlanHealth = quota.PlanHealthForDir(durableDir, time.Now().UTC())
		if planFilter != "" {
			if series, err := quota.WindowSeriesForPlan(filepath.Join(durableDir, "quota_telemetry.jsonl"), planFilter, sinceTime, quota.MaxWindowSeriesPoints); err == nil {
				resp.Windows = series
			}
		}
	}
	return resp, nil
}

// buildInferenceSourcesResponse compiles all historical and active inference sources across observations and the plan registry.
func buildInferenceSourcesResponse(obs []local.Observation, reg *quota.Registry) InferenceSourcesResponse {
	sourceMap := make(map[string]*InferenceSourceSummary)
	enabledVendors := make(map[string]bool)

	// Pre-populate registered plans
	if reg != nil {
		for _, p := range reg.List() {
			key := strings.ToLower(p.Vendor)
			if key == "" {
				key = strings.ToLower(quota.NormalizePlanID(p.ID))
			}
			status := "past"
			if p.Enabled {
				status = "active"
				enabledVendors[key] = true
				enabledVendors[strings.ToLower(p.ID)] = true
			}
			sourceMap[key] = &InferenceSourceSummary{
				ID:     p.ID,
				Name:   p.Name,
				Vendor: p.Vendor,
				Status: status,
				Models: []string{},
				Repos:  []string{},
			}
		}
	}

	if len(obs) > 0 {
		type srcAccum struct {
			turns      int
			input      int64
			output     int64
			cache      int64
			cacheWrite int64
			cost       float64
			firstSeen  time.Time
			lastSeen   time.Time
			modelsSet  map[string]struct{}
			reposSet   map[string]struct{}
			obs        []local.Observation
		}
		accums := make(map[string]*srcAccum)

		for _, o := range obs {
			vKey := strings.ToLower(o.Provider)
			if norm := quota.NormalizePlanID(vKey); norm != vKey {
				if reg != nil {
					if p, ok := reg.Get(norm); ok && p.Vendor != "" {
						vKey = strings.ToLower(p.Vendor)
					}
				}
			}
			sa, ok := accums[vKey]
			if !ok {
				sa = &srcAccum{
					modelsSet: make(map[string]struct{}),
					reposSet:  make(map[string]struct{}),
				}
				accums[vKey] = sa
			}
			sa.turns++
			sa.input += legacyTok(o.Tokens.Input)
			sa.output += legacyTok(o.Tokens.Output)
			sa.cache += legacyTok(o.Tokens.CacheRead)
			sa.cacheWrite += legacyTok(o.Tokens.CacheWrite)
			sa.cost += legacyObsCost(o)
			sa.obs = append(sa.obs, o)
			if o.Model != "" {
				sa.modelsSet[o.Model] = struct{}{}
			}
			if o.Repo != "" {
				sa.reposSet[o.Repo] = struct{}{}
			}
			if !o.Time.IsZero() {
				if sa.firstSeen.IsZero() || o.Time.Before(sa.firstSeen) {
					sa.firstSeen = o.Time
				}
				if sa.lastSeen.IsZero() || o.Time.After(sa.lastSeen) {
					sa.lastSeen = o.Time
				}
			}
		}

		for vKey, sa := range accums {
			s, exists := sourceMap[vKey]
			if !exists {
				status := "past"
				if enabledVendors[strings.ToLower(vKey)] {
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
					ID:     vKey,
					Name:   displayName,
					Vendor: vKey,
					Status: status,
				}
				sourceMap[vKey] = s
			}

			s.TotalTurns = sa.turns
			s.InputTokens = sa.input
			s.OutputTokens = sa.output
			s.CacheReadTokens = sa.cache
			s.TotalTokens = sa.input + sa.output + sa.cache + sa.cacheWrite
			if rate := derive.CacheRate(local.Result{Observations: sa.obs}, derive.Filter{}); rate.Pct != nil {
				s.CacheHitRatePct = math.Round(*rate.Pct*10) / 10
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

	for _, s := range sourceMap {
		if s.Status == "active" {
			res.ActiveSources++
		} else {
			res.PastSources++
		}
		res.Sources = append(res.Sources, *s)
	}

	sort.Slice(res.Sources, func(i, j int) bool {
		if (res.Sources[i].Status == "active") != (res.Sources[j].Status == "active") {
			return res.Sources[i].Status == "active"
		}
		return res.Sources[i].TotalTurns > res.Sources[j].TotalTurns
	})
	res.TotalSources = len(res.Sources)
	return res
}

func legacyTok(t local.Token) int64 {
	if t.Value == nil {
		return 0
	}
	return *t.Value
}

func legacyObsCost(o local.Observation) float64 {
	if o.ActualUSD == nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(*o.ActualUSD), 64)
	if err != nil {
		return 0
	}
	return v
}
