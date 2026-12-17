// `tokenbadger brief`: the windowed brief as an agent-readable view. It
// emits the same envelope as GET /api/v1/brief, from the same derive.Brief
// call, so the CLI and the UI cannot disagree.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// briefScan is the evidence-scan seam, the same shape projectsScan has.
var briefScan = local.Scan

// briefSubscriptions is the configured capacity the shadow side prices
// with; tests pin it so both consumers price the same rows identically.
var briefSubscriptions = costSubscriptions

// briefPaths resolves the two stores the derivation's inputs come from: the
// tag store and the generations log. Production reads the configured durable
// dir; tests pin both so the parity gate needs no temp home.
var briefPaths = func() (tagsPath, generationsPath string) {
	durableDir := ""
	if _, cfg, err := config.EnsureUserConfig(); err == nil {
		durableDir = configuredDurableDir(cfg)
	}
	if durableDir != "" {
		generationsPath = filepath.Join(durableDir, "openrouter_generations.jsonl")
	}
	return tagsReadPath("", durableDir), generationsPath
}

func printBriefHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger brief [--range 8h|24h|7d|30d|custom] [--since RFC3339] [--as-of RFC3339] [--project X] [--model X] [--provider X] [--tag X] [--card-version V] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "The windowed brief: blended cost vs the trailing median of 7 same-length")
	fmt.Fprintln(w, "windows, top 3 projects (share of known cost) and sessions, peak")
	fmt.Fprintln(w, "concurrency from observation intervals, and the ranked event feed.")
	fmt.Fprintln(w, "Unknown is null, never $0; uncomputable event types are listed with a reason.")
}

func runBrief(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("brief", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	cache := fs.String("cache-dir", "", "private accounting cache")
	full := fs.Bool("revalidate", false, "reparse every file")
	rangeToken := fs.String("range", "", "preset range: 8h|24h|7d|30d|custom")
	sinceStr := fs.String("since", "", "inclusive RFC3339 lower time bound")
	asOfStr := fs.String("as-of", "", "inclusive RFC3339 upper time bound")
	project := fs.String("project", "", "exact project (repo) filter")
	model := fs.String("model", "", "exact model filter")
	provider := fs.String("provider", "", "exact provider filter")
	tagScope := fs.String("tag", "", "tag scope (comma separated); intersects the window")
	cardVersion := fs.String("card-version", "", "pinned rate card version")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printBriefHelp(diag)
		return 1
	}
	if *help {
		printBriefHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printBriefHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printBriefHelp(diag)
		return 1
	}

	now := time.Now().UTC()
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printBriefHelp(diag)
		return 1
	}
	scope := uistate.Scope{
		Range:     uistate.DefaultRange,
		Since:     start,
		AsOf:      end,
		Projects:  splitCSV(*project),
		Models:    splitCSV(*model),
		Providers: splitCSV(*provider),
		Tags:      splitCSV(*tagScope),
	}
	if *rangeToken != "" {
		scope.Range = *rangeToken
	} else if !start.IsZero() && !end.IsZero() {
		// Two explicit bounds are a custom window; naming it so keeps the
		// envelope's scope the one the endpoint would parse.
		scope.Range = uistate.RangeCustom
	}
	if end.IsZero() {
		scope.AsOf = now
	}
	if scope.Since.IsZero() && scope.Range != "" && scope.Range != uistate.RangeLastSeen && scope.Range != uistate.RangeCustom {
		scope.Since = scope.AsOf.Add(-derive.RangeWindow(scope.Range))
	}
	if scope.Range == uistate.RangeCustom && (scope.Since.IsZero() || end.IsZero()) {
		fmt.Fprintln(diag, "invalid time window: custom range needs --since and --as-of")
		return 1
	}
	if scope.Range != "" && !validRangeToken(scope.Range) {
		fmt.Fprintf(diag, "invalid --range %q\n", scope.Range)
		return 1
	}

	subs := briefSubscriptions()
	tagsPath, generationsPath := briefPaths()

	card, err := pricing.ResolveOptionalCard(*cardVersion)
	if err != nil {
		fmt.Fprintf(diag, "invalid --card-version: %v\n", err)
		return 1
	}

	// The trailing median reads seven prior windows, so a bounded scan must
	// reach back eight widths; the derive filter still selects each window.
	scanSince, scanAsOf := scope.Since, scope.AsOf
	if !scanSince.IsZero() && !scanAsOf.IsZero() && scanSince.Before(scanAsOf) {
		scanSince = scanSince.Add(-time.Duration(derive.TrailingWindows+1) * scanAsOf.Sub(scanSince))
	}
	res := briefScan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, *project), NoDefaults: true,
		Since: scanSince, AsOf: scanAsOf, CacheDir: *cache, Revalidate: *full,
	})

	brief, resolved, _, partial, code := buildBrief(res, scope, scope.Since, scope.AsOf, card, subs,
		tagsPath, generationsPath)
	if code != "" {
		fmt.Fprintln(diag, code)
		return 1
	}
	// The envelope reports the window this scan priced, not the token the
	// flags parsed to: a tag window can narrow either bound, and the endpoint
	// already spells the result this way (acceptance check 4).
	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	attachBriefExplain(&brief, card, reportScope, resolved)

	if *format == "text" {
		renderBriefText(out, brief)
		return 0
	}

	grain := brief.EvidenceGrain()
	if grain == "" {
		grain = "transcript"
	}
	env := serve.Build(brief, serve.Params{
		Coverage: res.Coverage, Warnings: res.Warnings,
		Matched: brief.MatchedRows(), Limited: res.Limited || res.GapLimited,
		Partial: partial,
		AsOf:    resolved.AsOf, Scope: reportScope, Grain: grain,
		N: len(brief.Events), NUnit: "events",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      briefCLI(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)),
			Endpoint: briefEndpoint(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)),
		},
	})
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(env); err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return 0
}

// renderBriefText prints the same rows the feed shows, in the same order,
// with `unknown` for every null. It renders data; it never derives.
func renderBriefText(w io.Writer, b derive.BriefPayload) {
	fmt.Fprintf(w, "brief  window %s..%s  blended %s  actual %s  shadow %s  tokens %s  out %s  sessions %d\n",
		b.Window.Since, b.Window.AsOf,
		fmtUSDp(b.Totals.BlendedCost.Blended), fmtUSDp(b.Totals.BlendedCost.Actual),
		fmtUSDp(b.Totals.BlendedCost.Shadow), fmtIntp(b.Totals.Tokens), fmtIntp(b.Totals.TokensOutput),
		b.Totals.Sessions)
	fmt.Fprintf(w, "  vs median of %d same-length windows (%s): median %s  delta %s  multiple %s\n",
		b.Totals.PriorsKnown, b.DeltaBasis, fmtUSDp(b.Totals.TrailingMedianCost),
		fmtPctp(b.Totals.Delta), fmtFloatp(b.Totals.Multiple))
	fmt.Fprintf(w, "  cache %s  denominator %s  median prior %s\n",
		fmtPctp(b.Totals.CacheHitRate.Pct), b.CacheDenominator, fmtPctp(b.Totals.MedianPriorHitRate))
	fmt.Fprintf(w, "  peak concurrency %d at %s (%s)\n", b.PeakConcurrency.Peak, b.PeakConcurrency.At, b.PeakConcurrency.Source)
	known := fmtUSD(b.KnownCost)
	if b.KnownCost == 0 && b.UnknownRows > 0 {
		// No known row contributes: the denominator has no dollars, and a
		// "$0.00 known" would read as a measured zero.
		known = "unknown"
	}
	fmt.Fprintf(w, "  top projects (share of known cost; known %s, unknown rows %d)\n", known, b.UnknownRows)
	for _, row := range b.TopProjects {
		fmt.Fprintf(w, "    %s  blended %s  share_of_known %s  dominant %s\n",
			row.Repo, fmtUSDp(row.BlendedCost), fmtPctp(row.SharePct), fmtStringp(row.DominantModel))
	}
	fmt.Fprintf(w, "  top sessions\n")
	for _, s := range b.TopSessions {
		fmt.Fprintf(w, "    %s  %s  %s  blended %s  out %s\n",
			s.Key, s.Project, s.Start, fmtUSDp(s.BlendedCost), fmtIntp(s.TokensOutput))
	}
	fmt.Fprintf(w, "  events (%d)\n", len(b.Events))
	for _, e := range b.Events {
		fmt.Fprintf(w, "    %s  %s  %s  %s\n", e.Type, e.Time, e.Text, e.Link)
	}
	for _, o := range b.EventsOmitted {
		fmt.Fprintf(w, "    omitted %s: %s\n", o.Type, o.Reason)
	}
}

func fmtFloatp(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.2f", *v)
}
