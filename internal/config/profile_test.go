package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultNewYorkTimezone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	for _, body := range []string{"", `{"version":1}`, `{"version":1,"timezone":""}`} {
		if body != "" {
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		p, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if p.Timezone != "America/New_York" {
			t.Fatalf("default timezone = %q for %q", p.Timezone, body)
		}
	}
	zone, err := Zone("")
	if err != nil || zone.String() != "America/New_York" {
		t.Fatal(zone, err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"timezone":"Asia/Kolkata"}`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path)
	if err != nil || p.Timezone != "Asia/Kolkata" {
		t.Fatal("explicit zone changed", p, err)
	}
}

func TestProfileNoImplicitInventoryAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "profile.json")
	p, e := Load(path)
	if e != nil {
		t.Fatal(e)
	}
	r, e := p.Roots(nil, nil, "")
	if e != nil || len(r) != 0 {
		t.Fatal(r, e)
	}
	p.Workspaces = []string{t.TempDir()}
	p.Timezone = "America/New_York"
	if e = Save(path, p); e != nil {
		t.Fatal(e)
	}
	q, e := Load(path)
	if e != nil || len(q.Workspaces) != 1 || q.Timezone != p.Timezone {
		t.Fatal(q, e)
	}
}
func TestWriterLockAndUnsafePaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	unlock, e := Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Lock(dir); e == nil {
		t.Fatal("concurrent writer accepted")
	}
	unlock()
	again, e := Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	again()
	link := filepath.Join(t.TempDir(), "link")
	if e = os.Symlink(dir, link); e != nil {
		t.Fatal(e)
	}
	if _, e = Lock(link); e == nil {
		t.Fatal("linked state accepted")
	}
}
func TestProfileRejectsUnknownVersionZoneAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	for _, body := range []string{`{"version":2}`, `{"version":1,"timezone":"invalid-zone"}`, `{"version":1,"stateDir":"relative"}`} {
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := Load(path); e == nil {
			t.Fatal(body)
		}
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := Load(path); e == nil {
		t.Fatal("public profile accepted")
	}
}

func TestNamedProfileResolutionAndIsolation(t *testing.T) {
	home := t.TempDir()
	cfgHome := filepath.Join(home, "cfg")
	stateHome := filepath.Join(home, "state")
	if err := os.MkdirAll(cfgHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)
	wantCfgBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	// Default profile (empty spec) stays backward-compatible.
	def, err := ResolveProfile("")
	if err != nil {
		t.Fatal(err)
	}
	if !def.IsDefault || def.IsNamed || def.Name != "" {
		t.Fatalf("unexpected default resolved metadata: %+v", def)
	}
	if def.Path != filepath.Join(wantCfgBase, "tokenbadger", "profile.json") {
		t.Fatalf("default path = %q", def.Path)
	}
	if def.DefaultDir != filepath.Join(stateHome, "tokenbadger") {
		t.Fatalf("default stateDir = %q", def.DefaultDir)
	}

	// Named profile resolves to profiles/<name>.json and isolated stateDir.
	for _, name := range []string{"personal", "work", "work-1", "my_profile", "team.prod"} {
		res, err := ResolveProfile(name)
		if err != nil {
			t.Fatalf("ResolveProfile(%q): %v", name, err)
		}
		if !res.IsNamed || res.IsDefault || res.Name != name {
			t.Fatalf("unexpected named resolved metadata for %q: %+v", name, res)
		}
		wantPath := filepath.Join(wantCfgBase, "tokenbadger", "profiles", name+".json")
		wantState := filepath.Join(stateHome, "tokenbadger", "profiles", name)
		if res.Path != wantPath {
			t.Fatalf("named path for %q = %q, want %q", name, res.Path, wantPath)
		}
		if res.DefaultDir != wantState {
			t.Fatalf("named stateDir for %q = %q, want %q", name, res.DefaultDir, wantState)
		}
	}

	// Without XDG_STATE_HOME, stateDir falls back to ~/.local/state/tokenbadger/profiles/<name>.
	t.Setenv("XDG_STATE_HOME", "")
	workRes, err := ResolveProfile("work")
	if err != nil {
		t.Fatal(err)
	}
	wantHomeState := filepath.Join(home, ".local", "state", "tokenbadger", "profiles", "work")
	if workRes.DefaultDir != wantHomeState {
		t.Fatalf("HOME fallback stateDir = %q, want %q", workRes.DefaultDir, wantHomeState)
	}
	t.Setenv("XDG_STATE_HOME", stateHome)

	// Explicit path fallback (with / or .json suffix).
	explicit := filepath.Join(home, "custom.json")
	expRes, err := ResolveProfile(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if expRes.IsNamed || expRes.IsDefault || expRes.Path != explicit {
		t.Fatalf("explicit path resolution failed: %+v", expRes)
	}
	if expRes.DefaultDir != filepath.Join(stateHome, "tokenbadger") {
		t.Fatalf("explicit path stateDir = %q", expRes.DefaultDir)
	}
	relJSON, err := ResolveProfile("local.json")
	if err != nil {
		t.Fatal(err)
	}
	if relJSON.IsNamed || relJSON.Path != "local.json" {
		t.Fatalf("expected .json suffix to be treated as path: %+v", relJSON)
	}
	if _, err := Load("local.json"); err == nil {
		t.Fatal("relative .json path should be rejected by SafePath")
	}

	// Save & Load named profile preserves isolated stateDir even when omitted in JSON.
	ws := filepath.Join(home, "ws-work")
	if err := os.MkdirAll(ws, 0700); err != nil {
		t.Fatal(err)
	}
	p := Profile{Version: 1, Workspaces: []string{ws}, Timezone: "UTC"}
	if err := Save("work", p); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load("work")
	if err != nil {
		t.Fatal(err)
	}
	wantWorkState := filepath.Join(stateHome, "tokenbadger", "profiles", "work")
	if loaded.StateDir != wantWorkState {
		t.Fatalf("loaded named profile stateDir = %q, want %q", loaded.StateDir, wantWorkState)
	}
	if len(loaded.Workspaces) != 1 || loaded.Workspaces[0] != ws || loaded.Timezone != "UTC" {
		t.Fatalf("unexpected loaded profile: %+v", loaded)
	}

	// Default profile remains untouched and isolated.
	defLoaded, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if defLoaded.StateDir != filepath.Join(stateHome, "tokenbadger") || len(defLoaded.Workspaces) != 0 {
		t.Fatalf("default profile leaked named profile state: %+v", defLoaded)
	}
}

func TestInvalidProfileNamesRejected(t *testing.T) {
	invalid := []string{
		"",
		".",
		"..",
		"a..b",
		"a/b",
		`a\b`,
		`..\work`,
		".hidden",
		"-work",
		"_work",
		"work space",
		"work$prod",
		"work:1",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", // 65 chars
	}
	for _, name := range invalid {
		if err := ValidateProfileName(name); err == nil {
			t.Errorf("ValidateProfileName(%q) unexpectedly succeeded", name)
		}
		if name != "" && !strings.ContainsRune(name, '/') {
			if _, err := ResolveProfile(name); err == nil {
				t.Errorf("ResolveProfile(%q) unexpectedly succeeded", name)
			}
			if _, err := Load(name); err == nil {
				t.Errorf("Load(%q) unexpectedly succeeded", name)
			}
		}
	}
}

func TestListAndInspectProfiles(t *testing.T) {
	home := t.TempDir()
	cfgHome := filepath.Join(home, "cfg")
	stateHome := filepath.Join(home, "state")
	if err := os.MkdirAll(cfgHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)

	if err := Save("", Profile{Version: 1, Timezone: "America/New_York"}); err != nil {
		t.Fatal(err)
	}
	if err := Save("work", Profile{Version: 1, Timezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	if err := Save("personal", Profile{Version: 1, Timezone: "America/Los_Angeles"}); err != nil {
		t.Fatal(err)
	}

	profiles, err := ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 3 {
		t.Fatalf("got %d profiles, want 3: %+v", len(profiles), profiles)
	}
	if !profiles[0].Default || profiles[1].Name != "personal" || profiles[2].Name != "work" {
		t.Fatalf("unexpected profile order/names: %+v", profiles)
	}
}

func TestAuditP2S9_ProfileLoadRejectsTooLargeAndSymlink(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "big-profile.json")
	big := make([]byte, 65537)
	for i := range big {
		big[i] = ' '
	}
	if err := os.WriteFile(bigPath, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bigPath); err == nil {
		t.Fatal("expected Load to reject profile > 65536 bytes")
	}

	target := filepath.Join(dir, "real-profile.json")
	if err := os.WriteFile(target, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link-profile.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(link); err == nil {
		t.Fatal("expected Load to reject symlink profile")
	}
}
