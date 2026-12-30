package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// writeCollectorRootsConfig points TOKENBADGER_CONFIG at a config whose
// collector.session_roots are the given paths.
func writeCollectorRootsConfig(t *testing.T, roots []string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"collector": map[string]any{"session_roots": roots},
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)
	t.Setenv(config.CollectorRootsEnv, "")
}

// TestSourceHomesFollowsCollectorRoots is the regression guard for the
// hardcoded collector-root list: default homes must follow
// collector.session_roots and keep a missing configured root visible.
func TestSourceHomesFollowsCollectorRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := filepath.Join(home, "configured")
	if err := os.MkdirAll(filepath.Join(root, ".pi"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	missing := filepath.Join(home, "missing")
	writeCollectorRootsConfig(t, []string{root, missing})

	hs := sourceHomes(nil, false, "")
	hasPi, hasMissing := false, false
	for _, h := range hs {
		if h.Path == filepath.Join(root, ".pi") {
			hasPi = true
		}
		if h.Issue == "source_failure" && h.Explicit && h.Label == "collector/"+missing {
			hasMissing = true
		}
	}
	if !hasPi {
		t.Fatalf("configured root should supply default homes: %+v", hs)
	}
	if !hasMissing {
		t.Fatalf("missing configured root should stay visible: %+v", hs)
	}
}

// TestSourceHomesCLIOverridesCollectorRoots pins requirement (4): explicit
// --home replaces the configured roots and --no-default-homes skips them.
func TestSourceHomesCLIOverridesCollectorRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := filepath.Join(home, "configured")
	if err := os.MkdirAll(filepath.Join(root, ".pi"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeCollectorRootsConfig(t, []string{root})

	explicit := filepath.Join(home, "explicit")
	hs := sourceHomes(homes{explicit}, false, "")
	if len(hs) != 1 || hs[0].Path != explicit || !hs[0].Explicit {
		t.Fatalf("--home should replace configured roots: %+v", hs)
	}
	if got := sourceHomes(nil, true, ""); len(got) != 0 {
		t.Fatalf("--no-default-homes should skip configured roots: %+v", got)
	}
}

func TestSourceHomesCSVRepoFilter(t *testing.T) {
	explicit := t.TempDir()
	hs := sourceHomes(homes{explicit}, true, "LOCAL, other-repo")
	if len(hs) != 1 || hs[0].Path != explicit {
		t.Fatalf("sourceHomes CSV returned %+v, want 1 explicit home matching LOCAL", hs)
	}
	if empty := sourceHomes(homes{explicit}, true, "other-a, other-b"); len(empty) != 0 {
		t.Fatalf("sourceHomes CSV with non-matching repos returned %+v, want empty", empty)
	}
}
