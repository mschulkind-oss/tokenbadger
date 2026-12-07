package collect

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

// The write-volume harness drives the collector the way Run does after a debounce: some files
// grow, then one pass rescans those paths and reads them. It counts SQLite commits and WAL
// frames (one 4 KiB page each) written per appended response. A read transaction held open
// from a truncated WAL pins every frame, so nothing is checkpointed or overwritten while the
// workload runs and the whole WAL can be parsed afterwards.

const (
	walHeader      = 32
	walFrameHeader = 24
	// autoCheckpoint is SQLite's default wal_autocheckpoint, in frames; the harness uses it to
	// estimate the database-file writes the checkpoints would add.
	autoCheckpoint = 1000
)

type walFrame struct {
	page   uint32
	commit bool
}

// readWAL returns the frames of the current WAL generation, in order.
func readWAL(t *testing.T, path string) (pageSize int, frames []walFrame) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < walHeader {
		return 0, nil
	}
	pageSize = int(binary.BigEndian.Uint32(b[8:12]))
	salt1, salt2 := binary.BigEndian.Uint32(b[16:20]), binary.BigEndian.Uint32(b[20:24])
	for off := walHeader; off+walFrameHeader+pageSize <= len(b); off += walFrameHeader + pageSize {
		h := b[off : off+walFrameHeader]
		if binary.BigEndian.Uint32(h[8:12]) != salt1 || binary.BigEndian.Uint32(h[12:16]) != salt2 {
			break
		}
		frames = append(frames, walFrame{page: binary.BigEndian.Uint32(h[0:4]), commit: binary.BigEndian.Uint32(h[4:8]) != 0})
	}
	return pageSize, frames
}

// writeStats is what one workload wrote.
type writeStats struct {
	responses  int
	commits    int
	frames     int
	checkpoint int // pages a checkpoint every autoCheckpoint frames would copy to the database file
	pageSize   int
	byTree     map[string]int // frames per table or index
}

func (w writeStats) bytes() int64 {
	return int64(w.frames)*int64(walFrameHeader+w.pageSize) + int64(w.checkpoint)*int64(w.pageSize)
}

func (w writeStats) String() string {
	r := float64(w.responses)
	var b strings.Builder
	fmt.Fprintf(&b, "responses %d  commits %d (%.2f/response)  wal frames %d (%.1f/response, %.1f/commit)  "+
		"checkpoint pages %d  bytes/response %.0f\n", w.responses, w.commits, float64(w.commits)/r, w.frames,
		float64(w.frames)/r, float64(w.frames)/float64(max(w.commits, 1)), w.checkpoint, float64(w.bytes())/r)
	names := make([]string, 0, len(w.byTree))
	for n := range w.byTree {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return w.byTree[names[i]] > w.byTree[names[j]] })
	for _, n := range names {
		fmt.Fprintf(&b, "  %-22s %6d frames  %5.1f/commit\n", n, w.byTree[n], float64(w.byTree[n])/float64(max(w.commits, 1)))
	}
	return b.String()
}

// pin truncates the WAL and holds a read transaction on the empty WAL until the returned func runs.
func pin(t *testing.T, dbPath string) (release func()) {
	t.Helper()
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var busy, logN, ckpt int
	if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logN, &ckpt); err != nil || busy != 0 {
		t.Fatalf("truncate: busy=%d %v", busy, err)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM meta`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return func() { tx.Rollback(); db.Close() }
}

// pageOwners maps each page number to the table or index that owns it now.
func pageOwners(t *testing.T, dbPath string) map[uint32]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(`SELECT name, pageno FROM dbstat`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	out := map[uint32]string{}
	for rs.Next() {
		var name string
		var p uint32
		if err := rs.Scan(&name, &p); err != nil {
			t.Fatal(err)
		}
		out[p] = name
	}
	return out
}

func analyze(t *testing.T, dbPath string, responses int) writeStats {
	t.Helper()
	ps, frames := readWAL(t, dbPath+"-wal")
	owners := pageOwners(t, dbPath)
	st := writeStats{responses: responses, frames: len(frames), pageSize: ps, byTree: map[string]int{}}
	distinct := map[uint32]bool{}
	since := 0
	for _, f := range frames {
		distinct[f.page] = true
		since++
		name := owners[f.page]
		switch {
		case f.page == 1:
			name = "(header page)"
		case name == "":
			name = "(free or reused)"
		}
		st.byTree[name]++
		if f.commit {
			st.commits++
			if since >= autoCheckpoint {
				st.checkpoint += len(distinct)
				distinct, since = map[uint32]bool{}, 0
			}
		}
	}
	st.checkpoint += len(distinct)
	return st
}

const (
	activeFiles   = 20
	workloadTicks = 60
	touchEvery    = 6 // a file starts a response on one pass in six and finishes it on the next
)

func activeSession(i int) string { return fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", i) }

// activeResponse renders response n of file i: two content blocks, then a third and a tool result.
func activeResponse(i, n int, at time.Time) (first, rest [][]byte) {
	sum := sha256.Sum256([]byte(fmt.Sprint(i, "/", n)))
	lines := ledgertest.ClaudeLines(activeSession(i), "", "/placeholder/project", ledgertest.Resp{
		ID: fmt.Sprintf("msg_%x", sum[:12]), Model: "claude-fable-5-2", Wire: "global.anthropic.claude-fable-5-2",
		Tier: "standard", At: at, Blocks: 3, Input: 3, Output: 400, CacheRead: 90000, CW5m: ptr64(0), CW1h: ptr64(1200),
		Terminal: true,
	})
	return lines[:2], append(lines[2:], ledgertest.Noise(activeSession(i), 600))
}

// activeLedger is one ledger the workload feeds.
type activeLedger struct {
	state string
	store *ledger.Store
	c     *Collector
}

// activeWorkload writes activeFiles transcripts, preloads each ledger with preloadN older facts,
// syncs them all, then runs workloadTicks passes on every ledger in lockstep. On each pass a
// file whose turn it is appends the first two lines of a response, and the file that started
// one on the previous pass appends the rest, so most responses are read in two steps as they
// are when a transcript grows block by block. wrap gives each ledger the Store its collector
// writes through; with measure set, the WAL of the first ledger is pinned during the passes and
// its write stats are returned.
func activeWorkload(t *testing.T, preloadN int, measure bool, wrap ...func(*ledger.Store) Store) (writeStats, []activeLedger) {
	t.Helper()
	ctx := context.Background()
	d := tempDir(t)
	project := filepath.Join(claudeRoot(d), "-placeholder-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-10 * time.Minute).UTC().Truncate(time.Minute)
	paths := make([]string, activeFiles)
	for i := range paths {
		paths[i] = filepath.Join(project, activeSession(i)+".jsonl")
		first, rest := activeResponse(i, 0, base)
		ledgertest.Append(t, paths[i], append(first, rest...)...)
	}
	ls := make([]activeLedger, len(wrap))
	for i, w := range wrap {
		l := &ls[i]
		l.state = realState(t)
		l.store = openReal(t, l.state)
		t.Cleanup(func() { l.store.Close() })
		preload(t, l.store, d, base, preloadN)
		var s Store = l.store
		if w != nil {
			s = w(l.store)
		}
		l.c = New(opts(s, rootsOf(d)))
		mustSync(t, l.c)
	}
	release := func() {}
	if measure {
		release = pin(t, filepath.Join(ls[0].state, ledger.FileName))
	}
	responses := 0
	open := map[int][][]byte{}
	for tick := 1; tick <= workloadTicks+1; tick++ {
		at := base.Add(time.Duration(tick) * 2 * time.Second)
		var changed []string
		for i, p := range paths {
			var lines [][]byte
			if rest, ok := open[i]; ok {
				lines = rest
				delete(open, i)
			}
			if tick <= workloadTicks && (i+tick)%touchEvery == 0 {
				first, rest := activeResponse(i, tick, at)
				lines = append(lines, first...)
				open[i] = rest
				responses++
			}
			if len(lines) > 0 {
				ledgertest.Append(t, p, lines...)
				changed = append(changed, p)
			}
		}
		for _, l := range ls {
			err := l.c.pass(ctx, func(ctx context.Context) error {
				_, err := l.c.scanPaths(ctx, changed)
				return err
			}, nil)
			if err != nil {
				t.Fatalf("pass %d: %v", tick, err)
			}
		}
	}
	release()
	if !measure {
		return writeStats{responses: responses}, ls
	}
	return analyze(t, filepath.Join(ls[0].state, ledger.FileName), responses), ls
}

// preloadFacts sizes the ledger so its tables and indexes span many pages, as a long-lived one does.
const preloadFacts = 40000

// preload stores n older facts in workspace through cursors of files that do not exist.
func preload(t *testing.T, s *ledger.Store, workspace string, before time.Time, n int) {
	t.Helper()
	if n == 0 {
		return
	}
	ctx := context.Background()
	curs := map[string]ledger.Cursor{}
	var ino uint64
	for fc, lines := range ledgertest.MillionBatches(n, max(n/250, 1), 1, before.Add(-time.Duration(n)*time.Second)) {
		k := fc.Session + "/" + fc.Agent
		c, ok := curs[k]
		if !ok {
			ino++
			stored, _, err := s.PutCursor(ctx, ledger.Cursor{Dev: 1 << 40, Ino: ino, Path: "/preload/" + k + ".jsonl",
				Root: "/preload", Workspace: workspace, Harness: fc.Harness, Kind: ledger.Transcript, State: ledger.Current,
				Session: fc.Session, Agent: fc.Agent, Subagent: fc.Subagent})
			if err != nil {
				t.Fatal(err)
			}
			c = stored
		}
		c.Consumed += int64(len(lines))
		c.Size = c.Consumed
		if _, err := s.Apply(ctx, ledger.Batch{Cursor: c, Lines: lines}); err != nil {
			t.Fatal(err)
		}
		curs[k] = c
	}
}

// stepwise commits every batch in its own transaction, as the collector did before coalescing.
type stepwise struct{ *ledger.Store }

func (s stepwise) ApplyAll(ctx context.Context, bs []ledger.Batch) ([]ledger.Applied, error) {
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

func asStepwise(s *ledger.Store) Store { return stepwise{s} }

// Bounds for the write-volume guard. Before coalescing this workload took 2 commits and about
// 29 WAL frames per response; with it, one commit per pass and about 6 frames per response.
const (
	maxFramesPerResponse = 10
	workloadPasses       = workloadTicks + 1
)

// TestWriteVolumeActiveFiles is the write-volume harness and its regression guard: it logs commits,
// WAL frames and the frames each table or index took, and bounds commits and frames per response.
func TestWriteVolumeActiveFiles(t *testing.T) {
	st, _ := activeWorkload(t, preloadFacts, true, nil)
	t.Logf("%d active files, a response started on one in %d per pass:\n%s", activeFiles, touchEvery, st)
	if st.commits > workloadPasses {
		t.Errorf("%d commits for %d passes: steps are not coalesced", st.commits, workloadPasses)
	}
	if got := float64(st.frames) / float64(st.responses); got > maxFramesPerResponse {
		t.Errorf("%.1f WAL frames per response, want at most %d", got, maxFramesPerResponse)
	}
}

// TestWriteVolumeStepwiseBaseline logs the same workload committed one step at a time, for comparison.
func TestWriteVolumeStepwiseBaseline(t *testing.T) {
	if os.Getenv("LEDGER_WRITES") != "1" {
		t.Skip("set LEDGER_WRITES=1")
	}
	st, _ := activeWorkload(t, preloadFacts, true, asStepwise)
	t.Logf("stepwise, %d active files, a response started on one in %d per pass:\n%s", activeFiles, touchEvery, st)
}

// dumpLedger lists every row of every table, sorted, without the meta rows that count or time commits.
func dumpLedger(t *testing.T, state string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(state, ledger.FileName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tables []string
	rs, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rs.Next() {
		var n string
		if err := rs.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rs.Close()
	out := map[string][]string{}
	for _, tb := range tables {
		q := `SELECT * FROM ` + tb
		switch tb {
		case "meta":
			q += ` WHERE key NOT IN ('generation', 'last_commit_ms', 'created_ms')`
		case "fact_price_history":
			// recorded_at_ms records the wall-clock commit instant, like meta.last_commit_ms.
			q = `SELECT id, fact_id, catalog_revision, priced, cost_pico, reason, rate_id, route, route_assumed, duration_inferred, long_context FROM fact_price_history`
		}
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out[tb] = append(out[tb], fmt.Sprintf("%v", vals))
		}
		rows.Close()
		sort.Strings(out[tb])
	}
	return out
}

func generation(t *testing.T, s *ledger.Store) int64 {
	t.Helper()
	g, err := s.Generation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestCoalescedEqualsStepwise feeds the same appends to a coalescing collector and to one that
// commits every step alone; every row of every table must be the same, and both must verify.
func TestCoalescedEqualsStepwise(t *testing.T) {
	_, ls := activeWorkload(t, 2000, false, nil, asStepwise)
	coalesced, single := dumpLedger(t, ls[0].state), dumpLedger(t, ls[1].state)
	tables := map[string]bool{}
	for tb := range single {
		tables[tb] = true
	}
	for tb := range coalesced {
		tables[tb] = true
	}
	for tb := range tables {
		if !slices.Equal(coalesced[tb], single[tb]) {
			t.Errorf("table %s differs: coalesced %d rows, stepwise %d rows", tb, len(coalesced[tb]), len(single[tb]))
		}
	}
	if len(coalesced["facts"]) == 0 {
		t.Fatal("no facts")
	}
	for _, l := range ls {
		verifyOK(t, openReader(t, l.state))
	}
	if gc, gs := generation(t, ls[0].store), generation(t, ls[1].store); gc >= gs {
		t.Errorf("generation: coalesced %d, stepwise %d; want fewer commits coalesced", gc, gs)
	}
}
