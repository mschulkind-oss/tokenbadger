package spend

import (
	"path/filepath"
	"testing"
)

func TestAutomaticIndependentCopiesRemainNonAdditive(t *testing.T) {
	e, cfg, _, _ := testEngine(t, 1)
	a := filepath.Join(t.TempDir(), "a")
	b := filepath.Join(t.TempDir(), "b")
	row := focusedV2(t, 1)
	for _, root := range []string{a, b} {
		writeRows(t, filepath.Join(root, ".cloud-usage/claude-v2/a.jsonl"), row)
	}
	cfg.WorkspaceRoots = nil
	cfg.NativeRoots = map[string][]string{"claude": {a, b}}
	focusedFinish(t, e, cfg, AdvanceOptions{})
	q := UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}
	if n := automaticCount(t, e, q); n != 1 {
		t.Fatalf("physical provenance changed semantic dedup=%d", n)
	}
	if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: map[string][]string{"claude": {b}}}); n != 1 {
		t.Fatalf("dedup lost alternate native provenance=%d", n)
	}
	if n := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: map[string][]string{"pi": {a, b}}}); n != 0 {
		t.Fatalf("wrong physical agent authorized=%d", n)
	}
}
