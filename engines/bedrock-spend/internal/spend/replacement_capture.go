package spend

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
)

func captureReplacementObservations(ctx context.Context, tx sqlRunner, j *replacementJob, d discovery, sources map[string]source, n int) error {
	paths := []string{j.Source.Path}
	newGraph := make(map[string]source, len(sources))
	for p, s := range sources {
		newGraph[p] = s
	}
	newGraph[j.Source.Path] = j.Source
	for _, graph := range []map[string]source{sources, newGraph} {
		sessions := sessionPaths(graph)
		for p := range graph {
			seen := map[string]bool{}
			for at := p; at != "" && !seen[at]; {
				seen[at] = true
				if at == j.Source.Path {
					paths = append(paths, p)
					break
				}
				s, ok := graph[at]
				if !ok {
					break
				}
				parent := str(meta(s.Header["parentSession"]))
				at = sessions[parent]
				if at == "" && parent != "" {
					at = canonical(parent)
				}
			}
		}
	}
	paths = unique(paths)
	sort.Strings(paths)
	args := []any{}
	for _, p := range paths {
		args = append(args, p)
	}
	args = append(args, j.Source.Path, j.CursorPath, j.CursorPath, j.CursorOffset, n)
	query := `SELECT path,offset,primary_key,fingerprint FROM observations WHERE (path IN (` + placeholders(len(paths)) + `) OR (agent,session) IN (SELECT agent,session FROM observations WHERE path=? AND session<>'')) AND (path>? OR (path=? AND offset>?)) ORDER BY path,offset LIMIT ?`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	type ref struct {
		path, key, fp string
		offset        int64
	}
	page := []ref{}
	for rows.Next() {
		var x ref
		if err = rows.Scan(&x.path, &x.offset, &x.key, &x.fp); err != nil {
			rows.Close()
			return err
		}
		page = append(page, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, x := range page {
		if err = enqueueReplacement(ctx, tx, "primary_key", x.key); err != nil {
			return err
		}
		if err = enqueueReplacement(ctx, tx, "fingerprint", x.fp); err != nil {
			return err
		}
		var request string
		err = tx.QueryRowContext(ctx, "SELECT request FROM request_members WHERE path=? AND offset=?", x.path, x.offset).Scan(&request)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			if err = replacementRequest(ctx, tx, request); err != nil {
				return err
			}
		}
		j.CursorPath = x.path
		j.CursorOffset = x.offset
	}
	if len(page) == 0 {
		j.Phase = "retire"
		j.CursorOffset = -1
	}
	return nil
}
func captureReplacementMetadata(ctx context.Context, tx sqlRunner, j *replacementJob, n int) error {
	if j.Source.Agent == "cloud-usage-v2" {
		if j.Frozen {
			j.Phase = "retire"
			j.CursorOffset = -1
			return nil
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO replacement_frozen_independent SELECT i.* FROM independent_observations i WHERE i.path=? AND NOT EXISTS(SELECT 1 FROM replacement_frozen_independent f WHERE f.path=i.path AND f.offset=i.offset) ORDER BY i.offset LIMIT ?`, j.Source.Path, n)
		if err != nil {
			return err
		}
		count, _ := res.RowsAffected()
		if count == 0 {
			j.Phase = "retire"
			j.CursorOffset = -1
			j.Frozen = true
			return nil
		}
		return tx.QueryRowContext(ctx, "SELECT max(offset) FROM replacement_frozen_independent WHERE path=?", j.Source.Path).Scan(&j.CursorOffset)
	}
	rows, err := tx.QueryContext(ctx, "SELECT offset,fact FROM claude_metadata_records WHERE path=? AND offset>? ORDER BY offset LIMIT ?", j.Source.Path, j.CursorOffset, n)
	if err != nil {
		return err
	}
	type item struct {
		offset int64
		raw    string
	}
	page := []item{}
	for rows.Next() {
		var x item
		if err = rows.Scan(&x.offset, &x.raw); err != nil {
			rows.Close()
			return err
		}
		page = append(page, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, x := range page {
		var rec ClaudeMetadataRecord
		if err = decode(x.raw, &rec); err != nil {
			return err
		}
		if err = replacementPair(ctx, tx, str(rec.SessionID), str(rec.RequestID)); err != nil {
			return err
		}
		if err = enqueueReplacement(ctx, tx, "writer", encode([]any{rec.WriterID, rec.Sequence})); err != nil {
			return err
		}
		j.CursorOffset = x.offset
	}
	if len(page) == 0 {
		j.Phase = "retire"
		j.CursorOffset = -1
	}
	return nil
}
func changeReplacementMetadataCount(ctx context.Context, tx sqlRunner, r ClaudeMetadataRecord, sign int64) error {
	s, err := metadataSummary(ctx, tx)
	if err != nil {
		return err
	}
	s.Records += sign
	if recordKey(r).complete() {
		s.JoinableRecords += sign
	} else {
		s.UnjoinableRecords += sign
	}
	return setting(ctx, tx, "claude_metadata_summary", s)
}
func retireReplacementMetadata(ctx context.Context, tx sqlRunner, j *replacementJob, n int) error {
	table := "claude_metadata_records"
	if j.Source.Agent == "cloud-usage-v2" {
		table = "independent_observations"
	}
	if table == "claude_metadata_records" {
		rows, err := tx.QueryContext(ctx, "SELECT fact FROM "+table+" WHERE path=? ORDER BY offset LIMIT ?", j.Source.Path, n)
		if err != nil {
			return err
		}
		refs := []ClaudeMetadataRecord{}
		for rows.Next() {
			var raw string
			var r ClaudeMetadataRecord
			if err = rows.Scan(&raw); err != nil {
				rows.Close()
				return err
			}
			if err = decode(raw, &r); err != nil {
				rows.Close()
				return err
			}
			refs = append(refs, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, r := range refs {
			if err = changeReplacementMetadataCount(ctx, tx, r, -1); err != nil {
				return err
			}
		}
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE path=? AND offset IN (SELECT offset FROM "+table+" WHERE path=? ORDER BY offset LIMIT ?)", j.Source.Path, j.Source.Path, n)
	if err != nil {
		return err
	}
	count, _ := res.RowsAffected()
	if count == 0 {
		j.Phase = "install"
		j.CursorOffset = -1
	}
	return nil
}
func expandReplacement(ctx context.Context, tx sqlRunner, n int) (bool, error) {
	var kind, value, path string
	var offset int64
	err := tx.QueryRowContext(ctx, "SELECT kind,value,cursor_path,cursor_offset FROM replacement_queue WHERE done=0 ORDER BY kind,value LIMIT 1").Scan(&kind, &value, &path, &offset)
	if err == sql.ErrNoRows {
		return expandPairRequests(ctx, tx, n)
	}
	if err != nil {
		return false, err
	}
	if kind == "writer" {
		var ids []any
		if err = decode(value, &ids); err != nil {
			return false, err
		}
		rows, err := tx.QueryContext(ctx, "SELECT path,offset,session_id,request_id FROM claude_metadata_records WHERE writer_id=? AND sequence=? AND (path>? OR (path=? AND offset>?)) ORDER BY path,offset LIMIT ?", ids[0], ids[1], path, path, offset, n)
		if err != nil {
			return false, err
		}
		type item struct {
			path             string
			offset           int64
			session, request *string
		}
		page := []item{}
		for rows.Next() {
			var x item
			if err = rows.Scan(&x.path, &x.offset, &x.session, &x.request); err != nil {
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
			if err = replacementPair(ctx, tx, str(x.session), str(x.request)); err != nil {
				return false, err
			}
			path = x.path
			offset = x.offset
		}
		_, err = tx.ExecContext(ctx, "UPDATE replacement_queue SET cursor_path=?,cursor_offset=?,done=? WHERE kind=? AND value=?", path, offset, len(page) == 0, kind, value)
		return false, err
	}
	if kind != "primary_key" && kind != "fingerprint" {
		return false, fmt.Errorf("unsupported replacement queue kind")
	}
	if kind == "primary_key" {
		if err = replacementRequest(ctx, tx, value); err != nil {
			return false, err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT path,offset,primary_key,fingerprint FROM observations WHERE "+kind+"=? AND (path>? OR (path=? AND offset>?)) ORDER BY path,offset LIMIT ?", value, path, path, offset, n)
	if err != nil {
		return false, err
	}
	type ref struct {
		path, key, fp string
		offset        int64
	}
	page := []ref{}
	for rows.Next() {
		var x ref
		if err = rows.Scan(&x.path, &x.offset, &x.key, &x.fp); err != nil {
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
		var a, b *string
		keyErr := tx.QueryRowContext(ctx, "SELECT session_id,request_id FROM claude_observation_keys WHERE path=? AND offset=?", x.path, x.offset).Scan(&a, &b)
		if keyErr != nil && keyErr != sql.ErrNoRows {
			return false, keyErr
		}
		if keyErr == nil {
			if err = replacementPair(ctx, tx, str(a), str(b)); err != nil {
				return false, err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_facts(path,offset,key,fp) VALUES(?,?,?,?)", x.path, x.offset, x.key, x.fp); err != nil {
			return false, err
		}
		if err = enqueueReplacement(ctx, tx, "primary_key", x.key); err != nil {
			return false, err
		}
		if err = enqueueReplacement(ctx, tx, "fingerprint", x.fp); err != nil {
			return false, err
		}
		var id string
		err = tx.QueryRowContext(ctx, "SELECT request FROM request_members WHERE path=? AND offset=?", x.path, x.offset).Scan(&id)
		if err != nil && err != sql.ErrNoRows {
			return false, err
		}
		if err == nil {
			if err = replacementRequest(ctx, tx, id); err != nil {
				return false, err
			}
		}
		path = x.path
		offset = x.offset
	}
	_, err = tx.ExecContext(ctx, "UPDATE replacement_queue SET cursor_path=?,cursor_offset=?,done=? WHERE kind=? AND value=?", path, offset, len(page) == 0, kind, value)
	return false, err
}
func queueRequestPairs(ctx context.Context, tx sqlRunner, id string) error {
	rows, err := tx.QueryContext(ctx, "SELECT session_id,request_id FROM claude_request_keys WHERE request=?", id)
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
	}
	return nil
}
