package spend

import (
	"path/filepath"
	"testing"
)

func TestRepairExistingPiCostEvidenceUpgrade(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	row := testPi("a", 1)
	object(object(row["message"])["usage"])["cost"] = map[string]any{"total": 0.125}
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", repo, ""), row)
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{}); err != nil {
		t.Fatal(err)
	}
	// Reproduce the previously committed normal cache: cost was not retained and
	// source state lacks a parser evidence marker. No forced rebuild is requested.
	if _, err := e.db.ExecContext(testContext, `UPDATE observations SET fact=json_remove(fact,'$.client_cost_usd'); UPDATE selected_requests SET event=json_remove(event,'$.client_cost_usd'); UPDATE sources SET state=json_remove(state,'$.EvidenceVersion')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1}); err != nil {
		t.Fatal(err)
	}
	var state UpdateState
	var err error
	for i := 0; i < 1000; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
		if err != nil {
			t.Fatal(err)
		}
		if state.Complete {
			break
		}
	}
	cost := ""
	if err = e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.ClientCostUSD != nil {
			cost = *r.ClientCostUSD
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if cost != "0.125" {
		t.Fatal("old cache silently lost client evidence", cost, state)
	}
}
