// `tokenbadger session`: the drill's middle step (the ranked session list) and
// its target (one session's vitals) as an agent-readable view. Both emit the
// same envelope as GET /api/v1/sessions and /api/v1/sessions/{key}, from the
// same derive calls, so the CLI and the UI cannot disagree.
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

// sessionScan, sessionSubscriptions and sessionTagsPath are the seams the
// parity gate pins, the same shape briefScan's are.
var sessionScan = local.Scan

var sessionSubscriptions = costSubscriptions

var sessionTagsPath = func() string {
	durableDir := ""
	if _, cfg, err := config.EnsureUserConfig(); err == nil {
		durableDir = configuredDurableDir(cfg)
	}
	return tagsReadPath("", durableDir)
}

func printSessionHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger session [--key SESSIONKEY] [--grain GRAIN] [--at RFC3339] [--range 8h|24h|7d|30d|custom] [--since RFC3339] [--as-of RFC3339] [--project X] [--model X] [--provider X] [--tag X] [--card-version V] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Without --key: the additive sessions in scope ranked by blended cost")
	fmt.Fprintln(w, "(unknown last); --at keeps only the sessions active at that instant.")
	fmt.Fprintln(w, "With --key: one session's vitals — header, per-request timeline by grain,")
	fmt.Fprintln(w, "the lane tree, and the workflow runs it hosts. Vitals only: no prompt,")
	fmt.Fprintln(w, "response or transcript content. An unknown key is unknown_session.")
}

func runSession(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("session", flag.ContinueOnError)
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
	key := fs.String("key", "", "session key (the 24-hex key a payload carries)")
	grain := fs.String("grain", "", "request grain for the detail timeline")
	atStr := fs.String("at", "", "keep only sessions active at this instant (RFC3339)")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printSessionHelp(diag)
		return 1
	}
	if *help {
		printSessionHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printSessionHelp(diag)
		return 1
	}
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printSessionHelp(diag)
		return 1
	}
	at, err := parseAtParam(*atStr)
	if err != nil {
		fmt.Fprintf(diag, "%v\n", err)
		return 1
	}
	if *key != "" && !at.IsZero() {
		fmt.Fprintln(diag, "invalid flags: --at applies to the list, not --key")
		return 1
	}

	now := time.Now().UTC()
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printSessionHelp(diag)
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

	subs := sessionSubscriptions()
	card, err := pricing.ResolveOptionalCard(*cardVersion)
	if err != nil {
		fmt.Fprintf(diag, "invalid --card-version: %v\n", err)
		return 1
	}
	res := sessionScan(local.Options{
		Homes: sourceHomes(roots, *noDefaults, *project), NoDefaults: true,
		Since: scope.Since, AsOf: scope.AsOf, CacheDir: *cache, Revalidate: *full,
	})
	tagsPath := sessionTagsPath()

	if *key != "" {
		payload, resolved, code := buildSessionDetail(res, scope, scope.Since, scope.AsOf, card, subs, tagsPath, *key, *grain)
		if code != "" {
			fmt.Fprintln(diag, code)
			return 1
		}
		if *format == "text" {
			renderSessionDetailText(out, payload)
			return 0
		}
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if err := e.Encode(sessionDetailEnvelope(payload, res, scope, resolved, card, *key)); err != nil {
			fmt.Fprintln(diag, "output failed")
			return 1
		}
		return 0
	}

	payload, resolved, code := buildSessions(res, scope, scope.Since, scope.AsOf, card, subs, tagsPath, at)
	if code != "" {
		fmt.Fprintln(diag, code)
		return 1
	}
	if *format == "text" {
		renderSessionsText(out, payload)
		return 0
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(sessionListEnvelope(payload, res, scope, resolved, card, at)); err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return 0
}

// renderSessionsText prints the list the surface renders, with `unknown` for
// every null. It renders data; it never derives.
func renderSessionsText(w io.Writer, p derive.SessionsPayload) {
	if p.Empty {
		fmt.Fprintln(w, "No sessions in window.")
		return
	}
	fmt.Fprintf(w, "sessions (%d)  window %s..%s", len(p.Rows), p.Window.Since, p.Window.AsOf)
	if p.At != "" {
		fmt.Fprintf(w, "  active at %s", p.At)
	}
	fmt.Fprintln(w)
	for _, row := range p.Rows {
		fmt.Fprintf(w, "  %s  %s  %s  tokens %s  blended %s  %s\n",
			row.Key, row.Project, row.Started, fmtIntp(row.Tokens), fmtUSDp(row.Cost.Blended), row.Outcome)
	}
	if p.RowsWithoutSession > 0 {
		fmt.Fprintf(w, "  rows without a session key: %d\n", p.RowsWithoutSession)
	}
}

// renderSessionDetailText prints the vitals, one timeline group per grain.
func renderSessionDetailText(w io.Writer, p derive.SessionPayload) {
	h := p.Header
	fmt.Fprintf(w, "session %s  %s  %s..%s  grain %s\n", h.SessionKey, h.Project, h.Started, h.Ended, h.Grain)
	fmt.Fprintf(w, "  models %v\n", h.Models)
	fmt.Fprintf(w, "  tokens in %s out %s cache-read %s total %s\n",
		fmtIntp(h.Tokens.Input), fmtIntp(h.Tokens.Output), fmtIntp(h.Tokens.CacheRead), fmtIntp(h.Tokens.Total))
	fmt.Fprintf(w, "  cache %s cached %s input %s (%s)\n",
		fmtPctp(h.Cache.Pct), fmtIntp(h.Cache.Cached), fmtIntp(h.Cache.Input), h.Cache.Denominator)
	fmt.Fprintf(w, "  blended %s actual %s shadow %s\n",
		fmtUSDp(h.Cost.Blended), fmtUSDp(h.Cost.Actual), fmtUSDp(h.Cost.Shadow))
	if h.Cost.Blended == nil {
		fmt.Fprintf(w, "  cost unknown: %s\n", h.Cost.NullReason)
	}
	groups := map[string]int{}
	order := []string{}
	for _, row := range p.Requests {
		if _, ok := groups[row.Grain]; !ok {
			order = append(order, row.Grain)
		}
		groups[row.Grain]++
	}
	for _, grain := range order {
		fmt.Fprintf(w, "  requests on %s (%d)\n", grain, groups[grain])
		for _, row := range p.Requests {
			if row.Grain != grain {
				continue
			}
			timing := "timing n/a (grain)"
			if row.CompletedMS != nil {
				timing = fmt.Sprintf("%.0f ms", *row.CompletedMS)
			}
			fmt.Fprintf(w, "    %s  %s  %s  tokens %s  cache-read %s  %s\n",
				row.Time, row.Model, row.Provider, fmtIntp(row.Tokens), fmtIntp(row.CacheRead), timing)
		}
	}
	if len(p.Requests) == 0 {
		fmt.Fprintf(w, "  no per-request vitals on this grain in window\n")
	}
	for _, run := range p.WorkflowRuns {
		fmt.Fprintf(w, "  run %s  %s  agents %d  tokens %s  blended %s\n",
			run.RunKey, run.Project, run.Agents, fmtIntp(run.Tokens.Total), fmtUSDp(run.Cost.Blended))
	}
	for _, lane := range p.Lanes {
		fmt.Fprintf(w, "    lane %s  #%d  %s  tokens %s  blended %s  %s\n",
			lane.AgentKey, lane.AgentIndex, lane.Model, fmtIntp(lane.Tokens.Total),
			fmtUSDp(lane.Cost.Blended), lane.Outcome)
	}
	if len(p.UnattributedLanes) > 0 {
		fmt.Fprintf(w, "  %s (%d)\n", derive.UnattributedLabel, len(p.UnattributedLanes))
		for _, lane := range p.UnattributedLanes {
			fmt.Fprintf(w, "    lane %s  #%d  %s  tokens %s  blended %s  %s\n",
				lane.AgentKey, lane.AgentIndex, lane.Model, fmtIntp(lane.Tokens.Total),
				fmtUSDp(lane.Cost.Blended), lane.Outcome)
		}
	}
}
