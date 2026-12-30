package spend

import (
	"context"
	"database/sql"
	"sort"
)

type claudeMemberEvidence struct{ Provider, Model, Route *string }

type metadataKeyState struct{ Matched, Unmatched, Ambiguous, Conflict, Stale bool }

func loadPairRecords(ctx context.Context, tx sqlRunner, k joinKey, stats *ScanStats) ([]MetadataReference, bool, error) {
	if refs, conflict, ready, err := replacementPairRefs(ctx, tx, k); err != nil || ready {
		return refs, conflict, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.path,r.offset,r.fact,json_extract(s.state,'$.Stale'),EXISTS(SELECT 1 FROM claude_metadata_records b WHERE b.writer_id=r.writer_id AND b.sequence=r.sequence AND json_remove(b.fact,'$.writer_id','$.sequence','$.captured_at')<>json_remove(r.fact,'$.writer_id','$.sequence','$.captured_at')) FROM claude_metadata_records r JOIN claude_metadata_sources s ON s.path=r.path WHERE r.session_id=? AND r.request_id=? ORDER BY r.path,r.offset`, k.Session, k.Request)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	refs := []MetadataReference{}
	conflict := false
	semantic := ""
	for rows.Next() {
		var ref MetadataReference
		var raw string
		var reused bool
		if err = rows.Scan(&ref.Path, &ref.Offset, &raw, &ref.Stale, &reused); err != nil {
			return nil, false, err
		}
		if err = decode(raw, &ref.ClaudeMetadataRecord); err != nil {
			return nil, false, err
		}
		stats.ClaudeMetadataScan.RecordsDecoded++
		fact := metadataSemantic(ref.ClaudeMetadataRecord)
		if semantic != "" && semantic != fact {
			conflict = true
		}
		semantic = fact
		conflict = conflict || reused
		refs = append(refs, ref)
	}
	return refs, conflict, rows.Err()
}
func pairRequests(ctx context.Context, tx sqlRunner, k joinKey) ([]string, error) {
	query := "SELECT request FROM claude_request_keys WHERE session_id=? AND request_id=? ORDER BY request"
	if replacementActive(ctx, tx) {
		query += " LIMIT 2"
	}
	rows, err := tx.QueryContext(ctx, query, k.Session, k.Request)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err = rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func loadRequestEvent(ctx context.Context, tx sqlRunner, id string) (Event, error) {
	var raw string
	ev := Event{}
	err := tx.QueryRowContext(ctx, "SELECT event FROM selected_requests WHERE id=?", id).Scan(&raw)
	if err != nil {
		return ev, err
	}
	err = decode(raw, &ev)
	return ev, err
}
func repriceClaudeRequest(ctx context.Context, tx sqlRunner, id string, stats *ScanStats) error {
	ev, err := loadRequestEvent(ctx, tx, id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if err = cachedBillingMetadata(ctx, tx, &ev); err != nil {
		return err
	}
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='pricing_query'").Scan(&raw); err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var q ReportQuery
	if err = decode(raw, &q); err != nil {
		return err
	}
	c, err := loadCatalog(q.Catalog)
	if err != nil {
		return err
	}
	if err = removePrice(ctx, tx, id); err != nil {
		return err
	}
	if err = storePrice(ctx, tx, ev, PriceEvent(ev, c, q)); err != nil {
		return err
	}
	stats.RequestsRepriced++
	return nil
}
func reconcileClaudeRequest(ctx context.Context, tx sqlRunner, id string, stats *ScanStats) error {
	ev, err := loadRequestEvent(ctx, tx, id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if ev.Agent != "claude" {
		return nil
	}
	var identity, memberEvidence string
	var s, r *string
	if err = tx.QueryRowContext(ctx, "SELECT state,session_id,request_id,evidence FROM claude_request_identity WHERE request=?", id).Scan(&identity, &s, &r, &memberEvidence); err != nil {
		return err
	}
	keys := map[joinKey]bool{}
	if err = seedRequestPairs(ctx, tx, id, keys); err != nil {
		return err
	}
	b := BillingMetadata{SchemaVersion: 1, Status: "unknown", SessionID: s, RequestID: r, ProviderEvidence: "unknown", Reasons: []string{}, Records: []MetadataReference{}}
	fatal := false
	ambiguous := false
	recordConflict := false
	active := false
	for _, k := range sortedPairs(keys) {
		refs, conflict, err := loadPairRecords(ctx, tx, k, stats)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			continue
		}
		b.Records = append(b.Records, refs...)
		recordConflict = recordConflict || conflict
		candidates, err := pairRequests(ctx, tx, k)
		if err != nil {
			return err
		}
		ambiguous = ambiguous || len(candidates) > 1
		for _, ref := range refs {
			if !ref.Stale {
				active = true
			}
			if ref.Provider != nil {
				b.Provider = ref.Provider
				b.ProviderEvidence = ref.ProviderEvidence
			}
		}
	}
	if len(b.Records) == 0 {
		if _, err = tx.ExecContext(ctx, "DELETE FROM claude_billing_metadata WHERE request=?", id); err != nil {
			return err
		}
		return nil
	}
	if identity == "conflict" {
		b.Reasons = append(b.Reasons, "claude-metadata-identity-conflict")
		fatal = true
	}
	if identity == "incomplete" {
		b.Reasons = append(b.Reasons, "claude-metadata-identity-incomplete")
	}
	if ambiguous {
		b.Reasons = append(b.Reasons, "claude-metadata-ambiguous-request")
		fatal = true
	}
	if recordConflict {
		b.Reasons = append(b.Reasons, "claude-metadata-record-conflict")
		fatal = true
	}
	// Compare every member, not only the snapshot chosen for usage/ownership.
	members := []claudeMemberEvidence{}
	if err = decode(memberEvidence, &members); err != nil {
		return err
	}
	var catalogBytes []byte
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='pricing_query'").Scan(&raw); err == nil {
		var q ReportQuery
		if err = decode(raw, &q); err != nil {
			return err
		}
		catalogBytes = q.Catalog
	} else if err != sql.ErrNoRows {
		return err
	}
	c, err := loadCatalog(catalogBytes)
	if err != nil {
		return err
	}
	for _, member := range members {
		if str(b.Provider) != "" && str(member.Provider) != "" && providerCategory(str(member.Provider)) != providerCategory(str(b.Provider)) {
			b.Reasons = append(b.Reasons, "claude-metadata-provider-conflict")
			fatal = true
		}
		_, route := modelRoute(str(member.Model), c)
		if str(member.Route) != "" && route != "" && str(member.Route) != route {
			b.Reasons = append(b.Reasons, "route-evidence-conflict")
			fatal = true
		}
	}
	for _, w := range ev.Warnings {
		if w == "snapshot-usage-conflict" || w == "snapshot-metadata-conflict" {
			b.Reasons = append(b.Reasons, "usage-snapshot-conflict")
			fatal = true
		}
	}
	if fatal {
		b.Status = "conflict"
		b.Provider = nil
		b.ProviderEvidence = "unknown"
	} else if identity != "exact" {
		b.Provider = nil
		b.ProviderEvidence = "unknown"
	} else if !active {
		b.Status = "stale"
		b.Provider = nil
		b.ProviderEvidence = "unknown"
		if str(ev.Provider) == "" {
			b.Reasons = append(b.Reasons, "claude-metadata-stale-evidence")
		}
	} else {
		if !active {
			b.Provider = nil
			b.ProviderEvidence = "unknown"
		}
		effective := providerCategory(str(ev.Provider))
		if effective == "" {
			effective = providerCategory(str(b.Provider))
		}
		if effective != "" {
			b.Status = "resolved"
			b.Enriched = str(ev.Provider) == "" && b.Provider != nil
		}
	}
	b.Reasons = unique(b.Reasons)
	_, err = tx.ExecContext(ctx, "INSERT INTO claude_billing_metadata(request,state) VALUES(?,?) ON CONFLICT(request) DO UPDATE SET state=excluded.state", id, encode(b))
	return err
}
func changeMetadataKeyCounts(s *ClaudeMetadataSummary, k metadataKeyState, sign int64) {
	for _, p := range []struct {
		on bool
		n  *int64
	}{{k.Matched, &s.MatchedKeys}, {k.Unmatched, &s.UnmatchedKeys}, {k.Ambiguous, &s.AmbiguousKeys}, {k.Conflict, &s.ConflictKeys}, {k.Stale, &s.StaleKeys}} {
		if p.on {
			*p.n += sign
		}
	}
}
func reconcileClaudeMetadata(ctx context.Context, tx sqlRunner, stats *ScanStats) error {
	if stats.metadataPairs == nil {
		stats.metadataPairs = map[joinKey]bool{}
	}
	if stats.metadataRequests == nil {
		stats.metadataRequests = map[string]bool{}
	}
	if len(stats.metadataPairs)+len(stats.metadataRequests) == 0 {
		return nil
	}
	if stats.ClaudeMetadataScan == nil {
		stats.ClaudeMetadataScan = &ClaudeMetadataScan{}
	}
	summary, err := metadataSummary(ctx, tx)
	if err != nil {
		return err
	}
	// Selected requests with conflicting multiple keys pull all of their partner
	// keys into the invalidation component. No whole-corpus reselection occurs.
	visited := map[joinKey]bool{}
	for {
		pending := false
		for _, k := range sortedPairs(stats.metadataPairs) {
			if visited[k] {
				continue
			}
			visited[k] = true
			pending = true
			ids, err := pairRequests(ctx, tx, k)
			if err != nil {
				return err
			}
			for _, id := range ids {
				stats.metadataRequests[id] = true
				if err = seedRequestPairs(ctx, tx, id, stats.metadataPairs); err != nil {
					return err
				}
			}
		}
		if !pending {
			break
		}
	}
	for _, id := range sortedKeys(stats.metadataRequests) {
		var candidate int
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM claude_billing_metadata WHERE request=?) OR EXISTS(SELECT 1 FROM claude_request_keys k JOIN claude_metadata_records r ON r.session_id=k.session_id AND r.request_id=k.request_id WHERE k.request=?)`, id, id).Scan(&candidate); err != nil {
			return err
		}
		if err = reconcileClaudeRequest(ctx, tx, id, stats); err != nil {
			return err
		}
		if candidate != 0 {
			stats.ClaudeMetadataScan.RequestsReconciled++
		}
		if err = repriceClaudeRequest(ctx, tx, id, stats); err != nil {
			return err
		}
	}
	for _, k := range sortedPairs(stats.metadataPairs) {
		stats.ClaudeMetadataScan.KeysReconciled++
		var raw string
		prior := metadataKeyState{}
		err = tx.QueryRowContext(ctx, "SELECT state FROM claude_metadata_key_state WHERE session_id=? AND request_id=?", k.Session, k.Request).Scan(&raw)
		if err == nil {
			if err = decode(raw, &prior); err != nil {
				return err
			}
			changeMetadataKeyCounts(&summary, prior, -1)
		} else if err != sql.ErrNoRows {
			return err
		}
		refs, conflict, err := loadPairRecords(ctx, tx, k, stats)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_key_state WHERE session_id=? AND request_id=?", k.Session, k.Request); err != nil {
				return err
			}
			continue
		}
		ids, err := pairRequests(ctx, tx, k)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_diagnostics WHERE code='claude-metadata-unmatched' AND (path,offset) IN (SELECT path,offset FROM claude_metadata_records WHERE session_id=? AND request_id=?)", k.Session, k.Request); err != nil {
			return err
		}
		if len(ids) == 0 {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_metadata_diagnostics(path,offset,code) SELECT path,offset,'claude-metadata-unmatched' FROM claude_metadata_records WHERE session_id=? AND request_id=?", k.Session, k.Request); err != nil {
				return err
			}
		}
		state := metadataKeyState{Matched: len(ids) > 0, Unmatched: len(ids) == 0, Ambiguous: len(ids) > 1, Conflict: conflict, Stale: true}
		for _, ref := range refs {
			if !ref.Stale {
				state.Stale = false
			}
		}
		for _, id := range ids {
			var identity string
			if err = tx.QueryRowContext(ctx, "SELECT state FROM claude_request_identity WHERE request=?", id).Scan(&identity); err != nil {
				return err
			}
			if identity == "conflict" {
				state.Conflict = true
			}
			var evidenceConflict bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM claude_billing_metadata b,json_each(b.state,'$.reasons') reason WHERE b.request=? AND reason.value IN ('claude-metadata-provider-conflict','route-evidence-conflict','usage-snapshot-conflict'))`, id).Scan(&evidenceConflict); err != nil {
				return err
			}
			state.Conflict = state.Conflict || evidenceConflict
		}
		changeMetadataKeyCounts(&summary, state, 1)
		if _, err = tx.ExecContext(ctx, "INSERT INTO claude_metadata_key_state(session_id,request_id,state) VALUES(?,?,?) ON CONFLICT(session_id,request_id) DO UPDATE SET state=excluded.state", k.Session, k.Request, encode(state)); err != nil {
			return err
		}
	}
	return setting(ctx, tx, "claude_metadata_summary", summary)
}
func finishClaudeMetadataCoverage(ctx context.Context, tx sqlRunner, d *discovery, stats *ScanStats) error {
	summary, err := metadataSummary(ctx, tx)
	if err != nil {
		return err
	}
	// Work is bounded to source/diagnostic metadata; valid records are never
	// decoded for reports or unchanged polling. Counts are maintained on ingest.
	summary.Diagnostics = []Diagnostic{}
	diagnosticQuery := "SELECT path,offset,code,0 FROM claude_metadata_diagnostics ORDER BY path,offset,code"
	if stats.bounded {
		diagnosticQuery = "SELECT path,0,code,count(*) FROM claude_metadata_diagnostics GROUP BY path,code ORDER BY path,code"
	}
	rows, err := tx.QueryContext(ctx, diagnosticQuery)
	if err != nil {
		return err
	}
	for rows.Next() {
		var w Diagnostic
		if err = rows.Scan(&w.Path, &w.Offset, &w.Code, &w.Count); err != nil {
			rows.Close()
			return err
		}
		summary.Diagnostics = append(summary.Diagnostics, w)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	sort.Slice(summary.Diagnostics, func(i, j int) bool {
		a, b := summary.Diagnostics[i], summary.Diagnostics[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Offset != b.Offset {
			return a.Offset < b.Offset
		}
		return a.Code < b.Code
	})
	if err = setting(ctx, tx, "claude_metadata_summary", summary); err != nil {
		return err
	}
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM claude_metadata_sources").Scan(&n); err != nil {
		return err
	}
	if n == 0 && summary.Records == 0 && len(summary.Diagnostics) == 0 {
		stats.ClaudeMetadataScan = nil
	} else {
		if stats.ClaudeMetadataScan == nil {
			stats.ClaudeMetadataScan = &ClaudeMetadataScan{}
		}
		d.Warnings = append(d.Warnings, summary.Diagnostics...)
	}
	return nil
}
