package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func TestEnsureUserConfigAutoInit(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "tokenbadger", "config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	// Ensure file doesn't exist yet
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("expected config file to not exist yet")
	}

	path, cfg, err := EnsureUserConfig()
	if err != nil {
		t.Fatalf("EnsureUserConfig failed: %v", err)
	}

	if path != cfgPath {
		t.Fatalf("expected path %q, got %q", cfgPath, path)
	}

	if cfg.Web.Port != DefaultPort {
		t.Fatalf("expected default port %d, got %d", DefaultPort, cfg.Web.Port)
	}
	if !cfg.OpenRouter.AutoSync {
		t.Fatalf("expected OpenRouter.AutoSync to be true by default")
	}
	if cfg.OpenRouter.SyncIntervalMinutes != 15 {
		t.Fatalf("expected OpenRouter.SyncIntervalMinutes 15, got %d", cfg.OpenRouter.SyncIntervalMinutes)
	}

	// Verify file was written to disk
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected config file to exist on disk: %v", err)
	}

	// Read and verify persistence
	cfg2, err := LoadUserConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadUserConfig failed: %v", err)
	}
	if cfg2.Web.Port != cfg.Web.Port {
		t.Fatalf("mismatched loaded port: %d vs %d", cfg2.Web.Port, cfg.Web.Port)
	}
}

func TestGetAndSetField(t *testing.T) {
	cfg := DefaultUserConfig()

	// Get port
	portStr, err := cfg.GetField("web.port")
	if err != nil || portStr != "8080" {
		t.Fatalf("expected web.port 8080, got %s (err: %v)", portStr, err)
	}

	// Set port
	if err := cfg.SetField("web.port", "8088"); err != nil {
		t.Fatalf("failed to set web.port: %v", err)
	}
	if cfg.Web.Port != 8088 {
		t.Fatalf("expected web.port 8088, got %d", cfg.Web.Port)
	}

	// Top level alias "port"
	if err := cfg.SetField("port", "9090"); err != nil {
		t.Fatalf("failed to set port: %v", err)
	}
	if cfg.Web.Port != 9090 {
		t.Fatalf("expected web.port 9090, got %d", cfg.Web.Port)
	}

	// Invalid port
	if err := cfg.SetField("port", "abc"); err == nil {
		t.Fatalf("expected error for non-numeric port")
	}
	if err := cfg.SetField("port", "70000"); err == nil {
		t.Fatalf("expected error for out of range port")
	}

	// Auto sync
	if err := cfg.SetField("openrouter.auto_sync", "false"); err != nil {
		t.Fatalf("failed to set auto_sync: %v", err)
	}
	if cfg.OpenRouter.AutoSync != false {
		t.Fatalf("expected auto_sync false")
	}

	// Unknown key
	if err := cfg.SetField("invalid.key", "value"); err == nil {
		t.Fatalf("expected error for unknown key")
	}
}

func TestSaveAndLoadUserConfig(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")

	cfg := DefaultUserConfig()
	cfg.Web.Port = 8888
	cfg.OpenRouter.SyncIntervalMinutes = 30

	if err := SaveUserConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveUserConfig failed: %v", err)
	}

	loaded, err := LoadUserConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadUserConfig failed: %v", err)
	}

	if loaded.Web.Port != 8888 {
		t.Fatalf("expected port 8888, got %d", loaded.Web.Port)
	}
	if loaded.OpenRouter.SyncIntervalMinutes != 30 {
		t.Fatalf("expected interval 30, got %d", loaded.OpenRouter.SyncIntervalMinutes)
	}
}

func TestResolveEdgeAttributionPath(t *testing.T) {
	dbDir := t.TempDir()

	// Unset: defaults to <db_dir>/edge_attribution.json.
	cfg := DefaultUserConfig()
	if got, want := ResolveEdgeAttributionPath(cfg, dbDir), filepath.Join(dbDir, DefaultEdgeAttributionFile); got != want {
		t.Fatalf("default path = %q, want %q", got, want)
	}

	// Absolute configured path is used verbatim.
	abs := filepath.Join(dbDir, "custom", "attr.json")
	cfg.Quota.EdgeAttributionPath = abs
	if got := ResolveEdgeAttributionPath(cfg, dbDir); got != abs {
		t.Fatalf("absolute path = %q, want %q", got, abs)
	}

	// Relative configured path resolves against dbDir.
	cfg.Quota.EdgeAttributionPath = "derived/attr.json"
	if got, want := ResolveEdgeAttributionPath(cfg, dbDir), filepath.Join(dbDir, "derived", "attr.json"); got != want {
		t.Fatalf("relative path = %q, want %q", got, want)
	}

	// A leading ~ expands to HOME.
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg.Quota.EdgeAttributionPath = "~/tb/attr.json"
	if got, want := ResolveEdgeAttributionPath(cfg, dbDir), filepath.Join(home, "tb", "attr.json"); got != want {
		t.Fatalf("tilde path = %q, want %q", got, want)
	}
}

func TestResolveSessionRootsHostLayout(t *testing.T) {
	home := t.TempDir()
	codeDir := filepath.Join(home, "code")
	if err := os.MkdirAll(codeDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv(SessionRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Quota.SessionRoots = []string{"~/code", "~/projects"}

	roots := ResolveSessionRoots(cfg)
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots, got %d: %+v", len(roots), roots)
	}
	if roots[0].Path != codeDir || !roots[0].Exists {
		t.Fatalf("host ~/code should expand to %q and exist: %+v", codeDir, roots[0])
	}
	if want := filepath.Join(home, "projects"); roots[1].Path != want || roots[1].Exists {
		t.Fatalf("host ~/projects should expand to %q and not exist: %+v", want, roots[1])
	}
	existing := ExistingSessionRoots(roots)
	if len(existing) != 1 || existing[0] != codeDir {
		t.Fatalf("existing host roots: %+v", existing)
	}
}

func TestResolveSessionRootsJailLayout(t *testing.T) {
	t.Setenv(SessionRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Quota.SessionRoots = []string{"/ctx/code", "/ctx/projects", "/ctx/.dotfiles", "/ctx/.pi/agent/sessions", "/workspace"}

	roots := ResolveSessionRoots(cfg)
	if len(roots) != len(cfg.Quota.SessionRoots) {
		t.Fatalf("expected %d roots, got %d: %+v", len(cfg.Quota.SessionRoots), len(roots), roots)
	}
	for i, want := range cfg.Quota.SessionRoots {
		if roots[i].Path != want {
			t.Fatalf("jail root %d: got %q, want %q", i, roots[i].Path, want)
		}
	}
}

func TestResolveSessionRootsSkipsNonexistent(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "code")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	missing := filepath.Join(base, "gone")
	t.Setenv(SessionRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Quota.SessionRoots = []string{existing, missing}

	roots := ResolveSessionRoots(cfg)
	if len(roots) != 2 {
		t.Fatalf("expected 2 resolved roots, got %d: %+v", len(roots), roots)
	}
	if !roots[0].Exists {
		t.Fatalf("existing root should be reported present: %+v", roots[0])
	}
	if roots[1].Exists {
		t.Fatalf("nonexistent root should be reported absent: %+v", roots[1])
	}
	got := ExistingSessionRoots(roots)
	if len(got) != 1 || got[0] != existing {
		t.Fatalf("nonexistent root should be skipped; got %+v", got)
	}
}

func TestSessionRootsDefaultWhenKeyAbsent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(SessionRootsEnv, "")

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"web":{"port":8080}}`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := LoadUserConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadUserConfig: %v", err)
	}
	if len(cfg.Quota.SessionRoots) != len(DefaultSessionRoots()) {
		t.Fatalf("absent key should yield built-in default: %+v", cfg.Quota.SessionRoots)
	}

	roots := ResolveSessionRoots(cfg)
	if len(roots) == 0 {
		t.Fatal("expected resolved default roots")
	}
	if want := filepath.Join(home, "code"); roots[0].Path != want {
		t.Fatalf("default ~/code should expand to %q: %+v", want, roots[0])
	}
	hasJail := false
	for _, r := range roots {
		if r.Path == "/ctx/code" {
			hasJail = true
		}
	}
	if !hasJail {
		t.Fatalf("default roots should cover the jail layout: %+v", roots)
	}
}

func TestResolveCollectorRootsHostLayout(t *testing.T) {
	home := t.TempDir()
	codeDir := filepath.Join(home, "code")
	if err := os.MkdirAll(codeDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv(CollectorRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Collector.SessionRoots = []string{"~", "~/code"}

	roots := ResolveCollectorRoots(cfg)
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots, got %d: %+v", len(roots), roots)
	}
	if roots[0].Path != home || !roots[0].Exists {
		t.Fatalf("host ~ should expand to %q and exist: %+v", home, roots[0])
	}
	if roots[1].Path != codeDir || !roots[1].Exists {
		t.Fatalf("host ~/code should expand to %q and exist: %+v", codeDir, roots[1])
	}
}

func TestResolveCollectorRootsJailLayout(t *testing.T) {
	t.Setenv(CollectorRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Collector.SessionRoots = []string{"/ctx", "/workspace", "/home/agent"}

	roots := ResolveCollectorRoots(cfg)
	if len(roots) != len(cfg.Collector.SessionRoots) {
		t.Fatalf("expected %d roots, got %d: %+v", len(cfg.Collector.SessionRoots), len(roots), roots)
	}
	for i, want := range cfg.Collector.SessionRoots {
		if roots[i].Path != want {
			t.Fatalf("jail root %d: got %q, want %q", i, roots[i].Path, want)
		}
	}
}

func TestResolveCollectorRootsSkipsNonexistent(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "ctx")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	missing := filepath.Join(base, "gone")
	t.Setenv(CollectorRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Collector.SessionRoots = []string{existing, missing}

	roots := ResolveCollectorRoots(cfg)
	if len(roots) != 2 {
		t.Fatalf("expected 2 resolved roots, got %d: %+v", len(roots), roots)
	}
	if !roots[0].Exists {
		t.Fatalf("existing root should be reported present: %+v", roots[0])
	}
	if roots[1].Exists {
		t.Fatalf("nonexistent root should be reported absent: %+v", roots[1])
	}
}

func TestCollectorRootsDefaultWhenKeyAbsent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(CollectorRootsEnv, "")

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"web":{"port":8080}}`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := LoadUserConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadUserConfig: %v", err)
	}
	if len(cfg.Collector.SessionRoots) != len(DefaultCollectorRoots()) {
		t.Fatalf("absent key should yield built-in default: %+v", cfg.Collector.SessionRoots)
	}

	roots := ResolveCollectorRoots(cfg)
	if len(roots) == 0 {
		t.Fatal("expected resolved default roots")
	}
	if roots[0].Path != home {
		t.Fatalf("default ~ should expand to %q: %+v", home, roots[0])
	}
	hasJail := false
	for _, r := range roots {
		if r.Path == "/ctx" || r.Path == "/workspace" {
			hasJail = true
		}
	}
	if !hasJail {
		t.Fatalf("default roots should cover the jail layout: %+v", roots)
	}
}

func TestCollectorSessionRootsGetSet(t *testing.T) {
	cfg := DefaultUserConfig()
	value := "/srv/a" + string(os.PathListSeparator) + "/srv/b"
	if err := cfg.SetField("collector.session_roots", value); err != nil {
		t.Fatalf("SetField: %v", err)
	}
	got, err := cfg.GetField("collector.session_roots")
	if err != nil {
		t.Fatalf("GetField: %v", err)
	}
	if got != value {
		t.Fatalf("collector.session_roots round-trip: got %q, want %q", got, value)
	}
}

func TestPricingAccountPoolsValidation(t *testing.T) {
	cfg := DefaultUserConfig()
	cfg.Pricing.AccountPools = []pricing.AccountPoolAlias{
		{PoolID: "claude-team", Credentials: []string{"acct-1", "acct-2"}},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid account_pools, got %v", err)
	}

	cases := []struct {
		name  string
		pools []pricing.AccountPoolAlias
	}{
		{
			name:  "missing pool_id",
			pools: []pricing.AccountPoolAlias{{PoolID: "", Credentials: []string{"acct-1"}}},
		},
		{
			name: "duplicate pool_id",
			pools: []pricing.AccountPoolAlias{
				{PoolID: "p1", Credentials: []string{"acct-1"}},
				{PoolID: "p1", Credentials: []string{"acct-2"}},
			},
		},
		{
			name:  "empty credentials",
			pools: []pricing.AccountPoolAlias{{PoolID: "p1", Credentials: nil}},
		},
		{
			name:  "blank credential",
			pools: []pricing.AccountPoolAlias{{PoolID: "p1", Credentials: []string{" "}}},
		},
		{
			name: "duplicate credential across pools",
			pools: []pricing.AccountPoolAlias{
				{PoolID: "p1", Credentials: []string{"acct-1"}},
				{PoolID: "p2", Credentials: []string{"acct-1"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultUserConfig()
			c.Pricing.AccountPools = tc.pools
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}
