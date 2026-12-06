package ledger

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"
)

const maxDifferences = 100

// cells is one rollup row's comparable values; nil is NULL.
type cells []*int64

var foldMinutes = foldMinutesHead + factSums + foldMinutesTail

// foldMinutesV4 folds only the schema 4 columns, for the schema 1 migration that rebuilds them.
const foldMinutesV4 = foldMinutesHead + factSumsV4 + foldMinutesTail

const (
	foldMinutesHead = `SELECT (at_ms - ((at_ms % 60000) + 60000) % 60000) / 60000, workspace, harness, model, role, `
	foldMinutesTail = ` FROM facts WHERE at_ms IS NOT NULL GROUP BY 1, 2, 3, 4, 5`
)

var foldRuns = `SELECT r.harness, r.session_id, r.agent_id, ` + factSums + `, coalesce(sum(f.at_ms IS NULL), 0), min(f.at_ms), max(f.at_ms)
 FROM facts f JOIN runs r ON r.id = f.run_id GROUP BY f.run_id`

var runCols = append(append([]string{}, rollupNames...), "undated", "first_ms", "last_ms")

// loadCells reads rows of nKey text columns followed by integer columns.
func (a *answer) loadCells(q string, nKey, nVal int) (map[string]cells, error) {
	out := map[string]cells{}
	err := a.each(q, nil, func(rs *sql.Rows) error {
		keys := make([]sql.NullString, nKey)
		vals := make([]sql.NullInt64, nVal)
		dst := make([]any, 0, nKey+nVal)
		for i := range keys {
			dst = append(dst, &keys[i])
		}
		for i := range vals {
			dst = append(dst, &vals[i])
		}
		if err := rs.Scan(dst...); err != nil {
			return err
		}
		parts := make([]string, nKey)
		for i, k := range keys {
			parts[i] = k.String
		}
		c := make(cells, nVal)
		for i, v := range vals {
			if v.Valid {
				x := v.Int64
				c[i] = &x
			}
		}
		out[strings.Join(parts, "|")] = c
		return nil
	})
	return out, err
}

func sameCell(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// compare lists cell differences between stored and recomputed rows, in key order.
func compare(table string, cols []string, stored, fold map[string]cells, out []Difference) []Difference {
	keys := map[string]bool{}
	for k := range stored {
		keys[k] = true
	}
	for k := range fold {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		s, f := stored[k], fold[k]
		for i, col := range cols {
			var sv, fv *int64
			if s != nil {
				sv = s[i]
			}
			if f != nil {
				fv = f[i]
			}
			if (s == nil) != (f == nil) || !sameCell(sv, fv) {
				out = append(out, Difference{Table: table, Key: k, Column: col, Stored: sv, Recomputed: fv})
			}
		}
	}
	return out
}

// Verify recomputes both rollups from facts and lists differences.
func (r *Reader) Verify(ctx context.Context) (Verify, error) {
	a, err := r.begin(ctx)
	if err != nil {
		return Verify{}, err
	}
	defer a.close()
	v, err := a.verify()
	return v, readErr(err)
}

func (a *answer) verify() (Verify, error) {
	v := Verify{Generation: a.gen, Differences: []Difference{}}
	storedMin, err := a.loadCells(`SELECT minute, workspace, harness, model, role, `+rollupCols+` FROM minute_usage`, 5, nContrib)
	if err != nil {
		return v, err
	}
	foldMin, err := a.loadCells(foldMinutes, 5, nContrib)
	if err != nil {
		return v, err
	}
	storedRun, err := a.loadCells(`SELECT r.harness, r.session_id, r.agent_id, `+prefixed("t.", runCols)+`
	  FROM run_totals t JOIN runs r ON r.id = t.run_id`, 3, len(runCols))
	if err != nil {
		return v, err
	}
	foldRun, err := a.loadCells(foldRuns, 3, len(runCols))
	if err != nil {
		return v, err
	}
	v.MinuteRows, v.RunRows = int64(len(storedMin)), int64(len(storedRun))
	diffs := compare("minute_usage", rollupNames, storedMin, foldMin, nil)
	diffs = compare("run_totals", runCols, storedRun, foldRun, diffs)
	if diffs, err = a.requestRules(diffs); err != nil {
		return v, err
	}
	v.OK = len(diffs) == 0
	if len(diffs) > maxDifferences {
		diffs = diffs[:maxDifferences]
	}
	v.Differences = append(v.Differences, diffs...)
	return v, nil
}

func prefixed(p string, cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = p + c
	}
	return strings.Join(out, ", ")
}

// requestRules lists requests rows that break the one-call-one-fact rules: a fact that is missing, a held
// record with a fact, an untwinned record whose fact is not its own background fact, a fact twinned twice, a background fact next to an untaken legacy response, or a
// request named by a transcript whose fact is not marked as named.
func (a *answer) requestRules(out []Difference) ([]Difference, error) {
	one, zero := int64(1), int64(0)
	err := a.each(`SELECT request_id, rule FROM (SELECT q.request_id, CASE
	    WHEN q.fact_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM facts f WHERE f.id = q.fact_id) THEN 'fact-missing'
	    WHEN q.held AND q.fact_id IS NOT NULL THEN 'held-with-fact'
	    WHEN NOT q.twin AND q.fact_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM facts f WHERE f.id = q.fact_id
	      AND f.response_id = '`+BackgroundPrefix+`' || q.request_id) THEN 'fact-not-background'
	    WHEN q.twin AND EXISTS (SELECT 1 FROM requests o WHERE o.fact_id = q.fact_id AND o.twin = 1 AND o.request_id != q.request_id)
	      THEN 'fact-twinned-twice'
	    WHEN q.twin AND NOT q.by_tokens AND NOT EXISTS (SELECT 1 FROM facts f WHERE f.id = q.fact_id AND f.request_named = 1)
	      THEN 'named-fact-unmarked'
	  END AS rule FROM requests q WHERE q.harness = 'claude') WHERE rule IS NOT NULL
	  UNION SELECT q.request_id, 'background-near-legacy-response' FROM facts f INDEXED BY facts_legacy
	  JOIN runs r ON r.id = f.run_id JOIN requests q INDEXED BY requests_unresolved ON q.harness = 'claude'
	  AND q.session = r.session_id AND q.twin = 0 AND q.held = 0 AND q.model = f.model
	  AND (f.at_ms IS NULL OR q.at_ms BETWEEN f.at_ms AND f.at_ms + `+strconv.Itoa(matchWindow)+`)
	  WHERE f.harness = 'claude' AND f.request_named = 0 AND substr(f.response_id, 1, 8) != 'request:'
	  AND NOT EXISTS (SELECT 1 FROM requests t WHERE t.fact_id = f.id AND t.twin = 1)
	  ORDER BY 1, 2 LIMIT ?`,
		[]any{maxDifferences}, func(rs *sql.Rows) error {
			var d Difference
			d.Table, d.Stored, d.Recomputed = "requests", &one, &zero
			err := rs.Scan(&d.Key, &d.Column)
			out = append(out, d)
			return err
		})
	return out, err
}
