package activitycli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/muesli/termenv"
)

// spendNow is 03:27 on Wednesday 2026-12-02 in New York.
var spendNow = time.Date(2026, 12, 2, 8, 27, 0, 0, time.UTC)

func nyDay(t *testing.T, day int) wire.Instant {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return instant(time.Date(2026, 12, day, 0, 0, 0, 0, loc))
}

// spendSeries is a two-day answer: Tuesday 12/01 and the open Wednesday 12/02.
func spendSeries(t *testing.T, groupBy string, groups ...wire.SeriesGroup) wire.Series {
	t.Helper()
	h := ledgerHeader()
	h.Coverage = wire.Coverage{Statement: wire.CoverageStatement}
	h.GeneratedAt = instant(spendNow)
	return wire.Series{Header: h, Bucket: "day", Timezone: "America/New_York", GroupBy: groupBy, Layout: "columns",
		Buckets: []wire.BucketBound{
			{Start: nyDay(t, 1), End: nyDay(t, 2)},
			{Start: nyDay(t, 2), End: nyDay(t, 3), State: "open"},
		},
		Groups: groups}
}

func group(keys ...string) wire.SeriesGroup {
	return wire.SeriesGroup{Key: strings.Join(keys, " | "), Keys: keys, Columns: &wire.SeriesColumns{}}
}

func cols(g wire.SeriesGroup, f func(c *wire.SeriesColumns)) wire.SeriesGroup {
	f(g.Columns)
	return g
}

func spendEnv(t *testing.T, s wire.Series, got *url.Values) ledgerEnv {
	t.Helper()
	p := testProfile(t)
	p.Timezone = "America/New_York"
	f := newFakeLedger()
	f.series = s
	return ledgerEnv{
		now:         func() time.Time { return spendNow },
		loadProfile: func(string) (config.Profile, error) { return p, nil },
		openReader: func(context.Context, config.Profile) (ledgerReader, func() error, error) {
			return f, func() error { return nil }, nil
		},
		parse: ledgerParsers{series: func(v url.Values, now time.Time) (wire.SeriesQuery, error) {
			if got != nil {
				*got = v
			}
			return wire.ParseSeries(v, now)
		}},
	}
}

func runSpendCmd(t *testing.T, env ledgerEnv, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := runSpend(context.Background(), env, args, &out, &errOut)
	return out.String(), err
}

// projectGroups: tillr spends on both channels and the plan, service-api only metered, and tokenbadger
// only on the Claude plan, which bills nothing.
func projectGroups() []wire.SeriesGroup {
	return []wire.SeriesGroup{
		cols(group("/home/u/code/service-api", "metered"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"55.79", "5.32"}, []int64{120, 4}
		}),
		cols(group("/home/u/code/tillr", "subscription:github-copilot"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.SubscriptionResponses = []string{"743.125", "130.87"}, []int64{32869, 4918}
		}),
		cols(group("/home/u/code/tillr", "metered"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"99.17", "0"}, []int64{850, 0}
		}),
		cols(group("/home/u/code/tillr", "subscription"), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses, c.SubscriptionWeeklyPercent = []int64{3308, 0}, []float64{15.4, 0}
			c.SubscriptionPlanListUSD = []string{"209.55", "0"}
		}),
		cols(group("/home/u/code/tokenbadger", "subscription"), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses, c.SubscriptionWeeklyPercent = []int64{3, 0}, []float64{0.16, 0}
			c.SubscriptionPlanListUSD, c.SubscriptionPlanUnpriced = []string{"2.18", "0"}, []int64{0, 1}
		}),
	}
}

func TestSpendProjectDefaultTable(t *testing.T) {
	var got url.Values
	env := spendEnv(t, spendSeries(t, "workspace,channel", projectGroups()...), &got)
	out, err := runSpendCmd(t, env, "--days", "2")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Billed spend by project · USD · America/New_York",
		"╭─────────────┬───────────┬────────────┬──────────┬─────────────────┬──────────┬─────────────╮",
		"│ PROJECT     │ Tue 12/01 │ Wed 12/02* │    TOTAL │ SHARE           │ WEEKLY % │ PLAN LIST $ │",
		"├─────────────┼───────────┼────────────┼──────────┼─────────────────┼──────────┼─────────────┤",
		"│ tillr       │    842.30 │     130.87 │   973.17 │ 94%  █████████▍ │     15.4 │      209.55 │",
		"│ service-api │     55.79 │       5.32 │    61.11 │ 6%   ▋          │        - │           - │",
		"│ tokenbadger │         - │          - │        - │ -               │      0.2 │       2.18+ │",
		"├─────────────┼───────────┼────────────┼──────────┼─────────────────┼──────────┼─────────────┤",
		"│ TOTAL       │    898.09 │     136.19 │ 1,034.28 │ 100%            │     15.6 │     211.73+ │",
		"╰─────────────┴───────────┴────────────┴──────────┴─────────────────┴──────────┴─────────────╯",
		"* today so far, to 03:27 America/New_York",
	}
	lines := strings.Split(out, "\n")
	if len(lines) < len(want) {
		t.Fatalf("output too short:\n%s", out)
	}
	for i, w := range want {
		if strings.TrimRight(lines[i], " ") != w {
			t.Fatalf("line %d:\n got %q\nwant %q\nfull:\n%s", i, lines[i], w, out)
		}
	}
	if !strings.Contains(out, wire.CoverageStatement) || !strings.Contains(out, "at list prices (estimates, not invoices)") {
		t.Fatalf("footer missing:\n%s", out)
	}
	for k, v := range map[string]string{"bucket": "day", "groupBy": "workspace,channel", "layout": "columns",
		"timezone": "America/New_York", "from": "2026-12-01T00:00:00-05:00"} {
		if got.Get(k) != v {
			t.Fatalf("query %s = %q, want %q (all %v)", k, got.Get(k), v, got)
		}
	}
	if got.Get("to") != "" {
		t.Fatalf("query to = %q, want open-ended", got.Get("to"))
	}
}

func TestSpendModelTableWithColumns(t *testing.T) {
	groups := []wire.SeriesGroup{
		cols(group("gemini-4-hydrogen", "subscription:github-copilot"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.SubscriptionResponses = []string{"417.36", "49.53"}, []int64{17735, 2101}
		}),
		cols(group("claude-fable-5-2", "metered"), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"169.59", "5.32"}, []int64{1030, 4}
		}),
		cols(group("claude-opus-5-5", "subscription"), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses, c.SubscriptionWeeklyPercent = []int64{2783, 0}, []float64{10.1, 0}
		}),
	}
	env := spendEnv(t, spendSeries(t, "model,channel", groups...), nil)
	out, err := runSpendCmd(t, env, "--by", "model", "--days", "2", "--columns", "total,bedrock,copilot,responses")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Billed spend by model · USD · America/New_York",
		"╭───────────────────┬─────────┬────────┬─────────┬─────────┬───────────╮",
		"│ MODEL             │ CHANNEL │  TOTAL │ BEDROCK │ COPILOT │ RESPONSES │",
		"├───────────────────┼─────────┼────────┼─────────┼─────────┼───────────┤",
		"│ gemini-4-hydrogen │ copilot │ 466.89 │       - │  466.89 │    19,836 │",
		"│ claude-fable-5-2  │ bedrock │ 174.91 │  174.91 │       - │     1,034 │",
		"│ claude-opus-5-5   │ plan    │      - │       - │       - │     2,783 │",
		"├───────────────────┼─────────┼────────┼─────────┼─────────┼───────────┤",
		"│ TOTAL             │         │ 641.80 │  174.91 │  466.89 │    23,653 │",
		"╰───────────────────┴─────────┴────────┴─────────┴─────────┴───────────╯",
	}
	lines := strings.Split(out, "\n")
	for i, w := range want {
		if i >= len(lines) || strings.TrimRight(lines[i], " ") != w {
			t.Fatalf("line %d:\n got %q\nwant %q\nfull:\n%s", i, lines[min(i, len(lines)-1)], w, out)
		}
	}
	if strings.Contains(out, "* today") {
		t.Fatalf("no day columns, so no open-day note:\n%s", out)
	}
}

// A row that is zero in every shown column is left out.
func TestSpendDropsRowsZeroInShownColumns(t *testing.T) {
	env := spendEnv(t, spendSeries(t, "workspace,channel", projectGroups()...), nil)
	out, err := runSpendCmd(t, env, "--days", "2", "--columns", "days,total")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "tokenbadger") {
		t.Fatalf("plan-only project shown with no plan column:\n%s", out)
	}
}

func TestSpendUnpricedAndBehindAreShown(t *testing.T) {
	g := cols(group("/home/u/code/tillr", "metered"), func(c *wire.SeriesColumns) {
		c.BilledCostUSD, c.BilledUnpriced, c.Responses = []string{"10", "2.5"}, []int64{0, 3}, []int64{5, 6}
	})
	s := spendSeries(t, "workspace,channel", g)
	s.Coverage.FilesBehind, s.Coverage.BytesBehind, s.Coverage.FilesError = 12, 4096, 1
	out, err := runSpendCmd(t, spendEnv(t, s, nil), "--days", "2", "--columns", "days,total")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"2.50+", "12.50+", "+ leaves out 3 responses with no price",
		"12 files behind", "1 file could not be read", "totals are low"} {
		if !strings.Contains(out, w) {
			t.Fatalf("missing %q:\n%s", w, out)
		}
	}
}

// Two workspaces with the same base name are told apart by their full paths.
func TestSpendProjectNameCollision(t *testing.T) {
	groups := []wire.SeriesGroup{
		cols(group("/a/app", "metered"), func(c *wire.SeriesColumns) { c.BilledCostUSD = []string{"1", "0"} }),
		cols(group("/b/app", "metered"), func(c *wire.SeriesColumns) { c.BilledCostUSD = []string{"2", "0"} }),
		cols(group("", "metered"), func(c *wire.SeriesColumns) { c.BilledCostUSD = []string{"3", "0"} }),
	}
	out, err := runSpendCmd(t, spendEnv(t, spendSeries(t, "workspace,channel", groups...), nil), "--days", "2", "--columns", "total")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"│ /a/app ", "│ /b/app ", "│ (none) "} {
		if !strings.Contains(out, w) {
			t.Fatalf("missing %q:\n%s", w, out)
		}
	}
}

func TestSpendDefaultsToFourDays(t *testing.T) {
	var got url.Values
	env := spendEnv(t, spendSeries(t, "workspace,channel"), &got)
	if _, err := runSpendCmd(t, env); err != nil {
		t.Fatal(err)
	}
	if got.Get("from") != "2026-11-29T00:00:00-05:00" {
		t.Fatalf("default from = %q", got.Get("from"))
	}
}

func TestSpendTimezoneFlag(t *testing.T) {
	var got url.Values
	env := spendEnv(t, spendSeries(t, "workspace,channel"), &got)
	if _, err := runSpendCmd(t, env, "--days", "1", "--timezone", "UTC"); err != nil {
		t.Fatal(err)
	}
	if got.Get("timezone") != "UTC" || got.Get("from") != "2026-12-02T00:00:00Z" {
		t.Fatalf("query %v", got)
	}
}

func TestSpendUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--by", "harness"},
		{"--days", "0"},
		{"--days", "401"},
		{"--columns", "days,bogus"},
		{"--columns", "total,total"},
		{"--columns", ""},
		{"extra"},
		{"--color", "sometimes"},
	} {
		env := spendEnv(t, spendSeries(t, "workspace,channel"), nil)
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
}

func TestSpendColor(t *testing.T) {
	env := spendEnv(t, spendSeries(t, "workspace,channel", projectGroups()...), nil)
	plain, err := runSpendCmd(t, env, "--days", "2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("auto colored output that is not a terminal:\n%q", plain)
	}
	colored, err := runSpendCmd(t, env, "--days", "2", "--color", "always")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("--color always printed no color:\n%s", colored)
	}
	if stripANSI(colored) != plain {
		t.Fatalf("color changed the layout:\n%s\nvs\n%s", stripANSI(colored), plain)
	}
	never, _ := runSpendCmd(t, env, "--days", "2", "--color", "never")
	if never != plain {
		t.Fatalf("--color never differs from plain")
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestSpendColorProfileHonorsNoColor(t *testing.T) {
	env := func(k string) string {
		if k == "NO_COLOR" {
			return "1"
		}
		return ""
	}
	if p := spendColorProfile("auto", os.Stdout, env); p != termenv.Ascii {
		t.Fatalf("NO_COLOR gave profile %v", p)
	}
	if p := spendColorProfile("always", &bytes.Buffer{}, env); p == termenv.Ascii {
		t.Fatal("--color always gave no color")
	}
}

func TestSpendHelpExplainsUsage(t *testing.T) {
	env := spendEnv(t, spendSeries(t, "workspace,channel"), nil)
	env.openReader = func(context.Context, config.Profile) (ledgerReader, func() error, error) {
		t.Fatal("--help opened the ledger")
		return nil, nil, nil
	}
	out, err := runSpendCmd(t, env, "--help")
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("got %v, want flag.ErrHelp", err)
	}
	for _, w := range []string{"Examples:", "tokenbadger spend --by model", "Columns (--columns", "quota", "--days N", "--color auto|always|never"} {
		if !strings.Contains(out, w) {
			t.Fatalf("help missing %q:\n%s", w, out)
		}
	}
}

func TestShareBar(t *testing.T) {
	for _, c := range []struct {
		part, whole int64
		want        string
	}{{1, 1, "██████████"}, {1, 2, "█████"}, {1, 1000, "▏"}, {3, 16, "█▉"}} {
		if got := shareBar(c.part, c.whole); got != c.want {
			t.Fatalf("shareBar(%d, %d) = %q, want %q", c.part, c.whole, got, c.want)
		}
	}
}

// metered, the ledger's name for the Bedrock channel, still selects the bedrock column.
func TestSpendMeteredColumnIsBedrock(t *testing.T) {
	env := spendEnv(t, spendSeries(t, "workspace,channel", projectGroups()...), nil)
	out, err := runSpendCmd(t, env, "--days", "2", "--columns", "metered")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "│ BEDROCK │") || !strings.Contains(rowOf(t, out, "tillr"), "99.17") {
		t.Fatalf("metered alias:\n%s", out)
	}
	if _, err := runSpendCmd(t, env, "--columns", "bedrock,metered"); err == nil {
		t.Fatal("bedrock and metered together name one column twice")
	}
}

// The plan column prices Claude plan use at list rates, kept apart from billed spend; a plan response with no
// list rate marks the figure with +.
func TestSpendPlanListColumn(t *testing.T) {
	var got url.Values
	env := spendEnv(t, spendSeries(t, "workspace,channel", projectGroups()...), &got)
	out, err := runSpendCmd(t, env, "--days", "2", "--columns", "total,plan")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Get("columns"), "subscriptionPlanListUSD") || !strings.Contains(got.Get("columns"), "subscriptionPlanUnpriced") {
		t.Fatalf("query columns %q", got.Get("columns"))
	}
	if !strings.Contains(out, "PLAN LIST $") || !strings.Contains(rowOf(t, out, "tillr"), "209.55") ||
		!strings.Contains(rowOf(t, out, "tokenbadger"), "2.18+") || !strings.Contains(rowOf(t, out, "TOTAL"), "211.73+") {
		t.Fatalf("plan column:\n%s", out)
	}
	if !strings.Contains(rowOf(t, out, "TOTAL"), "1,034.28") {
		t.Fatalf("billed total must not include plan list dollars:\n%s", out)
	}
	if !strings.Contains(out, "PLAN LIST $ = Claude plan use at list rates") {
		t.Fatalf("plan column note missing:\n%s", out)
	}
	def, _ := runSpendCmd(t, env, "--days", "2")
	if !strings.Contains(def, "PLAN LIST $") {
		t.Fatalf("plan is not a default column:\n%s", def)
	}
}
