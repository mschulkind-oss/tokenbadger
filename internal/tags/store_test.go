package tags

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ts(t *testing.T, v string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatalf("parse %q: %v", v, err)
	}
	return parsed.UTC()
}

func record(t *testing.T, slug, label, since, created string) Record {
	t.Helper()
	return Record{
		Slug: slug, Label: label, Since: ts(t, since),
		CreatedBy: "agent", CreatedAt: ts(t, created),
	}
}

func ptr(s string) *string { return &s }

func mustAdd(t *testing.T, path string, rec Record) {
	t.Helper()
	if err := Add(path, rec); err != nil {
		t.Fatalf("Add(%s): %v", rec.Slug, err)
	}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want error %s, got nil", code)
	}
	if err.Error() != code && !strings.HasPrefix(err.Error(), code+":") {
		t.Fatalf("error = %q, want %s", err.Error(), code)
	}
}

// TestAppendCreatesOneLine: the first write creates the file with one line.
func TestAppendCreatesOneLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "streamlake-pinned", "Pinned to StreamLake", "2026-10-07T18:12:00Z", "2026-10-22T09:14:03Z"))
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := strings.Count(string(body), "\n"); got != 1 {
		t.Fatalf("lines = %d, want 1: %s", got, body)
	}
	recs, warns, err := Load(path)
	if err != nil || len(warns) != 0 || len(recs) != 1 {
		t.Fatalf("Load = %d records, %v warnings, %v", len(recs), warns, err)
	}
}

// TestAppendTwiceNeverRewrites: the load-bearing invariant. A second append
// leaves the first bytes untouched.
func TestAppendTwiceNeverRewrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "a", "First", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z"))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	mustAdd(t, path, record(t, "b", "Second", "2026-10-02T00:00:00Z", "2026-10-22T09:01:00Z"))
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatalf("append rewrote the file:\nbefore=%s\nafter=%s", before, after)
	}
	if got := strings.Count(string(after), "\n"); got != 2 {
		t.Fatalf("lines = %d, want 2", got)
	}
}

// TestDuplicateLiveSlugRejected: a second live record for one slug fails
// and the file is unchanged.
func TestDuplicateLiveSlugRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "streamlake-pinned", "Pinned", "2026-10-07T18:12:00Z", "2026-10-22T09:00:00Z"))
	before, _ := os.ReadFile(path)
	err := Add(path, record(t, "streamlake-pinned", "Pinned again", "2026-10-07T18:12:00Z", "2026-10-22T09:01:00Z"))
	wantCode(t, err, CodeDuplicateSlug)
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a rejected duplicate wrote to the file")
	}
}

// TestSameSlugSupersedeKeepsSlugResolvable: a correction in place leaves one
// current record, and a saved tag= deep link still resolves.
func TestSameSlugSupersedeKeepsSlugResolvable(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "streamlake-pinned", "Pinned to StreamLake", "2026-10-07T18:12:00Z", "2026-10-22T09:00:00Z"))
	correction := record(t, "streamlake-pinned", "Pinned to StreamLake (corrected)", "2026-10-07T18:12:00Z", "2026-10-22T09:01:00Z")
	correction.Supersedes = ptr("streamlake-pinned")
	mustAdd(t, path, correction)

	recs, warns, err := Load(path)
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load: %v %v", warns, err)
	}
	if len(recs) != 2 {
		t.Fatalf("log has %d records, want both", len(recs))
	}
	cur := Current(recs)
	if len(cur) != 1 || cur[0].Label != "Pinned to StreamLake (corrected)" {
		t.Fatalf("current = %+v", cur)
	}
	if cur[0].Slug != "streamlake-pinned" {
		t.Fatalf("slug = %q, deep links would break", cur[0].Slug)
	}
}

// TestCrossSlugSupersedeChain resolves to one current tag.
func TestCrossSlugSupersedeChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "old", "Old", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z"))
	second := record(t, "mid", "Mid", "2026-10-01T00:00:00Z", "2026-10-22T09:01:00Z")
	second.Supersedes = ptr("old")
	mustAdd(t, path, second)
	third := record(t, "new", "New", "2026-10-01T00:00:00Z", "2026-10-22T09:02:00Z")
	third.Supersedes = ptr("mid")
	mustAdd(t, path, third)

	recs, _, _ := Load(path)
	cur := Current(recs)
	if len(cur) != 1 || cur[0].Slug != "new" {
		t.Fatalf("current = %+v, want only new", cur)
	}
}

// TestTombstoneDropsBoth: a removal drops its target and adds no new slug.
func TestTombstoneDropsBoth(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "gone", "Gone", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z"))
	remove := record(t, "gone", "removed", "2026-10-01T00:00:00Z", "2026-10-22T09:01:00Z")
	remove.Supersedes = ptr("gone")
	remove.Tombstone = true
	mustAdd(t, path, remove)
	recs, _, _ := Load(path)
	if cur := Current(recs); len(cur) != 0 {
		t.Fatalf("current = %+v, want empty", cur)
	}
}

// TestSupersedesUnknownRejected: a supersede must name a live record.
func TestSupersedesUnknownRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	rec := record(t, "new", "New", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z")
	rec.Supersedes = ptr("never-existed")
	wantCode(t, Add(path, rec), CodeSupersedesUnknown)
}

// TestUnparseableLineWarns: a corrupt line does not brick the store.
func TestUnparseableLineWarns(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	mustAdd(t, path, record(t, "a", "A", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z"))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.WriteString("{not json\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	f.Close()
	mustAdd(t, path, record(t, "b", "B", "2026-10-01T00:00:00Z", "2026-10-22T09:01:00Z"))

	recs, warns, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("survivors = %d, want 2", len(recs))
	}
	if len(warns) != 1 || warns[0].Code != CodeRecordInvalid || warns[0].Line != 2 {
		t.Fatalf("warnings = %+v", warns)
	}
}

// TestValidationRejects covers the field rules.
func TestValidationRejects(t *testing.T) {
	base := record(t, "ok", "Ok", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z")

	bad := base
	bad.Slug = "Not A Slug"
	wantCode(t, bad.Validate(), CodeSlugInvalid)

	bad = base
	bad.Label = ""
	wantCode(t, bad.Validate(), CodeLabelRequired)

	bad = base
	until := ts(t, "2026-09-01T00:00:00Z")
	bad.Until = &until
	wantCode(t, bad.Validate(), CodeUntilBeforeSince)

	bad = base
	bad.CreatedBy = "robot"
	wantCode(t, bad.Validate(), CodeCreatedByInvalid)

	tomb := base
	tomb.Tombstone = true
	wantCode(t, tomb.Validate(), CodeSupersedesRequired)
}

// TestPathResolutionOrder: flag > tags.path > db_dir.
func TestPathResolutionOrder(t *testing.T) {
	dir := t.TempDir()
	if got := Resolve("/flag/tags.jsonl", "/config/tags.jsonl", dir); got != "/flag/tags.jsonl" {
		t.Fatalf("explicit = %q", got)
	}
	if got := Resolve("", "/config/tags.jsonl", dir); got != "/config/tags.jsonl" {
		t.Fatalf("configured = %q", got)
	}
	if got := Resolve("", "", dir); got != filepath.Join(dir, FileName) {
		t.Fatalf("default = %q", got)
	}
}

func TestWindowOpenEndedAndClosedUnion(t *testing.T) {
	closedUntil := ts(t, "2026-10-10T00:00:00Z")
	closed := record(t, "closed", "Closed", "2026-10-01T00:00:00Z", "2026-10-01T00:00:00Z")
	closed.Until = &closedUntil

	open := record(t, "open", "Open", "2026-10-12T00:00:00Z", "2026-10-12T00:00:00Z")
	current := []Record{closed, open}

	// Both orders with asOf.IsZero() must keep the upper bound unbounded (zero)
	// rather than clamping to closed.Until (which would even produce until < open.Since).
	for _, slugs := range [][]string{{"closed", "open"}, {"open", "closed"}} {
		start, end, unknown := Window(current, slugs, time.Time{}, time.Time{})
		if len(unknown) != 0 {
			t.Fatalf("Window(%v) unknown = %v", slugs, unknown)
		}
		if !start.Equal(closed.Since) {
			t.Fatalf("Window(%v) start = %v, want %v", slugs, start, closed.Since)
		}
		if !end.IsZero() {
			t.Fatalf("Window(%v) end = %v, want zero (unbounded)", slugs, end)
		}
	}

	// When asOf is provided, the union of an open-ended tag and a closed tag
	// ends at asOf (unless closed.Until > asOf, still clamped to asOf).
	asOf := ts(t, "2026-10-20T00:00:00Z")
	start, end, unknown := Window(current, []string{"closed", "open"}, time.Time{}, asOf)
	if len(unknown) != 0 || !start.Equal(closed.Since) || !end.Equal(asOf) {
		t.Fatalf("Window with asOf = (%v, %v, %v), want (%v, %v, nil)", start, end, unknown, closed.Since, asOf)
	}

	// Closed-only union clamps to the latest closed.Until when before asOf.
	closed2Until := ts(t, "2026-10-15T00:00:00Z")
	closed2 := record(t, "closed2", "Closed 2", "2026-10-05T00:00:00Z", "2026-10-05T00:00:00Z")
	closed2.Until = &closed2Until
	start, end, unknown = Window([]Record{closed, closed2}, []string{"closed", "closed2"}, time.Time{}, asOf)
	if len(unknown) != 0 || !start.Equal(closed.Since) || !end.Equal(closed2Until) {
		t.Fatalf("Window closed union = (%v, %v, %v), want (%v, %v, nil)", start, end, unknown, closed.Since, closed2Until)
	}
}

func TestAuditP2S9_TagsValidationLoadAndConcurrentAdd(t *testing.T) {
	// 1. Zero CreatedAt must be rejected by Validate.
	r := record(t, "ok", "Ok", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z")
	r.CreatedAt = time.Time{}
	wantCode(t, r.Validate(), CodeCreatedAtInvalid)

	// 2. Load must validate records and warn with CodeRecordInvalid on valid JSON
	// that fails field validation (e.g. "{}"), skipping it.
	dir := t.TempDir()
	path := Path(dir)
	mustAdd(t, path, record(t, "a", "A", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z"))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.WriteString("{}\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	f.Close()

	recs, warns, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(recs) != 1 || recs[0].Slug != "a" {
		t.Fatalf("expected only valid record 'a', got %+v", recs)
	}
	if len(warns) != 1 || warns[0].Code != CodeRecordInvalid || warns[0].Line != 2 {
		t.Fatalf("warnings = %+v, want 1 warning at line 2", warns)
	}

	// 3. Concurrent Add of the same slug must serialize via flock and allow only one winner.
	concPath := filepath.Join(dir, "concurrent.jsonl")
	const workers = 8
	errs := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		go func(idx int) {
			<-start
			rec := record(t, "race-slug", "Race", "2026-10-01T00:00:00Z", "2026-10-22T09:00:00Z")
			errs <- Add(concPath, rec)
		}(i)
	}
	close(start)
	var okCount, dupCount int
	for i := 0; i < workers; i++ {
		e := <-errs
		if e == nil {
			okCount++
		} else {
			dupCount++
		}
	}
	if okCount != 1 || dupCount != workers-1 {
		t.Fatalf("concurrent Add: ok=%d dup=%d, want 1/%d", okCount, dupCount, workers-1)
	}
}

func TestWindowEdgeCases(t *testing.T) {
	closedUntil := ts(t, "2026-10-10T00:00:00Z")
	closed := record(t, "closed", "Closed", "2026-10-01T00:00:00Z", "2026-10-01T00:00:00Z")
	closed.Until = &closedUntil
	current := []Record{closed}

	reqSince := ts(t, "2026-10-03T00:00:00Z")
	reqAsOf := ts(t, "2026-10-20T00:00:00Z")

	// Empty slug list returns requested bounds untouched.
	start, end, unknown := Window(current, nil, reqSince, reqAsOf)
	if len(unknown) != 0 || !start.Equal(reqSince) || !end.Equal(reqAsOf) {
		t.Fatalf("empty slugs = (%v, %v, %v), want (%v, %v, nil)", start, end, unknown, reqSince, reqAsOf)
	}

	// Unknown slugs fail closed with the missing slugs and leave bounds unchanged.
	start, end, unknown = Window(current, []string{"closed", "missing-a", "missing-b"}, reqSince, reqAsOf)
	if !start.Equal(reqSince) || !end.Equal(reqAsOf) || len(unknown) != 2 || unknown[0] != "missing-a" || unknown[1] != "missing-b" {
		t.Fatalf("unknown slugs = (%v, %v, %v)", start, end, unknown)
	}

	// Requested since later than tag.Since clamps start to requested since.
	start, end, unknown = Window(current, []string{"closed"}, reqSince, reqAsOf)
	if len(unknown) != 0 || !start.Equal(reqSince) || !end.Equal(closedUntil) {
		t.Fatalf("clamped since = (%v, %v, %v), want (%v, %v, nil)", start, end, unknown, reqSince, closedUntil)
	}

	// Closed-only tag with zero asOf clamps end to tag.Until.
	start, end, unknown = Window(current, []string{"closed"}, time.Time{}, time.Time{})
	if len(unknown) != 0 || !start.Equal(closed.Since) || !end.Equal(closedUntil) {
		t.Fatalf("closed with zero asOf = (%v, %v, %v), want (%v, %v, nil)", start, end, unknown, closed.Since, closedUntil)
	}

	// Disjoint window (tag.Until < reqSince) yields empty intersection (start >= end).
	afterUntil := ts(t, "2026-10-15T00:00:00Z")
	start, end, unknown = Window(current, []string{"closed"}, afterUntil, reqAsOf)
	if len(unknown) != 0 || start.Before(end) {
		t.Fatalf("disjoint window = (%v, %v, %v), want start >= end", start, end, unknown)
	}
}
