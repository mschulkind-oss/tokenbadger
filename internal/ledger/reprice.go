package ledger

import (
	"context"
	"database/sql"
)

// RepriceRemaining counts facts priced under a revision other than the catalog's.
func (s *Store) RepriceRemaining(ctx context.Context) (int64, error) {
	return remaining(ctx, s.db, s.cat.Revision())
}

func remaining(ctx context.Context, q querier, rev string) (int64, error) {
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM facts WHERE catalog_revision != ?`, rev).Scan(&n); err != nil {
		return 0, writeErr(err)
	}
	return n, nil
}

// Reprice re-prices up to limit stale facts in one transaction with rollup differences. It takes the facts the
// old catalog could not price first, then the most recently recorded, so a new model's price and recent days are
// right long before old history is.
func (s *Store) Reprice(ctx context.Context, limit int) (left int64, err error) {
	if limit <= 0 {
		limit = RepriceBatch
	}
	rev := s.cat.Revision()
	baseStmts := s.ensureHotStmts(ctx)
	err = s.write(ctx, func(tx *sql.Tx) (bool, error) {
		a := newApplier(ctx, tx, s.cat, baseStmts)
		defer a.close()
		rs, err := tx.QueryContext(ctx, `SELECT `+factCols+` FROM facts WHERE catalog_revision != ? ORDER BY priced, id DESC LIMIT ?`, rev, limit)
		if err != nil {
			return false, err
		}
		var stale []fact
		for rs.Next() {
			f, err := scanFact(rs)
			if err != nil {
				rs.Close()
				return false, err
			}
			stale = append(stale, f)
		}
		rs.Close()
		if err := rs.Err(); err != nil || len(stale) == 0 {
			return false, err
		}
		for i := range stale {
			old := stale[i]
			nf := old
			nf.reprice(s.cat)
			if _, err := a.exec(updateFactQ, append(nf.args(), old.id)...); err != nil {
				return false, err
			}
			if err := a.recordPriceHistory(&nf); err != nil {
				return false, err
			}
			if oc, nc := contribOf(&old), contribOf(&nf); oc != nc {
				a.addContrib(oc, -1)
				a.addContrib(nc, 1)
			}
		}
		if err := a.flush(); err != nil {
			return false, err
		}
		if _, err := bumpGeneration(ctx, tx); err != nil {
			return false, err
		}
		left, err = remaining(ctx, tx, rev)
		return true, err
	})
	if err != nil {
		return 0, err
	}
	return left, nil
}
