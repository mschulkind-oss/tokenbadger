package spend

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestClaudeMetadataFreshProcess(t *testing.T) {
	if os.Getenv("BEDROCK_SPEND_SYNTHETIC_CHILD") == "1" {
		root := os.Getenv("BEDROCK_SPEND_SYNTHETIC_ROOT")
		db := os.Getenv("BEDROCK_SPEND_SYNTHETIC_DB")
		e, err := Open(testContext, db, Options{2})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		s := mustUpdate(t, e, SourceConfig{WorkspaceRoots: []string{root}})
		assertMetadataNoop(t, s)
		r := mustReport(t, e, ReportQuery{})
		if r.ClaudeMetadata.MatchedKeys != 1 || r.Today.BillingEvidence["enriched_requests"] != 1 {
			t.Fatal("restart evidence missing")
		}
		return
	}
	e, cfg, repo, db := testEngine(t, 2)
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), joinedClaude("msg_a", "r", 1))
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	mustReport(t, e, ReportQuery{})
	e.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestClaudeMetadataFreshProcess$")
	cmd.Env = append(os.Environ(), "BEDROCK_SPEND_SYNTHETIC_CHILD=1", "BEDROCK_SPEND_SYNTHETIC_ROOT="+repo, "BEDROCK_SPEND_SYNTHETIC_DB="+db)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("new process: %v %s", err, out)
	}
}
