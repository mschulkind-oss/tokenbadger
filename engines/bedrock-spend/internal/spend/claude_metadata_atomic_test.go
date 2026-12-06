package spend

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestClaudeMetadataAccountingRollback(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), joinedClaude("msg_a", "r", 1))
	j := metadataPath(repo)
	writeRows(t, j, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))
	mustUpdate(t, e, cfg)
	before := mustReport(t, e, ReportQuery{})
	price := metadataPrice(t, e)
	var state string
	e.db.QueryRow("SELECT state FROM claude_metadata_sources WHERE path=?", j).Scan(&state)
	if _, err := e.db.Exec("CREATE TRIGGER fail_metadata_price BEFORE INSERT ON priced_requests BEGIN SELECT RAISE(ABORT,'synthetic'); END"); err != nil {
		t.Fatal(err)
	}
	appendRow(t, j, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_VERTEX", 2))
	if _, err := e.Update(testContext, cfg, false); err == nil {
		t.Fatal("accounting did not fail")
	}
	var afterState string
	e.db.QueryRow("SELECT state FROM claude_metadata_sources WHERE path=?", j).Scan(&afterState)
	if state != afterState || !reflect.DeepEqual(price, metadataPrice(t, e)) {
		t.Fatal("cursor/audit/price committed before accounting")
	}
	after := mustReport(t, e, ReportQuery{})
	if encode(before.Today) != encode(after.Today) || encode(before.ClaudeMetadata) != encode(after.ClaudeMetadata) {
		t.Fatal("coverage/bin leaked")
	}
	e.db.Exec("DROP TRIGGER fail_metadata_price")
	mustUpdate(t, e, cfg)
	if metadataPrice(t, e).Status != "unpriced" {
		t.Fatal("retry did not see retained delta")
	}
}
func TestClaudeMetadataInitializationRollback(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), joinedClaude("msg_a", "r", 1))
	mustUpdate(t, e, cfg)
	for _, table := range []string{"claude_billing_metadata", "claude_request_identity", "claude_request_keys", "claude_observation_keys", "claude_metadata_key_state", "claude_metadata_records", "claude_metadata_sources", "claude_metadata_diagnostics"} {
		if _, err := e.db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	e.db.Exec("DELETE FROM settings WHERE key IN ('claude_metadata_version','claude_metadata_summary')")
	e.db.Exec("UPDATE observations SET fact='invalid retained fact'")
	e.Close()
	if reopened, err := Open(testContext, db, Options{1}); err == nil {
		reopened.Close()
		t.Fatal("malformed backfill accepted")
	}
	// Inspect through a read-only SQL connection already covered by native
	// preflight; a failed initializer must leave no tables/marker behind.
	raw, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		t.Fatal("state destroyed")
	}
	inspect, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: db, RawQuery: "mode=ro"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer inspect.Close()
	var tables, markers int
	if err = inspect.QueryRow("SELECT count(*) FROM sqlite_master WHERE name LIKE 'claude_%'").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if err = inspect.QueryRow("SELECT count(*) FROM settings WHERE key IN ('claude_metadata_version','claude_metadata_summary')").Scan(&markers); err != nil {
		t.Fatal(err)
	}
	if tables != 0 || markers != 0 {
		t.Fatal("failed init left extension tables/marker", tables, markers)
	}
}
