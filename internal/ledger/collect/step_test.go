package collect

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// sleeper records sleeps; Run's full-scan timer blocks until ctx ends, everything else returns at once.
type sleeper struct {
	mu     sync.Mutex
	plain  []time.Duration // pacing and backoff
	timers []time.Duration
}

func (s *sleeper) Sleep(ctx context.Context, d time.Duration) error {
	if _, ok := ctx.Value(timerKey{}).(time.Duration); ok {
		s.mu.Lock()
		s.timers = append(s.timers, d)
		s.mu.Unlock()
		if d == FullScanEvery || d == FullScanWatchEvery {
			<-ctx.Done()
		}
		return ctx.Err()
	}
	s.mu.Lock()
	s.plain = append(s.plain, d)
	s.mu.Unlock()
	return ctx.Err()
}

func (s *sleeper) plainSleeps() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.plain...)
}

// spreadMtimes gives every tracked file under d a distinct mtime, newest first in walk order from start.
func spreadMtimes(t *testing.T, d string, start time.Time, gap time.Duration) map[string]time.Time {
	t.Helper()
	var files []string
	err := filepath.Walk(d, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	out := map[string]time.Time{}
	for i, p := range files {
		at := start.Add(-time.Duration(i) * gap)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		out[p] = at
	}
	return out
}

func TestPacingAndOrder(t *testing.T) {
	now := time.Now()
	recentWS, backlogWS := tempDir(t), tempDir(t)
	ledgertest.WriteClaudeTree(t, claudeRoot(recentWS), now.Add(-time.Hour))
	ledgertest.WritePiTree(t, piRoot(backlogWS), now.Add(-72*time.Hour))
	ledgertest.WriteClaudeTree(t, claudeRoot(backlogWS), now.Add(-72*time.Hour))
	mt := spreadMtimes(t, recentWS, now.Add(-time.Minute), time.Minute)
	for p, at := range spreadMtimes(t, backlogWS, now.Add(-48*time.Hour), time.Hour) {
		mt[p] = at
	}

	clock := &fakeClock{t: now}
	sl := &sleeper{}
	s := newFakeStore()
	s.reprice = 2*ledger.RepriceBatch + 1
	const stepTime = 100 * time.Millisecond
	s.onStep = func() { clock.Advance(stepTime) }
	op := opts(s, rootsOf(recentWS, backlogWS))
	op.Now, op.Sleep, op.Pace = clock.Now, sl.Sleep, true
	mustSync(t, New(op))

	s.mu.Lock()
	log := append([]string(nil), s.log...)
	s.mu.Unlock()
	var recent, backlog []string
	reprices, phase := 0, 0 // 0 recent, 1 reprice, 2 backlog
	for _, e := range log {
		switch {
		case e == "reprice":
			if phase > 1 {
				t.Fatalf("reprice after backlog: %v", log)
			}
			phase = 1
			reprices++
		case mt[e].After(now.Add(-RecentWindow)):
			if phase != 0 {
				t.Fatalf("recent file %s after reprice or backlog", e)
			}
			recent = append(recent, e)
		default:
			phase = 2
			backlog = append(backlog, e)
		}
	}
	if reprices != 3 || len(recent) == 0 || len(backlog) == 0 {
		t.Fatalf("reprices=%d recent=%d backlog=%d", reprices, len(recent), len(backlog))
	}
	for _, list := range [][]string{recent, backlog} {
		// transcripts newest first, then sidecars and usage logs newest first
		rank := func(p string) int {
			if strings.HasSuffix(p, ".meta.json") || strings.HasSuffix(p, ".recap-usage.jsonl") {
				return 1
			}
			return 0
		}
		if !sort.SliceIsSorted(list, func(i, j int) bool {
			if rank(list[i]) != rank(list[j]) {
				return rank(list[i]) < rank(list[j])
			}
			return mt[list[i]].After(mt[list[j]])
		}) {
			t.Fatalf("not newest first: %v", list)
		}
	}
	sleeps := sl.plainSleeps()
	if len(sleeps) != reprices+len(backlog) {
		t.Fatalf("%d sleeps for %d paced steps", len(sleeps), reprices+len(backlog))
	}
	for _, d := range sleeps {
		if d != 3*stepTime {
			t.Fatalf("sleep %v, want 3x step %v", d, 3*stepTime)
		}
	}
}

func TestNoPaceNoSleep(t *testing.T) {
	w := newWS(t, time.Now().Add(-72*time.Hour))
	backdate(t, w.dir, time.Now().Add(-72*time.Hour))
	sl := &sleeper{}
	op := opts(newFakeStore(), rootsOf(w.dir))
	op.Sleep = sl.Sleep
	mustSync(t, New(op))
	if n := len(sl.plainSleeps()); n != 0 {
		t.Fatalf("unpaced sync slept %d times", n)
	}
}

func TestStepBoundedAndResumes(t *testing.T) {
	d := tempDir(t)
	sid := "00000000-0000-4000-8000-0000000000dd"
	path := filepath.Join(claudeRoot(d), "-p", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var lines [][]byte
	for range 10 {
		lines = append(lines, ledgertest.Noise(sid, 1<<20))
	}
	lines = append(lines, ledgertest.ClaudeLines(sid, "", "/placeholder/project",
		ledgertest.Resp{ID: "msg_tail", Model: "claude-fable-5-2", At: t0, Input: 1, Output: 1, Terminal: true})...)
	ledgertest.Append(t, path, lines...)
	s := newFakeStore()
	mustSync(t, New(opts(s, rootsOf(d))))
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.batches) != 4 {
		t.Fatalf("want 4 steps of at most %d bytes, got %d", StepBytes, len(s.batches))
	}
	var prev int64
	for _, b := range s.batches {
		if b.Cursor.Consumed-prev > StepBytes {
			t.Fatalf("step of %d bytes", b.Cursor.Consumed-prev)
		}
		prev = b.Cursor.Consumed
	}
	if last := s.batches[len(s.batches)-1].Cursor; last.State != ledger.Current {
		t.Fatalf("last step state %s", last.State)
	}
	if _, ok := s.facts[sid+"|msg_tail"]; !ok {
		t.Fatal("tail response missing")
	}
}
