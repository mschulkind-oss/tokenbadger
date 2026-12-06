package discovery

import (
	"context"
	"fmt"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDiscoveryRetainedHistoricalMembershipIsDisclosed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	marker := filepath.Join(root, "a", ".git")
	os.MkdirAll(marker, 0700)
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || len(s.Roots) != 1 {
		t.Fatal(e, s)
	}
	os.Rename(marker, marker+"-removed")
	s, e = p.Discover(context.Background(), s)
	if e != nil || !s.Complete || len(s.Roots) != 1 {
		t.Fatal(e, s)
	}
	found := false
	for _, d := range s.Diagnostics {
		if d.Code == "retained-workspace" && d.Count == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("historical retained scope not disclosed")
	}
}

func TestShallowWorkspaceFoundWhileQueueIsFull(t *testing.T) {
	home := t.TempDir()
	collection := filepath.Join(home, "code")
	for _, d := range []string{"wide/a", "wide/b", "zzz-late/.yolo"} {
		if e := os.MkdirAll(filepath.Join(collection, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	p := Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}}
	stuck := collector.DiscoverySnapshot{Version: 1, Collections: []string{collection}, Roots: []collector.Root{}, NativeRoots: map[string][]string{}, Diagnostics: []collector.DiscoveryDiagnostic{}}
	for i := 0; i < maxResume; i++ {
		stuck.Resume = append(stuck.Resume, fmt.Sprintf(`{"Collection":%q,"Relative":"wide"}`, collection))
	}
	s, expanded, e := p.DiscoverCounted(context.Background(), stuck)
	if e != nil || expanded == 0 || len(s.Resume) > maxResume {
		t.Fatal(e, expanded, len(s.Resume))
	}
	if !slices.ContainsFunc(s.Roots, func(r collector.Root) bool { return r.Workspace == filepath.Join(collection, "zzz-late") }) {
		t.Fatalf("shallow workspace not discovered: %v", s.Roots)
	}
}

func TestLateSiblingAmongMoreDirectoriesThanTheQueueCap(t *testing.T) {
	home := t.TempDir()
	collection := filepath.Join(home, "code")
	for i := 0; i < maxResume+500; i++ {
		if e := os.MkdirAll(filepath.Join(collection, fmt.Sprintf("d%05d", i)), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.MkdirAll(filepath.Join(collection, "zzz-late", ".yolo"), 0700); e != nil {
		t.Fatal(e)
	}
	p := Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}}
	s, e := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if e != nil || len(s.Roots) != 1 || s.Roots[0].Workspace != filepath.Join(collection, "zzz-late") {
		t.Fatal(e, s.Roots)
	}
}
