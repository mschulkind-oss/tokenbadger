package quota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type brokerTransport func(*http.Request) (*http.Response, error)

func (f brokerTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func brokerFixture(t *testing.T, body string) *NativeProber {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("YOLO_OPENAI_ACCESS_SOCKET", "synthetic")
	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "unrelated")
	t.Setenv("OPENAI_CODEX_USAGE_URL", "https://override.invalid/")
	if err := os.WriteFile(filepath.Join(dir, "yolo"), []byte("#!/bin/sh\n[ \"$*\" = 'openai-auth token' ] || exit 2\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return NewNativeProber(nil)
}

func TestCodexBrokerWindowsAndRetry(t *testing.T) {
	for _, success := range []bool{true, false} {
		n := brokerFixture(t, `echo '{"access_token":"synthetic-token","account_id":"synthetic-account","expires_at":4102444800000,"token_type":"Bearer"}'`)
		calls := 0
		n.client.Transport = brokerTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != codexUsageURL || r.Header.Get("Authorization") != "Bearer synthetic-token" || r.Header.Get("ChatGPT-Account-Id") != "synthetic-account" {
				t.Fatal("wrong destination or headers")
			}
			status := 401
			if success && calls == 2 {
				status = 200
			}
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1900000000},"secondary_window":{"used_percent":31,"limit_window_seconds":604800,"reset_at":1900100000}}}`))}, nil
		})
		snap, err := n.probeOpenAICodex(context.Background(), "openai-codex", time.Now())
		if calls != 2 || success != (err == nil) {
			t.Fatalf("requests=%d err=%v", calls, err)
		}
		if success && (len(snap.Windows) != 2 || snap.Windows[0].UsedPercent != 0 || snap.Windows[1].UsedPercent != 31 || snap.Windows[1].ResetsAt == nil || strings.Contains(snap.RawPayload, "synthetic")) {
			t.Fatal("bad quota windows or leaked metadata")
		}
	}
}

func TestCodexBrokerFailsClosed(t *testing.T) {
	for i, body := range []string{`echo synthetic-secret >&2; exit 1`, `echo synthetic-secret`, `echo '{"access_token":"synthetic-secret","token_type":"Bearer","account_id":"fake","expires_at":1000}'`, `echo '{"access_token":"synthetic-secret","token_type":"Bearer","expires_at":4102444800000}'`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			n := brokerFixture(t, body)
			n.client.Transport = brokerTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected fallback request"); return nil, nil })
			_, err := n.probeOpenAICodex(context.Background(), "openai-codex", time.Now())
			if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatal("expected redacted broker error")
			}
		})
	}
}

// Without a grant (or an explicit token) the probe is unavailable, and a Codex
// CLI login file lying around is never read.
func TestCodexNoGrantIgnoresCodexFiles(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"file-secret","refresh_token":"r","account_id":"a"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	n := NewNativeProber(nil)
	n.envLookup = func(k string) string {
		if k == "HOME" || k == "CODEX_HOME" {
			return home
		}
		return ""
	}
	n.client.Transport = brokerTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("must not call out without a grant")
		return nil, nil
	})
	_, err := n.probeOpenAICodex(context.Background(), "openai-codex", time.Now())
	var ue *UnavailableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnavailableError", err)
	}
	if strings.Contains(err.Error(), "file-secret") {
		t.Fatal("error leaked file contents")
	}
}
