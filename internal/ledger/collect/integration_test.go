package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// ready runs f and reports false if it panicked because a store or reader method is still a stub.
func ready(f func()) (ok bool, msg string) {
	defer func() {
		if r := recover(); r != nil {
			s := fmt.Sprint(r)
			if !strings.Contains(s, "unimplemented") {
				panic(r)
			}
			ok, msg = false, s
		}
	}()
	f()
	return true, ""
}

func need(t *testing.T, what string, f func()) {
	t.Helper()
	if ok, msg := ready(f); !ok {
		t.Skipf("waiting on the real %s (%s); the coordinator re-runs this test", what, msg)
	}
}

func realState(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func catalog(t *testing.T) *price.Catalog {
	t.Helper()
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func openReal(t *testing.T, dir string) *ledger.Store {
	t.Helper()
	var s *ledger.Store
	var err error
	need(t, "store", func() { s, err = ledger.Open(context.Background(), dir, catalog(t)) })
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	return s
}

func openReader(t *testing.T, dir string) *ledger.Reader {
	t.Helper()
	var r *ledger.Reader
	var err error
	need(t, "reader", func() { r, err = ledger.OpenReadOnly(context.Background(), dir, catalog(t)) })
	if err != nil {
		t.Fatalf("ledger.OpenReadOnly: %v", err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

// interrupting wraps the real store and runs a hook before each Apply.
type interrupting struct {
	*ledger.Store
	mu   sync.Mutex
	n    int
	hook func(n int) error
}

func (s *interrupting) Apply(ctx context.Context, b ledger.Batch) (ledger.Applied, error) {
	s.mu.Lock()
	s.n++
	n := s.n
	s.mu.Unlock()
	if s.hook != nil {
		if err := s.hook(n); err != nil {
			return ledger.Applied{}, err
		}
	}
	return s.Store.Apply(ctx, b)
}

// ApplyAll runs the hook before each batch; when it fails, the batches before that one commit together.
func (s *interrupting) ApplyAll(ctx context.Context, bs []ledger.Batch) ([]ledger.Applied, error) {
	for i := range bs {
		s.mu.Lock()
		s.n++
		n := s.n
		s.mu.Unlock()
		if s.hook != nil {
			if err := s.hook(n); err != nil {
				out, aerr := s.Store.ApplyAll(ctx, bs[:i])
				if aerr != nil {
					return out, aerr
				}
				return out, err
			}
		}
	}
	return s.Store.ApplyAll(ctx, bs)
}

func syncReal(t *testing.T, ctx context.Context, s Store, roots func() []Root) (SyncResult, error) {
	t.Helper()
	var res SyncResult
	var err error
	need(t, "store", func() { res, err = New(opts(s, roots)).Sync(ctx) })
	return res, err
}

func backlogWorkspaces(t *testing.T, n int) []string {
	t.Helper()
	old := time.Now().Add(-72 * time.Hour).UTC().Truncate(time.Second)
	var dirs []string
	for range n {
		d := tempDir(t)
		ledgertest.WriteClaudeTree(t, claudeRoot(d), old)
		ledgertest.WritePiTree(t, piRoot(d), old)
		backdate(t, d, old)
		dirs = append(dirs, d)
	}
	return dirs
}

type sessionKey struct {
	h       event.Harness
	session string
}

var fixtureSessions = []sessionKey{
	{event.Claude, "00000000-0000-4000-8000-000000000001"},
	{event.Pi, "11111111-1111-4111-8111-111111111111"},
}

func totalsOf(t *testing.T, r *ledger.Reader) map[sessionKey]wire.Totals {
	t.Helper()
	out := map[sessionKey]wire.Totals{}
	for _, k := range fixtureSessions {
		var s wire.Session
		var err error
		need(t, "reader", func() { s, err = r.Session(context.Background(), wire.SessionQuery{Harness: k.h, Session: k.session}) })
		if err != nil {
			t.Fatalf("Session %v: %v", k, err)
		}
		out[k] = s.Totals
	}
	return out
}

func verifyOK(t *testing.T, r *ledger.Reader) {
	t.Helper()
	var v ledger.Verify
	var err error
	need(t, "reader", func() { v, err = r.Verify(context.Background()) })
	if err != nil || !v.OK {
		t.Fatalf("Verify: %v %+v", err, v)
	}
}

func TestKillMidBacklogResume(t *testing.T) {
	refDir := realState(t)
	ref := openReal(t, refDir)
	if _, err := syncReal(t, context.Background(), ref, rootsOf(backlogWorkspaces(t, 3)...)); err != nil {
		t.Fatalf("reference sync: %v", err)
	}
	ref.Close()

	dir := realState(t)
	roots := rootsOf(backlogWorkspaces(t, 3)...)
	st := &interrupting{Store: openReal(t, dir)}
	st.hook = func(n int) error {
		if n == 3 {
			return errors.New("ledger-disk-full")
		}
		return nil
	}
	if _, err := syncReal(t, context.Background(), st, roots); codeOf(err) != "ledger-disk-full" {
		t.Fatalf("injected failure: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.mu.Lock()
	st.n, st.hook = 0, func(n int) error {
		if n == 4 {
			cancel()
		}
		return nil
	}
	st.mu.Unlock()
	res, err := syncReal(t, ctx, st, roots)
	if !errors.Is(err, context.Canceled) || res.Behind == 0 {
		t.Fatalf("cancel mid-backlog: %v %+v", err, res)
	}
	st.Close()

	again := openReal(t, dir)
	if _, err := syncReal(t, context.Background(), again, roots); err != nil {
		t.Fatalf("resume: %v", err)
	}
	again.Close()

	refR, gotR := openReader(t, refDir), openReader(t, dir)
	want, got := totalsOf(t, refR), totalsOf(t, gotR)
	for k, w := range want {
		if !reflect.DeepEqual(got[k], w) {
			t.Fatalf("%v totals after resume:\n got %+v\nwant %+v", k, got[k], w)
		}
	}
	verifyOK(t, gotR)
}

type recountBucket struct {
	Responses    int64 `json:"responses"`
	Input        int64 `json:"input"`
	Output       int64 `json:"output"`
	CacheRead    int64 `json:"cacheRead"`
	CacheWrite5m int64 `json:"cacheWrite5m"`
	CacheWrite1h int64 `json:"cacheWrite1h"`
}

type recountRun struct {
	recountBucket
	Subscription recountBucket `json:"subscription"`
}

type recountResult struct {
	Runs []struct {
		AgentID *string    `json:"agentId"`
		Total   recountRun `json:"total"`
	} `json:"runs"`
}

func TestRecountParity(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "tools", "ledger_recount.py"))
	if err != nil {
		t.Fatal(err)
	}
	w := tempDir(t)
	tree := ledgertest.WriteClaudeTree(t, claudeRoot(w), t0)
	wf := filepath.Join(tree.Project, tree.Session, "subagents", "workflows", "wf_parity")
	appendFile(t, filepath.Join(wf, "agent-wfp.jsonl"), ledgertest.ClaudeLines(tree.Session, "wfp", "/w", ledgertest.Resp{
		ID: "msg_bdrk_wfp", Model: "claude-sonnet-5-5", Wire: "global.anthropic.claude-sonnet-5-5", At: t0, Blocks: 2,
		Input: 11, Output: 12, CacheRead: 13, CW5m: ptr64(14), CW1h: ptr64(0), Terminal: true})...)
	dir := realState(t)
	st := openReal(t, dir)
	if _, err := syncReal(t, context.Background(), st, rootsOf(w)); err != nil {
		t.Fatalf("sync: %v", err)
	}
	st.Close()

	out, err := exec.Command(py, "-I", script, "--projects-dir", tree.Project, "--session", tree.Session).Output()
	if err != nil {
		t.Fatalf("recount: %v", err)
	}
	var rc recountResult
	if err := json.Unmarshal(out, &rc); err != nil {
		t.Fatalf("recount JSON: %v", err)
	}
	r := openReader(t, dir)
	var sess wire.Session
	need(t, "reader", func() {
		sess, err = r.Session(context.Background(), wire.SessionQuery{Harness: event.Claude, Session: tree.Session})
	})
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	got := map[string]recountRun{}
	for _, run := range sess.Runs {
		id := ""
		if run.AgentID != nil {
			id = *run.AgentID
		}
		u := run.InRange
		sub := u.Subscription
		got[id] = recountRun{recountBucket{u.Responses, u.Tokens.Input, u.Tokens.Output, u.Tokens.CacheRead, u.Tokens.CacheWrite5m, u.Tokens.CacheWrite1h},
			recountBucket{sub.Responses, sub.Tokens.Input, sub.Tokens.Output, sub.Tokens.CacheRead, sub.Tokens.CacheWrite5m, sub.Tokens.CacheWrite1h}}
	}
	if len(got) != len(rc.Runs) {
		t.Fatalf("runs: ledger %d, recount %d", len(got), len(rc.Runs))
	}
	if got["wfp"].Responses != 1 {
		t.Errorf("workflow agent missing from the ledger: %+v", got["wfp"])
	}
	if got[""].Subscription.Responses == 0 || got[""].Responses == 0 {
		t.Errorf("fixture should mix channels in the coordinator: %+v", got[""])
	}
	for _, run := range rc.Runs {
		id := ""
		if run.AgentID != nil {
			id = *run.AgentID
		}
		if got[id] != run.Total {
			t.Errorf("run %q: ledger %+v, recount %+v", id, got[id], run.Total)
		}
	}
}

func TestSyncTwiceCommitsNothingRealStore(t *testing.T) {
	w := newWS(t, t0)
	dir := realState(t)
	st := openReal(t, dir)
	defer st.Close()
	if _, err := syncReal(t, context.Background(), st, rootsOf(w.dir)); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	g1, err := st.Generation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	o := newOpener()
	op := opts(st, rootsOf(w.dir))
	op.Open = o.Open
	var res SyncResult
	need(t, "store", func() { res, err = New(op).Sync(context.Background()) })
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	g2, err := st.Generation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if g2 != g1 || o.total() != 0 || res.BytesRead != 0 {
		t.Fatalf("second sync: generation %d -> %d, opens %d, %+v", g1, g2, o.total(), res)
	}
	curs, err := st.Cursors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range curs {
		if c.State != ledger.Current {
			t.Fatalf("%s is %s after sync", filepath.Base(c.Path), c.State)
		}
	}
}

func ptr64(v int64) *int64 { return &v }
