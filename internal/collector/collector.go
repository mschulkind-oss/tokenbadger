// Package collector reads only explicitly registered activity-v1 roots.
package collector

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/mschulkind-oss/tokenbadger/internal/activity"
)

const MaxSnapshotBytes = 8 << 20
const maxDirectoryEntries = 256
const maxSourcesPerRoot = 64
const maxSources = 128
const maxAggregateItems = 4000
const maxDiagnostics = 100

type Options struct{ StaleAfter, TerminalRetention, RescanInterval time.Duration }
type Collector struct {
	roots   []Root
	options Options
	last    map[string]map[string]activity.Publication
	mu      sync.Mutex
}

func New(roots []Root, options Options) *Collector {
	return &Collector{roots: append([]Root(nil), roots...), options: options, last: map[string]map[string]activity.Publication{}}
}

// Roots returns a copy of the trusted host registration inventory. Other read-only
// transformations can consume this same inventory without consulting emitters or
// performing independent workspace discovery. Path is the exact activity root;
// Workspace is its host-configured attribution (see Register for source-root semantics).
func (c *Collector) Roots() []Root {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Root(nil), c.roots...)
}

func (c *Collector) Scan(now time.Time) activity.Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot := activity.Empty(now)
	diagnose := func(code, message, source string) {
		if len(snapshot.Diagnostics) < maxDiagnostics {
			snapshot.Diagnostics = append(snapshot.Diagnostics, activity.Diagnostic{Code: code, Message: message, Source: source})
		} else {
			snapshot.Diagnostics[maxDiagnostics-1] = activity.Diagnostic{Code: "diagnostic-limit", Message: "Additional diagnostics omitted; coverage is incomplete."}
		}
	}
	allAvailable := make(map[string]map[string]bool, len(c.roots))
	totalSources, totalItems := 0, 0
	for _, root := range c.roots {
		if c.last[root.Path] == nil {
			c.last[root.Path] = map[string]activity.Publication{}
		}
		last := c.last[root.Path]
		available := map[string]bool{}
		allAvailable[root.Path] = available
		seen := map[string]bool{}
		file, err := openRoot(root.Path)
		if err != nil {
			diagnose("source-unavailable", "Registered source root is missing or unsafe.", root.Name)
		} else {
			entries, readErr := file.ReadDir(maxDirectoryEntries + 1)
			if readErr != nil && len(entries) == 0 {
				diagnose("source-unavailable", "Registered source root cannot be listed.", root.Name)
			}
			if len(entries) > maxDirectoryEntries {
				entries = entries[:maxDirectoryEntries]
				diagnose("source-limit", "Directory entry limit reached; coverage is incomplete.", root.Name)
			}
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			count := 0
			for _, entry := range entries {
				name := entry.Name()
				if !strings.HasSuffix(name, ".json") {
					continue
				}
				if !activity.SafeProducerID(strings.TrimSuffix(name, ".json")) {
					diagnose("source-invalid", "Source filename is invalid.", "")
					continue
				}
				if count >= maxSourcesPerRoot || totalSources >= maxSources {
					diagnose("source-limit", "Producer limit reached; coverage is incomplete.", root.Name)
					break
				}
				count++
				totalSources++
				seen[name] = true
				data, e := readSource(file, name)
				var publication activity.Publication
				if e == nil {
					publication, e = activity.Parse(data)
				}
				if e != nil || publication.Producer.ID != strings.TrimSuffix(name, ".json") {
					diagnose("source-invalid", "Source snapshot is invalid or unsafe.", name)
					continue
				}
				if previous, ok := last[name]; ok && (publication.Sequence < previous.Sequence || publication.ObservedAt.Before(previous.ObservedAt)) {
					diagnose("source-regressed", "Source observation regressed; last known observation retained.", name)
					continue
				}
				if totalItems+len(publication.Items) > maxAggregateItems {
					diagnose("source-limit", "Item limit reached; coverage is incomplete.", root.Name)
					continue
				}
				totalItems += len(publication.Items)
				last[name] = publication
				available[name] = true
				if activity.HasMissingParent(publication) {
					diagnose("relation-missing-parent", "Some explicit parents are absent from this bounded source.", name)
				}
				if publication.ObservedAt.After(now.Add(5 * time.Second)) {
					diagnose("source-clock-skew", "Source observation is in the future; freshness is unavailable.", name)
				}
			}
			file.Close()
		}
		for name := range last {
			if !available[name] && err == nil && !seen[name] {
				diagnose("source-unavailable", "Previously observed source was not readable in this scan.", name)
			}
		}
	}
	if c.pruneHistory(allAvailable) {
		diagnose("source-limit", "Retained observation limit reached; coverage is incomplete.", "")
	}
	for _, root := range c.roots {
		workspace := activity.Workspace{ID: root.Workspace, Path: root.Workspace, Name: root.Name, Sources: []activity.Source{}}
		names := make([]string, 0, len(c.last[root.Path]))
		for name := range c.last[root.Path] {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			source := activity.Project(c.last[root.Path][name], now, c.options.StaleAfter, c.options.TerminalRetention)
			if !allAvailable[root.Path][name] {
				source.Freshness = "unavailable"
			}
			workspace.Sources = append(workspace.Sources, source)
		}
		// Exact-root registrations may share a host workspace; merge rather than duplicating its identity.
		merged := false
		for i := range snapshot.Workspaces {
			if snapshot.Workspaces[i].ID == workspace.ID {
				snapshot.Workspaces[i].Sources = append(snapshot.Workspaces[i].Sources, workspace.Sources...)
				merged = true
				break
			}
		}
		if !merged {
			snapshot.Workspaces = append(snapshot.Workspaces, workspace)
		}
	}
	// Bound the wire response even for worst-case escaped labels and retained sources.
	for {
		data, _ := json.Marshal(snapshot)
		if len(data) <= MaxSnapshotBytes {
			break
		}
		removed := false
		for i := len(snapshot.Workspaces) - 1; i >= 0; i-- {
			w := &snapshot.Workspaces[i]
			if len(w.Sources) > 0 {
				w.Sources = w.Sources[:len(w.Sources)-1]
				removed = true
				break
			}
		}
		if !removed {
			break
		}
		diagnose("source-limit", "Response size limit reached; coverage is incomplete.", "")
	}
	return snapshot
}

// pruneHistory bounds cached last-known data across scans and startup-ID rotation.
// Prefer observations readable this scan, then the newest prior observations.
func (c *Collector) pruneHistory(available map[string]map[string]bool) bool {
	type entry struct {
		root, name string
		observed   time.Time
		items      int
		available  bool
	}
	entries := []entry{}
	for root, sources := range c.last {
		for name, p := range sources {
			entries = append(entries, entry{root: root, name: name, observed: p.ObservedAt, items: len(p.Items), available: available[root][name]})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.available != b.available {
			return a.available
		}
		if !a.observed.Equal(b.observed) {
			return a.observed.After(b.observed)
		}
		if a.root != b.root {
			return a.root < b.root
		}
		return a.name < b.name
	})
	perRoot := map[string]int{}
	sources, items := 0, 0
	pruned := false
	for _, entry := range entries {
		if sources >= maxSources || perRoot[entry.root] >= maxSourcesPerRoot || items+entry.items > maxAggregateItems {
			delete(c.last[entry.root], entry.name)
			pruned = true
			continue
		}
		sources++
		perRoot[entry.root]++
		items += entry.items
	}
	active := map[string]bool{}
	for _, r := range c.roots {
		active[r.Path] = true
	}
	for root := range c.last {
		if len(c.last[root]) == 0 && !active[root] {
			delete(c.last, root)
		}
	}
	return pruned
}

// Run coalesces filesystem notifications and performs bounded rescans regardless
// of watcher coverage. A newly created/missing root is picked up on the next tick.
func (c *Collector) Run(ctx context.Context, publish func(activity.Snapshot)) error {
	return c.run(ctx, publish, fsnotify.NewWatcher)
}

func (c *Collector) run(ctx context.Context, publish func(activity.Snapshot), newWatcher func() (*fsnotify.Watcher, error)) error {
	watcher, err := newWatcher()
	var events <-chan fsnotify.Event
	var watcherErrors <-chan error
	watcherFailed := err != nil
	if watcher != nil {
		defer watcher.Close()
		events = watcher.Events
		watcherErrors = watcher.Errors
	}
	watched := map[string]bool{}
	updateWatches := func() {
		watcherFailed = watcher == nil || events == nil
		if watcher == nil {
			return
		}
		roots := c.Roots()
		active := map[string]bool{}
		for _, root := range roots {
			active[root.Path] = true
		}
		for path := range watched {
			if !active[path] {
				_ = watcher.Remove(path)
				delete(watched, path)
			}
		}
		for _, root := range roots {
			f, e := openRoot(root.Path)
			if e != nil {
				if watched[root.Path] {
					_ = watcher.Remove(root.Path)
					delete(watched, root.Path)
				}
				continue
			}
			f.Close()
			if !watched[root.Path] {
				if watcher.Add(root.Path) == nil {
					watched[root.Path] = true
				} else {
					watcherFailed = true
				}
			}
		}
	}
	rescan := func() {
		snapshot := c.Scan(time.Now())
		if watcherFailed {
			if len(snapshot.Diagnostics) >= maxDiagnostics {
				snapshot.Diagnostics = snapshot.Diagnostics[:maxDiagnostics-1]
			}
			snapshot.Diagnostics = append(snapshot.Diagnostics, activity.Diagnostic{Code: "watcher-unavailable", Message: "Filesystem notifications are unavailable for some roots; periodic rescans remain active."})
		}
		publish(snapshot)
	}
	updateWatches()
	rescan()
	rescanInterval := c.options.RescanInterval
	if rescanInterval <= 0 {
		rescanInterval = 5 * time.Second
	}
	ticker := time.NewTicker(rescanInterval)
	defer ticker.Stop()
	var timer *time.Timer
	var debounce <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			updateWatches()
			rescan()
		case <-debounce:
			debounce = nil
			rescan()
		case event, ok := <-events:
			if !ok {
				events = nil
				watcherFailed = true
				rescan()
				continue
			}
			if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				delete(watched, event.Name)
			}
			if debounce == nil {
				timer = time.NewTimer(150 * time.Millisecond)
				debounce = timer.C
			}
		case _, ok := <-watcherErrors:
			if !ok {
				watcherErrors = nil
			}
			watcherFailed = true
			rescan()
		}
	}
}
