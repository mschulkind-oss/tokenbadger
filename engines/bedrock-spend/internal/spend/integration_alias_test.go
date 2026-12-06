package spend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationNativeAliasReplacementMigration(t *testing.T) {
	for _, phase := range []string{"parse", "publish"} {
		t.Run(phase, func(t *testing.T) {
			e, cfg, repo, db := testEngine(t, 1)
			a := filepath.Join(t.TempDir(), "primary", "a.jsonl")
			b := filepath.Join(t.TempDir(), "alias", "a.jsonl")
			writeRows(t, a, testHeader("alias", repo, ""), testPi("one", 1))
			if err := os.MkdirAll(filepath.Dir(b), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(a, b); err != nil {
				t.Fatal(err)
			}
			cfg.NativeRoots = map[string][]string{"pi": {filepath.Dir(a), filepath.Dir(b)}}
			opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
			focusedFinish(t, e, cfg, opts)
			writeRows(t, a, testHeader("alias", repo, ""), testPi("two", 2))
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
			cfg.NativeRoots = map[string][]string{"pi": {filepath.Dir(b)}}
			// Excluded primary can no longer be read; alias remains the same physical inode.
			if err := os.Remove(a); err != nil {
				t.Fatal(err)
			}
			// Retired logical key escapes physically; only authorized alias may be validated.
			if err := os.Symlink(t.TempDir(), a); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(testContext)
			cancel()
			if _, err := e.Advance(ctx, cfg, opts); err == nil {
				t.Fatal("cancel ignored")
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			var err error
			e, err = Open(testContext, db, Options{Workers: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { e.Close() }()
			if got := focusedOutput(t, e); got != 1 {
				t.Fatalf("old publication lost across cancellation/reopen: %d", got)
			}
			expectedPath := b
			assert := func(want int64) {
				t.Helper()
				focusedFinish(t, e, cfg, opts)
				total := int64(0)
				n := 0
				if err := e.VisitUsage(testContext, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}, func(r UsageRow) error {
					total += *r.Event.Tokens.Output
					n++
					if r.Event.SourcePath != expectedPath {
						t.Fatalf("untruthful physical path: %s", r.Event.SourcePath)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if total != want {
					t.Fatalf("alias total=%d want=%d rows=%d", total, want, n)
				}
			}
			assert(2)
			writeRows(t, b, testHeader("alias", repo, ""), testPi("three", 3))
			assert(3)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = Open(testContext, db, Options{Workers: 1})
			if err != nil {
				t.Fatal(err)
			}
			appendRow(t, b, testPi("four", 4))
			assert(7)
			cfg.NativeRoots = map[string][]string{}
			focusedFinish(t, e, cfg, opts)
			if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true}); n != 0 {
				t.Fatal(n)
			}
			cfg.NativeRoots = map[string][]string{"pi": {filepath.Dir(b)}}
			assert(7)
			if err := os.Remove(a); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(b, a); err != nil {
				t.Fatal(err)
			}
			cfg.NativeRoots = map[string][]string{"pi": {filepath.Dir(a), filepath.Dir(b)}}
			expectedPath = a
			assert(7)
			appendRow(t, a, testPi("five", 5))
			assert(12)
			cfg.NativeRoots = map[string][]string{"pi": {filepath.Dir(b)}}
			expectedPath = b
			assert(12)
		})
	}
}
