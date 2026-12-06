package spend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRepairMetadataAliasMigration(t *testing.T) {
	for _, kind := range []string{"legacy", "generic-v1", "generic-v2"} {
		for _, phase := range []string{"parse", "publish"} {
			t.Run(kind+"/"+phase, func(t *testing.T) {
				e, cfg, repo, db := testEngine(t, 1)
				roots := []string{filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")}
				suffix := ".bedrock-spend/claude-v1/a.jsonl"
				if kind == "generic-v1" {
					suffix = ".cloud-usage/claude-v1/a.jsonl"
				}
				if kind == "generic-v2" {
					suffix = ".cloud-usage/claude-v2/a.jsonl"
				}
				a, b := filepath.Join(roots[0], suffix), filepath.Join(roots[1], suffix)
				row := func(seq int) map[string]any {
					if kind == "generic-v2" {
						return focusedV2(t, seq)
					}
					backend := "CLAUDE_CODE_USE_BEDROCK"
					if seq == 2 {
						backend = "CLAUDE_CODE_USE_VERTEX"
					}
					r := metadataFixture("claude-session", "r", backend, seq)
					if kind == "generic-v1" {
						r["producer"] = "claude-code"
						if seq == 2 {
							r["provider"] = "google-vertex-ai"
						}
					}
					return r
				}
				writeRows(t, a, row(1))
				if err := os.MkdirAll(filepath.Dir(b), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(a, b); err != nil {
					t.Fatal(err)
				}
				transcript := filepath.Join(repo, ".yolo/home/claude/projects/response.jsonl")
				writeRows(t, transcript, joinedClaude("msg_a", "r", 9))
				cfg.NativeRoots = map[string][]string{"claude": roots}
				opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
				focusedFinish(t, e, cfg, opts)
				ro, err := OpenReadOnly(testContext, db)
				if err != nil {
					t.Fatal(err)
				}
				defer ro.Close()
				q := UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}
				initial := automaticCount(t, ro, q)
				writeRows(t, a, row(2))
				reached := false
				for i := 0; i < 500; i++ {
					if _, err := e.Advance(testContext, cfg, opts); err != nil {
						t.Fatal(err)
					}
					j, ok, err := loadReplacement(testContext, e.db)
					if err != nil {
						t.Fatal(err)
					}
					if ok && j.Metadata && j.Phase == phase {
						reached = true
						break
					}
				}
				if !reached {
					t.Fatal("metadata phase not reached")
				}
				cfg.NativeRoots = map[string][]string{"claude": {roots[1]}}
				if err := os.Remove(a); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), a); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(testContext)
				cancel()
				if _, err := e.Advance(ctx, cfg, opts); err == nil {
					t.Fatal("cancel ignored")
				}
				if n := automaticCount(t, ro, q); n != initial {
					t.Fatalf("old publication lost: %d want %d", n, initial)
				}
				if kind != "generic-v2" && metadataPrice(t, ro).Status != "priced" {
					t.Fatal("old-reader legacy publication changed before commit")
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e, err = Open(testContext, db, Options{Workers: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { e.Close() }()
				check := func(seq, n int) {
					t.Helper()
					focusedFinish(t, e, cfg, opts)
					var count int
					table := "claude_metadata_records"
					if kind == "generic-v2" {
						table = "independent_observations"
					}
					if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
						t.Fatal(err)
					}
					if count != n {
						t.Fatalf("owned identity/dedup count=%d want=%d", count, n)
					}
					var sources int
					if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM claude_metadata_sources").Scan(&sources); err != nil {
						t.Fatal(err)
					}
					if sources != 1 {
						t.Fatalf("split metadata source identity: %d", sources)
					}
					if kind == "generic-v2" {
						seen := 0
						output := int64(0)
						if err := e.VisitUsage(testContext, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}, func(r UsageRow) error {
							seen++
							if r.Event.Tokens.Output != nil {
								output += *r.Event.Tokens.Output
							}
							if r.Price.Status != "excluded" {
								t.Fatal("independent price became additive", r.Price)
							}
							for _, p := range r.Event.Provenance {
								if p.PhysicalAgent != "claude" || p.Path != b {
									t.Fatalf("physical provenance: %+v", p)
								}
							}
							if r.EvidenceRole == "selected-response" {
								t.Fatal("independent became additive")
							}
							if r.Event.SourcePath != b {
								t.Fatalf("physical metadata path=%s want=%s", r.Event.SourcePath, b)
							}
							return nil
						}); err != nil {
							t.Fatal(err)
						}
						if seen != n || output != int64(n*11) {
							t.Fatalf("scoped evidence=%d output=%d want=%d/%d", seen, output, n, n*11)
						}
					} else {
						wantPrice := "priced"
						if seq == 2 {
							wantPrice = "excluded"
						}
						if p := metadataPrice(t, e); p.Status != wantPrice {
							t.Fatalf("legacy enrichment lost: %+v", p)
						}
						var sequence int
						if err := e.db.QueryRowContext(testContext, "SELECT max(sequence) FROM claude_metadata_records").Scan(&sequence); err != nil {
							t.Fatal(err)
						}
						if sequence != seq {
							t.Fatalf("legacy update stalled: %d", sequence)
						}
					}
				}
				check(2, 1)
				writeRows(t, b, row(3))
				check(3, 1)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e, err = Open(testContext, db, Options{Workers: 1})
				if err != nil {
					t.Fatal(err)
				}
				appendRow(t, b, row(4))
				check(4, 2)
				cfg.NativeRoots = map[string][]string{}
				focusedFinish(t, e, cfg, opts)
				if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}); n != 0 {
					t.Fatal(n)
				}
				cfg.NativeRoots = map[string][]string{"claude": {roots[1]}}
				check(4, 2)
				// A still-authorized healthy transcript rewrite must publish after alias migration.
				writeRows(t, transcript, joinedClaude("msg_a", "r", 11))
				focusedFinish(t, e, cfg, opts)
				if got := focusedOutput(t, e); got != 11 {
					t.Fatalf("healthy progress=%d", got)
				}
			})
		}
	}
}
