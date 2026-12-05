package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A config file that merely repeats the built-in roots (what EnsureUserConfig
// auto-writes on a fresh install) must read as default, not as a user choice.
func TestSessionRootsOriginDefaultsWhenListMatches(t *testing.T) {
	t.Setenv(SessionRootsEnv, "")

	cfg := DefaultUserConfig() // SessionRoots == DefaultSessionRoots()
	if got := SessionRootsOrigin(cfg); got != RootsOriginDefault {
		t.Fatalf("default-equal list should be RootsOriginDefault, got %v", got)
	}
	if cfg.Quota.SessionRoots == nil {
		t.Fatal("precondition: default config carries a non-nil root list")
	}
}

// A user list that differs from the built-in defaults is explicit.
func TestSessionRootsOriginConfigWhenListDiffers(t *testing.T) {
	t.Setenv(SessionRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Quota.SessionRoots = []string{"/srv/sessions"}
	if got := SessionRootsOrigin(cfg); got != RootsOriginConfig {
		t.Fatalf("custom list should be RootsOriginConfig, got %v", got)
	}
}

// An env override is always explicit, regardless of the config file.
func TestSessionRootsOriginEnvOverride(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"web":{"port":8080}}`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)
	t.Setenv(SessionRootsEnv, "/srv/a:/srv/b")

	if got := SessionRootsOrigin(DefaultUserConfig()); got != RootsOriginEnv {
		t.Fatalf("env override should be RootsOriginEnv, got %v", got)
	}
}
