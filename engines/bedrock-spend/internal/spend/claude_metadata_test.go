package spend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic recorder fixtures mirror the mod's allowlisted wire schema, not a
// second usage stream. They deliberately use response IDs unlike request IDs.
func metadataFixture(session, request, backend string, sequence int) map[string]any {
	flags := map[string]string{}
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_GATEWAY", "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST"} {
		flags[k] = "unset"
	}
	endpoints := map[string]string{}
	for _, k := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_BEDROCK_MANTLE_BASE_URL", "ANTHROPIC_AWS_BASE_URL", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL", "AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_BEDROCK_RUNTIME", "AWS_ENDPOINT_URL_BEDROCK"} {
		endpoints[k] = "unset"
	}
	var provider, reason any
	evidence := "unknown"
	if backend != "" {
		flags[backend] = "on"
	}
	switch backend {
	case "CLAUDE_CODE_USE_BEDROCK":
		provider, evidence = "amazon-bedrock", "native-bedrock-env"
	case "CLAUDE_CODE_USE_VERTEX":
		provider, evidence = "non-bedrock", "native-vertex-env"
	case "CLAUDE_CODE_USE_FOUNDRY":
		provider, evidence = "non-bedrock", "native-foundry-env"
	case "":
		reason = "backend-unproven"
	default:
		reason = "unsupported-backend"
	}
	return map[string]any{"schema_version": 1, "record_type": "request", "writer_id": "0123456789abcdef0123456789abcdef", "sequence": sequence, "captured_at": "2026-10-08T12:00:00.000Z", "session_id": session, "request_id": request, "telemetry_model": "claude-opus-5-5", "provider": provider, "provider_evidence": evidence, "provider_reason": reason, "requested_model": nil, "route": nil, "tier": nil, "flags": flags, "endpoint_overrides": endpoints, "diagnostics": []string{}}
}
func joinedClaude(response, request string, output int) map[string]any {
	r := testClaude(response, output)
	r["requestId"] = request
	return r
}
func metadataPath(repo string) string {
	return filepath.Join(repo, ".yolo/home/claude/projects/.bedrock-spend/claude-v1/a.jsonl")
}
func TestClaudeMetadataDeltaAndRawPreservation(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 4)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, joinedClaude("msg_raw", "req-1", 3), joinedClaude("msg_other", "req-2", 5))
	mustUpdate(t, e, cfg)
	var raw Event
	for _, ev := range mustEvents(t, e) {
		if ev.EventID == "claude:msg_raw" {
			raw = ev
		}
	}
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "req-1", "CLAUDE_CODE_USE_BEDROCK", 1))
	s := mustUpdate(t, e, cfg)
	if s.ObservationsDecoded != 0 || s.FilesOpened != 0 || s.RequestsReselected != 0 || s.RequestsRepriced != 1 || s.ClaudeMetadataScan == nil || s.ClaudeMetadataScan.FilesOpened != 1 {
		t.Fatalf("metadata delta: %+v", s)
	}
	events := mustEvents(t, e)
	var matched Event
	for _, ev := range events {
		if ev.EventID == "claude:msg_raw" {
			matched = ev
		}
	}
	if matched.Provider != nil || matched.BillingMetadata == nil || !matched.BillingMetadata.Enriched || encode(raw.RawUsage) != encode(matched.RawUsage) {
		t.Fatalf("raw/evidence: %+v", matched)
	}
	r := mustReport(t, e, ReportQuery{})
	if r.ClaudeMetadata == nil || r.ClaudeMetadata.MatchedKeys != 1 || r.Today.BillingEvidence["enriched_requests"] != 1 {
		t.Fatalf("report: %+v", r)
	}
	prices, _ := e.Prices(testContext)
	if prices["claude:msg_raw"].Status != "priced" {
		t.Fatalf("price %+v", prices)
	}
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
	e.Close()
	e, err := Open(testContext, db, Options{4})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
	appendRow(t, metadataPath(repo), metadataFixture("claude-session", "not-present", "CLAUDE_CODE_USE_BEDROCK", 2))
	s = mustUpdate(t, e, cfg)
	if s.RequestsRepriced != 0 || s.RequestsReselected != 0 {
		t.Fatalf("unmatched %+v", s)
	}
}
func assertMetadataNoop(t testing.TB, s ScanStats) {
	t.Helper()
	assertNoop(t, s)
	if m := s.ClaudeMetadataScan; m != nil && (m.FilesOpened+m.FilesHashed+m.LinesRead+m.RecordsDecoded+m.KeysReconciled+m.RequestsReconciled != 0 || m.BytesRead+m.CheckpointBytes != 0) {
		t.Fatalf("metadata no-op %+v", m)
	}
}
func TestClaudeMetadataStrictParser(t *testing.T) {
	good := metadataFixture("s", "r", "CLAUDE_CODE_USE_BEDROCK", 1)
	if _, code := parseClaudeMetadata([]byte(encode(good))); code != "" {
		t.Fatal(code)
	}
	cases := map[string]string{"duplicate": strings.Replace(encode(good), `"record_type":"request"`, `"record_type":"request","record_type":"request"`, 1), "trailing": encode(good) + " {}", "utf8": string([]byte{0xff}), "huge": strings.Repeat("x", 16385)}
	for _, key := range []string{"route", "tier", "requested_model", "secret", "provider", "sequence", "captured_at", "writer_id"} {
		r := metadataFixture("s", "r", "CLAUDE_CODE_USE_BEDROCK", 1)
		r[key] = "NEVER_PERSIST_SENTINEL"
		cases[key] = encode(r)
	}
	for name, wire := range cases {
		t.Run(name, func(t *testing.T) {
			if _, code := parseClaudeMetadata([]byte(wire)); code == "" {
				t.Fatal("accepted invalid")
			}
		})
	}
}
func TestClaudeMetadataRewriteDeleteRestoreAndAmbiguity(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	journal := metadataPath(repo)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, journal, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	writeRows(t, p, joinedClaude("msg_a", "r", 1))
	mustUpdate(t, e, cfg)
	assertStatus := func(want string) {
		t.Helper()
		ps, _ := e.Prices(testContext)
		if ps["claude:msg_a"].Status != want {
			t.Fatalf("%s: %+v", want, ps)
		}
	}
	assertStatus("priced")
	appendRow(t, p, joinedClaude("msg_b", "r", 2))
	mustUpdate(t, e, cfg)
	assertStatus("unpriced")
	writeRows(t, p, joinedClaude("msg_a", "r", 1))
	mustUpdate(t, e, cfg)
	assertStatus("priced")
	if err := os.Rename(journal, journal+".old"); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, e, cfg)
	assertStatus("unpriced")
	if err := os.Rename(journal+".old", journal); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, e, cfg)
	assertStatus("priced")
	writeRows(t, journal)
	empty := mustUpdate(t, e, cfg)
	if empty.ClaudeMetadataScan.KeysReconciled != 1 || empty.RequestsRepriced != 1 {
		t.Fatalf("removed key work %+v", empty)
	}
	assertStatus("unpriced")
	if mustEvents(t, e)[0].BillingMetadata != nil {
		t.Fatal("empty rewrite retained proof")
	}
}
func TestClaudeMetadataPrivacyPartialAndConflict(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	j := metadataPath(repo)
	writeRows(t, p, joinedClaude("msg_a", "r", 0))
	writeRows(t, j)
	row := metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_VERTEX", 1)
	wire := encode(row) + "\n"
	os.WriteFile(j, []byte(wire[:40]), 0600)
	mustUpdate(t, e, cfg)
	ps, _ := e.Prices(testContext)
	if ps["claude:msg_a"].BillingMetadata != nil {
		t.Fatal("partial joined")
	}
	f, _ := os.OpenFile(j, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString(wire[40:])
	f.Close()
	mustUpdate(t, e, cfg)
	ps, _ = e.Prices(testContext)
	if ps["claude:msg_a"].Status != "excluded" || ps["claude:msg_a"].BillingMetadata == nil {
		t.Fatalf("excluded %+v", ps)
	}
	appendRow(t, j, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 2))
	mustUpdate(t, e, cfg)
	ps, _ = e.Prices(testContext)
	if ps["claude:msg_a"].Status != "unpriced" || ps["claude:msg_a"].BillingMetadata.Status != "conflict" {
		t.Fatalf("conflict before zero %+v", ps)
	}
	bad := metadataFixture("s", "bad", "", 3)
	bad["prompt"] = "NEVER_PERSIST_SENTINEL"
	appendRow(t, j, bad)
	mustUpdate(t, e, cfg)
	rows, err := e.db.Query("SELECT fact FROM claude_metadata_records")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		rows.Scan(&s)
		if strings.Contains(s, "SENTINEL") {
			t.Fatal("privacy")
		}
	}
	rows.Close()
	b, _ := json.Marshal(mustReport(t, e, ReportQuery{}))
	if strings.Contains(string(b), "SENTINEL") {
		t.Fatal("report privacy")
	}
}
func TestDefaultClaudeProjectsRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, v := range []string{"relative", "/a/../b", "/a\x7fb"} {
		t.Setenv("CLAUDE_CONFIG_DIR", v)
		if _, err := DefaultClaudeProjectsRoot(); err == nil {
			t.Fatalf("accepted %q", v)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/a//./b")
	root, err := DefaultClaudeProjectsRoot()
	if err != nil || root != "/a/b/projects" {
		t.Fatal(root, err)
	}
}
