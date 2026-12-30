package activitycli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/extract"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
	_ "modernc.org/sqlite"
)

func TestLedgerReconcileMatrixJSONAndOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			session_id TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE facts (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			response_id TEXT NOT NULL,
			run_id INTEGER NOT NULL,
			at_ms INTEGER,
			model TEXT NOT NULL DEFAULT '',
			route TEXT NOT NULL DEFAULT '',
			other_provider TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE wire_events (
			event_id TEXT PRIMARY KEY,
			at_ms INTEGER NOT NULL,
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'pi', 'sess-1');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, model, route, other_provider)
		VALUES
			(1, 'pi', 'gen-1', 1, 1797444900000, 'deepseek/deepseek-v3.2', 'openrouter', 'openrouter'),
			(2, 'pi', 'gen-2', 1, 1797445500000, 'deepseek/deepseek-v3.2', 'openrouter', 'openrouter');
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := strings.Join([]string{
		`{"id":"gen-1","created_at":"2026-12-16T18:15:00Z"}`,
		`{"id":"gen-2","created_at":"2026-12-16T18:20:00Z"}`,
		`{"id":"gen-3","created_at":"2026-12-16T18:25:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := strings.Join([]string{
		`{"ts":"2026-12-16T18:15:00Z","provider":"openrouter","request_id":"gen-1"}`,
		`{"ts":"2026-12-16T18:25:00Z","provider":"openrouter","request_id":"gen-only-w"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	outFile := filepath.Join(t.TempDir(), "nested", "matrix.json")
	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result {
		return local.Result{
			Observations: []local.Observation{
				{Provider: "openrouter", ID: "gen-1", Time: time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)},
				{Provider: "openrouter", ID: "gen-2", Time: time.Date(2026, 12, 16, 18, 25, 0, 0, time.UTC)},
			},
		}
	}
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}
	// Ensure matrix command never acquires writer lock even if HoldWriter fails.
	env.hold = func(string) (func(), error) {
		t.Fatal("ledger reconcile --matrix must not acquire writer lock")
		return nil, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter",
		"--format", "json",
		"--out", outFile,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedgerWithEnv(--matrix json) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\nraw=%s", err, stdout.String())
	}
	if len(got) != 1 {
		t.Fatalf("len(matrices) = %d, want 1", len(got))
	}
	m := got[0]
	if m.Provider != "openrouter" {
		t.Fatalf("m.Provider = %q, want openrouter", m.Provider)
	}
	if m.DigestSHA256 == "" {
		t.Fatal("m.DigestSHA256 is empty")
	}

	pw := m.Overlap.Cell(reconcile.SourceProvider, reconcile.SourceWire)
	if pw.RowTotal != 3 || pw.Matched != 1 || pw.Unmatched != 2 {
		t.Fatalf("Overlap P->W = %+v, want RowTotal=3 Matched=1 Unmatched=2", pw)
	}
	wp := m.Overlap.Cell(reconcile.SourceWire, reconcile.SourceProvider)
	if wp.RowTotal != 2 || wp.Matched != 1 || wp.Unmatched != 1 {
		t.Fatalf("Overlap W->P = %+v, want RowTotal=2 Matched=1 Unmatched=1", wp)
	}

	saved, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read --out file: %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(saved), bytes.TrimSpace(stdout.Bytes())) {
		t.Fatalf("--out file content does not match stdout JSON")
	}
}

func TestLedgerReconcileMatrixTableAndWindow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result { return local.Result{} }
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err := runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "antigravity",
		"--window", "all_time",
		"--format", "table",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedgerWithEnv(--matrix table) failed: %v (stderr=%s)", err, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"Provider: antigravity", "(all_time)", "—", "Key:", "Q ="} {
		if !strings.Contains(out, want) {
			t.Fatalf("table output missing %q:\n%s", want, out)
		}
	}
	_ = time.UTC
}

func TestLedgerReconcileMatrixGoodPeriodSinceAndReason(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := strings.Join([]string{
		`{"id":"gen-old","created_at":"2026-12-15T12:00:00Z"}`,
		`{"id":"gen-new","created_at":"2026-12-16T18:15:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := strings.Join([]string{
		`{"ts":"2026-12-15T12:00:00Z","provider":"openrouter","request_id":"gen-old"}`,
		`{"ts":"2026-12-16T18:15:00Z","provider":"openrouter","request_id":"gen-new"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result { return local.Result{} }
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err := runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter",
		"--since", "2026-12-16T18:11:49Z",
		"--reason", "request_id capture deployed",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix --since --reason) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	m := got[0]
	if !strings.Contains(m.GoodPeriod.StartReason, "request_id capture deployed") {
		t.Fatalf("StartReason = %q, want mention of request_id capture deployed", m.GoodPeriod.StartReason)
	}
	if m.GoodPeriod.ExcludedCount[reconcile.SourceProvider] != 1 {
		t.Fatalf("ExcludedCount[P] = %d, want 1", m.GoodPeriod.ExcludedCount[reconcile.SourceProvider])
	}
	pw := m.Overlap.Cell(reconcile.SourceProvider, reconcile.SourceWire)
	if pw.RowTotal != 1 || pw.Matched != 1 || pw.Unmatched != 0 {
		t.Fatalf("Overlap P->W = %+v, want RowTotal=1 Matched=1 Unmatched=0", pw)
	}
}

func TestLedgerReconcileMatrixFetchedAtAndQuotaEdges(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := strings.Join([]string{
		`{"id":"gen-day-1","created_at":"2026-12-16T00:00:00Z","fetched_at":"2026-12-16T18:16:00Z"}`,
		`{"id":"gen-day-2","created_at":"2026-12-16T00:00:00Z","fetched_at":"2026-12-16T18:20:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := strings.Join([]string{
		`{"ts":"2026-12-16T18:16:00Z","provider":"openrouter","request_id":"gen-day-1"}`,
		`{"ts":"2026-12-16T18:20:00Z","provider":"openrouter","request_id":"gen-day-2"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	edgesPath := filepath.Join(stateDir, "quota_edges.jsonl")
	edgesData := `{"plan":"codex_5h","end_time":"2026-12-16T18:15:00Z","start_time":"2026-12-16T13:15:00Z"}` + "\n"
	if err := os.WriteFile(edgesPath, []byte(edgesData), 0o600); err != nil {
		t.Fatalf("write quota_edges: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result {
		return local.Result{
			Observations: []local.Observation{
				{Agent: "codex", SourceKind: "codex_session", Time: time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)},
			},
		}
	}
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err := runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter,openai-codex",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix openrouter,openai-codex) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}

	orMat := got[0]
	pw := orMat.Overlap.Cell(reconcile.SourceProvider, reconcile.SourceWire)
	if pw.RowTotal != 2 || pw.Matched != 2 || pw.Unmatched != 0 {
		t.Fatalf("OpenRouter Overlap P->W = %+v, want RowTotal=2 Matched=2 Unmatched=0", pw)
	}

	codexMat := got[1]
	sq := codexMat.Overlap.Cell(reconcile.SourceSession, reconcile.SourceQuota)
	if sq.RowTotal != 1 || sq.Matched != 1 || sq.Unmatched != 0 {
		t.Fatalf("Codex Overlap S->Q = %+v, want RowTotal=1 Matched=1 Unmatched=0", sq)
	}
}

func TestLedgerReconcileMatrixOpenRouterBridge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			session_id TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE facts (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			response_id TEXT NOT NULL,
			run_id INTEGER NOT NULL,
			at_ms INTEGER,
			model TEXT NOT NULL DEFAULT '',
			route TEXT NOT NULL DEFAULT '',
			other_provider TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE wire_events (
			event_id TEXT PRIMARY KEY,
			at_ms INTEGER NOT NULL,
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT '',
			matched_fact_id INTEGER
		);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'pi', 'sess-1');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, model, route, other_provider)
		VALUES
			(1, 'pi', 'sess-1:turn-1', 1, 1797444900000, 'deepseek/deepseek-v3.2', 'openrouter', 'openrouter'),
			(2, 'pi', 'sess-1:turn-2', 1, 1797445200000, 'deepseek/deepseek-v3.2', 'openrouter', 'openrouter');
		INSERT INTO wire_events (event_id, at_ms, provider, model, request_id, matched_fact_id)
		VALUES ('ev-1', 1797444900000, 'openrouter', 'deepseek/deepseek-v3.2', 'gen-1797444900-abc', 1);
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := `{"id":"gen-1797444900-abc","created_at":"2026-12-16T00:00:00Z"}` + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := `{"ts":"2026-12-16T18:15:00Z","provider":"openrouter","request_id":"gen-1797444900-abc"}` + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result {
		return local.Result{
			Observations: []local.Observation{
				{Provider: "openrouter", ID: "sess-1/turn-1", Time: time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)},
				{Provider: "openrouter", ID: "sess-1/turn-2", Time: time.Date(2026, 12, 16, 18, 20, 0, 0, time.UTC)},
			},
		}
	}
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix openrouter) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	m := got[0]
	for _, r := range []reconcile.SourceCode{reconcile.SourceProvider, reconcile.SourceSession, reconcile.SourceTracker, reconcile.SourceWire} {
		for _, c := range []reconcile.SourceCode{reconcile.SourceProvider, reconcile.SourceSession, reconcile.SourceTracker, reconcile.SourceWire} {
			if r == c {
				continue
			}
			cell := m.Overlap.Cell(r, c)
			if cell.RowTotal != 1 || cell.Matched != 1 || cell.Unmatched != 0 {
				t.Fatalf("Overlap %s->%s = %+v, want RowTotal=1 Matched=1 Unmatched=0", r, c, cell)
			}
		}
	}
	allST := m.AllTime.Cell(reconcile.SourceSession, reconcile.SourceTracker)
	if allST.RowTotal != 2 || allST.Matched != 2 || allST.Unmatched != 0 {
		t.Fatalf("AllTime S->T = %+v, want RowTotal=2 Matched=2 Unmatched=0", allST)
	}
}

func TestLedgerReconcileMatrixAntigravityQuotaEdges(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()
	ws := t.TempDir()

	brainDir := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatalf("mkdir brainDir: %v", err)
	}
	transcriptData := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:05:00Z","input_tokens":100,"output_tokens":20,"cache_read_tokens":50}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:00Z","input_tokens":200,"output_tokens":40,"cache_read_tokens":80}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(brainDir, "transcript.jsonl"), []byte(transcriptData), 0o600); err != nil {
		t.Fatalf("write transcript.jsonl: %v", err)
	}

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (id INTEGER PRIMARY KEY, harness TEXT NOT NULL, session_id TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '');
		CREATE TABLE facts (id INTEGER PRIMARY KEY, harness TEXT NOT NULL, response_id TEXT NOT NULL, run_id INTEGER NOT NULL, at_ms INTEGER, other_provider TEXT NOT NULL DEFAULT '');
		CREATE TABLE wire_events (event_id TEXT PRIMARY KEY, provider TEXT NOT NULL, at_ms INTEGER NOT NULL, matched_fact_id INTEGER);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'antigravity', 'conv-1');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, other_provider) VALUES
			(1, 'antigravity', 'conv-1:step:1', 1, 1797329100000, 'antigravity'),
			(2, 'antigravity', 'conv-1:step:2', 1, 1797444300000, 'antigravity');
		INSERT INTO wire_events (event_id, provider, at_ms, matched_fact_id) VALUES
			('w-1', 'antigravity', 1797329100000, 1),
			('w-2', 'antigravity', 1797444300000, 2);
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	_ = db.Close()

	env := defaultLedgerEnv()
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:     1,
			StateDir:    stateDir,
			Timezone:    "UTC",
			Workspaces:  []string{ws},
			NativeRoots: map[string][]string{},
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "antigravity",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix antigravity) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	m := got[0]
	for _, r := range []reconcile.SourceCode{reconcile.SourceSession, reconcile.SourceTracker, reconcile.SourceWire} {
		for _, c := range []reconcile.SourceCode{reconcile.SourceSession, reconcile.SourceTracker, reconcile.SourceWire} {
			if r == c {
				continue
			}
			cell := m.Overlap.Cell(r, c)
			if cell.RowTotal != 2 || cell.Matched != 2 || cell.Unmatched != 0 {
				t.Fatalf("Antigravity Overlap %s->%s = %+v, want RowTotal=2 Matched=2 Unmatched=0", r, c, cell)
			}
		}
	}
	qCell := m.Overlap.Cell(reconcile.SourceQuota, reconcile.SourceSession)
	if qCell.Available {
		t.Fatalf("Antigravity Overlap Q->S Available = true, want false (coarse quota-edge telemetry)")
	}
}

func TestLedgerReconcileMatrixAntigravityCollectionPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()
	wsExplicit := t.TempDir()
	colDir := t.TempDir()
	wsFromCol := filepath.Join(colDir, "proj-a")

	brainDir := filepath.Join(wsFromCol, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain", "conv-col", ".system_generated", "logs")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatalf("mkdir brainDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(brainDir, "transcript.jsonl"), []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:00Z","input_tokens":100,"output_tokens":20,"cache_read_tokens":50}`+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript.jsonl: %v", err)
	}

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (id INTEGER PRIMARY KEY, harness TEXT NOT NULL, session_id TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '');
		CREATE TABLE facts (id INTEGER PRIMARY KEY, harness TEXT NOT NULL, response_id TEXT NOT NULL, run_id INTEGER NOT NULL, at_ms INTEGER, other_provider TEXT NOT NULL DEFAULT '');
		CREATE TABLE wire_events (event_id TEXT PRIMARY KEY, provider TEXT NOT NULL, at_ms INTEGER NOT NULL, matched_fact_id INTEGER);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'antigravity', 'conv-col');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, other_provider) VALUES (1, 'antigravity', 'conv-col:step:1', 1, 1797444300000, 'antigravity');
		INSERT INTO wire_events (event_id, provider, at_ms, matched_fact_id) VALUES ('w-col', 'antigravity', 1797444300000, 1);
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	_ = db.Close()

	env := defaultLedgerEnv()
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:         1,
			StateDir:        stateDir,
			Timezone:        "UTC",
			Workspaces:      []string{wsExplicit},
			CollectionPaths: []string{colDir},
			NativeRoots:     map[string][]string{},
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "antigravity",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix antigravity) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	cell := got[0].Overlap.Cell(reconcile.SourceTracker, reconcile.SourceSession)
	if cell.RowTotal != 1 || cell.Matched != 1 || cell.Unmatched != 0 {
		t.Fatalf("T->S via CollectionPaths = %+v, want RowTotal=1 Matched=1 Unmatched=0", cell)
	}
}

func TestLedgerReconcileMatrixAntigravitySinceSkipsOldTranscripts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()
	ws := t.TempDir()

	oldDir := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain", "conv-old", ".system_generated", "logs")
	newDir := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain", "conv-new", ".system_generated", "logs")
	for _, d := range []string{oldDir, newDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	oldPath := filepath.Join(oldDir, "transcript.jsonl")
	newPath := filepath.Join(newDir, "transcript.jsonl")
	if err := os.WriteFile(oldPath, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-14T10:00:00Z","input_tokens":10,"output_tokens":5}`+"\n"), 0o600); err != nil {
		t.Fatalf("write old transcript: %v", err)
	}
	oldTime := time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes old transcript: %v", err)
	}
	if err := os.WriteFile(newPath, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-17T10:00:00Z","input_tokens":20,"output_tokens":10}`+"\n"), 0o600); err != nil {
		t.Fatalf("write new transcript: %v", err)
	}
	newTime := time.Date(2026, 12, 17, 10, 5, 0, 0, time.UTC)
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatalf("chtimes new transcript: %v", err)
	}

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (id INTEGER PRIMARY KEY, harness TEXT NOT NULL, session_id TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '');
		CREATE TABLE facts (id INTEGER PRIMARY KEY, harness TEXT NOT NULL, response_id TEXT NOT NULL, run_id INTEGER NOT NULL, at_ms INTEGER, other_provider TEXT NOT NULL DEFAULT '');
		CREATE TABLE wire_events (event_id TEXT PRIMARY KEY, provider TEXT NOT NULL, at_ms INTEGER NOT NULL, matched_fact_id INTEGER);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'antigravity', 'conv-old'), (2, 'antigravity', 'conv-new');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, other_provider) VALUES
			(1, 'antigravity', 'conv-old:step:1', 1, 1797242400000, 'antigravity'),
			(2, 'antigravity', 'conv-new:step:1', 2, 1797501600000, 'antigravity');
		INSERT INTO wire_events (event_id, provider, at_ms, matched_fact_id) VALUES ('w-new', 'antigravity', 1797501600000, 2);
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	_ = db.Close()

	env := defaultLedgerEnv()
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:     1,
			StateDir:    stateDir,
			Timezone:    "UTC",
			Workspaces:  []string{ws},
			NativeRoots: map[string][]string{},
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "antigravity",
		"--since", "2026-12-17T09:00:00Z",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix antigravity --since) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	cell := got[0].Overlap.Cell(reconcile.SourceSession, reconcile.SourceWire)
	if cell.RowTotal != 1 || cell.Matched != 1 || cell.Unmatched != 0 {
		t.Fatalf("S->W with --since = %+v, want RowTotal=1 Matched=1 Unmatched=0", cell)
	}
}

func TestLedgerReconcileMatrixOpenRouterGenSlashSuffix(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := `{"id":"gen-1797444900-abc","created_at":"2026-12-16T00:00:00Z"}` + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := `{"ts":"2026-12-16T18:15:00Z","provider":"openrouter","request_id":"gen-1797444900-abc"}` + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result {
		return local.Result{
			Observations: []local.Observation{
				{Provider: "openrouter", ID: "gen-1797444900-abc/deadbeef", Time: time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)},
			},
		}
	}
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err := runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix openrouter) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	m := got[0]
	for _, pair := range [][2]reconcile.SourceCode{
		{reconcile.SourceSession, reconcile.SourceProvider},
		{reconcile.SourceProvider, reconcile.SourceSession},
		{reconcile.SourceSession, reconcile.SourceWire},
		{reconcile.SourceWire, reconcile.SourceSession},
	} {
		cell := m.Overlap.Cell(pair[0], pair[1])
		if cell.RowTotal != 1 || cell.Matched != 1 || cell.Unmatched != 0 {
			t.Fatalf("Overlap %s->%s = %+v, want RowTotal=1 Matched=1 Unmatched=0", pair[0], pair[1], cell)
		}
	}
}

func TestLedgerReconcileMatrixOpenRouterProtectedIdentityAndWireProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			session_id TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE facts (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			response_id TEXT NOT NULL,
			run_id INTEGER NOT NULL,
			at_ms INTEGER,
			model TEXT NOT NULL DEFAULT '',
			route TEXT NOT NULL DEFAULT '',
			other_provider TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE wire_events (
			event_id TEXT PRIMARY KEY,
			at_ms INTEGER NOT NULL,
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT '',
			matched_fact_id INTEGER
		);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'pi', 'sess-1');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, model, route, other_provider)
		VALUES
			(1, 'pi', 'sess-1:t1', 1, 1797444900000, 'deepseek/deepseek-v4.1-flash-1214', '', 'openrouter'),
			(2, 'pi', 'sess-1:automode:t2', 1, 1797444910000, 'deepseek/deepseek-v4.1-flash-1214', 'global', '');
		INSERT INTO wire_events (event_id, at_ms, provider, model, request_id, matched_fact_id)
		VALUES
			('ev-1', 1797444900000, 'openrouter', 'deepseek/deepseek-v4.1-flash-1214', 'gen-1797444900-aaa', 1),
			('ev-2', 1797444910000, 'openrouter', 'deepseek/deepseek-v4.1-flash-1214', 'gen-1797444910-bbb', 2);
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := strings.Join([]string{
		`{"id":"gen-1797444900-aaa","created_at":"2026-12-16T00:00:00Z"}`,
		`{"id":"gen-1797444910-bbb","created_at":"2026-12-16T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := strings.Join([]string{
		`{"ts":"2026-12-16T18:15:00Z","provider":"openrouter","request_id":"gen-1797444900-aaa"}`,
		`{"ts":"2026-12-16T18:15:10Z","provider":"openrouter","request_id":"gen-1797444910-bbb"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result {
		return local.Result{
			Observations: []local.Observation{
				{Provider: "openrouter", ID: local.ProtectedIdentity("gen-1797444900-aaa") + "/deadbeef", Time: time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)},
				{Provider: "openrouter", ID: local.ProtectedIdentity("sess-1:automode:t2") + "/deadbeef", Time: time.Date(2026, 12, 16, 18, 15, 10, 0, time.UTC)},
			},
		}
	}
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:  1,
			StateDir: stateDir,
			Timezone: "UTC",
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix openrouter) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	m := got[0]
	for _, pair := range [][2]reconcile.SourceCode{
		{reconcile.SourceProvider, reconcile.SourceWire},
		{reconcile.SourceWire, reconcile.SourceProvider},
		{reconcile.SourceProvider, reconcile.SourceTracker},
		{reconcile.SourceTracker, reconcile.SourceProvider},
		{reconcile.SourceWire, reconcile.SourceTracker},
		{reconcile.SourceTracker, reconcile.SourceWire},
	} {
		cell := m.Overlap.Cell(pair[0], pair[1])
		if cell.RowTotal != 2 || cell.Matched != 2 || cell.Unmatched != 0 {
			t.Fatalf("Overlap %s->%s = %+v, want RowTotal=2 Matched=2 Unmatched=0", pair[0], pair[1], cell)
		}
	}
	for _, col := range []reconcile.SourceCode{reconcile.SourceProvider, reconcile.SourceTracker, reconcile.SourceWire} {
		cell := m.Overlap.Cell(reconcile.SourceSession, col)
		if cell.RowTotal != 2 || cell.Matched != 2 || cell.Unmatched != 0 {
			t.Fatalf("Overlap S->%s = %+v, want RowTotal=2 Matched=2 Unmatched=0", col, cell)
		}
	}
}

func TestLedgerReconcileMatrixOpenRouterAutoModeSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stateDir := t.TempDir()

	// Create a Pi automode sidecar file under a configured NativeRoots["pi"] root using the real -pi-automode.jsonl suffix.
	piNativeRoot := t.TempDir()
	sessDir := filepath.Join(piNativeRoot, "proj")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	amLine := `{"type":"message","timestamp":"2026-12-16T18:15:10.000Z","message":{"role":"assistant","model":"openrouter/deepseek/deepseek-v4.1-flash-1214:floor","usage":{"input":100,"output":20,"cacheRead":0,"cacheWrite":0,"totalTokens":120}}}`
	amPath := filepath.Join(sessDir, "2026-12-16T18-00-00Z_sess-1-pi-automode.jsonl")
	if err := os.WriteFile(amPath, []byte(amLine+"\n"), 0o600); err != nil {
		t.Fatalf("write automode: %v", err)
	}

	recapLine := `{"phase":"settled","attemptId":"recap-1","sessionId":"sess-1","timestamp":"2026-12-16T18:16:10.000Z","model":"deepseek/deepseek-v4.1-flash-1214","provider":"openrouter","usage":{"input":50,"output":10,"cacheRead":0,"cacheWrite":0,"totalTokens":60}}`
	recapPath := filepath.Join(sessDir, "2026-12-16T18-00-00Z_sess-1.jsonl.recap-usage.jsonl")
	if err := os.WriteFile(recapPath, []byte(recapLine+"\n"), 0o600); err != nil {
		t.Fatalf("write recap: %v", err)
	}

	parsed := extract.PiAutoModeLine(event.FileContext{Harness: event.Pi, Session: "sess-1", Source: event.SourceAutoMode}, []byte(amLine))
	if len(parsed.Responses) != 1 {
		t.Fatalf("PiAutoModeLine responses = %d, want 1", len(parsed.Responses))
	}
	factRespID := parsed.Responses[0].ID

	parsedRecap := extract.PiRecapLine(event.FileContext{Harness: event.Pi, Session: "sess-1", Source: event.SourceRecap}, []byte(recapLine))
	if len(parsedRecap.Responses) != 1 {
		t.Fatalf("PiRecapLine responses = %d, want 1", len(parsedRecap.Responses))
	}
	recapRespID := parsedRecap.Responses[0].ID

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			session_id TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE facts (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			response_id TEXT NOT NULL,
			run_id INTEGER NOT NULL,
			at_ms INTEGER,
			model TEXT NOT NULL DEFAULT '',
			route TEXT NOT NULL DEFAULT '',
			other_provider TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE wire_events (
			event_id TEXT PRIMARY KEY,
			at_ms INTEGER NOT NULL,
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT '',
			matched_fact_id INTEGER
		);
		INSERT INTO runs (id, harness, session_id) VALUES (1, 'pi', 'sess-1');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, model, route, other_provider)
		VALUES
			(1, 'pi', ?, 1, 1797444910000, 'deepseek/deepseek-v4.1-flash-1214', 'global', ''),
			(2, 'pi', ?, 1, 1797444970000, 'deepseek/deepseek-v4.1-flash-1214', 'openrouter', 'openrouter');
		INSERT INTO wire_events (event_id, at_ms, provider, model, request_id, matched_fact_id)
		VALUES
			('ev-2', 1797444910000, 'openrouter', 'deepseek/deepseek-v4.1-flash-1214', 'gen-1797444910-bbb', 1),
			('ev-3', 1797444970000, 'openrouter', 'deepseek/deepseek-v4.1-flash-1214', 'gen-1797444970-ccc', 2);
	`, factRespID, recapRespID)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	genPath := filepath.Join(stateDir, "openrouter_generations.jsonl")
	genData := strings.Join([]string{
		`{"id":"gen-1797444910-bbb","created_at":"2026-12-16T00:00:00Z"}`,
		`{"id":"gen-1797444970-ccc","created_at":"2026-12-16T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(genPath, []byte(genData), 0o600); err != nil {
		t.Fatalf("write generations: %v", err)
	}
	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := strings.Join([]string{
		`{"ts":"2026-12-16T18:15:10Z","provider":"openrouter","request_id":"gen-1797444910-bbb"}`,
		`{"ts":"2026-12-16T18:16:10Z","provider":"openrouter","request_id":"gen-1797444970-ccc"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result { return local.Result{} }
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{
			Version:     1,
			StateDir:    stateDir,
			Timezone:    "UTC",
			NativeRoots: map[string][]string{"pi": {piNativeRoot}},
		}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile",
		"--matrix",
		"--provider", "openrouter",
		"--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix openrouter) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	m := got[0]
	for _, r := range []reconcile.SourceCode{reconcile.SourceProvider, reconcile.SourceSession, reconcile.SourceTracker, reconcile.SourceWire} {
		for _, c := range []reconcile.SourceCode{reconcile.SourceProvider, reconcile.SourceSession, reconcile.SourceTracker, reconcile.SourceWire} {
			if r == c {
				continue
			}
			cell := m.Overlap.Cell(r, c)
			if cell.RowTotal != 2 || cell.Matched != 2 || cell.Unmatched != 0 {
				t.Fatalf("Overlap %s->%s = %+v, want RowTotal=2 Matched=2 Unmatched=0", r, c, cell)
			}
		}
	}
}

func TestCodexWireReadsAtMsAndFallsBackToDB(t *testing.T) {
	t.Run("jsonl at_ms", func(t *testing.T) {
		stateDir := t.TempDir()
		wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
		atMs := time.Date(2026, 4, 10, 14, 0, 0, 0, time.UTC).UnixMilli()
		line := fmt.Sprintf(`{"provider":"openai-codex","at_ms":%d}`+"\n", atMs)
		if err := os.WriteFile(wirePath, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := &matrixSourceLoader{
			ctx:   context.Background(),
			state: stateDir,
		}
		ds := loader.codexWire()
		if !ds.Available || len(ds.Records) != 1 || ds.Records[0].ID != "2026-04-10" {
			t.Fatalf("unexpected codexWire dataset: %+v", ds)
		}
	})

	t.Run("sqlite wire_events fallback", func(t *testing.T) {
		stateDir := t.TempDir()
		dbPath := filepath.Join(stateDir, "ledger.sqlite")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		atMs := time.Date(2026, 4, 11, 9, 30, 0, 0, time.UTC).UnixMilli()
		if _, err := db.Exec(`
			CREATE TABLE wire_events (event_id TEXT PRIMARY KEY, provider TEXT NOT NULL, at_ms INTEGER NOT NULL);
			INSERT INTO wire_events (event_id, provider, at_ms) VALUES ('w1', 'codex', ?);
		`, atMs); err != nil {
			t.Fatal(err)
		}
		loader := &matrixSourceLoader{
			ctx:   context.Background(),
			state: stateDir,
			db:    db,
		}
		ds := loader.codexWire()
		if !ds.Available || len(ds.Records) != 1 || ds.Records[0].ID != "2026-04-11" {
			t.Fatalf("unexpected codexWire fallback dataset: %+v", ds)
		}
	})
}

func TestMatrixSourceLoaderEscapesSQLiteURIAndSurfacesScannerErrors(t *testing.T) {
	t.Run("sqlite URI special chars in StateDir", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state?v=1#frag%20")
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(stateDir, "ledger.sqlite")
		dbURI := (&url.URL{Scheme: "file", Path: dbPath}).String()
		db, err := sql.Open("sqlite", dbURI)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE facts (id INTEGER PRIMARY KEY, response_id TEXT, at_ms INTEGER, harness TEXT, other_provider TEXT, route TEXT, model TEXT);`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		_ = db.Close()

		loader := newMatrixSourceLoader(context.Background(), ledgerEnv{}, config.Profile{StateDir: stateDir}, "")
		defer loader.close()
		if loader.db == nil {
			t.Fatalf("expected ledger.sqlite to open despite URI-special chars in StateDir, got err=%q", loader.dbErr)
		}
	})

	t.Run("agySessionSteps surfaces scanner error on oversize line", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		wsDir := t.TempDir()
		brainDir := filepath.Join(wsDir, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs")
		if err := os.MkdirAll(brainDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Exceeds agySessionSteps 16 MiB scanner token limit.
		oversize := strings.Repeat("x", 17*1024*1024) + "\n"
		if err := os.WriteFile(filepath.Join(brainDir, "transcript.jsonl"), []byte(oversize), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := &matrixSourceLoader{
			ctx:     context.Background(),
			profile: config.Profile{Workspaces: []string{wsDir}},
		}
		ds := loader.agySessionSteps()
		if ds.Available || ds.Unavailable == "" {
			t.Fatalf("expected agySessionSteps to surface scanner error, got %+v", ds)
		}
	})
}

func TestLedgerReconcileMatrixWorkProviders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stateDir := t.TempDir()

	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE runs (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			session_id TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE facts (
			id INTEGER PRIMARY KEY,
			harness TEXT NOT NULL,
			response_id TEXT NOT NULL,
			run_id INTEGER NOT NULL,
			at_ms INTEGER,
			model TEXT NOT NULL DEFAULT '',
			bedrock INTEGER NOT NULL DEFAULT 0,
			route TEXT NOT NULL DEFAULT '',
			other_provider TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE wire_events (
			event_id TEXT PRIMARY KEY,
			at_ms INTEGER NOT NULL,
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO runs (id, harness, session_id) VALUES
			(1, 'claude', 'claude-sess-1'),
			(2, 'claude', 'claude-bedrock-sess-1'),
			(3, 'pi', 'pi-sess-1');
		INSERT INTO facts (id, harness, response_id, run_id, at_ms, model, bedrock, route, other_provider)
		VALUES
			(1, 'claude', 'resp-claude-1', 1, 1797444900000, 'claude-sonnet-4-5', 0, 'anthropic', 'anthropic'),
			(2, 'claude', 'req-bedrock-1', 2, 1797445500000, 'claude-sonnet-4-5-20250929', 1, 'global', ''),
			(3, 'pi', 'resp-copilot-1', 3, 1797446100000, 'gpt-4o', 0, 'github-copilot', 'github-copilot');
	`)
	if err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
	wireData := strings.Join([]string{
		`{"ts":"2026-12-16T18:15:00Z","provider":"anthropic","session_id":"claude-sess-1","request_id":"req-c1"}`,
		`{"ts":"2026-12-16T18:25:00Z","provider":"bedrock","request_id":"req-bedrock-1"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireData), 0o600); err != nil {
		t.Fatalf("write wire-usage: %v", err)
	}

	edgesPath := filepath.Join(stateDir, "quota_edges.jsonl")
	edgesData := strings.Join([]string{
		`{"provider":"claude","plan":"claude-pro","end_time":"2026-12-16T18:15:00Z"}`,
		`{"provider":"github-copilot","plan":"copilot","end_time":"2026-12-16T18:35:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(edgesPath, []byte(edgesData), 0o600); err != nil {
		t.Fatalf("write quota_edges: %v", err)
	}

	env := defaultLedgerEnv()
	env.skipHostAutoModeRoots = true
	env.scanLocal = func(config.Profile, string) local.Result {
		tsClaude := time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)
		tsBedrock := time.Date(2026, 12, 16, 18, 25, 0, 0, time.UTC)
		tsCopilot := time.Date(2026, 12, 16, 18, 35, 0, 0, time.UTC)
		return local.Result{
			Observations: []local.Observation{
				{Agent: "claude", Provider: "anthropic", Session: "claude-sess-1", ID: "resp-claude-1", Time: tsClaude},
				{Agent: "claude", Provider: "bedrock", Session: "claude-bedrock-sess-1", ID: "req-bedrock-1", Time: tsBedrock},
				{Agent: "pi", Provider: "github-copilot", Session: "pi-sess-1", ID: "resp-copilot-1", Time: tsCopilot},
			},
		}
	}
	env.loadProfile = func(string) (config.Profile, error) {
		return config.Profile{Version: 1, StateDir: stateDir, Timezone: "UTC"}, nil
	}

	var stdout, stderr bytes.Buffer
	err = runLedger(context.Background(), env, []string{
		"reconcile", "--matrix", "--provider", "work", "--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runLedger(--matrix --provider work) failed: %v (stderr=%s)", err, stderr.String())
	}

	var got []reconcile.ProviderMatrix
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\nraw=%s", err, stdout.String())
	}
	if len(got) != 3 {
		t.Fatalf("len(matrices) = %d, want 3 (claude, bedrock, github-copilot)", len(got))
	}
	byProv := make(map[string]reconcile.ProviderMatrix, len(got))
	for _, m := range got {
		byProv[m.Provider] = m
	}

	// claude: S, T, W, Q all available and matched on claude-sess-1 / day.
	// Bedrock-routed Claude Code row must not be attributed to claude.
	claudeM := byProv["claude"]
	if st := claudeM.Overlap.Cell(reconcile.SourceSession, reconcile.SourceTracker); st.RowTotal != 1 || st.Matched != 1 {
		t.Fatalf("claude S->T = %+v, want RowTotal=1 Matched=1", st)
	}
	if ts := claudeM.Overlap.Cell(reconcile.SourceTracker, reconcile.SourceSession); ts.RowTotal != 1 || ts.Matched != 1 {
		t.Fatalf("claude T->S = %+v, want RowTotal=1 Matched=1", ts)
	}
	if sw := claudeM.Overlap.Cell(reconcile.SourceSession, reconcile.SourceWire); sw.RowTotal != 1 || sw.Matched != 1 {
		t.Fatalf("claude S->W = %+v, want RowTotal=1 Matched=1", sw)
	}

	// bedrock: S, T, W all available and matched on req-bedrock-1.
	bedrockM := byProv["bedrock"]
	if st := bedrockM.Overlap.Cell(reconcile.SourceSession, reconcile.SourceTracker); st.RowTotal != 1 || st.Matched != 1 {
		t.Fatalf("bedrock S->T = %+v, want RowTotal=1 Matched=1", st)
	}
	if tw := bedrockM.Overlap.Cell(reconcile.SourceTracker, reconcile.SourceWire); tw.RowTotal != 1 || tw.Matched != 1 {
		t.Fatalf("bedrock T->W = %+v, want RowTotal=1 Matched=1", tw)
	}

	// github-copilot: S, T, Q all available and matched on session_day.
	copilotM := byProv["github-copilot"]
	if st := copilotM.Overlap.Cell(reconcile.SourceSession, reconcile.SourceTracker); st.RowTotal != 1 || st.Matched != 1 {
		t.Fatalf("copilot S->T = %+v, want RowTotal=1 Matched=1", st)
	}
	if tq := copilotM.Overlap.Cell(reconcile.SourceTracker, reconcile.SourceQuota); tq.RowTotal != 1 || tq.Matched != 1 {
		t.Fatalf("copilot T->Q = %+v, want RowTotal=1 Matched=1", tq)
	}
}
