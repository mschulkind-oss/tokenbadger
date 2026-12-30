package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

type options struct {
	command, config, database, format, timezone, mode, catalog string
	roots, nativeSpecs, mapSpecs, projects, agents, models     []string
	assumptionsFile, now, fromDate, toDate                     string
	noWorkspaceRoots, noNative, full, details                  bool
	workers, maxUpdates                                        int
	pollSeconds                                                float64
	workersSet, maxUpdatesSet                                  bool
}

type reportEnvelope struct {
	spend.Report
	CLISchemaVersion int                 `json:"cli_schema_version"`
	Scan             map[string]any      `json:"scan"`
	Filters          map[string][]string `json:"filters"`
	FromDate         string              `json:"-"`
	ToDate           string              `json:"-"`
	DateRange        *dateRangeEnvelope  `json:"date_range,omitempty"`
}

type dateRangeEnvelope struct {
	spend.Window
	FromDate                  string `json:"from_date"`
	ToDate                    string `json:"to_date"`
	UndatedEventsOutsideRange int64  `json:"undated_events_outside_range"`
}

type scanEnvelope struct {
	SchemaVersion int    `json:"schema_version"`
	Command       string `json:"command"`
	Database      string `json:"database"`
	spend.ScanStats
}

func parseArgs(args []string) (options, error) {
	var o options
	if len(args) == 0 {
		return o, errors.New("expected scan, report, or watch command")
	}
	o.command = args[0]
	if o.command != "scan" && o.command != "report" && o.command != "watch" {
		return o, fmt.Errorf("unknown command %q (want scan, report, or watch)", o.command)
	}
	f := flag.NewFlagSet("bedrock-spend "+o.command, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&o.config, "config", defaultConfigPath(), "JSON configuration file")
	f.StringVar(&o.database, "database", "", "native SQLite state file")
	f.Var((*stringsFlag)(&o.roots), "root", "repository search root (repeatable)")
	f.BoolVar(&o.noWorkspaceRoots, "no-workspace-roots", false, "disable repository discovery")
	f.Var((*stringsFlag)(&o.nativeSpecs), "native-root", "Claude/Pi history root AGENT=PATH (repeatable)")
	f.BoolVar(&o.noNative, "no-native", false, "disable native host history discovery")
	f.Var((*stringsFlag)(&o.mapSpecs), "path-map", "map a saved workspace path OLD=NEW (repeatable)")
	f.BoolVar(&o.full, "full", false, "reparse present histories to detect interior edits")
	f.StringVar(&o.format, "format", "human", "output format: human or json")
	f.IntVar(&o.workers, "workers", 0, "bounded history parser workers (default: CPU-based)")
	f.StringVar(&o.timezone, "timezone", "", "IANA timezone for calendar windows")
	f.BoolVar(&o.details, "details", false, "show every coverage warning instead of summarized examples")
	if o.command != "scan" {
		f.StringVar(&o.mode, "mode", "", "pricing mode: best_available, historical, or as_of_current_rates")
		f.StringVar(&o.catalog, "catalog", "", "complete offline replacement catalog JSON")
		f.StringVar(&o.assumptionsFile, "assumptions-file", "", "JSON list of scoped metadata assumptions")
		f.Var((*stringsFlag)(&o.projects), "project", "include canonical project path (repeatable)")
		f.Var((*stringsFlag)(&o.agents), "agent", "include agent claude or pi (repeatable)")
		f.Var((*stringsFlag)(&o.models), "model", "include observed model (repeatable)")
		f.StringVar(&o.fromDate, "from", "", "inclusive local date (requires --to)")
		f.StringVar(&o.toDate, "to", "", "inclusive local date (requires --from)")
		f.StringVar(&o.now, "now", "", "fixed aware ISO instant")
	}
	if o.command == "watch" {
		f.Float64Var(&o.pollSeconds, "poll-seconds", 60, "watch interval in seconds (default 60; 5 and 30 are supported)")
		f.IntVar(&o.maxUpdates, "max-updates", 0, "stop watch after N reports (test/automation use)")
	}
	if err := f.Parse(args[1:]); err != nil {
		return o, fmt.Errorf("invalid option: %w", err)
	}
	if f.NArg() != 0 {
		return o, fmt.Errorf("unexpected arguments: %s", strings.Join(f.Args(), " "))
	}
	f.Visit(func(v *flag.Flag) {
		if v.Name == "workers" {
			o.workersSet = true
		}
		if v.Name == "max-updates" {
			o.maxUpdatesSet = true
		}
	})
	if o.format != "json" && o.format != "human" {
		return o, errors.New("--format must be human or json")
	}
	if o.workersSet && (o.workers < 1 || o.workers > 256) {
		return o, errors.New("--workers must be between 1 and 256")
	}
	if o.command == "watch" {
		if math.IsNaN(o.pollSeconds) || math.IsInf(o.pollSeconds, 0) || o.pollSeconds <= 0 || o.pollSeconds > float64(^uint64(0)>>1)/float64(time.Second) {
			return o, errors.New("--poll-seconds must be positive, finite, and representable")
		}
		if o.maxUpdatesSet && o.maxUpdates < 1 {
			return o, errors.New("--max-updates must be positive")
		}
	}
	if o.command != "scan" {
		if (o.fromDate == "") != (o.toDate == "") {
			return o, errors.New("--from and --to must be provided together")
		}
		if o.fromDate != "" {
			from, err1 := time.Parse("2006-01-02", o.fromDate)
			to, err2 := time.Parse("2006-01-02", o.toDate)
			if err1 != nil || err2 != nil {
				return o, errors.New("--from and --to must be ISO calendar dates")
			}
			if to.Before(from) {
				return o, errors.New("--from must not be after --to")
			}
		}
		for _, agent := range o.agents {
			if agent != "claude" && agent != "pi" {
				return o, fmt.Errorf("--agent must be claude or pi: %q", agent)
			}
		}
	}
	return o, nil
}

type stringsFlag []string

func (s *stringsFlag) String() string     { return strings.Join(*s, ",") }
func (s *stringsFlag) Set(v string) error { *s = append(*s, v); return nil }

func effectiveConfig(o options, cfg fileConfig) (spend.SourceConfig, string, error) {
	roots := cfg.WorkspaceRoots
	if o.noWorkspaceRoots {
		roots = []string{}
	} else if o.roots != nil {
		roots = o.roots
	}
	for i := range roots {
		roots[i] = expandPath(roots[i])
	}
	sources := spend.SourceConfig{WorkspaceRoots: roots, PathMaps: map[string]string{}}
	for k, v := range cfg.PathMaps {
		sources.PathMaps[k] = v
	}
	for _, item := range o.mapSpecs {
		old, new, err := splitPair(item, "--path-map")
		if err != nil {
			return sources, "", err
		}
		sources.PathMaps[old] = new
	}
	if !o.noNative {
		claudeRoot := ""
		if _, explicit := cfg.NativeRoots["claude"]; !explicit {
			var err error
			claudeRoot, err = spend.DefaultClaudeProjectsRoot()
			if err != nil {
				return sources, "", err
			}
		}
		defaultRoots := map[string]string{"claude": claudeRoot, "pi": filepath.Join(mustHome(), ".pi", "agent", "sessions")}
		if len(cfg.NativeRoots) == 0 && len(o.nativeSpecs) == 0 {
			sources.NativeDefaults = true
		} else {
			sources.NativeRoots = map[string][]string{}
			for agent, root := range defaultRoots {
				sources.NativeRoots[agent] = []string{root}
			}
			for agent, paths := range cfg.NativeRoots {
				if agent != "claude" && agent != "pi" {
					return sources, "", fmt.Errorf("config native_roots agent must be claude or pi: %s", agent)
				}
				if len(paths) == 0 {
					sources.NativeRoots[agent] = []string{}
					continue
				}
				sources.NativeRoots[agent] = []string{}
				for _, path := range paths {
					sources.NativeRoots[agent] = append(sources.NativeRoots[agent], expandPath(path))
				}
			}
			for _, item := range o.nativeSpecs {
				agent, path, err := splitPair(item, "--native-root")
				if err != nil {
					return sources, "", err
				}
				if agent != "claude" && agent != "pi" {
					return sources, "", fmt.Errorf("--native-root agent must be claude or pi")
				}
				sources.NativeRoots[agent] = append(sources.NativeRoots[agent], expandPath(path))
			}
		}
	}
	database := o.database
	if database == "" {
		database = cfg.Database
	}
	if database == "" {
		database = defaultStatePath()
	}
	return sources, expandPath(database), nil
}
func mustHome() string { home, _ := os.UserHomeDir(); return home }

func loadAssumptions(path string, base []spend.Assumption) ([]spend.Assumption, error) {
	out := append([]spend.Assumption{}, base...)
	if path == "" {
		return out, nil
	}
	data, err := os.ReadFile(expandPath(path))
	if err != nil {
		return nil, fmt.Errorf("cannot read assumptions file %s: %w", path, err)
	}
	var rows []spend.Assumption
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("cannot read assumptions file %s: %w", path, err)
	}
	var trailing any
	if err = dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("cannot read assumptions file %s: extra JSON value", path)
		}
		return nil, fmt.Errorf("cannot read assumptions file %s: %w", path, err)
	}
	out = append(out, rows...)
	return out, nil
}

func parseNow(value string) (time.Time, error) {
	if value == "" {
		return time.Now(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.Replace(value, "Z", "+00:00", 1))
	if err != nil {
		return time.Time{}, fmt.Errorf("--now must be an aware ISO timestamp: %w", err)
	}
	return parsed, nil
}

func summaryScan(scan spend.ScanStats) map[string]any {
	return map[string]any{"files_scanned": scan.FilesScanned, "lines_read": scan.LinesRead, "bytes_read": scan.BytesRead, "warnings": scan.Warnings}
}

func runOnce(ctx context.Context, o options, cfg fileConfig, e *spend.Engine, sources spend.SourceConfig, database string, stdout io.Writer) error {
	scan, err := e.Update(ctx, sources, o.full)
	if err != nil {
		return fmt.Errorf("scan: %w", err)
	}
	if o.command == "scan" {
		value := scanEnvelope{SchemaVersion: 1, Command: "scan", Database: database, ScanStats: scan}
		if o.format == "json" {
			return writeJSON(stdout, value, false)
		}
		return renderHuman(stdout, value, o.details)
	}
	timezone := o.timezone
	if timezone == "" {
		timezone = cfg.Timezone
	}
	if timezone == "" {
		timezone = "UTC"
	}
	if _, err = time.LoadLocation(timezone); err != nil {
		return fmt.Errorf("unknown IANA timezone: %s", timezone)
	}
	mode := o.mode
	if mode == "" {
		mode = cfg.Mode
	}
	if mode == "" {
		mode = "best_available"
	}
	if mode != "best_available" && mode != "historical" && mode != "as_of_current_rates" {
		return fmt.Errorf("invalid pricing mode: %s", mode)
	}
	catalogPath := o.catalog
	if catalogPath == "" {
		catalogPath = cfg.Catalog
	}
	var catalog []byte
	if catalogPath != "" {
		catalog, err = os.ReadFile(expandPath(catalogPath))
		if err != nil {
			return fmt.Errorf("cannot read catalog %s: %w", catalogPath, err)
		}
	}
	assumptions, err := loadAssumptions(o.assumptionsFile, cfg.Assumptions)
	if err != nil {
		return err
	}
	now, err := parseNow(o.now)
	if err != nil {
		return err
	}
	query := spend.ReportQuery{Now: now, Timezone: timezone, Mode: mode, Catalog: catalog, Assumptions: assumptions,
		Projects: o.projects, Agents: o.agents, Models: o.models, FromDate: o.fromDate, ToDate: o.toDate}
	report, err := e.Report(ctx, query)
	if err != nil {
		return fmt.Errorf("report: %w", err)
	}
	value := reportEnvelope{Report: report, CLISchemaVersion: 1, Scan: summaryScan(scan), Filters: map[string][]string{"project": nonnil(o.projects), "agent": nonnil(o.agents), "model": nonnil(o.models)}, FromDate: o.fromDate, ToDate: o.toDate}
	if report.DateRange != nil {
		value.DateRange = &dateRangeEnvelope{Window: *report.DateRange, FromDate: o.fromDate, ToDate: o.toDate, UndatedEventsOutsideRange: report.UndatedEvents}
	}
	if o.format == "json" {
		return writeJSON(stdout, value, o.command == "watch")
	}
	return renderHuman(stdout, value, o.details)
}
func nonnil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
func writeJSON(w io.Writer, value any, compact bool) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if !compact {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(value)
}

// Run executes one CLI command. Watch mode performs synchronous, non-overlapping ticks
// and reuses its one open engine until context cancellation.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx.Err() != nil {
		return 0
	}
	if isHelp(args) {
		writeHelp(stdout, args)
		return 0
	}
	o, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "bedrock-spend: %v\n", err)
		return 2
	}
	cfg, err := readConfig(o.config)
	if err != nil {
		fmt.Fprintf(stderr, "bedrock-spend: %v\n", err)
		return 2
	}
	sources, database, err := effectiveConfig(o, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "bedrock-spend: %v\n", err)
		return 2
	}
	if o.workersSet && (o.workers < 1 || o.workers > 256) {
		fmt.Fprintln(stderr, "bedrock-spend: --workers must be between 1 and 256")
		return 2
	}
	engine, err := spend.Open(ctx, database, spend.Options{Workers: o.workers})
	if err != nil {
		if ctx.Err() != nil {
			return 0
		}
		fmt.Fprintf(stderr, "bedrock-spend: %v\n", err)
		return 2
	}
	defer engine.Close()
	updates := 0
	for {
		if err = runOnce(ctx, o, cfg, engine, sources, database, stdout); err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintf(stderr, "bedrock-spend: %v\n", err)
			return 2
		}
		updates++
		if o.command != "watch" || (o.maxUpdates > 0 && updates >= o.maxUpdates) {
			return 0
		}
		timer := time.NewTimer(time.Duration(o.pollSeconds * float64(time.Second)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
}

func isHelp(args []string) bool {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return true
	}
	if len(args) < 2 || (args[0] != "scan" && args[0] != "report" && args[0] != "watch") {
		return false
	}
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func writeHelp(w io.Writer, args []string) {
	command := ""
	if len(args) > 0 && args[0] != "--help" && args[0] != "-h" {
		command = " " + args[0]
	}
	fmt.Fprintf(w, "Usage: bedrock-spend%s [options]\n\nCommands: scan, report, watch\n", command)
	fmt.Fprintln(w, "Common options: --config, --database, --root, --native-root AGENT=PATH,")
	fmt.Fprintln(w, "  --no-workspace-roots, --no-native, --path-map OLD=NEW, --workers, --full,")
	fmt.Fprintln(w, "  --format human|json, --timezone, --mode, --catalog, --assumptions-file,")
	fmt.Fprintln(w, "  --project, --agent, --model, --from, --to, --now, --details")
	if len(args) > 0 && args[0] == "watch" {
		fmt.Fprintln(w, "Watch options: --poll-seconds (default 60; supports 5 or 30), --max-updates")
	}
	fmt.Fprintln(w, "The checkout wrapper requires an explicit native build; see docs/bedrock-spend/qa.md.")
}
