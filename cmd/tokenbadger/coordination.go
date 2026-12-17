// `tokenbadger coordination`: the coordination rollups as an agent-readable
// view. It emits the same envelope as GET /api/v1/coordination/*, from the
// same derive.Coordination call and the same view slicer, so the CLI and the
// UI cannot disagree about one window.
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
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// coordinationScan and coordinationSubscriptions are the evidence seams, the
// same shape briefScan/briefSubscriptions have: tests pin both so the parity
// gate needs no temp home and prices the same rows on both sides.
var coordinationScan = local.Scan

var coordinationSubscriptions = costSubscriptions

// coordinationTagsPath is the tag store both consumers resolve a tag scope
// from; tests pin it so neither reads a host store.
var coordinationTagsPath = func() string {
	durableDir := ""
	if _, cfg, err := config.EnsureUserConfig(); err == nil {
		durableDir = configuredDurableDir(cfg)
	}
	return tagsReadPath("", durableDir)
}

func printCoordinationHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger coordination [--view all|rollups|runs|lanes] [--run RUNKEY] [--range 8h|24h|7d|30d|custom] [--since RFC3339] [--as-of RFC3339] [--project X] [--model X] [--provider X] [--tag X] [--card-version V] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Catalog entry 10 for one window: workflow runs with their agents per run")
	fmt.Fprintln(w, "(median and p90), peak concurrency over lane intervals, the")
	fmt.Fprintln(w, "coordinator-vs-worker token split from SDK frame ancestry, retry rate per")
	fmt.Fprintln(w, "distinct invocation, the outcome mix of paired observations, and one")
	fmt.Fprintln(w, "blended dollar per run and lane.")
	fmt.Fprintln(w, "Unknown is null, never 0; SDK tokens are a cross-check column, never")
	fmt.Fprintln(w, "summed into a lane's tokens; there is no success or quality score.")
}

func runCoordination(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("coordination", flag.ContinueOnError)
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
	view := fs.String("view", CoordinationViewAll, "all|rollups|runs|lanes")
	runKey := fs.String("run", "", "run key for --view lanes")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printCoordinationHelp(diag)
		return 1
	}
	if *help {
		printCoordinationHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printCoordinationHelp(diag)
		return 1
	}
	switch *view {
	case CoordinationViewAll, CoordinationViewRollups, CoordinationViewRuns, CoordinationViewLanes:
	default:
		fmt.Fprintf(diag, "invalid --view %q: want all|rollups|runs|lanes\n", *view)
		printCoordinationHelp(diag)
		return 1
	}
	if *view == CoordinationViewLanes && *runKey == "" {
		fmt.Fprintln(diag, "invalid --view lanes: --run is required")
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printCoordinationHelp(diag)
		return 1
	}

	now := time.Now().UTC()
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printCoordinationHelp(diag)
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

	subs := coordinationSubscriptions()
	card, err := pricing.ResolveOptionalCard(*cardVersion)
	if err != nil {
		fmt.Fprintf(diag, "invalid --card-version: %v\n", err)
		return 1
	}
	// A run's interval can start before the window and still intersect it, so
	// the scan keeps a lane's own reach: workflow_agents are cumulative and
	// unfiltered (collect's own note), and the derivation applies the
	// interval predicate.
	res := coordinationScan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, *project), NoDefaults: true,
		Since: scope.Since, AsOf: scope.AsOf, CacheDir: *cache, Revalidate: *full,
	})
	payload, resolved, code := buildCoordination(res, scope, scope.Since, scope.AsOf, card, subs, coordinationTagsPath())
	if code != "" {
		fmt.Fprintln(diag, code)
		return 1
	}
	if _, code := CoordinationView(payload, *view, *runKey); code != "" {
		fmt.Fprintln(diag, code)
		return 1
	}

	if *format == "text" {
		renderCoordinationText(out, payload, *view, *runKey)
		return 0
	}
	env := coordinationEnvelope(payload, res, scope, resolved, card, *view, *runKey)
	if env == nil {
		fmt.Fprintln(diag, "view_invalid")
		return 1
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(env); err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return 0
}

// renderCoordinationText prints the same rows the strip and the tables show,
// with `unknown` for every null. It renders data; it never derives.
func renderCoordinationText(w io.Writer, p derive.CoordinationPayload, view, runKey string) {
	if view == CoordinationViewLanes {
		for _, r := range p.Runs {
			if r.RunKey != runKey {
				continue
			}
			renderLanesText(w, r)
			return
		}
		fmt.Fprintln(w, "unknown_run")
		return
	}
	if view == CoordinationViewAll || view == CoordinationViewRollups {
		r := p.Rollups
		if r.Runs == 0 {
			fmt.Fprintln(w, "No coordinated runs in window.")
		} else {
			fmt.Fprintf(w, "coordination  window %s..%s  runs %d  agents/run median %s p90 %s (n=%d)\n",
				p.Window.Since, p.Window.AsOf, r.Runs, fmtFloatp(r.AgentsMedian), fmtFloatp(r.AgentsP90), r.AgentsN)
			fmt.Fprintf(w, "  peak %d at %s (%s)\n", r.Peak, r.PeakAt, r.PeakSource)
			fmt.Fprintf(w, "  split coordinator %s worker %s of %s (%s; role unknown for %d/%d runs, %s tokens)\n",
				fmtPctp(r.CoordinatorPct), fmtPctp(r.WorkerPct), fmtIntp(r.SplitTokens),
				r.RoleSource, r.RoleUnknownRuns, r.Runs, fmtIntp(r.RoleUnknownTokens))
			fmt.Fprintf(w, "  retries %s (%d/%d, %d unidentified) excl. %d conflicts in window, %d replays all-time (%s)\n",
				fmtPctp(r.RetryRatePct), r.Retries, r.EligibleCalls, r.RetryUnknown,
				r.ExcludedConflicts, r.ExcludedReplays, r.DenominatorRetry)
			fmt.Fprintf(w, "  outcomes ok %s error %s abandoned %s unknown %s of %d paired (open %d, close-only %d; %s)\n",
				fmtPctp(r.OutcomeOKPct), fmtPctp(r.OutcomeErrorPct), fmtPctp(r.OutcomeAbandonedPct),
				fmtPctp(r.OutcomeUnknownPct), r.OutcomeDenominator, r.OutcomeOpen, r.OutcomeCloseOnly, r.OutcomeBasis)
			fmt.Fprintf(w, "  per project (share of known cost)\n")
			for _, row := range p.Projects {
				fmt.Fprintf(w, "    %s  runs %d  tokens %s  blended %s  share %s  retry %s\n",
					row.Project, row.Runs, fmtIntp(row.Tokens), fmtUSDp(row.BlendedCost),
					fmtPctp(row.SharePct), fmtPctp(row.RetryRatePct))
			}
		}
	}
	if view == CoordinationViewAll || view == CoordinationViewRuns {
		fmt.Fprintf(w, "  runs (%d)\n", len(p.Runs))
		for _, r := range p.Runs {
			fmt.Fprintf(w, "    %s  %s  %s  agents %d  tokens %s  blended %s  retries %d  %s",
				r.RunKey, r.Project, r.Started, r.Agents, fmtIntp(r.Tokens.Total),
				fmtUSDp(r.Cost.Blended), r.Retries, r.Outcome)
			if r.Unattributed > 0 {
				fmt.Fprintf(w, "  partial — %d lanes unattributed", r.Unattributed)
			}
			fmt.Fprintln(w)
		}
	}
}

func renderLanesText(w io.Writer, r derive.Run) {
	fmt.Fprintf(w, "run %s  %s  %s  agents %d  tokens %s  blended %s  retries %d  %s\n",
		r.RunKey, r.Project, r.Started, r.Agents, fmtIntp(r.Tokens.Total),
		fmtUSDp(r.Cost.Blended), r.Retries, r.Outcome)
	for _, l := range r.Lanes {
		fmt.Fprintf(w, "  %s  #%d  %s  tokens %s  blended %s  sdk cross-check %s  retries %d  %s\n",
			l.AgentKey, l.AgentIndex, l.Model, fmtIntp(l.Tokens.Total),
			fmtUSDp(l.Cost.Blended), fmtIntp(l.SDKTokens), l.Retries, l.Outcome)
	}
	if r.Unattributed > 0 {
		fmt.Fprintf(w, "  partial — %d lanes unattributed\n", r.Unattributed)
	}
}
