package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func runOpenRouterEndpoints(args []string, out, diag io.Writer, reader provider.Reader) int {
	fs := flag.NewFlagSet("openrouter endpoints", flag.ContinueOnError)
	modelFlag := fs.String("model", provider.DefaultEndpointModel, "OpenRouter model ID to monitor")
	onceFlag := fs.Bool("once", false, "poll once, log any transition events, display status, and exit")
	intervalFlag := fs.Duration("interval", 60*time.Second, "polling interval when running in watch mode")
	eventsFlag := fs.Bool("events", false, "display recent endpoint transition events from log")
	eventsLimit := fs.Int("events-limit", 50, "maximum number of recent events to display")
	jsonFlag := fs.Bool("json", false, "output JSON format")
	durableFlag := fs.String("durable-dir", "", "path to durable directory")
	urlFlag := fs.String("openrouter-url", "", "custom OpenRouter base URL")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 1
	}

	durableDir, _ := resolveCLIDurableDir(*durableFlag)

	// Mode 1: Display historical transition events
	if *eventsFlag {
		events, err := provider.ReadEndpointEvents(durableDir, *eventsLimit)
		if err != nil {
			fmt.Fprintf(diag, "read events failed: %v\n", err)
			return 1
		}
		if *jsonFlag {
			b, _ := json.MarshalIndent(events, "", "  ")
			fmt.Fprintln(out, string(b))
			return 0
		}

		fmt.Fprintf(out, "OpenRouter Endpoint Lifecycle Events (last %d, newest last):\n", len(events))
		fmt.Fprintf(out, "%-20s | %-33s | %-15s | %-15s | %-20s | %s\n", "TIMESTAMP (UTC)", "MODEL", "EVENT", "PROVIDER", "TAG", "SUMMARY")
		fmt.Fprintln(out, strings.Repeat("-", 100))
		if len(events) == 0 {
			fmt.Fprintln(out, "No endpoint transition events recorded yet.")
			return 0
		}
		for _, ev := range events {
			fmt.Fprintf(out, "%-20s | %-33s | %-15s | %-15s | %-20s | %s\n",
				ev.Timestamp.Format("2006-01-02 15:04:05"), ev.Model,
				strings.ToUpper(ev.EventType),
				ev.ProviderName,
				ev.Tag,
				ev.Summary,
			)
		}
		return 0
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
	apiKey, _ := provider.ResolveOpenRouterKeys(lookup)

	client := reader.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}

	// Helper for a single poll-and-record step
	pollStep := func(ctx context.Context) ([]provider.EndpointInfo, []provider.EndpointEvent, error) {
		return provider.PollAndRecordEndpoints(ctx, client, targetURL, *modelFlag, apiKey, durableDir)
	}

	// Mode 2: Single poll (--once)
	if *onceFlag {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		endpoints, events, err := pollStep(ctx)
		if err != nil {
			fmt.Fprintf(diag, "failed to query endpoints: %v\n", err)
			return 1
		}

		if *jsonFlag {
			outData := map[string]any{
				"model":          *modelFlag,
				"fetched_at":     time.Now().UTC(),
				"endpoint_count": len(endpoints),
				"new_events":     events,
				"endpoints":      endpoints,
			}
			b, _ := json.MarshalIndent(outData, "", "  ")
			fmt.Fprintln(out, string(b))
			return 0
		}

		if len(events) > 0 {
			fmt.Fprintf(out, "⚡ %d New Endpoint Transition Event(s) Detected:\n", len(events))
			for _, ev := range events {
				fmt.Fprintf(out, "  - [%s] %s: %s\n", strings.ToUpper(ev.EventType), ev.Tag, ev.Summary)
			}
			fmt.Fprintln(out, "")
		}

		renderEndpointsTable(out, *modelFlag, endpoints)
		return 0
	}

	// Mode 3: Continuous Watch Loop
	if *intervalFlag <= 0 {
		fmt.Fprintf(diag, "invalid --interval %v: must be > 0\n", *intervalFlag)
		return 1
	}
	fmt.Fprintf(out, "Starting OpenRouter Endpoint Watcher for %s (interval: %v, durable: %s)...\n", *modelFlag, *intervalFlag, durableDir)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	ticker := time.NewTicker(*intervalFlag)
	defer ticker.Stop()

	// Run first check immediately
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	endpoints, events, err := pollStep(ctx)
	cancel()
	if err != nil {
		fmt.Fprintf(diag, "[%s] poll error: %v\n", time.Now().UTC().Format("15:04:05"), err)
	} else {
		topTag := "n/a"
		topPPI := "n/a"
		if len(endpoints) > 0 {
			topTag = endpoints[0].Tag
			if endpoints[0].PPI != nil {
				topPPI = fmt.Sprintf("%.4f", *endpoints[0].PPI)
			}
		}
		fmt.Fprintf(out, "[%s] Initialized: %d endpoints found. (Top PPI: %s [%s])\n",
			time.Now().UTC().Format("15:04:05"), len(endpoints), topTag, topPPI)
		if len(events) > 0 {
			for _, ev := range events {
				fmt.Fprintf(out, "  ⚡ [%s] %s: %s\n", strings.ToUpper(ev.EventType), ev.Tag, ev.Summary)
			}
		}
	}

	for {
		select {
		case <-sigCh:
			fmt.Fprintln(out, "\nStopping OpenRouter endpoint watcher.")
			return 0
		case t := <-ticker.C:
			stepCtx, stepCancel := context.WithTimeout(context.Background(), 25*time.Second)
			eps, evs, stepErr := pollStep(stepCtx)
			stepCancel()

			ts := t.UTC().Format("15:04:05")
			if stepErr != nil {
				fmt.Fprintf(diag, "[%s] poll error: %v\n", ts, stepErr)
				continue
			}

			if len(evs) > 0 {
				fmt.Fprintf(out, "[%s] %d change(s) detected across %d endpoints:\n", ts, len(evs), len(eps))
				for _, ev := range evs {
					fmt.Fprintf(out, "  ⚡ [%s] %s: %s\n", strings.ToUpper(ev.EventType), ev.Tag, ev.Summary)
				}
			} else {
				// Quiet heartbeat
				topTag := "n/a"
				topPPI := "n/a"
				if len(eps) > 0 {
					topTag = eps[0].Tag
					if eps[0].PPI != nil {
						topPPI = fmt.Sprintf("%.4f", *eps[0].PPI)
					}
				}
				fmt.Fprintf(out, "[%s] OK: %d endpoints active (cheapest: %s @ PPI %s)\n", ts, len(eps), topTag, topPPI)
			}
		}
	}
}

func renderEndpointsTable(out io.Writer, model string, endpoints []provider.EndpointInfo) {
	fmt.Fprintf(out, "OpenRouter Providers for %s (%d active endpoints, sorted by PPI):\n", model, len(endpoints))
	fmt.Fprintf(out, "%-22s | %-15s | %9s | %9s | %9s | %7s | %8s | %7s | %6s\n",
		"TAG", "PROVIDER", "IN $/M", "CR $/M", "OUT $/M", "PPI", "LAT(p50)", "SPEED", "STATUS")
	fmt.Fprintln(out, strings.Repeat("-", 104))

	hasIonstreamFlex := false
	for _, ep := range endpoints {
		if ep.Tag == "ionstream/flex" {
			hasIonstreamFlex = true
		}
		latStr := "n/a"
		if ep.Latency30m != nil && ep.Latency30m.P50 > 0 {
			latStr = fmt.Sprintf("%.0fms", ep.Latency30m.P50)
		}
		tpStr := "n/a"
		if ep.Throughput30m != nil && ep.Throughput30m.P50 > 0 {
			tpStr = fmt.Sprintf("%.0ft/s", ep.Throughput30m.P50)
		}
		statusStr := "OK"
		if ep.Status != 0 {
			statusStr = fmt.Sprintf("%d", ep.Status)
		}

		ppiStr := "-"
		if ep.PPI != nil {
			ppiStr = fmt.Sprintf("%.4f", *ep.PPI)
		}

		fmt.Fprintf(out, "%-22s | %-15s | $%8.4f | $%8.4f | $%8.4f | %7s | %8s | %7s | %6s\n",
			ep.Tag,
			ep.ProviderName,
			ep.PromptMtok,
			ep.CacheReadMtok,
			ep.CompletionMtok,
			ppiStr,
			latStr,
			tpStr,
			statusStr,
		)
	}

	if !hasIonstreamFlex {
		fmt.Fprintln(out, strings.Repeat("-", 104))
		fmt.Fprintln(out, "⚠️ NOTICE: 'ionstream/flex' is currently MISSING from OpenRouter active endpoints.")
	}
}
