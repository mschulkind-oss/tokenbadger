package collect

import (
	"context"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

// Coalescing. A read step does not commit on its own: it joins the commit queue, and the whole
// queue is applied later in one transaction, each step in its own savepoint (see
// ledger.Store.ApplyAll). Pages every step writes — the meta row, the rollup rows of the current
// minute, the right edges of the facts indexes, the cursor table — are then written once per
// commit instead of once per step.
//
// The queue is committed at the end of every pass, and during a long pass as soon as it is
// CommitWindow old or holds CommitBytes of consumed lines. It is also committed before any other
// store write, so the store sees every write in the order the collector made it, exactly as if
// each step had committed alone; only the number of generations differs.
const (
	CommitWindow = 2 * time.Second // queue age, checked after each step, that commits it during a pass
	CommitBytes  = StepBytes       // consumed bytes that commit the queue early
)

// queued is one read step waiting to commit.
type queued struct {
	t     *tracked
	batch ledger.Batch
}

// commitQueue holds read steps applied in memory but not yet committed.
type commitQueue struct {
	steps []queued
	since time.Time      // when the oldest step joined
	bytes int64          // consumed bytes the queue covers
	ids   map[int64]bool // files with a queued step
}

// enqueue adds a read step whose cursor advanced by n bytes.
func (c *Collector) enqueue(t *tracked, b ledger.Batch, n int64) {
	q := &c.queue
	if len(q.steps) == 0 {
		q.since = c.now()
		q.ids = map[int64]bool{}
	}
	q.steps = append(q.steps, queued{t, b})
	q.bytes += max(n, 0)
	q.ids[t.cur.ID] = true
}

// isQueued reports whether a file has a step waiting to commit.
func (c *Collector) isQueued(id int64) bool { return c.queue.ids[id] }

// commitDue commits the queue when it is CommitWindow old or holds CommitBytes.
func (c *Collector) commitDue(ctx context.Context) error {
	q := &c.queue
	if len(q.steps) == 0 || (c.now().Sub(q.since) < CommitWindow && q.bytes < CommitBytes) {
		return nil
	}
	return c.commit(ctx)
}

// commit applies every queued step in one transaction. A step that fails ends the commit: it and
// the steps after it are not applied, and the error is returned so the caller reloads its cursors
// from the store; the steps before it are committed. The commit ignores ctx ending, so a
// shutdown flushes the queue rather than abandoning it.
func (c *Collector) commit(ctx context.Context) error {
	q := &c.queue
	if len(q.steps) == 0 {
		return nil
	}
	steps := q.steps
	*q = commitQueue{}
	bs := make([]ledger.Batch, len(steps))
	for i, s := range steps {
		bs[i] = s.batch
	}
	applied, err := c.store.ApplyAll(context.WithoutCancel(ctx), bs)
	for i, a := range applied {
		c.res.FactsChanged += int64(a.Facts)
		c.markRead(steps[i].t.cur.ID)
	}
	if err != nil && len(applied) < len(steps) && steps[len(applied)].batch.Sidecar != nil {
		steps[len(applied)].t.work = true
	}
	return err
}
