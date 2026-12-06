package spend

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkClaudeMetadata(b *testing.B) {
	for _, size := range []int{100, 1000, 5000} {
		for _, mode := range []string{"unchanged", "append", "restart", "transcript", "rewrite", "delete-restore"} {
			b.Run(fmt.Sprintf("%d/%s", size, mode), func(b *testing.B) {
				e, cfg, repo, db := testEngine(b, 8)
				p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
				j := metadataPath(repo)
				rows := []map[string]any{}
				records := []map[string]any{}
				for i := 0; i < size; i++ {
					rows = append(rows, joinedClaude(fmt.Sprintf("msg_%d", i), fmt.Sprintf("req-%d", i), 1))
					records = append(records, metadataFixture("claude-session", fmt.Sprintf("req-%d", i), "CLAUDE_CODE_USE_BEDROCK", i+1))
				}
				writeRows(b, p, rows...)
				if mode == "append" {
					writeRows(b, j)
				} else {
					writeRows(b, j, records...)
				}
				started := time.Now()
				cold := mustUpdate(b, e, cfg)
				mustReport(b, e, ReportQuery{})
				b.Logf("cold size=%d update+report=%s transcript_bytes=%d metadata=%+v", size, time.Since(started), cold.BytesRead, cold.ClaudeMetadataScan)
				if mode == "restart" {
					e.Close()
				}
				b.ResetTimer()
				decoded := 0
				repriced := 0
				opens := 0
				for i := 0; i < b.N; i++ {
					if mode == "restart" {
						var err error
						e, err = Open(testContext, db, Options{8})
						if err != nil {
							b.Fatal(err)
						}
					}
					if mode == "append" {
						r := metadataFixture("claude-session", fmt.Sprintf("req-%d", i%size), "CLAUDE_CODE_USE_BEDROCK", size+i+1)
						appendRow(b, j, r)
					}
					if mode == "transcript" {
						appendRow(b, p, joinedClaude(fmt.Sprintf("msg_%d", i%size), fmt.Sprintf("req-%d", i%size), i+2))
					}
					if mode == "rewrite" {
						writeRows(b, j, metadataFixture("claude-session", "req-0", "CLAUDE_CODE_USE_BEDROCK", i+1))
					}
					if mode == "delete-restore" {
						if err := os.Rename(j, j+".old"); err != nil {
							b.Fatal(err)
						}
						removed := mustUpdate(b, e, cfg)
						decoded += removed.ClaudeMetadataScan.RecordsDecoded
						repriced += removed.RequestsRepriced
						opens += removed.FilesOpened
						if err := os.Rename(j+".old", j); err != nil {
							b.Fatal(err)
						}
					}
					s := mustUpdate(b, e, cfg)
					if mode == "unchanged" || mode == "restart" {
						assertMetadataNoop(b, s)
					} else if mode == "append" {
						if s.FilesOpened != 0 || s.ObservationsDecoded != 0 || s.RequestsReselected != 0 || s.RequestsRepriced != 1 || s.ClaudeMetadataScan.FilesOpened != 1 || s.ClaudeMetadataScan.KeysReconciled != 1 || s.ClaudeMetadataScan.RequestsReconciled != 1 {
							b.Fatalf("delta %+v", s)
						}
					}
					decoded += s.ClaudeMetadataScan.RecordsDecoded
					repriced += s.RequestsRepriced
					opens += s.FilesOpened
					mustReport(b, e, ReportQuery{})
					if mode == "restart" {
						e.Close()
					}
				}
				b.ReportMetric(float64(decoded)/float64(b.N), "metadata-decodes/op")
				b.ReportMetric(float64(repriced)/float64(b.N), "reprices/op")
				b.ReportMetric(float64(opens)/float64(b.N), "transcript-opens/op")
			})
		}
	}
}
func TestClaudeMetadataTranscriptAppendIndexedDelta(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, joinedClaude("msg_a", "r", 1))
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1), metadataFixture("claude-session", "later", "CLAUDE_CODE_USE_BEDROCK", 2))
	mustUpdate(t, e, cfg)
	appendRow(t, p, joinedClaude("msg_later", "later", 1))
	s := mustUpdate(t, e, cfg)
	if s.RequestsReselected != 1 || s.RequestsRepriced != 1 || s.ClaudeMetadataScan.FilesOpened != 0 || s.ClaudeMetadataScan.KeysReconciled != 1 {
		t.Fatalf("transcript delta %+v", s)
	}
	os.Chtimes(metadataPath(repo), time.Now(), time.Now())
	mustUpdate(t, e, cfg)
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
}
