// Architecture and invariants: docs/reference/performance-analytics.md
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

// Only this public capture-directory variable is consulted; no config or auth
// files are opened and collection never creates/enables the recorder.
func selectedPerformanceDirs(explicit homes) []string {
	if len(explicit) > 0 {
		return []string(explicit)
	}
	if dir := os.Getenv("PI_API_PERFORMANCE_DIR"); dir != "" {
		return []string{dir}
	}
	return nil
}

func printPerformanceHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger performance [--section speed|context|ttft|providers|matrix|wire|breakdown|cold-cache|all] [--grain sdk|tokstats|legacy_tokrate|core|or-upstream|ebpf_wire|all] [--model FAMILY] [--provider NAME] [--repo X] [--since RFC3339] [--as-of RFC3339] [--tag SLUG] [--format json|text] [--home PATH]... [--no-default-homes] [--performance-dir DIR]... [--cache-dir DIR] [--durable-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Speed analyses computed by the shared aggregation core over local")
	fmt.Fprintln(w, "evidence. Grains are never pooled: each section names its grain and")
	fmt.Fprintln(w, "client-derived boundary inline. providers/matrix read the durable")
	fmt.Fprintln(w, "upstream logs (switching + adherence + shares; timing + generation")
	fmt.Fprintln(w, "matrix cells, separate and labeled). Use --tag for regime windows.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  --section speed|context|ttft|providers|matrix|wire|breakdown|cold-cache|all")
	fmt.Fprintln(w, "                                 analysis section (default all)")
	fmt.Fprintln(w, "  --grain sdk|tokstats|legacy_tokrate|core|or-upstream|ebpf_wire|all")
	fmt.Fprintln(w, "                                 timing grain; never pooled (default all)")
	fmt.Fprintln(w, "  --model FAMILY                 exact model-family filter (explicit aliases)")
	fmt.Fprintln(w, "  --provider NAME                exact requested-provider filter")
	fmt.Fprintln(w, "  --repo X                       exact repo filter")
	fmt.Fprintln(w, "  --since RFC3339                inclusive lower time bound")
	fmt.Fprintln(w, "  --as-of RFC3339                inclusive upper time bound (default now)")
	fmt.Fprintln(w, "  --tag SLUG                     tag scope (comma separated); intersects the window")
	fmt.Fprintln(w, "  --format json|text             output format (default json)")
	fmt.Fprintln(w, "  --home PATH                    agent home (repeatable; overrides defaults)")
	fmt.Fprintln(w, "  --no-default-homes             skip default homes")
	fmt.Fprintln(w, "  --performance-dir DIR          existing absolute private core performance directory (repeatable; overrides PI_API_PERFORMANCE_DIR)")
	fmt.Fprintln(w, "  --cache-dir DIR                private accounting cache")
	fmt.Fprintln(w, "  --durable-dir DIR              durable directory holding upstream logs (default quota durable dir)")
	fmt.Fprintln(w, "  --revalidate                   reparse every file")
	fmt.Fprintln(w, "  --help                         show this help")
}

func runPerformance(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("performance", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	var performanceDirs homes
	fs.Var(&performanceDirs, "performance-dir", "existing absolute private core performance directory (repeatable; overrides PI_API_PERFORMANCE_DIR)")
	cache := fs.String("cache-dir", "", "private accounting cache")
	durableFlag := fs.String("durable-dir", "", "durable directory holding upstream logs")
	full := fs.Bool("revalidate", false, "reparse every file")
	section := fs.String("section", "all", "analysis section")
	grain := fs.String("grain", "all", "timing grain")
	model := fs.String("model", "", "exact model-family filter")
	providerName := fs.String("provider", "", "exact provider filter")
	repo := fs.String("repo", "", "exact repo filter")
	sinceStr := fs.String("since", "", "inclusive RFC3339 lower time bound")
	asOfStr := fs.String("as-of", "", "inclusive RFC3339 upper time bound")
	tagScope := fs.String("tag", "", "tag scope (comma separated); intersects the window")
	format := fs.String("format", "json", "json or text")
	help := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		printPerformanceHelp(diag)
		return 1
	}
	if *help {
		printPerformanceHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
		printPerformanceHelp(diag)
		return 1
	}
	validSections := map[string]bool{"speed": true, "context": true, "ttft": true, "providers": true, "matrix": true, "wire": true, "breakdown": true, "cold-cache": true, "all": true}
	if !validSections[*section] {
		fmt.Fprintf(diag, "invalid --section %q: want speed|context|ttft|providers|matrix|wire|breakdown|cold-cache|all\n", *section)
		printPerformanceHelp(diag)
		return 1
	}
	validGrains := map[string]bool{"sdk": true, "tokstats": true, "legacy_tokrate": true, "core": true, "or-upstream": true, "ebpf_wire": true, "all": true}
	if !validGrains[*grain] {
		fmt.Fprintf(diag, "invalid --grain %q: want sdk|tokstats|legacy_tokrate|core|or-upstream|ebpf_wire|all\n", *grain)
		printPerformanceHelp(diag)
		return 1
	}
	if *repo != "" && (*section == "wire" || *section == "breakdown" || *section == "cold-cache" || *grain == "ebpf_wire") {
		fmt.Fprintf(diag, "--repo is not supported with --section %s\n", *section)
		return 1
	}
	if *model != "" && (*section == "breakdown" || *section == "cold-cache") {
		fmt.Fprintf(diag, "--model is not supported with --section %s\n", *section)
		return 1
	}
	// (Era defaults resolve later: provider sections default to era2,
	// local sections to all. Validation happens at parse.)
	if *format != "json" && *format != "text" {
		fmt.Fprintf(diag, "invalid --format %q: want json|text\n", *format)
		printPerformanceHelp(diag)
		return 1
	}
	start, end, err := parseWindow(*sinceStr, *asOfStr)
	if err != nil {
		fmt.Fprintf(diag, "invalid time window: %v\n", err)
		printPerformanceHelp(diag)
		return 1
	}
	asOf := end
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	durableDir, _ := resolveCLIDurableDir(*durableFlag)
	if slugs := splitCSV(*tagScope); len(slugs) > 0 {
		records, _, err := tags.Load(tagsReadPath("", durableDir))
		if err != nil {
			fmt.Fprintf(diag, "tag store unreadable\n")
			return 1
		}
		from, to, unknown := tags.Window(tags.Current(records), slugs, start, asOf)
		if len(unknown) > 0 {
			fmt.Fprintf(diag, "unknown tag\n")
			return 1
		}
		start, asOf = from, to
	}
	// Provider sections render the default era2; local-only sections have no era view.
	providerEra := provider.Era2
	needLocal := (*section == "all" || *section == "speed" || *section == "context" || *section == "ttft") && *grain != "ebpf_wire"
	needProvider := (*section == "all" || *section == "providers" || *section == "matrix") && *grain != "ebpf_wire"
	needWire := *section == "wire" || *grain == "ebpf_wire" || *section == "all"
	needBreakdown := (*section == "breakdown" || *section == "all") && *grain != "ebpf_wire"
	needColdCache := (*section == "cold-cache" || *section == "all") && *grain != "ebpf_wire"
	eraForFilters := string(provider.EraAll)
	if needProvider {
		eraForFilters = string(providerEra)
	}
	// The upper scan bound stays open so AsOf-only filtering happens in
	// the core; the scan lower bound prunes file reads. Provider-only
	// sections skip the local scan entirely.
	var res local.Result
	if needLocal {
		res = local.Scan(local.Options{
			Homes:           hsForBreakdown(roots, *noDefaults),
			NoDefaults:      true,
			PerformanceDirs: selectedPerformanceDirs(performanceDirs),
			Since:           start,
			CacheDir:        *cache,
			Revalidate:      *full,
		})
	}
	up := derive.UpstreamInputs{Era: providerEra}
	if needProvider {
		up.Generations = provider.ReadGenerationsLog(durableDir)
		up.Timing = provider.ReadTimingLog(durableDir)
	}
	buildSection := *section
	buildGrain := *grain
	if *section == "wire" || *grain == "ebpf_wire" {
		buildSection = "speed"
		buildGrain = "all"
	}
	f := derive.Filter{Since: start, AsOf: asOf, Models: splitCSV(*model), Providers: splitCSV(*providerName), Projects: splitCSV(*repo), Grain: buildGrain}
	filters := map[string]string{"section": *section, "grain": *grain, "era": eraForFilters}
	if !start.IsZero() {
		filters["since"] = start.UTC().Format(time.RFC3339)
	}
	filters["as-of"] = asOf.UTC().Format(time.RFC3339)
	if *model != "" {
		filters["model"] = *model
	}
	if *providerName != "" {
		filters["provider"] = *providerName
	}
	if *repo != "" {
		filters["repo"] = *repo
	}
	var r derive.PerformanceReport
	if *section != "wire" && *section != "breakdown" && *section != "cold-cache" && *grain != "ebpf_wire" {
		r, err = derive.BuildPerformance(res, buildSection, f, filters, up)
		if err != nil {
			fmt.Fprintf(diag, "invalid filter: %v\n", err)
			printPerformanceHelp(diag)
			return 1
		}
	} else {
		r = derive.PerformanceReport{
			SchemaVersion: 2,
			Section:       *section,
			Filters:       filters,
		}
	}

	var wirePerf *ledger.WirePerfSummary
	if needWire {
		wp, err := loadWirePerfSummary(start, asOf, *providerName, *model)
		if err != nil {
			fmt.Fprintf(diag, "wire performance query failed: %v\n", err)
			return 1
		}
		if wp != nil && (*section == "wire" || *grain == "ebpf_wire" || wp.TotalRequests > 0) {
			wirePerf = wp
		} else if *section == "wire" {
			wirePerf = &ledger.WirePerfSummary{
				Grain:    "ebpf_wire",
				Boundary: "socket",
				Rows:     []ledger.WirePerfRow{},
			}
		}
	}

	var breakdown *ledger.SessionTimeBreakdownReport
	if needBreakdown {
		bd, err := loadEfficiencyBreakdown(start, asOf, *providerName)
		if err != nil {
			fmt.Fprintf(diag, "efficiency breakdown query failed: %v\n", err)
			return 1
		}
		if bd != nil && (*section == "breakdown" || bd.Sessions > 0) {
			breakdown = bd
		} else if *section == "breakdown" {
			empty := emptyEfficiencyBreakdown(start, asOf)
			breakdown = &empty
		}
	}

	var coldCache *ledger.ColdCacheReport
	if needColdCache {
		cc, err := loadColdCacheAttribution(start, asOf, *providerName)
		if err != nil {
			fmt.Fprintf(diag, "cold-cache attribution query failed: %v\n", err)
			return 1
		}
		if cc != nil && (*section == "cold-cache" || cc.Events > 0) {
			coldCache = cc
		} else if *section == "cold-cache" {
			empty := emptyColdCacheAttribution(start, asOf)
			coldCache = &empty
		}
	}

	if *format == "json" {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if wirePerf != nil || breakdown != nil || coldCache != nil {
			envelope := struct {
				derive.PerformanceReport
				Wire      *ledger.WirePerfSummary            `json:"wire,omitempty"`
				Breakdown *ledger.SessionTimeBreakdownReport `json:"breakdown,omitempty"`
				ColdCache *ledger.ColdCacheReport            `json:"cold_cache,omitempty"`
			}{PerformanceReport: r, Wire: wirePerf, Breakdown: breakdown, ColdCache: coldCache}
			if err := e.Encode(envelope); err != nil {
				fmt.Fprintln(diag, "output failed")
				return 1
			}
			return 0
		}
		if err := e.Encode(r); err != nil {
			fmt.Fprintln(diag, "output failed")
			return 1
		}
		return 0
	}
	renderPerformanceText(out, r)
	if wirePerf != nil {
		renderWirePerfText(out, *wirePerf)
	}
	if breakdown != nil {
		renderEfficiencyBreakdownText(out, *breakdown)
	}
	if coldCache != nil {
		renderColdCacheText(out, *coldCache)
	}
	return 0
}

func resolvePerfStateDir() string {
	var stateDir string
	if pPath, err := config.DefaultPath(); err == nil {
		if prof, err := config.Load(pPath); err == nil && prof.StateDir != "" {
			stateDir = prof.StateDir
		}
	}
	if stateDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			stateDir = filepath.Join(home, ".local", "state", "tokenbadger")
		}
	}
	return stateDir
}

func loadWirePerfSummary(since, asOf time.Time, providerFilter, modelFilter string) (*ledger.WirePerfSummary, error) {
	stateDir := resolvePerfStateDir()
	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cat, err := price.Load(nil)
	if err != nil {
		return nil, err
	}
	reader, err := ledger.OpenReadOnly(context.Background(), stateDir, cat)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var sinceMS, untilMS int64
	if !since.IsZero() {
		sinceMS = since.UnixMilli()
	}
	if !asOf.IsZero() {
		untilMS = asOf.UnixMilli() + 1
	}
	sum, err := reader.WirePerformanceSummary(context.Background(), sinceMS, untilMS, providerFilter, modelFilter)
	if err != nil {
		return nil, err
	}
	return &sum, nil
}

func emptyEfficiencyBreakdown(since, asOf time.Time) ledger.SessionTimeBreakdownReport {
	var sinceMS, untilMS int64
	if !since.IsZero() {
		sinceMS = since.UnixMilli()
	}
	if !asOf.IsZero() {
		untilMS = asOf.UnixMilli() + 1
	}
	return ledger.SessionTimeBreakdownReport{
		SinceMS:           sinceMS,
		UntilMS:           untilMS,
		IdleThresholdMS:   ledger.DefaultIdleThresholdMS,
		RetryBackoffMaxMS: ledger.DefaultRetryBackoffMaxMS,
		TimingSource:      "facts_only",
		BySession:         []ledger.SessionBreakdown{},
	}
}

func loadEfficiencyBreakdown(since, asOf time.Time, providerFilter string) (*ledger.SessionTimeBreakdownReport, error) {
	stateDir := resolvePerfStateDir()
	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cat, err := price.Load(nil)
	if err != nil {
		return nil, err
	}
	reader, err := ledger.OpenReadOnly(context.Background(), stateDir, cat)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var sinceMS, untilMS int64
	if !since.IsZero() {
		sinceMS = since.UnixMilli()
	}
	if !asOf.IsZero() {
		untilMS = asOf.UnixMilli() + 1
	}
	rep, err := reader.SessionTimeBreakdown(context.Background(), ledger.SessionTimeBreakdownOptions{
		SinceMS:  sinceMS,
		UntilMS:  untilMS,
		Provider: providerFilter,
	})
	if err != nil {
		return nil, err
	}
	return &rep, nil
}

func renderEfficiencyBreakdownText(w io.Writer, bd ledger.SessionTimeBreakdownReport) {
	fmt.Fprintln(w, "\n## Session wall-clock breakdown")
	fmt.Fprintf(w, "timing_source=%s wire_coverage=%s resource_coverage=%t sessions=%d events=%d\n",
		bd.TimingSource, perfPct(bd.MeasuredWireCoveragePct()), bd.ResourceCoverage, bd.Sessions, bd.Events)
	if bd.Sessions == 0 {
		fmt.Fprintln(w, "no sessions in window (percentages: —)")
		return
	}
	fmt.Fprintf(w, "active_ms=%d idle_ms=%d ttft=%s streaming=%s retry=%s local_exec=%s\n",
		bd.ActiveMS, bd.IdleMS,
		perfPct(bd.TTFTPct), perfPct(bd.StreamingPct), perfPct(bd.RetryPct), perfPct(bd.LocalExecPct))
	if bd.ResourceCoverage && bd.LocalComputeMS != nil && bd.LocalWaitMS != nil {
		fmt.Fprintf(w, "local_compute_ms=%d (%s) local_wait_ms=%d (%s)\n",
			*bd.LocalComputeMS, perfPct(bd.LocalComputePct), *bd.LocalWaitMS, perfPct(bd.LocalWaitPct))
	}
}

func perfPct(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", *v)
}

func emptyColdCacheAttribution(since, asOf time.Time) ledger.ColdCacheReport {
	var sinceMS, untilMS int64
	if !since.IsZero() {
		sinceMS = since.UnixMilli()
	}
	if !asOf.IsZero() {
		untilMS = asOf.UnixMilli() + 1
	}
	return ledger.ColdCacheReport{
		SinceMS:       sinceMS,
		UntilMS:       untilMS,
		TTLMS:         ledger.DefaultColdCacheTTLMS,
		MinWarmTokens: ledger.DefaultColdCacheMinWarmTokens,
		ByCause:       []ledger.ColdCacheCauseSummary{},
		TopSessions:   []ledger.ColdCacheSessionSummary{},
		TopWorkspaces: []ledger.ColdCacheWorkspaceSummary{},
	}
}

func loadColdCacheAttribution(since, asOf time.Time, providerFilter string) (*ledger.ColdCacheReport, error) {
	stateDir := resolvePerfStateDir()
	dbPath := filepath.Join(stateDir, "ledger.sqlite")
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cat, err := price.Load(nil)
	if err != nil {
		return nil, err
	}
	reader, err := ledger.OpenReadOnly(context.Background(), stateDir, cat)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var sinceMS, untilMS int64
	if !since.IsZero() {
		sinceMS = since.UnixMilli()
	}
	if !asOf.IsZero() {
		untilMS = asOf.UnixMilli() + 1
	}
	rep, err := reader.ColdCacheAttribution(context.Background(), ledger.ColdCacheOptions{
		SinceMS:  sinceMS,
		UntilMS:  untilMS,
		Provider: providerFilter,
		TTLMS:    ledger.DefaultColdCacheTTLMS,
		Top:      ledger.DefaultColdCacheTop,
	})
	if err != nil {
		return nil, err
	}
	return &rep, nil
}

func renderColdCacheText(w io.Writer, cc ledger.ColdCacheReport) {
	fmt.Fprintln(w, "\n## Cold-cache root-cause attribution")
	fmt.Fprintf(w, "events=%d rebuild_cost=$%.4f unpriced_events=%d ttl_ms=%d\n",
		cc.Events, cc.RebuildCostUSD, cc.UnpricedEvents, cc.TTLMS)
	if cc.Events == 0 {
		fmt.Fprintln(w, "no cold-cache events detected in window")
		return
	}
	for _, c := range cc.ByCause {
		fmt.Fprintf(w, "- %s: events=%d share=%.1f%% rebuild=$%.4f unpriced=%d\n",
			c.Cause, c.Events, c.SharePct, c.RebuildCostUSD, c.UnpricedEvents)
	}
	for _, s := range cc.TopSessions {
		fmt.Fprintf(w, "  session %s (%s, %s): events=%d rebuild=$%.4f top_cause=%s\n",
			s.SessionID, s.Harness, s.Workspace, s.Events, s.RebuildCostUSD, s.TopCause)
	}
	for _, ws := range cc.TopWorkspaces {
		fmt.Fprintf(w, "  workspace %s: events=%d rebuild=$%.4f top_cause=%s\n",
			ws.Workspace, ws.Events, ws.RebuildCostUSD, ws.TopCause)
	}
}

func renderWirePerfText(w io.Writer, wp ledger.WirePerfSummary) {
	fmt.Fprintf(w, "\n## Wire performance & retries (grain %s)\n", wp.Grain)
	fmt.Fprintf(w, "boundary: %s\n", wp.Boundary)
	fmt.Fprintf(w, "requests=%d ok=%d errors=%d (429=%d 5xx=%d) wasted_retry_ms=%d\n",
		wp.TotalRequests, wp.OKRequests, wp.ErrorRequests, wp.HTTP429Count, wp.HTTP5xxCount, wp.WastedRetryMS)
	for _, row := range wp.Rows {
		fmt.Fprintf(w, "- %s / %s: n=%d ok=%d err=%d (429=%d 5xx=%d) p50_ttft_ms=%s p95_ttft_ms=%s p50_dur_ms=%s tok_s=%s cache_hit=%s%%\n",
			row.Provider, row.Model, row.Requests, row.OKCount, row.ErrorCount,
			row.HTTP429Count, row.HTTP5xxCount,
			perfNum(row.P50TTFTMS), perfNum(row.P95TTFTMS), perfNum(row.P50DurationMS),
			perfNum(row.MeanOutputTokPerSec), perfNum(row.CacheHitPct))
	}
}

func perfNum(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.3f", *v)
}

func renderPerformanceText(w io.Writer, r derive.PerformanceReport) {
	fmt.Fprintf(w, "Performance section %s (schema v%d)\n", r.Section, r.SchemaVersion)
	for k, v := range r.Filters {
		fmt.Fprintf(w, "filter %s=%s\n", k, v)
	}
	since, asOf := r.Filters["since"], r.Filters["as-of"]
	if since == "" {
		since = "open"
	}
	if asOf == "" {
		asOf = "now"
	}
	fmt.Fprintf(w, "resolved window since=%s as-of=%s\n", since, asOf)
	if r.Speed != nil {
		fmt.Fprintln(w, "\n## Speed profile")
		if r.Speed.Status != "" && r.Speed.Status != "ok" {
			fmt.Fprintf(w, "grain view %s: %s\n", r.Speed.Status, r.Speed.Reason)
			for _, c := range r.Speed.Caveats {
				fmt.Fprintf(w, "caveat: %s\n", c)
			}
		} else {
			for _, c := range r.Speed.Coverage {
				fmt.Fprintf(w, "grain %s: %d timed / %d total, %d discarded-invalid; boundary %s\n", c.Grain, c.NTimed, c.NTotal, c.NDiscardedInvalid, c.Boundary)
			}
			if len(r.Speed.Rows) == 0 {
				fmt.Fprintln(w, "No timed rows. Loosen --since/--as-of or drop --model/--provider/--repo/--grain filters.")
			}
			for _, row := range r.Speed.Rows {
				status := ""
				if row.InsufficientN {
					status = " insufficient_n"
				}
				fmt.Fprintf(w, "- %s x %s [%s]: n=%d/%d timed%s; completion ms p50=%s p90=%s; first-content ms p50=%s p90=%s; output tok/s p50=%s p90=%s weighted=%s\n",
					row.ModelFamily, row.RequestedProvider, row.Grain, row.NTimed, row.NTotal, status,
					perfNum(row.CompletionMS.P50), perfNum(row.CompletionMS.P90),
					perfNum(row.FirstContentMS.P50), perfNum(row.FirstContentMS.P90),
					perfNum(row.OutputPerS.P50), perfNum(row.OutputPerS.P90), perfNum(row.TokenWeightedPerS))
			}
			for _, c := range r.Speed.Caveats {
				fmt.Fprintf(w, "caveat: %s\n", c)
			}
		}
	}
	if r.Context != nil {
		fmt.Fprintf(w, "\n## Context-size effect (bins %v)\n", r.Context.Bins)
		for _, c := range r.Context.Coverage {
			fmt.Fprintf(w, "grain %s: %d timed / %d total, %d discarded-invalid; boundary %s\n", c.Grain, c.NTimed, c.NTotal, c.NDiscardedInvalid, c.Boundary)
		}
		for _, c := range r.Context.Cohorts {
			fmt.Fprintf(w, "\n### %s x %s [%s]\n", c.ModelFamily, c.RequestedProvider, c.Grain)
			for _, b := range c.Bins {
				if b.InsufficientN {
					fmt.Fprintf(w, "- bin %s: n=%d insufficient_n\n", b.Bin, b.N)
					continue
				}
				fmt.Fprintf(w, "- bin %s: n=%d completion p50=%s tok/s p50=%s\n", b.Bin, b.N, perfNum(b.CompletionMSP50), perfNum(b.OutputPerSP50))
			}
			g := c.Regression
			fmt.Fprintf(w, "regression n=%d status=%s prefill_tax_ms_per_1k=%s output_ms_per_tok=%s marginal_tok_s=%s r2=%s spearman=%s\n",
				g.N, g.Status, perfNum(g.MSPer1KPromptTok), perfNum(g.MSPerOutputTok), perfNum(g.MarginalTokS), perfNum(g.RSquared), perfNum(g.SpearmanRho))
		}
		for _, c := range r.Context.Caveats {
			fmt.Fprintf(w, "caveat: %s\n", c)
		}
	}
	if r.TTFT != nil {
		fmt.Fprintln(w, "\n## TTFT decomposition")
		for _, g := range r.TTFT.Grains {
			if g.Status != "ok" {
				fmt.Fprintf(w, "grain %s: %s (%s)\n", g.Grain, g.Status, g.Reason)
				continue
			}
			fmt.Fprintf(w, "grain %s: %d timed / %d total, %d discarded-invalid\n", g.Grain, g.Coverage.NTimed, g.Coverage.NTotal, g.Coverage.NDiscardedInvalid)
			for _, row := range g.Rows {
				status := ""
				if row.InsufficientN {
					status = " insufficient_n"
				}
				fmt.Fprintf(w, "- %s x %s: n=%d%s; ttft ms p50=%s p90=%s; generation ms/tok p50=%s p90=%s; first-content share p50=%s\n",
					row.ModelFamily, row.RequestedProvider, row.NTimed, status,
					perfNum(row.TTFTMS.P50), perfNum(row.TTFTMS.P90),
					perfNum(row.GenMSPerOutputTok.P50), perfNum(row.GenMSPerOutputTok.P90), perfNum(row.FirstContentShare))
			}
		}
		for _, c := range r.TTFT.Caveats {
			fmt.Fprintf(w, "caveat: %s\n", c)
		}
	}
	if r.Providers != nil {
		p := r.Providers
		if p.Status != "ok" || p.Switching == nil {
			fmt.Fprintf(w, "\n## Providers: %s (%s)\n", p.Status, p.Reason)
			if p.Command != "" {
				fmt.Fprintf(w, "run: %s\n", p.Command)
			}
		} else {
			s := p.Switching
			fmt.Fprintf(w, "\n## Providers: ok (era %s, grain=openrouter-upstream)\n", s.Era)
			fmt.Fprintf(w, "sessions with multiple providers (order-free): %d\n", s.SessionsWithMultipleProviders)
			fmt.Fprintf(w, "sessions: %d\n", s.Sessions)
			switchNote := ""
			if s.SwitchesCaveat != "" {
				switchNote = " [" + s.SwitchesCaveat + "]"
			}
			fmt.Fprintf(w, "total switches: %d%s\n", s.TotalSwitches, switchNote)
			fmt.Fprintf(w, "switches/session: %.3f\n", s.SwitchesPerSession)
			fmt.Fprintf(w, "day-precision records: %d\n", s.DayPrecisionRecords)
			fmt.Fprintf(w, "spanning sessions (both eras): %d\n", s.SpanningSessions)
			fmt.Fprintf(w, "empty session ids (excluded): %d\n", s.EmptySessionCount)
			if s.Adherence.AdherenceRate == nil {
				fmt.Fprintln(w, "streamlake adherence: n/a (0/0 floor requests)")
			} else {
				fmt.Fprintf(w, "streamlake adherence: %.1f%% (%d/%d floor requests)\n",
					*s.Adherence.AdherenceRate*100.0, s.Adherence.StreamLakeCount, s.Adherence.TotalFloorRequests)
			}
			for _, c := range s.ProviderShare {
				fmt.Fprintf(w, "share %s %s %s: n=%d share=%.3f cost=$%.6f\n",
					c.Day, c.Model, c.Provider, c.N, c.Share, c.CostUSD)
			}
		}
	}
	if r.Matrix != nil {
		m := r.Matrix
		if m.Status != "ok" {
			fmt.Fprintf(w, "\n## Matrix: %s (%s)\n", m.Status, m.Reason)
			if m.Command != "" {
				fmt.Fprintf(w, "run: %s\n", m.Command)
			}
		} else {
			fmt.Fprintf(w, "\n## Matrix: ok (era %s; timing %s)\n", m.Era, provider.TimingAggregationNote)
			fmt.Fprintf(w, "excluded cutoff-day (%s) timing rows: %d, generations: %d\n",
				provider.CutoffDay, m.ExcludedCutoffDayRows, m.ExcludedCutoffDayGenerations)
			for _, c := range m.Cells {
				fmt.Fprintf(w, "- %s x %s [%s]\n", c.ModelFamily, c.Provider, c.Status)
				if c.Timing != nil {
					t := c.Timing
					fmt.Fprintf(w, "    timing [%s; %s]: throughput p50=%.3f (%s) ttft agg=%.3f (%s) requests=%d days=%d\n",
						t.Source, t.Aggregation, t.ThroughputP50, t.ThroughputMetric, t.TTFTAgg, t.TTFTMetric, t.Requests, t.DaysCovered)
					fmt.Fprintf(w, "    cache [%s; %s]: %s over %d/%d days\n",
						t.Source, provider.CacheHitRateNote, provider.FormatCacheHitRate(t.CacheHitRate), len(t.CacheDays), t.DaysCovered)
					for _, d := range t.CacheDays {
						fmt.Fprintf(w, "      day %s: %.1f%% (%d requests)\n", d.Day, d.CacheHitRate*100.0, d.Requests)
					}
				}
				if c.Generations != nil {
					g := c.Generations
					fmt.Fprintf(w, "    generations [%s]: n=%d share=%.3f cost=$%.6f\n",
						g.Source, g.N, g.RequestShare, g.CostUSD)
				}
				if ct := c.CacheTokens; ct != nil {
					fmt.Fprintf(w, "    cache tokens [%s]: cached=%d prompt=%d uncached=%d cached_share=%s records=%d unknown=%d days=%d\n",
						ct.Source, ct.CachedTokens, ct.PromptTokens, ct.UncachedPromptTokens,
						provider.FormatCachedShare(ct.CachedShare), ct.Records, ct.UnknownRecords, len(ct.Days))
					for _, d := range ct.Days {
						fmt.Fprintf(w, "      day %s: cached=%d prompt=%d uncached=%d\n",
							d.Day, d.CachedTokens, d.PromptTokens, d.UncachedPromptTokens)
					}
				} else if c.Generations == nil {
					fmt.Fprintf(w, "    cache tokens [%s]: unknown (no generations in this cell)\n",
						provider.CacheTokensNote)
				} else {
					fmt.Fprintf(w, "    cache tokens [%s]: unknown (%d generation record(s), none with trustworthy tokens_prompt and cached_tokens)\n",
						provider.CacheTokensNote, c.Generations.N)
				}
			}
		}
	}
	for _, c := range r.Caveats {
		fmt.Fprintf(w, "caveat: %s\n", c)
	}
}
