package spend

import (
	"context"
	"database/sql"
)

type pairReduction struct {
	CursorPath                  string
	CursorOffset                int64
	LinkPath                    string
	LinkOffset                  int64
	Linked, Expanded, Scanned   bool
	ExpandRequest, PriceRequest string
	Count                       int64
	Semantic                    string
	Conflict, Active            bool
	Refs                        []MetadataReference
	Bytes                       int
}

func expandPairRequests(ctx context.Context, tx sqlRunner, n int) (bool, error) {
	var session, request, raw string
	err := tx.QueryRowContext(ctx, "SELECT session,request,state FROM replacement_pairs WHERE NOT json_extract(state,'$.Expanded') ORDER BY session,request LIMIT 1").Scan(&session, &request, &raw)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	var state pairReduction
	if err = decode(raw, &state); err != nil {
		return false, err
	}
	if !state.Linked {
		rows, err := tx.QueryContext(ctx, "SELECT path,offset,writer_id,sequence FROM claude_metadata_records WHERE session_id=? AND request_id=? AND (path>? OR (path=? AND offset>?)) ORDER BY path,offset LIMIT ?", session, request, state.LinkPath, state.LinkPath, state.LinkOffset, n)
		if err != nil {
			return false, err
		}
		type ref struct {
			path, writer string
			offset, seq  int64
		}
		page := []ref{}
		for rows.Next() {
			var x ref
			if err = rows.Scan(&x.path, &x.offset, &x.writer, &x.seq); err != nil {
				rows.Close()
				return false, err
			}
			page = append(page, x)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		for _, x := range page {
			if err = enqueueReplacement(ctx, tx, "writer", encode([]any{x.writer, x.seq})); err != nil {
				return false, err
			}
			state.LinkPath = x.path
			state.LinkOffset = x.offset
		}
		if len(page) == 0 {
			state.Linked = true
		}
	} else {
		rows, err := tx.QueryContext(ctx, "SELECT request FROM claude_request_keys WHERE session_id=? AND request_id=? AND request>? ORDER BY request LIMIT ?", session, request, state.ExpandRequest, n)
		if err != nil {
			return false, err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return false, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		for _, id := range ids {
			if err = replacementRequest(ctx, tx, id); err != nil {
				return false, err
			}
			if err = enqueueReplacement(ctx, tx, "primary_key", id); err != nil {
				return false, err
			}
			state.ExpandRequest = id
		}
		if len(ids) == 0 {
			state.Expanded = true
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE replacement_pairs SET state=? WHERE session=? AND request=?", encode(state), session, request)
	return false, err
}

type replacementPairWork struct {
	Eligible          bool
	EmptyFinalization bool
	Session           string
	Request           string
	Queries           int64
	Rows              int64
	Records           int64
	Bytes             int64
	Writes            int64
}

func (w replacementPairWork) lineUnits() int64 {
	return 1 + w.Queries + w.Rows + w.Writes
}

func reduceReplacementPairs(ctx context.Context, tx sqlRunner, n int) (bool, replacementPairWork, error) {
	work := replacementPairWork{Queries: 1}
	var session, request, raw string
	err := tx.QueryRowContext(ctx, "SELECT session,request,state FROM replacement_pairs WHERE done=0 ORDER BY json_extract(state,'$.Scanned'),session,request LIMIT 1").Scan(&session, &request, &raw)
	if err == sql.ErrNoRows {
		return true, work, nil
	}
	if err != nil {
		return false, work, err
	}
	work.Rows = 1
	work.Session = session
	work.Request = request
	work.Bytes = int64(len(raw) + len(session) + len(request))
	var state pairReduction
	if err = decode(raw, &state); err != nil {
		return false, work, err
	}
	if !state.Scanned {
		work.Eligible = true
		work.Queries++
		work.Bytes += int64(len(session) + len(request) + 2*len(state.CursorPath) + 16)
		rows, err := tx.QueryContext(ctx, `SELECT r.path,r.offset,r.fact,json_extract(s.state,'$.Stale'),EXISTS(SELECT 1 FROM claude_metadata_records b WHERE b.writer_id=r.writer_id AND b.sequence=r.sequence AND json_remove(b.fact,'$.writer_id','$.sequence','$.captured_at')<>json_remove(r.fact,'$.writer_id','$.sequence','$.captured_at')) FROM claude_metadata_records r JOIN claude_metadata_sources s ON s.path=r.path WHERE r.session_id=? AND r.request_id=? AND (r.path>? OR (r.path=? AND r.offset>?)) ORDER BY r.path,r.offset LIMIT ?`, session, request, state.CursorPath, state.CursorPath, state.CursorOffset, n)
		if err != nil {
			return false, work, err
		}
		page := []MetadataReference{}
		conflicts := []bool{}
		for rows.Next() {
			if err = ctx.Err(); err != nil {
				rows.Close()
				return false, work, err
			}
			var ref MetadataReference
			var raw string
			var reused bool
			if err = rows.Scan(&ref.Path, &ref.Offset, &raw, &ref.Stale, &reused); err != nil {
				rows.Close()
				return false, work, err
			}
			if err = decode(raw, &ref.ClaudeMetadataRecord); err != nil {
				rows.Close()
				return false, work, err
			}
			page = append(page, ref)
			conflicts = append(conflicts, reused)
			work.Rows++
			work.Records++
			work.Bytes += int64(len(raw) + len(encode(ref)))
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, work, err
		}
		for i, ref := range page {
			if err = ctx.Err(); err != nil {
				return false, work, err
			}
			semantic := metadataSemantic(ref.ClaudeMetadataRecord)
			state.Conflict = state.Conflict || conflicts[i] || (state.Semantic != "" && state.Semantic != semantic)
			state.Semantic = semantic
			size := len(encode(ref))
			if len(state.Refs) < 64 && state.Bytes+size <= 65536 {
				state.Refs = append(state.Refs, ref)
				state.Bytes += size
			} else if !ref.Stale && !state.Active && len(state.Refs) > 0 {
				state.Refs[0] = ref
			}
			state.Active = state.Active || !ref.Stale
			state.Count++
			state.CursorPath = ref.Path
			state.CursorOffset = ref.Offset
		}
		if len(page) == 0 {
			state.Scanned = true
		}
		next := encode(state)
		work.Writes = 1
		work.Bytes += int64(len(next) + len(session) + len(request))
		_, err = tx.ExecContext(ctx, "UPDATE replacement_pairs SET state=? WHERE session=? AND request=?", next, session, request)
		return false, work, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT request FROM claude_request_keys WHERE session_id=? AND request_id=? AND request>? ORDER BY request LIMIT ?", session, request, state.PriceRequest, n)
	work.Queries++
	if err != nil {
		return false, work, err
	}
	ids := []string{}
	for rows.Next() {
		if err = ctx.Err(); err != nil {
			rows.Close()
			return false, work, err
		}
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return false, work, err
		}
		ids = append(ids, id)
		work.Rows++
		work.Bytes += int64(len(id))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, work, err
	}
	stats := ScanStats{ClaudeMetadataScan: &ClaudeMetadataScan{}, metadataPairs: map[joinKey]bool{}, metadataRequests: map[string]bool{}}
	for _, id := range ids {
		if err = freezeRequest(ctx, tx, id); err != nil {
			return false, work, err
		}
		if err = reconcileClaudeRequest(ctx, tx, id, &stats); err != nil {
			return false, work, err
		}
		if err = repriceClaudeRequest(ctx, tx, id, &stats); err != nil {
			return false, work, err
		}
		state.PriceRequest = id
	}
	if len(ids) > 0 {
		_, err = tx.ExecContext(ctx, "UPDATE replacement_pairs SET state=? WHERE session=? AND request=?", encode(state), session, request)
		if err == nil {
			work.Writes++
			work.Bytes += int64(len(encode(state)) + len(session) + len(request))
		}
		return false, work, err
	}
	work.EmptyFinalization = state.Count == 0 && state.PriceRequest == "" && len(state.Refs) == 0 && state.Bytes == 0
	summary, err := metadataSummary(ctx, tx)
	work.Queries++
	if err != nil {
		return false, work, err
	}
	work.Rows++
	work.Bytes += int64(len(encode(summary)))
	prior := metadataKeyState{}
	var saved string
	err = tx.QueryRowContext(ctx, "SELECT state FROM claude_metadata_key_state WHERE session_id=? AND request_id=?", session, request).Scan(&saved)
	work.Queries++
	if err == nil {
		work.Rows++
		work.Bytes += int64(len(saved))
		if err = decode(saved, &prior); err != nil {
			return false, work, err
		}
		changeMetadataKeyCounts(&summary, prior, -1)
	} else if err != sql.ErrNoRows {
		return false, work, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_diagnostics WHERE code='claude-metadata-unmatched' AND (path,offset) IN (SELECT path,offset FROM claude_metadata_records WHERE session_id=? AND request_id=?)", session, request); err != nil {
		return false, work, err
	}
	work.Writes++
	work.Bytes += int64(len(session) + len(request))
	if state.Count == 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_key_state WHERE session_id=? AND request_id=?", session, request)
		work.Writes++
		work.Bytes += int64(len(session) + len(request))
		if err != nil {
			return false, work, err
		}
	} else {
		var count int64
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM claude_request_keys WHERE session_id=? AND request_id=?", session, request).Scan(&count); err != nil {
			return false, work, err
		}
		work.Queries++
		if count == 0 {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_metadata_diagnostics(path,offset,code) SELECT path,offset,'claude-metadata-unmatched' FROM claude_metadata_records WHERE session_id=? AND request_id=?", session, request); err != nil {
				return false, work, err
			}
			work.Writes++
			work.Bytes += int64(len(session) + len(request))
		}
		conflict := state.Conflict
		if count > 0 && !conflict {
			var identityConflict bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM claude_request_keys k JOIN claude_request_identity i ON i.request=k.request WHERE k.session_id=? AND k.request_id=? AND i.state='conflict')`, session, request).Scan(&identityConflict); err != nil {
				return false, work, err
			}
			work.Queries++
			conflict = conflict || identityConflict
		}
		if count > 0 && !conflict {
			var evidenceConflict bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM claude_request_keys k JOIN claude_billing_metadata b ON b.request=k.request, json_each(b.state,'$.reasons') reason WHERE k.session_id=? AND k.request_id=? AND reason.value IN ('claude-metadata-provider-conflict','route-evidence-conflict','usage-snapshot-conflict'))`, session, request).Scan(&evidenceConflict); err != nil {
				return false, work, err
			}
			work.Queries++
			conflict = conflict || evidenceConflict
		}
		next := metadataKeyState{Matched: count > 0, Unmatched: count == 0, Ambiguous: count > 1, Conflict: conflict, Stale: !state.Active}
		changeMetadataKeyCounts(&summary, next, 1)
		_, err = tx.ExecContext(ctx, "INSERT INTO claude_metadata_key_state VALUES(?,?,?) ON CONFLICT(session_id,request_id) DO UPDATE SET state=excluded.state", session, request, encode(next))
		work.Writes++
		work.Bytes += int64(len(encode(next)) + len(session) + len(request))
		if err != nil {
			return false, work, err
		}
	}
	if err = setting(ctx, tx, "claude_metadata_summary", summary); err != nil {
		return false, work, err
	}
	work.Writes++
	work.Bytes += int64(len(encode(summary)) + len("claude_metadata_summary"))
	_, err = tx.ExecContext(ctx, "UPDATE replacement_pairs SET done=1 WHERE session=? AND request=?", session, request)
	work.Writes++
	work.Bytes += int64(len(session) + len(request))
	return false, work, err
}
func replacementPairRefs(ctx context.Context, tx sqlRunner, k joinKey) ([]MetadataReference, bool, bool, error) {
	if !replacementActive(ctx, tx) {
		return nil, false, false, nil
	}
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT state FROM replacement_pairs WHERE session=? AND request=?", k.Session, k.Request).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, false, false, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	var state pairReduction
	if err = decode(raw, &state); err != nil {
		return nil, false, false, err
	}
	if !state.Scanned {
		return nil, false, false, nil
	}
	return state.Refs, state.Conflict, true, nil
}
