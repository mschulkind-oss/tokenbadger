// Package ledger is the single-writer SQLite store of cursors, facts and rollups.
package ledger

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const (
	FileName      = "ledger.sqlite" // file in the profile state directory
	ApplicationID = 0x4C444752      // PRAGMA application_id
	SchemaVersion = 16              // PRAGMA user_version; 2 added billing channels, 3 request records, 4 pi providers, 5 carried models, 6 subscription prices, 7 price history and reconciliation findings, 8 human recorded verdicts, 9 wire_events, 10 resource_samples, 11 wire reconcile indexes and incremental state, 12 status summary indexes, 13 verdict_tags, 14 pi response kinds, 15 antigravity harness, 16 multi-request exact wire_events matching
	RepriceBatch  = 10000           // facts per repricing transaction
)

var (
	ErrUnsafe      = errors.New("ledger-state-unsafe")     // SafePath failed on the directory or file
	ErrSchemaNewer = errors.New("ledger-schema-newer")     // user_version above SchemaVersion
	ErrForeign     = errors.New("ledger-foreign-file")     // application_id mismatch
	ErrMigration   = errors.New("ledger-migration-failed") // backup or migration failed
	ErrMissing     = errors.New("ledger-not-created")      // read-only open of an absent file
)

// FileKind says whether a file is tailed or read whole.
type FileKind string

const (
	Transcript  FileKind = "transcript" // JSONL, tailed by cursor
	SidecarKind FileKind = "sidecar"    // one JSON object, read whole on change
)

// FileState is a cursor state from design §4.2.
type FileState string

const (
	Behind  FileState = "behind"
	Current FileState = "current"
	Errored FileState = "error"
	Gone    FileState = "gone"
)

// Skips are per-file counts of lines that yielded no response.
type Skips struct{ Synthetic, APIError, Malformed, Oversize, Incomplete, Other int64 }

// Cursor is one tracked file's durable position.
type Cursor struct {
	ID        int64 // 0 until stored
	Dev, Ino  uint64
	Path      string
	Root      string
	Workspace string // fixed once non-empty
	Harness   event.Harness
	Kind      FileKind
	Consumed  int64  // bytes consumed to the end of the last complete line
	HeadHash  []byte // sha256 of the first HeadLen bytes
	HeadLen   int64  // min(4096, size) when hashed
	Size      int64
	MtimeNS   int64
	State     FileState
	ErrorCode string
	Session   string // run identity from the path or pi header
	Agent     string
	Subagent  bool
	Skips     Skips
	Carried   event.Carried // pi session: the carried model after Consumed; zero at byte 0
}

// Batch is one read step: lines or a sidecar plus the cursor after them.
type Batch struct {
	Cursor  Cursor         // written in the same transaction; ID must be non-zero
	Reset   bool           // the cursor returned to 0 in this step; skip counts restart
	Lines   []event.Line   // in file order
	Sidecar *event.Sidecar // set for sidecar files only
}

// Applied reports what a committed Apply changed.
type Applied struct {
	Generation int64 // generation after the commit
	Facts      int   // facts created or changed
}

// Store is the read-write handle; exactly one per process.
type Store struct {
	db         *sql.DB
	readDB     *sql.DB
	cat        *price.Catalog
	stmtMu     sync.Mutex
	stmts      map[string]*sql.Stmt
	writeCount atomic.Int64
}

// ensureHotStmts pre-prepares the hot Apply/Reprice/MergeBundle SQL statements
// once on s.db (outside any transaction) so per-transaction appliers can reuse
// the compiled SQLite statements via tx.StmtContext without re-running
// sqlite3_prepare on every batch.
func (s *Store) ensureHotStmts(ctx context.Context) map[string]*sql.Stmt {
	s.stmtMu.Lock()
	defer s.stmtMu.Unlock()
	if s.stmts != nil {
		return s.stmts
	}
	m := make(map[string]*sql.Stmt, len(hotApplySQL))
	for _, q := range hotApplySQL {
		st, err := s.db.PrepareContext(ctx, q)
		if err != nil {
			// Best-effort: applier falls back to tx.PrepareContext on miss.
			continue
		}
		m[q] = st
	}
	s.stmts = m
	return s.stmts
}

func (s *Store) closeHotStmts() {
	s.stmtMu.Lock()
	stmts := s.stmts
	s.stmts = nil
	s.stmtMu.Unlock()
	for _, st := range stmts {
		_ = st.Close()
	}
}

// Reader is a read-only handle; any number per process.
type Reader struct {
	db        *sql.DB
	cat       *price.Catalog
	collector atomic.Pointer[func() wire.Collector] // nil: not observable
	now       func() time.Time                      // nil: time.Now
	weights   *quotaweights.Weights                 // nil: the embedded weights
}

// Verify is the result of a rollup recount.
type Verify struct {
	Generation  int64        `json:"generation"`
	OK          bool         `json:"ok"`
	MinuteRows  int64        `json:"minuteRows"`
	RunRows     int64        `json:"runRows"`
	Differences []Difference `json:"differences"` // at most 100
}

// Difference is one rollup cell that does not equal the fold of facts.
type Difference struct {
	Table      string `json:"table"` // minute_usage | run_totals | requests (Column names the broken rule)
	Key        string `json:"key"`   // the row key, joined by "|"
	Column     string `json:"column"`
	Stored     *int64 `json:"stored"` // null: row missing
	Recomputed *int64 `json:"recomputed"`
}
