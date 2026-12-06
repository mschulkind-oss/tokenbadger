package spend

import (
	"os"
	"path/filepath"
	"testing"
)

func automaticCount(t *testing.T, e *Engine, q UsageQuery) int {
	t.Helper()
	n := 0
	if err := e.VisitUsage(testContext, q, func(UsageRow) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAutomaticNativeScopeAndRemoval(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	native := filepath.Join(t.TempDir(), "approved")
	pi := filepath.Join(native, "pi")
	claude := filepath.Join(native, "claude")
	outside := filepath.Join(t.TempDir(), "untrusted")
	writeRows(t, filepath.Join(pi, "session.jsonl"), testHeader("native", outside, ""), testPi("pi-native", 3))
	row := testClaude("claude-native", 4)
	row["cwd"] = outside
	row["source_path"] = filepath.Join(repo, "forged.jsonl")
	writeRows(t, filepath.Join(claude, "session.jsonl"), row)
	cfg.NativeRoots = map[string][]string{"pi": {pi}, "claude": {claude}}
	mustUpdate(t, e, cfg)
	if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true}); got != 0 {
		t.Fatalf("empty restricted scope=%d", got)
	}
	if got := automaticCount(t, e, UsageQuery{}); got != 2 {
		t.Fatalf("legacy=%d", got)
	}
	q := UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}, NativeRoots: cfg.NativeRoots}
	if got := automaticCount(t, e, q); got != 2 {
		t.Fatalf("native=%d", got)
	}
	if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{outside}}); got != 0 {
		t.Fatalf("cwd authorized rows=%d", got)
	}
	if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: map[string][]string{"pi": {pi + "-other"}}}); got != 0 {
		t.Fatalf("prefix trap=%d", got)
	}
	for _, ev := range mustEvents(t, e) {
		if str(ev.Project) != "native:"+ev.Agent {
			t.Fatalf("untrusted grouping: %+v", ev)
		}
	}
	// Cached filtering must not stat producer directories, and removal only changes query scope.
	if err := os.Rename(native, native+"-offline"); err != nil {
		t.Fatal(err)
	}
	if got := automaticCount(t, e, q); got != 2 {
		t.Fatalf("offline=%d", got)
	}
	if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}}); got != 0 {
		t.Fatalf("removed native=%d", got)
	}
	if got := automaticCount(t, e, UsageQuery{}); got != 2 {
		t.Fatalf("history deleted=%d", got)
	}
}

func TestAutomaticIncompleteRetainsAndProgresses(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("one", "/workspace", ""), testPi("first", 1))
	mustUpdate(t, e, cfg)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	cfg.DiscoveryIncomplete = true
	healthy := filepath.Join(t.TempDir(), "native")
	writeRows(t, filepath.Join(healthy, "b.jsonl"), testHeader("two", "/elsewhere", ""), testPi("second", 2))
	cfg.NativeRoots = map[string][]string{"pi": {healthy}}
	// Both unbounded legacy refresh and incremental refresh must retain prior facts.
	mustUpdate(t, e, cfg)
	var raw string
	if err := e.db.QueryRowContext(testContext, "SELECT state FROM sources WHERE path=?", p).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var prior source
	if err := decode(raw, &prior); err != nil {
		t.Fatal(err)
	}
	if prior.Stale {
		t.Fatal("incomplete discovery retired prior source")
	}
	state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if state.Complete {
		t.Fatalf("partial claimed complete: %+v", state)
	}
	if got := automaticCount(t, e, UsageQuery{}); got != 2 {
		t.Fatalf("healthy progress/prior retention=%d", got)
	}
}

func TestAutomaticTrustedLongestWorkspaceAndDedup(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	nested := filepath.Join(repo, "nested")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	cfg.WorkspaceRoots = append(cfg.WorkspaceRoots, nested)
	native := filepath.Join(t.TempDir(), "pi")
	p := filepath.Join(native, "a.jsonl")
	writeRows(t, p, testHeader("trusted", filepath.Join(nested, "child"), ""), testPi("same", 5))
	harness := filepath.Join(repo, ".yolo/home/pi/agent/sessions/alias.jsonl")
	if err := os.MkdirAll(filepath.Dir(harness), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p, harness); err != nil {
		t.Fatal(err)
	}
	cfg.NativeRoots = map[string][]string{"pi": {native}}
	mustUpdate(t, e, cfg)
	if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true, NativeRoots: cfg.NativeRoots}); got != 1 {
		t.Fatalf("native inode alias=%d", got)
	}
	if got := automaticCount(t, e, UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{repo}}); got != 1 {
		t.Fatalf("workspace=%d", got)
	}
	events := mustEvents(t, e)
	if len(events) != 1 || str(events[0].Project) != nested {
		t.Fatalf("longest trusted: %+v", events)
	}
}
