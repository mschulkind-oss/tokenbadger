package activitycli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/mattn/go-isatty"
	"github.com/muesli/termenv"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// The columns "tokenbadger spend" can show, in the order --columns names them.
const (
	spendDays      = "days"      // one column per day: billed cost
	spendTotal     = "total"     // billed cost over the range
	spendShare     = "share"     // the row's part of the range's billed cost
	spendBedrock   = "bedrock"   // billed cost of metered responses, all priced at Bedrock list
	spendCopilot   = "copilot"   // billed cost of GitHub Copilot responses
	spendResponses = "responses" // responses on every channel
	spendQuota     = "quota"     // estimated percent of the Claude plan's weekly quota bar
	spendPlan      = "plan"      // Claude plan use at list rates: what it would have cost metered
)

var spendColumnNames = []string{spendDays, spendTotal, spendShare, spendBedrock, spendCopilot, spendResponses, spendQuota, spendPlan}

const (
	spendDefaultColumns = "days,total,share,quota,plan"
	spendDefaultDays    = 4
	channelMetered      = "metered"
	channelPlan         = "subscription"
	channelCopilot      = "subscription:github-copilot"
)

// spendCommand answers "tokenbadger spend": billed spend as a table for people, one row per project or
// model and one column per day. It reads the ledger read-only through the series query.
func spendCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runSpend(ctx, defaultLedgerEnv(), args, stdout, stderr)
}

func runSpend(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "today" {
		return runSpendToday(ctx, env, args[1:], stdout)
	}
	if len(args) > 0 && args[0] == "compare" {
		return runSpendCompare(ctx, env, args[1:], stdout)
	}
	usage := func(msg string) error {
		return exitError{exitUsage, "spend: " + msg + "; see tokenbadger spend --help"}
	}
	var (
		profilePath, by, columns, timezone string
		days                               int
		timeout                            time.Duration
	)
	var color string
	f := flag.NewFlagSet("tokenbadger spend", flag.ContinueOnError)
	f.SetOutput(io.Discard) // errors come back as exit errors; --help prints spendHelp to stdout
	f.StringVar(&by, "by", "project", "Rows: project or `model`")
	f.IntVar(&days, "days", spendDefaultDays, "Days to show, `N` from 1 to 400, ending with today")
	f.StringVar(&columns, "columns", spendDefaultColumns, "Comma-separated `list`; see Columns above")
	f.StringVar(&timezone, "timezone", "", "IANA `zone` where days start, such as UTC; default the profile's")
	f.StringVar(&color, "color", "auto", "`mode`: auto, always or never; auto colors a terminal unless NO_COLOR is set")
	f.StringVar(&profilePath, "profile", "", "Durable profile `name-or-path`")
	f.DurationVar(&timeout, "timeout", 10*time.Second, "Give up after this `duration`; 0 means never")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, spendHelp)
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
	var groupBy string
	switch by {
	case "project":
		groupBy = "workspace,channel"
	case "model":
		groupBy = "model,channel"
	default:
		return usage("by must be project or model")
	}
	if days < 1 || days > wire.MaxBuckets {
		return usage(fmt.Sprintf("days must be 1 to %d", wire.MaxBuckets))
	}
	shown, err := spendParseColumns(columns)
	if err != nil {
		return usage(err.Error())
	}
	if timeout < 0 {
		return usage("timeout must not be negative")
	}

	if profilePath == "" {
		if profilePath, err = config.DefaultPath(); err != nil {
			return exitError{exitFailure, "spend: " + err.Error()}
		}
	}
	p, err := env.loadProfile(profilePath)
	if err != nil {
		return exitError{exitFailure, "spend: " + err.Error()}
	}
	timezone, loc, err := spendZone(timezone, p)
	if err != nil {
		return usage(err.Error())
	}
	now := env.now()
	today := now.In(loc)
	from := time.Date(today.Year(), today.Month(), today.Day()-(days-1), 0, 0, 0, 0, loc)
	values := url.Values{
		"from":     {from.Format(time.RFC3339)},
		"bucket":   {"day"},
		"timezone": {timezone},
		"groupBy":  {groupBy},
		"layout":   {"columns"},
		"columns":  {"billedCostUSD,billedUnpriced,responses,subscriptionResponses,subscriptionWeeklyPercent,subscriptionPlanListUSD,subscriptionPlanUnpriced"},
	}
	q, err := env.parse.series(values, now)
	if err != nil {
		return exitError{exitUsage, "spend: " + err.Error()}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		return exitError{exitFailure, "spend: " + err.Error()}
	}
	defer closeReader()
	s, err := r.Series(ctx, q)
	if err != nil {
		return finish("spend", err)
	}
	return renderSpend(stdout, by, shown, s, loc, spendColorProfile(color, stdout, os.Getenv))
}

const spendHelp = `Usage: tokenbadger spend [flags]

Shows billed spend from the usage ledger as a table: one row per project (or
model), one column per day ending with today. It only reads the ledger.

Examples:
  tokenbadger spend                      projects, last 4 days (the default)
  tokenbadger spend today                today by project and by model at once,
                                            sized for watch; see spend today --help
  tokenbadger spend compare --profiles personal,work
                                            compare profiles side by side; see spend compare --help
  tokenbadger spend --by model           models instead of projects
  tokenbadger spend --days 1             today so far
  tokenbadger spend --days 7 --columns total,share,quota
                                            a week, totals only
  tokenbadger spend --by model --columns total,bedrock,copilot,responses
                                            where each model's spend went
  tokenbadger spend --color never > spend.txt
                                            plain text for a file or a pipe

Rows (--by):
  project   one row per workspace, named by its directory
  model     one row per model and billing channel: bedrock (AWS Bedrock),
            copilot (GitHub Copilot, priced per token) or plan (Claude plan)

Columns (--columns, comma-separated, shown in the order you give):
  days       one column per day; * marks today, which is still running
  total      billed USD over all the days shown
  share      each row's part of the total, with a bar
  bedrock    billed USD on AWS Bedrock (metered per token)
  copilot    billed USD on GitHub Copilot
  responses  model responses on every channel
  quota      Claude plan: estimated percent of the weekly quota bar used
  plan       Claude plan use priced at list rates: what it would have cost
             metered. Not billed, and not in total
  The default is days,total,share,quota,plan. A row that is zero in every column
  shown is left out.

Billed means AWS Bedrock cost plus GitHub Copilot cost, at list prices; these are
estimates, not invoices. Claude plan responses bill $0, so their use shows in
the quota column instead. On a terminal, red marks a row's amounts at half or
more of the column's largest, orange at a fifth or more.

Flags:
  --by project|model     rows (default project)
  --days N               days to show, 1 to 400, ending with today (default 4)
  --columns LIST         columns to show, comma-separated (default days,total,share,quota)
  --timezone ZONE        IANA zone where days start, such as UTC (default the profile's)
  --color auto|always|never
                         auto colors a terminal unless NO_COLOR is set (default auto)
  --profile PATH         durable profile (default the standard profile)
  --timeout DURATION     give up after this long, such as 30s; 0 means never (default 10s)
`

// spendZone names the zone days start in: the flag, else the profile's, else New York.
func spendZone(flagZone string, p config.Profile) (string, *time.Location, error) {
	zone := flagZone
	if zone == "" && p.Timezone != "Local" {
		zone = p.Timezone
	}
	if zone == "" {
		zone = config.DefaultTimezone
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return "", nil, errors.New("timezone must be an IANA time zone")
	}
	return zone, loc, nil
}

func spendParseColumns(list string) ([]string, error) {
	var out []string
	for _, c := range strings.Split(list, ",") {
		c = strings.TrimSpace(c)
		if c == "metered" { // the ledger's name for the Bedrock channel
			c = spendBedrock
		}
		if !slices.Contains(spendColumnNames, c) {
			return nil, fmt.Errorf("unknown column %q; columns are %s", c, strings.Join(spendColumnNames, ", "))
		}
		if slices.Contains(out, c) {
			return nil, fmt.Errorf("column %q named twice", c)
		}
		out = append(out, c)
	}
	return out, nil
}

// spendRow is one project or model, summed over its billing channels (a model row keeps its channel).
type spendRow struct {
	labels    []string
	billed    []int64 // pico-dollars per day
	unpriced  []int64 // responses per day left out of billed for lack of a price
	metered   int64
	copilot   int64
	responses int64
	quota     float64 // estimated weekly quota percent over every bucket
	// Per bucket, the estimated percent of the Claude plan's weekly and five-hour bars; and how many plan
	// responses add nothing to the weekly estimate because their model has no fitted weight.
	weekly, fiveHour []float64
	unweighted       int64
	// planList is the plan responses at list rates in pico-dollars, kept apart from billed; planUnpriced
	// counts those it leaves out because their model has no list rates.
	planList, planUnpriced int64
}

func (r *spendRow) total() int64 {
	var t int64
	for _, v := range r.billed {
		t += v
	}
	return t
}

func (r *spendRow) totalUnpriced() int64 {
	var t int64
	for _, v := range r.unpriced {
		t += v
	}
	return t
}

func at[T any](s []T, i int) T {
	var zero T
	if i < len(s) {
		return s[i]
	}
	return zero
}

func spendRows(by string, s wire.Series) []*spendRow {
	n := len(s.Buckets)
	rows := map[string]*spendRow{}
	var order []string
	for _, g := range s.Groups {
		if len(g.Keys) != 2 || g.Columns == nil {
			continue
		}
		key, channel := g.Keys[0], g.Keys[1]
		labels := []string{key}
		if by == "model" {
			if key == "" {
				labels[0] = "(unknown)"
			}
			labels = append(labels, channelLabel(channel))
		}
		id := strings.Join(labels, "\x00")
		r := rows[id]
		if r == nil {
			r = &spendRow{labels: labels, billed: make([]int64, n), unpriced: make([]int64, n), weekly: make([]float64, n), fiveHour: make([]float64, n)}
			rows[id] = r
			order = append(order, id)
		}
		c := g.Columns
		for i := range n {
			b := decimalPico(at(c.BilledCostUSD, i))
			r.billed[i] += b
			r.unpriced[i] += at(c.BilledUnpriced, i)
			r.responses += at(c.Responses, i) + at(c.SubscriptionResponses, i)
			r.quota += at(c.SubscriptionWeeklyPercent, i)
			r.weekly[i] += at(c.SubscriptionWeeklyPercent, i)
			r.fiveHour[i] += at(c.SubscriptionFiveHourPercent, i)
			r.unweighted += at(c.SubscriptionWeeklyUnweighted, i)
			r.planList += decimalPico(at(c.SubscriptionPlanListUSD, i))
			r.planUnpriced += at(c.SubscriptionPlanUnpriced, i)
			switch channel {
			case channelMetered:
				r.metered += b
			case channelCopilot:
				r.copilot += b
			}
		}
	}
	out := make([]*spendRow, 0, len(order))
	for _, id := range order {
		out = append(out, rows[id])
	}
	if by == "project" {
		projectLabels(out)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.total() != b.total() {
			return a.total() > b.total()
		}
		if a.quota != b.quota {
			return a.quota > b.quota
		}
		if a.responses != b.responses {
			return a.responses > b.responses
		}
		return strings.Join(a.labels, " ") < strings.Join(b.labels, " ")
	})
	return out
}

// channelLabel shortens a billing channel for the model table: the Claude plan is "plan", a per-token
// subscription provider is its name (GitHub Copilot is "copilot"), and metered is "bedrock", since every
// metered response is priced at Bedrock list.
func channelLabel(c string) string {
	switch {
	case c == channelPlan:
		return "plan"
	case c == channelCopilot:
		return "copilot"
	case c == channelMetered:
		return "bedrock"
	case strings.HasPrefix(c, channelPlan+":"):
		return strings.TrimPrefix(c, channelPlan+":")
	}
	return c
}

// projectLabels names a workspace by its directory's base name, or by its full path when another workspace
// has the same base name. A workspace with no label is "(none)".
func projectLabels(rows []*spendRow) {
	short := func(k string) string {
		if k == "" {
			return "(none)"
		}
		if filepath.IsAbs(k) {
			return filepath.Base(k)
		}
		return k
	}
	count := map[string]int{}
	for _, r := range rows {
		count[short(r.labels[0])]++
	}
	for _, r := range rows {
		if s := short(r.labels[0]); count[s] == 1 || r.labels[0] == "" {
			r.labels[0] = s
		}
	}
}

func shown(r *spendRow, cols []string) bool {
	for _, c := range cols {
		switch c {
		case spendDays, spendTotal, spendShare:
			if r.total() != 0 || r.totalUnpriced() != 0 {
				return true
			}
		case spendBedrock:
			if r.metered != 0 {
				return true
			}
		case spendCopilot:
			if r.copilot != 0 {
				return true
			}
		case spendResponses:
			if r.responses != 0 {
				return true
			}
		case spendQuota:
			if r.quota != 0 {
				return true
			}
		case spendPlan:
			if r.planList != 0 || r.planUnpriced != 0 {
				return true
			}
		}
	}
	return false
}

// spendStyles colors the table. With the Ascii profile (no terminal, NO_COLOR, --color never) every style
// renders as plain text, so the table's layout never depends on color.
type spendStyles struct {
	title, header, border, total, dim, note, bar lipgloss.Style
	hot, warm                                    lipgloss.Style
	channel                                      map[string]lipgloss.Style
}

func newSpendStyles(r *lipgloss.Renderer) spendStyles {
	s := func() lipgloss.Style { return r.NewStyle() }
	return spendStyles{
		title:  s().Bold(true),
		header: s().Bold(true).Foreground(lipgloss.Color("39")),
		border: s().Foreground(lipgloss.Color("240")),
		total:  s().Bold(true),
		dim:    s().Foreground(lipgloss.Color("242")),
		note:   s().Foreground(lipgloss.Color("245")),
		bar:    s().Foreground(lipgloss.Color("39")),
		hot:    s().Foreground(lipgloss.Color("203")).Bold(true),
		warm:   s().Foreground(lipgloss.Color("214")),
		channel: map[string]lipgloss.Style{
			"plan":    s().Foreground(lipgloss.Color("78")),
			"copilot": s().Foreground(lipgloss.Color("170")),
			"bedrock": s().Foreground(lipgloss.Color("214")),
		},
	}
}

// spendColorProfile picks the color profile: auto colors only a terminal, and NO_COLOR or TERM=dumb turn it off.
func spendColorProfile(mode string, w io.Writer, getenv func(string) string) termenv.Profile {
	switch mode {
	case "always":
		return termenv.ANSI256
	case "never":
		return termenv.Ascii
	}
	f, ok := w.(*os.File)
	if !ok || !isatty.IsTerminal(f.Fd()) || getenv("NO_COLOR") != "" || getenv("TERM") == "dumb" {
		return termenv.Ascii
	}
	return termenv.NewOutput(f).EnvColorProfile()
}

// spendCell is one table cell. heat names the group whose largest amount sets the cell's color, or is empty;
// display, when set, is printed instead of text (already styled, as a share bar is).
type spendCell struct {
	text, heat, display string
	amount              int64
	zero                bool
}

// drawTable renders a bordered table whose last row is the TOTAL row, ruled off from the rest. The first labels
// columns and the left columns are left-aligned, the rest right-aligned; channelCol, when not -1, is colored by
// billing channel.
func drawTable(rend *lipgloss.Renderer, st spendStyles, header []string, grid [][]spendCell, labels int, left map[int]bool, channelCol int) []string {
	peak := map[string]int64{}
	for _, r := range grid[:len(grid)-1] {
		for _, c := range r {
			if c.heat != "" {
				peak[c.heat] = max(peak[c.heat], c.amount)
			}
		}
	}
	data := make([][]string, len(grid))
	for i, r := range grid {
		for _, c := range r {
			if c.display != "" {
				data[i] = append(data[i], c.display)
			} else {
				data[i] = append(data[i], c.text)
			}
		}
	}
	t := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(st.border).
		Headers(header...).
		Rows(data...).
		StyleFunc(func(row, col int) lipgloss.Style {
			base := rend.NewStyle().Padding(0, 1)
			if col >= labels && !left[col] {
				base = base.Align(lipgloss.Right)
			}
			if row == table.HeaderRow {
				return base.Inherit(st.header)
			}
			if row == len(grid)-1 {
				return base.Inherit(st.total)
			}
			c := grid[row][col]
			switch {
			case c.zero:
				return base.Inherit(st.dim)
			case col == channelCol:
				if cs, ok := st.channel[c.text]; ok {
					return base.Inherit(cs)
				}
			case c.heat != "" && peak[c.heat] > 0 && len(grid) > 2:
				switch {
				case c.amount*2 >= peak[c.heat]:
					return base.Inherit(st.hot)
				case c.amount*5 >= peak[c.heat]:
					return base.Inherit(st.warm)
				}
			}
			return base
		})
	out := strings.Split(t.Render(), "\n")
	// Rule off the TOTAL row with the same line that sits under the header.
	if len(out) >= 5 {
		out = slices.Insert(out, len(out)-2, out[2])
	}
	return out
}

// coverageWarning says how the ledger's coverage makes totals low, or is empty when nothing is behind or unreadable.
func coverageWarning(c wire.Coverage) string {
	if c.FilesBehind == 0 && c.FilesError == 0 {
		return ""
	}
	var parts []string
	if c.FilesBehind > 0 {
		parts = append(parts, fmt.Sprintf("%s %s behind (%s bytes unread)", count(c.FilesBehind), plural(c.FilesBehind, "file", "files"), count(c.BytesBehind)))
	}
	if c.FilesError > 0 {
		parts = append(parts, fmt.Sprintf("%s %s could not be read", count(c.FilesError), plural(c.FilesError, "file", "files")))
	}
	return "coverage: " + strings.Join(parts, ", ") + "; totals are low by an unknown amount"
}

func renderSpend(w io.Writer, by string, cols []string, s wire.Series, loc *time.Location, profile termenv.Profile) error {
	all := spendRows(by, s)
	var rows []*spendRow
	for _, r := range all {
		if shown(r, cols) {
			rows = append(rows, r)
		}
	}
	n := len(s.Buckets)
	sum := &spendRow{billed: make([]int64, n), unpriced: make([]int64, n)}
	for _, r := range rows {
		for i := range n {
			sum.billed[i] += r.billed[i]
			sum.unpriced[i] += r.unpriced[i]
		}
		sum.metered += r.metered
		sum.copilot += r.copilot
		sum.responses += r.responses
		sum.quota += r.quota
		sum.planList += r.planList
		sum.planUnpriced += r.planUnpriced
	}
	labelHeads := []string{"PROJECT"}
	if by == "model" {
		labelHeads = []string{"MODEL", "CHANNEL"}
	}
	sum.labels = make([]string, len(labelHeads))
	sum.labels[0] = "TOTAL"

	header := slices.Clone(labelHeads)
	open := false
	for _, c := range cols {
		switch c {
		case spendDays:
			for _, b := range s.Buckets {
				h := time.Time(b.Start).In(loc).Format("Mon 01/02")
				if b.State == "open" {
					h += "*"
					open = true
				}
				header = append(header, h)
			}
		case spendTotal:
			header = append(header, "TOTAL")
		case spendShare:
			header = append(header, "SHARE")
		case spendBedrock:
			header = append(header, "BEDROCK")
		case spendCopilot:
			header = append(header, "COPILOT")
		case spendResponses:
			header = append(header, "RESPONSES")
		case spendQuota:
			header = append(header, "WEEKLY %")
		case spendPlan:
			header = append(header, "PLAN LIST $")
		}
	}
	line := func(r *spendRow, isTotal bool) []spendCell {
		var cells []spendCell
		for _, l := range r.labels {
			cells = append(cells, spendCell{text: l})
		}
		heat := func(g string) string {
			if isTotal {
				return ""
			}
			return g
		}
		cash := func(pico, unpriced int64, g string) spendCell {
			return spendCell{text: money(pico, unpriced), heat: heat(g), amount: pico, zero: pico == 0 && unpriced == 0}
		}
		for _, c := range cols {
			switch c {
			case spendDays:
				for i := range n {
					cells = append(cells, cash(r.billed[i], r.unpriced[i], "day"))
				}
			case spendTotal:
				cells = append(cells, cash(r.total(), r.totalUnpriced(), "total"))
			case spendShare:
				cells = append(cells, spendCell{text: share(r.total(), sum.total()), zero: r.total() == 0})
			case spendBedrock:
				cells = append(cells, cash(r.metered, 0, "bedrock"))
			case spendCopilot:
				cells = append(cells, cash(r.copilot, 0, "copilot"))
			case spendResponses:
				cells = append(cells, spendCell{text: count(r.responses), zero: r.responses == 0})
			case spendQuota:
				cells = append(cells, spendCell{text: percent(r.quota), zero: r.quota == 0})
			case spendPlan:
				cells = append(cells, cash(r.planList, r.planUnpriced, "plan"))
			}
		}
		return cells
	}
	var grid [][]spendCell
	for _, r := range rows {
		grid = append(grid, line(r, false))
	}
	grid = append(grid, line(sum, true))

	rend := lipgloss.NewRenderer(w)
	rend.SetColorProfile(profile)
	st := newSpendStyles(rend)
	left := map[int]bool{}
	for i, h := range header {
		if h == "SHARE" {
			left[i] = true
			// A ten-cell bar after each share makes the split readable at a glance.
			for j, r := range grid[:len(grid)-1] {
				if !r[i].zero && sum.total() != 0 {
					grid[j][i].display = fmt.Sprintf("%-4s %s", r[i].text, st.bar.Render(shareBar(rows[j].total(), sum.total())))
				}
			}
		}
	}
	channelCol := -1
	if by == "model" {
		channelCol = 1
	}
	out := drawTable(rend, st, header, grid, len(labelHeads), left, channelCol)

	title := st.title.Render("Billed spend by "+by) + st.note.Render(" · USD · "+s.Timezone)
	if _, err := fmt.Fprintf(w, "%s\n%s\n", title, strings.Join(out, "\n")); err != nil {
		return err
	}
	var notes []string
	if open && slices.Contains(cols, spendDays) {
		notes = append(notes, fmt.Sprintf("* today so far, to %s %s", time.Time(s.GeneratedAt).In(loc).Format("15:04"), s.Timezone))
	}
	if u := sum.totalUnpriced(); u > 0 {
		notes = append(notes, fmt.Sprintf("+ leaves out %s responses with no price; the figure is at least this much", count(u)))
	}
	warn := coverageWarning(s.Coverage)
	notes = append(notes, "billed = Bedrock + GitHub Copilot cost at list prices (estimates, not invoices); Claude plan responses bill $0")
	if slices.Contains(cols, spendQuota) {
		notes = append(notes, "WEEKLY % = estimated share of the Claude plan's weekly quota bar")
	}
	if slices.Contains(cols, spendPlan) {
		notes = append(notes, planListNote)
		if sum.planUnpriced > 0 {
			notes = append(notes, planUnpricedNote(sum.planUnpriced))
		}
	}
	statement := s.Coverage.Statement
	if statement == "" {
		statement = wire.CoverageStatement
	}
	notes = append(notes, statement)
	var b strings.Builder
	if warn != "" {
		b.WriteString(st.hot.Render(warn) + "\n")
	}
	for _, n := range notes {
		b.WriteString(st.note.Render(n) + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// planListNote explains the plan list-price figure wherever it is shown.
const planListNote = "PLAN LIST $ = Claude plan use at list rates, what it would have cost metered; the plan bills $0, so it is not in billed or TOTAL"

func planUnpricedNote(n int64) string {
	return fmt.Sprintf("+ on a plan list figure: %s plan %s no list rate and add nothing to it", count(n), plural(n, "response has", "responses have"))
}

// shareBar draws part/whole as a bar ten cells wide, in eighths of a cell; any nonzero part shows at least an eighth.
func shareBar(part, whole int64) string {
	eighths := max(int((new(big.Int).Div(new(big.Int).Add(new(big.Int).Mul(big.NewInt(part), big.NewInt(80)), big.NewInt(whole/2)), big.NewInt(whole))).Int64()), 1)
	bar := strings.Repeat("█", eighths/8)
	if r := eighths % 8; r > 0 {
		bar += string([]rune("▏▎▍▌▋▊▉")[r-1])
	}
	return bar
}

// money prints pico-dollars as dollars and cents rounded half up, with thousands separators; "-" for zero, and
// a trailing "+" when responses with no price are left out.
func money(pico, unpriced int64) string {
	if pico == 0 && unpriced == 0 {
		return "-"
	}
	cents := new(big.Int).Div(new(big.Int).Add(big.NewInt(pico), big.NewInt(5_000_000_000)), big.NewInt(10_000_000_000))
	c := cents.Int64()
	s := group3(c/100) + fmt.Sprintf(".%02d", c%100)
	if unpriced > 0 {
		s += "+"
	}
	return s
}

func count(v int64) string {
	if v == 0 {
		return "-"
	}
	return group3(v)
}

func group3(v int64) string {
	s := strconv.FormatInt(v, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func share(part, whole int64) string {
	if part == 0 || whole == 0 {
		return "-"
	}
	p := float64(part) * 100 / float64(whole)
	if p < 0.5 {
		return "<1%"
	}
	return fmt.Sprintf("%.0f%%", p)
}

func percent(v float64) string {
	if v == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f", v)
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
