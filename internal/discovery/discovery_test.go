package discovery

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
