package discovery

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestOptionalNativeDefaultRemainsHealthyThenRetains(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	p := Profile{CollectionPaths: []string{}, StateDir: filepath.Join(home, "state")}
	s := collector.DiscoverySnapshot{}
	for i := 0; i < 2; i++ {
		var e error
		s, e = p.Discover(context.Background(), s)
		if e != nil || !s.Complete || len(s.NativeRoots["pi"]) != 0 {
			t.Fatalf("optional absence %d: %v %#v", i, e, s)
		}
	}
	pi := filepath.Join(home, ".pi", "agent", "sessions")
	os.MkdirAll(pi, 0700)
	s, e := p.Discover(context.Background(), s)
	if e != nil || !s.Complete || len(s.NativeRoots["pi"]) != 1 {
		t.Fatal(e, s)
	}
	os.Rename(pi, pi+"-offline")
	s, e = p.Discover(context.Background(), s)
	if e != nil || s.Complete || len(s.NativeRoots["pi"]) != 1 {
		t.Fatal(e, s)
	}
}
func TestDiscoveryCanceledAndResumeValidation(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	os.MkdirAll(filepath.Join(root, "a", ".git"), 0700)
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, e := p.Discover(ctx, collector.DiscoverySnapshot{})
	if e != nil || s.Complete || len(s.Resume) == 0 {
		t.Fatal(e, s)
	}
	s.Resume = []string{`{"Collection":"` + root + `","Relative":"../outside","Offset":0}`}
	s, e = p.Discover(context.Background(), s)
	if e != nil || s.Complete || len(s.Roots) != 1 {
		t.Fatal(e, s)
	}
}
func TestDiscoveryConfiguredPermissionAndStateGuards(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	os.MkdirAll(root, 0700)
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(root, "nested", ".pi", "cache")}
	if _, e := p.Discover(context.Background(), collector.DiscoverySnapshot{}); e == nil {
		t.Fatal("producer state accepted")
	}
	p.StateDir = filepath.Join(base, "state")
	p.NativeRoots = map[string][]string{"pi": {filepath.Join(base, "histories")}}
	p.StateDir = filepath.Join(base, "histories", "cache")
	if _, e := p.Discover(context.Background(), collector.DiscoverySnapshot{}); e == nil {
		t.Fatal("native state accepted")
	}
	p.NativeRoots = map[string][]string{}
	p.StateDir = filepath.Join(base, "state")
	os.Chmod(root, 0000)
	defer os.Chmod(root, 0700)
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || s.Complete {
		t.Fatal(e, s)
	}
}
func TestDiscoveryProfileRoundtrip(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	path := filepath.Join(base, "profile.json")
	p := Profile{Version: 1, StateDir: filepath.Join(base, "state")}
	if e := Save(path, p); e != nil {
		t.Fatal(e)
	}
	p, e := Load(path)
	if e != nil || p.CollectionPaths != nil || p.NativeRoots != nil || p.Timezone != DefaultTimezone {
		t.Fatal(e, p)
	}
	p.CollectionPaths = []string{}
	p.NativeRoots = map[string][]string{}
	if e = Save(path, p); e != nil {
		t.Fatal(e)
	}
	p, e = Load(path)
	if e != nil || p.CollectionPaths == nil || p.NativeRoots == nil {
		t.Fatal(e, p)
	}
}
