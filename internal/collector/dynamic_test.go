package collector

import (
	"context"
	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"testing"
	"time"
)

func TestSetRootsCopiesAndRetainsHistory(t *testing.T) {
	root := privateRoot(t)
	now := time.Now()
	put(t, root, testPublication(now, "startup"))
	c := New(nil, Options{RescanInterval: time.Millisecond * 5})
	roots := []Root{root}
	c.SetRoots(roots)
	roots[0].Path = "/bad"
	if s := c.Scan(now); len(s.Workspaces) != 1 || len(s.Workspaces[0].Sources) != 1 {
		t.Fatal(s)
	}
	copy := c.Roots()
	copy[0].Path = "/bad"
	if c.Roots()[0].Path != root.Path {
		t.Fatal("alias")
	}
	c.SetRoots(nil)
	if s := c.Scan(now); len(s.Workspaces) != 0 {
		t.Fatal(s)
	}
	c.SetRoots([]Root{root})
	if s := c.Scan(now); len(s.Workspaces[0].Sources) != 1 {
		t.Fatal(s)
	}
}
func TestSetRootsDuringRun(t *testing.T) {
	root := privateRoot(t)
	put(t, root, testPublication(time.Now(), "startup"))
	c := New(nil, Options{RescanInterval: time.Millisecond * 5})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	found := make(chan bool, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.Run(ctx, func(snap activity.Snapshot) {
			if len(snap.Workspaces) > 0 && len(snap.Workspaces[0].Sources) > 0 {
				select {
				case found <- true:
				default:
				}
			}
		})
	}()
	for i := 0; i < 20; i++ {
		c.SetRoots([]Root{root})
		_ = c.Roots()
	}
	select {
	case <-found:
	case <-ctx.Done():
		t.Fatal("new root never observed")
	}
	cancel()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestCollectorZeroRescanIntervalAndPruneRemovedRoots(t *testing.T) {
	root1 := privateRoot(t)
	root2 := privateRoot(t)
	now := time.Now()
	put(t, root1, testPublication(now, "startup1"))
	put(t, root2, testPublication(now, "startup2"))

	c := New([]Root{root1, root2}, Options{}) // RescanInterval == 0
	c.Scan(now)
	if len(c.last) != 2 {
		t.Fatalf("expected 2 roots in c.last, got %d", len(c.last))
	}

	// Remove root1 and empty its map, then pruneHistory should drop root1 from c.last.
	c.SetRoots([]Root{root2})
	c.mu.Lock()
	c.last[root1.Path] = map[string]activity.Publication{}
	c.pruneHistory(map[string]map[string]bool{root2.Path: {"startup2.json": true}})
	_, stillHasRoot1 := c.last[root1.Path]
	c.mu.Unlock()
	if stillHasRoot1 {
		t.Fatalf("expected removed empty root %q to be pruned from c.last", root1.Path)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.Run(ctx, func(activity.Snapshot) {}); err != nil {
		t.Fatalf("c.Run with zero RescanInterval failed: %v", err)
	}
}
