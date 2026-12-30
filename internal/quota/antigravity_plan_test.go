package quota

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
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

	np := NewNativeProber(nil)
	np.agyUsage = func(context.Context) ([]byte, error) { return []byte(agyUsageJSON(agyFixtureNow)), nil }
	np.AgyLoadCodeAssistURL = srv.URL
	np.agyTokenLookup = func(context.Context) string { return "test-at" }

	snap, err := np.probeAntigravity(context.Background(), "antigravity", agyFixtureNow)
	if err != nil {
		t.Fatalf("probeAntigravity: %v", err)
	}
	if snap.PlanType != "Ultra 20x" {
		t.Fatalf("PlanType = %q, want Ultra 20x", snap.PlanType)
	}

	// Second call within TTL should use cached plan without hitting server.
	snap2, err := np.probeAntigravity(context.Background(), "antigravity", agyFixtureNow.Add(5*time.Minute))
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

func TestResolveAntigravityPlanNilClientDoesNotPanic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"currentTier":{"id":"free-tier","name":"Free"}}`))
	}))
	defer srv.Close()

	np := &NativeProber{
		AgyLoadCodeAssistURL: srv.URL,
		agyTokenLookup:       func(context.Context) string { return "test-at" },
	}
	if got := np.resolveAntigravityPlan(context.Background(), agyFixtureNow); got != "Free" {
		t.Fatalf("resolveAntigravityPlan() = %q, want Free", got)
	}
}
