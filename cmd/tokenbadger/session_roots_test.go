package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// TestSessionCacheScanUsesConfiguredRoots is the regression guard for the
// hardcoded session-root list: the scan must follow quota.session_roots, skip
// (and report) missing roots, and parse files under a configured root.
func TestSessionCacheScanUsesConfiguredRoots(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "host-code")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	turn := `{"type":"message","timestamp":"2026-10-12T12:00:00Z","message":{"role":"assistant","model":"m","provider":"p","usage":{"input":1,"output":1}}}` + "\n"
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte(turn), 0o644); err != nil {
		t.Fatalf("write session: %v", err)
	}
	missing := filepath.Join(tmp, "missing-root")

	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("mkdir db: %v", err)
	}
	cfgPath := filepath.Join(tmp, "config.json")
	body, err := json.Marshal(map[string]any{
		"quota": map[string]any{"session_roots": []string{root, missing}},
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(cfgPath, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv(config.SessionRootsEnv, "")

	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	if code := runSessionCache([]string{"scan"}, out, diag); code != 0 {
		t.Fatalf("scan failed (%d): %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "1 files parsed") {
		t.Fatalf("configured root should be scanned and parsed once:\nout=%s\ndiag=%s", out.String(), diag.String())
	}
	if !strings.Contains(out.String(), "skip "+missing) {
		t.Fatalf("missing root should be reported as skipped:\nout=%s", out.String())
	}
}
