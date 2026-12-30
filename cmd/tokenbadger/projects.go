// `tokenbadger projects`: the project ranking as an agent-readable view.
// It emits the same envelope as GET /api/v1/projects/summary, from the same
// derive.Projects call, so the CLI and the UI cannot disagree.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// projectsScan is the evidence-scan seam, the same shape exploreScan has.
// Production leaves it as local.Scan; tests pin a fixture so the parity gate
// can drive the CLI without a temp home.
var projectsScan = local.Scan

func printProjectsHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger projects [--range last-seen|8h|24h|7d|30d|custom] [--since RFC3339] [--as-of RFC3339] [--project X] [--model X] [--provider X] [--tag X] [--card-version V] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "The canonical project ranking: blended cost, token split, sessions,")
	fmt.Fprintln(w, "share and previous-window delta per repo. Unknown cost is null, never $0.")
}

func runProjects(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("projects", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	cache := fs.String("cache-dir", "", "private accounting cache")
	full := fs.Bool("revalidate", false, "reparse every file")
	rangeToken := fs.String("range", "", "preset range: last-seen|8h|24h|7d|30d|custom")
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
		printProjectsHelp(diag)
		return 1
	}
	if *help {
		printProjectsHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printProjectsHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printProjectsHelp(diag)
		return 1
	}

	now := time.Now().UTC()
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printProjectsHelp(diag)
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

	subs := costSubscriptions()
	var tagWarnings []tags.Warning
	var tagPartial bool
	var tagsPath string
	if _, cfg, err := config.EnsureUserConfig(); err == nil && cfg != nil {
		tagsPath = tagsReadPath("", configuredDurableDir(cfg))
	} else if len(splitCSV(*tagScope)) > 0 {
		fmt.Fprintln(diag, "config unavailable")
		return 1
	}
	if tagsPath != "" {
		records, tw, err := tags.Load(tagsPath)
		if err != nil {
			if len(splitCSV(*tagScope)) > 0 {
				fmt.Fprintln(diag, "tag store unreadable")
				return 1
			}
			tagWarnings = append(tagWarnings, tags.Warning{Code: "tag_store_unreadable"})
			tagPartial = true
		} else {
			tagWarnings = tw
			if slugs := splitCSV(*tagScope); len(slugs) > 0 {
				from, to, unknown := tags.Window(tags.Current(records), slugs, scope.Since, scope.AsOf)
				if len(unknown) > 0 {
					fmt.Fprintln(diag, "unknown tag")
					return 1
				}
				scope.Since, scope.AsOf = from, to
			}
		}
	}

	card, err := pricing.ResolveOptionalCard(*cardVersion)
	if err != nil {
		fmt.Fprintf(diag, "invalid --card-version: %v\n", err)
		return 1
	}

	// The endpoint derives from an unbounded snapshot, so attachDelta can
	// always see the previous equal window. A bounded scan must therefore
	// reach back one window width too; the derive filter still selects only
	// [since, as_of), so the extra rows feed Δ and nothing else.
	scanSince, scanAsOf := scope.Since, scope.AsOf
	if !scanSince.IsZero() && !scanAsOf.IsZero() && scanSince.Before(scanAsOf) {
		scanSince = scanSince.Add(-scanAsOf.Sub(scanSince))
	}
	res := projectsScan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, *project), NoDefaults: true,
		Since: scanSince, AsOf: scanAsOf, CacheDir: *cache, Revalidate: *full,
	})

	ranking := derive.Projects(res, derive.Filter{
		Since: scope.Since, AsOf: scope.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
	}, card, subs)
	reportScope := derive.ReportScopeOf(scope, scope.Since, scope.AsOf)
	attachExplain(&ranking, card, reportScope, scope.Since, scope.AsOf)

	if *format == "text" {
		renderProjectsText(out, ranking)
		return 0
	}

	grain := ranking.EvidenceGrain()
	if grain == "" {
		grain = "transcript"
	}
	warnings := make([]serve.Warning, 0, len(res.Warnings)+len(tagWarnings))
	warnings = append(warnings, res.Warnings...)
	for _, tw := range tagWarnings {
		warnings = append(warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
	}
	env := serve.Build(ranking, serve.Params{
		Coverage: res.Coverage, Warnings: warnings,
		Matched: ranking.MatchedRows(), Limited: res.Limited || res.GapLimited,
		Partial: tagPartial || len(tagWarnings) > 0,
		AsOf:    scope.AsOf, Scope: reportScope, Grain: grain, N: ranking.MatchedRows(), NUnit: "rows",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope:  reportScope.Tags,
		AgentLink: &serve.AgentLink{CLI: projectsCLI(scope, scope.Since, scope.AsOf, pricing.CardVersion(card)), Endpoint: projectsEndpoint(scope, scope.Since, scope.AsOf, pricing.CardVersion(card))},
	})
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(env); err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return 0
}

func validRangeToken(token string) bool {
	switch token {
	case uistate.RangeLastSeen, uistate.Range8h, uistate.Range24h, uistate.Range7d, uistate.Range30d, uistate.RangeCustom:
		return true
	}
	return false
}

// renderProjectsText prints one row per line and `unknown` for every null.
func renderProjectsText(w io.Writer, r derive.ProjectRanking) {
	fmt.Fprintf(w, "projects  known_cost %s  unknown_rows %d  sessions %d  delta_basis %s\n",
		fmtUSD(r.KnownCost), r.UnknownRows, r.Sessions, r.DeltaBasis)
	for _, row := range r.Rows {
		fmt.Fprintf(w, "%s  blended %s  actual %s  shadow %s  tokens_in %s  uncached %s  out %s  sessions %d  share %s  delta %s  dominant %s\n",
			row.Repo,
			fmtUSDp(row.BlendedCost), fmtUSDp(row.ActualCost), fmtUSDp(row.ShadowCost),
			fmtIntp(row.TokensIn), fmtIntp(row.TokensUncached), fmtIntp(row.TokensOut),
			row.Sessions, fmtPctp(row.SharePct), fmtPctp(row.DeltaPct), fmtStringp(row.DominantModel))
	}
}

func fmtUSD(v float64) string { return fmt.Sprintf("$%.2f", v) }

func fmtUSDp(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("$%g", *v)
}

func fmtIntp(v *int64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprint(*v)
}

func fmtPctp(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.1f%%", *v)
}

func fmtStringp(v *string) string {
	if v == nil {
		return "unknown"
	}
	return *v
}
