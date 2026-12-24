package collect

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

type fakeWatcher struct {
	mu     sync.Mutex
	added  map[string]bool
	ev     chan string
	failOn string
}

func newFakeWatcher() *fakeWatcher {
	return &fakeWatcher{added: map[string]bool{}, ev: make(chan string, 16)}
}

func (w *fakeWatcher) Add(dir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failOn != "" && dir == w.failOn {
		return errors.New("watch limit")
	}
	w.added[dir] = true
	return nil
}
func (w *fakeWatcher) Events() <-chan string { return w.ev }
func (w *fakeWatcher) Close() error          { return nil }

func (w *fakeWatcher) has(dir string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.added[dir]
}

// running starts Run and returns a stop function that waits for it.
func running(t *testing.T, c *Collector) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not stop")
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func phaseOf(l wire.Collector) string {
	if l.Phase == nil {
		return ""
	}
	return *l.Phase
}

func watchOf(l wire.Collector) string {
	if l.Watch == nil {
		return ""
	}
	return *l.Watch
}

func TestWatchUnavailableGivesWatchOff(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	sl := &sleeper{}
	op := opts(s, rootsOf(w.dir))
	op.Sleep = sl.Sleep
	c := New(op)
	stop := running(t, c)
	defer stop()
	waitFor(t, "first scan", func() bool {
		_, ok := s.cursorAt(w.claude.Main)
		return ok && phaseOf(c.Live()) == "idle"
	})
	if l := c.Live(); watchOf(l) != "off" || !l.Present || l.ErrorCode != nil {
		t.Fatalf("live: %+v", l)
	}
}

func TestWatchDebounceRescansChangedPathsOnly(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	sl := &sleeper{}
	fw := newFakeWatcher()
	op := opts(s, rootsOf(w.dir))
	op.Sleep = sl.Sleep
	op.NewWatcher = func() (Watcher, error) { return fw, nil }
	c := New(op)
	stop := running(t, c)
	defer stop()
	waitFor(t, "first scan", func() bool {
		_, ok := s.cursorAt(w.claude.Main)
		return ok && phaseOf(c.Live()) == "idle"
	})
	if watchOf(c.Live()) != "on" || !fw.has(claudeRoot(w.dir)) || !fw.has(piRoot(w.dir)) {
		t.Fatalf("watch not established: %+v", fw.added)
	}
	var agent string
	for _, p := range w.claude.Agents {
		agent = p
		break
	}
	line := ledgertest.ClaudeLines(w.claude.Session, "", "/placeholder/project", ledgertest.Resp{
		ID: "msg_watched", Model: "claude-fable-5-2", At: t0, Input: 1, Output: 1, Terminal: true,
	})
	ledgertest.Append(t, w.claude.Main, line...)
	ledgertest.Append(t, agent, ledgertest.Noise(w.claude.Session, 100))
	fw.ev <- w.claude.Main
	size := func(p string) int64 {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	waitFor(t, "watched file read", func() bool {
		cur, _ := s.cursorAt(w.claude.Main)
		return cur.Consumed == size(w.claude.Main)
	})
	if cur, _ := s.cursorAt(agent); cur.Consumed == size(agent) {
		t.Fatal("unchanged-by-event file was rescanned")
	}
	sl.mu.Lock()
	timers := append([]time.Duration(nil), sl.timers...)
	sl.mu.Unlock()
	debounced := false
	for _, d := range timers {
		debounced = debounced || d == Debounce
	}
	if !debounced {
		t.Fatalf("no %v debounce among timers %v", Debounce, timers)
	}
}

func TestWatchAddFailureGivesWatchOff(t *testing.T) {
	w := newWS(t, t0)
	fw := newFakeWatcher()
	fw.failOn = piRoot(w.dir)
	s := newFakeStore()
	op := opts(s, rootsOf(w.dir))
	op.Sleep = (&sleeper{}).Sleep
	op.NewWatcher = func() (Watcher, error) { return fw, nil }
	c := New(op)
	stop := running(t, c)
	defer stop()
	waitFor(t, "first scan", func() bool {
		_, ok := s.cursorAt(w.claude.Main)
		return ok && phaseOf(c.Live()) == "idle"
	})
	if watchOf(c.Live()) != "off" {
		t.Fatalf("partial watch reported on")
	}
}

func TestErrorBackoffSequence(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	sl := &sleeper{}
	var mu sync.Mutex
	var seen []wire.Collector
	var c *Collector
	s.applyErr = func(n int) error {
		if n > 1 && n <= 7 {
			mu.Lock()
			seen = append(seen, c.Live())
			mu.Unlock()
		}
		if n <= 6 {
			return errors.New("ledger-disk-full")
		}
		return nil
	}
	op := opts(s, rootsOf(w.dir))
	op.Sleep = sl.Sleep
	c = New(op)
	stop := running(t, c)
	defer stop()
	waitFor(t, "recovery", func() bool {
		_, ok := s.cursorAt(w.claude.Main)
		return ok && phaseOf(c.Live()) == "idle"
	})
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second}
	got := sl.plainSleeps()
	if len(got) != len(want) {
		t.Fatalf("backoff %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff %v, want %v", got, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, l := range seen {
		if phaseOf(l) != "error" || l.ErrorCode == nil || *l.ErrorCode != "ledger-disk-full" {
			t.Fatalf("during failures: phase %q code %v", phaseOf(l), l.ErrorCode)
		}
	}
	if l := c.Live(); l.ErrorCode != nil {
		t.Fatalf("error kept after success: %+v", l)
	}
}

func TestCodeOf(t *testing.T) {
	cases := map[string]string{
		"ledger-disk-full":                 "ledger-disk-full",
		"ledger-write-failed: disk I/O":    "ledger-write-failed",
		"open /home/x: permission denied":  "ledger-write-failed",
		"sqlite: database is locked (517)": "ledger-write-failed",
	}
	for in, want := range cases {
		if got := codeOf(errors.New(in)); got != want {
			t.Errorf("codeOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFSWatcherReportsChanges(t *testing.T) {
	d := tempDir(t)
	w, err := newFSWatcher()
	if err != nil {
		t.Skipf("fsnotify unavailable: %v", err)
	}
	defer w.Close()
	if err := w.Add(d); err != nil {
		t.Skipf("watch unavailable: %v", err)
	}
	p := filepath.Join(d, "x.jsonl")
	ledgertest.Append(t, p, ledgertest.Noise("s", 10))
	select {
	case got := <-w.Events():
		if got != p {
			t.Fatalf("event for %q, want %q", got, p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}

func TestWatchFullScanInterval(t *testing.T) {
	hasTimer := func(sl *sleeper, want time.Duration) bool {
		sl.mu.Lock()
		defer sl.mu.Unlock()
		for _, d := range sl.timers {
			if d == want {
				return true
			}
		}
		return false
	}

	t.Run("healthy watcher uses FullScanWatchEvery", func(t *testing.T) {
		w := newWS(t, t0)
		s := newFakeStore()
		sl := &sleeper{}
		fw := newFakeWatcher()
		op := opts(s, rootsOf(w.dir))
		op.Sleep = sl.Sleep
		op.NewWatcher = func() (Watcher, error) { return fw, nil }
		c := New(op)
		stop := running(t, c)
		defer stop()
		waitFor(t, "watch full-scan timer", func() bool {
			return hasTimer(sl, FullScanWatchEvery)
		})
	})

	t.Run("unavailable watcher uses FullScanEvery", func(t *testing.T) {
		w := newWS(t, t0)
		s := newFakeStore()
		sl := &sleeper{}
		op := opts(s, rootsOf(w.dir))
		op.Sleep = sl.Sleep
		c := New(op)
		stop := running(t, c)
		defer stop()
		waitFor(t, "fallback full-scan timer", func() bool {
			return hasTimer(sl, FullScanEvery)
		})
	})
}
