package discovery

import (
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"os"
	"path/filepath"
	"testing"
)

func TestCachedStateGuardUsesRetainedScopeWithoutProducerCanonicalization(t *testing.T) {
	base := t.TempDir()
	producer := filepath.Join(base, "producer")
	alias := filepath.Join(base, "alias")
	os.Mkdir(producer, 0700)
	os.Symlink(producer, alias)
	unresolved := []collector.Root{{Path: alias, Workspace: alias, Kind: collector.ActivityRegistration}}
	state := filepath.Join(producer, "cache")
	if !StateOverlapsSources(unresolved, state) {
		t.Fatal("live canonical safety lost")
	}
	if StateOverlapsSourcesCached(unresolved, state) {
		t.Fatal("cached guard resolved a producer symlink")
	}
	retained := []collector.Root{{Path: producer, Workspace: producer, Kind: collector.ActivityRegistration}}
	if !StateOverlapsSourcesCached(retained, state) {
		t.Fatal("retained canonical scope not protected")
	}
	os.Rename(producer, producer+"-offline")
	if !StateOverlapsSourcesCached(retained, state) {
		t.Fatal("producer availability changed cached scope")
	}
}
func TestCachedStateGuardNestedNamespacesAndSafeOwnedState(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	roots := []collector.Root{{Path: filepath.Join(workspace, collector.RelativeRoot), Workspace: workspace, Kind: collector.WorkspaceRegistration}}
	for _, relative := range []string{"repo/.pi/cache", "repo/.claude/cache", "repo/.yolo/home/pi/cache", "repo/.yolo/agent-activity/cache"} {
		if !StateOverlapsSourcesCached(roots, filepath.Join(workspace, relative)) {
			t.Fatal("overlap accepted", relative)
		}
	}
	for _, path := range []string{filepath.Join(workspace, "repo/.yolo/durable/cache"), workspace + "-sibling/.pi/cache"} {
		if StateOverlapsSourcesCached(roots, path) {
			t.Fatal("durable sibling rejected", path)
		}
	}
	state := filepath.Join(base, "state")
	os.Mkdir(state, 0700)
	alias := filepath.Join(base, "state-alias")
	os.Symlink(state, alias)
	if e := SafePath(alias, true); e == nil {
		t.Fatal("cached caller's owned-state validation accepted link")
	}
	if e := SafePath(state, true); e != nil {
		t.Fatal(e)
	}
}
