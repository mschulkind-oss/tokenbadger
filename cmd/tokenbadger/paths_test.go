package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

func TestPathsJSONSeparationAndZeroSideEffects(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	cfgHome := filepath.Join(base, "xdg-config")
	dataHome := filepath.Join(base, "xdg-data")
	stateHome := filepath.Join(base, "xdg-state")
	cacheHome := filepath.Join(base, "xdg-cache")

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("TOKENBADGER_CONFIG", "")
	t.Setenv("TOKENBADGER_DB_DIR", "")
	t.Setenv("TOKENBADGER_CACHE_DIR", "")

	var out, diag bytes.Buffer
	code := run([]string{"paths", "--json"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("paths --json exit = %d, diag = %q", code, diag.String())
	}

	var rep pathsReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal paths --json: %v\nbody: %s", err, out.String())
	}

	if rep.Config.Tier != "config" || rep.Config.Path != filepath.Join(cfgHome, "tokenbadger") || rep.Config.Source != "xdg" || rep.Config.Exists {
		t.Fatalf("unexpected config tier: %+v", rep.Config)
	}
	if rep.State.Tier != "state" || rep.State.Path != filepath.Join(stateHome, "tokenbadger") || rep.State.Source != "xdg" || rep.State.Exists {
		t.Fatalf("unexpected state tier: %+v", rep.State)
	}
	if rep.Cache.Tier != "cache" || rep.Cache.Path != filepath.Join(cacheHome, "tokenbadger") || rep.Cache.Source != "xdg" || rep.Cache.Exists {
		t.Fatalf("unexpected cache tier: %+v", rep.Cache)
	}
	if rep.Data.Tier != "data" {
		t.Fatalf("unexpected data tier: %+v", rep.Data)
	}
	// On hosts where /ctx/tokenbadger exists, ResolveDurableDir returns it unless overridden.
	if _, err := os.Stat("/ctx/tokenbadger"); err != nil {
		if rep.Data.Path != filepath.Join(dataHome, "tokenbadger") || rep.Data.Source != "xdg" {
			t.Fatalf("unexpected data tier without /ctx/tokenbadger: %+v", rep.Data)
		}
	}

	if rep.Stores.AccountingCache != filepath.Join(cacheHome, "tokenbadger", "accounting-cache") {
		t.Fatalf("accounting_cache = %q, want under XDG_CACHE_HOME", rep.Stores.AccountingCache)
	}
	if rep.Stores.QuotaCache != filepath.Join(cacheHome, "tokenbadger", "quota-cache") {
		t.Fatalf("quota_cache = %q, want under XDG_CACHE_HOME", rep.Stores.QuotaCache)
	}
	if rep.Stores.LedgerDB != filepath.Join(stateHome, "tokenbadger", ledger.FileName) {
		t.Fatalf("ledger_db = %q, want under XDG_STATE_HOME", rep.Stores.LedgerDB)
	}
	if rep.Stores.TagsFile != tags.Path(rep.Data.Path) {
		t.Fatalf("tags_file = %q, want %q", rep.Stores.TagsFile, tags.Path(rep.Data.Path))
	}

	// Zero side effects: none of the XDG roots should have been created.
	for _, p := range []string{home, cfgHome, dataHome, stateHome, cacheHome} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("paths --json created %q (err=%v)", p, err)
		}
	}

	// Human output and --help also produce zero side effects and no ANSI.
	for _, args := range [][]string{{"paths"}, {"paths", "--help"}} {
		out.Reset()
		diag.Reset()
		if c := run(args, &out, &diag, provider.Reader{}); c != 0 {
			t.Fatalf("%v exit = %d, diag = %q", args, c, diag.String())
		}
		if strings.Contains(out.String(), "\x1b[") {
			t.Fatalf("%v emitted ANSI escapes: %q", args, out.String())
		}
		for _, p := range []string{home, cfgHome, dataHome, stateHome, cacheHome} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("%v created %q", args, p)
			}
		}
	}
}

func TestPathsOverridesAndReadOnlyResilience(t *testing.T) {
	base := t.TempDir()
	roRoot := filepath.Join(base, "ro")
	if err := os.MkdirAll(roRoot, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roRoot, 0o700) })

	t.Setenv("HOME", roRoot)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(roRoot, "cfg"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(roRoot, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(roRoot, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(roRoot, "cache"))
	t.Setenv("TOKENBADGER_CONFIG", "")
	t.Setenv("TOKENBADGER_DB_DIR", "")
	t.Setenv("TOKENBADGER_CACHE_DIR", "")

	var out, diag bytes.Buffer
	code := run([]string{"paths", "--durable-dir", "/custom/data", "--cache-dir", "/custom/cache", "--json"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("paths with overrides exit = %d, diag = %q", code, diag.String())
	}
	var rep pathsReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rep.Data.Path != "/custom/data" || rep.Data.Source != "--durable-dir" {
		t.Fatalf("data = %+v, want /custom/data (--durable-dir)", rep.Data)
	}
	if rep.Cache.Path != "/custom/cache" || rep.Cache.Source != "--cache-dir" {
		t.Fatalf("cache = %+v, want /custom/cache (--cache-dir)", rep.Cache)
	}
	if rep.Stores.AccountingCache != "/custom/cache/accounting-cache" {
		t.Fatalf("accounting_cache = %q", rep.Stores.AccountingCache)
	}
	if rep.Stores.QuotaCache != "/custom/cache/quota-cache" {
		t.Fatalf("quota_cache = %q", rep.Stores.QuotaCache)
	}

	// Unknown flag and extra arg exit non-zero.
	out.Reset()
	diag.Reset()
	if c := run([]string{"paths", "--bogus"}, &out, &diag, provider.Reader{}); c == 0 {
		t.Fatalf("expected non-zero exit for unknown flag")
	}
	if c := run([]string{"paths", "extra"}, &out, &diag, provider.Reader{}); c == 0 {
		t.Fatalf("expected non-zero exit for extra positional arg")
	}
	if c := run([]string{"paths", "--profile", "bad..name"}, &out, &diag, provider.Reader{}); c == 0 {
		t.Fatalf("expected non-zero exit for invalid profile name")
	}
}
