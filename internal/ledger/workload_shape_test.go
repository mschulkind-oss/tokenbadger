package ledger

import (
	"context"
	"testing"
	"time"
)

func TestWorkloadShapeFiltersAndCacheWriteSum(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, harness, session_id, agent_id, role, workspace, agent_type) VALUES
			(1, 'claude', 's1', '',   'main',     '/ws/a', NULL),
			(2, 'claude', 's1', 'a1', 'subagent', '/ws/a', 'judge'),
			(3, 'pi',     's2', '',   'main',     '/ws/b', NULL);
		INSERT INTO facts (harness, response_id, run_id, workspace, role, at_ms, model, wire_model,
			input, output, cache_read, cw5m, cw1h, cw_unsplit, priced, catalog_revision) VALUES
			('claude', 'r1', 1, '/ws/a', 'main',     ?, 'claude-sonnet-5-5', 'claude-sonnet-5-5', 100, 20, 1000, 50, 10, 60, 1, 'rev1'),
			('claude', 'r2', 2, '/ws/a', 'subagent', ?, 'claude-opus-5-5',   'claude-opus-5-5',   200, 40, 2000, NULL, NULL, 75, 1, 'rev1'),
			('pi',     'r3', 3, '/ws/b', 'main',     ?, 'openai.gpt-6.1-sol','openai.gpt-6.1-sol',300, 60, 3000, 0, 0, 999, 1, 'rev1');
	`, t1.UnixMilli(), t2.UnixMilli(), t2.UnixMilli())
	if err != nil {
		t.Fatalf("seed facts: %v", err)
	}

	// Unfiltered: r1 cw=50+10 (cw_unsplit=60 NOT double-counted), r2 cw=75 (unsplit only), r3 cw=0 (cw5m/cw1h non-null).
	all, err := r.WorkloadShape(ctx, WorkloadShapeQuery{})
	if err != nil {
		t.Fatalf("WorkloadShape all: %v", err)
	}
	if all.Input != 600 || all.Output != 120 || all.CacheRead != 6000 || all.CacheWrite != 135 || all.MatchedFacts != 3 {
		t.Fatalf("all = %+v, want in=600 out=120 cr=6000 cw=135 n=3", all)
	}

	// Filter by runs.agent_type ("judge")
	judge, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Role: "judge"})
	if err != nil {
		t.Fatalf("WorkloadShape role=judge: %v", err)
	}
	if judge.Input != 200 || judge.CacheWrite != 75 || judge.MatchedFacts != 1 {
		t.Fatalf("judge = %+v, want in=200 cw=75 n=1", judge)
	}

	// Filter by structural role + workspace + time window
	since := t2
	sliced, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Since: &since, Role: "main", Harness: "pi", Workspace: "/ws/b", Model: "openai.gpt-6.1-sol"})
	if err != nil {
		t.Fatalf("WorkloadShape sliced: %v", err)
	}
	if sliced.Input != 300 || sliced.Output != 60 || sliced.CacheRead != 3000 || sliced.CacheWrite != 0 || sliced.MatchedFacts != 1 {
		t.Fatalf("sliced = %+v, want in=300 out=60 cr=3000 cw=0 n=1", sliced)
	}

	// Empty slice returns zero counts, no error
	empty, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Role: "nonexistent"})
	if err != nil {
		t.Fatalf("WorkloadShape empty: %v", err)
	}
	if empty.MatchedFacts != 0 || empty.Input != 0 || empty.Output != 0 || empty.CacheRead != 0 || empty.CacheWrite != 0 {
		t.Fatalf("empty = %+v, want all zeros", empty)
	}
}

func TestWorkloadShapeUntilAndUndated(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, harness, session_id, agent_id, role, workspace, agent_type) VALUES
			(1, 'claude', 's1', '', 'main', '/ws/a', NULL);
		INSERT INTO facts (harness, response_id, run_id, workspace, role, at_ms, model, wire_model,
			input, output, cache_read, cw5m, cw1h, cw_unsplit, priced, catalog_revision) VALUES
			('claude', 'r1', 1, '/ws/a', 'main', ?,    'm1', 'm1', 100, 10, 0, NULL, NULL, NULL, 1, 'rev1'),
			('claude', 'r2', 1, '/ws/a', 'main', ?,    'm1', 'm1', 200, 20, 0, NULL, NULL, NULL, 1, 'rev1'),
			('claude', 'r3', 1, '/ws/a', 'main', NULL, 'm1', 'm1', 400, 40, 0, NULL, NULL, NULL, 1, 'rev1');
	`, t1.UnixMilli(), t2.UnixMilli())
	if err != nil {
		t.Fatalf("seed facts: %v", err)
	}

	// Both bounds nil: undated facts are included.
	all, err := r.WorkloadShape(ctx, WorkloadShapeQuery{})
	if err != nil {
		t.Fatalf("WorkloadShape all: %v", err)
	}
	if all.Input != 700 || all.MatchedFacts != 3 {
		t.Fatalf("all = %+v, want in=700 n=3", all)
	}

	// Until is half-open [Since, Until): t2 is excluded, and undated (at_ms IS NULL) is excluded.
	until := t2
	beforeT2, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Until: &until})
	if err != nil {
		t.Fatalf("WorkloadShape until: %v", err)
	}
	if beforeT2.Input != 100 || beforeT2.MatchedFacts != 1 {
		t.Fatalf("beforeT2 = %+v, want in=100 n=1", beforeT2)
	}

	// Since only: undated is also excluded.
	since := t1
	fromT1, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Since: &since})
	if err != nil {
		t.Fatalf("WorkloadShape since: %v", err)
	}
	if fromT1.Input != 300 || fromT1.MatchedFacts != 2 {
		t.Fatalf("fromT1 = %+v, want in=300 n=2", fromT1)
	}
}
