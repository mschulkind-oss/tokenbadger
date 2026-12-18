package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/collect"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

var ledgerNow = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func instant(t time.Time) wire.Instant { return wire.Instant(t) }

func sp(s string) *string { return &s }

func ledgerHeader() wire.Header {
	from := instant(ledgerNow.Add(-24 * time.Hour))
	return wire.Header{
		Version: wire.Version, Generation: 7, GeneratedAt: instant(ledgerNow), ListEstimate: true,
		Range:    wire.Range{From: &from, Source: "default"},
		Coverage: wire.Coverage{Workspaces: []string{"/w"}, UnpricedReasons: map[string]int64{"missing-token-count": 1}, Statement: wire.CoverageStatement},
	}
}

func pricedUsage() wire.Usage {
	c := "1.5"
	return wire.Usage{Responses: 2, Tokens: wire.Tokens{Input: 10, Output: 20, CacheRead: 30, CacheWrite5m: 1, CacheWrite1h: 2, CacheWriteUnsplit: 3}, KnownCostUSD: "1.5", CostUSD: &c}
}

func unpricedUsage() wire.Usage {
	return wire.Usage{Responses: 3, KnownCostUSD: "0.25", Unpriced: 2}
}

// fakeLedger answers every query with a fixed value and records the queries.
type fakeLedger struct {
	status       wire.Status
	coordinators wire.Coordinators
	session      wire.Session
	series       wire.Series
	coverage     wire.CoverageAnswer
	verify       ledger.Verify
	err          error
}

func (f *fakeLedger) Status(context.Context) (wire.Status, error) { return f.status, f.err }
func (f *fakeLedger) Coordinators(context.Context, wire.CoordinatorsQuery) (wire.Coordinators, error) {
	return f.coordinators, f.err
}
func (f *fakeLedger) Session(context.Context, wire.SessionQuery) (wire.Session, error) {
	return f.session, f.err
}
func (f *fakeLedger) Series(context.Context, wire.SeriesQuery) (wire.Series, error) {
	return f.series, f.err
}
func (f *fakeLedger) Coverage(context.Context, wire.CoverageQuery) (wire.CoverageAnswer, error) {
	return f.coverage, f.err
}
func (f *fakeLedger) Verify(context.Context) (ledger.Verify, error) { return f.verify, f.err }

func newFakeLedger() *fakeLedger {
	h := ledgerHeader()
	start := instant(ledgerNow.Add(-time.Hour))
	end := instant(ledgerNow)
	return &fakeLedger{
		status: wire.Status{Header: h, Collector: wire.Collector{Present: false, Reason: sp("not-observable")}, Catalog: wire.CatalogState{Revision: "rev1"}},
		coordinators: wire.Coordinators{Header: h, Sessions: []wire.CoordinatorSession{{
			SessionID: "s1", Harness: "claude", Workspace: "/w", FirstResponseAt: &start, LastResponseAt: &end,
			Coordinator: wire.SideUsage{Usage: pricedUsage(), Models: []string{"m1"}},
			Workers:     wire.SideUsage{Usage: unpricedUsage(), Models: []string{"m2", "m3"}},
			WorkerCount: 2, Flags: map[string]int64{"several-observed-models": 1, "older-than-catalog": 0},
		}}},
		session: wire.Session{
			Header: h, SessionID: "s1", Harness: "claude", Workspace: "/w",
			Segments: []wire.Segment{{Model: "m1", Start: start, End: end, Responses: 2, KnownCostUSD: "1.5", CostUSD: sp("1.5")}},
			Runs: []wire.Run{
				{Role: "coordinator", Scope: "coordinator", ObservedModels: []string{"m1"}, InRange: pricedUsage()},
				{Role: "worker", SessionID: "s1", AgentID: sp("a1"), AgentType: sp("general"), Scope: "new", LinkEvidence: sp("path"), ObservedModels: []string{"m2"}, InRange: unpricedUsage(), Flags: []string{"request-not-recorded"}},
			},
			Totals:   wire.Totals{Coordinator: pricedUsage(), NewWorkers: unpricedUsage(), Sum: unpricedUsage()},
			Scenario: &wire.Scenario{Label: wire.ScenarioLabel, Model: "m9", At: end, KnownCostUSD: "2", Unpriced: 1},
		},
		series: wire.Series{Header: h, Bucket: "hour", Timezone: "UTC", GroupBy: "model",
			Buckets: []wire.BucketBound{{Start: start, End: end}},
			Groups:  []wire.SeriesGroup{{Key: "m1", Values: []wire.Usage{pricedUsage()}}}},
		coverage: wire.CoverageAnswer{Header: h, ByWorkspace: []wire.WorkspaceCoverage{{Workspace: "/w", Coverage: h.Coverage}}},
		verify:   ledger.Verify{Generation: 7, OK: true, MinuteRows: 4, RunRows: 2},
	}
}

// fakeParsers capture the values they were given and return queries echoing them.
type seen struct{ values url.Values }

func fakeParsers(s *seen) ledgerParsers {
	return ledgerParsers{
		status: func(v url.Values) error { s.values = v; return nil },
		coordinators: func(v url.Values, _ time.Time) (wire.CoordinatorsQuery, error) {
			s.values = v
			return wire.CoordinatorsQuery{Workspace: v.Get("workspace")}, nil
		},
		session: func(id string, v url.Values) (wire.SessionQuery, error) {
			s.values = v
			s.values.Set("id", id)
			return wire.SessionQuery{Session: id}, nil
		},
		series: func(v url.Values, _ time.Time) (wire.SeriesQuery, error) {
			s.values = v
			return wire.SeriesQuery{}, nil
		},
		coverage: func(v url.Values) (wire.CoverageQuery, error) {
			s.values = v
			return wire.CoverageQuery{}, nil
		},
	}
}

func testProfile(t *testing.T) config.Profile {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return config.Profile{Version: 1, StateDir: dir, Timezone: "UTC"}
}

func testEnv(t *testing.T, f ledgerReader, s *seen) ledgerEnv {
	t.Helper()
	p := testProfile(t)
	return ledgerEnv{
		now:         func() time.Time { return ledgerNow },
		loadProfile: func(string) (config.Profile, error) { return p, nil },
		openReader: func(context.Context, config.Profile) (ledgerReader, func() error, error) {
			return f, func() error { return nil }, nil
		},
		parse: fakeParsers(s),
	}
}

func runCmd(t *testing.T, env ledgerEnv, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := runLedger(context.Background(), env, args, &out, &errOut)
	return out.String(), errOut.String(), err
}

func exitCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var ee exitError
	if !errors.As(err, &ee) {
		t.Fatalf("error %v is not an exitError", err)
	}
	return ee.Code
}

func normalize(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("invalid JSON %q: %v", b, err)
	}
	return v
}

func TestLedgerJSONEqualsReaderAnswer(t *testing.T) {
	f := newFakeLedger()
	cases := []struct {
		args []string
		want any
	}{
		{[]string{"status"}, f.status},
		{[]string{"coordinators"}, f.coordinators},
		{[]string{"session", "s1"}, f.session},
		{[]string{"series"}, f.series},
		{[]string{"coverage"}, f.coverage},
		{[]string{"verify"}, f.verify},
	}
	for _, c := range cases {
		t.Run(c.args[0], func(t *testing.T) {
			var s seen
			out, _, err := runCmd(t, testEnv(t, f, &s), append(c.args, "--format", "json")...)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(c.want)
			if !reflect.DeepEqual(normalize(t, []byte(out)), normalize(t, want)) {
				t.Fatalf("JSON differs\n got %s\nwant %s", out, want)
			}
		})
	}
}

func TestLedgerFlagsBecomeQueryValues(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	if _, _, err := runCmd(t, env, "series", "--from", "A", "--to", "B", "--bucket", "day", "--timezone", "UTC", "--group-by", "role", "--workspace", "/w"); err != nil {
		t.Fatal(err)
	}
	want := url.Values{"from": {"A"}, "to": {"B"}, "bucket": {"day"}, "timezone": {"UTC"}, "groupBy": {"role"}, "workspace": {"/w"}}
	if !reflect.DeepEqual(s.values, want) {
		t.Fatalf("values = %v, want %v", s.values, want)
	}
}

func TestLedgerSessionFlagOrder(t *testing.T) {
	want := url.Values{"id": {"s1"}, "from": {"2026-11-16T00:00:00.000Z"}, "harness": {"pi"}, "repriceAs": {"m9"}, "sinceModel": {"m1"}}
	orders := [][]string{
		{"session", "s1", "--from", "2026-11-16T00:00:00.000Z", "--harness", "pi", "--since-model", "m1", "--reprice-as", "m9"},
		{"session", "--from", "2026-11-16T00:00:00.000Z", "--harness", "pi", "s1", "--since-model", "m1", "--reprice-as", "m9"},
		{"session", "--from", "2026-11-16T00:00:00.000Z", "--harness", "pi", "--since-model", "m1", "--reprice-as", "m9", "s1"},
	}
	for _, args := range orders {
		var s seen
		if _, _, err := runCmd(t, testEnv(t, newFakeLedger(), &s), args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !reflect.DeepEqual(s.values, want) {
			t.Fatalf("%v: values = %v, want %v", args, s.values, want)
		}
	}
}

func TestLedgerUsageErrorsExitTwo(t *testing.T) {
	cases := map[string][]string{
		"no command":      {},
		"unknown command": {"nope"},
		"bad format":      {"status", "--format", "yaml"},
		"missing id":      {"session", "--from", "x"},
		"two ids":         {"session", "a", "b"},
		"sessions+pos":    {"session", "--sessions", "a,b", "c"},
		"empty sessions":  {"session", "--sessions", " , "},
		"blank item":      {"session", "--sessions", "a,,b"},
		"extra argument":  {"status", "extra"},
		"unknown flag":    {"coverage", "--bogus"},
		"flag on wrong":   {"status", "--from", "x"},
		"negative time":   {"status", "--timeout", "-1s"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			var s seen
			_, _, err := runCmd(t, testEnv(t, newFakeLedger(), &s), args...)
			if got := exitCode(t, err); got != 2 {
				t.Fatalf("exit = %d (%v), want 2", got, err)
			}
		})
	}
}

func TestLedgerRefusedQueryAndMissingSessionExitTwo(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	env.parse.series = func(url.Values, time.Time) (wire.SeriesQuery, error) {
		return wire.SeriesQuery{}, &wire.Error{Status: 400, Code: "too-many-buckets"}
	}
	_, _, err := runCmd(t, env, "series")
	if exitCode(t, err) != 2 || !strings.Contains(err.Error(), "too-many-buckets") {
		t.Fatalf("series refusal = %v", err)
	}

	f := newFakeLedger()
	f.err = &wire.Error{Status: 404, Code: "session-not-found"}
	_, _, err = runCmd(t, testEnv(t, f, &s), "session", "nope")
	if exitCode(t, err) != 2 || !strings.Contains(err.Error(), "session-not-found") {
		t.Fatalf("missing session = %v", err)
	}
}

func TestLedgerOpenFailureExitsOneWithCode(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	env.openReader = func(context.Context, config.Profile) (ledgerReader, func() error, error) {
		return nil, nil, ledger.ErrMissing
	}
	_, _, err := runCmd(t, env, "status")
	if exitCode(t, err) != 1 || !strings.Contains(err.Error(), "ledger-not-created") {
		t.Fatalf("open failure = %v", err)
	}
}

func TestLedgerVerifyDifferencesExitThree(t *testing.T) {
	f := newFakeLedger()
	stored := int64(5)
	f.verify = ledger.Verify{Generation: 7, MinuteRows: 4, RunRows: 2, Differences: []ledger.Difference{
		{Table: "minute_usage", Key: "a|b", Column: "input", Stored: &stored, Recomputed: nil},
		{Table: "run_totals", Key: "r", Column: "output", Stored: nil, Recomputed: &stored},
	}}
	var s seen
	out, _, err := runCmd(t, testEnv(t, f, &s), "verify")
	if exitCode(t, err) != 3 {
		t.Fatalf("exit = %v, want 3", err)
	}
	for _, want := range []string{"TABLE", "RECOMPUTED", "minute_usage", "run_totals", "missing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("verify table lacks %q:\n%s", want, out)
		}
	}
	jsonOut, _, err := runCmd(t, testEnv(t, f, &s), "verify", "--format", "json")
	if exitCode(t, err) != 3 || !strings.Contains(jsonOut, `"differences"`) {
		t.Fatalf("json verify = %q, %v", jsonOut, err)
	}
}

func TestLedgerVerifyOKLine(t *testing.T) {
	var s seen
	out, _, err := runCmd(t, testEnv(t, newFakeLedger(), &s), "verify")
	if err != nil || out != "ok generation 7 minute rows 4 run rows 2\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

type fakeSyncStore struct {
	gen    int64
	closed bool
}

func (s *fakeSyncStore) ApplyAll(_ context.Context, bs []ledger.Batch) ([]ledger.Applied, error) {
	return make([]ledger.Applied, len(bs)), nil
}
func (s *fakeSyncStore) Cursors(context.Context) ([]ledger.Cursor, error) { return nil, nil }
func (s *fakeSyncStore) PutCursor(_ context.Context, c ledger.Cursor) (ledger.Cursor, bool, error) {
	return c, false, nil
}
func (s *fakeSyncStore) MarkGone(context.Context, []int64) (int64, error)        { return 0, nil }
func (s *fakeSyncStore) MarkError(context.Context, int64, string) (int64, error) { return 0, nil }
func (s *fakeSyncStore) RepriceRemaining(context.Context) (int64, error)         { return 0, nil }
func (s *fakeSyncStore) Reprice(context.Context, int) (int64, error)             { return 0, nil }
func (s *fakeSyncStore) Generation(context.Context) (int64, error)               { return s.gen, nil }
func (s *fakeSyncStore) Close() error                                            { s.closed = true; return nil }

func syncEnv(t *testing.T, store *fakeSyncStore, res collect.SyncResult) ledgerEnv {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	env.hold = config.HoldWriter
	env.openStore = func(context.Context, config.Profile) (ledgerSyncStore, error) { return store, nil }
	env.roots = func(config.Profile) ([]collect.Root, []string, error) { return nil, nil, nil }
	env.collect = func(context.Context, ledgerSyncStore, []collect.Root, []string) (collect.SyncResult, error) {
		store.gen = 9
		return res, nil
	}
	return env
}

func TestLedgerSyncOutput(t *testing.T) {
	res := collect.SyncResult{FilesRead: 3, BytesRead: 400, FactsChanged: 12}
	store := &fakeSyncStore{gen: 4}
	out, _, err := runCmd(t, syncEnv(t, store, res), "sync")
	if err != nil || out != "generation 4 -> 9  files 3  bytes 400  facts 12\n" || !store.closed {
		t.Fatalf("out = %q, err = %v, closed = %v", out, err, store.closed)
	}
	store = &fakeSyncStore{gen: 4}
	out, _, err = runCmd(t, syncEnv(t, store, res), "sync", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"generationBefore": 4.0, "generationAfter": 9.0, "filesRead": 3.0, "bytesRead": 400.0, "factsChanged": 12.0, "behind": 0.0}
	if !reflect.DeepEqual(normalize(t, []byte(out)), any(want)) {
		t.Fatalf("sync JSON = %s", out)
	}
}

func TestLedgerSyncWriterBusyExitsFour(t *testing.T) {
	env := syncEnv(t, &fakeSyncStore{}, collect.SyncResult{})
	p, _ := env.loadProfile("")
	release, err := config.HoldWriter(p.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	opened := false
	env.openStore = func(context.Context, config.Profile) (ledgerSyncStore, error) {
		opened = true
		return &fakeSyncStore{}, nil
	}
	_, _, err = runCmd(t, env, "sync")
	if exitCode(t, err) != 4 || err.Error() != ledgerBusyMessage || opened {
		t.Fatalf("err = %v, opened = %v", err, opened)
	}
}

func TestLedgerSyncStillBehindFails(t *testing.T) {
	_, _, err := runCmd(t, syncEnv(t, &fakeSyncStore{}, collect.SyncResult{Behind: 2}), "sync")
	if exitCode(t, err) != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
}

func TestLedgerTablesShowUnpricedAndScenario(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	out, _, err := runCmd(t, env, "coordinators")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"COORD_COST", "WORKER_COST", "TOTAL_COST", "1.5", "0.25+ (2 unpriced)", "1.75+ (2 unpriced)", "several-observed-models=1", "m2,m3", wire.CoverageStatement, "list-price estimate"} {
		if !strings.Contains(out, want) {
			t.Fatalf("coordinators table lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "older-than-catalog") {
		t.Fatalf("zero flag shown:\n%s", out)
	}
	out, _, err = runCmd(t, env, "session", "s1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"RANGE", "SEGMENTS", "RUNS", "TOTALS", "LAUNCHES WITHOUT USAGE", "SCENARIO", wire.ScenarioLabel, "2+ (1 unpriced)", "CONCURRENT UNLINKED", "COVERAGE", "0.25+ (2 unpriced)", "6", "list-price estimate"} {
		if !strings.Contains(out, want) {
			t.Fatalf("session table lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, wire.ScenarioLabel) != 1 {
		t.Fatalf("scenario label count wrong:\n%s", out)
	}
	// Without a scenario no SCENARIO section appears.
	f := newFakeLedger()
	f.session.Scenario = nil
	out, _, _ = runCmd(t, testEnv(t, f, &s), "session", "s1")
	if strings.Contains(out, "SCENARIO") {
		t.Fatalf("scenario shown without repriceAs:\n%s", out)
	}
}

func TestLedgerOtherTables(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	cases := map[string][]string{
		"status":   {"generation", "bytes behind", "last commit", "reprice remaining", "cross-run duplicates", "requests", "unmatched", "dirs capped", "not-observable", "list-price estimate"},
		"series":   {"BUCKET_START", "CACHE_WRITE", "m1", "1.5", "list-price estimate"},
		"coverage": {"workspace /w", "files behind", "unpriced reasons", "missing-token-count=1", "list-price estimate"},
	}
	for cmd, wants := range cases {
		out, _, err := runCmd(t, env, cmd)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Fatalf("%s table lacks %q:\n%s", cmd, want, out)
			}
		}
	}
}

// The status table counts responses whose model was taken from their pi session's carried model.
func TestLedgerStatusShowsModelInferred(t *testing.T) {
	var s seen
	f := newFakeLedger()
	f.status.Coverage.Responses.ModelInferred = 204
	out, _, err := runCmd(t, testEnv(t, f, &s), "status")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`responses model inferred from session\s+204`).MatchString(out) {
		t.Fatalf("status table lacks the model-inferred count:\n%s", out)
	}
}

func TestLedgerTablesShowSubscription(t *testing.T) {
	var s seen
	f := newFakeLedger()
	sub := wire.Subscription{Responses: 3, Tokens: wire.Tokens{Input: 10, Output: 30}}
	f.coordinators.Sessions[0].Coordinator.Subscription = sub
	f.session.Totals.Coordinator.Subscription = sub
	f.session.Segments[0].Subscription = 1
	f.session.Scenario.Excluded = 3
	f.status.Coverage.Responses.Subscription = 3
	env := testEnv(t, f, &s)
	cases := map[string][]string{
		"coordinators": {"COORD_SUBSCRIPTION", "WORKER_SUBSCRIPTION", "3 resp 40 tok", "SUBSCRIPTION responses are counted in tokens"},
		"session":      {"SUBSCRIPTION_RESPONSES", "3 resp 40 tok", "subscription excluded"},
		"status":       {"responses subscription (not metered)"},
	}
	for cmd, wants := range cases {
		args := []string{cmd}
		if cmd == "session" {
			args = append(args, "s1")
		}
		out, _, err := runCmd(t, env, args...)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Fatalf("%s table lacks %q:\n%s", cmd, want, out)
			}
		}
		if strings.Contains(out, "$") {
			t.Errorf("%s table prints a dollar sign:\n%s", cmd, out)
		}
	}
}

func TestLedgerTimesUseProfileZone(t *testing.T) {
	var s seen
	env := testEnv(t, newFakeLedger(), &s)
	p, _ := env.loadProfile("")
	p.Timezone = "America/New_York"
	env.loadProfile = func(string) (config.Profile, error) { return p, nil }
	out, _, err := runCmd(t, env, "coordinators")
	if err != nil || !strings.Contains(out, "2026-11-16 06:00:00") {
		t.Fatalf("expected 11:00Z shown as 06:00 in New York: %q, %v", out, err)
	}
}

// A GitHub Copilot response's cost at Copilot's rates follows the subscription tokens; plain subscription
// responses keep the cell as it was.
func TestSubCellShowsCopilotCost(t *testing.T) {
	zero := "0"
	plain := wire.Subscription{Responses: 3, Tokens: wire.Tokens{Input: 10, Output: 30}, KnownCostUSD: "0", CostUSD: &zero}
	priced := "0.02"
	copilot := wire.Subscription{Responses: 2, Tokens: wire.Tokens{Input: 5}, KnownCostUSD: "0.02", CostUSD: &priced, Priced: 2}
	unpriced := wire.Subscription{Responses: 1, Tokens: wire.Tokens{Input: 5}, KnownCostUSD: "0", Unpriced: 1}
	for _, tc := range []struct {
		subs []wire.Subscription
		want string
	}{
		{[]wire.Subscription{plain}, "3 resp 40 tok"},
		{[]wire.Subscription{copilot}, "2 resp 5 tok cost 0.02"},
		{[]wire.Subscription{plain, copilot}, "5 resp 45 tok cost 0.02"},
		{[]wire.Subscription{copilot, unpriced}, "3 resp 10 tok cost 0.02+ (1 unpriced)"},
	} {
		if got := subCell(tc.subs...); got != tc.want {
			t.Errorf("subCell %+v = %q, want %q", tc.subs, got, tc.want)
		}
	}
}

func TestRuntimeErrorReportsCause(t *testing.T) {
	deadlineErr := errors.Join(ledger.ErrReadFailed, context.DeadlineExceeded)
	got := runtimeError("status", deadlineErr).Error()
	if !strings.Contains(got, "deadline exceeded") || !strings.Contains(got, "--timeout") {
		t.Errorf("deadline runtimeError = %q, want deadline exceeded + --timeout hint", got)
	}

	cancelErr := errors.Join(ledger.ErrReadFailed, context.Canceled)
	gotCancel := runtimeError("status", cancelErr).Error()
	if !strings.Contains(gotCancel, "canceled") {
		t.Errorf("canceled runtimeError = %q, want canceled", gotCancel)
	}

	busyErr := errors.Join(ledger.ErrReadFailed, errors.New("database is locked (SQLITE_BUSY)"))
	gotBusy := runtimeError("status", busyErr).Error()
	if !strings.Contains(gotBusy, "database locked") {
		t.Errorf("locked runtimeError = %q, want database locked", gotBusy)
	}
}

type fakeThreeStreamStore struct {
	ledgerSyncStore
	observed []reconcile.ObservedBucket
	wire     []reconcile.ObservedBucket
}

func (f *fakeThreeStreamStore) Close() error { return nil }
func (f *fakeThreeStreamStore) ObservedBuckets(context.Context) ([]reconcile.ObservedBucket, error) {
	return f.observed, nil
}
func (f *fakeThreeStreamStore) WireObservedBuckets(context.Context) ([]reconcile.ObservedBucket, error) {
	return f.wire, nil
}
func (f *fakeThreeStreamStore) RecordReconciliationFindings(context.Context, []reconcile.Finding) error {
	return nil
}

func TestLedgerReconcile_BedrockCostExplorerThreeStream(t *testing.T) {
	dir := t.TempDir()
	cePath := filepath.Join(dir, "bedrock-ce.json")
	ceJSON := `{"ResultsByTime":[{"TimePeriod":{"Start":"2026-12-15","End":"2026-12-16"},"Total":{"UnblendedCost":{"Amount":"20.00","Unit":"USD"}}}]}`
	if err := os.WriteFile(cePath, []byte(ceJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	sCost := 20.0
	wCost := 19.95
	sTok := int64(500000)
	wTok := int64(499000)
	st := &fakeThreeStreamStore{
		observed: []reconcile.ObservedBucket{{Provider: "bedrock", Day: "2026-12-15", Model: "global.anthropic.claude-sonnet-5-5", Tokens: &sTok, ShadowCostUSD: &sCost}},
		wire:     []reconcile.ObservedBucket{{Provider: "bedrock", Day: "2026-12-15", Model: "global.anthropic.claude-sonnet-5-5", Tokens: &wTok, ShadowCostUSD: &wCost}},
	}
	env := ledgerEnv{
		hold:      func(string) (func(), error) { return func() {}, nil },
		openStore: func(context.Context, config.Profile) (ledgerSyncStore, error) { return st, nil },
		now:       func() time.Time { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) },
	}
	var out bytes.Buffer
	err := ledgerReconcile(context.Background(), env, config.Profile{StateDir: dir}, "", cePath, "", false, "", "", "", reconcile.DefaultThreshold, "json", &out)
	if err != nil {
		t.Fatalf("ledgerReconcile: %v", err)
	}
	var res reconcile.ThreeStreamResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("json.Unmarshal: %v (body=%s)", err, out.String())
	}
	if len(res.Buckets) != 1 || res.Buckets[0].Class != reconcile.ClassAligned {
		t.Fatalf("got %+v, want 1 aligned bedrock bucket", res)
	}

	// Verify --bedrock-cw offline JSON path aligns identically.
	cwPath := filepath.Join(dir, "bedrock-cw.json")
	cwJSON := `{"MetricDataResults":[
		{"Id":"q0","Label":"global.anthropic.claude-sonnet-5-5|InputTokenCount","Timestamps":["2026-12-15T01:00:00Z"],"Values":[400000]},
		{"Id":"q1","Label":"global.anthropic.claude-sonnet-5-5|OutputTokenCount","Timestamps":["2026-12-15T01:00:00Z"],"Values":[100000]}
	]}`
	if err := os.WriteFile(cwPath, []byte(cwJSON), 0o600); err != nil {
		t.Fatalf("write cw fixture: %v", err)
	}
	var cwOut bytes.Buffer
	if err := ledgerReconcile(context.Background(), env, config.Profile{StateDir: dir}, "", "", cwPath, false, "bedrock", "2026-12-15", "2026-12-16", reconcile.DefaultThreshold, "json", &cwOut); err != nil {
		t.Fatalf("ledgerReconcile --bedrock-cw: %v", err)
	}
	var cwRes reconcile.ThreeStreamResult
	if err := json.Unmarshal(cwOut.Bytes(), &cwRes); err != nil {
		t.Fatalf("json.Unmarshal cw: %v", err)
	}
	if len(cwRes.Buckets) != 1 || cwRes.Buckets[0].Class != reconcile.ClassAligned {
		t.Fatalf("got %+v, want 1 aligned bedrock_cw bucket", cwRes)
	}
}

type batchFakeLedger struct {
	*fakeLedger
	byID map[string]wire.Session
	errs map[string]error
}

func (b *batchFakeLedger) Session(ctx context.Context, q wire.SessionQuery) (wire.Session, error) {
	if err, ok := b.errs[q.Session]; ok {
		return wire.Session{}, err
	}
	if s, ok := b.byID[q.Session]; ok {
		return s, nil
	}
	return wire.Session{}, &wire.Error{Status: 404, Code: "session-not-found"}
}

func TestLedgerSessionBatch(t *testing.T) {
	base := newFakeLedger()
	s1 := base.session
	s1.SessionID = "s1"
	s2 := base.session
	s2.SessionID = "s2"
	s2.Harness = "pi"

	bf := &batchFakeLedger{
		fakeLedger: base,
		byID:       map[string]wire.Session{"s1": s1, "s2": s2},
		errs:       map[string]error{},
	}
	var s seen
	out, _, err := runCmd(t, testEnv(t, bf, &s), "session", "--sessions", "s1, s2, s1", "--format", "json")
	if err != nil {
		t.Fatalf("batch session json failed: %v", err)
	}
	var got batchSessions
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal batchSessions: %v\n%s", err, out)
	}
	if len(got.Sessions) != 2 || got.Sessions[0].SessionID != "s1" || got.Sessions[1].SessionID != "s2" {
		t.Fatalf("unexpected sessions: %+v", got.Sessions)
	}
	if len(got.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", got.Errors)
	}

	// Partial 404 returns found sessions and per-session errors.
	out, _, err = runCmd(t, testEnv(t, bf, &s), "session", "--sessions", "s1,missing", "--format", "json")
	if err != nil {
		t.Fatalf("batch session partial 404 failed: %v", err)
	}
	var partial batchSessions
	if err := json.Unmarshal([]byte(out), &partial); err != nil {
		t.Fatalf("unmarshal partial batchSessions: %v\n%s", err, out)
	}
	if len(partial.Sessions) != 1 || partial.Sessions[0].SessionID != "s1" {
		t.Fatalf("unexpected partial sessions: %+v", partial.Sessions)
	}
	if len(partial.Errors) != 1 || partial.Errors[0].SessionID != "missing" || partial.Errors[0].Status != 404 || partial.Errors[0].Code != "session-not-found" {
		t.Fatalf("unexpected partial errors: %+v", partial.Errors)
	}

	// Table format renders all found sessions and errors.
	out, _, err = runCmd(t, testEnv(t, bf, &s), "session", "--sessions", "s1,missing")
	if err != nil {
		t.Fatalf("batch session table failed: %v", err)
	}
	for _, want := range []string{"session s1", "ERRORS", "missing", "session-not-found"} {
		if !strings.Contains(out, want) {
			t.Fatalf("batch table missing %q:\n%s", want, out)
		}
	}

	// Non-refusal error aborts with exit 1.
	bf.errs["boom"] = errors.New("database locked")
	_, _, err = runCmd(t, testEnv(t, bf, &s), "session", "--sessions", "s1,boom", "--format", "json")
	if exitCode(t, err) != 1 {
		t.Fatalf("expected exit 1 on runtime error, got %v", err)
	}
}
