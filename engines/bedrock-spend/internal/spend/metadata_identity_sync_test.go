package spend

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMetadataUnchangedAliasSynchronizesReadIdentity(t *testing.T) {
	for _, kind := range []string{"legacy", "generic-v1", "generic-v2"} {
		for _, equalAliases := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/equal-aliases=%t", kind, equalAliases), func(t *testing.T) {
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
					r := metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", seq)
					if kind == "generic-v1" {
						r["producer"] = "claude-code"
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
				writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/response.jsonl"), joinedClaude("msg_a", "r", 9))
				cfg.NativeRoots = map[string][]string{"claude": roots}
				opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
				focusedFinish(t, e, cfg, opts)
				load := func() source {
					t.Helper()
					var raw string
					var s source
					if err := e.db.QueryRowContext(testContext, "SELECT state FROM claude_metadata_sources").Scan(&raw); err != nil {
						t.Fatal(err)
					}
					if err := decode(raw, &s); err != nil {
						t.Fatal(err)
					}
					return s
				}
				initial := load()
				if sourceReadPath(initial) != a {
					t.Fatal("initial physical primary", initial)
				}
				if equalAliases {
					initial.Aliases = []string{b}
					if _, err := e.db.ExecContext(testContext, "UPDATE claude_metadata_sources SET state=?", encode(initial)); err != nil {
						t.Fatal(err)
					}
				}
				savedFacts := func() string {
					t.Helper()
					table, column := "claude_metadata_records", "fact"
					if kind == "generic-v2" {
						table, column = "independent_observations", "event"
					}
					rows, err := e.db.QueryContext(testContext, "SELECT "+column+" FROM "+table+" ORDER BY path,offset")
					if err != nil {
						t.Fatal(err)
					}
					defer rows.Close()
					facts := []string{}
					for rows.Next() {
						var raw string
						if err := rows.Scan(&raw); err != nil {
							t.Fatal(err)
						}
						facts = append(facts, raw)
					}
					if err := rows.Err(); err != nil {
						t.Fatal(err)
					}
					return encode(facts)
				}
				initialFacts := savedFacts()
				// Configuration-only removal: neither producer file is rewritten or unlinked.
				cfg.NativeRoots = map[string][]string{"claude": {roots[1]}}
				complete := false
				for i := 0; i < 100; i++ {
					s, err := e.Advance(testContext, cfg, opts)
					if err != nil {
						t.Fatal(err)
					}
					if _, active, err := loadReplacement(testContext, e.db); err != nil || active {
						t.Fatalf("unchanged migration created replacement: %t %v", active, err)
					}
					if s.Complete {
						complete = true
						break
					}
				}
				if !complete {
					t.Fatal("unchanged authorized alias never completes")
				}
				current := load()
				want := initial
				want.ReadPath = b
				want.Aliases = []string{b}
				if encode(current) != encode(want) {
					t.Fatalf("read identity not synced or retained cursor/checkpoint/meta changed:\ngot %s\nwant %s", encode(current), encode(want))
				}
				verify := func(rows int) {
					t.Helper()
					var sources, count int
					table := "claude_metadata_records"
					if kind == "generic-v2" {
						table = "independent_observations"
					}
					if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM claude_metadata_sources").Scan(&sources); err != nil {
						t.Fatal(err)
					}
					if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
						t.Fatal(err)
					}
					if sources != 1 || count != rows {
						t.Fatalf("retained sources/rows=%d/%d want1/%d", sources, count, rows)
					}
					if rows == 1 && savedFacts() != initialFacts {
						t.Fatal("configuration-only migration rewrote retained facts")
					}
					if total := focusedOutput(t, e); total != 9 {
						t.Fatalf("selected transcript total changed: %d", total)
					}
					if kind == "generic-v2" {
						n := 0
						total := int64(0)
						if err := e.VisitUsage(testContext, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}, func(r UsageRow) error {
							n++
							total += *r.Event.Tokens.Output
							if r.Event.SourcePath != b || r.Price.Status != "excluded" || r.EvidenceRole == "selected-response" {
								t.Fatalf("physical/non-additive row: %+v", r)
							}
							for _, p := range r.Event.Provenance {
								if p.Path != b || p.PhysicalAgent != "claude" {
									t.Fatalf("physical provenance: %+v", p)
								}
							}
							return nil
						}); err != nil {
							t.Fatal(err)
						}
						if n != rows || total != int64(rows*11) {
							t.Fatalf("rows/tokens=%d/%d", n, total)
						}
						if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}}); n != 1 {
							t.Fatalf("native metadata manufactured workspace authority: %d", n)
						}
					} else {
						if p := metadataPrice(t, e); p.Status != "priced" {
							t.Fatal("legacy enrichment lost", p)
						}
					}
					if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true}); n != 0 {
						t.Fatalf("empty scope leaked %d", n)
					}
				}
				verify(1)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				var err error
				e, err = Open(testContext, db, Options{Workers: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				focusedFinish(t, e, cfg, opts)
				verify(1)
				appendRow(t, b, row(2))
				focusedFinish(t, e, cfg, opts)
				verify(2)
				if sourceReadPath(load()) != b {
					t.Fatal("later append reverted physical identity")
				}
			})
		}
	}
}
