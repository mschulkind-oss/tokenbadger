package quota

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/agy"
	"github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
)

func TestNativeProber_AnthropicClaude_EnvAndWindows(t *testing.T) {
	var gotAuth, gotBeta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotBeta = r.Header.Get("anthropic-beta")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"five_hour": {"utilization": 18.5, "resets_at": "2026-12-07T22:00:00Z"},
			"seven_day": {"utilization": 64.0, "resets_at": "2026-12-10T00:00:00Z"},
			"seven_day_sonnet": {"utilization": 22.0, "resets_at": "2026-12-10T00:00:00Z"},
			"seven_day_opus": {"utilization": 91.0, "resets_at": "2026-12-10T00:00:00Z"}
		}`))
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.AnthropicUsageURL = srv.URL
	p.envLookup = func(k string) string {
		if k == "ANTHROPIC_OAUTH_TOKEN" {
			return "tok-anthropic-123"
		}
		return ""
	}

	snap, err := p.Probe(context.Background(), &Plan{ID: "anthropic-claude", Vendor: "anthropic"})
	if err != nil {
		t.Fatalf("Probe(anthropic-claude): %v", err)
	}
	if gotAuth != "Bearer tok-anthropic-123" {
		t.Errorf("Authorization = %q, want Bearer tok-anthropic-123", gotAuth)
	}
	if gotBeta != "oauth-2025-04-20" {
		t.Errorf("anthropic-beta = %q, want oauth-2025-04-20", gotBeta)
	}
	if snap.Source != "native:anthropic" {
		t.Errorf("Source = %q, want native:anthropic", snap.Source)
	}
	if len(snap.Windows) != 4 {
		t.Fatalf("len(Windows) = %d, want 4: %+v", len(snap.Windows), snap.Windows)
	}
	// Headline should match 300m Session (5h).
	if snap.UsedPercent != 18.5 || snap.WindowMinutes != 300 || snap.HeadlineWindowLabel != "Session (5h)" {
		t.Errorf("headline = %v%%/%dm/%q, want 18.5%%/300m/Session (5h)", snap.UsedPercent, snap.WindowMinutes, snap.HeadlineWindowLabel)
	}
	if snap.ResetsAt == nil || snap.ResetsAt.Format(time.RFC3339) != "2026-12-07T22:00:00Z" {
		t.Errorf("ResetsAt = %v, want 2026-12-07T22:00:00Z", snap.ResetsAt)
	}
	// Binding window should be seven_day_opus (91.0%).
	if snap.BindingWindow == nil || snap.BindingWindow.UsedPercent != 91.0 || snap.BindingWindow.WindowMinutes != 10080 {
		t.Errorf("BindingWindow = %+v, want 91.0%%/10080m", snap.BindingWindow)
	}
}

func TestNativeProber_AnthropicClaude_ReadOnlyCredentialsFallback(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	credPath := filepath.Join(claudeDir, ".credentials.json")
	if err := os.WriteFile(credPath, []byte(`{"claudeAiOauth":{"accessToken":"ro-file-tok-abc","expiresAt":4102444800}}`), 0600); err != nil {
		t.Fatal(err)
	}

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":12.0,"resets_at":"2026-12-07T22:00:00Z"}}`))
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.AnthropicUsageURL = srv.URL
	p.envLookup = func(string) string { return "" }
	p.claudeOpts = activity.Options{HomeDir: home, ClaudeConfigDir: claudeDir}

	snap, err := p.Probe(context.Background(), &Plan{ID: "anthropic-claude", Vendor: "anthropic"})
	if err != nil {
		t.Fatalf("Probe(anthropic-claude fallback): %v", err)
	}
	if gotAuth != "Bearer ro-file-tok-abc" {
		t.Errorf("Authorization = %q, want Bearer ro-file-tok-abc", gotAuth)
	}
	if snap.Source != "native:anthropic" || snap.UsedPercent != 12.0 {
		t.Errorf("snap = %+v, want source=native:anthropic used=12.0", snap)
	}
}

func TestNativeProber_OpenRouter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/credits":
			_, _ = w.Write([]byte(`{"data":{"total_credits":100.0,"total_usage":25.5}}`))
		case "/api/v1/key":
			_, _ = w.Write([]byte(`{"data":{"usage":25.5,"limit":100.0,"limit_remaining":74.5}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.OpenRouterBaseURL = srv.URL
	p.envLookup = func(k string) string {
		if k == "OPENROUTER_API_KEY" {
			return "or-key-123"
		}
		return ""
	}

	snap, err := p.Probe(context.Background(), &Plan{ID: "openrouter", Vendor: "openrouter"})
	if err != nil {
		t.Fatalf("Probe(openrouter): %v", err)
	}
	if snap.Source != "native:openrouter" {
		t.Errorf("Source = %q, want native:openrouter", snap.Source)
	}
	if snap.Currency != "USD" {
		t.Errorf("Currency = %q, want USD", snap.Currency)
	}
	if snap.BalanceUSD == nil || *snap.BalanceUSD != 74.5 {
		t.Errorf("BalanceUSD = %v, want 74.5", snap.BalanceUSD)
	}
	if snap.UsedUSD == nil || *snap.UsedUSD != 25.5 {
		t.Errorf("UsedUSD = %v, want 25.5", snap.UsedUSD)
	}
	if snap.LimitUSD == nil || *snap.LimitUSD != 100.0 {
		t.Errorf("LimitUSD = %v, want 100.0", snap.LimitUSD)
	}
	if snap.UsedPercent != 25.5 {
		t.Errorf("UsedPercent = %v, want 25.5", snap.UsedPercent)
	}
}

func TestNativeProber_OpenRouter_UnlimitedNoPercent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/credits":
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/api/v1/key":
			_, _ = w.Write([]byte(`{"data":{"usage":12.25,"limit":null,"limit_remaining":null}}`))
		}
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.OpenRouterBaseURL = srv.URL
	p.envLookup = func(k string) string {
		if k == "OPENROUTER_API_KEY" {
			return "or-key-123"
		}
		return ""
	}

	snap, err := p.Probe(context.Background(), &Plan{ID: "openrouter", Vendor: "openrouter"})
	if err != nil {
		t.Fatalf("Probe(openrouter unlimited): %v", err)
	}
	if snap.UsedUSD == nil || *snap.UsedUSD != 12.25 {
		t.Errorf("UsedUSD = %v, want 12.25", snap.UsedUSD)
	}
	if len(snap.Windows) != 1 || !snap.Windows[0].NoPercent {
		t.Errorf("Windows = %+v, want single NoPercent=true window", snap.Windows)
	}
	if snap.BindingWindow != nil {
		t.Errorf("BindingWindow = %+v, want nil for NoPercent plan", snap.BindingWindow)
	}
}

func TestNativeProber_DeepSeek(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer ds-key-xyz" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{
			"is_available": true,
			"balance_infos": [
				{"currency": "CNY", "total_balance": "10.00"},
				{"currency": "USD", "total_balance": "42.75", "granted_balance": "0.00", "topped_up_balance": "42.75"}
			]
		}`))
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.DeepSeekBaseURL = srv.URL
	p.envLookup = func(k string) string {
		if k == "DEEPSEEK_API_KEY" {
			return "ds-key-xyz"
		}
		return ""
	}

	snap, err := p.Probe(context.Background(), &Plan{ID: "deepseek", Vendor: "deepseek"})
	if err != nil {
		t.Fatalf("Probe(deepseek): %v", err)
	}
	if snap.Source != "native:deepseek" {
		t.Errorf("Source = %q, want native:deepseek", snap.Source)
	}
	if snap.Currency != "USD" || snap.BalanceUSD == nil || *snap.BalanceUSD != 42.75 {
		t.Errorf("balance = %v %q, want 42.75 USD", snap.BalanceUSD, snap.Currency)
	}
	if len(snap.Windows) != 1 || !snap.Windows[0].NoPercent {
		t.Errorf("Windows = %+v, want NoPercent=true", snap.Windows)
	}
}

func TestNativeProber_MetamuseCoder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mm-key-999" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{
			"plan_type": "mimo-coder",
			"five_hour": {"used_percent": 33.5, "resets_at": "2026-12-07T23:00:00Z"},
			"seven_day": {"used_percent": 71.0, "resets_at": "2026-12-12T00:00:00Z"}
		}`))
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.MetamuseUsageURL = srv.URL
	p.envLookup = func(k string) string {
		if k == "METAMUSE_API_KEY" {
			return "mm-key-999"
		}
		return ""
	}

	snap, err := p.Probe(context.Background(), &Plan{ID: "metamuse-coder", Vendor: "metamuse"})
	if err != nil {
		t.Fatalf("Probe(metamuse-coder): %v", err)
	}
	if snap.Source != "native:metamuse" {
		t.Errorf("Source = %q, want native:metamuse", snap.Source)
	}
	if snap.PlanType != "mimo-coder" {
		t.Errorf("PlanType = %q, want mimo-coder", snap.PlanType)
	}
	if snap.UsedPercent != 33.5 || snap.WindowMinutes != 300 {
		t.Errorf("headline = %v%%/%dm, want 33.5%%/300m", snap.UsedPercent, snap.WindowMinutes)
	}
	if snap.BindingWindow == nil || snap.BindingWindow.UsedPercent != 71.0 || snap.BindingWindow.WindowMinutes != 10080 {
		t.Errorf("BindingWindow = %+v, want 71.0%%/10080m", snap.BindingWindow)
	}
}

func TestNativeProber_Antigravity_UsageJSON(t *testing.T) {
	p := NewNativeProber(nil)
	p.now = func() time.Time { return agyFixtureNow }
	p.agyUsage = func(context.Context) ([]byte, error) { return []byte(agyUsageJSON(agyFixtureNow)), nil }
	p.agyTokenLookup = func(context.Context) string { return "" }

	snap, err := p.Probe(context.Background(), &Plan{ID: "antigravity", Vendor: "antigravity"})
	if err != nil {
		t.Fatalf("Probe(antigravity): %v", err)
	}
	if snap.Source != "native:antigravity" {
		t.Errorf("Source = %q, want native:antigravity", snap.Source)
	}
	// Disabled gemini-5h is kept as a Disabled window: four bars, always.
	if len(snap.Windows) != 4 {
		t.Fatalf("len(Windows) = %d, want 4: %+v", len(snap.Windows), snap.Windows)
	}
	if snap.BindingWindow == nil || snap.BindingWindow.UsedPercent != 100 || snap.BindingWindow.WindowMinutes != 10080 {
		t.Errorf("BindingWindow = %+v, want 100%%/10080m (Gemini weekly exhausted)", snap.BindingWindow)
	}
}

func TestParseAntigravityResult_NormalizesGroupsLabelsAndDeduplicates(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	tOld := now.Add(-10 * time.Minute)
	tNew := now.Add(-2 * time.Minute)
	reset5h := now.Add(3 * time.Hour)
	resetWeekly := now.Add(5 * 24 * time.Hour)
	f64 := func(v float64) *float64 { return &v }

	res := agy.Result{
		QuotaEdges: []agy.QuotaEdge{
			// Out-of-order newer observation for 3p-5h with empty Window and Orchestrator (Neon) modelID.
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "3p-5h",
				Window:            "",
				RemainingFraction: f64(1.0), // 0% used
				ResetTime:         &reset5h,
				ObservedAt:        &tNew,
				PlanTier:          "Google AI Ultra",
			},
			// Older observation for 3p-5h with different modelID and explicit "5h" window: must NOT overwrite newer.
			{
				ModelID:           "Claude Opus 4.6",
				Bucket:            "3p-5h",
				Window:            "5h",
				RemainingFraction: f64(0.6851),
				ResetTime:         &reset5h,
				ObservedAt:        &tOld,
			},
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "3p-weekly",
				Window:            "",
				RemainingFraction: f64(0.85), // 15% used
				ResetTime:         &resetWeekly,
				ObservedAt:        &tNew,
			},
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "gemini-weekly",
				Window:            "weekly",
				RemainingFraction: f64(0.58), // 42% used
				ResetTime:         &resetWeekly,
				ObservedAt:        &tNew,
			},
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "gemini-5h",
				Window:            "unknown",
				RemainingFraction: f64(0.90), // 10% used
				ResetTime:         &reset5h,
				ObservedAt:        &tNew,
			},
		},
	}

	snap, err := parseAntigravityResult("antigravity", now, res)
	if err != nil {
		t.Fatalf("parseAntigravityResult: %v", err)
	}
	if snap.PlanType != "Google AI Ultra" {
		t.Errorf("PlanType = %q, want Google AI Ultra", snap.PlanType)
	}
	if len(snap.Windows) != 4 {
		t.Fatalf("len(Windows) = %d, want 4: %+v", len(snap.Windows), snap.Windows)
	}

	want := []struct {
		group  string
		label  string
		winMin int
		pct    float64
	}{
		{"Gemini Models", "5-Hour", 300, 10},
		{"Gemini Models", "Weekly", 10080, 42},
		{"Claude & GPT Models", "5-Hour", 300, 0},
		{"Claude & GPT Models", "Weekly", 10080, 15},
	}
	for i, w := range snap.Windows {
		if w.Group != want[i].group || w.Label != want[i].label || w.WindowMinutes != want[i].winMin {
			t.Errorf("window[%d] = {Group:%q Label:%q WinMin:%d}, want %+v", i, w.Group, w.Label, w.WindowMinutes, want[i])
		}
		if w.UsedPercent < want[i].pct-0.01 || w.UsedPercent > want[i].pct+0.01 {
			t.Errorf("window[%d].UsedPercent = %v, want ~%v", i, w.UsedPercent, want[i].pct)
		}
		if strings.Contains(w.Label, "Orchestrator") || strings.Contains(w.Label, "3p-") || strings.Contains(w.Label, "gemini-") {
			t.Errorf("window[%d].Label leaked raw identifier: %q", i, w.Label)
		}
	}
}

func TestParseAntigravityResult_DropsExpiredBuckets(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	tObs := now.Add(-1 * time.Minute)
	expiredReset := now.Add(-11 * time.Hour)
	freshReset := now.Add(4 * time.Hour)
	f64 := func(v float64) *float64 { return &v }

	// Fresh 3p-5h at 0% (window="") alongside 11h-expired 3p-5h at 31.49% (window="5h"),
	// plus an expired gemini-weekly with no fresh replacement.
	res := agy.Result{
		QuotaEdges: []agy.QuotaEdge{
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "3p-5h",
				Window:            "",
				RemainingFraction: f64(1.0), // 0% used
				ResetTime:         &freshReset,
				ObservedAt:        &tObs,
			},
			{
				ModelID:           "Claude Sonnet 4.6",
				Bucket:            "3p-5h",
				Window:            "5h",
				RemainingFraction: f64(0.6851), // 31.49% used, expired
				ResetTime:         &expiredReset,
				ObservedAt:        &now,
			},
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "gemini-weekly",
				Window:            "weekly",
				RemainingFraction: f64(0.40), // 60% used, expired with no fresh row
				ResetTime:         &expiredReset,
				ObservedAt:        &tObs,
			},
		},
	}

	snap, err := parseAntigravityResult("antigravity", now, res)
	if err != nil {
		t.Fatalf("parseAntigravityResult: %v", err)
	}
	if len(snap.Windows) != 1 {
		t.Fatalf("len(Windows) = %d, want 1 (expired rows dropped): %+v", len(snap.Windows), snap.Windows)
	}
	w := snap.Windows[0]
	if w.Group != "Claude & GPT Models" || w.Label != "5-Hour" || w.WindowMinutes != 300 || w.UsedPercent != 0 {
		t.Errorf("got window %+v, want Claude & GPT Models / 5-Hour / 300m / 0%%", w)
	}

	// All-expired telemetry returns an error rather than emitting stale active utilization.
	allExpired := agy.Result{
		QuotaEdges: []agy.QuotaEdge{
			{
				ModelID:           "Orchestrator (Neon)",
				Bucket:            "3p-5h",
				Window:            "5h",
				RemainingFraction: f64(0.5),
				ResetTime:         &expiredReset,
				ObservedAt:        &tObs,
			},
		},
	}
	if _, err := parseAntigravityResult("antigravity", now, allExpired); err == nil {
		t.Errorf("expected error when all antigravity quota observations are expired")
	}
}

func TestNativeProber_OpenAICodex(t *testing.T) {
	var gotAuth, gotAcct string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAcct = r.Header.Get("ChatGPT-Account-Id")
		_, _ = w.Write([]byte(`{
			"plan_type": "pro",
			"rate_limit": {
				"primary_window": {"used_percent": 15.0, "limit_window_seconds": 18000, "reset_at": 1796688000},
				"secondary_window": {"used_percent": 82.0, "limit_window_seconds": 604800, "reset_at": 1797206400}
			},
			"code_review_rate_limit": {
				"primary_window": {"used_percent": 5.0, "limit_window_seconds": 604800, "reset_after_seconds": 300000}
			},
			"credits": {"has_credits": true, "unlimited": false, "balance": "19.50"}
		}`))
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.OpenAICodexUsageURL = srv.URL
	p.envLookup = func(k string) string {
		switch k {
		case "OPENAI_CODEX_ACCESS_TOKEN":
			return "codex-tok-555"
		case "OPENAI_CODEX_ACCOUNT_ID":
			return "acct-abc"
		}
		return ""
	}

	snap, err := p.Probe(context.Background(), &Plan{ID: "openai-codex", Vendor: "openai"})
	if err != nil {
		t.Fatalf("Probe(openai-codex): %v", err)
	}
	if gotAuth != "Bearer codex-tok-555" || gotAcct != "acct-abc" {
		t.Errorf("headers auth=%q acct=%q", gotAuth, gotAcct)
	}
	if snap.Source != "native:openai" {
		t.Errorf("Source = %q, want native:openai", snap.Source)
	}
	if snap.PlanType != "pro" {
		t.Errorf("PlanType = %q, want pro", snap.PlanType)
	}
	if snap.UsedPercent != 15.0 || snap.WindowMinutes != 300 {
		t.Errorf("headline = %v%%/%dm, want 15%%/300m", snap.UsedPercent, snap.WindowMinutes)
	}
	if snap.BindingWindow == nil || snap.BindingWindow.UsedPercent != 82.0 || snap.BindingWindow.WindowMinutes != 10080 {
		t.Errorf("BindingWindow = %+v, want 82%%/10080m", snap.BindingWindow)
	}
	if snap.BalanceUSD == nil || *snap.BalanceUSD != 19.50 || snap.Currency != "USD" {
		t.Errorf("balance = %v %q, want 19.50 USD", snap.BalanceUSD, snap.Currency)
	}
}

func TestNativeProber_MissingCredentialsReturnUnavailableNeverZero(t *testing.T) {
	emptyHome := t.TempDir()
	plans := []struct {
		id     string
		vendor string
	}{
		{"anthropic-claude", "anthropic"},
		{"openrouter", "openrouter"},
		{"deepseek", "deepseek"},
		{"metamuse-coder", "metamuse"},
		{"antigravity", "antigravity"},
		{"openai-codex", "openai"},
	}

	for _, tc := range plans {
		t.Run(tc.id, func(t *testing.T) {
			p := NewNativeProber(nil)
			p.envLookup = func(string) string { return "" }
			p.agyUsage = func(context.Context) ([]byte, error) {
				return nil, &exec.Error{Name: "agy", Err: exec.ErrNotFound}
			}
			p.claudeOpts = activity.Options{HomeDir: emptyHome, ClaudeConfigDir: filepath.Join(emptyHome, ".claude")}

			snap, err := p.Probe(context.Background(), &Plan{ID: tc.id, Vendor: tc.vendor})
			if snap != nil {
				t.Fatalf("expected nil snapshot when credentials/telemetry missing, got %+v", snap)
			}
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("expected errors.Is(err, ErrUnavailable), got %v", err)
			}
		})
	}
}

func TestNativeProber_ProbeAll_ConcurrentEnabledRegistryPlans(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	recordInFlight := func() func() {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		return func() { inFlight.Add(-1) }
	}

	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recordInFlight()()
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":10.0,"resets_at":"2026-12-07T22:00:00Z"}}`))
	}))
	defer anthropicSrv.Close()

	openrouterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recordInFlight()()
		switch r.URL.Path {
		case "/api/v1/credits":
			_, _ = w.Write([]byte(`{"data":{"total_credits":50.0,"total_usage":5.0}}`))
		case "/api/v1/key":
			_, _ = w.Write([]byte(`{"data":{"usage":5.0,"limit":50.0,"limit_remaining":45.0}}`))
		}
	}))
	defer openrouterSrv.Close()

	deepseekSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recordInFlight()()
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"11.00"}]}`))
	}))
	defer deepseekSrv.Close()

	metamuseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recordInFlight()()
		_, _ = w.Write([]byte(`{"used_percent":20.0}`))
	}))
	defer metamuseSrv.Close()

	codexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recordInFlight()()
		_, _ = w.Write([]byte(`{"rate_limit":{"primary_window":{"used_percent":30.0,"limit_window_seconds":18000}}}`))
	}))
	defer codexSrv.Close()

	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Disable one plan (deepseek) to verify ProbeAll respects Registry.EnabledPlans().
	if err := reg.SetEnabled("deepseek", false); err != nil {
		t.Fatal(err)
	}

	p := NewNativeProberWithRegistry(reg)
	p.AnthropicUsageURL = anthropicSrv.URL
	p.OpenRouterBaseURL = openrouterSrv.URL
	p.DeepSeekBaseURL = deepseekSrv.URL
	p.MetamuseUsageURL = metamuseSrv.URL
	p.OpenAICodexUsageURL = codexSrv.URL
	p.agyUsage = func(context.Context) ([]byte, error) { return []byte(agyUsageJSON(time.Now())), nil }
	p.agyTokenLookup = func(context.Context) string { return "" }
	p.envLookup = func(k string) string {
		switch k {
		case "ANTHROPIC_OAUTH_TOKEN":
			return "t1"
		case "OPENROUTER_API_KEY":
			return "t2"
		case "DEEPSEEK_API_KEY":
			return "t3"
		case "METAMUSE_API_KEY":
			return "t4"
		case "OPENAI_CODEX_ACCESS_TOKEN":
			return "t5"
		}
		return ""
	}

	snaps, err := p.ProbeAll(context.Background())
	if err != nil {
		t.Fatalf("ProbeAll: %v", err)
	}
	if len(snaps) != 5 {
		t.Fatalf("len(snaps) = %d, want 5 (deepseek disabled)", len(snaps))
	}
	if maxInFlight.Load() < 2 {
		t.Errorf("maxInFlight = %d, expected concurrent execution (>= 2)", maxInFlight.Load())
	}

	// Verify canonical plan-ID order and native:<vendor> source.
	wantOrder := []struct {
		plan   string
		source string
	}{
		{"anthropic-claude", "native:anthropic"},
		{"antigravity", "native:antigravity"},
		{"metamuse-coder", "native:metamuse"},
		{"openai-codex", "native:openai"},
		{"openrouter", "native:openrouter"},
	}
	for i, w := range wantOrder {
		if snaps[i].Plan != w.plan || snaps[i].Source != w.source {
			t.Errorf("snaps[%d] = (%q, %q), want (%q, %q)", i, snaps[i].Plan, snaps[i].Source, w.plan, w.source)
		}
	}
}

func TestNativeProber_HTTPHygiene_NoRedirectsAndBackoff(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			http.Redirect(w, r, "https://example.com/leak", http.StatusFound)
			return
		}
		w.Header().Set("Retry-After", "120")
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	p := NewNativeProber(nil)
	p.DeepSeekBaseURL = srv.URL
	p.jitterFn = func() float64 { return 0 }
	p.now = func() time.Time { return now }
	p.envLookup = func(k string) string {
		if k == "DEEPSEEK_API_KEY" {
			return "ds-key"
		}
		return ""
	}

	// 1. Redirect is not followed; returns 302 failure.
	_, err := p.Probe(context.Background(), &Plan{ID: "deepseek", Vendor: "deepseek"})
	if err == nil {
		t.Fatal("expected error on 302 redirect")
	}

	// Advance past initial 60s backoff -> hit 429 with Retry-After: 120.
	now = now.Add(61 * time.Second)
	_, err = p.Probe(context.Background(), &Plan{ID: "deepseek", Vendor: "deepseek"})
	if err == nil {
		t.Fatal("expected error on 429")
	}

	// Within 120s backoff window: Probe returns UnavailableError without hitting server.
	hitsBefore := hits.Load()
	now = now.Add(30 * time.Second)
	_, err = p.Probe(context.Background(), &Plan{ID: "deepseek", Vendor: "deepseek"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable during backoff, got %v", err)
	}
	if hits.Load() != hitsBefore {
		t.Errorf("server was hit during backoff window (%d -> %d)", hitsBefore, hits.Load())
	}
}

func TestNewDefaultProber_IncludesNativeProber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"7.50"}]}`))
	}))
	defer srv.Close()

	cp := NewDefaultProber(nil)
	if len(cp.probers) == 0 {
		t.Fatal("NewDefaultProber returned empty probers")
	}
	np, ok := cp.probers[0].(*NativeProber)
	if !ok {
		t.Fatalf("expected first prober in NewDefaultProber to be *NativeProber, got %T", cp.probers[0])
	}
	np.DeepSeekBaseURL = srv.URL
	np.envLookup = func(k string) string {
		if k == "DEEPSEEK_API_KEY" {
			return "ds-key"
		}
		return ""
	}

	snap, err := cp.Probe(context.Background(), &Plan{ID: "deepseek", Vendor: "deepseek"})
	if err != nil {
		t.Fatalf("NewDefaultProber.Probe(deepseek): %v", err)
	}
	if snap.Source != "native:deepseek" || snap.BalanceUSD == nil || *snap.BalanceUSD != 7.50 {
		t.Errorf("snap = %+v, want source=native:deepseek balance=7.50", snap)
	}
}

func TestNewDefaultProberForRegistry_ProbesSolelyEnabledPlans(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"9.25"}]}`))
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	for _, p := range reg.List() {
		_ = reg.SetEnabled(p.ID, p.ID == "deepseek")
	}

	cp := NewDefaultProberForRegistry(reg)
	if len(cp.probers) != 1 {
		t.Fatalf("NewDefaultProberForRegistry probers = %d, want 1", len(cp.probers))
	}
	np, ok := cp.probers[0].(*NativeProber)
	if !ok {
		t.Fatalf("expected *NativeProber, got %T", cp.probers[0])
	}
	np.DeepSeekBaseURL = srv.URL
	np.envLookup = func(k string) string {
		if k == "DEEPSEEK_API_KEY" {
			return "ds-key"
		}
		return ""
	}

	snaps, err := cp.ProbeAll(context.Background())
	if err != nil {
		t.Fatalf("ProbeAll: %v", err)
	}
	if len(snaps) != 1 || snaps[0].Plan != "deepseek" {
		t.Fatalf("ProbeAll snaps = %+v, want only deepseek", snaps)
	}
}

func TestNativeProberAnthropicMinPollSpacingAndResetBypass(t *testing.T) {
	baseNow := time.Date(2026, 12, 10, 19, 59, 0, 0, time.UTC)
	resetAt := baseNow.Add(1 * time.Minute) // 20:00:00Z
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		pct := 100.0
		if n >= 2 {
			pct = 0.0
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"five_hour":{"utilization":%.1f,"resets_at":%q}}`, pct, resetAt.Format(time.RFC3339))
	}))
	defer srv.Close()

	curNow := baseNow
	np := NewNativeProber(nil)
	np.AnthropicUsageURL = srv.URL
	np.AnthropicMinPollInterval = 3 * time.Minute
	np.now = func() time.Time { return curNow }
	np.envLookup = func(k string) string {
		if k == "ANTHROPIC_OAUTH_TOKEN" {
			return "oauth-tok"
		}
		return ""
	}
	plan := DefaultPlans()["anthropic-claude"]

	// 1. Initial probe hits upstream (hits = 1).
	s1, err := np.Probe(context.Background(), plan)
	if err != nil || s1 == nil || s1.UsedPercent != 100 {
		t.Fatalf("probe 1 = (%+v, %v), want 100%%", s1, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after probe 1 = %d, want 1", hits.Load())
	}

	// 2. Second probe 30s later (< 3m spacing, before resetAt) reuses cache (hits stays 1).
	curNow = baseNow.Add(30 * time.Second)
	s2, err := np.Probe(context.Background(), plan)
	if err != nil || s2 == nil || s2.UsedPercent != 100 {
		t.Fatalf("probe 2 = (%+v, %v), want cached 100%%", s2, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after probe 2 = %d, want 1 (cached)", hits.Load())
	}

	// 3. Third probe 15s after resetAt (still < 3m since probe 1!) bypasses cache immediately (hits = 2).
	curNow = resetAt.Add(15 * time.Second)
	s3, err := np.Probe(context.Background(), plan)
	if err != nil || s3 == nil || s3.UsedPercent != 0 {
		t.Fatalf("probe 3 = (%+v, %v), want fresh post-reset 0%%", s3, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits after probe 3 = %d, want 2 (post-reset bypass)", hits.Load())
	}
}

func TestNativeProberAdaptiveAnthropicCadenceAndSingleFlight(t *testing.T) {
	baseNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	resetAt := baseNow.Add(4 * time.Hour)

	var hits atomic.Int32
	gate := make(chan struct{})
	var blockOnce atomic.Bool
	blockOnce.Store(true)
	pcts := []float64{20, 35, 35}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(hits.Add(1))
		if n == 1 && blockOnce.Swap(false) {
			<-gate
		}
		pct := pcts[len(pcts)-1]
		if n-1 < len(pcts) {
			pct = pcts[n-1]
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"five_hour":{"utilization":%.1f,"resets_at":%q}}`, pct, resetAt.Format(time.RFC3339))
	}))
	defer srv.Close()

	curNow := baseNow
	np := NewNativeProber(nil)
	np.AnthropicUsageURL = srv.URL
	np.jitterFn = func() float64 { return 0 } // deterministic exact intervals
	np.now = func() time.Time { return curNow }
	np.envLookup = func(k string) string {
		if k == "ANTHROPIC_OAUTH_TOKEN" {
			return "oauth-tok"
		}
		return ""
	}
	plan := DefaultPlans()["anthropic-claude"]

	// 1. Two concurrent probes deduplicate via single-flight (only 1 upstream HTTP hit).
	errCh := make(chan error, 2)
	go func() {
		_, err := np.Probe(context.Background(), plan)
		errCh <- err
	}()
	go func() {
		_, err := np.Probe(context.Background(), plan)
		errCh <- err
	}()
	time.Sleep(25 * time.Millisecond)
	close(gate)
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent probe %d error: %v", i, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after 2 concurrent probes = %d, want 1 (single-flight)", hits.Load())
	}

	// 2. First reading (no prior delta) uses idle 10m interval -> cached at +9m, live at +10m.
	curNow = baseNow.Add(9 * time.Minute)
	if _, err := np.Probe(context.Background(), plan); err != nil {
		t.Fatalf("probe at +9m: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits at +9m = %d, want 1 (idle 10m cache)", hits.Load())
	}

	// +10m -> live probe sees utilization move 20% -> 35% (active!), switches to 5m interval.
	curNow = baseNow.Add(10 * time.Minute)
	if _, err := np.Probe(context.Background(), plan); err != nil {
		t.Fatalf("probe at +10m: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits at +10m = %d, want 2", hits.Load())
	}

	// +15m (+5m after active change) -> live probe fires!
	curNow = baseNow.Add(15 * time.Minute)
	if _, err := np.Probe(context.Background(), plan); err != nil {
		t.Fatalf("probe at +15m: %v", err)
	}
	if hits.Load() != 3 {
		t.Fatalf("hits at +15m = %d, want 3 (active 5m interval)", hits.Load())
	}
}

func TestNativeProber_AnthropicDelegatesToBrokerAndSharesCoordCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":25,"resets_at":"2026-12-20T12:00:00Z"}}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	cacheDir := t.TempDir()
	brokerPath := filepath.Join(t.TempDir(), "usage-cache.json")
	plan := DefaultPlans()["anthropic-claude"]

	// Two separate NativeProber instances sharing cacheDir make only 1 upstream call.
	makeProber := func(broker string) *NativeProber {
		p := NewNativeProber(nil)
		p.AnthropicUsageURL = srv.URL
		p.AnthropicCoordCacheDir = cacheDir
		p.AnthropicBrokerCache = broker
		p.now = func() time.Time { return now }
		p.envLookup = func(k string) string {
			if k == "ANTHROPIC_OAUTH_TOKEN" {
				return "shared-oauth-tok"
			}
			return ""
		}
		return p
	}

	p1 := makeProber(brokerPath)
	p2 := makeProber(brokerPath)
	if _, err := p1.Probe(context.Background(), plan); err != nil {
		t.Fatalf("p1 probe: %v", err)
	}
	if _, err := p2.Probe(context.Background(), plan); err != nil {
		t.Fatalf("p2 probe: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits across two NativeProber instances = %d, want 1", hits.Load())
	}

	// When yolo-jail broker cache exists and is fresh, a fresh NativeProber makes 0 upstream calls.
	if err := os.WriteFile(brokerPath, []byte(`{"observed_at":"2026-12-20T05:59:00Z","body":{"five_hour":{"utilization":77,"resets_at":"2026-12-20T12:00:00Z"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p3 := makeProber(brokerPath)
	p3.AnthropicCoordCacheDir = t.TempDir() // fresh local cache; must still use broker cache
	snap, err := p3.Probe(context.Background(), plan)
	if err != nil {
		t.Fatalf("p3 broker probe: %v", err)
	}
	if snap.UsedPercent != 77 {
		t.Fatalf("p3 UsedPercent = %.1f, want 77 from broker cache", snap.UsedPercent)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits after broker delegation = %d, want 1 (0 new calls)", hits.Load())
	}
}

func TestNativeProber_CustomPlanIDRoutesByVendor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"12.34"}]}`))
	}))
	defer srv.Close()

	p := NewNativeProber(nil)
	p.DeepSeekBaseURL = srv.URL
	p.envLookup = func(k string) string {
		if k == "DEEPSEEK_API_KEY" {
			return "ds-key"
		}
		return ""
	}

	customPlan := &Plan{
		ID:      "deepseek-work",
		Vendor:  "deepseek",
		Enabled: true,
	}
	snap, err := p.Probe(context.Background(), customPlan)
	if err != nil {
		t.Fatalf("Probe custom plan ID: %v", err)
	}
	if snap.Plan != "deepseek-work" {
		t.Errorf("snap.Plan = %q, want %q", snap.Plan, "deepseek-work")
	}
	if snap.Source != "native:deepseek" {
		t.Errorf("snap.Source = %q, want %q", snap.Source, "native:deepseek")
	}
}

func TestNativeProber_ProbeAllWithDebug_PopulatesPlansMissing(t *testing.T) {
	deepseekSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"5.00"}]}`))
	}))
	defer deepseekSrv.Close()

	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Keep only deepseek and openrouter enabled; openrouter has no credentials so it will be missing.
	for _, p := range reg.EnabledPlans() {
		if p.ID != "deepseek" && p.ID != "openrouter" {
			if err := reg.SetEnabled(p.ID, false); err != nil {
				t.Fatal(err)
			}
		}
	}

	p := NewNativeProberWithRegistry(reg)
	p.DeepSeekBaseURL = deepseekSrv.URL
	p.envLookup = func(k string) string {
		if k == "DEEPSEEK_API_KEY" {
			return "ds-key"
		}
		return ""
	}

	snaps, dbg, err := p.ProbeAllWithDebug(context.Background())
	if err != nil {
		t.Fatalf("ProbeAllWithDebug: %v", err)
	}
	if len(snaps) != 1 || snaps[0].Plan != "deepseek" {
		t.Fatalf("snaps = %+v, want single deepseek snapshot", snaps)
	}
	if len(dbg.PlansFound) != 1 || dbg.PlansFound[0] != "deepseek" {
		t.Errorf("PlansFound = %v, want [deepseek]", dbg.PlansFound)
	}
	if len(dbg.PlansMissing) != 1 || dbg.PlansMissing[0] != "openrouter" {
		t.Errorf("PlansMissing = %v, want [openrouter]", dbg.PlansMissing)
	}
}
