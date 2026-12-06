package spend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func replacementUsageSnapshot(t testing.TB, e *Engine) []string {
	t.Helper()
	var rows []string
	if err := e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		rows = append(rows, encode(r))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

func publishedSelectedAccountingSnapshot(t testing.TB, e *Engine) []string {
	t.Helper()
	return accountingRowsSnapshot(t, e, "SELECT json_array(id,event,price,billing,stamp,project,agent,model,contribution) FROM published_usage ORDER BY id")
}

func publishedIndependentAccountingSnapshot(t testing.TB, e *Engine) []string {
	t.Helper()
	return accountingRowsSnapshot(t, e, "SELECT json_array(path,offset,observation_id,operation_id,session,agent,source,phase,role,complete_usage,stamp,event) FROM published_independent ORDER BY path,offset")
}

func accountingRowsSnapshot(t testing.TB, e *Engine, query string) []string {
	t.Helper()
	rows, err := e.db.QueryContext(testContext, query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var snapshot []string
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		snapshot = append(snapshot, raw)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func assertFullSelectedAccountingBaseline(t testing.TB, e *Engine) {
	t.Helper()
	var modelRaw, input, output, priceRaw, billingRaw, contributionRaw string
	err := e.db.QueryRowContext(testContext, `SELECT model,COALESCE(CAST(json_extract(event,'$.tokens.input') AS TEXT),''),COALESCE(CAST(json_extract(event,'$.tokens.output') AS TEXT),''),price,COALESCE(billing,''),COALESCE(contribution,'') FROM published_usage ORDER BY id LIMIT 1`).Scan(&modelRaw, &input, &output, &priceRaw, &billingRaw, &contributionRaw)
	if err != nil {
		t.Fatal(err)
	}
	var model string
	if err = decode(modelRaw, &model); err != nil {
		t.Fatal(err)
	}
	var price Price
	if err = decode(priceRaw, &price); err != nil {
		t.Fatal(err)
	}
	var billing BillingMetadata
	if err = decode(billingRaw, &billing); err != nil {
		t.Fatal(err)
	}
	selectedProvider, _ := price.Selection["provider"].(string)
	if model != "global.anthropic.claude-opus-5-5" || billing.Provider == nil || *billing.Provider != "amazon-bedrock" || selectedProvider != "amazon-bedrock" || input != "2" || output != "1" || price.Status != "priced" || price.KnownCostUSD != "0.000028" || billing.Status != "resolved" || contributionRaw == "" {
		t.Fatalf("selected baseline lacks full model/provider/usage/price/billing/contribution: model=%q billing=%+v tokens=%s/%s price=%+v contribution=%q", model, billing, input, output, price, contributionRaw)
	}
	var independent int
	if err = e.db.QueryRowContext(testContext, `SELECT count(*) FROM published_independent WHERE role='independent-operation' AND json_extract(event,'$.provider')='amazon-bedrock' AND json_extract(event,'$.model')='global.openai.gpt-6.1-sol' AND json_extract(event,'$.tokens.input')=2 AND json_extract(event,'$.tokens.output')=11`).Scan(&independent); err != nil {
		t.Fatal(err)
	}
	if independent != 1 {
		t.Fatalf("independent provider/model/usage baseline rows=%d, want one", independent)
	}
}

func seedIndependentPublishedEvidence(t testing.TB, e *Engine, repo string) {
	t.Helper()
	path := filepath.Join(repo, "synthetic-independent.jsonl")
	if _, err := e.db.ExecContext(testContext, "INSERT INTO claude_metadata_sources(path,state) VALUES(?,?)", path, encode(source{Path: path, Agent: "claude-metadata"})); err != nil {
		t.Fatal(err)
	}
	input, output := int64(2), int64(11)
	ev := Event{
		Agent: "claude", Kind: "model.complete", SessionID: ptr("frozen-independent-session"), EventID: "frozen-independent-observation",
		Provider: ptr("amazon-bedrock"), Model: ptr("global.openai.gpt-6.1-sol"), Timestamp: ptr("2026-10-08T12:00:01Z"),
		RawUsage: map[string]any{"input": input, "output": output}, Tokens: Tokens{Input: &input, Output: &output},
		AccountingEvidence: map[string]any{"phase": "result", "complete_usage": true, "fixture": "published-mask"},
	}
	if _, err := e.db.ExecContext(testContext, `INSERT INTO independent_observations(path,offset,observation_id,operation_id,session,agent,source,phase,role,complete_usage,stamp,event) VALUES(?,0,?,?,?,?,?,?,?,?,?,?)`, path, "frozen-independent-observation", "frozen-independent-operation", "frozen-independent-session", "claude", "model.complete", "result", "independent-operation", 1, 1791460801000000, encode(ev)); err != nil {
		t.Fatal(err)
	}
}

func persistedSourceCursors(t testing.TB, e *Engine) map[string]int64 {
	t.Helper()
	rows, err := e.db.QueryContext(testContext, "SELECT path,state FROM sources UNION ALL SELECT path,state FROM claude_metadata_sources ORDER BY path")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cursors := map[string]int64{}
	for rows.Next() {
		var path, raw string
		var src source
		if err = rows.Scan(&path, &raw); err != nil {
			t.Fatal(err)
		}
		if err = decode(raw, &src); err != nil {
			t.Fatal(err)
		}
		cursors[path] = src.Cursor
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cursors
}

func seedEmptyReconcilePairs(t testing.TB, e *Engine, src source, count int) {
	t.Helper()
	if _, err := e.db.ExecContext(testContext, "DELETE FROM replacement_pairs"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		state := pairReduction{CursorOffset: -1}
		if _, err := e.db.ExecContext(testContext, "INSERT INTO replacement_pairs(session,request,state,done) VALUES(?,?,?,0)", "orphan-session", fmt.Sprintf("orphan-request-%03d", i), encode(state)); err != nil {
			t.Fatal(err)
		}
	}
	job := replacementJob{Source: src, Old: src, Metadata: true, ReconcileOnly: true, Phase: "pairs", CursorOffset: -1}
	if _, err := e.db.ExecContext(testContext, "INSERT OR REPLACE INTO replacement_job(id,state) VALUES(1,?)", encode(job)); err != nil {
		t.Fatal(err)
	}
}

func pairScanFixture(t *testing.T, pairCount int) (*Engine, SourceConfig, string, source, []string, string) {
	t.Helper()
	e, cfg, repo, db := testEngine(t, 1)
	transcript := filepath.Join(repo, ".yolo/home/claude/projects/coalesce.jsonl")
	writeRows(t, transcript, joinedClaude("response-one", "request-one", 1))
	metadata := metadataPath(repo)
	writeRows(t, metadata, metadataFixture("claude-session", "request-one", "CLAUDE_CODE_USE_BEDROCK", 1))
	focusedFinish(t, e, cfg, AdvanceOptions{})
	var sourceRaw string
	if err := e.db.QueryRowContext(testContext, "SELECT state FROM claude_metadata_sources WHERE path=?", metadata).Scan(&sourceRaw); err != nil {
		t.Fatal(err)
	}
	var src source
	if err := decode(sourceRaw, &src); err != nil {
		t.Fatal(err)
	}
	before := replacementUsageSnapshot(t, e)
	seedEmptyReconcilePairs(t, e, src, pairCount)
	return e, cfg, db, src, before, transcript
}

type pairScanSQLSpy struct {
	sqlRunner
	pairSelects, candidateSelects, probes      int
	metadataQueries, legacyWrites, groupWrites int
	finalizeSelects, doneWrites                int
	groupFinalizeWrites                        int
	groupFinalizationActive                    bool
	cancelAfterGroupWrite                      context.CancelFunc
	cancelAfterDoneWrite                       context.CancelFunc
}

func (s *pairScanSQLSpy) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q := strings.ToLower(query)
	switch {
	case strings.Contains(q, "select session,request,state from replacement_pairs"):
		s.pairSelects++
	case strings.Contains(q, "select p.session,p.request,p.state"):
		s.finalizeSelects++
		s.groupFinalizationActive = true
	case strings.Contains(q, "with next_pair as"):
		s.candidateSelects++
	case strings.Contains(q, "select 1 from claude_metadata_records where session_id"):
		s.probes++
	}
	return s.sqlRunner.QueryRowContext(ctx, query, args...)
}

func (s *pairScanSQLSpy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(strings.ToLower(query), "select r.path,r.offset,r.fact") {
		s.metadataQueries++
	}
	return s.sqlRunner.QueryContext(ctx, query, args...)
}

func (s *pairScanSQLSpy) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	q := strings.ToLower(query)
	result, err := s.sqlRunner.ExecContext(ctx, query, args...)
	if err != nil {
		return result, err
	}
	if strings.Contains(q, "update replacement_pairs set state=json_set") {
		s.groupWrites++
		if s.cancelAfterGroupWrite != nil {
			s.cancelAfterGroupWrite()
		}
	} else if strings.Contains(q, "update replacement_pairs set done=1") {
		s.doneWrites++
		if s.groupFinalizationActive {
			s.groupFinalizeWrites++
			if s.cancelAfterDoneWrite != nil {
				s.cancelAfterDoneWrite()
			}
		}
	} else if strings.Contains(q, "update replacement_pairs set state=?") {
		s.legacyWrites++
	}
	return result, nil
}

func runPairStepWithSpy(ctx context.Context, e *Engine, opts AdvanceOptions, cancel context.CancelFunc) (*pairScanSQLSpy, error) {
	old, err := loadSources(ctx, e.db)
	if err != nil {
		return nil, err
	}
	var spy *pairScanSQLSpy
	err = e.transaction(ctx, func(tx sqlRunner) error {
		j, exists, err := loadReplacement(ctx, tx)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("replacement job missing")
		}
		spy = &pairScanSQLSpy{sqlRunner: tx, cancelAfterGroupWrite: cancel, cancelAfterDoneWrite: cancel}
		return e.replacementStep(ctx, spy, &j, discovery{}, old, opts, &ScanStats{})
	})
	return spy, err
}

func TestReconcileScannedEmptyPairsCoalesceUnderDefaultAdvance(t *testing.T) {
	for _, pairCount := range []int{155, 438} {
		t.Run(fmt.Sprintf("pairs-%d", pairCount), func(t *testing.T) {
			e, cfg, _, src, _, _ := pairScanFixture(t, pairCount)
			defer e.Close()
			repo := cfg.WorkspaceRoots[0]
			focusedFinish(t, e, cfg, AdvanceOptions{})
			seedIndependentPublishedEvidence(t, e, repo)
			seedEmptyReconcilePairs(t, e, src, pairCount)
			if _, err := e.db.ExecContext(testContext, "UPDATE replacement_publication SET active=1 WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			var frozenID string
			if err := e.db.QueryRowContext(testContext, "SELECT id FROM selected_requests ORDER BY id LIMIT 1").Scan(&frozenID); err != nil {
				t.Fatal(err)
			}
			if err := freezeRequest(testContext, e.db, frozenID); err != nil {
				t.Fatal(err)
			}
			assertFullSelectedAccountingBaseline(t, e)
			before := replacementUsageSnapshot(t, e)
			beforeSelected := publishedSelectedAccountingSnapshot(t, e)
			beforeIndependent := publishedIndependentAccountingSnapshot(t, e)
			if len(before) < 2 || len(beforeSelected) == 0 || len(beforeIndependent) == 0 {
				t.Fatalf("active-mask fixture lacks full selected and independent evidence: usage=%d selected=%d independent=%d", len(before), len(beforeSelected), len(beforeIndependent))
			}
			if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1, Scanned: true})); err != nil {
				t.Fatal(err)
			}
			beforeCursors := persistedSourceCursors(t, e)
			discoveries := 0
			state, err := e.Advance(testContext, cfg, AdvanceOptions{OnTrace: func(ev TraceEvent) {
				if ev.Event == "phase.started" && ev.Phase == "discovery" {
					discoveries++
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			var finalized int
			if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE done=1").Scan(&finalized); err != nil {
				t.Fatal(err)
			}
			if finalized != pairCount {
				t.Fatalf("one default Advance finalized %d scanned empty pairs; want all %d (state=%+v)", finalized, pairCount, state)
			}
			if discoveries != 1 {
				t.Fatalf("discovery phases=%d, want one fresh discovery", discoveries)
			}
			if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, before) || !reflect.DeepEqual(publishedSelectedAccountingSnapshot(t, e), beforeSelected) || !reflect.DeepEqual(publishedIndependentAccountingSnapshot(t, e), beforeIndependent) {
				t.Fatal("scanned empty-pair finalization changed active-mask accounting")
			}
			if got := persistedSourceCursors(t, e); !reflect.DeepEqual(got, beforeCursors) {
				t.Fatal("scanned empty-pair finalization changed producer or metadata cursors")
			}
			focusedFinish(t, e, cfg, AdvanceOptions{})
			if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, before) || !reflect.DeepEqual(publishedSelectedAccountingSnapshot(t, e), beforeSelected) || !reflect.DeepEqual(publishedIndependentAccountingSnapshot(t, e), beforeIndependent) {
				t.Fatal("completed empty-pair reconciliation changed full published accounting")
			}
		})
	}
}

func TestReconcileScannedFinalizationProgressesPastDonePrefix(t *testing.T) {
	e, cfg, _, _, _, _ := pairScanFixture(t, 5)
	defer e.Close()
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=1 WHERE session=? AND request<=?", encode(pairReduction{CursorOffset: -1, Scanned: true}), "orphan-session", "orphan-request-001"); err != nil {
		t.Fatal(err)
	}
	discoveries := 0
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{OnTrace: func(ev TraceEvent) {
		if ev.Event == "phase.started" && ev.Phase == "discovery" {
			discoveries++
		}
	}}); err != nil {
		t.Fatal(err)
	}
	var done int
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE done=1").Scan(&done); err != nil {
		t.Fatal(err)
	}
	if done != 5 || discoveries != 1 {
		t.Fatalf("done pairs=%d discoveries=%d; want 5 pairs in one discovery", done, discoveries)
	}
}

func TestReconcileScannedPairFinalizationReservesLinesAndBytes(t *testing.T) {
	e, _, _, _, _, _ := pairScanFixture(t, 3)
	defer e.Close()
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1, Scanned: true})); err != nil {
		t.Fatal(err)
	}
	tx, err := e.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, firstWork, err := reduceReplacementPairs(testContext, tx, 1000)
	if rollbackErr := tx.Rollback(); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !firstWork.EmptyFinalization {
		t.Fatal("fixture did not exercise an empty scanned-pair finalization")
	}
	for _, tc := range []struct {
		name      string
		lines     int
		bytes     int64
		wantGroup bool
	}{
		{name: "below-line-reservation", lines: int(firstWork.lineUnits() + replacementPairFinalizeReserveLines - 1), bytes: firstWork.Bytes + replacementPairFinalizeReserveBytes},
		{name: "below-byte-reservation", lines: int(firstWork.lineUnits() + replacementPairFinalizeReserveLines), bytes: firstWork.Bytes + replacementPairFinalizeReserveBytes - 1},
		{name: "exact-reservations", lines: int(firstWork.lineUnits() + replacementPairFinalizeReserveLines), bytes: firstWork.Bytes + replacementPairFinalizeReserveBytes, wantGroup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET done=0"); err != nil {
				t.Fatal(err)
			}
			spy, err := runPairStepWithSpy(testContext, e, AdvanceOptions{MaxLines: tc.lines, MaxBytes: tc.bytes}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantGroup {
				if spy.finalizeSelects != 1 || spy.groupFinalizeWrites != 1 {
					t.Fatalf("exact reservation did not execute one grouped empty-pair completion: %+v", spy)
				}
			} else if spy.finalizeSelects != 0 || spy.groupFinalizeWrites != 0 {
				t.Fatalf("below-reservation work executed grouped SQL: %+v", spy)
			}
		})
	}
}

func TestReconcileScannedPairWithRequestsStaysOnSingletonPricingPath(t *testing.T) {
	e, _, _, _, _, _ := pairScanFixture(t, 1)
	defer e.Close()
	state := encode(pairReduction{CursorOffset: -1, Scanned: true})
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET session='claude-session',request='request-one',state=?,done=0", state); err != nil {
		t.Fatal(err)
	}
	spy, err := runPairStepWithSpy(testContext, e, AdvanceOptions{MaxLines: 100, MaxBytes: 8 << 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	var done int
	if err = e.db.QueryRowContext(testContext, "SELECT done,state FROM replacement_pairs WHERE session='claude-session' AND request='request-one'").Scan(&done, &raw); err != nil {
		t.Fatal(err)
	}
	var saved pairReduction
	if err = decode(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if spy.finalizeSelects != 0 || spy.groupFinalizeWrites != 0 || done != 0 || saved.PriceRequest == "" {
		t.Fatalf("request pricing escaped its singleton step: spy=%+v done=%d state=%+v", spy, done, saved)
	}
}

func TestReconcileLargeScannedPairUsesSingletonFallback(t *testing.T) {
	e, _, _, _, _, _ := pairScanFixture(t, 1)
	defer e.Close()
	state := pairReduction{CursorOffset: -1, Scanned: true, Semantic: strings.Repeat("x", int(replacementPairFinalizeReserveBytes/8)+1)}
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(state)); err != nil {
		t.Fatal(err)
	}
	spy, err := runPairStepWithSpy(testContext, e, AdvanceOptions{MaxLines: 100, MaxBytes: 8 << 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var done int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE done=1").Scan(&done); err != nil {
		t.Fatal(err)
	}
	if spy.finalizeSelects != 1 || spy.groupFinalizeWrites != 0 || done != 1 {
		t.Fatalf("oversized state did not use the singleton finalizer: spy=%+v done=%d", spy, done)
	}
}

func TestReconcileScannedPairFinalizationCancellationRollsBackAndReopens(t *testing.T) {
	e, cfg, db, _, before, _ := pairScanFixture(t, 155)
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1, Scanned: true})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(testContext)
	spy, err := runPairStepWithSpy(ctx, e, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20}, cancel)
	cancel()
	if !errors.Is(err, context.Canceled) || spy == nil || spy.groupFinalizeWrites != 1 {
		_ = e.Close()
		t.Fatalf("grouped finalization cancellation: spy=%+v err=%v", spy, err)
	}
	var done int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE done=1").Scan(&done); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	if done != 0 {
		_ = e.Close()
		t.Fatalf("canceled transaction committed %d pair completions", done)
	}
	_ = e.Close()
	reopened, err := Open(testContext, db, Options{1})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	focusedFinish(t, reopened, cfg, AdvanceOptions{})
	if got := replacementUsageSnapshot(t, reopened); !reflect.DeepEqual(got, before) {
		t.Fatal("reopened reconciliation changed the published usage view")
	}
}

func TestScannedEmptyPairGroupCancellationUnderFrozenMaskReopensAndUnmasks(t *testing.T) {
	e, cfg, db, src, _, _ := pairScanFixture(t, 5)
	repo := cfg.WorkspaceRoots[0]
	focusedFinish(t, e, cfg, AdvanceOptions{})
	seedIndependentPublishedEvidence(t, e, repo)
	seedEmptyReconcilePairs(t, e, src, 5)
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_publication SET active=1 WHERE id=1"); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	var frozenID string
	if err := e.db.QueryRowContext(testContext, "SELECT id FROM selected_requests ORDER BY id LIMIT 1").Scan(&frozenID); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	if err := freezeRequest(testContext, e.db, frozenID); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	assertFullSelectedAccountingBaseline(t, e)
	beforeUsage := replacementUsageSnapshot(t, e)
	beforeSelected := publishedSelectedAccountingSnapshot(t, e)
	beforeIndependent := publishedIndependentAccountingSnapshot(t, e)
	if len(beforeUsage) < 2 || len(beforeSelected) == 0 || len(beforeIndependent) == 0 {
		_ = e.Close()
		t.Fatalf("active-mask fixture lacks complete selected/independent facts: usage=%d selected=%d independent=%d", len(beforeUsage), len(beforeSelected), len(beforeIndependent))
	}
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1, Scanned: true})); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(testContext)
	spy, err := runPairStepWithSpy(ctx, e, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20}, cancel)
	cancel()
	if !errors.Is(err, context.Canceled) || spy == nil || spy.groupFinalizeWrites != 1 {
		_ = e.Close()
		t.Fatalf("frozen-mask grouped cancellation: spy=%+v err=%v", spy, err)
	}
	var done, active int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE done=1").Scan(&done); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	if err = e.db.QueryRowContext(testContext, "SELECT active FROM replacement_publication WHERE id=1").Scan(&active); err != nil {
		_ = e.Close()
		t.Fatal(err)
	}
	if done != 0 || active != 1 {
		_ = e.Close()
		t.Fatalf("canceled mask state done=%d active=%d, want 0/1", done, active)
	}
	if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, beforeUsage) || !reflect.DeepEqual(publishedSelectedAccountingSnapshot(t, e), beforeSelected) || !reflect.DeepEqual(publishedIndependentAccountingSnapshot(t, e), beforeIndependent) {
		_ = e.Close()
		t.Fatal("canceled grouped work changed full active-mask accounting")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(testContext, db, Options{1})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	focusedFinish(t, reopened, cfg, AdvanceOptions{})
	if err = reopened.db.QueryRowContext(testContext, "SELECT active FROM replacement_publication WHERE id=1").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 0 {
		t.Fatalf("publication mask remains active after completion: %d", active)
	}
	if got := replacementUsageSnapshot(t, reopened); !reflect.DeepEqual(got, beforeUsage) || !reflect.DeepEqual(publishedSelectedAccountingSnapshot(t, reopened), beforeSelected) || !reflect.DeepEqual(publishedIndependentAccountingSnapshot(t, reopened), beforeIndependent) {
		t.Fatal("reopened completion/unmask changed full selected or independent accounting")
	}
}

func TestReconcilePairScanReservesEverySQLAndByteWorkUnit(t *testing.T) {
	e, _, _, _, _, _ := pairScanFixture(t, 3)
	defer e.Close()
	reset := func() {
		initial := encode(pairReduction{CursorOffset: -1})
		if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", initial); err != nil {
			t.Fatal(err)
		}
	}
	assertNoGroupedSQL := func(budget int) {
		t.Helper()
		reset()
		spy, err := runPairStepWithSpy(testContext, e, AdvanceOptions{MaxLines: budget, MaxBytes: 8 << 20}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if spy.pairSelects != 1 || spy.metadataQueries != 1 || spy.legacyWrites != 1 || spy.candidateSelects != 0 || spy.probes != 0 || spy.groupWrites != 0 {
			t.Fatalf("budget %d ran unexpected grouped SQL: %+v", budget, spy)
		}
	}
	for _, budget := range []int{4, 7, 5} { // below singleton, insufficient reservation, exhausted exactly
		assertNoGroupedSQL(budget)
	}

	keyBytes := int64(len("orphan-session") + len("orphan-request-000"))
	initial := pairReduction{CursorOffset: -1}
	raw := encode(initial)
	initial.Scanned = true
	firstBytes := int64(len(raw) + len(encode(initial)) + 3*int(keyBytes) + 16)
	if firstBytes != int64(len(raw)+len("orphan-session")+len("orphan-request-000")+len("orphan-session")+len("orphan-request-000")+16+len(encode(initial))+len("orphan-session")+len("orphan-request-000")) {
		t.Fatal("test byte estimate disagrees with pair reducer accounting")
	}
	for _, tc := range []struct {
		name        string
		budget      int64
		wantGrouped bool
	}{
		{name: "below-reservation", budget: firstBytes + replacementPairScanReserveBytes - 1},
		{name: "exact-reservation", budget: firstBytes + replacementPairScanReserveBytes, wantGrouped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reset()
			spy, err := runPairStepWithSpy(testContext, e, AdvanceOptions{MaxLines: 10, MaxBytes: tc.budget}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantGrouped {
				if spy.candidateSelects != 1 || spy.probes != 1 || spy.groupWrites != 1 {
					t.Fatalf("exact byte reservation did not charge one complete grouped transition: %+v", spy)
				}
			} else if spy.candidateSelects != 0 || spy.probes != 0 || spy.groupWrites != 0 {
				t.Fatalf("below byte reservation executed uncharged pair SQL: %+v", spy)
			}
		})
	}
}

func TestReconcilePairScanCancellationRollsBackAndReopens(t *testing.T) {
	e, cfg, db, _, before, _ := pairScanFixture(t, 3)
	ctx, cancel := context.WithCancel(testContext)
	spy, err := runPairStepWithSpy(ctx, e, AdvanceOptions{MaxLines: 100, MaxBytes: 8 << 20}, cancel)
	if !errors.Is(err, context.Canceled) || spy == nil || spy.groupWrites != 1 {
		t.Fatalf("group cancellation: spy=%+v err=%v", spy, err)
	}
	var scanned int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE json_extract(state,'$.Scanned')=1").Scan(&scanned); err != nil {
		t.Fatal(err)
	}
	if scanned != 0 {
		t.Fatalf("canceled transaction committed %d pair scans", scanned)
	}
	_ = e.Close()
	reopened, err := Open(testContext, db, Options{1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	focusedFinish(t, reopened, cfg, AdvanceOptions{MaxLines: 100, MaxBytes: 8 << 20})
	if got := replacementUsageSnapshot(t, reopened); !reflect.DeepEqual(got, before) {
		t.Fatal("reopened reconciliation changed the published usage view")
	}
}

func TestReconcilePairScanNonemptyWorkUsesExistingSingleStep(t *testing.T) {
	e, _, _, src, before, _ := pairScanFixture(t, 1)
	defer e.Close()
	state := pairReduction{CursorOffset: -1}
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET session='claude-session',request='request-one',state=?", encode(state)); err != nil {
		t.Fatal(err)
	}
	spy, err := runPairStepWithSpy(testContext, e, AdvanceOptions{MaxLines: 100, MaxBytes: 8 << 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if spy.metadataQueries != 1 || spy.legacyWrites != 1 || spy.candidateSelects != 0 || spy.probes != 0 || spy.groupWrites != 0 {
		t.Fatalf("non-empty pair did not stay on its existing single-step path: %+v", spy)
	}
	var pairState string
	if err = e.db.QueryRowContext(testContext, "SELECT state FROM replacement_pairs WHERE session='claude-session' AND request='request-one'").Scan(&pairState); err != nil {
		t.Fatal(err)
	}
	var actual pairReduction
	if err = decode(pairState, &actual); err != nil || actual.Count != 1 || actual.Scanned {
		t.Fatalf("non-empty fallback state=%+v err=%v source=%+v", actual, err, src)
	}
	if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, before) {
		t.Fatal("single-step non-empty fallback changed published usage")
	}
}

func TestReconcilePairScanLeavesProducerAppendForFreshAdvance(t *testing.T) {
	e, cfg, _, _, before, transcript := pairScanFixture(t, 3)
	defer e.Close()
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 8 << 20}); err != nil {
		t.Fatal(err)
	}
	_, active, err := loadReplacement(testContext, e.db)
	if err != nil || !active {
		t.Fatalf("grouped scan crossed its publication boundary: active=%v err=%v", active, err)
	}
	var initialRaw string
	if err = e.db.QueryRowContext(testContext, "SELECT state FROM sources WHERE path=?", transcript).Scan(&initialRaw); err != nil {
		t.Fatal(err)
	}
	var initial source
	if err = decode(initialRaw, &initial); err != nil {
		t.Fatal(err)
	}
	appendRow(t, transcript, joinedClaude("response-live-append", "request-live-append", 2))
	if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, before) {
		t.Fatal("live append changed published usage before fresh discovery")
	}
	for i := 0; i < 1000; i++ {
		if _, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 8 << 20}); err != nil {
			t.Fatal(err)
		}
		_, active, err = loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if !active {
			break
		}
		if i == 999 {
			t.Fatal("reconciliation did not finish after live append")
		}
	}
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 8 << 20})
	if focusedCount(t, e, UsageQuery{}, "selected-response") != 2 {
		t.Fatal("fresh Advance did not ingest the appended producer row")
	}
	var finalRaw string
	if err = e.db.QueryRowContext(testContext, "SELECT state FROM sources WHERE path=?", transcript).Scan(&finalRaw); err != nil {
		t.Fatal(err)
	}
	var final source
	if err = decode(finalRaw, &final); err != nil || final.Cursor <= initial.Cursor {
		t.Fatalf("cursor did not advance after fresh discovery: initial=%d final=%d err=%v", initial.Cursor, final.Cursor, err)
	}
}

func TestReconcilePairScanHonorsScopeRemovalAfterGroup(t *testing.T) {
	e, cfg, _, _, _, _ := pairScanFixture(t, 3)
	defer e.Close()
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 8 << 20}); err != nil {
		t.Fatal(err)
	}
	if _, active, err := loadReplacement(testContext, e.db); err != nil || !active {
		t.Fatalf("grouped scan crossed its publication boundary: active=%v err=%v", active, err)
	}
	newRoot := filepath.Join(t.TempDir(), "new-workspace")
	if err := os.MkdirAll(filepath.Join(newRoot, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg.WorkspaceRoots = []string{newRoot}
	discoveries := 0
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 8 << 20, OnTrace: func(ev TraceEvent) {
		if ev.Event == "phase.started" && ev.Phase == "discovery" {
			discoveries++
		}
	}}); err != nil {
		t.Fatal(err)
	}
	if discoveries != 1 {
		t.Fatalf("scope-change Advance discoveries=%d, want fresh entry discovery", discoveries)
	}
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 1000, MaxBytes: 8 << 20})
	if focusedCount(t, e, UsageQuery{WorkspaceRoots: []string{newRoot}}, "selected-response") != 0 {
		t.Fatal("removed-workspace reconciliation leaked usage into the replacement scope")
	}
}

func TestReconcilePairScanCoalescesOwnedWorkUnderOneDiscovery(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	defer e.Close()
	const pairCount, requestCount = 155, 199
	transcript := filepath.Join(repo, ".yolo/home/claude/projects/coalesce.jsonl")
	transcriptRows := make([]map[string]any, 0, requestCount)
	for i := 0; i < requestCount; i++ {
		request := fmt.Sprintf("request-%03d", i)
		transcriptRows = append(transcriptRows, joinedClaude(fmt.Sprintf("response-%03d", i), request, i+1))
	}
	writeRows(t, transcript, transcriptRows...)
	metadata := metadataPath(repo)
	metadataRows := make([]map[string]any, 0, pairCount)
	for i := 0; i < pairCount; i++ {
		metadataRows = append(metadataRows, metadataFixture("claude-session", fmt.Sprintf("request-%03d", i), "", i+1))
	}
	writeRows(t, metadata, metadataRows...)
	focusedFinish(t, e, cfg, AdvanceOptions{})
	before := replacementUsageSnapshot(t, e)
	var requests int
	if err := e.db.QueryRowContext(testContext, "SELECT count(DISTINCT request) FROM claude_request_keys").Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if requests != requestCount {
		t.Fatalf("fixture requests=%d, want %d", requests, requestCount)
	}
	var sourceRaw string
	if err := e.db.QueryRowContext(testContext, "SELECT state FROM claude_metadata_sources WHERE path=?", metadata).Scan(&sourceRaw); err != nil {
		t.Fatal(err)
	}
	var src source
	if err := decode(sourceRaw, &src); err != nil {
		t.Fatal(err)
	}
	type metadataRow struct {
		path, writer, fact string
		offset, sequence   int64
		session, request   sql.NullString
	}
	metadataRowsSaved := []metadataRow{}
	rows, err := e.db.QueryContext(testContext, "SELECT path,offset,writer_id,sequence,session_id,request_id,fact FROM claude_metadata_records ORDER BY path,offset")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var row metadataRow
		if err = rows.Scan(&row.path, &row.offset, &row.writer, &row.sequence, &row.session, &row.request, &row.fact); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		metadataRowsSaved = append(metadataRowsSaved, row)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	if len(metadataRowsSaved) != pairCount {
		t.Fatalf("metadata fixture records=%d, want %d", len(metadataRowsSaved), pairCount)
	}
	if _, err = e.db.ExecContext(testContext, "UPDATE replacement_publication SET active=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	requestRows, err := e.db.QueryContext(testContext, "SELECT DISTINCT request FROM claude_request_keys ORDER BY request")
	if err != nil {
		t.Fatal(err)
	}
	var frozenRequests []string
	for requestRows.Next() {
		var id string
		if err = requestRows.Scan(&id); err != nil {
			requestRows.Close()
			t.Fatal(err)
		}
		frozenRequests = append(frozenRequests, id)
	}
	if err = requestRows.Err(); err != nil {
		requestRows.Close()
		t.Fatal(err)
	}
	requestRows.Close()
	for _, id := range frozenRequests {
		if err = freezeRequest(testContext, e.db, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(frozenRequests) != requestCount || !reflect.DeepEqual(replacementUsageSnapshot(t, e), before) {
		t.Fatal("frozen fixture did not preserve the baseline usage view")
	}
	beforeCursors := persistedSourceCursors(t, e)
	if _, err = e.db.ExecContext(testContext, "DELETE FROM claude_metadata_records"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.ExecContext(testContext, "DELETE FROM replacement_pairs"); err != nil {
		t.Fatal(err)
	}
	for _, row := range metadataRowsSaved {
		if !row.session.Valid || !row.request.Valid {
			continue
		}
		if _, err = e.db.ExecContext(testContext, "INSERT INTO replacement_pairs(session,request,state,done) VALUES(?,?,?,0)", row.session.String, row.request.String, encode(pairReduction{CursorOffset: -1})); err != nil {
			t.Fatal(err)
		}
	}
	job := replacementJob{Source: src, Old: src, Metadata: true, ReconcileOnly: true, Phase: "pairs", CursorOffset: -1}
	if _, err = e.db.ExecContext(testContext, "INSERT OR REPLACE INTO replacement_job(id,state) VALUES(1,?)", encode(job)); err != nil {
		t.Fatal(err)
	}

	tinyState, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	var tinyScanned int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE json_extract(state,'$.Scanned')=1").Scan(&tinyScanned); err != nil {
		t.Fatal(err)
	}
	if tinyScanned != 1 {
		t.Fatalf("tiny-budget Advance scanned %d empty pairs, want the existing single-step fallback (state=%+v)", tinyScanned, tinyState)
	}
	if _, err = e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1})); err != nil {
		t.Fatal(err)
	}

	discoveries := 0
	state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20, OnTrace: func(ev TraceEvent) {
		if ev.Event == "phase.started" && ev.Phase == "discovery" {
			discoveries++
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	var scanned int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs WHERE json_extract(state,'$.Scanned')=1").Scan(&scanned); err != nil {
		t.Fatal(err)
	}
	if scanned != pairCount {
		t.Fatalf("one Advance scanned %d empty pair records; want all %d within the shared budget (state=%+v)", scanned, pairCount, state)
	}
	if discoveries != 1 {
		t.Fatalf("discovery phases=%d, want one fresh discovery per Advance", discoveries)
	}
	if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, before) {
		t.Fatal("grouped reconciliation changed frozen published usage")
	}
	if got := persistedSourceCursors(t, e); !reflect.DeepEqual(got, beforeCursors) {
		t.Fatal("grouped reconciliation changed producer or metadata cursors")
	}
	for _, row := range metadataRowsSaved {
		if _, err = e.db.ExecContext(testContext, "INSERT INTO claude_metadata_records(path,offset,writer_id,sequence,session_id,request_id,fact) VALUES(?,?,?,?,?,?,?)", row.path, row.offset, row.writer, row.sequence, row.session, row.request, row.fact); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.db.ExecContext(testContext, "UPDATE replacement_pairs SET state=?,done=0", encode(pairReduction{CursorOffset: -1})); err != nil {
		t.Fatal(err)
	}
	focusedFinish(t, e, cfg, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20})
	if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, before) {
		t.Fatalf("completed reconcile publication changed usage (before=%d after=%d)", len(before), len(got))
	}
}
