package activitycli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func discoveryProjection(s activity.Snapshot, inventory collector.DiscoverySnapshot) activity.Snapshot {
	if len(s.Workspaces) > 500 {
		s.Workspaces = s.Workspaces[:500]
		s.Diagnostics = append(s.Diagnostics, activity.Diagnostic{Code: "workspace-projection-limit", Message: "Additional discovered workspaces omitted from live display; accounting scope is unchanged."})
	}
	if !inventory.Complete {
		s.Diagnostics = append(s.Diagnostics, activity.Diagnostic{Code: "discovery-incomplete", Message: "Workspace discovery is partial; retained membership is not live observer evidence."})
	}
	for _, d := range inventory.Diagnostics {
		s.Diagnostics = append(s.Diagnostics, activity.Diagnostic{Code: d.Code, Message: fmt.Sprintf("Discovery coverage diagnostic (%d).", d.Count)})
	}
	if len(s.Diagnostics) > 100 {
		s.Diagnostics = s.Diagnostics[:100]
	}
	return s
}

func publicDiscovery(s collector.DiscoverySnapshot) collector.DiscoverySnapshot {
	s = s.Clone()
	s.Resume = nil
	return s
}

// resumePersistInterval bounds how often a queue-only change is written.
const resumePersistInterval = 5 * time.Minute

var errStateDirRestartRequired = errors.New("stateDir changed; restart required")

type discoveryCoordinator struct {
	mu                  sync.RWMutex
	snapshot            collector.DiscoverySnapshot
	profile             config.Profile
	path                string
	workspaces, sources []string
	onTrace             func(bridge.TraceEvent, map[string]int64)
	save                func(stateDir string, s collector.DiscoverySnapshot) error
	// wait sleeps for the delay and reports false once ctx ends; nil uses a real timer.
	wait           func(ctx context.Context, delay time.Duration) bool
	now            func() time.Time
	read           func(stateDir string) ([]byte, error)
	persisted      []byte
	persistedKnown bool
	diskInventory  []byte
	working        *collector.DiscoverySnapshot
	lastWrite      time.Time
	progressed     bool
	expanded       int
	reported       bool
	suppressed     int64
	unchangedTotal int64
}

func (d *discoveryCoordinator) Inventory() collector.DiscoverySnapshot {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.snapshot.Clone()
}
func (d *discoveryCoordinator) workspacePaths() []string {
	out := []string{}
	for _, r := range d.Inventory().Roots {
		if r.Kind == collector.WorkspaceRegistration {
			out = append(out, r.Workspace)
		}
	}
	return out
}
func (d *discoveryCoordinator) refresh(ctx context.Context) (resultErr error) {
	begin := time.Now()
	same := false
	d.progressed, d.expanded = false, 0
	defer func() {
		d.mu.Lock()
		quiet := resultErr == nil && same && d.reported
		d.reported = resultErr == nil
		if quiet {
			d.suppressed++
			d.unchangedTotal++
			d.mu.Unlock()
			return
		}
		suppressed := d.suppressed
		d.suppressed = 0
		d.mu.Unlock()
		if d.onTrace == nil {
			return
		}
		var extra map[string]int64
		if suppressed > 0 {
			extra = map[string]int64{"unchangedPasses": suppressed}
		}
		inventory := d.Inventory()
		warnings := make([]bridge.Diagnostic, 0, len(inventory.Diagnostics))
		for _, v := range inventory.Diagnostics {
			warnings = append(warnings, bridge.Diagnostic{Code: v.Code, Count: int64(v.Count)})
		}
		d.onTrace(bridge.TraceEvent{Event: "discovery.started"}, extra)
		d.onTrace(bridge.TraceEvent{Event: "discovery.finished", DurationMS: time.Since(begin).Milliseconds(), Stats: &bridge.ScanStats{Warnings: warnings, FilesScanned: len(inventory.Roots), DiscoveryDirsRead: d.expanded}, Err: resultErr}, extra)
	}()
	p, err := config.Load(d.path)
	if err != nil {
		return err
	}
	d.mu.Lock()
	if d.profile.StateDir != "" && filepath.Clean(p.StateDir) != filepath.Clean(d.profile.StateDir) {
		d.snapshot.Complete = false
		d.snapshot.Diagnostics = []collector.DiscoveryDiagnostic{{Code: "state-dir-restart-required", Count: 1}}
		d.mu.Unlock()
		return errStateDirRestartRequired
	}
	d.mu.Unlock()
	p.Workspaces = append(p.Workspaces, d.workspaces...)
	p.SourceRoots = append(p.SourceRoots, d.sources...)
	if err = p.ValidateDiscoveryState(); err != nil {
		return err
	}
	unlock, err := config.Lock(p.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	read := d.read
	if read == nil {
		read = config.ReadDiscoveryBytes
	}
	raw, err := read(p.StateDir)
	if err != nil {
		return err
	}
	now := time.Now
	if d.now != nil {
		now = d.now
	}
	// Unpersisted queue progress is reused while nobody else has rewritten the file.
	var prior collector.DiscoverySnapshot
	var diskInventory []byte
	if d.working != nil && d.persistedKnown && bytes.Equal(raw, d.persisted) {
		prior, diskInventory = d.working.Clone(), d.diskInventory
	} else {
		if prior, err = config.DecodeDiscovery(raw); err != nil {
			return err
		}
		diskInventory = inventoryBytes(prior)
		if !d.persistedKnown {
			d.lastWrite = now()
		}
		d.persisted, d.persistedKnown, d.diskInventory = raw, true, diskInventory
	}
	next, expanded, err := p.DiscoverCounted(ctx, prior)
	if err != nil {
		return err
	}
	nextBytes, err := config.EncodeDiscovery(next)
	if err != nil {
		return err
	}
	nextInventory := inventoryBytes(next)
	same = bytes.Equal(inventoryBytes(prior), nextInventory)
	d.progressed = expanded > 0 || !same
	kept := next.Clone()
	d.working = &kept
	d.expanded = expanded
	diskDiffers := !bytes.Equal(raw, nextBytes)
	queueOnly := bytes.Equal(diskInventory, nextInventory)
	if diskDiffers && (!queueOnly || now().Sub(d.lastWrite) >= resumePersistInterval) {
		save := d.save
		if save == nil {
			save = config.SaveDiscovery
		}
		if err = save(p.StateDir, next); err != nil {
			return err
		}
		d.persisted, d.diskInventory, d.lastWrite = nextBytes, nextInventory, now()
	}
	d.mu.Lock()
	d.snapshot = next.Clone()
	d.profile = p
	d.mu.Unlock()
	return nil
}

// inventoryBytes encodes everything except the resume queue and the per-walk
// counters, which change on every pass of a long walk.
func inventoryBytes(s collector.DiscoverySnapshot) []byte {
	s.Resume = nil
	s.Diagnostics = slices.DeleteFunc(slices.Clone(s.Diagnostics), func(d collector.DiscoveryDiagnostic) bool {
		return d.Code == "discovery-depth-limit" || d.Code == "discovery-ignored" || d.Code == "discovery-queue-limit" || d.Code == "discovery-unreadable"
	})
	b, _ := config.EncodeDiscovery(s)
	return b
}

func (d *discoveryCoordinator) unchangedPasses() int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.unchangedTotal
}

// retain installs the retained inventory when another process holds the writer lock.
func (d *discoveryCoordinator) retain() error {
	p, err := config.Load(d.path)
	if err != nil {
		return err
	}
	p.Workspaces = append(p.Workspaces, d.workspaces...)
	p.SourceRoots = append(p.SourceRoots, d.sources...)
	if err = p.ValidateDiscoveryState(); err != nil {
		return err
	}
	snap, err := retainedInventory(p)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.snapshot = snap
	d.profile = p
	d.mu.Unlock()
	return nil
}

// run repeats discovery every interval, or every resumeInterval while a bounded traversal has more to do.
func (d *discoveryCoordinator) run(ctx context.Context, c *collector.Collector, interval, resumeInterval time.Duration) {
	wait := d.wait
	if wait == nil {
		wait = sleepContext
	}
	delay := func() time.Duration {
		d.mu.RLock()
		more := d.progressed && len(d.snapshot.Resume) > 0
		d.mu.RUnlock()
		if more {
			return resumeInterval
		}
		return interval
	}
	for wait(ctx, delay()) {
		if err := d.refresh(ctx); err != nil && !errors.Is(err, config.ErrWriterBusy) && !errors.Is(err, errStateDirRestartRequired) {
			d.mu.Lock()
			d.snapshot.Complete = false
			d.snapshot.Diagnostics = []collector.DiscoveryDiagnostic{{Code: "discovery-unavailable", Count: 1}}
			d.mu.Unlock()
		}
		c.SetRoots(d.Inventory().Roots)
	}
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}
func within(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && (rel == "." || (rel != ".." && !filepath.IsAbs(rel) && len(rel) > 0 && rel[:min(3, len(rel))] != "../"))
}

// Cached scope filtering is lexical and reads only owned inventory, never producers.
func retainedInventory(p config.Profile) (collector.DiscoverySnapshot, error) {
	s, err := config.ReadDiscovery(p.StateDir)
	if err != nil {
		return s, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return s, err
	}
	collections := p.CollectionPaths
	s.Collections = append([]string{}, collections...)
	s.Roots = slices.DeleteFunc(s.Roots, func(r collector.Root) bool {
		if r.Kind == collector.ActivityRegistration {
			return !slices.Contains(p.SourceRoots, r.Path)
		}
		if slices.Contains(p.Workspaces, r.Workspace) {
			return false
		}
		for _, root := range collections {
			if within(root, r.Workspace) {
				return false
			}
		}
		return true
	})
	native := p.NativeRoots
	if native == nil {
		claude, resolveErr := bridge.DefaultClaudeProjectsRoot()
		if resolveErr != nil {
			return s, resolveErr
		}
		native = map[string][]string{"claude": {claude}, "pi": {filepath.Join(home, ".pi", "agent", "sessions")}}
	}
	for kind, paths := range s.NativeRoots {
		s.NativeRoots[kind] = slices.DeleteFunc(paths, func(path string) bool { return !slices.Contains(native[kind], path) })
	}
	if len(p.Workspaces)+len(p.SourceRoots) > 0 {
		direct, e := collector.Register(p.Workspaces, p.SourceRoots, "", "")
		if e != nil {
			return s, e
		}
		for _, r := range direct {
			if !slices.ContainsFunc(s.Roots, func(old collector.Root) bool { return old.Path == r.Path && old.Kind == r.Kind }) {
				s.Roots = append(s.Roots, r)
			}
		}
	}
	s.Resume = nil
	return s, nil
}
