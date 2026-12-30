package collect

import (
	"context"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// fsWatcher adapts fsnotify to Watcher; a watcher error is sent as "" to ask for a full scan.
type fsWatcher struct {
	w    *fsnotify.Watcher
	out  chan string
	done chan struct{}
	once sync.Once
}

func newFSWatcher() (Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	fw := &fsWatcher{w: w, out: make(chan string, 64), done: make(chan struct{})}
	go fw.loop()
	return fw, nil
}

func (f *fsWatcher) loop() {
	defer close(f.out)
	for {
		var p string
		select {
		case <-f.done:
			return
		case ev, ok := <-f.w.Events:
			if !ok {
				return
			}
			p = ev.Name
		case _, ok := <-f.w.Errors:
			if !ok {
				return
			}
		}
		select {
		case f.out <- p:
		case <-f.done:
			return
		}
	}
}

func (f *fsWatcher) Add(dir string) error    { return f.w.Add(dir) }
func (f *fsWatcher) Remove(dir string) error { return f.w.Remove(dir) }
func (f *fsWatcher) Events() <-chan string   { return f.out }

func (f *fsWatcher) Close() error {
	f.once.Do(func() { close(f.done) })
	return f.w.Close()
}

// watchSet adds history directories to a watcher and tracks whether coverage is complete.
type watchSet struct {
	w       Watcher
	watched map[string]bool
	failed  bool
}

// sync adds every directory of the latest full walk and forgets the rest.
func (s *watchSet) sync(dirs []string) {
	if s.w == nil {
		return
	}
	keep := make(map[string]bool, len(dirs))
	s.failed = false
	for _, d := range dirs {
		if s.watched[d] || s.w.Add(d) == nil {
			keep[d] = true
		} else {
			s.failed = true
		}
	}
	for d := range s.watched {
		if !keep[d] {
			_ = s.w.Remove(d)
		}
	}
	s.watched = keep
}

// add watches directories found between full walks.
func (s *watchSet) add(dirs []string) {
	if s.w == nil {
		return
	}
	for _, d := range dirs {
		if s.watched[d] {
			continue
		}
		if s.w.Add(d) == nil {
			s.watched[d] = true
		} else {
			s.failed = true
		}
	}
}

// timerKey marks a Sleep made for a Run timer rather than for pacing or backoff.
type timerKey struct{}

// after fires once d has passed by the collector's Sleep; cancel releases it early.
func (c *Collector) after(ctx context.Context, d time.Duration) (<-chan struct{}, context.CancelFunc) {
	ch := make(chan struct{})
	cctx, cancel := context.WithCancel(ctx)
	tagged := context.WithValue(cctx, timerKey{}, d)
	go func() {
		if c.sleep(tagged, d) == nil && cctx.Err() == nil {
			close(ch)
		}
	}()
	return ch, cancel
}
