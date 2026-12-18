package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestAutomaticDiscoveryAppearanceRetentionAndRemoval(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "projects")
	state := filepath.Join(base, "state")
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: state}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || s.Complete {
		t.Fatalf("configured missing: %v %#v", e, s)
	}
	for i := 0; i < 40; i++ {
		if e := os.MkdirAll(filepath.Join(collection, fmt.Sprintf("w%02d", i), ".yolo"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	s, e = p.Discover(context.Background(), s)
	if e != nil || !s.Complete || len(s.Roots) != 40 {
		t.Fatalf("discovery: %v %#v", e, s)
	}
	if e = SaveDiscovery(state, s); e != nil {
		t.Fatal(e)
	}
	cached, e := ReadDiscovery(state)
	if e != nil || len(cached.Roots) != 40 {
		t.Fatal(e, cached)
	}
	os.Rename(collection, collection+"-offline")
	s, e = p.Discover(context.Background(), cached)
	if e != nil || s.Complete || len(s.Roots) != 40 {
		t.Fatal(e, s)
	}
	p.CollectionPaths = []string{}
	s, e = p.Discover(context.Background(), s)
	if e != nil || !s.Complete || len(s.Roots) != 0 {
		t.Fatal(e, s)
	}
}
func TestDiscoveryDefaultsAndExplicitEmpty(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	p := Profile{StateDir: filepath.Join(home, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || !s.Complete || len(s.Collections) != 0 || len(s.NativeRoots["pi"]) != 0 {
		t.Fatal(e, s)
	}
	p.CollectionPaths = []string{}
	p.NativeRoots = map[string][]string{}
	s, e = p.Discover(context.Background(), s)
	if e != nil || len(s.Collections) != 0 || len(s.NativeRoots) != 0 {
		t.Fatal(e, s)
	}
}
func TestDiscoveryNestedAndNoLinkOrProducerDescent(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	outside := filepath.Join(base, "outside")
	for _, p := range []string{filepath.Join(root, "a", ".git"), filepath.Join(root, "a", "nested", ".yolo"), filepath.Join(root, "a", ".yolo", "home", "bad", ".git"), filepath.Join(outside, ".git")} {
		os.MkdirAll(p, 0700)
	}
	os.Symlink(outside, filepath.Join(root, "link"))
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || len(s.Roots) != 2 {
		t.Fatal(e, s)
	}
}
func TestDiscoveryFairResume(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	for i := 0; i < 300; i++ {
		os.MkdirAll(filepath.Join(root, fmt.Sprintf("w%03d", i), ".git"), 0700)
	}
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s := collector.DiscoverySnapshot{}
	partial := false
	for i := 0; i < 30; i++ {
		var e error
		s, e = p.Discover(context.Background(), s)
		if e != nil {
			t.Fatal(e)
		}
		if !s.Complete {
			partial = true
		}
		if s.Complete {
			break
		}
		if e = SaveDiscovery(p.StateDir, s); e != nil {
			t.Fatal(e)
		}
		s, e = ReadDiscovery(p.StateDir)
		if e != nil {
			t.Fatal(e)
		}
	}
	if !partial || !s.Complete || len(s.Roots) != 300 {
		t.Fatal(partial, len(s.Roots), s.Complete)
	}
}

func TestPathContainsZeroAllocsOnCleanPaths(t *testing.T) {
	cases := []struct {
		root, path string
		want       bool
	}{
		{"/", "/a/b", true},
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/b", "/a", false},
		{"/a/b/", "/a/b/c", true},
		{"/a/b", "/a/b/../b/c", true},
		{"/a/b", "/a/b/../c", false},
		{"/a/b", "/a/b/.", true},
		{"/a/b", "/a/./b/c", true},
		{"/home/user/.local/state/tokenbadger", "/home/user/.local/state/tokenbadger/cache", true},
		{"/home/user/.local/state/tokenbadger", "/home/user/code/project", false},
		{"/home/user/.config", "/home/user/.config2", false},
		{"/a/..b", "/a/..b/c", true},
	}
	for _, tc := range cases {
		if got := pathContains(tc.root, tc.path); got != tc.want {
			t.Errorf("pathContains(%q, %q) = %v, want %v", tc.root, tc.path, got, tc.want)
		}
	}
	for _, dirty := range []string{"", "rel/path", "/a/b/", "/a//b", "/.", "/./a", "/a/.", "/..", "/../a", "/a/../b"} {
		if isCleanAbsPath(dirty) {
			t.Errorf("isCleanAbsPath(%q) = true, want false", dirty)
		}
	}
	for _, clean := range []string{"/", "/a", "/home/user/.local/state/tokenbadger", "/.config", "/a/..b"} {
		if !isCleanAbsPath(clean) {
			t.Errorf("isCleanAbsPath(%q) = false, want true", clean)
		}
	}
	allocs := testing.AllocsPerRun(100, func() {
		if !pathContains("/home/user/code", "/home/user/code/project/sub") {
			t.Fatal("unexpected false")
		}
		if pathContains("/home/user/code", "/home/user/code2/project") {
			t.Fatal("unexpected true")
		}
		if !pathContains("/home/user/.local/state/tokenbadger", "/home/user/.local/state/tokenbadger/cache") {
			t.Fatal("unexpected false for dot-directory path")
		}
		if pathContains("/home/user/.local/state/tokenbadger", "/home/user/code/project") {
			t.Fatal("unexpected true for dot-directory stateDir")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for clean pathContains, got %v", allocs)
	}
}

func TestOpenDiscoveryChildSecurity(t *testing.T) {
	base := t.TempDir()
	child := filepath.Join(base, "repo")
	outside := t.TempDir()
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}

	parent, err := openDiscoveryDirectory(base)
	if err != nil {
		t.Fatalf("openDiscoveryDirectory: %v", err)
	}
	defer parent.Close()

	cf, err := openDiscoveryChild(parent, "repo", child)
	if err != nil {
		t.Fatalf("openDiscoveryChild(valid): %v", err)
	}
	cf.Close()

	if _, err := openDiscoveryChild(parent, "link", filepath.Join(base, "link")); err == nil {
		t.Fatal("expected symlink child to be rejected")
	}
	if _, err := openDiscoveryChild(parent, "..", filepath.Dir(base)); err == nil {
		t.Fatal("expected .. child to be rejected")
	}
	if _, err := openDiscoveryChild(parent, "a/b", filepath.Join(base, "a/b")); err == nil {
		t.Fatal("expected slash child name to be rejected")
	}
}
