package quota

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseLoadCodeAssistPlan_Tiers(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "ultra 5x lite tier",
			body: `{"currentTier":{"id":"free-tier","name":"Antigravity"},"paidTier":{"id":"g1-ultra-lite-tier","name":"Google AI Ultra"}}`,
			want: "Ultra 5x",
		},
		{
			name: "ultra 20x full tier",
			body: `{"currentTier":{"id":"free-tier","name":"Antigravity"},"paidTier":{"id":"g1-ultra-tier","name":"Google AI Ultra"}}`,
			want: "Ultra 20x",
		},
		{
			name: "pro tier",
			body: `{"currentTier":{"id":"free-tier","name":"Free"},"paidTier":{"id":"google_ai_pro","name":"Google AI Pro"}}`,
			want: "Pro",
		},
		{
			name: "free tier",
			body: `{"currentTier":{"id":"free-tier","name":"Free"}}`,
			want: "Free",
		},
		{
			name: "wrapped response",
			body: `{"response":{"paidTier":{"id":"g1-ultra-lite-tier","name":"Google AI Ultra"}}}`,
			want: "Ultra 5x",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseLoadCodeAssistPlan([]byte(tc.body)); got != tc.want {
				t.Fatalf("parseLoadCodeAssistPlan() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseAntigravityKeyringToken(t *testing.T) {
	nested := `{"id_token_email":"u@example.com","token":{"access_token":"tok-nested","refresh_token":"rt"}}`
	if got := parseAntigravityKeyringToken(nested); got != "tok-nested" {
		t.Fatalf("nested = %q, want tok-nested", got)
	}
	b64 := agyKeyringPrefix + base64.StdEncoding.EncodeToString([]byte(nested))
	if got := parseAntigravityKeyringToken(b64); got != "tok-nested" {
		t.Fatalf("go-keyring-base64 = %q, want tok-nested", got)
	}
	flat := `{"access_token":"tok-flat"}`
	if got := parseAntigravityKeyringToken(flat); got != "tok-flat" {
		t.Fatalf("flat = %q, want tok-flat", got)
	}
}

func TestProbeAntigravity_ResolvesUltraPlanAndCaches(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if got := r.Header.Get("User-Agent"); got != "antigravity" {
			t.Errorf("User-Agent = %q, want antigravity", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-at" {
			t.Errorf("Authorization = %q, want Bearer test-at", got)
		}
		_, _ = w.Write([]byte(`{"currentTier":{"id":"free-tier","name":"Antigravity"},"paidTier":{"id":"g1-ultra-tier","name":"Google AI Ultra"}}`))
	}))
	defer srv.Close()

	statusline := filepath.Join(t.TempDir(), "statusline.jsonl")
	line := `{"plan_tier":"Google AI Ultra","quota":{"gemini-5h":{"remaining_fraction":0.9,"reset_time":"2026-12-10T21:00:00Z"}}}` + "\n"
	if err := os.WriteFile(statusline, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	np := NewNativeProber(nil)
	np.AgyQuotaPath = statusline
	np.AgyLoadCodeAssistURL = srv.URL
	np.agyTokenLookup = func(context.Context) string { return "test-at" }

	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	snap, err := np.probeAntigravity(context.Background(), "antigravity", now)
	if err != nil {
		t.Fatalf("probeAntigravity: %v", err)
	}
	if snap.PlanType != "Ultra 20x" {
		t.Fatalf("PlanType = %q, want Ultra 20x", snap.PlanType)
	}

	// Second call within TTL should use cached plan without hitting server.
	snap2, err := np.probeAntigravity(context.Background(), "antigravity", now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("probeAntigravity (cached): %v", err)
	}
	if snap2.PlanType != "Ultra 20x" {
		t.Fatalf("cached PlanType = %q, want Ultra 20x", snap2.PlanType)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1", hits.Load())
	}
}

func TestProbeAntigravity_TailsLargeFile(t *testing.T) {
	statusline := filepath.Join(t.TempDir(), "statusline.jsonl")
	oldLine := `{"plan_tier":"Google AI Pro","quota":{"gemini-5h":{"remaining_fraction":0.1,"reset_time":"2026-12-10T21:00:00Z"}}}` + "\n"
	newLine := `{"plan_tier":"Google AI Ultra","quota":{"gemini-5h":{"remaining_fraction":0.95,"reset_time":"2026-12-10T21:00:00Z"}}}` + "\n"

	// Pad >8 MiB with old lines so naive LimitReader would miss newLine.
	pad := strings.Repeat(oldLine, (9<<20)/len(oldLine)+1)
	if err := os.WriteFile(statusline, []byte(pad+newLine), 0o600); err != nil {
		t.Fatal(err)
	}

	np := NewNativeProber(nil)
	np.AgyQuotaPath = statusline
	np.agyTokenLookup = func(context.Context) string { return "" }

	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	snap, err := np.probeAntigravity(context.Background(), "antigravity", now)
	if err != nil {
		t.Fatalf("probeAntigravity: %v", err)
	}
	if snap.PlanType != "Google AI Ultra" {
		t.Fatalf("PlanType = %q, want Google AI Ultra (from tailed end)", snap.PlanType)
	}
	if len(snap.Windows) == 0 || snap.Windows[0].UsedPercent < 4.9 || snap.Windows[0].UsedPercent > 5.1 {
		t.Fatalf("UsedPercent = %+v, want ~5%% from newest line", snap.Windows)
	}
}

func TestResolveAgyQuotaPath_FallsBackToAgyCapture(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_STATE_HOME", "")
	captureDir := filepath.Join(fakeHome, "agy-capture")
	if err := os.MkdirAll(captureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	captureFile := filepath.Join(captureDir, "statusline.jsonl")
	if err := os.WriteFile(captureFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	np := NewNativeProber(nil)
	if got := np.resolveAgyQuotaPath(); got != captureFile {
		t.Fatalf("resolveAgyQuotaPath() = %q, want %q", got, captureFile)
	}
}

func TestResolveAgyQuotaPath_PrefersXDGStateHome(t *testing.T) {
	fakeHome := t.TempDir()
	xdgState := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_STATE_HOME", xdgState)

	for _, p := range []string{
		filepath.Join(fakeHome, ".local", "state", "agy-capture", "statusline.jsonl"),
		filepath.Join(fakeHome, "agy-capture", "statusline.jsonl"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	xdgFile := filepath.Join(xdgState, "agy-capture", "statusline.jsonl")
	if err := os.MkdirAll(filepath.Dir(xdgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xdgFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	np := NewNativeProber(nil)
	if got := np.resolveAgyQuotaPath(); got != xdgFile {
		t.Fatalf("resolveAgyQuotaPath() = %q, want %q", got, xdgFile)
	}
}

func TestResolveAgyQuotaPath_PrefersLocalStateOverLegacy(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_STATE_HOME", "")

	localStateFile := filepath.Join(fakeHome, ".local", "state", "agy-capture", "statusline.jsonl")
	for _, p := range []string{
		localStateFile,
		filepath.Join(fakeHome, ".local", "share", "tokenbadger", "agy-statusline.jsonl"),
		filepath.Join(fakeHome, "agy-capture", "statusline.jsonl"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	np := NewNativeProber(nil)
	if got := np.resolveAgyQuotaPath(); got != localStateFile {
		t.Fatalf("resolveAgyQuotaPath() = %q, want %q", got, localStateFile)
	}
}
