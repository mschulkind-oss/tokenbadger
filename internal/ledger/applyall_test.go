package ledger

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// threeFiles stores three transcript cursors and the batch that advances each over its lines.
func threeFiles(t *testing.T, s *Store) []Batch {
	t.Helper()
	var bs []Batch
	for i := range 3 {
		session := fmt.Sprintf("s%d", i)
		c := fileCursor(t, s, event.Claude, "/p/"+session+".jsonl", "ws", session, "", false)
		k := claudeKey(session, "")
		lines := []event.Line{
			rl(rsp{run: k, id: session + "-m1", model: fable, at: t0.Add(time.Duration(i) * time.Second), out: ip(5), terminal: true}.ev()),
			rl(rsp{run: k, id: session + "-m2", model: fable, at: t0.Add(time.Minute), out: ip(7), terminal: true}.ev()),
		}
		c.Consumed, c.Size, c.State = int64(len(lines)), int64(len(lines)), Current
		bs = append(bs, Batch{Cursor: c, Lines: lines})
	}
	return bs
}

// cursorsOf lists the stored cursors without inode numbers, which differ between test stores.
func cursorsOf(t *testing.T, s *Store) []Cursor {
	t.Helper()
	cs, err := s.Cursors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i := range cs {
		cs[i].Ino = 0
	}
	return cs
}

// stepwiseRef applies bs one Apply at a time to a fresh store and returns its snapshot and cursors.
func stepwiseRef(t *testing.T, bs []Batch) (snapshot, []Cursor) {
	t.Helper()
	s := openTest(t)
	ref := threeFiles(t, s)
	for i := range bs {
		ref[i].Lines = bs[i].Lines
		if _, err := s.Apply(context.Background(), ref[i]); err != nil {
			t.Fatal(err)
		}
	}
	checkFold(t, s)
	return snap(t, s), cursorsOf(t, s)
}

func TestApplyAllMatchesStepwiseWithOneGeneration(t *testing.T) {
	s := openTest(t)
	bs := threeFiles(t, s)
	g := gen(t, s)
	out, err := s.ApplyAll(context.Background(), bs)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 || gen(t, s) != g+1 {
		t.Fatalf("applied %+v, generation %d -> %d; want 3 results and one bump", out, g, gen(t, s))
	}
	for i, a := range out {
		if a.Facts != 2 || a.Generation != g+1 {
			t.Errorf("batch %d: %+v", i, a)
		}
	}
	checkFold(t, s)
	want, wantCurs := stepwiseRef(t, bs)
	if got := snap(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("coalesced differs from stepwise:\n%v\n%v", got, want)
	}
	if got := cursorsOf(t, s); !reflect.DeepEqual(got, wantCurs) {
		t.Errorf("cursors differ:\n%+v\n%+v", got, wantCurs)
	}
}

// failOn makes the next cursor update of file id fail inside SQLite, as a full disk or I/O error would.
func failOn(t *testing.T, s *Store, id int64) (stop func()) {
	t.Helper()
	if _, err := s.db.Exec(fmt.Sprintf(`CREATE TEMP TRIGGER fail_batch BEFORE UPDATE ON files WHEN NEW.id = %d
	  BEGIN SELECT RAISE(ABORT, 'injected'); END`, id)); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := s.db.Exec(`DROP TRIGGER fail_batch`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestApplyAllFailedBatchRollsBackAlone(t *testing.T) {
	s := openTest(t)
	bs := threeFiles(t, s)
	before := cursorsOf(t, s)
	g := gen(t, s)
	stop := failOn(t, s, bs[1].Cursor.ID)
	out, err := s.ApplyAll(context.Background(), bs)
	stop()
	if !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("err = %v, want ledger-write-failed", err)
	}
	if len(out) != 1 || out[0].Facts != 2 || gen(t, s) != g+1 {
		t.Fatalf("applied %+v, generation %d -> %d; want only the first batch, one bump", out, g, gen(t, s))
	}
	checkFold(t, s)
	after := cursorsOf(t, s)
	if after[0].Consumed != 2 || !reflect.DeepEqual(after[1:], before[1:]) {
		t.Errorf("cursors: before %+v\nafter %+v", before, after)
	}
	for _, sess := range []string{"s1", "s2"} {
		if n := q1(t, s, `SELECT count(*) FROM facts f JOIN runs r ON r.id = f.run_id WHERE r.session_id = ?`, sess); n != "0" {
			t.Errorf("session %s has %s facts after its batch failed or was skipped", sess, n)
		}
	}

	// Retrying the rest ends where step-by-step application would have.
	if _, err := s.ApplyAll(context.Background(), bs[1:]); err != nil {
		t.Fatal(err)
	}
	checkFold(t, s)
	want, wantCurs := stepwiseRef(t, bs)
	if got := snap(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("after retry differs from stepwise:\n%v\n%v", got, want)
	}
	if got := cursorsOf(t, s); !reflect.DeepEqual(got, wantCurs) {
		t.Errorf("cursors after retry differ:\n%+v\n%+v", got, wantCurs)
	}
}

func TestApplyAllFailedFirstBatchCommitsNothing(t *testing.T) {
	s := openTest(t)
	bs := threeFiles(t, s)
	before, curs, g := snap(t, s), cursorsOf(t, s), gen(t, s)
	stop := failOn(t, s, bs[0].Cursor.ID)
	out, err := s.ApplyAll(context.Background(), bs)
	stop()
	if !errors.Is(err, ErrWriteFailed) || len(out) != 0 {
		t.Fatalf("applied %+v err %v; want nothing and ledger-write-failed", out, err)
	}
	if gen(t, s) != g || !reflect.DeepEqual(snap(t, s), before) || !reflect.DeepEqual(cursorsOf(t, s), curs) {
		t.Error("a batch that failed first changed the ledger")
	}
}

func TestApplyAllUnknownCursorIsRefused(t *testing.T) {
	s := openTest(t)
	bs := threeFiles(t, s)
	bs[1].Cursor.ID = 0
	out, err := s.ApplyAll(context.Background(), bs)
	if !errors.Is(err, ErrWriteFailed) || len(out) != 1 {
		t.Fatalf("applied %+v err %v; want the first batch and ledger-write-failed", out, err)
	}
	checkFold(t, s)
}
