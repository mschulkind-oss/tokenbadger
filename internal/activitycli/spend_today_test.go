package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/server"
	"github.com/muesli/termenv"
)

// groupedLedger answers a series query with the series for its groupBy. generations, when set, gives the
// generation of each answer in turn, to imitate the collector committing between two reads.
type groupedLedger struct {
	*fakeLedger
	by          map[string]wire.Series
	generations *[]int64
	reads       *int
}

func (g groupedLedger) Series(_ context.Context, q wire.SeriesQuery) (wire.Series, error) {
	s := g.by[q.GroupBy]
	if g.reads != nil {
		*g.reads++
	}
	if g.generations != nil && len(*g.generations) > 0 {
		s.Generation, *g.generations = (*g.generations)[0], (*g.generations)[1:]
	}
	return s, nil
}

// quarterSeries is today in 15-minute buckets from midnight New York to the open 03:15 bucket: 14 buckets.
func quarterSeries(t *testing.T, groupBy string, groups ...wire.SeriesGroup) wire.Series {
	t.Helper()
	s := spendSeries(t, groupBy, groups...)
	s.Bucket = "15min"
	start := time.Time(nyDay(t, 2))
	s.Buckets = nil
	for i := range 14 {
		b := wire.BucketBound{Start: instant(start.Add(time.Duration(i) * 15 * time.Minute)), End: instant(start.Add(time.Duration(i+1) * 15 * time.Minute))}
		if i == 13 {
			b.State = "open"
		}
		s.Buckets = append(s.Buckets, b)
	}
	return s
}

// at14 is a 14-bucket column with the given values at the given buckets and zero elsewhere.
func at14[T any](zero T, vals map[int]T) []T {
	out := make([]T, 14)
	for i := range out {
		out[i] = zero
	}
	for i, v := range vals {
		out[i] = v
	}
	return out
}

// todayGroups: Copilot spend at midnight and in the last hour, Bedrock spend at 00:30, and a little plan use now.
func todayGroups(copilot, metered, plan string) []wire.SeriesGroup {
	return []wire.SeriesGroup{
		cols(group(copilot, "subscription:github-copilot"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD = at14("0", map[int]string{0: "90.87", 12: "30", 13: "10"})
			c.SubscriptionResponses = at14[int64](0, map[int]int64{0: 3000, 12: 1500, 13: 495})
		}),
		cols(group(metered, "metered"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD = at14("0", map[int]string{2: "5.32"})
			c.Responses = at14[int64](0, map[int]int64{2: 4})
		}),
		cols(group(plan, "subscription"), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses = at14[int64](0, map[int]int64{1: 2, 13: 5})
			c.SubscriptionWeeklyPercent = at14(0.0, map[int]float64{1: 0.1, 13: 0.4})
			c.SubscriptionFiveHourPercent = at14(0.0, map[int]float64{1: 0.6, 13: 2.5})
			c.SubscriptionPlanListUSD = at14("0", map[int]string{1: "1.50", 13: "6.00"})
		}),
		cols(group(plan, "subscription:faux"), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses = at14[int64](0, map[int]int64{3: 9})
		}),
	}
}

func todayEnv(t *testing.T, got *[]url.Values, extraProjects ...wire.SeriesGroup) ledgerEnv {
	t.Helper()
	return todayEnvWith(t, got, nil, nil, extraProjects...)
}

// observedQuota is one Claude account's reading at 03:15: the five-hour bar at 72%, the weekly bar at 8%.
func observedQuota(config.Profile, time.Time) quota.Snapshot {
	pct := func(v float64) *float64 { return &v }
	at := func(s string) *time.Time { v, _ := time.Parse(time.RFC3339, s); return &v }
	obs := &quota.Observation{Provider: "claude", AccountLabel: "Claude credential source 2", Status: "ok",
		ObservedAt: time.Date(2026, 12, 2, 8, 15, 0, 0, time.UTC), Windows: []quota.Window{
			{ID: "five_hour", UtilizationPercent: pct(72), ResetsAt: at("2026-12-02T11:20:00Z")},
			{ID: "seven_day", UtilizationPercent: pct(8), ResetsAt: at("2026-12-09T13:00:00Z")},
		}}
	// A second credential for the same account reports the same bars, its resets a minute apart.
	twin := *obs
	twin.AccountLabel = "Claude credential source 3"
	twin.Windows = []quota.Window{
		{ID: "five_hour", UtilizationPercent: pct(72), ResetsAt: at("2026-12-02T11:19:00Z")},
		{ID: "seven_day", UtilizationPercent: pct(8), ResetsAt: at("2026-12-09T12:59:00Z")},
	}
	return quota.Snapshot{Accounts: []quota.Account{
		{Provider: "claude", AccountLabel: "Retained account", Current: obs, Latest: obs},
		{Provider: "claude", AccountLabel: "Retained account", Current: &twin, Latest: &twin},
		{Provider: "claude", AccountLabel: "Claude credential source 16"},
	}}
}

func todayEnvWith(t *testing.T, got *[]url.Values, generations *[]int64, reads *int, extraProjects ...wire.SeriesGroup) ledgerEnv {
	t.Helper()
	projects := append(todayGroups("/home/u/code/tillr", "/home/u/code/forms-auto-qa", "/home/u/code/tillr"), extraProjects...)
	models := todayGroups("gemini-4-hydrogen", "claude-fable-5-2", "claude-opus-5-5")
	env := spendEnv(t, wire.Series{}, nil)
	l := groupedLedger{newFakeLedger(), map[string]wire.Series{
		"workspace,channel": quarterSeries(t, "workspace,channel", projects...),
		"model,channel":     quarterSeries(t, "model,channel", models...),
	}, generations, reads}
	env.quota = observedQuota
	env.openReader = func(context.Context, config.Profile) (ledgerReader, func() error, error) {
		return l, func() error { return nil }, nil
	}
	env.parse.series = func(v url.Values, now time.Time) (wire.SeriesQuery, error) {
		if got != nil {
			*got = append(*got, v)
		}
		return wire.ParseSeries(v, now)
	}
	return env
}

func rowOf(t *testing.T, out, label string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "│ "+label+" ") {
			return l
		}
	}
	t.Fatalf("no row %q:\n%s", label, out)
	return ""
}

func TestSpendTodayShowsProjectsAndModels(t *testing.T) {
	var got []url.Values
	out, err := runSpendCmd(t, todayEnv(t, &got), "today")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("queries %v, want one by project and one by model", got)
	}
	for i, groupBy := range []string{"workspace,channel", "model,channel"} {
		for k, v := range map[string]string{"bucket": "15min", "groupBy": groupBy, "timezone": "America/New_York",
			"from": "2026-12-02T00:00:00-05:00", "layout": "columns"} {
			if got[i].Get(k) != v {
				t.Fatalf("query %d %s = %q, want %q", i, k, got[i].Get(k), v)
			}
		}
	}
	lines := strings.Split(out, "\n")
	if lines[0] != "Today · Wed 12/02 · to 03:27 America/New_York" {
		t.Fatalf("title %q", lines[0])
	}
	for _, w := range []string{"billed 136.19", "bedrock 5.32", "copilot 130.87", "last hour 40.00", "plan 0.5 weekly % (7.50 at list)", "5,015 responses"} {
		if !strings.Contains(lines[1], w) {
			t.Fatalf("summary %q missing %q", lines[1], w)
		}
	}
	// TODAY, LAST HOUR, SHARE, WEEKLY %, RESPONSES, BY HOUR: midnight's 90.87 is full height, 03:00's 40 under half.
	tillr := rowOf(t, out, "tillr")
	for _, w := range []string{"130.87", "40.00", "96%  █████████▋ ", "0.5", "7.50", "5,011", "█··▄"} {
		if !strings.Contains(tillr, w) {
			t.Fatalf("tillr row %q missing %q", tillr, w)
		}
	}
	qa := rowOf(t, out, "forms-auto-qa")
	if !strings.Contains(qa, "5.32") || !strings.Contains(qa, "█···") {
		t.Fatalf("forms-auto-qa row %q", qa)
	}
	hydrogen := rowOf(t, out, "gemini-4-hydrogen")
	if !strings.Contains(hydrogen, "copilot") || !strings.Contains(hydrogen, "130.87") {
		t.Fatalf("model row %q", hydrogen)
	}
	// The Claude plan has its own section: observed bar readings, then its models. Plan rows bill nothing, so
	// they are not in the billed model table, and neither are rows that are neither billed nor plan.
	for _, w := range []string{"Claude plan", "five-hour bar 72%, resets 06:20", "weekly bar 8%, resets Wed 12/09 08:00",
		"observed 03:15"} {
		if !strings.Contains(out, w) {
			t.Fatalf("plan section missing %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "credential source 16") || strings.Contains(out, "Retained account") {
		t.Fatalf("an account with no reading, or the journal's placeholder label, is shown:\n%s", out)
	}
	if strings.Count(out, "five-hour bar 72%") != 1 || !strings.Contains(out, "Claude credential source 2") {
		t.Fatalf("two credentials reporting the same bars should show once, by the reading's label:\n%s", out)
	}
	if strings.Count(out, "│ claude-opus-5-5 ") != 1 || strings.Contains(out, "faux") {
		t.Fatalf("plan model must appear once, in the plan table, and faux not at all:\n%s", out)
	}
	// TODAY 0.5 weekly %, LAST HOUR 0.4, LAST 5H 3.1 five-hour %, SHARE 100%, RESPONSES 7, BY HOUR peak at 03:00.
	opus := rowOf(t, out, "claude-opus-5-5")
	for _, w := range []string{"0.5", "0.4", "3.1", "7.50", "100%", "7", "▃··█"} {
		if !strings.Contains(opus, w) {
			t.Fatalf("plan row %q missing %q", opus, w)
		}
	}
	if strings.Count(out, "│ TOTAL ") != 3 {
		t.Fatalf("want a TOTAL row in each of three tables:\n%s", out)
	}
	if !strings.Contains(out, wire.CoverageStatement) {
		t.Fatalf("coverage statement missing:\n%s", out)
	}
}

// --top keeps each table short for watch: the rest fold into one row, and TOTAL still counts them.
func TestSpendTodayTopFoldsTheRest(t *testing.T) {
	extra := cols(group("/home/u/code/small", "metered"), func(c *wire.SeriesColumns) {
		c.BilledCostUSD = at14("0", map[int]string{5: "1.00"})
	})
	out, err := runSpendCmd(t, todayEnv(t, nil, extra), "today", "--top", "1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "│ forms-auto-qa ") || strings.Contains(out, "│ small ") {
		t.Fatalf("--top 1 showed more than one project:\n%s", out)
	}
	if !strings.Contains(rowOf(t, out, "2 more"), "6.32") {
		t.Fatalf("fold row wrong:\n%s", out)
	}
	if !strings.Contains(out, "137.19") {
		t.Fatalf("TOTAL must include folded rows:\n%s", out)
	}
}

func TestSpendTodayUsage(t *testing.T) {
	for _, args := range [][]string{
		{"today", "--top", "0"},
		{"today", "--watch", "--interval", "500ms"},
		{"today", "--days", "2"},
		{"today", "extra"},
		{"today", "--color", "sometimes"},
	} {
		env := todayEnv(t, nil)
		env.openReader = func(context.Context, config.Profile) (ledgerReader, func() error, error) {
			t.Fatalf("%v opened the ledger", args)
			return nil, nil, nil
		}
		_, err := runSpendCmd(t, env, args...)
		var ee exitError
		if !errors.As(err, &ee) || ee.Code != exitUsage {
			t.Fatalf("%v: got %v, want a usage error", args, err)
		}
	}
	out, err := runSpendCmd(t, todayEnv(t, nil), "today", "--help")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(out, "--watch") {
		t.Fatalf("today help: %v\n%s", err, out)
	}
	main, _ := runSpendCmd(t, todayEnv(t, nil), "--help")
	if !strings.Contains(main, "tokenbadger spend today") {
		t.Fatalf("spend help does not mention today:\n%s", main)
	}
}

// A project that only uses the Claude plan ranks by its share of plan use, so --top does not fold it away.
func TestSpendTodayRanksPlanUse(t *testing.T) {
	planner := cols(group("/home/u/code/planner", "subscription"), func(c *wire.SeriesColumns) {
		c.SubscriptionResponses = at14[int64](0, map[int]int64{10: 40})
		c.SubscriptionWeeklyPercent = at14(0.0, map[int]float64{10: 4.0})
	})
	out, err := runSpendCmd(t, todayEnv(t, nil, planner), "today", "--top", "2")
	if err != nil {
		t.Fatal(err)
	}
	rowOf(t, out, "planner")
	rowOf(t, out, "tillr")
	if strings.Contains(out, "│ forms-auto-qa ") {
		t.Fatalf("forms-auto-qa (4%% of billed, no plan) should fold before planner (89%% of plan):\n%s", out)
	}
}

// The two tables come from two reads; a collector commit between them is read again so they agree.
func TestSpendTodayRereadsAcrossACommit(t *testing.T) {
	gens := []int64{7, 8, 8, 8}
	var reads int
	out, err := runSpendCmd(t, todayEnvWith(t, nil, &gens, &reads), "today")
	if err != nil {
		t.Fatal(err)
	}
	if reads != 4 {
		t.Fatalf("reads = %d, want 4: a mismatched pair, then a matching one", reads)
	}
	if strings.Contains(out, "different ledger generations") {
		t.Fatalf("matching reread still warned:\n%s", out)
	}
	gens = []int64{1, 2, 3, 4, 5, 6}
	reads = 0
	out, err = runSpendCmd(t, todayEnvWith(t, nil, &gens, &reads), "today")
	if err != nil {
		t.Fatal(err)
	}
	if reads != 6 || !strings.Contains(out, "different ledger generations") {
		t.Fatalf("reads = %d; a ledger that never settles must be said:\n%s", reads, out)
	}
}

func TestSpendTodayWithoutQuotaReadings(t *testing.T) {
	env := todayEnv(t, nil)
	env.quota = func(config.Profile, time.Time) quota.Snapshot { return quota.Snapshot{} }
	out, err := runSpendCmd(t, env, "today")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no quota reading recorded") {
		t.Fatalf("missing the no-reading line:\n%s", out)
	}
}

func TestSpendTodayWatchRendersInPlaceAndExitsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := todayEnv(t, nil)
	var out bytes.Buffer
	origOpen := env.openReader
	calls := 0
	env.openReader = func(c context.Context, p config.Profile) (ledgerReader, func() error, error) {
		calls++
		if calls >= 2 {
			cancel()
		}
		return origOpen(c, p)
	}
	err := runSpend(ctx, env, []string{"today", "--watch", "--interval", "1s", "--color", "never"}, &out, io.Discard)
	if err != nil {
		t.Fatalf("watch exited with error: %v", err)
	}
	s := out.String()
	for _, seq := range []string{"\x1b[?1049h\x1b[?25l", "\x1b[H", "\x1b[K", "\x1b[J", "refreshing every 1s", "\x1b[?25h\x1b[?1049l"} {
		if !strings.Contains(s, seq) {
			t.Fatalf("watch output missing %q:\n%q", seq, s)
		}
	}
	if calls < 2 {
		t.Fatalf("expected at least 2 refreshes, got %d", calls)
	}
}

func TestSpendTodayDemo(t *testing.T) {
	var out bytes.Buffer
	env := ledgerEnv{
		now: func() time.Time { return time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC) },
	}
	if err := runSpend(context.Background(), env, []string{"today", "--demo", "--timezone", "America/New_York", "--color", "never"}, &out, io.Discard); err != nil {
		t.Fatalf("spend today --demo failed: %v", err)
	}
	s := out.String()
	for _, want := range []string{
		"Today · Mon 12/07 · to 16:45 America/New_York",
		"acme-api",
		"ledger-core",
		"claude-opus-4-6",
		"gpt-5.3-codex",
		"five-hour bar 58%",
		"weekly bar 41%",
		"demo mode · synthetic data",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("demo output missing %q:\n%s", want, s)
		}
	}
	lower := strings.ToLower(s)
	for _, forbidden := range []string{"/home/matt", "/users/matt", "agent-activity", "swarf"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("demo output contains forbidden personal string %q", forbidden)
		}
	}
}

func TestSpendTodayJSON(t *testing.T) {
	var out bytes.Buffer
	env := ledgerEnv{
		now: func() time.Time { return time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC) },
	}
	if err := runSpend(context.Background(), env, []string{"today", "--demo", "--json"}, &out, io.Discard); err != nil {
		t.Fatalf("spend today --demo --json failed: %v", err)
	}
	var payload server.TodayPayload
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON from spend today --demo --json: %v\n%s", err, out.String())
	}
	if len(payload.Projects.Rows) == 0 || len(payload.BilledModels) == 0 {
		t.Fatalf("expected populated demo JSON payload, got %+v", payload)
	}
}

func TestSpendTodayTableEarlierBucketLargerHour(t *testing.T) {
	// Earlier bucket at 23:45 UTC and final bucket at 00:00 UTC must not panic in todayTable.
	s := wire.Series{
		Buckets: []wire.BucketBound{
			{Start: wire.Instant(time.Date(2026, 12, 6, 23, 45, 0, 0, time.UTC))},
			{Start: wire.Instant(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC))},
		},
		Groups: []wire.SeriesGroup{
			{
				Keys: []string{"/workspace/alpha", "metered"},
				Columns: &wire.SeriesColumns{
					BilledCostUSD: []string{"1.00", "0.50"},
					Responses:     []int64{1, 1},
				},
			},
		},
	}
	rend := lipgloss.NewRenderer(io.Discard, termenv.WithProfile(termenv.Ascii))
	lines := todayTable(rend, newSpendStyles(rend), todayProjects, s, time.UTC, 12)
	if len(lines) == 0 {
		t.Fatal("expected non-empty table output")
	}
}

func TestSpendTodayTableDSTRolloverBucketHours(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("America/New_York tzdata unavailable: %v", err)
	}
	// Spring-forward day (2026-03-08): 01:45 EST jumps to 03:00 EDT (23-hour day).
	// Fall-back day (2026-11-01): 01:00 EDT repeats as 01:00 EST (25-hour day).
	for _, tc := range []struct {
		name  string
		start time.Time
		hours int
	}{
		{"spring-forward-23h", time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC), 23},
		{"fall-back-25h", time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC), 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := tc.hours * 4
			buckets := make([]wire.BucketBound, n)
			costs := make([]string, n)
			resps := make([]int64, n)
			for i := 0; i < n; i++ {
				buckets[i] = wire.BucketBound{Start: wire.Instant(tc.start.Add(time.Duration(i) * 15 * time.Minute))}
				costs[i] = "0.10"
				resps[i] = 1
			}
			s := wire.Series{
				Buckets: buckets,
				Groups: []wire.SeriesGroup{{
					Keys: []string{"/workspace/alpha", "metered"},
					Columns: &wire.SeriesColumns{
						BilledCostUSD: costs,
						Responses:     resps,
					},
				}},
			}
			rend := lipgloss.NewRenderer(io.Discard, termenv.WithProfile(termenv.Ascii))
			lines := todayTable(rend, newSpendStyles(rend), todayProjects, s, ny, 12)
			if len(lines) == 0 {
				t.Fatalf("expected non-empty table output for %s", tc.name)
			}
		})
	}
}
