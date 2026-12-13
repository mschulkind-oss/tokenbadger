package quota

import (
	"os"
	"path/filepath"
	"testing"
)

func writeDiskDurableDir(t *testing.T, configDir, durable string) string {
	t.Helper()
	path := filepath.Join(configDir, "quota_config.json")
	if err := os.WriteFile(path, []byte(`{"durable_dir":`+quoteJSON(durable)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func quoteJSON(s string) string { return `"` + s + `"` }

// A durable_dir saved in quota_config.json (e.g. a host path written by the
// host service) that does not exist here must not override an existing
// $TOKENBADGER_DB_DIR, or every quota command fails creating that directory.
func TestRegistryDurableDirMissingConfigPathLosesToEnvDir(t *testing.T) {
	envDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", envDir)
	path := writeDiskDurableDir(t, t.TempDir(), "/nonexistent-host/.local/share/tokenbadger")

	reg, err := NewRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.DurableDir(); got != envDir {
		t.Fatalf("DurableDir = %q, want env dir %q", got, envDir)
	}
}

// With no env override, a saved durable_dir that does not exist loses to the
// resolved directory when that one exists.
func TestRegistryDurableDirMissingConfigPathLosesToExistingResolved(t *testing.T) {
	t.Setenv("TOKENBADGER_DB_DIR", "")
	xdg := t.TempDir()
	resolved := filepath.Join(xdg, "tokenbadger")
	if err := os.MkdirAll(resolved, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdg)
	path := writeDiskDurableDir(t, t.TempDir(), "/nonexistent-host/.local/share/tokenbadger")

	reg, err := NewRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	// /ctx/tokenbadger outranks XDG where it exists (inside the jail), so the
	// expectation is whatever the resolver picks, as long as it exists.
	want := resolveDurableDir()
	if !isDir(want) {
		t.Fatalf("resolver picked non-existent %q (test setup)", want)
	}
	if got := reg.DurableDir(); got != want {
		t.Fatalf("DurableDir = %q, want resolved %q", got, want)
	}
}

// A saved durable_dir that exists still applies when nothing overrides it.
func TestRegistryDurableDirConfigFileUsedWhenItExists(t *testing.T) {
	t.Setenv("TOKENBADGER_DB_DIR", "")
	saved := t.TempDir()
	path := writeDiskDurableDir(t, t.TempDir(), saved)

	reg, err := NewRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.DurableDir(); got != saved {
		t.Fatalf("DurableDir = %q, want saved %q", got, saved)
	}
}
