package spend

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestIntegrationUUIDCorrelationIndex(t *testing.T) {
	e, cfg, _, _ := testEngine(t, 1)
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name='selected_transcript_uuid_safe'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("missing indexed exact UUID correlation")
	}
}

func TestIntegrationClientExponent(t *testing.T) {
	for _, v := range []string{"1e-100", "1e-308"} {
		if clientCost(json.Number(v)) == nil {
			t.Fatal("lost finite client evidence", v)
		}
	}
	if clientCost(json.Number("1e999999999")) != nil {
		t.Fatal("unbounded exponent")
	}
}
func TestIntegrationStoredUUIDCorrelation(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	tr := testClaude("response", 1)
	tr["sessionId"] = "exact-session"
	tr["uuid"] = "stored-uuid"
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/session.jsonl"), tr)
	for i := 0; i < 10; i++ {
		s, err := e.Advance(testContext, cfg, AdvanceOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if s.Complete {
			break
		}
	}
	ev := Event{Agent: "claude", Kind: "model.complete", SessionID: ptr("exact-session"), EntryID: ptr("stored-uuid"), Timestamp: ptr("2026-10-09T00:00:00Z"), EventID: "obs", RawUsage: map[string]any{}, Tokens: Tokens{Writes: map[string]*int64{}}}
	// Insert safe synthetic metadata evidence using the same persisted consumer schema.
	path := filepath.Join(repo, "meta")
	_, err := e.db.Exec(`INSERT INTO claude_metadata_sources(path,state) VALUES(?,?)`, path, encode(map[string]any{"Stale": false}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.db.Exec(`INSERT INTO independent_observations(path,offset,observation_id,operation_id,session,agent,source,phase,role,complete_usage,stamp,event) VALUES(?,0,'obs','op','exact-session','','model.complete','result','independent-operation',1,0,?)`, path, encode(ev))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	err = e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.Event.EventID == "obs" {
			found = true
			if r.EvidenceRole != "summary" {
				t.Fatal("stored UUID not correlated", r.EvidenceRole)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("missing evidence")
	}
}
