package spend

import (
	"context"
	"database/sql"
	"fmt"
)

// Additive native-v2 extension. All schema/index/backfill work and the last
// marker write share one immediate transaction; no histories are reopened.
func initializeClaudeMetadata(ctx context.Context, tx sqlRunner) error {
	var version string
	err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='claude_metadata_version'").Scan(&version)
	if err == nil {
		if version != encode(1) {
			return fmt.Errorf("unsupported Claude metadata extension")
		}
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE claude_metadata_sources(path TEXT PRIMARY KEY,state TEXT NOT NULL);
 CREATE TABLE claude_metadata_records(path TEXT NOT NULL REFERENCES claude_metadata_sources(path) ON DELETE CASCADE,offset INTEGER NOT NULL,writer_id TEXT NOT NULL,sequence INTEGER NOT NULL,session_id TEXT,request_id TEXT,fact TEXT NOT NULL,PRIMARY KEY(path,offset));
 CREATE INDEX claude_records_pair ON claude_metadata_records(session_id,request_id);
 CREATE INDEX claude_records_writer ON claude_metadata_records(writer_id,sequence);
 CREATE TABLE claude_observation_keys(path TEXT NOT NULL,offset INTEGER NOT NULL,session_id TEXT,request_id TEXT,PRIMARY KEY(path,offset),FOREIGN KEY(path,offset) REFERENCES observations(path,offset) ON DELETE CASCADE);
 CREATE INDEX claude_observations_pair ON claude_observation_keys(session_id,request_id);
 CREATE TABLE claude_request_keys(request TEXT NOT NULL REFERENCES selected_requests(id) ON DELETE CASCADE,session_id TEXT NOT NULL,request_id TEXT NOT NULL,PRIMARY KEY(request,session_id,request_id));
 CREATE INDEX claude_requests_pair ON claude_request_keys(session_id,request_id,request);
 CREATE TABLE claude_request_identity(request TEXT PRIMARY KEY REFERENCES selected_requests(id) ON DELETE CASCADE,state TEXT NOT NULL,session_id TEXT,request_id TEXT,evidence TEXT NOT NULL);
 CREATE TABLE claude_metadata_key_state(session_id TEXT NOT NULL,request_id TEXT NOT NULL,state TEXT NOT NULL,PRIMARY KEY(session_id,request_id));
 CREATE TABLE claude_billing_metadata(request TEXT PRIMARY KEY REFERENCES selected_requests(id) ON DELETE CASCADE,state TEXT NOT NULL);
 CREATE TABLE claude_metadata_diagnostics(path TEXT NOT NULL,offset INTEGER NOT NULL,code TEXT NOT NULL,PRIMARY KEY(path,offset,code));`)
	if err != nil {
		return err
	}
	// Validate already allowlisted facts rather than trusting SQL coercion of IDs.
	type stored struct {
		path   string
		offset int64
		event  Event
	}
	obs := []stored{}
	rows, err := tx.QueryContext(ctx, "SELECT path,offset,fact FROM observations WHERE agent='claude'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var s stored
		var raw string
		if err = rows.Scan(&s.path, &s.offset, &raw); err != nil {
			rows.Close()
			return err
		}
		if err = decode(raw, &s.event); err != nil {
			rows.Close()
			return err
		}
		obs = append(obs, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, s := range obs {
		if err = indexClaudeObservation(ctx, tx, s.path, s.offset, s.event); err != nil {
			return err
		}
	}
	ids := []string{}
	rows, err = tx.QueryContext(ctx, "SELECT id FROM selected_requests WHERE json_extract(event,'$.agent')='claude'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = refreshClaudeIdentity(ctx, tx, id, nil); err != nil {
			return err
		}
	}
	if err = setting(ctx, tx, "claude_metadata_summary", newMetadataSummary()); err != nil {
		return err
	}
	return setting(ctx, tx, "claude_metadata_version", 1)
}
func newMetadataSummary() ClaudeMetadataSummary {
	return ClaudeMetadataSummary{SchemaVersion: 1, Diagnostics: []Diagnostic{}, CoverageNote: metadataCoverageNote}
}
func indexClaudeObservation(ctx context.Context, tx sqlRunner, path string, offset int64, ev Event) error {
	if ev.Agent != "claude" {
		return nil
	}
	k := eventKey(ev)
	var session, request any
	if metadataID.MatchString(k.Session) {
		session = k.Session
	}
	if metadataID.MatchString(k.Request) {
		request = k.Request
	}
	_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO claude_observation_keys(path,offset,session_id,request_id) VALUES(?,?,?,?)", path, offset, session, request)
	return err
}
func seedRequestPairs(ctx context.Context, tx sqlRunner, id string, pairs map[joinKey]bool) error {
	rows, err := tx.QueryContext(ctx, "SELECT session_id,request_id FROM claude_request_keys WHERE request=?", id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k joinKey
		if err = rows.Scan(&k.Session, &k.Request); err != nil {
			return err
		}
		pairs[k] = true
	}
	return rows.Err()
}
func refreshClaudeIdentity(ctx context.Context, tx sqlRunner, id string, pairs map[joinKey]bool) error {
	if pairs == nil {
		pairs = map[joinKey]bool{}
	}
	rows, err := tx.QueryContext(ctx, `SELECT k.session_id,k.request_id FROM request_members m LEFT JOIN claude_observation_keys k ON k.path=m.path AND k.offset=m.offset WHERE m.request=?`, id)
	if err != nil {
		return err
	}
	keys := map[joinKey]bool{}
	missing := false
	members := 0
	for rows.Next() {
		var s, r sql.NullString
		if err = rows.Scan(&s, &r); err != nil {
			rows.Close()
			return err
		}
		members++
		k := joinKey{s.String, r.String}
		if !s.Valid || !r.Valid || !k.complete() {
			missing = true
		} else {
			keys[k] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	evidence := []claudeMemberEvidence{}
	memberRows, queryErr := tx.QueryContext(ctx, "SELECT o.fact FROM request_members m JOIN observations o ON o.path=m.path AND o.offset=m.offset WHERE m.request=?", id)
	if queryErr != nil {
		return queryErr
	}
	for memberRows.Next() {
		var raw string
		var ev Event
		if err = memberRows.Scan(&raw); err != nil {
			memberRows.Close()
			return err
		}
		if err = decode(raw, &ev); err != nil {
			memberRows.Close()
			return err
		}
		evidence = append(evidence, claudeMemberEvidence{ev.Provider, ev.Model, ev.Route})
	}
	err = memberRows.Err()
	memberRows.Close()
	if err != nil {
		return err
	}
	state := "exact"
	var session, request any
	if len(keys) > 1 {
		state = "conflict"
	} else if missing || members == 0 {
		state = "incomplete"
	} else {
		for k := range keys {
			session = k.Session
			request = k.Request
		}
	}
	for k := range keys {
		pairs[k] = true
		if _, err = tx.ExecContext(ctx, "INSERT INTO claude_request_keys(request,session_id,request_id) VALUES(?,?,?)", id, k.Session, k.Request); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO claude_request_identity(request,state,session_id,request_id,evidence) VALUES(?,?,?,?,?)", id, state, session, request, encode(evidence))
	return err
}
func cachedBillingMetadata(ctx context.Context, tx sqlRunner, ev *Event) error {
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT state FROM claude_billing_metadata WHERE request=?", ev.EventID).Scan(&raw)
	if err == sql.ErrNoRows {
		ev.BillingMetadata = nil
		return nil
	}
	if err != nil {
		return err
	}
	return decode(raw, &ev.BillingMetadata)
}
func metadataSummary(ctx context.Context, tx sqlRunner) (ClaudeMetadataSummary, error) {
	s := newMetadataSummary()
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='claude_metadata_summary'").Scan(&raw)
	if err != nil {
		return s, err
	}
	err = decode(raw, &s)
	return s, err
}
