package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/extract"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
)

var update = flag.Bool("update", false, "rewrite the frontend golden file")

const (
	sonnet  = "claude-sonnet-5-5"
	mystery = "mystery-model-1"
	wsA     = "/home/u/alpha"
	native  = "--home-u-beta--"
)

type fixture struct {
	t   *testing.T
	s   *ledger.Store
	r   *ledger.Reader
	ino uint64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := ledger.Open(ctx, dir, cat)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r, err := ledger.OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return &fixture{t: t, s: s, r: r}
}

// file stores a transcript cursor and, unless behind, applies its lines as one batch.
func (f *fixture) file(h event.Harness, ws, session string, raw [][]byte, behind bool) {
	f.t.Helper()
	f.ino++
	c := ledger.Cursor{Dev: 1, Ino: f.ino, Path: "/synthetic/" + strconv.FormatUint(f.ino, 10) + ".jsonl", Root: "/synthetic",
		Workspace: ws, Harness: h, Kind: ledger.Transcript, State: ledger.Behind, Session: session}
	c, _, err := f.s.PutCursor(context.Background(), c)
	if err != nil {
		f.t.Fatal(err)
	}
	fc := event.FileContext{Harness: h, Session: session}
	b := ledger.Batch{Cursor: c}
	for _, line := range raw {
		c.Size += int64(len(line)) + 1
		if h == event.Pi {
			b.Lines = append(b.Lines, extract.PiLine(fc, line))
		} else {
			b.Lines = append(b.Lines, extract.ClaudeLine(fc, line))
		}
	}
	if behind {
		c.Size += 100
		if _, _, err := f.s.PutCursor(context.Background(), c); err != nil {
			f.t.Fatal(err)
		}
		return
	}
	c.Consumed, c.State = c.Size, ledger.Current
	b.Cursor = c
	if _, err := f.s.Apply(context.Background(), b); err != nil {
		f.t.Fatal(err)
	}
}

func resp(id, model string, at time.Time) ledgertest.Resp {
	zero := int64(0)
	return ledgertest.Resp{ID: id, Model: model, Wire: "global.anthropic." + model, Tier: "standard", At: at,
		Input: 1000, Output: 100, CW5m: &zero, CW1h: &zero, Terminal: true}
}

func (f *fixture) claude(ws, session string, rs ...ledgertest.Resp) {
	f.t.Helper()
	var raw [][]byte
	for _, r := range rs {
		raw = append(raw, ledgertest.ClaudeLines(session, "", "/placeholder/project", r)...)
	}
	f.file(event.Claude, ws, session, raw, false)
}

func (f *fixture) pi(ws, session string, at ...time.Time) {
	f.t.Helper()
	raw := [][]byte{ledgertest.PiHeader(session, "/placeholder/project", "", at[0])}
	for i, a := range at {
		raw = append(raw, ledgertest.PiResponse("message", "row"+strconv.Itoa(i), a, sonnet, "amazon-bedrock", 1000, 100, 0, 0, "stop"))
	}
	f.file(event.Pi, ws, session, raw, false)
}

// piCopilot writes a pi session whose responses went to GitHub Copilot, one per model, each a minute apart.
func (f *fixture) piCopilot(ws, session string, at time.Time, models ...string) {
	f.t.Helper()
	raw := [][]byte{ledgertest.PiHeader(session, "/placeholder/project", "", at)}
	for i, m := range models {
		raw = append(raw, ledgertest.PiResponse("message", "cp"+strconv.Itoa(i), at.Add(time.Duration(i)*time.Minute), m,
			"github-copilot", 1000, 100, 0, 0, "stop"))
	}
	f.file(event.Pi, ws, session, raw, false)
}

func snap(t *testing.T, f *fixture, now time.Time, loc *time.Location) usage.Snapshot {
	t.Helper()
	s, err := Snapshot(context.Background(), f.r, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newYork(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestWindowBoundaries(t *testing.T) {
	loc := newYork(t)
	type bound struct {
		start, end string
		events     int64
	}
	tests := []struct {
		name               string
		now                string
		at                 []string
		today, hour, month bound
		all                int64
		daily              map[string]bound
		days               int
	}{
		{
			name: "local midnight",
			now:  "2026-11-16T15:00:30Z",
			at: []string{"2026-11-16T04:59:30Z", "2026-11-16T05:00:30Z", "2026-11-16T14:30:00Z",
				"2026-10-31T23:00:00Z", "2026-11-16T15:00:20Z"},
			today: bound{"2026-11-16T00:00:00-05:00", "2026-11-16T10:01:00-05:00", 3},
			hour:  bound{"2026-11-16T09:01:00-05:00", "2026-11-16T10:01:00-05:00", 2},
			month: bound{"2026-11-01T00:00:00-04:00", "2026-11-16T10:01:00-05:00", 4},
			all:   5,
			days:  16,
			daily: map[string]bound{
				"2026-11-15": {"2026-11-15T00:00:00-05:00", "2026-11-16T00:00:00-05:00", 1},
				"2026-11-16": {"2026-11-16T00:00:00-05:00", "2026-11-16T10:01:00-05:00", 3},
			},
		},
		{
			name:  "fall back",
			now:   "2026-11-02T15:00:00Z",
			at:    []string{"2026-11-02T04:30:00Z", "2026-11-01T04:30:00Z", "2026-11-01T03:30:00Z", "2026-11-02T05:00:00Z"},
			today: bound{"2026-11-02T00:00:00-05:00", "2026-11-02T10:01:00-05:00", 1},
			hour:  bound{"2026-11-02T09:01:00-05:00", "2026-11-02T10:01:00-05:00", 0},
			month: bound{"2026-11-01T00:00:00-04:00", "2026-11-02T10:01:00-05:00", 3},
			all:   4,
			days:  2,
			daily: map[string]bound{
				"2026-11-01": {"2026-11-01T00:00:00-04:00", "2026-11-02T00:00:00-05:00", 2},
				"2026-11-02": {"2026-11-02T00:00:00-05:00", "2026-11-02T10:01:00-05:00", 1},
			},
		},
		{
			name:  "spring forward",
			now:   "2027-03-15T14:00:00Z",
			at:    []string{"2027-03-15T03:30:00Z", "2027-03-14T04:30:00Z", "2027-03-14T05:30:00Z"},
			today: bound{"2027-03-15T00:00:00-04:00", "2027-03-15T10:01:00-04:00", 0},
			hour:  bound{"2027-03-15T09:01:00-04:00", "2027-03-15T10:01:00-04:00", 0},
			month: bound{"2027-03-01T00:00:00-05:00", "2027-03-15T10:01:00-04:00", 3},
			all:   3,
			days:  15,
			daily: map[string]bound{
				"2027-03-13": {"2027-03-13T00:00:00-05:00", "2027-03-14T00:00:00-05:00", 1},
				"2027-03-14": {"2027-03-14T00:00:00-05:00", "2027-03-15T00:00:00-04:00", 2},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			var rs []ledgertest.Resp
			for i, a := range tt.at {
				rs = append(rs, resp("msg_"+strconv.Itoa(i), sonnet, utc(a)))
			}
			f.claude(wsA, "s1", rs...)
			s := snap(t, f, utc(tt.now), loc)
			check := func(what string, w usage.Window, b bound) {
				t.Helper()
				if w.Start != b.start || w.End != b.end || w.Observed.Events != b.events {
					t.Errorf("%s: %s %s %d, want %+v", what, w.Start, w.End, w.Observed.Events, b)
				}
			}
			check("today", s.Windows.Today, tt.today)
			check("lastHour", s.Windows.LastHour, tt.hour)
			check("monthToDate", s.Windows.MonthToDate, tt.month)
			if s.Windows.AllTime.Observed.Events != tt.all || s.Windows.AllTime.Start != time.Unix(0, 0).In(loc).Format(time.RFC3339Nano) {
				t.Errorf("allTime %s %d", s.Windows.AllTime.Start, s.Windows.AllTime.Observed.Events)
			}
			if len(s.Daily) != tt.days {
				t.Fatalf("daily %d, want %d", len(s.Daily), tt.days)
			}
			var sum int64
			for _, d := range s.Daily {
				sum += d.Observed.Events
				if b, ok := tt.daily[d.Date]; ok {
					check(d.Date, d, b)
				} else if d.Observed.Events != 0 {
					t.Errorf("%s has %d events", d.Date, d.Observed.Events)
				}
			}
			if sum != tt.month.events {
				t.Errorf("daily sum %d, month %d", sum, tt.month.events)
			}
			if s.Timezone != "America/New_York" {
				t.Errorf("timezone %s", s.Timezone)
			}
		})
	}
}

func TestUnpricedCostIsUnknownNeverZero(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	f.claude(wsA, "s1", resp("msg_1", sonnet, at), resp("msg_2", mystery, at.Add(time.Minute)))
	s := snap(t, f, at.Add(time.Hour), time.UTC)
	w := s.Windows.Today
	p := w.Pricing
	if p.CostUSD != nil || !p.Partial || p.KnownCostUSD != "0.003" || p.PricedEvents != 1 || p.UnpricedEvents != 1 ||
		!reflect.DeepEqual(p.Reasons, map[string]int64{"model-not-in-catalog": 1}) || p.ExcludedEvents != 0 || p.ZeroUsageEvents != 0 {
		t.Errorf("window pricing %+v", p)
	}
	byKey := map[string]usage.Group{}
	for _, g := range w.ByModel {
		byKey[g.Key] = g
	}
	if g := byKey[sonnet]; g.Pricing.CostUSD == nil || *g.Pricing.CostUSD != "0.003" || g.Pricing.Partial {
		t.Errorf("priced model %+v", g.Pricing)
	}
	if g := byKey[mystery]; g.Pricing.CostUSD != nil || !g.Pricing.Partial || g.Pricing.KnownCostUSD != "0" ||
		g.Pricing.Reasons["model-not-in-catalog"] != 1 {
		t.Errorf("unpriced model %+v", g.Pricing)
	}
	if g := w.ByAgent[0]; g.Key != "claude" || g.Pricing.CostUSD != nil {
		t.Errorf("harness %+v", g)
	}
	if s.CoverageComplete || s.PricingScope != PricingScope {
		t.Errorf("coverage %v %q", s.CoverageComplete, s.PricingScope)
	}
}

func TestSubscriptionCountedApartNeverPriced(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	sub := resp("msg_01sub", sonnet, at.Add(time.Minute))
	sub.Wire = sonnet
	f.claude(wsA, "s1", resp("msg_bdrk_1", sonnet, at), sub)
	f.pi(native, "33333333-3333-4333-8333-333333333333", at)
	s := snap(t, f, at.Add(time.Hour), time.UTC)
	w := s.Windows.Today
	if w.Observed.Events != 2 || w.Pricing.CostUSD == nil || *w.Pricing.CostUSD != "0.006" || w.Pricing.Partial ||
		w.Pricing.UnpricedEvents != 0 || w.Pricing.PricedEvents != 2 || len(w.Pricing.Reasons) != 0 {
		t.Errorf("metered %+v %+v", w.Observed, w.Pricing)
	}
	if o := w.Subscription; o == nil || o.Events != 1 || o.Tokens.Input == nil || *o.Tokens.Input != 1000 ||
		*o.Tokens.Output != 100 || *o.Tokens.CacheRead != 0 || *o.Tokens.CacheWrite != 0 {
		t.Errorf("subscription %+v", o)
	}
	byAgent := map[string]usage.Group{}
	for _, g := range w.ByAgent {
		byAgent[g.Key] = g
	}
	if g := byAgent["claude"]; g.Subscription == nil || g.Subscription.Events != 1 || g.Observed.Events != 1 ||
		g.Pricing.CostUSD == nil || *g.Pricing.CostUSD != "0.003" {
		t.Errorf("claude group %+v", g)
	}
	if g := byAgent["pi"]; g.Subscription == nil || g.Subscription.Events != 0 || g.Subscription.Tokens.Input == nil ||
		*g.Subscription.Tokens.Input != 0 {
		t.Errorf("pi group has no known-zero subscription: %+v", g.Subscription)
	}
	if len(w.ByModel) != 1 || w.ByModel[0].Subscription.Events != 1 || w.ByModel[0].Observed.Events != 2 {
		t.Errorf("byModel %+v", w.ByModel)
	}
	if len(w.ByWorkspace) != 2 || w.ByWorkspace[1].Key != wsA || w.ByWorkspace[1].Subscription.Events != 1 {
		t.Errorf("byWorkspace %+v", w.ByWorkspace)
	}
	r, err := Range(context.Background(), f.r, at, at.Add(time.Hour), time.UTC)
	if err != nil || r.Range.Subscription == nil || r.Range.Subscription.Events != 1 || r.Range.Observed.Events != 2 {
		t.Errorf("range %+v %v", r.Range, err)
	}
}

// A GitHub Copilot response is a subscription response with an estimate at Copilot's published rates: the
// estimate is reported in the subscription block and never in the metered price.
func TestCopilotCostReportedWithSubscription(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	f.claude(wsA, "s1", resp("msg_bdrk_1", sonnet, at))
	f.piCopilot(native, "33333333-3333-4333-8333-333333333333", at, "gpt-6.1-sol")
	s := snap(t, f, at.Add(time.Hour), time.UTC)
	w := s.Windows.Today
	if w.Pricing.CostUSD == nil || *w.Pricing.CostUSD != "0.003" || w.Pricing.PricedEvents != 1 || w.Pricing.UnpricedEvents != 0 {
		t.Errorf("metered %+v", w.Pricing)
	}
	// 1000 input at $2 and 100 output at $10 per million tokens.
	if o := w.Subscription; o == nil || o.Events != 1 || o.KnownCostUSD != "0.003" || o.CostUSD == nil || *o.CostUSD != "0.003" ||
		o.PricedEvents != 1 || o.UnpricedEvents != 0 {
		t.Errorf("subscription %+v", o)
	}

	// A Copilot model without a published rate leaves the estimate partial: costUSD is null, the metered price is not.
	f.piCopilot(native, "44444444-4444-4444-8444-444444444444", at.Add(2*time.Minute), "mystery-9")
	s = snap(t, f, at.Add(time.Hour), time.UTC)
	w = s.Windows.Today
	if w.Pricing.CostUSD == nil || *w.Pricing.CostUSD != "0.003" || w.Pricing.Partial || len(w.Pricing.Reasons) != 0 {
		t.Errorf("metered after an unpriced Copilot response %+v", w.Pricing)
	}
	if o := w.Subscription; o == nil || o.Events != 2 || o.KnownCostUSD != "0.003" || o.CostUSD != nil ||
		o.PricedEvents != 1 || o.UnpricedEvents != 1 {
		t.Errorf("subscription after an unpriced Copilot response %+v", o)
	}
	for _, g := range w.ByModel {
		if g.Key == "mystery-9" && (g.Subscription == nil || g.Subscription.CostUSD != nil || g.Subscription.UnpricedEvents != 1) {
			t.Errorf("mystery-9 group %+v", g.Subscription)
		}
	}
}

func TestMissingCounterIsNullNotZero(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	r := resp("msg_1", sonnet, at)
	five := int64(40)
	r.CW5m, r.CW1h = &five, nil
	f.claude(wsA, "s1", r)
	s := snap(t, f, at.Add(time.Hour), time.UTC)
	o := s.Windows.Today.Observed
	if o.Tokens.CacheWrite != nil || o.Missing.CacheWrite != 1 || o.Tokens.Input == nil || *o.Tokens.Input != 1000 || o.Missing.Input != 0 {
		t.Errorf("observed %+v", o)
	}
	if p := s.Windows.Today.Pricing; p.CostUSD != nil || p.Reasons["missing-token-count"] != 1 {
		t.Errorf("pricing %+v", p)
	}
	f.claude(wsA, "s2", resp("msg_2", sonnet, at.Add(time.Minute)))
	s = snap(t, f, at.Add(time.Hour), time.UTC)
	o = s.Windows.Today.Observed
	if o.Tokens.CacheWrite == nil || *o.Tokens.CacheWrite != 40 || o.Missing.CacheWrite != 1 || o.Events != 2 {
		t.Errorf("partial sum %+v", o)
	}
}

func TestUndatedResponsesAreInNoWindow(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	u := resp("msg_u", sonnet, at)
	u.NoTime = true
	f.claude(wsA, "s1", resp("msg_1", sonnet, at), u)
	s := snap(t, f, at.Add(30*time.Minute), time.UTC)
	if s.UndatedEvents != 1 {
		t.Errorf("undated %d", s.UndatedEvents)
	}
	for _, w := range []usage.Window{s.Windows.Today, s.Windows.LastHour, s.Windows.MonthToDate, s.Windows.AllTime} {
		if w.Observed.Events != 1 {
			t.Errorf("window %s has %d events", w.Start, w.Observed.Events)
		}
	}
	if !hasDiag(s.Diagnostics, "history-undated", 1) {
		t.Errorf("diagnostics %+v", s.Diagnostics)
	}
}

func hasDiag(ds []usage.Diagnostic, code string, n int64) bool {
	for _, d := range ds {
		if d.Code == code {
			return d.Count == n
		}
	}
	return false
}

func TestHarnessAndWorkspaceGroups(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	f.claude(wsA, "s1", resp("msg_1", sonnet, at))
	f.pi(native, "33333333-3333-4333-8333-333333333333", at, at.Add(time.Second))
	f.pi("", "44444444-4444-4444-8444-444444444444", at)
	s := snap(t, f, at.Add(time.Hour), time.UTC)
	w := s.Windows.Today
	type g struct {
		key, name string
		events    int64
	}
	pick := func(gs []usage.Group) []g {
		var out []g
		for _, x := range gs {
			out = append(out, g{x.Key, x.Name, x.Observed.Events})
		}
		return out
	}
	if got, want := pick(w.ByAgent), []g{{"claude", "Claude", 1}, {"pi", "Pi", 3}}; !reflect.DeepEqual(got, want) {
		t.Errorf("byAgent %+v", got)
	}
	if got, want := pick(w.ByWorkspace), []g{{"(unknown)", "Other / unknown", 3}, {wsA, "alpha", 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("byWorkspace %+v", got)
	}
	if got, want := pick(w.ByModel), []g{{sonnet, sonnet, 4}}; !reflect.DeepEqual(got, want) {
		t.Errorf("byModel %+v", got)
	}
}

func TestUnreadSourceMakesCostPartial(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	f.claude(wsA, "s1", resp("msg_1", sonnet, at))
	f.file(event.Claude, wsA, "s2", nil, true)
	s := snap(t, f, at.Add(time.Hour), time.UTC)
	if s.Status != "updating" || s.Cache == nil || s.Cache.FilesPending != 1 || s.Cache.Complete || !s.Cache.Stale {
		t.Errorf("status %s cache %+v", s.Status, s.Cache)
	}
	if p := s.Windows.Today.Pricing; p.CostUSD != nil || !p.Partial || p.KnownCostUSD != "0.003" {
		t.Errorf("pricing %+v", p)
	}
}

func TestCachedByGenerationAndEndMinute(t *testing.T) {
	f := newFixture(t)
	at := utc("2026-11-16T14:00:00Z")
	f.claude(wsA, "s1", resp("msg_1", sonnet, at))
	now := at.Add(time.Hour)
	first := snap(t, f, now, time.UTC)
	n := loads.Load()
	second := snap(t, f, now.Add(20*time.Second), time.UTC)
	if loads.Load() != n {
		t.Fatal("same generation and minute queried again")
	}
	if *second.GeneratedAt != now.Add(20*time.Second) || second.Windows.Today.End != first.Windows.Today.End {
		t.Errorf("cached answer %v %s", second.GeneratedAt, second.Windows.Today.End)
	}
	snap(t, f, now.Add(time.Minute), time.UTC)
	if loads.Load() != n+1 {
		t.Fatal("a new end minute did not query")
	}
	f.claude(wsA, "s2", resp("msg_2", sonnet, at.Add(time.Minute)))
	s := snap(t, f, now.Add(time.Minute), time.UTC)
	if loads.Load() != n+2 || s.Windows.Today.Observed.Events != 2 {
		t.Fatalf("a new generation did not query: %d", s.Windows.Today.Observed.Events)
	}
	snap(t, f, now.Add(time.Minute), newYork(t))
	if loads.Load() != n+3 {
		t.Fatal("a new zone did not query")
	}
}

// TestGoldenParsesInFrontend writes the snapshot the frontend's ledgerUsage test parses.
func TestGoldenParsesInFrontend(t *testing.T) {
	f := newFixture(t)
	loc := newYork(t)
	at := utc("2026-11-02T14:00:00Z")
	undated := resp("msg_u", sonnet, at)
	undated.NoTime = true
	sub := resp("msg_01sub", sonnet, at.Add(3*time.Minute))
	sub.Wire = sonnet
	f.claude(wsA, "s1", resp("msg_1", sonnet, at), resp("msg_2", mystery, at.Add(time.Minute)),
		resp("msg_3", sonnet, utc("2026-11-02T04:30:00Z")), undated, sub)
	f.pi(native, "33333333-3333-4333-8333-333333333333", at.Add(2*time.Minute))
	f.piCopilot(native, "55555555-5555-4555-8555-555555555555", at.Add(4*time.Minute), "gpt-6.1-sol", "mystery-9")
	s := snap(t, f, utc("2026-11-02T15:00:30Z"), loc)
	s.Cache.LastSuccessAt, s.Cache.UpdatedAt = nil, nil
	got, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("..", "..", "..", "frontend", "src", "testdata", "ledger-usage.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var g, w any
	if json.Unmarshal(got, &g) != nil || json.Unmarshal(want, &w) != nil || !reflect.DeepEqual(g, w) {
		t.Fatalf("snapshot differs from %s; rerun with -update and review\n%s", path, got)
	}
	dec := json.NewDecoder(bytes.NewReader(want))
	dec.DisallowUnknownFields()
	var back usage.Snapshot
	if err := dec.Decode(&back); err != nil {
		t.Fatal(err)
	}
}

// TestScaleSnapshot times an uncached snapshot over a million responses; opt in with LEDGER_SCALE=1.
func TestScaleSnapshot(t *testing.T) {
	if os.Getenv("LEDGER_SCALE") != "1" {
		t.Skip("set LEDGER_SCALE=1")
	}
	f := newFixture(t)
	ctx := context.Background()
	start := utc("2026-11-01T00:00:00Z")
	curs := map[event.RunKey]ledger.Cursor{}
	for fc, lines := range ledgertest.MillionBatches(1_000_000, 2000, 2, start) {
		k := event.RunKey{Harness: fc.Harness, Session: fc.Session, Agent: fc.Agent}
		c, ok := curs[k]
		if !ok {
			f.ino++
			c = ledger.Cursor{Dev: 1, Ino: f.ino, Path: "/scale/" + fc.Session + "/" + fc.Agent + ".jsonl", Root: "/scale",
				Workspace: wsA, Harness: fc.Harness, Kind: ledger.Transcript, State: ledger.Behind, Session: fc.Session,
				Agent: fc.Agent, Subagent: fc.Subagent}
			var err error
			if c, _, err = f.s.PutCursor(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
		c.Consumed += int64(len(lines))
		c.Size, c.State = c.Consumed, ledger.Current
		if _, err := f.s.Apply(ctx, ledger.Batch{Cursor: c, Lines: lines}); err != nil {
			t.Fatal(err)
		}
		curs[k] = c
	}
	now := start.Add(1_000_000 * time.Second)
	for i := range 5 {
		t0 := time.Now()
		s := snap(t, f, now.Add(time.Duration(i)*time.Minute), newYork(t))
		t.Logf("uncached snapshot %v, %d events", time.Since(t0), s.Windows.AllTime.Observed.Events)
	}
}

func TestRangeCountsMinutesStartingInside(t *testing.T) {
	f := newFixture(t)
	loc := time.UTC
	f.claude(wsA, "s1",
		resp("a", sonnet, utc("2026-11-16T09:59:59Z")),
		resp("b", sonnet, utc("2026-11-16T10:00:00Z")),
		resp("c", sonnet, utc("2026-11-16T10:59:59Z")),
		resp("d", sonnet, utc("2026-11-16T11:00:00Z")))
	s, err := Range(context.Background(), f.r, utc("2026-11-16T10:00:00Z"), utc("2026-11-16T11:00:00Z"), loc)
	if err != nil {
		t.Fatal(err)
	}
	if !s.RangeOnly || s.Windows != nil || len(s.Daily) != 0 || s.Range == nil || s.Range.Observed.Events != 2 {
		t.Fatalf("range snapshot = %+v", s)
	}
	if s.Range.Start != "2026-11-16T10:00:00Z" || s.Range.End != "2026-11-16T11:00:00Z" || s.Cache == nil {
		t.Fatalf("range = %+v", s.Range)
	}
	if _, err := Range(context.Background(), f.r, utc("2026-11-16T10:00:10Z"), utc("2026-11-16T10:00:50Z"), loc); !errors.Is(err, ErrEmptyRange) {
		t.Fatalf("sub-minute range err = %v", err)
	}
}

func TestAntigravityHarnessAndFailedAttemptReason(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	at := utc("2026-11-16T14:00:00Z")
	i64 := func(v int64) *int64 { return &v }

	applyOne := func(h event.Harness, session string, r event.Response) {
		t.Helper()
		f.ino++
		c := ledger.Cursor{
			Dev: 1, Ino: f.ino, Path: "/synthetic/" + strconv.FormatUint(f.ino, 10) + ".jsonl",
			Root: "/synthetic", Workspace: wsA, Harness: h, Kind: ledger.Transcript,
			State: ledger.Behind, Session: session,
		}
		var err error
		if c, _, err = f.s.PutCursor(ctx, c); err != nil {
			t.Fatal(err)
		}
		c.Size, c.Consumed, c.State = 10, 10, ledger.Current
		if _, err := f.s.Apply(ctx, ledger.Batch{
			Cursor: c,
			Lines:  []event.Line{{Responses: []event.Response{r}}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	applyOne(event.Antigravity, "agy-s1", event.Response{
		Run:           event.RunKey{Harness: event.Antigravity, Session: "agy-s1"},
		ID:            "agy-s1:step:1",
		At:            at,
		HasTime:       true,
		Model:         "Gemini 4 Argon",
		Terminal:      true,
		OtherProvider: "antigravity",
		Tokens:        price.Tokens{Input: i64(100), Output: i64(50), CacheRead: i64(0), CacheWrite5m: i64(0), CacheWrite1h: i64(0)},
	})
	applyOne(event.Pi, "pi-fail", event.Response{
		Run:      event.RunKey{Harness: event.Pi, Session: "pi-fail"},
		ID:       "pi-fail:c1",
		At:       at.Add(time.Minute),
		HasTime:  true,
		Model:    sonnet,
		Bedrock:  true,
		Terminal: true,
		Kind:     event.ResponseKindCompactionFailed,
		Tokens:   price.Tokens{Input: i64(200), Output: i64(10), CacheRead: i64(0), CacheWrite5m: i64(0), CacheWrite1h: i64(0)},
	})

	s := snap(t, f, at.Add(time.Hour), time.UTC)
	w := s.Windows.Today

	var agy *usage.Group
	for i := range w.ByAgent {
		if w.ByAgent[i].Key == "antigravity" {
			agy = &w.ByAgent[i]
			break
		}
	}
	if agy == nil || agy.Name != "Antigravity" || agy.Subscription == nil || agy.Subscription.Observed.Events != 1 {
		t.Fatalf("ByAgent = %+v, want antigravity/Antigravity with 1 subscription event", w.ByAgent)
	}
	if w.Pricing.Reasons["failed-attempt"] != 1 {
		t.Fatalf("Pricing.Reasons = %+v, want failed-attempt: 1", w.Pricing.Reasons)
	}
	for _, d := range s.Diagnostics {
		if d.Code == "history-pricing-reason-unknown" {
			t.Fatalf("unexpected diagnostic %+v", d)
		}
	}
}
