package activity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestCoordinatedClaudeUsage_DeduplicatesAcrossCallers(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":42,"resets_at":"2026-12-20T10:00:00Z"},"seven_day":{"utilization":18,"resets_at":"2026-12-25T00:00:00Z"}}`))
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	opts := ClaudeCoordOptions{
		CacheDir:    cacheDir,
		BrokerCache: filepath.Join(t.TempDir(), "missing-broker-cache.json"),
		MinInterval: 5 * time.Minute,
	}

	// Caller 1 (e.g. tokenbadger.service) hits upstream once.
	resp1, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now, srv.Client(), opts)
	if err != nil {
		t.Fatalf("caller 1 error: %v", err)
	}
	if resp1.Status != 200 || len(resp1.Windows) == 0 {
		t.Fatalf("caller 1 unexpected response: status=%d windows=%d", resp1.Status, len(resp1.Windows))
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after caller 1 = %d, want 1", hits.Load())
	}

	// Caller 2 (e.g. tokenbadger-activity.service) 30s later reuses shared cache with 0 upstream calls.
	resp2, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now.Add(30*time.Second), srv.Client(), opts)
	if err != nil {
		t.Fatalf("caller 2 error: %v", err)
	}
	if resp2.Status != 200 || len(resp2.Windows) == 0 {
		t.Fatalf("caller 2 unexpected response: status=%d windows=%d", resp2.Status, len(resp2.Windows))
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after caller 2 = %d, want 1 (shared cache must deduplicate)", hits.Load())
	}

	// After MinInterval (5m) elapses, next call refreshes upstream.
	resp3, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now.Add(5*time.Minute+time.Second), srv.Client(), opts)
	if err != nil {
		t.Fatalf("caller 3 error: %v", err)
	}
	if resp3.Status != 200 || hits.Load() != 2 {
		t.Fatalf("after TTL: status=%d hits=%d, want status=200 hits=2", resp3.Status, hits.Load())
	}
}

func TestCoordinatedClaudeUsage_Shares429BackoffAcrossCallers(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	opts := ClaudeCoordOptions{
		CacheDir:    cacheDir,
		BrokerCache: filepath.Join(t.TempDir(), "missing-broker-cache.json"),
		MinInterval: 5 * time.Minute,
	}

	// Caller 1 gets 429 with Retry-After: 0 -> coordinator enforces >= 5m shared backoff.
	resp1, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now, srv.Client(), opts)
	if err != nil {
		t.Fatalf("caller 1 error: %v", err)
	}
	if resp1.Status != http.StatusTooManyRequests {
		t.Fatalf("caller 1 status = %d, want 429", resp1.Status)
	}
	if resp1.RetryAfter == nil || *resp1.RetryAfter < 300 {
		t.Fatalf("caller 1 RetryAfter = %v, want >= 300s floor on 429 with Retry-After: 0", resp1.RetryAfter)
	}

	// Caller 2 arrives 2 minutes later -> must NOT hit upstream; receives coordinated 429 + remaining backoff.
	resp2, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now.Add(2*time.Minute), srv.Client(), opts)
	if err != nil {
		t.Fatalf("caller 2 error: %v", err)
	}
	if resp2.Status != http.StatusTooManyRequests {
		t.Fatalf("caller 2 status = %d, want 429", resp2.Status)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits during shared 429 backoff = %d, want 1", hits.Load())
	}
	if resp2.RetryAfter == nil || *resp2.RetryAfter < 170 || *resp2.RetryAfter > 190 {
		t.Fatalf("caller 2 RetryAfter = %v, want ~180s remaining", resp2.RetryAfter)
	}
}

func TestCoordinatedClaudeUsage_DelegatesToBrokerCacheAndBackoff(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)

	t.Run("broker fresh payload avoids upstream call", func(t *testing.T) {
		brokerPath := filepath.Join(t.TempDir(), "usage-cache.json")
		doc := map[string]any{
			"observed_at":      now.Add(-90 * time.Second).Format(time.RFC3339),
			"consecutive_429s": 0,
			"body":             json.RawMessage(`{"five_hour":{"utilization":55,"resets_at":"2026-12-20T10:00:00Z"}}`),
		}
		raw, _ := json.Marshal(doc)
		if err := os.WriteFile(brokerPath, raw, 0600); err != nil {
			t.Fatal(err)
		}

		resp, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    t.TempDir(),
			BrokerCache: brokerPath,
			MinInterval: 5 * time.Minute,
		})
		if err != nil {
			t.Fatalf("broker fresh error: %v", err)
		}
		if resp.Status != 200 || len(resp.Windows) == 0 {
			t.Fatalf("broker fresh response: status=%d windows=%d", resp.Status, len(resp.Windows))
		}
		if hits.Load() != 0 {
			t.Fatalf("upstream hits = %d, want 0 when broker cache is fresh", hits.Load())
		}
	})

	t.Run("broker active 429 backoff suppresses upstream call", func(t *testing.T) {
		brokerPath := filepath.Join(t.TempDir(), "usage-cache.json")
		doc := map[string]any{
			"observed_at":      now.Add(-90 * time.Minute).Format(time.RFC3339),
			"backoff_until":    now.Add(6 * time.Minute).Format(time.RFC3339),
			"consecutive_429s": 9,
		}
		raw, _ := json.Marshal(doc)
		if err := os.WriteFile(brokerPath, raw, 0600); err != nil {
			t.Fatal(err)
		}

		resp, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok-a", now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    t.TempDir(),
			BrokerCache: brokerPath,
			MinInterval: 5 * time.Minute,
		})
		if err != nil {
			t.Fatalf("broker backoff error: %v", err)
		}
		if resp.Status != http.StatusTooManyRequests {
			t.Fatalf("broker backoff status = %d, want 429", resp.Status)
		}
		if resp.RetryAfter == nil || *resp.RetryAfter < 350 {
			t.Fatalf("broker backoff RetryAfter = %v, want ~360s", resp.RetryAfter)
		}
		if hits.Load() != 0 {
			t.Fatalf("upstream hits = %d, want 0 during broker 429 backoff", hits.Load())
		}
	})
}

func TestCoordinatedClaudeUsage_BrokerBase64ByteSliceAndTokenHash(t *testing.T) {
	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	payload := []byte(`{"five_hour":{"utilization":42,"resets_at":"2026-12-20T10:00:00Z"}}`)
	tok := "synthetic-token-a"
	sum := sha256.Sum256([]byte(tok))
	tokHash8 := hex.EncodeToString(sum[:])[:8]

	type diskUsageSnapshot struct {
		TokenHash       string    `json:"token_hash"`
		Body            []byte    `json:"body"`
		ObservedAt      time.Time `json:"observed_at"`
		BackoffUntil    time.Time `json:"backoff_until,omitempty"`
		Consecutive429s int       `json:"consecutive_429s"`
	}

	t.Run("matching token_hash with base64 []byte body avoids upstream", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		broker := filepath.Join(t.TempDir(), "usage-cache.json")
		raw, err := json.Marshal(diskUsageSnapshot{
			TokenHash:  tokHash8,
			Body:       payload,
			ObservedAt: now.Add(-time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(broker, raw, 0600); err != nil {
			t.Fatal(err)
		}

		resp, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, tok, now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    t.TempDir(),
			BrokerCache: broker,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Status != 200 || len(resp.Windows) == 0 {
			t.Fatalf("unexpected response: status=%d windows=%d", resp.Status, len(resp.Windows))
		}
		if hits.Load() != 0 {
			t.Fatalf("actual broker []byte base64 body caused %d upstream requests; want 0", hits.Load())
		}
	})

	t.Run("mismatched token_hash never reuses another account's cache or 429 cooldown", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		broker := filepath.Join(t.TempDir(), "usage-cache.json")
		raw, err := json.Marshal(diskUsageSnapshot{
			TokenHash:       "deadbeef",
			Body:            payload,
			ObservedAt:      now.Add(-time.Minute),
			BackoffUntil:    now.Add(10 * time.Minute),
			Consecutive429s: 5,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(broker, raw, 0600); err != nil {
			t.Fatal(err)
		}

		resp, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, tok, now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    t.TempDir(),
			BrokerCache: broker,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Status != 200 || hits.Load() != 1 {
			t.Fatalf("mismatched token_hash must not reuse broker state: status=%d hits=%d", resp.Status, hits.Load())
		}
	})
}

func TestCoordinatedClaudeUsage_FailsClosedOnUnavailableCoordAndBoundedLock(t *testing.T) {
	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)

	t.Run("invalid cache dir fails closed with 0 upstream calls", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		invalid := filepath.Join(t.TempDir(), "regular-file-not-dir")
		if err := os.WriteFile(invalid, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok", now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    invalid,
			BrokerCache: filepath.Join(t.TempDir(), "missing"),
		})
		if err == nil {
			t.Fatal("expected explicit error when coordination cache dir is unavailable")
		}
		if hits.Load() != 0 {
			t.Fatalf("unavailable coordination caused %d upstream calls; want 0", hits.Load())
		}
	})

	t.Run("lock wait respects context deadline", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		cacheDir := t.TempDir()
		lockPath := filepath.Join(cacheDir, claudeCoordLockFile)
		lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer lf.Close()
		if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) }()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		_, err = FetchClaudeUsageCoordinated(ctx, srv.URL, "tok", now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    cacheDir,
			BrokerCache: filepath.Join(t.TempDir(), "missing"),
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded while lock held, got %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("blocked lock caused %d upstream calls; want 0", hits.Load())
		}
	})

	t.Run("cache save error fails closed before upstream with 0 repeated calls", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"five_hour":{"utilization":42,"resets_at":"2026-12-20T10:00:00Z"}}`))
		}))
		defer srv.Close()

		cacheDir := t.TempDir()
		// Occupy the temp cache path with a directory so saveCoordState fails cleanly.
		if err := os.Mkdir(filepath.Join(cacheDir, claudeCoordCacheFile+".tmp"), 0700); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			_, err := FetchClaudeUsageCoordinated(context.Background(), srv.URL, "tok", now, srv.Client(), ClaudeCoordOptions{
				CacheDir:    cacheDir,
				BrokerCache: filepath.Join(t.TempDir(), "missing"),
			})
			if err == nil {
				t.Fatalf("call %d: expected error when shared coordination cache cannot be persisted", i+1)
			}
		}
		if hits.Load() != 0 {
			t.Fatalf("unwritable coordination cache caused %d upstream calls; want 0", hits.Load())
		}
	})
}
