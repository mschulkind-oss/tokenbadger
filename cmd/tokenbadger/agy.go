package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/agy"
)

const agyUsage = "usage: tokenbadger agy <ingest|series> [flags]"

// runAGY implements `tokenbadger agy ingest` and `tokenbadger agy series`.
func runAGY(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(diag, agyUsage)
		return 1
	}
	switch args[0] {
	case "ingest":
		return runAGYIngest(args[1:], out, diag)
	case "series":
		return runAGYSeries(args[1:], out, diag)
	default:
		fmt.Fprintln(diag, agyUsage)
		return 1
	}
}

type agyInputList []string

func (l *agyInputList) String() string { return strings.Join(*l, ",") }
func (l *agyInputList) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("empty input path")
	}
	*l = append(*l, v)
	return nil
}

func runAGYIngest(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("agy ingest", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var inputs agyInputList
	fs.Var(&inputs, "input", "AGY statusline capture JSONL file or directory (repeatable; defaults to discovered logs)")
	format := fs.String("format", "json", "json or text")
	if fs.Parse(args) != nil || fs.NArg() > 0 || (*format != "json" && *format != "text") {
		fmt.Fprintln(diag, "usage: tokenbadger agy ingest [--input PATH]... [--format json|text]")
		return 1
	}
	var paths []string
	if len(inputs) > 0 {
		var err error
		paths, err = agy.ResolveInputs(inputs)
		if err != nil {
			fmt.Fprintf(diag, "agy ingest: %v\n", err)
			return 1
		}
	} else {
		paths = agy.DiscoverStatuslineLogs()
	}
	res, err := agy.IngestFiles(paths...)
	if err != nil {
		fmt.Fprintf(diag, "agy ingest: %v\n", err)
		return 1
	}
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

func runAGYSeries(args []string, out, diag io.Writer) int {
	const usage = "usage: tokenbadger agy series --from RFC3339 --to RFC3339 [--timezone ZONE] [--profile PATH] [--format sidescope-chart-v1]"
	fs := flag.NewFlagSet("agy series", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fromStr := fs.String("from", "", "inclusive RFC3339 start")
	toStr := fs.String("to", "", "exclusive RFC3339 end")
	tzName := fs.String("timezone", "UTC", "IANA time zone for calendar-day buckets")
	profilePath := fs.String("profile", "", "optional tokenbadger profile name or path")
	format := fs.String("format", agy.ChartVersion, "output format (sidescope-chart-v1)")
	if fs.Parse(args) != nil || *fromStr == "" || *toStr == "" || *format != agy.ChartVersion {
		fmt.Fprintln(diag, usage)
		return 2
	}
	from, err := time.Parse(time.RFC3339Nano, *fromStr)
	if err != nil {
		fmt.Fprintf(diag, "agy series: invalid --from: %v\n", err)
		return 2
	}
	to, err := time.Parse(time.RFC3339Nano, *toStr)
	if err != nil {
		fmt.Fprintf(diag, "agy series: invalid --to: %v\n", err)
		return 2
	}
	if !to.After(from) {
		fmt.Fprintln(diag, "agy series: --to must be after --from")
		return 2
	}
	loc, err := time.LoadLocation(*tzName)
	if err != nil {
		fmt.Fprintf(diag, "agy series: invalid --timezone %q: %v\n", *tzName, err)
		return 2
	}
	payload, err := agy.BuildSeries(agy.SeriesOptions{
		From:        from,
		To:          to,
		Location:    loc,
		Timezone:    *tzName,
		Now:         time.Now().UTC(),
		ProfilePath: *profilePath,
	})
	if err != nil {
		fmt.Fprintf(diag, "agy series: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(out)
	if err := enc.Encode(payload); err != nil {
		fmt.Fprintln(diag, "agy series: output failed")
		return 1
	}
	return 0
}
