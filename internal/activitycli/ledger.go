package activitycli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/collect"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

// exitError carries the process exit code for a failed ledger command.
type exitError struct {
	Code int
	Msg  string
}

func (e exitError) Error() string { return e.Msg }

const (
	exitFailure = 1
	exitUsage   = 2
	exitVerify  = 3
	exitBusy    = 4

	ledgerBusyMessage = "ledger sync: the collector is already running (another process holds the writer lock)"
)

// ledgerReader is the read side the commands need: ledger v1 plus verify.
type ledgerReader interface {
	wire.Reader
	Verify(ctx context.Context) (ledger.Verify, error)
}

// ledgerParsers turns flag values into queries; tests may replace them.
type ledgerParsers struct {
	status       func(url.Values) error
	coordinators func(url.Values, time.Time) (wire.CoordinatorsQuery, error)
	session      func(string, url.Values) (wire.SessionQuery, error)
	series       func(url.Values, time.Time) (wire.SeriesQuery, error)
	coverage     func(url.Values) (wire.CoverageQuery, error)
}

// ledgerSyncStore is the write handle sync needs.
type ledgerSyncStore interface {
	collect.Store
	Generation(ctx context.Context) (int64, error)
	Close() error
}

// ledgerEnv holds everything a command takes from outside the process.
type ledgerEnv struct {
	now         func() time.Time
	loadProfile func(path string) (config.Profile, error)
	openReader  func(ctx context.Context, p config.Profile) (ledgerReader, func() error, error)
	parse       ledgerParsers
	hold        func(dir string) (func(), error)
	openStore   func(ctx context.Context, p config.Profile) (ledgerSyncStore, error)
	roots       func(p config.Profile) ([]collect.Root, []string, error)
	collect     func(ctx context.Context, s ledgerSyncStore, roots []collect.Root, workspaces []string) (collect.SyncResult, error)
	// quota reads the retained quota readings; nil reads none.
	quota                 func(p config.Profile, now time.Time) quota.Snapshot
	fetchProviders        func(ctx context.Context, asOf time.Time) provider.Result
	scanLocal             func(p config.Profile, agent string) local.Result
	skipHostAutoModeRoots bool
}

func defaultLedgerEnv() ledgerEnv {
	return ledgerEnv{
		now: time.Now,
		loadProfile: func(path string) (config.Profile, error) {
			return config.Load(path)
		},
		openReader: func(ctx context.Context, p config.Profile) (ledgerReader, func() error, error) {
			cat, err := price.Load(nil)
			if err != nil {
				return nil, nil, err
			}
			r, err := ledger.OpenReadOnly(ctx, p.StateDir, cat)
			if err != nil {
				return nil, nil, err
			}
			return r, r.Close, nil
		},
		parse: ledgerParsers{
			status:       wire.ParseStatus,
			coordinators: wire.ParseCoordinators,
			session:      wire.ParseSession,
			series:       wire.ParseSeries,
			coverage:     wire.ParseCoverage,
		},
		hold: config.HoldWriter,
		quota: func(p config.Profile, now time.Time) quota.Snapshot {
			s, _ := quota.ReadRetained(filepath.Join(p.StateDir, "quota"), now)
			return s
		},
		fetchProviders: func(ctx context.Context, asOf time.Time) provider.Result {
			return (provider.Reader{}).Fetch(ctx, asOf)
		},
		scanLocal: func(p config.Profile, agent string) local.Result {
			cacheDir := ""
			if p.StateDir != "" {
				cacheDir = filepath.Join(p.StateDir, "local-cache")
			}
			return local.Scan(local.Options{CacheDir: cacheDir, Agent: agent})
		},
		openStore: func(ctx context.Context, p config.Profile) (ledgerSyncStore, error) {
			cat, err := price.Load(nil)
			if err != nil {
				return nil, err
			}
			return ledger.Open(ctx, p.StateDir, cat)
		},
		roots: func(p config.Profile) ([]collect.Root, []string, error) {
			snap, err := retainedInventory(p)
			if err != nil {
				return nil, nil, err
			}
			if config.StateOverlapsSources(snap.Roots, p.StateDir) {
				return nil, nil, errors.New("stateDir overlaps registered sources")
			}
			roots, workspaces := ledgerRoots(snap)
			return roots, workspaces, nil
		},
		collect: func(ctx context.Context, s ledgerSyncStore, roots []collect.Root, workspaces []string) (collect.SyncResult, error) {
			return collect.New(collect.Options{
				Store:      s,
				Roots:      func() []collect.Root { return roots },
				Workspaces: func() []string { return workspaces },
				Pace:       false,
			}).Sync(ctx)
		},
	}
}

func ledgerCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runLedger(ctx, defaultLedgerEnv(), args, stdout, stderr)
}

// commonFlags are the flags every ledger command accepts.
type commonFlags struct {
	profile, format string
	timeout         time.Duration
}

func runLedger(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError("ledger requires status, sync, verify, coordinators, session, series, coverage, capabilities, export, merge, reconcile, wire, efficiency, cold-cache or cache-retention")
	}
	command, rest := args[0], args[1:]
	if command == "wire" {
		return runLedgerWire(ctx, env, rest, stdout, stderr)
	}
	if command == "efficiency" {
		return runLedgerEfficiency(ctx, env, rest, stdout, stderr)
	}
	if command == "cold-cache" {
		return runLedgerColdCache(ctx, env, rest, stdout, stderr)
	}
	if command == "cache-retention" {
		return runLedgerCacheRetention(ctx, env, rest, stdout, stderr)
	}
	switch command {
	case "status", "sync", "verify", "coordinators", "session", "series", "coverage", "capabilities", "export", "merge", "reconcile":
	default:
		return usageError("unknown ledger command")
	}
	var (
		cf                                              commonFlags
		from, to, workspace                             string
		harness, sinceModel, repriceAs                  string
		model, role, channel, columns                   string
		bucket, timezone, groupBy, layout               string
		outPath, since, sessionsCSV                     string
		billedFile, bedrockCE, bedrockCW                string
		matrixProvider, matrixWindow                    string
		matrixUntil, matrixReason                       string
		threshold                                       = reconcile.DefaultThreshold
		dryRun, jsonFlag, threeStream, matrix           bool
		defaultTimeout                                  = 10 * time.Second
		wantFrom, wantWorkspace, wantSession, wantSerie bool
		batchIDs                                        []string
	)
	switch command {
	case "sync", "export", "merge", "reconcile":
		defaultTimeout = 0
	case "coordinators":
		wantFrom, wantWorkspace = true, true
	case "coverage":
		wantFrom, wantWorkspace = true, true
	case "session":
		wantFrom, wantSession = true, true
	case "series":
		wantFrom, wantWorkspace, wantSerie = true, true, true
	}
	f := flag.NewFlagSet("tokenbadger ledger "+command, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cf.profile, "profile", "", "Durable profile name or path")
	f.StringVar(&cf.format, "format", "table", "table or json")
	f.DurationVar(&cf.timeout, "timeout", defaultTimeout, "Command deadline; 0 means none")
	if command == "export" {
		f.StringVar(&outPath, "out", "", "Output JSONL bundle path")
		f.StringVar(&since, "since", "", "Export facts and quota observations at or after this date (YYYY-MM-DD or RFC3339)")
	}
	if command == "merge" {
		f.BoolVar(&dryRun, "dry-run", false, "Report what would change without modifying the target ledger")
	}
	if command == "reconcile" {
		f.StringVar(&billedFile, "billed-file", "", "Path to JSON billed buckets file for offline reconciliation")
		f.StringVar(&bedrockCE, "bedrock-ce", "", "AWS Bedrock Cost Explorer JSON file path, or 'live' to query aws ce get-cost-and-usage")
		f.StringVar(&bedrockCW, "bedrock-cw", "", "AWS Bedrock CloudWatch GetMetricData JSON file path, or 'live' to query aws cloudwatch (near-real-time)")
		f.BoolVar(&threeStream, "three-stream", false, "Compare session history (facts), host eBPF (wire_events), and provider billing independently")
		f.BoolVar(&matrix, "matrix", false, "Build asymmetric per-provider reconciliation error matrices")
		f.StringVar(&matrixProvider, "provider", "all", "Provider for --matrix (openrouter, antigravity, openai-codex, claude, bedrock, github-copilot, or all)")
		f.StringVar(&matrixWindow, "window", string(reconcile.MatrixWindowOverlap), "Window for --matrix table rendering: overlap or all_time")
		f.StringVar(&since, "since", "", "Optional good-period start for --matrix (YYYY-MM-DD or RFC3339)")
		f.StringVar(&matrixUntil, "until", "", "Optional good-period end for --matrix (YYYY-MM-DD or RFC3339)")
		f.StringVar(&matrixReason, "reason", "", "Optional explanation for explicit --since/--until good-period bounds")
		f.StringVar(&outPath, "out", "", "Optional output JSON path for --matrix")
		f.Float64Var(&threshold, "threshold", reconcile.DefaultThreshold, "Allowed relative drift threshold for tokens and cost")
		f.BoolVar(&jsonFlag, "json", false, "Emit JSON output")
	}
	if wantFrom {
		f.StringVar(&from, "from", "", "Inclusive RFC3339 instant")
		f.StringVar(&to, "to", "", "Exclusive RFC3339 instant")
	}
	if wantWorkspace {
		f.StringVar(&workspace, "workspace", "", "Limit to one workspace")
	}
	if wantSession {
		f.StringVar(&harness, "harness", "", "claude or pi")
		f.StringVar(&sinceModel, "since-model", "", "Start at the main run's first response on this model")
		f.StringVar(&repriceAs, "reprice-as", "", "Add a labeled same-token scenario at this model's rates")
		f.StringVar(&sessionsCSV, "sessions", "", "Comma-separated session IDs for batch lookup")
	}
	if wantSerie {
		f.StringVar(&bucket, "bucket", "", "minute, 5min, 15min, hour or day")
		f.StringVar(&timezone, "timezone", "", "IANA time zone for buckets")
		f.StringVar(&groupBy, "group-by", "", "Up to three of model, workspace, role, harness, channel, comma-separated; or none for one total")
		f.StringVar(&model, "model", "", "Limit to one model; (unknown) for responses with no recorded model")
		f.StringVar(&harness, "harness", "", "Limit to one harness: claude or pi")
		f.StringVar(&role, "role", "", "Limit to one role")
		f.StringVar(&channel, "channel", "", "Limit to one billing channel: metered, subscription or subscription:<provider>")
		f.StringVar(&columns, "columns", "", "With --layout columns: only these counters, comma-separated")
		f.StringVar(&layout, "layout", "", "JSON values: objects (a usage object per bucket) or columns (one array per counter)")
	}
	positional, err := parseInterspersed(f, rest)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(err.Error())
	}
	switch command {
	case "session":
		if sessionsCSV != "" {
			if len(positional) > 0 {
				return usageError("session cannot combine positional session id with --sessions")
			}
			batchIDs, err = parseSessionBatchIDs(sessionsCSV)
			if err != nil {
				return usageError(err.Error())
			}
		} else if len(positional) != 1 {
			return usageError("session requires exactly one session id or --sessions")
		}
	case "merge":
		if len(positional) == 0 {
			return usageError("merge requires at least one bundle file")
		}
	default:
		if len(positional) != 0 {
			return usageError("unexpected arguments")
		}
	}
	if command == "export" && strings.TrimSpace(outPath) == "" {
		return usageError("export requires --out")
	}
	if jsonFlag {
		cf.format = "json"
	}
	if cf.format != "table" && cf.format != "json" {
		return usageError("format must be table or json")
	}
	if threshold < 0 {
		return usageError("threshold must not be negative")
	}
	if cf.timeout < 0 {
		return usageError("timeout must not be negative")
	}

	values := url.Values{}
	set := func(k, v string) {
		if v != "" {
			values.Set(k, v)
		}
	}
	set("from", from)
	set("to", to)
	set("workspace", workspace)
	set("harness", harness)
	set("sinceModel", sinceModel)
	set("repriceAs", repriceAs)
	set("bucket", bucket)
	set("timezone", timezone)
	set("groupBy", groupBy)
	set("model", model)
	set("role", role)
	set("channel", channel)
	if cf.format == "json" {
		set("layout", layout) // the table always prints one row per bucket and group
		set("columns", columns)
	} else if layout != "" && layout != "objects" && layout != "columns" {
		return usageError("layout must be objects or columns")
	}

	if command == "capabilities" {
		// The contract of this build; it reads no profile and no ledger.
		v := wire.Describe()
		return emit(stdout, cf.format, v, nil, func() error { return renderCapabilities(stdout, v) })
	}
	profilePath := cf.profile
	if profilePath == "" {
		d, err := config.DefaultPath()
		if err != nil {
			return runtimeError(command, err)
		}
		profilePath = d
	}
	p, err := env.loadProfile(profilePath)
	if err != nil {
		return runtimeError(command, err)
	}
	if cf.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cf.timeout)
		defer cancel()
	}
	if command == "sync" {
		return ledgerSync(ctx, env, p, cf.format, stdout)
	}
	loc, err := config.Zone(p.Timezone)
	if err != nil {
		return runtimeError(command, err)
	}
	if command == "export" {
		return ledgerExport(ctx, env, p, loc, outPath, since, cf.format, stdout)
	}
	if command == "merge" {
		return ledgerMerge(ctx, env, p, positional, dryRun, cf.format, stdout)
	}
	if command == "reconcile" {
		if matrix {
			return ledgerReconcileMatrix(ctx, env, p, matrixProvider, matrixWindow, since, matrixUntil, matrixReason, outPath, cf.format, stdout)
		}
		return ledgerReconcile(ctx, env, p, billedFile, bedrockCE, bedrockCW, threeStream, matrixProvider, since, matrixUntil, threshold, cf.format, stdout)
	}
	if command == "series" && timezone == "" && p.Timezone != "" && p.Timezone != "Local" {
		values.Set("timezone", p.Timezone)
	}

	// Parse before opening so a bad query never touches the ledger.
	now := env.now()
	var run func(r ledgerReader) error
	switch command {
	case "status":
		if err := env.parse.status(values); err != nil {
			return refusal(command, err)
		}
		run = func(r ledgerReader) error {
			v, err := r.Status(ctx)
			return emit(stdout, cf.format, v, err, func() error { return renderStatus(stdout, v, loc) })
		}
	case "verify":
		run = func(r ledgerReader) error {
			v, err := r.Verify(ctx)
			if err != nil {
				return err
			}
			if err := emit(stdout, cf.format, v, nil, func() error { return renderVerify(stdout, v) }); err != nil {
				return err
			}
			if !v.OK || len(v.Differences) > 0 {
				return exitError{exitVerify, "ledger verify: rollups differ from facts"}
			}
			return nil
		}
	case "coordinators":
		q, err := env.parse.coordinators(values, now)
		if err != nil {
			return refusal(command, err)
		}
		run = func(r ledgerReader) error {
			v, err := r.Coordinators(ctx, q)
			return emit(stdout, cf.format, v, err, func() error { return renderCoordinators(stdout, v, loc) })
		}
	case "session":
		if len(batchIDs) > 0 {
			queries := make([]wire.SessionQuery, 0, len(batchIDs))
			for _, id := range batchIDs {
				q, err := env.parse.session(id, values)
				if err != nil {
					return refusal(command, err)
				}
				queries = append(queries, q)
			}
			run = func(r ledgerReader) error {
				out := batchSessions{Sessions: make([]wire.Session, 0, len(queries))}
				for _, q := range queries {
					v, err := r.Session(ctx, q)
					if err != nil {
						var we *wire.Error
						if errors.As(err, &we) && (we.Status == 400 || we.Status == 404) {
							out.Errors = append(out.Errors, batchSessionError{
								SessionID: q.Session,
								Status:    we.Status,
								Code:      we.Code,
							})
							continue
						}
						return err
					}
					out.Sessions = append(out.Sessions, v)
				}
				return emit(stdout, cf.format, out, nil, func() error { return renderBatchSessions(stdout, out, loc) })
			}
			break
		}
		q, err := env.parse.session(positional[0], values)
		if err != nil {
			return refusal(command, err)
		}
		run = func(r ledgerReader) error {
			v, err := r.Session(ctx, q)
			return emit(stdout, cf.format, v, err, func() error { return renderSession(stdout, v, loc) })
		}
	case "series":
		q, err := env.parse.series(values, now)
		if err != nil {
			return refusal(command, err)
		}
		run = func(r ledgerReader) error {
			v, err := r.Series(ctx, q)
			return emit(stdout, cf.format, v, err, func() error { return renderSeries(stdout, v, loc) })
		}
	case "coverage":
		q, err := env.parse.coverage(values)
		if err != nil {
			return refusal(command, err)
		}
		run = func(r ledgerReader) error {
			v, err := r.Coverage(ctx, q)
			return emit(stdout, cf.format, v, err, func() error { return renderCoverage(stdout, v, loc) })
		}
	}
	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		return runtimeError(command, err)
	}
	defer closeReader()
	return finish(command, run(r))
}

type batchSessions struct {
	Sessions []wire.Session      `json:"sessions"`
	Errors   []batchSessionError `json:"errors,omitempty"`
}

type batchSessionError struct {
	SessionID string `json:"sessionId"`
	Status    int    `json:"status"`
	Code      string `json:"code"`
}

func parseSessionBatchIDs(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		if id == "" {
			return nil, errors.New("sessions must not contain empty session id")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, errors.New("sessions requires at least one session id")
	}
	return out, nil
}

// parseInterspersed parses flags that may come before or after positionals.
func parseInterspersed(f *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		if f.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, f.Arg(0))
		args = f.Args()[1:]
	}
}

func usageError(msg string) error { return exitError{exitUsage, "ledger: " + msg} }

func runtimeError(command string, err error) error {
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return exitError{exitFailure, fmt.Sprintf("ledger %s: %s (context deadline exceeded; pass --timeout <dur> to increase)", command, msg)}
	case errors.Is(err, context.Canceled):
		return exitError{exitFailure, fmt.Sprintf("ledger %s: %s (canceled)", command, msg)}
	}
	if cause := unwrapCauseText(err); cause != "" {
		lower := strings.ToLower(cause)
		switch {
		case strings.Contains(lower, "locked") || strings.Contains(lower, "busy"):
			return exitError{exitFailure, fmt.Sprintf("ledger %s: %s (database locked / busy)", command, msg)}
		case strings.Contains(lower, "corrupt") || strings.Contains(lower, "malformed"):
			return exitError{exitFailure, fmt.Sprintf("ledger %s: %s (database corrupt)", command, msg)}
		case strings.Contains(lower, "disk i/o") || strings.Contains(lower, "no space"):
			return exitError{exitFailure, fmt.Sprintf("ledger %s: %s (storage I/O error)", command, msg)}
		}
	}
	return exitError{exitFailure, fmt.Sprintf("ledger %s: %s", command, msg)}
}

func unwrapCauseText(err error) string {
	type multiUnwrap interface{ Unwrap() []error }
	var mu multiUnwrap
	if errors.As(err, &mu) {
		var parts []string
		for _, sub := range mu.Unwrap() {
			if sub != nil && sub.Error() != err.Error() {
				parts = append(parts, sub.Error())
			}
		}
		return strings.Join(parts, "; ")
	}
	if u := errors.Unwrap(err); u != nil {
		return u.Error()
	}
	return ""
}

// refusal maps a refused query (wire.Error 400/404) or a bad parameter to exit 2.
func refusal(command string, err error) error {
	return exitError{exitUsage, fmt.Sprintf("ledger %s: %s", command, err)}
}

// finish maps an answer error to its exit code.
func finish(command string, err error) error {
	if err == nil {
		return nil
	}
	var ee exitError
	if errors.As(err, &ee) {
		return ee
	}
	var we *wire.Error
	if errors.As(err, &we) && (we.Status == 400 || we.Status == 404) {
		return refusal(command, err)
	}
	return runtimeError(command, err)
}

// emit writes the answer as JSON or through the table renderer; err short-circuits.
func emit(w io.Writer, format string, v any, err error, table func() error) error {
	if err != nil {
		return err
	}
	if format == "json" {
		return json.NewEncoder(w).Encode(v)
	}
	return table()
}

type syncReport struct {
	GenerationBefore int64 `json:"generationBefore"`
	GenerationAfter  int64 `json:"generationAfter"`
	FilesRead        int64 `json:"filesRead"`
	BytesRead        int64 `json:"bytesRead"`
	FactsChanged     int64 `json:"factsChanged"`
	Behind           int64 `json:"behind"`
}

func ledgerSync(ctx context.Context, env ledgerEnv, p config.Profile, format string, stdout io.Writer) error {
	release, err := env.hold(p.StateDir)
	if err != nil {
		if errors.Is(err, config.ErrWriterBusy) {
			return exitError{exitBusy, ledgerBusyMessage}
		}
		return runtimeError("sync", err)
	}
	defer release()
	roots, workspaces, err := env.roots(p)
	if err != nil {
		return runtimeError("sync", err)
	}
	store, err := env.openStore(ctx, p)
	if err != nil {
		return runtimeError("sync", err)
	}
	defer store.Close()
	before, err := store.Generation(ctx)
	if err != nil {
		return runtimeError("sync", err)
	}
	res, err := env.collect(ctx, store, roots, workspaces)
	if err != nil {
		return runtimeError("sync", err)
	}
	after, err := store.Generation(ctx)
	if err != nil {
		return runtimeError("sync", err)
	}
	rep := syncReport{before, after, res.FilesRead, res.BytesRead, res.FactsChanged, res.Behind}
	if format == "json" {
		err = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, err = fmt.Fprintf(stdout, "generation %d -> %d  files %d  bytes %d  facts %d\n", before, after, res.FilesRead, res.BytesRead, res.FactsChanged)
	}
	if err != nil {
		return runtimeError("sync", err)
	}
	if res.Behind > 0 {
		return exitError{exitFailure, fmt.Sprintf("ledger sync: stopped with %d files still behind", res.Behind)}
	}
	return nil
}

type ledgerExporter interface {
	Export(ctx context.Context, w io.Writer, opts ledger.ExportOptions) (ledger.ExportStats, error)
}

type ledgerMerger interface {
	MergeBundle(ctx context.Context, r io.Reader, opts ledger.MergeOptions) (ledger.MergeStats, error)
}

type exportReport struct {
	Out               string `json:"out"`
	Runs              int64  `json:"runs"`
	Facts             int64  `json:"facts"`
	Requests          int64  `json:"requests"`
	QuotaObservations int64  `json:"quotaObservations"`
}

type mergeReport struct {
	Files            int   `json:"files"`
	DryRun           bool  `json:"dryRun"`
	GenerationBefore int64 `json:"generationBefore"`
	GenerationAfter  int64 `json:"generationAfter"`
	RunsInserted     int64 `json:"runsInserted"`
	RunsUpdated      int64 `json:"runsUpdated"`
	RunsSkipped      int64 `json:"runsSkipped"`
	FactsInserted    int64 `json:"factsInserted"`
	FactsUpdated     int64 `json:"factsUpdated"`
	FactsSkipped     int64 `json:"factsSkipped"`
	RequestsMerged   int64 `json:"requestsMerged"`
	QuotaInserted    int64 `json:"quotaInserted"`
	QuotaSkipped     int64 `json:"quotaSkipped"`
}

type bundleQuotaLine struct {
	Kind        string            `json:"kind"`
	Observation quota.Observation `json:"observation"`
}

type quotaObsKey struct {
	provider   string
	accountKey string
	id         string
	observedNs int64
}

func obsKey(o quota.Observation) quotaObsKey {
	return quotaObsKey{
		provider:   o.Provider,
		accountKey: o.AccountKey,
		id:         o.ID,
		observedNs: o.ObservedAt.UTC().UnixNano(),
	}
}

func parseSinceDate(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since date %q (expected YYYY-MM-DD or RFC3339)", s)
}

func readQuotaObservations(dir string) ([]quota.Observation, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "observations-") && strings.HasSuffix(entry.Name(), ".jsonl") {
			files = append(files, filepath.Join(dir, entry.Name()))
		}
	}
	sort.Strings(files)
	var out []quota.Observation
	seen := map[quotaObsKey]bool{}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 4096), 4<<20)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var o quota.Observation
			if json.Unmarshal(line, &o) != nil || o.SchemaVersion != quota.SchemaVersion || o.ID == "" {
				continue
			}
			k := obsKey(o)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, o)
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func ledgerExport(ctx context.Context, env ledgerEnv, p config.Profile, loc *time.Location, outPath, sinceStr, format string, stdout io.Writer) error {
	sinceTime, err := parseSinceDate(sinceStr, loc)
	if err != nil {
		return refusal("export", err)
	}
	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		return runtimeError("export", err)
	}
	defer closeReader()

	exp, ok := r.(ledgerExporter)
	if !ok {
		return runtimeError("export", errors.New("ledger reader does not support export"))
	}

	outDir := filepath.Dir(outPath)
	if outDir != "" && outDir != "." {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return runtimeError("export", err)
		}
	}
	tmp, err := os.CreateTemp(outDir, ".ledger-export-*.jsonl")
	if err != nil {
		return runtimeError("export", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return runtimeError("export", err)
	}

	stats, err := exp.Export(ctx, tmp, ledger.ExportOptions{Since: sinceTime, Now: env.now})
	if err != nil {
		return runtimeError("export", err)
	}

	quotaObs, err := readQuotaObservations(filepath.Join(p.StateDir, "quota"))
	if err != nil {
		return runtimeError("export", err)
	}
	var quotaCount int64
	bw := bufio.NewWriter(tmp)
	for _, o := range quotaObs {
		if !sinceTime.IsZero() && o.ObservedAt.Before(sinceTime) {
			continue
		}
		b, err := json.Marshal(bundleQuotaLine{Kind: "quota", Observation: o})
		if err != nil {
			return runtimeError("export", err)
		}
		if _, err := bw.Write(b); err != nil {
			return runtimeError("export", err)
		}
		if err := bw.WriteByte('\n'); err != nil {
			return runtimeError("export", err)
		}
		quotaCount++
	}
	if err := bw.Flush(); err != nil {
		return runtimeError("export", err)
	}
	if err := tmp.Sync(); err != nil {
		return runtimeError("export", err)
	}
	if err := tmp.Close(); err != nil {
		return runtimeError("export", err)
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return runtimeError("export", err)
	}
	cleanup = false

	rep := exportReport{
		Out:               outPath,
		Runs:              stats.Runs,
		Facts:             stats.Facts,
		Requests:          stats.Requests,
		QuotaObservations: quotaCount,
	}
	if format == "json" {
		err = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, err = fmt.Fprintf(stdout, "exported %s  runs %d  facts %d  requests %d  quota %d\n",
			rep.Out, rep.Runs, rep.Facts, rep.Requests, rep.QuotaObservations)
	}
	if err != nil {
		return runtimeError("export", err)
	}
	return nil
}

func ledgerMerge(ctx context.Context, env ledgerEnv, p config.Profile, paths []string, dryRun bool, format string, stdout io.Writer) error {
	release, err := env.hold(p.StateDir)
	if err != nil {
		if errors.Is(err, config.ErrWriterBusy) {
			return exitError{exitBusy, ledgerBusyMessage}
		}
		return runtimeError("merge", err)
	}
	defer release()

	store, err := env.openStore(ctx, p)
	if err != nil {
		return runtimeError("merge", err)
	}
	defer store.Close()

	merger, ok := store.(ledgerMerger)
	if !ok {
		return runtimeError("merge", errors.New("ledger store does not support merge"))
	}

	rep := mergeReport{
		Files:  len(paths),
		DryRun: dryRun,
	}
	var incomingQuota []quota.Observation

	for i, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return runtimeError("merge", err)
		}
		st, merr := merger.MergeBundle(ctx, f, ledger.MergeOptions{
			DryRun: dryRun,
			OnExtraLine: func(kind string, raw []byte) error {
				if kind != "quota" {
					return nil
				}
				var ql bundleQuotaLine
				if err := json.Unmarshal(raw, &ql); err != nil {
					return err
				}
				if ql.Observation.SchemaVersion == quota.SchemaVersion && ql.Observation.ID != "" {
					incomingQuota = append(incomingQuota, ql.Observation)
				}
				return nil
			},
		})
		f.Close()
		if merr != nil {
			return runtimeError("merge", merr)
		}
		if i == 0 {
			rep.GenerationBefore = st.GenerationBefore
		}
		rep.GenerationAfter = st.GenerationAfter
		rep.RunsInserted += st.RunsInserted
		rep.RunsUpdated += st.RunsUpdated
		rep.RunsSkipped += st.RunsSkipped
		rep.FactsInserted += st.FactsInserted
		rep.FactsUpdated += st.FactsUpdated
		rep.FactsSkipped += st.FactsSkipped
		rep.RequestsMerged += st.RequestsMerged
	}

	quotaDir := filepath.Join(p.StateDir, "quota")
	existingQuota, err := readQuotaObservations(quotaDir)
	if err != nil {
		return runtimeError("merge", err)
	}
	seen := make(map[quotaObsKey]bool, len(existingQuota))
	for _, o := range existingQuota {
		seen[obsKey(o)] = true
	}
	var toWrite []quota.Observation
	for _, o := range incomingQuota {
		k := obsKey(o)
		if seen[k] {
			rep.QuotaSkipped++
			continue
		}
		seen[k] = true
		toWrite = append(toWrite, o)
		rep.QuotaInserted++
	}
	if !dryRun && len(toWrite) > 0 {
		if err := appendQuotaObservations(quotaDir, toWrite); err != nil {
			return runtimeError("merge", err)
		}
	}

	if format == "json" {
		err = json.NewEncoder(stdout).Encode(rep)
	} else {
		prefix := ""
		if rep.DryRun {
			prefix = "dry-run: "
		}
		_, err = fmt.Fprintf(stdout, "%smerged %d file(s)  generation %d -> %d  runs +%d/~%d/=%d  facts +%d/~%d/=%d  requests %d  quota +%d/=%d\n",
			prefix, rep.Files, rep.GenerationBefore, rep.GenerationAfter,
			rep.RunsInserted, rep.RunsUpdated, rep.RunsSkipped,
			rep.FactsInserted, rep.FactsUpdated, rep.FactsSkipped,
			rep.RequestsMerged, rep.QuotaInserted, rep.QuotaSkipped)
	}
	if err != nil {
		return runtimeError("merge", err)
	}
	return nil
}

func appendQuotaObservations(quotaDir string, obs []quota.Observation) error {
	if err := os.MkdirAll(quotaDir, 0o700); err != nil {
		return err
	}
	byDay := map[string][]quota.Observation{}
	var days []string
	for _, o := range obs {
		day := o.ObservedAt.UTC().Format("2006-01-02")
		if _, ok := byDay[day]; !ok {
			days = append(days, day)
		}
		byDay[day] = append(byDay[day], o)
	}
	sort.Strings(days)
	for _, day := range days {
		dayObs := byDay[day]
		sort.Slice(dayObs, func(i, j int) bool {
			if dayObs[i].ObservedAt.Equal(dayObs[j].ObservedAt) {
				return dayObs[i].ID < dayObs[j].ID
			}
			return dayObs[i].ObservedAt.Before(dayObs[j].ObservedAt)
		})
		path := filepath.Join(quotaDir, "observations-"+day+".jsonl")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		for _, o := range dayObs {
			b, err := json.Marshal(o)
			if err != nil {
				f.Close()
				return err
			}
			if _, err := f.Write(append(b, '\n')); err != nil {
				f.Close()
				return err
			}
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}

type ledgerObservedReader interface {
	ObservedBuckets(ctx context.Context) ([]reconcile.ObservedBucket, error)
}

type ledgerReconciler interface {
	ledgerObservedReader
	RecordReconciliationFindings(ctx context.Context, findings []reconcile.Finding) error
}

type billedFilePayload struct {
	Billed   []reconcile.BilledBucket   `json:"billed"`
	Statuses []reconcile.ProviderStatus `json:"statuses"`
}

func readBilledFile(path string) ([]reconcile.BilledBucket, []reconcile.ProviderStatus, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil, errors.New("billed file is empty")
	}
	if trimmed[0] == '[' {
		var buckets []reconcile.BilledBucket
		if err := json.Unmarshal(trimmed, &buckets); err != nil {
			return nil, nil, err
		}
		return buckets, nil, nil
	}
	var payload billedFilePayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, nil, err
	}
	return payload.Billed, payload.Statuses, nil
}

type ledgerWireReconciler interface {
	WireObservedBuckets(ctx context.Context) ([]reconcile.ObservedBucket, error)
}

func ledgerReconcile(ctx context.Context, env ledgerEnv, p config.Profile, billedFile, bedrockCE, bedrockCW string, threeStream bool, providerFilter, sinceRaw, untilRaw string, threshold float64, format string, stdout io.Writer) error {
	if strings.TrimSpace(bedrockCE) != "" || strings.TrimSpace(bedrockCW) != "" {
		threeStream = true
	}
	var (
		wireRec ledgerWireReconciler
		obsRec  ledgerObservedReader
		rec     ledgerReconciler
		release func()
		err     error
	)
	if threeStream && env.openReader != nil {
		r, closeFn, rerr := env.openReader(ctx, p)
		if rerr != nil {
			return runtimeError("reconcile", rerr)
		}
		defer func() { _ = closeFn() }()
		var ok bool
		obsRec, ok = r.(ledgerObservedReader)
		if !ok {
			return runtimeError("reconcile", errors.New("ledger reader does not support reconcile"))
		}
		wireRec, _ = r.(ledgerWireReconciler)
	} else {
		release, err = env.hold(p.StateDir)
		if err != nil {
			if errors.Is(err, config.ErrWriterBusy) {
				return exitError{exitBusy, ledgerBusyMessage}
			}
			return runtimeError("reconcile", err)
		}
		defer release()

		s, serr := env.openStore(ctx, p)
		if serr != nil {
			return runtimeError("reconcile", serr)
		}
		defer s.Close()
		var ok bool
		rec, ok = s.(ledgerReconciler)
		if !ok {
			return runtimeError("reconcile", errors.New("ledger store does not support reconcile"))
		}
		obsRec = rec
		wireRec, _ = s.(ledgerWireReconciler)
	}

	observed, err := obsRec.ObservedBuckets(ctx)
	if err != nil {
		return runtimeError("reconcile", err)
	}

	var billed []reconcile.BilledBucket
	var statuses []reconcile.ProviderStatus
	if strings.TrimSpace(billedFile) != "" {
		billed, statuses, err = readBilledFile(billedFile)
		if err != nil {
			return runtimeError("reconcile", err)
		}
	} else if env.fetchProviders != nil {
		pr := env.fetchProviders(ctx, env.now())
		if pr.OpenRouter.Status != "available" {
			statuses = append(statuses, reconcile.ProviderStatus{
				Provider: "openrouter",
				Status:   reconcile.ProviderUnreachable,
				Detail:   pr.OpenRouter.Status,
			})
		} else {
			completeDays := make(map[string]bool, len(pr.OpenRouter.Days))
			for _, d := range pr.OpenRouter.Days {
				if d.Status == "complete" {
					completeDays[d.Date] = true
				}
			}
			for _, g := range pr.Generations {
				if !completeDays[g.Date] {
					continue
				}
				tok := g.Prompt + g.Completion
				var costPtr *float64
				if v, perr := parseFloat64(g.BilledUSD); perr == nil {
					costPtr = &v
				}
				billed = append(billed, reconcile.BilledBucket{
					Provider: "openrouter",
					Day:      g.Date,
					Model:    g.Model,
					Tokens:   &tok,
					CostUSD:  costPtr,
				})
			}
		}
	}

	explicitStatus := make(map[string]bool, len(statuses))
	for _, st := range statuses {
		explicitStatus[strings.ToLower(strings.TrimSpace(st.Provider))] = true
	}
	billedProviders := make(map[string]bool, len(billed))
	for _, b := range billed {
		billedProviders[strings.ToLower(strings.TrimSpace(b.Provider))] = true
	}
	observedProviders := make(map[string]bool, len(observed))
	for _, o := range observed {
		observedProviders[strings.ToLower(strings.TrimSpace(o.Provider))] = true
	}
	for _, noAPIProv := range []string{"kilo", "zai", "cerebras"} {
		if observedProviders[noAPIProv] && !explicitStatus[noAPIProv] && !billedProviders[noAPIProv] {
			statuses = append(statuses, reconcile.ProviderStatus{
				Provider: noAPIProv,
				Status:   reconcile.ProviderNoAPI,
				Detail:   "provider exposes no usage API",
			})
		}
	}

	sinceDay := ""
	untilDay := ""
	if strings.TrimSpace(sinceRaw) != "" {
		t, perr := parseMatrixBound(sinceRaw, false)
		if perr != nil {
			return usageError(fmt.Sprintf("reconcile: invalid --since: %v", perr))
		}
		sinceDay = t.UTC().Format("2006-01-02")
	}
	if strings.TrimSpace(untilRaw) != "" {
		t, perr := parseMatrixBound(untilRaw, true)
		if perr != nil {
			return usageError(fmt.Sprintf("reconcile: invalid --until: %v", perr))
		}
		// untilDay is an exclusive YYYY-MM-DD upper bound for both
		// FetchBedrockCostExplorer and filter*Buckets, so YYYY-MM-DD --until
		// is inclusive of that day (matching --matrix and --bedrock-cw).
		untilDay = t.UTC().AddDate(0, 0, 1).Format("2006-01-02")
	}

	if strings.TrimSpace(bedrockCE) != "" {
		threeStream = true
		var ceBuckets []reconcile.BilledBucket
		if strings.EqualFold(strings.TrimSpace(bedrockCE), "live") {
			nowUTC := env.now().UTC()
			start := sinceDay
			if start == "" {
				start = nowUTC.AddDate(0, 0, -30).Format("2006-01-02")
			}
			end := untilDay
			if end == "" {
				end = nowUTC.AddDate(0, 0, 1).Format("2006-01-02")
			}
			ceBuckets, err = reconcile.FetchBedrockCostExplorer(ctx, start, end)
			if err != nil {
				return runtimeError("reconcile", err)
			}
		} else {
			raw, rerr := os.ReadFile(bedrockCE)
			if rerr != nil {
				return runtimeError("reconcile", rerr)
			}
			ceBuckets, err = reconcile.ParseBedrockCostExplorerJSON(raw)
			if err != nil {
				return runtimeError("reconcile", err)
			}
		}
		billed = append(billed, ceBuckets...)
	}

	if strings.TrimSpace(bedrockCW) != "" {
		threeStream = true
		var cwBuckets []reconcile.BilledBucket
		if strings.EqualFold(strings.TrimSpace(bedrockCW), "live") {
			nowUTC := env.now().UTC()
			startT := nowUTC.Add(-24 * time.Hour)
			if strings.TrimSpace(sinceRaw) != "" {
				if parsed, perr := parseMatrixBound(sinceRaw, false); perr == nil {
					startT = parsed.UTC()
				}
			}
			endT := nowUTC
			if strings.TrimSpace(untilRaw) != "" {
				if parsed, perr := parseMatrixBound(untilRaw, true); perr == nil {
					endT = parsed.UTC()
				}
			}
			cwBuckets, err = reconcile.FetchBedrockCloudWatch(ctx, startT, endT)
			if err != nil {
				return runtimeError("reconcile", err)
			}
		} else {
			raw, rerr := os.ReadFile(bedrockCW)
			if rerr != nil {
				return runtimeError("reconcile", rerr)
			}
			cwBuckets, err = reconcile.ParseBedrockCloudWatchMetricDataJSON(raw)
			if err != nil {
				return runtimeError("reconcile", err)
			}
		}
		billed = append(billed, cwBuckets...)
	}

	provFilter := strings.ToLower(strings.TrimSpace(providerFilter))
	if provFilter == "all" {
		provFilter = ""
	}
	observed = filterObservedBuckets(observed, provFilter, sinceDay, untilDay)
	billed = filterBilledBuckets(billed, provFilter, sinceDay, untilDay)
	statuses = filterProviderStatuses(statuses, provFilter)

	if threeStream {
		var wireBuckets []reconcile.ObservedBucket
		if wireRec != nil {
			wireBuckets, err = wireRec.WireObservedBuckets(ctx)
			if err != nil {
				return runtimeError("reconcile", err)
			}
		}
		wireBuckets = filterObservedBuckets(wireBuckets, provFilter, sinceDay, untilDay)
		tsRes := reconcile.ReconcileThreeStreams(observed, wireBuckets, billed, reconcile.Options{Threshold: threshold})
		if format == "json" {
			if err := json.NewEncoder(stdout).Encode(tsRes); err != nil {
				return runtimeError("reconcile", err)
			}
			return nil
		}
		if err := renderThreeStreamReconcile(stdout, tsRes); err != nil {
			return runtimeError("reconcile", err)
		}
		return nil
	}

	res := reconcile.Reconcile(observed, billed, statuses, reconcile.Options{Threshold: threshold})
	if err := rec.RecordReconciliationFindings(ctx, res.Findings); err != nil {
		return runtimeError("reconcile", err)
	}

	if format == "json" {
		if err := json.NewEncoder(stdout).Encode(res); err != nil {
			return runtimeError("reconcile", err)
		}
		return nil
	}
	if err := renderReconcile(stdout, res); err != nil {
		return runtimeError("reconcile", err)
	}
	return nil
}

func parseFloat64(s string) (float64, error) {
	var v float64
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%f", &v)
	return v, err
}

func filterObservedBuckets(in []reconcile.ObservedBucket, provider, sinceDay, untilDay string) []reconcile.ObservedBucket {
	if provider == "" && sinceDay == "" && untilDay == "" {
		return in
	}
	out := make([]reconcile.ObservedBucket, 0, len(in))
	for _, b := range in {
		if provider != "" && strings.ToLower(strings.TrimSpace(b.Provider)) != provider {
			continue
		}
		if sinceDay != "" && b.Day < sinceDay {
			continue
		}
		if untilDay != "" && b.Day >= untilDay {
			continue
		}
		out = append(out, b)
	}
	return out
}

func filterBilledBuckets(in []reconcile.BilledBucket, provider, sinceDay, untilDay string) []reconcile.BilledBucket {
	if provider == "" && sinceDay == "" && untilDay == "" {
		return in
	}
	out := make([]reconcile.BilledBucket, 0, len(in))
	for _, b := range in {
		if provider != "" && strings.ToLower(strings.TrimSpace(b.Provider)) != provider {
			continue
		}
		if sinceDay != "" && b.Day < sinceDay {
			continue
		}
		if untilDay != "" && b.Day >= untilDay {
			continue
		}
		out = append(out, b)
	}
	return out
}

func filterProviderStatuses(in []reconcile.ProviderStatus, provider string) []reconcile.ProviderStatus {
	if provider == "" {
		return in
	}
	out := make([]reconcile.ProviderStatus, 0, len(in))
	for _, st := range in {
		if strings.ToLower(strings.TrimSpace(st.Provider)) != provider {
			continue
		}
		out = append(out, st)
	}
	return out
}

func renderThreeStreamReconcile(w io.Writer, res reconcile.ThreeStreamResult) error {
	if _, err := fmt.Fprintf(w, "three-stream reconcile: %d buckets (threshold %.4g)\n",
		res.Summary.TotalBuckets, res.Threshold); err != nil {
		return err
	}
	fmtOptUSD := func(v *float64) string {
		if v == nil {
			return "-"
		}
		return fmt.Sprintf("$%.4f", *v)
	}
	fmtOptTok := func(v *int64) string {
		if v == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *v)
	}
	for _, b := range res.Buckets {
		if _, err := fmt.Fprintf(w, "  %s %s %s  class=%s  session=%s(%s)  wire=%s(%s)  billed=%s(%s)\n",
			b.Provider, b.Day, b.Model, b.Class,
			fmtOptUSD(b.SessionCostUSD), fmtOptTok(b.SessionTokens),
			fmtOptUSD(b.WireCostUSD), fmtOptTok(b.WireTokens),
			fmtOptUSD(b.BilledCostUSD), fmtOptTok(b.BilledTokens)); err != nil {
			return err
		}
	}
	return nil
}

func renderReconcile(w io.Writer, res reconcile.Result) error {
	if _, err := fmt.Fprintf(w, "reconcile: checked %d matched %d findings %d (threshold %.4g)\n",
		res.BucketsChecked, res.BucketsMatched, len(res.Findings), res.Threshold); err != nil {
		return err
	}
	for _, f := range res.Findings {
		tokDrift := "unavailable"
		if f.TokenDrift != nil {
			tokDrift = fmt.Sprint(*f.TokenDrift)
		}
		costDrift := "unavailable"
		if f.CostDriftUSD != nil {
			costDrift = fmt.Sprintf("%.6f", *f.CostDriftUSD)
		}
		ratio := "unavailable"
		if f.DriftRatio != nil {
			ratio = fmt.Sprintf("%.4f", *f.DriftRatio)
		}
		if _, err := fmt.Fprintf(w, "  %s day=%s model=%s reason=%s token_drift=%s cost_drift_usd=%s drift_ratio=%s detail=%q\n",
			f.Provider, f.Day, f.Model, f.ReasonClass, tokDrift, costDrift, ratio, f.Detail); err != nil {
			return err
		}
	}
	return nil
}
