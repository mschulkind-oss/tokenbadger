package usage

import (
	"context"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDiscoveryScopeNativeAndEmpty(t *testing.T) {
	s := collector.DiscoverySnapshot{Version: 1, NativeRoots: map[string][]string{"pi": {"/native/pi"}}, Complete: false}
	o := Options{Inventory: func() collector.DiscoverySnapshot { return s }}
	cfg := inventoryConfig(nil, o)
	if len(cfg.NativeRoots["pi"]) != 1 || !cfg.DiscoveryIncomplete {
		t.Fatalf("config=%+v", cfg)
	}
	q := inventoryQuery(nil, o)
	if !q.ScopeRestricted || len(q.NativeRoots["pi"]) != 1 {
		t.Fatalf("query=%+v", q)
	}
	s.NativeRoots = map[string][]string{}
	if !inventoryQuery(nil, o).ScopeRestricted {
		t.Fatal("empty scope became unrestricted")
	}
}
func TestDiscoveryNativeCachedRemovalAndRetention(t *testing.T) {
	native := filepath.Join(t.TempDir(), "projects")
	writeRows(t, filepath.Join(native, "a.jsonl"), claude("msg", "req", 4))
	inventory := collector.DiscoverySnapshot{Version: 1, Complete: true, NativeRoots: map[string][]string{"claude": {native}}}
	o := Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite"), Inventory: func() collector.DiscoverySnapshot { return inventory.Clone() }, Now: func() time.Time { return time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC) }}
	if _, err := Refresh(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	s, _, err := ReadReport(context.Background(), nil, o)
	if err != nil || s.Windows.Today.Observed.Events != 1 {
		t.Fatalf("native=%+v err=%v", s, err)
	}
	if err = os.Rename(native, native+"-offline"); err != nil {
		t.Fatal(err)
	}
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil || s.Windows.Today.Observed.Events != 1 {
		t.Fatalf("offline=%+v err=%v", s, err)
	}
	inventory.NativeRoots = map[string][]string{}
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil || s.Windows.Today.Observed.Events != 0 {
		t.Fatalf("removed=%+v err=%v", s, err)
	}
	inventory.NativeRoots = map[string][]string{"claude": {native}}
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil || s.Windows.Today.Observed.Events != 1 {
		t.Fatalf("readd=%+v err=%v", s, err)
	}
}
func TestDiscoveryEmptyStartupKeepsAccountingLifecycle(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	var mu sync.Mutex
	inventory := collector.DiscoverySnapshot{Version: 1, Complete: true, NativeRoots: map[string][]string{}}
	o := Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite"), Interval: 10 * time.Millisecond, Inventory: func() collector.DiscoverySnapshot { mu.Lock(); defer mu.Unlock(); return inventory.Clone() }, Now: func() time.Time { return time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC) }}
	s := Start(context.Background(), nil, o)
	defer s.Close()
	mu.Lock()
	inventory.Roots = roots
	mu.Unlock()
	// Wait for committed real-SQL publication, not a three-second startup
	// assumption that depends on other packages' filesystem activity.
	awaitWithin(t, s, 30*time.Second, func(got Snapshot) bool {
		return got.Windows != nil && got.Windows.Today.Observed.Events == 1
	})
}

func TestDiscoveryPartialCacheStatus(t *testing.T) {
	o := Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite")}
	if _, err := Refresh(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	o.Inventory = func() collector.DiscoverySnapshot {
		return collector.DiscoverySnapshot{Version: 1, Complete: false, Diagnostics: []collector.DiscoveryDiagnostic{{Code: "collection-unavailable", Count: 1}}}
	}
	state, err := CacheStatus(context.Background(), nil, o)
	if err != nil || state.Complete {
		t.Fatalf("status=%+v error=%v", state, err)
	}
}

func TestDiscoveryCachedGuardDoesNotResolveProducer(t *testing.T) {
	roots := []collector.Root{{Workspace: "/unavailable/workspace", Path: "/unavailable/workspace/.yolo/agent-activity/v1", Kind: collector.WorkspaceRegistration}}
	o := Options{Database: filepath.Join(t.TempDir(), "usage.sqlite")}
	if _, err := ownedDatabase(roots, o); err != nil {
		t.Fatal(err)
	}
	_, _, _ = ReadReport(context.Background(), roots, o)
}
