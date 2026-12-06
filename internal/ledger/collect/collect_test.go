package collect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

// fakeStore is an in-memory Store: max-merged facts, Trap 5 no-op cursors, counted commits.
type fakeStore struct {
	mu       sync.Mutex
	next     int64
	cursors  map[int64]ledger.Cursor
	facts    map[string][6]int64
	sidecars map[int64]event.Sidecar
	commits  int
	batches  []ledger.Batch
	applyErr func(n int) error // n counts Apply calls from 1
	onApply  func(b ledger.Batch)
	applies  int
	reprice  int64
	reprices int
	onStep   func() // called by Apply and Reprice
	log      []string
}

func newFakeStore() *fakeStore {
	return &fakeStore{cursors: map[int64]ledger.Cursor{}, facts: map[string][6]int64{}, sidecars: map[int64]event.Sidecar{}}
}

func val(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

func (s *fakeStore) Apply(ctx context.Context, b ledger.Batch) (ledger.Applied, error) {
	s.mu.Lock()
	s.applies++
	n := s.applies
	hook, errf := s.onApply, s.applyErr
	s.mu.Unlock()
	if hook != nil {
		hook(b)
	}
	if s.onStep != nil {
		s.onStep()
	}
	if errf != nil {
		if err := errf(n); err != nil {
			return ledger.Applied{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.Cursor.ID == 0 {
		return ledger.Applied{}, errors.New("ledger-write-failed")
	}
	facts := 0
	for _, l := range b.Lines {
		for _, r := range l.Responses {
			k := fmt.Sprintf("%s|%s", r.Run.Session, r.ID)
			old, ok := s.facts[k]
			t := r.Tokens
			nv := [6]int64{val(t.Input), val(t.Output), val(t.CacheRead), val(t.CacheWrite5m), val(t.CacheWrite1h), val(t.CacheWriteUnsplit)}
			if ok {
				for i := range nv {
					nv[i] = max(nv[i], old[i])
				}
			}
			if !ok || nv != old {
				facts++
			}
			s.facts[k] = nv
		}
	}
	if b.Sidecar != nil {
		s.sidecars[b.Cursor.ID] = *b.Sidecar
	}
	cur := b.Cursor
	if old := s.cursors[cur.ID]; old.Workspace != "" {
		cur.Workspace = old.Workspace
	}
	s.cursors[cur.ID] = cur
	s.batches = append(s.batches, b)
	s.log = append(s.log, b.Cursor.Path)
	s.commits++
	return ledger.Applied{Generation: int64(s.commits), Facts: facts}, nil
}

// ApplyAll applies batches one by one, each counted as its own commit, and stops at the first failure.
func (s *fakeStore) ApplyAll(ctx context.Context, bs []ledger.Batch) ([]ledger.Applied, error) {
	var out []ledger.Applied
	for _, b := range bs {
		a, err := s.Apply(ctx, b)
		if err != nil {
			return out, err
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *fakeStore) Cursors(ctx context.Context) ([]ledger.Cursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ledger.Cursor
	for _, c := range s.cursors {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *fakeStore) PutCursor(ctx context.Context, c ledger.Cursor) (ledger.Cursor, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.ID == 0 {
		for id, o := range s.cursors {
			if o.Dev == c.Dev && o.Ino == c.Ino {
				c.ID = id
			}
		}
	}
	if c.ID == 0 {
		s.next++
		c.ID = s.next
		s.cursors[c.ID] = c
		s.commits++
		return c, true, nil
	}
	o := s.cursors[c.ID]
	if o.Workspace != "" {
		c.Workspace = o.Workspace
	}
	if o.State == c.State && o.Dev == c.Dev && o.Ino == c.Ino && o.Size == c.Size && o.Consumed == c.Consumed &&
		bytes.Equal(o.HeadHash, c.HeadHash) && o.HeadLen == c.HeadLen && o.Workspace == c.Workspace {
		return o, false, nil
	}
	s.cursors[c.ID] = c
	s.commits++
	return c, true, nil
}

func (s *fakeStore) MarkGone(ctx context.Context, ids []int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, id := range ids {
		if c := s.cursors[id]; c.State != ledger.Gone {
			c.State = ledger.Gone
			s.cursors[id] = c
			changed = true
		}
	}
	if changed {
		s.commits++
	}
	return int64(s.commits), nil
}

func (s *fakeStore) MarkError(ctx context.Context, id int64, code string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.cursors[id]; c.State != ledger.Errored || c.ErrorCode != code {
		c.State, c.ErrorCode = ledger.Errored, code
		s.cursors[id] = c
		s.commits++
	}
	return int64(s.commits), nil
}

func (s *fakeStore) RepriceRemaining(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reprice, nil
}

func (s *fakeStore) Reprice(ctx context.Context, limit int) (int64, error) {
	if s.onStep != nil {
		s.onStep()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, "reprice")
	s.reprices++
	s.reprice = max(0, s.reprice-int64(limit))
	s.commits++
	return s.reprice, nil
}

func (s *fakeStore) commitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commits
}

func (s *fakeStore) factsCopy() map[string][6]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string][6]int64, len(s.facts))
	for k, v := range s.facts {
		out[k] = v
	}
	return out
}

func (s *fakeStore) cursorAt(path string) (ledger.Cursor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cursors {
		if c.Path == path {
			return c, true
		}
	}
	return ledger.Cursor{}, false
}

// opener counts opens per path.
type opener struct {
	mu    sync.Mutex
	count map[string]int
}

func newOpener() *opener { return &opener{count: map[string]int{}} }

func (o *opener) Open(p string) (*os.File, error) {
	o.mu.Lock()
	o.count[p]++
	o.mu.Unlock()
	return openNoFollow(p)
}

func (o *opener) total() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, v := range o.count {
		n += v
	}
	return n
}

func (o *opener) of(p string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.count[p]
}

// workspace makes a registered workspace with a Claude tree and a pi tree in its jail home.
type ws struct {
	dir    string
	claude ledgertest.Tree
	piPar  string
	piKid  string
}

func tempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func claudeRoot(w string) string { return filepath.Join(w, ".yolo", "home", "claude", "projects") }
func piRoot(w string) string     { return filepath.Join(w, ".yolo", "home", "pi", "agent", "sessions") }

func newWS(t *testing.T, at time.Time) ws {
	t.Helper()
	d := tempDir(t)
	w := ws{dir: d}
	w.claude = ledgertest.WriteClaudeTree(t, claudeRoot(d), at)
	w.piPar, w.piKid = ledgertest.WritePiTree(t, piRoot(d), at)
	return w
}

func opts(s Store, roots func() []Root) Options {
	return Options{
		Store: s, Roots: roots,
		NewWatcher: func() (Watcher, error) { return nil, errors.New("no watch in tests") },
	}
}

func rootsOf(workspaces ...string) func() []Root {
	return func() []Root { return HistoryRoots(workspaces, nil) }
}

func mustSync(t *testing.T, c *Collector) SyncResult {
	t.Helper()
	res, err := c.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return res
}

var t0 = time.Now().Add(-time.Hour).UTC().Truncate(time.Second)

func TestSyncTwiceCommitsNothing(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	res := mustSync(t, New(opts(s, rootsOf(w.dir))))
	if res.FilesRead == 0 || res.FactsChanged == 0 || res.Behind != 0 {
		t.Fatalf("first sync read nothing: %+v", res)
	}
	commits := s.commitCount()
	o := newOpener()
	op := opts(s, rootsOf(w.dir))
	op.Open = o.Open
	res = mustSync(t, New(op))
	if got := s.commitCount() - commits; got != 0 {
		t.Fatalf("second sync committed %d times", got)
	}
	if o.total() != 0 || res.BytesRead != 0 || res.FilesRead != 0 {
		t.Fatalf("second sync touched contents: opens=%d %+v", o.total(), res)
	}
}

func TestAppendReadsOnlyAppendedBytes(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	o := newOpener()
	op := opts(s, rootsOf(w.dir))
	op.Open = o.Open
	c := New(op)
	mustSync(t, c)
	before := s.commitCount()
	main := w.claude.Main
	fi, err := os.Stat(main)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() <= headMax {
		t.Fatalf("fixture main transcript too short for the head check: %d", fi.Size())
	}
	lines := ledgertest.ClaudeLines(w.claude.Session, "", "/placeholder/project", ledgertest.Resp{
		ID: "msg_appended", Model: "claude-fable-5-2", At: t0.Add(time.Minute), Blocks: 2, Input: 5, Output: 7, Terminal: true,
	})
	ledgertest.Append(t, main, lines...)
	var appended int64
	for _, l := range lines {
		appended += int64(len(l)) + 1
	}
	opensBefore, totalBefore := o.of(main), o.total()
	headBefore := c.headBytes.Load()
	res := mustSync(t, c)
	if res.BytesRead != appended {
		t.Fatalf("step read %d bytes, appended %d", res.BytesRead, appended)
	}
	if got := c.headBytes.Load() - headBefore; got != headMax {
		t.Fatalf("head check read %d bytes, want %d", got, headMax)
	}
	if got := o.of(main) - opensBefore; got != 2 {
		t.Fatalf("main opened %d times, want head check plus one step", got)
	}
	if o.total()-totalBefore != 2 {
		t.Fatalf("other files opened: %v", o.count)
	}
	if res.FilesRead != 1 || s.commitCount()-before != 1 {
		t.Fatalf("want one file and one commit: %+v commits=%d", res, s.commitCount()-before)
	}
	if _, ok := s.factsCopy()[w.claude.Session+"|msg_appended"]; !ok {
		t.Fatal("appended response missing")
	}
}

func TestTruncateRereadIdentical(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	c := New(opts(s, rootsOf(w.dir)))
	mustSync(t, c)
	want := s.factsCopy()
	full, err := os.ReadFile(w.claude.Main)
	if err != nil {
		t.Fatal(err)
	}
	cut := bytes.IndexByte(full, '\n') + 1

	// shrink in place, then regrow: same inode, read again from 0
	if err := os.WriteFile(w.claude.Main, full[:cut], 0o600); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	if err := os.WriteFile(w.claude.Main, full, 0o600); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	// a new inode at the same path
	tmp := w.claude.Main + ".tmp"
	if err := os.WriteFile(tmp, full, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, w.claude.Main); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)

	if got := s.factsCopy(); !equalFacts(got, want) {
		t.Fatalf("facts changed after re-read:\n got %v\nwant %v", got, want)
	}
	resets := 0
	s.mu.Lock()
	for _, b := range s.batches {
		if b.Reset {
			resets++
			if b.Cursor.Skips != (ledger.Skips{}) && b.Cursor.Consumed == 0 {
				t.Fatalf("reset batch kept skips: %+v", b.Cursor.Skips)
			}
		}
	}
	s.mu.Unlock()
	if resets != 2 {
		t.Fatalf("want 2 reset batches (shrink, new inode), got %d", resets)
	}
	cur, ok := s.cursorAt(w.claude.Main)
	if !ok || cur.Consumed != int64(len(full)) || cur.State != ledger.Current {
		t.Fatalf("cursor after re-read: %+v", cur)
	}
	if mustSync(t, c).FilesRead != 0 {
		t.Fatal("re-read file read again with no change")
	}
}

func equalFacts(a, b map[string][6]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestTwoAliasesOneFile(t *testing.T) {
	w := newWS(t, t0)
	native := tempDir(t)
	proj := filepath.Join(native, "-alias-project")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(proj, filepath.Base(w.claude.Main))
	if err := os.Link(w.claude.Main, alias); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	s := newFakeStore()
	roots := func() []Root {
		return HistoryRoots([]string{w.dir}, map[string][]string{"claude": {native}})
	}
	mustSync(t, New(opts(s, roots)))
	if _, ok := s.cursorAt(alias); ok {
		t.Fatal("native alias tracked separately")
	}
	cur, ok := s.cursorAt(w.claude.Main)
	if !ok || cur.Workspace != w.dir {
		t.Fatalf("jail alias not preferred: %+v", cur)
	}
	single := newFakeStore()
	mustSync(t, New(opts(single, rootsOf(w.dir))))
	if !equalFacts(s.factsCopy(), single.factsCopy()) {
		t.Fatal("aliases changed the facts")
	}
}

func TestPartialTrailingLine(t *testing.T) {
	d := tempDir(t)
	path := filepath.Join(claudeRoot(d), "-p", "00000000-0000-4000-8000-0000000000aa.jsonl")
	r := func(id string) [][]byte {
		return ledgertest.ClaudeLines("00000000-0000-4000-8000-0000000000aa", "", "/placeholder/project",
			ledgertest.Resp{ID: id, Model: "claude-fable-5-2", At: t0, Input: 1, Output: 2, Terminal: true})
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	ledgertest.Append(t, path, r("msg_a")...)
	second := r("msg_b")[0]
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	half := len(second) / 2
	if _, err := f.Write(second[:half]); err != nil {
		t.Fatal(err)
	}
	s := newFakeStore()
	c := New(opts(s, rootsOf(d)))
	mustSync(t, c)
	cur, _ := s.cursorAt(path)
	first, _ := os.ReadFile(path)
	if want := int64(bytes.IndexByte(first, '\n') + 1); cur.Consumed != want || cur.State != ledger.Current {
		t.Fatalf("partial line consumed: %+v want consumed %d", cur, want)
	}
	if len(s.factsCopy()) != 1 {
		t.Fatalf("facts before completion: %v", s.factsCopy())
	}
	if _, err := f.Write(append(second[half:], '\n')); err != nil {
		t.Fatal(err)
	}
	f.Close()
	mustSync(t, c)
	if len(s.factsCopy()) != 2 {
		t.Fatalf("completed line not read: %v", s.factsCopy())
	}
}

func TestOversizeLineSkipped(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 65 MiB")
	}
	d := tempDir(t)
	sid := "00000000-0000-4000-8000-0000000000bb"
	path := filepath.Join(claudeRoot(d), "-p", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	resp := func(id string) []byte {
		return ledgertest.ClaudeLines(sid, "", "/placeholder/project",
			ledgertest.Resp{ID: id, Model: "claude-fable-5-2", At: t0, Input: 1, Output: 2, Terminal: true})[0]
	}
	ledgertest.Append(t, path, resp("msg_before"), ledgertest.Noise(sid, 65<<20), resp("msg_after"))
	s := newFakeStore()
	mustSync(t, New(opts(s, rootsOf(d))))
	cur, _ := s.cursorAt(path)
	fi, _ := os.Stat(path)
	if cur.Skips.Oversize != 1 || cur.Consumed != fi.Size() {
		t.Fatalf("oversize line: %+v size %d", cur, fi.Size())
	}
	facts := s.factsCopy()
	if len(facts) != 2 {
		t.Fatalf("lines around the oversize one: %v", facts)
	}
}

func TestLongLineUnderLimitRead(t *testing.T) {
	d := tempDir(t)
	sid := "00000000-0000-4000-8000-0000000000cc"
	path := filepath.Join(claudeRoot(d), "-p", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	launch := ledgertest.ClaudeLaunch(sid, "", t0, "toolu_long", "sonnet", "general-purpose", "low", StepBytes+(1<<20))
	ledgertest.Append(t, path, launch)
	s := newFakeStore()
	mustSync(t, New(opts(s, rootsOf(d))))
	cur, _ := s.cursorAt(path)
	if cur.Consumed != int64(len(launch)+1) || cur.Skips.Oversize != 0 {
		t.Fatalf("long line: %+v", cur)
	}
	if len(s.factsCopy()) != 1 {
		t.Fatalf("long line's response missing: %v", s.factsCopy())
	}
}

func TestPiSkipsArtifactsAndReadsRecapByItsOwnShape(t *testing.T) {
	d := tempDir(t)
	parent, child := ledgertest.WritePiTree(t, piRoot(d), t0)
	recap := parent + ".recap-usage.jsonl"
	s := newFakeStore()
	o := newOpener()
	op := opts(s, rootsOf(d))
	op.Open = o.Open
	mustSync(t, New(op))
	for p := range o.count {
		if p != parent && p != child && p != recap {
			t.Fatalf("opened %s", p)
		}
	}
	curs, _ := s.Cursors(context.Background())
	if len(curs) != 3 {
		t.Fatalf("want 3 pi cursors, got %+v", curs)
	}
	if rc, _ := s.cursorAt(recap); rc.Skips.Other != 1 || rc.Session != "" {
		t.Fatalf("recap cursor: %+v", rc)
	}
	pc, _ := s.cursorAt(parent)
	cc, _ := s.cursorAt(child)
	if pc.Session != "11111111-1111-4111-8111-111111111111" || pc.Subagent {
		t.Fatalf("parent cursor: %+v", pc)
	}
	if cc.Session != "22222222-2222-4222-8222-222222222222" || !cc.Subagent {
		t.Fatalf("child cursor: %+v", cc)
	}
	for k := range s.factsCopy() {
		if bytes.Contains([]byte(k), []byte("x1")) {
			t.Fatalf("artifact row read: %s", k)
		}
	}
}

func TestSidecars(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	c := New(opts(s, rootsOf(w.dir)))
	mustSync(t, c)
	if len(s.sidecars) != len(w.claude.Agents) {
		t.Fatalf("sidecars applied: %d", len(s.sidecars))
	}
	var meta string
	for id, p := range w.claude.Agents {
		meta = filepath.Join(filepath.Dir(p), "agent-"+id+".meta.json")
		break
	}
	if err := os.WriteFile(meta, bytes.Repeat([]byte{' '}, SidecarMax+1), 0o600); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	cur, _ := s.cursorAt(meta)
	if cur.State != ledger.Errored || cur.ErrorCode != codeSidecarLarge {
		t.Fatalf("large sidecar: %+v", cur)
	}
}

func TestGoneKeepsFacts(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	c := New(opts(s, rootsOf(w.dir)))
	mustSync(t, c)
	facts := s.factsCopy()
	if err := os.Remove(w.claude.Main); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	cur, _ := s.cursorAt(w.claude.Main)
	if cur.State != ledger.Gone {
		t.Fatalf("removed file: %+v", cur)
	}
	if !equalFacts(facts, s.factsCopy()) {
		t.Fatal("gone changed facts")
	}
}

func TestUnreadableFileIsError(t *testing.T) {
	w := newWS(t, t0)
	s := newFakeStore()
	failing := w.claude.Main
	op := opts(s, rootsOf(w.dir))
	op.Open = func(p string) (*os.File, error) {
		if p == failing {
			return nil, os.ErrPermission
		}
		return openNoFollow(p)
	}
	res := mustSync(t, New(op))
	cur, _ := s.cursorAt(failing)
	if cur.State != ledger.Errored || cur.ErrorCode != codeUnreadable {
		t.Fatalf("unreadable: %+v", cur)
	}
	if res.FilesRead == 0 {
		t.Fatal("other files not read")
	}
}

func TestNativeLabels(t *testing.T) {
	cases := []struct {
		name       string
		workspaces []string
		want       string
	}{
		{"registered workspace holds cwd", []string{"/elsewhere", "/placeholder"}, "/placeholder"},
		{"no workspace holds cwd", []string{"/elsewhere"}, "-placeholder-project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			native := tempDir(t)
			tree := ledgertest.WriteClaudeTree(t, native, t0)
			s := newFakeStore()
			op := opts(s, func() []Root { return HistoryRoots(nil, map[string][]string{"claude": {native}}) })
			op.Workspaces = func() []string { return tc.workspaces }
			mustSync(t, New(op))
			paths := append([]string{tree.Main}, values(tree.Agents)...)
			for id, p := range tree.Agents {
				paths = append(paths, filepath.Join(filepath.Dir(p), "agent-"+id+".meta.json"))
			}
			for _, p := range paths {
				if cur, _ := s.cursorAt(p); cur.Workspace != tc.want {
					t.Fatalf("%s labeled %q", filepath.Base(p), cur.Workspace)
				}
			}
		})
	}
}

func values(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func TestKillMidBacklogResumeFake(t *testing.T) {
	old := time.Now().Add(-72 * time.Hour)
	build := func(t *testing.T) []string {
		var dirs []string
		for range 4 {
			d := tempDir(t)
			ledgertest.WriteClaudeTree(t, claudeRoot(d), old)
			ledgertest.WritePiTree(t, piRoot(d), old)
			backdate(t, d, old)
			dirs = append(dirs, d)
		}
		return dirs
	}
	ref := newFakeStore()
	refDir := build(t)
	mustSync(t, New(opts(ref, rootsOf(refDir...))))

	d := build(t)
	s := newFakeStore()
	ctx, cancel := context.WithCancel(context.Background())
	s.applyErr = func(n int) error {
		switch n {
		case 3:
			return errors.New("ledger-disk-full")
		case 6:
			cancel()
		}
		return nil
	}
	if r, err := New(opts(s, rootsOf(d...))).Sync(context.Background()); err == nil || codeOf(err) != "ledger-disk-full" {
		t.Fatalf("injected failure: %v %+v applies=%d", err, r, s.applies)
	}
	s.mu.Lock()
	s.applies = 0
	s.applyErr = func(n int) error {
		if n == 6 {
			cancel()
		}
		return nil
	}
	s.mu.Unlock()
	res, err := New(opts(s, rootsOf(d...))).Sync(ctx)
	if !errors.Is(err, context.Canceled) || res.Behind == 0 {
		t.Fatalf("cancel mid-backlog: %v %+v", err, res)
	}
	s.mu.Lock()
	s.applyErr = nil
	s.mu.Unlock()
	mustSync(t, New(opts(s, rootsOf(d...))))
	if len(ref.factsCopy()) == 0 || !equalFacts(ref.factsCopy(), s.factsCopy()) {
		t.Fatal("resumed totals differ from an uninterrupted run")
	}
}

// backdate sets every file and directory under d to at.
func backdate(t *testing.T, d string, at time.Time) {
	t.Helper()
	err := filepath.Walk(d, func(p string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLiveIsReadingBeforeFirstScan(t *testing.T) {
	c := New(Options{})
	if got := c.Live(); got.Phase == nil || *got.Phase != "reading" {
		t.Fatalf("phase before the first scan = %v, want reading", got.Phase)
	}
}
