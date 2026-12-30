package ledger

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// UsageCounts are minute-rollup sums; the Missing counts are responses whose component is unknown. Priced
// counts the responses that carry a price; for subscription responses it, CostPico and Unpriced cover only a
// per-token provider's, so a plain subscription response is neither priced nor unpriced.
type UsageCounts struct {
	Responses, Input, Output, CacheRead, CacheWrite5m, CacheWrite1h, CacheWriteUnsplit, CostPico int64
	Priced                                                                                       int64
	Unpriced, NonTerminal, UnknownCounter, RouteAssumed, DurationInferred, ProviderUnknown       int64
	MissingInput, MissingOutput, MissingCacheRead, MissingCacheWrite                             int64
	Reasons                                                                                      map[string]int64 // unpriced responses by reason; "" when none was recorded
}

// UsageCell is the sum of one segment's minute rows for one workspace, harness and model, over both roles.
// UsageCounts are its metered responses; Subscription its subscription responses, never priced.
type UsageCell struct {
	Segment                   int
	Workspace, Harness, Model string
	UsageCounts
	Subscription UsageCounts
}

// UsageFiles counts tracked files by state.
type UsageFiles struct {
	Current, Behind, Errored, Gone int64
	BytesBehind, BytesConsumed     int64
}

// UsageRows is one read transaction's answer for the public usage projection.
type UsageRows struct {
	Generation   int64
	LastCommitAt *time.Time
	Files        UsageFiles
	Undated      int64       // responses with no timestamp, in no segment
	Cells        []UsageCell // sorted by segment, workspace, harness, model
}

// Generation reads the committed generation.
func (r *Reader) Generation(ctx context.Context) (int64, error) {
	var g int64
	err := r.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&g)
	return g, readErr(err)
}

// CacheProgress is the lightweight file-ingestion progress summary for heartbeats.
type CacheProgress struct {
	Phase          string
	Complete       bool
	FilesCompleted int64
	FilesPending   int64
	BytesCommitted int64
}

// CacheProgress queries only the tracked files table for heartbeat progress without
// aggregating minute_totals or usage rows.
func (r *Reader) CacheProgress(ctx context.Context) (CacheProgress, error) {
	a, err := r.begin(ctx)
	if err != nil {
		return CacheProgress{}, err
	}
	defer a.close()
	var current, behind, errored, bytesCommitted int64
	err = a.each(`SELECT state, count(*), coalesce(sum(consumed), 0) FROM files GROUP BY state`, nil, func(rs *sql.Rows) error {
		var state string
		var n, consumed int64
		if err := rs.Scan(&state, &n, &consumed); err != nil {
			return err
		}
		bytesCommitted += consumed
		switch FileState(state) {
		case Current:
			current = n
		case Behind:
			behind = n
		case Errored:
			errored = n
		}
		return nil
	})
	if err != nil {
		return CacheProgress{}, readErr(err)
	}
	phase := "ready"
	if behind > 0 {
		phase = "updating"
	}
	return CacheProgress{
		Phase:          phase,
		Complete:       behind == 0 && errored == 0,
		FilesCompleted: current,
		FilesPending:   behind,
		BytesCommitted: bytesCommitted,
	}, nil
}

// UsageRows sums minute rows into segments [edges[i], edges[i+1]) of UTC minute numbers.
func (r *Reader) UsageRows(ctx context.Context, edges []int64) (UsageRows, error) {
	if len(edges) < 2 || !sort.SliceIsSorted(edges, func(i, j int) bool { return edges[i] <= edges[j] }) {
		return UsageRows{}, refusal(400, "invalid-edges")
	}
	for i := 1; i < len(edges); i++ {
		if edges[i] == edges[i-1] {
			return UsageRows{}, refusal(400, "invalid-edges")
		}
	}
	a, err := r.begin(ctx)
	if err != nil {
		return UsageRows{}, err
	}
	defer a.close()
	out, err := a.usageRows(edges)
	return out, readErr(err)
}

type cellKey struct {
	seg              int
	ws, harness, mod string
}

func (a *answer) usageRows(edges []int64) (UsageRows, error) {
	out := UsageRows{Generation: a.gen}
	var last sql.NullString
	if err := a.row(`SELECT value FROM meta WHERE key = 'last_commit_ms'`).Scan(&last); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if last.Valid {
		ms, err := strconv.ParseInt(last.String, 10, 64)
		if err != nil {
			return out, err
		}
		t := time.UnixMilli(ms).UTC()
		out.LastCommitAt = &t
	}
	err := a.each(`SELECT state, count(*), coalesce(sum(max(size - consumed, 0)), 0), coalesce(sum(consumed), 0)
	  FROM files GROUP BY state`, nil, func(rs *sql.Rows) error {
		var state string
		var n, behind, consumed int64
		if err := rs.Scan(&state, &n, &behind, &consumed); err != nil {
			return err
		}
		out.Files.BytesConsumed += consumed
		switch FileState(state) {
		case Current:
			out.Files.Current = n
		case Behind:
			out.Files.Behind, out.Files.BytesBehind = n, behind
		case Errored:
			out.Files.Errored = n
		case Gone:
			out.Files.Gone = n
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if err := a.row(`SELECT coalesce(sum(undated), 0) FROM run_totals`).Scan(&out.Undated); err != nil {
		return out, err
	}
	n := len(edges) - 1
	values := make([]string, n)
	args := make([]any, 0, 3*n)
	for i := 0; i < n; i++ {
		values[i] = "(?, ?, ?)"
		args = append(args, i, edges[i], edges[i+1])
	}
	seg := `WITH seg(i, lo, hi) AS (VALUES ` + strings.Join(values, ", ") + `) `
	cells := map[cellKey]*UsageCell{}
	segOf := func(minute int64) int { return sort.Search(n, func(i int) bool { return edges[i+1] > minute }) }
	var x sums
	var k cellKey
	dst := append([]any{&k.seg, &k.ws, &k.harness, &k.mod}, x.ptrs()...)
	err = a.each(seg+`SELECT seg.i, m.workspace, m.harness, m.model, `+rollupSums("m.")+`
	  FROM seg JOIN minute_usage m ON m.minute >= seg.lo AND m.minute < seg.hi GROUP BY 1, 2, 3, 4`, args,
		func(rs *sql.Rows) error {
			if err := rs.Scan(dst...); err != nil {
				return err
			}
			cells[k] = &UsageCell{Segment: k.seg, Workspace: k.ws, Harness: k.harness, Model: k.mod, UsageCounts: counts(x),
				Subscription: subCounts(x)}
			return nil
		})
	if err != nil {
		return out, err
	}
	// Per-component unknowns and reasons are read from facts, only under minute rows that have any.
	join := ` FROM minute_usage m JOIN facts f ON f.workspace = m.workspace AND f.at_ms >= m.minute * 60000
	  AND f.at_ms < m.minute * 60000 + 60000 AND f.harness = m.harness AND f.model = m.model AND f.role = m.role
	  WHERE m.minute >= ? AND m.minute < ? AND `
	var minute int64
	var mi, mo, mr, mw int64
	var channel string
	err = a.each(`SELECT m.minute, m.workspace, m.harness, m.model, f.channel, sum(f.input IS NULL), sum(f.output IS NULL),
	  sum(f.cache_read IS NULL), sum((f.cw5m IS NULL) != (f.cw1h IS NULL) OR (f.cw5m IS NULL AND f.cw1h IS NULL AND f.cw_unsplit IS NULL))`+
		join+`(m.unknown_counter > 0 OR m.sub_unknown_counter > 0) AND f.unknown_counter = 1 GROUP BY 1, 2, 3, 4, 5`,
		[]any{edges[0], edges[n]}, func(rs *sql.Rows) error {
			if err := rs.Scan(&minute, &k.ws, &k.harness, &k.mod, &channel, &mi, &mo, &mr, &mw); err != nil {
				return err
			}
			k.seg = segOf(minute)
			if c := cells[k]; c != nil {
				dst := &c.UsageCounts
				if channel == chanSubscription {
					dst = &c.Subscription
				}
				dst.MissingInput += mi
				dst.MissingOutput += mo
				dst.MissingCacheRead += mr
				dst.MissingCacheWrite += mw
			}
			return nil
		})
	if err != nil {
		return out, err
	}
	var reason string
	var count int64
	err = a.each(`SELECT m.minute, m.workspace, m.harness, m.model, f.channel, coalesce(f.reason, ''), count(*)`+
		join+`((m.unpriced > 0 AND f.priced = 0 AND f.channel = 'metered') OR (m.sub_unpriced > 0 AND f.priced = 0 AND `+perTokenSQL+`)) GROUP BY 1, 2, 3, 4, 5, 6`,
		[]any{edges[0], edges[n]},
		func(rs *sql.Rows) error {
			if err := rs.Scan(&minute, &k.ws, &k.harness, &k.mod, &channel, &reason, &count); err != nil {
				return err
			}
			k.seg = segOf(minute)
			if c := cells[k]; c != nil {
				dst := &c.UsageCounts
				if channel == chanSubscription {
					dst = &c.Subscription
				}
				dst.Reasons[reason] += count
			}
			return nil
		})
	if err != nil {
		return out, err
	}
	out.Cells = make([]UsageCell, 0, len(cells))
	for _, c := range cells {
		out.Cells = append(out.Cells, *c)
	}
	sort.Slice(out.Cells, func(i, j int) bool {
		a, b := out.Cells[i], out.Cells[j]
		if a.Segment != b.Segment {
			return a.Segment < b.Segment
		}
		if a.Workspace != b.Workspace {
			return a.Workspace < b.Workspace
		}
		if a.Harness != b.Harness {
			return a.Harness < b.Harness
		}
		return a.Model < b.Model
	})
	return out, nil
}

func counts(s sums) UsageCounts {
	return UsageCounts{Responses: s[cResponses] - s[cSubResponses], Input: s[cIn], Output: s[cOut], CacheRead: s[cCR], CacheWrite5m: s[cW5],
		CacheWrite1h: s[cW1], CacheWriteUnsplit: s[cUn], CostPico: s[cCost], Priced: s[cResponses] - s[cSubResponses] - s[cUnpriced],
		Unpriced:    s[cUnpriced],
		NonTerminal: s[cNonTerminal], UnknownCounter: s[cUnknown], RouteAssumed: s[cRouteAssumed],
		DurationInferred: s[cInferred], ProviderUnknown: s[cProviderUnknown], Reasons: map[string]int64{}}
}

func subCounts(s sums) UsageCounts {
	return UsageCounts{Responses: s[cSubResponses], Input: s[cSubIn], Output: s[cSubOut], CacheRead: s[cSubCR],
		CacheWrite5m: s[cSubW5], CacheWrite1h: s[cSubW1], CacheWriteUnsplit: s[cSubUn], NonTerminal: s[cSubNonTerminal],
		UnknownCounter: s[cSubUnknown], CostPico: s[cSubCost], Priced: s[cSubPriced], Unpriced: s[cSubUnpriced],
		Reasons: map[string]int64{}}
}
