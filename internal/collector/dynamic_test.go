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
