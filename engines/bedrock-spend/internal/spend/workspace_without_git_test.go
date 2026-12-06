package spend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegisteredWorkspaceHistoryWithoutGit(t *testing.T) {
	e, cfg, root, _ := testEngine(t, 1)
	if err := os.Remove(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	writeRows(t, filepath.Join(root, ".yolo/home/pi/agent/sessions/a.jsonl"), testHeader("pi", root, ""), testPi("pi-response", 3))
	c := testClaude("claude-response", 5)
	c["cwd"] = root
	writeRows(t, filepath.Join(root, ".yolo/home/claude/projects/a.jsonl"), c)
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 1})
	if n := focusedCount(t, e, UsageQuery{WorkspaceRoots: []string{root}}, "selected-response"); n != 2 {
		t.Fatalf("registered non-Git workspace lost history: %d responses", n)
	}
	if n := focusedCount(t, e, UsageQuery{WorkspaceRoots: []string{root + "-sibling"}}, "selected-response"); n != 0 {
		t.Fatalf("sibling scope leaked %d responses", n)
	}
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 1})
	if n := focusedCount(t, e, UsageQuery{}, "selected-response"); n != 2 {
		t.Fatalf("warm discovery duplicates: %d", n)
	}
}
