package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const spendCompareHelp = `Usage: tokenbadger spend compare --profiles p1,p2,... [flags]

Compares billed spend and Claude plan usage side by side across named profiles
(or explicit profile paths). Each profile's ledger is opened read-only.

Examples:
  tokenbadger spend compare --profiles personal,work
  tokenbadger spend compare --profiles personal,work --days 7
  tokenbadger spend compare --profiles personal,work --json
  tokenbadger spend compare --profiles personal,work --color never

Columns:
  PROFILE      profile name or path
  BILLED       billed USD (Bedrock + GitHub Copilot) over the day window
  BEDROCK      billed USD on AWS Bedrock (metered per token)
  COPILOT      billed USD on GitHub Copilot
  WEEKLY %     Claude plan: estimated percent of the weekly quota bar used
  PLAN LIST $  Claude plan use priced at list rates: what it would have cost
               metered. Not billed, and not in BILLED or TOTAL
  RESPONSES    model responses on every channel

Flags:
  --profiles LIST        comma-separated profile names or paths (required)
  --days N               days to include, 1 to 400, ending with today (default 4)
  --json                 output JSON instead of a table
  --timezone ZONE        IANA zone where days start (default each profile's)
  --color auto|always|never
                         auto colors a terminal unless NO_COLOR is set (default auto)
  --timeout DURATION     give up after this long, such as 30s; 0 means never (default 10s)
`

type spendCompareRow struct {
	profile        string
	timezone       string
	from           string
	billedPico     int64
	bedrockPico    int64
	copilotPico    int64
	billedUnpriced int64
	weeklyPercent  float64
	planListPico   int64
	planUnpriced   int64
	responses      int64
	coverage       wire.Coverage
}

type spendCompareReport struct {
	Days     int                 `json:"days"`
	Profiles []spendCompareEntry `json:"profiles"`
	Totals   spendCompareSummary `json:"totals"`
}

type spendCompareEntry struct {
	Profile        string        `json:"profile"`
	Timezone       string        `json:"timezone"`
	From           string        `json:"from"`
	BilledUSD      float64       `json:"billedUSD"`
	BedrockUSD     float64       `json:"bedrockUSD"`
	CopilotUSD     float64       `json:"copilotUSD"`
	BilledUnpriced int64         `json:"billedUnpriced"`
	WeeklyPercent  float64       `json:"weeklyPercent"`
	PlanListUSD    float64       `json:"planListUSD"`
	PlanUnpriced   int64         `json:"planUnpriced"`
	Responses      int64         `json:"responses"`
	Coverage       wire.Coverage `json:"coverage"`
}

type spendCompareSummary struct {
	BilledUSD      float64 `json:"billedUSD"`
	BedrockUSD     float64 `json:"bedrockUSD"`
	CopilotUSD     float64 `json:"copilotUSD"`
	BilledUnpriced int64   `json:"billedUnpriced"`
	WeeklyPercent  float64 `json:"weeklyPercent"`
	PlanListUSD    float64 `json:"planListUSD"`
	PlanUnpriced   int64   `json:"planUnpriced"`
	Responses      int64   `json:"responses"`
}

func runSpendCompare(ctx context.Context, env ledgerEnv, args []string, stdout io.Writer) error {
	usage := func(msg string) error {
		return exitError{exitUsage, "spend compare: " + msg + "; see tokenbadger spend compare --help"}
	}
	var (
		profilesRaw, timezone, color string
		days                         int
		jsonOut                      bool
		timeout                      time.Duration
	)
	f := flag.NewFlagSet("tokenbadger spend compare", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&profilesRaw, "profiles", "", "Comma-separated profile names or paths")
	f.IntVar(&days, "days", spendDefaultDays, "Days to include, `N` from 1 to 400, ending with today")
	f.BoolVar(&jsonOut, "json", false, "Output JSON instead of a table")
	f.StringVar(&timezone, "timezone", "", "IANA `zone` where days start, such as UTC; default each profile's")
	f.StringVar(&color, "color", "auto", "`mode`: auto, always or never; auto colors a terminal unless NO_COLOR is set")
	f.DurationVar(&timeout, "timeout", 10*time.Second, "Give up after this `duration`; 0 means never")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, spendCompareHelp)
			return err
		}
		return usage(err.Error())
	}
	if color != "auto" && color != "always" && color != "never" {
		return usage("color must be auto, always or never")
	}
	if f.NArg() != 0 {
		return usage("unexpected argument " + strconv.Quote(f.Arg(0)))
	}
	if days < 1 || days > wire.MaxBuckets {
		return usage(fmt.Sprintf("days must be 1 to %d", wire.MaxBuckets))
	}
	if timeout < 0 {
		return usage("timeout must not be negative")
	}
	specs, err := spendCompareParseProfiles(profilesRaw)
	if err != nil {
		return usage(err.Error())
	}
	if timezone != "" {
		if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" {
			return usage("timezone must be an IANA time zone")
		}
	}

	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	rows := make([]spendCompareRow, 0, len(specs))
	for _, spec := range specs {
		row, err := readProfileSpend(ctx, env, spec, days, timezone)
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}

	if jsonOut {
		return json.NewEncoder(stdout).Encode(buildSpendCompareReport(days, rows))
	}
	return renderSpendCompare(stdout, days, rows, spendColorProfile(color, stdout, os.Getenv))
}

func spendCompareParseProfiles(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("profiles is required")
	}
	parts := strings.Split(raw, ",")
	specs := make([]string, 0, len(parts))
	for _, part := range parts {
		spec := strings.TrimSpace(part)
		if spec == "" {
			return nil, errors.New("profile name must not be empty")
		}
		if slices.Contains(specs, spec) {
			return nil, fmt.Errorf("profile %q named twice", spec)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

func readProfileSpend(ctx context.Context, env ledgerEnv, spec string, days int, flagTimezone string) (spendCompareRow, error) {
	p, err := env.loadProfile(spec)
	if err != nil {
		return spendCompareRow{}, exitError{exitFailure, fmt.Sprintf("spend compare: profile %q: %s", spec, err)}
	}
	zone, loc, err := spendZone(flagTimezone, p)
	if err != nil {
		return spendCompareRow{}, exitError{exitUsage, fmt.Sprintf("spend compare: profile %q: %s", spec, err)}
	}
	now := env.now()
	today := now.In(loc)
	from := time.Date(today.Year(), today.Month(), today.Day()-(days-1), 0, 0, 0, 0, loc)
	fromStr := from.Format(time.RFC3339)
	values := url.Values{
		"from":     {fromStr},
		"bucket":   {"day"},
		"timezone": {zone},
		"groupBy":  {"channel"},
		"layout":   {"columns"},
		"columns":  {"billedCostUSD,billedUnpriced,responses,subscriptionResponses,subscriptionWeeklyPercent,subscriptionPlanListUSD,subscriptionPlanUnpriced"},
	}
	q, err := env.parse.series(values, now)
	if err != nil {
		return spendCompareRow{}, exitError{exitUsage, fmt.Sprintf("spend compare: profile %q: %s", spec, err)}
	}
	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		return spendCompareRow{}, exitError{exitFailure, fmt.Sprintf("spend compare: profile %q: %s", spec, err)}
	}
	defer closeReader()
	s, err := r.Series(ctx, q)
	if err != nil {
		return spendCompareRow{}, finish(fmt.Sprintf("spend compare (%s)", spec), err)
	}
	row := spendCompareRow{
		profile:  spec,
		timezone: zone,
		from:     fromStr,
		coverage: s.Coverage,
	}
	n := len(s.Buckets)
	for _, g := range s.Groups {
		if len(g.Keys) != 1 || g.Columns == nil {
			continue
		}
		channel := g.Keys[0]
		c := g.Columns
		for i := range n {
			b := decimalPico(at(c.BilledCostUSD, i))
			row.billedPico += b
			row.billedUnpriced += at(c.BilledUnpriced, i)
			row.responses += at(c.Responses, i) + at(c.SubscriptionResponses, i)
			row.weeklyPercent += at(c.SubscriptionWeeklyPercent, i)
			row.planListPico += decimalPico(at(c.SubscriptionPlanListUSD, i))
			row.planUnpriced += at(c.SubscriptionPlanUnpriced, i)
			switch channel {
			case channelMetered:
				row.bedrockPico += b
			case channelCopilot:
				row.copilotPico += b
			}
		}
	}
	return row, nil
}

func picoToUSD(pico int64) float64 {
	return float64(pico) / 1e12
}

func buildSpendCompareReport(days int, rows []spendCompareRow) spendCompareReport {
	entries := make([]spendCompareEntry, 0, len(rows))
	var sum spendCompareRow
	for _, r := range rows {
		entries = append(entries, spendCompareEntry{
			Profile:        r.profile,
			Timezone:       r.timezone,
			From:           r.from,
			BilledUSD:      picoToUSD(r.billedPico),
			BedrockUSD:     picoToUSD(r.bedrockPico),
			CopilotUSD:     picoToUSD(r.copilotPico),
			BilledUnpriced: r.billedUnpriced,
			WeeklyPercent:  r.weeklyPercent,
			PlanListUSD:    picoToUSD(r.planListPico),
			PlanUnpriced:   r.planUnpriced,
			Responses:      r.responses,
			Coverage:       r.coverage,
		})
		sum.billedPico += r.billedPico
		sum.bedrockPico += r.bedrockPico
		sum.copilotPico += r.copilotPico
		sum.billedUnpriced += r.billedUnpriced
		sum.weeklyPercent += r.weeklyPercent
		sum.planListPico += r.planListPico
		sum.planUnpriced += r.planUnpriced
		sum.responses += r.responses
	}
	return spendCompareReport{
		Days:     days,
		Profiles: entries,
		Totals: spendCompareSummary{
			BilledUSD:      picoToUSD(sum.billedPico),
			BedrockUSD:     picoToUSD(sum.bedrockPico),
			CopilotUSD:     picoToUSD(sum.copilotPico),
			BilledUnpriced: sum.billedUnpriced,
			WeeklyPercent:  sum.weeklyPercent,
			PlanListUSD:    picoToUSD(sum.planListPico),
			PlanUnpriced:   sum.planUnpriced,
			Responses:      sum.responses,
		},
	}
}

func renderSpendCompare(w io.Writer, days int, rows []spendCompareRow, profile termenv.Profile) error {
	var sum spendCompareRow
	sum.profile = "TOTAL"
	for _, r := range rows {
		sum.billedPico += r.billedPico
		sum.bedrockPico += r.bedrockPico
		sum.copilotPico += r.copilotPico
		sum.billedUnpriced += r.billedUnpriced
		sum.weeklyPercent += r.weeklyPercent
		sum.planListPico += r.planListPico
		sum.planUnpriced += r.planUnpriced
		sum.responses += r.responses
	}

	header := []string{"PROFILE", "BILLED", "BEDROCK", "COPILOT", "WEEKLY %", "PLAN LIST $", "RESPONSES"}
	line := func(r spendCompareRow, isTotal bool) []spendCell {
		heat := func(g string) string {
			if isTotal {
				return ""
			}
			return g
		}
		cash := func(pico, unpriced int64, g string) spendCell {
			return spendCell{text: money(pico, unpriced), heat: heat(g), amount: pico, zero: pico == 0 && unpriced == 0}
		}
		return []spendCell{
			{text: r.profile},
			cash(r.billedPico, r.billedUnpriced, "billed"),
			cash(r.bedrockPico, 0, "bedrock"),
			cash(r.copilotPico, 0, "copilot"),
			{text: percent(r.weeklyPercent), zero: r.weeklyPercent == 0},
			cash(r.planListPico, r.planUnpriced, "plan"),
			{text: count(r.responses), zero: r.responses == 0},
		}
	}

	grid := make([][]spendCell, 0, len(rows)+1)
	for _, r := range rows {
		grid = append(grid, line(r, false))
	}
	grid = append(grid, line(sum, true))

	rend := lipgloss.NewRenderer(w)
	rend.SetColorProfile(profile)
	st := newSpendStyles(rend)
	out := drawTable(rend, st, header, grid, 1, nil, -1)

	title := st.title.Render("Billed spend by profile") + st.note.Render(fmt.Sprintf(" · USD · last %d %s", days, plural(int64(days), "day", "days")))
	if _, err := fmt.Fprintf(w, "%s\n%s\n", title, strings.Join(out, "\n")); err != nil {
		return err
	}

	var b strings.Builder
	for _, r := range rows {
		if warn := coverageWarning(r.coverage); warn != "" {
			b.WriteString(st.hot.Render(fmt.Sprintf("profile %q: %s", r.profile, warn)) + "\n")
		}
	}
	var notes []string
	if sum.billedUnpriced > 0 {
		notes = append(notes, fmt.Sprintf("+ leaves out %s responses with no price; the figure is at least this much", count(sum.billedUnpriced)))
	}
	notes = append(notes,
		"billed = Bedrock + GitHub Copilot cost at list prices (estimates, not invoices); Claude plan responses bill $0",
		"WEEKLY % = estimated share of the Claude plan's weekly quota bar",
		planListNote,
	)
	if sum.planUnpriced > 0 {
		notes = append(notes, planUnpricedNote(sum.planUnpriced))
	}
	notes = append(notes, wire.CoverageStatement)
	for _, n := range notes {
		b.WriteString(st.note.Render(n) + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
