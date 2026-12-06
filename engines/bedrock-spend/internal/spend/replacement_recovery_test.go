package spend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplacementRecoversAfterFiniteAppend(t *testing.T) {
	for _, rewrite := range []bool{false, true} {
		for _, metadata := range []bool{false, true} {
			name := "transcript"
			if metadata {
				name = "metadata"
			}
			if rewrite {
				name += "-rewrite"
			}
			t.Run(name, func(t *testing.T) {
				e, cfg, repo, db := testEngine(t, 1)
				p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
				role := "selected-response"
				old := []map[string]any{testHeader("s", repo, ""), testPi("old-a", 1), testPi("old-b", 1)}
				next := []map[string]any{testHeader("s", repo, ""), testPi("new", 3)}
				extra := testPi("append", 4)
				if metadata {
					p = filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/a.jsonl")
					role = "independent-operation"
					old = []map[string]any{focusedV2(t, 1), focusedV2(t, 2)}
					next = []map[string]any{focusedV2(t, 10)}
					extra = focusedV2(t, 11)
				}
				writeRows(t, p, old...)
				focusedFinish(t, e, cfg, AdvanceOptions{})
				ro, err := OpenReadOnly(testContext, db)
				if err != nil {
					t.Fatal(err)
				}
				defer ro.Close()
				writeRows(t, p, next...)
				opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
				for i := 0; i < 500; i++ {
					if _, err = e.Advance(testContext, cfg, opts); err != nil {
						t.Fatal(err)
					}
					j, exists, err := loadReplacement(testContext, e.db)
					if err != nil {
						t.Fatal(err)
					}
					if exists && j.Phase == "publish" {
						break
					}
					if i == 499 {
						t.Fatal("did not reach publish phase")
					}
				}
				// Add one row after staged parsing/reduction, then stop changing this source.
				if rewrite {
					writeRows(t, p, append(next, extra)...)
				} else {
					f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = f.WriteString(encode(extra) + "\n"); err != nil {
						t.Fatal(err)
					}
					if err = f.Close(); err != nil {
						t.Fatal(err)
					}
				}
				// A healthy second source must eventually progress too.
				healthy := filepath.Join(repo, ".yolo/home/pi/agent/sessions/z.jsonl")
				writeRows(t, healthy, testHeader("healthy", repo, ""), testPi("healthy", 5))
				if err = e.Close(); err != nil {
					t.Fatal(err)
				}
				e, err = Open(testContext, db, Options{Workers: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				if focusedCount(t, ro, UsageQuery{}, role) != 2 {
					t.Fatal("reopen lost old projection")
				}
				for i := 0; i < 1000; i++ {
					state, err := e.Advance(testContext, cfg, opts)
					if err != nil {
						t.Fatal(err)
					}
					_, active, err := loadReplacement(testContext, e.db)
					if err != nil {
						t.Fatal(err)
					}
					if active {
						if focusedCount(t, ro, UsageQuery{}, role) != 2 {
							t.Fatal("rebase exposed intermediate facts")
						}
						if !metadata && focusedOutput(t, ro) != 2 {
							t.Fatal("rebase exposed intermediate token totals")
						}
					}
					if state.Complete {
						break
					}
					if i == 999 {
						t.Fatal("rebase did not complete")
					}
				}
				if focusedCount(t, ro, UsageQuery{}, role) != map[bool]int{false: 3, true: 2}[metadata] {
					t.Fatal("replacement or append not published exactly")
				}
				if metadata && focusedCount(t, ro, UsageQuery{}, "selected-response") != 1 {
					t.Fatal("healthy source starved")
				}
				if !metadata && focusedOutput(t, ro) != 12 {
					t.Fatal("incorrect replaced/append/healthy sum")
				}
			})
		}
	}
}

func TestReplacementUpgradeCompletionRequiresAllEvidence(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	for _, id := range []string{"a", "b"} {
		row := testPi(id, 1)
		object(object(row["message"])["usage"])["cost"] = map[string]any{"total": 0.125}
		writeRows(t, filepath.Join(repo, ".yolo/home/pi/agent/sessions/"+id+".jsonl"), testHeader(id, repo, ""), row)
	}
	focusedFinish(t, e, cfg, AdvanceOptions{})
	if _, err := e.db.ExecContext(testContext, `UPDATE observations SET fact=json_remove(fact,'$.client_cost_usd'); UPDATE selected_requests SET event=json_remove(event,'$.client_cost_usd'); UPDATE sources SET state=json_remove(state,'$.EvidenceVersion')`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		s, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
		if err != nil {
			t.Fatal(err)
		}
		if s.Complete {
			records := 0
			if err = e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
				if r.ClientCostUSD != nil {
					records++
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if records != 2 {
				t.Fatalf("premature ready after %d cost evidence records", records)
			}
			return
		}
	}
	t.Fatal("two-source evidence upgrade did not complete")
}
