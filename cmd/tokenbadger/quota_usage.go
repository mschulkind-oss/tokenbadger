// Architecture and invariants: docs/reference/quota-usage-attribution.md

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func runQuotaUsage(args []string, out, diag io.Writer, tracker *quota.Tracker) int {
	return runQuotaUsageWithLoader(args, out, diag, func() ([]*quota.EdgeRecord, error) {
		if tracker == nil {
			return nil, nil
		}
		return tracker.ReadEdges(0, "antigravity")
	}, scanAntigravitySegments)
}

func runQuotaUsageWithData(args []string, out, diag io.Writer, edges []*quota.EdgeRecord, scanFn func(io.Writer) []local.AntigravitySegment) int {
	return runQuotaUsageWithLoader(args, out, diag, func() ([]*quota.EdgeRecord, error) {
		return edges, nil
	}, scanFn)
}

func runQuotaUsageWithLoader(args []string, out, diag io.Writer, loadEdges func() ([]*quota.EdgeRecord, error), scanFn func(io.Writer) []local.AntigravitySegment) int {
	fs := flag.NewFlagSet("quota usage", flag.ContinueOnError)
	fs.SetOutput(diag)
	planFlag := fs.String("plan", "", "quota plan ID (required: antigravity)")
	windowFlag := fs.String("window", "current", "quota window: current or weekly")
	byFlag := fs.String("by", "", "grouping dimension: workspace, model, session, or project (required)")
	sinceFlag := fs.String("since", "", "inclusive lower bound timestamp (RFC3339)")
	untilFlag := fs.String("until", "", "exclusive upper bound timestamp (RFC3339)")
	formatFlag := fs.String("format", "text", "output format: text or json")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(diag, "unexpected positional arguments: %v\n", fs.Args())
		return 1
	}

	normPlan := quota.NormalizePlanID(*planFlag)
	if normPlan != "antigravity" {
		if *planFlag == "" {
			fmt.Fprintln(diag, "error: --plan is required (valid: antigravity)")
		} else {
			fmt.Fprintf(diag, "error: unsupported --plan %q (valid: antigravity)\n", *planFlag)
		}
		return 1
	}

	if *windowFlag != "current" && *windowFlag != "weekly" {
		fmt.Fprintf(diag, "error: invalid --window %q (valid: current, weekly)\n", *windowFlag)
		return 1
	}

	switch *byFlag {
	case "workspace", "model", "session", "project":
	default:
		if *byFlag == "" {
			fmt.Fprintln(diag, "error: --by is required (valid: workspace, model, session, project)")
		} else {
			fmt.Fprintf(diag, "error: invalid --by %q (valid: workspace, model, session, project)\n", *byFlag)
		}
		return 1
	}

	if *formatFlag != "text" && *formatFlag != "json" {
		fmt.Fprintf(diag, "error: invalid --format %q (valid: text, json)\n", *formatFlag)
		return 1
	}

	var since, until time.Time
	if *sinceFlag != "" {
		t, err := time.Parse(time.RFC3339, *sinceFlag)
		if err != nil {
			fmt.Fprintf(diag, "error: invalid --since %q: must be RFC3339 timestamp (%v)\n", *sinceFlag, err)
			return 1
		}
		since = t
	}
	if *untilFlag != "" {
		t, err := time.Parse(time.RFC3339, *untilFlag)
		if err != nil {
			fmt.Fprintf(diag, "error: invalid --until %q: must be RFC3339 timestamp (%v)\n", *untilFlag, err)
			return 1
		}
		until = t
	}
	if !since.IsZero() && !until.IsZero() && !until.After(since) {
		fmt.Fprintf(diag, "error: --until (%s) must be after --since (%s)\n", until.UTC().Format(time.RFC3339), since.UTC().Format(time.RFC3339))
		return 1
	}

	var edges []*quota.EdgeRecord
	if loadEdges != nil {
		var err error
		edges, err = loadEdges()
		if err != nil {
			fmt.Fprintf(diag, "failed reading edges: %v\n", err)
			return 1
		}
	}

	if scanFn == nil {
		scanFn = scanAntigravitySegments
	}
	segs := scanFn(diag)

	rep, err := derive.ComputeAntigravityUsage(edges, segs, derive.AntigravityUsageOptions{
		Window: *windowFlag,
		By:     *byFlag,
		Since:  since,
		Until:  until,
	})
	if err != nil {
		fmt.Fprintf(diag, "error computing quota usage: %v\n", err)
		return 1
	}

	if *formatFlag == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(diag, "error encoding JSON: %v\n", err)
			return 1
		}
		return 0
	}

	derive.RenderAntigravityUsageText(out, rep)
	return 0
}
