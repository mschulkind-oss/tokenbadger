package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/mschulkind-oss/tokenbadger/internal/agy"
)

// runAGY implements `tokenbadger agy ingest --input PATH`: a standalone
// collector source for AGY statusline capture JSONL, consistent with
// the quota/backfill pattern of one-shot commands emitting evidence
// JSON. Daemon integration is deliberately out of scope until a live
// payload confirms the documented field names (internal/agy).
func runAGY(args []string, out, diag io.Writer) int {
	if len(args) == 0 || args[0] != "ingest" {
		fmt.Fprintln(diag, "usage: tokenbadger agy ingest --input PATH [--format json|text]")
		return 1
	}
	fs := flag.NewFlagSet("agy ingest", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	input := fs.String("input", "", "AGY statusline capture JSONL path")
	format := fs.String("format", "json", "json or text")
	if fs.Parse(args[1:]) != nil || *input == "" || (*format != "json" && *format != "text") {
		fmt.Fprintln(diag, "usage: tokenbadger agy ingest --input PATH [--format json|text]")
		return 1
	}
	f, err := os.Open(*input)
	if err != nil {
		fmt.Fprintf(diag, "agy ingest: %v\n", err)
		return 1
	}
	defer f.Close()
	res := agy.Ingest(f)
	if *format == "text" {
		fmt.Fprintf(out, "grain=%s source=%s provenance=%s lines=%d parsed=%d malformed_skipped=%d duplicates_skipped=%d unknown_payloads=%d quota_edges=%d quota_observations=%d token_deltas=%d\n",
			res.Grain, res.Source, res.Provenance, res.Stats.Lines, res.Stats.Parsed,
			res.Stats.MalformedSkipped, res.Stats.DuplicatesSkipped, res.Stats.UnknownPayloads,
			len(res.QuotaEdges), res.Stats.QuotaObservations, len(res.TokenDeltas))
		return 0
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintln(diag, "agy ingest: output failed")
		return 1
	}
	return 0
}
