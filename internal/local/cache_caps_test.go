package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAccountingCacheDefaultLimits(t *testing.T) {
	got := resolveAccountingCacheLimits(CacheLimits{})
	if got.MaxBytes != DefaultAccountingCacheMaxBytes {
		t.Fatalf("MaxBytes = %d, want %d", got.MaxBytes, DefaultAccountingCacheMaxBytes)
	}
	if got.MaxAge != DefaultAccountingCacheMaxAge {
		t.Fatalf("MaxAge = %v, want %v", got.MaxAge, DefaultAccountingCacheMaxAge)
	}
	if got.KeepN != DefaultAccountingCacheKeepN {
		t.Fatalf("KeepN = %d, want %d", got.KeepN, DefaultAccountingCacheKeepN)
	}
}

func TestAccountingCachePruneAgeAndOrphanTemps(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	expired := filepath.Join(dir, "expired.json")
	fresh := filepath.Join(dir, "fresh.json")
	staleTmp := filepath.Join(dir, accountingTempPrefix+"stale")
	freshTmp := filepath.Join(dir, accountingTempPrefix+"fresh")
	otherFile := filepath.Join(dir, "notes.txt")
	subDir := filepath.Join(dir, "subdir")

	for _, p := range []string{expired, fresh, staleTmp, freshTmp, otherFile} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	maxAge := 7 * 24 * time.Hour
	oldTime := now.Add(-maxAge - time.Minute)
	staleTmpTime := now.Add(-accountingTempSweepAge - time.Minute)

	for _, tc := range []struct {
		path string
		at   time.Time
	}{
		{expired, oldTime},
		{otherFile, oldTime},
		{fresh, now.Add(-time.Hour)},
		{staleTmp, staleTmpTime},
		{freshTmp, now.Add(-time.Minute)},
	} {
		if err := os.Chtimes(tc.path, tc.at, tc.at); err != nil {
			t.Fatal(err)
		}
	}

	removed := pruneAccountingCache(dir, CacheLimits{MaxAge: maxAge, KeepN: 100, MaxBytes: 1 << 20}, now)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	for _, gone := range []string{expired, staleTmp} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, stat err = %v", gone, err)
		}
	}
	for _, keep := range []string{fresh, freshTmp, otherFile, subDir} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to survive, stat err = %v", keep, err)
		}
	}
}

func TestAccountingCachePruneKeepNAndMaxBytes(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	// Create 5 cache files of 100 bytes each with staggered mtimes (f0 oldest, f4 newest).
	payload := make([]byte, 100)
	for i := range payload {
		payload[i] = 'a'
	}
	for i := 0; i < 5; i++ {
		p := filepath.Join(dir, "f"+string(rune('0'+i))+".json")
		if err := os.WriteFile(p, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-time.Duration(5-i) * time.Minute)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// KeepN=3 evicts f0 and f1; MaxBytes=250 then evicts f2, leaving f3 and f4 (200 bytes).
	removed := pruneAccountingCache(dir, CacheLimits{
		MaxAge:   24 * time.Hour,
		KeepN:    3,
		MaxBytes: 250,
	}, now)
	if removed != 3 {
		t.Fatalf("removed = %d, want 3", removed)
	}
	for _, gone := range []string{"f0.json", "f1.json", "f2.json"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be evicted, err=%v", gone, err)
		}
	}
	for _, keep := range []string{"f3.json", "f4.json"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Fatalf("expected %s to survive, err=%v", keep, err)
		}
	}
}

func TestScanEnforcesAccountingCacheCapsAndRefreshesActiveHits(t *testing.T) {
	home := t.TempDir()
	sessPath := filepath.Join(home, "pi/agent/sessions/active.jsonl")
	qaSession(t, sessPath, "active", 42)
	cacheDir := filepath.Join(t.TempDir(), "accounting-cache")

	// First scan populates the active session's cache entries.
	r1 := Scan(Options{
		Homes:      []Home{{Path: home, Label: "fixture"}},
		NoDefaults: true,
		CacheDir:   cacheDir,
	})
	if len(r1.Observations) != 1 {
		t.Fatalf("setup scan: want 1 observation, got %d", len(r1.Observations))
	}

	// Age the active cache files to 2 days old (older than cacheTouchInterval, younger than MaxAge=7d).
	twoDaysAgo := time.Now().Add(-48 * time.Hour)
	ents, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) == 0 {
		t.Fatal("expected cache files after first scan")
	}
	for _, ent := range ents {
		p := filepath.Join(cacheDir, ent.Name())
		if err := os.Chtimes(p, twoDaysAgo, twoDaysAgo); err != nil {
			t.Fatal(err)
		}
	}

	// Plant an abandoned cache file older than MaxAge=7d.
	abandoned := filepath.Join(cacheDir, "abandoned-session.json")
	if err := os.WriteFile(abandoned, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tenDaysAgo := time.Now().Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(abandoned, tenDaysAgo, tenDaysAgo); err != nil {
		t.Fatal(err)
	}

	// Second scan should hit the active cache (refreshing its mtime) and evict the abandoned file.
	r2 := Scan(Options{
		Homes:       []Home{{Path: home, Label: "fixture"}},
		NoDefaults:  true,
		CacheDir:    cacheDir,
		CacheLimits: CacheLimits{MaxAge: 7 * 24 * time.Hour, KeepN: 100, MaxBytes: 1 << 20},
	})
	if r2.Collection.PartialsReused != 1 {
		t.Fatalf("expected partial cache hit, got %+v", r2.Collection)
	}
	if _, err := os.Stat(abandoned); !os.IsNotExist(err) {
		t.Fatalf("expected abandoned cache file to be evicted, err=%v", err)
	}
	for _, ent := range ents {
		if !strings.HasSuffix(ent.Name(), "-partial.json") {
			continue
		}
		st, err := os.Stat(filepath.Join(cacheDir, ent.Name()))
		if err != nil {
			t.Fatalf("expected active partial cache file %s to survive, err=%v", ent.Name(), err)
		}
		if time.Since(st.ModTime()) > time.Hour {
			t.Fatalf("expected active partial cache file %s mtime to be refreshed on hit, got %v", ent.Name(), st.ModTime())
		}
	}
}

func TestEnforceCacheLimits(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		p := filepath.Join(dir, "entry-"+string(rune('0'+i))+".json")
		if err := os.WriteFile(p, []byte(`{"ok":true}`), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	removed := EnforceCacheLimits(dir, CacheLimits{KeepN: 1, MaxAge: 30 * 24 * time.Hour, MaxBytes: 1 << 20})
	if removed != 2 {
		t.Fatalf("EnforceCacheLimits removed = %d, want 2", removed)
	}
}
