package ledger

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// migrateChannels upgrades schema 1 to 2 in one transaction: it adds the billing channel, moves the
// subscription facts out of pricing, and rebuilds both rollups from facts, so no history file is read again.
func (s *Store) migrateChannels(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 1 {
			return false, nil
		}
		stmts := []string{`ALTER TABLE facts ADD COLUMN channel TEXT NOT NULL DEFAULT 'metered' CHECK (channel IN ('metered','subscription'))`}
		for _, table := range []string{"minute_usage", "run_totals"} {
			for _, col := range strings.Fields(strings.ReplaceAll(subRollupCols, ",", "")) {
				stmts = append(stmts, `ALTER TABLE `+table+` ADD COLUMN `+col+` INTEGER NOT NULL DEFAULT 0`)
			}
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		if err := reclassify(ctx, tx); err != nil {
			return false, err
		}
		for _, q := range []string{
			`DELETE FROM minute_usage`,
			`INSERT INTO minute_usage (minute, workspace, harness, model, role, ` + rollupColsV4 + `) ` + foldMinutesV4,
			`DELETE FROM run_totals`,
			`INSERT INTO run_totals (run_id, ` + rollupColsV4 + `, undated, first_ms, last_ms) SELECT run_id, ` + factSumsV4 +
				`, coalesce(sum(at_ms IS NULL), 0), min(at_ms), max(at_ms) FROM facts GROUP BY run_id`,
			`PRAGMA user_version = 2`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// reclassify applies channelOf to each stored (harness, bedrock) pair and clears pricing from subscription facts.
func reclassify(ctx context.Context, tx *sql.Tx) error {
	type pair struct {
		harness string
		bedrock bool
	}
	var pairs []pair
	rs, err := tx.QueryContext(ctx, `SELECT DISTINCT harness, bedrock FROM facts`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var p pair
		if err := rs.Scan(&p.harness, &p.bedrock); err != nil {
			rs.Close()
			return err
		}
		pairs = append(pairs, p)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	for _, p := range pairs {
		if channelOf(p.harness, p.bedrock, "") != chanSubscription {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE facts SET channel = 'subscription', priced = 0, cost_pico = 0, reason = NULL,
		  rate_id = NULL, route = '', route_assumed = 0, duration_inferred = 0, long_context = 0
		  WHERE harness = ? AND bedrock = ?`, p.harness, b2i(p.bedrock)); err != nil {
			return err
		}
	}
	return nil
}

// migrateRequests upgrades schema 2 to 3 in one transaction: it adds the requests table and two skip
// counters, and sends every Claude transcript and pi auto mode log back to byte 0, in any state, so old
// facts learn their request ids and auto mode lines are read; re-reading folds into the same facts by max.
// A gone or errored file keeps its state and is read from byte 0 if it comes back.
func (s *Store) migrateRequests(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 2 {
			return false, nil
		}
		i := strings.Index(schemaSQL, requestsDDL)
		if i < 0 {
			return false, errors.New("schema has no requests table")
		}
		j := strings.Index(schemaSQL, priceHistoryDDL)
		if j < i {
			return false, errors.New("schema has no price history marker")
		}
		for _, q := range []string{
			`ALTER TABLE files ADD COLUMN skip_incomplete INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE files ADD COLUMN skip_other INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE facts ADD COLUMN request_named INTEGER NOT NULL DEFAULT 0`,
			schemaSQL[i:j],
			`UPDATE files SET consumed = 0, head_hash = NULL, head_len = 0, skip_synthetic = 0, skip_api_error = 0,
			  skip_malformed = 0, skip_oversize = 0, state = CASE WHEN state = 'current' THEN 'behind' ELSE state END
			  WHERE kind = 'transcript'
			  AND (harness = 'claude' OR (harness = 'pi' AND path LIKE '%` + autoModeSuffix + `'))`,
			`PRAGMA user_version = 3`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migratePiProviders upgrades schema 3 to 4 in one transaction: it adds facts.other_provider and sends every
// pi transcript and usage log that still exists back to byte 0, so a response pi recorded as sent to a provider
// other than Bedrock learns it and moves to the subscription channel. Re-reading folds into the same facts by
// response id, so nothing is counted twice; it also applies every extractor change made since a line was first
// read (such as the cache-write duration split). A gone file's row and facts are left exactly as they were;
// it is read from byte 0 if it comes back, as any gone file is.
func (s *Store) migratePiProviders(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 3 {
			return false, nil
		}
		for _, q := range []string{
			`ALTER TABLE facts ADD COLUMN other_provider TEXT NOT NULL DEFAULT '' CHECK (length(other_provider) <= 64)`,
			`UPDATE files SET consumed = 0, head_hash = NULL, head_len = 0, skip_synthetic = 0, skip_api_error = 0,
			  skip_malformed = 0, skip_oversize = 0, skip_incomplete = 0, skip_other = 0,
			  state = CASE WHEN state = 'current' THEN 'behind' ELSE state END
			  WHERE kind = 'transcript' AND harness = 'pi' AND state != 'gone'`,
			`PRAGMA user_version = 4`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateCarriedModels upgrades schema 4 to 5 in one transaction: it adds the carried-model columns to files,
// facts.model_inferred and the model_inferred rollup counts, and sends every pi transcript and usage log that still
// exists back to byte 0, so a compaction, branch-summary or usage row stored without a model learns its session's
// carried model on the re-read. Re-reading folds into the same facts by response id. A ledger coming from schema 3
// has just had the same cursors reset by migratePiProviders and read nothing since, so it re-reads history once.
// A gone file's row and facts are left exactly as they were.
func (s *Store) migrateCarriedModels(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 4 {
			return false, nil
		}
		for _, q := range []string{
			`ALTER TABLE files ADD COLUMN carried_model TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE files ADD COLUMN carried_bedrock INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE files ADD COLUMN carried_provider TEXT NOT NULL DEFAULT '' CHECK (length(carried_provider) <= 64)`,
			`ALTER TABLE facts ADD COLUMN model_inferred INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE minute_usage ADD COLUMN model_inferred INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE run_totals ADD COLUMN model_inferred INTEGER NOT NULL DEFAULT 0`,
			`UPDATE files SET consumed = 0, head_hash = NULL, head_len = 0, skip_synthetic = 0, skip_api_error = 0,
			  skip_malformed = 0, skip_oversize = 0, skip_incomplete = 0, skip_other = 0,
			  state = CASE WHEN state = 'current' THEN 'behind' ELSE state END
			  WHERE kind = 'transcript' AND harness = 'pi' AND state != 'gone'`,
			`PRAGMA user_version = 5`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// staleRevision is the catalog revision migrateSubscriptionPrices gives the facts it sends to Reprice: no
// catalog has it, so no fast advance moves them.
const staleRevision = "schema-6-reprice"

// migrateSubscriptionPrices upgrades schema 5 to 6 in one transaction: it adds the subscription price columns
// to both rollups and sends every subscription fact of a per-token provider to Reprice by giving it a revision
// no catalog has. Those facts were stored unpriced, with no reason, so the new columns are filled with the fold
// of facts (their unpriced count; cost and priced count are zero), which is what contribOf gives the stored
// facts; Reprice then prices each one and applies its rollup difference. No history file is read again.
func (s *Store) migrateSubscriptionPrices(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 5 {
			return false, nil
		}
		var stmts []string
		for _, table := range []string{"minute_usage", "run_totals"} {
			for _, col := range strings.Fields(strings.ReplaceAll(subPriceCols, ",", "")) {
				stmts = append(stmts, `ALTER TABLE `+table+` ADD COLUMN `+col+` INTEGER NOT NULL DEFAULT 0`)
			}
		}
		set := `sub_cost_pico = x.cost, sub_priced = x.priced, sub_unpriced = x.unpriced`
		sums := subPriceExprs[0] + ` AS cost, ` + subPriceExprs[1] + ` AS priced, ` + subPriceExprs[2] + ` AS unpriced`
		stmts = append(stmts,
			`UPDATE facts SET catalog_revision = '`+staleRevision+`' WHERE `+perTokenSQL,
			`UPDATE minute_usage SET `+set+` FROM (SELECT (at_ms - ((at_ms % 60000) + 60000) % 60000) / 60000 AS minute,
			  workspace, harness, model, role, `+sums+` FROM facts
			  WHERE at_ms IS NOT NULL AND `+perTokenSQL+` GROUP BY 1, 2, 3, 4, 5) x
			  WHERE minute_usage.minute = x.minute AND minute_usage.workspace = x.workspace
			  AND minute_usage.harness = x.harness AND minute_usage.model = x.model AND minute_usage.role = x.role`,
			`UPDATE run_totals SET `+set+` FROM (SELECT run_id, `+sums+` FROM facts WHERE `+perTokenSQL+
				` GROUP BY run_id) x WHERE run_totals.run_id = x.run_id`,
			`PRAGMA user_version = 6`)
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateReconciliationAndPriceHistory upgrades schema 6 to 7 in one transaction: it creates
// fact_price_history and reconciliation_findings, and backfills initial fact_price_history rows
// from existing facts so historical revisions are retained on upgrade.
func (s *Store) migrateReconciliationAndPriceHistory(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 6 {
			return false, nil
		}
		nowMS := time.Now().UnixMilli()
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS fact_price_history (
  id                INTEGER PRIMARY KEY,
  fact_id           INTEGER NOT NULL REFERENCES facts (id) ON DELETE CASCADE,
  catalog_revision  TEXT NOT NULL,
  priced            INTEGER NOT NULL,
  cost_pico         INTEGER NOT NULL DEFAULT 0,
  reason            TEXT,
  rate_id           TEXT,
  route             TEXT NOT NULL DEFAULT '',
  route_assumed     INTEGER NOT NULL DEFAULT 0,
  duration_inferred INTEGER NOT NULL DEFAULT 0,
  long_context      INTEGER NOT NULL DEFAULT 0,
  recorded_at_ms    INTEGER NOT NULL,
  UNIQUE (fact_id, catalog_revision)
) STRICT`,
			`CREATE INDEX IF NOT EXISTS fact_price_history_fact ON fact_price_history (fact_id, recorded_at_ms, id)`,
			`CREATE TABLE IF NOT EXISTS reconciliation_findings (
  id                  INTEGER PRIMARY KEY,
  provider            TEXT NOT NULL,
  day                 TEXT NOT NULL DEFAULT '',
  model               TEXT NOT NULL DEFAULT '',
  reason_class        TEXT NOT NULL,
  observed_tokens     INTEGER,
  billed_tokens       INTEGER,
  token_drift         INTEGER,
  observed_shadow_usd REAL,
  billed_cost_usd     REAL,
  cost_drift_usd      REAL,
  drift_ratio         REAL,
  detail              TEXT NOT NULL DEFAULT '',
  recorded_at_ms      INTEGER NOT NULL
) STRICT`,
			`CREATE UNIQUE INDEX IF NOT EXISTS reconciliation_findings_no_api
  ON reconciliation_findings (provider)
  WHERE reason_class = 'no_provider_api'`,
			`CREATE INDEX IF NOT EXISTS reconciliation_findings_lookup
  ON reconciliation_findings (provider, day, model, reason_class)`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO fact_price_history (
  fact_id, catalog_revision, priced, cost_pico, reason, rate_id,
  route, route_assumed, duration_inferred, long_context, recorded_at_ms
)
SELECT id, catalog_revision, priced, cost_pico, reason, rate_id,
  route, route_assumed, duration_inferred, long_context, ?
FROM facts`, nowMS); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 7`); err != nil {
			return false, err
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateVerdicts upgrades schema 7 to 8 in one transaction: it creates the verdicts table
// for human recorded verdicts (RULING-3, OQ-PM4).
func (s *Store) migrateVerdicts(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 7 {
			return false, nil
		}
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS verdicts (
  verdict_id    TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL DEFAULT '',
  run_id        TEXT NOT NULL DEFAULT '',
  value         TEXT NOT NULL CHECK (value IN ('keep','redo','discard')),
  source        TEXT NOT NULL DEFAULT 'human' CHECK (source = 'human'),
  recorded_at   TEXT NOT NULL,
  scale_version TEXT NOT NULL DEFAULT 'v1',
  note          TEXT NOT NULL DEFAULT '',
  CHECK (session_id != '' OR run_id != '')
) STRICT`,
			`CREATE INDEX IF NOT EXISTS verdicts_session ON verdicts (session_id, recorded_at) WHERE session_id != ''`,
			`CREATE INDEX IF NOT EXISTS verdicts_run ON verdicts (run_id, recorded_at) WHERE run_id != ''`,
			`CREATE INDEX IF NOT EXISTS verdicts_recorded ON verdicts (recorded_at)`,
			`PRAGMA user_version = 8`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateWireEvents upgrades schema 8 to 9 in one transaction: it creates the wire_events table
// and its indexes (including wire_events_matched_unique) idempotently.
func (s *Store) migrateWireEvents(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 8 {
			return false, nil
		}
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS wire_events (
  event_id           TEXT PRIMARY KEY,
  at_ms              INTEGER NOT NULL,
  provider           TEXT NOT NULL,
  model              TEXT NOT NULL,
  request_id         TEXT NOT NULL DEFAULT '',
  input_tokens       INTEGER NOT NULL DEFAULT 0,
  output_tokens      INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens   INTEGER NOT NULL DEFAULT 0,
  ttft_ms            INTEGER,
  duration_ms        INTEGER,
  timing_grain       TEXT NOT NULL DEFAULT 'ebpf_wire' CHECK (timing_grain = 'ebpf_wire'),
  http_status        INTEGER NOT NULL DEFAULT 0,
  host               TEXT NOT NULL DEFAULT '',
  path               TEXT NOT NULL DEFAULT '',
  pid                INTEGER NOT NULL DEFAULT 0,
  ppid               INTEGER NOT NULL DEFAULT 0,
  comm               TEXT NOT NULL DEFAULT '',
  agent              TEXT NOT NULL DEFAULT '',
  cwd                TEXT NOT NULL DEFAULT '',
  truncated          INTEGER NOT NULL DEFAULT 0,
  priced             INTEGER NOT NULL DEFAULT 0,
  cost_pico          INTEGER NOT NULL DEFAULT 0,
  rate_id            TEXT NOT NULL DEFAULT '',
  matched_fact_id    INTEGER REFERENCES facts (id) ON DELETE SET NULL,
  match_method       TEXT NOT NULL DEFAULT '' CHECK (match_method IN ('','request_id','heuristic')),
  ingested_at_ms     INTEGER NOT NULL
) STRICT`,
			`CREATE INDEX IF NOT EXISTS wire_events_at ON wire_events (at_ms)`,
			`CREATE INDEX IF NOT EXISTS wire_events_request_id ON wire_events (request_id) WHERE request_id != ''`,
			`CREATE INDEX IF NOT EXISTS wire_events_matched ON wire_events (matched_fact_id)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_unique ON wire_events (matched_fact_id) WHERE matched_fact_id IS NOT NULL`,
			`CREATE INDEX IF NOT EXISTS wire_events_agent_at ON wire_events (agent, at_ms)`,
			`PRAGMA user_version = 9`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateResourceSamples upgrades schema 9 to 10 in one transaction: it creates the
// resource_samples table and its index idempotently.
func (s *Store) migrateResourceSamples(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 9 {
			return false, nil
		}
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS resource_samples (
  id            INTEGER PRIMARY KEY,
  at_ms         INTEGER NOT NULL,
  scope         TEXT    NOT NULL CHECK (scope IN ('host','jail','agent')),
  scope_id      TEXT    NOT NULL,
  cpu_pct       REAL    NOT NULL DEFAULT 0,
  mem_rss_bytes INTEGER NOT NULL DEFAULT 0,
  gpu_util_pct  REAL,
  gpu_mem_bytes INTEGER,
  active_procs  INTEGER NOT NULL DEFAULT 0
) STRICT`,
			`CREATE INDEX IF NOT EXISTS resource_samples_at ON resource_samples (at_ms, scope, scope_id)`,
			`PRAGMA user_version = 10`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateWireReconcileIndexes upgrades schema 10 to 11 in one transaction: it adds
// indexes for wire-event reconciliation (requests_request_id, facts_at_ms,
// wire_events_unmatched, wire_events_unchecked) and the wire_events.reconcile_checked
// column used for incremental reconciliation.
func (s *Store) migrateWireReconcileIndexes(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 10 {
			return false, nil
		}
		var hasCol int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('wire_events') WHERE name = 'reconcile_checked'`).Scan(&hasCol); err != nil {
			return false, err
		}
		if hasCol == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE wire_events ADD COLUMN reconcile_checked INTEGER NOT NULL DEFAULT 0`); err != nil {
				return false, err
			}
		}
		stmts := []string{
			`CREATE INDEX IF NOT EXISTS requests_request_id ON requests (request_id, fact_id)`,
			`CREATE INDEX IF NOT EXISTS facts_at_ms ON facts (at_ms) WHERE at_ms IS NOT NULL`,
			`CREATE INDEX IF NOT EXISTS wire_events_unmatched ON wire_events (at_ms, event_id) WHERE matched_fact_id IS NULL`,
			`CREATE INDEX IF NOT EXISTS wire_events_unchecked ON wire_events (at_ms, event_id) WHERE matched_fact_id IS NULL AND reconcile_checked = 0`,
			`PRAGMA user_version = 11`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateStatusIndexes upgrades schema 11 to 12 in one transaction: it adds targeted
// indexes for ledger status summary queries (facts_cross_run_dups, runs_agent_id,
// requests_status_flags) so Status() never full-scans facts, runs, or requests.
func (s *Store) migrateStatusIndexes(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 11 {
			return false, nil
		}
		stmts := []string{
			`CREATE INDEX IF NOT EXISTS facts_cross_run_dups ON facts (id) WHERE claims > 1`,
			`CREATE INDEX IF NOT EXISTS runs_agent_id ON runs (agent_id, id)`,
			`CREATE INDEX IF NOT EXISTS requests_status_flags ON requests (recorded, twin, held, ambiguous, token_mismatch, channel_mismatch, id_conflict) WHERE recorded != 0 OR token_mismatch != 0 OR channel_mismatch != 0 OR held != 0 OR id_conflict != 0`,
			`PRAGMA user_version = 12`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateVerdictTags upgrades schema 12 to 13 in one transaction: it creates the
// verdict_tags table and its key-value lookup index idempotently.
func (s *Store) migrateVerdictTags(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 12 {
			return false, nil
		}
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS verdict_tags (
  verdict_id TEXT NOT NULL REFERENCES verdicts (verdict_id) ON DELETE CASCADE,
  key        TEXT NOT NULL,
  value      TEXT NOT NULL,
  PRIMARY KEY (verdict_id, key)
) STRICT`,
			`CREATE INDEX IF NOT EXISTS verdict_tags_kv ON verdict_tags (key, value, verdict_id)`,
			`PRAGMA user_version = 13`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateResponseKinds upgrades schema 13 to 14 in one transaction: it adds facts.response_kind and sends
// every pi transcript that still exists back to byte 0, so stored compaction, failed-compaction and assistant
// rows learn their kind on the re-read. Re-reading folds into the same facts by response id, so nothing is
// counted twice. A gone file's row and facts are left exactly as they were.
func (s *Store) migrateResponseKinds(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var version int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return false, err
		}
		if version != 13 {
			return false, nil
		}
		exists, err := tableHasColumn(ctx, tx, "facts", "response_kind")
		if err != nil {
			return false, err
		}
		var stmts []string
		if !exists {
			stmts = append(stmts, `ALTER TABLE facts ADD COLUMN response_kind TEXT NOT NULL DEFAULT ''`)
		}
		stmts = append(stmts,
			`UPDATE files SET consumed = 0, head_hash = NULL, head_len = 0, skip_synthetic = 0, skip_api_error = 0,
			  skip_malformed = 0, skip_oversize = 0, skip_incomplete = 0, skip_other = 0,
			  state = CASE WHEN state = 'current' THEN 'behind' ELSE state END
			  WHERE kind = 'transcript' AND harness = 'pi' AND state != 'gone'`,
			`PRAGMA user_version = 14`)
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err = bumpGeneration(ctx, tx)
		return true, err
	})
}

// migrateAntigravityHarness upgrades schema 14 to 15 in one transaction: it widens
// files.harness CHECK constraint to allow 'antigravity' alongside 'claude' and 'pi'.
// Because sidecars.file_id references files(id), foreign_keys must be disabled outside
// the transaction while rebuilding files, then re-enabled and verified with foreign_key_check.
func (s *Store) migrateAntigravityHarness(ctx context.Context) error {
	var version int64
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version != 14 {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	reEnable := func() {
		_, _ = s.db.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	}
	err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var txVer int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&txVer); err != nil {
			return false, err
		}
		if txVer != 14 {
			return false, nil
		}
		const cols = `id, dev, ino, path, root, workspace, harness, kind, consumed, head_hash, head_len, size, mtime_ns, state, error_code, session_id, agent_id, subagent, skip_synthetic, skip_api_error, skip_malformed, skip_oversize, skip_incomplete, skip_other, carried_model, carried_bedrock, carried_provider`
		stmts := []string{
			`CREATE TABLE files_new (
  id                INTEGER PRIMARY KEY,
  dev               INTEGER NOT NULL,
  ino               INTEGER NOT NULL,
  path              TEXT NOT NULL,
  root              TEXT NOT NULL,
  workspace         TEXT NOT NULL,
  harness           TEXT NOT NULL CHECK (harness IN ('claude','pi','antigravity')),
  kind              TEXT NOT NULL CHECK (kind IN ('transcript','sidecar')),
  consumed          INTEGER NOT NULL DEFAULT 0,
  head_hash         BLOB,
  head_len          INTEGER NOT NULL DEFAULT 0,
  size              INTEGER NOT NULL DEFAULT 0,
  mtime_ns          INTEGER NOT NULL DEFAULT 0,
  state             TEXT NOT NULL CHECK (state IN ('behind','current','error','gone')),
  error_code        TEXT,
  session_id        TEXT NOT NULL DEFAULT '',
  agent_id          TEXT NOT NULL DEFAULT '',
  subagent          INTEGER NOT NULL DEFAULT 0,
  skip_synthetic    INTEGER NOT NULL DEFAULT 0,
  skip_api_error    INTEGER NOT NULL DEFAULT 0,
  skip_malformed    INTEGER NOT NULL DEFAULT 0,
  skip_oversize     INTEGER NOT NULL DEFAULT 0,
  skip_incomplete   INTEGER NOT NULL DEFAULT 0,
  skip_other        INTEGER NOT NULL DEFAULT 0,
  carried_model     TEXT NOT NULL DEFAULT '',
  carried_bedrock   INTEGER NOT NULL DEFAULT 0,
  carried_provider  TEXT NOT NULL DEFAULT '' CHECK (length(carried_provider) <= 64),
  UNIQUE (dev, ino)
) STRICT`,
			`INSERT INTO files_new (` + cols + `) SELECT ` + cols + ` FROM files`,
			`DROP TABLE files`,
			`ALTER TABLE files_new RENAME TO files`,
			`CREATE INDEX files_state ON files (state, workspace)`,
			`CREATE INDEX files_path ON files (path)`,
			`PRAGMA user_version = 15`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
	reEnable()
	if err != nil {
		return err
	}
	rows, fkErr := s.db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if fkErr != nil {
		return fkErr
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("foreign_key_check failed after v15 files rebuild")
	}
	return rows.Err()
}

// migrateMultiRequestWireMatches upgrades schema 15 to 16 in one transaction: it replaces
// the single-wire-per-fact unique index (wire_events_matched_unique) with two partial unique
// indexes so explicit multi-request facts (e.g. multi-stage Pi compactions that record
// distinct request_ids in requests) can match all their stage wire_events via request_id
// without creating duplicate facts, while heuristic matching remains strictly 1-to-1.
func (s *Store) migrateMultiRequestWireMatches(ctx context.Context) error {
	var version int64
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version != 15 {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		var txVer int64
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&txVer); err != nil {
			return false, err
		}
		if txVer != 15 {
			return false, nil
		}
		stmts := []string{
			`DROP INDEX IF EXISTS wire_events_matched_unique`,
			`CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_heuristic_unique ON wire_events (matched_fact_id) WHERE matched_fact_id IS NOT NULL AND match_method = 'heuristic'`,
			`CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_fact_req_unique ON wire_events (matched_fact_id, request_id) WHERE matched_fact_id IS NOT NULL AND match_method = 'request_id' AND request_id != ''`,
			`PRAGMA user_version = 16`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
}

// tableHasColumn reports whether table already has column; it keeps a guard around ALTER for downgraded copies.
func tableHasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

const (
	requestsDDL     = "-- One provider request:"
	priceHistoryDDL = "-- Append-only derived price history"
	autoModeSuffix  = "-pi-automode.jsonl"
)
