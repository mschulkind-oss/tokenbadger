package spend

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMetadataPhysicalWorkspaceProjection(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		for _, equalAliases := range []bool{false, true} {
			t.Run(fmt.Sprintf("reverse=%t/equal-aliases=%t", reverse, equalAliases), func(t *testing.T) {
				e, cfg, repo, db := testEngine(t, 1)
				native := filepath.Join(t.TempDir(), "native")
				suffix := ".cloud-usage/claude-v2/a.jsonl"
				a := filepath.Join(native, suffix)
				b := filepath.Join(repo, ".yolo/home/claude/projects", suffix)
				writeRows(t, a, focusedV2(t, 1))
				if err := os.MkdirAll(filepath.Dir(b), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(a, b); err != nil {
					t.Fatal(err)
				}
				cfg.NativeRoots = map[string][]string{"claude": {native}}
				if reverse {
					cfg.NativeRoots = map[string][]string{}
				}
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
				facts := func() string {
					t.Helper()
					rows, err := e.db.QueryContext(testContext, "SELECT event FROM independent_observations ORDER BY path,offset")
					if err != nil {
						t.Fatal(err)
					}
					defer rows.Close()
					saved := []string{}
					for rows.Next() {
						var raw string
						if err := rows.Scan(&raw); err != nil {
							t.Fatal(err)
						}
						saved = append(saved, raw)
					}
					if err := rows.Err(); err != nil {
						t.Fatal(err)
					}
					return encode(saved)
				}
				initial := load()
				// A genuinely discovered workspace hardlink grants physical scope even
				// when the native path was chosen as the stable primary first.
				if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}, NativeRoots: map[string][]string{}}); n != 1 {
					t.Fatalf("initial physical workspace alias rows=%d want1", n)
				}
				if initial.Workspace != repo {
					t.Fatalf("initial physical alias attribution=%q", initial.Workspace)
				}
				originalFacts := facts()
				target, workspace := b, repo
				if reverse {
					target, workspace = a, ""
					cfg.WorkspaceRoots = nil
					cfg.NativeRoots = map[string][]string{"claude": {native}}
				} else {
					cfg.NativeRoots = map[string][]string{}
				}
				if equalAliases {
					initial.Aliases = []string{target}
					if _, err := e.db.ExecContext(testContext, "UPDATE claude_metadata_sources SET state=?", encode(initial)); err != nil {
						t.Fatal(err)
					}
				}
				ready := false
				for i := 0; i < 100; i++ {
					s, err := e.Advance(testContext, cfg, opts)
					if err != nil {
						t.Fatal(err)
					}
					if _, active, err := loadReplacement(testContext, e.db); err != nil || active {
						t.Fatal("unexpected replacement", active, err)
					}
					if s.Complete {
						ready = true
						break
					}
				}
				if !ready {
					t.Fatal("not ready")
				}
				current := load()
				want := initial
				want.Workspace = workspace
				want.ReadPath = target
				want.Aliases = []string{target}
				if target == initial.Path {
					want.ReadPath = ""
				}
				if encode(current) != encode(want) || facts() != originalFacts {
					t.Fatalf("semantic facts or cursor/checkpoint changed: got%s want%s", encode(current), encode(want))
				}
				verify := func(n int) {
					t.Helper()
					var sources, rows int
					if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM claude_metadata_sources").Scan(&sources); err != nil {
						t.Fatal(err)
					}
					if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM independent_observations").Scan(&rows); err != nil {
						t.Fatal(err)
					}
					if sources != 1 || rows != n {
						t.Fatalf("sources/rows=%d/%d", sources, rows)
					}
					q := UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}, NativeRoots: map[string][]string{}}
					if reverse {
						q.WorkspaceRoots = nil
						q.NativeRoots = cfg.NativeRoots
					}
					seen, total := 0, int64(0)
					if err := e.VisitUsage(testContext, q, func(r UsageRow) error {
						seen++
						total += *r.Event.Tokens.Output
						if r.Event.SourcePath != target || str(r.Event.SourceWorkspace) != workspace || r.Price.Status != "excluded" || r.EvidenceRole == "selected-response" {
							t.Fatalf("projected row: %+v", r)
						}
						for _, p := range r.Event.Provenance {
							if p.Path != target || p.PhysicalAgent != "claude" || str(p.SourceWorkspace) != workspace {
								t.Fatalf("provenance %+v", p)
							}
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
					if seen != n || total != int64(n*11) {
						t.Fatalf("authorized rows/tokens=%d/%d want%d/%d", seen, total, n, n*11)
					}
					if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true}); got != 0 {
						t.Fatal("empty scope leaked", got)
					}
					denied := UsageQuery{ScopeRestricted: true, NativeRoots: map[string][]string{"pi": {native}}}
					if reverse {
						denied = UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}, NativeRoots: map[string][]string{}}
					}
					if got := automaticCount(t, e, denied); got != 0 {
						t.Fatal("retired workspace/wrong parser scope leaked", got)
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
				if facts() != originalFacts {
					t.Fatal("reopen rewrote retained evidence")
				}
				appendRow(t, target, focusedV2(t, 2))
				focusedFinish(t, e, cfg, opts)
				verify(2)
			})
		}
	}
}
