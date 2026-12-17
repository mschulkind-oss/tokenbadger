// `tokenbadger models`: the Models payload as an agent-readable view. It
// emits the same envelope as GET /api/v1/models, from the same derive.Models
// call, so the CLI and the UI cannot disagree.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// The CLI seams, the same shapes brief/projects have: production leaves them
// as the real scan, the configured capacity and the durable-dir paths; tests
// pin a fixture so the parity gate needs no temp home.
var modelsScan = local.Scan
var modelsSubscriptions = costSubscriptions
var modelsPaths = briefPaths

func printModelsHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger models [--range 8h|24h|7d|30d|custom] [--since RFC3339] [--as-of RFC3339] [--project X] [--model X] [--provider X] [--tag X] [--grain sdk|tokstats|legacy_tokrate|core|or-upstream|all] [--sense shadow|actual] [--card-version V] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "The Models payload: mix shares per bucket, the model ledger (shares,")
	fmt.Fprintln(w, "effective $/Mtok, speed p50/p90 in ONE named grain), the waste ranking,")
	fmt.Fprintln(w, "provider choice and the comparison-readiness slot. Unknown is null, never")
	fmt.Fprintln(w, "0; a head-to-head that is not claimable is named with its missing field and n.")
}

func runModels(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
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
	grain := fs.String("grain", "", "speed grain: sdk|tokstats|legacy_tokrate|core|or-upstream|all")
	sense := fs.String("sense", "", "waste ranking sense: shadow (default) or actual")
	cardVersion := fs.String("card-version", "", "pinned rate card version")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printModelsHelp(diag)
		return 1
	}
	if *help {
		printModelsHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printModelsHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printModelsHelp(diag)
		return 1
	}
	switch *grain {
	case "", "sdk", "tokstats", "legacy_tokrate", "core", "or-upstream", "all":
	default:
		fmt.Fprintf(diag, "invalid --grain %q\n", *grain)
		return 1
	}
	switch *sense {
	case "", derive.WasteSenseShadow, derive.WasteSenseActual:
	default:
		fmt.Fprintf(diag, "invalid --sense %q: want shadow|actual\n", *sense)
		return 1
	}

	now := time.Now().UTC()
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printModelsHelp(diag)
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

	subs := modelsSubscriptions()
	tagsPath, generationsPath := modelsPaths()

	card, err := pricing.ResolveOptionalCard(*cardVersion)
	if err != nil {
		fmt.Fprintf(diag, "invalid --card-version: %v\n", err)
		return 1
	}

	// The payload reads one window; the tag intersection narrows it inside
	// buildModels, and no sub-function reads a prior window, so the scan
	// bounds are the request's own.
	res := modelsScan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, *project), NoDefaults: true,
		Since: scope.Since, AsOf: scope.AsOf, CacheDir: *cache, Revalidate: *full,
	})

	models, resolved, code := buildModels(res, scope, scope.Since, scope.AsOf, *grain, *sense,
		card, subs, tagsPath, generationsPath)
	if code != "" {
		fmt.Fprintln(diag, code)
		return 1
	}

	if *format == "text" {
		renderModelsText(out, models, resolved)
		return 0
	}

	env := modelsEnvelope(models, res, scope, resolved, card, *grain, *sense)
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(env); err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return 0
}

// renderModelsText prints the same rows the payload carries, in the same
// order, with `unknown` for every null and `insufficient_n` for every speed
// cell the median gate suppressed. It renders data; it never derives.
func renderModelsText(w io.Writer, m derive.ModelsPayload, resolved modelsResolved) {
	known := fmtUSD(m.KnownCost)
	if m.KnownCost == 0 && len(m.CostUnknownModels) > 0 {
		known = "unknown"
	}
	fmt.Fprintf(w, "models  window %s..%s  bucket %s  grain %s  blended %s  actual %s  shadow %s  known %s  unknown_models %d\n",
		m.Window.Since, m.Window.AsOf, m.BucketWidth, fmtStringOr(resolved.SpeedGrain, "not_available"),
		fmtUSDp(m.WindowCost.Blended), fmtUSDp(m.WindowCost.Actual), fmtUSDp(m.WindowCost.Shadow),
		known, len(m.CostUnknownModels))
	if len(m.CostUnknownModels) > 0 {
		fmt.Fprintf(w, "  excluded from cost share (rate unknown): %s\n", strings.Join(m.CostUnknownModels, ", "))
	}

	fmt.Fprintf(w, "mix (top %d + other)\n", m.Mix.ShareTopN)
	for _, f := range m.Mix.Families {
		fmt.Fprintf(w, "  %s  tokens %s  cost %s  tokens%% %s  cost%% %s  sessions%% %s  sessions %d\n",
			f.Family, fmtIntp(f.Tokens), fmtUSDp(f.Cost), fmtPctp(f.TokenSharePct),
			fmtPctp(f.CostSharePct), fmtPctp(f.SessionSharePct), f.Sessions)
	}

	fmt.Fprintf(w, "ledger (%d)\n", len(m.Ledger))
	for _, row := range m.Ledger {
		status := ""
		if row.Speed.InsufficientN {
			status = "  insufficient_n"
		}
		fmt.Fprintf(w, "  %s  tokens %s  cost %s  tokens%% %s  cost%% %s  sessions%% %s  $/Mtok %s  p50 %s  p90 %s  n %d  grain %s%s\n",
			row.Family, fmtIntp(row.Tokens), fmtUSDp(row.Cost), fmtPctp(row.TokensPct),
			fmtPctp(row.CostPct), fmtPctp(row.SessionsPct), fmtRatep(row.Effective.PerMtok),
			fmtFloatp(row.Speed.P50), fmtFloatp(row.Speed.P90), row.Speed.N,
			fmtStringOr(row.Speed.Grain, "not_available"), status)
		if row.Effective.PerMtok == nil && row.Effective.NullReason != "" {
			fmt.Fprintf(w, "    $/Mtok unknown: %s\n", row.Effective.NullReason)
		}
		if len(row.Sparkline) > 0 {
			fmt.Fprintf(w, "    cost/output sparkline %s\n", renderSparkline(row.Sparkline))
		}
	}

	fmt.Fprintf(w, "waste (sense %s, floor %d output tokens, top %d; cache writes are not waste)\n",
		m.Waste.Sense, m.Waste.FloorTokens, m.Waste.TopN)
	for _, row := range m.Waste.Rows {
		fmt.Fprintf(w, "  %s  %s  model %s  start %s  out %s  cost %s  cost/out %s  sense %s\n",
			row.Key, row.Project, fmtStringp(row.Model), row.Start, fmtIntp(row.OutputTokens),
			fmtUSDp(row.Cost), fmtRatep(row.CostPerOutput), row.Sense)
	}
	fmt.Fprintf(w, "  below_floor %d  without_session %d  cost_unknown %d  output_unknown %d\n",
		m.Waste.BelowFloor, m.Waste.RowsWithoutSession, m.Waste.CostUnknown, m.Waste.OutputUnknown)

	fmt.Fprintf(w, "providers (precision %s; %s)\n", m.Providers.Precision, m.Providers.Caveat)
	if m.Providers.Omitted != "" {
		fmt.Fprintf(w, "  omitted: %s\n", m.Providers.Omitted)
	}
	for _, row := range m.Providers.Rows {
		fmt.Fprintf(w, "  %s  generations %d  tokens %s  generation%% %s  token%% %s  $/Mtok %s  consequence %s  floor_requests %d  adherence %s\n",
			row.Provider, row.Generations, fmtIntp(row.Tokens), fmtPctp(row.GenerationSharePct),
			fmtPctp(row.TokenSharePct), fmtRatep(row.Effective.PerMtok), fmtUSDp(row.CostConsequence),
			row.FloorRequests, fmtPctp(row.AdherenceRate))
	}
	fmt.Fprintf(w, "  adherence: %s\n", m.Providers.AdherenceText)

	if m.Readiness.Claimable {
		fmt.Fprintln(w, "readiness: claimable")
	} else {
		fmt.Fprintf(w, "readiness: not claimable — %s\n", m.Readiness.Text)
	}
}

func renderSparkline(values []*float64) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, fmtRatep(v))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func fmtRatep(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.6g", *v)
}

func fmtStringOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
