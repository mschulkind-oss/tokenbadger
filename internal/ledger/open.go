package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

const (
	// walJournalSizeLimit caps the retained WAL file size (64 MiB) after checkpoints/resets.
	walJournalSizeLimit = 64 << 20
	// walCheckpointInterval is how many committed writes elapse between periodic TRUNCATE checkpoints.
	walCheckpointInterval = 64

	writerQuery = "_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=journal_size_limit(67108864)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=temp_store(2)&_txlock=immediate"
	// temp_store(2) keeps sort and grouping scratch in memory: on disk SQLite writes it under /var/tmp,
	// and the usage read alone wrote about 9 MB there each time it ran.
	readerQuery = "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)&_pragma=temp_store(2)"
	preflightQ  = "mode=ro"
)

var (
	errOpenFailed = errors.New("ledger-open-failed")
	errNoCatalog  = errors.New("ledger-catalog-missing")
)

func dsn(path, query string) string {
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String()
}

// ledgerPath checks the state directory and names the ledger file in it.
func ledgerPath(stateDir string) (string, error) {
	if strings.ContainsAny(stateDir, "?#") || !filepath.IsAbs(stateDir) {
		return "", ErrUnsafe
	}
	if err := config.SafePath(stateDir, true); err != nil {
		return "", ErrUnsafe
	}
	return filepath.Join(stateDir, FileName), nil
}

type header struct {
	appID, version int64
	tables         int64
}

func (h header) fresh() bool { return h.appID == 0 && h.version == 0 && h.tables == 0 }

func (h header) check() error {
	if h.fresh() {
		return nil
	}
	if h.appID != ApplicationID {
		return ErrForeign
	}
	if h.version > SchemaVersion {
		return ErrSchemaNewer
	}
	return nil
}

// preflight reads the header through a read-only connection, so a refused file is never written.
func preflight(ctx context.Context, path string) (header, error) {
	db, err := sql.Open("sqlite", dsn(path, preflightQ))
	if err != nil {
		return header{}, coded(errOpenFailed, err)
	}
	defer db.Close()
	var h header
	if err := db.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&h.appID); err != nil {
		return h, ErrForeign
	}
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&h.version); err != nil {
		return h, ErrForeign
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&h.tables); err != nil {
		return h, ErrForeign
	}
	return h, nil
}

// Open opens or creates stateDir/ledger.sqlite read-write, migrating older schemas.
func Open(ctx context.Context, stateDir string, cat *price.Catalog) (*Store, error) {
	if cat == nil {
		return nil, errNoCatalog
	}
	path, err := ledgerPath(stateDir)
	if err != nil {
		return nil, err
	}
	if err := config.EnsureState(stateDir); err != nil {
		return nil, ErrUnsafe
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		f.Close()
	} else if !os.IsExist(err) {
		return nil, coded(errOpenFailed, err)
	}
	if err := config.SafePath(path, false); err != nil {
		return nil, ErrUnsafe
	}
	h, err := preflight(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := h.check(); err != nil {
		return nil, err
	}
	upgrade := !h.fresh() && h.version < SchemaVersion
	if upgrade && (h.version < 1 || h.version > SchemaVersion-1) {
		return nil, refuseOlder(path, h.version)
	}
	db, err := sql.Open("sqlite", dsn(path, writerQuery))
	if err != nil {
		return nil, coded(errOpenFailed, err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, cat: cat}
	fail := func(err error) (*Store, error) { db.Close(); return nil, err }
	if err := db.PingContext(ctx); err != nil {
		return fail(coded(errOpenFailed, err))
	}
	if h.fresh() {
		if err := s.create(ctx); err != nil {
			return fail(err)
		}
	}
	if upgrade {
		if err := s.backupBefore(ctx, path, h.version); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateChannels(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateRequests(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migratePiProviders(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateCarriedModels(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateSubscriptionPrices(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateReconciliationAndPriceHistory(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateVerdicts(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateWireEvents(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateResourceSamples(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateWireReconcileIndexes(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateStatusIndexes(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateVerdictTags(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateResponseKinds(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateAntigravityHarness(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		if err := s.migrateMultiRequestWireMatches(ctx); err != nil {
			return fail(coded(ErrMigration, err))
		}
		pruneOldBackups(path, h.version)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Chmod(path+suffix, 0o600); err != nil && !os.IsNotExist(err) {
			return fail(coded(errOpenFailed, err))
		}
	}
	if err := s.syncRevision(ctx); err != nil {
		return fail(err)
	}
	readDB, err := sql.Open("sqlite", dsn(path, readerQuery))
	if err != nil {
		return fail(coded(errOpenFailed, err))
	}
	readDB.SetMaxOpenConns(2)
	s.readDB = readDB
	return s, nil
}

func (s *Store) create(ctx context.Context) error {
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
			return false, err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('generation', '0'), ('catalog_revision', ?), ('created_ms', ?)`,
			s.cat.Revision(), now)
		return true, err
	})
}

// backupMargin is the free space a migration backup leaves on the state directory's file system.
const backupMargin = 64 << 20

// backupBefore copies the ledger to <path>.bak-v<from> before a migration, once per source version; with
// too little free space it skips the copy. Either outcome is noted in meta as backup_v<from>.
func (s *Store) backupBefore(ctx context.Context, path string, from int64) error {
	dst := fmt.Sprintf("%s.bak-v%d", path, from)
	if _, err := os.Lstat(dst); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	var need int64
	for _, suffix := range []string{"", "-wal"} {
		if fi, err := os.Stat(path + suffix); err == nil {
			need += fi.Size()
		}
	}
	outcome := "copied"
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.Dir(path), &st); err == nil && int64(st.Bavail)*int64(st.Bsize) < need+backupMargin {
		outcome = "skipped-free-space"
	} else if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		os.Remove(dst)
		outcome = "failed"
	} else if err := os.Chmod(dst, 0o600); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)`,
			fmt.Sprintf("backup_v%d", from), outcome)
		return true, err
	})
}

// pruneOldBackups removes pre-migration backup files older than keepVersion so
// repeated schema upgrades do not accumulate gigabytes of stale snapshots.
func pruneOldBackups(path string, keepVersion int64) {
	prefix := path + ".bak-v"
	matches, err := filepath.Glob(prefix + "*")
	if err != nil {
		return
	}
	for _, m := range matches {
		verStr := strings.TrimPrefix(m, prefix)
		ver, err := strconv.ParseInt(verStr, 10, 64)
		if err != nil || ver >= keepVersion {
			continue
		}
		_ = os.Remove(m)
	}
}

// refuseOlder backs up a file of a schema older than any migration, then refuses.
func refuseOlder(path string, from int64) error {
	src, err := os.Open(path)
	if err != nil {
		return ErrMigration
	}
	defer src.Close()
	dst, err := os.OpenFile(fmt.Sprintf("%s.bak-v%d", path, from), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return ErrMigration
	}
	io.Copy(dst, src)
	dst.Close()
	return ErrMigration
}

// Close closes the database.
func (s *Store) Close() error {
	s.closeHotStmts()
	var rerr error
	if s.readDB != nil {
		rerr = s.readDB.Close()
	}
	if s.db != nil {
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	werr := s.db.Close()
	if werr != nil {
		return werr
	}
	return rerr
}

// OpenReadOnly opens stateDir/ledger.sqlite read-only; ErrMissing if absent.
func OpenReadOnly(ctx context.Context, stateDir string, cat *price.Catalog) (*Reader, error) {
	if cat == nil {
		return nil, errNoCatalog
	}
	path, err := ledgerPath(stateDir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil, ErrMissing
	}
	if err := config.SafePath(path, false); err != nil {
		return nil, ErrUnsafe
	}
	db, err := sql.Open("sqlite", dsn(path, readerQuery))
	if err != nil {
		return nil, coded(errOpenFailed, err)
	}
	db.SetMaxOpenConns(4)
	var h header
	err = db.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&h.appID)
	if err == nil {
		err = db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&h.version)
	}
	if err == nil {
		err = db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&h.tables)
	}
	switch {
	case err != nil:
		err = ErrForeign
	case h.fresh():
		err = ErrMissing
	case h.check() != nil:
		err = h.check()
	case h.version < SchemaVersion-1:
		err = fmt.Errorf("%w: on-disk schema v%d is older than expected v%d; restart tokenbadger-activity.service or run 'tokenbadger ledger sync' to migrate", ErrMigration, h.version, SchemaVersion)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Reader{db: db, cat: cat}, nil
}

// Close closes the database.
func (r *Reader) Close() error {
	return r.db.Close()
}
