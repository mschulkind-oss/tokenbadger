package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"golang.org/x/sys/unix"
)

func testPublication(now time.Time, id string) activity.Publication {
	return activity.Publication{Version: 1, Producer: activity.Producer{ID: id, Harness: "pi", SessionID: "session", Workspace: "/never/trust/producer/path", Name: "Untrusted display"}, ObservedAt: now.UTC(), Sequence: 1, Capabilities: activity.Capabilities{Children: "partial", Tasks: "unsupported", Attention: "partial", Heartbeat: true}, Items: []activity.Item{{ID: "main", Kind: "session", Name: "Main", State: "running", Attention: "none", UpdatedAt: now.UTC()}}, Omitted: 0}
}
func privateRoot(t *testing.T) Root {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return Root{Path: dir, Workspace: "/registered/workspace", Name: "Registered"}
}
func put(t *testing.T, root Root, p activity.Publication) {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(root.Path, "atomic.tmp")
	if err := os.WriteFile(temp, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, filepath.Join(root.Path, p.Producer.ID+".json")); err != nil {
		t.Fatal(err)
	}
}
func newCollector(root Root) *Collector {
	return New([]Root{root}, Options{StaleAfter: 15 * time.Second, TerminalRetention: 5 * time.Minute, RescanInterval: 100 * time.Millisecond})
}
func hasCode(s activity.Snapshot, code string) bool {
	for _, d := range s.Diagnostics {
		if d.Code == code {
			return true
		}
	}
	return false
}
func TestRegistration(t *testing.T) {
	cwd := t.TempDir()
	roots, err := Register(nil, nil, cwd, "")
	if err != nil || len(roots) != 1 || roots[0].Path != filepath.Join(cwd, RelativeRoot) {
		t.Fatal(roots, err)
	}
	roots, err = Register([]string{cwd, cwd}, []string{filepath.Join(cwd, "exact")}, cwd, "ignored-relative")
	if err != nil || len(roots) != 2 || roots[0].Workspace != cwd || roots[1].Workspace != filepath.Join(cwd, "exact") {
		t.Fatal(roots, err)
	}
	if _, err := Register(nil, nil, cwd, "relative"); err == nil {
		t.Fatal("relative env root accepted")
	}
	roots, err = Register(nil, nil, cwd, filepath.Join(cwd, "env"))
	if err != nil || roots[0].Workspace != cwd || roots[0].Path != filepath.Join(cwd, "env") {
		t.Fatal(roots, err)
	}
	if _, err := Register(make([]string, MaxRoots+1), nil, cwd, ""); err == nil {
		t.Fatal("unbounded roots")
	}
}
func TestLiveFreshStaleInvalidMissingAndRecovery(t *testing.T) {
	root := privateRoot(t)
	now := time.Now().UTC()
	p := testPublication(now, "startup")
	put(t, root, p)
	c := newCollector(root)
	s := c.Scan(now)
	if s.Workspaces[0].Path != root.Workspace || s.Workspaces[0].Name != "Registered" || len(s.Workspaces[0].Sources) != 1 || s.Workspaces[0].Sources[0].Freshness != "fresh" {
		t.Fatal(s)
	}
	s = c.Scan(now.Add(16 * time.Second))
	if s.Workspaces[0].Sources[0].Freshness != "stale" || s.Workspaces[0].Sources[0].Items[0].State != "running" {
		t.Fatal("stale inferred death")
	}
	path := filepath.Join(root.Path, "startup.json")
	if err := os.WriteFile(path, []byte("raw private transcript invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	s = c.Scan(now)
	if !hasCode(s, "source-invalid") || s.Workspaces[0].Sources[0].Freshness != "unavailable" {
		t.Fatal(s)
	}
	data, _ := json.Marshal(s)
	if strings.Contains(string(data), "raw private transcript") {
		t.Fatal("raw error leaked")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	s = c.Scan(now)
	if !hasCode(s, "source-unavailable") || len(s.Workspaces[0].Sources) != 1 {
		t.Fatal("last known state lost")
	}
	p.Sequence = 2
	p.ObservedAt = now.Add(time.Second)
	put(t, root, p)
	s = c.Scan(now.Add(time.Second))
	if s.Workspaces[0].Sources[0].Freshness != "fresh" {
		t.Fatal("failed recovery")
	}
	p.Sequence = 1
	put(t, root, p)
	s = c.Scan(now.Add(time.Second))
	if !hasCode(s, "source-regressed") || s.Workspaces[0].Sources[0].Sequence != 2 || s.Workspaces[0].Sources[0].Freshness != "unavailable" {
		t.Fatal("regression not explicit")
	}
}
func TestSourceSafety(t *testing.T) {
	for _, kind := range []string{"file-link", "hard-link", "ancestor-link", "root-link", "file-mode", "root-mode", "oversize", "fifo", "mismatch", "raw-transcript", "unsafe-name", "owner", "root-owner"} {
		t.Run(kind, func(t *testing.T) {
			root := privateRoot(t)
			now := time.Now()
			p := testPublication(now, "startup")
			put(t, root, p)
			path := filepath.Join(root.Path, "startup.json")
			switch kind {
			case "file-link":
				_ = os.Rename(path, path+".tmp")
				if err := os.Symlink(path+".tmp", path); err != nil {
					t.Fatal(err)
				}
			case "hard-link":
				if err := os.Link(path, path+".hardlink"); err != nil {
					t.Fatal(err)
				}
			case "ancestor-link":
				parent := filepath.Dir(root.Path)
				link := parent + "-link"
				if err := os.Symlink(parent, link); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(link) })
				root.Path = filepath.Join(link, "source")
			case "root-link":
				link := filepath.Join(filepath.Dir(root.Path), "link")
				if err := os.Symlink(root.Path, link); err != nil {
					t.Fatal(err)
				}
				root.Path = link
			case "file-mode":
				_ = os.Chmod(path, 0644)
			case "root-mode":
				_ = os.Chmod(root.Path, 0755)
			case "oversize":
				_ = os.WriteFile(path, []byte(strings.Repeat("x", activity.MaxFileBytes+1)), 0600)
			case "fifo":
				_ = os.Remove(path)
				if err := unix.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "mismatch":
				_ = os.Rename(path, filepath.Join(root.Path, "another.json"))
			case "raw-transcript":
				_ = os.Remove(path)
				_ = os.WriteFile(filepath.Join(root.Path, "transcript.jsonl"), []byte("PRIVATE"), 0600)
			case "unsafe-name":
				_ = os.Rename(path, filepath.Join(root.Path, "..escape.json"))
			case "owner", "root-owner":
				if os.Getuid() != 0 {
					t.Skip("ownership mutation requires root; mode checks exercised without it")
				}
				if kind == "root-owner" {
					path = root.Path
				}
				if err := os.Chown(path, 65534, 65534); err != nil {
					t.Fatal(err)
				}
			}
			s := newCollector(root).Scan(now)
			if len(s.Workspaces[0].Sources) != 0 {
				t.Fatal("unsafe or unsupported source read", s)
			}
			if kind != "raw-transcript" && !hasCode(s, "source-invalid") && !hasCode(s, "source-unavailable") {
				t.Fatal("missing sanitized diagnostic", s)
			}
		})
	}
}
func TestMissingRootAndPartialRelations(t *testing.T) {
	root := privateRoot(t)
	_ = os.Remove(root.Path)
	c := newCollector(root)
	s := c.Scan(time.Now())
	if !hasCode(s, "source-unavailable") || s.Workspaces == nil || s.Workspaces[0].Sources == nil || s.Diagnostics == nil {
		t.Fatal("missing empty-array/error contract")
	}
	_ = os.Mkdir(root.Path, 0700)
	p := testPublication(time.Now(), "startup")
	parent := "omitted-parent"
	p.Items[0].ParentID = &parent
	put(t, root, p)
	if !hasCode(c.Scan(time.Now()), "relation-missing-parent") {
		t.Fatal("missing relation diagnostic")
	}
	p.ObservedAt = time.Now().Add(time.Hour)
	p.Sequence++
	put(t, root, p)
	s = c.Scan(time.Now())
	if !hasCode(s, "source-clock-skew") || s.Workspaces[0].Sources[0].Freshness != "unavailable" {
		t.Fatal("future freshness")
	}
}
func TestBoundsAndHistoryRotation(t *testing.T) {
	root := privateRoot(t)
	now := time.Now()
	c := newCollector(root)
	for n := 0; n < maxSourcesPerRoot+4; n++ {
		p := testPublication(now, "source-"+strings.Repeat("x", n+1))
		put(t, root, p)
	}
	s := c.Scan(now)
	if !hasCode(s, "source-limit") || len(s.Workspaces[0].Sources) > maxSourcesPerRoot {
		t.Fatal("unbounded sources")
	}
	for _, entry := range mustEntries(t, root.Path) {
		_ = os.Remove(filepath.Join(root.Path, entry.Name()))
	}
	put(t, root, testPublication(now, "rotated"))
	s = c.Scan(now)
	if len(c.last[root.Path]) > maxSourcesPerRoot || len(s.Workspaces[0].Sources) > maxSourcesPerRoot {
		t.Fatal("unbounded last known sources")
	}
	data, _ := json.Marshal(s)
	if len(data) > MaxSnapshotBytes {
		t.Fatal("unbounded snapshot")
	}
}
func mustEntries(t *testing.T, path string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
func TestRunRescansAndAtomicReplacement(t *testing.T) {
	root := privateRoot(t)
	_ = os.Remove(root.Path)
	c := newCollector(root)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan activity.Snapshot, 32)
	done := make(chan error, 1)
	go func() {
		done <- c.Run(ctx, func(s activity.Snapshot) {
			select {
			case updates <- s:
			default:
			}
		})
	}()
	select {
	case first := <-updates:
		if !hasCode(first, "source-unavailable") {
			t.Fatal(first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no initial scan")
	}
	_ = os.Mkdir(root.Path, 0700)
	p := testPublication(time.Now(), "startup")
	put(t, root, p)
	await := func(sequence uint64) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case s := <-updates:
				if len(s.Workspaces[0].Sources) > 0 && s.Workspaces[0].Sources[0].Sequence == sequence {
					return
				}
			case <-deadline:
				t.Fatal("missing update", sequence)
			}
		}
	}
	await(1)
	p.Sequence = 2
	p.ObservedAt = time.Now()
	put(t, root, p)
	await(2)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop")
	}
}

func TestDescriptorConfinesReplacementRaces(t *testing.T) {
	root, outside := privateRoot(t), privateRoot(t)
	original := testPublication(time.Now(), "startup")
	foreign := testPublication(time.Now(), "startup")
	foreign.Items[0].Name = "PRIVATE OUTSIDE ROOT"
	put(t, root, original)
	put(t, outside, foreign)
	opened, err := openRoot(root.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	moved := root.Path + "-moved"
	if err := os.Rename(root.Path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside.Path, root.Path); err != nil {
		t.Fatal(err)
	}
	data, err := readSource(opened, "startup.json")
	if err != nil || strings.Contains(string(data), "PRIVATE OUTSIDE") {
		t.Fatal("root replacement escaped directory descriptor", err)
	}
	if f, err := openRoot(root.Path); err == nil {
		f.Close()
		t.Fatal("replaced root symlink accepted")
	}
	if err := os.Remove(filepath.Join(moved, "startup.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside.Path, "startup.json"), filepath.Join(moved, "startup.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := readSource(opened, "startup.json"); err == nil {
		t.Fatal("file replacement escaped directory descriptor")
	}
}

func TestGlobalItemCacheAndDirectoryBounds(t *testing.T) {
	root := privateRoot(t)
	now := time.Now()
	c := newCollector(root)
	for n := 0; n < 9; n++ {
		p := testPublication(now, fmt.Sprintf("source-%d", n))
		base := p.Items[0]
		p.Items = nil
		for i := 0; i < activity.MaxItems; i++ {
			item := base
			item.ID = fmt.Sprintf("item-%d", i)
			p.Items = append(p.Items, item)
		}
		put(t, root, p)
	}
	s := c.Scan(now)
	if !hasCode(s, "source-limit") {
		t.Fatal("aggregate input limit not disclosed")
	}
	for _, entry := range mustEntries(t, root.Path) {
		if err := os.Remove(filepath.Join(root.Path, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	p := testPublication(now.Add(time.Second), "rotated")
	put(t, root, p)
	s = c.Scan(now.Add(time.Second))
	count := 0
	for _, sources := range c.last {
		for _, p := range sources {
			count += len(p.Items)
		}
	}
	if count > maxAggregateItems || !hasCode(s, "source-limit") {
		t.Fatal("unbounded retained items", count)
	}
	for i := 0; i < maxDirectoryEntries+1; i++ {
		if err := os.WriteFile(filepath.Join(root.Path, fmt.Sprintf("ignored-%d.txt", i)), []byte("PRIVATE NON-SOURCE"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s = c.Scan(now.Add(time.Second))
	if !hasCode(s, "source-limit") {
		t.Fatal("directory bound not disclosed")
	}
	data, _ := json.Marshal(s)
	if len(data) > MaxSnapshotBytes || strings.Contains(string(data), "PRIVATE NON-SOURCE") {
		t.Fatal("source bound/privacy")
	}
}

func TestFSNotifyWithoutPeriodicTick(t *testing.T) {
	root := privateRoot(t)
	p := testPublication(time.Now(), "startup")
	put(t, root, p)
	c := New([]Root{root}, Options{StaleAfter: 15 * time.Second, TerminalRetention: 5 * time.Minute, RescanInterval: 10 * time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan activity.Snapshot, 4)
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, func(s activity.Snapshot) { updates <- s }) }()
	select {
	case <-updates:
	case <-time.After(3 * time.Second):
		t.Fatal("initial watcher scan")
	}
	p.Sequence = 2
	p.ObservedAt = time.Now()
	put(t, root, p)
	select {
	case s := <-updates:
		if s.Workspaces[0].Sources[0].Sequence != 2 {
			t.Fatal("notification missed atomic replacement")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fsnotify update did not precede periodic tick")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWatcherFailureStillRescans(t *testing.T) {
	root := privateRoot(t)
	p := testPublication(time.Now(), "startup")
	put(t, root, p)
	c := newCollector(root)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan activity.Snapshot, 8)
	done := make(chan error, 1)
	go func() {
		done <- c.run(ctx, func(s activity.Snapshot) { updates <- s }, func() (*fsnotify.Watcher, error) { return nil, errors.New("PRIVATE WATCHER ERROR") })
	}()
	select {
	case s := <-updates:
		if !hasCode(s, "watcher-unavailable") {
			t.Fatal("watcher failure hidden")
		}
		data, _ := json.Marshal(s)
		if strings.Contains(string(data), "PRIVATE") {
			t.Fatal("watcher error leaked")
		}
	case <-time.After(time.Second):
		t.Fatal("watcher failure stopped initial scan")
	}
	p.Sequence = 2
	p.ObservedAt = time.Now()
	put(t, root, p)
	select {
	case s := <-updates:
		if s.Workspaces[0].Sources[0].Sequence != 2 || !hasCode(s, "watcher-unavailable") {
			t.Fatal("fallback scan did not work")
		}
	case <-time.After(time.Second):
		t.Fatal("fallback scan stopped")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestConfiguredPathBoundsAndSanitizedNames(t *testing.T) {
	for _, path := range []string{strings.Repeat("x", 4097), "/unsafe\x00name", "/configured/" + strings.Repeat("\n", 160)} {
		if _, err := Register(nil, []string{path}, "/workspace", ""); err == nil {
			t.Fatal("unsafe path accepted")
		}
	}
	if _, err := Register(nil, nil, "/workspace", "/"+strings.Repeat("x", 4097)); err == nil {
		t.Fatal("oversize environment root")
	}
	for _, name := range []string{strings.Repeat("é", 100), strings.Repeat("safe name", 30)} {
		roots, err := Register(nil, []string{"/configured/" + name}, "/workspace", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(roots[0].Name) > 160 || strings.ContainsAny(roots[0].Name, "\r\n") {
			t.Fatal("unbounded/unsanitized host display name")
		}
	}
}

func TestRootsExposeSharedImmutableHostInventory(t *testing.T) {
	root := privateRoot(t)
	input := []Root{root}
	c := New(input, Options{})
	input[0].Workspace = "/changed-input"
	inventory := c.Roots()
	if len(inventory) != 1 || inventory[0] != root {
		t.Fatal("shared inventory lost registered metadata")
	}
	inventory[0].Path = "/changed-output"
	if c.Roots()[0] != root {
		t.Fatal("consumer mutated trusted collector registration")
	}
}

func TestRegistrationDistinguishesWorkspaceFromActivityOnly(t *testing.T) {
	cwd := t.TempDir()
	exact := filepath.Join(cwd, "activity-only")
	roots, err := Register([]string{cwd}, []string{exact}, cwd, "")
	if err != nil || len(roots) != 2 || roots[0].Kind != WorkspaceRegistration || roots[1].Kind != ActivityRegistration {
		t.Fatal(roots, err)
	}
	env, err := Register(nil, nil, cwd, exact)
	if err != nil || env[0].Kind != WorkspaceRegistration || env[0].Workspace != cwd || env[0].Path != exact {
		t.Fatal(env, err)
	}
	duplicate, err := Register([]string{cwd}, []string{filepath.Join(cwd, RelativeRoot)}, cwd, "")
	if err != nil || len(duplicate) != 1 || duplicate[0].Kind != WorkspaceRegistration {
		t.Fatal("activity registration downgraded explicit workspace", duplicate, err)
	}
}
