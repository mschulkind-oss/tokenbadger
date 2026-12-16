package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestDiscoveryMarkerFilesOverlapAndAppearance(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	a := filepath.Join(root, "a")
	nested := filepath.Join(a, "nested")
	os.MkdirAll(nested, 0700)
	// A Git worktree pointer and arbitrary yolo file require no payload reads.
	os.WriteFile(filepath.Join(a, ".git"), []byte("gitdir: /never/read"), 0600)
	os.WriteFile(filepath.Join(nested, ".yolo"), []byte("not parsed"), 0600)
	p := Profile{CollectionPaths: []string{root, a, root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || !s.Complete || len(s.Roots) != 2 {
		t.Fatal(e, s)
	}
	os.MkdirAll(filepath.Join(root, "new", ".yolo"), 0700)
	s, e = p.Discover(context.Background(), s)
	if e != nil || !s.Complete || len(s.Roots) != 3 {
		t.Fatal(e, s)
	}
	// Retained discovery is read solely from owned state after producer removal.
	if e = SaveDiscovery(p.StateDir, s); e != nil {
		t.Fatal(e)
	}
	os.Rename(root, root+"-offline")
	retained, e := ReadDiscovery(p.StateDir)
	if e != nil || len(retained.Roots) != 3 {
		t.Fatal(e, retained)
	}
}
func TestDiscoveryNativeMultipleOverridesAndExplicitMissing(t *testing.T) {
	base := t.TempDir()
	one := filepath.Join(base, "one")
	two := filepath.Join(base, "two")
	os.Mkdir(one, 0700)
	os.Mkdir(two, 0700)
	p := Profile{CollectionPaths: []string{}, NativeRoots: map[string][]string{"pi": {one, two, one}}, StateDir: filepath.Join(base, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || !s.Complete || len(s.NativeRoots["pi"]) != 2 {
		t.Fatal(e, s)
	}
	os.Rename(one, one+"-offline")
	s, e = p.Discover(context.Background(), s)
	if e != nil || s.Complete || len(s.NativeRoots["pi"]) != 2 {
		t.Fatal(e, s)
	}
	p.NativeRoots = map[string][]string{"pi": {two}}
	s, e = p.Discover(context.Background(), s)
	if e != nil || !s.Complete || len(s.NativeRoots["pi"]) != 1 {
		t.Fatal(e, s)
	}
	p.NativeRoots = nil
	t.Setenv("CLAUDE_CONFIG_DIR", "relative")
	if _, e = p.Discover(context.Background(), s); e == nil {
		t.Fatal("invalid override silently fell back")
	}
}
func TestDiscoveryMissingConfiguredCollectionAndAncestorLink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "code")
	os.MkdirAll(filepath.Join(root, "a", ".git"), 0700)
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(home, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || !s.Complete || len(s.Roots) != 1 {
		t.Fatal(e, s)
	}
	os.Rename(root, root+"-offline")
	s, e = p.Discover(context.Background(), s)
	if e != nil || s.Complete || len(s.Roots) != 1 {
		t.Fatal(e, s)
	}
	os.Symlink(root+"-offline", root)
	s, e = p.Discover(context.Background(), s)
	if e != nil || s.Complete || len(s.Roots) != 1 {
		t.Fatal(e, s)
	}
}
func TestDiscoveryPrivateStateLinksAndMissingRead(t *testing.T) {
	base := t.TempDir()
	state := filepath.Join(base, "state")
	s, e := ReadDiscovery(state)
	if e != nil || len(s.Roots) != 0 {
		t.Fatal(e, s)
	}
	if _, e = os.Stat(state); !os.IsNotExist(e) {
		t.Fatal("cached read created state")
	}
	os.Mkdir(state, 0700)
	file := filepath.Join(state, "discovery.json")
	target := filepath.Join(base, "target")
	os.WriteFile(target, []byte(`{}`), 0600)
	os.Symlink(target, file)
	if _, e = ReadDiscovery(state); e == nil {
		t.Fatal("symlink accepted")
	}
	if e = SaveDiscovery(state, collector.DiscoverySnapshot{Version: 1}); e == nil {
		t.Fatal("linked save accepted")
	}
	// Remove only this test-owned symlink, not any preexisting cache.
	os.Remove(file)
	os.Link(target, file)
	if _, e = ReadDiscovery(state); e == nil {
		t.Fatal("hardlink accepted")
	}
}

func TestDiscoveryUnsetCollectionsHaveNoDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.MkdirAll(filepath.Join(home, "code", "a", ".git"), 0700)
	os.MkdirAll(filepath.Join(home, "projects", "b", ".git"), 0700)
	os.MkdirAll(filepath.Join(home, ".dotfiles", ".git"), 0700)
	p := Profile{StateDir: filepath.Join(home, "state")}
	collections, native, e := p.discoveryPaths()
	if e != nil || len(collections) != 0 || collections == nil {
		t.Fatal(e, collections)
	}
	wantClaude := filepath.Join(home, ".claude", "projects")
	wantPi := filepath.Join(home, ".pi", "agent", "sessions")
	wantAgyCLI := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	wantAgy := filepath.Join(home, ".gemini", "antigravity", "brain")
	if len(native) != 3 || len(native["claude"]) != 1 || native["claude"][0] != wantClaude || len(native["pi"]) != 1 || native["pi"][0] != wantPi || len(native["antigravity"]) != 2 || native["antigravity"][0] != wantAgyCLI || native["antigravity"][1] != wantAgy {
		t.Fatal(native)
	}
	s, expanded, e := p.DiscoverCounted(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || !s.Complete || expanded != 0 || len(s.Roots) != 0 || len(s.Resume) != 0 || len(s.Diagnostics) != 0 || len(s.Collections) != 0 {
		t.Fatal(e, expanded, s)
	}
}

func TestDiscoveryEmptyCollectionsMatchUnset(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, "code", "a", ".git"), 0700)
	p := Profile{CollectionPaths: []string{}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(home, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || !s.Complete || len(s.Roots) != 0 {
		t.Fatal(e, s)
	}
}
