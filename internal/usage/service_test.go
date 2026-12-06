package usage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func snapshot(t *testing.T, s *Service) Snapshot {
	t.Helper()
	var out Snapshot
	if err := json.Unmarshal(s.JSON(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
func await(t *testing.T, s *Service, condition func(Snapshot) bool) Snapshot {
	t.Helper()
	return awaitWithin(t, s, 4*time.Second, condition)
}

func awaitWithin(t *testing.T, s *Service, timeout time.Duration, condition func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		out := snapshot(t, s)
		if condition(out) {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("cache did not update: %+v", out)
		}
		time.Sleep(time.Millisecond)
	}
}

type fakeEngine struct {
	mu                              sync.Mutex
	entered                         chan struct{}
	release                         chan struct{}
	report                          bridge.Report
	updates, events, prices, closes int
	cfg                             bridge.SourceConfig
	failure                         bool
	returnedEvents                  []bridge.Event
}

func (f *fakeEngine) Update(ctx context.Context, cfg bridge.SourceConfig, full bool) (bridge.ScanStats, error) {
	f.mu.Lock()
	f.updates++
	f.cfg = cfg
	failure := f.failure
	first := f.updates == 1
	f.mu.Unlock()
	if first && f.entered != nil {
		close(f.entered)
		select {
		case <-f.release:
		case <-ctx.Done():
			return bridge.ScanStats{}, ctx.Err()
		}
	}
	if failure {
		return bridge.ScanStats{}, errors.New("SECRET RAW ERROR")
	}
	return bridge.ScanStats{}, nil
}
func (f *fakeEngine) Report(context.Context, bridge.ReportQuery) (bridge.Report, error) {
	return f.report, nil
}
func (f *fakeEngine) Events(context.Context) ([]bridge.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events++
	if f.returnedEvents != nil {
		return f.returnedEvents, nil
	}
	return []bridge.Event{}, nil
}
func (f *fakeEngine) Prices(context.Context) (map[string]bridge.Price, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prices++
	return map[string]bridge.Price{}, nil
}
func (f *fakeEngine) Close() error { f.mu.Lock(); defer f.mu.Unlock(); f.closes++; return nil }
func TestCacheLoadingGETReadsOwnedStateAndCloses(t *testing.T) {
	fake := &fakeEngine{entered: make(chan struct{}), release: make(chan struct{}), report: bounds(t)}
	fake.report.CoverageWarnings = []bridge.Diagnostic{}
	s := start(context.Background(), roots(), Options{Database: filepath.Join(t.TempDir(), "cache.sqlite"), Interval: 10 * time.Millisecond, Now: func() time.Time { return testNow }}, func(context.Context, string, bridge.Options) (engine, error) { return fake, nil })
	<-fake.entered
	if got := snapshot(t, s); got.Status != "loading" || got.GeneratedAt != nil || got.Windows != nil || got.Daily == nil || got.Diagnostics == nil {
		t.Fatal(got)
	}
	for range 100 {
		_ = s.JSON()
	}
	fake.mu.Lock()
	updates := fake.updates
	fake.mu.Unlock()
	if updates != 1 {
		t.Fatal("GET triggered history work")
	}
	close(fake.release)
	await(t, s, func(out Snapshot) bool { return out.Status == "ready" })
	time.Sleep(40 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.events != 1 || fake.prices != 1 || fake.closes != 1 || fake.updates < 2 || fake.cfg.NativeDefaults || len(fake.cfg.NativeRoots) > 0 {
		t.Fatalf("cache lifecycle/native isolation: %+v", fake)
	}
}
func TestUnavailableRecoveryAndCancellation(t *testing.T) {
	fake := &fakeEngine{failure: true, report: bounds(t)}
	fake.report.CoverageWarnings = nil
	s := start(context.Background(), roots(), Options{Database: filepath.Join(t.TempDir(), "cache.sqlite"), Interval: 10 * time.Millisecond, Now: func() time.Time { return testNow }}, func(context.Context, string, bridge.Options) (engine, error) { return fake, nil })
	defer s.Close()
	out := await(t, s, func(out Snapshot) bool { return out.Status == "unavailable" })
	if out.Windows != nil || out.GeneratedAt != nil || out.Daily == nil || strings.Contains(string(s.JSON()), "SECRET") {
		t.Fatal(out)
	}
	fake.mu.Lock()
	fake.failure = false
	fake.mu.Unlock()
	out = await(t, s, func(out Snapshot) bool { return out.Status == "ready" })
	if out.GeneratedAt == nil {
		t.Fatal(out)
	}
	fake.mu.Lock()
	fake.failure = true
	fake.mu.Unlock()
	out = await(t, s, func(out Snapshot) bool { return out.Status == "unavailable" })
	if out.GeneratedAt == nil || out.Windows != nil || len(out.Daily) != 0 {
		t.Fatal("unavailable pretended zero measured usage", out)
	}
	blocked := &fakeEngine{entered: make(chan struct{}), release: make(chan struct{}), report: bounds(t)}
	canceled := start(context.Background(), roots(), Options{Database: filepath.Join(t.TempDir(), "cache.sqlite")}, func(context.Context, string, bridge.Options) (engine, error) { return blocked, nil })
	<-blocked.entered
	done := make(chan error, 1)
	go func() { done <- canceled.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation failed to close updater")
	}
}
func TestDemoAndActivityOnlyNeverOpenDatabaseOrReadSources(t *testing.T) {
	open := func(context.Context, string, bridge.Options) (engine, error) {
		t.Error("unexpected database/source access")
		return nil, errors.New("should not open")
	}
	demo := start(context.Background(), roots(), Options{Demo: true, Database: "/invalid/forbidden", Now: func() time.Time { return testNow }}, open)
	defer demo.Close()
	out := snapshot(t, demo)
	if out.Mode != "demo" || out.Status != "ready" || out.Windows == nil || out.Windows.Today.Observed.Events == 0 || out.Windows.Today.Pricing.CostUSD != nil {
		t.Fatal(out)
	}
	exact := roots()
	exact[0].Kind = collector.ActivityRegistration
	disabled := start(context.Background(), exact, Options{}, open)
	defer disabled.Close()
	out = snapshot(t, disabled)
	if out.Status != "disabled" || out.Windows != nil || out.Daily == nil {
		t.Fatal(out)
	}
}
func TestRealEmptyAndUnavailableCachesIgnoreNativeHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".pi/agent/sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".pi/agent/sessions/SECRET.jsonl"), []byte("PRIVATE RAW"), 0600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	inventory, err := collector.Register([]string{workspace}, nil, workspace, "")
	if err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(t.TempDir(), "owned", "usage.sqlite")
	s := Start(context.Background(), inventory, Options{Database: database, Now: func() time.Time { return testNow }})
	out := await(t, s, func(out Snapshot) bool { return out.Status != "loading" })
	if out.Status != "ready" || out.Windows.Today.Observed.Events != 0 || out.Windows.Today.Pricing.CostUSD == nil || *out.Windows.Today.Pricing.CostUSD != "0" {
		t.Fatal(out)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(database)
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal(stat, err)
	}
	invalid := filepath.Join(t.TempDir(), "foreign.sqlite")
	if err := os.WriteFile(invalid, []byte("PRIVATE NON-SQLITE"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := Start(context.Background(), inventory, Options{Database: invalid})
	defer failed.Close()
	out = await(t, failed, func(out Snapshot) bool { return out.Status == "unavailable" })
	if out.Windows != nil || strings.Contains(string(failed.JSON()), "PRIVATE") {
		t.Fatal(out)
	}
}

func TestTimeoutRecordAndResponseLimitsAreExplicitNotMeasuredZero(t *testing.T) {
	blocked := &fakeEngine{entered: make(chan struct{}), release: make(chan struct{}), report: bounds(t)}
	s := start(context.Background(), roots(), Options{Database: filepath.Join(t.TempDir(), "cache.sqlite"), Interval: time.Hour, UpdateTimeout: 10 * time.Millisecond}, func(context.Context, string, bridge.Options) (engine, error) { return blocked, nil })
	out := await(t, s, func(out Snapshot) bool { return out.Status == "unavailable" })
	if len(out.Diagnostics) != 1 || out.Diagnostics[0].Code != "history-update-timeout" || out.Windows != nil {
		t.Fatal(out)
	}
	s.Close()
	oversized := &fakeEngine{report: bounds(t), returnedEvents: make([]bridge.Event, maxCachedEvents+1)}
	s = start(context.Background(), roots(), Options{Database: filepath.Join(t.TempDir(), "cache.sqlite"), Interval: time.Hour}, func(context.Context, string, bridge.Options) (engine, error) { return oversized, nil })
	out = await(t, s, func(out Snapshot) bool { return out.Status == "unavailable" })
	s.Close()
	if out.Diagnostics[0].Code != "history-record-limit" || out.Windows != nil || oversized.prices != 0 {
		t.Fatal("over-limit corpus was partially priced", out)
	}
	s = start(context.Background(), nil, Options{}, nil)
	defer s.Close()
	good := Initial("live", "ready")
	good.GeneratedAt = &testNow
	s.store(good)
	tooLarge := good
	tooLarge.CoverageNote = strings.Repeat("SECRET", maxResponseBytes/6+1)
	s.store(tooLarge)
	out = snapshot(t, s)
	if out.Status != "unavailable" || out.GeneratedAt == nil || out.Windows != nil || out.Diagnostics[0].Code != "history-response-limit" || strings.Contains(string(s.JSON()), "SECRET") {
		t.Fatal(out)
	}
	data := s.JSON()
	data[0] = 'x'
	if snapshot(t, s).Status != "unavailable" {
		t.Fatal("client mutated owned JSON cache")
	}
}

type panicEngine struct{ *fakeEngine }

func (p *panicEngine) Update(context.Context, bridge.SourceConfig, bool) (bridge.ScanStats, error) {
	panic("PRIVATE ENGINE FAILURE")
}
func TestEngineFailureCannotCrashActivityAndCanRecover(t *testing.T) {
	broken := &panicEngine{&fakeEngine{report: bounds(t)}}
	fixed := &fakeEngine{report: bounds(t)}
	calls := 0
	s := start(context.Background(), roots(), Options{Database: filepath.Join(t.TempDir(), "cache.sqlite"), Interval: 50 * time.Millisecond}, func(context.Context, string, bridge.Options) (engine, error) {
		calls++
		if calls == 1 {
			return broken, nil
		}
		return fixed, nil
	})
	out := await(t, s, func(out Snapshot) bool { return out.Status == "unavailable" })
	if out.Windows != nil || strings.Contains(string(s.JSON()), "PRIVATE") {
		t.Fatal(out)
	}
	await(t, s, func(out Snapshot) bool { return out.Status == "ready" })
	s.Close()
	if broken.closes != 1 || fixed.closes != 1 || calls != 2 {
		t.Fatal("panic leaked/duplicated owned cache handles", calls, broken.closes, fixed.closes)
	}
}
func TestDefaultCacheIsInventorySpecificAndRejectsLinkedUnsafeState(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	config := WorkspaceConfig(roots())
	path, err := databasePath(roots(), config, "")
	if err != nil || contains("/registered", path) {
		t.Fatal(path, err)
	}
	other := roots()
	other[0].Workspace = "/other"
	different, err := databasePath(other, WorkspaceConfig(other), "")
	if err != nil || path == different {
		t.Fatal("default cache mixed inventories", path, different, err)
	}
	t.Setenv("XDG_CACHE_HOME", "/registered/cache")
	if _, err := databasePath(roots(), config, ""); err == nil {
		t.Fatal("default cache writes registered source tree")
	}
	directory := t.TempDir()
	file := filepath.Join(directory, "private.sqlite")
	if err := os.WriteFile(file, []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, "link.sqlite")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := databasePath(roots(), config, link); err == nil {
		t.Fatal("linked owned cache accepted")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := databasePath(roots(), config, file); err == nil {
		t.Fatal("public cache accepted")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(directory, "hard.sqlite")
	if err := os.Link(file, hard); err != nil {
		t.Fatal(err)
	}
	if _, err := databasePath(roots(), config, hard); err == nil {
		t.Fatal("hardlinked cache accepted")
	}
}
func TestMissingRegisteredWorkspaceIsUnavailable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	inventory, err := collector.Register([]string{missing}, nil, missing, "")
	if err != nil {
		t.Fatal(err)
	}
	s := Start(context.Background(), inventory, Options{Database: filepath.Join(t.TempDir(), "owned", "usage.sqlite")})
	defer s.Close()
	out := await(t, s, func(out Snapshot) bool { return out.Status != "loading" })
	if out.Status != "unavailable" || out.Windows != nil || out.Diagnostics[0].Code != "history-source-unavailable" {
		t.Fatal("missing source was called no recorded usage", out)
	}
}

func TestAlreadyCanceledContextDoesNotStartHistoryIO(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := start(ctx, roots(), Options{}, func(context.Context, string, bridge.Options) (engine, error) {
		t.Error("canceled service opened database")
		return nil, errors.New("unexpected open")
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	out := snapshot(t, s)
	if out.GeneratedAt != nil || out.Windows != nil {
		t.Fatal("canceled service claimed successful data", out)
	}
}
