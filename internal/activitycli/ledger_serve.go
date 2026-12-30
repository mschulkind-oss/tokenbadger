package activitycli

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/collect"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	"github.com/mschulkind-oss/tokenbadger/internal/resstat"
)

const (
	ledgerRetryEvery       = 5 * time.Second
	wireIngestInterval     = 30 * time.Second
	resourceSampleInterval = 30 * time.Second
	resourcePruneEvery     = 120 // ticks (~1 hour at 30 s cadence)
	reasonElsewhere        = "collector-elsewhere"
	codeCatalogFailed      = "catalog-load-failed"
	codeLedgerUnopened     = "ledger-unavailable"
	ledgerPhaseReady       = "ready"
)

// ledgerHandle is an open read-only ledger; *ledger.Reader implements it.
type ledgerHandle interface {
	wire.Reader
	SetCollector(f func() wire.Collector)
	Close() error
}

// lazyReader is serve's wire.Reader: it opens the ledger read-only on first use.
type lazyReader struct {
	open func(ctx context.Context) (ledgerHandle, error) // nil: never opens; code is fixed
	now  func() time.Time
	live func() wire.Collector

	mu    sync.Mutex
	r     ledgerHandle
	code  string
	tried time.Time
}

func elsewhere() wire.Collector {
	reason := reasonElsewhere
	return wire.Collector{Reason: &reason}
}

// failedReader answers every request 503 with code.
func failedReader(code string) *lazyReader { return &lazyReader{code: code} }

// ledgerOpenCode maps an open failure to its 503 code; never the error text.
func ledgerOpenCode(err error) string {
	for _, known := range []error{ledger.ErrUnsafe, ledger.ErrSchemaNewer, ledger.ErrForeign, ledger.ErrMigration, ledger.ErrMissing} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return codeLedgerUnopened
}

func (l *lazyReader) get(ctx context.Context) (wire.Reader, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.r != nil {
		return l.r, nil
	}
	now := time.Now
	if l.now != nil {
		now = l.now
	}
	retryable := l.code == ledger.ErrMissing.Error() || l.code == codeLedgerUnopened
	retry := l.open != nil && (l.tried.IsZero() || (retryable && now().Sub(l.tried) >= ledgerRetryEvery))
	if retry {
		l.tried = now()
		r, err := l.open(ctx)
		if err == nil {
			r.SetCollector(l.live)
			l.r, l.code = r, ""
			return r, nil
		}
		l.code = ledgerOpenCode(err)
	}
	code := l.code
	if code == "" {
		code = codeLedgerUnopened
	}
	return nil, &wire.Error{Status: 503, Code: code}
}

// Close closes the reader if it was opened.
func (l *lazyReader) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.r != nil {
		_ = l.r.Close()
		l.r = nil
	}
}

func (l *lazyReader) Status(ctx context.Context) (wire.Status, error) {
	r, err := l.get(ctx)
	if err != nil {
		return wire.Status{}, err
	}
	return r.Status(ctx)
}

func (l *lazyReader) Coordinators(ctx context.Context, q wire.CoordinatorsQuery) (wire.Coordinators, error) {
	r, err := l.get(ctx)
	if err != nil {
		return wire.Coordinators{}, err
	}
	return r.Coordinators(ctx, q)
}

func (l *lazyReader) Session(ctx context.Context, q wire.SessionQuery) (wire.Session, error) {
	r, err := l.get(ctx)
	if err != nil {
		return wire.Session{}, err
	}
	return r.Session(ctx, q)
}

func (l *lazyReader) Series(ctx context.Context, q wire.SeriesQuery) (wire.Series, error) {
	r, err := l.get(ctx)
	if err != nil {
		return wire.Series{}, err
	}
	return r.Series(ctx, q)
}

func (l *lazyReader) Coverage(ctx context.Context, q wire.CoverageQuery) (wire.CoverageAnswer, error) {
	r, err := l.get(ctx)
	if err != nil {
		return wire.CoverageAnswer{}, err
	}
	return r.Coverage(ctx, q)
}

// ledgerRoots lists the history roots and workspace labels of one inventory.
func ledgerRoots(snap collector.DiscoverySnapshot) ([]collect.Root, []string) {
	var workspaces []string
	seen := map[string]bool{}
	for _, r := range snap.Roots {
		if r.Kind == collector.WorkspaceRegistration && r.Workspace != "" && !seen[r.Workspace] {
			seen[r.Workspace] = true
			workspaces = append(workspaces, r.Workspace)
		}
	}
	return collect.HistoryRootsWithConfig(workspaces, snap.NativeRoots, config.LoadCollectorConfig()), workspaces
}

// startLedger opens the ledger and runs its collector when this process holds the writer lock.
// It returns the reader for serve, the ledger-open phase, and a stop that waits for the collector.
func startLedger(ctx context.Context, stateDir string, holdErr error, inventory func() collector.DiscoverySnapshot) (*lazyReader, string, func()) {
	cat, err := price.Load(nil)
	if err != nil {
		return failedReader(codeCatalogFailed), codeCatalogFailed, func() {}
	}
	openReader := func(ctx context.Context) (ledgerHandle, error) { return ledger.OpenReadOnly(ctx, stateDir, cat) }
	if holdErr != nil {
		if !errors.Is(holdErr, config.ErrWriterBusy) {
			return failedReader(codeLedgerUnopened), codeLedgerUnopened, func() {}
		}
		r := &lazyReader{open: openReader, live: elsewhere}
		return r, reasonElsewhere, r.Close
	}
	store, err := ledger.Open(ctx, stateDir, cat)
	if err != nil {
		code := ledgerOpenCode(err)
		return failedReader(code), code, func() {}
	}
	c := collect.New(collect.Options{
		Store:      store,
		Roots:      func() []collect.Root { roots, _ := ledgerRoots(inventory()); return roots },
		Workspaces: func() []string { _, ws := ledgerRoots(inventory()); return ws },
		Pace:       true,
	})
	r := &lazyReader{open: openReader, live: c.Live}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = c.Run(ctx) }()
	wirePath := filepath.Join(stateDir, wireUsageFileName)
	wireDone := make(chan struct{})
	go func() {
		defer close(wireDone)
		runWireIngestLoop(ctx, store, wirePath, wireIngestInterval)
	}()
	resSampler := resstat.NewSampler(resstat.Options{})
	resDone := make(chan struct{})
	go func() {
		defer close(resDone)
		runResourceSampleLoop(ctx, store, resSampler, resourceSampleInterval)
	}()
	return r, ledgerPhaseReady, func() {
		cancel()
		<-done
		<-wireDone
		<-resDone
		r.Close()
		_ = store.Close()
	}
}

type wireIngester interface {
	IngestWireJSONL(ctx context.Context, path string) (ledger.IngestResult, error)
	ReconcileWireEvents(ctx context.Context) (ledger.ReconcileWireResult, error)
}

func runWireIngestLoop(ctx context.Context, store wireIngester, wirePath string, interval time.Duration) {
	ingestWireOnce(ctx, store, wirePath)
	if interval <= 0 {
		interval = wireIngestInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ingestWireOnce(ctx, store, wirePath)
		}
	}
}

func ingestWireOnce(ctx context.Context, store wireIngester, wirePath string) {
	if ctx.Err() != nil {
		return
	}
	res, err := store.IngestWireJSONL(ctx, wirePath)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("wire-usage auto-ingest failed", "path", wirePath, "err", err)
		}
		return
	}
	if res.Missing {
		return
	}
	if _, err := store.ReconcileWireEvents(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("wire-usage reconcile failed", "path", wirePath, "err", err)
	}
}

type resourceSampleStore interface {
	InsertResourceSamples(ctx context.Context, samples []ledger.ResourceSample) (int, error)
	PruneResourceSamples(ctx context.Context, cutoffMS int64) (int64, error)
}

type resourceSampler interface {
	Sample(ctx context.Context) ([]resstat.Sample, error)
}

func runResourceSampleLoop(ctx context.Context, store resourceSampleStore, sampler resourceSampler, interval time.Duration) {
	if store == nil || sampler == nil {
		return
	}
	var prunedInitial bool
	var ticksSincePrune int
	sampleResourceOnce(ctx, store, sampler, &prunedInitial, &ticksSincePrune)
	if interval <= 0 {
		interval = resourceSampleInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sampleResourceOnce(ctx, store, sampler, &prunedInitial, &ticksSincePrune)
		}
	}
}

func sampleResourceOnce(ctx context.Context, store resourceSampleStore, sampler resourceSampler, prunedInitial *bool, ticksSincePrune *int) {
	if ctx.Err() != nil {
		return
	}
	samples, err := sampler.Sample(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Debug("resource sample failed", "err", err)
		}
		return
	}
	if len(samples) == 0 {
		return
	}
	rows := make([]ledger.ResourceSample, len(samples))
	for i, s := range samples {
		rows[i] = ledger.ResourceSample{
			AtMS:        s.AtMS,
			Scope:       s.Scope,
			ScopeID:     s.ScopeID,
			CPUPct:      s.CPUPct,
			MemRSSBytes: s.MemRSSBytes,
			GPUUtilPct:  s.GPUUtilPct,
			GPUMemBytes: s.GPUMemBytes,
			ActiveProcs: s.ActiveProcs,
		}
	}
	if _, err := store.InsertResourceSamples(ctx, rows); err != nil {
		if ctx.Err() == nil {
			slog.Warn("resource sample insert failed", "err", err)
		}
		return
	}
	*ticksSincePrune++
	if !*prunedInitial || *ticksSincePrune >= resourcePruneEvery {
		cutoffMS := time.Now().Add(-time.Duration(ledger.ResourceRetentionDays) * 24 * time.Hour).UnixMilli()
		if _, err := store.PruneResourceSamples(ctx, cutoffMS); err != nil && ctx.Err() == nil {
			slog.Warn("resource sample prune failed", "err", err)
		}
		*prunedInitial = true
		*ticksSincePrune = 0
	}
}

// concrete returns the open ledger reader for the usage projection, opening it on first use.
func (l *lazyReader) concrete(ctx context.Context) (*ledger.Reader, error) {
	if _, err := l.get(ctx); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.r.(*ledger.Reader)
	if !ok {
		return nil, &wire.Error{Status: 503, Code: codeLedgerUnopened}
	}
	return r, nil
}
