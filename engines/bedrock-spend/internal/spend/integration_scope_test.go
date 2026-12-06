package spend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationNativeCwdDoesNotAuthorizeWorkspace(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	native := filepath.Join(t.TempDir(), "pi")
	writeRows(t, filepath.Join(native, "a.jsonl"), testHeader("native", repo, ""), testPi("native", 3))
	cfg.NativeRoots = map[string][]string{"pi": {native}}
	mustUpdate(t, e, cfg)
	if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}}); n != 0 {
		t.Fatalf("native cwd manufactured physical authorization: %d", n)
	}
	events := mustEvents(t, e)
	if len(events) != 1 || str(events[0].Project) != repo || str(events[0].SourceWorkspace) != "" {
		t.Fatalf("group/provenance: %+v", events)
	}
	if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationClaudeCwdDoesNotAuthorizeWorkspace(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	native := filepath.Join(t.TempDir(), "claude")
	row := testClaude("native", 3)
	row["cwd"] = repo
	writeRows(t, filepath.Join(native, "a.jsonl"), row)
	cfg.NativeRoots = map[string][]string{"claude": {native}}
	mustUpdate(t, e, cfg)
	if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}}); n != 0 {
		t.Fatalf("native cwd manufactured physical authorization: %d", n)
	}
	if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}); n != 1 {
		t.Fatal(n)
	}
	if n := automaticCount(t, e, UsageQuery{}); n != 1 {
		t.Fatalf("history deleted: %d", n)
	}
}

func TestIntegrationExcludedReplacementReleasesHealthyRewrite(t *testing.T) {
	for _, phase := range []string{"parse", "publish"} {
		t.Run(phase, func(t *testing.T) {
			e, cfg, repo, db := testEngine(t, 1)
			native := filepath.Join(t.TempDir(), "pi")
			a := filepath.Join(native, "a.jsonl")
			b := filepath.Join(repo, ".yolo/home/pi/agent/sessions/b.jsonl")
			writeRows(t, a, testHeader("a", repo, ""), testPi("old-a", 1))
			writeRows(t, b, testHeader("b", repo, ""), testPi("old-b", 3))
			cfg.NativeRoots = map[string][]string{"pi": {native}}
			focusedFinish(t, e, cfg, AdvanceOptions{})
			ro, err := OpenReadOnly(testContext, db)
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Close()
			writeRows(t, a, testHeader("a", repo, ""), testPi("new-a", 2))
			opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
			reached := false
			for i := 0; i < 300; i++ {
				if _, err := e.Advance(testContext, cfg, opts); err != nil {
					t.Fatal(err)
				}
				j, ok, err := loadReplacement(testContext, e.db)
				if err != nil {
					t.Fatal(err)
				}
				if ok && j.Phase == phase {
					reached = true
					break
				}
			}
			if !reached {
				t.Fatal("phase not reached")
			}
			cfg.NativeRoots = map[string][]string{}
			writeRows(t, b, testHeader("b", repo, ""), testPi("new-b", 7))
			ctx, cancel := context.WithCancel(testContext)
			cancel()
			if _, err := e.Advance(ctx, cfg, opts); err == nil {
				t.Fatal("cancel ignored")
			}
			// Make excluded producer unusable: owned reconciliation must not reopen it.
			if err := os.Remove(a); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(a, 0700); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = Open(testContext, db, Options{Workers: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if got := focusedOutput(t, ro); got != 4 {
				t.Fatalf("old reader lost publication after cancellation/reopen: %d", got)
			}
			focusedFinish(t, e, cfg, opts)
			if n := automaticCount(t, e, UsageQuery{}); n != 2 {
				t.Fatalf("removal deleted history: %d", n)
			}
			q := UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}}
			total := int64(0)
			if err := e.VisitUsage(testContext, q, func(r UsageRow) error { total += *r.Event.Tokens.Output; return nil }); err != nil {
				t.Fatal(err)
			}
			if total != 7 {
				t.Fatalf("active healthy rewrite=%d", total)
			}
		})
	}
}
