package backtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func syntheticDB(t *testing.T) (string, scope) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "copy.sqlite")
	engine, err := spend.Open(context.Background(), dbPath, spend.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = engine.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/scope.json")
	if err != nil {
		t.Fatal(err)
	}
	var s scope
	if err = json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	event := spend.Event{EventID: "SECRET-EVENT-CANARY", Agent: "pi", Kind: "message", Provider: text("amazon-bedrock"), Model: text("global.synthetic.model.v1"), Timestamp: text("2026-10-01T01:00:00Z"), SourceWorkspace: text("/synthetic/workspace"), SourcePath: "SECRET-SOURCE-PATH", Tokens: spend.Tokens{Input: integer(1000), Output: integer(500), CacheRead: integer(2000), CacheWrite: integer(1000), Writes: map[string]*int64{"5m": integer(1000)}}, RawUsage: map[string]any{"secret": "SECRET-RAW-CANARY"}}
	price := spend.Price{Status: "priced", CostUSD: text("0.01485"), KnownCostUSD: "0.01485", Currency: "USD", ListEstimate: true, CatalogRevision: "synthetic-catalog-v1", Mode: "historical", RateID: text("synthetic-rate"), RateSource: text("SYNTHETIC-only"), Tokens: &event.Tokens}
	raw, _ := json.Marshal(event)
	p, _ := json.Marshal(price)
	if _, err = db.Exec(`INSERT INTO selected_requests(id,event) VALUES('SECRET-EVENT-CANARY',?)`, string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO priced_requests(id,stamp,project,agent,model,price,contribution) VALUES('SECRET-EVENT-CANARY',0,'SYNTHETIC','pi','synthetic.model.v1',?,'{}')`, string(p)); err != nil {
		t.Fatal(err)
	}
	return root, s
}
func integer(n int64) *int64 { return &n }
func TestExportClosedReadOnly(t *testing.T) {
	root, s := syntheticDB(t)
	before, _ := os.ReadFile(filepath.Join(root, "copy.sqlite"))
	r, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	e, err := export(r, "copy.sqlite", s, "0000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Cohorts) != 1 || e.Cohorts[0].Pricing.KnownUSD != "0.01485" {
		t.Fatalf("unexpected aggregate: %+v", e)
	}
	if err = r.verify(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(root, "copy.sqlite"))
	if digest(before) != digest(after) {
		t.Fatal("database changed")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err = os.Lstat(filepath.Join(root, "copy.sqlite") + suffix); !os.IsNotExist(err) {
			t.Fatal("sidecar")
		}
	}
	raw, _ := json.Marshal(e)
	for _, canary := range []string{"SECRET-EVENT-CANARY", "SECRET-SOURCE-PATH", "SECRET-RAW-CANARY"} {
		if contains(string(raw), canary) {
			t.Fatal("privacy")
		}
	}
}
func contains(s, x string) bool {
	for i := 0; i+len(x) <= len(s); i++ {
		if s[i:i+len(x)] == x {
			return true
		}
	}
	return false
}

func mutateSyntheticDB(t *testing.T, root string, fn func(*sql.DB)) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, "copy.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fn(db)
}
func TestExportPreflightReachableUTF8BeforeScopeAndUnrelatedHistory(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*sql.DB)
		want   string
	}{{"event-pre-scope", func(db *sql.DB) {
		_, err := db.Exec(`UPDATE selected_requests SET event=json_set(event,'$.source_workspace','/unselected','$.raw_usage.secret',?)`, strings.Repeat("漢", maxRecord/3+1))
		if err != nil {
			t.Fatal(err)
		}
	}, "bound-exceeded"}, {"unrelated-unpriced-selection", func(db *sql.DB) {
		_, err := db.Exec(`INSERT INTO selected_requests(id,event) VALUES('retired',?)`, strings.Repeat("漢", maxRecord/3+1))
		if err != nil {
			t.Fatal(err)
		}
	}, ""}, {"unrelated-contribution", func(db *sql.DB) {
		_, err := db.Exec(`UPDATE priced_requests SET contribution=?`, strings.Repeat("漢", maxRecord/3+1))
		if err != nil {
			t.Fatal(err)
		}
	}, ""}, {"unselected-price-not-decoded", func(db *sql.DB) {
		_, err := db.Exec(`UPDATE selected_requests SET event=json_set(event,'$.source_workspace','/unselected');`)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`UPDATE priced_requests SET price=?`, strings.Repeat("漢", maxRecord/3+1))
		if err != nil {
			t.Fatal(err)
		}
	}, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			root, s := syntheticDB(t)
			mutateSyntheticDB(t, root, tc.mutate)
			r, err := openInputs(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			defer r.root.Close()
			_, err = export(r, "copy.sqlite", s, strings.Repeat("0", 64))
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != tc.want {
				t.Fatal(err)
			}
		})
	}
}
func TestExportPreflightPublishedBranchAndCandidateRows(t *testing.T) {
	root, s := syntheticDB(t)
	mutateSyntheticDB(t, root, func(db *sql.DB) {
		_, err := db.Exec(`CREATE TABLE synthetic_published(event TEXT,price TEXT,billing TEXT,stamp INTEGER); DROP VIEW published_usage; CREATE VIEW published_usage AS SELECT event,price,billing,stamp FROM synthetic_published;`)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO synthetic_published SELECT event,price,NULL,stamp FROM selected_requests JOIN priced_requests USING(id)`)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`UPDATE selected_requests SET event=?`, strings.Repeat("漢", maxRecord/3+1))
		if err != nil {
			t.Fatal(err)
		}
	})
	r, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	e, err := export(r, "copy.sqlite", s, strings.Repeat("0", 64))
	if err != nil || len(e.Cohorts) != 1 {
		t.Fatal(err)
	}
	if r.rows != 1 {
		t.Fatal("wrong publication branch", r.rows)
	}
	root, s = syntheticDB(t)
	mutateSyntheticDB(t, root, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE selected_requests SET event='{"source_workspace":"/unselected","timestamp":"2000-01-01T00:00:00Z"}'; UPDATE priced_requests SET price='{}';`)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		a, err := tx.Prepare(`INSERT INTO selected_requests(id,event) VALUES(?, '{"source_workspace":"/unselected","timestamp":"2000-01-01T00:00:00Z"}')`)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		b, err := tx.Prepare(`INSERT INTO priced_requests(id,stamp,project,agent,model,price,contribution) VALUES(?,0,'','','','{}','{}')`)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		for i := 0; i < maxRows; i++ {
			id := fmt.Sprintf("SYNTHETIC-%d", i)
			if _, err = a.Exec(id); err != nil {
				t.Fatal(err)
			}
			if _, err = b.Exec(id); err != nil {
				t.Fatal(err)
			}
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	})
	r, err = openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	_, err = export(r, "copy.sqlite", s, strings.Repeat("0", 64))
	if err == nil || err.Error() != "bound-exceeded" || r.rows != maxRows+1 {
		t.Fatal(err, r.rows)
	}
}
func TestExportPartialMissingPriceTokenEvidenceAndTime(t *testing.T) {
	root, s := syntheticDB(t)
	mutateSyntheticDB(t, root, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE selected_requests SET event=json_set(event,'$.client_cost_usd','0.02','$.tokens.input',NULL,'$.warnings',json('["stale-source"]')); UPDATE priced_requests SET price=json_set(price,'$.status','unpriced','$.cost_usd',NULL,'$.known_cost_usd','0.005','$.unpriced_tokens',500);`)
		if err != nil {
			t.Fatal(err)
		}
	})
	r, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	e, err := export(r, "copy.sqlite", s, strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	c := e.Cohorts[0]
	if c.Missing["input"] != 1 || c.Tokens["input"] != nil || c.Pricing.KnownUSD != "0.005" || c.Pricing.CompleteUSD != nil || c.Pricing.Unpriced != 1 || e.Nonadditive.ClientKnownUSD != "0.02" || e.Diagnostics["stale-source"] != 1 || c.Pricing.Provenance[0].TokenMismatch != 1 || *c.Pricing.Provenance[0].PriceTokens["input"] != 1000 {
		t.Fatal(e)
	}
	for _, ts := range []string{"2026-10-02T00:00:00Z", "bad", ""} {
		root, s = syntheticDB(t)
		mutateSyntheticDB(t, root, func(db *sql.DB) {
			var val any = ts
			if ts == "" {
				val = nil
			}
			_, err := db.Exec(`UPDATE selected_requests SET event=json_set(event,'$.timestamp',?)`, val)
			if err != nil {
				t.Fatal(err)
			}
		})
		r, err = openInputs(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		e, err = export(r, "copy.sqlite", s, strings.Repeat("0", 64))
		r.root.Close()
		if err != nil || len(e.Cohorts) != 0 {
			t.Fatal(err)
		}
		if ts == "2026-10-02T00:00:00Z" && e.OutsideRows != 1 || ts != "2026-10-02T00:00:00Z" && e.UndatedRows != 1 {
			t.Fatal(e)
		}
	}
}
func TestExportIndependentOperationAndSidecar(t *testing.T) {
	root, s := syntheticDB(t)
	mutateSyntheticDB(t, root, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE selected_requests SET event=json_set(event,'$.kind','compaction','$.client_cost_usd','0.02')`)
		if err != nil {
			t.Fatal(err)
		}
	})
	r, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	e, err := export(r, "copy.sqlite", s, strings.Repeat("0", 64))
	if err != nil || len(e.Cohorts) != 0 || e.Nonadditive.RoleCounts["independent-operation"] != 1 || e.Nonadditive.ClientKnownUSD != "0.02" {
		t.Fatal(err, e)
	}
	if err = os.WriteFile(filepath.Join(root, "copy.sqlite-wal"), []byte("SYNTHETIC"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = export(r, "copy.sqlite", s, strings.Repeat("0", 64)); err == nil || err.Error() != "database-sidecar" {
		t.Fatal(err)
	}
}

func TestExportUnmatchedSelectedRetainsKnownTokensAndCost(t *testing.T) {
	root, s := syntheticDB(t)
	s.Bindings = nil
	r, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	e, err := export(r, "copy.sqlite", s, strings.Repeat("0", 64))
	if err != nil || len(e.Cohorts) != 0 || len(e.UnmatchedSelected) != 1 || e.UnmatchedSelected[0].KnownUSD != "0.01485" || *e.UnmatchedSelected[0].Tokens["input"] != 1000 {
		t.Fatal(err, e)
	}
}
func TestExportWrongSchemaAndCorruption(t *testing.T) {
	root, s := syntheticDB(t)
	mutateSyntheticDB(t, root, func(db *sql.DB) {
		if _, err := db.Exec("PRAGMA user_version=999"); err != nil {
			t.Fatal(err)
		}
	})
	r, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	if _, err = export(r, "copy.sqlite", s, strings.Repeat("0", 64)); err == nil || err.Error() != "invalid-schema" {
		t.Fatal(err)
	}
	root = t.TempDir()
	if err = os.WriteFile(filepath.Join(root, "copy.sqlite"), []byte("SYNTHETIC-NOT-SQLITE"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err = openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.root.Close()
	if _, err = export(r, "copy.sqlite", s, strings.Repeat("0", 64)); err == nil || err.Error() != "integrity-failed" {
		t.Fatal(err)
	}
}

func TestExportPreflightIndependentRankedCopiesAndPublication(t *testing.T) {
	for _, published := range []bool{false, true} {
		t.Run(fmt.Sprint("published=", published), func(t *testing.T) {
			root, s := syntheticDB(t)
			s.LocalScope.WorkspaceRoots = append(s.LocalScope.WorkspaceRoots, "/SYNTHETIC/owned")
			mutateSyntheticDB(t, root, func(db *sql.DB) {
				if !published {
					if _, err := db.Exec(`DROP VIEW published_usage; DROP VIEW published_independent`); err != nil {
						t.Fatal(err)
					}
				} else {
					if _, err := db.Exec(`DROP VIEW published_independent; CREATE VIEW published_independent AS SELECT * FROM independent_observations WHERE path <> '/SYNTHETIC/retired'`); err != nil {
						t.Fatal(err)
					}
				}
				for _, f := range []struct {
					path, id, phase string
					offset, tokens  int64
				}{{"/SYNTHETIC/a", "one", "result", 0, 1}, {"/SYNTHETIC/b", "one", "result", 0, 1}, {"/SYNTHETIC/c", "one", "result", 0, 2}, {"/SYNTHETIC/a", "two", "delta", 1, 3}} {
					state, _ := json.Marshal(map[string]any{"ReadPath": f.path, "Aliases": []string{"/SYNTHETIC/owned/alias"}, "Workspace": "/SYNTHETIC/owned", "Stale": true})
					if _, err := db.Exec(`INSERT OR IGNORE INTO claude_metadata_sources(path,state) VALUES(?,?)`, f.path, string(state)); err != nil {
						t.Fatal(err)
					}
					ev, _ := json.Marshal(map[string]any{"agent": "claude", "provider": "amazon-bedrock", "session_id": "SYNTHETIC-independent", "timestamp": "2026-10-01T01:00:00Z", "source_path": f.path, "tokens": map[string]any{"input": f.tokens}})
					if _, err := db.Exec(`INSERT INTO independent_observations(path,offset,observation_id,operation_id,session,agent,source,phase,role,complete_usage,stamp,event) VALUES(?, ?, ?, 'SYNTHETIC-operation','SYNTHETIC-independent','claude','SYNTHETIC-source',?,'independent-operation',1,0,?)`, f.path, f.offset, f.id, f.phase, string(ev)); err != nil {
						t.Fatal(err)
					}
				}
				if published {
					if _, err := db.Exec(`INSERT INTO claude_metadata_sources(path,state) VALUES('/SYNTHETIC/retired','{}')`); err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`INSERT INTO independent_observations(path,offset,observation_id,operation_id,session,agent,source,phase,role,complete_usage,stamp,event) VALUES('/SYNTHETIC/retired',0,'retired','retired','retired','claude','','result','independent-operation',1,0,?)`, fmt.Sprintf(`{"raw_usage":"%s"}`, strings.Repeat("漢", maxRecord/3+1))); err != nil {
						t.Fatal(err)
					}
				}
			})
			r, err := openInputs(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			defer r.root.Close()
			e, err := export(r, "copy.sqlite", s, strings.Repeat("0", 64))
			if err != nil || r.rows != 4 || len(e.Cohorts) != 1 || e.Cohorts[0].Pricing.KnownUSD != "0.01485" || e.Nonadditive.RoleCounts["independent-operation"] != 1 || e.Nonadditive.RoleCounts["diagnostic"] != 2 {
				t.Fatal(err, r.rows, e.Nonadditive)
			}
		})
	}
}

func TestExportPrepublishRejectsSidecarsCreatedAfterReadersReturn(t *testing.T) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/existing=%t", suffix, existing), func(t *testing.T) {
				root, s := syntheticDB(t)
				before, err := os.ReadFile(filepath.Join(root, "copy.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				r, err := openInputs(context.Background(), root)
				if err != nil {
					t.Fatal(err)
				}
				defer r.root.Close()
				e, err := export(r, "copy.sqlite", s, strings.Repeat("0", 64))
				if err != nil {
					t.Fatal(err)
				}
				if err = r.verify(); err != nil {
					t.Fatal("clean closed-reader control", err)
				}
				outDir := t.TempDir()
				if err = os.Chmod(outDir, 0700); err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(outDir, "receipt.json")
				old := []byte("SYNTHETIC-existing-receipt")
				if existing {
					if err = os.WriteFile(out, old, 0600); err != nil {
						t.Fatal(err)
					}
				}
				// Controlled fixture-only addition after export returns, not a concurrent hook.
				if err = os.WriteFile(filepath.Join(root, "copy.sqlite"+suffix), []byte("SYNTHETIC-sidecar"), 0600); err != nil {
					t.Fatal(err)
				}
				after, err := os.ReadFile(filepath.Join(root, "copy.sqlite"))
				if err != nil || digest(before) != digest(after) {
					t.Fatal("main DB changed", err)
				}
				// Exact CLI prepublication seam: verification must refuse before publish.
				err = r.verify()
				if err == nil {
					err = publish(r.ctx, outDir, "receipt.json", e)
				}
				if err == nil || err.Error() != "database-sidecar" {
					t.Fatalf("final verification accepted late sidecar: %v", err)
				}
				if existing {
					got, err := os.ReadFile(out)
					if err != nil || string(got) != string(old) {
						t.Fatal("overwritten", err)
					}
				} else if _, err = os.Stat(out); !os.IsNotExist(err) {
					t.Fatal("published", err)
				}
				files, err := os.ReadDir(outDir)
				if err != nil || len(files) != map[bool]int{false: 0, true: 1}[existing] {
					t.Fatal("temporary output", err)
				}
				var stdout, stderr bytes.Buffer
				args := []string{"export", "--input-root", root, "--database", "copy.sqlite", "--scope", "scope.json", "--ack-closed", "--out-dir", outDir, "--out", "cli.json"}
				writeJSON(t, r, "scope.json", s)
				if Run(context.Background(), args, &stdout, &stderr) != 1 || stdout.Len() != 0 || stderr.String() != "database-sidecar\n" {
					t.Fatal(stdout.String(), stderr.String())
				}
			})
		}
	}
}
