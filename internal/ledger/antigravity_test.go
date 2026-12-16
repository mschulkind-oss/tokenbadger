package ledger

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func TestMigrateAntigravityHarnessAndApply(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	path := filepath.Join(dir, FileName)

	// Open fresh at SchemaVersion, insert a claude file + sidecar, then downgrade to v14.
	cat := embedded(t)
	s, err := Open(ctx, dir, cat)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = fileCursor(t, s, event.Claude, "/c/s1.jsonl", "/ws", "s1", "", false)
	sideCur := fileCursor(t, s, event.Claude, "/c/agent-a1.meta.json", "/ws", "s1", "a1", true)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sidecars (file_id, harness, session_id, agent_id) VALUES (?, 'claude', 's1', 'a1')`, sideCur.ID); err != nil {
		t.Fatalf("seed sidecar: %v", err)
	}
	s.Close()

	// Downgrade to v14 with old CHECK constraint on files.harness.
	rawDB(t, path,
		`PRAGMA foreign_keys = OFF`,
		`CREATE TABLE files_old (
  id INTEGER PRIMARY KEY, dev INTEGER NOT NULL, ino INTEGER NOT NULL, path TEXT NOT NULL,
  root TEXT NOT NULL, workspace TEXT NOT NULL,
  harness TEXT NOT NULL CHECK (harness IN ('claude','pi')),
  kind TEXT NOT NULL CHECK (kind IN ('transcript','sidecar')),
  consumed INTEGER NOT NULL DEFAULT 0, head_hash BLOB, head_len INTEGER NOT NULL DEFAULT 0,
  size INTEGER NOT NULL DEFAULT 0, mtime_ns INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL CHECK (state IN ('behind','current','error','gone')), error_code TEXT,
  session_id TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '', subagent INTEGER NOT NULL DEFAULT 0,
  skip_synthetic INTEGER NOT NULL DEFAULT 0, skip_api_error INTEGER NOT NULL DEFAULT 0,
  skip_malformed INTEGER NOT NULL DEFAULT 0, skip_oversize INTEGER NOT NULL DEFAULT 0,
  skip_incomplete INTEGER NOT NULL DEFAULT 0, skip_other INTEGER NOT NULL DEFAULT 0,
  carried_model TEXT NOT NULL DEFAULT '', carried_bedrock INTEGER NOT NULL DEFAULT 0,
  carried_provider TEXT NOT NULL DEFAULT '' CHECK (length(carried_provider) <= 64),
  UNIQUE (dev, ino)
) STRICT`,
		`INSERT INTO files_old SELECT * FROM files`,
		`DROP TABLE files`,
		`ALTER TABLE files_old RENAME TO files`,
		`CREATE INDEX files_state ON files (state, workspace)`,
		`CREATE INDEX files_path ON files (path)`,
		`PRAGMA user_version = 14`,
	)

	// Re-open read-write: must migrate v14 -> v15 cleanly with FK preserved.
	s, err = Open(ctx, dir, cat)
	if err != nil {
		t.Fatalf("Open migrate v14->v15: %v", err)
	}
	defer s.Close()

	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if got := q1(t, s, `SELECT count(*) FROM sidecars`); got != "1" {
		t.Fatalf("sidecars count = %s, want 1", got)
	}

	// Now insert an antigravity cursor and apply a response.
	agyCur := fileCursor(t, s, event.Antigravity, "/agy/conv-1/.system_generated/logs/transcript.jsonl", "", "conv-1", "", false)
	inTok, outTok, cacheTok := int64(1000), int64(250), int64(5000)
	at := time.Date(2026, 12, 16, 18, 5, 46, 0, time.UTC)
	if _, err := s.Apply(ctx, Batch{
		Cursor: agyCur,
		Lines: []event.Line{{
			Responses: []event.Response{{
				Run:           event.RunKey{Harness: event.Antigravity, Session: "conv-1"},
				ID:            "conv-1:step:1",
				At:            at,
				HasTime:       true,
				Model:         "gemini-4-neon-medium",
				OtherProvider: "antigravity",
				Terminal:      true,
				Tokens:        price.Tokens{Input: &inTok, Output: &outTok, CacheRead: &cacheTok},
				Kind:          event.ResponseKindAssistant,
			}},
		}},
	}); err != nil {
		t.Fatalf("Apply antigravity batch: %v", err)
	}

	if got := q1(t, s, `SELECT harness || '|' || other_provider || '|' || channel FROM facts WHERE response_id = 'conv-1:step:1'`); got != "antigravity|antigravity|subscription" {
		t.Fatalf("fact row = %q, want antigravity|antigravity|subscription", got)
	}
}
