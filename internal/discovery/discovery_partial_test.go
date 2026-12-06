package discovery

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestDiscoveryCycleFailureNotForgottenAtLastPage(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	for i := 0; i < 300; i++ {
		os.MkdirAll(filepath.Join(root, fmt.Sprintf("w%03d", i), ".git"), 0700)
	}
	p := Profile{CollectionPaths: []string{filepath.Join(base, "aaa-missing"), root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s := collector.DiscoverySnapshot{}
	for i := 0; i < 20; i++ {
		var e error
		s, e = p.Discover(context.Background(), s)
		if e != nil {
			t.Fatal(e)
		}
		if len(s.Resume) == 0 {
			break
		}
	}
	if s.Complete || len(s.Resume) != 0 || len(s.Roots) != 300 {
		t.Fatal(s.Complete, len(s.Resume), len(s.Roots))
	}
	found := false
	for _, d := range s.Diagnostics {
		if d.Code == "collection-unavailable" {
			found = true
		}
	}
	if !found {
		t.Fatal("cycle failure was lost")
	}
}

func TestDiscoverySnapshotCloneDoesNotAlias(t *testing.T) {
	s := collector.DiscoverySnapshot{Collections: []string{"a"}, Roots: []collector.Root{{Path: "a"}}, NativeRoots: map[string][]string{"pi": {"a"}}, Diagnostics: []collector.DiscoveryDiagnostic{{Code: "a"}}, Resume: []string{"a"}}
	c := s.Clone()
	c.Collections[0] = "b"
	c.Roots[0].Path = "b"
	c.NativeRoots["pi"][0] = "b"
	c.Diagnostics[0].Code = "b"
	c.Resume[0] = "b"
	if s.Collections[0] != "a" || s.Roots[0].Path != "a" || s.NativeRoots["pi"][0] != "a" || s.Diagnostics[0].Code != "a" || s.Resume[0] != "a" {
		t.Fatal("snapshot alias")
	}
}
