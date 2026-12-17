package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activitycli"
	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

// splitCSV is the scope flag form: comma-separated values, empty means all.
func splitCSV(v string) []string {
	out := []string{}
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// configuredDurableDir is the CLI's durable root via config.ResolveDurableDir.
func configuredDurableDir(cfg *config.UserConfig) string {
	dir, _ := config.ResolveDurableDir("", cfg)
	return dir
}

// resolveCLIDurableDir loads any existing user config (without creating one)
// and resolves the durable root and matched precedence step.
func resolveCLIDurableDir(flagVal string) (string, string) {
	var cfg *config.UserConfig
	if path, err := config.DefaultConfigPath(); err == nil {
		if loaded, err := config.LoadUserConfig(path); err == nil {
			cfg = loaded
		}
	}
	return config.ResolveDurableDir(flagVal, cfg)
}

type homes []string

func (h *homes) String() string { return fmt.Sprint([]string(*h)) }
func (h *homes) Set(s string) error {
	if s == "" {
		return errors.New("empty home")
	}
	*h = append(*h, s)
	return nil
}
func includeDefaultHomes(explicit homes, noDefaults bool) bool {
	return !noDefaults && len(explicit) == 0
}

func printRootHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  tokenbadger <command> [flags]

Offline token, spend, performance, and quota accounting for local coding agents.

Commands:
  spend         Billed spend table by project or model
  brief         Windowed spend, top projects, concurrency, and events
  report        Generate a local usage and cost report
  collect       Emit schema-3 offline request evidence
  ledger        Inspect and sync the SQLite usage ledger
  activity      Live read-only activity observation
  performance   Speed, context, TTFT, and provider analytics
  quota         Quota daemon, status, and plan correlation
  doctor        Check store health and configuration
  paths         Show resolved config, data, state, and cache paths
  web           Start the local web dashboard
  version       Print version information

More commands:
  agy, breakdown, cache, compare, config, coordination, insights, models,
  openrouter, pricing, profile, projects, requests, routes, run-summary, session,
  sources, tags, verdict

Flags:
  -h, --help      Show this help message and exit
  -V, --version   Show version information and exit

Examples:
  tokenbadger spend --days 7
  tokenbadger brief --range 24h --format text
  tokenbadger paths --json
  tokenbadger doctor --help

Run 'tokenbadger <command> --help' for command-specific flags.
`)
}

func run(args []string, out, diag io.Writer, reader provider.Reader) int {
	return runWithInput(args, os.Stdin, out, diag, reader)
}

func runWithInput(args []string, in io.Reader, out, diag io.Writer, reader provider.Reader) int {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		printRootHelp(out)
		return 0
	}
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-V" || args[0] == "version") {
		fmt.Fprintf(out, "tokenbadger %s\n", buildinfo.Version())
		return 0
	}
	if len(args) > 0 && args[0] == "compare" {
		return runCompare(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "collect" {
		return runCollect(args[1:], out, diag)
	}
	if len(args) > 0 && (args[0] == "requests" || args[0] == "sources") {
		return runRequests(args[1:], out, diag, args[0] == "sources")
	}
	if len(args) > 0 && args[0] == "routes" {
		return runRoutes(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "agy" {
		return runAGY(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "quota" {
		return runQuota(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "doctor" {
		return runDoctor(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "breakdown" {
		return runBreakdown(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "projects" {
		return runProjects(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "brief" {
		return runBrief(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "models" {
		return runModels(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "cache" {
		return runCache(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "coordination" {
		return runCoordination(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "session" {
		return runSession(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "performance" {
		return runPerformance(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "insights" {
		return runInsights(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "openrouter" {
		return runOpenRouter(args[1:], out, diag, reader)
	}
	if len(args) > 0 && args[0] == "web" {
		return runWeb(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "tags" {
		return runTags(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "spend" {
		return activitycli.RunSpend(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "ledger" {
		return activitycli.RunLedger(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "activity" {
		return activitycli.Run(args[1:], diag)
	}
	if len(args) > 0 && args[0] == "config" {
		return runConfig(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "paths" {
		return runPaths(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "profile" {
		return runProfile(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "pricing" {
		return runPricing(args[1:], out, diag)
	}
	if len(args) > 0 && args[0] == "verdict" {
		return runVerdict(args[1:], in, out, diag)
	}
	if len(args) > 0 && args[0] == "run-summary" {
		return runRunSummary(args[1:], out, diag)
	}
	if len(args) == 0 || args[0] != "report" {
		fmt.Fprintln(diag, "usage: tokenbadger collect | compare | report | spend | ledger | activity | requests | sources | routes | quota | agy | openrouter | web | config | paths | profile | pricing | verdict | tags | doctor | breakdown | projects | brief | models | cache | coordination | session | insights | performance | run-summary")
		return 1
	}
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var performanceDirs homes
	fs.Var(&performanceDirs, "performance-dir", "existing absolute private core performance directory (repeatable; overrides PI_API_PERFORMANCE_DIR)")
	performanceRepo := fs.String("performance-repo", "", "caller-assigned scope label for performance directories; not observed request origin")
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable)")
	noDefaults := fs.Bool("no-default-homes", false, "skip default homes")
	include := fs.Bool("providers", false, "fetch accounts")
	format := fs.String("format", "json", "json or text")
	path := fs.String("out", "", "atomic private output file")
	repo := fs.String("repo", "", "repo label")
	agent := fs.String("agent", "all", "agent or all")
	cache := fs.String("cache-dir", "", "private normalized cache")
	full := fs.Bool("revalidate", false, "reparse files")
	since := fs.String("since", "", "inclusive request lower bound")
	clock := fs.String("as-of", "", "UTC reporting time")
	showCost := fs.Bool("show-cost", false, "price the window with the pinned card and configured subscription capacity (token totals stay unfiltered)")
	cardVersion := fs.String("card-version", "", "pinned rate card version override for --show-cost (default: unified catalog)")
	tagScope := fs.String("tag", "", "tag scope for the cost block (comma separated); intersects the window")
	modelScope := fs.String("model", "", "model scope for the cost block (comma separated); token totals stay unfiltered")
	providerScope := fs.String("provider", "", "provider scope for the cost block (comma separated); token totals stay unfiltered")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *format != "json" && *format != "text" {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}
	now := time.Now().UTC()
	if *clock != "" {
		var err error
		now, err = time.Parse(time.RFC3339Nano, *clock)
		if err != nil {
			fmt.Fprintln(diag, "invalid as-of")
			return 1
		}
	}
	start, _, err := parseWindow(*since, now.Format(time.RFC3339Nano))
	if err != nil {
		fmt.Fprintln(diag, "invalid time window")
		return 1
	}
	valid := map[string]bool{"all": true, "pi": true, "claude": true, "claude-projects": true, "codex": true, "copilot": true, "gemini": true}
	if !valid[*agent] {
		return 1
	}
	filter := *agent
	if filter == "all" {
		filter = ""
	}
	hs := sourceHomes(roots, *noDefaults, *repo)
	cost := derive.CostOptions{
		Enabled:     *showCost,
		CardVersion: *cardVersion,
		Filter: derive.Filter{
			Since: start, AsOf: now,
			Projects: splitCSV(*repo), Models: splitCSV(*modelScope), Providers: splitCSV(*providerScope),
		},
	}
	if *showCost {
		_, cfg, err := config.EnsureUserConfig()
		if err != nil {
			fmt.Fprintln(diag, "config unavailable")
			return 1
		}
		cost.Subscriptions = cfg.Pricing.Subscriptions
		if slugs := splitCSV(*tagScope); len(slugs) > 0 {
			records, _, err := tags.Load(tagsReadPath("", configuredDurableDir(cfg)))
			if err != nil {
				fmt.Fprintln(diag, "tag store unreadable")
				return 1
			}
			from, to, unknown := tags.Window(tags.Current(records), slugs, cost.Filter.Since, cost.Filter.AsOf)
			if len(unknown) > 0 {
				fmt.Fprintln(diag, "unknown tag")
				return 1
			}
			cost.Filter.Since, cost.Filter.AsOf = from, to
		}
	}
	r, code := derive.BuildPriced(context.Background(), local.Options{PerformanceDirs: selectedPerformanceDirs(performanceDirs), PerformanceRepo: *performanceRepo, Repo: *repo, Homes: hs, NoDefaults: true, Since: start, AsOf: now, CacheDir: *cache, Revalidate: *full, Agent: filter}, *include, now, reader, cost)
	r.Scope.Defaults = includeDefaultHomes(roots, *noDefaults)
	if *path == "" {
		if err := derive.RenderReport(out, r, *format); err != nil {
			fmt.Fprintln(diag, "output failed")
			return 1
		}
		return code
	}
	dir := filepath.Dir(*path)
	f, err := os.CreateTemp(dir, ".usage-*")
	if err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		err = derive.RenderReport(f, r, *format)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), *path)
	}
	if err != nil {
		fmt.Fprintln(diag, "output failed")
		return 1
	}
	return code
}
func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, provider.Reader{})) }
