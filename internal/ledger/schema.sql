PRAGMA application_id = 1279543122; -- 0x4C444752
PRAGMA user_version = 16;

CREATE TABLE meta (
  key   TEXT PRIMARY KEY,   -- generation, catalog_revision, last_commit_ms, created_ms, catalog_models:<revision>, backup_v<N>
  value TEXT NOT NULL
) STRICT;

CREATE TABLE files (
  id                INTEGER PRIMARY KEY,
  dev               INTEGER NOT NULL,
  ino               INTEGER NOT NULL,
  path              TEXT NOT NULL,          -- preferred alias
  root              TEXT NOT NULL,
  workspace         TEXT NOT NULL,          -- label, fixed once set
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
  skip_incomplete   INTEGER NOT NULL DEFAULT 0,  -- usage records lacking a field the merge needs
  skip_other        INTEGER NOT NULL DEFAULT 0,  -- usage-log record types the reader ignores
  carried_model     TEXT NOT NULL DEFAULT '',    -- schema 5, pi sessions: the model of the last response read that recorded one
  carried_bedrock   INTEGER NOT NULL DEFAULT 0,  -- that response recorded Amazon Bedrock as its provider
  carried_provider  TEXT NOT NULL DEFAULT '' CHECK (length(carried_provider) <= 64), -- its other recorded provider id, '?' unnamed
  UNIQUE (dev, ino)
) STRICT;
CREATE INDEX files_state ON files (state, workspace);
CREATE INDEX files_path ON files (path);

CREATE TABLE runs (
  id                 INTEGER PRIMARY KEY,
  harness            TEXT NOT NULL,
  session_id         TEXT NOT NULL,
  agent_id           TEXT NOT NULL DEFAULT '',
  role               TEXT NOT NULL CHECK (role IN ('main','subagent')),
  workspace          TEXT NOT NULL,
  parent_run_id      INTEGER REFERENCES runs (id),
  link_evidence      TEXT CHECK (link_evidence IN ('launch-record','path','session-header')),
  parent_ref         TEXT,                  -- pi parentSession as recorded
  launch_tool_use_id TEXT,
  requested_alias    TEXT,
  agent_type         TEXT,
  requested_effort   TEXT,
  resolved_model     TEXT,
  depth              INTEGER,
  has_request        INTEGER NOT NULL DEFAULT 0,
  UNIQUE (harness, session_id, agent_id)
) STRICT;
CREATE INDEX runs_parent ON runs (parent_run_id);
CREATE INDEX runs_workspace ON runs (workspace, role);
CREATE INDEX runs_agent_id ON runs (agent_id, id);

CREATE TABLE launches (
  harness        TEXT NOT NULL,
  tool_use_id    TEXT NOT NULL,
  parent_run_id  INTEGER REFERENCES runs (id),
  alias          TEXT,
  agent_type     TEXT,
  effort         TEXT,
  at_ms          INTEGER,
  child_agent_id TEXT,
  resolved_model TEXT,
  PRIMARY KEY (harness, tool_use_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX launches_child ON launches (harness, child_agent_id);

CREATE TABLE sidecars (
  file_id         INTEGER PRIMARY KEY REFERENCES files (id),
  harness         TEXT NOT NULL,
  session_id      TEXT NOT NULL DEFAULT '',
  agent_id        TEXT NOT NULL DEFAULT '',
  tool_use_id     TEXT,
  alias           TEXT,
  agent_type      TEXT,
  effort          TEXT,
  depth           INTEGER,
  requested_model TEXT,
  resolved_model  TEXT
) STRICT;
CREATE INDEX sidecars_run ON sidecars (harness, session_id, agent_id);

CREATE TABLE facts (
  id                INTEGER PRIMARY KEY,
  harness           TEXT NOT NULL,
  response_id       TEXT NOT NULL,
  run_id            INTEGER NOT NULL REFERENCES runs (id),
  workspace         TEXT NOT NULL,          -- copied from the owning run
  role              TEXT NOT NULL,          -- copied from the owning run
  at_ms             INTEGER,                -- earliest line timestamp; NULL = undated
  model             TEXT NOT NULL DEFAULT '',
  wire_model        TEXT NOT NULL DEFAULT '',
  tier              TEXT NOT NULL DEFAULT '',
  model_terminal    INTEGER NOT NULL DEFAULT 0, -- model fields came from a terminal line
  model_at_ms       INTEGER,                -- timestamp of the line the model fields came from
  bedrock           INTEGER NOT NULL DEFAULT 0,
  terminal          INTEGER NOT NULL DEFAULT 0,
  input             INTEGER,
  output            INTEGER,
  cache_read        INTEGER,
  cw5m              INTEGER,
  cw1h              INTEGER,
  cw_unsplit        INTEGER,
  priced            INTEGER NOT NULL,
  cost_pico         INTEGER NOT NULL DEFAULT 0,
  reason            TEXT,
  rate_id           TEXT,
  catalog_revision  TEXT NOT NULL,
  route             TEXT NOT NULL DEFAULT '',
  route_assumed     INTEGER NOT NULL DEFAULT 0,
  duration_inferred INTEGER NOT NULL DEFAULT 0,
  long_context      INTEGER NOT NULL DEFAULT 0,
  unknown_counter   INTEGER NOT NULL DEFAULT 0,
  claims            INTEGER NOT NULL DEFAULT 1,
  channel           TEXT NOT NULL DEFAULT 'metered' CHECK (channel IN ('metered','subscription')),
  request_named     INTEGER NOT NULL DEFAULT 0, -- a transcript line named this response's request id
  other_provider    TEXT NOT NULL DEFAULT '' CHECK (length(other_provider) <= 64), -- schema 4: a recorded non-Bedrock provider id, '?' unnamed
  model_inferred    INTEGER NOT NULL DEFAULT 0, -- schema 5: the model is the pi session's carried model, not recorded on the response
  response_kind     TEXT NOT NULL DEFAULT '', -- schema 14: assistant | compaction | compaction_failed | ...
  UNIQUE (harness, response_id)
) STRICT;
CREATE INDEX facts_run_time ON facts (run_id, at_ms, model, priced, cost_pico,
  input, output, cache_read, cw5m, cw1h, cw_unsplit, terminal, unknown_counter);
CREATE INDEX facts_workspace_time ON facts (workspace, at_ms);
CREATE INDEX facts_at_ms ON facts (at_ms) WHERE at_ms IS NOT NULL;
CREATE INDEX facts_cross_run_dups ON facts (id) WHERE claims > 1;
CREATE INDEX facts_unpriced ON facts (workspace, at_ms, reason) WHERE priced = 0;
CREATE INDEX facts_revision ON facts (catalog_revision);

CREATE TABLE response_claims (
  fact_id  INTEGER NOT NULL REFERENCES facts (id),
  run_id   INTEGER NOT NULL REFERENCES runs (id),
  first_ms INTEGER,                         -- earliest line timestamp from this run
  session  TEXT NOT NULL,
  PRIMARY KEY (fact_id, run_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE minute_usage (
  minute            INTEGER NOT NULL,       -- floor(at_ms / 60000), UTC
  workspace         TEXT NOT NULL,
  harness           TEXT NOT NULL,
  model             TEXT NOT NULL,
  role              TEXT NOT NULL,
  responses         INTEGER NOT NULL,       -- every response; the token, cost and quality columns are metered only
  input             INTEGER NOT NULL,
  output            INTEGER NOT NULL,
  cache_read        INTEGER NOT NULL,
  cw5m              INTEGER NOT NULL,
  cw1h              INTEGER NOT NULL,
  cw_unsplit        INTEGER NOT NULL,       -- effective unsplit
  cost_pico         INTEGER NOT NULL,
  unpriced          INTEGER NOT NULL,
  non_terminal      INTEGER NOT NULL,
  unknown_counter   INTEGER NOT NULL,
  route_assumed     INTEGER NOT NULL,
  duration_inferred INTEGER NOT NULL,
  provider_unknown  INTEGER NOT NULL,
  sub_responses       INTEGER NOT NULL DEFAULT 0, -- subscription channel: counted; priced only for a per-token provider
  sub_input           INTEGER NOT NULL DEFAULT 0,
  sub_output          INTEGER NOT NULL DEFAULT 0,
  sub_cache_read      INTEGER NOT NULL DEFAULT 0,
  sub_cw5m            INTEGER NOT NULL DEFAULT 0,
  sub_cw1h            INTEGER NOT NULL DEFAULT 0,
  sub_cw_unsplit      INTEGER NOT NULL DEFAULT 0,
  sub_non_terminal    INTEGER NOT NULL DEFAULT 0,
  sub_unknown_counter INTEGER NOT NULL DEFAULT 0,
  model_inferred      INTEGER NOT NULL DEFAULT 0, -- schema 5: both channels
  sub_cost_pico       INTEGER NOT NULL DEFAULT 0, -- schema 6: subscription responses of a per-token provider, priced at its rates
  sub_priced          INTEGER NOT NULL DEFAULT 0, -- schema 6: those that carry a price
  sub_unpriced        INTEGER NOT NULL DEFAULT 0, -- schema 6: those that could not be priced
  PRIMARY KEY (minute, workspace, harness, model, role)
) STRICT, WITHOUT ROWID;

CREATE TABLE run_totals (
  run_id            INTEGER PRIMARY KEY REFERENCES runs (id),
  responses         INTEGER NOT NULL,       -- every response; the token, cost and quality columns are metered only
  input             INTEGER NOT NULL,
  output            INTEGER NOT NULL,
  cache_read        INTEGER NOT NULL,
  cw5m              INTEGER NOT NULL,
  cw1h              INTEGER NOT NULL,
  cw_unsplit        INTEGER NOT NULL,
  cost_pico         INTEGER NOT NULL,
  unpriced          INTEGER NOT NULL,
  non_terminal      INTEGER NOT NULL,
  unknown_counter   INTEGER NOT NULL,
  route_assumed     INTEGER NOT NULL,
  duration_inferred INTEGER NOT NULL,
  provider_unknown  INTEGER NOT NULL,
  undated           INTEGER NOT NULL,
  first_ms          INTEGER,
  last_ms           INTEGER,
  sub_responses       INTEGER NOT NULL DEFAULT 0, -- subscription channel: counted; priced only for a per-token provider
  sub_input           INTEGER NOT NULL DEFAULT 0,
  sub_output          INTEGER NOT NULL DEFAULT 0,
  sub_cache_read      INTEGER NOT NULL DEFAULT 0,
  sub_cw5m            INTEGER NOT NULL DEFAULT 0,
  sub_cw1h            INTEGER NOT NULL DEFAULT 0,
  sub_cw_unsplit      INTEGER NOT NULL DEFAULT 0,
  sub_non_terminal    INTEGER NOT NULL DEFAULT 0,
  sub_unknown_counter INTEGER NOT NULL DEFAULT 0,
  model_inferred      INTEGER NOT NULL DEFAULT 0, -- schema 5: both channels
  sub_cost_pico       INTEGER NOT NULL DEFAULT 0, -- schema 6: subscription responses of a per-token provider, priced at its rates
  sub_priced          INTEGER NOT NULL DEFAULT 0, -- schema 6: those that carry a price
  sub_unpriced        INTEGER NOT NULL DEFAULT 0  -- schema 6: those that could not be priced
) STRICT;

-- One provider request: a Claude transcript response naming it, a cloud-usage record of it, or both.
CREATE TABLE requests (
  harness          TEXT NOT NULL,
  request_id       TEXT NOT NULL,
  fact_id          INTEGER REFERENCES facts (id), -- NULL while held
  twin             INTEGER NOT NULL DEFAULT 0, -- a transcript response names this request
  recorded         INTEGER NOT NULL DEFAULT 0, -- a cloud-usage record of it was read
  query_source     TEXT NOT NULL DEFAULT '',   -- the record's bounded label of what made the call
  session          TEXT NOT NULL DEFAULT '',   -- the record's session
  at_ms            INTEGER,
  model            TEXT NOT NULL DEFAULT '',
  wire_model       TEXT NOT NULL DEFAULT '',
  bedrock          INTEGER NOT NULL DEFAULT 0, -- the record's configuration.bedrock
  r_input          INTEGER,                    -- the record's counters
  r_output         INTEGER,
  r_cache_read     INTEGER,
  r_cache_write    INTEGER,
  t_input          INTEGER,                    -- the transcript's own counters, folded by max
  t_output         INTEGER,
  t_cache_read     INTEGER,
  t_cw5m           INTEGER,
  t_cw1h           INTEGER,
  t_cw_unsplit     INTEGER,
  t_terminal       INTEGER NOT NULL DEFAULT 0,
  token_mismatch   INTEGER NOT NULL DEFAULT 0, -- record and transcript counters differ
  channel_mismatch INTEGER NOT NULL DEFAULT 0, -- record and transcript Bedrock evidence differ
  by_tokens        INTEGER NOT NULL DEFAULT 0, -- twinned by the legacy match rule, not by a named id
  held             INTEGER NOT NULL DEFAULT 0, -- unmatched record of a legacy session: no fact (fact_id 0)
  ambiguous        INTEGER NOT NULL DEFAULT 0, -- held because it fits more than one response
  id_conflict      INTEGER NOT NULL DEFAULT 0, -- a second transcript response named this request
  PRIMARY KEY (harness, request_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX requests_fact ON requests (fact_id);
CREATE INDEX requests_request_id ON requests (request_id, fact_id);
CREATE INDEX requests_status_flags ON requests (recorded, twin, held, ambiguous, token_mismatch, channel_mismatch, id_conflict)
  WHERE recorded != 0 OR token_mismatch != 0 OR channel_mismatch != 0 OR held != 0 OR id_conflict != 0;
CREATE INDEX requests_unresolved ON requests (harness, session, held, at_ms) WHERE twin = 0;
CREATE INDEX facts_legacy ON facts (run_id, at_ms)
  WHERE harness = 'claude' AND request_named = 0 AND substr(response_id, 1, 8) != 'request:';

-- Append-only derived price history per (fact_id, catalog_revision) (schema 7, OQ-6).
CREATE TABLE fact_price_history (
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
) STRICT;
CREATE INDEX fact_price_history_fact ON fact_price_history (fact_id, recorded_at_ms, id);

-- Persisted provider reconciliation findings (schema 7, OQ-4).
CREATE TABLE reconciliation_findings (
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
) STRICT;
CREATE UNIQUE INDEX reconciliation_findings_no_api
  ON reconciliation_findings (provider)
  WHERE reason_class = 'no_provider_api';
CREATE INDEX reconciliation_findings_lookup
  ON reconciliation_findings (provider, day, model, reason_class);

-- Human recorded verdicts per session or workflow run (schema 8, RULING-3, OQ-PM4).
CREATE TABLE verdicts (
  verdict_id    TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL DEFAULT '',
  run_id        TEXT NOT NULL DEFAULT '',
  value         TEXT NOT NULL CHECK (value IN ('keep','redo','discard')),
  source        TEXT NOT NULL DEFAULT 'human' CHECK (source = 'human'),
  recorded_at   TEXT NOT NULL,
  scale_version TEXT NOT NULL DEFAULT 'v1',
  note          TEXT NOT NULL DEFAULT '',
  CHECK (session_id != '' OR run_id != '')
) STRICT;
CREATE INDEX verdicts_session ON verdicts (session_id, recorded_at) WHERE session_id != '';
CREATE INDEX verdicts_run ON verdicts (run_id, recorded_at) WHERE run_id != '';
CREATE INDEX verdicts_recorded ON verdicts (recorded_at);

-- Optional generic structured metadata tags on verdicts (schema 13).
CREATE TABLE IF NOT EXISTS verdict_tags (
  verdict_id TEXT NOT NULL REFERENCES verdicts (verdict_id) ON DELETE CASCADE,
  key        TEXT NOT NULL,
  value      TEXT NOT NULL,
  PRIMARY KEY (verdict_id, key)
) STRICT;
CREATE INDEX IF NOT EXISTS verdict_tags_kv ON verdict_tags (key, value, verdict_id);

-- Optional local eBPF wire-usage events (schema 9).
CREATE TABLE IF NOT EXISTS wire_events (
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
  reconcile_checked  INTEGER NOT NULL DEFAULT 0,
  ingested_at_ms     INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS wire_events_at ON wire_events (at_ms);
CREATE INDEX IF NOT EXISTS wire_events_request_id ON wire_events (request_id) WHERE request_id != '';
CREATE INDEX IF NOT EXISTS wire_events_matched ON wire_events (matched_fact_id);
CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_heuristic_unique
  ON wire_events (matched_fact_id) WHERE matched_fact_id IS NOT NULL AND match_method = 'heuristic';
CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_fact_req_unique
  ON wire_events (matched_fact_id, request_id) WHERE matched_fact_id IS NOT NULL AND match_method = 'request_id' AND request_id != '';
CREATE INDEX IF NOT EXISTS wire_events_agent_at ON wire_events (agent, at_ms);
CREATE INDEX IF NOT EXISTS wire_events_unmatched
  ON wire_events (at_ms, event_id) WHERE matched_fact_id IS NULL;
CREATE INDEX IF NOT EXISTS wire_events_unchecked
  ON wire_events (at_ms, event_id) WHERE matched_fact_id IS NULL AND reconcile_checked = 0;

-- Periodic read-only host, jail, and agent CPU/RAM/GPU telemetry (schema 10).
CREATE TABLE IF NOT EXISTS resource_samples (
  id            INTEGER PRIMARY KEY,
  at_ms         INTEGER NOT NULL,
  scope         TEXT    NOT NULL CHECK (scope IN ('host','jail','agent')),
  scope_id      TEXT    NOT NULL,
  cpu_pct       REAL    NOT NULL DEFAULT 0, -- 100.0 = 1 full core
  mem_rss_bytes INTEGER NOT NULL DEFAULT 0,
  gpu_util_pct  REAL,                       -- NULL when no GPU or unavailable
  gpu_mem_bytes INTEGER,                    -- NULL when no GPU or unavailable
  active_procs  INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS resource_samples_at ON resource_samples (at_ms, scope, scope_id);
