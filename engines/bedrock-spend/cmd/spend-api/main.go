// spend-api is a fixture/benchmark harness, not the end-user CLI.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var req struct {
		Database     string
		Options      spend.Options
		SourceConfig spend.SourceConfig
		Query        spend.ReportQuery
		Full         bool
		Inspect      bool
	}
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		fmt.Fprintln(os.Stderr, "invalid API request")
		os.Exit(2)
	}
	e, err := spend.Open(ctx, req.Database, req.Options)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer e.Close()
	stats, err := e.Update(ctx, req.SourceConfig, req.Full)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	report, err := e.Report(ctx, req.Query)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	result := map[string]any{"scan": stats, "report": report}
	if req.Inspect {
		events, err := e.Events(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		prices, err := e.Prices(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		result["events"] = events
		result["prices"] = prices
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(1)
	}
}
