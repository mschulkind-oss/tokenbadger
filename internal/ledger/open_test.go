package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func TestOpenCreatesPrivateLedger(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	path := filepath.Join(dir, FileName)
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(p), err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", filepath.Base(p), st.Mode().Perm())
		}
	}
	var app, ver int64
	if err := s.db.QueryRow(`PRAGMA application_id`).Scan(&app); err != nil || app != ApplicationID {
		t.Errorf("application_id %x %v", app, err)
	}
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != SchemaVersion {
		t.Errorf("user_version %d %v", ver, err)
	}
	if got := q1(t, s, `SELECT value FROM meta WHERE key = 'catalog_revision'`); got != embedded(t).Revision() {
		t.Errorf("catalog revision %s", got)
	}
	if gen(t, s) != 0 {
		t.Errorf("generation %d", gen(t, s))
	}
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s", ""), id: "m", model: fable, at: t0, out: ip(1)}.ev()))
	g := gen(t, s)
	s.Close()

	// Reopening keeps the data.
	s2 := openAt(t, dir, embedded(t))
	if gen(t, s2) != g {
		t.Errorf("reopen generation %d want %d", gen(t, s2), g)
	}
	r, err := OpenReadOnly(ctx, dir, embedded(t))
	if err != nil {
		t.Fatalf("read-only open: %v", err)
	}
	var n int
	if err := r.db.QueryRow(`SELECT count(*) FROM facts`).Scan(&n); err != nil || n != 1 {
		t.Errorf("reader facts %d %v", n, err)
	}
	if _, err := r.db.Exec(`DELETE FROM facts`); err == nil {
		t.Error("reader could write")
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
}

func TestOpenReadOnlyMissing(t *testing.T) {
	if _, err := OpenReadOnly(context.Background(), stateDir(t), embedded(t)); !errors.Is(err, ErrMissing) {
		t.Fatalf("err %v", err)
	}
}

func rawDB(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestOpenRefuses(t *testing.T) {
	ctx := context.Background()
	cat := embedded(t)

	t.Run("foreign application id", func(t *testing.T) {
		dir := stateDir(t)
		path := filepath.Join(dir, FileName)
		rawDB(t, path, `PRAGMA application_id = 1`, `CREATE TABLE x (a INTEGER)`)
		os.Chmod(path, 0o600)
		if _, err := Open(ctx, dir, cat); !errors.Is(err, ErrForeign) {
			t.Fatalf("writer: %v", err)
		}
		if _, err := OpenReadOnly(ctx, dir, cat); !errors.Is(err, ErrForeign) {
			t.Fatalf("reader: %v", err)
		}
	})

	t.Run("not a database", func(t *testing.T) {
		dir := stateDir(t)
		path := filepath.Join(dir, FileName)
		if err := os.WriteFile(path, []byte("this is not sqlite at all, not even close......................................................................................"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(ctx, dir, cat); !errors.Is(err, ErrForeign) {
			t.Fatalf("writer: %v", err)
		}
	})

	t.Run("newer schema", func(t *testing.T) {
		dir := stateDir(t)
		s, err := Open(ctx, dir, cat)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		rawDB(t, filepath.Join(dir, FileName), fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion+1))
		if _, err := Open(ctx, dir, cat); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("writer: %v", err)
		}
		if _, err := OpenReadOnly(ctx, dir, cat); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("reader: %v", err)
		}
	})

	t.Run("unsafe directory mode", func(t *testing.T) {
		dir := stateDir(t)
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(ctx, dir, cat); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("writer: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
			t.Errorf("ledger created in an unsafe directory: %v", err)
		}
		if _, err := OpenReadOnly(ctx, dir, cat); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("reader: %v", err)
		}
	})

	t.Run("unsafe file mode", func(t *testing.T) {
		dir := stateDir(t)
		s, err := Open(ctx, dir, cat)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		os.Chmod(filepath.Join(dir, FileName), 0o644)
		if _, err := Open(ctx, dir, cat); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("writer: %v", err)
		}
	})

	t.Run("query characters in path", func(t *testing.T) {
		base := stateDir(t)
		for _, name := range []string{"a?b", "a#b"} {
			dir := filepath.Join(base, name)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(ctx, dir, cat); !errors.Is(err, ErrUnsafe) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	t.Run("errors carry no path", func(t *testing.T) {
		dir := stateDir(t)
		os.Chmod(dir, 0o777)
		_, err := Open(ctx, dir, cat)
		if err == nil || err.Error() != ErrUnsafe.Error() {
			t.Errorf("error text %q", err)
		}
	})
}

// testCatalog has one model whose input rate is the given decimal per million tokens.
func testCatalog(t *testing.T, revision, input string) *price.Catalog {
	t.Helper()
	c, err := price.Load([]byte(fmt.Sprintf(`{"revision":%q,"per_tokens":1000000,"entries":[
	 {"model":"anthropic.claude-test-1","route":"global","tier":"standard","effective_from":null,"input":%q,
	  "output":"2","cache_read":"1","cache_write":{"5m":"1","1h":"2"},"long_context_threshold":null,"rate_id":"t"}]}`, revision, input)))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCatalogRevisionChangeAndReprice(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, testCatalog(t, "r1", "1"))
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s", "", false)
	k := claudeKey("s", "")
	var lines []event.Line
	for i := 0; i < 25; i++ {
		lines = append(lines, rl(rsp{run: k, id: fmt.Sprint("m", i), model: "claude-test-1", at: t0.Add(time.Duration(i) * 30 * time.Second), in: ip(1000), out: ip(10), terminal: true}.ev()))
	}
	lines = append(lines, rl(rsp{run: k, id: "unknown", model: "claude-nope-1", at: t0, out: ip(1)}.ev()))
	apply(t, s, c, lines...)
	checkFold(t, s)
	if n, err := s.RepriceRemaining(ctx); err != nil || n != 0 {
		t.Fatalf("remaining before change %d %v", n, err)
	}
	g := gen(t, s)
	s.Close()

	s = openAt(t, dir, testCatalog(t, "r2", "3"))
	if gen(t, s) != g {
		t.Errorf("revision update bumped the generation: %d -> %d", g, gen(t, s))
	}
	if got := q1(t, s, `SELECT value FROM meta WHERE key = 'catalog_revision'`); got != "r2" {
		t.Errorf("meta revision %s", got)
	}
	n, err := s.RepriceRemaining(ctx)
	if err != nil || n != 26 {
		t.Fatalf("remaining %d %v", n, err)
	}
	for steps := 0; n > 0; steps++ {
		if steps > 5 {
			t.Fatal("reprice does not converge")
		}
		before := n
		if n, err = s.Reprice(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if before-n != min(10, before) {
			t.Errorf("reprice step %d -> %d", before, n)
		}
		if steps == 0 {
			// The first batch takes what the old catalog could not price, then the most recently recorded facts.
			if got := q1(t, s, `SELECT group_concat(response_id, ' ') FROM (SELECT response_id FROM facts WHERE catalog_revision = 'r2' ORDER BY id)`); got != "m16 m17 m18 m19 m20 m21 m22 m23 m24 unknown" {
				t.Errorf("first repriced batch %s", got)
			}
		}
		checkFold(t, s)
	}
	if gen(t, s) <= g {
		t.Error("repricing did not bump the generation")
	}
	// 1000 input at 3, 10 output at 2, 100 cache read at 1, per million: in pico-dollars per response.
	per := int64(1000*3_000_000 + 10*2_000_000 + 100*1_000_000)
	if got := q1(t, s, `SELECT sum(cost_pico), count(DISTINCT catalog_revision), max(catalog_revision) FROM facts WHERE priced = 1`); got != fmt.Sprintf("%d|1|r2", 25*per) {
		t.Errorf("repriced facts %s", got)
	}
	if got := q1(t, s, `SELECT cost_pico, responses, unpriced FROM run_totals`); got != fmt.Sprintf("%d|26|1", 25*per) {
		t.Errorf("run totals %s", got)
	}
	if n, err := s.Reprice(ctx, 10); err != nil || n != 0 {
		t.Errorf("reprice when current %d %v", n, err)
	}
}

func TestOpenSetsWALJournalSizeLimit(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))

	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q (%v), want wal", mode, err)
	}
	var limit int64
	if err := s.db.QueryRow(`PRAGMA journal_size_limit`).Scan(&limit); err != nil || limit != walJournalSizeLimit {
		t.Fatalf("journal_size_limit = %d (%v), want %d", limit, err, walJournalSizeLimit)
	}
}
