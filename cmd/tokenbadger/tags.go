// `tokenbadger tags add|list`: the agent's write path into the append-only
// tag store (design §5). The server never writes tags; this CLI does, and
// the read API serves exactly what `tags list --format json` prints.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

// tagsCLIPath is the store path for a CLI invocation: --path, then config
// tags.path, then the durable dir's default. The jail's default durable dir
// is read-only, so an unconfigured write fails EROFS loudly instead of
// silently doing nothing.
func tagsCLIPath(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return tagsReadPath(explicit, ""), nil
	}
	_, cfg, err := config.EnsureUserConfig()
	if err != nil {
		return "", err
	}
	return tagsReadPath(explicit, configuredDurableDir(cfg)), nil
}

func runTags(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(diag, "usage: tokenbadger tags add|list")
		return 1
	}
	switch args[0] {
	case "add":
		return runTagsAdd(args[1:], out, diag)
	case "list":
		return runTagsList(args[1:], out, diag)
	default:
		fmt.Fprintln(diag, "usage: tokenbadger tags add|list")
		return 1
	}
}

func runTagsAdd(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("tags add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	slug := fs.String("slug", "", "tag slug (^[a-z0-9-]{1,64}$)")
	label := fs.String("label", "", "human label")
	since := fs.String("since", "", "inclusive RFC3339 start")
	until := fs.String("until", "", "exclusive RFC3339 end (empty = open)")
	notes := fs.String("notes", "", "free-text note")
	supersedes := fs.String("supersedes", "", "slug this record corrects or removes")
	tombstone := fs.Bool("tombstone", false, "remove the superseded slug (adds nothing)")
	createdBy := fs.String("created-by", "agent", "agent|owner")
	path := fs.String("path", "", "tag store path (default: config tags.path, then <db_dir>/tag_annotations.jsonl)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}
	sinceT, err := time.Parse(time.RFC3339, *since)
	if err != nil {
		fmt.Fprintln(diag, "since_invalid")
		return 1
	}
	rec := tags.Record{
		Slug: *slug, Label: *label, Since: sinceT.UTC(),
		Notes: *notes, CreatedBy: *createdBy,
		CreatedAt: time.Now().UTC(), Tombstone: *tombstone,
	}
	if *until != "" {
		untilT, err := time.Parse(time.RFC3339, *until)
		if err != nil {
			fmt.Fprintln(diag, "until_invalid")
			return 1
		}
		untilT = untilT.UTC()
		rec.Until = &untilT
	}
	if *supersedes != "" {
		rec.Supersedes = supersedes
	}
	storePath, err := tagsCLIPath(*path)
	if err != nil {
		fmt.Fprintln(diag, "config unavailable")
		return 1
	}
	if err := tags.Add(storePath, rec); err != nil {
		fmt.Fprintln(diag, err.Error())
		return 1
	}
	body, err := json.Marshal(rec)
	if err != nil {
		fmt.Fprintln(diag, "marshal failed")
		return 1
	}
	fmt.Fprintln(out, string(body))
	return 0
}

func runTagsList(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("tags list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", "json", "json or text")
	path := fs.String("path", "", "tag store path")
	include := fs.Bool("include-superseded", false, "print the raw log instead of current state")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || (*format != "json" && *format != "text") {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}
	storePath, err := tagsCLIPath(*path)
	if err != nil {
		fmt.Fprintln(diag, "config unavailable")
		return 1
	}
	records, warnings, err := tags.Load(storePath)
	if err != nil {
		fmt.Fprintln(diag, "tag store unreadable")
		return 1
	}
	if !*include {
		records = tags.Current(records)
	}
	if *format == "text" {
		for _, rec := range records {
			until := "open"
			if rec.Until != nil {
				until = rec.Until.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(out, "%s  %s..%s  %s\n", rec.Slug, rec.Since.UTC().Format(time.RFC3339), until, rec.Label)
		}
		return 0
	}
	env := tagsEnvelope(records, warnings)
	body, err := json.Marshal(env)
	if err != nil {
		fmt.Fprintln(diag, "marshal failed")
		return 1
	}
	fmt.Fprintln(out, string(body))
	return 0
}

// tagsEnvelope is the one payload shape both `tags list --format json` and
// GET /api/v1/tags emit, so acceptance 6 reads .data.tags on both sides.
func tagsEnvelope(records []tags.Record, warnings []tags.Warning) serve.Envelope {
	if records == nil {
		records = []tags.Record{}
	}
	slugScope := make([]string, 0, len(records))
	ws := make([]serve.Warning, 0, len(warnings))
	for _, rec := range records {
		slugScope = append(slugScope, rec.Slug)
	}
	for _, w := range warnings {
		ws = append(ws, serve.Warning{Code: w.Code, Source: "tags", Count: 1})
	}
	coverage := []serve.Coverage{}
	if len(records) > 0 {
		coverage = append(coverage, serve.Coverage{Status: "available", Agent: "tags", Units: len(records)})
	}
	return serve.Build(struct {
		Tags []tags.Record `json:"tags"`
	}{Tags: records}, serve.Params{
		Coverage: coverage, Warnings: ws,
		Matched: len(records), Partial: len(warnings) > 0,
		AsOf: time.Now().UTC(), Grain: "tags", N: len(records), NUnit: "tags",
		TagScope:  slugScope,
		AgentLink: &serve.AgentLink{CLI: "tokenbadger tags list --format json", Endpoint: "/api/v1/tags"},
	})
}
