package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Write failures; the collector backs off on either.
var (
	ErrWriteFailed = errors.New("ledger-write-failed")
	ErrDiskFull    = errors.New("ledger-disk-full")
)

var errCursorUnknown = errors.New("ledger-cursor-unknown")

// codedError reads as its code alone; the cause stays reachable through errors.Is and As.
type codedError struct{ code, cause error }

func (e *codedError) Error() string   { return e.code.Error() }
func (e *codedError) Unwrap() []error { return []error{e.code, e.cause} }

func coded(code, cause error) error { return &codedError{code, cause} }

func writeErr(err error) error {
	var c *codedError
	if err == nil || errors.As(err, &c) {
		return err
	}
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_FULL {
		return coded(ErrDiskFull, err)
	}
	return coded(ErrWriteFailed, err)
}

// write runs fn in one immediate transaction; it commits only when fn reports a change.
func (s *Store) write(ctx context.Context, fn func(tx *sql.Tx) (bool, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return writeErr(err)
	}
	changed, err := fn(tx)
	if err != nil || !changed {
		tx.Rollback()
		return writeErr(err)
	}
	if err := tx.Commit(); err != nil {
		return writeErr(err)
	}
	s.maybeCheckpoint(ctx)
	return nil
}

// maybeCheckpoint runs PRAGMA wal_checkpoint(TRUNCATE) every walCheckpointInterval committed writes
// so the WAL file stays bounded during unattended operation.
func (s *Store) maybeCheckpoint(ctx context.Context) {
	if s.writeCount.Add(1)%walCheckpointInterval != 0 {
		return
	}
	_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
}

func bumpGeneration(ctx context.Context, tx *sql.Tx) (int64, error) {
	var g int64
	if err := tx.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&g); err != nil {
		return 0, err
	}
	g++
	_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('generation', ?1), ('last_commit_ms', ?2)
	  ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.FormatInt(g, 10), strconv.FormatInt(time.Now().UnixMilli(), 10))
	return g, err
}

// Apply folds one batch and its cursor into the ledger in one transaction.
func (s *Store) Apply(ctx context.Context, b Batch) (Applied, error) {
	out, err := s.ApplyAll(ctx, []Batch{b})
	if err != nil {
		return Applied{}, err
	}
	return out[0], nil
}

// aborted marks a failure after which the transaction cannot go on: SQLite has rolled it back or
// the savepoint could not be opened, rolled back or released.
type aborted struct{ error }

func (e aborted) Unwrap() error { return e.error }

// ApplyAll folds batches, in order, into the ledger in one transaction with one generation bump.
// Each batch runs in its own savepoint, so a batch commits only with its cursor and a failed
// batch leaves nothing behind. At the first failure that batch is rolled back alone, the batches
// before it still commit and the batches after it are not applied, because a later step of the
// same file must never commit without the earlier one. It returns the results of the batches
// that committed, in order, and the first error. When the transaction itself cannot commit,
// nothing is applied and the result is empty.
func (s *Store) ApplyAll(ctx context.Context, bs []Batch) ([]Applied, error) {
	if len(bs) == 0 {
		return nil, nil
	}
	baseStmts := s.ensureHotStmts(ctx)
	var out []Applied
	var failed error
	err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		out, failed = out[:0], nil
		for _, b := range bs {
			n, err := applySaved(ctx, tx, s.cat, baseStmts, b)
			var ab aborted
			if errors.As(err, &ab) {
				return false, err
			}
			if err != nil {
				failed = err
				break
			}
			out = append(out, Applied{Facts: n})
		}
		if len(out) == 0 {
			return false, nil
		}
		g, err := bumpGeneration(ctx, tx)
		for i := range out {
			out[i].Generation = g
		}
		return true, err
	})
	if err != nil {
		return nil, err
	}
	return out, writeErr(failed)
}

// applySaved applies one batch inside a savepoint and rolls back to it on failure.
func applySaved(ctx context.Context, tx *sql.Tx, cat *price.Catalog, baseStmts map[string]*sql.Stmt, b Batch) (int, error) {
	if b.Cursor.ID == 0 {
		return 0, coded(ErrWriteFailed, errCursorUnknown)
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT batch`); err != nil {
		return 0, aborted{err}
	}
	a := newApplier(ctx, tx, cat, baseStmts)
	n, err := a.apply(b)
	a.close()
	if err != nil {
		if _, rerr := tx.ExecContext(ctx, `ROLLBACK TO batch`); rerr != nil {
			return 0, aborted{err}
		}
		if _, rerr := tx.ExecContext(ctx, `RELEASE batch`); rerr != nil {
			return 0, aborted{err}
		}
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `RELEASE batch`); err != nil {
		return 0, aborted{err}
	}
	return n, nil
}

const cursorCols = `id, dev, ino, path, root, workspace, harness, kind, consumed, head_hash, head_len, size, mtime_ns,
 state, coalesce(error_code, ''), session_id, agent_id, subagent, skip_synthetic, skip_api_error, skip_malformed, skip_oversize,
 skip_incomplete, skip_other, carried_model, carried_bedrock, carried_provider`

type scanner interface{ Scan(...any) error }

func scanCursor(r scanner) (Cursor, error) {
	var c Cursor
	var dev, ino int64
	err := r.Scan(&c.ID, &dev, &ino, &c.Path, &c.Root, &c.Workspace, &c.Harness, &c.Kind, &c.Consumed, &c.HeadHash,
		&c.HeadLen, &c.Size, &c.MtimeNS, &c.State, &c.ErrorCode, &c.Session, &c.Agent, &c.Subagent,
		&c.Skips.Synthetic, &c.Skips.APIError, &c.Skips.Malformed, &c.Skips.Oversize, &c.Skips.Incomplete, &c.Skips.Other,
		&c.Carried.Model, &c.Carried.Bedrock, &c.Carried.OtherProvider)
	c.Dev, c.Ino = uint64(dev), uint64(ino)
	return c, err
}

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// loadCursor finds a stored cursor by id, else by dev:inode when id is 0.
func loadCursor(ctx context.Context, q querier, c Cursor) (Cursor, bool, error) {
	var row *sql.Row
	if c.ID != 0 {
		row = q.QueryRowContext(ctx, `SELECT `+cursorCols+` FROM files WHERE id = ?`, c.ID)
	} else {
		row = q.QueryRowContext(ctx, `SELECT `+cursorCols+` FROM files WHERE dev = ? AND ino = ?`, int64(c.Dev), int64(c.Ino))
	}
	got, err := scanCursor(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Cursor{}, false, nil
	}
	return got, err == nil, err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func headBytes(h []byte) any {
	if h == nil {
		return nil
	}
	return h
}

func insertCursor(ctx context.Context, tx *sql.Tx, c Cursor) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO files (dev, ino, path, root, workspace, harness, kind, consumed, head_hash,
	  head_len, size, mtime_ns, state, error_code, session_id, agent_id, subagent, skip_synthetic, skip_api_error,
	  skip_malformed, skip_oversize, skip_incomplete, skip_other, carried_model, carried_bedrock, carried_provider)
	  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		int64(c.Dev), int64(c.Ino), c.Path, c.Root, c.Workspace, string(c.Harness), string(c.Kind), c.Consumed,
		headBytes(c.HeadHash), c.HeadLen, c.Size, c.MtimeNS, string(c.State), nullStr(c.ErrorCode), c.Session, c.Agent,
		b2i(c.Subagent), c.Skips.Synthetic, c.Skips.APIError, c.Skips.Malformed, c.Skips.Oversize, c.Skips.Incomplete,
		c.Skips.Other, c.Carried.Model, b2i(c.Carried.Bedrock), boundProvider(c.Carried.OtherProvider)).Scan(&id)
	return id, err
}

func updateCursor(ctx context.Context, tx *sql.Tx, c Cursor) error {
	_, err := tx.ExecContext(ctx, `UPDATE files SET dev = ?, ino = ?, path = ?, root = ?, workspace = ?, harness = ?,
	  kind = ?, consumed = ?, head_hash = ?, head_len = ?, size = ?, mtime_ns = ?, state = ?, error_code = ?,
	  session_id = ?, agent_id = ?, subagent = ?, skip_synthetic = ?, skip_api_error = ?, skip_malformed = ?,
	  skip_oversize = ?, skip_incomplete = ?, skip_other = ?, carried_model = ?, carried_bedrock = ?, carried_provider = ?
	  WHERE id = ?`,
		int64(c.Dev), int64(c.Ino), c.Path, c.Root, c.Workspace, string(c.Harness), string(c.Kind), c.Consumed,
		headBytes(c.HeadHash), c.HeadLen, c.Size, c.MtimeNS, string(c.State), nullStr(c.ErrorCode), c.Session, c.Agent,
		b2i(c.Subagent), c.Skips.Synthetic, c.Skips.APIError, c.Skips.Malformed, c.Skips.Oversize, c.Skips.Incomplete,
		c.Skips.Other, c.Carried.Model, b2i(c.Carried.Bedrock), boundProvider(c.Carried.OtherProvider), c.ID)
	return err
}

// advanceCursor stores c over the stored row old. When no indexed column (dev, ino, path, state,
// workspace) changes it sets only the others: SQLite rewrites an index whose column is assigned
// even to the same value, and a cursor advancing in place would otherwise write all three files
// indexes on every step. The stored row is the same either way.
func advanceCursor(ctx context.Context, tx *sql.Tx, old, c Cursor) error {
	if old.Dev != c.Dev || old.Ino != c.Ino || old.Path != c.Path || old.State != c.State || old.Workspace != c.Workspace {
		return updateCursor(ctx, tx, c)
	}
	_, err := tx.ExecContext(ctx, `UPDATE files SET root = ?, harness = ?, kind = ?, consumed = ?, head_hash = ?,
	  head_len = ?, size = ?, mtime_ns = ?, error_code = ?, session_id = ?, agent_id = ?, subagent = ?, skip_synthetic = ?,
	  skip_api_error = ?, skip_malformed = ?, skip_oversize = ?, skip_incomplete = ?, skip_other = ?, carried_model = ?,
	  carried_bedrock = ?, carried_provider = ? WHERE id = ?`,
		c.Root, string(c.Harness), string(c.Kind), c.Consumed, headBytes(c.HeadHash), c.HeadLen, c.Size, c.MtimeNS,
		nullStr(c.ErrorCode), c.Session, c.Agent, b2i(c.Subagent), c.Skips.Synthetic, c.Skips.APIError, c.Skips.Malformed,
		c.Skips.Oversize, c.Skips.Incomplete, c.Skips.Other, c.Carried.Model, b2i(c.Carried.Bedrock),
		boundProvider(c.Carried.OtherProvider), c.ID)
	return err
}

// Cursors lists every stored cursor.
func (s *Store) Cursors(ctx context.Context) ([]Cursor, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT `+cursorCols+` FROM files ORDER BY id`)
	if err != nil {
		return nil, writeErr(err)
	}
	defer rs.Close()
	var out []Cursor
	for rs.Next() {
		c, err := scanCursor(rs)
		if err != nil {
			return nil, writeErr(err)
		}
		out = append(out, c)
	}
	return out, writeErr(rs.Err())
}

// reclassified reports whether a tracked file's harness or kind changed
// (e.g. OS inode reuse across roots or recovery of a persisted misclassified row).
func reclassified(old, c Cursor) bool {
	return old.Harness != c.Harness || old.Kind != c.Kind
}

// sameCursor is Trap 5's test: mtime alone is not a change.
func sameCursor(a, b Cursor) bool {
	return a.State == b.State && a.Dev == b.Dev && a.Ino == b.Ino && a.Size == b.Size && a.Consumed == b.Consumed &&
		a.HeadLen == b.HeadLen && bytes.Equal(a.HeadHash, b.HeadHash) && a.Carried == b.Carried &&
		a.Harness == b.Harness && a.Kind == b.Kind && a.Path == b.Path && a.Root == b.Root &&
		a.Workspace == b.Workspace && a.Session == b.Session && a.Agent == b.Agent &&
		a.Subagent == b.Subagent && a.ErrorCode == b.ErrorCode
}

// PutCursor inserts or updates a cursor without facts; it commits only on a real change.
func (s *Store) PutCursor(ctx context.Context, c Cursor) (stored Cursor, committed bool, err error) {
	old, found, err := loadCursor(ctx, s.db, c)
	if err != nil {
		return Cursor{}, false, writeErr(err)
	}
	if !found && c.ID != 0 {
		return Cursor{}, false, coded(ErrWriteFailed, errCursorUnknown)
	}
	if found {
		c.ID = old.ID
		reclass := reclassified(old, c)
		if !reclass && old.Workspace != "" {
			c.Workspace = old.Workspace
		}
		c.Skips = old.Skips
		if reclass || (c.Consumed == 0 && old.Consumed != 0) {
			c.Skips = Skips{}
		}
		if sameCursor(old, c) {
			return old, false, nil
		}
	} else {
		c.Skips = Skips{}
	}
	err = s.write(ctx, func(tx *sql.Tx) (bool, error) {
		if found {
			if err := updateCursor(ctx, tx, c); err != nil {
				return false, err
			}
		} else {
			id, err := insertCursor(ctx, tx, c)
			if err != nil {
				return false, err
			}
			c.ID = id
		}
		if _, err := bumpGeneration(ctx, tx); err != nil {
			return false, err
		}
		stored, _, err = loadCursor(ctx, tx, Cursor{ID: c.ID})
		return true, err
	})
	if err != nil {
		return Cursor{}, false, err
	}
	return stored, true, nil
}

// markFiles runs one state update and bumps the generation only if it changed a row.
func (s *Store) markFiles(ctx context.Context, update func(tx *sql.Tx) (int64, error)) (int64, error) {
	var g int64
	changed := false
	err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		n, err := update(tx)
		if err != nil || n == 0 {
			return false, err
		}
		changed = true
		g, err = bumpGeneration(ctx, tx)
		return true, err
	})
	if err != nil {
		return 0, err
	}
	if !changed {
		return s.Generation(ctx)
	}
	return g, nil
}

// MarkGone sets the given cursors to gone; facts are untouched.
func (s *Store) MarkGone(ctx context.Context, ids []int64) (generation int64, err error) {
	return s.markFiles(ctx, func(tx *sql.Tx) (int64, error) {
		var total int64
		for _, id := range ids {
			r, err := tx.ExecContext(ctx, `UPDATE files SET state = 'gone' WHERE id = ? AND state != 'gone'`, id)
			if err != nil {
				return 0, err
			}
			n, _ := r.RowsAffected()
			total += n
		}
		return total, nil
	})
}

// SetDirsCapped records how many directories the last full scan listed in part.
func (s *Store) SetDirsCapped(ctx context.Context, n int64) (generation int64, err error) {
	return s.markFiles(ctx, func(tx *sql.Tx) (int64, error) {
		v := strconv.FormatInt(n, 10)
		r, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('dirs_capped', ?1)
		  ON CONFLICT (key) DO UPDATE SET value = excluded.value WHERE value != excluded.value`, v)
		if err != nil {
			return 0, err
		}
		return r.RowsAffected()
	})
}

// MarkError sets one cursor to error with a code.
func (s *Store) MarkError(ctx context.Context, id int64, code string) (generation int64, err error) {
	return s.markFiles(ctx, func(tx *sql.Tx) (int64, error) {
		r, err := tx.ExecContext(ctx, `UPDATE files SET state = 'error', error_code = ?1
		  WHERE id = ?2 AND (state != 'error' OR error_code IS NOT ?1)`, nullStr(code), id)
		if err != nil {
			return 0, err
		}
		return r.RowsAffected()
	})
}

// Generation returns the committed generation.
func (s *Store) Generation(ctx context.Context) (int64, error) {
	var g int64
	if err := s.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&g); err != nil {
		return 0, writeErr(err)
	}
	return g, nil
}
