package spend

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
)

func normalizeReplacement(ctx context.Context, tx sqlRunner, sources map[string]source, d discovery, n int, maxBytes int64) (bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT f.path,f.offset,f.key,f.fp,o.fact FROM replacement_facts f JOIN observations o ON o.path=f.path AND o.offset=f.offset WHERE f.event IS NULL ORDER BY f.path,f.offset LIMIT ?", n)
	if err != nil {
		return false, err
	}
	type item struct {
		o   observation
		raw string
	}
	page := []item{}
	bytes := int64(0)
	for rows.Next() {
		var x item
		if err = rows.Scan(&x.o.Path, &x.o.Offset, &x.o.Key, &x.o.FP, &x.raw); err != nil {
			rows.Close()
			return false, err
		}
		if len(page) > 0 && bytes+int64(len(x.raw)) > maxBytes {
			break
		}
		page = append(page, x)
		bytes += int64(len(x.raw))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, x := range page {
		if err = decode(x.raw, &x.o.Event); err != nil {
			return false, err
		}
		x.o.Event.Tokens, _ = normalize(x.o.Event.RawUsage, x.o.Event.Schema)
		events, err := selectEvents(ctx, tx, []observation{x.o}, sources, d)
		if err != nil {
			return false, err
		}
		ev := events[0]
		if _, err = tx.ExecContext(ctx, "UPDATE replacement_facts SET event=?,stamp=? WHERE path=? AND offset=?", encode(ev), str(ev.PersistedTimestamp), x.o.Path, x.o.Offset); err != nil {
			return false, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO replacement_groups(key,label,missing,first_path,first_offset) VALUES(?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET missing=max(missing,excluded.missing)`, x.o.Key, x.o.Key, ev.LineageMissing, x.o.Path, x.o.Offset); err != nil {
			return false, err
		}
	}
	return len(page) == 0, nil
}
func aliasReplacement(ctx context.Context, tx sqlRunner, n int, missing bool) (bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT key FROM replacement_groups WHERE done=0 AND missing=? ORDER BY first_path,first_offset LIMIT ?", missing, n)
	if err != nil {
		return false, err
	}
	keys := []string{}
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			rows.Close()
			return false, err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, key := range keys {
		label := key
		copy := false
		query := `SELECT DISTINCT g.label FROM replacement_facts a JOIN replacement_facts b ON a.fp=b.fp AND a.fp<>'' JOIN replacement_groups g ON g.key=b.key WHERE a.key=? AND b.key<>a.key AND g.done=1 AND g.missing=0`
		if !missing {
			query += ` AND json_extract(a.event,'$.lineage_root')=json_extract(b.event,'$.lineage_root') AND json_extract(a.event,'$.persisted_timestamp') IS NOT NULL`
		}
		query += " LIMIT 2"
		rows, err := tx.QueryContext(ctx, query, key)
		if err != nil {
			return false, err
		}
		targets := []string{}
		for rows.Next() {
			var target string
			if err = rows.Scan(&target); err != nil {
				rows.Close()
				return false, err
			}
			targets = append(targets, target)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		if len(targets) == 1 {
			label = targets[0]
			copy = missing
		}
		if _, err = tx.ExecContext(ctx, "UPDATE replacement_groups SET label=?,done=1,copy=? WHERE key=?", label, copy, key); err != nil {
			return false, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_reducers VALUES(?,?,0)", label, encode(selectionReduction{CursorOffset: -1})); err != nil {
			return false, err
		}
	}
	return len(keys) == 0, nil
}

type selectionReduction struct {
	Event                                                             Event
	Attribution                                                       *Event
	Count                                                             int
	CursorStamp, CursorPath                                           string
	CursorOffset                                                      int64
	FirstProject, FirstUsage, FirstMetadata                           string
	ProjectConflict, UsageConflict, MetadataConflict, CounterDecrease bool
	PriorOutput                                                       *int64
	Timestamp                                                         *string
	Warnings                                                          []string
	Provenance                                                        []Provenance
	Variants                                                          []Variant
	DetailBytes                                                       int
	DetailTruncated                                                   bool
	IdentityPrepared                                                  bool
	IdentityMissing                                                   bool
	IdentityKeys                                                      []joinKey
	IdentityEvidence                                                  []claudeMemberEvidence
}

func (r *selectionReduction) add(ev Event, copy bool) {
	if r.Count == 0 {
		r.Event = ev
		r.FirstProject = str(ev.Project)
		r.FirstUsage = selectionUsage(ev)
		r.FirstMetadata = encode([]any{ev.Provider, ev.Model, ev.Route, ev.Tier})
	} else {
		if rankLess(r.Event, ev) {
			r.Event = ev
		}
		r.ProjectConflict = r.ProjectConflict || r.FirstProject != str(ev.Project)
		r.UsageConflict = r.UsageConflict || r.FirstUsage != selectionUsage(ev)
		r.MetadataConflict = r.MetadataConflict || r.FirstMetadata != encode([]any{ev.Provider, ev.Model, ev.Route, ev.Tier})
		if ev.Agent == "claude" && r.PriorOutput != nil && val(ev.Tokens.Output) < *r.PriorOutput {
			r.CounterDecrease = true
		}
	}
	if ev.SourceWorkspace != nil && (r.Attribution == nil || rankLess(*r.Attribution, ev)) {
		attr := ev
		r.Attribution = &attr
	}
	if ev.Agent == "claude" {
		r.PriorOutput = integer(val(ev.Tokens.Output))
	}
	if ev.Timestamp != nil {
		if r.Timestamp == nil {
			r.Timestamp = ev.Timestamp
		} else {
			a, _ := parseTime(*ev.Timestamp)
			b, _ := parseTime(*r.Timestamp)
			if a.Before(b) {
				r.Timestamp = ev.Timestamp
			}
		}
	}
	r.Warnings = unique(append(r.Warnings, ev.Warnings...))
	if copy {
		r.Warnings = unique(append(r.Warnings, "dedupe-copy-unverified"))
	}
	variant := Variant{ev.RawUsage, ev.Tokens, ev.Timestamp, ev.Model, ev.Provider}
	detail := len(encode(variant)) + len(encode(ev.Provenance))
	if len(r.Variants) < 64 && r.DetailBytes+detail <= 65536 {
		r.Variants = append(r.Variants, variant)
		r.Provenance = append(r.Provenance, ev.Provenance...)
		r.DetailBytes += detail
	} else {
		r.DetailTruncated = true
	}
	r.Count++
}

func (r *selectionReduction) addIdentity(ev Event, session, request *string) (joinKey, bool) {
	r.IdentityPrepared = true
	evidence := claudeMemberEvidence{Provider: ev.Provider, Model: ev.Model, Route: ev.Route}
	seenEvidence := false
	for _, prior := range r.IdentityEvidence {
		if encode(prior) == encode(evidence) {
			seenEvidence = true
			break
		}
	}
	if !seenEvidence && len(r.IdentityEvidence) < 2 {
		r.IdentityEvidence = append(r.IdentityEvidence, evidence)
	}
	key := joinKey{str(session), str(request)}
	if session == nil || request == nil || !metadataID.MatchString(key.Session) || !metadataID.MatchString(key.Request) {
		r.IdentityMissing = true
		return joinKey{}, false
	}
	seen := false
	for _, prior := range r.IdentityKeys {
		if prior == key {
			seen = true
			break
		}
	}
	newKey := false
	if !seen && len(r.IdentityKeys) < 3 {
		r.IdentityKeys = append(r.IdentityKeys, key)
		newKey = true
	}
	return key, newKey
}

func selectionUsage(ev Event) string {
	if ev.Agent == "claude" {
		return encode(map[string]any{"input": ev.Tokens.Input, "cache_read": ev.Tokens.CacheRead, "cache_write": ev.Tokens.CacheWrite, "writes": ev.Tokens.Writes})
	}
	return encode(ev.RawUsage)
}

const replacementReducerLegacyPageSQL = `SELECT f.path,f.offset,f.stamp,f.event,g.copy
	FROM replacement_facts f JOIN replacement_groups g ON g.key=f.key
	WHERE g.label=? AND (f.stamp,f.path,f.offset)>(?,?,?)
	ORDER BY f.stamp,f.path,f.offset LIMIT ?`

func reduceReplacement(ctx context.Context, tx sqlRunner, n int, maxBytes int64) (bool, error) {
	var label string
	err := tx.QueryRowContext(ctx, "SELECT label FROM replacement_reducers WHERE done=0 ORDER BY label LIMIT 1").Scan(&label)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	_, err = reduceReplacementLabel(ctx, tx, label, n, maxBytes, 0, 0)
	if err != nil {
		return false, err
	}
	// This helper is the singleton scheduler: finishing this label does not
	// mean the whole replacement reduction phase has no unfinished labels.
	return false, nil
}

func reduceReplacementLabel(ctx context.Context, tx sqlRunner, label string, n int, maxBytes, maxStateBytes int64, plannedRowID int64) (bool, error) {
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT state FROM replacement_reducers WHERE label=? AND done=0", label).Scan(&raw)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	var r selectionReduction
	if err = decode(raw, &r); err != nil {
		return false, err
	}
	var rows *sql.Rows
	if plannedRowID > 0 {
		rows, err = tx.QueryContext(ctx, replacementReducerFactFetchSQL, plannedRowID, label)
	} else if plannedRowID == 0 {
		rows, err = tx.QueryContext(ctx, replacementReducerLegacyPageSQL, label, r.CursorStamp, r.CursorPath, r.CursorOffset, n)
	}
	if err != nil {
		return false, err
	}
	type item struct {
		path, stamp, raw string
		offset           int64
		copy             bool
	}
	page := []item{}
	bytes := int64(0)
	if rows != nil {
		for rows.Next() {
			var x item
			if err = rows.Scan(&x.path, &x.offset, &x.stamp, &x.raw, &x.copy); err != nil {
				rows.Close()
				return false, err
			}
			if len(page) > 0 && bytes+int64(len(x.raw)) > maxBytes {
				break
			}
			page = append(page, x)
			bytes += int64(len(x.raw))
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
	}
	for _, x := range page {
		var ev Event
		if err = decode(x.raw, &ev); err != nil {
			return false, err
		}
		if r.Count == 0 {
			if err = hideReplacementRequest(ctx, tx, label); err != nil {
				return false, err
			}
			ev.EventID = label
			if _, err = tx.ExecContext(ctx, "INSERT INTO selected_requests VALUES(?,?)", label, encode(ev)); err != nil {
				return false, err
			}
		}
		if ev.Agent == "claude" && (r.Count == 0 || r.IdentityPrepared) {
			var session, request *string
			var identityRaw string
			identityErr := tx.QueryRowContext(ctx, `SELECT k.session_id,k.request_id,o.fact FROM observations o
				LEFT JOIN claude_observation_keys k ON k.path=o.path AND k.offset=o.offset
				WHERE o.path=? AND o.offset=?`, x.path, x.offset).Scan(&session, &request, &identityRaw)
			if identityErr != nil && identityErr != sql.ErrNoRows {
				return false, identityErr
			}
			var identityEvent Event
			if identityErr == sql.ErrNoRows {
				r.IdentityPrepared = true
				r.IdentityMissing = true
			} else {
				if err = decode(identityRaw, &identityEvent); err != nil {
					return false, err
				}
				key, addKey := r.addIdentity(identityEvent, session, request)
				if addKey {
					if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_request_keys VALUES(?,?,?)", label, key.Session, key.Request); err != nil {
						return false, err
					}
					if err = replacementPair(ctx, tx, key.Session, key.Request); err != nil {
						return false, err
					}
				}
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO request_members VALUES(?,?,?)", x.path, x.offset, label); err != nil {
			return false, err
		}
		r.add(ev, x.copy)
		r.CursorStamp = x.stamp
		r.CursorPath = x.path
		r.CursorOffset = x.offset
	}
	if len(page) > 0 {
		state := encode(r)
		if maxStateBytes > 0 && int64(len(state)) > maxStateBytes {
			return false, fmt.Errorf("replacement-reducer-state-reservation-exceeded")
		}
		_, err = tx.ExecContext(ctx, "UPDATE replacement_reducers SET state=? WHERE label=?", state, label)
		return false, err
	}
	if r.Count > 0 {
		ev := replacementReducerFinalEvent(label, r)
		if _, err = tx.ExecContext(ctx, "UPDATE selected_requests SET event=? WHERE id=?", encode(ev), label); err != nil {
			return false, err
		}
		if ev.Agent == "claude" {
			if r.IdentityPrepared {
				if err = saveReplacementIdentity(ctx, tx, label, r); err != nil {
					return false, err
				}
			} else {
				if err = refreshReplacementIdentity(ctx, tx, label); err != nil {
					return false, err
				}
				if err = queueRequestPairs(ctx, tx, label); err != nil {
					return false, err
				}
			}
		}
		if err = repriceClaudeRequest(ctx, tx, label, &ScanStats{}); err != nil {
			return false, err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE replacement_reducers SET done=1,state=? WHERE label=?", encode(r), label)
	return true, err
}

// replacementReducerFinalEvent materializes the selected event identically for
// dispatch sizing and finalization writes.
func replacementReducerFinalEvent(label string, r selectionReduction) Event {
	ev := r.Event
	ev.EventID = label
	ev.Timestamp = r.Timestamp
	if r.Attribution != nil {
		ev.Project, ev.MappedCwd, ev.Cwd, ev.SourceWorkspace = r.Attribution.Project, r.Attribution.MappedCwd, r.Attribution.Cwd, r.Attribution.SourceWorkspace
	}
	ev.SnapshotCount = r.Count
	ev.Provenance = r.Provenance
	ev.Variants = r.Variants
	ev.Warnings = r.Warnings
	if r.ProjectConflict {
		ev.Warnings = append(ev.Warnings, "project-conflict")
	}
	if r.UsageConflict {
		ev.Warnings = append(ev.Warnings, "snapshot-usage-conflict")
	}
	if r.MetadataConflict {
		ev.Warnings = append(ev.Warnings, "snapshot-metadata-conflict")
	}
	if r.CounterDecrease {
		ev.Warnings = append(ev.Warnings, "snapshot-counter-decrease")
	}
	if r.DetailTruncated {
		ev.Warnings = append(ev.Warnings, "snapshot-details-retained-in-observations")
	}
	ev.Warnings = unique(ev.Warnings)
	return ev
}

// Identity keys and capped evidence are accumulated as each bounded fact page is
// reduced, avoiding a request_members full-table walk during finalization.
func saveReplacementIdentity(ctx context.Context, tx sqlRunner, id string, r selectionReduction) error {
	state := "exact"
	var session, request any
	if len(r.IdentityKeys) > 1 {
		state = "conflict"
	} else if r.IdentityMissing || len(r.IdentityKeys) == 0 {
		state = "incomplete"
	} else {
		session = r.IdentityKeys[0].Session
		request = r.IdentityKeys[0].Request
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO claude_request_identity VALUES(?,?,?,?,?)", id, state, session, request, encode(r.IdentityEvidence))
	return err
}

// Identity/counter evidence is reduced by SQL, not complete member arrays.
func refreshReplacementIdentity(ctx context.Context, tx sqlRunner, id string) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT k.session_id,k.request_id FROM request_members m LEFT JOIN claude_observation_keys k ON k.path=m.path AND k.offset=m.offset WHERE m.request=? LIMIT 3`, id)
	if err != nil {
		return err
	}
	keys := []joinKey{}
	missing := false
	for rows.Next() {
		var a, b *string
		if err = rows.Scan(&a, &b); err != nil {
			rows.Close()
			return err
		}
		k := joinKey{str(a), str(b)}
		if !k.complete() {
			missing = true
		} else {
			keys = append(keys, k)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	state := "exact"
	var session, request any
	if len(keys) > 1 {
		state = "conflict"
	} else if missing || len(keys) == 0 {
		state = "incomplete"
	} else {
		session = keys[0].Session
		request = keys[0].Request
	}
	for _, k := range keys {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_request_keys VALUES(?,?,?)", id, k.Session, k.Request); err != nil {
			return err
		}
	}
	// Two distinct dimension tuples suffice to expose conflict; facts remain retained.
	rows, err = tx.QueryContext(ctx, `SELECT DISTINCT json_extract(o.fact,'$.provider'),json_extract(o.fact,'$.model'),json_extract(o.fact,'$.route') FROM request_members m JOIN observations o ON o.path=m.path AND o.offset=m.offset WHERE m.request=? LIMIT 2`, id)
	if err != nil {
		return err
	}
	evidence := []claudeMemberEvidence{}
	for rows.Next() {
		var x claudeMemberEvidence
		if err = rows.Scan(&x.Provider, &x.Model, &x.Route); err != nil {
			rows.Close()
			return err
		}
		evidence = append(evidence, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Session < keys[j].Session })
	_, err = tx.ExecContext(ctx, "INSERT INTO claude_request_identity VALUES(?,?,?,?,?)", id, state, session, request, encode(evidence))
	return err
}
