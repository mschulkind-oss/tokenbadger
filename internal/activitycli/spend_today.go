package activitycli

import (
	"bytes"
	"cmp"
	"context"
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
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/muesli/termenv"
)

const spendTodayDefaultTop = 12
const spendTodayDefaultInterval = 30 * time.Second

const spendTodayHelp = `Usage: tokenbadger spend today [flags]

Shows today so far on one screen, read from the usage ledger in 15-minute
buckets. It only reads; it never changes anything.

  summary line      billed USD (Bedrock + Copilot), the last hour, the Claude
                    plan's estimated weekly %, responses
  By project        each project's billed USD and plan use, ranked by the
                    larger of its share of billed USD and of plan use
  Billed by model   Bedrock and GitHub Copilot models, by billing channel
  Claude plan       the bar readings the provider last reported (five-hour
                    and weekly, with reset times), then each plan model's
                    estimated use of those bars

Examples:
  tokenbadger spend today
  tokenbadger spend today --top 5        five rows per table, the rest folded
  tokenbadger spend today --watch        flicker-free in-place refresh (30s)
  tokenbadger spend today --watch --interval 10s
  tokenbadger spend today --demo         deterministic synthetic data (no ledger read)

Columns:
  TODAY / LAST HOUR  billed USD since midnight / in the last four 15-minute
                     buckets, the current one included
  SHARE              each row's part of the table's total, with a bar
  WEEKLY %           Claude plan: estimated percent of the weekly bar used
  5-HOUR % LAST 5H   Claude plan: estimated percent of the five-hour bar used
                     in the last five hours
  PLAN LIST $, LIST $  Claude plan use priced at list rates: what it would
                     have cost metered. The plan bills $0, so it is in no
                     billed figure
  RESPONSES          model responses on every channel
  BY HOUR            one mark per hour since midnight, scaled to the row's
                     busiest hour: billed USD, or weekly % (green) for plan
                     use; · is an hour with nothing

Billed means AWS Bedrock cost plus GitHub Copilot cost, at list prices; these
are estimates, not invoices. Claude plan responses bill $0. Plan percents are
estimates from weights fitted to past bar readings; the readings themselves
are what the provider reported. The two tables come from two reads; if the
collector commits in between, both are read again so they agree.

Flags:
  --top N                rows per table before the rest fold into one (default 12)
  --watch                refresh in place with zero flicker until Ctrl-C
  --interval DURATION    refresh interval for --watch (default 30s, minimum 1s)
  --demo                 render deterministic synthetic data without reading the ledger
  --include-wire         also show unmatched eBPF wire calls (never double-counted with transcripts)
  --timezone ZONE        IANA zone where today starts (default the profile's)
  --color auto|always|never
                         auto colors a terminal unless NO_COLOR is set (default auto)
  --profile PATH         durable profile (default the standard profile)
  --timeout DURATION     give up after this long; 0 means never (default 10s)
`

// runSpendToday answers "tokenbadger spend today": today so far by project and by model, with optional
// flicker-free in-place refresh (--watch).
func runSpendToday(ctx context.Context, env ledgerEnv, args []string, stdout io.Writer) error {
	usage := func(msg string) error {
		return exitError{exitUsage, "spend today: " + msg + "; see tokenbadger spend today --help"}
	}
	var (
		profilePath, timezone, color string
		top                          int
		timeout, interval            time.Duration
		watch, demo, includeWire     bool
	)
	f := flag.NewFlagSet("tokenbadger spend today", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.IntVar(&top, "top", spendTodayDefaultTop, "")
	f.BoolVar(&watch, "watch", false, "")
	f.BoolVar(&demo, "demo", false, "")
	f.BoolVar(&includeWire, "include-wire", false, "")
	f.DurationVar(&interval, "interval", spendTodayDefaultInterval, "")
	f.StringVar(&timezone, "timezone", "", "")
	f.StringVar(&color, "color", "auto", "")
	f.StringVar(&profilePath, "profile", "", "")
	f.DurationVar(&timeout, "timeout", 10*time.Second, "")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, spendTodayHelp)
			return err
		}
		return usage(err.Error())
	}
	if f.NArg() != 0 {
		return usage("unexpected argument " + strconv.Quote(f.Arg(0)))
	}
	if top < 1 {
		return usage("top must be at least 1")
	}
	if watch && interval < time.Second {
		return usage("interval must be at least 1s")
	}
	if color != "auto" && color != "always" && color != "never" {
		return usage("color must be auto, always or never")
	}
	if timeout < 0 {
		return usage("timeout must not be negative")
	}
	var (
		p   config.Profile
		err error
	)
	if !demo {
		if profilePath == "" {
			if profilePath, err = config.DefaultPath(); err != nil {
				return exitError{exitFailure, "spend today: " + err.Error()}
			}
		}
		p, err = env.loadProfile(profilePath)
		if err != nil {
			return exitError{exitFailure, "spend today: " + err.Error()}
		}
	}
	zone, loc, err := spendZone(timezone, p)
	if err != nil {
		return usage(err.Error())
	}
	profile := spendColorProfile(color, stdout, os.Getenv)
	render := func(dst io.Writer) error {
		if demo {
			return renderSpendToday(dst, spendTodayDemoAnswer(env.now(), zone, loc), loc, top, profile)
		}
		return readAndRenderSpendToday(ctx, env, p, zone, loc, top, timeout, includeWire, profile, dst)
	}
	if !watch {
		return render(stdout)
	}
	return watchSpendTodayFunc(ctx, interval, render, stdout)
}

type unloggedWireSummaryReader interface {
	UnloggedWireSummary(ctx context.Context, sinceMS, untilMS int64) (ledger.UnloggedWireReport, error)
}

func readAndRenderSpendToday(ctx context.Context, env ledgerEnv, p config.Profile, zone string, loc *time.Location, top int, timeout time.Duration, includeWire bool, profile termenv.Profile, dst io.Writer) error {
	now := env.now()
	local := now.In(loc)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	groupings := []string{"workspace,channel", "model,channel"}
	queries := make([]wire.SeriesQuery, len(groupings))
	for i, groupBy := range groupings {
		values := url.Values{
			"from":     {midnight.Format(time.RFC3339)},
			"bucket":   {"15min"},
			"timezone": {zone},
			"groupBy":  {groupBy},
			"layout":   {"columns"},
			"columns":  {"billedCostUSD,billedUnpriced,responses,subscriptionResponses,subscriptionWeeklyPercent,subscriptionWeeklyUnweighted,subscriptionFiveHourPercent,subscriptionPlanListUSD,subscriptionPlanUnpriced"},
		}
		var err error
		if queries[i], err = env.parse.series(values, now); err != nil {
			return exitError{exitUsage, "spend today: " + err.Error()}
		}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		return exitError{exitFailure, "spend today: " + err.Error()}
	}
	defer closeReader()
	// The two reads are separate queries; when the collector commits between them they disagree, so read again
	// (up to three times) until both answers come from one ledger generation.
	answers := make([]wire.Series, len(queries))
	settled := false
	for attempt := 0; attempt < 3 && !settled; attempt++ {
		for i, q := range queries {
			if answers[i], err = r.Series(ctx, q); err != nil {
				return finish("spend today", err)
			}
		}
		settled = answers[0].Generation == answers[1].Generation
	}
	var readings quota.Snapshot
	if env.quota != nil {
		readings = env.quota(p, now)
	}
	var unloggedWire *ledger.UnloggedWireReport
	if includeWire {
		if wr, ok := r.(unloggedWireSummaryReader); ok {
			if rep, err := wr.UnloggedWireSummary(ctx, midnight.UnixMilli(), 0); err == nil {
				unloggedWire = &rep
			}
		}
	}
	return renderSpendToday(dst, todayAnswer{answers[0], answers[1], readings, settled, unloggedWire}, loc, top, profile)
}

func watchSpendTodayFunc(ctx context.Context, interval time.Duration, render func(io.Writer) error, stdout io.Writer) error {
	// Enter alternate screen buffer and hide cursor; always restore on exit.
	if _, err := io.WriteString(stdout, "\x1b[?1049h\x1b[?25l"); err != nil {
		return err
	}
	defer func() {
		_, _ = io.WriteString(stdout, "\x1b[?25h\x1b[?1049l")
	}()

	draw := func() error {
		var raw bytes.Buffer
		if err := render(&raw); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			fmt.Fprintf(&raw, "%v\n", err)
		}
		var frame bytes.Buffer
		frame.WriteString("\x1b[H")
		for _, line := range strings.Split(strings.TrimSuffix(raw.String(), "\n"), "\n") {
			frame.WriteString(line)
			frame.WriteString("\x1b[K\n")
		}
		fmt.Fprintf(&frame, "\nrefreshing every %s · Ctrl-C to quit\x1b[K\n\x1b[J", interval)
		_, err := stdout.Write(frame.Bytes())
		return err
	}

	if err := draw(); err != nil {
		return err
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := draw(); err != nil {
				return err
			}
		}
	}
}

// todayAnswer is what spend today shows: the two series, the retained quota readings, and whether both
// series came from one ledger generation.
type todayAnswer struct {
	projects, models wire.Series
	readings         quota.Snapshot
	settled          bool
	unloggedWire     *ledger.UnloggedWireReport
}

// todayRow is a spendRow with today's figures worked out: the last hour, the last five hours of the five-hour
// bar, and the hour-by-hour shape of billed spend and of weekly plan use.
type todayRow struct {
	*spendRow
	lastHour       int64
	lastHourWeekly float64
	lastFiveHours  float64 // estimated percent of the five-hour bar used in the last twenty buckets
	hourly         []int64
	hourlyWeekly   []float64
}

func todayRows(by string, s wire.Series, loc *time.Location) []todayRow {
	n := len(s.Buckets)
	hours := 0
	hourOf := make([]int, n)
	for i, b := range s.Buckets {
		hourOf[i] = time.Time(b.Start).In(loc).Hour()
		hours = max(hours, hourOf[i]+1)
	}
	var out []todayRow
	for _, r := range spendRows(by, s) {
		t := todayRow{spendRow: r, hourly: make([]int64, hours), hourlyWeekly: make([]float64, hours)}
		for i := range n {
			t.hourly[hourOf[i]] += r.billed[i]
			t.hourlyWeekly[hourOf[i]] += r.weekly[i]
			if i >= n-4 {
				t.lastHour += r.billed[i]
				t.lastHourWeekly += r.weekly[i]
			}
			if i >= n-20 {
				t.lastFiveHours += r.fiveHour[i]
			}
		}
		out = append(out, t)
	}
	return out
}

func (r todayRow) billedAny() bool { return r.total() != 0 || r.totalUnpriced() != 0 }

// addTo adds r's figures into sum.
func (r todayRow) addTo(sum *todayRow) {
	for i := range r.billed {
		sum.billed[i] += r.billed[i]
		sum.unpriced[i] += r.unpriced[i]
	}
	for i := range r.hourly {
		sum.hourly[i] += r.hourly[i]
		sum.hourlyWeekly[i] += r.hourlyWeekly[i]
	}
	sum.lastHour += r.lastHour
	sum.lastHourWeekly += r.lastHourWeekly
	sum.lastFiveHours += r.lastFiveHours
	sum.metered += r.metered
	sum.copilot += r.copilot
	sum.responses += r.responses
	sum.quota += r.quota
	sum.unweighted += r.unweighted
	sum.planList += r.planList
	sum.planUnpriced += r.planUnpriced
}

func newTodayRow(labels []string, buckets, hours int) todayRow {
	return todayRow{spendRow: &spendRow{labels: labels, billed: make([]int64, buckets), unpriced: make([]int64, buckets)},
		hourly: make([]int64, hours), hourlyWeekly: make([]float64, hours)}
}

// sparkline draws one mark per hour, scaled to the busiest hour; · is an hour with nothing.
func sparkline(hourly []float64) string {
	marks := []rune("▁▂▃▄▅▆▇█")
	var peak float64
	for _, v := range hourly {
		peak = max(peak, v)
	}
	var b strings.Builder
	for _, v := range hourly {
		if v <= 0 {
			b.WriteRune('·')
			continue
		}
		b.WriteRune(marks[int(v*7/peak+0.5)])
	}
	return b.String()
}

func floats(v []int64) []float64 {
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = float64(x)
	}
	return out
}

// todayKind is one of the three tables spend today draws.
type todayKind int

const (
	todayProjects todayKind = iota // every project with billed spend or plan use
	todayBilled                    // models with billed spend, by billing channel
	todayPlan                      // models on the Claude plan
)

// todayTable renders one table: rows past top fold into one "N more" row, and TOTAL counts every row.
func todayTable(rend *lipgloss.Renderer, st spendStyles, kind todayKind, s wire.Series, loc *time.Location, top int) []string {
	by := "project"
	if kind != todayProjects {
		by = "model"
	}
	var rows []todayRow
	for _, r := range todayRows(by, s, loc) {
		switch kind {
		case todayProjects:
			if r.billedAny() || r.quota != 0 {
				rows = append(rows, r)
			}
		case todayBilled:
			if r.billedAny() {
				rows = append(rows, r)
			}
		case todayPlan:
			if r.labels[1] == "plan" && (r.quota != 0 || r.responses != 0) {
				r.labels = r.labels[:1]
				rows = append(rows, r)
			}
		}
	}
	labelHeads := map[todayKind][]string{todayProjects: {"PROJECT"}, todayBilled: {"MODEL", "CHANNEL"}, todayPlan: {"MODEL"}}[kind]
	hours := 0
	if len(s.Buckets) > 0 {
		hours = time.Time(s.Buckets[len(s.Buckets)-1].Start).In(loc).Hour() + 1
	}
	blank := func(first string) []string {
		l := make([]string, len(labelHeads))
		l[0] = first
		return l
	}
	sum := newTodayRow(blank("TOTAL"), len(s.Buckets), hours)
	for _, r := range rows {
		r.addTo(&sum)
	}
	if kind == todayProjects {
		// A project ranks by the larger of its share of billed spend and its share of plan use, so a project
		// that works on the plan, which bills nothing, is not folded away.
		score := func(r todayRow) float64 {
			var a, b float64
			if sum.total() > 0 {
				a = float64(r.total()) / float64(sum.total())
			}
			if sum.quota > 0 {
				b = r.quota / sum.quota
			}
			return max(a, b)
		}
		slices.SortStableFunc(rows, func(x, y todayRow) int { return cmp.Compare(score(y), score(x)) })
	}
	if len(rows) > top {
		rest := newTodayRow(blank(fmt.Sprintf("%d more", len(rows)-top)), len(s.Buckets), hours)
		for _, r := range rows[top:] {
			r.addTo(&rest)
		}
		rows = append(rows[:top:top], rest)
	}
	var header []string
	switch kind {
	case todayProjects:
		header = []string{"PROJECT", "TODAY", "LAST HOUR", "SHARE", "WEEKLY %", "PLAN LIST $", "RESPONSES", "BY HOUR"}
	case todayBilled:
		header = []string{"MODEL", "CHANNEL", "TODAY", "LAST HOUR", "SHARE", "RESPONSES", "BY HOUR"}
	case todayPlan:
		header = []string{"MODEL", "WEEKLY %", "LAST HOUR", "5-HOUR % LAST 5H", "LIST $", "SHARE", "RESPONSES", "BY HOUR"}
	}
	line := func(r todayRow, isTotal bool) []spendCell {
		heat := func(g string) string {
			if isTotal {
				return ""
			}
			return g
		}
		var cells []spendCell
		for _, l := range r.labels {
			cells = append(cells, spendCell{text: l})
		}
		bar := func(text string, part, whole int64) spendCell {
			c := spendCell{text: text, zero: part == 0}
			if !isTotal && part > 0 && whole > 0 {
				c.display = fmt.Sprintf("%-4s %s", text, st.bar.Render(shareBar(part, whole)))
			}
			return c
		}
		micro := func(v float64) int64 { return int64(v*1e6 + 0.5) } // plan percents as integers for share
		spark := func(v []float64, style lipgloss.Style) spendCell {
			c := spendCell{text: sparkline(v)}
			if !isTotal {
				c.display = style.Render(c.text)
			}
			return c
		}
		plan := st.channel["plan"]
		total, unpriced := r.total(), r.totalUnpriced()
		switch kind {
		case todayPlan:
			weekly := spendCell{text: percent(r.quota), heat: heat("weekly"), amount: int64(r.quota * 1e6), zero: r.quota == 0}
			if r.unweighted > 0 {
				weekly.text += "+"
			}
			return append(cells,
				weekly,
				spendCell{text: percent(r.lastHourWeekly), heat: heat("hourWeekly"), amount: int64(r.lastHourWeekly * 1e6), zero: r.lastHourWeekly == 0},
				spendCell{text: percent(r.lastFiveHours), heat: heat("five"), amount: int64(r.lastFiveHours * 1e6), zero: r.lastFiveHours == 0},
				spendCell{text: money(r.planList, r.planUnpriced), heat: heat("list"), amount: r.planList, zero: r.planList == 0 && r.planUnpriced == 0},
				bar(share(micro(r.quota), micro(sum.quota)), micro(r.quota), micro(sum.quota)),
				spendCell{text: count(r.responses), zero: r.responses == 0},
				spark(r.hourlyWeekly, plan))
		}
		cells = append(cells,
			spendCell{text: money(total, unpriced), heat: heat("today"), amount: total, zero: total == 0 && unpriced == 0},
			spendCell{text: money(r.lastHour, 0), heat: heat("hour"), amount: r.lastHour, zero: r.lastHour == 0},
			bar(share(total, sum.total()), total, sum.total()))
		if kind == todayProjects {
			cells = append(cells, spendCell{text: percent(r.quota), zero: r.quota == 0},
				spendCell{text: money(r.planList, r.planUnpriced), heat: heat("list"), amount: r.planList, zero: r.planList == 0 && r.planUnpriced == 0})
		}
		cells = append(cells, spendCell{text: count(r.responses), zero: r.responses == 0})
		// A project that only used the plan draws its weekly plan use instead, in the plan's color.
		if total == 0 && r.quota > 0 {
			return append(cells, spark(r.hourlyWeekly, plan))
		}
		return append(cells, spark(floats(r.hourly), st.bar))
	}
	var grid [][]spendCell
	for _, r := range rows {
		grid = append(grid, line(r, false))
	}
	grid = append(grid, line(sum, true))
	channelCol := -1
	if kind == todayBilled {
		channelCol = 1
	}
	left := map[int]bool{}
	for i, h := range header {
		if h == "SHARE" || h == "BY HOUR" {
			left[i] = true
		}
	}
	return drawTable(rend, st, header, grid, len(labelHeads), left, channelCol)
}

// quotaLines says what the provider last reported for each Claude account with a reading: its five-hour and
// weekly bars and when they reset.
func quotaLines(s quota.Snapshot, loc *time.Location, now time.Time) []string {
	when := func(t time.Time) string {
		t = t.In(loc)
		if y, m, d := t.Date(); y == now.In(loc).Year() && m == now.In(loc).Month() && d == now.In(loc).Day() {
			return t.Format("15:04")
		}
		return t.Format("Mon 01/02 15:04")
	}
	var out []string
	seen := map[string]bool{}
	for _, a := range s.Accounts {
		o := a.Current
		if a.Provider != "claude" || o == nil {
			continue
		}
		// Several credentials can read one account: the same bars, resets a minute or so apart. Show it once.
		var key []string
		for _, w := range o.Windows {
			if w.UtilizationPercent != nil {
				k := fmt.Sprintf("%s=%.0f", w.ID, *w.UtilizationPercent)
				if w.ResetsAt != nil {
					k += "@" + w.ResetsAt.Add(150*time.Second).Truncate(5*time.Minute).Format(time.RFC3339)
				}
				key = append(key, k)
			}
		}
		if id := strings.Join(key, ","); seen[id] {
			continue
		} else {
			seen[id] = true
		}
		parts := []string{"observed " + when(o.ObservedAt)}
		for _, w := range o.Windows {
			name := map[string]string{"five_hour": "five-hour bar", "seven_day": "weekly bar"}[w.ID]
			if name == "" || w.UtilizationPercent == nil {
				continue
			}
			p := fmt.Sprintf("%s %.0f%%", name, *w.UtilizationPercent)
			if w.ResetsAt != nil {
				p += ", resets " + when(*w.ResetsAt)
			}
			parts = append(parts, p)
		}
		label := o.AccountLabel
		if label == "" || label == "Retained account" {
			label = a.AccountLabel
		}
		if label != "" && label != "Retained account" {
			parts = append(parts, label)
		}
		out = append(out, strings.Join(parts, " · "))
	}
	return out
}

func renderSpendToday(w io.Writer, a todayAnswer, loc *time.Location, top int, profile termenv.Profile) error {
	rend := lipgloss.NewRenderer(w)
	rend.SetColorProfile(profile)
	st := newSpendStyles(rend)

	// The summary counts every project row, before any table filters or folds.
	all := todayRows("project", a.projects, loc)
	sum := newTodayRow([]string{"TOTAL"}, len(a.projects.Buckets), 0)
	for _, r := range all {
		r.hourly, r.hourlyWeekly = nil, nil
		r.addTo(&sum)
	}
	asOf := time.Time(a.projects.GeneratedAt).In(loc)
	title := st.title.Render("Today") + st.note.Render(" · "+asOf.Format("Mon 01/02")+" · to "+asOf.Format("15:04")+" "+a.projects.Timezone)
	fig := func(label, value string, s lipgloss.Style) string { return label + " " + s.Render(value) }
	summary := strings.Join([]string{
		fig("billed", money(sum.total(), sum.totalUnpriced()), st.hot) + " USD",
		fig("bedrock", money(sum.metered, 0), st.channel["bedrock"]),
		fig("copilot", money(sum.copilot, 0), st.channel["copilot"]),
		fig("last hour", money(sum.lastHour, 0), st.total),
		fig("plan", percent(sum.quota), st.channel["plan"]) + " weekly % (" + money(sum.planList, sum.planUnpriced) + " at list)",
		st.total.Render(count(sum.responses)) + " responses",
	}, st.note.Render(" · "))
	section := func(name, detail string) string { return "\n" + st.title.Render(name) + st.note.Render(" · "+detail) }

	var b strings.Builder
	b.WriteString(title + "\n" + summary + "\n")
	b.WriteString(section("By project", "billed USD, and the Claude plan's estimated weekly %") + "\n")
	b.WriteString(strings.Join(todayTable(rend, st, todayProjects, a.projects, loc, top), "\n") + "\n")
	b.WriteString(section("Billed by model", "Bedrock and GitHub Copilot, USD") + "\n")
	b.WriteString(strings.Join(todayTable(rend, st, todayBilled, a.models, loc, top), "\n") + "\n")
	b.WriteString(section("Claude plan", "bills $0; estimated % of its quota bars") + "\n")
	readings := quotaLines(a.readings, loc, asOf)
	if len(readings) == 0 {
		readings = []string{"no quota reading recorded"}
	}
	for _, l := range readings {
		b.WriteString(st.channel["plan"].Render(l) + "\n")
	}
	b.WriteString(strings.Join(todayTable(rend, st, todayPlan, a.models, loc, top), "\n") + "\n")

	if a.unloggedWire != nil {
		b.WriteString(section("Unlogged (wire)", "eBPF wire_events not matched to any local transcript; never double-counted above") + "\n")
		if a.unloggedWire.Requests == 0 {
			b.WriteString(st.note.Render("  no unmatched wire calls today") + "\n")
		} else {
			b.WriteString(fmt.Sprintf("  %s unlogged calls · est. %s USD",
				st.total.Render(count(a.unloggedWire.Requests)),
				st.hot.Render(fmt.Sprintf("$%.4f", a.unloggedWire.TotalCostUSD)),
			))
			if a.unloggedWire.Unpriced > 0 {
				b.WriteString(st.note.Render(fmt.Sprintf(" (+%s unpriced)", count(a.unloggedWire.Unpriced))))
			}
			b.WriteString("\n")
			limit := len(a.unloggedWire.Rows)
			if top > 0 && limit > top {
				limit = top
			}
			for _, row := range a.unloggedWire.Rows[:limit] {
				agent := row.Agent
				if agent == "" {
					agent = "unknown"
				}
				b.WriteString(fmt.Sprintf("  %-16s %-26s %-10s %4d calls  $%.4f\n",
					row.Provider, row.Model, agent, row.Requests, row.CostUSD))
			}
		}
	}

	if warn := coverageWarning(a.projects.Coverage); warn != "" {
		b.WriteString(st.hot.Render(warn) + "\n")
	}
	if !a.settled {
		b.WriteString(st.hot.Render("the tables were read at different ledger generations (the collector kept committing); they may disagree slightly") + "\n")
	}
	if u := sum.totalUnpriced(); u > 0 {
		b.WriteString(st.note.Render(fmt.Sprintf("+ leaves out %s responses with no price; the figure is at least this much", count(u))) + "\n")
	}
	if sum.planUnpriced > 0 {
		b.WriteString(st.note.Render(planUnpricedNote(sum.planUnpriced)) + "\n")
	}
	if sum.unweighted > 0 {
		b.WriteString(st.note.Render(fmt.Sprintf("+ on a plan figure: %s responses have no fitted quota weight and add nothing to it", count(sum.unweighted))) + "\n")
	}
	statement := a.projects.Coverage.Statement
	if statement == "" {
		statement = wire.CoverageStatement
	}
	for _, n := range []string{
		"billed = Bedrock + GitHub Copilot cost at list prices (estimates, not invoices) · LAST HOUR = last four 15-minute buckets",
		"BY HOUR = one mark per hour since midnight: billed USD, or weekly % (green) for plan use",
		"plan % are estimates from fitted weights; the observed bar readings are what the provider reported",
		strings.Replace(planListNote, "PLAN LIST $", "PLAN LIST $ and LIST $", 1),
		statement,
	} {
		b.WriteString(st.note.Render(n) + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
