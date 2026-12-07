package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

const profileUsage = `tokenbadger profile — inspect configured activity/ledger profiles

Usage:
  tokenbadger profile list [--format human|json]
  tokenbadger profile show [--profile <name|path>] [--format human|json]
`

func runProfile(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(diag, profileUsage)
		return 1
	}
	switch args[0] {
	case "list":
		return runProfileList(args[1:], out, diag)
	case "show":
		return runProfileShow(args[1:], out, diag)
	case "help", "--help", "-h":
		fmt.Fprint(out, profileUsage)
		return 0
	default:
		fmt.Fprintf(diag, "unknown profile subcommand %q. Run 'tokenbadger profile help' for usage.\n", args[0])
		return 1
	}
}

func runProfileList(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("profile list", flag.ContinueOnError)
	fs.SetOutput(diag)
	format := fs.String("format", "human", "human, text, or json")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "profile list: unexpected positional arguments")
		return 1
	}
	if *format != "human" && *format != "text" && *format != "json" {
		fmt.Fprintln(diag, "profile list: format must be human, text, or json")
		return 1
	}
	profiles, err := discovery.ListProfiles()
	if err != nil {
		fmt.Fprintf(diag, "profile list: %v\n", err)
		return 1
	}
	if profiles == nil {
		profiles = []discovery.ProfileInfo{}
	}
	if *format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(profiles); err != nil {
			fmt.Fprintf(diag, "profile list: %v\n", err)
			return 1
		}
		return 0
	}
	if len(profiles) == 0 {
		fmt.Fprintln(out, "No configured profiles found.")
		return 0
	}
	for i, p := range profiles {
		if i > 0 {
			fmt.Fprintln(out)
		}
		label := p.Name
		if p.Default {
			label = "(default)"
		}
		fmt.Fprintf(out, "%s\n", label)
		fmt.Fprintf(out, "  path: %s\n", p.Path)
		if p.Error != "" {
			fmt.Fprintf(out, "  error: %s\n", p.Error)
			continue
		}
		fmt.Fprintf(out, "  stateDir: %s\n", p.StateDir)
		fmt.Fprintf(out, "  timezone: %s\n", p.Timezone)
		fmt.Fprintf(out, "  roots: workspaces=%d sourceRoots=%d collectionPaths=%d\n",
			len(p.Workspaces), len(p.SourceRoots), len(p.CollectionPaths))
	}
	return 0
}

func runProfileShow(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("profile show", flag.ContinueOnError)
	fs.SetOutput(diag)
	profileFlag := fs.String("profile", "", "Profile name or path")
	format := fs.String("format", "human", "human, text, or json")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "profile show: unexpected positional arguments")
		return 1
	}
	if *format != "human" && *format != "text" && *format != "json" {
		fmt.Fprintln(diag, "profile show: format must be human, text, or json")
		return 1
	}
	info, err := discovery.InspectProfile(*profileFlag)
	if err != nil {
		fmt.Fprintf(diag, "profile show: %v\n", err)
		return 1
	}
	if *format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(info); err != nil {
			fmt.Fprintf(diag, "profile show: %v\n", err)
			return 1
		}
		return 0
	}
	label := info.Name
	if info.Default {
		label = "(default)"
	} else if label == "" {
		label = "(explicit path)"
	}
	fmt.Fprintf(out, "Profile: %s\n", label)
	fmt.Fprintf(out, "Path: %s (exists=%t)\n", info.Path, info.Exists)
	fmt.Fprintf(out, "StateDir: %s\n", info.StateDir)
	fmt.Fprintf(out, "Timezone: %s\n", info.Timezone)
	fmt.Fprintf(out, "Workspaces: %s\n", formatList(info.Workspaces))
	fmt.Fprintf(out, "SourceRoots: %s\n", formatList(info.SourceRoots))
	fmt.Fprintf(out, "CollectionPaths: %s\n", formatList(info.CollectionPaths))
	return 0
}

func formatList(items []string) string {
	if len(items) == 0 {
		return "(none)"
	}
	return strings.Join(items, ", ")
}
