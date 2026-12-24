package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

type failingUsage struct{ err error }

func (f failingUsage) concrete(context.Context) (*ledger.Reader, error) { return nil, f.err }

func decodeUsage(t *testing.T, b []byte) usage.Snapshot {
	t.Helper()
	var s usage.Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func requireUnavailable(t *testing.T, s usage.Snapshot, code string) {
	t.Helper()
	if s.Version != 1 || s.Mode != "live" || s.Status != "unavailable" || s.Windows != nil || s.Range != nil || s.GeneratedAt != nil || len(s.Daily) != 0 || s.CoverageComplete {
		t.Fatalf("not an unavailable v1 snapshot: %+v", s)
	}
	if len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != code || s.Diagnostics[0].Count != 1 {
		t.Fatalf("diagnostics = %+v, want %s", s.Diagnostics, code)
	}
}

func TestUsageUnavailableWhenLedgerCannotBeRead(t *testing.T) {
	loc := time.UTC
	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"open 503":   {&wire.Error{Status: 503, Code: "ledger-state-unsafe"}, "ledger-state-unsafe"},
		"projection": {errors.New("/private/path: disk I/O error"), "usage-projection-failed"},
	} {
		t.Run(name, func(t *testing.T) {
			read := ledgerUsageJSON(failingUsage{c.err}, loc, time.Now)
			requireUnavailable(t, decodeUsage(t, read()), c.code)
		})
	}
}

func TestServeUsageUnavailableWithoutLedger(t *testing.T) {
	f := newLedgerServeFixture(t)
	holdElsewhere(t, f.state)
	s := startNormalServe(t, f.profile)
	got := awaitUsage(t, s.addr, func(usage.Snapshot) bool { return true })
	requireUnavailable(t, got, "ledger-not-created")
	if _, err := os.Lstat(filepath.Join(f.state, "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("usage.sqlite exists: %v", err)
	}
}

func TestServeUsageUnavailableWhenLedgerStateUnsafe(t *testing.T) {
	f := newLedgerServeFixture(t)
	path := filepath.Join(f.state, ledger.FileName)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	s := startNormalServe(t, f.profile)
	requireUnavailable(t, awaitUsage(t, s.addr, func(usage.Snapshot) bool { return true }), "ledger-state-unsafe")
}

func TestServeNeverCreatesUsageSQLite(t *testing.T) {
	f := newLedgerServeFixture(t)
	s := startNormalServe(t, f.profile)
	awaitUsage(t, s.addr, func(u usage.Snapshot) bool {
		return u.Status == "ready" && u.Windows != nil && u.Windows.AllTime.Observed.Events > 0
	})
	s.stop(t)
	for _, name := range []string{"usage.sqlite", "usage.sqlite-wal", "usage.sqlite-shm"} {
		if _, err := os.Lstat(filepath.Join(f.state, name)); !os.IsNotExist(err) {
			t.Fatalf("serve created %s: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(f.state, ledger.FileName)); err != nil {
		t.Fatal(err)
	}
}

func TestServeDemoUsageIsTheLabeledSample(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	profile := filepath.Join(home, "profile.json")
	state := filepath.Join(home, "state")
	if err := config.Save(profile, config.Profile{Version: 1, StateDir: state, Timezone: "UTC", Workspaces: []string{}, SourceRoots: []string{}, CollectionPaths: []string{}, NativeRoots: map[string][]string{}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	addr := freeAddr(t)
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"serve", "--demo", "--profile", profile, "--listen", addr}) }()
	defer func() { cancel(); <-done }()
	awaitHTTP(t, addr, "/api/health", func(r *http.Response) bool { return r.StatusCode == 200 })
	got := awaitUsage(t, addr, func(usage.Snapshot) bool { return true })
	if got.Mode != "demo" || got.Status != "ready" || got.Windows == nil {
		t.Fatalf("demo usage = %+v", got)
	}
	if _, err := os.Lstat(filepath.Join(state, "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("demo created usage.sqlite: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state, ledger.FileName)); !os.IsNotExist(err) {
		t.Fatalf("demo created the ledger: %v", err)
	}
}

func listDir(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "-wal") && !strings.HasSuffix(e.Name(), "-shm") { // SQLite sidecars of a read-only open
			names = append(names, e.Name())
		}
	}
	return strings.Join(names, ",")
}

func TestReportReadsSyncedLedgerWithoutWriting(t *testing.T) {
	f := newLedgerServeFixture(t)
	if out, err := ledgerCLI(t, "sync", "--profile", f.profile); err != nil {
		t.Fatalf("sync: %v %s", err, out)
	}
	before := listDir(t, f.state)
	dbBefore, err := os.ReadFile(filepath.Join(f.state, ledger.FileName))
	if err != nil {
		t.Fatal(err)
	}
	from, to := time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339), time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	var out bytes.Buffer
	args := []string{"report", "--profile", f.profile, "--format", "json", "--from", from, "--to", to, "--cached"}
	if err := applicationCommand(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Cache usage.Cache    `json:"cache"`
		Usage usage.Snapshot `json:"usage"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	r := report.Usage.Range
	if r == nil || !report.Usage.RangeOnly || r.Observed.Events < 1 || r.Observed.Tokens.Input == nil || *r.Observed.Tokens.Input < 1 || !report.Cache.Complete {
		t.Fatalf("report = %+v cache %+v", report.Usage, report.Cache)
	}
	var human bytes.Buffer
	if err := applicationCommand(context.Background(), []string{"report", "--profile", f.profile, "--from", from, "--to", to}, &human); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(human.String(), " metered\nKnown Bedrock list subtotal") || !strings.Contains(human.String(), "Subscription (not priced): ") {
		t.Fatalf("human report:\n%s", human.String())
	}
	unlock, err := config.Lock(f.state)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := applicationCommand(context.Background(), []string{"report", "--profile", f.profile, "--format", "json"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("report competed for the writer lock: %v", err)
	}
	if after := listDir(t, f.state); after != before {
		t.Fatalf("report changed state directory: %q -> %q", before, after)
	}
	if dbAfter, _ := os.ReadFile(filepath.Join(f.state, ledger.FileName)); !bytes.Equal(dbBefore, dbAfter) {
		t.Fatal("report changed ledger.sqlite")
	}
}

func TestReportWithoutLedgerNamesLedgerSync(t *testing.T) {
	f := newLedgerServeFixture(t)
	before := listDir(t, f.state)
	err := applicationCommand(context.Background(), []string{"report", "--profile", f.profile}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "tokenbadger ledger sync") || !strings.Contains(err.Error(), "tokenbadger activity serve") {
		t.Fatalf("missing ledger error = %v", err)
	}
	if after := listDir(t, f.state); after != before {
		t.Fatalf("report created %q", after)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	return probe.Addr().String()
}

func TestReportSubscriptionLineShowsCopilotEstimate(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	cost := "0.003"
	obs := usage.Observed{Events: 2, Tokens: usage.Tokens{Input: n(1000), Output: n(100), CacheRead: n(0), CacheWrite: n(0)}}
	cases := []struct {
		sub  usage.Subscription
		want string
	}{
		{usage.Subscription{Observed: obs, KnownCostUSD: "0", CostUSD: new(string)},
			"Subscription (not priced): 2 responses, 1100 tokens"},
		{usage.Subscription{Observed: obs, KnownCostUSD: cost, CostUSD: &cost, PricedEvents: 2},
			"Subscription: 2 responses, 1100 tokens; GitHub Copilot list estimate $0.003 (partial=false), not in the Bedrock subtotal"},
		{usage.Subscription{Observed: obs, KnownCostUSD: cost, PricedEvents: 1, UnpricedEvents: 1},
			"Subscription: 2 responses, 1100 tokens; GitHub Copilot list estimate $0.003 (partial=true), not in the Bedrock subtotal"},
	}
	for _, c := range cases {
		if got := subscriptionLine(&c.sub); got != c.want {
			t.Errorf("got %q\nwant %q", got, c.want)
		}
	}
}

type readyUsage struct{ r *ledger.Reader }

func (u readyUsage) concrete(context.Context) (*ledger.Reader, error) { return u.r, nil }

func TestHeartbeatProgressReadsFilesWithoutProjection(t *testing.T) {
	ctx := context.Background()
	if got := heartbeatProgress(ctx, nil); got != nil {
		t.Fatalf("nil src = %+v, want nil", got)
	}
	if got := heartbeatProgress(ctx, failingUsage{errors.New("unavailable")}); got != nil {
		t.Fatalf("failing src = %+v, want nil", got)
	}
	f := newLedgerServeFixture(t)
	s := startNormalServe(t, f.profile)
	awaitUsage(t, s.addr, func(u usage.Snapshot) bool {
		return u.Status == "ready" && u.Windows != nil && u.Windows.AllTime.Observed.Events > 0
	})
	s.stop(t)

	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ledger.OpenReadOnly(ctx, f.state, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := r.CacheProgress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Phase != "ready" || !got.Complete || got.FilesCompleted == 0 || got.BytesCommitted == 0 {
		t.Fatalf("unexpected CacheProgress: %+v", got)
	}
	hp := heartbeatProgress(ctx, readyUsage{r})
	if hp == nil || hp.Phase != got.Phase || hp.Complete != got.Complete || hp.FilesCompleted != got.FilesCompleted || hp.FilesPending != got.FilesPending || hp.BytesCommitted != got.BytesCommitted {
		t.Fatalf("heartbeatProgress = %+v, want match %+v", hp, got)
	}
}
