package spend

import (
	"path/filepath"
	"testing"
)

func TestRepairMetadataDoesNotConsumeTranscriptSchedule(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	dir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	a := filepath.Join(dir, "a.jsonl")
	writeRows(t, a, testHeader("a", repo, ""), testPi("a", 1))
	many := []map[string]any{testHeader("b", repo, "")}
	for i := 0; i < 20; i++ {
		many = append(many, testPi(string(rune('a'+i)), 1))
	}
	writeRows(t, filepath.Join(dir, "b.jsonl"), many...)
	meta := []map[string]any{}
	for i := 0; i < 20; i++ {
		meta = append(meta, map[string]any{})
	}
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v1/a.jsonl"), meta...)
	for i := 0; i < 4; i++ {
		if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1}); err != nil {
			t.Fatal(err)
		}
	}
	sources, err := loadSources(testContext, e.db)
	if err != nil {
		t.Fatal(err)
	}
	if sources[a].Cursor == 0 {
		t.Fatal("metadata-only batches consumed transcript fairness schedule")
	}
}
