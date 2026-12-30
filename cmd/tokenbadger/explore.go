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
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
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
// private cache dir (under the XDG cache root; local's own per-file
// fingerprint invalidation applies, exactly as `breakdown --cache-dir` uses
// it). Tests override it with a fixture.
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
	mu      sync.Mutex
	res     local.Result
	at      time.Time
	dir     string
	ok      bool
	started bool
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
	c.mu.Lock()
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	c.started = true
	wake := c.wake
	c.mu.Unlock()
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
			case <-wake:
				refresh()
				if interval > 0 {
					timer.Reset(interval)
				}
			case <-timer.C:
				if interval > 0 {
					timer.Reset(interval)
				}
				if active != nil && !active() {
					c.mu.Lock()
					if c.ok && interval > 0 && time.Since(c.at) >= 2*interval {
						c.res = local.Result{}
						c.ok = false
					}
					c.mu.Unlock()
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
	c.mu.Lock()
	wake := c.wake
	c.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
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
		started := c.started
		if stale && !started && c.wake == nil {
			c.res = local.Result{}
			c.ok = false
		} else {
			c.mu.Unlock()
			if stale {
				c.RefreshNow()
			}
			return res, at
		}
	}
	defer c.mu.Unlock()
	c.res = c.scanEvidence()
	c.at = time.Now()
	c.ok = true
	return c.res, c.at
}

func newExploreSnapshotCache(cacheRoot string) *exploreSnapshotCache {
	cacheDir := ""
	if cacheRoot != "" {
		cacheDir = filepath.Join(cacheRoot, "accounting-cache")
	}
	return &exploreSnapshotCache{
		dir:          cacheDir,
		initialDelay: backgroundRefreshInitialDelay,
		ttl:          exploreSnapshotTTL,
		wake:         make(chan struct{}, 1),
	}
}
