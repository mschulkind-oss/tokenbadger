package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Telemetry scan cache tests. The cache exists so the Edges API and doctor do
// not rescan the whole (growing) quota_telemetry.jsonl on every request: it
// keeps a derived, per-canonical-plan row summary and only reads appended
// bytes, invalidating on file identity/shrink. These tests pin freshness and
// correctness against the uncached scan.

func writeTelemetryAt(t *testing.T, path string, rows []string) {
	t.Helper()
	data := ""
	for _, r := range rows {
		data += r + "\n"
	}
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

func appendTelemetryAt(t *testing.T, path string, rows ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, r := range rows {
		if _, err := f.WriteString(r + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

func telemetryCacheTmp(t *testing.T) (dir, path, cacheDir string) {
	t.Helper()
	dir = t.TempDir()
	return dir, filepath.Join(dir, "quota_telemetry.jsonl"), filepath.Join(dir, "cache")
}

// Appending a row must be visible to the very next read, both in-process and
// after reloading the on-disk snapshot (no stale-serving).
func TestTelemetryScanCacheReflectsAppendedRows(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["openai-codex"].Equal(base) {
		t.Fatalf("first read = %v, want %v", got["openai-codex"], base)
	}

	next := base.Add(time.Minute)
	appendTelemetryAt(t, path, `{"plan":"openai-codex","timestamp":"`+next.Format(time.RFC3339Nano)+`","used_percent":5,"window_minutes":300,"source":"t"}`)
	got, err = c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["openai-codex"].Equal(next) {
		t.Fatalf("appended row not seen in-process: %v, want %v", got["openai-codex"], next)
	}

	// A fresh process (new cache object) loads the persisted snapshot and must
	// still pick up the append made after that snapshot was written.
	c2 := NewTelemetryScanCache(cacheDir)
	got, err = c2.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["openai-codex"].Equal(next) {
		t.Fatalf("appended row not seen after reload: %v, want %v", got["openai-codex"], next)
	}
	series, err := c2.WindowSeriesForPlan(path, "openai-codex", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 2 || series[0].Points[1].UsedPercent != 5 {
		t.Fatalf("reloaded series missing append: %+v", series)
	}
}

// A shrunk (truncated) file must invalidate the cached rows, not graft new
// content onto the old prefix.
func TestTelemetryScanCacheShrunkFileInvalidates(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
		`{"plan":"p","timestamp":"` + base.Add(time.Minute).Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t"}`,
		`{"plan":"p","timestamp":"` + base.Add(2*time.Minute).Format(time.RFC3339Nano) + `","used_percent":3,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	if _, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0); err != nil {
		t.Fatal(err)
	}
	// Truncate to a single, different row.
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":42,"window_minutes":300,"source":"t"}`,
	})
	series, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].UsedPercent != 42 {
		t.Fatalf("shrunk file served stale rows: %+v", series)
	}
}

// Replacing the file at the same path (rotation) changes the inode and must
// invalidate the cache.
func TestTelemetryScanCacheRotationInvalidates(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":7,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	if _, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0); err != nil {
		t.Fatal(err)
	}
	rotated := filepath.Join(filepath.Dir(path), "rotated.jsonl")
	writeTelemetryAt(t, rotated, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":99,"window_minutes":300,"source":"t"}`,
	})
	if err := os.Rename(rotated, path); err != nil {
		t.Fatal(err)
	}
	series, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].UsedPercent != 99 {
		t.Fatalf("rotated file served stale rows: %+v", series)
	}
}

// An unwritable cache dir disables persistence but must not change results:
// reads still work, invalidate, and see appends (in-memory).
func TestTelemetryScanCacheUnwritableDirFallsBack(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(filepath.Join(blocker, "cache"))
	if c.diskEnabled() {
		t.Fatal("cache dir under a regular file must not be writable")
	}
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["p"].Equal(base) {
		t.Fatalf("unwritable cache changed results: %v", got)
	}
	next := base.Add(time.Minute)
	appendTelemetryAt(t, path, `{"plan":"p","timestamp":"`+next.Format(time.RFC3339Nano)+`","used_percent":2,"window_minutes":300,"source":"t"}`)
	got, err = c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["p"].Equal(next) {
		t.Fatalf("unwritable cache hid an append: %v, want %v", got["p"], next)
	}
}

// Cache results must equal the uncached full scan for every read shape.
func TestTelemetryScanCacheMatchesUncachedScan(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":2,"window_minutes":300},{"label":"Weekly","used_percent":4,"window_minutes":10080}]}`,
		`{"plan":"openai-codex","timestamp":"` + base.Add(time.Hour).Format(time.RFC3339Nano) + `","used_percent":3,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":3,"window_minutes":300},{"label":"Weekly","used_percent":5,"window_minutes":10080}]}`,
		`{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":9,"window_minutes":300,"source":"t"}`,
		`{"plan":"muse-code","timestamp":"` + base.Add(5*time.Minute).Format(time.RFC3339Nano) + `","used_percent":11,"window_minutes":300,"source":"t"}`,
		`{"plan":"muse-code","timestamp":"` + base.Add(6*time.Minute).Format(time.RFC3339Nano) + `","used_percent":0,"source":"t","raw_text":"\u26a0"}`,
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":8,"window_minutes":300,"source":"t"}`,
		`{"plan":"p","timestamp":"` + base.Add(time.Minute).Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)

	wantSuccess, err := scanLastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	gotSuccess, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotSuccess, wantSuccess) {
		t.Fatalf("last-success mismatch:\n got %v\nwant %v", gotSuccess, wantSuccess)
	}

	for _, plan := range []string{"openai-codex", "metamuse-coder", "muse-code", "p", "absent"} {
		for _, since := range []time.Time{{}, base.Add(30 * time.Minute)} {
			for _, maxPoints := range []int{0, 4} {
				want, err := scanWindowSeriesForPlan(path, plan, since, maxPoints)
				if err != nil {
					t.Fatal(err)
				}
				got, err := c.WindowSeriesForPlan(path, plan, since, maxPoints)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("series mismatch plan=%q since=%v max=%d:\n got %+v\nwant %+v", plan, since, maxPoints, got, want)
				}
			}
		}
	}
}

// Alias and sentinel shapes must survive the cache: aliases merge onto the
// registered id, a fresh sentinel is not a success, and same-instant alias
// collisions keep the registered id deterministically.
func TestTelemetryScanCacheAliasAndSentinelShapes(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	realAt := base.Add(time.Minute)
	writeTelemetryAt(t, path, []string{
		`{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":9,"window_minutes":300,"source":"t"}`,
		`{"plan":"muse-code","timestamp":"` + realAt.Format(time.RFC3339Nano) + `","used_percent":12,"window_minutes":300,"source":"t"}`,
		`{"plan":"muse-code","timestamp":"` + base.Add(2*time.Minute).Format(time.RFC3339Nano) + `","used_percent":0,"source":"t","raw_text":"\u26a0"}`,
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["metamuse-coder"].Equal(realAt) {
		t.Fatalf("aliases not merged / sentinel not skipped: %v", got["metamuse-coder"])
	}
	if _, ok := got["muse-code"]; ok {
		t.Fatalf("alias leaked into last-success map: %v", got)
	}
	if _, ok := got["p"]; !ok || !got["p"].Equal(base) {
		t.Fatalf("plain plan missing: %v", got)
	}
	series, err := c.WindowSeriesForPlan(path, "muse-code", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The two real readings of the split alias stay one continuous series. The
	// sentinel row is dropped, not plotted: it carries no reading, and its empty
	// windows[] would otherwise become a second 0% series labelled "unknown
	// window".
	if len(series) != 1 || !series[0].SingleWindow || len(series[0].Points) != 2 {
		t.Fatalf("split history must stay continuous through the cache: %+v", series)
	}
	if series[0].Points[0].UsedPercent != 9 || series[0].Points[1].UsedPercent != 12 {
		t.Fatalf("split points wrong: %+v", series[0].Points)
	}
}

// An in-place rewrite to the same byte size (changed mtime) must invalidate.
func TestTelemetryScanCacheInPlaceRewriteInvalidates(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	row := `{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`
	writeTelemetryAt(t, path, []string{row})
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	c := NewTelemetryScanCache(cacheDir)
	if _, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0); err != nil {
		t.Fatal(err)
	}
	// Same length, different value, and an explicitly newer mtime so the
	// rewrite is detectable regardless of filesystem timestamp granularity.
	rewritten := `{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":9,"window_minutes":300,"source":"t"}`
	writeTelemetryAt(t, path, []string{rewritten})
	if err := os.Chtimes(path, before.ModTime().Add(2*time.Second), before.ModTime().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	series, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].UsedPercent != 9 {
		t.Fatalf("in-place rewrite served stale rows: %+v", series)
	}
}

// A writable cache dir round-trips the derived summary: the first read writes
// a snapshot and a fresh cache can reload it without rescanning the source.
func TestTelemetryScanCachePersistsSnapshot(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	if !c.diskEnabled() {
		t.Fatal("fresh private cache dir must be writable")
	}
	if _, err := c.LastSuccessfulReadings(path); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(cacheDir)
	if err != nil || len(ents) == 0 {
		t.Fatalf("expected a persisted snapshot in %s (err=%v, entries=%d)", cacheDir, err, len(ents))
	}
	dev, ino, size, mtime, ok := telemetryFileIdentity(path)
	if !ok {
		t.Fatal("identity unavailable")
	}
	c2 := NewTelemetryScanCache(cacheDir)
	if loaded := c2.loadFromDisk(path, dev, ino, size, mtime); loaded == nil {
		t.Fatal("snapshot must load when identity and offset are valid")
	}
}

// A missing log yields no series (nil, not an empty slice) and an empty
// last-success map, matching the uncached scan.
func TestTelemetryScanCacheMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	c := NewTelemetryScanCache(filepath.Join(dir, "cache"))
	series, err := c.WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if series != nil {
		t.Fatalf("missing log must yield no series, got %+v", series)
	}
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("missing log must yield an empty map, got %v", got)
	}
}

// The package-level read functions must also see appends (same default cache).
func TestWindowSeriesForPlanSeesAppendThroughDefaultCache(t *testing.T) {
	_, path, _ := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	series, err := WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 1 {
		t.Fatalf("first read = %+v", series)
	}
	appendTelemetryAt(t, path, `{"plan":"p","timestamp":"`+base.Add(time.Minute).Format(time.RFC3339Nano)+`","used_percent":2,"window_minutes":300,"source":"t"}`)
	series, err = WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 2 || series[0].Points[1].UsedPercent != 2 {
		t.Fatalf("default-cache read hid the append: %+v", series)
	}
}

// A same-size in-place rewrite must be detected even when the summary was
// LOADED FROM DISK, not just when it is already in memory. The persisted
// snapshot records the source mtime it covered, so a fresh cache object sees
// the changed mtime at an unchanged size and rescans instead of serving the
// stale offset. (The in-memory guard alone cannot fire here: loadFromDisk used
// to stamp the current mtime onto the loaded summary.)
func TestTelemetryScanCacheReloadDetectsSameSizeRewrite(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	before := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + before.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	// A cold read persists a snapshot covering the current size and mtime.
	if _, err := NewTelemetryScanCache(cacheDir).LastSuccessfulReadings(path); err != nil {
		t.Fatal(err)
	}
	stat0, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite the source IN PLACE to the SAME size with a newer instant and an
	// explicitly newer mtime, then read through a FRESH cache object so the
	// summary comes from disk rather than memory.
	after := before.Add(time.Minute)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + after.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() != stat0.Size() {
		t.Fatalf("fixture must rewrite to the same size: %d != %d", fi.Size(), stat0.Size())
	}
	if err := os.Chtimes(path, stat0.ModTime().Add(2*time.Second), stat0.ModTime().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := NewTelemetryScanCache(cacheDir).LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["p"].Equal(after) {
		t.Fatalf("reloaded summary served the pre-rewrite instant: got %v, want %v", got["p"], after)
	}
}

// An on-disk snapshot from an older schema version must be ignored and the
// source rescanned, never honored against a stale offset.
func TestTelemetryScanCacheIgnoresOlderSnapshotVersion(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	dev, ino, size, _, ok := telemetryFileIdentity(path)
	if !ok {
		t.Fatal("identity unavailable")
	}
	// A pre-mtime (v1) snapshot claims the whole file is covered but carries no
	// mtime and no rows; if honored, it would serve an empty summary.
	stale, err := json.Marshal(telemetrySummaryDisk{
		Version: 1,
		Path:    path,
		Dev:     dev,
		Ino:     ino,
		Offset:  size,
		Plans:   map[string][]telemetryRow{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.snapshotPath(path), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := NewTelemetryScanCache(cacheDir).LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["p"].Equal(base) {
		t.Fatalf("older snapshot version was honored: got %v, want %v", got["p"], base)
	}
}

// Two spellings of one file (the live callers produce them: PlanHealthForDir
// concatenates durableDir + "/quota_telemetry.jsonl" while TelemetryLogPath
// uses filepath.Join) must share ONE entry and ONE scan, so the health read and
// the window-series read of a request do not each scan the log.
func TestTelemetryScanCachePathSpellingsShareOneScan(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	sep := string(os.PathSeparator)
	spellings := []string{
		path,
		filepath.Dir(path) + sep + sep + filepath.Base(path),
		filepath.Dir(path) + sep + "." + sep + filepath.Base(path),
	}
	c := NewTelemetryScanCache(cacheDir)
	for i, p := range spellings {
		series, err := c.WindowSeriesForPlan(p, "p", time.Time{}, 0)
		if err != nil {
			t.Fatalf("read %d (%q): %v", i, p, err)
		}
		if len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].UsedPercent != 1 {
			t.Fatalf("read %d (%q) = %+v", i, p, series)
		}
	}
	if c.scanCount != 1 {
		t.Fatalf("path spellings forced %d scans, want 1", c.scanCount)
	}
	if len(c.entries) != 1 {
		t.Fatalf("path spellings created %d entries, want 1", len(c.entries))
	}
	ents, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 {
		t.Fatalf("path spellings wrote %d snapshots, want 1", len(ents))
	}
}

// A warmed cache serves the first read without paying a cold scan: after the
// background warm the first request read must reuse the summary (no new scan),
// and it must return the same complete data as the uncached scan.
func TestTelemetryScanCacheWarmServesFirstRead(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t"}`,
		`{"plan":"openai-codex","timestamp":"` + base.Add(time.Hour).Format(time.RFC3339Nano) + `","used_percent":3,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	if err := c.Warm(path); err != nil {
		t.Fatal(err)
	}
	warmed := c.scanCount
	if warmed != 1 {
		t.Fatalf("warm scan count = %d, want 1", warmed)
	}
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.scanCount != warmed {
		t.Fatalf("first read after warm rescanned: scanCount %d -> %d", warmed, c.scanCount)
	}
	if !got["openai-codex"].Equal(base.Add(time.Hour)) {
		t.Fatalf("warm read = %v, want %v", got["openai-codex"], base.Add(time.Hour))
	}
	want, err := scanLastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("warm read != uncached scan:\n got %v\nwant %v", got, want)
	}
	// The window-series read (the same request's second read shape) shares the
	// warmed summary too.
	series, err := c.WindowSeriesForPlan(path, "openai-codex", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if c.scanCount != warmed {
		t.Fatalf("series read after warm rescanned: scanCount %d -> %d", warmed, c.scanCount)
	}
	if len(series) != 1 || len(series[0].Points) != 2 {
		t.Fatalf("warm series = %+v", series)
	}
}

// The background-warmer goroutine warms with no request and keeps folding in
// appends, so a fresh web tier's first read hits a warm summary.
func TestTelemetryScanCacheBackgroundWarmStart(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.startBackgroundWarm(ctx, path, 20*time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		n := c.scanCount
		c.mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("warmer never scanned with no request")
		}
		time.Sleep(5 * time.Millisecond)
	}
	warmed := c.scanCount
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.scanCount != warmed {
		t.Fatalf("first read after background warm rescanned: %d -> %d", warmed, c.scanCount)
	}
	if !got["p"].Equal(base) {
		t.Fatalf("warm read = %v, want %v", got["p"], base)
	}
}

// A request that lands WHILE a warm scan is in flight must still get correct,
// complete data: it either joins the singleflight scan or scans itself, never a
// partial summary.
func TestTelemetryScanCacheConcurrentReadDuringWarm(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	rows := make([]string, 0, 20000)
	for i := 0; i < 20000; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		rows = append(rows, `{"plan":"p","timestamp":"`+ts.Format(time.RFC3339Nano)+`","used_percent":1,"window_minutes":300,"source":"t"}`)
	}
	// Build the fixture with a Builder rather than writeTelemetryAt's O(n^2)
	// concatenation so the 20000-row log does not dominate the test runtime.
	var sb strings.Builder
	for _, r := range rows {
		sb.WriteString(r)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0644); err != nil {
		t.Fatal(err)
	}
	want, err := scanLastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	c := NewTelemetryScanCache(cacheDir)
	start := make(chan struct{})
	errCh := make(chan string, 64)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		if err := c.Warm(path); err != nil {
			errCh <- err.Error()
		}
	}()
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got, err := c.LastSuccessfulReadings(path)
			if err != nil {
				errCh <- err.Error()
				return
			}
			if !reflect.DeepEqual(got, want) {
				errCh <- "read during warm did not match the uncached scan"
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}

// The startup sweep removes stale persist temp files (an interrupted write
// whose defer os.Remove never ran on SIGKILL) but never a fresh temp file a
// live writer could still be filling, and never a real snapshot.
func TestTelemetryScanCacheSweepsStaleTempFiles(t *testing.T) {
	_, _, cacheDir := telemetryCacheTmp(t)
	c := NewTelemetryScanCache(cacheDir)
	now := time.Now()
	stale := filepath.Join(cacheDir, telemetryTempPrefix+"stale")
	fresh := filepath.Join(cacheDir, telemetryTempPrefix+"fresh")
	snapshot := filepath.Join(cacheDir, "0123456789abcdef01234567-telemetry-summary.json")
	for _, p := range []string{stale, fresh, snapshot} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-2 * telemetryTempSweepAge)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, now, now); err != nil {
		t.Fatal(err)
	}
	if n := c.sweepOrphanTempFiles(now); n != 1 {
		t.Fatalf("swept %d temp files, want 1", n)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp survived the sweep: %v", err)
	}
	for _, p := range []string{fresh, snapshot} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s was removed by the sweep: %v", p, err)
		}
	}
}

// A warm that cannot persist (unwritable cache dir) or read (missing source)
// must not break requests: the cache degrades to the in-memory/full-scan path
// and Warm itself stays non-fatal.
func TestTelemetryScanCacheWarmDegradesGracefully(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(filepath.Join(blocker, "cache"))
	if c.diskEnabled() {
		t.Fatal("cache dir under a regular file must not be writable")
	}
	if err := c.Warm(path); err != nil {
		t.Fatalf("warm over an unwritable cache dir must not fail: %v", err)
	}
	got, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["p"].Equal(base) {
		t.Fatalf("unwritable-cache warm changed results: %v", got)
	}

	// A missing (never-written) source is not a warm failure either; reads
	// stay empty rather than erroring.
	missing := filepath.Join(dir, "absent.jsonl")
	if err := c.Warm(missing); err != nil {
		t.Fatalf("warm over a missing source must not fail: %v", err)
	}
	empty, err := c.LastSuccessfulReadings(missing)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("missing source yielded rows: %v", empty)
	}
}

// Once the background warmer owns the cache, a REQUEST-initiated read must not
// write or rewrite the snapshot -- the warmer alone persists. Grow the source
// past telemetryCachePersistMinDelta (which would force a rewrite if the
// request path still persisted), perform a request read, then assert the
// snapshot file's bytes and mtime are unchanged. Deleting the
// `if !c.backgroundPersist` gate in summaryLocked makes this test fail.
// Red/green transcript pinning this gate: docs/qa/telemetry-persist-gate.md.
func TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":1,"window_minutes":300,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A long interval keeps the ticker from re-persisting during the test: only
	// the initial warm may write the snapshot.
	c.startBackgroundWarm(ctx, path, time.Hour)

	snap := c.snapshotPath(path)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(snap); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background warmer never persisted a snapshot")
		}
		time.Sleep(5 * time.Millisecond)
	}
	before, err := os.Stat(snap)
	if err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(snap)
	if err != nil {
		t.Fatal(err)
	}

	// Grow the source past telemetryCachePersistMinDelta so a request read that
	// still persisted would rewrite the snapshot (new offset and source mtime).
	row := `{"plan":"p","timestamp":"` + base.Add(time.Minute).Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t"}` + "\n"
	var sb strings.Builder
	for sb.Len() < telemetryCachePersistMinDelta+1024 {
		sb.WriteString(row)
	}
	appendTelemetryAt(t, path, strings.TrimSuffix(sb.String(), "\n"))

	if _, err := c.LastSuccessfulReadings(path); err != nil {
		t.Fatal(err)
	}

	after, err := os.Stat(snap)
	if err != nil {
		t.Fatal(err)
	}
	afterBytes, err := os.ReadFile(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() || !bytes.Equal(afterBytes, beforeBytes) {
		t.Fatalf("request read rewrote the snapshot while the warmer owns persisting: mtime %v -> %v, size %d -> %d",
			before.ModTime(), after.ModTime(), before.Size(), after.Size())
	}
}

// A row with a legacy numeric resets_at is admitted by the derived scan even
// though a FULL QuotaSnapshot decode rejects it (resets_at is a *time.Time).
// This is intended, not a regression: the row's plan/instant/percent are still
// valid, the derived telemetryRow keeps no resets_at, and the only live rows
// with this shape carry no plan (empty/absent), so they can never match a
// plan-filtered series or a last-success entry. Pinned here so the behavior is
// deliberate, and shown equal to the rewritten reference parser.
func TestTelemetryScanCacheAdmitsLegacyNumericResetsAt(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	legacy := `{"plan":"p","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":7,"window_minutes":300,"resets_at":1791953294,"source":"t"}`
	writeTelemetryAt(t, path, []string{legacy})
	// The fixture must exercise a shape the full QuotaSnapshot parse rejects;
	// otherwise this test would not document a parser difference.
	var snap QuotaSnapshot
	if err := json.Unmarshal([]byte(legacy), &snap); err == nil {
		t.Fatal("fixture must use a resets_at shape the full QuotaSnapshot parse rejects")
	}
	series, err := NewTelemetryScanCache(cacheDir).WindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || !series[0].SingleWindow || len(series[0].Points) != 1 || series[0].Points[0].UsedPercent != 7 {
		t.Fatalf("legacy numeric resets_at row not admitted as intended: %+v", series)
	}
	want, err := scanWindowSeriesForPlan(path, "p", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(series, want) {
		t.Fatalf("cache and rewritten reference disagree on the legacy row:\n got %+v\nwant %+v", series, want)
	}
}

// LatestRows is the health recency source: it keeps the newest row per plan,
// sentinel rows included (a failed tick still proves the daemon ran), and a
// plan with no row is absent so recency is reported unknown rather than
// back-filled from another source.
func TestTelemetryScanCacheLatestRowsIncludesSentinels(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 16, 1, 51, 0, 0, time.UTC)
	sentinelAt := base.Add(44 * time.Second)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":100,"window_minutes":10080,"source":"t"}`,
		`{"plan":"openai-codex","timestamp":"` + sentinelAt.Format(time.RFC3339Nano) + `","used_percent":0,"source":"","raw_text":"\u26a0"}`,
		`{"plan":"anthropic-claude","timestamp":"` + sentinelAt.Format(time.RFC3339Nano) + `","used_percent":0,"source":"","raw_text":"\u26a0"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	got, err := c.LatestRows(path)
	if err != nil {
		t.Fatal(err)
	}
	codex := got["openai-codex"]
	if codex == nil || !codex.Timestamp.Equal(sentinelAt) {
		t.Fatalf("openai-codex latest = %+v, want the newest (sentinel) row %v", codex, sentinelAt)
	}
	if !IsProbeFailureSnapshot(codex) {
		t.Errorf("newest openai-codex row must be recognized as a sentinel, got raw_text %q", codex.RawText)
	}
	if claude := got["anthropic-claude"]; claude == nil || !IsProbeFailureSnapshot(claude) {
		t.Errorf("a sentinel-only plan must still be present for recency, got %+v", claude)
	}
	if _, ok := got["metamuse-coder"]; ok {
		t.Errorf("a plan with no telemetry row must be absent (recency unknown), got %+v", got["metamuse-coder"])
	}

	// A missing file yields an empty map (pending first poll), never a fabricated
	// instant and never an error.
	empty, err := c.LatestRows(filepath.Join(t.TempDir(), "absent.jsonl"))
	if err != nil {
		t.Fatalf("missing telemetry file must not error: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("missing telemetry file must yield no rows, got %+v", empty)
	}
}

// The telemetry-row reading test must be the SAME predicate as the snapshot
// one, not a second spelling: this rebuilds the snapshot field by field and
// asserts the row answer agrees on every shape, including the sentinel,
// identity-less, and genuine-0% cases.
func TestIsQuotaReadingRowDelegatesToSnapshotPredicate(t *testing.T) {
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	reset := base.Add(time.Hour)
	zero := 0.0
	for _, r := range []telemetryRow{
		{Timestamp: base, RawText: probeWarningGlyph},
		{Timestamp: base, RawText: " " + probeWarningGlyph + " ", WindowMinutes: 300},
		{Timestamp: base, RawText: "40%"},
		{Timestamp: base, RawText: "40%", WindowMinutes: 300},
		{Timestamp: base, RawText: "0%", ResetsAt: &reset},
		{Timestamp: base, RawText: "0%", BalanceUSD: &zero},
		{Timestamp: base, RawText: "0%", Windows: []telemetryWindow{{Label: "Gemini", WindowMinutes: 300}}},
		{RawText: probeWarningGlyph},
	} {
		snap := &QuotaSnapshot{
			Timestamp:           r.Timestamp,
			RawText:             r.RawText,
			WindowMinutes:       r.WindowMinutes,
			ResetsAt:            r.ResetsAt,
			BalanceUSD:          r.BalanceUSD,
			UsedUSD:             r.UsedUSD,
			LimitUSD:            r.LimitUSD,
			HeadlineWindowLabel: r.HeadlineWindowLabel,
		}
		if len(r.Windows) > 0 {
			snap.Windows = make([]QuotaWindow, len(r.Windows))
		}
		if got, want := isQuotaReadingRow(r), IsQuotaReading(snap); got != want {
			t.Errorf("isQuotaReadingRow(%+v) = %v, IsQuotaReading = %v; the row test must delegate", r, got, want)
		}
	}
}

// A probe-failure sentinel row has no windows, and the series builder reads
// "no windows" as "this source reports one window". So a sentinel did not merely
// plot a 0% point: it invented an extra series labelled "unknown window" with
// window_minutes 0 and single_window true (a two-window plan returned three
// series). The row carries no reading, so it must contribute no series at all.
func TestWindowSeriesSkipsProbeFailureSentinelRows(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 0, 0, time.UTC)
	_, path, cacheDir := telemetryCacheTmp(t)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":2,"window_minutes":300},{"label":"Weekly","used_percent":4,"window_minutes":10080}]}`,
		`{"plan":"openai-codex","timestamp":"` + base.Add(30*time.Second).Format(time.RFC3339Nano) + `","used_percent":0,"source":"","raw_text":"\u26a0"}`,
	})
	series, err := NewTelemetryScanCache(cacheDir).WindowSeriesForPlan(path, "openai-codex", time.Time{}, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 2 {
		t.Fatalf("a two-window plan plus one sentinel row must yield 2 series, got %d: %+v", len(series), series)
	}
	for _, s := range series {
		if s.WindowMinutes == 0 || s.Label == "unknown window" {
			t.Errorf("sentinel row invented a phantom series: %+v", s)
		}
		if s.SingleWindow {
			t.Errorf("a two-window plan must not gain a single-window series from a sentinel: %+v", s)
		}
		if len(s.Points) != 1 || s.Points[0].UsedPercent == 0 {
			t.Errorf("sentinel row contributed a point to %q: %+v", s.Label, s.Points)
		}
	}
}

// The other direction: antigravity genuinely sits at 0% for hours, so a row that
// reports windows at 0% is a real reading and must still plot as a real point at
// zero. A sentinel row beside it changes nothing.
func TestWindowSeriesKeepsReportedZeroPercentPoints(t *testing.T) {
	base := time.Date(2026, 10, 17, 18, 30, 0, 0, time.UTC)
	_, path, cacheDir := telemetryCacheTmp(t)
	writeTelemetryAt(t, path, []string{
		`{"plan":"antigravity","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"window_minutes":300,"source":"t","windows":[{"label":"Claude & GPT OSS","used_percent":0,"window_minutes":300},{"label":"Gemini","used_percent":0,"window_minutes":300}]}`,
		`{"plan":"antigravity","timestamp":"` + base.Add(30*time.Second).Format(time.RFC3339Nano) + `","used_percent":0,"source":"","raw_text":"\u26a0"}`,
	})
	series, err := NewTelemetryScanCache(cacheDir).WindowSeriesForPlan(path, "antigravity", time.Time{}, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 2 {
		t.Fatalf("two reported 0%% windows plus one sentinel row must yield 2 series, got %d: %+v", len(series), series)
	}
	for _, s := range series {
		if s.WindowMinutes != 300 || s.SingleWindow {
			t.Errorf("reported window series lost its identity: %+v", s)
		}
		if len(s.Points) != 1 || s.Points[0].UsedPercent != 0 {
			t.Errorf("a reported 0%% must stay a real point at zero, got %+v", s.Points)
		}
	}
}

// LatestRows rebuilds the newest row's snapshot, so it must carry the identity
// fields the reading predicate reads, not just the percent. A plan whose newest
// row is identified only by its reset instant or by its balance is a reading;
// a snapshot rebuilt without those fields would silently turn a measured
// percent into a no-reading.
func TestTelemetryScanCacheLatestRowsCarriesReadingIdentity(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 11, 0, 0, 0, time.UTC)
	resetAt := base.Add(2 * time.Hour)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":12,"resets_at":"` + resetAt.Format(time.RFC3339Nano) + `","source":"t"}`,
		`{"plan":"deepseek","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"balance_usd":4.25,"source":"t"}`,
	})
	got, err := NewTelemetryScanCache(cacheDir).LatestRows(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range []string{"openai-codex", "deepseek"} {
		snap := got[plan]
		if snap == nil {
			t.Fatalf("%s: newest row missing from LatestRows", plan)
		}
		if !IsQuotaReading(snap) {
			t.Errorf("%s: IsQuotaReading = false, want true: the row's only window identity was dropped (resets_at %v, balance %v)",
				plan, snap.ResetsAt, snap.BalanceUSD)
		}
	}
	if snap := got["openai-codex"]; snap.ResetsAt == nil || !snap.ResetsAt.Equal(resetAt) {
		t.Errorf("openai-codex resets_at = %v, want %v", snap.ResetsAt, resetAt)
	}
	if snap := got["deepseek"]; snap.BalanceUSD == nil || *snap.BalanceUSD != 4.25 {
		t.Errorf("deepseek balance_usd = %v, want 4.25", snap.BalanceUSD)
	}
}

// A malformed monetary field degrades that field to unknown instead of dropping
// the whole line: the row still carries its percent, timestamp and window
// identity, and dropping it would lose a reading. resets_at already degrades
// this way, so the decode must not be stricter three fields later.
func TestTelemetryScanCacheAdmitsRowsWithMalformedMonetaryFields(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":37,"window_minutes":10080,"balance_usd":"n/a","source":"t"}`,
		`{"plan":"deepseek","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":12,"window_minutes":300,"cost_usd":{},"source":"t"}`,
		`{"plan":"antigravity","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":3,"window_minutes":300,"balance_usd":12.5,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	got, err := c.LatestRows(path)
	if err != nil {
		t.Fatal(err)
	}

	// The admitted-row count does not move: a malformed amount is unknown, not
	// a reason to lose the row.
	c.mu.Lock()
	sum, _, err := c.summaryLocked(path)
	c.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	admitted := 0
	for _, rows := range sum.plans {
		admitted += len(rows)
	}
	if admitted != 3 {
		t.Fatalf("admitted %d rows, want 3 (a malformed amount must not drop the row)", admitted)
	}

	if snap := got["openai-codex"]; snap == nil || snap.UsedPercent != 37 || snap.WindowMinutes != 10080 || !snap.Timestamp.Equal(base) || snap.BalanceUSD != nil {
		t.Errorf("openai-codex = %+v, want percent 37, window 10080, its timestamp, and an unknown balance", got["openai-codex"])
	}
	if snap := got["deepseek"]; snap == nil || snap.UsedPercent != 12 || snap.WindowMinutes != 300 || snap.UsedUSD != nil {
		t.Errorf("deepseek = %+v, want percent 12, window 300, and an unknown used cost", got["deepseek"])
	}
	if snap := got["antigravity"]; snap == nil || snap.BalanceUSD == nil || *snap.BalanceUSD != 12.5 {
		t.Errorf("antigravity = %+v, want the numeric balance 12.5", got["antigravity"])
	}
}

func TestResolveCacheDirSeparationAndReadOnlyFallback(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	cacheHome := filepath.Join(t.TempDir(), "cache-home")
	t.Setenv("TOKENBADGER_DB_DIR", dataDir)
	t.Setenv("TOKENBADGER_CACHE_DIR", "")
	t.Setenv("XDG_CACHE_HOME", cacheHome)

	if got, want := resolveCacheDir(), filepath.Join(cacheHome, "tokenbadger"); got != want {
		t.Fatalf("resolveCacheDir() = %q, want %q (must not use durable dir %q)", got, want, dataDir)
	}

	override := filepath.Join(t.TempDir(), "override-cache")
	t.Setenv("TOKENBADGER_CACHE_DIR", override)
	if got := resolveCacheDir(); got != override {
		t.Fatalf("resolveCacheDir() with TOKENBADGER_CACHE_DIR = %q, want %q", got, override)
	}

	// Read-only cache root degrades cleanly to in-memory-only scanning.
	roParent := filepath.Join(t.TempDir(), "ro")
	if err := os.MkdirAll(roParent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roParent, 0o700) })

	_, path, _ := telemetryCacheTmp(t)
	base := time.Date(2026, 10, 17, 13, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"deepseek","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":10,"balance_usd":5.0,"source":"t"}`,
	})
	c := NewTelemetryScanCache(filepath.Join(roParent, telemetryCacheDirName))
	if c.diskEnabled() && os.Geteuid() != 0 {
		t.Fatalf("expected diskEnabled() = false under read-only parent")
	}
	got, err := c.LatestRows(path)
	if err != nil {
		t.Fatalf("LatestRows under read-only cache dir: %v", err)
	}
	if got["deepseek"] == nil || got["deepseek"].UsedPercent != 10 {
		t.Fatalf("got = %+v, want deepseek row", got["deepseek"])
	}
}

func TestTelemetryScanCacheDefaultLimits(t *testing.T) {
	got := resolveQuotaCacheLimits(TelemetryCacheLimits{})
	if got.MaxBytes != defaultQuotaCacheMaxBytes {
		t.Fatalf("MaxBytes = %d, want %d", got.MaxBytes, defaultQuotaCacheMaxBytes)
	}
	if got.MaxAge != defaultQuotaCacheMaxAge {
		t.Fatalf("MaxAge = %v, want %v", got.MaxAge, defaultQuotaCacheMaxAge)
	}
	if got.KeepN != defaultQuotaCacheKeepN {
		t.Fatalf("KeepN = %d, want %d", got.KeepN, defaultQuotaCacheKeepN)
	}
}

func TestTelemetryScanCacheEvictsAgeKeepNAndMaxBytes(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"claude","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":25,"window_minutes":300,"source":"t"}`,
	})

	// Seed 4 pre-existing snapshots:
	// - expired: older than MaxAge
	// - old1, old2: within MaxAge, older than the newly persisted snapshot
	// - staleTmp: orphan temp file older than telemetryTempSweepAge
	expired := filepath.Join(cacheDir, "000000000000000000000000"+telemetrySnapshotSuffix)
	old1 := filepath.Join(cacheDir, "111111111111111111111111"+telemetrySnapshotSuffix)
	old2 := filepath.Join(cacheDir, "222222222222222222222222"+telemetrySnapshotSuffix)
	staleTmp := filepath.Join(cacheDir, telemetryTempPrefix+"orphan")

	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pad := make([]byte, 400)
	for i := range pad {
		pad[i] = ' '
	}
	for _, p := range []string{expired, old1, old2, staleTmp} {
		if err := os.WriteFile(p, pad, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	_ = os.Chtimes(expired, now.Add(-10*24*time.Hour), now.Add(-10*24*time.Hour))
	_ = os.Chtimes(old1, now.Add(-48*time.Hour), now.Add(-48*time.Hour))
	_ = os.Chtimes(old2, now.Add(-24*time.Hour), now.Add(-24*time.Hour))
	_ = os.Chtimes(staleTmp, now.Add(-2*telemetryTempSweepAge), now.Add(-2*telemetryTempSweepAge))

	// Measure exact serialized snapshot size for this path so MaxBytes
	// boundaries stay tight and meaningful regardless of TMPDIR path length.
	measureDir := filepath.Join(t.TempDir(), "measure")
	mc := NewTelemetryScanCacheWithLimits(measureDir, TelemetryCacheLimits{
		MaxAge:   7 * 24 * time.Hour,
		KeepN:    10,
		MaxBytes: 1 << 20,
	})
	if err := mc.Warm(path); err != nil {
		t.Fatalf("measure Warm failed: %v", err)
	}
	snapInfo, err := os.Stat(mc.snapshotPath(path))
	if err != nil {
		t.Fatalf("stat measured snapshot: %v", err)
	}
	snapSize := snapInfo.Size()
	keepTwoMaxBytes := snapSize + int64(len(pad)) + 16
	keepOneMaxBytes := snapSize + 16

	// Warm with KeepN=2 and MaxBytes = snapSize + 400B + 16B:
	// 1. expired and staleTmp are removed by age/orphan sweep.
	// 2. New snapshot + old2 (400B) + old1 (400B) = 3 files -> KeepN=2 evicts old1.
	// 3. New snapshot + old2 (400B) <= keepTwoMaxBytes -> both survive.
	c := NewTelemetryScanCacheWithLimits(cacheDir, TelemetryCacheLimits{
		MaxAge:   7 * 24 * time.Hour,
		KeepN:    2,
		MaxBytes: keepTwoMaxBytes,
	})
	if err := c.Warm(path); err != nil {
		t.Fatalf("Warm failed: %v", err)
	}
	for _, gone := range []string{expired, old1, staleTmp} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be evicted, err=%v", gone, err)
		}
	}
	for _, keep := range []string{old2, c.snapshotPath(path)} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to survive, err=%v", keep, err)
		}
	}

	// Now tighten MaxBytes to snapSize + 16B via a fresh cache instance and prune:
	// old2 (400B) must be evicted, leaving only the newest snapshot.
	c2 := NewTelemetryScanCacheWithLimits(cacheDir, TelemetryCacheLimits{
		MaxAge:   7 * 24 * time.Hour,
		KeepN:    10,
		MaxBytes: keepOneMaxBytes,
	})
	if removed := c2.prune(time.Now()); removed != 1 {
		t.Fatalf("prune removed %d, want 1", removed)
	}
	if _, err := os.Stat(old2); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be evicted by MaxBytes, err=%v", old2, err)
	}
	if _, err := os.Stat(c.snapshotPath(path)); err != nil {
		t.Fatalf("expected newest snapshot to survive MaxBytes, err=%v", err)
	}
}

func TestTelemetryScanCacheLoadFromDiskRefreshesActiveMtime(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	writeTelemetryAt(t, path, []string{
		`{"plan":"claude","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":30,"window_minutes":300,"source":"t"}`,
	})
	c1 := NewTelemetryScanCache(cacheDir)
	if err := c1.Warm(path); err != nil {
		t.Fatal(err)
	}
	snapPath := c1.snapshotPath(path)
	twoDaysAgo := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(snapPath, twoDaysAgo, twoDaysAgo); err != nil {
		t.Fatal(err)
	}

	// Reload in a fresh cache instance: loadFromDisk should refresh mtime so active snapshots do not age out.
	c2 := NewTelemetryScanCacheWithLimits(cacheDir, TelemetryCacheLimits{
		MaxAge:   7 * 24 * time.Hour,
		KeepN:    10,
		MaxBytes: 1 << 20,
	})
	if _, err := c2.LatestRows(path); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(st.ModTime()) > time.Hour {
		t.Fatalf("expected active snapshot mtime to be refreshed on loadFromDisk, got %v", st.ModTime())
	}
}

func TestTelemetryScanCacheBoundsLargeHistory(t *testing.T) {
	_, path, cacheDir := telemetryCacheTmp(t)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	total := telemetryCompactThreshold + 1000
	lines := make([]string, 0, total+1)
	var lastRealTS time.Time
	for i := 0; i < total; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		lastRealTS = ts
		pct := float64(i % 100)
		lines = append(lines, fmt.Sprintf(`{"plan":"openai-codex","timestamp":"%s","used_percent":%.0f,"window_minutes":300,"source":"t"}`, ts.Format(time.RFC3339), pct))
	}
	sentinelTS := lastRealTS.Add(time.Minute)
	lines = append(lines, fmt.Sprintf(`{"plan":"openai-codex","timestamp":"%s","used_percent":0,"source":"t","raw_text":"⚠"}`, sentinelTS.Format(time.RFC3339)))
	writeTelemetryAt(t, path, lines)

	c := NewTelemetryScanCache(cacheDir)
	lastSuccess, err := c.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !lastSuccess["openai-codex"].Equal(lastRealTS) {
		t.Fatalf("lastSuccess = %v, want %v", lastSuccess["openai-codex"], lastRealTS)
	}
	latest, err := c.LatestRows(path)
	if err != nil {
		t.Fatal(err)
	}
	if latest["openai-codex"] == nil || !latest["openai-codex"].Timestamp.Equal(sentinelTS) {
		t.Fatalf("latest = %+v, want sentinel at %v", latest["openai-codex"], sentinelTS)
	}
	series, err := c.WindowSeriesForPlan(path, "openai-codex", time.Time{}, MaxWindowSeriesPoints)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) > MaxWindowSeriesPoints {
		t.Fatalf("unexpected series shape: %+v", series)
	}
	gotLastPt := series[0].Points[len(series[0].Points)-1]
	if gotLastPt.Timestamp != lastRealTS.UTC().Format(time.RFC3339) {
		t.Fatalf("newest series point = %q, want %q", gotLastPt.Timestamp, lastRealTS.UTC().Format(time.RFC3339))
	}

	c.mu.Lock()
	keptRows := len(c.entries[filepath.Clean(path)].plans["openai-codex"])
	c.mu.Unlock()
	if keptRows >= telemetryCompactThreshold {
		t.Fatalf("expected bounded in-memory rows < %d, got %d", telemetryCompactThreshold, keptRows)
	}

	// Reload from persisted v5 snapshot.
	c2 := NewTelemetryScanCache(cacheDir)
	lastSuccess2, err := c2.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !lastSuccess2["openai-codex"].Equal(lastRealTS) {
		t.Fatalf("reloaded lastSuccess = %v, want %v", lastSuccess2["openai-codex"], lastRealTS)
	}
}

func BenchmarkTelemetryScanCacheColdScan(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	now := time.Now().UTC().Truncate(time.Second)
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		ts := now.Add(-time.Duration(2000-i) * time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&sb, `{"plan":"claude","timestamp":%q,"used_percent":15,"window_minutes":300,"resets_at":%q,"windows":[{"label":"5h","used_percent":15,"window_minutes":300,"resets_at":%q}]}`+"\n", ts, ts, ts)
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := NewTelemetryScanCache("")
		if _, err := c.LastSuccessfulReadings(path); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIsQuotaReadingRow(b *testing.B) {
	now := time.Now().UTC()
	row := telemetryRow{
		Plan:          "claude",
		Timestamp:     now,
		UsedPercent:   12,
		WindowMinutes: 300,
		Windows: []telemetryWindow{
			{Label: "5h", UsedPercent: 12, WindowMinutes: 300},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !isQuotaReadingRow(row) {
			b.Fatal("expected reading")
		}
	}
}
