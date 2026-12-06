package discovery

import (
	"path/filepath"
	"testing"
)

func TestIntegrationDurableSibling(t *testing.T) {
	w := t.TempDir()
	p := Profile{Version: 1, Workspaces: []string{w}, StateDir: filepath.Join(w, ".yolo/durable/state")}
	if _, err := p.Roots(nil, nil, ""); err != nil {
		t.Fatal("durable sibling rejected", err)
	}
	for _, rel := range []string{".yolo/home/cache", ".yolo/agent-activity/cache", ".claude/cache", ".pi/cache"} {
		p.StateDir = filepath.Join(w, rel)
		if _, err := p.Roots(nil, nil, ""); err == nil {
			t.Fatal("producer overlap accepted", rel)
		}
	}
}
