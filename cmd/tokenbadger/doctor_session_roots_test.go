package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// writeDoctorConfig writes a minimal user config whose session roots are the
// supplied list, and returns its path.
func writeDoctorConfig(t *testing.T, dir string, roots []string) string {
	t.Helper()
	path := filepath.Join(dir, "config.json")
	body, err := json.Marshal(map[string]any{"quota": map[string]any{"session_roots": roots}})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// writeDoctorSessionCache seeds a session cache so the indexed-file count per
// root is deterministic.
func writeDoctorSessionCache(t *testing.T, dbDir string, indexed ...string) {
	t.Helper()
	files := map[string]any{}
	for _, p := range indexed {
		files[p] = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"files": files})
	if err != nil {
		t.Fatalf("marshal cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "quota_session_cache.json"), body, 0o644); err != nil {
		t.Fatalf("write cache: %v", err)
	}
}

// An explicitly configured root that is missing must FAIL, not merely warn:
// this is the misconfiguration class that silently froze the session index.
func TestDoctorSessionRootsSurfacesMissingRoot(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "code")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	missing := filepath.Join(tmp, "gone")
	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("mkdir db: %v", err)
	}
	writeDoctorSessionCache(t, dbDir, filepath.Join(root, "session.jsonl"))
	t.Setenv("TOKENBADGER_CONFIG", writeDoctorConfig(t, tmp, []string{root, missing}))
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv(config.SessionRootsEnv, "")

	res := checkSessionRoots(dbDir)
	if res.RawCode != StatusFail {
		t.Fatalf("explicitly configured missing root must FAIL: %+v", res)
	}
	if !strings.Contains(res.Details, missing) || !strings.Contains(res.Details, "MISSING") {
		t.Fatalf("missing root not reported in details: %q", res.Details)
	}
	if !strings.Contains(res.Details, "[configured]") {
		t.Fatalf("origin not visible in details: %q", res.Details)
	}
}

// A missing built-in default is expected on a single-layout host and must only
// WARN, so the other layout's absent defaults never hold doctor permanently red.
func TestDoctorSessionRootsDefaultMissingWarns(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("mkdir db: %v", err)
	}
	cfgPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"web":{"port":8080}}`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv(config.SessionRootsEnv, "")

	res := checkSessionRoots(dbDir)
	if res.RawCode == StatusFail {
		t.Fatalf("absent built-in default must not FAIL: %+v", res)
	}
	if res.RawCode != StatusWarn {
		t.Fatalf("absent built-in default should WARN: %+v", res)
	}
	if !strings.Contains(res.Details, "[default]") {
		t.Fatalf("default origin not visible in details: %q", res.Details)
	}
}

// An explicitly configured root that exists but indexes no files must FAIL as
// the zero-candidate case, not pass quietly.
func TestDoctorSessionRootsSurfacesZeroFiles(t *testing.T) {
	tmp := t.TempDir()
	emptyRoot := filepath.Join(tmp, "empty-code")
	if err := os.MkdirAll(emptyRoot, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("mkdir db: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", writeDoctorConfig(t, tmp, []string{emptyRoot}))
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv(config.SessionRootsEnv, "")

	res := checkSessionRoots(dbDir)
	if res.RawCode != StatusFail {
		t.Fatalf("explicitly configured zero-file root must FAIL: %+v", res)
	}
	if !strings.Contains(res.Details, "0 files") {
		t.Fatalf("zero-file contribution not reported: %q", res.Details)
	}
}

// A root that contributes indexed files passes without a spurious warning.
func TestDoctorSessionRootsPassesWhenContributionPresent(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "code")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("mkdir db: %v", err)
	}
	writeDoctorSessionCache(t, dbDir, filepath.Join(root, "session.jsonl"))
	t.Setenv("TOKENBADGER_CONFIG", writeDoctorConfig(t, tmp, []string{root}))
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv(config.SessionRootsEnv, "")

	res := checkSessionRoots(dbDir)
	if res.RawCode != StatusPass {
		t.Fatalf("contributing root should pass: %+v", res)
	}
	if !strings.Contains(res.Details, "1 files") {
		t.Fatalf("contribution count not reported: %q", res.Details)
	}
}

// The doctor must print the running build version and the resolved config path.
func TestDoctorBuildIdentityPrintsVersionAndConfigPath(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := writeDoctorConfig(t, tmp, []string{filepath.Join(tmp, "code")})
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	res := checkBuildIdentity()
	if !strings.Contains(res.Details, buildinfo.Version()) {
		t.Fatalf("build version missing from identity: %q", res.Details)
	}
	if !strings.Contains(res.Details, cfgPath) {
		t.Fatalf("resolved config path missing from identity: %q", res.Details)
	}
}
