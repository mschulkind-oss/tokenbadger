package ledger

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// ResourceScopeHost identifies host-wide CPU, memory, and GPU samples.
	ResourceScopeHost = "host"
	// ResourceScopeJail identifies cgroup v2 jail/container samples.
	ResourceScopeJail = "jail"
	// ResourceScopeAgent identifies per-agent /proc rollup samples.
	ResourceScopeAgent = "agent"

	// ResourceRetentionDays is the default retention window for resource_samples.
	ResourceRetentionDays = 30
)

var ErrInvalidResourceScope = errors.New("invalid-resource-scope")

// ResourceSample is one periodic read-only host, jail, or agent CPU/RAM/GPU sample.
type ResourceSample struct {
	ID          int64    `json:"id,omitempty"`
	AtMS        int64    `json:"at_ms"`
	Scope       string   `json:"scope"`
	ScopeID     string   `json:"scope_id"`
	CPUPct      float64  `json:"cpu_pct"`
	MemRSSBytes int64    `json:"mem_rss_bytes"`
	GPUUtilPct  *float64 `json:"gpu_util_pct,omitempty"`
	GPUMemBytes *int64   `json:"gpu_mem_bytes,omitempty"`
	ActiveProcs int64    `json:"active_procs"`
}

// ResourceSampleQuery filters rows returned by QueryResourceSamples.
type ResourceSampleQuery struct {
	SinceMS int64
	UntilMS int64
	Scope   string
	ScopeID string
	Limit   int
}

func validResourceScope(scope string) bool {
	return scope == ResourceScopeHost || scope == ResourceScopeJail || scope == ResourceScopeAgent
}

// InsertResourceSamples appends a batch of resource samples in a single transaction.
func (s *Store) InsertResourceSamples(ctx context.Context, samples []ResourceSample) (int, error) {
	if len(samples) == 0 {
		return 0, nil
	}
	for _, sample := range samples {
		if !validResourceScope(sample.Scope) {
			return 0, ErrInvalidResourceScope
		}
	}
	inserted := 0
	err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO resource_samples (
  at_ms, scope, scope_id, cpu_pct, mem_rss_bytes, gpu_util_pct, gpu_mem_bytes, active_procs
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return false, err
		}
		defer stmt.Close()
		for _, sample := range samples {
			var gpuUtil any
			if sample.GPUUtilPct != nil {
				gpuUtil = *sample.GPUUtilPct
			}
			var gpuMem any
			if sample.GPUMemBytes != nil {
				gpuMem = *sample.GPUMemBytes
			}
			if _, err := stmt.ExecContext(ctx,
				sample.AtMS,
				sample.Scope,
				sample.ScopeID,
				sample.CPUPct,
				sample.MemRSSBytes,
				gpuUtil,
				gpuMem,
				sample.ActiveProcs,
			); err != nil {
				return false, err
			}
			inserted++
		}
		return inserted > 0, nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// PruneResourceSamples deletes samples strictly older than cutoffMS.
func (s *Store) PruneResourceSamples(ctx context.Context, cutoffMS int64) (int64, error) {
	var deleted int64
	err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM resource_samples WHERE at_ms < ?`, cutoffMS)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		deleted = n
		return n > 0, nil
	})
	return deleted, err
}

// QueryResourceSamples returns matching resource samples ordered by (at_ms, id).
func (s *Store) QueryResourceSamples(ctx context.Context, q ResourceSampleQuery) ([]ResourceSample, error) {
	return queryResourceSamples(ctx, s.db, q)
}

// QueryResourceSamples returns matching resource samples ordered by (at_ms, id).
// On pre-v10 read-only databases lacking resource_samples, it returns an empty slice and nil error.
func (r *Reader) QueryResourceSamples(ctx context.Context, q ResourceSampleQuery) ([]ResourceSample, error) {
	return queryResourceSamples(ctx, r.db, q)
}

func isMissingTableErr(err error, table string) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") && strings.Contains(msg, strings.ToLower(table))
}

func queryResourceSamples(ctx context.Context, db *sql.DB, q ResourceSampleQuery) ([]ResourceSample, error) {
	var where []string
	var args []any
	if q.SinceMS > 0 {
		where = append(where, `at_ms >= ?`)
		args = append(args, q.SinceMS)
	}
	if q.UntilMS > 0 {
		where = append(where, `at_ms < ?`)
		args = append(args, q.UntilMS)
	}
	if q.Scope != "" {
		where = append(where, `scope = ?`)
		args = append(args, q.Scope)
	}
	if q.ScopeID != "" {
		where = append(where, `scope_id = ?`)
		args = append(args, q.ScopeID)
	}

	query := `SELECT id, at_ms, scope, scope_id, cpu_pct, mem_rss_bytes, gpu_util_pct, gpu_mem_bytes, active_procs FROM resource_samples`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, ` AND `)
	}
	query += ` ORDER BY at_ms ASC, id ASC`
	if q.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, q.Limit)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		if isMissingTableErr(err, "resource_samples") {
			return []ResourceSample{}, nil
		}
		return nil, err
	}
	defer rows.Close()

	out := []ResourceSample{}
	for rows.Next() {
		var sample ResourceSample
		var gpuUtil sql.NullFloat64
		var gpuMem sql.NullInt64
		if err := rows.Scan(
			&sample.ID,
			&sample.AtMS,
			&sample.Scope,
			&sample.ScopeID,
			&sample.CPUPct,
			&sample.MemRSSBytes,
			&gpuUtil,
			&gpuMem,
			&sample.ActiveProcs,
		); err != nil {
			return nil, err
		}
		if gpuUtil.Valid {
			v := gpuUtil.Float64
			sample.GPUUtilPct = &v
		}
		if gpuMem.Valid {
			v := gpuMem.Int64
			sample.GPUMemBytes = &v
		}
		out = append(out, sample)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
