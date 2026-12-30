package spend

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"
)

type replacementJob struct {
	Source, Old           source
	Metadata              bool
	ReconcileOnly         bool
	Phase                 string
	CursorPath            string
	CursorRequest         string
	CursorOffset          int64
	Cleanup               int
	Frozen                bool
	Rebasing              bool
	Suspended             bool
	ReducerSerialFallback bool
}

var replacementScratch = []string{"replacement_rows", "replacement_queue", "replacement_facts", "replacement_groups", "replacement_reducers", "replacement_requests", "replacement_pairs", "replacement_frozen_requests", "replacement_frozen_bins", "replacement_frozen_independent"}

func needsReplacement(ctx context.Context, s, old source) bool {
	if s.Meta == old.Meta && s.Agent == old.Agent && !(s.Agent == "pi" && old.EvidenceVersion < 1) {
		return false
	}
	if err := ctx.Err(); err != nil {
		return false
	}
	f, err := os.Open(sourceReadPath(s))
	if err != nil {
		return false
	}
	defer f.Close()
	if s.Agent != old.Agent || s.Meta.Dev != old.Meta.Dev || s.Meta.Inode != old.Meta.Inode || s.Meta.Size < old.Meta.Size || (s.Meta.Size <= old.Meta.Size && s.Meta != old.Meta) || (s.Agent == "pi" && old.EvidenceVersion < 1) {
		return true
	}
	if s.Meta == old.Meta {
		return false
	}
	cp, err := checkpoint(f, old.Cursor, &ScanStats{})
	return err == nil && cp != old.Checkpoint
}
func maybeReplacement(ctx context.Context, tx sqlRunner, d discovery, old map[string]source) (replacementJob, bool, error) {
	j, exists, err := loadReplacement(ctx, tx)
	if err != nil {
		return j, exists, err
	}
	if exists {
		current, observed := replacementObserved(j, d)
		physicalAgent := j.Source.Agent
		if j.Metadata {
			physicalAgent = "claude"
		}
		if !j.ReconcileOnly && !observed && !usageScopeMatches(Event{Agent: physicalAgent, SourcePath: j.Source.Path, SourceWorkspace: ptr(j.Source.Workspace), Provenance: []Provenance{{PhysicalAgent: physicalAgent, Path: j.Source.Path, SourceWorkspace: ptr(j.Source.Workspace), Aliases: j.Source.Aliases}}}, d.AuthorizedScope) {
			// Explicit scope removal releases the singleton using owned data only.
			// Before retirement, reconcile the intact old facts; afterwards finish
			// the already staged generation behind its existing publication masks.
			j.ReconcileOnly = true
			j.Suspended = false
			if saved, ok := old[j.Source.Path]; ok && !j.Metadata && (j.Phase == "parse" || j.Phase == "reparse" || j.Rebasing) {
				j.Source = saved
			}
			if j.Phase == "parse" || j.Phase == "reparse" {
				j.Phase = "capture"
				j.CursorPath, j.CursorOffset = "", -1
			}
			if err := saveReplacement(ctx, tx, j); err != nil {
				return j, false, err
			}
			return j, true, nil
		}
		if !j.ReconcileOnly && !observed {
			// Missing/removed membership is not authority to reopen the old
			// producer. Keep the job and published generation, but allow healthy
			// sources to advance while discovery is incomplete.
			j.Suspended = true
			return j, false, saveReplacement(ctx, tx, j)
		}
		if observed && !j.ReconcileOnly && sourceReadPath(current) != sourceReadPath(j.Source) {
			j.Suspended = false
			beginReplacementRebase(&j, current)
			if err := saveReplacement(ctx, tx, j); err != nil {
				return j, false, err
			}
			return j, true, nil
		}
		if j.Suspended {
			j.Suspended = false
			beginReplacementRebase(&j, current)
			if err := saveReplacement(ctx, tx, j); err != nil {
				return j, true, err
			}
		}
		return j, true, nil
	}
	metadata := map[string]source{}
	var deferred string
	err = tx.QueryRowContext(ctx, "SELECT state FROM replacement_pending_paths ORDER BY path LIMIT 1").Scan(&deferred)
	if err == nil {
		var prior source
		if err = decode(deferred, &prior); err != nil {
			return j, false, err
		}
		table := "sources"
		meta := prior.Agent == "claude-metadata" || prior.Agent == "cloud-usage-metadata" || prior.Agent == "cloud-usage-v2"
		if meta {
			table = "claude_metadata_sources"
		}
		var currentRaw string
		err = tx.QueryRowContext(ctx, "SELECT state FROM "+table+" WHERE path=?", prior.Path).Scan(&currentRaw)
		if err != nil {
			return j, false, err
		}
		var current source
		if err = decode(currentRaw, &current); err != nil {
			return j, false, err
		}
		j = replacementJob{Source: current, Old: prior, Metadata: meta, ReconcileOnly: true, Phase: "prepare", CursorOffset: -1}
		_, err = tx.ExecContext(ctx, "INSERT INTO replacement_job VALUES(1,?)", encode(j))
		return j, true, err
	}
	if err != sql.ErrNoRows {
		return j, false, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT state FROM claude_metadata_sources")
	if err != nil {
		return j, false, err
	}
	for rows.Next() {
		var raw string
		var s source
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return j, false, err
		}
		if err = decode(raw, &s); err != nil {
			rows.Close()
			return j, false, err
		}
		metadata[s.Path] = s
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return j, false, err
	}
	candidates := []parseJob{}
	metaPaths := map[string]bool{}
	for _, list := range [][]source{d.Sources, d.MetadataSources} {
		for _, s := range list {
			o, ok := old[s.Path]
			if s.Agent == "claude-metadata" || s.Agent == "cloud-usage-metadata" || s.Agent == "cloud-usage-v2" {
				o, ok = metadata[s.Path]
				metaPaths[s.Path] = true
			}
			if ok && needsReplacement(ctx, s, o) {
				copy := o
				candidates = append(candidates, parseJob{Source: s, Old: &copy})
			}
		}
	}
	if len(candidates) == 0 {
		return j, false, nil
	}
	chosen, err := fairJob(ctx, tx, "replacement_schedule", candidates)
	if err != nil {
		return j, false, err
	}
	j = replacementJob{Source: chosen[0].Source, Old: *chosen[0].Old, Metadata: metaPaths[chosen[0].Source.Path], Phase: "prepare", CursorOffset: -1}
	_, err = tx.ExecContext(ctx, "INSERT INTO replacement_job VALUES(1,?)", encode(j))
	return j, true, err
}
func enqueueReplacement(ctx context.Context, tx sqlRunner, kind, value string) error {
	if value == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_queue(kind,value) VALUES(?,?)", kind, value)
	return err
}
func replacementRequest(ctx context.Context, tx sqlRunner, id string) error {
	if id == "" {
		return nil
	}
	if err := freezeRequest(ctx, tx, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_requests(id) VALUES(?)", id)
	return err
}
func replacementPair(ctx context.Context, tx sqlRunner, session, request string) error {
	if !(joinKey{session, request}).complete() {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_pairs VALUES(?,?,?,0)", session, request, encode(pairReduction{CursorOffset: -1}))
	return err
}
func saveReplacement(ctx context.Context, tx sqlRunner, j replacementJob) error {
	_, err := tx.ExecContext(ctx, "UPDATE replacement_job SET state=? WHERE id=1", encode(j))
	return err
}
func (e *Engine) replacementStep(ctx context.Context, tx sqlRunner, j *replacementJob, d discovery, old map[string]source, opts AdvanceOptions, stats *ScanStats) error {
	n := max(1, min(opts.MaxLines, 1000))
	if (j.Phase == "parse" || j.Phase == "reparse") && j.Source.Cursor > 0 {
		if current, ok := replacementObserved(*j, d); ok && needsReplacement(ctx, current, j.Source) {
			beginReplacementRebase(j, current)
		}
	}
	if j.Rebasing {
		if err := rebaseReplacement(ctx, tx, j, n); err != nil {
			return err
		}
		if err := saveReplacement(ctx, tx, *j); err != nil {
			return err
		}
		return replacementProgress(ctx, tx, *j, d, stats, false, old)
	}
	if j.ReconcileOnly && !j.Suspended && j.Phase == "pairs" {
		return e.replacementPairScanStep(ctx, tx, j, d, old, opts, stats)
	}
	switch j.Phase {
	case "prepare":
		for j.Cleanup < len(replacementScratch) {
			table := replacementScratch[j.Cleanup]
			res, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE rowid IN (SELECT rowid FROM "+table+" LIMIT ?)", n)
			if err != nil {
				return err
			}
			count, _ := res.RowsAffected()
			if count > 0 {
				break
			}
			j.Cleanup++
		}
		if j.Cleanup == len(replacementScratch) {
			if _, err := tx.ExecContext(ctx, "UPDATE replacement_publication SET active=1 WHERE id=1"); err != nil {
				return err
			}
			j.Phase = "parse"
			if j.ReconcileOnly {
				j.Phase = "capture"
			}
		}
	case "rebase":
		if err := rebaseReplacement(ctx, tx, j, n); err != nil {
			return err
		}
	case "parse", "reparse":
		current, ok := replacementObserved(*j, d)
		if !ok {
			return fmt.Errorf("replacement-source-unavailable")
		}
		current.Cursor = j.Source.Cursor
		current.Header = j.Source.Header
		job := parseJob{Source: current, Limits: opts}
		if j.Source.Cursor > 0 {
			copy := j.Source
			job.Old = &copy
		}
		if j.Metadata {
			r := parseMetadataSource(ctx, job)
			if r.Err != nil {
				return r.Err
			}
			if r.Reset && j.Source.Cursor > 0 {
				return fmt.Errorf("replacement-source-changed")
			}
			for _, ref := range r.Records {
				if _, err := tx.ExecContext(ctx, "INSERT INTO replacement_rows VALUES(?,'metadata',?)", ref.Offset, encode(ref.ClaudeMetadataRecord)); err != nil {
					return err
				}
			}
			for _, o := range r.Independent {
				if _, err := tx.ExecContext(ctx, "INSERT INTO replacement_rows VALUES(?,'independent',?)", o.Offset, encode(o.Observation)); err != nil {
					return err
				}
			}
			stats.committedBytes += r.CommittedBytes
			j.Source = r.Source
			if err := replacementDiagnostics(ctx, tx, r.Diagnostics, true); err != nil {
				return err
			}
		} else {
			r := parseSource(ctx, job)
			if r.Err != nil {
				return r.Err
			}
			if r.Reset && j.Source.Cursor > 0 {
				return fmt.Errorf("replacement-source-changed")
			}
			for _, o := range r.Observations {
				if _, err := tx.ExecContext(ctx, "INSERT INTO replacement_rows VALUES(?,'observation',?)", o.Offset, encode(o)); err != nil {
					return err
				}
			}
			stats.committedBytes += r.Stats.committedBytes
			r.Source.IngestionReadError = false
			j.Source = r.Source
			if err := replacementDiagnostics(ctx, tx, r.Diagnostics, false); err != nil {
				return err
			}
		}
		if j.Source.Cursor >= j.Source.Meta.Size || j.Source.IncompleteTail {
			if j.Phase == "reparse" {
				j.Phase = "recapture"
			} else {
				j.Phase = "capture"
			}
			j.CursorPath = ""
			j.CursorOffset = -1
		}
	case "capture", "recapture":
		if j.Metadata {
			if err := captureReplacementMetadata(ctx, tx, j, n); err != nil {
				return err
			}
		} else {
			if err := captureReplacementObservations(ctx, tx, j, d, old, n); err != nil {
				return err
			}
		}
		if j.ReconcileOnly && j.Phase == "retire" {
			j.Phase = "expand"
		}
	case "retire":
		if j.Metadata {
			if err := retireReplacementMetadata(ctx, tx, j, n); err != nil {
				return err
			}
		} else {
			res, err := tx.ExecContext(ctx, "DELETE FROM observations WHERE path=? AND offset IN (SELECT offset FROM observations WHERE path=? ORDER BY offset LIMIT ?)", j.Source.Path, j.Source.Path, n)
			if err != nil {
				return err
			}
			count, _ := res.RowsAffected()
			if count == 0 {
				j.Phase = "install"
				j.CursorOffset = -1
			}
		}
	case "install":
		rows, err := tx.QueryContext(ctx, "SELECT offset,kind,fact FROM replacement_rows WHERE offset>? ORDER BY offset LIMIT ?", j.CursorOffset, n)
		if err != nil {
			return err
		}
		type item struct {
			offset    int64
			kind, raw string
		}
		page := []item{}
		bytes := int64(0)
		for rows.Next() {
			var x item
			if err = rows.Scan(&x.offset, &x.kind, &x.raw); err != nil {
				rows.Close()
				return err
			}
			if len(page) > 0 && bytes+int64(len(x.raw)) > opts.MaxBytes {
				break
			}
			page = append(page, x)
			bytes += int64(len(x.raw))
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(page) == 0 {
			table := "sources"
			if j.Metadata {
				table = "claude_metadata_sources"
			}
			if _, err = tx.ExecContext(ctx, "UPDATE "+table+" SET state=? WHERE path=?", encode(j.Source), j.Source.Path); err != nil {
				return err
			}
			j.Phase = "expand"
			break
		}
		for _, x := range page {
			switch x.kind {
			case "observation":
				var o observation
				if err = decode(x.raw, &o); err != nil {
					return err
				}
				ev := o.Event
				if _, err = tx.ExecContext(ctx, "INSERT INTO observations(path,offset,primary_key,fingerprint,session,agent,cwd,fact) VALUES(?,?,?,?,?,?,?,?)", o.Path, o.Offset, o.Key, o.FP, str(ev.SessionID), ev.Agent, str(ev.Cwd), encode(ev)); err != nil {
					return err
				}
				if err = indexClaudeObservation(ctx, tx, o.Path, o.Offset, ev); err != nil {
					return err
				}
				if err = enqueueReplacement(ctx, tx, "primary_key", o.Key); err != nil {
					return err
				}
				if err = enqueueReplacement(ctx, tx, "fingerprint", o.FP); err != nil {
					return err
				}
			case "independent":
				var o operationObservation
				if err = decode(x.raw, &o); err != nil {
					return err
				}
				if err = storeIndependent(ctx, tx, j.Source.Path, sourceReadPath(j.Source), x.offset, o, j.Source.Workspace, j.Source.Aliases...); err != nil {
					return err
				}
			case "metadata":
				var rec ClaudeMetadataRecord
				if err = decode(x.raw, &rec); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "INSERT INTO claude_metadata_records VALUES(?,?,?,?,?,?,?)", j.Source.Path, x.offset, rec.WriterID, rec.Sequence, rec.SessionID, rec.RequestID, encode(rec)); err != nil {
					return err
				}
				if err = changeReplacementMetadataCount(ctx, tx, rec, 1); err != nil {
					return err
				}
				if err = replacementPair(ctx, tx, str(rec.SessionID), str(rec.RequestID)); err != nil {
					return err
				}
				if err = enqueueReplacement(ctx, tx, "writer", encode([]any{rec.WriterID, rec.Sequence})); err != nil {
					return err
				}
			}
			j.CursorOffset = x.offset
		}
	case "expand":
		done, err := expandReplacement(ctx, tx, n)
		if err != nil {
			return err
		}
		if done {
			j.Phase = "normalize"
		}
	case "normalize":
		working := make(map[string]source, len(old))
		for p, s := range old {
			working[p] = s
		}
		if !j.Metadata {
			working[j.Source.Path] = j.Source
		}
		done, err := normalizeReplacement(ctx, tx, working, d, n, opts.MaxBytes)
		if err != nil {
			return err
		}
		if done {
			j.Phase = "aliases"
		}
	case "aliases":
		done, err := aliasReplacement(ctx, tx, n, false)
		if err != nil {
			return err
		}
		if done {
			j.Phase = "missing-aliases"
		}
	case "missing-aliases":
		done, err := aliasReplacement(ctx, tx, n, true)
		if err != nil {
			return err
		}
		if done {
			j.Phase = "retire-requests"
			j.CursorPath, j.CursorRequest = "", ""
		}
	case "retire-requests":
		var id string
		err := tx.QueryRowContext(ctx, "SELECT id FROM replacement_requests WHERE done=0 ORDER BY id LIMIT 1").Scan(&id)
		if err == sql.ErrNoRows {
			j.Phase = "reduce"
			break
		}
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT session_id,request_id FROM claude_request_keys WHERE request=? AND (session_id>? OR (session_id=? AND request_id>?)) ORDER BY session_id,request_id LIMIT ?", id, j.CursorPath, j.CursorPath, j.CursorRequest, n)
		if err != nil {
			return err
		}
		pairs := []joinKey{}
		for rows.Next() {
			var k joinKey
			if err = rows.Scan(&k.Session, &k.Request); err != nil {
				rows.Close()
				return err
			}
			pairs = append(pairs, k)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, k := range pairs {
			if err = replacementPair(ctx, tx, k.Session, k.Request); err != nil {
				return err
			}
			j.CursorPath, j.CursorRequest = k.Session, k.Request
		}
		if len(pairs) == 0 {
			if err = removePrice(ctx, tx, id); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM selected_requests WHERE id=?", id); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE replacement_requests SET done=1 WHERE id=?", id); err != nil {
				return err
			}
			j.CursorPath, j.CursorRequest = "", ""
		}
	case "reduce":
		done, err := e.reduceReplacementBatch(ctx, tx, j, opts)
		if err != nil {
			return err
		}
		if done {
			j.Phase = "pairs"
		}
	case "pairs":
		done, _, err := reduceReplacementPairs(ctx, tx, n)
		if err != nil {
			return err
		}
		if done {
			j.Phase = "publish"
		}
	case "publish":
		current, ok := replacementObserved(*j, d)
		if !j.ReconcileOnly && !ok {
			return fmt.Errorf("replacement-source-unavailable")
		}
		if !j.ReconcileOnly && current.Meta != j.Source.Meta {
			// Working data may already be changed. Keep frozen published facts
			// and affected keys, discard only obsolete staged calculations.
			beginReplacementRebase(j, current)
			if err := saveReplacement(ctx, tx, *j); err != nil {
				return err
			}
			return replacementProgress(ctx, tx, *j, d, stats, false, old)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE replacement_publication SET active=0 WHERE id=1; DELETE FROM replacement_pending_paths WHERE path=?; DELETE FROM replacement_job WHERE id=1;", j.Old.Path); err != nil {
			return err
		}
		return replacementProgress(ctx, tx, *j, d, stats, true, old)
	}
	if err := saveReplacement(ctx, tx, *j); err != nil {
		return err
	}
	return replacementProgress(ctx, tx, *j, d, stats, false, old)
}

const (
	replacementPairScanReserveLines = int64(5)
	// Validated IDs/metadata lines and the 64 KiB retained-ref cap bound pair state size.
	replacementPairScanReserveBytes = int64(1 << 20)

	replacementPairFinalizeReserveLines = int64(7)
	replacementPairFinalizeReserveBytes = int64(1 << 20)
)

// The schema makes both cursor columns NOT NULL; this tuple range is the lexicographic (session,request) primary-key order without the OR/temp-sort plan.
const replacementPairFinalizeCandidateSQL = `WITH next_pair AS (
	SELECT p.session,p.request,p.state,p.done
	FROM replacement_pairs p
	WHERE (p.session,p.request)>(?,?)
	ORDER BY p.session,p.request LIMIT 1
) SELECT p.session,p.request,p.state,p.done,
	CASE WHEN p.done=1 THEN 1 WHEN json_extract(p.state,'$.Scanned')=1 AND json_extract(p.state,'$.Count')=0
		AND coalesce(json_extract(p.state,'$.PriceRequest'),'')=''
		AND NOT EXISTS (SELECT 1 FROM claude_request_keys r WHERE r.session_id=p.session AND r.request_id=p.request AND r.request>coalesce(json_extract(p.state,'$.PriceRequest'),''))
		AND k.state IS NULL THEN 1 ELSE 0 END AS eligible
	FROM next_pair p
	LEFT JOIN claude_metadata_key_state k ON k.session_id=p.session AND k.request_id=p.request
	WHERE length(p.session)<=256 AND length(p.request)<=256 AND length(p.state)<=?`

func (e *Engine) replacementPairScanStep(ctx context.Context, tx sqlRunner, j *replacementJob, d discovery, old map[string]source, opts AdvanceOptions, stats *ScanStats) error {
	lineBudget := int64(opts.MaxLines)
	byteBudget := opts.MaxBytes
	pageSize := max(1, min(opts.MaxLines, 1000))
	done, firstWork, err := reduceReplacementPairs(ctx, tx, pageSize)
	if err != nil {
		return err
	}
	if done {
		j.Phase = "publish"
	} else {
		usedLines, usedBytes := firstWork.lineUnits(), firstWork.Bytes
		if firstWork.Eligible && firstWork.Records == 0 && usedLines < lineBudget && usedBytes < byteBudget {
			for {
				if err = ctx.Err(); err != nil {
					return err
				}
				remainingLines := lineBudget - usedLines
				remainingBytes := byteBudget - usedBytes
				if remainingLines < replacementPairScanReserveLines || remainingBytes < replacementPairScanReserveBytes {
					break
				}

				// Reserve the full bounded empty-pair dispatch before selecting or probing another pair.
				usedLines++ // dispatch
				var session, request string
				var stateBytes int64
				var scanned int
				err = tx.QueryRowContext(ctx, `WITH next_pair AS (
					SELECT session,request,length(state) AS state_bytes,coalesce(json_extract(state,'$.Scanned'),0) AS scanned
					FROM replacement_pairs WHERE done=0 ORDER BY json_extract(state,'$.Scanned'),session,request LIMIT 1
				) SELECT session,request,state_bytes,scanned FROM next_pair WHERE length(session)<=256 AND length(request)<=256 AND state_bytes<=?`, replacementPairScanReserveBytes).Scan(&session, &request, &stateBytes, &scanned)
				usedLines++ // candidate SQL
				if err == sql.ErrNoRows {
					break
				}
				if err != nil {
					return err
				}
				usedLines++ // candidate pair row
				keyBytes := int64(len(session) + len(request))
				usedBytes += keyBytes + 16
				if scanned != 0 || stateBytes < 0 || stateBytes > replacementPairScanReserveBytes {
					break
				}
				plannedBytes := 2*stateBytes + 3*keyBytes + 32
				if plannedBytes > replacementPairScanReserveBytes {
					break
				}

				var found int
				probeErr := tx.QueryRowContext(ctx, "SELECT 1 FROM claude_metadata_records WHERE session_id=? AND request_id=? LIMIT 1", session, request).Scan(&found)
				usedLines++ // bounded probe SQL
				usedBytes += keyBytes
				if probeErr == nil {
					usedLines++ // at most one probe row
					usedBytes += 8
					break
				}
				if probeErr != sql.ErrNoRows {
					return probeErr
				}

				result, updateErr := tx.ExecContext(ctx, "UPDATE replacement_pairs SET state=json_set(state,'$.Scanned',json('true')) WHERE session=? AND request=? AND done=0", session, request)
				if updateErr != nil {
					return updateErr
				}
				usedLines++ // bounded state write
				usedBytes += 2*stateBytes + keyBytes + 8
				changed, updateErr := result.RowsAffected()
				if updateErr != nil {
					return updateErr
				}
				if changed != 1 {
					return fmt.Errorf("replacement-pair-state-changed")
				}
				if usedLines >= lineBudget || usedBytes >= byteBudget {
					break
				}
			}
		}
		if (firstWork.Eligible || firstWork.EmptyFinalization) && firstWork.Records == 0 && usedLines < lineBudget && usedBytes < byteBudget {
			startSession, startRequest := "", ""
			if firstWork.EmptyFinalization {
				startSession, startRequest = firstWork.Session, firstWork.Request
			}
			if err = coalesceEmptyScannedPairs(ctx, tx, lineBudget, byteBudget, startSession, startRequest, &usedLines, &usedBytes); err != nil {
				return err
			}
		}
	}
	if err = saveReplacement(ctx, tx, *j); err != nil {
		return err
	}
	return replacementProgress(ctx, tx, *j, d, stats, false, old)
}

func coalesceEmptyScannedPairs(ctx context.Context, tx sqlRunner, lineBudget, byteBudget int64, lastSession, lastRequest string, usedLines, usedBytes *int64) error {
	for {
		if lineBudget-*usedLines < replacementPairFinalizeReserveLines || byteBudget-*usedBytes < replacementPairFinalizeReserveBytes {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		*usedLines++ // dispatch reservation
		var session, request, raw string
		var done, eligible int
		err := tx.QueryRowContext(ctx, replacementPairFinalizeCandidateSQL, lastSession, lastRequest, replacementPairFinalizeReserveBytes/8).Scan(&session, &request, &raw, &done, &eligible)
		*usedLines++ // candidate selector
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		*usedLines++    // candidate row
		*usedLines += 2 // request-key and metadata-key probes are bounded by their pair indexes
		keyBytes := int64(len(session) + len(request))
		stateBytes := int64(len(raw))
		plannedBytes := 2*stateBytes + 3*keyBytes + 16
		*usedBytes += plannedBytes
		if plannedBytes > replacementPairFinalizeReserveBytes {
			return fmt.Errorf("replacement-pair-finalize-reservation-exceeded")
		}
		if done == 1 {
			lastSession, lastRequest = session, request
			continue
		}
		if done != 0 || eligible != 1 {
			return nil
		}
		var state pairReduction
		if err = decode(raw, &state); err != nil {
			return err
		}
		if !state.Scanned || state.Count != 0 || state.PriceRequest != "" || len(state.Refs) != 0 || state.Bytes != 0 {
			return fmt.Errorf("replacement-empty-pair-state-invalid")
		}

		if err = ctx.Err(); err != nil {
			return err
		}
		// Eligible rows have no metadata facts, request keys, or old key state, so finalizing them cannot change metadata aggregates.
		result, err := tx.ExecContext(ctx, "UPDATE replacement_pairs SET done=1 WHERE session=? AND request=? AND done=0", session, request)
		*usedLines++ // pair completion write
		if err != nil {
			return err
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if updated != 1 {
			return fmt.Errorf("replacement-pair-state-changed")
		}
		*usedLines++ // completed pair row
		lastSession, lastRequest = session, request
	}
}

func replacementObserved(j replacementJob, d discovery) (source, bool) {
	list := d.Sources
	if j.Metadata {
		list = d.MetadataSources
	}
	for _, s := range list {
		if s.Path == j.Source.Path {
			return s, true
		}
	}
	return source{}, false
}
func replacementDiagnostics(ctx context.Context, tx sqlRunner, diagnostics []Diagnostic, metadata bool) error {
	table := "diagnostics"
	if metadata {
		table = "claude_metadata_diagnostics"
	}
	for _, diag := range diagnostics {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+table+" VALUES(?,?,?)", diag.Path, diag.Offset, diag.Code); err != nil {
			return err
		}
	}
	return nil
}
func replacementProgressDiagnostics(previous []Diagnostic, current discovery, readErrors []Diagnostic) []Diagnostic {
	// Preserve paths until discovery and ingestion origins have been deduplicated.
	details := scopedDiagnosticDetails(current)
	refreshed := safeDiagnostics(details)
	currentCodes := make(map[string]bool, len(refreshed))
	for _, diagnostic := range refreshed {
		currentCodes[diagnostic.Code] = true
	}
	preserved := make([]Diagnostic, 0, len(previous))
	for _, diagnostic := range previous {
		if diagnostic.Code == "unreadable-source" || currentCodes[diagnostic.Code] || replacementDiscoveryDiagnostic(diagnostic.Code) {
			continue
		}
		// Parser, metadata, and operational diagnostics are not rebuilt by every
		// replacement step, so retain them until a fresh value supersedes them.
		preserved = append(preserved, diagnostic)
	}
	unreadable := []Diagnostic{}
	seenUnreadable := map[string]bool{}
	addUnreadable := func(diagnostic Diagnostic) {
		if diagnostic.Path != "" {
			if seenUnreadable[diagnostic.Path] {
				return
			}
			seenUnreadable[diagnostic.Path] = true
		}
		unreadable = append(unreadable, diagnostic)
	}
	for _, diagnostic := range details {
		if diagnostic.Code == "unreadable-source" {
			addUnreadable(diagnostic)
		}
	}
	for _, diagnostic := range readErrors {
		addUnreadable(diagnostic)
	}
	for _, diagnostic := range refreshed {
		if diagnostic.Code != "unreadable-source" {
			preserved = append(preserved, diagnostic)
		}
	}
	return safeDiagnostics(append(preserved, unreadable...))
}

func replacementDiscoveryDiagnostic(code string) bool {
	switch code {
	case "discovery-incomplete", "symlink-outside-root", "unreadable-directory", "missing-root", "agent-alias-conflict", "workspace-alias-conflict", "no-history-sources":
		return true
	default:
		return false
	}
}

func replacementProgress(ctx context.Context, tx sqlRunner, j replacementJob, d discovery, stats *ScanStats, published bool, previousSources map[string]source) error {
	state := UpdateState{Diagnostics: []Diagnostic{}}
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='update_state'").Scan(&raw)
	if err == nil {
		if err = decode(raw, &state); err != nil {
			return err
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	now := time.Now().UTC()
	if state.StartedAt == nil {
		state.StartedAt = &now
	}
	state.UpdatedAt = &now
	state.BytesCommitted += stats.committedBytes
	state.FilesCompleted = 0
	state.FilesPending = 0
	readErrorPaths := map[string]Diagnostic{}
	for path, prior := range previousSources {
		if prior.IngestionReadError {
			readErrorPaths[path] = Diagnostic{Code: "unreadable-source", Path: path}
		}
	}
	for _, list := range [][]source{d.Sources, d.MetadataSources} {
		for _, s := range list {
			table := "sources"
			if s.Agent == "cloud-usage-v2" || s.Agent == "claude-metadata" || s.Agent == "cloud-usage-metadata" {
				table = "claude_metadata_sources"
			}
			var saved string
			var prior source
			err := tx.QueryRowContext(ctx, "SELECT state FROM "+table+" WHERE path=?", s.Path).Scan(&saved)
			if err == nil {
				if err = decode(saved, &prior); err != nil {
					return err
				}
			} else if err != sql.ErrNoRows {
				return err
			}
			if table == "sources" {
				delete(readErrorPaths, s.Path)
				if err == nil && prior.IngestionReadError {
					readErrorPaths[s.Path] = Diagnostic{Code: "unreadable-source", Path: s.Path}
				}
			}
			if err == nil && sourceComplete(prior, s) && (s.Path != j.Source.Path || published) {
				state.FilesCompleted++
			} else {
				state.FilesPending++
			}
		}
	}
	if !published && state.FilesPending == 0 {
		state.FilesPending = 1
	}
	var pending int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM replacement_pending_paths").Scan(&pending); err != nil {
		return err
	}
	if published {
		state.FilesPending += pending
	}
	readErrors := make([]Diagnostic, 0, len(readErrorPaths))
	for _, diagnostic := range readErrorPaths {
		readErrors = append(readErrors, diagnostic)
	}
	state.Diagnostics = replacementProgressDiagnostics(state.Diagnostics, d, readErrors)
	failed := incompleteDiscovery(d)
	for _, diagnostic := range readErrors {
		if failureCode(diagnostic.Code) {
			failed = true
			break
		}
	}
	state.Complete = published && state.FilesPending == 0 && !failed
	state.Phase = "initializing"
	if state.LastSuccessAt != nil {
		state.Phase = "updating"
	}
	if failed {
		state.Phase = "failed"
	} else if state.Complete {
		state.Phase = "ready"
		state.LastSuccessAt = &now
	}
	return setting(ctx, tx, "update_state", state)
}
