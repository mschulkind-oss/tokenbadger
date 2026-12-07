// Explore API on the shared aggregation core (S3, design D3/P6).
//
// GET /api/v1/explore/breakdown (aliases: /api/v1/explore/buckets,
// /api/v1/explore/detail) answers W1/W2/W3; GET /api/v1/explore/insights
// answers W4. Both serialize the EXACT aggregate core structs — the
// handlers project (filter parsing + evidence scan), the core computes.
// No aggregation logic is forked here.
//
// Query params (all optional): granularity=month|day|hour|minute (default day),
// group_by=repo|model|provider|agent|role|model-type (default repo),
// then_by=<same dimensions, must differ from group_by> (optional second
// breakdown dimension; breakdown only — insights rejects it),
// since=RFC3339, until|as_of=RFC3339, repo=, model=, provider=, agent=,
// role=, model_type= (model-type alias accepted), tag=, card_version=.
// The canonical scope (range/since/as_of/repo/model/provider/tag) parses
// through internal/uistate — the same grammar the browser hash uses — so
// range=last-seen and an unknown tag= are 400s, never silent all-data.
// Bad values fail closed with 400, never a partial derive.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// exploreSnapshotTTL bounds snapshot staleness. A full scan costs ~26s on a
// 170k-unit corpus while the warm aggregation it serves costs ~0.3s, so the
// snapshot refreshes EAGERLY in the background (startBackgroundRefresh):
// interactive requests always hit a warm snapshot and never pay a cold scan.
// TTL then only bounds staleness, and the mutex still singleflights a lazy
// request scan against an in-flight refresh. This mirrors the neighbors:
// quota handlers serve debounced/cached prober state and the WS hub serves
// the in-memory SessionCache instead of re-scanning per tick. The snapshot
// always holds the FULL Result; per-request windows and dimension filters
// are applied by the core, so parity is unaffected.
//
// This is production configuration only: newExploreSnapshotCache copies it
// into the cache, and from then on the staleness check reads the cache's own
// copy. A cache (and its warmer) can outlive the owner that built it, so
// re-pointing this var later must not reach a running cache.
var exploreSnapshotTTL = 120 * time.Second

// exploreScan is the evidence-scan plumbing for the Explore handlers.
// It defaults to a default-homes local.Scan with the server-owned
// private cache dir (same durable root the quota neighbors keep state
// in; local's own per-file fingerprint invalidation applies, exactly as
// `breakdown --cache-dir` uses it). Tests override it with a fixture.
var exploreScan = func(cacheDir string) local.Result {
	return local.Scan(local.Options{CacheDir: cacheDir})
}

// exploreSnapshotCache serves one shared local.Result to all Explore
// handlers. The mutex doubles as singleflight: concurrent requests
// block on an in-flight scan instead of stampeding the collector.
//
// newExploreSnapshotCache is the only supported constructor: it is where
// the warm-up knobs are captured. A struct literal leaves those fields at
// their zero value, which is NOT "inherit the package defaults" — a zero
// initialDelay scans as soon as the warmer starts and a zero ttl treats
// every built snapshot as instantly stale, so each request nudges a
// rescan. Only tests build a literal, and only to pin knobs explicitly.
type exploreSnapshotCache struct {
	mu  sync.Mutex
	res local.Result
	at  time.Time
	dir string
	ok  bool
	// scan, when non-nil, overrides the package-level exploreScan for this
	// cache. Production leaves it nil and keeps using exploreScan; tests pin
	// their own fixture here so a cache's warmer never consults the shared
	// global (a warmer can outlive the test that started it, and would then
	// call whatever fixture a later test had swapped into the global). The
	// warmer resolves this (or the global) once at start, not per scan.
	scan func(cacheDir string) local.Result
	// initialDelay and ttl are this cache's own copies of the warm-up knobs
	// (backgroundRefreshInitialDelay, exploreSnapshotTTL), captured by
	// newExploreSnapshotCache. The warmer and the staleness check read these
	// fields and never the package vars, so a goroutine that outlives its
	// owner cannot observe a value its owner never chose. A zero ttl means
	// every built snapshot is instantly stale; there is no runtime default
	// that would quietly disagree with the captured value.
	initialDelay time.Duration
	ttl          time.Duration
	// wake triggers an out-of-band refresh (first viewer); buffered so
	// concurrent nudges collapse into one scan.
	wake chan struct{}
}

// resultFingerprint is a cheap change tripwire over a snapshot: total
// observation counts. Usage telemetry is append-mostly, so fresh evidence
// moves this; identical fingerprints skip the update broadcast.
func resultFingerprint(r local.Result) int {
	return len(r.Observations) + len(r.SDKObservations)
}

// resultPrint extends the tripwire to content: summed total tokens plus
// duplicate/conflict counts, so token corrections and conflict flips
// with unchanged cardinality still fire the update broadcast.
func resultPrint(r local.Result) string {
	var tot int64
	for _, o := range r.Observations {
		if o.Tokens.Total.Value != nil {
			tot += *o.Tokens.Total.Value
		}
	}
	return fmt.Sprintf("%d/%d/%d/%d/%d", len(r.Observations), len(r.SDKObservations), tot, r.Duplicates, r.Conflicts)
}

// backgroundRefreshInitialDelay staggers the first eager scan past boot;
// tests shrink it. Like exploreSnapshotTTL it is production configuration
// only: newExploreSnapshotCache copies it into the cache, and the warmer
// reads the cache's copy.
var backgroundRefreshInitialDelay = 5 * time.Second

// startBackgroundRefresh rescans every interval (the first scan waits for
// the cache's captured initialDelay, a value that originates from
// backgroundRefreshInitialDelay at construction time) so user requests never
// pay a cold full scan, and calls onChange only when the data actually
// moved. The mutex serializes with lazy request-time scans, preserving the
// singleflight behavior. When active is non-nil and reports false (nobody
// watching), scans are skipped entirely: idle servers burn no CPU. A nil
// active means always active.
//
// The cache's warm-up knobs and its scanner are read before the goroutine
// starts, never inside it: the warmer can outlive whoever started it, and a
// late read of a package var would pick up a value its owner never chose.
func (c *exploreSnapshotCache) startBackgroundRefresh(ctx context.Context, interval time.Duration, active func() bool, onChange func(oldUnits, newUnits int)) {
	if c == nil {
		return
	}
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	initialDelay := c.initialDelay
	// Capture the scanner as well: a nil scan means the package-level
	// exploreScan, and resolving that global inside the goroutine would let
	// a later repoint reach a warmer that outlived its owner. The warmer
	// therefore never dereferences exploreScan after this point.
	scan := c.scan
	if scan == nil {
		scan = exploreScan
	}
	refresh := func() {
		// Scan WITHOUT holding c.mu: a cold build takes minutes on the
		// live corpus, and getWithTime must be able to serve the built
		// snapshot (stale-while-revalidate) while a refresh is in flight
		// instead of blocking every Explore/Performance request on it.
		res := scan(c.dir)
		c.mu.Lock()
		old := resultPrint(c.res)
		oldUnits := resultFingerprint(c.res)
		oldOK := c.ok
		c.res = res
		c.at = time.Now()
		c.ok = true
		newUnits := resultFingerprint(c.res)
		newPrint := resultPrint(c.res)
		c.mu.Unlock()
		if onChange != nil && (!oldOK || newPrint != old) {
			onChange(oldUnits, newUnits)
		}
	}
	go func() {
		timer := time.NewTimer(initialDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.wake:
				refresh()
			case <-timer.C:
				timer.Reset(interval)
				if active != nil && !active() {
					continue
				}
				refresh()
			}
		}
	}()
}

// RefreshNow wakes one out-of-band snapshot refresh (first viewer after
// idle); concurrent nudges collapse. Never blocks, safe before start.
func (c *exploreSnapshotCache) RefreshNow() {
	if c == nil {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// scanEvidence runs this cache's evidence scan on the request path: an
// injected per-cache scanner when set, otherwise the package-level
// exploreScan. The background warmer does not call this; it captures its
// scanner once before its goroutine starts (see startBackgroundRefresh), so
// a long-lived warmer never reads a shared global that another owner (test
// or caller) may have repointed.
func (c *exploreSnapshotCache) scanEvidence() local.Result {
	if c.scan != nil {
		return c.scan(c.dir)
	}
	return exploreScan(c.dir)
}

// getWithTime serves the shared snapshot plus the instant it was taken
// so handlers can disclose snapshot age outside the parity-compared
// core payload (X-Snapshot-At header; the JSON body stays the exact
// core struct).
func (c *exploreSnapshotCache) getWithTime() (local.Result, time.Time) {
	c.mu.Lock()
	if c.ok {
		// Stale-while-revalidate: a built snapshot is served immediately
		// even past its TTL, and the viewer-gated background warmer is
		// nudged to rebuild it out of band (its explore_updated push then
		// refetches the client). A cold scan takes minutes on the live
		// corpus — far longer than the TTL — so scanning inline here (or
		// blocking on the warmer's in-flight scan) would pin every
		// request past the TTL to a full cold build. Only the very first
		// build, with nothing honest to serve yet, scans inline.
		res, at := c.res, c.at
		stale := time.Since(at) >= c.ttl
		c.mu.Unlock()
		if stale {
			c.RefreshNow()
		}
		return res, at
	}
	defer c.mu.Unlock()
	c.res = c.scanEvidence()
	c.at = time.Now()
	c.ok = true
	return c.res, c.at
}

// parseExploreFilter parses and validates the shared Explore query
// contract. The canonical scope comes from internal/uistate (one grammar
// with the browser hash and the API), and the page-local params
// (granularity, group_by, then_by, agent, role, model_type) stay here.
// `until` is the older time-breakdown alias for the canonical as_of.
// defaultAsOf is the snapshot instant the handler read, used when the
// request names no bound.
func parseExploreFilter(r *http.Request, tagsPath string, defaultAsOf time.Time) (derive.Filter, uistate.Scope, error) {
	q := r.URL.Query()
	scope, err := uistate.ParseQuery(q)
	if err != nil {
		return derive.Filter{}, uistate.Scope{}, err
	}
	if scope.AsOf.IsZero() && q.Get("until") != "" {
		until, err := time.Parse(time.RFC3339Nano, q.Get("until"))
		if err != nil {
			return derive.Filter{}, uistate.Scope{}, fmt.Errorf("timestamp_invalid")
		}
		scope.AsOf = until.UTC()
	}
	since, asOf, err := scopeWindow(scope, q, defaultAsOf)
	if err != nil {
		return derive.Filter{}, uistate.Scope{}, err
	}
	f := derive.Filter{
		Granularity: q.Get("granularity"),
		GroupBy:     q.Get("group_by"),
		ThenBy:      q.Get("then_by"),
		Projects:    splitCSV(q.Get("repo")),
		Models:      splitCSV(q.Get("model")),
		Providers:   splitCSV(q.Get("provider")),
		Agent:       q.Get("agent"),
		Role:        q.Get("role"),
		ModelType:   q.Get("model_type"),
	}
	if f.ModelType == "" {
		f.ModelType = q.Get("model-type")
	}
	if f.Granularity == "" {
		f.Granularity = "day"
	}
	if f.GroupBy == "" {
		f.GroupBy = "repo"
	}
	f.Since = since
	f.AsOf = asOf
	f.CardVersion = q.Get("card_version")
	if len(scope.Tags) > 0 {
		records, _, err := tags.Load(tagsPath)
		if err != nil {
			return derive.Filter{}, uistate.Scope{}, fmt.Errorf("tag_store_unreadable")
		}
		from, to, unknown := tags.Window(tags.Current(records), scope.Tags, f.Since, f.AsOf)
		if len(unknown) > 0 {
			return derive.Filter{}, uistate.Scope{}, fmt.Errorf("unknown_tag")
		}
		f.Tags, f.Since, f.AsOf = scope.Tags, from, to
	}
	if err := f.Validate(); err != nil {
		return derive.Filter{}, uistate.Scope{}, err
	}
	return f, scope, nil
}

// exploreEnvelope wraps an Explore payload in the one envelope every
// derivation route carries (design §6, plan §7.1). The handler supplies the
// numbers the core already computed; it derives none of them.
func exploreEnvelope(r *http.Request, f derive.Filter, scope uistate.Scope, res local.Result, at time.Time, units int, data any, cli string) serve.Envelope {
	return serve.Build(data, serve.Params{
		Coverage: res.Coverage, Warnings: res.Warnings,
		Matched: units, Limited: res.Limited || res.GapLimited,
		AsOf: at, Scope: scope, Grain: "transcript",
		N: units, NUnit: "units",
		RateCardVersion: f.CardVersion,
		TagScope:        scope.Tags,
		AgentLink:       &serve.AgentLink{CLI: cli, Endpoint: r.URL.RequestURI()},
	})
}

// breakdownCLI is the command that reproduces an Explore window. Every flag
// it names is defined by `breakdown` in the same build.
func breakdownCLI(f derive.Filter) string {
	parts := []string{"tokenbadger", "breakdown", "--format", "json",
		"--granularity", f.Granularity, "--group-by", f.GroupBy}
	if f.ThenBy != "" {
		parts = append(parts, "--then-by", f.ThenBy)
	}
	if !f.Since.IsZero() {
		parts = append(parts, "--since", f.Since.UTC().Format(time.RFC3339))
	}
	if !f.AsOf.IsZero() {
		parts = append(parts, "--as-of", f.AsOf.UTC().Format(time.RFC3339))
	}
	for _, kv := range [][2]string{{"--repo", strings.Join(f.Projects, ",")}, {"--model", strings.Join(f.Models, ",")}, {"--provider", strings.Join(f.Providers, ",")},
		{"--agent", f.Agent}, {"--role", f.Role}, {"--model-type", f.ModelType}} {
		if kv[1] != "" {
			parts = append(parts, kv[0], kv[1])
		}
	}
	if len(f.Tags) > 0 {
		parts = append(parts, "--tag", strings.Join(f.Tags, ","))
	}
	if f.CardVersion != "" {
		parts = append(parts, "--card-version", f.CardVersion)
	}
	return strings.Join(parts, " ")
}

func writeExploreError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	msg, _ := json.Marshal(map[string]string{"error": err.Error()})
	_, _ = w.Write(msg)
}

// serveExploreBreakdown answers W1 (period table) with a per-bucket
// dimension split (W2); ?repo=X narrows to filtered detail (W3).
// Empty evidence yields the core's explainable empty result: 200 with
// zero buckets plus coverage caveats, never a zero reading as no usage.
func serveExploreBreakdown(cache *exploreSnapshotCache, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		res, at := cache.getWithTime()
		f, scope, err := parseExploreFilter(r, tagsPath, at)
		if err != nil {
			writeExploreError(w, err)
			return
		}
		b, err := derive.BuildBreakdown(res, f)
		if err != nil {
			writeExploreError(w, err)
			return
		}
		w.Header().Set("X-Snapshot-At", at.UTC().Format(time.RFC3339Nano))
		_ = json.NewEncoder(w).Encode(exploreEnvelope(r, f, scope, res, at, b.Units, b, breakdownCLI(f)))
	}
}

// serveExploreInsights answers W4: the five caveated analyses. Insights
// text clients read the same core via `tokenbadger insights`.
func serveExploreInsights(cache *exploreSnapshotCache, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		res, at := cache.getWithTime()
		f, scope, err := parseExploreFilter(r, tagsPath, at)
		if err != nil {
			writeExploreError(w, err)
			return
		}
		in, err := derive.BuildInsights(res, f)
		if err != nil {
			writeExploreError(w, err)
			return
		}
		w.Header().Set("X-Snapshot-At", at.UTC().Format(time.RFC3339Nano))
		_ = json.NewEncoder(w).Encode(exploreEnvelope(r, f, scope, res, at, in.Units, in, breakdownCLI(f)))
	}
}

// registerExploreRoutes wires the Explore API onto mux (call from
// NewWebHandler; buckets/detail are aliases so the §5 table names and
// CLI-parity names resolve to one handler) and returns the shared
// snapshot cache so the server can warm it in the background. One scan
// serves the breakdown+insights pair, backed by a private cache dir
// under the server's durable dir.
// newExploreSnapshotCache builds the one evidence snapshot cache shared
// by the Explore and Performance routes: both serve the same local.Result,
// so a single background scan warms both instead of two identical
// multi-minute scans competing on every first viewer and TTL tick. It is
// also where the warm-up knobs are read: the cache keeps its own copies
// (initialDelay, ttl) so nothing it runs later reads the package vars. This
// is the only supported constructor; production code must come through it
// rather than building a literal, which would leave the knobs at the zero
// value (scan now, instantly stale) instead of the runtime defaults.
func newExploreSnapshotCache(durableDir string) *exploreSnapshotCache {
	cacheDir := ""
	if durableDir != "" {
		cacheDir = filepath.Join(durableDir, "accounting-cache")
	}
	return &exploreSnapshotCache{
		dir:          cacheDir,
		initialDelay: backgroundRefreshInitialDelay,
		ttl:          exploreSnapshotTTL,
	}
}

func registerExploreRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath string) {
	mux.HandleFunc("/api/v1/explore/breakdown", serveExploreBreakdown(cache, tagsPath))
	mux.HandleFunc("/api/v1/explore/buckets", serveExploreBreakdown(cache, tagsPath))
	mux.HandleFunc("/api/v1/explore/detail", serveExploreBreakdown(cache, tagsPath))
	mux.HandleFunc("/api/v1/explore/insights", serveExploreInsights(cache, tagsPath))
}
