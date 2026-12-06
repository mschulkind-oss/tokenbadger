package spend

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type noDirectoryTableScan struct{ sqlRunner }

func (r noDirectoryTableScan) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "FROM directories") && !strings.Contains(query, "WHERE") {
		return nil, errors.New("discovery must not scan the retained directory table")
	}
	return r.sqlRunner.QueryContext(ctx, query, args...)
}

func TestDiscoveryNeverScansRetainedDirectoryTable(t *testing.T) {
	e, cfg, _, _ := testEngine(t, 1)
	err := e.transaction(testContext, func(tx sqlRunner) error {
		_, err := e.discover(testContext, noDirectoryTableScan{tx}, cfg, &ScanStats{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryIgnoresAndPreservesUnvisitedDirectoryCache(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	unused := filepath.Join(t.TempDir(), "old-dependency-cache")
	if _, err := e.db.Exec("INSERT INTO directories(path,state) VALUES(?,?)", unused, "not-json"); err != nil {
		t.Fatal(err)
	}
	writeRows(t, filepath.Join(repo, ".yolo/home/pi/agent/sessions/live.jsonl"), testHeader("live", repo, ""), testPi("live-response", 7))
	state, err := e.Advance(testContext, cfg, AdvanceOptions{})
	if err != nil || !state.Complete {
		t.Fatalf("unvisited directory cache blocked ingestion: %+v, %v", state, err)
	}
	var retained string
	if err := e.db.QueryRow("SELECT state FROM directories WHERE path=?", unused).Scan(&retained); err != nil || retained != "not-json" {
		t.Fatal("retained cache was deleted or rewritten", retained, err)
	}
	if got := focusedCount(t, e, UsageQuery{}, "selected-response"); got != 1 {
		t.Fatal("supported history did not ingest", got)
	}
}

func TestDiscoverySkipsGeneratedDependenciesButKeepsWorktrees(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	for _, relative := range []string{".wharf/home/cache/depenvs", ".direnv/python", "runtime/site-packages", "runtime/dist-packages"} {
		fake := filepath.Join(repo, relative, "copied-repo")
		if err := os.MkdirAll(filepath.Join(fake, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		writeRows(t, filepath.Join(fake, ".yolo/home/pi/agent/sessions/copied.jsonl"), testHeader("copy", fake, ""), testPi(relative, 99))
	}
	for _, relative := range []string{".", "envs/real-worktree"} {
		workspace := filepath.Join(repo, relative)
		if err := os.MkdirAll(filepath.Join(workspace, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		writeRows(t, filepath.Join(workspace, ".yolo/home/pi/agent/sessions/live.jsonl"), testHeader(relative, workspace, ""), testPi(relative, 3))
	}
	focusedFinish(t, e, cfg, AdvanceOptions{})
	if got := focusedCount(t, e, UsageQuery{}, "selected-response"); got != 2 {
		t.Fatal("generated copies entered accounting or real worktree was lost", got)
	}
	var cached int
	if err := e.db.QueryRow("SELECT count(*) FROM directories WHERE instr(path,'/.wharf/')>0 OR instr(path,'/.direnv/')>0 OR instr(path,'/site-packages/')>0 OR instr(path,'/dist-packages/')>0").Scan(&cached); err != nil || cached != 0 {
		t.Fatal("generated dependency directories traversed", cached, err)
	}
}

func TestExplicitNativeRootInsideToolHomeRemainsAuthorized(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	native := filepath.Join(repo, ".wharf/home/pi/agent/sessions")
	cfg.NativeRoots = map[string][]string{"pi": {native}}
	writeRows(t, filepath.Join(native, "native.jsonl"), testHeader("native", repo, ""), testPi("native", 5))
	state, err := e.Advance(testContext, cfg, AdvanceOptions{})
	if err != nil || !state.Complete || focusedCount(t, e, UsageQuery{}, "selected-response") != 1 {
		t.Fatal("explicit history root lost authorization", state, err)
	}
}
