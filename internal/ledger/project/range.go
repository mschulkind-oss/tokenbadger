package project

import (
	"context"
	"errors"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
)

// ErrEmptyRange is returned when the range holds no whole minute.
var ErrEmptyRange = errors.New("range-empty")

// Range answers a range-only usage v1 snapshot for [begin, end), counting a response when its minute starts inside.
func Range(ctx context.Context, r *ledger.Reader, begin, end time.Time, loc *time.Location) (usage.Snapshot, error) {
	if r == nil || loc == nil {
		return usage.Snapshot{}, errors.New("usage-projection-misconfigured")
	}
	lo, hi := minuteOf(begin), minuteOf(end)
	if lo >= hi {
		return usage.Snapshot{}, ErrEmptyRange
	}
	edges := []int64{lo, hi}
	rows, err := r.UsageRows(ctx, edges)
	if err != nil {
		return usage.Snapshot{}, err
	}
	out, stale := base(rows, loc)
	s := span{lo, hi}
	d := diags{}
	d.add("history-undated", rows.Undated)
	w := window(rows.Cells, edges, s, stale, d)
	w.Start, w.End = begin.In(loc).Format(time.RFC3339Nano), end.In(loc).Format(time.RFC3339Nano)
	addTotals(d, rows.Cells, edges, s)
	stamp := time.Now().UTC()
	out.GeneratedAt = &stamp
	out.RangeOnly = true
	out.Range = &w
	out.Diagnostics = d.list()
	return out, nil
}
