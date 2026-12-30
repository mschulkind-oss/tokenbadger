package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/mschulkind-oss/tokenbadger/internal/diagnostics"
	"github.com/mschulkind-oss/tokenbadger/internal/procstat"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/mschulkind-oss/tokenbadger/internal/server"
	"github.com/mschulkind-oss/tokenbadger/web"
	"path/filepath"
)

const minDiscoveryResumeInterval = 10 * time.Second

func discoveryResumeInterval(rescan time.Duration) time.Duration {
	if rescan < minDiscoveryResumeInterval {
		return minDiscoveryResumeInterval
	}
	return rescan
}

type repeated []string

func (r *repeated) String() string { return strings.Join(*r, ",") }
func (r *repeated) Set(value string) error {
	if value == "" {
		return errors.New("empty value")
	}
	*r = append(*r, value)
	return nil
}

type options struct {
	workspaces, roots, hosts                       repeated
	listen, assets, profile                        string
	demo, allowNonLoopback, quotaDisabled, verbose bool
	stale, terminal, rescan, discovery             time.Duration
}

func parseOptions(args []string, output io.Writer) (options, error) {
	var o options
	flags := flag.NewFlagSet("tokenbadger activity", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.Var(&o.workspaces, "workspace", "Optional additive workspace root (repeatable; configured collections are discovered automatically)")
	flags.Var(&o.roots, "source-root", "Register an exact source directory (repeatable; displayed as its own workspace)")
	flags.Var(&o.hosts, "allowed-host", "Additional exact HOST:PORT for an explicitly configured jail bind (repeatable)")
	flags.StringVar(&o.listen, "listen", "127.0.0.1:8310", "Listen address; non-loopback requires --allow-non-loopback")
	flags.StringVar(&o.assets, "assets", "", "Development asset directory override; default embeds web/dist, unbuilt checkout explains Vite fallback")
	flags.StringVar(&o.profile, "profile", "", "Durable profile name or path")
	flags.BoolVar(&o.quotaDisabled, "quota-disabled", false, "Read retained quota only; no credentials or provider requests")
	flags.BoolVar(&o.demo, "demo", false, "Serve only conspicuously synthetic in-memory observations; no source reads")
	flags.BoolVar(&o.allowNonLoopback, "allow-non-loopback", false, "UNSAFE outside an isolated jail: explicitly permit non-loopback bind")
	flags.BoolVar(&o.verbose, "verbose", false, "Enable verbose metadata-only operational logging (also configurable via profile.json verbose:true)")
	flags.DurationVar(&o.stale, "stale-after", 15*time.Second, "Observation staleness threshold (not agent death)")
	flags.DurationVar(&o.terminal, "terminal-retention", 5*time.Minute, "Retain terminal observations for this view window; preserve active descendants")
	flags.DurationVar(&o.rescan, "rescan-interval", 2*time.Second, "Bounded periodic rescan, in addition to fsnotify")
	flags.DurationVar(&o.discovery, "discovery-interval", 10*time.Minute, "Workspace discovery pass interval (5s to 1h); a partial traversal continues at max(--rescan-interval, 10s)")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if flags.NArg() != 0 {
		return o, errors.New("unexpected positional arguments")
	}
	if o.stale < time.Second || o.stale > 24*time.Hour || o.terminal < 0 || o.terminal > 24*time.Hour || o.rescan < 100*time.Millisecond || o.rescan > time.Minute || o.discovery < 5*time.Second || o.discovery > time.Hour {
		return o, errors.New("duration outside supported bounds")
	}
	host, port, err := net.SplitHostPort(o.listen)
	if err != nil {
		return o, errors.New("listen must be IP:PORT")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return o, errors.New("listen must use a literal IP address")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 0 || p > 65535 {
		return o, errors.New("invalid listen port")
	}
	if !ip.IsLoopback() && !o.allowNonLoopback {
		return o, errors.New("non-loopback bind requires explicit --allow-non-loopback")
	}
	for _, authority := range o.hosts {
		h, p, e := net.SplitHostPort(authority)
		n, pe := strconv.Atoi(p)
		if e != nil || pe != nil || n < 1 || n > 65535 || h == "" || strings.ContainsAny(h, "/\\@* \r\n") {
			return o, errors.New("allowed-host must be an exact HOST:PORT")
		}
	}
	return o, nil
}

func run(ctx context.Context, args []string) error {
	return runWithStderr(ctx, args, os.Stderr)
}

func runWithStderr(ctx context.Context, args []string, stderr io.Writer) (resultErr error) {
	if stderr == nil {
		stderr = os.Stderr
	}
	if len(args) > 0 {
		switch args[0] {
		case "version", "--version", "-version":
			_, err := fmt.Fprintln(os.Stdout, "tokenbadger "+buildinfo.Read().String())
			return err
		case "deploy":
			return deployCommand(ctx, args[1:], os.Stdout)
		case "ledger":
			return ledgerCommand(ctx, args[1:], os.Stdout, os.Stderr)
		case "quota":
			return quotaCommand(ctx, args[1:], os.Stdout, os.Stderr)
		case "spend":
			return spendCommand(ctx, args[1:], os.Stdout, os.Stderr)
		case "report", "inventory":
			return applicationCommand(ctx, args, os.Stdout)
		case "serve":
			fmt.Fprintln(stderr, "warning: 'tokenbadger activity serve' is deprecated and will be removed in a future release; use 'tokenbadger web' instead")
			args = args[1:]
		}
	}
	o, err := parseOptions(args, os.Stderr)
	if err != nil {
		return err
	}
	profile, err := config.Load(o.profile)
	if err != nil {
		return err
	}
	verbose := o.verbose || profile.Verbose
	if verbose {
		log.Printf("verbose: startup stateDir=%s timezone=%s collections=%d workspaces=%d quotaEnabled=%t", profile.StateDir, profile.Timezone, len(profile.CollectionPaths), len(profile.Workspaces), !o.quotaDisabled)
	}
	var diagnosticLog *diagnostics.Logger
	if !o.demo {
		preflight := profile
		preflight.Workspaces = append(append([]string(nil), profile.Workspaces...), o.workspaces...)
		preflight.SourceRoots = append(append([]string(nil), profile.SourceRoots...), o.roots...)
		if env := os.Getenv("TOKENBADGER_ACTIVITY_ROOT"); env != "" {
			preflight.SourceRoots = append(preflight.SourceRoots, env)
		}
		if err := preflight.ValidateDiscoveryState(); err != nil {
			return err
		}
		diagnosticLog, err = diagnostics.Open(profile.StateDir, diagnostics.Limits{})
		if err != nil {
			log.Print("durable diagnostic logging unavailable: ", diagnostics.ErrorEvent("", err).ErrorClass)
		}
		_ = diagnosticLog.Emit(diagnostics.Event{Event: "serve.started", Path: profile.StateDir, Timezone: profile.Timezone})
		defer func() {
			_ = diagnosticLog.Emit(diagnostics.ErrorEvent("serve.stopped", resultErr))
			_ = diagnosticLog.Close()
		}()
	}
	holdErr := errors.New("demo mode opens no ledger")
	if !o.demo {
		// Released last: every in-process writer that borrows the hold stops first.
		var release func()
		if release, holdErr = config.HoldWriter(profile.StateDir); holdErr == nil {
			defer release()
		}
	}
	var assets fs.FS = web.Assets()
	if o.assets != "" {
		root, e := os.OpenRoot(o.assets)
		if e != nil {
			return errors.New("development asset directory unavailable")
		}
		defer root.Close()
		assets = root.FS()
	}
	var c *collector.Collector
	var discovery *discoveryCoordinator
	initial := activity.Empty(time.Now())
	if o.demo {
		initial = activity.Demo(time.Now())
	} else {
		discovery = &discoveryCoordinator{path: o.profile, profile: profile, workspaces: o.workspaces, sources: o.roots, onTrace: diagnosticLog.TraceCounters}
		if env := os.Getenv("TOKENBADGER_ACTIVITY_ROOT"); env != "" {
			discovery.sources = append(discovery.sources, env)
		}
		if e := discovery.refresh(ctx); e != nil {
			if !errors.Is(e, config.ErrWriterBusy) {
				return e
			}
			if e = discovery.retain(); e != nil {
				return e
			}
		}
		retained := discovery.Inventory()
		roots := retained.Roots
		paths := make([]string, 0, len(roots))
		for _, root := range roots {
			paths = append(paths, root.Path)
		}
		_ = diagnosticLog.Emit(diagnostics.Event{Event: "inventory.retained", SourceRoots: paths, Collections: retained.Collections, NativeRoots: retained.NativeRoots})
		c = collector.New(roots, collector.Options{StaleAfter: o.stale, TerminalRetention: o.terminal, RescanInterval: o.rescan})
		initial = discoveryProjection(c.Scan(time.Now()), discovery.Inventory())
	}
	var ledgerReader wire.Reader
	ledgerZone := ""
	if !o.demo {
		reader, phase, stopLedger := startLedger(ctx, profile.StateDir, holdErr, discovery.Inventory)
		defer stopLedger()
		_ = diagnosticLog.Emit(diagnostics.Event{Event: "ledger-open", Phase: phase})
		if verbose {
			log.Printf("verbose: ledger opened phase=%s roots=%d", phase, len(discovery.Inventory().Roots))
		}
		ledgerReader = reader
		if profile.Timezone != "Local" {
			ledgerZone = profile.Timezone
		}
	}
	listener, err := net.Listen("tcp", o.listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer listener.Close()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	if !net.ParseIP(host).IsLoopback() {
		log.Print("WARNING: non-loopback jail-only bind enabled; this read-only service exposes private observations without authentication")
	}
	hosts, origins := server.LocalAuthorities(port, o.hosts)
	if ip := net.ParseIP(host); !ip.IsUnspecified() {
		hosts = append(hosts, net.JoinHostPort(host, port))
		origins = append(origins, "http://"+net.JoinHostPort(host, port))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if discovery != nil {
		done := make(chan struct{})
		go func() { defer close(done); discovery.run(ctx, c, o.discovery, discoveryResumeInterval(o.rescan)) }()
		defer func() { cancel(); <-done }()
	}
	usageZone, err := config.Zone(profile.Timezone)
	if err != nil {
		return err
	}
	var usageJSON func() []byte
	if o.demo {
		usageJSON = demoUsageJSON(time.Now())
	} else {
		usageJSON = ledgerUsageJSON(ledgerReader.(usageLedger), usageZone, time.Now)
	}
	quotaSnapshot := func() []byte {
		s, _ := quota.ReadRetained(filepath.Join(profile.StateDir, "quota"), time.Now())
		b, _ := json.Marshal(s)
		return b
	}
	quotaHistory := func() []byte {
		_, h := quota.ReadRetained(filepath.Join(profile.StateDir, "quota"), time.Now())
		b, _ := json.Marshal(h)
		return b
	}
	if !o.quotaDisabled || o.demo {
		quotaOptions := quota.Options{StateDir: filepath.Join(profile.StateDir, "quota"), WorkspaceRoots: profile.Workspaces, Demo: o.demo, Labels: profile.QuotaLabels}
		if discovery != nil {
			quotaOptions.Inventory = discovery.workspacePaths
		}
		q := quota.Start(ctx, quotaOptions)
		defer q.Close()
		quotaSnapshot, quotaHistory = q.JSON, q.HistoryJSON
	}
	hub := server.NewHub(initial)
	recorder := procstat.NewRecorder(procstat.SystemReader{}, os.Getpid(), time.Now().UTC(), 30*time.Second)
	recorder.Sample(time.Now().UTC())
	processJSON := func() []byte {
		b, _ := json.Marshal(recorder.Snapshot(time.Now().UTC()))
		return b
	}
	defaultProfile := sanitizeDefaultProfile(o.profile)
	handler := server.Handler(hub, server.Config{
		Hosts:           hosts,
		Origins:         origins,
		Assets:          assets,
		UsageSnapshot:   usageJSON,
		ProcessSnapshot: processJSON,
		QuotaSnapshot:   quotaSnapshot,
		QuotaHistory:    quotaHistory,
		Ledger:          ledgerReader,
		LedgerZone:      ledgerZone,
		Mode:            initial.Mode,
		DefaultProfile:  defaultProfile,
	})
	if verbose {
		handler = verboseHTTPMiddleware(handler, log.Printf)
	}
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	updates := make(chan error, 1)
	go func() {
		if c != nil {
			updates <- c.Run(ctx, func(s activity.Snapshot) { hub.Publish(discoveryProjection(s, discovery.Inventory())) })
			return
		}
		ticker := time.NewTicker(o.rescan)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				updates <- nil
				return
			case now := <-ticker.C:
				hub.Publish(activity.Demo(now))
			}
		}
	}()
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	log.Printf("tokenbadger activity %s listening on %s (mode %s)", buildinfo.Read(), listener.Addr(), initial.Mode)
	_ = diagnosticLog.Emit(diagnostics.Event{Event: "serve.listening", Path: listener.Addr().String()})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				var quotaState struct {
					Status string `json:"status"`
				}
				_ = json.Unmarshal(quotaSnapshot(), &quotaState)
				event := diagnostics.Event{Event: "serve.heartbeat", QuotaStatus: quotaState.Status, Process: heartbeatProcess(recorder, time.Now().UTC())}
				if discovery != nil {
					event.Counters = map[string]int64{"discoveryUnchangedPasses": discovery.unchangedPasses()}
				}
				var progressSrc usageLedger
				if !o.demo && ledgerReader != nil {
					progressSrc = ledgerReader.(usageLedger)
				}
				event.Progress = heartbeatProgress(ctx, progressSrc)
				_ = diagnosticLog.Emit(event)
				if verbose {
					var phase string
					var filesDone, filesPending int64
					if event.Progress != nil {
						phase = event.Progress.Phase
						filesDone = event.Progress.FilesCompleted
						filesPending = event.Progress.FilesPending
					}
					var rssMB float64
					if event.Process != nil && event.Process.RSSBytes != nil {
						rssMB = float64(*event.Process.RSSBytes) / (1024 * 1024)
					}
					log.Printf("verbose: heartbeat ledger_phase=%s files_done=%d files_pending=%d quota=%s rss_mb=%.1f", phase, filesDone, filesPending, quotaState.Status, rssMB)
				}
			}
		}
	}()
	defer func() { cancel(); <-heartbeatDone }()
	var result error
	updatesDone := false
	select {
	case <-ctx.Done():
	case err := <-updates:
		updatesDone = true
		result = err
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	}
	cancel()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelShutdown()
	// Close terminates long-lived SSE streams too; no mutations are sent to producers.
	_ = httpServer.Shutdown(shutdown)
	_ = httpServer.Close()
	if !updatesDone {
		<-updates
	}
	return result
}

func sanitizeDefaultProfile(spec string) string {
	if spec == "" {
		return "default"
	}
	if rp, err := config.ResolveProfile(spec); err == nil && rp.Name != "" {
		return rp.Name
	}
	return "default"
}

// processExit reports err and returns the process exit status.
func processExit(err error, stderr io.Writer) int {
	var ee exitError
	switch {
	case err == nil || errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, &ee):
		if ee.Msg != "" {
			fmt.Fprintln(stderr, ee.Msg)
		}
		if ee.Code <= 0 {
			return 1
		}
		return ee.Code
	}
	log.Print(err)
	return 1
}

// Run executes the activity server/CLI subcommands under the tokenbadger binary.
func Run(args []string, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return processExit(runWithStderr(ctx, args, stderr), stderr)
}

// RunSpend executes `tokenbadger spend ...`.
func RunSpend(args []string, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return processExit(spendCommand(ctx, args, stdout, stderr), stderr)
}

// RunLedger executes `tokenbadger ledger ...`.
func RunLedger(args []string, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return processExit(ledgerCommand(ctx, args, stdout, stderr), stderr)
}

func heartbeatProcess(r *procstat.Recorder, now time.Time) *diagnostics.Process {
	cur := r.Sample(now)
	snap := r.Snapshot(now)
	p := &diagnostics.Process{CPUUserSeconds: cur.CPUUserSeconds, CPUSystemSeconds: cur.CPUSystemSeconds, RSSBytes: cur.RSSBytes, Goroutines: cur.Goroutines, OpenFDs: cur.OpenFDs}
	if n := len(snap.Samples); n > 0 {
		last := snap.Samples[n-1]
		p.CPUPercent, p.ReadBytes, p.WriteBytes = last.CPUPercent, last.ReadBytes, last.WriteBytes
	}
	return p
}

type statusResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusResponseWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func verboseHTTPMiddleware(next http.Handler, logf func(string, ...any)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if strings.HasPrefix(r.URL.Path, "/api/") || sw.status >= 400 {
			logf("verbose: http %s %s status=%d dur=%s", r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Millisecond))
		}
	})
}
