// Architecture and invariants: docs/reference/run-summary-cli.md
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

var validRunSummaryAgents = map[string]bool{
	"all":             true,
	"pi":              true,
	"claude":          true,
	"claude-projects": true,
	"codex":           true,
	"copilot":         true,
	"gemini":          true,
	"agy":             true,
}

func printRunSummaryHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger run-summary [--home DIR]... [--no-default-homes] [--agent all|pi|claude|claude-projects|codex|copilot|gemini|agy] [--ppi-shape run|none] [--ppi-shape-file PATH] [--ppi-anchor MODEL] [--card-version VER] [--since RFC3339] [--as-of RFC3339] [--format json|text] [--help]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Hermetic, one-shot offline summary of tokens, cache health, unpooled TTFT,")
	fmt.Fprintln(w, "and user-derived PPI pricing over local agent stores.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  --home DIR               agent home root (repeatable; disables default homes)")
	fmt.Fprintln(w, "  --no-default-homes       skip default host homes")
	fmt.Fprintln(w, "  --agent AGENT            all|pi|claude|claude-projects|codex|copilot|gemini|agy (default all)")
	fmt.Fprintln(w, "  --ppi-shape MODE         run|none (default run)")
	fmt.Fprintln(w, "  --ppi-shape-file PATH    JSON WorkloadShape file (incompatible with --ppi-shape none)")
	fmt.Fprintln(w, "  --ppi-anchor MODEL       catalog anchor model for PPI (default unit 1:5:0.05:1.25)")
	fmt.Fprintln(w, "  --card-version VER       metered rate-card version override")
	fmt.Fprintln(w, "  --since RFC3339          inclusive UTC RFC3339 lower bound")
	fmt.Fprintln(w, "  --as-of RFC3339          inclusive UTC RFC3339 upper bound (default now UTC)")
	fmt.Fprintln(w, "  --format json|text       output format (default json)")
	fmt.Fprintln(w, "  --help                   show this help")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Exit codes:")
	fmt.Fprintln(w, "  0  >= 1 additive observation collected")
	fmt.Fprintln(w, "  1  0 additive observations collected (valid payload emitted to stdout)")
	fmt.Fprintln(w, "  2  invalid flags, unreadable files, or runtime error (diagnostic on stderr)")
}

func runRunSummary(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("run-summary", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home root (repeatable; disables defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default host homes")
	agent := fs.String("agent", "all", "agent filter")
	ppiShape := fs.String("ppi-shape", "run", "PPI workload shape mode: run|none")
	ppiShapeFile := fs.String("ppi-shape-file", "", "path to JSON WorkloadShape file")
	ppiAnchor := fs.String("ppi-anchor", "", "catalog anchor model for PPI")
	cardVersion := fs.String("card-version", "", "pinned metered rate-card version")
	sinceStr := fs.String("since", "", "inclusive UTC RFC3339 lower bound")
	asOfStr := fs.String("as-of", "", "inclusive UTC RFC3339 upper bound")
	format := fs.String("format", "json", "output format: json|text")
	help := fs.Bool("help", false, "show help")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printRunSummaryHelp(out)
			return 0
		}
		fmt.Fprintf(diag, "run-summary: %v\n", err)
		printRunSummaryHelp(diag)
		return 2
	}
	if *help {
		printRunSummaryHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "run-summary: unexpected argument %q\n", fs.Arg(0))
		printRunSummaryHelp(diag)
		return 2
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "run-summary: invalid --format %q: want json|text\n", *format)
		return 2
	}
	if !validRunSummaryAgents[*agent] {
		fmt.Fprintf(diag, "run-summary: invalid --agent %q\n", *agent)
		return 2
	}
	if *ppiShape != "run" && *ppiShape != "none" {
		fmt.Fprintf(diag, "run-summary: invalid --ppi-shape %q: want run|none\n", *ppiShape)
		return 2
	}
	if *ppiShape == "none" && strings.TrimSpace(*ppiShapeFile) != "" {
		fmt.Fprintln(diag, "run-summary: --ppi-shape none cannot be combined with --ppi-shape-file")
		return 2
	}

	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "run-summary: invalid time window: %v\n", err)
		return 2
	}
	now := time.Now().UTC()
	asOf := end
	if asOf.IsZero() {
		asOf = now
	}

	shapeMode := *ppiShape
	var extShape *pricing.WorkloadShape
	if strings.TrimSpace(*ppiShapeFile) != "" {
		loaded, err := loadPPIShapeFile(*ppiShapeFile)
		if err != nil {
			fmt.Fprintf(diag, "run-summary: %v\n", err)
			return 2
		}
		shapeMode = "shape_file"
		extShape = &loaded
	}

	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		fmt.Fprintf(diag, "run-summary: load pricing catalog: %v\n", err)
		return 2
	}

	anchor := pricing.UnitPPIAnchor()
	if trimmedAnchor := strings.TrimSpace(*ppiAnchor); trimmedAnchor != "" {
		resolved, err := cat.ResolveAnchor(trimmedAnchor, &asOf)
		if err != nil {
			fmt.Fprintf(diag, "run-summary: %v\n", err)
			return 2
		}
		anchor = resolved
	}

	var cardPtr *pricing.Card
	var cardVerPtr *string
	if *cardVersion != "" {
		card, err := pricing.ResolveCard(*cardVersion)
		if err != nil {
			fmt.Fprintf(diag, "run-summary: %v\n", err)
			return 2
		}
		cardPtr = &card
		cv := *cardVersion
		cardVerPtr = &cv
	}

	defaults := includeDefaultHomes(roots, *noDefaults)
	scanHomes := sourceHomes(roots, *noDefaults, "")
	scopeHomes := make([]string, 0, len(scanHomes))
	for _, h := range scanHomes {
		scopeHomes = append(scopeHomes, h.Path)
	}

	scanAgent := *agent
	switch scanAgent {
	case "all":
		scanAgent = ""
	case "agy":
		scanAgent = "gemini"
	}

	// Hermetic scan: NoDefaults=true (defaults already resolved above) and CacheDir="" (no disk writes).
	res := local.Scan(local.Options{
		Homes:      scanHomes,
		NoDefaults: true,
		Since:      start,
		Agent:      scanAgent,
		CacheDir:   "",
	})

	summary, err := derive.BuildRunSummary(res, derive.RunSummaryOptions{
		Homes:        scopeHomes,
		Defaults:     defaults,
		Agent:        *agent,
		Since:        start,
		AsOf:         asOf,
		GeneratedAt:  now,
		PPIShapeMode: shapeMode,
		PPIShape:     extShape,
		PPIAnchor:    anchor,
		Catalog:      cat,
		Card:         cardPtr,
		CardVersion:  cardVerPtr,
	})
	if err != nil {
		fmt.Fprintf(diag, "run-summary: %v\n", err)
		return 2
	}

	if *format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(summary); err != nil {
			fmt.Fprintf(diag, "run-summary: encode json: %v\n", err)
			return 2
		}
	} else {
		renderRunSummaryText(out, summary)
	}

	if summary.Observations == 0 {
		return 1
	}
	return 0
}

func loadPPIShapeFile(path string) (pricing.WorkloadShape, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("read --ppi-shape-file %q: %w", path, err)
	}
	var shape pricing.WorkloadShape
	if err := json.Unmarshal(raw, &shape); err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("parse --ppi-shape-file %q: %w", path, err)
	}
	if err := shape.Validate(); err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("invalid --ppi-shape-file %q: %w", path, err)
	}
	return shape, nil
}

func renderRunSummaryText(w io.Writer, s derive.RunSummary) {
	fmt.Fprintf(w, "Observations: %d\n", s.Observations)
	fmt.Fprintf(w, "Scope:        agent=%s defaults=%v homes=%d ppi_shape=%s ppi_anchor=%s\n",
		s.Scope.Agent, s.Scope.Defaults, len(s.Scope.Homes), s.Scope.PPIShapeSource, s.Scope.PPIAnchor)
	fmt.Fprintf(w, "Tokens:       input=%s cache_read=%s cache_write=%s output=%s reasoning=%s total=%s\n",
		fmtOptInt64(s.Tokens.Input),
		fmtOptInt64(s.Tokens.CacheRead),
		fmtOptInt64(s.Tokens.CacheWrite),
		fmtOptInt64(s.Tokens.Output),
		fmtOptInt64(s.Tokens.Reasoning),
		fmtOptInt64(s.Tokens.Total),
	)
	fmt.Fprintf(w, "Cache:        hit_pct=%s cold_drops=%s eligible_pairs_under_5m=%s\n",
		fmtOptFloat(s.Cache.CacheHitPct, "%.2f%%"),
		fmtOptInt64(s.Cache.ColdDrops),
		fmtOptInt64(s.Cache.EligiblePairsUnder5m),
	)
	fmt.Fprintf(w, "Activity:     turns=%s tool_calls=%s wall_ms=%s ttft_grain=%s ttft_p50_ms=%s ttft_p90_ms=%s\n",
		fmtOptInt64(s.Activity.Turns),
		fmtOptInt64(s.Activity.ToolCalls),
		fmtOptInt64(s.Activity.WallMS),
		fmtOptString(s.Activity.TTFTGrain),
		fmtOptFloat(s.Activity.TTFTMSP50, "%.1f"),
		fmtOptFloat(s.Activity.TTFTMSP90, "%.1f"),
	)
	fmt.Fprintf(w, "Pricing:      actual_usd=%s shadow_usd=%s blended_usd=%s ppi_cost_usd=%s ppi_usd_per_mtok=%s ppi_index=%s\n",
		fmtOptFloat(s.Pricing.ActualUSD, "%.4f"),
		fmtOptFloat(s.Pricing.ShadowUSD, "%.4f"),
		fmtOptFloat(s.Pricing.BlendedUSD, "%.4f"),
		fmtOptFloat(s.Pricing.PPICostUSD, "%.4f"),
		fmtOptFloat(s.Pricing.PPIEffectiveUSDPerMTok, "%.4f"),
		fmtOptFloat(s.Pricing.PPIIndex, "%.3f"),
	)
	if len(s.ByModel) > 0 {
		fmt.Fprintln(w, "")
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "MODEL\tPROVIDER\tAGENT\tOBS\tTOTAL_TOK\tCACHE_PCT\tACTUAL_USD\tPPI_INDEX")
		for _, m := range s.ByModel {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n",
				m.Model,
				m.Provider,
				m.Agent,
				m.Observations,
				fmtOptInt64(m.Tokens.Total),
				fmtOptFloat(m.CacheHitPct, "%.2f%%"),
				fmtOptFloat(m.ActualUSD, "%.4f"),
				fmtOptFloat(m.PPIIndex, "%.3f"),
			)
		}
		_ = tw.Flush()
	}
}

func fmtOptInt64(v *int64) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprintf("%d", *v)
}

func fmtOptFloat(v *float64, layout string) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprintf(layout, *v)
}

func fmtOptString(v *string) string {
	if v == nil {
		return "null"
	}
	return *v
}
