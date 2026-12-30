package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func TestConfigCLI(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	// 1. tokenbadger config path
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	code := runConfig([]string{"path"}, out, diag)
	if code != 0 {
		t.Fatalf("config path failed: %s", diag.String())
	}
	if strings.TrimSpace(out.String()) != cfgPath {
		t.Fatalf("expected path %q, got %q", cfgPath, out.String())
	}

	// 2. tokenbadger config show
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"show"}, out, diag)
	if code != 0 {
		t.Fatalf("config show failed: %s", diag.String())
	}
	if !strings.Contains(out.String(), "8080") {
		t.Fatalf("expected default port in show output: %s", out.String())
	}

	// 3. tokenbadger config get web.port
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"get", "web.port"}, out, diag)
	if code != 0 {
		t.Fatalf("config get failed: %s", diag.String())
	}
	if strings.TrimSpace(out.String()) != "8080" {
		t.Fatalf("expected 8080, got %q", out.String())
	}

	// 4. tokenbadger config set web.port 8088
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"set", "web.port", "8088"}, out, diag)
	if code != 0 {
		t.Fatalf("config set failed: %s", diag.String())
	}

	// 5. Verify get reflects updated port
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"get", "web.port"}, out, diag)
	if code != 0 {
		t.Fatalf("config get failed: %s", diag.String())
	}
	if strings.TrimSpace(out.String()) != "8088" {
		t.Fatalf("expected 8088 after set, got %q", out.String())
	}

	// 6. tokenbadger config set db_dir /custom/db
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"set", "db_dir", "/custom/db"}, out, diag)
	if code != 0 {
		t.Fatalf("config set db_dir failed: %s", diag.String())
	}

	// 7. tokenbadger config get db_dir
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"get", "db_dir"}, out, diag)
	if code != 0 || strings.TrimSpace(out.String()) != "/custom/db" {
		t.Fatalf("expected /custom/db for db_dir, got %q (code %d, err %s)", out.String(), code, diag.String())
	}

	// 8. tokenbadger config show and durable-dir report matched durable-dir step.
	t.Setenv("TOKENBADGER_DB_DIR", "")
	out.Reset()
	diag.Reset()
	code = runConfig([]string{"show"}, out, diag)
	if code != 0 || !strings.Contains(out.String(), "source: quota.db_dir") {
		t.Fatalf("expected durable-dir source in config show, got %q (code %d, err %s)", out.String(), code, diag.String())
	}

	out.Reset()
	diag.Reset()
	code = runConfig([]string{"durable-dir"}, out, diag)
	if code != 0 || !strings.Contains(out.String(), "/custom/db") || !strings.Contains(out.String(), "source: quota.db_dir") {
		t.Fatalf("expected /custom/db (source: quota.db_dir), got %q (code %d, err %s)", out.String(), code, diag.String())
	}
}

func TestConfigShowRedactsSecrets(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	cfg := config.DefaultUserConfig()
	cfg.OpenRouter.APIKey = "sk-or-v1-secret-api"
	cfg.OpenRouter.ManagementKey = "sk-or-v1-secret-mgmt"
	if err := config.SaveUserConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveUserConfig failed: %v", err)
	}

	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	if code := runConfig([]string{"show"}, out, diag); code != 0 {
		t.Fatalf("config show failed: %s", diag.String())
	}
	shown := out.String()
	if strings.Contains(shown, "sk-or-v1-secret-api") || strings.Contains(shown, "sk-or-v1-secret-mgmt") {
		t.Fatalf("config show leaked plaintext OpenRouter keys:\n%s", shown)
	}
	if !strings.Contains(shown, "[redacted]") {
		t.Fatalf("expected [redacted] in config show output:\n%s", shown)
	}
}
