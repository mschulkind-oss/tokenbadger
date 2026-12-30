package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/mschulkind-oss/tokenbadger/internal/resstat"
	"golang.org/x/sys/unix"
)

// ledgerServeFixture is a temp home with one registered workspace holding a Claude tree.
type ledgerServeFixture struct {
	home, profile, state string
	tree                 ledgertest.Tree
}

func newLedgerServeFixture(t *testing.T) ledgerServeFixture {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	workspace := filepath.Join(home, "workspace")
	tree := ledgertest.WriteClaudeTree(t, filepath.Join(workspace, ".yolo", "home", "claude", "projects"), time.Now().Add(-time.Hour))
	f := ledgerServeFixture{home: home, profile: filepath.Join(home, "profile.json"), state: filepath.Join(home, "state"), tree: tree}
	p := config.Profile{Version: 1, StateDir: f.state, Timezone: "UTC", Workspaces: []string{workspace}, SourceRoots: []string{}, CollectionPaths: []string{}, NativeRoots: map[string][]string{}}
	if err := config.Save(f.profile, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

func getJSON(t *testing.T, addr, path string, v any) int {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + addr + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return resp.StatusCode
}

func awaitLedger(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func coordinatorResponses(t *testing.T, addr string) int64 {
	t.Helper()
	var c wire.Coordinators
	if code := getJSON(t, addr, "/api/ledger/coordinators", &c); code != 200 || len(c.Sessions) != 1 {
		return -1
	}
	return c.Sessions[0].Coordinator.Responses
}

// holdElsewhere takes the writer flock through its own file description, as another process would.
func holdElsewhere(t *testing.T, state string) {
	t.Helper()
	fd, err := unix.Open(filepath.Join(state, "writer.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Flock(fd, unix.LOCK_UN); unix.Close(fd) })
}

func TestLedgerServeCollectsAndFollowsAppends(t *testing.T) {
	f := newLedgerServeFixture(t)
	s := startNormalServe(t, f.profile)

	var st wire.Status
	awaitLedger(t, 30*time.Second, "status idle", func() bool {
		st = wire.Status{}
		code := getJSON(t, s.addr, "/api/ledger/status", &st)
		return code == 200 && st.Collector.Present && st.Collector.Phase != nil && *st.Collector.Phase == "idle" && st.Files.Current > 0 && st.Files.Behind == 0
	})
	if st.Collector.Reason != nil {
		t.Fatalf("reason = %q", *st.Collector.Reason)
	}
	before := coordinatorResponses(t, s.addr)
	if before < 1 {
		t.Fatalf("coordinator responses = %d", before)
	}
	ledgertest.Append(t, f.tree.Main, ledgertest.ClaudeLines(f.tree.Session, "", "/placeholder/project", ledgertest.Resp{
		ID: "msg_coord_appended", Model: "claude-fable-5-2", Wire: "global.anthropic.claude-fable-5-2", Tier: "standard",
		At: time.Now(), Blocks: 1, Input: 10, Output: 5, Terminal: true,
	})...)
	awaitLedger(t, 10*time.Second, "appended response", func() bool { return coordinatorResponses(t, s.addr) == before+1 })
}

func TestLedgerServeCollectorElsewhere(t *testing.T) {
	f := newLedgerServeFixture(t)
	if out, err := ledgerCLI(t, "sync", "--profile", f.profile); err != nil {
		t.Fatalf("sync: %v %s", err, out)
	}
	holdElsewhere(t, f.state)
	s := startNormalServe(t, f.profile)

	var st wire.Status
	if code := getJSON(t, s.addr, "/api/ledger/status", &st); code != 200 {
		t.Fatalf("status code = %d", code)
	}
	if st.Collector.Present || st.Collector.Reason == nil || *st.Collector.Reason != "collector-elsewhere" || st.Collector.Phase != nil {
		t.Fatalf("collector = %+v", st.Collector)
	}
	if n := coordinatorResponses(t, s.addr); n < 1 {
		t.Fatalf("coordinator responses = %d", n)
	}
	var snapshot map[string]any
	if code := getJSON(t, s.addr, "/api/snapshot", &snapshot); code != 200 {
		t.Fatalf("snapshot code = %d", code)
	}
}

func TestLedgerServeElsewhereWithoutLedgerFile(t *testing.T) {
	f := newLedgerServeFixture(t)
	holdElsewhere(t, f.state)
	s := startNormalServe(t, f.profile)
	var body map[string]string
	if code := getJSON(t, s.addr, "/api/ledger/status", &body); code != 503 || body["error"] != "ledger-not-created" {
		t.Fatalf("status = %d %v", code, body)
	}
	if _, err := os.Lstat(filepath.Join(f.state, ledger.FileName)); !os.IsNotExist(err) {
		t.Fatalf("serve without the lock created the ledger: %v", err)
	}
}

func TestLedgerServeUnsafeStateAnswers503(t *testing.T) {
	f := newLedgerServeFixture(t)
	if err := os.WriteFile(filepath.Join(f.state, ledger.FileName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.state, ledger.FileName), 0o644); err != nil {
		t.Fatal(err)
	}
	s := startNormalServe(t, f.profile)
	for _, path := range []string{"/api/ledger/status", "/api/ledger/coordinators"} {
		var body map[string]string
		if code := getJSON(t, s.addr, path, &body); code != 503 || body["error"] != "ledger-state-unsafe" {
			t.Fatalf("%s = %d %v", path, code, body)
		}
	}
	var snapshot map[string]any
	if code := getJSON(t, s.addr, "/api/snapshot", &snapshot); code != 200 {
		t.Fatalf("snapshot code = %d", code)
	}
}

// fakeHandle is an openable reader for lazyReader tests.
type fakeHandle struct {
	wire.Reader
	live   func() wire.Collector
	closed bool
}

func (h *fakeHandle) SetCollector(f func() wire.Collector) { h.live = f }
func (h *fakeHandle) Close() error                         { h.closed = true; return nil }

func TestLedgerLazyReaderRetriesMissingFile(t *testing.T) {
	now := time.Unix(1000, 0)
	opens := 0
	var result error = ledger.ErrMissing
	handle := &fakeHandle{Reader: newFakeLedger()}
	r := &lazyReader{
		now:  func() time.Time { return now },
		live: elsewhere,
		open: func(context.Context) (ledgerHandle, error) {
			opens++
			if result != nil {
				return nil, result
			}
			return handle, nil
		},
	}
	ctx := context.Background()
	want503 := func(code string) {
		t.Helper()
		_, err := r.Status(ctx)
		var we *wire.Error
		if !errors.As(err, &we) || we.Status != 503 || we.Code != code {
			t.Fatalf("err = %v, want 503 %s", err, code)
		}
	}
	want503("ledger-not-created")
	now = now.Add(4 * time.Second)
	result = nil
	want503("ledger-not-created")
	if opens != 1 {
		t.Fatalf("opens = %d within 5 s", opens)
	}
	now = now.Add(time.Second)
	if _, err := r.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if opens != 2 || handle.live == nil || handle.live().Reason == nil || *handle.live().Reason != "collector-elsewhere" {
		t.Fatalf("opens = %d live set = %t", opens, handle.live != nil)
	}
	if _, err := r.Coordinators(ctx, wire.CoordinatorsQuery{}); err != nil || opens != 2 {
		t.Fatal(err, opens)
	}
	r.Close()
	if !handle.closed {
		t.Fatal("handle not closed")
	}
}

func TestLedgerLazyReaderFixedCodeNeverOpens(t *testing.T) {
	now := time.Unix(1000, 0)
	opens := 0
	r := &lazyReader{
		now: func() time.Time { return now },
		open: func(context.Context) (ledgerHandle, error) {
			opens++
			return nil, ledger.ErrUnsafe
		},
	}
	for i := 0; i < 3; i++ {
		_, err := r.Series(context.Background(), wire.SeriesQuery{})
		var we *wire.Error
		if !errors.As(err, &we) || we.Status != 503 || we.Code != "ledger-state-unsafe" {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
	}
	if opens != 1 {
		t.Fatalf("opens = %d", opens)
	}
	if _, err := failedReader("catalog-load-failed").Coverage(context.Background(), wire.CoverageQuery{}); err == nil || err.Error() != "catalog-load-failed" {
		t.Fatal(err)
	}
}

func TestLedgerOpenCodes(t *testing.T) {
	for err, want := range map[error]string{
		ledger.ErrUnsafe: "ledger-state-unsafe",
		fmt.Errorf("wrap: %w", ledger.ErrSchemaNewer): "ledger-schema-newer",
		ledger.ErrForeign:   "ledger-foreign-file",
		ledger.ErrMigration: "ledger-migration-failed",
		ledger.ErrMissing:   "ledger-not-created",
		errors.New("/private/path/ledger.sqlite: EIO"): "ledger-unavailable",
	} {
		if got := ledgerOpenCode(err); got != want {
			t.Errorf("%v = %q, want %q", err, got, want)
		}
	}
}

func TestLedgerExitStatusMapping(t *testing.T) {
	cases := []struct {
		err    error
		code   int
		stderr string
	}{
		{nil, 0, ""},
		{flag.ErrHelp, 0, ""},
		{exitError{4, "ledger sync: busy"}, 4, "ledger sync: busy\n"},
		{fmt.Errorf("wrapped: %w", exitError{2, "ledger: bad"}), 2, "ledger: bad\n"},
		{exitError{3, ""}, 3, ""},
		{errors.New("listen: refused"), 1, ""},
	}
	for _, c := range cases {
		var stderr bytes.Buffer
		if got := processExit(c.err, &stderr); got != c.code || stderr.String() != c.stderr {
			t.Errorf("%v: exit %d stderr %q, want %d %q", c.err, got, stderr.String(), c.code, c.stderr)
		}
	}
}

func TestLedgerCLISeriesDefaultsToProfileZone(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	p, _ := env.loadProfile("")
	p.Timezone = "Europe/Berlin"
	env.loadProfile = func(string) (config.Profile, error) { return p, nil }
	if _, _, err := runCmd(t, env, "series"); err != nil {
		t.Fatal(err)
	}
	if got := s.values.Get("timezone"); got != "Europe/Berlin" {
		t.Fatalf("timezone = %q", got)
	}
	if _, _, err := runCmd(t, env, "series", "--timezone", "UTC"); err != nil || s.values.Get("timezone") != "UTC" {
		t.Fatal(err, s.values)
	}
}

func TestLedgerCLISeriesPassesLayoutForJSONOnly(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	if _, _, err := runCmd(t, env, "series", "--format", "json", "--bucket", "5min", "--group-by", "model,channel", "--layout", "columns"); err != nil {
		t.Fatal(err)
	}
	if s.values.Get("layout") != "columns" || s.values.Get("bucket") != "5min" || s.values.Get("groupBy") != "model,channel" {
		t.Fatal(s.values)
	}
	if _, _, err := runCmd(t, env, "series", "--group-by", "none", "--model", "m1", "--harness", "pi", "--role", "worker", "--channel", "metered"); err != nil {
		t.Fatal(err)
	}
	if v := s.values; v.Get("groupBy") != "none" || v.Get("model") != "m1" || v.Get("harness") != "pi" || v.Get("role") != "worker" || v.Get("channel") != "metered" {
		t.Fatal(v)
	}
	if _, _, err := runCmd(t, env, "series", "--format", "json", "--layout", "columns", "--columns", "output,knownCostUSD"); err != nil || s.values.Get("columns") != "output,knownCostUSD" {
		t.Fatal(err, s.values)
	}
	// The table prints one row per bucket and group, so it always reads the objects layout.
	if _, _, err := runCmd(t, env, "series", "--layout", "columns"); err != nil || s.values.Has("layout") {
		t.Fatal(err, s.values)
	}
	if _, _, err := runCmd(t, env, "series", "--layout", "rows"); err == nil {
		t.Fatal("unknown layout accepted")
	}
}

func TestLedgerCLICapabilitiesNeedsNoLedger(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	env.loadProfile = func(string) (config.Profile, error) { return config.Profile{}, errors.New("no profile") }
	env.openReader = func(context.Context, config.Profile) (ledgerReader, func() error, error) {
		return nil, nil, errors.New("no ledger")
	}
	out, _, err := runCmd(t, env, "capabilities", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got wire.Capabilities
	if err := json.Unmarshal([]byte(out), &got); err != nil || !reflect.DeepEqual(got, wire.Describe()) {
		t.Fatalf("%v %s", err, out)
	}
	if out, _, err = runCmd(t, env, "capabilities"); err != nil || !strings.Contains(out, "subscriptionKnownCostUSD") || !strings.Contains(out, "400 buckets") {
		t.Fatalf("%v %s", err, out)
	}
}

func TestLedgerRootsWithNoCollectionsAreExactlyTheNativeRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.MkdirAll(filepath.Join(home, "code", "a", ".git"), 0o700)
	os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o700)
	os.MkdirAll(filepath.Join(home, ".pi", "agent", "sessions"), 0o700)
	p := config.Profile{StateDir: filepath.Join(home, "state")}
	snap, err := p.Discover(context.Background(), collector.DiscoverySnapshot{})
	if err != nil || !snap.Complete || len(snap.Diagnostics) != 0 {
		t.Fatal(err, snap)
	}
	roots, workspaces := ledgerRoots(snap)
	if len(workspaces) != 0 || len(roots) != 2 {
		t.Fatalf("roots = %+v workspaces = %v", roots, workspaces)
	}
	if roots[0].Path != filepath.Join(home, ".claude", "projects") || roots[1].Path != filepath.Join(home, ".pi", "agent", "sessions") {
		t.Fatalf("roots = %+v", roots)
	}
}

type fakeResourceStore struct {
	mu       sync.Mutex
	inserted [][]ledger.ResourceSample
	pruned   []int64
}

func (f *fakeResourceStore) InsertResourceSamples(_ context.Context, samples []ledger.ResourceSample) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]ledger.ResourceSample, len(samples))
	copy(cp, samples)
	f.inserted = append(f.inserted, cp)
	return len(samples), nil
}

func (f *fakeResourceStore) PruneResourceSamples(_ context.Context, cutoffMS int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruned = append(f.pruned, cutoffMS)
	return 0, nil
}

type fakeResourceSampler struct {
	mu    sync.Mutex
	calls int
	ch    chan struct{}
}

func (f *fakeResourceSampler) Sample(_ context.Context) ([]resstat.Sample, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.mu.Unlock()
	if call == 1 {
		// Tick 0 baseline seeding returns no rows.
		return nil, nil
	}
	if call == 2 && f.ch != nil {
		select {
		case f.ch <- struct{}{}:
		default:
		}
	}
	return []resstat.Sample{{
		AtMS:        time.Now().UnixMilli(),
		Scope:       resstat.ScopeHost,
		ScopeID:     "host",
		CPUPct:      42.0,
		MemRSSBytes: 1024,
		ActiveProcs: 10,
	}}, nil
}

func TestRunResourceSampleLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := &fakeResourceStore{}
	sampler := &fakeResourceSampler{ch: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runResourceSampleLoop(ctx, store, sampler, 5*time.Millisecond)
	}()

	select {
	case <-sampler.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for resource sample tick")
	}

	// Give the loop a moment to finish the insert + initial prune.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		store.mu.Lock()
		nIns := len(store.inserted)
		nPrune := len(store.pruned)
		store.mu.Unlock()
		if nIns >= 1 && nPrune >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runResourceSampleLoop did not stop on context cancellation")
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.inserted) == 0 {
		t.Fatal("expected at least one InsertResourceSamples call")
	}
	if len(store.pruned) == 0 {
		t.Fatal("expected initial PruneResourceSamples call after first insert")
	}
}

func TestLedgerLazyReaderRetriesTransientError(t *testing.T) {
	now := time.Unix(1000, 0)
	opens := 0
	var result error = context.DeadlineExceeded
	handle := &fakeHandle{Reader: newFakeLedger()}
	r := &lazyReader{
		now:  func() time.Time { return now },
		live: elsewhere,
		open: func(context.Context) (ledgerHandle, error) {
			opens++
			if result != nil {
				return nil, result
			}
			return handle, nil
		},
	}
	ctx := context.Background()
	want503 := func(code string) {
		t.Helper()
		_, err := r.Status(ctx)
		var we *wire.Error
		if !errors.As(err, &we) || we.Status != 503 || we.Code != code {
			t.Fatalf("err = %v, want 503 %s", err, code)
		}
	}
	want503(codeLedgerUnopened)
	now = now.Add(4 * time.Second)
	result = nil
	want503(codeLedgerUnopened)
	if opens != 1 {
		t.Fatalf("opens = %d within 5 s, want 1", opens)
	}
	now = now.Add(time.Second)
	if _, err := r.Status(ctx); err != nil {
		t.Fatalf("expected recovery after retry interval, got %v", err)
	}
	if opens != 2 {
		t.Fatalf("opens = %d, want 2", opens)
	}
}
