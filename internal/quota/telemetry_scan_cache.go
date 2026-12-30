package quota

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// Telemetry scan cache.
//
// The Edges API (plan health + per-plan window series) and doctor both derive
// their answer from quota_telemetry.jsonl, which is append-only and grows
// without bound (~144MB/day live). Scanning it whole on every request cost
// ~1.4s (health) / ~2.0s (window series) on the live 185MB log. This cache
// keeps a derived per-canonical-plan row summary and, on each read, only reads
// the bytes appended since the last scan; both read shapes share it so one
// scan serves the request.
//
// Invalidation rule: for an append-only source a cached summary is reused only
// while the file keeps the same device+inode, has not shrunk below the cached
// byte offset, and -- when the size is unchanged -- still carries the mtime the
// summary covered; every read first consumes all bytes appended past that
// offset, so a rotation, truncation, shrink, or same-size in-place rewrite
// triggers a full rescan. A same-inode rewrite that changes the size yet still
// lands a newline exactly at the cached offset is NOT detected (see
// summaryLocked); the live telemetry log is append-only, so that case does not
// arise in practice and is not worth hashing the cached prefix to catch.
//
// The summary is derived data only (the plan id, instant, sentinel text, and
// headline/window percents); raw_payload is never retained. It may be
// persisted to a private (0700) cache directory so a fresh process skips the
// cold scan too; an unwritable cache dir degrades to an in-memory-only scan
// with identical results.

const (
	// telemetryCacheVersion is the on-disk snapshot schema version. v2 added the
	// source mtime the snapshot covered so a same-size in-place rewrite is
	// detected on reload; v3 adds the row's window-identity fields (resets_at,
	// the monetary readings, the headline label) so the read side can apply
	// IsQuotaReading exactly as ingest does; v4 adds each window entry's own
	// resets_at so per-window series can key window instances (a malformed
	// per-window instant is dropped while the window is kept, exactly like the
	// row-level legacy-numeric rule); v5 stores O(plans) latest/last_success
	// maps and bounds per-plan series history. Any other version is ignored and
	// the source rescanned rather than read through a narrower row shape.
	telemetryCacheVersion = 6
	// telemetryCompactThreshold bounds per-plan row retention in memory and on
	// disk so an append-only telemetry log cannot grow the cache unboundedly.
	// When a plan reaches telemetryCompactThreshold rows, older rows beyond
	// telemetryKeepRecentRows are stride-compacted to MaxWindowSeriesPoints.
	telemetryCompactThreshold   = 8192
	telemetryKeepRecentRows     = 2048
	telemetryPersistBaseBackoff = 30 * time.Second
	telemetryPersistMaxBackoff  = 5 * time.Minute
	// telemetryCacheDirName is the private cache subdirectory under the
	// resolved XDG cache directory.
	telemetryCacheDirName = "quota-cache"
	// telemetryCachePersistMinDelta bounds how much source growth accumulates
	// before the on-disk snapshot is rewritten, so a growing log does not force
	// an O(summary) disk write on every 30s poll. A lagging snapshot stays
	// correct: on reload the missing bytes are read incrementally. On the live
	// log the snapshot (about 11.4MiB) costs about 0.11-0.20s to rewrite; see
	// docs/qa/telemetry-snapshot-reload-cost.md for the measured numbers.
	telemetryCachePersistMinDelta = 1 << 20
	// telemetryTempPrefix is the CreateTemp prefix atomicWriteCacheFile uses.
	// The leading dot keeps a torn temp file out of the snapshot namespace
	// (snapshots end in -telemetry-summary.json, never start with a dot), so the
	// startup sweep can recognize orphans by prefix alone.
	telemetryTempPrefix = ".telemetry-summary-"
	// telemetryTempSweepAge bounds how old a persist temp file must be before
	// the startup sweep removes it. A temp file lives only for one
	// marshal+write+rename -- well under a second even for the 11.5MB live
	// snapshot -- so a file this old cannot be an in-flight write by a live
	// process. The repo has no pid/lock convention for cache temp files to key
	// off instead (all its atomic writers use a random-suffixed CreateTemp plus
	// a defer os.Remove, which SIGKILL skips).
	telemetryTempSweepAge = time.Hour

	// Default quota-cache eviction caps: bounded size, age, and keep-N
	// snapshots so rotated or abandoned telemetry logs cannot grow disk usage
	// without bound.
	defaultQuotaCacheMaxBytes int64 = 256 << 20
	defaultQuotaCacheMaxAge         = 30 * 24 * time.Hour
	defaultQuotaCacheKeepN          = 32
	telemetrySnapshotSuffix         = "-telemetry-summary.json"
	telemetryTouchInterval          = 24 * time.Hour
)

// telemetryWarmInterval is how often the web tier's background warmer re-reads
// the telemetry log to fold in appends and re-persist the snapshot. It is a var
// so tests can shrink it, mirroring exploreSnapshotTTL.
var telemetryWarmInterval = 5 * time.Minute

// telemetryRow is the derived slice of one telemetry row the summary keeps.
// Plan is the pre-normalization id so a same-instant alias collision still
// resolves via preferPlanID. The identity fields are the ones HasWindowIdentity
// tests for presence: without them the read side could not tell a bare percent
// (no-reading on ingest) from a windowed reading.
type telemetryRow struct {
	Plan          string            `json:"plan"`
	Timestamp     time.Time         `json:"timestamp"`
	UsedPercent   float64           `json:"used_percent"`
	WindowMinutes int               `json:"window_minutes,omitempty"`
	RawText       string            `json:"raw_text,omitempty"`
	Windows       []telemetryWindow `json:"windows,omitempty"`
	ResetsAt      *time.Time        `json:"resets_at,omitempty"`
	BalanceUSD    *float64          `json:"balance_usd,omitempty"`
	UsedUSD       *float64          `json:"cost_usd,omitempty"`
	LimitUSD      *float64          `json:"limit_usd,omitempty"`
	// HeadlineWindowLabel is the reported window name, one of the identity
	// signals HasWindowIdentity accepts.
	HeadlineWindowLabel string `json:"headline_window_label,omitempty"`
	HeadlineWindowGroup string `json:"headline_window_group,omitempty"`
}

// telemetryScanRow decodes one telemetry line into the derived row. resets_at
// and the three monetary fields are read as raw JSON so a legacy numeric
// instant (which a full QuotaSnapshot decode rejects, and which no current
// writer emits) or a malformed amount leaves that one field unknown instead of
// dropping the whole row; the row is still admitted for recency, for its
// percent and timestamp, and for its other identity signals.
type tolerantTime struct {
	val *time.Time
}

func (t *tolerantTime) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || bytes.Equal(data, []byte("null")) || data[0] != '"' {
		t.val = nil
		return nil
	}
	var at time.Time
	if json.Unmarshal(data, &at) == nil {
		t.val = &at
	} else {
		t.val = nil
	}
	return nil
}

type tolerantFloat struct {
	val *float64
}

func (f *tolerantFloat) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		f.val = nil
		return nil
	}
	var v float64
	if json.Unmarshal(data, &v) == nil {
		f.val = &v
	} else {
		f.val = nil
	}
	return nil
}

type telemetryScanRow struct {
	Plan                string            `json:"plan"`
	Timestamp           time.Time         `json:"timestamp"`
	UsedPercent         float64           `json:"used_percent"`
	WindowMinutes       int               `json:"window_minutes"`
	RawText             string            `json:"raw_text"`
	Windows             []telemetryWindow `json:"windows"`
	ResetsAt            tolerantTime      `json:"resets_at"`
	BalanceUSD          tolerantFloat     `json:"balance_usd"`
	UsedUSD             tolerantFloat     `json:"cost_usd"`
	LimitUSD            tolerantFloat     `json:"limit_usd"`
	HeadlineWindowLabel string            `json:"headline_window_label"`
	HeadlineWindowGroup string            `json:"headline_window_group"`
}

// row converts a decoded line into the summary row, keeping resets_at only
// when it is a valid instant and each amount only when it is a number.
func (s telemetryScanRow) row() telemetryRow {
	return telemetryRow{
		Plan:                s.Plan,
		Timestamp:           s.Timestamp,
		UsedPercent:         s.UsedPercent,
		WindowMinutes:       s.WindowMinutes,
		RawText:             s.RawText,
		Windows:             s.Windows,
		ResetsAt:            s.ResetsAt.val,
		BalanceUSD:          s.BalanceUSD.val,
		UsedUSD:             s.UsedUSD.val,
		LimitUSD:            s.LimitUSD.val,
		HeadlineWindowLabel: s.HeadlineWindowLabel,
		HeadlineWindowGroup: s.HeadlineWindowGroup,
	}
}

// snapshot rebuilds the QuotaSnapshot slice IsQuotaReading and the latest-row
// reader need. Windows keep only the fields the summary retains; identity is
// presence, so that is enough.
func (r telemetryRow) snapshot() *QuotaSnapshot {
	s := &QuotaSnapshot{
		Plan:                r.Plan,
		Timestamp:           r.Timestamp,
		UsedPercent:         r.UsedPercent,
		WindowMinutes:       r.WindowMinutes,
		ResetsAt:            r.ResetsAt,
		BalanceUSD:          r.BalanceUSD,
		UsedUSD:             r.UsedUSD,
		LimitUSD:            r.LimitUSD,
		HeadlineWindowLabel: r.HeadlineWindowLabel,
		HeadlineWindowGroup: r.HeadlineWindowGroup,
		RawText:             r.RawText,
	}
	if len(r.Windows) > 0 {
		s.Windows = make([]QuotaWindow, len(r.Windows))
		for i, w := range r.Windows {
			s.Windows[i] = QuotaWindow{Group: w.Group, Label: w.Label, UsedPercent: w.UsedPercent, WindowMinutes: w.WindowMinutes, NoPercent: w.NoPercent, Disabled: w.Disabled, ResetsAt: w.ResetsAt}
		}
	}
	return s
}

// telemetryWindow keeps only the window fields the series builder reads, so a
// malformed resets_at on an otherwise usable row cannot drop it.
type telemetryWindow struct {
	Group         string     `json:"group,omitempty"`
	Label         string     `json:"label,omitempty"`
	UsedPercent   float64    `json:"used_percent"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	// NoPercent mirrors QuotaWindow.NoPercent so the read side applies
	// IsQuotaReading exactly as ingest does. Absent on pre-flag rows,
	// which decode as percent-known and keep their classification.
	NoPercent bool `json:"no_percent,omitempty"`
	Disabled  bool `json:"disabled,omitempty"`
}

// UnmarshalJSON decodes one windows[] entry tolerantly: a malformed
// per-window resets_at (including the legacy numeric shape a full
// QuotaSnapshot decode rejects) drops only that instant while the window's
// label, percent, and span are kept, mirroring the row-level
// legacy-numeric rule. Rows that carry no per-window instant decode with a
// nil ResetsAt and keep their pre-v4 classification.
func (w *telemetryWindow) UnmarshalJSON(data []byte) error {
	// The instant decodes via tolerantTime so a non-string resets_at cannot
	// fail the entry: only a valid instant is kept.
	var aux struct {
		Group         string       `json:"group"`
		Label         string       `json:"label"`
		UsedPercent   float64      `json:"used_percent"`
		WindowMinutes int          `json:"window_minutes"`
		NoPercent     bool         `json:"no_percent"`
		Disabled      bool         `json:"disabled"`
		ResetsAt      tolerantTime `json:"resets_at"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*w = telemetryWindow{
		Group:         aux.Group,
		Label:         aux.Label,
		UsedPercent:   aux.UsedPercent,
		WindowMinutes: aux.WindowMinutes,
		NoPercent:     aux.NoPercent,
		Disabled:      aux.Disabled,
		ResetsAt:      aux.ResetsAt.val,
	}
	return nil
}

// telemetrySummary is the in-memory derived view of one telemetry file.
type telemetrySummary struct {
	dev, ino uint64
	mtime    int64
	// offset is the byte offset just past the last fully-read line; only
	// complete (newline-terminated) lines are ever consumed.
	offset      int64
	plans       map[string][]telemetryRow
	latest      map[string]telemetryRow
	lastSuccess map[string]time.Time
	// persistedOffset is the source offset the on-disk snapshot covers, with
	// havePersisted telling whether one exists.
	persistedOffset int64
	havePersisted   bool
}

// telemetrySummaryDisk is the on-disk snapshot format. Derived data only.
type telemetrySummaryDisk struct {
	Version     int                       `json:"version"`
	Path        string                    `json:"path"`
	Dev         uint64                    `json:"dev"`
	Ino         uint64                    `json:"ino"`
	Mtime       int64                     `json:"mtime"`
	Offset      int64                     `json:"offset"`
	Plans       map[string][]telemetryRow `json:"plans"`
	Latest      map[string]telemetryRow   `json:"latest,omitempty"`
	LastSuccess map[string]time.Time      `json:"last_success,omitempty"`
}

// TelemetryScanCache holds derived telemetry summaries keyed by source path.
// Its mutex doubles as singleflight: concurrent readers of a cold/invalidated
// file block on the one in-flight scan instead of each rescanning.
type TelemetryScanCache struct {
	mu       sync.Mutex
	cacheDir string
	enabled  bool
	limits   TelemetryCacheLimits
	entries  map[string]*telemetrySummary
	// scanCount records how many file scans this cache has run. It is
	// unexported instrumentation for the "one scan serves a request" contract
	// (tests assert that two path spellings do not each rescan); it does not
	// affect behavior.
	scanCount int
	// backgroundPersist is set once a background warmer owns this cache: request
	// reads then advance the in-memory summary but do not persist, so the
	// periodic snapshot rewrite runs in the warmer goroutine rather than inside
	// a request. The flag only keeps the rewrite off the request's own work; a
	// request can still WAIT on mu while that rewrite (or a warm) holds it (see
	// startBackgroundWarm). Guarded by mu.
	backgroundPersist   bool
	persistBackoffUntil time.Time
	persistFailures     int
}

// TelemetryCacheLimits bounds disk growth in quota-cache. Zero or negative
// fields fall back to the package defaults.
type TelemetryCacheLimits struct {
	MaxBytes int64
	MaxAge   time.Duration
	KeepN    int
}

func resolveQuotaCacheLimits(l TelemetryCacheLimits) TelemetryCacheLimits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = defaultQuotaCacheMaxBytes
	}
	if l.MaxAge <= 0 {
		l.MaxAge = defaultQuotaCacheMaxAge
	}
	if l.KeepN <= 0 {
		l.KeepN = defaultQuotaCacheKeepN
	}
	return l
}

// NewTelemetryScanCache builds a cache persisting snapshots into cacheDir when
// that directory can be created and held at mode 0700; an empty or unwritable
// cacheDir yields a correct in-memory-only cache.
func NewTelemetryScanCache(cacheDir string) *TelemetryScanCache {
	return NewTelemetryScanCacheWithLimits(cacheDir, TelemetryCacheLimits{})
}

// NewTelemetryScanCacheWithLimits builds a cache with explicit eviction caps;
// zero or negative fields fall back to package defaults.
func NewTelemetryScanCacheWithLimits(cacheDir string, limits TelemetryCacheLimits) *TelemetryScanCache {
	return &TelemetryScanCache{
		cacheDir: cacheDir,
		enabled:  ensurePrivateCacheDir(cacheDir),
		limits:   resolveQuotaCacheLimits(limits),
		entries:  map[string]*telemetrySummary{},
	}
}

var (
	defaultTelemetryCacheOnce sync.Once
	defaultTelemetryCacheVal  *TelemetryScanCache
)

// resolveCacheDir returns TokenBadger's cache root (XDG_CACHE_HOME/tokenbadger
// or TOKENBADGER_CACHE_DIR).
func resolveCacheDir() string {
	dir, _ := config.ResolveCacheDir("")
	return dir
}

// defaultTelemetryScanCache returns the process-wide cache used by the
// package-level read functions, rooted at a private dir under the resolved
// cache directory.
func defaultTelemetryScanCache() *TelemetryScanCache {
	defaultTelemetryCacheOnce.Do(func() {
		defaultTelemetryCacheVal = NewTelemetryScanCache(filepath.Join(resolveCacheDir(), telemetryCacheDirName))
	})
	return defaultTelemetryCacheVal
}

// StartBackgroundTelemetryWarm warms and re-warms the shared telemetry scan
// cache for telemetryPath in the background: an Edges/doctor read after a
// web-tier restart normally hits the summary the warmer already built instead
// of paying the ~1.4s cold scan (plus ~120ms snapshot persist) itself, and the
// periodic snapshot re-persist runs in the warmer goroutine, not inside a
// request. This moves the work off the TRIGGERING request, not off the request
// path: the scan and the persist run under c.mu, so a request that arrives
// while a warm or re-persist is in flight singleflights behind that mutex and
// waits for it (it still gets the complete summary, never a partial one). Only
// the ticker/lifecycle shape mirrors
// (*exploreSnapshotCache).startBackgroundRefresh -- started by the long-running
// web tier, scans with no request in front of it, and a failed warm is not
// fatal because the request path recomputes the same complete summary itself.
// Explore scans WITHOUT its lock (explore.go startBackgroundRefresh), so do not
// read the mirror as lock-free scanning here. Call once per process (the cache
// is process-wide).
func StartBackgroundTelemetryWarm(ctx context.Context, telemetryPath string) {
	defaultTelemetryScanCache().startBackgroundWarm(ctx, telemetryPath, telemetryWarmInterval)
}

// startBackgroundWarm starts the goroutine behind StartBackgroundTelemetryWarm.
// It sweeps orphan persist temp files left by an interrupted write, warms
// immediately so the cache is hot before the first request, then re-warms every
// interval until ctx is done.
func (c *TelemetryScanCache) startBackgroundWarm(ctx context.Context, telemetryPath string, interval time.Duration) {
	if c == nil || telemetryPath == "" {
		return
	}
	if interval <= 0 {
		interval = telemetryWarmInterval
	}
	c.prune(time.Now())
	c.mu.Lock()
	c.backgroundPersist = true
	c.mu.Unlock()
	go func() {
		// The warm call (scan and persist) holds c.mu (singleflight), exactly
		// like a cold request scan: a request that races it blocks on the one
		// in-flight warm and then serves the complete summary, never a partial
		// one. That block is why the warm is off the triggering request, not off
		// the request path.
		_ = c.Warm(telemetryPath)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = c.Warm(telemetryPath)
			}
		}
	}()
}

// Warm folds every byte appended since the cached offset into the summary and
// (re)persists the snapshot when it has fallen at least
// telemetryCachePersistMinDelta behind, so the warmer can run that scan/persist
// ahead of requests instead of on the read that would trigger it. It returns
// the scan error, if any; a failed warm leaves the cache as it was and the
// request path recomputes the same summary. Warm holds the cache mutex for its
// whole duration, so a concurrent request does not scan alongside it: it blocks
// on the mutex until the in-flight warm (including its persist) finishes, then
// is served the complete summary, never a partial result.
func (c *TelemetryScanCache) Warm(telemetryPath string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	path := filepath.Clean(telemetryPath)
	if _, _, err := c.summaryLocked(path); err != nil {
		return err
	}
	if e := c.entries[path]; e != nil {
		c.persistLocked(path, e)
	}
	return nil
}

// sweepOrphanTempFiles removes persist temp files left behind by an interrupted
// atomicWriteCacheFile (its defer os.Remove does not run on SIGKILL). Only
// files older than telemetryTempSweepAge are removed, so a temp file a live
// writer is mid-flight on is never deleted. Returns the count removed; a
// missing or unreadable cache dir sweeps nothing.
func (c *TelemetryScanCache) sweepOrphanTempFiles(now time.Time) int {
	if c.cacheDir == "" {
		return 0
	}
	ents, err := os.ReadDir(c.cacheDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, ent := range ents {
		if ent.IsDir() || !strings.HasPrefix(ent.Name(), telemetryTempPrefix) {
			continue
		}
		info, err := ent.Info()
		if err != nil || now.Sub(info.ModTime()) < telemetryTempSweepAge {
			continue
		}
		if os.Remove(filepath.Join(c.cacheDir, ent.Name())) == nil {
			removed++
		}
	}
	return removed
}

// EnforceQuotaCacheLimits sweeps stale orphan temp files and enforces age,
// keep-N, and total-byte caps on a quota-cache directory.
func EnforceQuotaCacheLimits(dir string, limits TelemetryCacheLimits) int {
	if dir == "" {
		return 0
	}
	c := &TelemetryScanCache{
		cacheDir: dir,
		limits:   resolveQuotaCacheLimits(limits),
	}
	return c.pruneCacheLocked(time.Now())
}

func (c *TelemetryScanCache) prune(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pruneCacheLocked(now)
}

// pruneCacheLocked sweeps stale orphan temp files and enforces age, keep-N,
// and total-byte caps on quota-cache snapshot files (oldest-mtime first).
// Caller holds c.mu.
func (c *TelemetryScanCache) pruneCacheLocked(now time.Time) int {
	if c.cacheDir == "" {
		return 0
	}
	c.sweepOrphanTempFiles(now)
	limits := resolveQuotaCacheLimits(c.limits)
	ents, err := os.ReadDir(c.cacheDir)
	if err != nil {
		return 0
	}
	type snapEntry struct {
		name    string
		size    int64
		modTime time.Time
	}
	var kept []snapEntry
	removed := 0
	for _, ent := range ents {
		if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, telemetrySnapshotSuffix) {
			continue
		}
		info, err := ent.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if limits.MaxAge > 0 && now.Sub(info.ModTime()) > limits.MaxAge {
			if os.Remove(filepath.Join(c.cacheDir, name)) == nil {
				removed++
			}
			continue
		}
		kept = append(kept, snapEntry{
			name:    name,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	sort.Slice(kept, func(i, j int) bool {
		if !kept[i].modTime.Equal(kept[j].modTime) {
			return kept[i].modTime.After(kept[j].modTime)
		}
		return kept[i].name < kept[j].name
	})
	if limits.KeepN > 0 && len(kept) > limits.KeepN {
		for _, e := range kept[limits.KeepN:] {
			if os.Remove(filepath.Join(c.cacheDir, e.name)) == nil {
				removed++
			}
		}
		kept = kept[:limits.KeepN]
	}
	var totalBytes int64
	for _, e := range kept {
		totalBytes += e.size
	}
	for limits.MaxBytes > 0 && totalBytes > limits.MaxBytes && len(kept) > 0 {
		last := kept[len(kept)-1]
		kept = kept[:len(kept)-1]
		totalBytes -= last.size
		if os.Remove(filepath.Join(c.cacheDir, last.name)) == nil {
			removed++
		}
	}
	return removed
}

// diskEnabled reports whether snapshots can be persisted.
func (c *TelemetryScanCache) diskEnabled() bool { return c.enabled }

// ensurePrivateCacheDir mirrors internal/local's privateCache contract: create
// the dir (0700) and require it to be a real directory at exactly 0700.
func ensurePrivateCacheDir(dir string) bool {
	if dir == "" {
		return false
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return st.Mode().Perm() == 0o700
}

// LastSuccessfulReadings returns the newest real reading instant per
// canonical plan from the cached summary (see IsQuotaReading).
func (c *TelemetryScanCache) LastSuccessfulReadings(telemetryPath string) (map[string]time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sum, _, err := c.summaryLocked(telemetryPath)
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(sum.lastSuccess))
	for plan, at := range sum.lastSuccess {
		out[plan] = at
	}
	return out, nil
}

// LatestRows returns the newest telemetry row per plan id from the shared scan,
// sentinel rows included: it answers when each plan was last HEARD FROM, which
// is data recency, not reading success. A plan with no row in the file is
// absent from the map (recency unknown), never zero-valued and never
// back-filled from another source. Rows keep only the fields recency, the
// reading predicate, and the series builder read; raw_payload is not retained.
func (c *TelemetryScanCache) LatestRows(telemetryPath string) (map[string]*QuotaSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sum, _, err := c.summaryLocked(telemetryPath)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*QuotaSnapshot, len(sum.latest))
	for plan, row := range sum.latest {
		if row.Timestamp.IsZero() {
			continue
		}
		snap := row.snapshot()
		snap.Plan = plan
		out[plan] = snap
	}
	return out, nil
}

// WindowSeriesForPlan returns the cached per-window percent series for plan.
func (c *TelemetryScanCache) WindowSeriesForPlan(telemetryPath, plan string, since time.Time, maxPoints int) ([]PlanWindowSeries, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sum, exists, err := c.summaryLocked(telemetryPath)
	if err != nil {
		return nil, err
	}
	if !exists {
		// A missing log yields no series (pending first poll), as before.
		return nil, nil
	}
	return windowSeriesFromPlans(sum.plans, plan, since, maxPoints), nil
}

// summaryLocked returns a summary covering the whole current file, scanning
// only the bytes appended since the last call; exists is false when the source
// file is absent. Caller holds c.mu.
func (c *TelemetryScanCache) summaryLocked(path string) (*telemetrySummary, bool, error) {
	// Canonicalize before anything else: the live callers spell the same file
	// differently (PlanHealthForDir joins durableDir + "/quota_telemetry.jsonl",
	// TelemetryLogPath uses filepath.Join), and a durableDir with a trailing
	// slash or redundant separator would otherwise yield two entries and two
	// full scans for one request.
	path = filepath.Clean(path)
	dev, ino, size, mtime, ok := telemetryFileIdentity(path)
	if !ok {
		// Missing (pending first poll) or unreadable identity: report no
		// rows rather than a stale summary.
		return &telemetrySummary{
			plans:       map[string][]telemetryRow{},
			latest:      map[string]telemetryRow{},
			lastSuccess: map[string]time.Time{},
		}, false, nil
	}

	e := c.entries[path]
	if e == nil {
		if loaded := c.loadFromDisk(path, dev, ino, size, mtime); loaded != nil {
			e = loaded
		} else {
			e = &telemetrySummary{
				plans:       map[string][]telemetryRow{},
				latest:      map[string]telemetryRow{},
				lastSuccess: map[string]time.Time{},
			}
			if err := c.scan(path, 0, e); err != nil {
				return nil, false, err
			}
		}
		c.entries[path] = e
	} else if e.dev != dev || e.ino != ino || size < e.offset || (size == e.offset && e.mtime != 0 && mtime != e.mtime) {
		// Rotation (new inode), truncation/shrink, or a same-size in-place
		// rewrite (same inode and size, changed mtime): the cached prefix
		// cannot be trusted. Rescan. This guard is complete only for an
		// append-only source; a same-inode rewrite that changes the size yet
		// still lands a newline exactly at the cached offset is not detected
		// and would be served stale (see the package comment), which is why the
		// cache relies on the live log being append-only.
		e.plans = map[string][]telemetryRow{}
		e.latest = map[string]telemetryRow{}
		e.lastSuccess = map[string]time.Time{}
		e.offset = 0
		e.havePersisted = false
		if err := c.scan(path, 0, e); err != nil {
			delete(c.entries, path)
			return nil, false, err
		}
	}

	if size > e.offset {
		if e.offset > 0 && !newlineBefore(path, e.offset) {
			// The cached offset no longer lands on a line boundary, so the
			// bytes before it were rewritten in place; rescan rather than graft
			// rows. An append-only source always keeps this boundary.
			e.plans = map[string][]telemetryRow{}
			e.latest = map[string]telemetryRow{}
			e.lastSuccess = map[string]time.Time{}
			e.offset = 0
			e.havePersisted = false
			if err := c.scan(path, 0, e); err != nil {
				delete(c.entries, path)
				return nil, false, err
			}
		} else if err := c.scan(path, e.offset, e); err != nil {
			delete(c.entries, path)
			return nil, false, err
		}
	}

	e.dev, e.ino, e.mtime = dev, ino, mtime
	if !c.backgroundPersist {
		c.persistLocked(path, e)
	}
	return e, true, nil
}

// scan runs one scanTelemetryFile and records it for the single-scan contract.
func (c *TelemetryScanCache) scan(path string, start int64, e *telemetrySummary) error {
	c.scanCount++
	return scanTelemetryFile(path, start, e)
}

// scanTelemetryFile opens path, parses complete lines starting at start, and
// appends their derived rows to e.plans, advancing e.offset to the byte just
// past the last complete line (a torn tail is left for the next append).
func scanTelemetryFile(path string, start int64, e *telemetrySummary) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			e.plans = map[string][]telemetryRow{}
			e.latest = map[string]telemetryRow{}
			e.lastSuccess = map[string]time.Time{}
			e.offset = 0
			return nil
		}
		return err
	}
	defer f.Close()
	if e.plans == nil {
		e.plans = map[string][]telemetryRow{}
	}
	if e.latest == nil {
		e.latest = map[string]telemetryRow{}
	}
	if e.lastSuccess == nil {
		e.lastSuccess = map[string]time.Time{}
	}
	off, err := scanTelemetryRowsInto(f, start, e.plans, e.latest, e.lastSuccess, true)
	if err != nil {
		return err
	}
	e.offset = off
	return nil
}

// scanTelemetryRows parses newline-terminated telemetry rows from f starting
// at start and appends derived rows into plans keyed by canonical plan id.
func scanTelemetryRows(f *os.File, start int64, plans map[string][]telemetryRow) (int64, error) {
	return scanTelemetryRowsInto(f, start, plans, nil, nil, false)
}

func scanTelemetryRowsInto(
	f *os.File,
	start int64,
	plans map[string][]telemetryRow,
	latest map[string]telemetryRow,
	lastSuccess map[string]time.Time,
	compact bool,
) (int64, error) {
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return start, err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	var scratch []byte
	var err error
	pos := start
	for {
		var line []byte
		line, scratch, err = readLineReuse(r, scratch)
		if len(line) > 0 && line[len(line)-1] == '\n' {
			var scanned telemetryScanRow
			if json.Unmarshal(line, &scanned) == nil {
				row := scanned.row()
				canon := NormalizePlanID(row.Plan)
				isReading := isQuotaReadingRow(row)
				if latest != nil && !row.Timestamp.IsZero() {
					if prev, ok := latest[canon]; !ok || row.Timestamp.After(prev.Timestamp) {
						latest[canon] = row
					}
				}
				if lastSuccess != nil && canon != "" && !row.Timestamp.IsZero() && isReading {
					if prev, ok := lastSuccess[canon]; !ok || row.Timestamp.After(prev) {
						lastSuccess[canon] = row.Timestamp
					}
				}
				if compact {
					if isReading {
						row.RawText = ""
						s := append(plans[canon], row)
						if len(s) >= telemetryCompactThreshold {
							s = compactTelemetryPlanRows(s)
						}
						plans[canon] = s
					}
				} else {
					plans[canon] = append(plans[canon], row)
				}
			}
			pos += int64(len(line))
		}
		if err != nil {
			if err == io.EOF {
				return pos, nil
			}
			return pos, err
		}
	}
}

// compactTelemetryPlanRows keeps the newest telemetryKeepRecentRows uncompacted
// and time-bucket samples the older prefix down to MaxWindowSeriesPoints so
// in-memory and on-disk telemetry summaries stay bounded without exponentially
// decaying already-compacted older segments.
func compactTelemetryPlanRows(rows []telemetryRow) []telemetryRow {
	if len(rows) < telemetryCompactThreshold || len(rows) <= telemetryKeepRecentRows {
		return rows
	}
	cutoff := len(rows) - telemetryKeepRecentRows
	prefix := rows[:cutoff]
	recent := rows[cutoff:]
	target := MaxWindowSeriesPoints
	if target <= 0 {
		target = 500
	}
	var compacted []telemetryRow
	if len(prefix) <= target {
		compacted = make([]telemetryRow, len(prefix)+len(recent))
		copy(compacted, prefix)
		copy(compacted[len(prefix):], recent)
		return compacted
	}
	compacted = make([]telemetryRow, 0, target+len(recent)+1)
	t0 := prefix[0].Timestamp
	t1 := prefix[len(prefix)-1].Timestamp
	if !t0.IsZero() && t1.After(t0) {
		bucketWidth := t1.Sub(t0) / time.Duration(target)
		if bucketWidth > 0 {
			lastBucket := -1
			for _, r := range prefix {
				b := int(r.Timestamp.Sub(t0) / bucketWidth)
				if b < 0 {
					b = 0
				} else if b >= target {
					b = target - 1
				}
				if b != lastBucket {
					compacted = append(compacted, r)
					lastBucket = b
				}
			}
			if compacted[len(compacted)-1].Timestamp != prefix[len(prefix)-1].Timestamp {
				compacted = append(compacted, prefix[len(prefix)-1])
			}
			compacted = append(compacted, recent...)
			return compacted
		}
	}
	stride := (len(prefix) + target - 1) / target
	for i := 0; i < len(prefix); i += stride {
		compacted = append(compacted, prefix[i])
	}
	if compacted[len(compacted)-1].Timestamp != prefix[len(prefix)-1].Timestamp {
		compacted = append(compacted, prefix[len(prefix)-1])
	}
	compacted = append(compacted, recent...)
	return compacted
}

// telemetryFileIdentity returns the stat identity used for invalidation.
func telemetryFileIdentity(path string) (dev, ino uint64, size, mtime int64, ok bool) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return 0, 0, 0, 0, false
	}
	s, isStat := st.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0, 0, 0, 0, false
	}
	return uint64(s.Dev), uint64(s.Ino), st.Size(), st.ModTime().UnixNano(), true
}

// newlineBefore reports whether the byte at offset-1 is a newline, the
// invariant that makes resuming an incremental read safe.
func newlineBefore(path string, offset int64) bool {
	if offset <= 0 {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [1]byte
	if _, err := f.ReadAt(b[:], offset-1); err != nil {
		return false
	}
	return b[0] == '\n'
}

// snapshotPath is the per-source snapshot file inside the cache dir, named by
// a path hash like internal/local's per-file caches. The path is cleaned first
// so two spellings of one file resolve to one snapshot.
func (c *TelemetryScanCache) snapshotPath(path string) string {
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		abs = path
	}
	h := sha256.Sum256([]byte(abs))
	return filepath.Join(c.cacheDir, hex.EncodeToString(h[:])[:24]+"-telemetry-summary.json")
}

// loadFromDisk loads a snapshot when it matches the current file identity and
// its offset is still a valid line boundary; otherwise it returns nil and the
// caller rescans. The snapshot spares a fresh process the full source scan: on
// the ~198MB live log a fresh-process reload parsed the ~11.4MiB snapshot in
// ~0.22-0.35s with no source scan, against ~1.8-2.0s for the cold full scan.
// It is NOT what makes a warm read ~4ms -- that is the in-memory summary the
// background warmer already holds. Measured under the race detector the same
// reload is ~2.8-3.2s (the earlier ~3.1s figure came from a race-detector run),
// so never compare the two runs. See docs/qa/telemetry-snapshot-reload-cost.md.
func (c *TelemetryScanCache) loadFromDisk(path string, dev, ino uint64, size, mtime int64) *telemetrySummary {
	if !c.enabled {
		return nil
	}
	snapPath := c.snapshotPath(path)
	snapSt, stErr := os.Lstat(snapPath)
	if stErr != nil || !snapSt.Mode().IsRegular() {
		return nil
	}
	b, err := os.ReadFile(snapPath)
	if err != nil {
		return nil
	}
	var d telemetrySummaryDisk
	if json.Unmarshal(b, &d) != nil || d.Version != telemetryCacheVersion {
		// Any other schema version (including the pre-mtime v1) is ignored so
		// the source is rescanned rather than an offset honored blindly.
		return nil
	}
	if d.Path != path || d.Dev != dev || d.Ino != ino || d.Offset < 0 || d.Offset > size {
		return nil
	}
	if d.Offset == size && d.Mtime != 0 && mtime != d.Mtime {
		// The snapshot covers the whole file, but the source mtime changed: the
		// file was rewritten in place to the same size, so the covered bytes are
		// no longer the ones on disk. Rescan. (When d.Offset < size an append
		// legitimately changed the mtime and the bytes below the offset are
		// still the cached prefix.)
		return nil
	}
	if d.Offset > 0 && !newlineBefore(path, d.Offset) {
		return nil
	}
	if d.Plans == nil {
		d.Plans = map[string][]telemetryRow{}
	}
	latest := map[string]telemetryRow{}
	lastSuccess := map[string]time.Time{}
	for plan, rows := range d.Plans {
		for _, r := range rows {
			if r.Timestamp.IsZero() {
				continue
			}
			if prev, ok := latest[plan]; !ok || r.Timestamp.After(prev.Timestamp) {
				latest[plan] = r
			}
			if plan != "" && isQuotaReadingRow(r) {
				if prev, ok := lastSuccess[plan]; !ok || r.Timestamp.After(prev) {
					lastSuccess[plan] = r.Timestamp
				}
			}
		}
	}
	for plan, r := range d.Latest {
		if r.Timestamp.IsZero() {
			continue
		}
		if prev, ok := latest[plan]; !ok || r.Timestamp.After(prev.Timestamp) {
			latest[plan] = r
		}
	}
	if now := time.Now(); now.Sub(snapSt.ModTime()) >= telemetryTouchInterval {
		_ = os.Chtimes(snapPath, now, now)
	}
	return &telemetrySummary{
		dev: dev, ino: ino, mtime: mtime, offset: d.Offset,
		plans: d.Plans, latest: latest, lastSuccess: lastSuccess,
		persistedOffset: d.Offset, havePersisted: true,
	}
}

// persistLocked writes the snapshot when it is new or has fallen at least
// telemetryCachePersistMinDelta bytes behind the source. Caller holds c.mu.
func (c *TelemetryScanCache) persistLocked(path string, e *telemetrySummary) {
	if !c.enabled {
		return
	}
	now := time.Now()
	if !c.persistBackoffUntil.IsZero() && now.Before(c.persistBackoffUntil) {
		return
	}
	if e.havePersisted && e.offset == e.persistedOffset {
		return
	}
	if e.havePersisted && e.offset-e.persistedOffset < telemetryCachePersistMinDelta {
		return
	}
	// Only persist Latest entries that are newer than the last reading in Plans
	// (e.g. a trailing sentinel row), keeping small snapshots compact.
	var sentinelLatest map[string]telemetryRow
	for plan, r := range e.latest {
		if r.Timestamp.IsZero() || isQuotaReadingRow(r) {
			continue
		}
		if sentinelLatest == nil {
			sentinelLatest = map[string]telemetryRow{}
		}
		sentinelLatest[plan] = r
	}
	d := telemetrySummaryDisk{
		Version: telemetryCacheVersion,
		Path:    path,
		Dev:     e.dev,
		Ino:     e.ino,
		Mtime:   e.mtime,
		Offset:  e.offset,
		Plans:   e.plans,
		Latest:  sentinelLatest,
	}
	b, err := json.Marshal(d)
	if err != nil {
		return
	}
	if err := atomicWriteCacheFile(c.snapshotPath(path), b); err != nil {
		// Transient write failure (e.g. brief ENOSPC): back off before
		// retrying disk persistence rather than permanently disabling it.
		c.persistFailures++
		shift := c.persistFailures - 1
		if shift > 4 {
			shift = 4
		}
		backoff := telemetryPersistBaseBackoff << shift
		if backoff > telemetryPersistMaxBackoff {
			backoff = telemetryPersistMaxBackoff
		}
		c.persistBackoffUntil = now.Add(backoff)
		return
	}
	c.persistFailures = 0
	c.persistBackoffUntil = time.Time{}
	e.persistedOffset = e.offset
	e.havePersisted = true
	c.pruneCacheLocked(time.Now())
}

// atomicWriteCacheFile writes b to path via a temp file + rename. The temp file
// carries telemetryTempPrefix so a startup sweep can reclaim one orphaned by a
// SIGKILL (the defer os.Remove does not run then).
func atomicWriteCacheFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), telemetryTempPrefix)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// lastSuccessfulFromPlans derives the newest real reading per canonical plan
// from a summary's rows, using the same IsQuotaReading rule as ingest.
func lastSuccessfulFromPlans(plans map[string][]telemetryRow) map[string]time.Time {
	out := map[string]time.Time{}
	for plan, rows := range plans {
		if plan == "" {
			continue
		}
		for _, r := range rows {
			if r.Timestamp.IsZero() || !isQuotaReadingRow(r) {
				continue
			}
			if prev, ok := out[plan]; !ok || r.Timestamp.After(prev) {
				out[plan] = r.Timestamp
			}
		}
	}
	return out
}

// isQuotaReadingRow applies the one reading predicate to a cached row without
// allocating a temporary QuotaSnapshot or copying Windows.
func isQuotaReadingRow(r telemetryRow) bool {
	if !r.Timestamp.IsZero() && strings.TrimSpace(r.RawText) == probeWarningGlyph {
		return false
	}
	for _, w := range r.Windows {
		if !w.NoPercent {
			return true
		}
	}
	if r.ResetsAt != nil || r.BalanceUSD != nil || r.UsedUSD != nil || r.LimitUSD != nil {
		return true
	}
	return r.WindowMinutes != 0 || strings.TrimSpace(r.HeadlineWindowLabel) != ""
}

// windowSeriesFromPlans builds the per-window series for one canonical plan
// from a summary's rows, matching the uncached scan exactly: rows in file
// order, since-filtered, deduped by instant, then grouped by window. A row that
// carries no reading is dropped rather than plotted: it has no window, so the
// headline branch below would otherwise turn it into a separate 0% series
// labelled "unknown window".
func windowSeriesFromPlans(plans map[string][]telemetryRow, plan string, since time.Time, maxPoints int) []PlanWindowSeries {
	if maxPoints <= 0 {
		maxPoints = MaxWindowSeriesPoints
	}
	plan = NormalizePlanID(plan)

	var rows []telemetryRow
	for _, r := range plans[plan] {
		if r.Timestamp.IsZero() {
			continue
		}
		if !since.IsZero() && r.Timestamp.Before(since) {
			continue
		}
		rows = append(rows, r)
	}
	rows = dedupeTelemetryRows(rows)

	// Points group by pool (minutes, label); a pool whose reset instant
	// genuinely re-bases between rows (beyond sliding-window drift, by the
	// producer's own resetsAtRebase predicate) splits into one series per
	// window instance, so entries that share a pool but alternate between
	// reset instants read as two identities, not one spending series. A
	// pool whose instant only slides with wall-clock time keeps one series,
	// exactly as the pre-instance key did.
	type pool struct {
		group   string
		minutes int
		label   string
	}
	type key struct {
		pool
		instance int
	}
	// poolState tracks the current window instance of one pool: the anchor
	// is the reset instant the instance opened with, so an alternation
	// A -> B -> A rejoins the first instance instead of opening a third.
	type poolState struct {
		cur       int
		anchors   map[string]int
		lastReset *time.Time
		lastTs    time.Time
	}
	windowResets := map[key]*time.Time{}
	series := map[key][]WindowPoint{}
	poolStateOf := map[pool]*poolState{}
	singlePts := []WindowPoint{}
	singleMinutes := 0
	singleSeen := false

	for _, r := range rows {
		// A row that is not a reading (a probe-failure sentinel, or a bare
		// percent with no window identity) contributes no point to any series.
		// A genuine 0% keeps its real window and stays a real point at zero;
		// the test is the missing reading, never the value.
		if !isQuotaReadingRow(r) {
			continue
		}
		ts := r.Timestamp.UTC().Format(time.RFC3339)
		if len(r.Windows) == 0 {
			singleSeen = true
			singleMinutes = r.WindowMinutes
			singlePts = append(singlePts, WindowPoint{Timestamp: ts, UsedPercent: r.UsedPercent})
			continue
		}
		// Every windowed row duplicates each entry exactly twice, so an
		// entry counted per copy doubles every point. Dedupe within the row
		// by the exact reported tuple before appending.
		seen := map[windowEntryKey]struct{}{}
		for _, w := range r.Windows {
			if _, dup := seen[normalizeWindowEntry(w)]; dup {
				continue
			}
			seen[normalizeWindowEntry(w)] = struct{}{}
			p := pool{group: w.Group, minutes: w.WindowMinutes, label: w.Label}
			ps := poolStateOf[p]
			if ps == nil {
				ps = &poolState{anchors: map[string]int{}}
				poolStateOf[p] = ps
			}
			if windowInstanceRebased(ps.lastReset, w.ResetsAt, r.Timestamp.Sub(ps.lastTs)) {
				anchor := windowInstantKey(w.ResetsAt)
				if idx, ok := ps.anchors[anchor]; ok {
					ps.cur = idx
				} else {
					ps.cur = len(ps.anchors)
					ps.anchors[anchor] = ps.cur
				}
			} else if w.ResetsAt != nil && !w.ResetsAt.IsZero() {
				// The opening row's instant anchors the first instance;
				// later sliding drift does not move the anchor, so a return
				// to it rejoins this instance instead of opening a new one.
				if len(series[key{pool: p, instance: ps.cur}]) == 0 {
					anchor := windowInstantKey(w.ResetsAt)
					if _, ok := ps.anchors[anchor]; !ok {
						ps.anchors[anchor] = ps.cur
					}
				}
			}
			k := key{pool: p, instance: ps.cur}
			if _, ok := windowResets[k]; !ok {
				windowResets[k] = w.ResetsAt
			}
			ps.lastReset = w.ResetsAt
			ps.lastTs = r.Timestamp
			series[k] = append(series[k], WindowPoint{Timestamp: ts, UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt})
		}
	}

	decimate := func(pts []WindowPoint) []WindowPoint {
		if len(pts) <= maxPoints {
			return pts
		}
		stride := (len(pts) + maxPoints - 1) / maxPoints
		kept := make([]WindowPoint, 0, maxPoints)
		for i := 0; i < len(pts); i += stride {
			kept = append(kept, pts[i])
		}
		if kept[len(kept)-1] != pts[len(pts)-1] {
			kept = append(kept, pts[len(pts)-1])
			if len(kept) > maxPoints {
				kept = append(kept[:len(kept)-2], kept[len(kept)-1])
			}
		}
		return kept
	}

	keys := make([]key, 0, len(series))
	for k := range series {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].minutes != keys[j].minutes {
			return keys[i].minutes < keys[j].minutes
		}
		if keys[i].group != keys[j].group {
			return keys[i].group < keys[j].group
		}
		if keys[i].label != keys[j].label {
			return keys[i].label < keys[j].label
		}
		return keys[i].instance < keys[j].instance
	})
	out := make([]PlanWindowSeries, 0, len(keys)+1)
	for _, k := range keys {
		out = append(out, PlanWindowSeries{
			Group:         k.group,
			WindowMinutes: k.minutes,
			Label:         WindowLabelFor(k.minutes, k.label),
			ResetsAt:      windowResets[k],
			Points:        decimate(series[k]),
		})
	}
	if singleSeen {
		out = append(out, PlanWindowSeries{
			WindowMinutes: singleMinutes,
			Label:         WindowLabelFor(singleMinutes, ""),
			SingleWindow:  true,
			Points:        decimate(singlePts),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].WindowMinutes < out[j].WindowMinutes })
	return out
}

// windowEntryKey is the comparable form of one windows[] entry: the exact
// reported tuple. Pointers cannot key the dedupe map (equal instants at
// different addresses would never match), so the instant joins as text.
type windowEntryKey struct {
	group   string
	label   string
	minutes int
	percent float64
	resets  string
	noPct   bool
}

// normalizeWindowEntry maps one entry to its comparable dedupe key.
func normalizeWindowEntry(w telemetryWindow) windowEntryKey {
	return windowEntryKey{
		group:   w.Group,
		label:   w.Label,
		minutes: w.WindowMinutes,
		percent: w.UsedPercent,
		resets:  windowInstantKey(w.ResetsAt),
		noPct:   w.NoPercent,
	}
}

// windowInstantKey names one window entry for the within-row dedupe key:
// the UTC instant in RFC3339Nano, or empty when the row reported none.
func windowInstantKey(at *time.Time) string {
	if at == nil || at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

// windowInstanceRebased reports whether the current row's reset instant
// opens a new window instance after the previous row's: a genuine re-base
// beyond sliding-window drift, by the producer's own resetsAtRebase
// predicate. Either side unknown is not a re-base: absence of identity is
// not a change of identity.
func windowInstanceRebased(prevResets, currResets *time.Time, elapsed time.Duration) bool {
	if prevResets == nil || currResets == nil || prevResets.IsZero() || currResets.IsZero() {
		return false
	}
	if prevResets.Equal(*currResets) {
		return false
	}
	return resetsAtRebase(prevResets, currResets, elapsed)
}

// dedupeTelemetryRows keeps one row per instant for a single canonical plan,
// preferring the registered id (then lexicographic) on a collision.
func dedupeTelemetryRows(rows []telemetryRow) []telemetryRow {
	out := make([]telemetryRow, 0, len(rows))
	idxByTS := make(map[string]int, len(rows))
	for _, r := range rows {
		ts := r.Timestamp.UTC().Format(time.RFC3339Nano)
		if i, ok := idxByTS[ts]; ok {
			if r.Plan != out[i].Plan && preferPlanID(r.Plan, out[i].Plan) == r.Plan {
				out[i] = r
			}
			continue
		}
		idxByTS[ts] = len(out)
		out = append(out, r)
	}
	return out
}

// readTelemetryPlanRows is the uncached full-scan reference the cache is
// measured against: parse every complete line into per-canonical-plan rows
// with the same scanTelemetryRows the cache uses. Equivalence therefore holds
// against THIS reference, not against the pre-cache WindowSeriesForPlan, which
// decoded a full QuotaSnapshot and so dropped any row the full decode rejected.
// A row with a legacy numeric resets_at (a full QuotaSnapshot parse error) is
// still admitted here, with the reset instant left unknown; that is intended --
// the plan/instant/percent are still valid, and the only live rows with that
// shape carry no plan, so they can never match a plan-filtered series or a
// last-success entry. TestTelemetryScanCacheAdmitsLegacyNumericResetsAt pins
// that decision.
func readTelemetryPlanRows(telemetryPath string) (map[string][]telemetryRow, error) {
	plans := map[string][]telemetryRow{}
	f, err := os.Open(telemetryPath)
	if err != nil {
		if os.IsNotExist(err) {
			return plans, nil
		}
		return nil, err
	}
	defer f.Close()
	if _, err := scanTelemetryRows(f, 0, plans); err != nil {
		return nil, err
	}
	return plans, nil
}

// scanLastSuccessfulReadings is the uncached reference implementation.
func scanLastSuccessfulReadings(telemetryPath string) (map[string]time.Time, error) {
	plans, err := readTelemetryPlanRows(telemetryPath)
	if err != nil {
		return nil, err
	}
	return lastSuccessfulFromPlans(plans), nil
}

// scanWindowSeriesForPlan is the uncached reference implementation.
func scanWindowSeriesForPlan(telemetryPath, plan string, since time.Time, maxPoints int) ([]PlanWindowSeries, error) {
	plans, err := readTelemetryPlanRows(telemetryPath)
	if err != nil {
		return nil, err
	}
	return windowSeriesFromPlans(plans, plan, since, maxPoints), nil
}
