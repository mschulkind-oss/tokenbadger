// Architecture and invariants: docs/reference/performance-analytics.md
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/aggregate"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

// eraFlagReleases is the number of landed releases the retired --era flag is
// still accepted for. It decrements once per release that touches the flag and
// reaches 0 at removal; the web redirect notice uses the same two-release
// window (url_state.js LEGACY_NOTICE_RELEASES, PA-R6-4).
const eraFlagReleases = 2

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
	fmt.Fprintln(w, "usage: tokenbadger performance [--section speed|context|ttft|providers|matrix|all] [--grain sdk|tokstats|legacy_tokrate|core|or-upstream|all] [--model FAMILY] [--provider NAME] [--repo X] [--since RFC3339] [--as-of RFC3339] [--era era1|era2|all] [--format json|text] [--home PATH]... [--no-default-homes] [--cache-dir DIR] [--durable-dir DIR] [--revalidate]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Speed analyses computed by the shared aggregation core over local")
	fmt.Fprintln(w, "evidence. Grains are never pooled: each section names its grain and")
	fmt.Fprintln(w, "client-derived boundary inline. providers/matrix read the durable")
	fmt.Fprintln(w, "upstream logs (switching + adherence + shares; timing + generation")
	fmt.Fprintln(w, "matrix cells, separate and labeled). --era is deprecated: it warns")
	fmt.Fprintf(w, "for %d releases and is then removed; use --tag. Until then an explicit\n", eraFlagReleases)
	fmt.Fprintln(w, "non-all --era scopes the local sections as a time window (era2:")
	fmt.Fprintln(w, "since=cutoff, era1: as-of=cutoff) and filters the provider sections")
	fmt.Fprintln(w, "(default era2 there).")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  --section speed|context|ttft|providers|matrix|all")
	fmt.Fprintln(w, "                                 analysis section (default all)")
	fmt.Fprintln(w, "  --grain sdk|tokstats|legacy_tokrate|core|or-upstream|all")
	fmt.Fprintln(w, "                                 timing grain; never pooled (default all)")
	fmt.Fprintln(w, "  --model FAMILY                 exact model-family filter (explicit aliases)")
	fmt.Fprintln(w, "  --provider NAME                exact requested-provider filter")
	fmt.Fprintln(w, "  --repo X                       exact repo filter")
	fmt.Fprintln(w, "  --since RFC3339                inclusive lower time bound")
	fmt.Fprintln(w, "  --as-of RFC3339                inclusive upper time bound (default now)")
	fmt.Fprintf(w, "  --era era1|era2|all            deprecated, expires in %d releases: era view for\n", eraFlagReleases)
	fmt.Fprintln(w, "                                 providers/matrix (default era2 there, all elsewhere); use --tag")
	fmt.Fprintln(w, "  --format json|text             output format (default json)")
	fmt.Fprintln(w, "  --home PATH                    agent home (repeatable; overrides defaults)")
	fmt.Fprintln(w, "  --no-default-homes             skip default homes")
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
	era := fs.String("era", "", "deprecated: era1|era2|all; prefer --tag (the era control is removed, tag= replaces it)")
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
	validSections := map[string]bool{"speed": true, "context": true, "ttft": true, "providers": true, "matrix": true, "all": true}
	if !validSections[*section] {
		fmt.Fprintf(diag, "invalid --section %q: want speed|context|ttft|providers|matrix|all\n", *section)
		printPerformanceHelp(diag)
		return 1
	}
	validGrains := map[string]bool{"sdk": true, "tokstats": true, "legacy_tokrate": true, "core": true, "or-upstream": true, "all": true}
	if !validGrains[*grain] {
		fmt.Fprintf(diag, "invalid --grain %q: want sdk|tokstats|legacy_tokrate|core|or-upstream|all\n", *grain)
		printPerformanceHelp(diag)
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
	if slugs := splitCSV(*tagScope); len(slugs) > 0 {
		_, cfg, err := config.EnsureUserConfig()
		if err != nil {
			fmt.Fprintf(diag, "config unavailable\n")
			return 1
		}
		records, _, err := tags.Load(tagsReadPath("", configuredDurableDir(cfg)))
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
	// Era resolution: provider sections take --era as a view filter
	// (default era2); an explicit non-all --era also scopes the local
	// sections as a time window (era2 => since=cutoff, era1 => as-of=cutoff).
	providerEra := provider.Era2
	explicitEra := *era != ""
	if explicitEra {
		e, err := provider.ParseEraFilter(*era)
		if err != nil {
			fmt.Fprintf(diag, "invalid --era %q: want era1|era2|all\n", *era)
			printPerformanceHelp(diag)
			return 1
		}
		providerEra = e
		fmt.Fprintf(diag, "tokenbadger: --era is deprecated and expires in %d releases; use --tag\n", eraFlagReleases)
	}
	needLocal := *section == "all" || *section == "speed" || *section == "context" || *section == "ttft"
	needProvider := *section == "all" || *section == "providers" || *section == "matrix"
	if needLocal && explicitEra && providerEra != provider.EraAll {
		var err error
		start, asOf, err = aggregate.EraWindowForLocal(string(providerEra), start, asOf)
		if err != nil {
			fmt.Fprintf(diag, "invalid --era %q: want era1|era2|all\n", *era)
			printPerformanceHelp(diag)
			return 1
		}
	}
	// The era echo names the era the report renders, resolved once: an
	// explicit --era scopes the whole report, and provider sections render
	// the default era2 even when --era is absent. Local-only sections have
	// no era view, so they report all.
	eraForFilters := string(provider.EraAll)
	if explicitEra || needProvider {
		eraForFilters = string(providerEra)
	}
	// The upper scan bound stays open so AsOf-only filtering happens in
	// the core; the scan lower bound prunes file reads. Provider-only
	// sections skip the local scan entirely.
	var res local.Result
	if needLocal {
		res = local.Scan(local.Options{
			Homes: hsForBreakdown(roots, *noDefaults), NoDefaults: true,
			Since: start, CacheDir: *cache, Revalidate: *full,
		})
	}
	durableDir := *durableFlag
	if durableDir == "" {
		durableDir = quota.DefaultDurableDir()
	}
	up := aggregate.UpstreamInputs{Era: providerEra}
	if needProvider {
		up.Generations = provider.ReadGenerationsLog(durableDir)
		up.Timing = provider.ReadTimingLog(durableDir)
	}
	f := aggregate.SpeedFilter{Since: start, AsOf: asOf, Model: *model, Provider: *providerName, Repo: *repo, Grain: *grain}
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
	r, err := aggregate.BuildPerformance(res, *section, f, filters, up)
	if err != nil {
		fmt.Fprintf(diag, "invalid filter: %v\n", err)
		printPerformanceHelp(diag)
		return 1
	}
	if *format == "json" {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if err := e.Encode(r); err != nil {
			fmt.Fprintln(diag, "output failed")
			return 1
		}
		return 0
	}
	renderPerformanceText(out, r)
	return 0
}

func perfNum(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.3f", *v)
}

func renderPerformanceText(w io.Writer, r aggregate.PerformanceReport) {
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
