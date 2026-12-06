package collect

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const (
	piParentID = "11111111-1111-4111-8111-111111111111"
	piChildID  = "22222222-2222-4222-8222-222222222222"
)

func piSession(t *testing.T, dir string) wire.Session {
	t.Helper()
	r := openReader(t, dir)
	s, err := r.Session(context.Background(), wire.SessionQuery{Session: piParentID})
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	return s
}

func TestPiWorkerLinksWhateverTheReadOrder(t *testing.T) {
	for _, tc := range []struct {
		name        string
		childNewer  bool
		wantWorkers int
	}{{"child read first", true, 1}, {"parent read first", false, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			d := tempDir(t)
			parent, child := ledgertest.WritePiTree(t, piRoot(d), t0)
			pt, ct := t0, t0.Add(time.Minute)
			if !tc.childNewer {
				pt, ct = ct, pt
			}
			for p, at := range map[string]time.Time{parent: pt, child: ct} {
				if err := os.Chtimes(p, at, at); err != nil {
					t.Fatal(err)
				}
			}
			dir := realState(t)
			s := openReal(t, dir)
			defer s.Close()
			if _, err := syncReal(t, context.Background(), s, rootsOf(d)); err != nil {
				t.Fatal(err)
			}
			got := piSession(t, dir)
			if len(got.Runs) != 2 || got.Runs[1].SessionID != piChildID || got.Runs[1].LinkEvidence == nil ||
				*got.Runs[1].LinkEvidence != "session-header" || got.Totals.Sum.Responses != 6 {
				t.Fatalf("worker not linked to the parent run: %+v", got.Runs)
			}
		})
	}
}

func TestPiHalfWrittenHeaderKeepsNoPathGuess(t *testing.T) {
	d := tempDir(t)
	_, child := ledgertest.WritePiTree(t, piRoot(d), t0)
	moved := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(child))), "worker", "run-0", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(child, moved); err != nil {
		t.Fatal(err)
	}
	child = moved
	full, err := os.ReadFile(child)
	if err != nil {
		t.Fatal(err)
	}
	nl := 0
	for i, b := range full {
		if b == '\n' {
			nl = i
			break
		}
	}
	header, rest := full[:nl+1], full[nl+1:]
	if err := os.WriteFile(child, header[:nl/2], 0o600); err != nil {
		t.Fatal(err)
	}
	dir := realState(t)
	s := openReal(t, dir)
	defer s.Close()
	c := New(opts(s, rootsOf(d)))
	need(t, "store", func() { mustSync(t, c) })
	f, err := os.OpenFile(child, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(append([]byte{}, header...), rest...)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	at := t0.Add(time.Minute)
	if err := os.Chtimes(child, at, at); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	got := piSession(t, dir)
	if len(got.Runs) != 2 || got.Runs[0].InRange.Responses != 4 || got.Runs[1].SessionID != piChildID ||
		got.Runs[1].InRange.Responses != 2 {
		t.Fatalf("worker responses landed on the wrong run: %+v", got.Runs)
	}
}
