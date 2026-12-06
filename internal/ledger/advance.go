package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"sort"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// advanceRules versions the ledger's half of the fast advance: the conditions below and every input to a
// fact's price the ledger derives itself (channelOf, perTokenProviders, inferredTier and its flexOnly list,
// unsplitDuration).
// Bump it when any of those change, so fingerprints recorded by older code are not trusted and the next
// catalog change re-prices every fact. price.FingerprintVersion covers the price package's half. The
// golden test in advance_golden_test.go fails when the behavior changes and the constant does not.
const advanceRules = 3

// advanceChunk is the id range one fast-advance transaction covers, so an open holds the write lock for
// seconds at most, far below the 30 s busy timeout; each moved fact is correct on its own.
var advanceChunk int64 = 20000

const fingerprintPrefix = "catalog_models:"

// fingerprintKey is the meta key holding one adopted catalog revision's model fingerprints.
func fingerprintKey(revision string) string { return fingerprintPrefix + revision }

// fingerprints is one meta value: the model fingerprints of a catalog revision the ledger adopted.
//
// Untrusted marks a revision whose facts the fingerprints cannot vouch for: facts already carried it when the
// row was written (by code with other rules, or before fingerprints existed), or the same revision string
// later named a different catalog. Its facts never advance; they are re-priced at the next catalog change.
//
// Settled names the revision into which every qualifying fact of this revision has already been advanced,
// so an open at that revision does not scan for them again. This is sound because only facts at the current
// revision are ever written, so no new fact can appear at a settled one. That assumes two things: one writer
// per state directory at a time (config.HoldWriter's lock), so no binary with another catalog writes while
// this one runs; and no later open by a binary from before fingerprints, which would write facts at an old
// revision without clearing its Settled mark.
type fingerprints struct {
	V         int               `json:"v"`
	Untrusted bool              `json:"untrusted,omitempty"`
	Settled   string            `json:"settled,omitempty"`
	Models    map[string]string `json:"models,omitempty"`
}

func (f fingerprints) usable() bool { return f.V == advanceRules && !f.Untrusted }

type rowsQuerier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func loadFingerprints(ctx context.Context, q rowsQuerier) (map[string]fingerprints, error) {
	rs, err := q.QueryContext(ctx, `SELECT substr(key, ?), value FROM meta WHERE substr(key, 1, ?) = ?`,
		len(fingerprintPrefix)+1, len(fingerprintPrefix), fingerprintPrefix)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[string]fingerprints{}
	for rs.Next() {
		var rev, v string
		if err := rs.Scan(&rev, &v); err != nil {
			return nil, err
		}
		var f fingerprints
		if json.Unmarshal([]byte(v), &f) != nil {
			f = fingerprints{} // unreadable: version 0, never usable
		}
		out[rev] = f
	}
	return out, rs.Err()
}

func putFingerprints(ctx context.Context, tx *sql.Tx, rev string, f fingerprints) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
		fingerprintKey(rev), string(b))
	return err
}

func carries(ctx context.Context, q rowsQuerier, rev string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM facts WHERE catalog_revision = ?)`, rev).Scan(&n)
	return n == 1, err
}

// adoption is the current revision's fingerprint row to write, if any. A row is trusted only when no fact
// carries the revision yet: whoever records it vouches for every fact already at it. The current revision's
// row is never settled.
func adoption(ctx context.Context, q rowsQuerier, cur string, now map[string]string, stored map[string]fingerprints) (*fingerprints, error) {
	f, ok := stored[cur]
	switch {
	case !ok || f.V != advanceRules:
		carried, err := carries(ctx, q, cur)
		if err != nil {
			return nil, err
		}
		if carried {
			return &fingerprints{V: advanceRules, Untrusted: true}, nil
		}
		return &fingerprints{V: advanceRules, Models: now}, nil
	case !f.Untrusted && !maps.Equal(f.Models, now):
		// The same revision string named another catalog: which one priced its facts is unknown.
		return &fingerprints{V: advanceRules, Untrusted: true}, nil
	case f.Settled != "":
		// A revision adopted again receives new facts, so it is no longer settled into another.
		f.Settled = ""
		return &f, nil
	}
	return nil, nil
}

// syncRevision adopts the binary's catalog revision: it records the revision's model fingerprints and the
// revision in meta, moves to it every fact whose price provably cannot differ (the fast advance) in
// transactions of advanceChunk ids, and leaves the rest for Reprice. The generation is bumped by each
// transaction that moved facts. An open with nothing to adopt, advance or prune takes no write lock.
func (s *Store) syncRevision(ctx context.Context) error {
	cur := s.cat.Revision()
	now := s.cat.Fingerprints()
	var rev string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'catalog_revision'`).Scan(&rev); err != nil {
		return writeErr(err)
	}
	stored, err := loadFingerprints(ctx, s.db)
	if err != nil {
		return writeErr(err)
	}
	put, err := adoption(ctx, s.db, cur, now, stored)
	if err != nil {
		return writeErr(err)
	}
	if put != nil || rev != cur {
		err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
			// Re-read under the write lock: another writer may have adopted the revision meanwhile.
			if stored, err = loadFingerprints(ctx, tx); err != nil {
				return false, err
			}
			if put, err = adoption(ctx, tx, cur, now, stored); err != nil {
				return false, err
			}
			if put != nil {
				if err := putFingerprints(ctx, tx, cur, *put); err != nil {
					return false, err
				}
			}
			_, err := tx.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = 'catalog_revision'`, cur)
			return true, err
		})
		if err != nil {
			return err
		}
	}
	revs := make([]string, 0, len(stored))
	for r := range stored {
		if r != cur {
			revs = append(revs, r)
		}
	}
	sort.Strings(revs)
	for _, r := range revs {
		f := stored[r]
		if f.usable() && f.Settled != cur {
			if err := s.advanceAll(ctx, r, f.Models); err != nil {
				return err
			}
			if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
				// Mark settled only the row that was advanced from; one rewritten meanwhile is left alone.
				again, err := loadFingerprints(ctx, tx)
				if err != nil {
					return false, err
				}
				g, ok := again[r]
				if !ok || g.V != f.V || g.Untrusted != f.Untrusted || !maps.Equal(g.Models, f.Models) {
					return false, nil
				}
				g.Settled = cur
				return true, putFingerprints(ctx, tx, r, g)
			}); err != nil {
				return err
			}
		}
		left, err := carries(ctx, s.db, r)
		if err != nil {
			return writeErr(err)
		}
		if !left {
			if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
				_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, fingerprintKey(r))
				return true, err
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// subscriptionSQL is channelOf's subscription test on facts columns.
var subscriptionSQL = `(bedrock = 0 AND (harness = '` + string(event.Claude) + `' OR other_provider != ''))`

// advanceQ moves the facts of one id range at one old revision:
//   - a subscription fact of a provider that is not per-token, which no catalog prices, and which still
//     carries no price; a per-token provider's fact, priced, unpriced with a reason or not yet priced, is
//     left for Reprice, since any catalog change may move its price;
//   - a priced metered fact whose (model, wire model, rate id) is in advance_keys.
const advanceQ = `UPDATE facts SET catalog_revision = ? WHERE catalog_revision = ? AND id BETWEEN ? AND ? AND (
  (channel = 'subscription' AND ` + "%[1]s" + ` AND NOT ` + "%[2]s" + ` AND priced = 0 AND cost_pico = 0 AND reason IS NULL
    AND rate_id IS NULL AND route = '' AND route_assumed = 0 AND duration_inferred = 0 AND long_context = 0)
  OR (channel = 'metered' AND NOT ` + "%[1]s" + ` AND priced = 1 AND EXISTS (SELECT 1 FROM temp.advance_keys k
    WHERE k.model = facts.model AND k.wire_model = facts.wire_model AND k.rate_id = facts.rate_id)))`

var advanceSQL = fmt.Sprintf(advanceQ, subscriptionSQL, perTokenSQL)

type advanceKey struct{ model, wire, rateID string }

// advanceKeys lists the (model, wire model, rate id) triples of priced metered facts at revision old whose
// price cannot differ: both ids resolve to the same catalog model and route under both catalogs' model id
// sets, that model's fingerprint is the same in both, and the rate id is one of its rows. Every other fact
// keeps its old revision for Reprice: unpriced metered facts (a new model or row may price them), facts of a
// changed, added or removed model, and facts whose resolution depends on a model id added or removed.
func (s *Store) advanceKeys(ctx context.Context, old string, oldModels map[string]string) ([]advanceKey, error) {
	now := s.cat.Fingerprints()
	known := make(map[string]bool, len(oldModels))
	for m := range oldModels {
		known[m] = true
	}
	rs, err := s.db.QueryContext(ctx, `SELECT DISTINCT model, wire_model FROM facts
	  WHERE catalog_revision = ? AND channel = 'metered' AND priced = 1`, old)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var keys []advanceKey
	for rs.Next() {
		var model, wire string
		if err := rs.Scan(&model, &wire); err != nil {
			return nil, err
		}
		m, same := s.cat.ResolvesSame(known, model, wire)
		if fp, ok := now[m]; !same || !ok || oldModels[m] != fp {
			continue
		}
		for _, id := range s.cat.RateIDs(m) {
			keys = append(keys, advanceKey{model, wire, id})
		}
	}
	return keys, rs.Err()
}

// advanceAll runs the fast advance from revision old over its facts' id range, one chunk per transaction.
func (s *Store) advanceAll(ctx context.Context, old string, oldModels map[string]string) error {
	keys, err := s.advanceKeys(ctx, old, oldModels)
	if err != nil {
		return writeErr(err)
	}
	next := int64(math.MinInt64)
	for {
		// Jump to the next id still at the old revision, so a sparse id range takes no empty transactions.
		var lo sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT min(id) FROM facts WHERE catalog_revision = ? AND id >= ?`, old, next).Scan(&lo); err != nil {
			return writeErr(err)
		}
		if !lo.Valid {
			return nil
		}
		start := lo.Int64
		next = start + advanceChunk
		err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
			n, err := s.advanceChunk(ctx, tx, old, keys, start, start+advanceChunk-1)
			if err != nil || n == 0 {
				return false, err
			}
			_, err = bumpGeneration(ctx, tx)
			return true, err
		})
		if err != nil {
			return err
		}
	}
}

func (s *Store) advanceChunk(ctx context.Context, tx *sql.Tx, old string, keys []advanceKey, lo, hi int64) (int64, error) {
	for _, q := range []string{`DROP TABLE IF EXISTS temp.advance_keys`,
		`CREATE TEMP TABLE advance_keys (model TEXT NOT NULL, wire_model TEXT NOT NULL, rate_id TEXT NOT NULL,
		  PRIMARY KEY (model, wire_model, rate_id)) WITHOUT ROWID`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return 0, err
		}
	}
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO temp.advance_keys VALUES (?, ?, ?)`, k.model, k.wire, k.rateID); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, advanceSQL, s.cat.Revision(), old, lo, hi)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `DROP TABLE temp.advance_keys`)
	return n, err
}
