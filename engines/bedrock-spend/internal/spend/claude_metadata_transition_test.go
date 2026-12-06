package spend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClaudeMetadataAtimePartialRewriteFullAndEscapingSource(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, joinedClaude("msg_a", "r", 1))
	j := metadataPath(repo)
	writeRows(t, j, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	st, _ := os.Stat(j)
	if err := os.Chtimes(j, time.Now().Add(time.Hour), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	s := mustUpdate(t, e, cfg)
	if s.ClaudeMetadataScan.FilesOpened != 1 {
		t.Fatal("ctime must remain checked")
	}
	os.ReadFile(j) // real atime-only read, unlike Chtimes which changes ctime
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
	// Truncated UTF-8 and all incomplete bytes leave the complete cursor intact.
	f, _ := os.OpenFile(j, os.O_APPEND|os.O_WRONLY, 0600)
	f.Write([]byte{0xc3})
	f.Close()
	s = mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "priced" || s.RequestsRepriced != 0 {
		t.Fatal("partial tail revoked complete proof")
	}
	f, _ = os.OpenFile(j, os.O_APPEND|os.O_WRONLY, 0600)
	f.Write([]byte{0xa9, '\n'})
	f.Close()
	s = mustUpdate(t, e, cfg)
	if s.RequestsRepriced != 0 {
		t.Fatal("invalid line repriced unrelated proof")
	}
	if _, err := e.Update(testContext, cfg, true); err != nil {
		t.Fatal(err)
	}
	if metadataPrice(t, e).Status != "priced" {
		t.Fatal("full scan lost proof")
	}
	// Replace a formerly approved source with a symlink outside all roots. Keep
	// its prior allowlisted evidence stale; never parse the escaping content.
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	writeRows(t, outside, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_VERTEX", 2))
	os.Remove(j)
	if err := os.Symlink(outside, j); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, e, cfg)
	price := metadataPrice(t, e)
	if price.Status != "unpriced" || price.BillingMetadata.Status != "stale" {
		t.Fatalf("escape %+v", price)
	}
	os.Remove(j)
	writeRows(t, j, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "priced" {
		t.Fatal("restore")
	}
}
func TestClaudeMetadataSessionIsolationAndUnjoinable(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), joinedClaude("msg_a", "r", 1))
	other := metadataFixture("another-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1)
	missing := metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 2)
	missing["request_id"] = nil
	missing["diagnostics"] = []string{"request-id-missing"}
	writeRows(t, metadataPath(repo), other, missing)
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).BillingMetadata != nil {
		t.Fatal("heuristic/cross session join")
	}
	r := mustReport(t, e, ReportQuery{})
	if r.ClaudeMetadata.UnjoinableRecords != 1 || r.ClaudeMetadata.UnmatchedKeys != 1 || r.ClaudeMetadata.MatchedKeys != 0 {
		t.Fatalf("coverage %+v", r.ClaudeMetadata)
	}
}

func TestClaudeMetadataReservedDirectoryEscapeDiagnostic(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	root := filepath.Join(repo, ".yolo/home/claude/projects")
	writeRows(t, filepath.Join(root, "a.jsonl"), joinedClaude("msg_a", "r", 1))
	outside := t.TempDir()
	writeRows(t, filepath.Join(outside, "claude-v1/a.jsonl"), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	if err := os.Symlink(outside, filepath.Join(root, ".bedrock-spend")); err != nil {
		t.Fatal(err)
	}
	s := mustUpdate(t, e, cfg)
	if s.ClaudeMetadataScan == nil || s.ClaudeMetadataScan.FilesOpened != 0 || metadataPrice(t, e).BillingMetadata != nil {
		t.Fatal("reserved escape parsed")
	}
	r := mustReport(t, e, ReportQuery{})
	if r.ClaudeMetadata == nil || len(r.ClaudeMetadata.Diagnostics) == 0 || r.ClaudeMetadata.Diagnostics[0].Code != "claude-metadata-unreadable-source" {
		t.Fatalf("fixed diagnostic %+v", r.ClaudeMetadata)
	}
}
