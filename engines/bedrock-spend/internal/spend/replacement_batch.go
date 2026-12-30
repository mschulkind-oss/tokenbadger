package spend

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	// The retained owned tables are small; batch only after a bounded scan proves
	// the current component fits this selector envelope.
	replacementReducerPreflightCap     = 2500
	replacementReducerProbeBytesPerRow = int64(48)
	// These metadata-only per-row allowances bound the range scan and sorter copy
	// costs; the complete group/fact upper bound is reserved before each probe.
	replacementReducerRangeBaseBytes = int64(64)
	replacementReducerSortBaseBytes  = int64(64)
	replacementReducerFirstFactLines = int64(32)
	replacementReducerNextFactLines  = int64(24)
	replacementReducerFinalizeLines  = int64(64)
	replacementReducerStateBaseBytes = int64(2048)
	replacementReducerFinalizeBytes  = int64(16 << 10)
)

type replacementWorkBudget struct {
	lineLimit, byteLimit int64
	lines, bytes         int64
	selectorScanBytes    int64
	selectorScanLines    int64
	probeRuns            int64
	probeRowsUpperBound  int64
	probeLinesCharged    int64
	legacyFallbacks      int64
}

func newReplacementWorkBudget(opts AdvanceOptions) replacementWorkBudget {
	lines, bytes := int64(opts.MaxLines), opts.MaxBytes
	if lines <= 0 {
		lines = 10000
	}
	if bytes <= 0 {
		bytes = 8 << 20
	}
	return replacementWorkBudget{lineLimit: lines, byteLimit: bytes}
}

func (b *replacementWorkBudget) reserve(lines, bytes int64) bool {
	if lines < 0 || bytes < 0 || b.lines+lines > b.lineLimit || b.bytes+bytes > b.byteLimit {
		return false
	}
	b.lines += lines
	b.bytes += bytes
	return true
}

func (b *replacementWorkBudget) settle(reservedLines, reservedBytes, actualLines, actualBytes int64) {
	b.lines -= reservedLines - actualLines
	b.bytes -= reservedBytes - actualBytes
}

type replacementReducerFactProbe struct {
	rowid                                               int64
	eventBytes, observationBytes, pathBytes, stampBytes int64
}

const replacementReducerSelectorSQL = `SELECT rowid,length(CAST(label AS BLOB)),length(CAST(state AS BLOB)),done
	FROM replacement_reducers WHERE label>? ORDER BY label LIMIT 1`

const replacementReducerGroupPreflightSQL = `SELECT length(CAST(label AS BLOB)),length(CAST(key AS BLOB))
	FROM replacement_groups ORDER BY key LIMIT ?`

const replacementReducerFactPreflightSQL = `SELECT length(CAST(f.path AS BLOB)),length(CAST(f.stamp AS BLOB)),
	length(CAST(f.key AS BLOB)),coalesce(length(CAST(g.label AS BLOB)),0)
	FROM replacement_facts f LEFT JOIN replacement_groups g ON g.key=f.key
	ORDER BY f.rowid LIMIT ?`

const replacementReducerBillingSizeSQL = `SELECT length(CAST(state AS BLOB))
	FROM claude_billing_metadata WHERE request=?`

const replacementReducerFactProbeSQL = `WITH candidate AS MATERIALIZED (
	SELECT f.rowid
	FROM replacement_facts f JOIN replacement_groups g ON g.key=f.key
	WHERE g.label=? AND (f.stamp,f.path,f.offset)>(?,?,?)
	ORDER BY f.stamp,f.path,f.offset LIMIT 1
)
SELECT f.rowid,length(CAST(f.event AS BLOB)),length(CAST(f.path AS BLOB)),
	length(CAST(f.stamp AS BLOB)),coalesce(length(CAST(o.fact AS BLOB)),0)
	FROM candidate c JOIN replacement_facts f ON f.rowid=c.rowid
	LEFT JOIN observations o ON o.path=f.path AND o.offset=f.offset`

const replacementReducerFactFetchSQL = `SELECT f.path,f.offset,f.stamp,f.event,g.copy
	FROM replacement_facts f JOIN replacement_groups g ON g.key=f.key
	WHERE f.rowid=? AND g.label=?`

func (e *Engine) reduceReplacementBatch(ctx context.Context, tx sqlRunner, j *replacementJob, opts AdvanceOptions) (bool, error) {
	budget := newReplacementWorkBudget(opts)
	return e.reduceReplacementBatchWithBudget(ctx, tx, j, opts, &budget)
}

func (e *Engine) reduceReplacementBatchWithBudget(ctx context.Context, tx sqlRunner, j *replacementJob, opts AdvanceOptions, budget *replacementWorkBudget) (bool, error) {
	if j.ReducerSerialFallback {
		return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
	}
	if budget.lineLimit < 1000 || budget.byteLimit <= 64<<10 {
		// Preserve the caller's historical singleton path when the budget cannot
		// reserve the preflight and grouped-dispatch envelope.
		return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
	}
	_, bounded, ready, err := preflightReplacementFacts(ctx, tx, budget)
	if err != nil {
		return false, err
	}
	if !ready || !bounded {
		j.ReducerSerialFallback = true
		return false, nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if !budget.reserve(2, 48) {
			return false, nil
		}
		var rowid, labelBytes, stateBytes int64
		var done int
		err := tx.QueryRowContext(ctx, replacementReducerSelectorSQL, j.CursorRequest).Scan(&rowid, &labelBytes, &stateBytes, &done)
		if err == sql.ErrNoRows {
			budget.settle(2, 48, 1, 16)
			j.CursorRequest = ""
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if labelBytes < 0 || stateBytes < 0 {
			return false, fmt.Errorf("invalid-replacement-reducer-size")
		}
		fetchBytes := labelBytes + 2*stateBytes + 32
		if !budget.reserve(2, fetchBytes) {
			return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
		}
		var label, state string
		var fetchedDone int
		if err = tx.QueryRowContext(ctx, "SELECT label,state,done FROM replacement_reducers WHERE rowid=?", rowid).Scan(&label, &state, &fetchedDone); err != nil {
			return false, err
		}
		if int64(len(label)) != labelBytes || int64(len(state)) != stateBytes || fetchedDone != done {
			return false, fmt.Errorf("replacement-reducer-candidate-changed")
		}
		if done != 0 {
			j.CursorRequest = label
			continue
		}
		var reduction selectionReduction
		if err = decode(state, &reduction); err != nil {
			return false, err
		}

		probeReserveLines := 2 + budget.selectorScanLines
		probeReserveBytes := replacementReducerProbeBytesPerRow + budget.selectorScanBytes
		if !budget.reserve(probeReserveLines, probeReserveBytes) {
			return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
		}
		budget.probeRuns++
		budget.probeRowsUpperBound += budget.selectorScanLines
		budget.probeLinesCharged += probeReserveLines
		probe, err := probeNextReplacementReducerFact(ctx, tx, label, reduction)
		if err == sql.ErrNoRows {
			budget.settle(probeReserveLines, probeReserveBytes, probeReserveLines, 16+budget.selectorScanBytes)
			if !budget.reserve(1, replacementReducerProbeBytesPerRow) {
				return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
			}
			var cachedBillingBytes int64
			billingErr := tx.QueryRowContext(ctx, replacementReducerBillingSizeSQL, label).Scan(&cachedBillingBytes)
			if billingErr == sql.ErrNoRows {
				cachedBillingBytes = 0
			} else if billingErr != nil {
				return false, billingErr
			}
			budget.settle(1, replacementReducerProbeBytesPerRow, 1, 16)
			legacyIdentityWalk := !reduction.IdentityPrepared && reduction.Count > 0 && reduction.Event.Agent == "claude"
			finalizeLines := replacementReducerFinalizeLines
			if legacyIdentityWalk {
				// Old active jobs may have a partially serialized reducer state from
				// before incremental identity accounting. Preserve the legacy singleton
				// finalizer rather than batch its unmetered request_members walk.
				finalizeLines = budget.lineLimit - budget.lines
			}
			finalEventBytes := int64(0)
			if reduction.Count > 0 {
				finalEventBytes = int64(len(encode(replacementReducerFinalEvent(label, reduction))))
			}
			// Finalization reads/writes state, writes and rereads the exact event,
			// then reserves cached billing read/frozen/priced-request fanout.
			finalizeBytes := 2*int64(len(state)) + 2*finalEventBytes + replacementReducerFinalizeBytes + 3*cachedBillingBytes
			if legacyIdentityWalk {
				finalizeBytes += budget.selectorScanBytes
			}
			if !budget.reserve(finalizeLines, finalizeBytes) {
				return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
			}
			complete, reduceErr := reduceReplacementLabel(ctx, tx, label, -1, 1, int64(len(state))+replacementReducerStateBaseBytes, -1)
			if reduceErr != nil {
				return false, reduceErr
			}
			if !complete {
				return false, fmt.Errorf("replacement-reducer-finalization-not-complete")
			}
			j.CursorRequest = label
			continue
		}
		if err != nil {
			return false, err
		}
		budget.settle(probeReserveLines, probeReserveBytes, probeReserveLines, replacementReducerProbeBytesPerRow+budget.selectorScanBytes)
		if probe.eventBytes < 0 || probe.pathBytes < 0 || probe.stampBytes < 0 {
			return false, fmt.Errorf("invalid-replacement-reducer-fact-size")
		}
		factBytes := probe.eventBytes + probe.pathBytes + probe.stampBytes
		stateReserve := 2*int64(len(state)) + 4*probe.eventBytes + replacementReducerStateBaseBytes
		identityReserve := probe.observationBytes + 512
		lines := replacementReducerNextFactLines
		if reduction.Count == 0 {
			lines = replacementReducerFirstFactLines
		}
		if !budget.reserve(lines, factBytes+stateReserve+identityReserve) {
			return serialReplacementReducerFallback(ctx, tx, j, opts, budget)
		}
		maxStateBytes := int64(len(state)) + 4*probe.eventBytes + replacementReducerStateBaseBytes
		complete, reduceErr := reduceReplacementLabel(ctx, tx, label, 1, probe.eventBytes+1, maxStateBytes, probe.rowid)
		if reduceErr != nil {
			return false, reduceErr
		}
		if complete {
			j.CursorRequest = label
		}
	}
}

// serialReplacementReducerFallback preserves the old one-label step when a wide
// state or payload does not fit the grouped batch envelope.
func serialReplacementReducerFallback(ctx context.Context, tx sqlRunner, j *replacementJob, opts AdvanceOptions, budget *replacementWorkBudget) (bool, error) {
	remainingLines := budget.lineLimit - budget.lines
	remainingBytes := budget.byteLimit - budget.bytes
	if remainingLines < 1 || remainingBytes < 1024 || !budget.reserve(remainingLines, remainingBytes) {
		j.ReducerSerialFallback = true
		return false, nil
	}
	lines := min(1000, int(remainingLines))
	if opts.MaxLines > 0 {
		lines = min(lines, opts.MaxLines)
	}
	budget.legacyFallbacks++
	return reduceReplacement(ctx, tx, max(1, lines), remainingBytes)
}

func preflightReplacementFacts(ctx context.Context, tx sqlRunner, budget *replacementWorkBudget) (int, bool, bool, error) {
	limit := min(replacementReducerPreflightCap, int(budget.lineLimit/5), int(budget.byteLimit/replacementReducerProbeBytesPerRow))
	if limit < 1 || !budget.reserve(int64(3*(limit+1)+2), budget.byteLimit) {
		return 0, false, false, nil
	}
	groups, err := tx.QueryContext(ctx, replacementReducerGroupPreflightSQL, limit+1)
	if err != nil {
		return 0, false, false, err
	}
	groupCount := 0
	groupScanBytes := int64(0)
	preflightBytes := int64(0)
	for groups.Next() {
		var labelBytes, keyBytes int64
		if err = groups.Scan(&labelBytes, &keyBytes); err != nil {
			groups.Close()
			return 0, false, false, err
		}
		groupCount++
		groupBytes := keyBytes + labelBytes + replacementReducerRangeBaseBytes
		groupScanBytes += groupBytes
		preflightBytes += groupBytes
	}
	err = groups.Err()
	groups.Close()
	if err != nil {
		return 0, false, false, err
	}
	facts, err := tx.QueryContext(ctx, replacementReducerFactPreflightSQL, limit+1)
	if err != nil {
		return 0, false, false, err
	}
	factCount := 0
	factSortBytes := int64(0)
	for facts.Next() {
		var pathBytes, stampBytes, keyBytes, labelBytes int64
		if err = facts.Scan(&pathBytes, &stampBytes, &keyBytes, &labelBytes); err != nil {
			facts.Close()
			return 0, false, false, err
		}
		factCount++
		preflightBytes += pathBytes + stampBytes + keyBytes + labelBytes + replacementReducerRangeBaseBytes
		factSortBytes += 2*pathBytes + stampBytes + 32 + replacementReducerSortBaseBytes
	}
	err = facts.Err()
	facts.Close()
	if err != nil {
		return 0, false, false, err
	}
	// Each probe can visit all known groups and facts while sorting the narrow
	// row identities. Reserve that proven row upper bound and key/sort bytes.
	budget.selectorScanBytes = groupScanBytes + factSortBytes
	budget.selectorScanLines = int64(groupCount + factCount)
	// The fact preflight plan scans each fact then probes its group index once.
	factGroupLookupVisits := int64(factCount)
	actualLines := int64(groupCount+factCount+2) + factGroupLookupVisits
	actualBytes := preflightBytes + actualLines*replacementReducerProbeBytesPerRow
	reservedLines := int64(3*(limit+1) + 2)
	budget.settle(reservedLines, budget.byteLimit, actualLines, actualBytes)
	minimumDispatchBytes := actualBytes + 2*budget.selectorScanBytes + 1024
	return factCount, groupCount <= limit && factCount <= limit && minimumDispatchBytes <= budget.byteLimit, true, nil
}

func probeNextReplacementReducerFact(ctx context.Context, tx sqlRunner, label string, r selectionReduction) (replacementReducerFactProbe, error) {
	var p replacementReducerFactProbe
	err := tx.QueryRowContext(ctx, replacementReducerFactProbeSQL, label, r.CursorStamp, r.CursorPath, r.CursorOffset).
		Scan(&p.rowid, &p.eventBytes, &p.pathBytes, &p.stampBytes, &p.observationBytes)
	return p, err
}
