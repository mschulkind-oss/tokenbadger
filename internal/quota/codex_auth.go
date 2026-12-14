package quota

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The Codex CLI keeps its ChatGPT login in $CODEX_HOME/auth.json (default
// ~/.codex/auth.json). Like ai-usagebar, the probe reads that saved login
// directly: the vendor's own credential store is the source, so the quota
// service needs no injected token and the token is refreshed the same way the
// Codex CLI refreshes it.
const (
	codexTokenURL     = "https://auth.openai.com/oauth/token"
	codexUsageURL     = "https://chatgpt.com/backend-api/wham/usage"
	codexRefreshScope = "openid profile email"
	// codexClientID is the Codex CLI's public OAuth client id (the same value
	// ai-usagebar and codexbar send when refreshing).
	codexClientID      = "app_EMoamEEZ73f0CkXaXp7hrann"
	codexRefreshBuffer = 5 * time.Minute
)

type codexLogin struct {
	path      string
	doc       map[string]any
	tokens    map[string]any
	access    string
	refresh   string
	accountID string
}

func (n *NativeProber) codexAuthPath() string {
	if p := strings.TrimSpace(n.getenv("CODEX_HOME")); p != "" {
		return filepath.Join(p, "auth.json")
	}
	if home := strings.TrimSpace(n.getenv("HOME")); home != "" {
		return filepath.Join(home, ".codex", "auth.json")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".codex", "auth.json")
	}
	return ""
}

func readCodexLogin(path string) (*codexLogin, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	l := &codexLogin{path: path}
	if err := json.Unmarshal(raw, &l.doc); err != nil {
		return nil, fmt.Errorf("parse %s: invalid JSON", path)
	}
	l.tokens, _ = l.doc["tokens"].(map[string]any)
	if l.tokens == nil {
		return nil, fmt.Errorf("%s has no tokens; run `codex login`", path)
	}
	l.access, _ = l.tokens["access_token"].(string)
	l.refresh, _ = l.tokens["refresh_token"].(string)
	l.accountID, _ = l.tokens["account_id"].(string)
	return l, nil
}

// jwtExpiry returns the exp claim of a JWT, or zero when absent or unreadable.
func jwtExpiry(tok string) time.Time {
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		return time.Time{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(claims.Exp), 0)
}

// needsRefresh reports whether the saved access token is expired or about to
// be. An explicit expires_at wins, then the access token's exp, then the
// id_token's; with no expiry known the token is used as is.
func (l *codexLogin) needsRefresh(now time.Time) bool {
	var exp time.Time
	if s, _ := l.tokens["expires_at"].(string); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			exp = t
		}
	}
	if exp.IsZero() {
		exp = jwtExpiry(l.access)
	}
	if exp.IsZero() {
		if id, _ := l.tokens["id_token"].(string); id != "" {
			exp = jwtExpiry(id)
		}
	}
	return !exp.IsZero() && now.Add(codexRefreshBuffer).After(exp)
}

// writeBack persists the refreshed tokens atomically, keeping unknown fields
// and owner-only permissions. A rotated refresh token that is not saved would
// log the Codex CLI out, so a write failure is an error.
func (l *codexLogin) writeBack() error {
	out, err := json.MarshalIndent(l.doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), ".auth.json.tokenbadger-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), l.path)
}

// codexAccessToken returns a usable access token and account id from the Codex
// CLI's saved login, refreshing (and saving) it when it is expired. The file is
// re-read under an advisory lock before refreshing, so a refresh the Codex CLI
// just did is used instead of spending the single-use refresh token twice.
func (n *NativeProber) codexAccessToken(ctx context.Context, now time.Time) (token, accountID string, err error) {
	path := n.codexAuthPath()
	if path == "" {
		return "", "", &os.PathError{Op: "open", Path: "~/.codex/auth.json", Err: os.ErrNotExist}
	}
	l, err := readCodexLogin(path)
	if err != nil {
		return "", "", err
	}
	if !l.needsRefresh(now) && l.access != "" {
		return l.access, l.accountID, nil
	}

	lockFile, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return "", "", fmt.Errorf("lock %s: %w", path, err)
	}
	defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	if l, err = readCodexLogin(path); err != nil {
		return "", "", err
	}
	if !l.needsRefresh(now) && l.access != "" {
		return l.access, l.accountID, nil
	}
	if strings.TrimSpace(l.refresh) == "" {
		return "", "", errors.New("codex login has expired and has no refresh token; run `codex login`")
	}

	tokenURL := n.OpenAICodexTokenURL
	if tokenURL == "" {
		tokenURL = codexTokenURL
	}
	body, _ := json.Marshal(map[string]string{
		"client_id": codexClientID, "grant_type": "refresh_token",
		"refresh_token": l.refresh, "scope": codexRefreshScope,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.httpClient().Do(req)
	if err != nil {
		return "", "", fmt.Errorf("codex token refresh: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The body can carry account detail; report only the status.
		return "", "", fmt.Errorf("codex token refresh rejected (http %d); run `codex login` if it persists", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, nativeMaxBodyBytes))
	if err != nil {
		return "", "", err
	}
	var rr struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		IDToken      string  `json:"id_token"`
		ExpiresIn    float64 `json:"expires_in"`
	}
	if json.Unmarshal(raw, &rr) != nil || strings.TrimSpace(rr.AccessToken) == "" {
		return "", "", errors.New("codex token refresh returned an unreadable response")
	}
	l.tokens["access_token"] = rr.AccessToken
	if rr.RefreshToken != "" {
		l.tokens["refresh_token"] = rr.RefreshToken
	}
	if rr.IDToken != "" {
		l.tokens["id_token"] = rr.IDToken
	}
	if rr.ExpiresIn > 0 {
		l.tokens["expires_at"] = now.Add(time.Duration(rr.ExpiresIn * float64(time.Second))).UTC().Format(time.RFC3339)
	}
	l.doc["last_refresh"] = now.UTC().Format(time.RFC3339)
	if err := l.writeBack(); err != nil {
		return "", "", fmt.Errorf("codex token refreshed but could not be saved (%v); the rotated refresh token may be lost, run `codex login`", err)
	}
	return rr.AccessToken, l.accountID, nil
}
