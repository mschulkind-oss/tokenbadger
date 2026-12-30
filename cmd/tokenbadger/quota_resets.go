package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// runQuotaResets reports windows that re-based before the reset instant they had
// been announcing. It is read-only over quota_telemetry.jsonl: the edge log
// keeps only the headline window's instant, so a non-headline early reset (the
// 2026-10-23 antigravity weekly pair, 14.4h and 14.9h early) never appears
// there.
func runQuotaResets(args []string, out, diag io.Writer, durableDir string) int {
	fs := flag.NewFlagSet("quota resets", flag.ContinueOnError)
	fs.SetOutput(diag)
	plan := fs.String("plan", "", "filter to plan ID")
	sinceStr := fs.String("since", "", "only report resets observed at or after this instant (RFC3339, or a duration back such as 168h)")
	limit := fs.Int("limit", 0, "maximum number of findings to show (0 = all)")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected arguments: %v\n", fs.Args())
		return 1
	}

	since, err := parseResetSince(*sinceStr, time.Now())
	if err != nil {
		fmt.Fprintf(diag, "invalid --since: %v\n", err)
		return 1
	}

	path := filepath.Join(durableDir, "quota_telemetry.jsonl")
	findings, err := quota.CheckEarlyResets(path, since)
	if err != nil {
		fmt.Fprintf(diag, "failed reading telemetry: %v\n", err)
		return 1
	}

	if *plan != "" {
		want := quota.NormalizePlanID(*plan)
		filtered := findings[:0]
		for _, f := range findings {
			if quota.NormalizePlanID(f.Plan) == want {
				filtered = append(filtered, f)
			}
		}
		findings = filtered
	}
	if *limit > 0 && len(findings) > *limit {
		findings = findings[len(findings)-*limit:]
	}

	if *jsonFlag {
		if findings == nil {
			findings = []quota.EarlyReset{}
		}
		b, err := json.MarshalIndent(findings, "", "  ")
		if err != nil {
			fmt.Fprintf(diag, "encode findings: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, string(b))
		return 0
	}

	if len(findings) == 0 {
		fmt.Fprintln(out, "No early resets recorded.")
		fmt.Fprintf(out, "Source: %s\n", path)
		return 0
	}

	fmt.Fprintln(out, "EARLY RESETS: a quota window re-based before the reset instant it had been announcing.")
	fmt.Fprintf(out, "A window counts as announced once its instant holds for %s; on-time and sliding windows are not listed.\n\n", quota.ResetAuditPinSpan)
	fmt.Fprintf(out, "%-19s | %-14s | %-28s | %-19s | %8s | %s\n",
		"TIME (UTC)", "PLAN", "WINDOW", "ANNOUNCED (UTC)", "EARLY", "PERCENT")
	fmt.Fprintln(out, "--------------------+----------------+------------------------------+---------------------+----------+-----------------")
	for _, f := range findings {
		window := f.Label
		if f.WindowMinutes > 0 {
			window = fmt.Sprintf("%s / %dm", f.Label, f.WindowMinutes)
		}
		pct := "-"
		if f.PercentKnown {
			pct = fmt.Sprintf("%.0f%% -> %.0f%%", f.FromPercent, f.ToPercent)
		}
		fmt.Fprintf(out, "%-19s | %-14s | %-28s | %-19s | %8s | %s\n",
			f.ObservedAt.UTC().Format("2006-01-02 15:04:05"),
			truncateCell(f.Plan, 14),
			truncateCell(window, 28),
			f.AnnouncedAt.UTC().Format("2006-01-02 15:04:05"),
			formatResetLead(f.EarlySecs),
			pct,
		)
	}

	idle := 0
	for _, f := range findings {
		if f.PercentKnown && f.FromPercent == 0 && f.ToPercent == 0 {
			idle++
		}
	}
	fmt.Fprintf(out, "\n%d early reset(s)", len(findings))
	if idle > 0 {
		fmt.Fprintf(out, "; %d at 0%% (the window restarted with nothing to reclaim)", idle)
	}
	fmt.Fprintf(out, "\nSource: %s\n", path)
	return 0
}

// parseResetSince accepts an RFC3339 instant or a duration measured back from
// now (168h, 30m), and returns the zero time when empty so the caller reports
// the whole log.
func parseResetSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("duration %q must be positive", s)
		}
		return now.Add(-d), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is neither RFC3339 nor a duration: %w", s, err)
	}
	return t, nil
}

// formatResetLead renders how far ahead of its own announcement a window
// restarted.
func formatResetLead(secs float64) string {
	d := time.Duration(secs * float64(time.Second))
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
}

// truncateCell clips a table cell to width runes, keeping the table aligned.
func truncateCell(s string, width int) string {
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	if width <= 1 {
		return string(r[:width])
	}
	return string(r[:width-1]) + "…"
}
