package spend

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeMetadataKnownNonBedrockBadUsageExcluded(t *testing.T) {
	for name, output := range map[string]int64{"invalid": -1, "sum-overflow": math.MaxInt64} {
		t.Run(name, func(t *testing.T) {
			e, cfg, repo, _ := testEngine(t, 1)
			a := joinedClaude("msg_a", "r", 1)
			a["message"].(map[string]any)["usage"].(map[string]any)["output_tokens"] = output
			writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), a)
			writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_VERTEX", 1))
			if _, err := e.Update(testContext, cfg, false); err != nil {
				t.Fatalf("unrelated usage invalidated valid non-Bedrock evidence: %v", err)
			}
			p := metadataPrice(t, e)
			if p.Status != "excluded" || p.BillingMetadata == nil || p.BillingMetadata.Status != "resolved" || p.Tokens != nil {
				t.Fatalf("confirmed non-Bedrock usage must not enter AWS accounting: %+v", p)
			}
			r := mustReport(t, e, ReportQuery{})
			if r.Today.ExcludedEvents != 1 || r.Today.Events != 0 || r.Today.UnpricedEvents != 0 || r.Today.BillingEvidence["non_bedrock_requests"] != 1 {
				t.Fatalf("excluded usage counts: %+v", r.Today)
			}
			for _, ev := range mustEvents(t, e) {
				if ev.Provider != nil || encode(ev.RawUsage["output_tokens"]) != encode(output) {
					t.Fatalf("raw facts changed: %+v", ev)
				}
			}
		})
	}
	// Exclusion remains safe even if a caller supplies normalized counters.
	s, err := contribution(Event{}, Price{Status: "excluded", Tokens: &Tokens{Input: integer(math.MaxInt64), Output: integer(1)}})
	if err != nil || s.ExcludedEvents != 1 || s.Events != 0 {
		t.Fatalf("excluded counter summation: %+v %v", s, err)
	}
}

func TestClaudeMetadataDiscoveryDiagnosticsRecover(t *testing.T) {
	t.Run("last unsupported directory removed", func(t *testing.T) {
		e, cfg, repo, _ := testEngine(t, 1)
		bad := filepath.Join(repo, ".yolo/home/claude/projects/.bedrock-spend/claude-v2")
		if err := os.MkdirAll(bad, 0700); err != nil {
			t.Fatal(err)
		}
		mustUpdate(t, e, cfg)
		if m := mustReport(t, e, ReportQuery{}).ClaudeMetadata; m == nil || len(m.Diagnostics) == 0 {
			t.Fatal("missing unsupported-directory diagnostic")
		}
		if err := os.Remove(bad); err != nil {
			t.Fatal(err)
		}
		mustUpdate(t, e, cfg)
		if m := mustReport(t, e, ReportQuery{}).ClaudeMetadata; m != nil {
			t.Fatalf("removed discovery problem retained: %+v", m)
		}
	})
	t.Run("reserved directory recovered", func(t *testing.T) {
		e, cfg, repo, _ := testEngine(t, 1)
		root := filepath.Join(repo, ".yolo/home/claude/projects")
		writeRows(t, filepath.Join(root, "a.jsonl"), joinedClaude("msg_a", "r", 1))
		reserved := filepath.Join(root, ".bedrock-spend")
		if err := os.Symlink(t.TempDir(), reserved); err != nil {
			t.Fatal(err)
		}
		mustUpdate(t, e, cfg)
		if err := os.Remove(reserved); err != nil {
			t.Fatal(err)
		}
		writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
		mustUpdate(t, e, cfg)
		m := mustReport(t, e, ReportQuery{}).ClaudeMetadata
		if m == nil || m.MatchedKeys != 1 || len(m.Diagnostics) != 0 || metadataPrice(t, e).Status != "priced" {
			t.Fatalf("recovered directory still warns: %+v", m)
		}
	})
}
