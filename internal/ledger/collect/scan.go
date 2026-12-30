package collect

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

const (
	maxDepth = 8

	headMax           = 4096
	piArtifact        = "subagent-artifacts"
	piRecap           = ".recap-usage.jsonl"
	piAutoMode        = "-pi-automode.jsonl"
	piForks           = "forks"
	piNestedDir       = "session"
	cloudUsageDir     = ".cloud-usage"
	cloudUsageV2      = "claude-v2"
	claudeWorkflows   = "workflows"
	claudeWorkflowRun = "wf_"
	wcSessionName     = "session-name.jsonl"
	wcItemJudge       = "item-judge.jsonl"

	codeUnreadable   = "source-unreadable"
	codeOutsideRoot  = "source-outside-root"
	codeSidecarLarge = "sidecar-too-large"
	// codeRootUnresolved marks a file whose root is still present but cannot be
	// resolved inside its base, such as a symlink whose target is missing.
	codeRootUnresolved = "root-unresolved"
)

var uuidRE = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

type devIno struct{ dev, ino uint64 }

// found is one history file seen by a walk.
type found struct {
	path     string
	root     *activeRoot
	kind     ledger.FileKind
	session  string
	agent    string
	subagent bool
	project  string // first path component under the root
	id       devIno
	size     int64
	mtime    int64
	statErr  bool
}

func statIDs(fi fs.FileInfo) (devIno, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return devIno{}, false
	}
	return devIno{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert // Dev is int32 on darwin
}

// descend reports whether a directory at rel (components under the root) is walked.
func descend(ar *activeRoot, rel []string) bool {
	d := len(rel)
	if d == 0 {
		return true
	}
	if d >= maxDepth {
		return false
	}
	name := rel[d-1]
	if ar.Layout == LayoutWorkControl {
		return d == 1
	}
	switch ar.Harness {
	case event.Claude:
		if rel[0] == cloudUsageDir {
			return d == 1 || (d == 2 && name == cloudUsageV2)
		}
		switch d {
		case 1, 2:
			return true
		case 3:
			return name == "subagents"
		case 4:
			return rel[2] == "subagents" && name == claudeWorkflows
		case 5:
			return rel[2] == "subagents" && rel[3] == claudeWorkflows && strings.HasPrefix(name, claudeWorkflowRun)
		}
		return false
	case event.Pi:
		if name == piArtifact {
			return false
		}
		switch d {
		case 1, 2, 3:
			return true
		case 4:
			return strings.HasPrefix(name, "run-") || rel[2] == piForks
		case 5:
			return strings.HasPrefix(rel[3], "run-") && name == piNestedDir
		case 6:
			return strings.HasPrefix(rel[3], "run-") && rel[4] == piNestedDir
		case 7:
			return strings.HasPrefix(rel[3], "run-") && rel[4] == piNestedDir && strings.HasPrefix(name, "run-")
		}
	case event.Antigravity:
		switch d {
		case 1:
			return true
		case 2:
			return name == ".system_generated"
		case 3:
			return name == "logs"
		}
		return false
	}
	return false
}

// tracked file sources by path, with the session prefix a pi fork's response ids take from its parent.
func sourceOf(ar *activeRoot, rel []string) (src event.Source, idPrefix string) {
	if len(rel) == 0 {
		return event.SourceHistory, ""
	}
	name := rel[len(rel)-1]
	switch {
	case ar.Layout == LayoutWorkControl:
		return event.SourceWorkControl, ""
	case ar.Harness == event.Claude && rel[0] == cloudUsageDir:
		return event.SourceCloudUsage, ""
	case ar.Harness == event.Pi && len(rel) == 2 && strings.HasSuffix(name, piAutoMode):
		return event.SourceAutoMode, ""
	case ar.Harness == event.Pi && len(rel) == 2 && strings.HasSuffix(name, piRecap):
		return event.SourceRecap, ""
	case ar.Harness == event.Pi && len(rel) == 5 && rel[2] == piForks:
		if m := uuidRE.FindAllString(rel[1], -1); len(m) > 0 {
			return event.SourceHistory, m[len(m)-1]
		}
	}
	return event.SourceHistory, ""
}

// classify maps a file's components under its root to a tracked file, or reports false.
func classify(ar *activeRoot, rel []string) (kind ledger.FileKind, session, agent string, subagent, ok bool) {
	name := rel[len(rel)-1]
	if ar.Layout == LayoutWorkControl {
		if len(rel) == 2 && (name == wcSessionName || name == wcItemJudge) {
			return ledger.Transcript, "", "", false, true
		}
		return "", "", "", false, false
	}
	switch ar.Harness {
	case event.Claude:
		if rel[0] == cloudUsageDir {
			if len(rel) == 3 && rel[1] == cloudUsageV2 && strings.HasSuffix(name, ".jsonl") {
				return ledger.Transcript, "", "", false, true
			}
			return "", "", "", false, false
		}
		sub := len(rel) == 4 && rel[2] == "subagents" ||
			len(rel) == 6 && rel[2] == "subagents" && rel[3] == claudeWorkflows && strings.HasPrefix(rel[4], claudeWorkflowRun)
		switch {
		case len(rel) == 2 && strings.HasSuffix(name, ".jsonl") && len(name) > len(".jsonl"):
			return ledger.Transcript, strings.TrimSuffix(name, ".jsonl"), "", false, true
		case sub && strings.HasPrefix(name, "agent-"):
			if a, found := strings.CutSuffix(name[len("agent-"):], ".meta.json"); found && a != "" {
				return ledger.SidecarKind, rel[1], a, true, true
			}
			if a, found := strings.CutSuffix(name[len("agent-"):], ".jsonl"); found && a != "" {
				return ledger.Transcript, rel[1], a, true, true
			}
		}
	case event.Pi:
		for _, part := range rel {
			if part == piArtifact {
				return "", "", "", false, false
			}
		}
		switch {
		case len(rel) == 2 && strings.HasSuffix(name, ".jsonl"):
			return ledger.Transcript, "", "", false, true
		case len(rel) == 5 && strings.HasPrefix(rel[3], "run-") && name == "session.jsonl":
			return ledger.Transcript, "", "", false, true
		case len(rel) == 5 && rel[2] == piForks && strings.HasSuffix(name, ".jsonl"):
			return ledger.Transcript, "", "", false, true
		case len(rel) == 8 && strings.HasPrefix(rel[3], "run-") && rel[4] == piNestedDir &&
			strings.HasPrefix(rel[6], "run-") && name == "session.jsonl":
			return ledger.Transcript, "", "", false, true
		}
	case event.Antigravity:
		if len(rel) == 4 && rel[1] == ".system_generated" && rel[2] == "logs" && name == "transcript.jsonl" && rel[0] != "" {
			return ledger.Transcript, rel[0], "", false, true
		}
	}
	return "", "", "", false, false
}

// piFallbackSession is the last uuid in the path under the root, else the base name.
func piFallbackSession(rel []string) string {
	for i := len(rel) - 1; i >= 0; i-- {
		if m := uuidRE.FindAllString(rel[i], -1); len(m) > 0 {
			return m[len(m)-1]
		}
	}
	return strings.TrimSuffix(rel[len(rel)-1], ".jsonl")
}

// walkResult is what one walk saw.
type walkResult struct {
	files    []found
	dirs     []string
	unlisted []string // directories that failed to list; nothing under them is gone
	capped   int      // directories with more than maxDirEntries entries, listed in part
}

var errCapped = errors.New("directory-capped")

// maxDirEntries bounds the entries listed per directory; the rest are not walked.
var maxDirEntries = 20000

// readDir lists a directory's entries in name order; past maxDirEntries it keeps the last names, which
// are the newest for time-stamped names, and also reports errCapped.
func readDir(dir string) ([]fs.DirEntry, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries []fs.DirEntry
	capped := false
	keep := func() {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		if len(entries) > maxDirEntries {
			entries, capped = entries[len(entries)-maxDirEntries:], true
		}
	}
	for {
		chunk, err := f.ReadDir(1024)
		entries = append(entries, chunk...)
		if len(entries) >= 2*maxDirEntries {
			keep()
			entries = append([]fs.DirEntry(nil), entries...)
		}
		if errors.Is(err, io.EOF) || (err == nil && len(chunk) == 0) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	keep()
	if capped {
		return entries, errCapped
	}
	return entries, nil
}

// walk lists dir (at rel under ar) and below without following symlinks.
func walk(ar *activeRoot, dir string, rel []string, out *walkResult) {
	if !descend(ar, rel) {
		return
	}
	entries, err := readDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			out.unlisted = append(out.unlisted, dir)
		}
		if !errors.Is(err, errCapped) {
			return
		}
		out.capped++
	}
	out.dirs = append(out.dirs, dir)
	for _, e := range entries {
		name := e.Name()
		p := filepath.Join(dir, name)
		r := append(append([]string(nil), rel...), name)
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			continue
		case e.IsDir():
			walk(ar, p, r, out)
		case e.Type().IsRegular():
			if f, ok := newFound(ar, p, r, e.Info); ok {
				out.files = append(out.files, f)
			}
		}
	}
}

func newFound(ar *activeRoot, p string, rel []string, info func() (fs.FileInfo, error)) (found, bool) {
	kind, session, agent, sub, ok := classify(ar, rel)
	if !ok {
		return found{}, false
	}
	f := found{path: p, root: ar, kind: kind, session: session, agent: agent, subagent: sub, project: rel[0]}
	if ar.Harness == event.Pi {
		f.session = piFallbackSession(rel)
	}
	fi, err := info()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return found{}, false
		}
		f.statErr = true
		return f, true
	}
	if !fi.Mode().IsRegular() {
		return found{}, false
	}
	id, ok := statIDs(fi)
	if !ok {
		f.statErr = true
		return f, true
	}
	f.id, f.size, f.mtime = id, fi.Size(), fi.ModTime().UnixNano()
	return f, true
}

// relUnder splits p into components under the active root containing it.
func relUnder(roots []activeRoot, p string) (*activeRoot, []string) {
	for i := range roots {
		ar := &roots[i]
		if !within(p, ar.canon) {
			continue
		}
		rel, err := filepath.Rel(ar.canon, p)
		if err != nil {
			continue
		}
		if rel == "." {
			return ar, nil
		}
		return ar, strings.Split(rel, string(filepath.Separator))
	}
	return nil, nil
}

// preferred reports whether alias a beats alias b: a jail root first, then the smaller path.
func preferred(a, b *found) bool {
	aj, bj := a.root.Workspace != "", b.root.Workspace != ""
	if aj != bj {
		return aj
	}
	return a.path < b.path
}

// dedupe keeps one alias per dev:inode.
func dedupe(files []found) []found {
	best := map[devIno]int{}
	var out []found
	for _, f := range files {
		if f.statErr {
			out = append(out, f)
			continue
		}
		if i, ok := best[f.id]; ok {
			if preferred(&f, &out[i]) {
				out[i] = f
			}
			continue
		}
		best[f.id] = len(out)
		out = append(out, f)
	}
	return out
}

// headCheck hashes the cursor's head; it reports reset when the head no longer matches.
func (c *Collector) headCheck(t *tracked, size int64) (reset bool, hash []byte, hlen int64, err error) {
	f, err := c.open(t.cur.Path)
	if err != nil {
		return false, nil, 0, err
	}
	defer f.Close()
	if size < t.cur.HeadLen {
		return true, nil, 0, nil
	}
	n := t.cur.HeadLen
	if n < headMax && size > n {
		n = min(headMax, size)
	}
	buf := make([]byte, n)
	got, err := io.ReadFull(io.NewSectionReader(f, 0, n), buf)
	c.headBytes.Add(int64(got))
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return true, nil, 0, nil
		}
		return false, nil, 0, err
	}
	sum := sha256.Sum256(buf[:t.cur.HeadLen])
	if string(sum[:]) != string(t.cur.HeadHash) {
		return true, nil, 0, nil
	}
	if n != t.cur.HeadLen {
		s := sha256.Sum256(buf)
		return false, s[:], n, nil
	}
	return false, t.cur.HeadHash, n, nil
}

// scanFull walks every active root and reconciles all cursors.
func (c *Collector) scanFull(ctx context.Context) error {
	var unresolved map[string]bool
	c.roots, unresolved = resolveRoots(c.rootList())
	var res walkResult
	for i := range c.roots {
		walk(&c.roots[i], c.roots[i].canon, nil, &res)
	}
	c.lastDirs = res.dirs
	c.res.DirsCapped = int64(res.capped)
	if err := c.commit(ctx); err != nil {
		return err
	}
	if cs, ok := c.store.(interface {
		SetDirsCapped(context.Context, int64) (int64, error)
	}); ok {
		if _, err := cs.SetDirsCapped(ctx, c.res.DirsCapped); err != nil {
			return err
		}
	}
	files := c.knownFirst(dedupe(res.files))
	seen := map[int64]bool{}
	for i := range files {
		id, err := c.reconcile(ctx, &files[i], true)
		if err != nil {
			return err
		}
		if id != 0 {
			seen[id] = true
		}
	}
	var gone, unread []int64
	for id, t := range c.files {
		if seen[id] || t.cur.State == ledger.Gone {
			continue
		}
		if underAny(t.cur.Path, res.unlisted) {
			continue
		}
		if unresolved[t.cur.Root] {
			unread = append(unread, id)
			continue
		}
		gone = append(gone, id)
	}
	sort.Slice(unread, func(i, j int) bool { return unread[i] < unread[j] })
	for _, id := range unread {
		t := c.files[id]
		if t.cur.State == ledger.Errored && t.cur.ErrorCode == codeRootUnresolved {
			continue
		}
		if err := c.markError(ctx, t, codeRootUnresolved); err != nil {
			return err
		}
	}
	return c.markGone(ctx, gone)
}

// scanPaths rescans only the given changed paths.
func (c *Collector) scanPaths(ctx context.Context, paths []string) ([]string, error) {
	var res walkResult
	var gone []int64
	for _, p := range paths {
		p = filepath.Clean(p)
		ar, rel := relUnder(c.roots, p)
		if ar == nil {
			continue
		}
		fi, err := os.Lstat(p)
		switch {
		case err != nil && errors.Is(err, fs.ErrNotExist):
			for id, t := range c.files {
				if t.cur.State != ledger.Gone && (t.cur.Path == p || within(t.cur.Path, p)) {
					gone = append(gone, id)
				}
			}
		case err != nil:
			if id, ok := c.byPath[p]; ok {
				if err := c.markError(ctx, c.files[id], codeUnreadable); err != nil {
					return nil, err
				}
			}
		case fi.IsDir():
			walk(ar, p, rel, &res)
		case fi.Mode().IsRegular() && len(rel) > 0:
			if f, ok := newFound(ar, p, rel, func() (fs.FileInfo, error) { return fi, nil }); ok {
				res.files = append(res.files, f)
			}
		}
	}
	files := c.knownFirst(dedupe(res.files))
	seen := make(map[int64]bool, len(files))
	for i := range files {
		id, err := c.reconcile(ctx, &files[i], false)
		if err != nil {
			return nil, err
		}
		seen[id] = true
	}
	if len(gone) > 0 && len(seen) > 0 {
		filtered := gone[:0]
		for _, id := range gone {
			if !seen[id] {
				filtered = append(filtered, id)
			}
		}
		gone = filtered
	}
	return res.dirs, c.markGone(ctx, gone)
}

// knownFirst orders files whose dev:inode is tracked before the rest, so a rename is seen before a replacement.
func (c *Collector) knownFirst(files []found) []found {
	sort.SliceStable(files, func(i, j int) bool {
		_, a := c.byKey[files[i].id]
		_, b := c.byKey[files[j].id]
		return a && !b
	})
	return files
}

func underAny(p string, dirs []string) bool {
	for _, d := range dirs {
		if within(p, d) {
			return true
		}
	}
	return false
}

func (c *Collector) markGone(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if err := c.commit(ctx); err != nil {
		return err
	}
	if _, err := c.store.MarkGone(ctx, ids); err != nil {
		return err
	}
	for _, id := range ids {
		if t := c.files[id]; t != nil {
			t.cur.State = ledger.Gone
			t.work = false
		}
	}
	return nil
}

func (c *Collector) markError(ctx context.Context, t *tracked, code string) error {
	if t == nil || t.cur.ID == 0 {
		return nil
	}
	if err := c.commit(ctx); err != nil {
		return err
	}
	if _, err := c.store.MarkError(ctx, t.cur.ID, code); err != nil {
		return err
	}
	t.cur.State, t.cur.ErrorCode, t.work = ledger.Errored, code, false
	return nil
}

// reconcile compares one seen file with its cursor and records the work it needs.
func (c *Collector) reconcile(ctx context.Context, f *found, full bool) (int64, error) {
	if f.statErr {
		id := c.byPath[f.path]
		if id == 0 {
			return 0, nil
		}
		return id, c.markError(ctx, c.files[id], codeUnreadable)
	}
	t := c.lookup(f.id)
	reclass := false
	if t != nil {
		reclass = t.cur.Harness != f.root.Harness || t.cur.Kind != f.kind
		if t.cur.Path != f.path {
			move := full
			if !full {
				old := found{path: t.cur.Path, root: c.rootFor(t.cur.Path)}
				move = old.root == nil || preferred(f, &old) || !stillSame(old.path, f.id)
			}
			if move {
				delete(c.byPath, t.cur.Path)
				t.cur.Path, t.cur.Root = f.path, f.root.Path
				c.byPath[f.path] = t.cur.ID
				t.dirty = true
			} else if reclass {
				// Live alias at old path still owns this inode; do not reclassify from a non-preferred alias.
				reclass = false
			}
		}
	}
	newInode := false
	if t == nil {
		if id, ok := c.byPath[f.path]; ok {
			t = c.files[id]
			newInode = true
			reclass = t.cur.Harness != f.root.Harness || t.cur.Kind != f.kind
		}
	}
	if t == nil {
		return c.discover(ctx, f)
	}
	if reclass {
		c.reclassify(t, f)
	}
	c.attach(t)
	return t.cur.ID, c.compare(ctx, t, f, newInode, reclass, full)
}

// reclassify resets a cursor whose stored (Harness, Kind) disagrees with the
// currently discovered file (OS inode reuse across roots, or recovery of an
// already-persisted misclassified row) so it is re-ingested from byte 0 under
// its true harness, kind, workspace, and session/agent metadata.
func (c *Collector) reclassify(t *tracked, f *found) {
	if t.cur.Path != f.path {
		delete(c.byPath, t.cur.Path)
		c.byPath[f.path] = t.cur.ID
	}
	delete(c.byKey, devIno{t.cur.Dev, t.cur.Ino})
	c.byKey[f.id] = t.cur.ID

	t.cur.Dev, t.cur.Ino = f.id.dev, f.id.ino
	t.cur.Path, t.cur.Root = f.path, f.root.Path
	t.cur.Workspace = f.root.Workspace
	t.cur.Harness = f.root.Harness
	t.cur.Kind = f.kind
	t.cur.Session = f.session
	if f.root.Harness == event.Pi {
		t.cur.Session = ""
	}
	t.cur.Agent = f.agent
	t.cur.Subagent = f.subagent
	t.cur.Consumed, t.cur.HeadHash, t.cur.HeadLen = 0, nil, 0
	t.cur.Skips, t.cur.Carried = ledger.Skips{}, event.Carried{}
	t.cur.ErrorCode = ""
	t.reset = true
	t.dirty = true
}

func stillSame(p string, id devIno) bool {
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	got, ok := statIDs(fi)
	return ok && got == id
}

func (c *Collector) rootFor(p string) *activeRoot {
	ar, _ := relUnder(c.roots, p)
	return ar
}

// discover stores a cursor for a new file.
func (c *Collector) discover(ctx context.Context, f *found) (int64, error) {
	cur := ledger.Cursor{
		Dev: f.id.dev, Ino: f.id.ino, Path: f.path, Root: f.root.Path,
		Workspace: f.root.Workspace, Harness: f.root.Harness, Kind: f.kind,
		Size: f.size, MtimeNS: f.mtime, State: ledger.Behind,
		Session: f.session, Agent: f.agent, Subagent: f.subagent,
	}
	if f.root.Harness == event.Pi {
		cur.Session = ""
	}
	work := true
	switch {
	case f.kind == ledger.SidecarKind && f.size > SidecarMax:
		cur.State, cur.ErrorCode, work = ledger.Errored, codeSidecarLarge, false
	case f.kind == ledger.Transcript && f.size == 0:
		cur.State, work = ledger.Current, false
	}
	if err := c.commit(ctx); err != nil {
		return 0, err
	}
	stored, _, err := c.store.PutCursor(ctx, cur)
	if err != nil {
		return 0, err
	}
	if stored.ID == 0 {
		return 0, errNoID
	}
	t := &tracked{cur: stored, work: work, mtime: f.mtime}
	c.add(t)
	c.attach(t)
	return t.cur.ID, nil
}

var errNoID = errors.New("ledger-write-failed")

// compare applies design §4.2's transitions to a tracked file.
func (c *Collector) compare(ctx context.Context, t *tracked, f *found, newInode, reclass, full bool) error {
	t.mtime = f.mtime
	cur := t.cur
	changed := reclass || newInode || cur.Dev != f.id.dev || cur.Ino != f.id.ino || cur.Size != f.size || cur.MtimeNS != f.mtime
	retry := cur.State == ledger.Gone || (cur.State == ledger.Errored && full)
	if f.kind == ledger.SidecarKind {
		if !changed && !retry && cur.State != ledger.Behind {
			return nil
		}
		if f.size > SidecarMax {
			return c.markError(ctx, t, codeSidecarLarge)
		}
		if newInode || reclass {
			delete(c.byKey, devIno{cur.Dev, cur.Ino})
			t.cur.Dev, t.cur.Ino = f.id.dev, f.id.ino
			c.byKey[f.id] = t.cur.ID
		}
		t.work = true
		return nil
	}
	if !changed && !retry {
		if cur.State == ledger.Behind {
			t.work = true
		}
		return t.flush(ctx, c, false)
	}
	reset := reclass || newInode || cur.Dev != f.id.dev || cur.Ino != f.id.ino || f.size < cur.Consumed
	hash, hlen := cur.HeadHash, cur.HeadLen
	if !reset && cur.HeadLen > 0 {
		r, h, n, err := c.headCheck(t, f.size)
		if err != nil {
			return c.markError(ctx, t, codeUnreadable)
		}
		reset, hash, hlen = r, h, n
	}
	if reset {
		delete(c.byKey, devIno{cur.Dev, cur.Ino})
		c.byKey[f.id] = t.cur.ID
		cur.Consumed, hash, hlen, cur.Skips = 0, nil, 0, ledger.Skips{} // step clears the carried model of a read from byte 0
		if cur.Harness == event.Pi {
			cur.Session, cur.Subagent = "", false
		}
		t.reset = true
	}
	cur.Dev, cur.Ino, cur.Size, cur.MtimeNS = f.id.dev, f.id.ino, f.size, f.mtime
	cur.HeadHash, cur.HeadLen, cur.ErrorCode = hash, hlen, ""
	t.work = f.size > cur.Consumed
	cur.State = ledger.Current
	if t.work {
		cur.State = ledger.Behind
	}
	t.cur = cur
	t.dirty = true
	return t.flush(ctx, c, t.work && c.isRecent(t))
}
