package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

func compareEnv(t *testing.T, seriesByProfile map[string]wire.Series, profileErrs map[string]error, gotQueries map[string]url.Values) ledgerEnv {
	t.Helper()
	baseDir := t.TempDir()
	return ledgerEnv{
		now: func() time.Time { return spendNow },
		loadProfile: func(spec string) (config.Profile, error) {
			if err := profileErrs[spec]; err != nil {
				return config.Profile{}, err
			}
			return config.Profile{
				Version:     1,
				Timezone:    "America/New_York",
				StateDir:    filepath.Join(baseDir, spec),
				Workspaces:  []string{},
				SourceRoots: []string{},
			}, nil
		},
		openReader: func(_ context.Context, p config.Profile) (ledgerReader, func() error, error) {
			name := filepath.Base(p.StateDir)
			s, ok := seriesByProfile[name]
			if !ok {
				return nil, nil, ledger.ErrMissing
			}
			f := newFakeLedger()
			f.series = s
			return f, func() error { return nil }, nil
		},
		parse: ledgerParsers{
			series: func(v url.Values, now time.Time) (wire.SeriesQuery, error) {
				q, err := wire.ParseSeries(v, now)
				return q, err
			},
		},
	}
}

func compareSeries(t *testing.T, groups ...wire.SeriesGroup) wire.Series {
	t.Helper()
	return spendSeries(t, "channel", groups...)
}

func TestSpendCompareMultiProfileTable(t *testing.T) {
	personal := compareSeries(t,
		cols(group(channelMetered), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"12.34", "3.00"}, []int64{10, 2}
		}),
		cols(group(channelPlan), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses, c.SubscriptionWeeklyPercent = []int64{40, 10}, []float64{4.5, 1.5}
			c.SubscriptionPlanListUSD = []string{"25.00", "5.00"}
		}),
	)
	work := compareSeries(t,
		cols(group(channelMetered), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"40.00", "10.00"}, []int64{100, 20}
		}),
		cols(group(channelCopilot), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.SubscriptionResponses = []string{"100.50", "20.25"}, []int64{500, 100}
		}),
		cols(group(channelPlan), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses, c.SubscriptionWeeklyPercent = []int64{80, 0}, []float64{8.2, 0}
			c.SubscriptionPlanListUSD, c.SubscriptionPlanUnpriced = []string{"60.00", "0"}, []int64{0, 2}
		}),
	)
	env := compareEnv(t, map[string]wire.Series{
		"personal": personal,
		"work":     work,
	}, nil, nil)

	out, err := runSpendCmd(t, env, "compare", "--profiles", "personal,work", "--days", "2", "--color", "never")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Billed spend by profile · USD · last 2 days",
		"╭──────────┬────────┬─────────┬─────────┬──────────┬─────────────┬───────────╮",
		"│ PROFILE  │ BILLED │ BEDROCK │ COPILOT │ WEEKLY % │ PLAN LIST $ │ RESPONSES │",
		"├──────────┼────────┼─────────┼─────────┼──────────┼─────────────┼───────────┤",
		"│ personal │  15.34 │   15.34 │       - │      6.0 │       30.00 │        62 │",
		"│ work     │ 170.75 │   50.00 │  120.75 │      8.2 │      60.00+ │       800 │",
		"├──────────┼────────┼─────────┼─────────┼──────────┼─────────────┼───────────┤",
		"│ TOTAL    │ 186.09 │   65.34 │  120.75 │     14.2 │      90.00+ │       862 │",
		"╰──────────┴────────┴─────────┴─────────┴──────────┴─────────────┴───────────╯",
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
	if !strings.Contains(out, wire.CoverageStatement) || !strings.Contains(out, planListNote) {
		t.Fatalf("footer missing:\n%s", out)
	}
}

func TestSpendCompareJSONSchema(t *testing.T) {
	personal := compareSeries(t,
		cols(group(channelMetered), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"12.34", "3.00"}, []int64{10, 2}
		}),
		cols(group(channelPlan), func(c *wire.SeriesColumns) {
			c.SubscriptionResponses, c.SubscriptionWeeklyPercent = []int64{40, 10}, []float64{4.5, 1.5}
			c.SubscriptionPlanListUSD = []string{"25.00", "5.00"}
		}),
	)
	work := compareSeries(t,
		cols(group(channelCopilot), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.SubscriptionResponses = []string{"100.50", "0"}, []int64{500, 0}
		}),
	)
	env := compareEnv(t, map[string]wire.Series{
		"personal": personal,
		"work":     work,
	}, nil, nil)

	out, err := runSpendCmd(t, env, "compare", "--profiles", "personal,work", "--days", "7", "--json")
	if err != nil {
		t.Fatal(err)
	}

	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	for _, key := range []string{"days", "profiles", "totals"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("top-level JSON missing key %q: %s", key, out)
		}
	}

	var rep spendCompareReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Days != 7 || len(rep.Profiles) != 2 {
		t.Fatalf("unexpected report header: %+v", rep)
	}
	p0, p1 := rep.Profiles[0], rep.Profiles[1]
	if p0.Profile != "personal" || p0.BilledUSD != 15.34 || p0.BedrockUSD != 15.34 || p0.CopilotUSD != 0 || p0.WeeklyPercent != 6.0 || p0.PlanListUSD != 30.0 || p0.Responses != 62 {
		t.Fatalf("unexpected profile[0]: %+v", p0)
	}
	if p1.Profile != "work" || p1.BilledUSD != 100.50 || p1.BedrockUSD != 0 || p1.CopilotUSD != 100.50 || p1.Responses != 500 {
		t.Fatalf("unexpected profile[1]: %+v", p1)
	}
	if rep.Totals.BilledUSD != 115.84 || rep.Totals.BedrockUSD != 15.34 || rep.Totals.CopilotUSD != 100.50 || rep.Totals.WeeklyPercent != 6.0 || rep.Totals.PlanListUSD != 30.0 || rep.Totals.Responses != 562 {
		t.Fatalf("unexpected totals: %+v", rep.Totals)
	}

	// Verify entry JSON keys explicitly.
	profilesRaw := raw["profiles"].([]any)
	entry0 := profilesRaw[0].(map[string]any)
	for _, key := range []string{"profile", "timezone", "from", "billedUSD", "bedrockUSD", "copilotUSD", "billedUnpriced", "weeklyPercent", "planListUSD", "planUnpriced", "responses", "coverage"} {
		if _, ok := entry0[key]; !ok {
			t.Fatalf("profile entry missing key %q: %v", key, entry0)
		}
	}
}

func TestSpendCompareColorModes(t *testing.T) {
	env := compareEnv(t, map[string]wire.Series{
		"a": compareSeries(t, cols(group(channelMetered), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"50.00", "0"}, []int64{10, 0}
		})),
		"b": compareSeries(t, cols(group(channelMetered), func(c *wire.SeriesColumns) {
			c.BilledCostUSD, c.Responses = []string{"5.00", "0"}, []int64{2, 0}
		})),
	}, nil, nil)

	plain, err := runSpendCmd(t, env, "compare", "--profiles", "a,b", "--days", "2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("auto on non-terminal emitted ANSI escapes:\n%q", plain)
	}

	colored, err := runSpendCmd(t, env, "compare", "--profiles", "a,b", "--days", "2", "--color", "always")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("--color always emitted no ANSI escapes:\n%q", colored)
	}

	never, err := runSpendCmd(t, env, "compare", "--profiles", "a,b", "--days", "2", "--color", "never")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(never, "\x1b[") {
		t.Fatalf("--color never emitted ANSI escapes:\n%q", never)
	}
}

func TestSpendCompareEmptyAndMissingProfiles(t *testing.T) {
	env := compareEnv(t, map[string]wire.Series{
		"empty": compareSeries(t),
	}, map[string]error{
		"broken": errors.New("profile unreadable"),
	}, nil)

	// Empty ledger in profile succeeds with "-" / zeros.
	out, err := runSpendCmd(t, env, "compare", "--profiles", "empty", "--days", "2", "--color", "never")
	if err != nil {
		t.Fatalf("empty profile failed: %v", err)
	}
	if !strings.Contains(out, "│ empty") {
		t.Fatalf("expected empty profile row:\n%s", out)
	}

	// Missing ledger for profile returns exitFailure naming the profile.
	_, err = runSpendCmd(t, env, "compare", "--profiles", "empty,missing", "--days", "2")
	var ee exitError
	if !errors.As(err, &ee) || ee.Code != exitFailure || !strings.Contains(ee.Msg, "missing") {
		t.Fatalf("missing ledger err = %v, want exitFailure naming missing", err)
	}

	// Profile load error returns exitFailure naming the profile.
	_, err = runSpendCmd(t, env, "compare", "--profiles", "broken,empty", "--days", "2")
	if !errors.As(err, &ee) || ee.Code != exitFailure || !strings.Contains(ee.Msg, "broken") {
		t.Fatalf("broken profile err = %v, want exitFailure naming broken", err)
	}

	// Usage validation errors.
	for _, args := range [][]string{
		{"compare"},
		{"compare", "--profiles", ""},
		{"compare", "--profiles", "   "},
		{"compare", "--profiles", "a,,b"},
		{"compare", "--profiles", "a,a"},
		{"compare", "--profiles", "a,b", "--days", "0"},
		{"compare", "--profiles", "a,b", "--days", "401"},
		{"compare", "--profiles", "a,b", "--color", "bogus"},
		{"compare", "--profiles", "a,b", "--timezone", "Mars/Olympus"},
		{"compare", "--profiles", "a,b", "--timeout", "-1s"},
		{"compare", "--profiles", "a,b", "extra"},
	} {
		_, err := runSpendCmd(t, env, args...)
		var ue exitError
		if !errors.As(err, &ue) || ue.Code != exitUsage {
			t.Errorf("%v: got %v, want exitUsage", args, err)
		}
	}
}

func TestSpendCompareNamedProfileResolution(t *testing.T) {
	cfgHome := t.TempDir()
	stateHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)

	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Save two named profiles and create their empty read-only-valid ledgers.
	for _, name := range []string{"personal", "work"} {
		if err := config.Save(name, config.Profile{Version: 1, Timezone: "UTC"}); err != nil {
			t.Fatal(err)
		}
		res, err := config.ResolveProfile(name)
		if err != nil {
			t.Fatal(err)
		}
		s, err := ledger.Open(context.Background(), res.DefaultDir, cat)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}

	out, err := runSpendCmd(t, defaultLedgerEnv(), "compare", "--profiles", "personal,work", "--days", "2", "--json")
	if err != nil {
		t.Fatalf("named profile compare failed: %v", err)
	}
	var rep spendCompareReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Profiles) != 2 || rep.Profiles[0].Profile != "personal" || rep.Profiles[1].Profile != "work" {
		t.Fatalf("unexpected resolved profiles: %+v", rep.Profiles)
	}

	// Missing named profile returns exitFailure naming the profile.
	_, err = runSpendCmd(t, defaultLedgerEnv(), "compare", "--profiles", "personal,nonexistent", "--days", "2")
	var ee exitError
	if !errors.As(err, &ee) || ee.Code != exitFailure || !strings.Contains(ee.Msg, "nonexistent") {
		t.Fatalf("nonexistent named profile err = %v, want exitFailure naming nonexistent", err)
	}
}

func TestSpendCompareHelp(t *testing.T) {
	env := compareEnv(t, nil, nil, nil)
	out, err := runSpendCmd(t, env, "compare", "--help")
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("got %v, want flag.ErrHelp", err)
	}
	for _, w := range []string{"--profiles", "--days", "--json", "--color"} {
		if !strings.Contains(out, w) {
			t.Fatalf("help missing %q:\n%s", w, out)
		}
	}
}
