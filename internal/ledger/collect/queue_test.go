package collect

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

// queueFiles writes n recent transcripts of one response each into a new workspace.
func queueFiles(t *testing.T, n int) (workspace string) {
	t.Helper()
	d := tempDir(t)
	project := filepath.Join(claudeRoot(d), "-placeholder-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		first, rest := activeResponse(i, 0, t0)
		ledgertest.Append(t, filepath.Join(project, activeSession(i)+".jsonl"), append(first, rest...)...)
	}
	return d
}

// counting records the size of every ApplyAll call; fail, when set, may rewrite a call's batches.
type counting struct {
	Store
	mu    sync.Mutex
	calls []int
	fail  func(call int, bs []ledger.Batch) error
}

func (s *counting) ApplyAll(ctx context.Context, bs []ledger.Batch) ([]ledger.Applied, error) {
	s.mu.Lock()
	s.calls = append(s.calls, len(bs))
	n := len(s.calls)
	s.mu.Unlock()
	if s.fail != nil {
		if err := s.fail(n, bs); err != nil {
			return nil, err
		}
	}
	return s.Store.ApplyAll(ctx, bs)
}

func (s *counting) sizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// factRows lists every fact by response, run and counters, without row ids.
func factRows(t *testing.T, state string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(state, ledger.FileName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(`SELECT f.response_id, r.session_id, f.output, f.cache_read, f.cost_pico, f.terminal
	  FROM facts f JOIN runs r ON r.id = f.run_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var id, session string
		var out_, cr, cost, term sql.NullInt64
		if err := rs.Scan(&id, &session, &out_, &cr, &cost, &term); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(id, session, out_, cr, cost, term))
	}
	slices.Sort(out)
	return out
}

// referenceFacts syncs workspace into a fresh ledger with nothing in the way.
func referenceFacts(t *testing.T, workspace string) []string {
	t.Helper()
	state := realState(t)
	s := openReal(t, state)
	defer s.Close()
	mustSync(t, New(opts(s, rootsOf(workspace))))
	return factRows(t, state)
}

// checkCaughtUp fails unless every cursor is at its file's end and the ledger verifies.
func checkCaughtUp(t *testing.T, s *ledger.Store, state string, files int) {
	t.Helper()
	curs, err := s.Cursors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(curs) != files {
		t.Fatalf("%d cursors, want %d", len(curs), files)
	}
	for _, c := range curs {
		if c.Consumed == 0 || c.Consumed != c.Size || c.State != ledger.Current {
			t.Errorf("cursor %s at %d of %d, %s", c.Path, c.Consumed, c.Size, c.State)
		}
	}
	verifyOK(t, openReader(t, state))
}

func TestPassCommitsOnce(t *testing.T) {
	const n = 5
	st := &counting{Store: openReal(t, realState(t))}
	c := New(opts(st, rootsOf(queueFiles(t, n))))
	mustSync(t, c)
	if got := st.sizes(); !slices.Equal(got, []int{n}) {
		t.Errorf("ApplyAll calls %v, want one call of %d steps", got, n)
	}
	mustSync(t, c)
	if got := st.sizes(); len(got) != 1 {
		t.Errorf("a sync with nothing new committed again: %v", got)
	}
}

func TestCommitWindowEndsALongPass(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	o := opts(nil, rootsOf(queueFiles(t, 5)))
	st := &counting{Store: openReal(t, realState(t))}
	o.Store = st
	o.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	// Every read takes a whole window, so the queue is due after every second step.
	o.Open = func(p string) (*os.File, error) {
		mu.Lock()
		now = now.Add(CommitWindow)
		mu.Unlock()
		return openNoFollow(p)
	}
	mustSync(t, New(o))
	if got := st.sizes(); !slices.Equal(got, []int{2, 2, 1}) {
		t.Errorf("ApplyAll calls %v, want [2 2 1]", got)
	}
}

func TestShutdownFlushesQueuedSteps(t *testing.T) {
	state := realState(t)
	s := openReal(t, state)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var opens int
	o := opts(s, rootsOf(queueFiles(t, 5)))
	o.Open = func(p string) (*os.File, error) {
		if opens++; opens == 2 {
			cancel()
		}
		return openNoFollow(p)
	}
	if err := New(o).Run(ctx); err != nil {
		t.Fatal(err)
	}
	curs, err := s.Cursors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, c := range curs {
		if c.Consumed > 0 {
			read++
			if c.Consumed != c.Size {
				t.Errorf("%s: consumed %d of %d", c.Path, c.Consumed, c.Size)
			}
		}
	}
	if read != 2 {
		t.Errorf("%d files committed after shutdown, want the 2 read before it", read)
	}
	verifyOK(t, openReader(t, state))
}

func TestFailedStepCommitsTheOnesBefore(t *testing.T) {
	const n = 5
	ws := queueFiles(t, n)
	want := referenceFacts(t, ws)
	state := realState(t)
	s := openReal(t, state)
	st := &counting{Store: s}
	st.fail = func(call int, bs []ledger.Batch) error {
		if call == 1 && len(bs) > 1 {
			bs[1].Cursor.ID = 0 // the store refuses a cursor it does not know
		}
		return nil
	}
	c := New(opts(st, rootsOf(ws)))
	if _, err := c.Sync(context.Background()); codeOf(err) != "ledger-write-failed" {
		t.Fatalf("Sync: %v, want ledger-write-failed", err)
	}
	curs, err := s.Cursors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var read int
	for _, cur := range curs {
		if cur.Consumed > 0 {
			read++
		}
	}
	if read != 1 {
		t.Errorf("%d files committed, want only the step before the failure", read)
	}
	mustSync(t, c)
	if got := factRows(t, state); !slices.Equal(got, want) {
		t.Errorf("facts after the retry differ from a clean sync:\n got %v\nwant %v", got, want)
	}
	checkCaughtUp(t, s, state, n)
}

func TestCrashBeforeCommitRereads(t *testing.T) {
	const n = 5
	ws := queueFiles(t, n)
	want := referenceFacts(t, ws)
	state := realState(t)
	s := openReal(t, state)
	// The process dies while the queue holds every step: the commit never reaches the store.
	crash := errors.New("ledger-write-failed: crashed")
	dead := &counting{Store: s, fail: func(int, []ledger.Batch) error { return crash }}
	if _, err := New(opts(dead, rootsOf(ws))).Sync(context.Background()); !errors.Is(err, crash) {
		t.Fatalf("Sync: %v", err)
	}
	if got := factRows(t, state); len(got) != 0 {
		t.Fatalf("facts committed before the crash: %v", got)
	}
	mustSync(t, New(opts(s, rootsOf(ws))))
	if got := factRows(t, state); !slices.Equal(got, want) {
		t.Errorf("facts after restart differ from a clean sync:\n got %v\nwant %v", got, want)
	}
	checkCaughtUp(t, s, state, n)
}

// TestCancelledSyncWithFailedCommitRereads cancels a Sync whose final commit then fails. The
// write error must be reported, and a second Sync on the same collector must read the lost
// steps again rather than trust cursors that never reached the ledger.
func TestCancelledSyncWithFailedCommitRereads(t *testing.T) {
	const n = 5
	ws := queueFiles(t, n)
	want := referenceFacts(t, ws)
	state := realState(t)
	s := openReal(t, state)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lost := errors.New("ledger-write-failed: commit lost")
	failing := true
	st := &counting{Store: s, fail: func(int, []ledger.Batch) error {
		if failing {
			cancel()
			return lost
		}
		return nil
	}}
	c := New(opts(st, rootsOf(ws)))
	if _, err := c.Sync(ctx); !errors.Is(err, lost) {
		t.Fatalf("Sync: %v, want the write error", err)
	}
	failing = false
	mustSync(t, c)
	if got := factRows(t, state); !slices.Equal(got, want) {
		t.Errorf("facts after the retry differ from a clean sync:\n got %v\nwant %v", got, want)
	}
	checkCaughtUp(t, s, state, n)
}
