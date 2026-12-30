package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func runOpenRouter(args []string, out, diag io.Writer, reader provider.Reader) int {
	if len(args) == 0 {
		printOpenRouterHelp(diag)
		return 1
	}

	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "fetch":
		return runOpenRouterFetch(subArgs, out, diag, reader)
	case "sync":
		return runOpenRouterSync(subArgs, out, diag, reader)
	case "timing":
		return runOpenRouterTiming(subArgs, out, diag, reader)
	case "endpoints", "watch-endpoints":
		return runOpenRouterEndpoints(subArgs, out, diag, reader)
	case "help", "--help", "-h":
		printOpenRouterHelp(out)
		return 0
	default:
		fmt.Fprintf(diag, "unknown openrouter subcommand: %q\n", sub)
		printOpenRouterHelp(diag)
		return 1
	}
}

func printOpenRouterHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: tokenbadger openrouter <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  fetch [--json] [--openrouter-url URL]              Query key balance, limits, and activity breakdown")
	fmt.Fprintln(w, "  sync  [--since RFC3339] [--reconcile] [--json]     Sync upstream generations and optionally reconcile session cache")
	fmt.Fprintln(w, "  timing [--days N] [--since RFC3339] [--era era2] [--json]  Fetch upstream timing (provider x model x day) and switching analysis (default era: era2)")
	fmt.Fprintln(w, "  endpoints [--model ID] [--once] [--interval D] [--events] [--json] Monitor OpenRouter endpoints, prices, stats, and track transitions")
}

func runOpenRouterFetch(args []string, out, diag io.Writer, reader provider.Reader) int {
	fs := flag.NewFlagSet("openrouter fetch", flag.ContinueOnError)
	jsonFlag := fs.Bool("json", false, "output JSON format")
	urlFlag := fs.String("openrouter-url", "", "custom OpenRouter base URL")
	sinceFlag := fs.String("since", "", "inclusive lower bound for activity (RFC3339)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 1
	}

	targetURL := reader.OpenRouterURL
	if *urlFlag != "" {
		targetURL = *urlFlag
	}
	if targetURL == "" {
		targetURL = "https://openrouter.ai"
	}

	lookup := reader.Lookup
	if lookup == nil {
		lookup = os.Getenv
	}

	apiKey, mgmtKey := provider.ResolveOpenRouterKeys(lookup)
	if apiKey == "" && mgmtKey == "" {
		fmt.Fprintln(diag, "no OpenRouter API key found; please set OPENROUTER_MANAGEMENT_KEY or OPENROUTER_API_KEY in environment or .env")
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	client := reader.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	var since time.Time
	if *sinceFlag != "" {
		t, err := time.Parse(time.RFC3339, *sinceFlag)
		if err != nil {
			fmt.Fprintf(diag, "invalid --since timestamp: %v\n", err)
			return 1
		}
		since = t
	}

	keyAuth := apiKey
	if keyAuth == "" {
		keyAuth = mgmtKey
	}
	keyInfo, err := provider.FetchKeyInfo(ctx, client, targetURL, keyAuth)
	if err != nil {
		fmt.Fprintf(diag, "warning: fetch key failed: %v\n", err)
	}

	var activity []provider.ActivityDay
	var actErr error
	if mgmtKey == "" {
		actErr = errors.New("no OpenRouter management key found; skipping activity (set OPENROUTER_MANAGEMENT_KEY)")
	} else {
		activity, actErr = provider.FetchActivity(ctx, client, targetURL, mgmtKey, since)
	}
	if actErr != nil {
		fmt.Fprintf(diag, "warning: fetch activity failed: %v\n", actErr)
	}
	if err != nil && actErr != nil {
		return 1
	}

	if *jsonFlag {
		res := map[string]any{
			"key_info": keyInfo,
			"activity": activity,
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}

	fmt.Fprintln(out, "OpenRouter Account Status:")
	if keyInfo != nil {
		if keyInfo.Label != "" {
			fmt.Fprintf(out, "  Key Label:       %s\n", keyInfo.Label)
		}
		fmt.Fprintf(out, "  Lifetime Usage:  $%0.6f\n", keyInfo.UsageUSD)
		if keyInfo.LimitRemaining != nil {
			fmt.Fprintf(out, "  Limit Remaining: $%0.6f\n", *keyInfo.LimitRemaining)
		}
		if keyInfo.LimitUSD != nil {
			fmt.Fprintf(out, "  Credit Limit:    $%0.6f\n", *keyInfo.LimitUSD)
		}
		if keyInfo.RateLimit != nil {
			fmt.Fprintf(out, "  Rate Limit:      %d req / %s\n", keyInfo.RateLimit.Requests, keyInfo.RateLimit.Interval)
		}
	} else {
		fmt.Fprintln(out, "  Key Details:     unavailable")
	}

	fmt.Fprintln(out, "")
	fmt.Fprintf(out, "%-12s | %-40s | %10s | %12s\n", "DATE", "MODEL", "REQUESTS", "USAGE (USD)")
	fmt.Fprintln(out, "-------------+------------------------------------------+------------+--------------")
	if len(activity) == 0 {
		fmt.Fprintln(out, "No activity records found.")
	} else {
		for _, a := range activity {
			m := a.Model
			if m == "" {
				m = "(all models)"
			}
			fmt.Fprintf(out, "%-12s | %-40s | %10d | $%11.6f\n", a.Date, m, a.Requests, a.UsageUSD)
		}
	}

	return 0
}

func runOpenRouterSync(args []string, out, diag io.Writer, reader provider.Reader) int {
	fs := flag.NewFlagSet("openrouter sync", flag.ContinueOnError)
	sinceFlag := fs.String("since", "", "inclusive lower bound RFC3339 timestamp")
	reconcileFlag := fs.Bool("reconcile", false, "reconcile upstream records with session cache")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	durableFlag := fs.String("durable-dir", "", "path to durable directory")
	timeoutFlag := fs.Duration("timeout", provider.DefaultSyncTimeout, "maximum duration for the sync attempt (e.g. 10m); historical backfills need at least 5m")
	_ = fs.String("cache-file", "", "deprecated (ignored; reconciliation uses local.Scan observations)")
	urlFlag := fs.String("openrouter-url", "", "custom OpenRouter base URL")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 1
	}
	if *timeoutFlag <= 0 {
		fmt.Fprintln(diag, "--timeout must be greater than zero")
		return 1
	}

	var since time.Time
	if *sinceFlag != "" {
		t, err := time.Parse(time.RFC3339, *sinceFlag)
		if err != nil {
			fmt.Fprintf(diag, "invalid --since timestamp: %v\n", err)
			return 1
		}
		since = t
	}

	durableDir, _ := resolveCLIDurableDir(*durableFlag)

	targetURL := reader.OpenRouterURL
	if *urlFlag != "" {
		targetURL = *urlFlag
	}

	client := reader.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	opts := provider.SyncOptions{
		Since:         since,
		Reconcile:     *reconcileFlag,
		DurableDir:    durableDir,
		Observations:  reader.Observations,
		ScanOptions:   defaultProviderSyncScanOptions(),
		OpenRouterURL: targetURL,
		Lookup:        reader.Lookup,
		Client:        client,
		Timeout:       *timeoutFlag,
	}

	summary, err := provider.SyncOpenRouter(context.Background(), opts)
	if err != nil {
		fmt.Fprintf(diag, "sync error: %v\n", err)
		if summary == nil {
			return 1
		}
	}

	if *jsonFlag {
		b, _ := json.MarshalIndent(summary, "", "  ")
		fmt.Fprintln(out, string(b))
		if err != nil {
			return 1
		}
		return 0
	}

	switch summary.Status {
	case "success":
		fmt.Fprintln(out, "✓ OpenRouter Upstream Sync Succeeded:")
	case "partial_error":
		fmt.Fprintln(out, "⚠ OpenRouter Upstream Sync Partial:")
	case "incomplete":
		fmt.Fprintln(out, "⚠ OpenRouter Upstream Sync Incomplete:")
	default:
		fmt.Fprintln(out, "✗ OpenRouter Upstream Sync Failed:")
	}
	fmt.Fprintf(out, "  Status:              %s\n", summary.Status)
	fmt.Fprintf(out, "  Synced At:           %s\n", summary.SyncedAt.Format("2006-01-02 15:04:05 UTC"))
	fmt.Fprintf(out, "  Time Window Since:   %s\n", summary.Since.Format("2006-01-02 15:04:05 UTC"))
	if summary.KeyInfo != nil {
		fmt.Fprintf(out, "  Key Lifetime Usage:  $%0.6f\n", summary.KeyInfo.UsageUSD)
		if summary.KeyInfo.LimitRemaining != nil {
			fmt.Fprintf(out, "  Limit Remaining:     $%0.6f\n", *summary.KeyInfo.LimitRemaining)
		}
	}
	fmt.Fprintf(out, "  Synced Generations:  %d\n", summary.GenerationsCount)
	fmt.Fprintf(out, "  Total Billed Cost:   $%0.6f\n", summary.TotalCostUSD)
	if summary.TotalTokensPrompt != nil {
		fmt.Fprintf(out, "  Total Prompt Tokens: %d\n", *summary.TotalTokensPrompt)
	} else if summary.PromptTokensUnknownRecords > 0 {
		fmt.Fprintf(out, "  Total Prompt Tokens: unknown (%d generations without reported prompt tokens)\n",
			summary.PromptTokensUnknownRecords)
	} else {
		fmt.Fprintln(out, "  Total Prompt Tokens: unknown (no generation totals)")
	}
	fmt.Fprintf(out, "  Total Comp Tokens:   %d\n", summary.TotalTokensComp)
	if summary.TotalCachedTokens != nil {
		fmt.Fprintf(out, "  Total Cached Tokens: %d\n", *summary.TotalCachedTokens)
	} else if summary.CachedTokensUnknownRecords > 0 {
		fmt.Fprintf(out, "  Total Cached Tokens: unknown (%d generations without reported cache counts)\n",
			summary.CachedTokensUnknownRecords)
	} else {
		fmt.Fprintln(out, "  Total Cached Tokens: unknown (no generation totals)")
	}
	fmt.Fprintf(out, "  Generations Log:     %s\n", summary.GenerationsFile)
	if !summary.LastAttemptAt.IsZero() {
		fmt.Fprintf(out, "  Last Attempt:        %s\n", summary.LastAttemptAt.Format("2006-01-02 15:04:05 UTC"))
	}
	if summary.LastSuccessAt != nil {
		age := time.Since(*summary.LastSuccessAt)
		if age < 0 {
			age = 0
		}
		fmt.Fprintf(out, "  Last Success:        %s (%s ago)\n",
			summary.LastSuccessAt.Format("2006-01-02 15:04:05 UTC"), age.Round(time.Second))
	} else {
		fmt.Fprintln(out, "  Last Success:        never")
	}
	if summary.LastErrorCategory != "" {
		fmt.Fprintf(out, "  Last Error:          %s (component=%s, consecutive_failures=%d)\n",
			summary.LastErrorCategory, summary.LastErrorComponent, summary.ConsecutiveFailures)
	}
	if summary.Incomplete {
		fmt.Fprintf(out, "  Incomplete:          true (truncated=%t; prior successful data preserved)\n", summary.Truncated)
	}
	if am := summary.AnalyticsMetadata; am != nil {
		coverage := am.Coverage
		if coverage == "" {
			coverage = "unknown"
		}
		fmt.Fprintf(out, "  Analytics Window:    %s .. %s (complete=%s coverage=%s source=%s)\n",
			am.WindowStart.Format("2006-01-02 15:04:05 UTC"),
			am.WindowEnd.Format("2006-01-02 15:04:05 UTC"),
			formatOptionalBool(am.WindowComplete),
			coverage,
			optionalText(am.FetchSource))
		fmt.Fprintf(out, "  Analytics Fetched:   %d\n", am.TotalFetched)
		if am.FetchedAt == nil {
			fmt.Fprintln(out, "  Analytics Fetched At: unknown")
		} else {
			fmt.Fprintf(out, "  Analytics Fetched At: %s\n", am.FetchedAt.Format("2006-01-02 15:04:05 UTC"))
		}
		if am.Attempts != nil {
			fmt.Fprintf(out, "  Analytics Attempts:  total_request_count=%s rows=%s coverage=%s\n",
				formatOptionalInt64(am.Attempts.TotalRequestCount),
				formatOptionalInt(am.Attempts.RowCount),
				optionalText(am.Attempts.Coverage))
		}
		fmt.Fprintf(out, "  Analytics Queries:   %d\n", len(am.Queries))
		for _, q := range am.Queries {
			dim := q.Dimension
			if dim == "" {
				dim = "unknown"
			}
			queryTime := "n/a"
			if q.QueryTimeMS != nil {
				queryTime = fmt.Sprintf("%dms", *q.QueryTimeMS)
			}
			fmt.Fprintf(out, "    - %s [%s .. %s] rows=%s truncated=%s id_set_match=%s query_time=%s coverage=%s total_request_count=%s source=%s\n",
				dim,
				q.Start.Format("2006-01-02 15:04:05 UTC"),
				q.End.Format("2006-01-02 15:04:05 UTC"),
				formatOptionalInt(q.RowCount),
				formatOptionalBool(q.Truncated),
				formatOptionalBool(q.IDSetMatch),
				queryTime,
				optionalText(q.Coverage),
				formatOptionalInt64(q.TotalRequestCount),
				optionalText(q.FetchSource))
		}
	} else {
		fmt.Fprintln(out, "  Analytics Window:    unavailable (summary has no analytics metadata)")
	}

	if summary.Reconciliation != nil {
		rec := summary.Reconciliation
		fmt.Fprintln(out, "")
		fmt.Fprintln(out, "Session Cache Reconciliation:")
		fmt.Fprintf(out, "  Upstream Generations: %d\n", rec.TotalUpstreamGenerations)
		fmt.Fprintf(out, "  Matched Turns:        %d\n", rec.MatchedTurns)
		if rec.ClassificationConsistent() {
			fmt.Fprintf(out, "  Normal Matches:       %d\n", rec.NormalMatchedTurns)
			fmt.Fprintf(out, "  Zero-Local-Usage:     %d ($%0.6f provider billed)\n", rec.ZeroLocalUsageMatches, rec.ZeroLocalUsageMatchCostUSD)
			fmt.Fprintf(out, "  Provider-Only:        %d\n", rec.ProviderOnlyUnmatched)
		} else {
			fmt.Fprintln(out, "  Match Classification: unavailable (summary predates classification counts)")
		}
		fmt.Fprintf(out, "  Backfilled Turns:     %d\n", rec.BackfilledTurns)
		fmt.Fprintf(out, "  Local Estimated Cost: $%0.6f\n", rec.TotalLocalEstimatedCost)
		fmt.Fprintf(out, "  Upstream Billed Cost: $%0.6f\n", rec.TotalUpstreamBilledCost)
		fmt.Fprintf(out, "  Cost Variance:        $%+0.6f (%+.2f%%)\n", rec.CostVarianceUSD, rec.CostVariancePercent)

		adh := rec.AdherenceStats
		fmt.Fprintln(out, "")
		fmt.Fprintln(out, "Provider Endpoint Adherence (:floor pinning):")
		fmt.Fprintf(out, "  Total Floor Requests: %d\n", adh.TotalFloorRequests)
		fmt.Fprintf(out, "  StreamLake Routed:    %d\n", adh.StreamLakeCount)
		fmt.Fprintf(out, "  Unexpected Hops:      %d\n", adh.UnexpectedHops)
		if adh.AdherenceRate == nil {
			fmt.Fprintln(out, "  Adherence Rate:       n/a (no floor requests)")
		} else {
			fmt.Fprintf(out, "  Adherence Rate:       %0.1f%%\n", *adh.AdherenceRate*100.0)
		}
		if len(adh.Violations) > 0 {
			fmt.Fprintln(out, "  Routing Violations:")
			for _, v := range adh.Violations {
				fmt.Fprintf(out, "    ! %s\n", v)
			}
		}
	}

	if err != nil {
		return 1
	}
	return 0
}

func formatOptionalBool(v *bool) string {
	if v == nil {
		return "unknown"
	}
	if *v {
		return "true"
	}
	return "false"
}

func formatOptionalInt(v *int) string {
	if v == nil {
		return "unknown"
	}
	return strconv.Itoa(*v)
}

func formatOptionalInt64(v *int64) string {
	if v == nil {
		return "unknown"
	}
	return strconv.FormatInt(*v, 10)
}

func optionalText(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

func runOpenRouterTiming(args []string, out, diag io.Writer, reader provider.Reader) int {
	fs := flag.NewFlagSet("openrouter timing", flag.ContinueOnError)
	sinceFlag := fs.String("since", "", "inclusive lower bound RFC3339 timestamp")
	daysFlag := fs.Int("days", 7, "days of history to fetch when --since is unset")
	eraFlag := fs.String("era", "era2", "routing era view for switching analysis: era1|era2|all (default era2)")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	durableFlag := fs.String("durable-dir", "", "path to durable directory")
	urlFlag := fs.String("openrouter-url", "", "custom OpenRouter base URL")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 1
	}

	era, err := provider.ParseEraFilter(*eraFlag)
	if err != nil {
		fmt.Fprintf(diag, "invalid --era: %v\n", err)
		return 1
	}
	if *daysFlag > 30 {
		fmt.Fprintf(diag, "invalid --days %d: capped at 30 (matches the generations sync window); pass --since for older ranges\n", *daysFlag)
		return 1
	}

	var since time.Time
	if *sinceFlag != "" {
		t, err := time.Parse(time.RFC3339, *sinceFlag)
		if err != nil {
			fmt.Fprintf(diag, "invalid --since timestamp: %v\n", err)
			return 1
		}
		since = t
	}

	durableDir, _ := resolveCLIDurableDir(*durableFlag)
	targetURL := reader.OpenRouterURL
	if *urlFlag != "" {
		targetURL = *urlFlag
	}
	client := reader.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	summary, err := provider.SyncUpstreamTiming(ctx, provider.TimingSyncOptions{
		Since:         since,
		Days:          *daysFlag,
		DurableDir:    durableDir,
		OpenRouterURL: targetURL,
		Lookup:        reader.Lookup,
		Client:        client,
	})
	if err != nil {
		var noAuth *provider.NoUpstreamKeyError
		if errors.As(err, &noAuth) {
			if *jsonFlag {
				b, _ := json.Marshal(map[string]any{
					"upstream_timing": "not_fetched",
					"command":         noAuth.Command,
				})
				fmt.Fprintln(out, string(b))
			} else {
				fmt.Fprintln(out, "upstream_timing: not_fetched")
				fmt.Fprintf(out, "run: %s\n", noAuth.Command)
			}
			return 1
		}
		fmt.Fprintf(diag, "timing error: %v\n", err)
		return 1
	}

	// Switching analysis over the existing generations log when present.
	var switching *provider.SwitchingStats
	if gens := provider.ReadGenerationsLog(durableDir); len(gens) > 0 {
		stats := provider.AnalyzeSwitching(gens, era)
		switching = &stats
		summary.Switching = switching
	}

	if *jsonFlag {
		b, _ := json.MarshalIndent(summary, "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}

	var buf bytes.Buffer
	fmt.Fprintln(&buf, "OpenRouter Upstream Timing:")
	fmt.Fprintf(&buf, "  Synced At:        %s\n", summary.SyncedAt.Format("2006-01-02 15:04:05 UTC"))
	fmt.Fprintf(&buf, "  Time Window Since:%s\n", summary.Since.Format("2006-01-02 15:04:05 UTC"))
	fmt.Fprintf(&buf, "  Timing Metrics:   throughput=%s ttft=%s generation_time=%s cache_hit_rate=%s\n",
		summary.Metrics.Throughput, summary.Metrics.TTFT,
		summary.Metrics.GenerationTime, summary.Metrics.CacheHitRate)
	fmt.Fprintf(&buf, "  Rows Fetched:     %d\n", summary.RowsFetched)
	fmt.Fprintf(&buf, "  Rows Stored:      %d\n", summary.RowsStored)
	fmt.Fprintf(&buf, "  Timing Log:       %s\n", summary.TimingFile)
	if switching != nil {
		fmt.Fprintln(&buf, "")
		fmt.Fprintf(&buf, "Switching Analysis (%s, grain=openrouter-upstream):\n", switching.Era)
		fmt.Fprintf(&buf, "  Sessions W/ Multiple Providers (order-free): %d\n", switching.SessionsWithMultipleProviders)
		fmt.Fprintf(&buf, "  Sessions:                      %d\n", switching.Sessions)
		switchNote := ""
		if switching.SwitchesCaveat != "" {
			switchNote = " [" + switching.SwitchesCaveat + "]"
		}
		fmt.Fprintf(&buf, "  Total Switches:                %d%s\n", switching.TotalSwitches, switchNote)
		fmt.Fprintf(&buf, "  Switches/Session:              %.3f\n", switching.SwitchesPerSession)
		fmt.Fprintf(&buf, "  Day-Precision Records:         %d\n", switching.DayPrecisionRecords)
		fmt.Fprintf(&buf, "  Spanning Sessions (both eras): %d\n", switching.SpanningSessions)
		fmt.Fprintf(&buf, "  Empty Session IDs (excluded):  %d\n", switching.EmptySessionCount)
		if switching.Adherence.AdherenceRate == nil {
			fmt.Fprintf(&buf, "  StreamLake Adherence:          n/a (0/0 floor requests)\n")
		} else {
			fmt.Fprintf(&buf, "  StreamLake Adherence:          %.1f%% (%d/%d floor requests)\n",
				*switching.Adherence.AdherenceRate*100.0,
				switching.Adherence.StreamLakeCount, switching.Adherence.TotalFloorRequests)
		}
	} else {
		fmt.Fprintln(&buf, "")
		fmt.Fprintln(&buf, "Switching Analysis: no generations log present; run `tokenbadger openrouter sync` first.")
	}
	fmt.Fprint(out, buf.String())
	return 0
}

// defaultProviderSyncScanOptions enables the per-file local.Scan cache during
// OpenRouter reconciliation so periodic ticks do not re-parse unchanged history.
func defaultProviderSyncScanOptions() *local.Options {
	cacheDir, _ := config.ResolveCacheDir("")
	if cacheDir == "" {
		return nil
	}
	return &local.Options{CacheDir: cacheDir}
}
