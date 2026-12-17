// `tokenbadger cache`: the Cache payload as an agent-readable view. It emits
// the same envelope as GET /api/v1/cache, from the same derive.Cache call,
// so the CLI and the UI cannot disagree.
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

// The CLI seams, the same shapes brief/models have: production leaves them as
// the real scan, the configured capacity and the durable-dir paths; tests pin
// a fixture so the parity gate needs no temp home.
var cacheScan = local.Scan
var cacheSubscriptions = costSubscriptions
var cachePaths = briefPaths

func printCacheHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger cache [--range 8h|24h|7d|30d|custom] [--since RFC3339] [--as-of RFC3339] [--project X] [--model X] [--provider X] [--tag X] [--card-version V] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "The Cache payload: hit-rate trend and total-vs-uncached split over one")
	fmt.Fprintln(w, "denominator (cached ÷ input including cached), savings at the pinned card")
	fmt.Fprintln(w, "(unknown rates excluded and counted), and flapping with the multi-provider")
	fmt.Fprintln(w, "session count leading and switches labeled a day-precision lower bound.")
	fmt.Fprintln(w, "Unknown is null, never 0.")
}

func runCache(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("cache", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	cacheDir := fs.String("cache-dir", "", "private accounting cache")
	full := fs.Bool("revalidate", false, "reparse every file")
	rangeToken := fs.String("range", "", "preset range: 8h|24h|7d|30d|custom")
	sinceStr := fs.String("since", "", "inclusive RFC3339 lower time bound")
	asOfStr := fs.String("as-of", "", "inclusive RFC3339 upper time bound")
	project := fs.String("project", "", "exact project (repo) filter")
	model := fs.String("model", "", "exact model filter")
	providerFlag := fs.String("provider", "", "exact provider filter")
	tagScope := fs.String("tag", "", "tag scope (comma separated); intersects the window")
	cardVersion := fs.String("card-version", "", "pinned rate card version")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printCacheHelp(diag)
		return 1
	}
	if *help {
		printCacheHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printCacheHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printCacheHelp(diag)
		return 1
	}

	scope, err := cacheScope(*rangeToken, *sinceStr, *asOfStr, *project, *model, *providerFlag, *tagScope, time.Now().UTC())
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printCacheHelp(diag)
		return 1
	}

	subs := cacheSubscriptions()
	tagsPath, generationsPath := cachePaths()

	card, err := pricing.ResolveOptionalCard(*cardVersion)
	if err != nil {
		fmt.Fprintf(diag, "invalid --card-version: %v\n", err)
		return 1
	}

	// The payload reads one window; the tag intersection narrows it inside
	// buildCache, and no sub-function reads a prior window, so the scan
	// bounds are the request's own.
	res := cacheScan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, *project), NoDefaults: true,
		Since: scope.Since, AsOf: scope.AsOf, CacheDir: *cacheDir, Revalidate: *full,
	})

	payload, resolved, code := buildCache(res, scope, scope.Since, scope.AsOf, card, subs, tagsPath, generationsPath)
	if code != "" {
		fmt.Fprintln(diag, code)
		return 1
	}

	if *format == "text" {
		renderCacheText(out, payload, resolved)
		return 0
	}

	env := cacheEnvelope(payload, res, scope, resolved, card)
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(env); err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return 0
}

// cacheScope turns the CLI flags into the canonical scope the endpoint would
// parse, so the two consumers name the same window.
func cacheScope(rangeToken, sinceStr, asOfStr, project, model, providerFlag, tagScope string, now time.Time) (uistate.Scope, error) {
	start, end, err := parseWindow(sinceStr, asOfStr)
	if err != nil {
		return uistate.Scope{}, err
	}
	scope := uistate.Scope{
		Range:     uistate.DefaultRange,
		Since:     start,
		AsOf:      end,
		Projects:  splitCSV(project),
		Models:    splitCSV(model),
		Providers: splitCSV(providerFlag),
		Tags:      splitCSV(tagScope),
	}
	if rangeToken != "" {
		scope.Range = rangeToken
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
		return uistate.Scope{}, fmt.Errorf("custom range needs --since and --as-of")
	}
	if scope.Range != "" && !validRangeToken(scope.Range) {
		return uistate.Scope{}, fmt.Errorf("invalid --range %q", scope.Range)
	}
	return scope, nil
}

// renderCacheText prints the payload's rows in its own order, with `unknown`
// for every null and `n/a` with its reason for the shadow figure. It renders
// data; it never derives.
func renderCacheText(w io.Writer, p derive.CachePayload, resolved cacheResolved) {
	fmt.Fprintf(w, "cache  window %s..%s  bucket %s  denominator %s  rows %d\n",
		formatInstantText(resolved.Since), formatInstantText(resolved.AsOf),
		p.BucketWidth, p.Denominator, p.MatchedRows())
	fmt.Fprintf(w, "window rate %s  cached %s  input %s  units %d  unavailable %d\n",
		cachePct(p.Window), cacheInt(p.Window.Cached), cacheInt(p.Window.Input),
		p.Window.Units, p.Window.UnitsUnavailable)
	if p.Window.NullReason != "" {
		fmt.Fprintf(w, "  window rate unknown: %s\n", p.Window.NullReason)
	}
	for _, b := range p.Buckets {
		fmt.Fprintf(w, "  %s..%s  rate %s  cached %s  uncached %s  units %d  unavailable %d\n",
			b.Start, b.End, fmtPctp(b.HitRatePct), cacheInt(b.Cached), cacheInt(b.Input),
			b.Units, b.UnitsUnavailable)
		if b.NullReason != "" {
			fmt.Fprintf(w, "    rate unknown: %s\n", b.NullReason)
		}
		if b.InputConvention != "" {
			fmt.Fprintf(w, "    input convention: %s\n", b.InputConvention)
		}
	}
	for _, tag := range p.PerTag {
		fmt.Fprintf(w, "  tag %s  rate %s  units %d  unavailable %d\n",
			tag.Slug, cachePct(tag.Rate), tag.Rate.Units, tag.Rate.UnitsUnavailable)
	}

	s := p.Savings
	fmt.Fprintf(w, "savings  actual %s  shadow %s  card %s  cached %d  excluded_models %d  excluded_cached %d\n",
		cacheUSD(s.ActualUSD), cacheUSDReason(s.ShadowUSD, s.ShadowNullReason), s.RateCardVersion,
		s.CachedTokens, len(s.ExcludedModels), s.ExcludedCachedTokens)
	if s.ActualNullReason != "" {
		fmt.Fprintf(w, "  actual savings unknown: %s\n", s.ActualNullReason)
	}
	if len(s.ExcludedModels) > 0 {
		fmt.Fprintf(w, "  excluded (rate unknown): %s\n", strings.Join(s.ExcludedModels, ", "))
	}
	fmt.Fprintf(w, "  %s\n", s.Caption)

	f := p.Flapping
	fmt.Fprintf(w, "flapping  %d/%d sessions multi-provider  ratio %s  switches %d (%s)  precision %s  as_of %s\n",
		f.SessionsMultiProvider, f.SessionsTotal, fmtPctp(f.MultiRatioPct),
		f.SwitchesLowerBound, f.SwitchesLabel, f.Precision, fmtStringOr(f.GenerationsAsOf, "unknown"))
	if f.NullReason != "" {
		fmt.Fprintf(w, "  ratio unknown: %s\n", f.NullReason)
	}
	if f.Omitted != "" {
		fmt.Fprintf(w, "  omitted: %s\n", f.Omitted)
	}
	if f.SwitchesCaveat != "" {
		fmt.Fprintf(w, "  caveat: %s\n", f.SwitchesCaveat)
	}
	for _, row := range f.FirstSeen {
		fmt.Fprintf(w, "  first seen %s / %s on %s\n", row.Provider, row.Model, row.Day)
	}
	fmt.Fprintf(w, "  cold-heavy (floor %d output tokens, top %d)\n",
		f.ColdHeavy.FloorTokens, f.ColdHeavy.TopN)
	for _, row := range f.ColdHeavy.Rows {
		fmt.Fprintf(w, "    %s  %s  providers %s  rate %s  cached %s  uncached %s  output %s  %s\n",
			row.Key, row.Project, strings.Join(row.Providers, ","), fmtPctp(row.HitRatePct),
			cacheInt(row.Cached), cacheInt(row.Input), cacheInt(row.Output), row.Link)
	}
	fmt.Fprintf(w, "  below_floor %d  output_unknown %d  tokens_unknown %d  without_session %d\n",
		f.ColdHeavy.BelowFloor, f.ColdHeavy.OutputUnknown, f.ColdHeavy.TokensUnknown, f.ColdHeavy.RowsWithoutSession)
	fmt.Fprintf(w, "  %s\n", f.CandidatesNote)
}

func formatInstantText(t time.Time) string {
	if t.IsZero() {
		return "open"
	}
	return t.UTC().Format(time.RFC3339)
}

func cachePct(r derive.CacheHitRate) string {
	if r.Pct == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.4f%%", *r.Pct)
}

func cacheInt(v *int64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%d", *v)
}

func cacheUSD(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("$%.6f", *v)
}

func cacheUSDReason(v *float64, reason string) string {
	if v != nil {
		return cacheUSD(v)
	}
	if reason == "" {
		return "n/a"
	}
	return "n/a (" + reason + ")"
}
