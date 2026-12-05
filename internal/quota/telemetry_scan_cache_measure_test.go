package quota

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// TestTelemetryScanCacheLiveSizedCost is a manual harness that measures where
// the telemetry scan cache spends its time against a live-sized telemetry log,
// so the snapshot reload cost can be compared with the cold full scan and the
// warm in-memory read. It exists to answer "does the persisted snapshot pay for
// itself on a fresh process?" (item 24); see
// docs/qa/telemetry-snapshot-reload-cost.md for the recorded numbers and the
// decision they justify.
//
// It runs a single mode selected by TELEMETRY_MEASURE_MODE against
// TELEMETRY_MEASURE_SRC and prints one MEASURE line, then skips unless both are
// set, so the ordinary suite is unaffected. Each mode is meant to be launched
// in its OWN `go test` process (a distinct OS process), which is the only way
// to measure a genuine fresh-process snapshot reload rather than an in-process
// re-read of an already-warm cache.
//
// Modes:
//
//	coldscan    fresh in-memory-only cache, one full source scan
//	persist     read (cold scan or snapshot load) that writes the snapshot, then
//	            one forced re-persist timed alone
//	reload      fresh process loading the snapshot a prior persist wrote
//	warm        N reads on one already-warm in-process cache
//	staleappend append one small row, then a fresh process loads the now-stale
//	            snapshot and consumes the appended tail
func TestTelemetryScanCacheLiveSizedCost(t *testing.T) {
	src := os.Getenv("TELEMETRY_MEASURE_SRC")
	mode := os.Getenv("TELEMETRY_MEASURE_MODE")
	if src == "" || mode == "" {
		t.Skip("set TELEMETRY_MEASURE_SRC and TELEMETRY_MEASURE_MODE to run the cost harness")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("TELEMETRY_MEASURE_SRC: %v", err)
	}
	cacheDir := os.Getenv("TELEMETRY_MEASURE_CACHE")
	switch mode {
	case "coldscan":
		measureColdScan(t, src)
	case "persist":
		measurePersist(t, src, cacheDir)
	case "reload":
		measureReload(t, src, cacheDir)
	case "warm":
		measureWarm(t, src)
	case "staleappend":
		measureStaleAppend(t, src, cacheDir)
	default:
		t.Fatalf("unknown TELEMETRY_MEASURE_MODE %q", mode)
	}
}

func measureColdScan(t *testing.T, src string) {
	t.Helper()
	// An empty cache dir disables disk persistence, so this times the scan
	// alone with no snapshot write or read in the path.
	c := NewTelemetryScanCache("")
	start := time.Now()
	if _, err := c.LastSuccessfulReadings(src); err != nil {
		t.Fatal(err)
	}
	d := time.Since(start)
	fmt.Printf("MEASURE mode=coldscan src_bytes=%d scans=%d dur_ms=%.1f\n", fileSize(t, src), c.scanCount, ms(d))
}

func measurePersist(t *testing.T, src, cacheDir string) {
	t.Helper()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	c := NewTelemetryScanCache(cacheDir)
	if !c.diskEnabled() {
		t.Fatalf("cache dir %q is not enabled; snapshots cannot be written", cacheDir)
	}
	start := time.Now()
	if _, err := c.LastSuccessfulReadings(src); err != nil {
		t.Fatal(err)
	}
	readPlusPersist := time.Since(start)
	path := filepath.Clean(src)
	e := c.entries[path]
	if e == nil {
		t.Fatalf("no summary for %q after read", path)
	}
	// Time the snapshot write alone: force one more persist of the same
	// summary (havePersisted=false bypasses the staleness/min-delta gate).
	e.havePersisted = false
	start = time.Now()
	c.persistLocked(path, e)
	persist := time.Since(start)
	sp := c.snapshotPath(path)
	fi, err := os.Stat(sp)
	if err != nil {
		t.Fatalf("snapshot not written: %v", err)
	}
	fmt.Printf("MEASURE mode=persist snapshot_bytes=%d persist_ms=%.1f read_plus_persist_ms=%.1f snapshot_path=%s\n",
		fi.Size(), ms(persist), ms(readPlusPersist), sp)
}

func measureReload(t *testing.T, src, cacheDir string) {
	t.Helper()
	c := NewTelemetryScanCache(cacheDir)
	if !c.diskEnabled() {
		t.Fatalf("cache dir %q is not enabled", cacheDir)
	}
	path := filepath.Clean(src)
	sp := c.snapshotPath(path)
	off := snapshotOffset(t, sp)
	size := fileSize(t, src)
	start := time.Now()
	if _, err := c.LastSuccessfulReadings(src); err != nil {
		t.Fatal(err)
	}
	d := time.Since(start)
	fmt.Printf("MEASURE mode=reload snapshot_bytes=%d snapshot_offset=%d src_bytes=%d tail_bytes=%d scans=%d dur_ms=%.1f\n",
		fileSize(t, sp), off, size, size-off, c.scanCount, ms(d))
}

func measureWarm(t *testing.T, src string) {
	t.Helper()
	c := NewTelemetryScanCache("")
	if _, err := c.LastSuccessfulReadings(src); err != nil {
		t.Fatal(err)
	}
	const n = 25
	durs := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		start := time.Now()
		if _, err := c.LastSuccessfulReadings(src); err != nil {
			t.Fatal(err)
		}
		durs = append(durs, time.Since(start))
	}
	printSpread("warm", durs, fmt.Sprintf("src_bytes=%d scans=%d", fileSize(t, src), c.scanCount))
}

func measureStaleAppend(t *testing.T, src, cacheDir string) {
	t.Helper()
	// One realistic row, far below telemetryCachePersistMinDelta, so the
	// on-disk snapshot is stale by a small append and reload must consume the
	// tail without re-persisting.
	row := `{"plan":"deepseek","timestamp":"2026-10-17T23:59:59Z","used_percent":1,"window_minutes":10080}`
	f, err := os.OpenFile(src, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(row + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	c := NewTelemetryScanCache(cacheDir)
	if !c.diskEnabled() {
		t.Fatalf("cache dir %q is not enabled", cacheDir)
	}
	path := filepath.Clean(src)
	off := snapshotOffset(t, c.snapshotPath(path))
	size := fileSize(t, src)
	start := time.Now()
	if _, err := c.LastSuccessfulReadings(src); err != nil {
		t.Fatal(err)
	}
	d := time.Since(start)
	fmt.Printf("MEASURE mode=staleappend append_bytes=%d snapshot_offset=%d src_bytes=%d tail_bytes=%d scans=%d dur_ms=%.1f\n",
		len(row)+1, off, size, size-off, c.scanCount, ms(d))
}

// snapshotOffset reads the covered source offset from a snapshot file, or -1
// when none exists. Used only by the measurement harness for reporting.
func snapshotOffset(t *testing.T, sp string) int64 {
	t.Helper()
	b, err := os.ReadFile(sp)
	if err != nil {
		return -1
	}
	var d telemetrySummaryDisk
	if json.Unmarshal(b, &d) != nil {
		return -1
	}
	return d.Offset
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000.0 }

func printSpread(mode string, durs []time.Duration, extra string) {
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
	var sum time.Duration
	for _, d := range durs {
		sum += d
	}
	p50 := durs[len(durs)/2]
	fmt.Printf("MEASURE mode=%s n=%d min_ms=%.2f p50_ms=%.2f max_ms=%.2f mean_ms=%.2f %s\n",
		mode, len(durs), ms(durs[0]), ms(p50), ms(durs[len(durs)-1]), ms(sum/time.Duration(len(durs))), extra)
}
