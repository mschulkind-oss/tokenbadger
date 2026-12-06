package spend

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func metadataPrice(t *testing.T, e *Engine) Price {
	t.Helper()
	ps, err := e.Prices(testContext)
	if err != nil {
		t.Fatal(err)
	}
	return ps["claude:msg_a"]
}
func TestClaudeMetadataIdentityMembership(t *testing.T) {
	for _, kind := range []string{"incomplete", "conflict", "exact"} {
		t.Run(kind, func(t *testing.T) {
			e, cfg, repo, _ := testEngine(t, 2)
			a := joinedClaude("msg_a", "r", 0)
			b := joinedClaude("msg_a", "r", 0)
			if kind == "incomplete" {
				delete(b, "requestId")
			}
			if kind == "conflict" {
				b["requestId"] = "other"
			}
			writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), a, b)
			writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_VERTEX", 1))
			mustUpdate(t, e, cfg)
			p := metadataPrice(t, e)
			want := "excluded"
			status := "resolved"
			if kind == "incomplete" {
				want = "unpriced"
				status = "unknown"
			}
			if kind == "conflict" {
				want = "unpriced"
				status = "conflict"
			}
			if p.Status != want || p.BillingMetadata.Status != status {
				t.Fatalf("%s %+v", kind, p)
			}
			q := ReportQuery{Assumptions: []Assumption{{Values: map[string]string{"provider": "non-bedrock"}}}}
			mustReport(t, e, q)
			if metadataPrice(t, e).Status != want {
				t.Fatal("assumption repaired identity")
			}
		})
	}
}
func TestClaudeMetadataStrictDimensionsAndProviderGuards(t *testing.T) {
	for _, kind := range []string{"unknown-zero", "bedrock-tier-missing-zero", "bedrock-route-missing-zero", "nonbedrock", "raw-conflict", "route-conflict", "snapshot-conflict"} {
		t.Run(kind, func(t *testing.T) {
			e, cfg, repo, _ := testEngine(t, 1)
			a := joinedClaude("msg_a", "r", 0)
			backend := "CLAUDE_CODE_USE_BEDROCK"
			m := a["message"].(map[string]any)
			m["usage"].(map[string]any)["input_tokens"] = 0
			switch kind {
			case "unknown-zero":
				backend = ""
			case "bedrock-tier-missing-zero":
				delete(m["usage"].(map[string]any), "service_tier")
			case "bedrock-route-missing-zero":
				m["model"] = "anthropic.claude-opus-5-5"
			case "nonbedrock":
				backend = "CLAUDE_CODE_USE_VERTEX"
			case "raw-conflict":
				m["provider"] = "anthropic"
			case "route-conflict":
				a["route"] = "us_geo"
			}
			p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
			writeRows(t, p, a)
			if kind == "snapshot-conflict" {
				b := joinedClaude("msg_a", "r", 0)
				b["message"].(map[string]any)["usage"].(map[string]any)["input_tokens"] = 1
				appendRow(t, p, b)
			}
			writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", backend, 1))
			mustUpdate(t, e, cfg)
			priced := metadataPrice(t, e)
			want := "unpriced"
			if kind == "nonbedrock" {
				want = "excluded"
			}
			if priced.Status != want || priced.CostUSD != nil {
				t.Fatalf("%s %+v", kind, priced)
			}
			mustReport(t, e, ReportQuery{Assumptions: []Assumption{{Values: map[string]string{"provider": "amazon-bedrock", "tier": "standard", "route": "global"}}}})
			if strings.HasPrefix(kind, "bedrock-") && metadataPrice(t, e).Status != "zero-usage" {
				t.Fatalf("dimension assumption %+v", metadataPrice(t, e))
			}
			if kind == "unknown-zero" && metadataPrice(t, e).Status != "unpriced" {
				t.Fatal("provider assumed over unknown")
			}
		})
	}
}
func TestClaudeMetadataDuplicatesStaleAndWriterReuse(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	j := metadataPath(repo)
	j2 := filepath.Join(filepath.Dir(j), "b.jsonl")
	writeRows(t, p, joinedClaude("msg_a", "r", 1), joinedClaude("msg_b", "s", 2))
	a := metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1)
	writeRows(t, j, a)
	writeRows(t, j2, a)
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "priced" {
		t.Fatal("identical duplicate")
	}
	os.Remove(j2)
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "priced" {
		t.Fatal("stale redundant identical")
	}
	b := metadataFixture("claude-session", "s", "CLAUDE_CODE_USE_VERTEX", 1)
	writeRows(t, j2, b)
	mustUpdate(t, e, cfg)
	ps, _ := e.Prices(testContext)
	if ps["claude:msg_a"].BillingMetadata.Status != "conflict" || ps["claude:msg_b"].BillingMetadata.Status != "conflict" {
		t.Fatalf("reuse %+v", ps)
	}
	writeRows(t, j2)
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "priced" {
		t.Fatal("reuse removal not invalidated")
	}
	unknown := metadataFixture("claude-session", "r", "", 2)
	appendRow(t, j, unknown)
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "unpriced" {
		t.Fatal("known unknown first/last wins")
	}
	os.Remove(j)
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).BillingMetadata.Status != "conflict" {
		t.Fatal("stale contradiction bypass")
	}
}
func TestClaudeMetadataStaleIndependentRawProvider(t *testing.T) {
	for _, raw := range []string{"", "bedrock", "anthropic"} {
		t.Run(raw, func(t *testing.T) {
			e, cfg, repo, _ := testEngine(t, 1)
			a := joinedClaude("msg_a", "r", 1)
			backend := "CLAUDE_CODE_USE_BEDROCK"
			if raw != "" {
				a["message"].(map[string]any)["provider"] = raw
			}
			if raw == "anthropic" {
				backend = "CLAUDE_CODE_USE_VERTEX"
			}
			writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), a)
			writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", backend, 1))
			mustUpdate(t, e, cfg)
			os.Remove(metadataPath(repo))
			mustUpdate(t, e, cfg)
			p := metadataPrice(t, e)
			want := "unpriced"
			if raw == "bedrock" {
				want = "priced"
			}
			if raw == "anthropic" {
				want = "excluded"
			}
			if p.Status != want || p.BillingMetadata.Status != "stale" {
				t.Fatalf("%s %+v", raw, p)
			}
			r := mustReport(t, e, ReportQuery{})
			if r.Today.BillingEvidence["stale_requests"] != 1 {
				t.Fatal("terminal stale missing")
			}
		})
	}
}
func TestClaudeMetadataRollbackAndOldNativeBackfill(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, joinedClaude("msg_a", "r", 1))
	mustUpdate(t, e, cfg)
	prior := mustReport(t, e, ReportQuery{})
	beforePrice := metadataPrice(t, e)
	e.db.Exec("CREATE TRIGGER fail_metadata BEFORE INSERT ON claude_metadata_records BEGIN SELECT RAISE(ABORT,'synthetic'); END")
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	if _, err := e.Update(testContext, cfg, false); err == nil {
		t.Fatal("expected rollback")
	}
	var n int
	e.db.QueryRow("SELECT count(*) FROM claude_metadata_sources").Scan(&n)
	if n != 0 {
		t.Fatal("cursor/source leaked")
	}
	if !reflect.DeepEqual(beforePrice, metadataPrice(t, e)) {
		t.Fatal("price leaked")
	}
	e.db.Exec("DROP TRIGGER fail_metadata")
	mustUpdate(t, e, cfg)
	cancelled, cancel := context.WithCancel(testContext)
	cancel()
	if _, err := e.Update(cancelled, cfg, true); err == nil {
		t.Fatal("cancellation ignored")
	}
	// Simulate the previously deployed native-v2 schema with no extension. The
	// retained observation facts are the migration input, not reopened histories.
	os.Remove(metadataPath(repo))
	mustUpdate(t, e, cfg)
	writeRows(t, metadataPath(repo))
	mustUpdate(t, e, cfg)
	for _, table := range []string{"claude_billing_metadata", "claude_request_identity", "claude_request_keys", "claude_observation_keys", "claude_metadata_key_state", "claude_metadata_records", "claude_metadata_sources", "claude_metadata_diagnostics"} {
		if _, err := e.db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	e.db.Exec("DELETE FROM settings WHERE key IN ('claude_metadata_version','claude_metadata_summary')")
	e.Close()
	e, err := Open(testContext, db, Options{1})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	os.Remove(metadataPath(repo))
	s := mustUpdate(t, e, cfg)
	assertNoop(t, s)
	after := mustReport(t, e, ReportQuery{})
	if encode(prior.Today) != encode(after.Today) {
		t.Fatalf("migration changed baseline %s / %s", encode(prior.Today), encode(after.Today))
	}
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	s = mustUpdate(t, e, cfg)
	if s.FilesOpened != 0 || metadataPrice(t, e).Status != "priced" {
		t.Fatal("backfill did not join")
	}
}
func TestClaudeMetadataBoundedLinesPrivacyAndDiscovery(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, joinedClaude("msg_a", "r", 1))
	j := metadataPath(repo)
	writeRows(t, j)
	f, _ := os.OpenFile(j, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString(strings.Repeat("PRIVACY_SENTINEL", 10000) + "\n")
	f.WriteString(encode(metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1)) + "\n")
	f.Close()
	os.Link(j, filepath.Join(filepath.Dir(j), "alias.jsonl"))
	s := mustUpdate(t, e, cfg)
	if s.ClaudeMetadataScan.FilesOpened != 1 || len(mustEvents(t, e)) != 1 || metadataPrice(t, e).Status != "priced" {
		t.Fatal("metadata became usage or alias duplicate")
	}
	r := mustReport(t, e, ReportQuery{})
	if r.ClaudeMetadata.Records != 1 || strings.Contains(encode(r), "PRIVACY_SENTINEL") {
		t.Fatal("coverage/privacy")
	}
	if !strings.Contains(encode(r.ClaudeMetadata.Diagnostics), `"offset":0`) {
		t.Fatal("offset zero omitted")
	}
	e.db.Exec("UPDATE settings SET value='0' WHERE key='resync'")
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
	writeRows(t, filepath.Join(filepath.Dir(filepath.Dir(j)), "claude-v2/x.jsonl"), joinedClaude("msg_never_usage", "r", 100))
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 1 {
		t.Fatal("unsupported metadata became usage")
	}
}

func TestClaudeMetadataReportEvidenceSubtractionAndFilteredCounts(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	a := joinedClaude("msg_a", "r", 0)
	a["message"].(map[string]any)["usage"].(map[string]any)["input_tokens"] = 0
	writeRows(t, p, a)
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	r := mustReport(t, e, ReportQuery{})
	if r.Today.BillingEvidence["matched_requests"] != 1 || r.Today.BillingEvidence["bedrock_requests"] != 1 || r.Today.ZeroUsageEvents != 1 {
		t.Fatalf("zero report %+v", r.Today)
	}
	filtered := mustReport(t, e, ReportQuery{Agents: []string{"pi"}})
	if filtered.Today.BillingEvidence != nil || filtered.ClaudeMetadata.MatchedKeys != 1 {
		t.Fatal("global vs filtered coverage")
	}
	writeRows(t, metadataPath(repo))
	mustUpdate(t, e, cfg)
	r = mustReport(t, e, ReportQuery{})
	if r.Today.BillingEvidence != nil {
		t.Fatal("last evidence not removed")
	}
}

func TestClaudeMetadataCacheTTLPartialAndAssumptionConflictEvidence(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	a := joinedClaude("msg_a", "r", 1)
	a["message"].(map[string]any)["usage"].(map[string]any)["cache_creation_input_tokens"] = 2
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), a)
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	p := metadataPrice(t, e)
	if p.Status != "unpriced" || p.CostUSD != nil || p.KnownCostUSD == "0" || !strings.Contains(encode(p.Reasons), "cache-ttl-unknown") {
		t.Fatalf("TTL %+v", p)
	}
	r := mustReport(t, e, ReportQuery{Assumptions: []Assumption{{Values: map[string]string{"route": "us_geo"}}}})
	p = metadataPrice(t, e)
	if p.Status != "unpriced" || p.BillingMetadata.Status != "conflict" || r.Today.BillingEvidence["conflict_requests"] != 1 {
		t.Fatalf("assumed route conflict %+v %+v", p, r.Today)
	}
}
