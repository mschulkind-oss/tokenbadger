package config

import (
	"os"
	"path/filepath"
	"strings"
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

	// Dead keys must be rejected.
	for _, dead := range []string{"web.auto_refresh_sec", "quota.interval_sec", "openrouter.since_hours", "quota.durable_dir"} {
		if _, err := cfg.GetField(dead); err == nil {
			t.Fatalf("GetField(%q) should fail for removed key", dead)
		}
		if err := cfg.SetField(dead, "10"); err == nil {
			t.Fatalf("SetField(%q) should fail for removed key", dead)
		}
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
	if want := home; roots[0].Path != want {
		t.Fatalf("default ~ should expand to %q: %+v", want, roots[0])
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

func TestResolveSessionRootsCollectorCompatibility(t *testing.T) {
	home := t.TempDir()
	codeDir := filepath.Join(home, "code")
	if err := os.MkdirAll(codeDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv(SessionRootsEnv, "")
	t.Setenv(CollectorRootsEnv, "")

	cfg := DefaultUserConfig()
	cfg.Collector.SessionRoots = []string{"~", "~/code"}

	roots := ResolveSessionRoots(cfg)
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

func TestResolveDurableDirPrecedence(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(t.TempDir(), "xdg")
	ctxDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", xdg)
	t.Setenv("TOKENBADGER_DB_DIR", "")
	// TOKENBADGER_DATA_DIR is deleted and must be ignored.
	t.Setenv("TOKENBADGER_DATA_DIR", "/should/be/ignored")

	cfg := DefaultUserConfig()
	cfg.Quota.DbDir = filepath.Join(t.TempDir(), "cfg-db")

	// 1. --durable-dir wins over everything.
	t.Setenv("TOKENBADGER_DB_DIR", "/env/db")
	path, src := resolveDurableDirWith("/flag/db", cfg, ctxDir)
	if path != "/flag/db" || src != "--durable-dir" {
		t.Fatalf("step 1 = (%q, %q), want (/flag/db, --durable-dir)", path, src)
	}

	// 2. $TOKENBADGER_DB_DIR wins over quota.db_dir, /ctx/tokenbadger, and XDG.
	path, src = resolveDurableDirWith("", cfg, ctxDir)
	if path != "/env/db" || src != "TOKENBADGER_DB_DIR" {
		t.Fatalf("step 2 = (%q, %q), want (/env/db, TOKENBADGER_DB_DIR)", path, src)
	}

	// 3. quota.db_dir wins over /ctx/tokenbadger and XDG.
	t.Setenv("TOKENBADGER_DB_DIR", "")
	path, src = resolveDurableDirWith("", cfg, ctxDir)
	if path != cfg.Quota.DbDir || src != "quota.db_dir" {
		t.Fatalf("step 3 = (%q, %q), want (%q, quota.db_dir)", path, src, cfg.Quota.DbDir)
	}

	// 4. /ctx/tokenbadger (when existing dir) wins over XDG.
	cfg.Quota.DbDir = ""
	path, src = resolveDurableDirWith("", cfg, ctxDir)
	if path != ctxDir || src != "/ctx/tokenbadger" {
		t.Fatalf("step 4 = (%q, %q), want (%q, /ctx/tokenbadger)", path, src, ctxDir)
	}

	// 5. XDG_DATA_HOME/tokenbadger when /ctx/tokenbadger does not exist.
	missingCtx := filepath.Join(t.TempDir(), "missing-ctx")
	path, src = resolveDurableDirWith("", cfg, missingCtx)
	if want := filepath.Join(xdg, "tokenbadger"); path != want || src != "xdg" {
		t.Fatalf("step 5 (XDG_DATA_HOME) = (%q, %q), want (%q, xdg)", path, src, want)
	}

	// 5b. ~/.local/share/tokenbadger when XDG_DATA_HOME is unset.
	t.Setenv("XDG_DATA_HOME", "")
	path, src = resolveDurableDirWith("", cfg, missingCtx)
	if want := filepath.Join(home, ".local", "share", "tokenbadger"); path != want || src != "xdg" {
		t.Fatalf("step 5 (HOME) = (%q, %q), want (%q, xdg)", path, src, want)
	}
}

func TestResolveCacheDirPrecedence(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(t.TempDir(), "xdg-cache")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", xdg)
	t.Setenv("TOKENBADGER_CACHE_DIR", "/env/cache")

	// 1. --cache-dir wins over everything.
	path, src := ResolveCacheDir("/flag/cache")
	if path != "/flag/cache" || src != "--cache-dir" {
		t.Fatalf("step 1 = (%q, %q), want (/flag/cache, --cache-dir)", path, src)
	}

	// 2. $TOKENBADGER_CACHE_DIR wins over XDG_CACHE_HOME and HOME.
	path, src = ResolveCacheDir("")
	if path != "/env/cache" || src != "TOKENBADGER_CACHE_DIR" {
		t.Fatalf("step 2 = (%q, %q), want (/env/cache, TOKENBADGER_CACHE_DIR)", path, src)
	}

	// 3. $XDG_CACHE_HOME/tokenbadger wins over HOME/.cache.
	t.Setenv("TOKENBADGER_CACHE_DIR", "")
	path, src = ResolveCacheDir("")
	if want := filepath.Join(xdg, "tokenbadger"); path != want || src != "xdg" {
		t.Fatalf("step 3 (XDG_CACHE_HOME) = (%q, %q), want (%q, xdg)", path, src, want)
	}

	// 4. Use the platform cache directory when no override is set.
	t.Setenv("XDG_CACHE_HOME", "")
	platformCache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	path, src = ResolveCacheDir("")
	if want := filepath.Join(platformCache, "tokenbadger"); path != want || src != "xdg" {
		t.Fatalf("step 4 (HOME) = (%q, %q), want (%q, xdg)", path, src, want)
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
	if err := validateAccountPools(cfg.Pricing.AccountPools); err != nil {
		t.Fatalf("expected valid account_pools structure, got %v", err)
	}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "not yet integrated") {
		t.Fatalf("expected Validate() to gate unintegrated account_pools, got %v", err)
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
			if err := validateAccountPools(tc.pools); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			c := DefaultUserConfig()
			c.Pricing.AccountPools = tc.pools
			if err := c.Validate(); err == nil {
				t.Fatalf("expected Validate() error for %s, got nil", tc.name)
			}
		})
	}
}

func TestCollectorResolversAndExtraSubHomesValidation(t *testing.T) {
	cfg := DefaultUserConfig()
	cfg.Collector.HomePathResolvers = []string{"yolo resolve-home-path"}
	cfg.Collector.ExtraSubHomes = []string{".local/state/tillr/agy-home/.gemini/antigravity-cli"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid collector config, got %v", err)
	}

	for _, badResolver := range []string{"", "   "} {
		c := DefaultUserConfig()
		c.Collector.HomePathResolvers = []string{badResolver}
		if err := c.Validate(); err == nil {
			t.Fatalf("expected validation error for resolver %q", badResolver)
		}
	}

	for _, badSub := range []string{"", "  ", ".", "..", "../escape", "a/../b", "/abs/path", "~/tilde"} {
		c := DefaultUserConfig()
		c.Collector.ExtraSubHomes = []string{badSub}
		if err := c.Validate(); err == nil {
			t.Fatalf("expected validation error for extra_sub_home %q", badSub)
		}
	}
}

func TestSaveAndInitConfigPermissions(t *testing.T) {
	tmpDir := t.TempDir()
	cfgDir := filepath.Join(tmpDir, "tokenbadger")
	cfgPath := filepath.Join(cfgDir, "config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	_, cfg, err := EnsureUserConfig()
	if err != nil {
		t.Fatalf("EnsureUserConfig failed: %v", err)
	}

	dirInfo, err := os.Stat(cfgDir)
	if err != nil {
		t.Fatalf("stat config dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("config dir mode = %o, want 0700", perm)
	}

	fileInfo, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat config file: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("initial config file mode = %o, want 0600", perm)
	}

	cfg.OpenRouter.APIKey = "sk-or-secret"
	if err := SaveUserConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveUserConfig failed: %v", err)
	}

	fileInfo, err = os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat saved config file: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("saved config file mode = %o, want 0600", perm)
	}
}

func TestConfigValidationInEnsureSaveAndSetField(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	// SetField must reject invalid extra_sub_homes and empty home_path_resolvers.
	cfg := DefaultUserConfig()
	if err := cfg.SetField("collector.extra_sub_homes", "../escape"); err == nil {
		t.Fatal("expected SetField error for ../escape")
	}
	if err := cfg.SetField("collector.extra_sub_homes", "/abs/path"); err == nil {
		t.Fatal("expected SetField error for /abs/path")
	}
	if err := cfg.SetField("collector.home_path_resolvers", ":"); err == nil {
		t.Fatal("expected SetField error for empty home_path_resolvers entry")
	}

	// SaveUserConfig must reject invalid config without writing it.
	bad := DefaultUserConfig()
	bad.Collector.ExtraSubHomes = []string{"../escape"}
	if err := SaveUserConfig(cfgPath, bad); err == nil {
		t.Fatal("expected SaveUserConfig error for invalid extra_sub_homes")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("SaveUserConfig should not have created %s on validation failure", cfgPath)
	}

	// EnsureUserConfig must reject an invalid config file on disk.
	if err := os.WriteFile(cfgPath, []byte(`{"collector":{"extra_sub_homes":["../escape"]}}`), 0o600); err != nil {
		t.Fatalf("write bad config: %v", err)
	}
	if _, _, err := EnsureUserConfig(); err == nil {
		t.Fatal("expected EnsureUserConfig error for invalid config on disk")
	}
}

func TestAuditP2S9_DefaultConfigPathExpandsHomeAndTrimsSpace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOKENBADGER_CONFIG", "  ~/tb.json  ")
	t.Setenv("XDG_CONFIG_HOME", "")

	got, err := DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath: %v", err)
	}
	want := filepath.Join(home, "tb.json")
	if got != want {
		t.Fatalf("TOKENBADGER_CONFIG: got %q, want %q", got, want)
	}

	t.Setenv("TOKENBADGER_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "  ~/xdg-cfg  ")
	got, err = DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath XDG: %v", err)
	}
	want = filepath.Join(home, "xdg-cfg", "tokenbadger", "config.json")
	if got != want {
		t.Fatalf("XDG_CONFIG_HOME: got %q, want %q", got, want)
	}
}
