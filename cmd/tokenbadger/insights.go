package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func printInsightsHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger insights [--group-by repo|model] [--granularity month|day|hour] [--since RFC3339] [--as-of RFC3339] [--repo X] [--model X] [--provider X] [--agent X] [--role X] [--model-type X] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Four caveated analyses from the shared aggregation core (web Explore")
	fmt.Fprintln(w, "view W4 reads the same core): top drivers, model/provider mix, anomaly")
	fmt.Fprintln(w, "days vs trailing median, expensive sessions. Schema v3 carries no `cache`")
	fmt.Fprintln(w, "key: the one cache rate is `tokenbadger cache` / GET /api/v1/cache.")
	fmt.Fprintln(w, "Every insight carries its coverage, nonadditive-SDK, and OpenRouter")
	fmt.Fprintln(w, "era-split caveats inline; Era 1 and Era 2 samples are never mixed")
	fmt.Fprintln(w, "in one rate claim.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  --group-by repo|model          primary driver dimension in text output (default repo)")
	fmt.Fprintln(w, "  --granularity month|day|hour   mix-series bucket size (default day)")
	fmt.Fprintln(w, "  --since RFC3339                inclusive lower time bound")
	fmt.Fprintln(w, "  --as-of RFC3339                inclusive upper time bound (default now)")
	fmt.Fprintln(w, "  --repo X                       exact repo filter")
	fmt.Fprintln(w, "  --model X                      exact model filter")
	fmt.Fprintln(w, "  --provider X                   exact provider filter")
	fmt.Fprintln(w, "  --agent X                      exact agent filter")
	fmt.Fprintln(w, "  --role X                       exact role filter (transcript units bucket as unassigned)")
	fmt.Fprintln(w, "  --model-type X                 exact model-type filter (shared model classifier)")
	fmt.Fprintln(w, "  --format json|text             output format (default json)")
	fmt.Fprintln(w, "  --home PATH                    agent home (repeatable; overrides defaults)")
	fmt.Fprintln(w, "  --no-default-homes             skip default homes")
	fmt.Fprintln(w, "  --cache-dir DIR                private accounting cache")
	fmt.Fprintln(w, "  --revalidate                   reparse every file")
	fmt.Fprintln(w, "  --help                         show this help")
}

func runInsights(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("insights", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	cache := fs.String("cache-dir", "", "private accounting cache")
	full := fs.Bool("revalidate", false, "reparse every file")
	groupBy := fs.String("group-by", "repo", "primary driver dimension: repo|model")
	granularity := fs.String("granularity", "day", "mix-series bucket size: month|day|hour")
	sinceStr := fs.String("since", "", "inclusive RFC3339 lower time bound")
	asOfStr := fs.String("as-of", "", "inclusive RFC3339 upper time bound")
	repo := fs.String("repo", "", "exact repo filter")
	model := fs.String("model", "", "exact model filter")
	provider := fs.String("provider", "", "exact provider filter")
	agent := fs.String("agent", "", "exact agent filter")
	role := fs.String("role", "", "exact role filter")
	modelType := fs.String("model-type", "", "exact model-type filter")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printInsightsHelp(diag)
		return 1
	}
	if *help {
		printInsightsHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printInsightsHelp(diag)
		return 1
	}
	if *groupBy != "repo" && *groupBy != "model" {
		fmt.Fprintf(diag, "invalid --group-by %q: want repo|model\n", *groupBy)
		printInsightsHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printInsightsHelp(diag)
		return 1
	}
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printInsightsHelp(diag)
		return 1
	}
	asOf := end
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	res := local.Scan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, ""), NoDefaults: true,
		Since: start, CacheDir: *cache, Revalidate: *full,
	})
	in, err := derive.BuildInsights(res, derive.Filter{
		Since: start, AsOf: asOf, Projects: splitCSV(*repo), Models: splitCSV(*model),
		Providers: splitCSV(*provider), Agent: *agent, Role: *role, ModelType: *modelType,
		Granularity: *granularity, GroupBy: *groupBy,
	})
	if err != nil {
		fmt.Fprintf(diag, "invalid filter: %v\n", err)
		printInsightsHelp(diag)
		return 1
	}
	if *format == "json" {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if err := e.Encode(in); err != nil {
			fmt.Fprintln(diag, "output failed")
			return 1
		}
		return 0
	}
	renderInsightsText(out, in)
	return 0
}

func renderInsightsText(w io.Writer, in derive.Insights) {
	fmt.Fprintf(w, "Insights (schema v%d, primary drivers: %s)\n", in.SchemaVersion, in.GroupBy)
	drivers := in.TopRepos
	other := in.TopModels
	otherName := "models"
	if in.GroupBy == "model" {
		drivers, other = other, drivers
		otherName = "repos"
	}
	fmt.Fprintf(w, "\nTop %s:\n", in.GroupBy)
	if len(drivers) == 0 {
		fmt.Fprintln(w, "  No matching evidence. Loosen --since/--as-of or drop filters.")
	}
	for _, d := range drivers {
		share := "unknown share"
		if d.SharePct != nil {
			share = fmt.Sprintf("%.1f%%", *d.SharePct)
		}
		fmt.Fprintf(w, "  %-40s %5d units  total %s  %s\n", d.Key, d.Units, fmtTokens(d.TotalTokens, 0), share)
	}
	fmt.Fprintf(w, "\nTop %s:\n", otherName)
	for _, d := range other {
		fmt.Fprintf(w, "  %-40s %5d units  total %s\n", d.Key, d.Units, fmtTokens(d.TotalTokens, 0))
	}
	// One cache denominator lives on the Cache surface; insights links to it
	// rather than restating a rival rate (it left this payload at schema 3).
	fmt.Fprintln(w, "\nCache hit rate: see tokenbadger cache --format json (cached \u00f7 input including cached; one denominator)")
	if len(in.AnomalyDays) == 0 {
		fmt.Fprintln(w, "\nAnomaly days: none (need 3+ prior known days; a day flags at >=2x trailing median)")
	} else {
		fmt.Fprintln(w, "\nAnomaly days vs trailing median:")
		for _, a := range in.AnomalyDays {
			fmt.Fprintf(w, "  %s: %d tokens vs median %d (%.1fx)\n", a.Day, a.TotalTokens, a.TrailingMedian, a.Ratio)
		}
	}
	if len(in.ExpensiveSessions) == 0 {
		fmt.Fprintln(w, "\nExpensive sessions: none with known totals.")
	} else {
		fmt.Fprintln(w, "\nExpensive sessions (refs are rank ordinals, not session identities):")
		for _, s := range in.ExpensiveSessions {
			fmt.Fprintf(w, "  %-10s %-20s %5d units  %d tokens\n", s.Ref, s.Repo, s.Units, s.TotalTokens)
		}
	}
	fmt.Fprintf(w, "\nUnits: %d additive, %d excluded conflict views, %d nonadditive SDK views excluded\n", in.Units, in.ExcludedConflictViews, in.SDKViewsExcluded)
	for _, c := range in.Caveats {
		fmt.Fprintf(w, "caveat: %s\n", c)
	}
}
