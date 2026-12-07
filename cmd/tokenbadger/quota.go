package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func runQuota(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		printQuotaHelp(diag)
		return 1
	}

	sub := args[0]
	subArgs := args[1:]

	reg, err := quota.NewRegistry("")
	if err != nil {
		fmt.Fprintf(diag, "error loading quota registry: %v\n", err)
		return 1
	}

	prober := quota.NewDefaultProber(reg.WindowMinutes)
	sessionIdx, _ := quota.NewSessionCache("")

	tracker, err := quota.NewTracker(reg, prober, sessionIdx)
	if err != nil {
		fmt.Fprintf(diag, "error initializing tracker: %v\n", err)
		return 1
	}

	_, userCfg, _ := config.EnsureUserConfig()
	if userCfg != nil && userCfg.OpenRouter.AutoSync {
		interval := time.Duration(userCfg.OpenRouter.SyncIntervalMinutes) * time.Minute
		if interval <= 0 {
			interval = 15 * time.Minute
		}
		autoSyncer := provider.NewAutoSyncer(provider.SyncOptions{
			DurableDir: reg.DurableDir(),
			Reconcile:  userCfg.OpenRouter.ReconcileOnSync,
		}, interval)
		tracker.RegisterPeriodicTask("openrouter_sync", interval, func(ctx context.Context) {
			autoSyncer.SyncAsync(ctx, false)
		})

		// Also register periodic endpoint monitoring for deepseek-v4.1-flash-1017
		endpointsDir := reg.DurableDir()
		if envDir := os.Getenv("YOLO_DURABLE_DIR"); envDir != "" {
			endpointsDir = envDir
		}
		tracker.RegisterPeriodicTask("openrouter_endpoints", interval, func(ctx context.Context) {
			apiKey, _ := provider.ResolveOpenRouterKeys(os.Getenv)
			client := &http.Client{Timeout: 20 * time.Second}
			_, _, _ = provider.PollAndRecordEndpoints(ctx, client, "https://openrouter.ai", "deepseek/deepseek-v4.1-flash-1017", apiKey, endpointsDir)
		})
	}

	switch sub {
	case "status", "probe":
		return runQuotaStatus(subArgs, out, diag, reg, prober)
	case "watch":
		return runQuotaWatch(subArgs, out, diag, tracker)
	case "edges":
		return runQuotaEdges(subArgs, out, diag, tracker)
	case "resets":
		return runQuotaResets(subArgs, out, diag, reg.DurableDir())
	case "correlate":
		return runQuotaCorrelate(subArgs, out, diag, tracker)
	case "record-tier":
		return runQuotaRecordTier(subArgs, out, diag, tracker)
	case "backfill":
		return runQuotaBackfill(subArgs, out, diag, tracker)
	case "analyze", "regression":
		return runQuotaAnalyze(subArgs, out, diag, tracker)
	case "cache-lifetime", "cache-lifetimes", "cache":
		return runQuotaCacheLifetime(subArgs, out, diag, sessionIdx)
	case "plans":
		return runQuotaPlans(subArgs, out, diag, reg)
	case "service":
		return runQuotaService(subArgs, out, diag)
	case "help", "--help", "-h":
		if len(subArgs) > 0 && isMetamuseHelpTarget(subArgs[0]) {
			printMetamuseHelp(out)
			return 0
		}
		printQuotaHelp(out)
		return 0
	case "metamuse":
		if len(subArgs) > 0 && (subArgs[0] == "help" || subArgs[0] == "--help" || subArgs[0] == "-h") {
			printMetamuseHelp(out)
			return 0
		}
		printMetamuseHelp(out)
		return 0
	default:
		fmt.Fprintf(diag, "unknown quota subcommand: %q\n", sub)
		printQuotaHelp(diag)
		return 1
	}
}

func isMetamuseHelpTarget(s string) bool {
	switch strings.ToLower(s) {
	case "metamuse", "metamuse-coder", "mimo", "meta":
		return true
	default:
		return false
	}
}

func printQuotaHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger quota <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  status [--plan ID] [--json]         Query live zero-token quota across active plans")
	fmt.Fprintln(w, "  watch  [--interval SECS] [--no-probe-debug]  Run foreground daemon watching quota and logging edges")
	fmt.Fprintln(w, "  edges  [--limit N] [--plan ID]      Show recorded monotonic quota transitions")
	fmt.Fprintln(w, "  resets [--plan ID] [--since T]      Show windows that reset before the instant they announced")
	fmt.Fprintln(w, "  correlate [--plan ID] [--era TIER]  Correlate recorded edges with session token consumption")
	fmt.Fprintln(w, "  record-tier --plan ID --tier NAME   Append a plan-tier transition to <db_dir>/plan_eras.jsonl")
	fmt.Fprintln(w, "  backfill [--plan ID] [--out PATH]   Re-derive token attribution for recorded edges (non-destructive; writes the artifact the edges API reads, default <db_dir>/edge_attribution.json)")
	fmt.Fprintln(w, "  analyze   [--plan ID] [--json]      Run empirical multi-model regression with error bars")
	fmt.Fprintln(w, "  cache-lifetime [--vendor ID]        Analyze empirical prompt cache half-life and decay intervals")
	fmt.Fprintln(w, "  plans  [--enable ID] [--disable ID] List, enable, or disable quota plans")
	fmt.Fprintln(w, "  service [install|uninstall|status|cat]  Manage host systemd user service")
	fmt.Fprintln(w, "  help [metamuse]                     Show general quota help or Metamuse setup guide")
}

func printMetamuseHelp(w io.Writer) {
	fmt.Fprintln(w, "Meta Muse Coder / Mimo Quota Tracking Guide")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "OVERVIEW:")
	fmt.Fprintln(w, "  Tokenbadger tracks live zero-token quota and edge transitions for Meta Muse Coder")
	fmt.Fprintln(w, "  (metamuse-coder / Mimo) subscription plans without burning API tokens.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "AUTHENTICATION & RESOLUTION ORDER:")
	fmt.Fprintln(w, "  Tokenbadger resolves credentials and live telemetry in the following order:")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  1. Pi Agent Auth (~/.pi/agent/auth.json):")
	fmt.Fprintln(w, "     - Scans ~/.pi/agent/auth.json and /ctx/.pi/agent/auth.json for \"metamuse\",")
	fmt.Fprintln(w, "       \"meta\", \"meta-muse\", or \"mimo\" provider credentials.")
	fmt.Fprintln(w, "     - Supports both string tokens and object formats:")
	fmt.Fprintln(w, "       { \"metamuse\": { \"apiKey\": \"meta-sec-...\" } }")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  2. Dedicated Quota & Telemetry Files:")
	fmt.Fprintln(w, "     - File specified by $METAMUSE_QUOTA_FILE")
	fmt.Fprintln(w, "     - Project durable directory: .yolo/durable/metamuse_quota.json")
	fmt.Fprintln(w, "     - User configuration: ~/.config/metamuse/quota.json")
	fmt.Fprintln(w, "     - Pi agent auth store: ~/.pi/agent/auth/metamuse_quota.json")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  3. Environment Variables:")
	fmt.Fprintln(w, "     - METAMUSE_API_KEY: Meta Muse API key")
	fmt.Fprintln(w, "     - METAMUSE_TOKEN: Bearer token or session token")
	fmt.Fprintln(w, "     - METAMUSE_QUOTA_FILE: Explicit path to custom quota telemetry file")
	fmt.Fprintln(w, "     - METAMUSE_API_URL: Custom endpoint URL (default: https://api.metamuse.ai/v1/user/quota)")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "PI CODING AGENT WIRE CAPTURE:")
	fmt.Fprintln(w, "  When executing tasks in Pi coding agent (@earendil-works/pi-coding-agent),")
	fmt.Fprintln(w, "  install the wire capture extension:")
	fmt.Fprintln(w, "    extensions/metamuse-quota-capture.ts")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  This extension listens to after_provider_response for Meta/Muse responses,")
	fmt.Fprintln(w, "  extracts wire rate-limit headers (x-ratelimit-*), and atomically writes state to:")
	fmt.Fprintln(w, "    .yolo/durable/metamuse_quota.json")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "QUOTA FILE SCHEMA:")
	fmt.Fprintln(w, "  {")
	fmt.Fprintln(w, "    \"used_percent\": 34.5,")
	fmt.Fprintln(w, "    \"plan_type\": \"mimo-coder\",")
	fmt.Fprintln(w, "    \"window_minutes\": 300,")
	fmt.Fprintln(w, "    \"resets_at\": \"2026-10-13T08:00:00Z\",")
	fmt.Fprintln(w, "    \"resets_in\": \"4h 26m\"")
	fmt.Fprintln(w, "  }")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "USEFUL COMMANDS:")
	fmt.Fprintln(w, "  tokenbadger quota status --plan metamuse-coder   Check live quota status")
	fmt.Fprintln(w, "  tokenbadger quota watch --interval 30           Watch quota and log transitions")
	fmt.Fprintln(w, "  tokenbadger quota edges --plan metamuse-coder   Inspect recorded edge transitions")
	fmt.Fprintln(w, "  tokenbadger doctor                              Verify prober and auth discovery")
}

func runQuotaStatus(args []string, out, diag io.Writer, reg *quota.Registry, prober quota.Prober) int {
	fs := flag.NewFlagSet("quota status", flag.ContinueOnError)
	planFlag := fs.String("plan", "", "filter to specific plan ID")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	if fs.Parse(args) != nil {
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var targets []*quota.Plan
	var excludedPlans []*quota.Plan
	excludedConfig := ""
	targetPlan := *planFlag
	if targetPlan == "" && len(fs.Args()) > 0 {
		targetPlan = fs.Args()[0]
	}
	if targetPlan != "" {
		p, ok := reg.Get(targetPlan)
		if !ok {
			fmt.Fprintf(diag, "plan %q not found\n", targetPlan)
			return 1
		}
		targets = []*quota.Plan{p}
	} else {
		split := quota.PlanCollectionFor(reg.EnabledPlans())
		targets = split.Collectable
		excludedPlans = split.Excluded
		excludedConfig = split.ConfigSource
	}

	if len(targets) == 0 {
		if len(excludedPlans) > 0 {
			fmt.Fprintf(diag, "no active plans enabled: every registry-enabled plan (%d) is excluded by the ai-usagebar config (%s): [%s]\n",
				len(excludedPlans), excludedConfig, strings.Join(planIDs(excludedPlans), ", "))
			fmt.Fprintln(diag, aiUsageBarExclusionFix(excludedConfig))
			// EnabledPlans() is the registry-enabled set, so a plan disabled in
			// the registry is in neither half of the split. Name that second,
			// independently fixable cause instead of hiding it behind the
			// config exclusion.
			if locallyDisabled := registryDisabledPlanIDs(reg, excludedPlans); len(locallyDisabled) > 0 {
				fmt.Fprintf(diag, "%d other plan(s) are disabled in the local registry ([%s]); use 'tokenbadger quota plans --enable <id>' for those\n",
					len(locallyDisabled), strings.Join(locallyDisabled, ", "))
			}
		} else {
			fmt.Fprintln(diag, "no active plans enabled in the local registry; use 'tokenbadger quota plans --enable <id>'")
		}
		return 1
	}

	type planStatus struct {
		Plan     string               `json:"plan"`
		Name     string               `json:"name"`
		Snapshot *quota.QuotaSnapshot `json:"snapshot,omitempty"`
		Error    string               `json:"error,omitempty"`
	}

	var cachedState *quota.TrackerState
	if st, err := quota.LoadTrackerState(reg.DurableDir()); err == nil && st != nil {
		cachedState = st
	}
	// Collapse legacy aliases (muse-code/muse) onto the registered plan id so
	// status reads the freshest reading for the one subscription.
	var cachedSnaps map[string]*quota.QuotaSnapshot
	if cachedState != nil {
		cachedSnaps = quota.CanonicalSnapshotMap(cachedState.LastSnapshots)
	}

	var results []planStatus
	for _, p := range targets {
		snap, err := prober.Probe(ctx, p)
		if (err != nil || snap == nil) && cachedSnaps != nil {
			if bestSnap, ok := cachedSnaps[p.ID]; ok && bestSnap != nil {
				snap = cachedSnapshotForStatus(bestSnap)
				err = nil
			}
		}
		status := planStatus{
			Plan:     p.ID,
			Name:     p.Name,
			Snapshot: snap,
		}
		if err != nil {
			status.Error = err.Error()
		}
		results = append(results, status)
	}

	if *jsonFlag {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}

	fmt.Fprintf(out, "%-18s | %-10s | %-12s | %-25s | %s\n", "PLAN", "QUOTA/BAL", "WINDOW", "RESET / DETAIL", "SOURCE")
	fmt.Fprintln(out, "-------------------+------------+--------------+---------------------------+-------------------")
	for _, r := range results {
		if r.Error != "" {
			fmt.Fprintf(out, "%-18s | ERROR      | %-12s | %-25s | %s\n", r.Plan, "-", r.Error, "-")
			continue
		}
		s := r.Snapshot
		win := "-"
		if s.WindowMinutes > 0 {
			win = fmt.Sprintf("%dm (%dh)", s.WindowMinutes, s.WindowMinutes/60)
		}
		resetStr := s.ResetsIn
		if resetStr == "" && s.ResetsAt != nil {
			resetStr = s.ResetsAt.Format("15:04:05 UTC")
		}
		if resetStr == "" {
			resetStr = "-"
		}
		// A live probe can itself return a row that is not a quota reading (a
		// probe-failure sentinel, or a bare percent with no window identity):
		// used_percent is then a zero value, not a measurement. Say so instead
		// of printing a measured 0.0%; a genuine 0% is a reading and keeps its
		// number.
		quotaVal := fmt.Sprintf("%6.1f%%", s.UsedPercent)
		if !quota.IsQuotaReading(s) {
			quotaVal = "unknown"
		} else if s.BalanceUSD != nil {
			quotaVal = fmt.Sprintf("$%.2f", *s.BalanceUSD)
		}
		fmt.Fprintf(out, "%-18s | %-10s | %-12s | %-25s | %s\n", r.Plan, quotaVal, win, resetStr, s.Source)
	}
	if len(excludedPlans) > 0 {
		// Same clause doctor's Plan Registry carries, so both surfaces agree
		// about which plans are known but not collected, plus the fix that
		// clause leaves implicit. Written to stderr so stdout stays the plan
		// table machine consumers read.
		fmt.Fprintf(diag, "excluded by ai-usagebar config (%s): [%s]\n", excludedConfig, strings.Join(planIDs(excludedPlans), ", "))
		fmt.Fprintln(diag, aiUsageBarExclusionFix(excludedConfig))
	}
	return 0
}

// planIDs renders plan ids as the comma-separated list the quota surfaces use.
func planIDs(plans []*quota.Plan) []string {
	names := make([]string, 0, len(plans))
	for _, p := range plans {
		names = append(names, p.ID)
	}
	return names
}

// aiUsageBarExclusionFix is the actionable half of every "excluded by the
// ai-usagebar config" message. A plan the ai-usagebar config does not enable is
// not collected whatever the local registry says: enabling it there is the fix,
// because 'tokenbadger quota plans' only toggles that local registry and cannot
// override the gate (advice to run it again for an excluded vendor is the loop
// this message exists to stop). configSource is the resolved config file, so the
// operator edits the file that actually decided the exclusion.
func aiUsageBarExclusionFix(configSource string) string {
	where := "the ai-usagebar config"
	if configSource != "" {
		where = configSource
	}
	return "To collect them, enable the vendor(s) in " + where +
		" (a vendor absent from it, or with enabled = false, is not collected) or remove them from its excluded set;" +
		" the local registry toggle 'tokenbadger quota plans' cannot override the ai-usagebar gate"
}

// registryDisabledPlanIDs lists the locally disabled plans that the collection
// split cannot mention: it starts from EnabledPlans(), so a plan disabled in the
// local registry is absent from both the collectable and the excluded half.
// Without this list a message about the config exclusion would hide a second,
// independently fixable cause.
func registryDisabledPlanIDs(reg *quota.Registry, excluded []*quota.Plan) []string {
	if reg == nil {
		return nil
	}
	excludedIDs := make(map[string]struct{}, len(excluded))
	for _, p := range excluded {
		if p != nil {
			excludedIDs[p.ID] = struct{}{}
		}
	}
	var ids []string
	for _, p := range reg.List() {
		if p == nil || p.Enabled {
			continue
		}
		if _, doubled := excludedIDs[p.ID]; doubled {
			continue
		}
		ids = append(ids, p.ID)
	}
	return ids
}

func runQuotaWatch(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	_, userCfg, _ := config.EnsureUserConfig()
	defaultWebPort := config.DefaultPort
	defaultWebHost := config.DefaultHost
	webEnabled := true
	if userCfg != nil {
		if userCfg.Web.Port > 0 {
			defaultWebPort = userCfg.Web.Port
		}
		if userCfg.Web.Host != "" {
			defaultWebHost = userCfg.Web.Host
		}
	}

	fs := flag.NewFlagSet("quota watch", flag.ContinueOnError)
	interval := fs.Int("interval", 30, "polling interval in seconds")
	web := fs.Bool("web", webEnabled, "serve embedded web dashboard in background")
	port := fs.Int("web-port", defaultWebPort, "port for embedded web dashboard (0 to disable)")
	host := fs.String("web-host", defaultWebHost, "host interface for embedded web dashboard")
	noProbeDebug := fs.Bool("no-probe-debug", false, "disable verbose per-probe debug log")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	if !tracker.Registry().ConfigExists() {
		fmt.Fprintf(diag, "error: missing quota config %q: an unnamed plan set is a configuration error\n", tracker.Registry().ConfigPath())
		return 1
	}

	if err := tracker.AcquireRecorderLock(); err != nil {
		fmt.Fprintf(diag, "error acquiring quota recorder lock: %v\n", err)
		return 1
	}
	defer func() {
		_ = tracker.ReleaseRecorderLock()
	}()

	var webServer *http.Server
	if *web && *port > 0 {
		webAddr := fmt.Sprintf("%s:%d", *host, *port)
		handler := NewWebHandler(WebServerOptions{
			Host:             *host,
			Port:             *port,
			WatchIntervalSec: *interval,
			Registry:         tracker.Registry(),
			SessionCache:     tracker.SessionIndex(),
		})
		webServer = &http.Server{
			Addr:    webAddr,
			Handler: handler,
		}
		go func() {
			if err := webServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintf(diag, "embedded web server error: %v\n", err)
			}
		}()
		fmt.Fprintf(out, "🦡 Embedded web dashboard listening on http://%s\n", webAddr)
	}

	// The poll cadence defines a stale comparison base (>3x interval flags a
	// restart-with-age), so the tracker must know the watch interval.
	tracker.SetPollInterval(time.Duration(*interval) * time.Second)
	tracker.SetProbeDebugEnabled(!*noProbeDebug)

	fmt.Fprintf(out, "tokenbadger build %s\n", buildinfo.Version())
	fmt.Fprintf(out, "Starting quota watcher daemon (interval: %ds)...\n", *interval)
	fmt.Fprintf(out, "Logging telemetry to %s and edges to %s\n", tracker.TelemetryLogPath(), tracker.EdgesLogPath())
	if *noProbeDebug {
		fmt.Fprintln(out, "Probe debug log disabled (--no-probe-debug)")
	} else {
		fmt.Fprintf(out, "Logging verbose probe debug to %s\n", tracker.ProbeDebugLogPath())
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	ticker := time.NewTicker(time.Duration(*interval) * time.Second)
	defer ticker.Stop()

	sessionIdx := tracker.SessionIndex()
	roots := config.ResolveSessionRoots(userCfg)
	scanRoot := func(root string) (reused, parsed int, err error) {
		if sessionIdx == nil {
			return 0, 0, nil
		}
		// ScanRoots is incremental (unchanged files are reused by
		// mtime/size), so rescanning before every tick keeps the index
		// warm enough that edge windows never miss freshly written turns.
		return sessionIdx.ScanRoots([]string{root})
	}

	// Warm the session token index before the first tick so the first
	// recorded edges already carry per-edge token totals. Report every
	// resolved root once at startup — its existence and the files it
	// contributed — because a missing or misconfigured root is otherwise a
	// silent hole in every edge's token totals.
	scanRoots := make([]string, 0, len(roots))
	explicitRoots := config.SessionRootsOrigin(userCfg) != config.RootsOriginDefault
	fmt.Fprintf(out, "Session scan roots (%d configured):\n", len(roots))
	for _, r := range roots {
		if !r.Exists {
			if explicitRoots {
				fmt.Fprintf(diag, "error: configured session root missing: %s\n", r.Path)
				fmt.Fprintf(out, "  %s: MISSING [configured]\n", r.Path)
			} else {
				fmt.Fprintf(out, "  %s: absent [default]\n", r.Path)
			}
			continue
		}
		scanRoots = append(scanRoots, r.Path)
		reused, parsed, err := scanRoot(r.Path)
		if err != nil {
			fmt.Fprintf(diag, "session scan failed for %s: %v\n", r.Path, err)
			fmt.Fprintf(out, "  %s: exists, scan error (see diagnostics)\n", r.Path)
			continue
		}
		fmt.Fprintf(out, "  %s: exists, %d files reused, %d parsed\n", r.Path, reused, parsed)
	}
	if sessionIdx != nil {
		if err := sessionIdx.Save(); err != nil {
			fmt.Fprintf(diag, "session cache save failed: %v\n", err)
		}
	}

	refreshSessions := func() {
		if sessionIdx == nil {
			return
		}
		for _, root := range scanRoots {
			if _, _, err := scanRoot(root); err != nil {
				fmt.Fprintf(diag, "session scan failed for %s: %v\n", root, err)
			}
		}
		if err := sessionIdx.Save(); err != nil {
			fmt.Fprintf(diag, "session cache save failed: %v\n", err)
		}
	}

	// Initial tick
	if edges, err := tracker.Tick(context.Background()); err == nil {
		for _, e := range edges {
			if e.DeltaPercent != 0 {
				fmt.Fprintf(out, "EDGE DETECTED: [%s] %.1f%% -> %.1f%% (Δ%+.1f%%)\n", e.Plan, e.FromPercent, e.ToPercent, e.DeltaPercent)
			} else if e.FromBalanceUSD != nil && e.ToBalanceUSD != nil && e.DeltaUSD != nil {
				fmt.Fprintf(out, "BALANCE EDGE DETECTED: [%s] $%.2f -> $%.2f (Δ$%+.2f)\n", e.Plan, *e.FromBalanceUSD, *e.ToBalanceUSD, *e.DeltaUSD)
			}
		}
		reportProbeFailures(diag, tracker.LastTickSummary())
	}

	for {
		select {
		case <-sigCh:
			fmt.Fprintln(out, "Stopping quota watcher daemon.")
			if webServer != nil {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = webServer.Shutdown(shutdownCtx)
			}
			return 0
		case <-ticker.C:
			refreshSessions()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			edges, err := tracker.Tick(ctx)
			cancel()
			if err != nil {
				fmt.Fprintf(diag, "tick error: %v\n", err)
				continue
			}
			for _, e := range edges {
				if e.DeltaPercent != 0 {
					fmt.Fprintf(out, "EDGE DETECTED: [%s] %.1f%% -> %.1f%% (Δ%+.1f%%) in %.1fs\n", e.Plan, e.FromPercent, e.ToPercent, e.DeltaPercent, e.DurationSecs)
				} else if e.FromBalanceUSD != nil && e.ToBalanceUSD != nil && e.DeltaUSD != nil {
					fmt.Fprintf(out, "BALANCE EDGE DETECTED: [%s] $%.2f -> $%.2f (Δ$%+.2f) in %.1fs\n", e.Plan, *e.FromBalanceUSD, *e.ToBalanceUSD, *e.DeltaUSD, e.DurationSecs)
				}
			}
		}
	}
}

// reportProbeFailures makes a broken probe loud at watcher start-up. Tick
// stays green by contract even when every probe fails, so without this the
// first failure would be invisible until someone read the gap/debug logs. It
// names each failed plan with its redacted error (which now carries the tool's
// stderr) and the resolved ai-usagebar config path, so a bad config.toml is
// diagnosed in one line (the 2026-10-16 metamuse outage shape).
func reportProbeFailures(diag io.Writer, sum quota.TickSummary) {
	if len(sum.GapWriteErrors) > 0 {
		fmt.Fprintf(diag, "⚠️  quota_gaps.jsonl write error(s): %s\n", strings.Join(sum.GapWriteErrors, "; "))
	}
	if sum.Failed == 0 {
		return
	}
	fmt.Fprintf(diag, "⚠️  quota probe preflight: %d of %d plan probe(s) failed\n", sum.Failed, sum.Total)
	for _, f := range sum.Failures {
		fmt.Fprintf(diag, "    %s\n", f)
	}
	if cfg := quota.FindAIUsageBarConfigFile(); cfg != "" {
		fmt.Fprintf(diag, "    ai-usagebar config: %s\n", cfg)
	}
	fmt.Fprintln(diag, "    Full probe output: quota_probe_debug.jsonl; failure markers: quota_gaps.jsonl")
}

func runQuotaEdges(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	fs := flag.NewFlagSet("quota edges", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "maximum number of edges to show")
	plan := fs.String("plan", "", "filter to plan ID")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	if fs.Parse(args) != nil {
		return 1
	}

	edges, err := tracker.ReadEdges(*limit, *plan)
	if err != nil {
		fmt.Fprintf(diag, "failed reading edges: %v\n", err)
		return 1
	}

	if len(edges) == 0 {
		fmt.Fprintln(out, "No edges recorded yet.")
		return 0
	}

	if *jsonFlag {
		b, _ := json.MarshalIndent(edges, "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}

	fmt.Fprintf(out, "%-20s | %-16s | %-14s | %-10s | %s\n", "TIME (UTC)", "PLAN", "TRANSITION", "DURATION", "TOKENS OBSERVED")
	fmt.Fprintln(out, "---------------------+------------------+----------------+------------+---------------------------------")
	for _, e := range edges {
		tag := ""
		if e.IsReset {
			tag = " [RESET]"
		}
		trans := fmt.Sprintf("%.1f%% -> %.1f%%%s", e.FromPercent, e.ToPercent, tag)
		dur := fmt.Sprintf("%.1fs", e.DurationSecs)
		tokStr := "-"
		// Tokens present is a measurement even when its total is genuinely
		// zero; only a nil breakdown means no evidence ('-').
		if e.Tokens != nil {
			tokStr = fmt.Sprintf("in:%d out:%d cache:%d ($%.4f)", e.Tokens.UncachedInput, e.Tokens.Output, e.Tokens.CachedInput, e.Tokens.ListCost)
		}
		fmt.Fprintf(out, "%-20s | %-16s | %-14s | %-10s | %s\n",
			e.EndTime.Format("2006-01-02 15:04:05"),
			e.Plan,
			trans,
			dur,
			tokStr,
		)
	}

	return 0
}

func runQuotaRecordTier(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	fs := flag.NewFlagSet("quota record-tier", flag.ContinueOnError)
	plan := fs.String("plan", "", "plan ID (e.g. antigravity)")
	tier := fs.String("tier", "", "tier name (e.g. ai-pro, ai-ultra-5x, ai-ultra-20x)")
	sinceStr := fs.String("since", "", "RFC3339 effective timestamp (default: now UTC)")
	note := fs.String("note", "", "optional note")
	if fs.Parse(args) != nil {
		return 1
	}
	era := quota.PlanEra{
		Plan:  *plan,
		Tier:  *tier,
		Since: *sinceStr,
		Note:  *note,
	}
	if err := quota.AppendPlanEra(tracker.DurableDir(), era); err != nil {
		fmt.Fprintf(diag, "record-tier failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "Recorded tier %s for %s in %s\n", *tier, quota.NormalizePlanID(*plan), quota.PlanErasPath(tracker.DurableDir()))
	return 0
}

func runQuotaCorrelate(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	fs := flag.NewFlagSet("quota correlate", flag.ContinueOnError)
	plan := fs.String("plan", "", "filter to plan ID")
	sinceStr := fs.String("since", "", "filter edges since RFC3339 timestamp")
	eraTier := fs.String("era", "", "filter to configured plan tier (default: latest configured tier)")
	allEras := fs.Bool("all-eras", false, "disable automatic latest-tier filtering and pool all eras")
	attrPathFlag := fs.String("attribution-path", "", "path to derived edge_attribution.json artifact")
	if fs.Parse(args) != nil {
		return 1
	}

	edges, err := tracker.ReadEdges(0, *plan)
	if err != nil {
		fmt.Fprintf(diag, "failed reading edges: %v\n", err)
		return 1
	}

	if len(edges) == 0 {
		fmt.Fprintln(out, "No recorded edges available to correlate.")
		return 0
	}

	_, userCfg, _ := config.EnsureUserConfig()
	if *sinceStr != "" {
		if t, err := time.Parse(time.RFC3339, *sinceStr); err == nil {
			edges = quota.FilterEdgesByWindow(edges, t, time.Time{})
		}
	} else if *plan != "" {
		eras, err := quota.ReadPlanEras(tracker.DurableDir())
		if err != nil {
			fmt.Fprintf(diag, "failed reading plan_eras: %v\n", err)
			return 1
		}
		var win *quota.PlanEraWindow
		edges, win, err = quota.ApplyPlanEraFilter(edges, *plan, eras, *eraTier, *allEras)
		if err != nil {
			fmt.Fprintf(diag, "%v\n", err)
			return 1
		}
		if win != nil {
			fmt.Fprintf(out, "Plan Tier: %s (since %s; use --all-eras or --era <tier> for earlier tiers)\n", win.Tier, win.Since.Format(time.RFC3339))
		}
	}

	attrPath := resolveEdgeAttributionPath(*attrPathFlag, userCfg, tracker.DurableDir())
	lookup := loadEdgeAttributionLookup(attrPath)
	attachReconstructedAttribution(edges, lookup)

	// Antigravity's edges carry no measured tokens: its consumption is only
	// observable in the AGY brain transcripts, so the generic calibration
	// would report a misleading zero. Join the edges to the per-model AGY
	// segments instead and report the attribution (or an explicit
	// unattributed bucket) rather than zero.
	if quota.NormalizePlanID(*plan) == "antigravity" {
		segs := scanAntigravitySegments(diag)
		quota.RenderAntigravityAttribution(out, quota.AttributeAntigravity(edges, segs))
		return 0
	}

	report := quota.CorrelateEdges(edges, *plan)
	quota.RenderCalibration(out, report)
	return 0
}

// scanAntigravitySegments reads the AGY brain transcripts under the configured
// collector roots and returns their per-model segments. A scan failure is
// reported on diag and yields no segments, so the caller still renders the
// edge side of the report instead of failing.
func scanAntigravitySegments(diag io.Writer) []local.AntigravitySegment {
	r := local.Scan(local.Options{Homes: local.DefaultHomes(), NoDefaults: true, Agent: "gemini"})
	for _, w := range r.Warnings {
		if w.Code == "source_failure" {
			fmt.Fprintf(diag, "agy scan warning: %s (%d)\n", w.Source, w.Count)
		}
	}
	return r.AntigravitySegments
}

// backfillArtifactEntry is one edge's derived attribution in the emitted
// edge_id -> tokens/models artifact.
type backfillArtifactEntry struct {
	Plan        string                          `json:"plan"`
	WindowStart time.Time                       `json:"window_start"`
	WindowEnd   time.Time                       `json:"window_end"`
	Tokens      *quota.TokenBreakdown           `json:"tokens,omitempty"`
	Models      map[string]quota.EdgeModelStats `json:"models,omitempty"`
}

// backfillArtifact is the non-destructive derived view emitted by
// 'quota backfill'. It never rewrites quota_edges.jsonl; the original
// append-only log stays the evidence, and this maps each edge to the tokens
// re-derived from the session index over the same edge-to-edge window the live
// writer would have used.
type backfillArtifact struct {
	GeneratedAt time.Time                        `json:"generated_at"`
	Rule        string                           `json:"rule"`
	Edges       map[string]backfillArtifactEntry `json:"edges"`
}

func runQuotaBackfill(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	fs := flag.NewFlagSet("quota backfill", flag.ContinueOnError)
	plan := fs.String("plan", "", "filter to plan ID")
	outPath := fs.String("out", "", "write the derived edge_id -> tokens/models JSON artifact here (default: the path the edges API reads, config.ResolveEdgeAttributionPath: quota.edge_attribution_path, else <db_dir>/edge_attribution.json)")
	jsonFlag := fs.Bool("json", false, "print the derived artifact as JSON to stdout")
	examples := fs.Int("examples", 5, "number of attributed edges to show in the text summary")
	if fs.Parse(args) != nil {
		return 1
	}

	sessionIdx := tracker.SessionIndex()
	if sessionIdx == nil {
		fmt.Fprintln(diag, "session index unavailable; cannot attribute tokens")
		return 1
	}

	// Scan the config-driven session roots so the backfill sees the same
	// transcripts live recording does, in-jail or on the host.
	_, userCfg, _ := config.EnsureUserConfig()
	roots := config.ResolveSessionRoots(userCfg)
	existing := config.ExistingSessionRoots(roots)
	fmt.Fprintf(out, "Scanning %d of %d configured session root(s)...\n", len(existing), len(roots))
	t0 := time.Now()
	for _, root := range existing {
		if _, _, err := sessionIdx.ScanRoots([]string{root}); err != nil {
			fmt.Fprintf(diag, "scan failed for %s: %v\n", root, err)
		}
	}
	if err := sessionIdx.Save(); err != nil {
		fmt.Fprintf(diag, "session cache save failed: %v\n", err)
	}
	fmt.Fprintf(out, "Session index ready in %v (%d files indexed).\n", time.Since(t0), sessionIdx.IndexedFilesCount())

	edges, err := tracker.ReadEdges(0, *plan)
	if err != nil {
		fmt.Fprintf(diag, "failed reading edges: %v\n", err)
		return 1
	}
	if len(edges) == 0 {
		fmt.Fprintln(out, "No recorded edges to backfill.")
		return 0
	}

	results := quota.BackfillEdges(edges, sessionIdx, tracker.Registry())

	origByKey := make(map[string]*quota.EdgeRecord, len(edges))
	for _, e := range edges {
		origByKey[quota.EdgeBackfillKey(e)] = e
	}

	type planStat struct{ total, resets, gained, measured, empty int }
	stats := map[string]*planStat{}
	var order []string
	for _, r := range results {
		st := stats[r.Plan]
		if st == nil {
			st = &planStat{}
			stats[r.Plan] = st
			order = append(order, r.Plan)
		}
		st.total++
		orig := origByKey[r.EdgeID]
		if orig != nil && orig.IsReset {
			st.resets++
		}
		hasNow := r.Tokens != nil && r.Tokens.Total > 0
		if hasNow {
			st.measured++
		}
		if orig != nil && !(orig.Tokens != nil && orig.Tokens.Total > 0) && hasNow {
			st.gained++
		}
		if !hasNow && (orig == nil || !orig.IsReset) {
			st.empty++
		}
	}

	fmt.Fprintln(out, "Backfill summary (rule: edge-to-edge window; the edge log is not modified):")
	fmt.Fprintf(out, "%-18s | %5s | %5s | %6s | %13s | %5s\n", "PLAN", "EDGES", "RESET", "GAINED", "NOW-MEASURED", "EMPTY")
	fmt.Fprintln(out, "-------------------+-------+-------+--------+--------------+------")
	var totalEdges, totalGained int
	for _, p := range order {
		st := stats[p]
		fmt.Fprintf(out, "%-18s | %5d | %5d | %6d | %13d | %5d\n", p, st.total, st.resets, st.gained, st.measured, st.empty)
		totalEdges += st.total
		totalGained += st.gained
	}
	fmt.Fprintf(out, "TOTAL: %d edges, %d gained token totals\n", totalEdges, totalGained)

	if *examples > 0 {
		shown := 0
		for _, r := range results {
			if r.Tokens == nil || r.Tokens.Total == 0 {
				continue
			}
			orig := origByKey[r.EdgeID]
			from, to := 0.0, 0.0
			if orig != nil {
				from, to = orig.FromPercent, orig.ToPercent
			}
			modelList := make([]string, 0, len(r.Models))
			for m, s := range r.Models {
				modelList = append(modelList, fmt.Sprintf("%s=%d", m, s.TotalTokens))
			}
			sort.Strings(modelList)
			fmt.Fprintf(out, "  [%s] %s: %.1f%% -> %.1f%% | in:%d cached:%d out:%d total:%d ($%.4f) | models: %s\n",
				r.WindowEnd.Format("2006-01-02 15:04:05 UTC"), r.Plan, from, to,
				r.Tokens.UncachedInput, r.Tokens.CachedInput, r.Tokens.Output, r.Tokens.Total, r.Tokens.ListCost,
				strings.Join(modelList, ", "))
			shown++
			if shown >= *examples {
				break
			}
		}
	}

	artifact := backfillArtifact{
		GeneratedAt: time.Now().UTC(),
		Rule:        "edge-to-edge",
		Edges:       make(map[string]backfillArtifactEntry, len(results)),
	}
	for _, r := range results {
		artifact.Edges[r.EdgeID] = backfillArtifactEntry{
			Plan:        r.Plan,
			WindowStart: r.WindowStart,
			WindowEnd:   r.WindowEnd,
			Tokens:      r.Tokens,
			Models:      r.Models,
		}
	}

	// Write the derived artifact to the one path the edges API reads
	// (resolveEdgeAttributionPath). An explicit --out overrides; otherwise the
	// default matches the reader, so the documented backfill run and the
	// dashboard agree without a manual path. An unwritable resolved path is a
	// loud error (never a silent no-op), and the append-only edge log is never
	// the target.
	writePath := edgeAttributionWritePath(*outPath, userCfg, tracker.DbDir())
	if sameFilePath(writePath, tracker.EdgesLogPath()) {
		fmt.Fprintf(diag, "refusing to write the derived artifact over the append-only edge log %s; pass --out PATH or set quota.edge_attribution_path\n", writePath)
		return 1
	}
	b, _ := json.MarshalIndent(artifact, "", "  ")
	if err := os.WriteFile(writePath, append(b, '\n'), 0644); err != nil {
		fmt.Fprintf(diag, "failed writing edge attribution artifact to %s: %v\n", writePath, err)
		fmt.Fprintf(diag, "the edges API reads this path by default; pass --out PATH to a writable location, or set quota.edge_attribution_path\n")
		return 1
	}
	fmt.Fprintf(out, "Wrote derived artifact (non-destructive) to %s\n", writePath)
	if *jsonFlag {
		b, _ := json.MarshalIndent(artifact, "", "  ")
		fmt.Fprintln(out, string(b))
	}

	return 0
}

func runQuotaAnalyze(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	fs := flag.NewFlagSet("quota analyze", flag.ContinueOnError)
	plan := fs.String("plan", "metamuse-coder", "filter to plan ID (metamuse-coder|openai-codex|antigravity)")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	sinceStr := fs.String("since", "", "filter edges since RFC3339 timestamp")
	eraTier := fs.String("era", "", "filter to configured plan tier (default: latest configured tier)")
	allEras := fs.Bool("all-eras", false, "disable automatic latest-tier filtering and pool all eras")
	attrPathFlag := fs.String("attribution-path", "", "path to derived edge_attribution.json artifact")
	if fs.Parse(args) != nil {
		return 1
	}

	edges, err := tracker.ReadEdges(0, *plan)
	if err != nil {
		fmt.Fprintf(diag, "failed reading edges: %v\n", err)
		return 1
	}

	_, userCfg, _ := config.EnsureUserConfig()
	if *sinceStr != "" {
		if t, err := time.Parse(time.RFC3339, *sinceStr); err == nil {
			edges = quota.FilterEdgesByWindow(edges, t, time.Time{})
		}
	} else {
		eras, err := quota.ReadPlanEras(tracker.DurableDir())
		if err != nil {
			fmt.Fprintf(diag, "failed reading plan_eras: %v\n", err)
			return 1
		}
		var win *quota.PlanEraWindow
		edges, win, err = quota.ApplyPlanEraFilter(edges, *plan, eras, *eraTier, *allEras)
		if err != nil {
			fmt.Fprintf(diag, "%v\n", err)
			return 1
		}
		if win != nil && !*jsonFlag {
			fmt.Fprintf(out, "Plan Tier: %s (since %s; use --all-eras or --era <tier> for earlier tiers)\n", win.Tier, win.Since.Format(time.RFC3339))
		}
	}

	if quota.NormalizePlanID(*plan) == "antigravity" {
		segs := scanAntigravitySegments(diag)
		rep := quota.AttributeAntigravity(edges, segs)
		if *jsonFlag {
			b, _ := json.MarshalIndent(rep, "", "  ")
			fmt.Fprintln(out, string(b))
			return 0
		}
		quota.RenderAntigravityAttribution(out, rep)
		return 0
	}

	attrPath := resolveEdgeAttributionPath(*attrPathFlag, userCfg, tracker.DurableDir())
	lookup := loadEdgeAttributionLookup(attrPath)
	attachReconstructedAttribution(edges, lookup)

	report := quota.RunRegressionAnalysis(edges, *plan)
	if *jsonFlag {
		b, _ := json.MarshalIndent(report, "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}

	fmt.Fprintln(out, "=== EMPIRICAL MULTI-MODEL QUOTA REGRESSION REPORT ===")
	fmt.Fprintf(out, "Plan:                  %s\n", report.Plan)
	fmt.Fprintf(out, "Calibration Status:    %s\n", report.StatusLabel)
	fmt.Fprintf(out, "Edges Analyzed:        %d (%d active single-step edges)\n", report.TotalEdgesAnalyzed, report.ActiveEdges)
	fmt.Fprintf(out, "Total Quota Consumed:  %.1f%%\n", report.TotalDeltaPercent)
	if report.GoodnessOfFit.CalibrationMode != "" {
		fmt.Fprintf(out, "Goodness of Fit:       R² = %.3f | Residual SE = %.3f (%s)\n", report.GoodnessOfFit.R2, report.GoodnessOfFit.ResidualSE, report.GoodnessOfFit.CalibrationMode)
	}
	fmt.Fprintln(out, "\nMODEL BURN RATES (% per 1M tokens) & 95% CONFIDENCE INTERVALS:")
	fmt.Fprintf(out, "%-32s | %-16s | %-21s | %s\n", "FEATURE / MODEL", "BURN RATE (%/1M)", "95% ERROR BAR (CI)", "TOKENS / 1% QUOTA")
	fmt.Fprintln(out, "---------------------------------+------------------+-----------------------+---------------------------------")
	for name, b := range report.BurnRates {
		rateStr := fmt.Sprintf("%.4f ± %.4f", b.BurnRatePctPerMillion, b.StdError)
		ciStr := fmt.Sprintf("[%.4f – %.4f]", b.CILower, b.CIUpper)
		tokStr := fmt.Sprintf("%s ± %s", quota.FormatBigNumber(b.TokensPerOnePercent), quota.FormatBigNumber(b.TokensPerOnePercentErr))
		fmt.Fprintf(out, "%-32s | %-16s | %-21s | %s\n", name, rateStr, ciStr, tokStr)
	}

	if len(report.Multipliers) > 0 {
		fmt.Fprintln(out, "\nSOLVED EXCHANGE MULTIPLIERS & PRICE RATIOS:")
		for _, m := range report.Multipliers {
			fmt.Fprintf(out, "• %s: %.2fx ± %.2fx [95%% CI: %.2fx – %.2fx]\n", m.Name, m.Ratio, m.StdError, m.CILower, m.CIUpper)
			if m.Interpretation != "" {
				fmt.Fprintf(out, "  -> %s\n", m.Interpretation)
			}
		}
	}

	if report.Note != "" {
		fmt.Fprintf(out, "\nNOTE: %s\n", report.Note)
	}
	return 0
}

func runQuotaCacheLifetime(args []string, out, diag io.Writer, sessionIdx *quota.SessionCache) int {
	fs := flag.NewFlagSet("quota cache-lifetime", flag.ContinueOnError)
	vendor := fs.String("vendor", "meta", "filter to vendor (meta|openai-codex|openrouter|all)")
	model := fs.String("model", "", "filter to model ID")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	if fs.Parse(args) != nil {
		return 1
	}

	summary := quota.AnalyzeCacheLifetimes(sessionIdx, *vendor, *model)
	if *jsonFlag {
		b, _ := json.MarshalIndent(summary, "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}

	fmt.Fprintln(out, "=== EMPIRICAL PROMPT CACHE LIFETIME & DECAY REPORT ===")
	fmt.Fprintf(out, "Vendor Filter:         %s\n", summary.Vendor)
	if summary.Model != "" {
		fmt.Fprintf(out, "Model Filter:          %s\n", summary.Model)
	}
	fmt.Fprintf(out, "Cacheable Turns:       %d (%d hits, %d misses)\n", summary.TotalCacheableTurns, summary.TotalHits, summary.TotalMisses)
	fmt.Fprintf(out, "Overall Hit Rate:      %.1f%%\n", summary.OverallHitRatePct)
	fmt.Fprintf(out, "Estimated Half-Life:   %.1fm ± %.1fm [95%% CI: %.1fm – %.1fm]\n", summary.EstimatedHalfLifeMins, summary.EstimatedHalfLifeSE, summary.HalfLifeCI95Min, summary.HalfLifeCI95Max)
	fmt.Fprintf(out, "Effective TTL (10%%):   %.1fm (nominal claimed: %.1fm)\n", summary.EstimatedCutoffTTL10PctMins, summary.ClaimedTTLMins)
	fmt.Fprintf(out, "Verdict:               %s\n", summary.ComparisonVerdict)

	fmt.Fprintln(out, "\nEMPIRICAL DECAY INTERVALS (Consecutive Turn Elapsed Time):")
	fmt.Fprintf(out, "%-8s | %-6s | %-5s | %-6s | %-9s | %-17s | %s\n", "TIME BIN", "TURNS", "HITS", "MISSES", "HIT RATE", "95% CI ERROR BAR", "CACHE TOKENS %")
	fmt.Fprintln(out, "---------+--------+-------+--------+-----------+-------------------+---------------")
	for _, b := range summary.Bins {
		rateStr := fmt.Sprintf("%.1f%%", b.HitRatePct)
		ciStr := fmt.Sprintf("[%.1f%% – %.1f%%]", b.CILowerPct, b.CIUpperPct)
		ratioStr := fmt.Sprintf("%.1f%%", b.AvgCacheRatioPct)
		fmt.Fprintf(out, "%-8s | %-6d | %-5d | %-6d | %-9s | %-17s | %s\n",
			b.TimeBin, b.TotalTurns, b.CacheHits, b.CacheMisses, rateStr, ciStr, ratioStr)
	}

	if len(summary.ModelBreakdowns) > 0 {
		fmt.Fprintln(out, "\nMODEL BREAKDOWN (Estimated Half-Lifes):")
		for mName, mb := range summary.ModelBreakdowns {
			fmt.Fprintf(out, "• %-34s: %d turns | %.1f%% hits | t_½ = %.1fm ± %.1fm\n",
				mName, mb.TotalCacheableTurns, mb.OverallHitRatePct, mb.EstimatedHalfLifeMins, mb.EstimatedHalfLifeSE)
		}
	}
	return 0
}

func runQuotaPlans(args []string, out, diag io.Writer, reg *quota.Registry) int {
	fs := flag.NewFlagSet("quota plans", flag.ContinueOnError)
	enable := fs.String("enable", "", "enable plan by ID")
	disable := fs.String("disable", "", "disable plan by ID")
	if fs.Parse(args) != nil {
		return 1
	}

	if *enable != "" {
		if err := reg.SetEnabled(*enable, true); err != nil {
			fmt.Fprintf(diag, "failed enabling plan: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "Plan %q enabled successfully.\n", *enable)
		return 0
	}

	if *disable != "" {
		if err := reg.SetEnabled(*disable, false); err != nil {
			fmt.Fprintf(diag, "failed disabling plan: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "Plan %q disabled successfully.\n", *disable)
		return 0
	}

	plans := reg.List()
	fmt.Fprintf(out, "%-18s | %-8s | %-12s | %-20s | %s\n", "PLAN ID", "STATUS", "VENDOR", "TYPE / WINDOW", "NAME")
	fmt.Fprintln(out, "-------------------+----------+--------------+----------------------+-----------------------------")
	for _, p := range plans {
		status := "DISABLED"
		if p.Enabled {
			status = "ENABLED"
		}
		win := fmt.Sprintf("%s / %dm", p.PlanType, p.WindowMinutes)
		fmt.Fprintf(out, "%-18s | %-8s | %-12s | %-20s | %s\n", p.ID, status, p.Vendor, win, p.Name)
	}

	return 0
}

func runQuotaService(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(diag, "usage: tokenbadger quota service [install|uninstall|restart|start|stop|status|cat]")
		return 1
	}

	cmd := args[0]
	switch cmd {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		execPath := fs.String("exec-path", "", "explicit executable path for ExecStart")
		workingDir := fs.String("working-dir", "", "working directory for service (defaults to git repo root)")
		dbDir := fs.String("db-dir", "", "database/telemetry directory for service (defaults to project db directory)")
		interval := fs.Int("interval", 30, "polling interval seconds")
		restart := fs.Bool("restart", true, "restart service after installing")
		start := fs.Bool("start", false, "start service after installing")
		useYoloHost := fs.Bool("yolo-host", false, "wrap ExecStart with yolo host --with-credentials all")
		if err := fs.Parse(args[1:]); err != nil {
			return 1
		}
		binPath := *execPath
		if binPath == "" {
			binPath, _ = os.Executable()
		}
		res, err := quota.InstallWithOptions(quota.InstallOptions{
			ExecPath:    binPath,
			WorkingDir:  *workingDir,
			DbDir:       *dbDir,
			IntervalSec: *interval,
			Restart:     *restart || *start,
			UseYoloHost: *useYoloHost,
		})
		if err != nil {
			fmt.Fprintf(diag, "install failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, res.Message)
		return 0
	case "restart":
		msg, err := quota.Restart()
		if err != nil {
			fmt.Fprintf(diag, "restart failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, msg)
		return 0
	case "start":
		msg, err := quota.Start()
		if err != nil {
			fmt.Fprintf(diag, "start failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, msg)
		return 0
	case "stop":
		msg, err := quota.Stop()
		if err != nil {
			fmt.Fprintf(diag, "stop failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, msg)
		return 0
	case "uninstall":
		msg, err := quota.Uninstall()
		if err != nil {
			fmt.Fprintf(diag, "uninstall failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, msg)
		return 0
	case "status":
		st, err := quota.Status()
		if err != nil {
			fmt.Fprintf(diag, "status error: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, st)
		return 0
	case "cat":
		fs := flag.NewFlagSet("service cat", flag.ContinueOnError)
		useYoloHost := fs.Bool("yolo-host", false, "show unit with yolo host wrapper")
		_ = fs.Parse(args[1:])
		unit := quota.GenerateUnitWithOptions(quota.UnitOptions{
			ExecPath:    "%h/.local/bin/tokenbadger",
			IntervalSec: 30,
			UseYoloHost: *useYoloHost,
		})
		fmt.Fprintln(out, unit)
		return 0
	default:
		fmt.Fprintf(diag, "unknown service action %q; use install, uninstall, restart, start, stop, status, or cat\n", cmd)
		return 1
	}
}

func printSessionCacheHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger session-cache [scan|query]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  scan                        Incrementally index session files across workspace roots")
	fmt.Fprintln(w, "  query [--repo X] [--role R] [--provider X] [--model X] [--since RFC3339] [--json]")
	fmt.Fprintln(w, "                            Ad hoc session analysis across cached turns (raw listing;")
	fmt.Fprintln(w, "                            the canonical filtered detail is `breakdown --repo X`)")
	fmt.Fprintln(w, "  help                        Show this help")
}

func printSessionCacheQueryHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger session-cache query [--repo X] [--role coordinator|worker] [--provider X] [--model X] [--since RFC3339] [--json]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Raw per-key listing of cached session turns (text default, --json for JSON).")
	fmt.Fprintln(w, "For period buckets and dimension splits use `tokenbadger breakdown`.")
}

type sessionQueryJSONRow struct {
	Repo      string  `json:"repo"`
	Role      string  `json:"role"`
	Provider  string  `json:"provider"`
	Model     string  `json:"model"`
	Turns     int     `json:"turns"`
	Cost      float64 `json:"cost"`
	InputTok  int64   `json:"input_tok"`
	OutputTok int64   `json:"output_tok"`
	CacheTok  int64   `json:"cache_tok"`
}

func sessionQueryJSON(res *quota.QueryResult) any {
	rows := []sessionQueryJSONRow{}
	for _, r := range res.Rows {
		rows = append(rows, sessionQueryJSONRow{
			Repo: r.Repo, Role: r.Role, Provider: r.Provider, Model: r.Model,
			Turns: r.Turns, Cost: r.Cost,
			InputTok: r.InputTok, OutputTok: r.OutputTok, CacheTok: r.CacheTok,
		})
	}
	return struct {
		SchemaVersion int                   `json:"schema_version"`
		Rows          []sessionQueryJSONRow `json:"rows"`
		TotalTurns    int                   `json:"total_turns"`
		TotalCost     float64               `json:"total_cost"`
		TotalInput    int64                 `json:"total_input"`
		TotalOutput   int64                 `json:"total_output"`
		TotalCache    int64                 `json:"total_cache"`
	}{SchemaVersion: 1, Rows: rows, TotalTurns: res.TotalTurns, TotalCost: res.TotalCost, TotalInput: res.TotalInp, TotalOutput: res.TotalOut, TotalCache: res.TotalCache}
}

func runSessionCache(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		printSessionCacheHelp(diag)
		return 1
	}

	sub := args[0]
	cache, err := quota.NewSessionCache("")
	if err != nil {
		fmt.Fprintf(diag, "error opening session cache: %v\n", err)
		return 1
	}

	switch sub {
	case "help", "--help", "-h":
		printSessionCacheHelp(out)
		return 0
	case "scan":
		_, userCfg, _ := config.EnsureUserConfig()
		roots := config.ResolveSessionRoots(userCfg)
		fmt.Fprintln(out, "Scanning configured session roots...")
		for _, r := range roots {
			if r.Exists {
				fmt.Fprintf(out, "  scan %s\n", r.Path)
			} else {
				fmt.Fprintf(out, "  skip %s (does not exist)\n", r.Path)
			}
		}
		t0 := time.Now()
		totalReused, totalParsed := 0, 0
		for _, root := range config.ExistingSessionRoots(roots) {
			reused, parsed, err := cache.ScanRoots([]string{root})
			if err != nil {
				fmt.Fprintf(diag, "scan failed for %s: %v\n", root, err)
				return 1
			}
			totalReused += reused
			totalParsed += parsed
		}
		_ = cache.Save()
		fmt.Fprintf(out, "Scan completed in %v: %d files reused from cache, %d files parsed.\n", time.Since(t0), totalReused, totalParsed)
		return 0

	case "query":
		fs := flag.NewFlagSet("session-cache query", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		repo := fs.String("repo", "", "filter repo")
		role := fs.String("role", "", "filter role (coordinator|worker)")
		provider := fs.String("provider", "", "filter provider")
		model := fs.String("model", "", "filter model")
		sinceStr := fs.String("since", "", "inclusive lower bound RFC3339")
		jsonOut := fs.Bool("json", false, "output JSON instead of text")
		queryHelp := fs.Bool("help", false, "show query help")
		if fs.Parse(args[1:]) != nil {
			printSessionCacheQueryHelp(diag)
			return 1
		}
		if *queryHelp {
			printSessionCacheQueryHelp(out)
			return 0
		}
		if fs.NArg() != 0 {
			fmt.Fprintf(diag, "unexpected argument %q\n", fs.Arg(0))
			printSessionCacheQueryHelp(diag)
			return 1
		}

		q := quota.QueryFilter{
			Repo:     *repo,
			Role:     *role,
			Provider: *provider,
			Model:    *model,
		}
		if *sinceStr != "" {
			if t, err := time.Parse(time.RFC3339, *sinceStr); err == nil {
				q.Since = t
			}
		}

		res := cache.Query(q)
		if *jsonOut {
			e := json.NewEncoder(out)
			e.SetIndent("", "  ")
			if err := e.Encode(sessionQueryJSON(res)); err != nil {
				fmt.Fprintln(diag, "output failed")
				return 1
			}
			return 0
		}
		fmt.Fprintf(out, "%-22s | %-11s | %-12s | %-32s | %5s | %9s | %10s | %10s\n",
			"REPO", "ROLE", "PROVIDER", "MODEL", "TURNS", "COST ($)", "INPUT TOK", "OUTPUT TOK")
		fmt.Fprintln(out, "-----------------------+-------------+--------------+----------------------------------+-------+-----------+------------+------------")
		for _, r := range res.Rows {
			fmt.Fprintf(out, "%-22s | %-11s | %-12s | %-32s | %5d | $%8.4f | %10d | %10d\n",
				r.Repo, r.Role, r.Provider, r.Model, r.Turns, r.Cost, r.InputTok, r.OutputTok)
		}
		fmt.Fprintln(out, "-----------------------+-------------+--------------+----------------------------------+-------+-----------+------------+------------")
		fmt.Fprintf(out, "TOTAL: %d turns | $%8.4f | in:%d out:%d cache:%d\n",
			res.TotalTurns, res.TotalCost, res.TotalInp, res.TotalOut, res.TotalCache)
		return 0

	default:
		fmt.Fprintf(diag, "unknown session-cache subcommand: %q\n", sub)
		printSessionCacheHelp(diag)
		return 1
	}
}

// cachedSnapshotForStatus labels a status fallback with the reading's age. Since
// a no-reading row (a probe-failure sentinel, or a bare percent with no window
// identity -- see quota.IsQuotaReading) never becomes a state snapshot,
// LastSnapshots holds the last REAL reading, so a failed live probe can serve a
// reading of unbounded age; the SOURCE column carries that age so a cache hit
// never passes for a live probe.
func cachedSnapshotForStatus(cached *quota.QuotaSnapshot) *quota.QuotaSnapshot {
	cp := *cached
	label := "cached " + formatReadingAge(time.Since(cached.Timestamp))
	if strings.TrimSpace(cached.Source) == "" {
		cp.Source = label
	} else {
		cp.Source = cached.Source + ", " + label
	}
	return &cp
}

// formatReadingAge renders a reading's age compactly: whole hours once it is an
// hour old, whole minutes below that, so "cached 12h" reads at a glance.
func formatReadingAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d >= time.Hour {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}
