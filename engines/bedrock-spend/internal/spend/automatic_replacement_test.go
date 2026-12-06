package spend

import (
	"context"
	"path/filepath"
	"testing"
)

func TestAutomaticNativeMetadataAndReplacementPartial(t *testing.T) {
	for _, metadata := range []bool{false, true} {
		t.Run(map[bool]string{false: "transcript", true: "independent"}[metadata], func(t *testing.T) {
			e, cfg, _, db := testEngine(t, 1)
			root := filepath.Join(t.TempDir(), "native")
			agent := "pi"
			p := filepath.Join(root, "a.jsonl")
			rows := []map[string]any{testHeader("native", "/untrusted", ""), testPi("old", 1)}
			next := []map[string]any{testHeader("native", "/untrusted", ""), testPi("new-a", 2), testPi("new-b", 3)}
			if metadata {
				agent = "claude"
				p = filepath.Join(root, ".cloud-usage/claude-v2/a.jsonl")
				rows = []map[string]any{focusedV2(t, 1)}
				next = []map[string]any{focusedV2(t, 10), focusedV2(t, 11)}
			}
			cfg.WorkspaceRoots = nil
			cfg.NativeRoots = map[string][]string{agent: {root}}
			writeRows(t, p, rows...)
			focusedFinish(t, e, cfg, AdvanceOptions{})
			q := UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}
			if n := automaticCount(t, e, q); n != 1 {
				t.Fatalf("initial native=%d", n)
			}
			ro, err := OpenReadOnly(testContext, db)
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Close()
			writeRows(t, p, next...)
			cfg.DiscoveryIncomplete = true
			ctx, cancel := context.WithCancel(testContext)
			cancel()
			if _, err = e.Advance(ctx, cfg, AdvanceOptions{MaxLines: 1}); err == nil {
				t.Fatal("cancel ignored")
			}
			sawPending := false
			for i := 0; i < 1000; i++ {
				state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 20000})
				if err != nil {
					t.Fatal(err)
				}
				if state.Complete {
					t.Fatal("replacement claimed discovery complete")
				}
				_, active, err := loadReplacement(testContext, e.db)
				if err != nil {
					t.Fatal(err)
				}
				n := automaticCount(t, ro, q)
				if active {
					sawPending = true
					if n != 1 {
						t.Fatalf("intermediate published=%d", n)
					}
				}
				if !active && n == 2 {
					break
				}
				if i == 999 {
					t.Fatal("replacement failed to progress")
				}
			}
			if !sawPending {
				t.Fatal("replacement not exercised")
			}
			if n := automaticCount(t, ro, UsageQuery{ScopeRestricted: true}); n != 0 {
				t.Fatalf("removed scope=%d", n)
			}
			cfg.DiscoveryIncomplete = false
			state, err := e.Advance(testContext, cfg, AdvanceOptions{})
			if err != nil || !state.Complete {
				t.Fatalf("recovered: %+v %v", state, err)
			}
		})
	}
}

func TestAutomaticSourceCompleteRequiresSameScope(t *testing.T) {
	s := source{Path: "/history/a", Agent: "pi", Workspace: "/workspace/a", Meta: fileMeta{Size: 10}, Cursor: 10, EvidenceVersion: 1, Aliases: []string{"/history/a"}}
	observed := s
	observed.Workspace = "/workspace/b"
	if sourceComplete(s, observed) {
		t.Fatal("different workspace provenance claimed complete")
	}
	observed = s
	observed.Aliases = []string{"/history/other"}
	if sourceComplete(s, observed) {
		t.Fatal("different physical aliases claimed complete")
	}
	observed = s
	s.Cursor = 5
	if sourceComplete(s, observed) {
		t.Fatal("partial cursor claimed complete")
	}
}
