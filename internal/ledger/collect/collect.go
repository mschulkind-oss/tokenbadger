// Package collect tails approved histories into the ledger.
package collect

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// Root is one history root to read.
type Root struct {
	Path      string // as configured
	Harness   event.Harness
	Workspace string // jail roots: the workspace; native roots: ""
	Base      string // canonical approved base the root must stay inside
	Layout    string // "" for a history root; LayoutWorkControl for pi work-control logs
}

// LayoutWorkControl is a pi work-control directory: <dir>/{session-name,item-judge}.jsonl.
const LayoutWorkControl = "work-control"

// Store is the subset of *ledger.Store the collector uses.
type Store interface {
	ApplyAll(ctx context.Context, bs []ledger.Batch) ([]ledger.Applied, error)
	Cursors(ctx context.Context) ([]ledger.Cursor, error)
	PutCursor(ctx context.Context, c ledger.Cursor) (ledger.Cursor, bool, error)
	MarkGone(ctx context.Context, ids []int64) (int64, error)
	MarkError(ctx context.Context, id int64, code string) (int64, error)
	RepriceRemaining(ctx context.Context) (int64, error)
	Reprice(ctx context.Context, limit int) (int64, error)
}

// Watcher is the injectable file-system watch.
type Watcher interface {
	Add(dir string) error
	Remove(dir string) error
	Events() <-chan string // changed paths
	Close() error
}

// Options configures a collector.
type Options struct {
	Store      Store
	Roots      func() []Root    // re-read at every full scan
	Workspaces func() []string  // for native-root labels
	Now        func() time.Time // default time.Now
	Sleep      func(context.Context, time.Duration) error
	NewWatcher func() (Watcher, error)             // default fsnotify; nil error-free fake in tests
	Pace       bool                                // true in serve: backlog at a quarter of wall time
	Open       func(path string) (*os.File, error) // default O_RDONLY|O_NOFOLLOW; tests count bytes
}

// Collector reads histories into the ledger.
type Collector struct {
	store      Store
	rootsFn    func() []Root
	wsFn       func() []string
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
	newWatcher func() (Watcher, error)
	pace       bool
	open       func(path string) (*os.File, error)

	// owned by the goroutine running Run or Sync
	roots     []activeRoot
	lastDirs  []string
	files     map[int64]*tracked
	byKey     map[devIno]int64
	byPath    map[string]int64
	loaded    bool
	reprice   int64 // facts left to reprice; -1 unknown
	requeued  map[string]bool
	res       SyncResult
	readIDs   map[int64]bool
	headBytes atomic.Int64
	queue     commitQueue

	mu      sync.Mutex
	scanned bool // false until the first scan has been counted
	behind  int64
	left    int64
	watchOn bool
	errCode string
}

// New builds a collector; it reads nothing until Run or Sync.
func New(o Options) *Collector {
	c := &Collector{
		store: o.Store, rootsFn: o.Roots, wsFn: o.Workspaces, now: o.Now, sleep: o.Sleep,
		newWatcher: o.NewWatcher, pace: o.Pace, open: o.Open,
		reprice: -1, requeued: map[string]bool{}, readIDs: map[int64]bool{},
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.sleep == nil {
		c.sleep = sleepCtx
	}
	if c.newWatcher == nil {
		c.newWatcher = newFSWatcher
	}
	if c.open == nil {
		c.open = openNoFollow
	}
	c.resetFiles()
	return c
}

func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Collector) rootList() []Root {
	if c.rootsFn == nil {
		return nil
	}
	return c.rootsFn()
}

func (c *Collector) workspaces() []string {
	if c.wsFn == nil {
		return nil
	}
	return c.wsFn()
}

func (c *Collector) resetFiles() {
	c.files, c.byKey, c.byPath = map[int64]*tracked{}, map[devIno]int64{}, map[string]int64{}
}

func (c *Collector) load(ctx context.Context) error {
	if c.loaded {
		return nil
	}
	curs, err := c.store.Cursors(ctx)
	if err != nil {
		return err
	}
	c.resetFiles()
	for _, cur := range curs {
		if cur.ID == 0 {
			continue
		}
		c.add(&tracked{cur: cur, mtime: cur.MtimeNS, work: cur.State == ledger.Behind})
	}
	c.loaded = true
	return nil
}

func (c *Collector) requeue(p string) { c.requeued[p] = true }

func (c *Collector) markRead(id int64) {
	if !c.readIDs[id] {
		c.readIDs[id] = true
		c.res.FilesRead++
	}
}

// pass scans, then reads recent files to their end, then reprices, then reads the backlog.
// interrupt, when it reports true, ends the pass between paced steps, after at least one repricing batch
// when any is owed. However the pass ends,
// including by ctx ending, every queued step is committed before it returns.
func (c *Collector) pass(ctx context.Context, scan func(context.Context) error, interrupt func() bool) (err error) {
	defer func() {
		if cerr := c.commit(ctx); err == nil {
			err = cerr
		}
	}()
	if err := c.load(ctx); err != nil {
		return err
	}
	if err := scan(ctx); err != nil {
		return err
	}
	if len(c.requeued) > 0 {
		paths := make([]string, 0, len(c.requeued))
		for p := range c.requeued {
			paths = append(paths, p)
		}
		c.requeued = map[string]bool{}
		sort.Strings(paths)
		if _, err := c.scanPaths(ctx, paths); err != nil {
			return err
		}
	}
	if c.reprice < 0 {
		n, err := c.store.RepriceRemaining(ctx)
		if err != nil {
			return err
		}
		c.reprice = n
	}
	c.publish()
	recent, backlog := c.workList()
	for _, t := range recent {
		for t.work {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := c.step(ctx, t); err != nil {
				return err
			}
			if err := c.commitDue(ctx); err != nil {
				return err
			}
		}
		c.publish()
	}
	if err := c.commit(ctx); err != nil {
		return err
	}
	c.publish()
	// The interrupt is checked after a batch, not before: under steady activity every pass is interrupted, and
	// checking first would end each one before it repriced anything.
	for c.reprice > 0 {
		err := c.paced(ctx, func() error {
			n, err := c.store.Reprice(ctx, ledger.RepriceBatch)
			if err == nil {
				c.reprice = n
			}
			return err
		})
		c.publish()
		if err != nil {
			return err
		}
		if interrupt != nil && interrupt() {
			return nil
		}
	}
	for _, t := range backlog {
		for t.work {
			if interrupt != nil && interrupt() {
				return nil
			}
			err := c.paced(ctx, func() error {
				if _, err := c.step(ctx, t); err != nil {
					return err
				}
				return c.commit(ctx)
			})
			if err != nil {
				return err
			}
		}
		c.publish()
	}
	return nil
}

// paced runs one backlog or reprice step, then with Pace sleeps three times its duration.
func (c *Collector) paced(ctx context.Context, fn func() error) error {
	start := c.now()
	if err := fn(); err != nil {
		return err
	}
	if d := c.now().Sub(start); c.pace && d > 0 {
		return c.sleep(ctx, 3*d)
	}
	return ctx.Err()
}

// workList orders files to read: recent by newest mtime first, then the backlog the same way;
// sidecars and auxiliary usage logs follow transcripts so they find their session's run and label.
func (c *Collector) workList() (recent, backlog []*tracked) {
	for _, t := range c.files {
		if !t.work {
			continue
		}
		if c.isRecent(t) {
			recent = append(recent, t)
		} else {
			backlog = append(backlog, t)
		}
	}
	order := func(ts []*tracked) {
		sort.Slice(ts, func(i, j int) bool {
			if a, b := ts[i].cur.Kind == ledger.SidecarKind || ts[i].auxiliary(), ts[j].cur.Kind == ledger.SidecarKind || ts[j].auxiliary(); a != b {
				return b
			}
			if ts[i].mtime != ts[j].mtime {
				return ts[i].mtime > ts[j].mtime
			}
			return ts[i].cur.Path < ts[j].cur.Path
		})
	}
	order(recent)
	order(backlog)
	return recent, backlog
}

func (c *Collector) behindCount() int64 {
	var n int64
	for id, t := range c.files {
		if t.work || c.isQueued(id) {
			n++
		}
	}
	return n
}

func (c *Collector) publish() {
	n := c.behindCount()
	c.mu.Lock()
	c.scanned, c.behind, c.left = true, n, c.reprice
	c.mu.Unlock()
}

func (c *Collector) setError(err error) {
	c.mu.Lock()
	c.errCode = codeOf(err)
	c.mu.Unlock()
}

func (c *Collector) clearError() {
	c.mu.Lock()
	c.errCode = ""
	c.mu.Unlock()
}

func (c *Collector) setWatch(on bool) {
	c.mu.Lock()
	c.watchOn = on
	c.mu.Unlock()
}

// codeOf reduces a store error to its leading code; anything else is ledger-write-failed.
func codeOf(err error) string {
	head := strings.TrimSpace(strings.SplitN(err.Error(), ":", 2)[0])
	if !strings.Contains(head, "-") || len(head) > 64 {
		return "ledger-write-failed"
	}
	for _, r := range head {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return "ledger-write-failed"
		}
	}
	return head
}

const (
	backoffFirst = 5 * time.Second
	backoffMax   = 60 * time.Second
)

// Run collects until ctx ends: start scan, watch with 2 s debounce, full scan every 60 s.
func (c *Collector) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws := &watchSet{watched: map[string]bool{}}
	var events <-chan string
	if w, err := c.newWatcher(); err == nil && w != nil {
		defer w.Close()
		ws.w, events = w, w.Events()
	}
	pending := map[string]bool{}
	var debounce, fullTick <-chan struct{}
	stopDebounce, stopFull := context.CancelFunc(func() {}), context.CancelFunc(func() {})
	defer func() { stopDebounce(); stopFull() }()
	full, partial := true, false
	onEvent := func(p string, ok bool) {
		if !ok {
			events, ws.w = nil, nil
			c.setWatch(false)
			return
		}
		if p == "" {
			full = true
			return
		}
		pending[p] = true
		if debounce == nil {
			debounce, stopDebounce = c.after(ctx, Debounce)
		}
	}
	poll := func() bool {
		for drained := false; !drained; {
			select {
			case p, ok := <-events:
				onEvent(p, ok)
			default:
				drained = true
			}
		}
		select {
		case <-debounce:
			debounce, partial = nil, true
		default:
		}
		select {
		case <-fullTick:
			fullTick, full = nil, true
		default:
		}
		return full || partial
	}
	delay := backoffFirst
	for ctx.Err() == nil {
		var scan func(context.Context) error
		switch {
		case full:
			full, partial = false, false
			pending = map[string]bool{}
			stopDebounce()
			debounce = nil
			stopFull()
			scan = func(ctx context.Context) error {
				if err := c.scanFull(ctx); err != nil {
					return err
				}
				ws.sync(c.lastDirs)
				watchOK := ws.w != nil && !ws.failed
				c.setWatch(watchOK)
				interval := FullScanEvery
				if watchOK {
					interval = FullScanWatchEvery
				}
				fullTick, stopFull = c.after(ctx, interval)
				return nil
			}
		case partial:
			partial = false
			paths := make([]string, 0, len(pending))
			for p := range pending {
				paths = append(paths, p)
			}
			pending = map[string]bool{}
			sort.Strings(paths)
			scan = func(ctx context.Context) error {
				dirs, err := c.scanPaths(ctx, paths)
				if err == nil {
					ws.add(dirs)
					c.setWatch(ws.w != nil && !ws.failed)
				}
				return err
			}
		}
		if scan != nil {
			err := c.pass(ctx, scan, poll)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				c.setError(err)
				c.loaded, full = false, true
				if c.sleep(ctx, delay) != nil {
					return nil
				}
				delay = min(2*delay, backoffMax)
				continue
			}
			c.clearError()
			delay = backoffFirst
			if full || partial {
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case p, ok := <-events:
			onEvent(p, ok)
		case <-debounce:
			debounce, partial = nil, true
		case <-fullTick:
			fullTick, full = nil, true
		}
	}
	return nil
}

// Sync scans, reads until nothing is behind, finishes repricing, and returns.
func (c *Collector) Sync(ctx context.Context) (SyncResult, error) {
	c.res, c.readIDs = SyncResult{}, map[int64]bool{}
	for {
		before := c.res
		err := c.pass(ctx, c.scanFull, nil)
		if err == nil {
			c.clearError()
		}
		if ctx.Err() != nil {
			if err != nil && !errors.Is(err, ctx.Err()) {
				// A write lost during cancellation: the tracked cursors are ahead of the ledger.
				c.setError(err)
				c.loaded = false
				c.res.Behind = c.behindCount()
				return c.res, err
			}
			c.loaded = c.loaded && err == nil
			c.res.Behind = c.behindCount()
			return c.res, ctx.Err()
		}
		if err != nil {
			c.setError(err)
			c.loaded = false
			c.res.Behind = c.behindCount()
			return c.res, err
		}
		if c.res == before && len(c.requeued) == 0 {
			c.res.Behind = c.behindCount()
			return c.res, nil
		}
	}
}

// Live reports the collector block for status.
func (c *Collector) Live() wire.Collector {
	c.mu.Lock()
	defer c.mu.Unlock()
	phase := "idle"
	switch {
	case c.errCode != "":
		phase = "error"
	case !c.scanned, c.behind > 0:
		phase = "reading"
	case c.left > 0:
		phase = "repricing"
	}
	watch := "off"
	if c.watchOn {
		watch = "on"
	}
	out := wire.Collector{Present: true, Phase: &phase, Watch: &watch}
	if c.errCode != "" {
		code := c.errCode
		out.ErrorCode = &code
	}
	return out
}

// SyncResult summarizes one Sync.
type SyncResult struct {
	FilesRead, BytesRead int64
	FactsChanged         int64
	DirsCapped           int64 // directories over maxDirEntries entries, walked in part
	Behind               int64 // files still behind at return (0 unless ctx ended)
}

const (
	StepBytes          = 4 << 20  // one read step
	MaxLine            = 64 << 20 // longest line read
	Debounce           = 2 * time.Second
	FullScanEvery      = 60 * time.Second
	FullScanWatchEvery = 10 * time.Minute
	RecentWindow       = 24 * time.Hour
	SidecarMax         = 1 << 20 // larger sidecars are error sidecar-too-large
)
