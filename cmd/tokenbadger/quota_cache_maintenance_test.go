package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunCacheMaintenanceCleansActiveAndLegacyDirs(t *testing.T) {
	durableDir := t.TempDir()
	cacheRoot := t.TempDir()
	legacyDataDir := t.TempDir()

	// Seed stale quota_session_cache.json in both durableDir and legacyDataDir.
	oldTime := time.Now().Add(-48 * time.Hour)
	for _, d := range []string{durableDir, legacyDataDir} {
		p := filepath.Join(d, "quota_session_cache.json")
		if err := os.WriteFile(p, []byte(`{"legacy":true}`), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}

	// Seed expired accounting-cache and quota-cache entries in cacheRoot and legacyDataDir.
	expiredTime := time.Now().Add(-45 * 24 * time.Hour)
	for _, base := range []string{cacheRoot, legacyDataDir} {
		acDir := filepath.Join(base, "accounting-cache")
		if err := os.MkdirAll(acDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", acDir, err)
		}
		acFile := filepath.Join(acDir, "expired.json")
		if err := os.WriteFile(acFile, []byte(`{}`), 0o644); err != nil {
			t.Fatalf("write %s: %v", acFile, err)
		}
		if err := os.Chtimes(acFile, expiredTime, expiredTime); err != nil {
			t.Fatalf("chtimes %s: %v", acFile, err)
		}

		qcDir := filepath.Join(base, "quota-cache")
		if err := os.MkdirAll(qcDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", qcDir, err)
		}
		qcFile := filepath.Join(qcDir, "expired-telemetry-summary.json")
		if err := os.WriteFile(qcFile, []byte(`{}`), 0o644); err != nil {
			t.Fatalf("write %s: %v", qcFile, err)
		}
		if err := os.Chtimes(qcFile, expiredTime, expiredTime); err != nil {
			t.Fatalf("chtimes %s: %v", qcFile, err)
		}
	}

	runCacheMaintenance(durableDir, cacheRoot, legacyDataDir)

	for _, d := range []string{durableDir, legacyDataDir} {
		if _, err := os.Stat(filepath.Join(d, "quota_session_cache.json")); !os.IsNotExist(err) {
			t.Fatalf("expected stale quota_session_cache.json in %s to be pruned, err=%v", d, err)
		}
	}
	for _, base := range []string{cacheRoot, legacyDataDir} {
		if _, err := os.Stat(filepath.Join(base, "accounting-cache", "expired.json")); !os.IsNotExist(err) {
			t.Fatalf("expected expired accounting-cache entry in %s to be pruned, err=%v", base, err)
		}
		if _, err := os.Stat(filepath.Join(base, "quota-cache", "expired-telemetry-summary.json")); !os.IsNotExist(err) {
			t.Fatalf("expected expired quota-cache entry in %s to be pruned, err=%v", base, err)
		}
	}

	// Doctor checks on rotated / empty active logs must not crash.
	if err := os.WriteFile(filepath.Join(durableDir, "quota_telemetry.jsonl"), nil, 0o644); err != nil {
		t.Fatalf("write empty telemetry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(durableDir, "quota_probe_debug.jsonl"), nil, 0o644); err != nil {
		t.Fatalf("write empty debug: %v", err)
	}
	if res := checkTelemetryLogs(durableDir); res.Status == "" {
		t.Fatal("checkTelemetryLogs returned empty status")
	}
	if res := checkQuotaGaps(durableDir); res.Status == "" {
		t.Fatal("checkQuotaGaps returned empty status")
	}
}
