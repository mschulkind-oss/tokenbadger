package quota

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fakeJWT(exp time.Time) string {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return enc(`{"alg":"none"}`) + "." + enc(fmt.Sprintf(`{"exp":%d}`, exp.Unix())) + ".sig"
}

const codexUsageBody = `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000},"secondary_window":{"used_percent":60,"limit_window_seconds":604800}}}`

func writeCodexAuth(t *testing.T, access, refresh string, extra map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	tokens := map[string]any{"access_token": access, "refresh_token": refresh, "id_token": access, "account_id": "acct-1"}
	doc := map[string]any{"tokens": tokens, "last_refresh": "2026-12-01T00:00:00Z", "OPENAI_API_KEY": nil}
	for k, v := range extra {
		doc[k] = v
	}
	b, _ := json.Marshal(doc)
	path := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func codexProber(authPath, usageURL, tokenURL string) *NativeProber {
	np := NewNativeProber(nil)
	np.envLookup = func(k string) string {
		if k == "CODEX_HOME" {
			return filepath.Dir(authPath)
		}
		return ""
	}
	np.OpenAICodexUsageURL = usageURL
	np.OpenAICodexTokenURL = tokenURL
	return np
}

// The probe uses the Codex CLI's own saved login, no injected token needed.
func TestProbeCodex_ReadsAuthJSON(t *testing.T) {
	now := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
	access := fakeJWT(now.Add(time.Hour))
	var gotAuth, gotAcct string
	usage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotAcct = r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-Id")
		_, _ = w.Write([]byte(codexUsageBody))
	}))
	defer usage.Close()
	path := writeCodexAuth(t, access, "rt-1", nil)

	np := codexProber(path, usage.URL, "http://127.0.0.1:1/never")
	snap, err := np.probeOpenAICodex(context.Background(), "openai-codex", now)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+access || gotAcct != "acct-1" {
		t.Fatalf("headers auth=%q acct=%q", gotAuth, gotAcct)
	}
	if len(snap.Windows) != 2 || snap.Windows[0].UsedPercent != 25 || snap.Windows[0].WindowMinutes != 300 || snap.Windows[1].UsedPercent != 60 {
		t.Fatalf("windows = %+v", snap.Windows)
	}
}

// An expired access token is refreshed, the rotated refresh token is written
// back (or the Codex CLI would be logged out), and unknown fields survive.
func TestProbeCodex_RefreshesExpiredAndWritesBack(t *testing.T) {
	now := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
	newAccess := fakeJWT(now.Add(time.Hour))
	var refreshBody map[string]any
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&refreshBody)
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"rt-2","id_token":%q,"expires_in":3600}`, newAccess, newAccess)
	}))
	defer tokenSrv.Close()
	var gotAuth string
	usage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(codexUsageBody))
	}))
	defer usage.Close()
	path := writeCodexAuth(t, fakeJWT(now.Add(-time.Hour)), "rt-1", map[string]any{"keep_me": "yes"})

	np := codexProber(path, usage.URL, tokenSrv.URL)
	if _, err := np.probeOpenAICodex(context.Background(), "openai-codex", now); err != nil {
		t.Fatal(err)
	}
	if refreshBody["grant_type"] != "refresh_token" || refreshBody["refresh_token"] != "rt-1" || refreshBody["client_id"] == "" {
		t.Fatalf("refresh request = %+v", refreshBody)
	}
	if gotAuth != "Bearer "+newAccess {
		t.Fatalf("usage used %q, want the refreshed token", gotAuth)
	}
	raw, _ := os.ReadFile(path)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	tokens := doc["tokens"].(map[string]any)
	if tokens["refresh_token"] != "rt-2" || tokens["access_token"] != newAccess || tokens["account_id"] != "acct-1" {
		t.Fatalf("tokens not written back: %+v", tokens)
	}
	if doc["keep_me"] != "yes" {
		t.Fatalf("unknown field dropped: %+v", doc)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
}

// A failed refresh must fail visibly, never serve an old reading, and never
// echo the upstream body.
func TestProbeCodex_RefreshFailureIsVisible(t *testing.T) {
	now := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-account-detail", http.StatusBadRequest)
	}))
	defer tokenSrv.Close()
	path := writeCodexAuth(t, fakeJWT(now.Add(-time.Hour)), "rt-1", nil)

	np := codexProber(path, "http://127.0.0.1:1/unused", tokenSrv.URL)
	snap, err := np.probeOpenAICodex(context.Background(), "openai-codex", now)
	if err == nil || snap != nil {
		t.Fatalf("snap=%v err=%v, want visible error", snap, err)
	}
	if got := err.Error(); containsAny(got, "secret-account-detail") {
		t.Fatalf("error leaks upstream body: %q", got)
	}
}

func TestProbeCodex_MissingAuthIsUnavailable(t *testing.T) {
	np := NewNativeProber(nil)
	dir := t.TempDir()
	np.envLookup = func(k string) string {
		if k == "CODEX_HOME" {
			return dir
		}
		return ""
	}
	_, err := np.probeOpenAICodex(context.Background(), "openai-codex", time.Now())
	var ue *UnavailableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnavailableError", err)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
	}
	return false
}
