package discovery

import (
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"os"
	"path/filepath"
	"testing"
)

func TestNestedProducerStateOverlap(t *testing.T) {
	w := t.TempDir()
	if err := os.MkdirAll(filepath.Join(w, "repo", ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	p := Profile{Version: 1, Workspaces: []string{w}}
	for _, rel := range []string{"repo/.yolo/home/claude/projects/state", "repo/.yolo/agent-activity/state", "repo/.claude/state", "repo/.pi/state", "repo/deeper/.yolo/home/state"} {
		p.StateDir = filepath.Join(w, rel)
		if _, err := p.Roots(nil, nil, ""); err == nil {
			t.Errorf("accepted nested producer %s", rel)
		}
	}
	for _, rel := range []string{"repo/.yolo/durable/state", "repo/.pi-other/state", "repo/.yolo/home-other/state"} {
		p.StateDir = filepath.Join(w, rel)
		if _, err := p.Roots(nil, nil, ""); err != nil {
			t.Errorf("rejected safe sibling %s: %v", rel, err)
		}
	}
}

func TestStateOverlapCanonicalAliasesAndExactRoots(t *testing.T) {
	w := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(w, alias); err != nil {
		t.Fatal(err)
	}
	r := collector.Root{Workspace: alias, Path: filepath.Join(alias, collector.RelativeRoot), Kind: collector.WorkspaceRegistration}
	if !StateOverlapsSources([]collector.Root{r}, filepath.Join(w, "repo/.pi/cache")) {
		t.Fatal("canonical workspace alias escaped producer guard")
	}
	if StateOverlapsSources([]collector.Root{r}, filepath.Join(w, "repo/.yolo/durable/cache")) {
		t.Fatal("alias rejected durable sibling")
	}
	source := filepath.Join(w, "explicit")
	r = collector.Root{Workspace: source, Path: source, Kind: collector.ActivityRegistration}
	if !StateOverlapsSources([]collector.Root{r}, filepath.Join(source, "state")) {
		t.Fatal("exact source overlap accepted")
	}
	if StateOverlapsSources([]collector.Root{r}, source+"-sibling/state") {
		t.Fatal("sibling prefix rejected")
	}
}
