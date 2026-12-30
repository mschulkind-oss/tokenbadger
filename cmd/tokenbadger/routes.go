package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/routehealth"
)

const routesUsage = `usage: tokenbadger routes health [flags]

Reports what a routing tier costs, from local evidence only: per serving
upstream, the turn count, failed-turn count, cache resets (a turn that re-read
its prompt after a cached one, the fingerprint of a provider switch), and the
dollars those resets burned next to the median cached turn.

Flags:
  --since RFC3339        window start (default: all recorded turns)
  --as-of RFC3339        window end (default: now)
  --pi-home PATH         a Pi agent home to read; repeatable
                         (default: every discovered pi home)
  --min-cold-input N     input tokens a cold turn needs to count as a reset
                         (default 20000)
  --format text|json     output format (default text)
`

// defaultPiHomes returns every discovered agent home that is a Pi home, so the
// report sees the same stores the collector does, including the jail-local
// .yolo/setups homes.
func defaultPiHomes() []string {
	var out []string
	seen := map[string]bool{}
	for _, h := range local.DefaultHomes() {
		if h.Issue != "" || h.Path == "" {
			continue
		}
		switch filepath.Base(h.Path) {
		case ".pi", "pi":
			if !seen[h.Path] {
				seen[h.Path] = true
				out = append(out, h.Path)
			}
		}
	}
	return out
}

func runRoutes(args []string, out, diag io.Writer) int {
	if len(args) == 0 || args[0] != "health" {
		fmt.Fprint(diag, routesUsage)
		return 2
	}
	fs := flag.NewFlagSet("routes health", flag.ContinueOnError)
	fs.SetOutput(diag)
	since := fs.String("since", "", "window start (RFC3339)")
	asOf := fs.String("as-of", "", "window end (RFC3339; default now)")
	format := fs.String("format", "text", "text|json")
	minCold := fs.Int64("min-cold-input", 20000, "input tokens a cold turn needs to count as a reset")
	var piHomes homes
	fs.Var(&piHomes, "pi-home", "a Pi agent home to read; repeatable")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(diag, "routes health: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	var sinceT, asOfT time.Time
	if *since != "" {
		t, err := time.Parse(time.RFC3339, *since)
		if err != nil {
			fmt.Fprintf(diag, "routes health: bad --since: %v\n", err)
			return 2
		}
		sinceT = t.UTC()
	}
	asOfT = time.Now().UTC()
	if *asOf != "" {
		t, err := time.Parse(time.RFC3339, *asOf)
		if err != nil {
			fmt.Fprintf(diag, "routes health: bad --as-of: %v\n", err)
			return 2
		}
		asOfT = t.UTC()
	}
	if !sinceT.IsZero() && sinceT.After(asOfT) {
		fmt.Fprintf(diag, "routes health: --since (%s) must not be after --as-of (%s)\n", sinceT.Format(time.RFC3339), asOfT.Format(time.RFC3339))
		return 2
	}
	homesToRead := []string(piHomes)
	if len(homesToRead) == 0 {
		homesToRead = defaultPiHomes()
	}
	if len(homesToRead) == 0 {
		fmt.Fprintln(diag, "routes health: no Pi home found; pass --pi-home")
		return 2
	}
	var turns []routehealth.Turn
	var collectNotes []string
	for _, home := range homesToRead {
		got, notes, err := routehealth.CollectWithNotes(home, sinceT, asOfT)
		if err != nil {
			fmt.Fprintf(diag, "routes health: %s: %v\n", home, err)
			return 1
		}
		turns = append(turns, got...)
		collectNotes = append(collectNotes, notes...)
	}
	rep := routehealth.Summarize(turns, *minCold)
	rep.Notes = append(rep.Notes, collectNotes...)
	rep.Since, rep.AsOf = sinceT, asOfT
	switch *format {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(diag, "routes health: %v\n", err)
			return 1
		}
	case "text":
		routehealth.WriteText(out, rep)
	default:
		fmt.Fprintf(diag, "routes health: unknown --format %q\n", *format)
		return 2
	}
	return 0
}
