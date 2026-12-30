package spend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestBoundedAdvanceReselectsAllFilesOnSelectionVersionUpgrade(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p1 := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	p2 := filepath.Join(repo, ".yolo/home/pi/agent/sessions/b.jsonl")
	writeRows(t, p1, testHeader("s1", repo, ""), testPi("m1", 2), testPi("m2", 3), testPi("m3", 4))
	writeRows(t, p2, testHeader("s2", repo, ""), testPi("m4", 5), testPi("m5", 6), testPi("m6", 7))
	focusedFinish(t, e, cfg, AdvanceOptions{})

	// Corrupt stored output tokens and roll back selection_version so Advance
	// must reselect all files, exceeding 2*MaxLines=2 and deferring through replacement.
	if _, err := e.db.ExecContext(testContext, `UPDATE observations SET fact=json_set(fact,'$.tokens.output',999); UPDATE settings SET value='"previous-adapter"' WHERE key='selection_version'`); err != nil {
		t.Fatal(err)
	}
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 1 << 20})

	events := mustEvents(t, e)
	if len(events) != 6 {
		t.Fatalf("expected 6 reselected events, got %d", len(events))
	}
	for _, ev := range events {
		if val(ev.Tokens.Output) == 999 {
			t.Fatalf("event %s was not reselected: output=%d", ev.EventID, val(ev.Tokens.Output))
		}
	}
}

func TestReportNonDefaultPricingQueryDuringActiveAndSuspendedReplacement(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	oldRow := testPi("old-a", 10)
	oldRow["timestamp"] = "2026-10-08T12:00:00Z"
	writeRows(t, p, testHeader("s", repo, ""), oldRow, testPi("old-b", 20))
	focusedFinish(t, e, cfg, AdvanceOptions{})

	// Trigger bounded replacement so a replacement job becomes active in parse phase.
	writeRows(t, p, testHeader("s", repo, ""), testPi("new-a", 30), testPi("new-b", 40), testPi("new-c", 50))
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 20000}); err != nil {
		t.Fatal(err)
	}
	j, active, err := loadReplacement(testContext, e.db)
	if err != nil || !active || j.Suspended {
		t.Fatalf("expected active non-suspended replacement job, got active=%v job=%+v err=%v", active, j, err)
	}

	now := time.Date(2026, 10, 8, 13, 0, 0, 0, time.UTC)
	rActive, err := e.Report(testContext, ReportQuery{Mode: "historical", Now: now})
	if err != nil {
		t.Fatalf("Report during active replacement failed: %v", err)
	}
	if rActive.PricingMode != "historical" || rActive.Today.Events != 2 {
		t.Fatalf("unexpected active-replacement report: mode=%s events=%d", rActive.PricingMode, rActive.Today.Events)
	}

	// Suspend the replacement job by making discovery incomplete while the replacement source is missing.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	cfg.DiscoveryIncomplete = true
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 20000}); err != nil {
		t.Fatal(err)
	}
	j, active, err = loadReplacement(testContext, e.db)
	if err != nil || !active || !j.Suspended {
		t.Fatalf("expected suspended replacement job, got active=%v job=%+v err=%v", active, j, err)
	}
	rSuspended, err := e.Report(testContext, ReportQuery{Mode: "historical", Now: now})
	if err != nil {
		t.Fatalf("Report during suspended replacement failed: %v", err)
	}
	if rSuspended.PricingMode != "historical" || rSuspended.Today.Events != 2 {
		t.Fatalf("unexpected suspended-replacement report: mode=%s events=%d", rSuspended.PricingMode, rSuspended.Today.Events)
	}
}

func TestBoundedReplacementMergesWorkspaceAndNativeHigherOutputTokens(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	native := filepath.Join(t.TempDir(), "native-pi")
	cfg.NativeRoots = map[string][]string{"pi": {native}}

	wsPath := filepath.Join(repo, ".yolo/home/pi/agent/sessions/s.jsonl")
	natPath := filepath.Join(native, "s.jsonl")
	writeRows(t, wsPath, testHeader("s", repo, ""), testPi("shared", 5))
	writeRows(t, natPath, testHeader("s", repo, ""), testPi("shared", 12))
	focusedFinish(t, e, cfg, AdvanceOptions{})

	// Rewrite workspace snapshot with a different smaller output while native still has higher output tokens.
	writeRows(t, wsPath, testHeader("s", repo, ""), testPi("shared", 7), testPi("ws-extra", 3))
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 20000})

	events := mustEvents(t, e)
	if len(events) != 2 {
		t.Fatalf("expected 2 merged events, got %d", len(events))
	}
	got := map[string]int64{}
	for _, ev := range events {
		got[ev.EventID] = val(ev.Tokens.Output)
	}
	if got["pi:s:shared"] != 12 {
		t.Fatalf("merged event did not keep higher native output tokens: got %d, want 12 (all=%v)", got["pi:s:shared"], got)
	}
	if got["pi:s:ws-extra"] != 3 {
		t.Fatalf("workspace extra event output=%d, want 3", got["pi:s:ws-extra"])
	}
}
