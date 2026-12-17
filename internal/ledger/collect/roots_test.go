package collect

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

func TestHistoryRootsSetupsDiscovered(t *testing.T) {
	w := tempDir(t)
	for _, p := range []string{
		filepath.Join(w, ".yolo", "setups", "alpha", "home", "claude", "projects"),
		filepath.Join(w, ".yolo", "setups", "beta", "home", "pi", "agent", "sessions"),
		filepath.Join(w, ".yolo", "setups", "beta", "home", "pi", "agent", "work-control"),
		filepath.Join(w, ".yolo", "unified-home", ".claude", "projects"),
	} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got := HistoryRoots([]string{w}, map[string][]string{"claude": {"/native/c"}, "pi": {"/native/p"}})
	want := []Root{
		{filepath.Join(w, ".yolo/home/claude/projects"), event.Claude, w, w, ""},
		{filepath.Join(w, ".yolo/unified-home/.claude/projects"), event.Claude, w, w, ""},
		{filepath.Join(w, ".yolo/setups/alpha/home/claude/projects"), event.Claude, w, w, ""},
		{filepath.Join(w, ".yolo/home/pi/agent/sessions"), event.Pi, w, w, ""},
		{filepath.Join(w, ".yolo/unified-home/.pi/agent/sessions"), event.Pi, w, w, ""},
		{filepath.Join(w, ".yolo/setups/beta/home/pi/agent/sessions"), event.Pi, w, w, ""},
		{filepath.Join(w, ".yolo/home/pi/agent/work-control"), event.Pi, w, w, LayoutWorkControl},
		{filepath.Join(w, ".yolo/unified-home/.pi/agent/work-control"), event.Pi, w, w, LayoutWorkControl},
		{filepath.Join(w, ".yolo/setups/beta/home/pi/agent/work-control"), event.Pi, w, w, LayoutWorkControl},
		{filepath.Join(w, ".yolo/home/gemini/antigravity-cli/brain"), event.Antigravity, w, w, ""},
		{filepath.Join(w, ".yolo/unified-home/.gemini/antigravity-cli/brain"), event.Antigravity, w, w, ""},
		{filepath.Join(w, ".yolo/home/gemini/antigravity/brain"), event.Antigravity, w, w, ""},
		{filepath.Join(w, ".yolo/unified-home/.gemini/antigravity/brain"), event.Antigravity, w, w, ""},
		{"/native/c", event.Claude, "", "/native/c", ""},
		{"/native/p", event.Pi, "", "/native/p", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("roots:\n got %+v\nwant %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("root %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestHistoryRoots_AntigravityJailRoots(t *testing.T) {
	w := tempDir(t)
	setupCLI := filepath.Join(w, ".yolo", "setups", "gamma", "home", "gemini", "antigravity-cli", "brain")
	setupApp := filepath.Join(w, ".yolo", "setups", "gamma", "home", "gemini", "antigravity", "brain")
	for _, p := range []string{setupCLI, setupApp} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got := HistoryRoots([]string{w}, map[string][]string{"antigravity": {"/native/agy"}})
	var agy []Root
	for _, r := range got {
		if r.Harness == event.Antigravity {
			agy = append(agy, r)
		}
	}
	want := []Root{
		{filepath.Join(w, ".yolo/home/gemini/antigravity-cli/brain"), event.Antigravity, w, w, ""},
		{filepath.Join(w, ".yolo/unified-home/.gemini/antigravity-cli/brain"), event.Antigravity, w, w, ""},
		{setupCLI, event.Antigravity, w, w, ""},
		{filepath.Join(w, ".yolo/home/gemini/antigravity/brain"), event.Antigravity, w, w, ""},
		{filepath.Join(w, ".yolo/unified-home/.gemini/antigravity/brain"), event.Antigravity, w, w, ""},
		{setupApp, event.Antigravity, w, w, ""},
		{"/native/agy", event.Antigravity, "", "/native/agy", ""},
	}
	if len(agy) != len(want) {
		t.Fatalf("antigravity roots:\n got %+v\nwant %+v", agy, want)
	}
	for i := range want {
		if agy[i] != want[i] {
			t.Fatalf("root %d: got %+v want %+v", i, agy[i], want[i])
		}
	}
}

func TestSetupRootRead(t *testing.T) {
	w := tempDir(t)
	root := filepath.Join(w, ".yolo", "setups", "alpha", "home", "claude", "projects")
	tree := ledgertest.WriteClaudeTree(t, root, t0)
	s := newFakeStore()
	mustSync(t, New(opts(s, rootsOf(w))))
	cur, ok := s.cursorAt(tree.Main)
	if !ok || cur.Workspace != w || cur.Root != root {
		t.Fatalf("setup root not read: %+v", cur)
	}
}

// A jail restart moves a setup's history under .yolo/unified-home and leaves a
// symlink behind whose target exists only inside the jail.
func TestUnifiedHomeMoveKeepsCursor(t *testing.T) {
	w := tempDir(t)
	old := filepath.Join(w, ".yolo", "setups", "alpha", "home", "claude", "projects")
	tree := ledgertest.WriteClaudeTree(t, old, t0)
	s := newFakeStore()
	c := New(opts(s, rootsOf(w)))
	mustSync(t, c)
	before, ok := s.cursorAt(tree.Main)
	if !ok || before.Consumed == 0 {
		t.Fatalf("setup root not read: %+v", before)
	}

	unified := filepath.Join(w, ".yolo", "unified-home", ".claude", "projects")
	if err := os.MkdirAll(filepath.Dir(unified), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, unified); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/workspace/.yolo/unified-home/.claude/projects", old); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(unified, filepath.Base(tree.Project), filepath.Base(tree.Main))
	ledgertest.Append(t, moved, ledgertest.ClaudeLines(tree.Session, "", "/placeholder", ledgertest.Resp{
		ID: "msg_after_move", Model: "claude-fable-5-2", At: t0.Add(time.Hour), Blocks: 1, Input: 1, Output: 1, Terminal: true,
	})...)
	// The build that did not know the unified home marked the file gone; the next
	// build starts from that stored state.
	if _, err := s.MarkGone(context.Background(), []int64{before.ID}); err != nil {
		t.Fatal(err)
	}
	mustSync(t, New(opts(s, rootsOf(w))))

	after, ok := s.cursorAt(moved)
	if !ok {
		t.Fatalf("moved file not tracked at %s", moved)
	}
	if after.ID != before.ID || after.State != ledger.Current || after.Consumed <= before.Consumed || after.Root != unified {
		t.Fatalf("cursor after move: %+v (before %+v)", after, before)
	}
}

// A root that is still there but cannot be resolved is a reading failure, not a deletion.
func TestUnresolvableRootIsErrorNotGone(t *testing.T) {
	w := tempDir(t)
	root := filepath.Join(w, ".yolo", "setups", "alpha", "home", "claude", "projects")
	tree := ledgertest.WriteClaudeTree(t, root, t0)
	s := newFakeStore()
	c := New(opts(s, rootsOf(w)))
	mustSync(t, c)

	if err := os.Rename(root, filepath.Join(w, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent-jail-path/projects", root); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	cur, ok := s.cursorAt(tree.Main)
	if !ok || cur.State != ledger.Errored || cur.ErrorCode != codeRootUnresolved {
		t.Fatalf("file under an unresolvable root: %+v", cur)
	}

	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	mustSync(t, c)
	if cur, _ := s.cursorAt(tree.Main); cur.State != ledger.Gone {
		t.Fatalf("file under a removed root: %+v", cur)
	}
}

func TestSymlinkedRootOutsideBaseNotRead(t *testing.T) {
	w := tempDir(t)
	outside := tempDir(t)
	ledgertest.WriteClaudeTree(t, outside, t0)
	home := filepath.Join(w, ".yolo", "home", "claude")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "projects")); err != nil {
		t.Fatal(err)
	}
	s := newFakeStore()
	o := newOpener()
	op := opts(s, rootsOf(w))
	op.Open = o.Open
	mustSync(t, New(op))
	if o.total() != 0 || s.commitCount() != 0 {
		t.Fatalf("outside root read: opens=%d commits=%d", o.total(), s.commitCount())
	}
}

func TestSymlinksInsideRootNotFollowed(t *testing.T) {
	w := tempDir(t)
	outside := tempDir(t)
	tree := ledgertest.WriteClaudeTree(t, outside, t0)
	proj := filepath.Join(claudeRoot(w), "-linked")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tree.Main, filepath.Join(proj, filepath.Base(tree.Main))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tree.Project, filepath.Join(claudeRoot(w), "-linked-dir")); err != nil {
		t.Fatal(err)
	}
	s := newFakeStore()
	o := newOpener()
	op := opts(s, rootsOf(w))
	op.Open = o.Open
	mustSync(t, New(op))
	if o.total() != 0 {
		t.Fatalf("symlink followed: %v", o.count)
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		p, base string
		want    bool
	}{
		{"/a/b", "/a", true},
		{"/a", "/a", true},
		{"/ab", "/a", false},
		{"/a/../b", "/a", false},
		{"/", "/a", false},
	}
	for _, tc := range cases {
		if got := within(filepath.Clean(tc.p), tc.base); got != tc.want {
			t.Errorf("within(%q, %q) = %v", tc.p, tc.base, got)
		}
	}
}
