package main

// Explore API tests (S3): handler JSON == core JSON for the same fixture
// and filter (the S2 parity pattern extended to HTTP), golden/contract
// cases for bad params and empty windows, plus the shared-scan assertion.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// exploreFixtureResult is the shared fixture in internal/localfixture; the
// derive, pricing and HTTP tests all price the same rows.
func exploreFixtureResult() local.Result {
	return localfixture.Result()
}

// TestExploreSnapshotStaleWhileRevalidate proves the D3 fix: once a
// snapshot exists, a request past the TTL is served the built snapshot
// immediately (no inline scan on the request path) and instead nudges
// the background warmer via the wake channel. On the live corpus a cold
// scan (194s measured) far exceeds the 120s TTL, so the old
// scan-on-request behaviour pinned Explore on "Loading…" for minutes.
func TestExploreSnapshotStaleWhileRevalidate(t *testing.T) {
	calls := 0
	old := exploreScan
	exploreScan = func(cacheDir string) local.Result {
		calls++
		return exploreFixtureResult()
	}
	t.Cleanup(func() { exploreScan = old })

	cache := &exploreSnapshotCache{wake: make(chan struct{}, 1), ttl: time.Minute}
	first, _ := cache.getWithTime() // cold build: the one inline scan
	if calls != 1 || len(first.Observations) != 4 {
		t.Fatalf("cold build: scans=%d observations=%d; want 1 scan, 4 observations", calls, len(first.Observations))
	}
	// Age the snapshot well past any TTL and confirm the next request
	// neither rescans nor waits, but wakes the warmer exactly once.
	cache.mu.Lock()
	cache.at = time.Now().Add(-time.Hour)
	cache.mu.Unlock()
	second, _ := cache.getWithTime()
	if calls != 1 {
		t.Fatalf("stale request rescanned inline: scans=%d; want 1", calls)
	}
	if len(second.Observations) != 4 {
		t.Fatalf("stale request served %d observations; want the built snapshot (4)", len(second.Observations))
	}
	select {
	case <-cache.wake:
	default:
		t.Fatal("stale request did not nudge the background warmer (wake channel empty)")
	}
}

// TestExploreSnapshotServedDuringBackgroundScan proves the second half
// of the D3 fix: while the warmer's multi-minute rescan is in flight, a
// request still serves the built snapshot instead of blocking on the
// cache mutex for the scan's whole duration.
func TestExploreSnapshotServedDuringBackgroundScan(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	scanFn := func(cacheDir string) local.Result {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return exploreFixtureResult()
	}

	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 10 * time.Millisecond, ttl: time.Minute}
	cache.res = exploreFixtureResult()
	cache.at = time.Now().Add(-time.Hour) // stale: request must revalidate, not block
	cache.ok = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.startBackgroundRefresh(ctx, time.Hour, nil, nil)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("background scan did not start")
	}
	done := make(chan int, 1)
	go func() { res, _ := cache.getWithTime(); done <- len(res.Observations) }()
	select {
	case n := <-done:
		if n != 4 {
			t.Fatalf("served %d observations during in-flight scan; want built snapshot (4)", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request blocked behind the in-flight background scan")
	}
	close(release)
}

// TestExploreSnapshotStaleWhileRevalidateInFlight forces the interleaving
// the two tests above do not: a request arriving WHILE a background
// refresh is blocked in flight. Choreography is channel-driven (no
// sleeps, no natural TTL wait, no real scan): v1 is built, expired by
// TTL injection (TTL=0 keeps v1's build instant intact for the
// X-Snapshot-At provenance check), a stale request nudges the warmer,
// the refresh blocks on a channel, requests during the block must
// return v1 before the block is released, then release installs v2
// and the next request serves it. The code's singleflight guarantee
// asserted here is what it actually provides: scans never run
// concurrently, and concurrent RefreshNow nudges collapse into at
// most one queued wake (buffered chan), so the during-block requests
// produce exactly one follow-up scan, not a herd.
func TestExploreSnapshotStaleWhileRevalidateInFlight(t *testing.T) {
	v1 := exploreFixtureResult()
	v2 := exploreFixtureResult()
	extra := v1.Observations[0]
	extra.IdentityKey = "id-v2-extra"
	extra.Time = time.Date(2026, 10, 12, 1, 0, 0, 0, time.UTC)
	v2.Observations = append(v2.Observations, extra)

	release := make(chan struct{})
	refreshEntered := make(chan int, 4)
	var mu sync.Mutex
	calls, inFlight, maxInFlight := 0, 0, 0
	scanFn := func(cacheDir string) local.Result {
		mu.Lock()
		calls++
		n := calls
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		defer func() { mu.Lock(); inFlight--; mu.Unlock() }()
		if n == 1 {
			return v1
		}
		refreshEntered <- n
		<-release // closed once; later scans pass through
		return v2
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// initialDelay keeps the timer out of this test (wake-driven only);
	// ttl 0 makes every built snapshot instantly stale.
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: time.Hour, ttl: 0}
	cache.startBackgroundRefresh(ctx, time.Hour, nil, nil)

	// Cold build installs v1 (the one inline scan).
	first, v1At := cache.getWithTime()
	if len(first.Observations) != len(v1.Observations) {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("cold build served %d observations; want v1 (%d)", len(first.Observations), len(v1.Observations))
	}

	// Trigger: a stale request serves v1 and nudges the warmer; the
	// refresh then blocks inside the scan.
	trigger, triggerAt := cache.getWithTime()
	if len(trigger.Observations) != len(v1.Observations) || !triggerAt.Equal(v1At) {
		t.Fatalf("stale trigger served (%d obs, at %v); want v1 (%d obs, at %v)", len(trigger.Observations), triggerAt, len(v1.Observations), v1At)
	}
	select {
	case n := <-refreshEntered:
		if n != 2 {
			t.Fatalf("first refresh is scan #%d; want #2", n)
		}
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("stale request did not start a background refresh")
	}

	// During the block: several handler requests must all return v1
	// promptly — asserted by collecting them BEFORE releasing the
	// refresh — with X-Snapshot-At pinned to v1's build instant.
	mux := http.NewServeMux()
	registerProjectRoutes(mux, cache, writeTagFixture(t), func() []pricing.Subscription { return nil })
	type outcome struct {
		code    int
		at      time.Time
		matched int
	}
	done := make(chan outcome, 3)
	for i := 0; i < 3; i++ {
		go func() {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/summary", nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			var env struct {
				AsOf    time.Time `json:"as_of"`
				Matched int       `json:"matched"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				done <- outcome{code: -1}
				return
			}
			done <- outcome{code: rec.Code, at: env.AsOf, matched: env.Matched}
		}()
	}
	wantAt := v1At.UTC()
	for i := 0; i < 3; i++ {
		select {
		case o := <-done:
			if o.code != http.StatusOK || !o.at.Equal(wantAt) || o.matched != len(v1.Observations) {
				t.Fatalf("during-refresh request = (status %d, as_of %v, matched %d); want (200, %v, %d = v1)", o.code, o.at, o.matched, wantAt, len(v1.Observations))
			}
		case <-time.After(3 * time.Second): // deadlock guard only
			t.Fatal("request blocked behind the in-flight refresh (stale serve not prompt)")
		}
	}
	mu.Lock()
	if calls != 2 || maxInFlight != 1 {
		t.Fatalf("during refresh: scans=%d maxConcurrent=%d; want 2 scans, never concurrent", calls, maxInFlight)
	}
	mu.Unlock()

	// Release: the blocked refresh installs v2, then the single queued
	// wake (all during-block nudges collapsed into one) starts exactly
	// one follow-up scan. Its entry proves v2 was already installed:
	// the warmer installs before looping back for the next scan.
	close(release)
	select {
	case n := <-refreshEntered:
		if n != 3 {
			t.Fatalf("follow-up scan is #%d; want exactly #3 (one queued wake, no herd)", n)
		}
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("queued follow-up refresh did not start")
	}
	mu.Lock()
	if calls != 3 || maxInFlight != 1 {
		t.Fatalf("after release: scans=%d maxConcurrent=%d; want 3 scans, never concurrent", calls, maxInFlight)
	}
	mu.Unlock()

	// Next request serves v2 with a newer snapshot instant.
	cache.mu.Lock()
	cache.ttl = time.Hour // v2 is fresh now; no further nudge
	cache.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/summary", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var env struct {
		AsOf    time.Time `json:"as_of"`
		Matched int       `json:"matched"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &env) != nil {
		t.Fatalf("post-refresh request status %d body %s", rec.Code, rec.Body.String())
	}
	if env.Matched != len(v2.Observations) || env.AsOf.Equal(wantAt) {
		t.Fatalf("post-refresh served (matched %d, as_of %v); want v2 (matched %d, newer than %v)", env.Matched, env.AsOf, len(v2.Observations), wantAt)
	}
}

// TestBackgroundRefreshWarmsAndNotifies proves the eager snapshot design:
// the warmer scans without any request, and onChange fires only when the
// observation count actually moves (identical rescans stay silent).
func TestBackgroundRefreshWarmsAndNotifies(t *testing.T) {
	var mu sync.Mutex
	scans := 0
	growth := 1
	scanFn := func(cacheDir string) local.Result {
		mu.Lock()
		defer mu.Unlock()
		scans++
		res := local.Result{}
		for i := 0; i < growth; i++ {
			res.Observations = append(res.Observations, local.Observation{})
		}
		return res
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 10 * time.Millisecond}
	var cmu sync.Mutex
	changes := 0
	cache.startBackgroundRefresh(ctx, 40*time.Millisecond, nil, func(oldUnits, newUnits int) {
		cmu.Lock()
		changes++
		cmu.Unlock()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := scans
		mu.Unlock()
		cache.mu.Lock()
		ok := cache.ok
		cache.mu.Unlock()
		if ok && n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("warmer did not scan: scans=%d ok=%v", n, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Grow the evidence: the next refresh must notify exactly for growth.
	cmu.Lock()
	base := changes
	cmu.Unlock()
	mu.Lock()
	growth = 3
	mu.Unlock()
	deadline = time.Now().Add(5 * time.Second)
	for {
		cmu.Lock()
		c := changes
		cmu.Unlock()
		if c > base {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("warmer did not notify on evidence growth")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Steady state: identical rescans stay silent.
	time.Sleep(200 * time.Millisecond)
	cmu.Lock()
	final := changes
	cmu.Unlock()
	if final != base+1 {
		t.Fatalf("want exactly 1 growth notification, got %d total", final)
	}
}

// TestBackgroundRefreshIdleSkipsAndWakes proves the CPU bargain: with no
// viewers the warmer performs zero scans, and RefreshNow wakes exactly one
// out-of-band scan on first viewer arrival.
func TestBackgroundRefreshIdleSkipsAndWakes(t *testing.T) {
	var mu sync.Mutex
	scans := 0
	scanFn := func(cacheDir string) local.Result {
		mu.Lock()
		defer mu.Unlock()
		scans++
		return local.Result{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 10 * time.Millisecond}
	cache.startBackgroundRefresh(ctx, 40*time.Millisecond, func() bool { return false }, nil)
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	if scans != 0 {
		mu.Unlock()
		t.Fatalf("idle warmer scanned %d times; want 0", scans)
	}
	mu.Unlock()
	// RefreshNow on an idle cache still wakes one scan (first viewer).
	cache.RefreshNow()
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := scans
		mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RefreshNow did not trigger a scan")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// onChange=nil must not panic (covered above); cache is warm now.
	cache.mu.Lock()
	ok := cache.ok
	cache.mu.Unlock()
	if !ok {
		t.Fatal("cache not warm after RefreshNow scan")
	}
}

// TestBackgroundRefreshCapturesScanAtStart proves the warmer's scanner is
// resolved once, before its goroutine starts: a nil c.scan means the
// package-level exploreScan, and repointing that global later (a later
// test's fixture, a caller's override) must not reach a warmer that
// outlived its owner. Both handshakes are channels, so a late read shows up
// as a missing scan, never as a slow one.
func TestBackgroundRefreshCapturesScanAtStart(t *testing.T) {
	old := exploreScan
	t.Cleanup(func() { exploreScan = old })
	fixture := exploreFixtureResult()
	scanned := make(chan struct{}, 4)
	exploreScan = func(cacheDir string) local.Result {
		select {
		case scanned <- struct{}{}:
		default:
		}
		return fixture
	}

	// initialDelay 0: the captured scanner runs without waiting for a wake.
	cache := &exploreSnapshotCache{initialDelay: 0, ttl: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.startBackgroundRefresh(ctx, time.Hour, nil, nil)
	select {
	case <-scanned:
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("warmer never scanned with the scanner captured at start")
	}

	// Repoint the global while the warmer runs, then force one rescan.
	repointed := make(chan struct{}, 4)
	exploreScan = func(cacheDir string) local.Result {
		select {
		case repointed <- struct{}{}:
		default:
		}
		return local.Result{}
	}
	cache.RefreshNow()
	select {
	case <-scanned: // the captured scanner again
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("woken warmer did not scan: it read exploreScan after starting instead of the scanner captured at start")
	}
	select {
	case <-repointed:
		t.Fatal("woken warmer called the repointed exploreScan instead of its captured scanner")
	default:
	}
}

// TestExploreSnapshotWarmUpKnobsArePerCache pins the isolation the per-cache
// warm-up knobs exist for. A warmer can outlive whoever started it, so the
// first-scan delay and the staleness bound must be the cache's own copies,
// read before its goroutine starts, never package vars read later: a warmer
// that outlived its test would otherwise act on a later test's values. Both
// handshakes are channels, and the package vars hold a later test's values
// (an hour), so a late read shows up as a missing scan, never as a slow one.
func TestExploreSnapshotWarmUpKnobsArePerCache(t *testing.T) {
	fixture := exploreFixtureResult()
	want := len(fixture.Observations)
	scanned := make(chan struct{}, 4)
	installed := make(chan struct{}, 4)
	scanFn := func(cacheDir string) local.Result {
		select {
		case scanned <- struct{}{}:
		default:
		}
		return fixture
	}
	onChange := func(oldUnits, newUnits int) {
		select {
		case installed <- struct{}{}:
		default:
		}
	}
	oldDelay := backgroundRefreshInitialDelay
	oldTTL := exploreSnapshotTTL
	backgroundRefreshInitialDelay = time.Hour // a later test's value: no first scan
	exploreSnapshotTTL = 0                    // this test's starting value
	t.Cleanup(func() {
		backgroundRefreshInitialDelay = oldDelay
		exploreSnapshotTTL = oldTTL
	})

	// initialDelay 0: the warmer must scan at once although the package var
	// says an hour. ttl 0: every built snapshot is instantly stale.
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 0, ttl: 0}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.startBackgroundRefresh(ctx, time.Hour, nil, onChange)

	// Repoint the global while the warmer runs, as a later test would.
	exploreSnapshotTTL = time.Hour

	select {
	case <-installed:
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("warmer never installed a snapshot: it read backgroundRefreshInitialDelay after starting instead of the cache's captured delay")
	}

	// Staleness is the cache's too: a minute-old snapshot is stale for the
	// cache (ttl 0) and fresh for the global (an hour), so reading the
	// global shows up as a missing wake, hence a missing second scan.
	select {
	case <-scanned:
	default:
		t.Fatal("warmer did not record its first scan")
	}
	cache.mu.Lock()
	cache.at = time.Now().Add(-time.Minute)
	aged := cache.at
	cache.mu.Unlock()
	res, at := cache.getWithTime()
	if !at.Equal(aged) || len(res.Observations) != want {
		t.Fatalf("stale request served (%d observations, at %v); want the built snapshot (%d, %v)", len(res.Observations), at, want, aged)
	}
	select {
	case <-scanned:
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("stale request did not wake the warmer: the staleness check read exploreSnapshotTTL (an hour) instead of the cache's captured ttl")
	}
}

func TestNewExploreSnapshotCacheUsesCacheTier(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache-root")
	c := newExploreSnapshotCache(cacheRoot)
	want := filepath.Join(cacheRoot, "accounting-cache")
	if c.dir != want {
		t.Fatalf("newExploreSnapshotCache(%q).dir = %q, want %q", cacheRoot, c.dir, want)
	}
	if empty := newExploreSnapshotCache(""); empty.dir != "" {
		t.Fatalf("newExploreSnapshotCache(\"\").dir = %q, want empty", empty.dir)
	}
}

func TestExploreScanEnforcesAccountingCacheDefaultAgeCap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.SessionRootsEnv, home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))

	cacheRoot := t.TempDir()
	c := newExploreSnapshotCache(cacheRoot)
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}

	expired := filepath.Join(c.dir, "expired-session.json")
	fresh := filepath.Join(c.dir, "fresh-session.json")
	for _, p := range []string{expired, fresh} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	expiredAt := time.Now().Add(-local.DefaultAccountingCacheMaxAge - time.Hour)
	if err := os.Chtimes(expired, expiredAt, expiredAt); err != nil {
		t.Fatal(err)
	}

	_ = c.scanEvidence()

	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expected expired accounting-cache entry to be evicted, err=%v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("expected fresh accounting-cache entry to survive, err=%v", err)
	}
}

func TestBackgroundRefreshEvictsIdleSnapshot(t *testing.T) {
	scans := 0
	scanFn := func(cacheDir string) local.Result {
		scans++
		return exploreFixtureResult()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cache := &exploreSnapshotCache{
		scan:         scanFn,
		initialDelay: 10 * time.Millisecond,
		ttl:          time.Hour,
		res:          exploreFixtureResult(),
		at:           time.Now().Add(-time.Hour),
		ok:           true,
	}
	cache.startBackgroundRefresh(ctx, 20*time.Millisecond, func() bool { return false }, nil)

	deadline := time.Now().Add(2 * time.Second)
	for {
		cache.mu.Lock()
		ok := cache.ok
		n := len(cache.res.Observations)
		cache.mu.Unlock()
		if !ok && n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idle snapshot was not evicted (ok=%v, obs=%d)", ok, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if scans != 0 {
		t.Fatalf("idle eviction triggered %d scans, want 0", scans)
	}
}

func TestExploreSnapshotCacheNonPositiveIntervalAndConcurrentRefresh(t *testing.T) {
	var scans atomic.Int32
	cache := newExploreSnapshotCache(t.TempDir())
	cache.initialDelay = time.Millisecond
	cache.ttl = time.Hour
	cache.scan = func(string) local.Result {
		scans.Add(1)
		return exploreFixtureResult()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Must not panic or tight-loop when interval <= 0, and must not race with RefreshNow.
	cache.startBackgroundRefresh(ctx, 0, nil, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cache.RefreshNow()
			_, _ = cache.getWithTime()
		}()
	}
	wg.Wait()
	time.Sleep(10 * time.Millisecond)
	before := scans.Load()
	time.Sleep(30 * time.Millisecond)
	cancel()

	if delta := scans.Load() - before; delta > 1 {
		t.Fatalf("interval=0 triggered %d scans in 30ms after settle (tight loop)", delta)
	}
}
