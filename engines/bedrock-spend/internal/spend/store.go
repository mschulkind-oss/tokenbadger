package spend

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	_ "modernc.org/sqlite"
)

const applicationID = 0x4253474f
const schemaVersion = 2

func Open(ctx context.Context, database string, opts Options) (*Engine, error) {
	if database == "" {
		return nil, fmt.Errorf("database path required")
	}
	if database != ":memory:" {
		database = expand(database)
		if err := os.MkdirAll(filepath.Dir(database), 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(database, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			f.Close()
		} else if !os.IsExist(err) {
			return nil, err
		}
	}
	// Existing state is classified with a read-only connection. In particular,
	// closing a rejected Python WAL database must not checkpoint it into main.
	preflightName := database
	if database != ":memory:" {
		preflightName = (&url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro"}).String()
	}
	db, err := sql.Open("sqlite", preflightName)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(err error) (*Engine, error) { db.Close(); return nil, err }
	var version, id int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if err = db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return fail(err)
	}
	var tables int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table'").Scan(&tables); err != nil {
		return fail(err)
	}
	// Check before any write (including WAL): never mutate the Python oracle DB.
	if (version != 0 || tables != 0) && (version != schemaVersion || id != applicationID) {
		return fail(fmt.Errorf("unsupported database: use a separate usage-go.sqlite; Python databases are read-only references"))
	}
	if version == 0 && id != 0 && id != applicationID {
		return fail(fmt.Errorf("foreign database application ID"))
	}
	if database != ":memory:" {
		if err = db.Close(); err != nil {
			return nil, err
		}
		db, err = sql.Open("sqlite", database)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
	}
	if _, err = db.ExecContext(ctx, "PRAGMA busy_timeout=30000; PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL;"); err != nil {
		return fail(err)
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS sources(path TEXT PRIMARY KEY,state TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS directories(path TEXT PRIMARY KEY,state TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS observations(path TEXT NOT NULL REFERENCES sources(path) ON DELETE CASCADE,offset INTEGER NOT NULL,primary_key TEXT NOT NULL,fingerprint TEXT NOT NULL,session TEXT NOT NULL,agent TEXT NOT NULL,cwd TEXT NOT NULL,fact TEXT NOT NULL,PRIMARY KEY(path,offset));
 CREATE INDEX IF NOT EXISTS obs_primary ON observations(primary_key);
 CREATE INDEX IF NOT EXISTS obs_fingerprint ON observations(fingerprint);
 CREATE INDEX IF NOT EXISTS obs_session ON observations(agent,session,cwd);
 CREATE TABLE IF NOT EXISTS selected_requests(id TEXT PRIMARY KEY,event TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS request_members(path TEXT NOT NULL,offset INTEGER NOT NULL,request TEXT NOT NULL REFERENCES selected_requests(id) ON DELETE CASCADE,PRIMARY KEY(path,offset));
 CREATE INDEX IF NOT EXISTS members_request ON request_members(request);
 CREATE TABLE IF NOT EXISTS priced_requests(id TEXT PRIMARY KEY REFERENCES selected_requests(id) ON DELETE CASCADE,stamp INTEGER,project TEXT NOT NULL,agent TEXT NOT NULL,model TEXT NOT NULL,price TEXT NOT NULL,contribution TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS priced_time ON priced_requests(stamp);
 CREATE INDEX IF NOT EXISTS priced_dimensions ON priced_requests(project,agent,model,stamp);
 CREATE TABLE IF NOT EXISTS minute_bins(minute INTEGER NOT NULL,project TEXT NOT NULL,agent TEXT NOT NULL,model TEXT NOT NULL,summary TEXT NOT NULL,PRIMARY KEY(minute,project,agent,model));
 CREATE TABLE IF NOT EXISTS diagnostics(path TEXT NOT NULL,offset INTEGER NOT NULL,code TEXT NOT NULL,PRIMARY KEY(path,offset,code));
 CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY,value TEXT NOT NULL);
 PRAGMA application_id=1112753999; PRAGMA user_version=2;`); err != nil {
		return fail(err)
	}
	if database != ":memory:" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err = os.Chmod(database+suffix, 0600); err != nil && !os.IsNotExist(err) {
				return fail(err)
			}
		}
	}
	n := opts.Workers
	if n <= 0 {
		n = min(16, max(1, runtime.NumCPU()))
	}
	if n > 256 {
		return fail(fmt.Errorf("workers must be <=256"))
	}
	engine := &Engine{db: db, workers: n, database: database}
	if err = engine.transaction(ctx, func(tx sqlRunner) error {
		if err := initializeClaudeMetadata(ctx, tx); err != nil {
			return err
		}
		if err := initializeIndependentEvidence(ctx, tx); err != nil {
			return err
		}
		return initializeReplacements(ctx, tx)
	}); err != nil {
		return fail(err)
	}
	return engine, nil
}
func (e *Engine) Close() error { return e.db.Close() }

// write locks before reading baseline versions; no worker can overwrite another
// process's committed cursor. This explicit transaction is also used on reports
// because a semantic generation change may require atomic repricing.
func (e *Engine) transaction(ctx context.Context, f func(sqlRunner) error) error {
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if err = f(conn); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	done = true
	return nil
}
func loadSources(ctx context.Context, tx sqlRunner) (map[string]source, error) {
	out := map[string]source{}
	rows, err := tx.QueryContext(ctx, "SELECT path,state FROM sources ORDER BY path")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p, s string
		if err = rows.Scan(&p, &s); err != nil {
			return nil, err
		}
		var src source
		if err = decode(s, &src); err != nil {
			return nil, err
		}
		out[p] = src
	}
	return out, rows.Err()
}
func setting(ctx context.Context, tx sqlRunner, k string, v any) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", k, encode(v))
	return err
}
func primaryKey(e Event, path string, offset int64) string {
	if e.Agent == "claude" && str(e.ResponseID) != "" {
		return "claude:" + str(e.ResponseID)
	}
	if e.Agent == "pi" && str(e.EntryID) != "" && str(e.SessionID) != "" {
		return "pi:" + str(e.SessionID) + ":" + str(e.EntryID)
	}
	return fmt.Sprintf("%s:fallback:%s:%d", e.Agent, path, offset)
}
func fingerprint(e Event) string {
	if e.Agent != "pi" || e.PersistedTimestamp == nil {
		return ""
	}
	return digest(map[string]any{"entry_id": e.EntryID, "persisted_timestamp": e.PersistedTimestamp, "model": e.Model, "provider": e.Provider, "raw_usage": e.RawUsage})
}

// Events is an explicit inspection API, not used by Update or Report. It may
// decode the complete selected corpus and should not be called in polling loops.
func (e *Engine) Events(ctx context.Context) ([]Event, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	query := "SELECT s.event,b.state FROM selected_requests s LEFT JOIN claude_billing_metadata b ON b.request=s.id ORDER BY s.id"
	if publishedTables(ctx, e.db) {
		query = "SELECT event,billing FROM published_usage ORDER BY id"
	}
	rows, err := e.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var s string
		var billing sql.NullString
		if err = rows.Scan(&s, &billing); err != nil {
			return nil, err
		}
		var ev Event
		if err = decode(s, &ev); err != nil {
			return nil, err
		}
		if billing.Valid {
			if err = decode(billing.String, &ev.BillingMetadata); err != nil {
				return nil, err
			}
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}
