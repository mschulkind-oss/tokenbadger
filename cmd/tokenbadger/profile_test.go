package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestProfileListAndShowCommands(t *testing.T) {
	home := t.TempDir()
	cfgHome := filepath.Join(home, "cfg")
	stateHome := filepath.Join(home, "state")
	ws := filepath.Join(home, "work-repo")
	for _, dir := range []string{cfgHome, stateHome, ws} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)

	// Empty list before any profiles are saved.
	var out, diag bytes.Buffer
	if code := run([]string{"profile", "list"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("profile list empty failed (%d): %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "No configured profiles found.") {
		t.Fatalf("unexpected empty output: %q", out.String())
	}

	// Save default and named profiles.
	if err := discovery.Save("", discovery.Profile{Version: 1, Timezone: "America/New_York"}); err != nil {
		t.Fatal(err)
	}
	if err := discovery.Save("work", discovery.Profile{
		Version:    1,
		Timezone:   "UTC",
		Workspaces: []string{ws},
	}); err != nil {
		t.Fatal(err)
	}

	// profile list --format json
	out.Reset()
	diag.Reset()
	if code := run([]string{"profile", "list", "--format", "json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("profile list json failed (%d): %s", code, diag.String())
	}
	var listed []discovery.ProfileInfo
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("unmarshal profile list: %v\n%s", err, out.String())
	}
	if len(listed) != 2 || !listed[0].Default || listed[1].Name != "work" {
		t.Fatalf("unexpected listed profiles: %+v", listed)
	}
	if listed[1].StateDir != filepath.Join(stateHome, "tokenbadger", "profiles", "work") {
		t.Fatalf("unexpected work stateDir: %q", listed[1].StateDir)
	}

	// profile list human
	out.Reset()
	diag.Reset()
	if code := run([]string{"profile", "list"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("profile list human failed (%d): %s", code, diag.String())
	}
	for _, want := range []string{"(default)", "work", "UTC", "workspaces=1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in human list:\n%s", want, out.String())
		}
	}

	// profile show --profile work --format json
	out.Reset()
	diag.Reset()
	if code := run([]string{"profile", "show", "--profile", "work", "--format", "json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("profile show json failed (%d): %s", code, diag.String())
	}
	var shown discovery.ProfileInfo
	if err := json.Unmarshal(out.Bytes(), &shown); err != nil {
		t.Fatalf("unmarshal profile show: %v\n%s", err, out.String())
	}
	if shown.Name != "work" || !shown.Exists || shown.Timezone != "UTC" || len(shown.Workspaces) != 1 || shown.Workspaces[0] != ws {
		t.Fatalf("unexpected profile show output: %+v", shown)
	}

	// profile show default (no --profile)
	out.Reset()
	diag.Reset()
	if code := run([]string{"profile", "show"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("profile show default failed (%d): %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Profile: (default)") || !strings.Contains(out.String(), "Timezone: America/New_York") {
		t.Fatalf("unexpected default show output:\n%s", out.String())
	}

	// profile show rejects unsafe profile names
	out.Reset()
	diag.Reset()
	if code := run([]string{"profile", "show", "--profile", `..\bad`}, &out, &diag, provider.Reader{}); code == 0 {
		t.Fatalf("expected invalid profile name to fail, got exit 0")
	}
}
