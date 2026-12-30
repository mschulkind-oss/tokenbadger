package tags

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"
	"syscall"
	"time"
)

// Warning is a non-fatal problem in the stored log. A corrupt line must not
// brick every windowed endpoint that resolves `tag=` (PA-5), so it becomes a
// warning plus partial evidence, with its line number.
type Warning struct {
	Code string `json:"code"`
	Line int    `json:"line"`
}

// Append writes one record as one line, then syncs. The file is opened
// O_APPEND|O_CREATE|O_WRONLY at 0644 — the same append shape as the quota
// JSONL logs — so an existing file is never rewritten.
func Append(path string, rec Record) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Load reads every record in file order. A missing file is not an error:
// the store is empty and `/api/v1/tags` answers with no records.
func Load(path string) ([]Record, []Warning, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	defer f.Close()
	var records []Record
	var warnings []Warning
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	line := 0
	for sc.Scan() {
		line++
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(raw, &rec); err != nil {
			warnings = append(warnings, Warning{Code: CodeRecordInvalid, Line: line})
			continue
		}
		if err := rec.Validate(); err != nil {
			warnings = append(warnings, Warning{Code: CodeRecordInvalid, Line: line})
			continue
		}
		records = append(records, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, warnings, err
	}
	return records, warnings, nil
}

// Current projects the log to its current state: later records supersede
// earlier ones by slug, tombstones drop their target and add nothing, and
// survivors come back sorted by slug. A same-slug correction therefore
// keeps the slug resolvable while replacing the superseded body.
func Current(records []Record) []Record {
	order := make([]int, len(records))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ra, rb := records[order[a]], records[order[b]]
		if ra.CreatedAt.Equal(rb.CreatedAt) {
			return order[a] < order[b] // file order breaks ties
		}
		return ra.CreatedAt.Before(rb.CreatedAt)
	})
	live := map[string]Record{}
	for _, i := range order {
		rec := records[i]
		if rec.Supersedes != nil {
			delete(live, *rec.Supersedes)
		}
		if rec.Tombstone {
			continue
		}
		live[rec.Slug] = rec
	}
	out := make([]Record, 0, len(live))
	for _, rec := range live {
		out = append(out, rec)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Slug < out[b].Slug })
	return out
}

// Add validates a record against the current state and appends it. It never
// writes on failure: a duplicate live slug, a supersede naming nothing live,
// or a malformed field leaves the file byte-identical.
func Add(path string, rec Record) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	lf, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) }()

	records, _, err := Load(path)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, cur := range Current(records) {
		live[cur.Slug] = true
	}
	if rec.Supersedes != nil && !live[*rec.Supersedes] {
		return errf(CodeSupersedesUnknown, "%q", *rec.Supersedes)
	}
	if rec.Tombstone {
		// A tombstone drops its target and adds no slug, so it can never
		// create a duplicate.
		return Append(path, rec)
	}
	if live[rec.Slug] && (rec.Supersedes == nil || *rec.Supersedes != rec.Slug) {
		return errf(CodeDuplicateSlug, "%q", rec.Slug)
	}
	return Append(path, rec)
}

// Window intersects a requested window with the union of the named tags'
// current ranges (design §2.2 rule 3: a tag intersects the window, it never
// extends it). It returns the effective bounds and the slugs that resolve to
// no current record, which the caller fails closed on with 400. An empty
// intersection is returned as start >= end; the caller renders the empty
// state rather than unscoped rows.
func Window(current []Record, slugs []string, since, asOf time.Time) (time.Time, time.Time, []string) {
	if len(slugs) == 0 {
		return since, asOf, nil
	}
	bySlug := map[string]Record{}
	for _, rec := range current {
		bySlug[rec.Slug] = rec
	}
	var unionStart, unionEnd time.Time
	openEnd := false
	var unknown []string
	for _, slug := range slugs {
		rec, ok := bySlug[slug]
		if !ok {
			unknown = append(unknown, slug)
			continue
		}
		start, end := rec.Since, asOf
		if rec.Until != nil {
			end = *rec.Until
		} else if asOf.IsZero() {
			openEnd = true
		}
		if unionStart.IsZero() || start.Before(unionStart) {
			unionStart = start
		}
		if !openEnd && (unionEnd.IsZero() || end.After(unionEnd)) {
			unionEnd = end
		}
	}
	if len(unknown) > 0 {
		return since, asOf, unknown
	}
	if !since.IsZero() && unionStart.Before(since) {
		unionStart = since
	}
	if !openEnd && !unionEnd.IsZero() && (asOf.IsZero() || unionEnd.Before(asOf)) {
		asOf = unionEnd
	}
	return unionStart, asOf, nil
}
