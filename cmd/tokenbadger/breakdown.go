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
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

func printBreakdownHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger breakdown [--granularity month|day|hour] [--group-by repo|model|provider|agent|role|model-type] [--since RFC3339] [--as-of RFC3339] [--repo X] [--model X] [--provider X] [--agent X] [--role X] [--model-type X] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Period buckets with a per-bucket dimension split, computed by the")
	fmt.Fprintln(w, "shared aggregation core (web Explore views W1-W3 read the same core).")
	fmt.Fprintln(w, "Filter matches are exact. Conflicting views and nonadditive SDK")
	fmt.Fprintln(w, "evidence are excluded from additive totals and counted in caveats.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  --granularity month|day|hour   period bucket size (default day)")
	fmt.Fprintln(w, "  --group-by repo|model|provider|agent|role|model-type")
	fmt.Fprintln(w, "                                 dimension split per bucket (default repo)")
	fmt.Fprintln(w, "  --since RFC3339                inclusive lower time bound")
	fmt.Fprintln(w, "  --as-of RFC3339                inclusive upper time bound (default now)")
	fmt.Fprintln(w, "  --repo X                       exact repo filter (W3 detail)")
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

func runBreakdown(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("breakdown", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	cache := fs.String("cache-dir", "", "private accounting cache")
	full := fs.Bool("revalidate", false, "reparse every file")
	granularity := fs.String("granularity", "day", "period bucket size: month|day|hour")
	groupBy := fs.String("group-by", "repo", "dimension: repo|model|provider|agent|role|model-type")
	sinceStr := fs.String("since", "", "inclusive RFC3339 lower time bound")
	asOfStr := fs.String("as-of", "", "inclusive RFC3339 upper time bound")
	repo := fs.String("repo", "", "exact repo filter")
	model := fs.String("model", "", "exact model filter")
	provider := fs.String("provider", "", "exact provider filter")
	agent := fs.String("agent", "", "exact agent filter")
	role := fs.String("role", "", "exact role filter")
	modelType := fs.String("model-type", "", "exact model-type filter")
	tagScope := fs.String("tag", "", "tag scope (comma separated); intersects the window")
	cardVersion := fs.String("card-version", "", "pinned rate card version for per-bucket cost")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printBreakdownHelp(diag)
		return 1
	}
	if *help {
		printBreakdownHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printBreakdownHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printBreakdownHelp(diag)
		return 1
	}
	f := derive.Filter{
		Projects: splitCSV(*repo), Models: splitCSV(*model), Providers: splitCSV(*provider), Agent: *agent,
		Role: *role, ModelType: *modelType,
		Granularity: *granularity, GroupBy: *groupBy,
		CardVersion: *cardVersion,
	}
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printBreakdownHelp(diag)
		return 1
	}
	f.Since = start
	if end.IsZero() {
		f.AsOf = time.Now().UTC()
	} else {
		f.AsOf = end
	}
	if slugs := splitCSV(*tagScope); len(slugs) > 0 {
		_, cfg, err := config.EnsureUserConfig()
		if err != nil {
			fmt.Fprintln(diag, "config unavailable")
			return 1
		}
		records, _, err := tags.Load(tagsReadPath("", configuredDurableDir(cfg)))
		if err != nil {
			fmt.Fprintln(diag, "tag store unreadable")
			return 1
		}
		from, to, unknown := tags.Window(tags.Current(records), slugs, f.Since, f.AsOf)
		if len(unknown) > 0 {
			fmt.Fprintln(diag, "unknown tag")
			return 1
		}
		f.Tags, f.Since, f.AsOf = slugs, from, to
	}
	// The upper scan bound stays open so AsOf-only filtering happens in
	// the core; the scan lower bound prunes file reads.
	res := local.Scan(local.Options{
		Homes: hsForBreakdown(roots, *noDefaults), NoDefaults: true,
		Since: start, CacheDir: *cache, Revalidate: *full,
	})
	b, err := derive.BuildBreakdown(res, f)
	if err != nil {
		fmt.Fprintf(diag, "invalid filter: %v\n", err)
		printBreakdownHelp(diag)
		return 1
	}
	if *format == "json" {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if err := e.Encode(b); err != nil {
			fmt.Fprintln(diag, "output failed")
			return 1
		}
		return 0
	}
	renderBreakdownText(out, b)
	return 0
}

func hsForBreakdown(roots homes, noDefaults bool) []local.Home {
	return sourceHomes(roots, noDefaults, "")
}

func fmtTokens(v *int64, unavailable int) string {
	if v == nil {
		return fmt.Sprintf("unavailable (%d)", unavailable)
	}
	return fmt.Sprint(*v)
}

func renderBreakdownText(w io.Writer, b derive.Breakdown) {
	fmt.Fprintf(w, "Breakdown by %s per %s (schema v%d)\n", b.GroupBy, b.Granularity, b.SchemaVersion)
	if len(b.Buckets) == 0 {
		fmt.Fprintln(w, "No matching evidence. Loosen --since/--as-of or drop --repo/--model/--provider/--agent filters.")
	}
	for _, bk := range b.Buckets {
		fmt.Fprintf(w, "\n%s: %d units, total tokens %s\n", bk.Period, bk.Units, fmtTokens(bk.Tokens.Total.Value, bk.Tokens.Total.Unavailable))
		for _, g := range bk.Groups {
			fmt.Fprintf(w, "  %-40s %5d units  total %s\n", g.Key, g.Units, fmtTokens(g.Tokens.Total.Value, g.Tokens.Total.Unavailable))
		}
	}
	fmt.Fprintf(w, "\nUnits: %d additive, %d excluded conflict views, %d nonadditive SDK views excluded\n", b.Units, b.ExcludedConflictViews, b.SDKViewsExcluded)
	for _, c := range b.Caveats {
		fmt.Fprintf(w, "caveat: %s\n", c)
	}
}
