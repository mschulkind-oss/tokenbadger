package collect

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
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

func TestHistoryRootsWithConfig_ExtraSubHomesAndResolver(t *testing.T) {
	w := tempDir(t)
	home := tempDir(t)
	t.Setenv("HOME", home)

	sub := ".local/state/tillr/agy-home/.gemini/antigravity-cli"
	nativeSubBrain := filepath.Join(home, sub, "brain")
	wsSubBrain := filepath.Join(w, ".yolo", "unified-home", sub, "brain")
	resolvedHost := filepath.Join(tempDir(t), "resolved-agy-cli")
	resolvedBrain := filepath.Join(resolvedHost, "brain")
	for _, p := range []string{nativeSubBrain, wsSubBrain, resolvedBrain} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Removed .yolo/durable/agent-homes/* must NOT be discovered.
	removed := filepath.Join(w, ".yolo", "durable", "agent-homes", "tillr", ".gemini", "antigravity-cli", "brain")
	if err := os.MkdirAll(removed, 0o700); err != nil {
		t.Fatal(err)
	}

	script := filepath.Join(tempDir(t), "resolver.sh")
	body := `#!/bin/sh
cat <<EOF
{"schema_version":1,"paths":[{"workspace":"` + w + `","home_rel":"` + sub + `","host_path":"` + resolvedHost + `"}]}
EOF
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.CollectorConfig{
		HomePathResolvers: []string{script},
		ExtraSubHomes:     []string{sub},
	}
	got := HistoryRootsWithConfig([]string{w}, nil, cfg)
	have := map[Root]bool{}
	for _, r := range got {
		have[r] = true
	}
	for _, want := range []Root{
		{wsSubBrain, event.Antigravity, w, w, ""},
		{nativeSubBrain, event.Antigravity, "", filepath.Join(home, sub), ""},
		{resolvedBrain, event.Antigravity, w, resolvedHost, ""},
	} {
		if !have[want] {
			t.Fatalf("missing root %+v in %+v", want, got)
		}
	}
	if have[Root{removed, event.Antigravity, w, w, ""}] {
		t.Fatalf("removed agent-homes root must not be discovered")
	}
}

func TestResolvedSubHomeDedupWithUnifiedHome(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(tempDir(t), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	s, err := ledger.Open(ctx, dir, catalog(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	w := tempDir(t)
	t.Setenv("HOME", filepath.Join(tempDir(t), "empty-home"))
	convID := "a5e2bd54-2351-49d5-842c-3910d42c8610"
	lines := `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-16T18:05:45Z","content":"Model Selection from None to Gemini 4 Argon (Medium). No need to comment."}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:46Z","input_tokens":100,"cache_read_tokens":500,"output_tokens":40}` + "\n"

	unifiedBrain := filepath.Join(w, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain")
	resolvedHost := filepath.Join(tempDir(t), "resolved-agy-cli")
	resolvedBrain := filepath.Join(resolvedHost, "brain")
	for _, brain := range []string{unifiedBrain, resolvedBrain} {
		logDir := filepath.Join(brain, convID, ".system_generated", "logs")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(lines), 0o600); err != nil {
			t.Fatalf("write transcript: %v", err)
		}
	}

	sub := ".local/state/tillr/agy-home/.gemini/antigravity-cli"
	script := filepath.Join(tempDir(t), "resolver.sh")
	body := `#!/bin/sh
cat <<EOF
{"schema_version":1,"paths":[{"workspace":"` + w + `","home_rel":"` + sub + `","host_path":"` + resolvedHost + `"}]}
EOF
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.CollectorConfig{
		HomePathResolvers: []string{script},
		ExtraSubHomes:     []string{sub},
	}

	c := New(opts(s, func() []Root { return HistoryRootsWithConfig([]string{w}, nil, cfg) }))
	mustSync(t, c)

	got := ledgerRows(t, dir, `SELECT f.harness, f.response_id, r.session_id, f.input, f.cache_read, f.output FROM facts f JOIN runs r ON r.id = f.run_id`)
	want := "antigravity|" + convID + ":step:1|" + convID + "|100|500|40"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("expected 1 deduplicated fact, got %v (want %q)", got, want)
	}
}
