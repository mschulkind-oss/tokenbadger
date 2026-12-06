package activitycli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func TestDiscoveryStateRelocationRequiresRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	profile := filepath.Join(home, "profile.json")
	p := config.Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{}, NativeRoots: map[string][]string{}}
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	d := &discoveryCoordinator{path: profile, profile: p}
	if err := d.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(p.StateDir, "discovery.json"))
	if err != nil {
		t.Fatal(err)
	}
	oldState := p.StateDir
	p.StateDir = filepath.Join(home, "new-state")
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	if err := d.refresh(context.Background()); err == nil {
		t.Fatal("silently split discovery from running consumers")
	}
	if _, err := os.Stat(p.StateDir); !os.IsNotExist(err) {
		t.Fatalf("new state touched: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(oldState, "discovery.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) || d.profile.StateDir != oldState {
		t.Fatal("startup ownership changed")
	}
	s := d.Inventory()
	if s.Complete || len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != "state-dir-restart-required" {
		t.Fatalf("missing visible restart diagnostic: %+v", s)
	}
}

func TestDiscoveryCachedInvalidNativeOverrideRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := config.Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{}}
	if err := os.MkdirAll(p.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, override := range []string{"relative", "/tmp/../bad", "/tmp/bad\nvalue"} {
		t.Setenv("CLAUDE_CONFIG_DIR", override)
		if _, err := retainedInventory(p); err == nil {
			t.Fatalf("invalid cached override accepted: %q", override)
		}
	}
}

func TestDiscoveryPublicResumeNeverExposed(t *testing.T) {
	s := collector.DiscoverySnapshot{Version: 1, Resume: []string{"private-continuation"}}
	b, err := json.Marshal(publicDiscovery(s))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "resume") || strings.Contains(string(b), "private-continuation") {
		t.Fatal(string(b))
	}
	if len(s.Resume) != 1 {
		t.Fatal("public projection mutated owned continuation")
	}
}
