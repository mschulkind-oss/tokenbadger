package ledger

import (
	"context"
	"strings"
	"time"
)

// WorkloadShapeQuery filters recorded ledger facts to derive a stratified token mix.
type WorkloadShapeQuery struct {
	Since     *time.Time
	Until     *time.Time
	Role      string
	Model     string
	Harness   string
	Workspace string
}

// WorkloadShapeCounts holds aggregated token counts and matched fact count for a ledger slice.
type WorkloadShapeCounts struct {
	Input        int64
	Output       int64
	CacheRead    int64
	CacheWrite   int64
	MatchedFacts int64
}

// WorkloadShape executes a read-only SQLite query over facts joined with runs,
// summing token counts without double-counting cw_unsplit.
func (r *Reader) WorkloadShape(ctx context.Context, q WorkloadShapeQuery) (WorkloadShapeCounts, error) {
	a, err := r.begin(ctx)
	if err != nil {
		return WorkloadShapeCounts{}, err
	}
	defer a.close()

	var where []string
	var args []any
	if q.Since != nil {
		where = append(where, "f.at_ms >= ?")
		args = append(args, q.Since.UnixMilli())
	}
	if q.Until != nil {
		where = append(where, "f.at_ms < ?")
		args = append(args, q.Until.UnixMilli())
	}
	if q.Role != "" {
		where = append(where, "(f.role = ? OR coalesce(r.agent_type, '') = ?)")
		args = append(args, q.Role, q.Role)
	}
	if q.Model != "" {
		where = append(where, "f.model = ?")
		args = append(args, q.Model)
	}
	if q.Harness != "" {
		where = append(where, "f.harness = ?")
		args = append(args, q.Harness)
	}
	if q.Workspace != "" {
		where = append(where, "f.workspace = ?")
		args = append(args, q.Workspace)
	}

	query := `SELECT
		coalesce(sum(f.input), 0),
		coalesce(sum(f.output), 0),
		coalesce(sum(f.cache_read), 0),
		coalesce(sum(f.cw5m), 0) + coalesce(sum(f.cw1h), 0) +
			coalesce(sum(CASE WHEN f.cw5m IS NULL AND f.cw1h IS NULL THEN f.cw_unsplit END), 0),
		count(*)
	FROM facts f
	JOIN runs r ON r.id = f.run_id`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}

	var out WorkloadShapeCounts
	err = a.row(query, args...).Scan(
		&out.Input,
		&out.Output,
		&out.CacheRead,
		&out.CacheWrite,
		&out.MatchedFacts,
	)
	return out, readErr(err)
}
