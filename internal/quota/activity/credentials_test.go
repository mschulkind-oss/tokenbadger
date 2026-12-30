package activity

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCredentialRereadRotationAndRefreshTokenIgnored(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".credentials.json")
	write := func(token string) {
		t.Helper()
		data := []byte(`{"claudeAiOauth":{"accessToken":"` + token + `","refreshToken":"do-not-read-or-store","expiresAt":4102444800000}}`)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("initial-token")
	o := Options{HomeDir: home, ClaudeConfigDir: dir}
	sources, _ := discover(o)
	if len(sources) < 1 {
		t.Fatalf("sources=%d", len(sources))
	}
	now := time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)
	got, status := readCredential(sources[0], home, nil, now)
	if status != "ok" || got != "initial-token" {
		t.Fatalf("%q %q", got, status)
	}
	write("rotated-token")
	got, status = readCredential(sources[0], home, nil, now)
	if status != "ok" || got != "rotated-token" {
		t.Fatalf("rotation %q %q", got, status)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if contains(string(b), "do-not-read-or-store") == false {
		t.Fatal("test fixture missing refresh token")
	}
}

func TestCredentialMissingExpiryPermissionsAndSymlink(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".credentials.json")
	src := credentialSource{path: path, key: "key", label: "Claude credential source 1"}
	now := time.Now().UTC()
	if _, status := readCredential(src, home, nil, now); status != "credentials_missing" {
		t.Fatalf("missing status %q", status)
	}
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"old-token","expiresAt":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, status := readCredential(src, home, nil, now); status != "credentials_expired" {
		t.Fatalf("expiry status %q", status)
	}
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"good-token"}}`), 0660); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if _, status := readCredential(src, home, nil, now); status != "credentials_invalid" {
		t.Fatalf("perms status %q", status)
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "cred.json")
	if err := os.WriteFile(target, []byte(`{"claudeAiOauth":{"accessToken":"outside-token"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, status := readCredential(src, home, nil, now); status != "credentials_invalid" {
		t.Fatalf("symlink status %q", status)
	}
}

func TestDiscoveryIsBoundedDeduplicatedAndDoesNotRevealPaths(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(home, "workspace")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	sources, diags := discover(Options{HomeDir: home, ClaudeConfigDir: config, WorkspaceRoots: []string{workspace, workspace}})
	if len(sources) != 3 {
		t.Fatalf("expected one existing and two missing candidate identities, got %d (%#v)", len(sources), sources)
	}
	for _, s := range sources {
		if contains(s.label, home) || contains(s.key, home) {
			t.Fatalf("source leaked path: %#v", s)
		}
	}
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics %#v", diags)
	}
}

func TestReadClaudeCredentialsAcceptsExternalClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	externalConfig := t.TempDir()
	path := filepath.Join(externalConfig, ".credentials.json")
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"external-token","expiresAt":4102444800000}}`), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)

	tok, status := ReadClaudeCredentials(Options{HomeDir: home, ClaudeConfigDir: externalConfig}, now)
	if status != "ok" || tok != "external-token" {
		t.Fatalf("external ClaudeConfigDir failed: tok=%q status=%q", tok, status)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", externalConfig)
	tok, status = ReadClaudeCredentials(Options{HomeDir: home}, now)
	if status != "ok" || tok != "external-token" {
		t.Fatalf("CLAUDE_CONFIG_DIR env failed: tok=%q status=%q", tok, status)
	}

	// Symlink inside externalConfig pointing outside must still be rejected.
	outside := t.TempDir()
	target := filepath.Join(outside, "cred.json")
	if err := os.WriteFile(target, []byte(`{"claudeAiOauth":{"accessToken":"outside-token"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, status := ReadClaudeCredentials(Options{HomeDir: home, ClaudeConfigDir: externalConfig}, now); status != "credentials_invalid" {
		t.Fatalf("symlink in externalConfig status=%q, want credentials_invalid", status)
	}
}
