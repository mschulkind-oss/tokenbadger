package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

// outputWriter retains the first write error, including a short write, so the
// human helpers share JSON output's failure semantics without losing diagnostics.
type outputWriter struct {
	io.Writer
	err error
}

func (w *outputWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

func renderHuman(w io.Writer, value any, details bool) error {
	output := &outputWriter{Writer: w}
	w = output
	switch v := value.(type) {
	case scanEnvelope:
		fmt.Fprintf(w, "History scan: %d files scanned; %d lines / %d bytes imported\n", v.FilesScanned, v.LinesRead, v.BytesRead)
		renderWarnings(w, v.Warnings, details)
	case reportEnvelope:
		r := v.Report
		fmt.Fprintf(w, "Bedrock observed usage | %s | %s | %s | catalog %s\n", r.GeneratedAt, r.Timezone, r.PricingMode, r.CatalogRevision)
		fmt.Fprintln(w, "Window           Events  Zero  Excluded  Priced  Unpriced  Tokens in/out/read/write             Known USD       Total USD")
		windows := []struct {
			name string
			row  spend.Window
		}{{"Today", r.Today}, {"Last hour", r.LastHour}}
		for _, day := range r.Daily {
			windows = append(windows, struct {
				name string
				row  spend.Window
			}{day.Date, day})
		}
		windows = append(windows, struct {
			name string
			row  spend.Window
		}{"Month to date", r.MonthToDate})
		if r.DateRange != nil {
			windows = append([]struct {
				name string
				row  spend.Window
			}{{fmt.Sprintf("Range %s..%s", v.FromDate, v.ToDate), *r.DateRange}}, windows...)
		}
		for _, item := range windows {
			printSummary(w, item.name, item.row.Summary)
		}
		printEvidence(w, windows)
		selected := r.Today
		if r.DateRange != nil {
			selected = *r.DateRange
			fmt.Fprintf(w, "\nInclusive date range: %s through %s (local %s)\n", v.FromDate, v.ToDate, r.Timezone)
		}
		for _, group := range []struct {
			title string
			rows  map[string]spend.Summary
		}{{"By project", selected.ByProject}, {"By agent", selected.ByAgent}, {"By model", selected.ByModel}} {
			fmt.Fprintf(w, "\n%s:\n", group.title)
			if len(group.rows) == 0 {
				fmt.Fprintln(w, "  (no observed usage)")
				continue
			}
			keys := make([]string, 0, len(group.rows))
			for key := range group.rows {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				row := group.rows[key]
				total := fmt.Sprintf("unknown/partial (known %s)", row.KnownCostUSD)
				if row.CostUSD != nil {
					total = *row.CostUSD
				}
				fmt.Fprintf(w, "  %s: %d events; %d zero-usage; %d excluded; %d priced; %d unpriced; in/out/read/write %d/%d/%d/%d; USD %s\n", key, row.Events, row.ZeroUsageEvents, row.ExcludedEvents, row.PricedEvents, row.UnpricedEvents, row.Tokens["input"], row.Tokens["output"], row.Tokens["cache_read"], row.Tokens["cache_write"], total)
				if len(row.UnpricedReasons) > 0 {
					reasons := make([]string, 0, len(row.UnpricedReasons))
					for reason := range row.UnpricedReasons {
						reasons = append(reasons, reason)
					}
					sort.Strings(reasons)
					fmt.Fprintln(w, "    unpriced/coverage: "+strings.Join(reasons, ", "))
				}
			}
		}
		renderWarnings(w, r.CoverageWarnings, details)
		if r.UndatedEvents > 0 {
			fmt.Fprintf(w, "\nUndated usage outside calendar windows: %d\n", r.UndatedEvents)
		}
		fmt.Fprintln(w, "\nObserved local usage and known subtotals are estimates, not invoice coverage or validated AWS spend; unknown totals are not zero.")
	default:
		return fmt.Errorf("unsupported human output %T", value)
	}
	return output.err
}

func printSummary(w io.Writer, label string, row spend.Summary) {
	total := "unknown/partial"
	if row.CostUSD != nil {
		total = *row.CostUSD
	}
	fmt.Fprintf(w, "%-16s %6d  %4d  %8d  %6d  %8d  %34d/%d/%d/%d  %13s  %s\n", label, row.Events, row.ZeroUsageEvents, row.ExcludedEvents, row.PricedEvents, row.UnpricedEvents, row.Tokens["input"], row.Tokens["output"], row.Tokens["cache_read"], row.Tokens["cache_write"], row.KnownCostUSD, total)
}

func printEvidence(w io.Writer, windows []struct {
	name string
	row  spend.Window
}) {
	evidence := map[string]bool{}
	for _, item := range windows {
		for _, note := range item.row.Notes {
			if note != "standard-context-band" {
				evidence[note] = true
			}
		}
	}
	if len(evidence) == 0 {
		return
	}
	keys := make([]string, 0, len(evidence))
	for key := range evidence {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fmt.Fprintln(w, "\nPricing evidence (JSON retains per-window notes):")
	for _, note := range keys {
		fmt.Fprintf(w, "  %s: %s\n", note, noteDescription(note))
	}
}

func noteDescription(note string) string {
	switch note {
	case "effective-start-unverified-list-estimate":
		return "dated public list estimate; effective start is not independently verified"
	case "sonnet-cutover-UTC-date-assumption":
		return "October 7 UTC price-change boundary assumed; exact cutover timezone is unverified"
	case "rate-confidence-medium", "route-rate-confidence-medium":
		return "some rate evidence has medium confidence"
	case "no-Claude-long-premium-found-medium-confidence":
		return "no separate long-context premium was found; interpretation has medium confidence"
	case "not-historical-spend-current-rate-reprice":
		return "older usage is repriced at current rates, not historical rates"
	case "long-context-entire-request":
		return "long-context rates apply to the entire request"
	default:
		return "explicit metadata assumption or usage/history qualification; JSON retains exact scope"
	}
}

func renderWarnings(w io.Writer, warnings []spend.Diagnostic, details bool) {
	if len(warnings) == 0 {
		return
	}
	counts := map[string]int{}
	for _, warning := range warnings {
		counts[warning.Code]++
	}
	codes := make([]string, 0, len(counts))
	for code := range counts {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	fmt.Fprintf(w, "\nCoverage warnings: %d total across %d codes\n", len(warnings), len(codes))
	for _, code := range codes {
		fmt.Fprintf(w, "  %s: %d\n", code, counts[code])
	}
	limit := 3
	if details {
		limit = len(warnings)
	}
	shown := warnings
	if len(shown) > limit {
		shown = shown[:limit]
	}
	if len(shown) > 0 {
		if details {
			fmt.Fprintln(w, "Warning details:")
		} else {
			fmt.Fprintln(w, "Examples (use --details for all warning evidence):")
		}
		for _, warning := range shown {
			data, err := json.Marshal(warning)
			if err == nil {
				fmt.Fprintf(w, "  %s\n", data)
			}
		}
	}
}
