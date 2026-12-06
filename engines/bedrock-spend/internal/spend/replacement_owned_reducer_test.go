package spend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

type nonemptyReducerFact struct {
	path, key, stamp, raw string
	offset                int64
}

func nonemptyReducerFixture(t *testing.T, count int) (*Engine, map[string]source, []string, string) {
	t.Helper()
	e, cfg, repo, db := testEngine(t, 1)
	transcript := filepath.Join(repo, ".yolo/home/claude/projects/nonempty-reducers.jsonl")
	rows := make([]map[string]any, 0, count*2)
	metadataRows := make([]map[string]any, count)
	for i := 0; i < count; i++ {
		request := fmt.Sprintf("nonempty-request-%04d", i)
		message := fmt.Sprintf("nonempty-message-%04d", i)
		session := fmt.Sprintf("claude-session-%02d", i%3)
		first, second := joinedClaude(message, request, 1), joinedClaude(message, request, 1)
		first["sessionId"], second["sessionId"] = session, session
		rows = append(rows, first, second)
		metadataRows[i] = metadataFixture(session, request, "CLAUDE_CODE_USE_BEDROCK", i+1)
	}
	writeRows(t, transcript, rows...)
	writeRows(t, metadataPath(repo), metadataRows...)
	focusedFinish(t, e, cfg, AdvanceOptions{})
	seedIndependentPublishedEvidence(t, e, repo)
	assertFullSelectedAccountingBaseline(t, e)

	factsByID := map[string][]nonemptyReducerFact{}
	rowsSQL, err := e.db.QueryContext(testContext, "SELECT o.path,o.offset,o.primary_key,o.fact FROM observations o WHERE o.path=? ORDER BY o.offset", transcript)
	if err != nil {
		t.Fatal(err)
	}
	for rowsSQL.Next() {
		var fact nonemptyReducerFact
		var event Event
		if err = rowsSQL.Scan(&fact.path, &fact.offset, &fact.key, &fact.raw); err != nil {
			rowsSQL.Close()
			t.Fatal(err)
		}
		if err = decode(fact.raw, &event); err != nil {
			rowsSQL.Close()
			t.Fatal(err)
		}
		fact.stamp = str(event.PersistedTimestamp)
		factsByID[fact.key] = append(factsByID[fact.key], fact)
	}
	if err = rowsSQL.Err(); err != nil {
		rowsSQL.Close()
		t.Fatal(err)
	}
	rowsSQL.Close()
	if len(factsByID) != count {
		uniqueIDs := make([]string, 0, len(factsByID))
		for id := range factsByID {
			uniqueIDs = append(uniqueIDs, id)
		}
		t.Fatalf("fixture has %d nonempty selected labels, want %d; ids=%v", len(factsByID), count, uniqueIDs)
	}
	old, err := loadSources(testContext, e.db)
	if err != nil {
		t.Fatal(err)
	}
	for label, facts := range factsByID {
		for i := range facts {
			var event Event
			if err = decode(facts[i].raw, &event); err != nil {
				t.Fatal(err)
			}
			factObservation := observation{Path: facts[i].path, Offset: facts[i].offset, Key: facts[i].key, Event: event}
			selected, selectErr := selectEvents(testContext, e.db, []observation{factObservation}, old, discovery{})
			if selectErr != nil {
				t.Fatal(selectErr)
			}
			selected[0].EventID = label
			facts[i].raw = encode(selected[0])
			facts[i].stamp = str(selected[0].PersistedTimestamp)
		}
		factsByID[label] = facts
	}
	labels := make([]string, 0, count)
	for label, facts := range factsByID {
		if len(facts) != 2 {
			t.Fatalf("label %s has %d raw facts, want two", label, len(facts))
		}
		labels = append(labels, label)
	}
	// Labels are selected in lexical order by the production reducer selector.
	sort.Strings(labels)
	err = e.transaction(testContext, func(tx sqlRunner) error {
		j := replacementJob{Source: source{Path: transcript, Agent: "claude"}, Old: source{Path: transcript, Agent: "claude"}, ReconcileOnly: true, Phase: "reduce", CursorOffset: -1}
		if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_job(id,state) VALUES(1,?)", encode(j)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(testContext, "UPDATE replacement_publication SET active=1 WHERE id=1"); err != nil {
			return err
		}
		for _, label := range labels {
			if err := freezeRequest(testContext, tx, label); err != nil {
				return err
			}
			if err := removePrice(testContext, tx, label); err != nil {
				return err
			}
			if _, err := tx.ExecContext(testContext, "DELETE FROM selected_requests WHERE id=?", label); err != nil {
				return err
			}
			state := encode(selectionReduction{CursorOffset: -1})
			if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_reducers(label,state,done) VALUES(?,?,0)", label, state); err != nil {
				return err
			}
			for i, fact := range factsByID[label] {
				// Distinct group keys exercise a real multi-key selected reduction;
				// facts and events remain the actual decoded owned observation rows.
				key := fact.key
				if i == 1 {
					key = key + "-alternate"
				}
				if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_groups(key,label,missing,first_path,first_offset,done,copy) VALUES(?,?,0,?,?,1,0)", key, label, fact.path, fact.offset); err != nil {
					return err
				}
				if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_facts(path,offset,key,fp,event,stamp) VALUES(?,?,?,?,?,?)", fact.path, fact.offset, key, "", fact.raw, fact.stamp); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return e, old, labels, db
}

func runNonemptyReducerBatch(t *testing.T, e *Engine, old map[string]source, opts AdvanceOptions) {
	t.Helper()
	if err := e.transaction(testContext, func(tx sqlRunner) error {
		job, exists, err := loadReplacement(testContext, tx)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("replacement job missing")
		}
		return e.replacementStep(testContext, tx, &job, discovery{}, old, opts, &ScanStats{})
	}); err != nil {
		t.Fatal(err)
	}
}

func runNonemptyReducerBatchWithBudget(t *testing.T, e *Engine, opts AdvanceOptions) replacementWorkBudget {
	t.Helper()
	budget := newReplacementWorkBudget(opts)
	if err := e.transaction(testContext, func(tx sqlRunner) error {
		job, exists, err := loadReplacement(testContext, tx)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("replacement job missing")
		}
		done, err := e.reduceReplacementBatchWithBudget(testContext, tx, &job, opts, &budget)
		if err != nil {
			return err
		}
		if done {
			job.Phase = "pairs"
		}
		return saveReplacement(testContext, tx, job)
	}); err != nil {
		t.Fatal(err)
	}
	return budget
}

func nonemptyReducerCounts(t *testing.T, e *Engine) (processed, done int) {
	t.Helper()
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_reducers WHERE json_extract(state,'$.Count')>0").Scan(&processed); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_reducers WHERE done=1").Scan(&done); err != nil {
		t.Fatal(err)
	}
	return processed, done
}

type cancelReducerWriteRunner struct {
	sqlRunner
	cancel context.CancelFunc
}

func (r *cancelReducerWriteRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := r.sqlRunner.ExecContext(ctx, query, args...)
	if err == nil && strings.Contains(strings.ToLower(query), "insert or replace into request_members") {
		r.cancel()
	}
	return result, err
}

func TestNonemptyReplacementReducerCancellationRollsBackAndResumes(t *testing.T) {
	e, old, _, _ := nonemptyReducerFixture(t, 155)
	before := publishedSelectedAccountingSnapshot(t, e)
	ctx, cancel := context.WithCancel(testContext)
	defer cancel()
	err := e.transaction(ctx, func(tx sqlRunner) error {
		job, exists, err := loadReplacement(ctx, tx)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("replacement job missing")
		}
		return e.replacementStep(ctx, &cancelReducerWriteRunner{sqlRunner: tx, cancel: cancel}, &job, discovery{}, old, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20}, &ScanStats{})
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled reducer work returned %v", err)
	}
	processed, done := nonemptyReducerCounts(t, e)
	if processed != 0 || done != 0 {
		t.Fatalf("cancelled transaction retained reducer accounting: processed=%d done=%d", processed, done)
	}
	for _, table := range []string{"request_members", "claude_request_keys", "replacement_pairs"} {
		var count int
		if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("cancelled reducer transaction retained %d rows in %s", count, table)
		}
	}
	if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, before) {
		t.Fatal("cancellation changed the frozen selected publication")
	}
	runNonemptyReducerBatch(t, e, old, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20})
	processed, done = nonemptyReducerCounts(t, e)
	if processed <= 1 || done <= 1 {
		t.Fatalf("resumed reducer batch did not coalesce: processed=%d done=%d", processed, done)
	}
}
func TestNonemptyReplacementReducersCoalesceOnePage(t *testing.T) {
	for _, count := range []int{155, 438} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			e, old, labels, database := nonemptyReducerFixture(t, count)
			beforeSelected := publishedSelectedAccountingSnapshot(t, e)
			beforeIndependent := publishedIndependentAccountingSnapshot(t, e)
			beforeUsage := replacementUsageSnapshot(t, e)
			opts := AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20}
			runNonemptyReducerBatch(t, e, old, opts)
			processed, done := nonemptyReducerCounts(t, e)
			if processed <= 1 {
				t.Fatalf("one default reducer page processed only %d/%d nonempty reductions", processed, count)
			}
			t.Logf("first default advance processed=%d/%d finalized=%d/%d", processed, count, done, count)
			if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, beforeSelected) {
				t.Fatal("active publication mask changed selected model/provider/tokens/price/billing/contribution")
			}
			if got := publishedIndependentAccountingSnapshot(t, e); !reflect.DeepEqual(got, beforeIndependent) {
				t.Fatal("active publication mask changed independent evidence")
			}
			e.Close()
			reopened, err := Open(testContext, database, Options{1})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reopened.Close() })
			e = reopened
			for step := 0; done < count && step < 1000; step++ {
				priorProcessed, priorDone := processed, done
				runNonemptyReducerBatch(t, e, old, opts)
				processed, done = nonemptyReducerCounts(t, e)
				if processed < priorProcessed || done < priorDone || (processed == priorProcessed && done == priorDone) {
					t.Fatalf("resumed reducer batch made no monotonic progress: processed %d→%d done %d→%d", priorProcessed, processed, priorDone, done)
				}
			}
			if processed != count || done != count {
				t.Fatalf("bounded reducer continuations processed/finalized %d/%d, %d/%d", processed, count, done, count)
			}
			for step := 0; step < 5000; step++ {
				_, exists, err := loadReplacement(testContext, e.db)
				if err != nil {
					t.Fatal(err)
				}
				if !exists {
					break
				}
				runNonemptyReducerBatch(t, e, old, opts)
			}
			if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, beforeSelected) {
				for i := range got {
					if i >= len(beforeSelected) || got[i] != beforeSelected[i] {
						t.Fatalf("post-publication selected row %d differs: before=%s after=%s", i, beforeSelected[i], got[i])
					}
				}
				t.Fatal("post-publication selected accounting changed")
			}
			if got := publishedIndependentAccountingSnapshot(t, e); !reflect.DeepEqual(got, beforeIndependent) {
				t.Fatal("active publication mask changed independent evidence")
			}
			for _, label := range labels {
				var raw string
				if err := e.db.QueryRowContext(testContext, "SELECT event FROM selected_requests WHERE id=?", label).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				var event Event
				if err := decode(raw, &event); err != nil {
					t.Fatal(err)
				}
				if event.SnapshotCount != 2 || event.Model == nil || event.Tokens.Output == nil || *event.Tokens.Output != 1 {
					t.Fatalf("reduced event %s lost selected evidence: %+v", label, event)
				}
			}
			if got := publishedIndependentAccountingSnapshot(t, e); !reflect.DeepEqual(got, beforeIndependent) {
				t.Fatal("unmask changed independent evidence")
			}
			if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, beforeUsage) {
				t.Fatal("VisitUsage changed after reducer unmask")
			}
		})
	}
}

func TestNonemptyReplacementReducerSelectorPlanAndBoundedOwnedCardinality(t *testing.T) {
	e, _, _, _ := nonemptyReducerFixture(t, 155)
	explain := func(query string, args ...any) string {
		rows, err := e.db.QueryContext(testContext, "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var details []string
		for rows.Next() {
			var id, parent, aux int
			var detail string
			if err = rows.Scan(&id, &parent, &aux, &detail); err != nil {
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(details, " | ")
	}
	var sqliteVersion string
	if err := e.db.QueryRowContext(testContext, "SELECT sqlite_version()").Scan(&sqliteVersion); err != nil {
		t.Fatal(err)
	}
	budget := newReplacementWorkBudget(AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20})
	count, bounded, ready, err := preflightReplacementFacts(testContext, e.db, &budget)
	if err != nil {
		t.Fatal(err)
	}
	var ownedFacts int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_facts").Scan(&ownedFacts); err != nil {
		t.Fatal(err)
	}
	var groupCount int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_groups").Scan(&groupCount); err != nil {
		t.Fatal(err)
	}
	var auxiliaryMatches int
	if err = e.db.QueryRowContext(testContext, `SELECT count(g.key) FROM replacement_facts f LEFT JOIN replacement_groups g ON g.key=f.key`).Scan(&auxiliaryMatches); err != nil {
		t.Fatal(err)
	}
	var expectedPreflightBytes int64
	if err = e.db.QueryRowContext(testContext, `SELECT
		coalesce(sum(length(CAST(f.path AS BLOB))+length(CAST(f.stamp AS BLOB))+length(CAST(f.key AS BLOB))+coalesce(length(CAST(g.label AS BLOB)),0)+?),0)
		FROM replacement_facts f LEFT JOIN replacement_groups g ON g.key=f.key`, replacementReducerRangeBaseBytes).Scan(&expectedPreflightBytes); err != nil {
		t.Fatal(err)
	}
	var expectedSelectorScanBytes int64
	if err = e.db.QueryRowContext(testContext, `SELECT coalesce(sum(length(CAST(key AS BLOB))+length(CAST(label AS BLOB))+?),0)
		FROM replacement_groups`, replacementReducerRangeBaseBytes).Scan(&expectedSelectorScanBytes); err != nil {
		t.Fatal(err)
	}
	expectedPreflightBytes += expectedSelectorScanBytes
	var factSortBytes int64
	if err = e.db.QueryRowContext(testContext, `SELECT coalesce(sum(2*length(CAST(path AS BLOB))+length(CAST(stamp AS BLOB))+32+?),0)
		FROM replacement_facts`, replacementReducerSortBaseBytes).Scan(&factSortBytes); err != nil {
		t.Fatal(err)
	}
	expectedSelectorScanBytes += factSortBytes
	preflightLimit := min(replacementReducerPreflightCap, 10000/5, int((8<<20)/replacementReducerProbeBytesPerRow))
	selectorPlan := explain(replacementReducerSelectorSQL, "")
	groupPlan := explain(replacementReducerGroupPreflightSQL, preflightLimit+1)
	factPreflightPlan := explain(replacementReducerFactPreflightSQL, preflightLimit+1)
	preflightPlan := groupPlan + " | " + factPreflightPlan
	preflightVisitedRows := int64(groupCount + count + auxiliaryMatches + 2)
	expectedPreflightBytes += preflightVisitedRows * replacementReducerProbeBytesPerRow
	if !strings.Contains(factPreflightPlan, "SCAN f") || !strings.Contains(factPreflightPlan, "SEARCH g USING INDEX") || auxiliaryMatches != count {
		t.Fatalf("actual backend did not confirm fact auxiliary lookups: facts=%d matchedGroupRows=%d plan=%s", count, auxiliaryMatches, factPreflightPlan)
	}
	if !ready || !bounded || count != ownedFacts || count != 310 || budget.lines != preflightVisitedRows || budget.bytes != expectedPreflightBytes || budget.selectorScanBytes != expectedSelectorScanBytes || budget.selectorScanLines != int64(groupCount+count) {
		t.Fatalf("preflight distinct visits group=%d fact=%d auxiliary=%d expectedLines=%d actualLines=%d bounded=%t ready=%t bytes=%d/%d plan=%s", groupCount, count, auxiliaryMatches, preflightVisitedRows, budget.lines, bounded, ready, budget.bytes, expectedPreflightBytes, factPreflightPlan)
	}
	if !budget.reserve(2, 48) {
		t.Fatal("reducer selector reservation failed")
	}
	var selectorRowID int64
	var selectorLabelBytes, selectorStateBytes int64
	var selectorDone int
	if err = e.db.QueryRowContext(testContext, replacementReducerSelectorSQL, "").Scan(&selectorRowID, &selectorLabelBytes, &selectorStateBytes, &selectorDone); err != nil {
		t.Fatal(err)
	}
	budget.settle(2, 48, 2, 48)
	selectorFetchBytes := selectorLabelBytes + 2*selectorStateBytes + 32
	if !budget.reserve(2, selectorFetchBytes) {
		t.Fatal("reducer state reservation failed")
	}
	var reducer, reducerState string
	if err = e.db.QueryRowContext(testContext, "SELECT label,state,done FROM replacement_reducers WHERE rowid=?", selectorRowID).Scan(&reducer, &reducerState, &selectorDone); err != nil {
		t.Fatal(err)
	}
	if int64(len(reducer)) != selectorLabelBytes || int64(len(reducerState)) != selectorStateBytes {
		t.Fatal("reducer selector lengths changed between probe and fetch")
	}
	var state selectionReduction
	if err = decode(reducerState, &state); err != nil {
		t.Fatal(err)
	}
	probePlan := explain(replacementReducerFactProbeSQL, reducer, state.CursorStamp, state.CursorPath, state.CursorOffset)
	billingSizePlan := explain(replacementReducerBillingSizeSQL, reducer)
	if !budget.reserve(1, replacementReducerProbeBytesPerRow) {
		t.Fatal("cached billing size probe reservation failed")
	}
	var cachedBillingBytes int64
	billingSizeErr := e.db.QueryRowContext(testContext, replacementReducerBillingSizeSQL, reducer).Scan(&cachedBillingBytes)
	if billingSizeErr != nil && billingSizeErr != sql.ErrNoRows {
		t.Fatal(billingSizeErr)
	}
	budget.settle(1, replacementReducerProbeBytesPerRow, 1, 16)
	probeReserveLines := 2 + budget.selectorScanLines
	probeReserveBytes := replacementReducerProbeBytesPerRow + budget.selectorScanBytes
	if !budget.reserve(probeReserveLines, probeReserveBytes) {
		t.Fatal("reducer fact probe reservation failed")
	}
	probe, err := probeNextReplacementReducerFact(testContext, e.db, reducer, state)
	if err != nil {
		t.Fatal(err)
	}
	budget.settle(probeReserveLines, probeReserveBytes, probeReserveLines, replacementReducerProbeBytesPerRow+budget.selectorScanBytes)
	fetchPlan := explain(replacementReducerFactFetchSQL, probe.rowid, reducer)
	pageReserveBytes := probe.eventBytes + probe.pathBytes + probe.stampBytes + 2*int64(len(reducerState)) + 4*probe.eventBytes + replacementReducerStateBaseBytes + probe.observationBytes + 512
	if !budget.reserve(replacementReducerFirstFactLines, pageReserveBytes) {
		t.Fatal("raw fact/state/identity page reservation failed")
	}
	rows, err := e.db.QueryContext(testContext, replacementReducerFactFetchSQL, probe.rowid, reducer)
	if err != nil {
		t.Fatal(err)
	}
	fetchedRows := 0
	var fetchedRaw string
	for rows.Next() {
		var path, stamp string
		var offset int64
		var copy bool
		if err = rows.Scan(&path, &offset, &stamp, &fetchedRaw, &copy); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		fetchedRows++
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	if fetchedRows != 1 || int64(len(fetchedRaw)) != probe.eventBytes || strings.Contains(preflightPlan, "TEMP B-TREE") || strings.Contains(preflightPlan, "MULTI-INDEX OR") || strings.Contains(selectorPlan, "TEMP B-TREE") || strings.Contains(selectorPlan, "MULTI-INDEX OR") || strings.Contains(probePlan, "MULTI-INDEX OR") || strings.Contains(fetchPlan, "TEMP B-TREE") || strings.Contains(billingSizePlan, "SCAN claude_billing_metadata") {
		t.Fatalf("bounded query plan/receipt mismatch: selector=%s preflight=%s probe=%s fetch=%s rows=%d rawBytes=%d/%d", selectorPlan, preflightPlan, probePlan, fetchPlan, fetchedRows, len(fetchedRaw), probe.eventBytes)
	}
	t.Logf("backend=modernc.org/sqlite sqlite_version=%s facts=%d groups=%d preflightLimit=%d groupRows=%d factRows=%d factGroupAuxVisits=%d preflightChargedLines=%d selectorRuns=1 selectorParams=[cursor=empty] selectorPlan=%s groupPreflightRuns=1 groupPreflightParams=[limit=%d] groupPlan=%s factPreflightRuns=1 factPreflightParams=[limit=%d] factPlan=%s probeRuns=1 probeParams=[label=%q stamp=empty path=empty offset=-1] probeRows=1 probePlan=%s billingSizeRuns=1 billingSizeParams=[request=%q] billingSizeBytes=%d billingSizePlan=%s rawFetchRuns=1 rawFetchParams=[rowid=%d label=%q] rawFetchPlan=%s rawFetchRows=%d rawFetchBytes=%d scanRowsPerProbe=%d probeLinesCharged=%d cumulativeReservedLines=%d/%d cumulativeReservedBytes=%d/%d", sqliteVersion, count, groupCount, preflightLimit, groupCount, count, auxiliaryMatches, preflightVisitedRows, selectorPlan, preflightLimit+1, groupPlan, preflightLimit+1, factPreflightPlan, reducer, probePlan, reducer, cachedBillingBytes, billingSizePlan, probe.rowid, reducer, fetchPlan, fetchedRows, len(fetchedRaw), budget.selectorScanLines, probeReserveLines, budget.lines, budget.lineLimit, budget.bytes, budget.byteLimit)
}

func TestNonemptyReplacementProbeLineBudgetChargesKnownScanRows(t *testing.T) {
	e, _, _, _ := nonemptyReducerFixture(t, 155)
	var groups, facts int64
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_groups").Scan(&groups); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_facts").Scan(&facts); err != nil {
		t.Fatal(err)
	}
	budget := runNonemptyReducerBatchWithBudget(t, e, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20})
	knownScanRows := groups + facts
	if budget.probeRuns == 0 || budget.probeRowsUpperBound != budget.probeRuns*knownScanRows || budget.probeLinesCharged < budget.probeRowsUpperBound || budget.probeLinesCharged > budget.lines || budget.lines > budget.lineLimit || budget.bytes > budget.byteLimit {
		t.Fatalf("probe receipt violates caller line budget: groups=%d facts=%d runs=%d rowsUpper=%d probeLines=%d chargedLines=%d/%d bytes=%d/%d", groups, facts, budget.probeRuns, budget.probeRowsUpperBound, budget.probeLinesCharged, budget.lines, budget.lineLimit, budget.bytes, budget.byteLimit)
	}
	t.Logf("probe receipt backend=modernc/sqlite groups=%d facts=%d runs=%d knownScanRowsPerProbe=%d scanRowsCharged=%d probeLinesCharged=%d totalLines=%d/%d totalBytes=%d/%d", groups, facts, budget.probeRuns, knownScanRows, budget.probeRowsUpperBound, budget.probeLinesCharged, budget.lines, budget.lineLimit, budget.bytes, budget.byteLimit)
}

func TestNonemptyReplacementReducerCannotMarkWorkWithoutBudget(t *testing.T) {
	e, old, _, _ := nonemptyReducerFixture(t, 155)
	runNonemptyReducerBatch(t, e, old, AdvanceOptions{MaxLines: 1, MaxBytes: 1})
	processed, done := nonemptyReducerCounts(t, e)
	if processed != 0 || done != 0 {
		t.Fatalf("unreserved reducer work was marked: processed=%d done=%d", processed, done)
	}
	var selected int
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM selected_requests").Scan(&selected); err != nil {
		t.Fatal(err)
	}
	if selected != 0 {
		t.Fatalf("insufficient budget dispatched %d selected writes", selected)
	}
}

func inflateNonemptyReducerFactRows(t *testing.T, e *Engine, warningBytes int) int64 {
	t.Helper()
	rows, err := e.db.QueryContext(testContext, "SELECT rowid,event FROM replacement_facts ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	type update struct {
		rowid int64
		raw   string
	}
	updates := []update{}
	wide := strings.Repeat("w", warningBytes)
	for rows.Next() {
		var row update
		var ev Event
		if err = rows.Scan(&row.rowid, &row.raw); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if err = decode(row.raw, &ev); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		ev.Warnings = append(ev.Warnings, wide)
		row.raw = encode(ev)
		updates = append(updates, row)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	for _, row := range updates {
		if _, err = e.db.ExecContext(testContext, "UPDATE replacement_facts SET event=? WHERE rowid=?", row.raw, row.rowid); err != nil {
			t.Fatal(err)
		}
	}
	var rawBytes int64
	if err = e.db.QueryRowContext(testContext, "SELECT coalesce(sum(length(CAST(event AS BLOB))),0) FROM replacement_facts").Scan(&rawBytes); err != nil {
		t.Fatal(err)
	}
	return rawBytes
}

func addWideReducerWarnings(t *testing.T, e *Engine, label string) int {
	t.Helper()
	var raw string
	if err := e.db.QueryRowContext(testContext, "SELECT state FROM replacement_reducers WHERE label=?", label).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var reduction selectionReduction
	if err := decode(raw, &reduction); err != nil {
		t.Fatal(err)
	}
	wide := strings.Repeat("w", 4<<10)
	for i := 0; i < 32; i++ {
		reduction.Warnings = append(reduction.Warnings, fmt.Sprintf("wide-%02d-%s", i, wide))
	}
	state := encode(reduction)
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_reducers SET state=? WHERE label=?", state, label); err != nil {
		t.Fatal(err)
	}
	return len(state)
}

type reducerSQLCallCounter struct {
	sqlRunner
	calls int
}

func (r *reducerSQLCallCounter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r.calls++
	return r.sqlRunner.ExecContext(ctx, query, args...)
}

func (r *reducerSQLCallCounter) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.calls++
	return r.sqlRunner.QueryContext(ctx, query, args...)
}

func (r *reducerSQLCallCounter) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.calls++
	return r.sqlRunner.QueryRowContext(ctx, query, args...)
}

func runSerialReplacementReducerReference(t *testing.T, e *Engine, old map[string]source) {
	t.Helper()
	for step := 0; step < 1000; step++ {
		phase := ""
		maxCalls := 0
		err := e.transaction(testContext, func(tx sqlRunner) error {
			job, exists, err := loadReplacement(testContext, tx)
			if err != nil {
				return err
			}
			if !exists {
				phase = "done"
				return nil
			}
			phase = job.Phase
			if job.Phase != "reduce" {
				return nil
			}
			counter := &reducerSQLCallCounter{sqlRunner: tx}
			done, err := reduceReplacement(testContext, counter, 1000, 8<<20)
			maxCalls = counter.calls
			if err != nil {
				return err
			}
			if done {
				job.Phase = "pairs"
				job.CursorRequest, job.CursorPath = "", ""
			}
			return saveReplacement(testContext, tx, job)
		})
		if err != nil {
			t.Fatal(err)
		}
		if int64(maxCalls) > replacementReducerFinalizeLines {
			t.Fatalf("serial single-reducer dispatch used %d SQL statements, reserve=%d", maxCalls, replacementReducerFinalizeLines)
		}
		if phase == "done" || phase != "reduce" {
			return
		}
	}
	t.Fatal("independent serial reducer reference did not finish its reduction phase")
}

func drainCoordinatorReplacement(t *testing.T, e *Engine, old map[string]source) {
	t.Helper()
	for step := 0; step < 5000; step++ {
		_, exists, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if !exists {
			return
		}
		runNonemptyReducerBatch(t, e, old, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20})
	}
	t.Fatal("replacement coordinator failed to finish")
}

func TestNonemptyReplacementWideStateMatchesIndependentSerialReducerReference(t *testing.T) {
	e, old, labels, _ := nonemptyReducerFixture(t, 155)
	wideStateBytes := addWideReducerWarnings(t, e, labels[len(labels)/2])
	if wideStateBytes < 128<<10 {
		t.Fatalf("wide reducer state=%d bytes, want >=128 KiB", wideStateBytes)
	}
	clonePath := filepath.Join(t.TempDir(), "serial-reference.sqlite")
	quotedClonePath := "'" + strings.ReplaceAll(clonePath, "'", "''") + "'"
	if _, err := e.db.ExecContext(testContext, "VACUUM INTO "+quotedClonePath); err != nil {
		t.Fatal(err)
	}
	serial, err := Open(testContext, clonePath, Options{1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serial.Close() })
	beforeSelected := publishedSelectedAccountingSnapshot(t, e)
	beforeIndependent := publishedIndependentAccountingSnapshot(t, e)
	beforeUsage := replacementUsageSnapshot(t, e)

	drainCoordinatorReplacement(t, e, old)
	runSerialReplacementReducerReference(t, serial, old)
	drainCoordinatorReplacement(t, serial, old)
	if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, publishedSelectedAccountingSnapshot(t, serial)) {
		t.Fatal("batched reducer accounting differs from independent serial-reducer reference")
	}
	if got := publishedIndependentAccountingSnapshot(t, e); !reflect.DeepEqual(got, publishedIndependentAccountingSnapshot(t, serial)) {
		t.Fatal("batched reducer changed independent evidence relative to serial reference")
	}
	if got := replacementUsageSnapshot(t, e); !reflect.DeepEqual(got, replacementUsageSnapshot(t, serial)) {
		t.Fatal("batched reducer VisitUsage differs from independent serial-reducer reference")
	}
	if got := publishedSelectedAccountingSnapshot(t, e); reflect.DeepEqual(got, beforeSelected) {
		t.Fatal("wide reducer fixture unexpectedly left old publication unchanged after completion")
	}
	if !reflect.DeepEqual(publishedIndependentAccountingSnapshot(t, e), beforeIndependent) || reflect.DeepEqual(replacementUsageSnapshot(t, e), beforeUsage) {
		t.Fatal("wide serial-reference fixture failed to preserve independent evidence or publish selected change")
	}
}

func TestNonemptyReplacementReducerSameBudgetProgressBeyondRawByteEnvelope(t *testing.T) {
	const reducers = 155
	e, old, _, _ := nonemptyReducerFixture(t, reducers)
	initialPublication := publishedSelectedAccountingSnapshot(t, e)
	rawBytes := inflateNonemptyReducerFactRows(t, e, 32<<10)
	if rawBytes <= 8<<20 {
		t.Fatalf("fixture raw bytes=%d, want greater than default budget", rawBytes)
	}
	opts := AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20}
	processed, done := 0, 0
	for advance := 0; advance < 100; advance++ {
		priorProcessed, priorDone := processed, done
		runNonemptyReducerBatch(t, e, old, opts)
		processed, done = nonemptyReducerCounts(t, e)
		var raw string
		if err := e.db.QueryRowContext(testContext, "SELECT state FROM replacement_job WHERE id=1").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var job replacementJob
		if err := decode(raw, &job); err != nil {
			t.Fatal(err)
		}
		if job.Phase != "reduce" {
			if processed != reducers || done != reducers {
				t.Fatalf("phase %s after only %d/%d reducers, %d finalized", job.Phase, processed, reducers, done)
			}
			if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, initialPublication) {
				t.Fatal("large-raw continuation changed masked publication before pair/publish phases")
			}
			t.Logf("same-budget raw progress rawFactBytes=%d maxBytes=%d advances=%d processed=%d finalized=%d", rawBytes, opts.MaxBytes, advance+1, processed, done)
			return
		}
		if processed < priorProcessed || done < priorDone || (processed == priorProcessed && done == priorDone) {
			t.Fatalf("same-budget advance made no progress at %d bytes: processed %d→%d done %d→%d", rawBytes, priorProcessed, processed, priorDone, done)
		}
	}
	t.Fatalf("same-budget reducer failed to drain %d reducers with %d raw fact bytes", reducers, rawBytes)
}

func TestNonemptyReplacementSmallByteBudgetProgress(t *testing.T) {
	const reducers = 155
	e, _, _, _ := nonemptyReducerFixture(t, reducers)
	opts := AdvanceOptions{MaxLines: 10000, MaxBytes: 64 << 10}
	processed, done := 0, 0
	for advance := 0; advance < reducers*3; advance++ {
		priorProcessed, priorDone := processed, done
		runBudget := runNonemptyReducerBatchWithBudget(t, e, opts)
		if runBudget.legacyFallbacks != 1 {
			t.Fatalf("64 KiB advance used %d historical singleton steps, want exactly one", runBudget.legacyFallbacks)
		}
		processed, done = nonemptyReducerCounts(t, e)
		if processed == priorProcessed && done == priorDone {
			t.Fatalf("same 64 KiB advance made no progress: processed %d→%d done %d→%d advance=%d", priorProcessed, processed, priorDone, done, advance+1)
		}
		if done == reducers {
			runNonemptyReducerBatchWithBudget(t, e, opts)
			var raw string
			if err := e.db.QueryRowContext(testContext, "SELECT state FROM replacement_job WHERE id=1").Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var job replacementJob
			if err := decode(raw, &job); err != nil || job.Phase == "reduce" {
				t.Fatalf("completed 64 KiB reducer phase did not advance: phase=%q err=%v", job.Phase, err)
			}
			t.Logf("same-budget 64KiB progress advances=%d plus phase advance processed=%d done=%d/%d fallback=one historical singleton invocation per reducer advance", advance+1, processed, done, reducers)
			return
		}
	}
	t.Fatalf("same 64 KiB budget failed to finish reducers: processed=%d done=%d/%d", processed, done, reducers)
}

func TestNonemptyReplacementCachedBillingDoesNotStarveOtherReducers(t *testing.T) {
	const reducers = 155
	e, old, _, _ := nonemptyReducerFixture(t, reducers)
	opts := AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20}
	runNonemptyReducerBatch(t, e, old, opts)
	_, done := nonemptyReducerCounts(t, e)
	if done == 0 {
		t.Fatal("default first advance did not materialize any selected reducers")
	}
	var label string
	if err := e.db.QueryRowContext(testContext, "SELECT label FROM replacement_reducers WHERE done=1 ORDER BY label LIMIT 1").Scan(&label); err != nil {
		t.Fatal(err)
	}
	var selected int
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM selected_requests WHERE id=?", label).Scan(&selected); err != nil || selected != 1 {
		t.Fatalf("completed label %q selected rows=%d err=%v", label, selected, err)
	}
	cached := BillingMetadata{SchemaVersion: 1, Status: "unknown", ProviderEvidence: "unknown", Reasons: []string{strings.Repeat("x", (8<<20)+1024)}, Records: []MetadataReference{}}
	cachedRaw := encode(cached)
	if len(cachedRaw) <= 8<<20 {
		t.Fatalf("valid cached billing bytes=%d, want >8 MiB", len(cachedRaw))
	}
	if _, err := e.db.ExecContext(testContext, "INSERT INTO claude_billing_metadata(request,state) VALUES(?,?)", label, cachedRaw); err != nil {
		t.Fatal(err)
	}
	for advance := 1; advance <= 2; advance++ {
		beforeProcessed, beforeDone := nonemptyReducerCounts(t, e)
		beforeUnfinished := reducers - beforeDone
		runNonemptyReducerBatch(t, e, old, opts)
		afterProcessed, afterDone := nonemptyReducerCounts(t, e)
		afterUnfinished := reducers - afterDone
		if afterUnfinished >= beforeUnfinished || afterProcessed < beforeProcessed {
			t.Fatalf("same default advance stalled with unrelated cached billing bytes=%d: unfinished %d→%d processed %d→%d done=%d advance=%d", len(cachedRaw), beforeUnfinished, afterUnfinished, beforeProcessed, afterProcessed, afterDone, advance)
		}
		t.Logf("cached-billing advance=%d bytes=%d unfinished=%d→%d processed=%d done=%d", advance, len(cachedRaw), beforeUnfinished, afterUnfinished, afterProcessed, afterDone)
	}
}

func TestNonemptyReplacementSmallBudgetCompletesEveryReducerBeforePhaseAdvance(t *testing.T) {
	const reducers = 155
	e, old, _, _ := nonemptyReducerFixture(t, reducers)
	priorPublication := publishedSelectedAccountingSnapshot(t, e)
	for step := 0; step < reducers*3; step++ {
		runNonemptyReducerBatch(t, e, old, AdvanceOptions{MaxLines: 2, MaxBytes: 8 << 20})
		var raw string
		if err := e.db.QueryRowContext(testContext, "SELECT state FROM replacement_job WHERE id=1").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var job replacementJob
		if err := decode(raw, &job); err != nil {
			t.Fatal(err)
		}
		if job.Phase != "reduce" {
			_, done := nonemptyReducerCounts(t, e)
			if done != reducers {
				t.Fatalf("phase advanced to %q with only %d/%d reducers finalized", job.Phase, done, reducers)
			}
			if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, priorPublication) {
				t.Fatal("small-budget phase advance changed frozen publication")
			}
			t.Logf("MaxLines=2 whole-phase progress advances=%d finalized=%d/%d nextPhase=%s", step+1, done, reducers, job.Phase)
			return
		}
	}
	t.Fatal("small-budget singleton scheduler did not drain the whole reducer phase")
}

func TestNonemptyReplacementReducerLineAndByteYieldResume(t *testing.T) {
	for _, test := range []struct {
		name string
		opts AdvanceOptions
	}{
		{name: "line", opts: AdvanceOptions{MaxLines: 3000, MaxBytes: 8 << 20}},
		{name: "byte", opts: AdvanceOptions{MaxLines: 10000}},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, old, _, _ := nonemptyReducerFixture(t, 155)
			if test.name == "byte" {
				var rawFacts int64
				if err := e.db.QueryRowContext(testContext, "SELECT coalesce(sum(length(CAST(event AS BLOB))),0) FROM replacement_facts").Scan(&rawFacts); err != nil {
					t.Fatal(err)
				}
				test.opts.MaxBytes = rawFacts * 4
			}
			baseline := publishedSelectedAccountingSnapshot(t, e)
			runNonemptyReducerBatch(t, e, old, test.opts)
			processed, done := nonemptyReducerCounts(t, e)
			if processed <= 1 || processed >= 155 || done <= 0 {
				t.Fatalf("budget did not cause bounded multi-reducer yield: processed=%d done=%d", processed, done)
			}
			if got := publishedSelectedAccountingSnapshot(t, e); !reflect.DeepEqual(got, baseline) {
				t.Fatal("budget yield changed frozen selected accounting")
			}
			for step := 0; done < 155 && step < 1000; step++ {
				runNonemptyReducerBatch(t, e, old, AdvanceOptions{MaxLines: 10000, MaxBytes: 8 << 20})
				processed, done = nonemptyReducerCounts(t, e)
			}
			if processed != 155 || done != 155 {
				t.Fatalf("budgeted continuation did not resume all reducers: processed=%d done=%d", processed, done)
			}
		})
	}
}
