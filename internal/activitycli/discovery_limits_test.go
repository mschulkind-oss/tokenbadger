package activitycli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func makeBranches(t *testing.T, base string, branch, depth int) {
	t.Helper()
	if depth == 0 {
		return
	}
	for i := 0; i < branch; i++ {
		child := filepath.Join(base, fmt.Sprintf("d%d", i))
		if err := os.MkdirAll(child, 0700); err != nil {
			t.Fatal(err)
		}
		makeBranches(t, child, branch, depth-1)
	}
}

func hasDiagnostic(s collector.DiscoverySnapshot, code string) bool {
	for _, d := range s.Diagnostics {
		if d.Code == code && d.Count > 0 {
			return true
		}
	}
	return false
}

func TestDeepTreeWalkFinishesAndFastCadenceStops(t *testing.T) {
	d, collection, _, _, _ := cadenceFixture(t)
	makeBranches(t, filepath.Join(collection, "deep"), 2, 12)
	ctx := context.Background()
	passes := 0
	for ; passes < 100; passes++ {
		if err := d.refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if len(d.Inventory().Resume) == 0 {
			break
		}
		if !d.progressed {
			t.Fatal("queued walk reported no progress")
		}
	}
	inventory := d.Inventory()
	if len(inventory.Resume) != 0 || !inventory.Complete || !hasDiagnostic(inventory, "discovery-depth-limit") {
		t.Fatalf("passes=%d %+v", passes, inventory)
	}
	var delays []time.Duration
	d.wait = func(_ context.Context, delay time.Duration) bool {
		delays = append(delays, delay)
		return len(delays) < 2
	}
	d.run(ctx, collector.New(nil, collector.Options{}), time.Minute, 2*time.Second)
	if len(delays) != 2 || delays[0] != time.Minute {
		t.Fatal(delays)
	}
}

func TestSteadyStatePassReadsStateOnceAndWritesNothing(t *testing.T) {
	d, collection, _, _, writes := cadenceFixture(t)
	makeBranches(t, filepath.Join(collection, "tree"), 2, 3)
	os.MkdirAll(filepath.Join(collection, "ws", ".yolo"), 0700)
	reads := 0
	d.read = func(dir string) ([]byte, error) { reads++; return config.ReadDiscoveryBytes(dir) }
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		if err := d.refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	beforeWrites := *writes
	reads = 0
	if err := d.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if reads != 1 || *writes != beforeWrites {
		t.Fatal(reads, *writes, beforeWrites)
	}
}

func TestProfileIgnoreChangeAppliesOnNextPass(t *testing.T) {
	d, collection, _, _, _ := cadenceFixture(t)
	os.MkdirAll(filepath.Join(collection, "a", ".tillr", "w", ".yolo"), 0700)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if err := d.refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.Inventory().Roots) != 1 {
		t.Fatal(d.Inventory().Roots)
	}
	p, _ := config.Load(d.path)
	p.IgnoreNames = []string{".tillr"}
	if err := config.Save(d.path, p); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := d.refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.Inventory().Roots) != 0 || !hasDiagnostic(d.Inventory(), "discovery-ignored") {
		t.Fatalf("%+v", d.Inventory())
	}
}
