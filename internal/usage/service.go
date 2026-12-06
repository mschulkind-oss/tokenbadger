package usage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

const maxCachedEvents = 50000
const maxResponseBytes = 8 << 20

type Options struct {
	Inventory               func() collector.DiscoverySnapshot
	OnProgress              func(bridge.UpdateState)
	OnTrace                 func(bridge.TraceEvent)
	Batch                   bridge.AdvanceOptions
	Database                string
	Demo                    bool
	Interval, UpdateTimeout time.Duration
	InitialTimeout          time.Duration
	Now                     func() time.Time
	Timezone                string
	From, To                *time.Time
	Cached                  bool
	MaxAge                  time.Duration
}
type engine interface {
	Update(context.Context, bridge.SourceConfig, bool) (bridge.ScanStats, error)
	Report(context.Context, bridge.ReportQuery) (bridge.Report, error)
	Events(context.Context) ([]bridge.Event, error)
	Prices(context.Context) (map[string]bridge.Price, error)
	Close() error
}
type opener func(context.Context, string, bridge.Options) (engine, error)
type Service struct {
	mu          sync.RWMutex
	json        []byte
	generatedAt *time.Time
	closeErr    error
	cancel      context.CancelFunc
	done        chan struct{}
}

func Start(ctx context.Context, roots []collector.Root, options Options) *Service {
	return startDurable(ctx, roots, options)
}
func start(ctx context.Context, roots []collector.Root, options Options, open opener) *Service {
	ctx, cancel := context.WithCancel(ctx)
	s := &Service{cancel: cancel, done: make(chan struct{})}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Interval <= 0 {
		options.Interval = 30 * time.Second
	}
	if options.UpdateTimeout <= 0 {
		options.UpdateTimeout = 20 * time.Second
		if options.InitialTimeout <= 0 {
			options.InitialTimeout = 2 * time.Minute
		}
	}
	if options.InitialTimeout <= 0 {
		options.InitialTimeout = options.UpdateTimeout
	}
	inventory := append([]collector.Root(nil), roots...)
	if options.Demo {
		s.store(Demo(options.Now()))
		close(s.done)
		return s
	}
	config := WorkspaceConfig(inventory)
	if len(config.WorkspaceRoots) == 0 {
		disabled := Initial("live", "disabled")
		disabled.Diagnostics = []Diagnostic{{Code: "history-not-registered", Count: 1}}
		s.store(disabled)
		close(s.done)
		return s
	}
	s.store(Initial("live", "loading"))
	go s.run(ctx, inventory, config, options, open)
	return s
}

// JSON reads only immutable projected state, never the database or source filesystem.
func (s *Service) JSON() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]byte(nil), s.json...)
}
func (s *Service) store(snapshot Snapshot) {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	if len(data) > maxResponseBytes {
		snapshot = Initial(snapshot.Mode, "unavailable")
		s.mu.RLock()
		if s.generatedAt != nil {
			stamp := *s.generatedAt
			snapshot.GeneratedAt = &stamp
		}
		s.mu.RUnlock()
		snapshot.Diagnostics = []Diagnostic{{Code: "history-response-limit", Count: 1}}
		data, _ = json.Marshal(snapshot)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snapshot.GeneratedAt != nil {
		stamp := *snapshot.GeneratedAt
		s.generatedAt = &stamp
	}
	s.json = data
}
func (s *Service) unavailable(code string) {
	snapshot := Initial("live", "unavailable")
	s.mu.RLock()
	if s.generatedAt != nil {
		stamp := *s.generatedAt
		snapshot.GeneratedAt = &stamp
	}
	s.mu.RUnlock()
	snapshot.Diagnostics = []Diagnostic{{Code: code, Count: 1}}
	s.store(snapshot)
}
func (s *Service) Close() error {
	s.cancel()
	<-s.done
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closeErr
}

func databasePath(roots []collector.Root, config bridge.SourceConfig, explicit string) (string, error) {
	if explicit == ":memory:" {
		return explicit, nil
	}
	path := explicit
	if path == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256([]byte(strings.Join(config.WorkspaceRoots, "\x00")))
		path = filepath.Join(cache, "agent-activity", fmt.Sprintf("usage-%x.sqlite", sum[:12]))
		for _, root := range roots {
			if contains(root.Workspace, path) || contains(root.Path, path) {
				return "", errors.New("default cache overlaps registered source inventory")
			}
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Refuse links before passing a cache location to an engine which may chmod or
	// write it. This cache is owned state, never a producer history file or root.
	current := string(filepath.Separator)
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		stat, err := os.Lstat(current)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return "", err
		}
		if stat.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("linked cache path")
		}
		if current == path {
			owner, ok := stat.Sys().(*syscall.Stat_t)
			if !stat.Mode().IsRegular() || !ok || owner.Uid != uint32(os.Getuid()) || owner.Nlink != 1 || stat.Mode().Perm()&0077 != 0 {
				return "", errors.New("unsafe cache file")
			}
		}
	}
	return path, nil
}
func (s *Service) run(ctx context.Context, roots []collector.Root, config bridge.SourceConfig, options Options, open opener) {
	defer close(s.done)
	var accounting engine
	defer func() {
		if accounting != nil {
			err := accounting.Close()
			s.mu.Lock()
			s.closeErr = err
			s.mu.Unlock()
		}
	}()
	var facts []fact
	var preparation diagnosticCounts
	var previousCoverage []bridge.Diagnostic
	initialized := false
	update := func() {
		if ctx.Err() != nil {
			return
		}
		defer func() {
			if recover() != nil {
				s.unavailable("history-update-unavailable")
				initialized = false
				facts = nil
				if accounting != nil {
					_ = accounting.Close()
					accounting = nil
				}
			}
		}()
		budget := options.UpdateTimeout
		if !initialized {
			budget = options.InitialTimeout
		}
		job, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		if accounting == nil {
			path, err := databasePath(roots, config, options.Database)
			if err != nil {
				s.unavailable("history-cache-unavailable")
				return
			}
			accounting, err = open(job, path, bridge.Options{Workers: 2})
			if err != nil {
				accounting = nil
				s.unavailable("history-cache-unavailable")
				return
			}
		}
		fail := func() {
			if ctx.Err() == nil {
				code := "history-update-unavailable"
				if errors.Is(job.Err(), context.DeadlineExceeded) {
					code = "history-update-timeout"
				}
				s.unavailable(code)
			}
		}
		stats, err := accounting.Update(job, config, false)
		if err != nil {
			fail()
			return
		}
		now := options.Now().UTC()
		report, err := accounting.Report(job, query(now))
		if err != nil {
			fail()
			return
		}
		// Existing Events/Prices inspection APIs decode the selected corpus. Invoke
		// only after actual source/selection/pricing/coverage changes, not every tick.
		if !initialized || stats.FilesOpened > 0 || stats.RequestsReselected > 0 || stats.RequestsRepriced > 0 || !slices.Equal(previousCoverage, report.CoverageWarnings) {
			events, err := accounting.Events(job)
			if err != nil {
				fail()
				return
			}
			if len(events) > maxCachedEvents {
				s.unavailable("history-record-limit")
				return
			}
			prices, err := accounting.Prices(job)
			if err != nil {
				fail()
				return
			}
			facts, preparation = prepare(events, prices, roots)
			previousCoverage = append([]bridge.Diagnostic(nil), report.CoverageWarnings...)
			initialized = true
		}
		// A deliberately reused cache may contain retained observations from an old
		// inventory. Their diagnostic paths must not change current-root coverage.
		scoped := report
		scoped.CoverageWarnings = []bridge.Diagnostic{}
		for _, warning := range report.CoverageWarnings {
			if warning.Path != "" && filepath.IsAbs(warning.Path) {
				approved := false
				for _, root := range config.WorkspaceRoots {
					if contains(root, warning.Path) {
						approved = true
						break
					}
				}
				if !approved {
					continue
				}
			}
			scoped.CoverageWarnings = append(scoped.CoverageWarnings, warning)
		}
		if len(facts) == 0 {
			for _, warning := range scoped.CoverageWarnings {
				switch warning.Code {
				case "missing-root", "unreadable-directory", "unreadable-source", "symlink-outside-root":
					s.unavailable("history-source-unavailable")
					return
				}
			}
		}
		snapshot, err := project(job, now, scoped, facts, preparation)
		if err != nil {
			fail()
			return
		}
		if ctx.Err() == nil {
			s.store(snapshot)
		}
	}
	update()
	ticker := time.NewTicker(options.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update()
		}
	}
}
