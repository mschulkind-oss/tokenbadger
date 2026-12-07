package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/collect"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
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
	quota func(p config.Profile, now time.Time) quota.Snapshot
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
		return usageError("ledger requires status, sync, verify, coordinators, session, series, coverage or capabilities")
	}
	command, rest := args[0], args[1:]
	switch command {
	case "status", "sync", "verify", "coordinators", "session", "series", "coverage", "capabilities":
	default:
		return usageError("unknown ledger command")
	}
	var (
		cf                                              commonFlags
		from, to, workspace                             string
		harness, sinceModel, repriceAs                  string
		model, role, channel, columns                   string
		bucket, timezone, groupBy, layout               string
		defaultTimeout                                  = 10 * time.Second
		wantFrom, wantWorkspace, wantSession, wantSerie bool
	)
	switch command {
	case "sync":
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
	wantArgs := 0
	if wantSession {
		wantArgs = 1
	}
	if len(positional) != wantArgs {
		if wantSession {
			return usageError("session requires exactly one session id")
		}
		return usageError("unexpected arguments")
	}
	if cf.format != "table" && cf.format != "json" {
		return usageError("format must be table or json")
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
	if command == "series" && timezone == "" && p.Timezone != "" && p.Timezone != "Local" {
		values.Set("timezone", p.Timezone)
	}
	loc, err := config.Zone(p.Timezone)
	if err != nil {
		return runtimeError(command, err)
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
	return exitError{exitFailure, fmt.Sprintf("ledger %s: %s", command, err)}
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
