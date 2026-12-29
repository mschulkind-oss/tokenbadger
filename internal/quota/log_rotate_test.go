package quota

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type noopProber struct{}

func (noopProber) Probe(context.Context, *Plan) (*QuotaSnapshot, error) {
	return nil, fmt.Errorf("noop")
}

func TestRotateTelemetryLogAndPruneArchives(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dir)
	reg, err := NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, noopProber{})
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetTelemetryLogLimits(350, 2)

	// Pre-seed a stray .3 archive to verify retention pruning cleans it up.
	stray := tr.TelemetryLogPath() + ".3"
	if err := os.WriteFile(stray, []byte("old\n"), 0o644); err != nil {
		t.Fatalf("write stray archive: %v", err)
	}

	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 12; i++ {
		err := tr.appendTelemetry(&QuotaSnapshot{
			Plan:          "openai-codex",
			Timestamp:     base.Add(time.Duration(i) * time.Minute),
			UsedPercent:   float64(i),
			WindowMinutes: 300,
			Source:        "test",
		})
		if err != nil {
			t.Fatalf("appendTelemetry(%d): %v", i, err)
		}
	}

	if _, err := os.Stat(tr.TelemetryLogPath()); err != nil {
		t.Fatalf("active telemetry log missing: %v", err)
	}
	if _, err := os.Stat(tr.TelemetryLogPath() + ".1"); err != nil {
		t.Fatalf("expected .1 archive: %v", err)
	}
	if _, err := os.Stat(tr.TelemetryLogPath() + ".2"); err != nil {
		t.Fatalf("expected .2 archive: %v", err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Fatalf("expected .3 archive to be pruned, stat err=%v", err)
	}
}

func TestRotateProbeDebugLogAndPruneArchives(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dir)
	reg, err := NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, noopProber{})
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetProbeDebugLogLimits(350, 2)

	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 12; i++ {
		err := tr.appendProbeDebug(&ProbeDebugRecord{
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Kind:      ProbeDebugKindTickSummary,
			Plan:      "openai-codex",
			Success:   true,
		})
		if err != nil {
			t.Fatalf("appendProbeDebug(%d): %v", i, err)
		}
	}

	if _, err := os.Stat(tr.ProbeDebugLogPath()); err != nil {
		t.Fatalf("active debug log missing: %v", err)
	}
	if _, err := os.Stat(tr.ProbeDebugLogPath() + ".1"); err != nil {
		t.Fatalf("expected .1 archive: %v", err)
	}
	if _, err := os.Stat(tr.ProbeDebugLogPath() + ".2"); err != nil {
		t.Fatalf("expected .2 archive: %v", err)
	}
	if _, err := os.Stat(tr.ProbeDebugLogPath() + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected .3 archive to be pruned, stat err=%v", err)
	}
}

func TestIncrementalReadersAcrossLogRotation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dir)
	reg, err := NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, noopProber{})
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetTelemetryLogLimits(500, 1)
	tr.SetProbeDebugLogLimits(500, 1)

	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		ts := now.Add(-time.Duration(10-i) * time.Minute)
		if err := tr.appendTelemetry(&QuotaSnapshot{
			Plan:          "openai-codex",
			Timestamp:     ts,
			UsedPercent:   float64(10 + i),
			WindowMinutes: 300,
			Source:        "test",
		}); err != nil {
			t.Fatalf("appendTelemetry: %v", err)
		}
		if err := tr.appendProbeDebug(&ProbeDebugRecord{
			Timestamp: ts,
			Kind:      ProbeDebugKindTickSummary,
			Plan:      "openai-codex",
			Success:   true,
		}); err != nil {
			t.Fatalf("appendProbeDebug: %v", err)
		}
	}

	cache := NewTelemetryScanCache(filepath.Join(dir, "quota-cache"))
	latestBefore, err := cache.LatestRows(tr.TelemetryLogPath())
	if err != nil {
		t.Fatalf("LatestRows before rotation: %v", err)
	}
	if got := latestBefore["openai-codex"]; got == nil || got.UsedPercent != 12 {
		t.Fatalf("before rotation latest = %+v, want 12", got)
	}
	reportBefore := PlanHealthReportForDir(dir, now)
	if len(reportBefore.Health) == 0 {
		t.Fatalf("expected plan health before rotation")
	}

	// Force rotation on both logs by writing additional rows past the 500B cap.
	for i := 3; i < 10; i++ {
		ts := now.Add(-time.Duration(10-i) * time.Minute)
		if err := tr.appendTelemetry(&QuotaSnapshot{
			Plan:          "openai-codex",
			Timestamp:     ts,
			UsedPercent:   float64(10 + i),
			WindowMinutes: 300,
			Source:        "test",
		}); err != nil {
			t.Fatalf("appendTelemetry post-rotate: %v", err)
		}
		if err := tr.appendProbeDebug(&ProbeDebugRecord{
			Timestamp: ts,
			Kind:      ProbeDebugKindTickSummary,
			Plan:      "openai-codex",
			Success:   true,
		}); err != nil {
			t.Fatalf("appendProbeDebug post-rotate: %v", err)
		}
	}

	if _, err := os.Stat(tr.TelemetryLogPath() + ".1"); err != nil {
		t.Fatalf("expected rotated telemetry .1 archive: %v", err)
	}
	if _, err := os.Stat(tr.ProbeDebugLogPath() + ".1"); err != nil {
		t.Fatalf("expected rotated debug .1 archive: %v", err)
	}

	latestAfter, err := cache.LatestRows(tr.TelemetryLogPath())
	if err != nil {
		t.Fatalf("LatestRows after rotation: %v", err)
	}
	if got := latestAfter["openai-codex"]; got == nil || got.UsedPercent != 19 {
		t.Fatalf("after rotation latest = %+v, want 19", got)
	}
	scansAfterRotation := cache.scanCount
	// Unchanged subsequent read must not rescan.
	if _, err := cache.LatestRows(tr.TelemetryLogPath()); err != nil {
		t.Fatalf("LatestRows unchanged after rotation: %v", err)
	}
	if cache.scanCount != scansAfterRotation {
		t.Fatalf("unchanged read after rotation rescanned: %d -> %d", scansAfterRotation, cache.scanCount)
	}

	reportAfter := PlanHealthReportForDir(dir, now)
	if len(reportAfter.Health) == 0 {
		t.Fatalf("expected plan health after rotation")
	}
}

func TestPruneStaleLegacySessionCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dir)
	stalePath := filepath.Join(dir, legacySessionCacheFilename)
	if err := os.WriteFile(stalePath, []byte(`{"stale":true}`), 0o644); err != nil {
		t.Fatalf("write stale cache: %v", err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stalePath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes stale cache: %v", err)
	}

	reg, err := NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, noopProber{})
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("expected NewTracker to prune stale quota_session_cache.json, err=%v", err)
	}

	// A fresh file is not pruned, then becomes eligible once aged and Tick runs.
	if err := os.WriteFile(stalePath, []byte(`{"fresh":true}`), 0o644); err != nil {
		t.Fatalf("write fresh cache: %v", err)
	}
	if PruneStaleLegacySessionCache(dir, DefaultLegacySessionCacheMaxAge) {
		t.Fatal("fresh quota_session_cache.json should not be pruned")
	}
	if err := os.Chtimes(stalePath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes aged cache: %v", err)
	}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("expected Tick to prune stale quota_session_cache.json, err=%v", err)
	}
}

func TestEnforceQuotaCacheLimits(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("p%d%s", i, telemetrySnapshotSuffix)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(`{"version":5}`), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		mt := now.Add(-time.Duration(4-i) * time.Hour)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
	}
	removed := EnforceQuotaCacheLimits(dir, TelemetryCacheLimits{KeepN: 2, MaxAge: 30 * 24 * time.Hour, MaxBytes: 1 << 20})
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
}

func TestRotateJSONLFilePrunesOversizedArchiveBudget(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "quota_telemetry.jsonl")

	// Simulate a pre-existing oversized .1 archive (500 bytes) when maxBytes=100, maxArchives=2 (budget=400).
	if err := os.WriteFile(logPath+".1", make([]byte, 500), 0o644); err != nil {
		t.Fatalf("write oversized .1: %v", err)
	}
	if err := os.WriteFile(logPath, make([]byte, 100), 0o644); err != nil {
		t.Fatalf("write active: %v", err)
	}

	if err := rotateJSONLFile(logPath, 100, 2); err != nil {
		t.Fatalf("rotateJSONLFile: %v", err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected .1 archive retained: %v", err)
	}
	if _, err := os.Stat(logPath + ".2"); !os.IsNotExist(err) {
		t.Fatalf("expected oversized .2 archive pruned by byte budget, err=%v", err)
	}
}

func TestRotateJSONLFilePrunesOversizedArchiveBeforeRotation(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "quota_telemetry.jsonl")

	// Pre-existing oversized .1 archive (500 bytes) while active file is below maxBytes=100 (budget=400).
	if err := os.WriteFile(logPath+".1", make([]byte, 500), 0o644); err != nil {
		t.Fatalf("write oversized .1: %v", err)
	}
	if err := os.WriteFile(logPath, make([]byte, 40), 0o644); err != nil {
		t.Fatalf("write active: %v", err)
	}

	if err := rotateJSONLFile(logPath, 100, 2); err != nil {
		t.Fatalf("rotateJSONLFile: %v", err)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("expected active log retained: %v", err)
	}
	if _, err := os.Stat(logPath + ".1"); !os.IsNotExist(err) {
		t.Fatalf("expected oversized .1 archive pruned before rotation, err=%v", err)
	}
}
