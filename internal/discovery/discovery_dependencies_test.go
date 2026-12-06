package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestDiscoveryExcludesGeneratedDependenciesAndKeepsWorktrees(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	repo := filepath.Join(root, "repo")
	worktree := filepath.Join(repo, "envs", "real-worktree")
	fake := filepath.Join(repo, ".wharf", "home", "cache", "copied-repo")
	for _, path := range []string{repo, worktree, fake, filepath.Join(repo, ".direnv", "copied"), filepath.Join(repo, "runtime", "site-packages", "copied"), filepath.Join(repo, "runtime", "dist-packages", "copied")} {
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, err := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if err != nil || !s.Complete || len(s.Roots) != 2 {
		t.Fatalf("generated copies discovered or legitimate worktree lost: %v, %+v", err, s)
	}
	// Explicit registration still grants authority, even under an excluded tool home.
	p.Workspaces = []string{fake}
	s, err = p.Discover(context.Background(), s)
	if err != nil || !s.Complete || len(s.Roots) != 3 {
		t.Fatal("explicit registration was excluded", err, s)
	}
}

func TestDiscoveryDrainsOldGeneratedQueueWithoutDeletingUsefulMembership(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "code")
	repo := filepath.Join(root, "repo")
	fake := filepath.Join(repo, ".wharf", "home", "cache", "copied-repo")
	for _, path := range []string{repo, fake} {
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := collector.Register([]string{repo, fake}, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	prior := collector.DiscoverySnapshot{Version: 1, Collections: []string{root}, Roots: roots, NativeRoots: map[string][]string{}, Complete: false}
	for i := 0; i < maxResume; i++ {
		b, err := json.Marshal(continuation{Collection: root, Relative: fmt.Sprintf("repo/.wharf/home/cache/depenvs/old-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		prior.Resume = append(prior.Resume, string(b))
	}
	p := Profile{CollectionPaths: []string{root}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, err := p.Discover(context.Background(), prior)
	if err != nil || !s.Complete || len(s.Resume) != 0 || len(s.Roots) != 1 || s.Roots[0].Workspace != repo {
		t.Fatalf("old generated queue did not drain safely: roots=%v complete=%v resume=%d diagnostics=%v err=%v", s.Roots, s.Complete, len(s.Resume), s.Diagnostics, err)
	}
	if len(prior.Resume) != maxResume || len(prior.Roots) != 2 {
		t.Fatal("caller-owned retained snapshot mutated")
	}
}
