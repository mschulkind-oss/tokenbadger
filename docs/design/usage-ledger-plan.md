---
title: "The usage ledger in build order — an implementation sketch"
status: draft
tags: [design, sketch, usage, cost, observability]
summary: "Parking lot for the usage-ledger design: candidate libraries, SQLite and price-table sketches, ingest loop shape, per-agent drift risk, open dependency questions, and the local paths and commands later work will need."
---

# The usage ledger in build order — an implementation sketch

**Status:** SKETCH, 2026-09-21 — incomplete, and unstable while questions are open.

> [!WARNING]
> This is a parking lot, **not a hand-off artifact**. An agent must not build from it while it is stamped `SKETCH`. The design in [`usage-ledger.md`](usage-ledger.md) wins on behaviour: if the two disagree, the design is right and this file is stale.

Everything below was measured in this jail on 2026-09-21 unless the sentence says it is an inference. Nothing here chooses behaviour — an entry that would need a ruling carries a `Blocked on` link to the design doc instead. The design's own build order is [§12](usage-ledger.md#12-what-i-would-build-in-order); this file holds the layer underneath it.

## 1. Candidate libraries, and why

The design fixes the event contract and the one-writer discipline but names no implementation language and no storage engine beyond a SQLite lean ([§9](usage-ledger.md#9-storage-and-one-writer), [OQ-2](usage-ledger.md#OQ-2)). The notes below are candidates plus measurements of what is already installed, not decisions.

### 1.1 SQLite bindings

Blocked on [OQ-2](usage-ledger.md#OQ-2) — the storage engine is unruled, so this is a preference among candidates.

| Candidate | Present here | Notes |
| :--- | :--- | :--- |
| Python stdlib `sqlite3` | yes — Python 3.14.7, SQLite 3.53.3 | Zero install. Has `UNIQUE` indexes, `journal_mode=WAL`, `busy_timeout`, `FILTER (WHERE …)` for the coverage aggregates in [§4.4](usage-ledger.md#44-aggregates-and-null), and `RETURNING`. |
| `apsw` | no | Direct SQLite C API; a durable install means provisioning through `yolo-jail.jsonc`, since the `pip` shim here is broken (`pip --version` errors under mise). `uv`/`uvx` 0.12.5 and `python3 -m ensurepip` (pip 26.2.1) can install for a session. Only worth it if the stdlib binding blocks something. |
| `duckdb` | no | Relevant only if [OQ-2](usage-ledger.md#OQ-2) lands on the columnar option. |
| Node `better-sqlite3` / `node:sqlite` | Node 24.19.0 present, no binding chosen | Relevant only if the implementation language turns out to be JavaScript. |

Two Python 3.14 details worth writing down: `sqlite3.version` was removed (accessing it raises `AttributeError`; use `sqlite3.sqlite_version`), and the `sqlite3` **CLI is absent**, so any shell recipe that assumes it will fail. The selection rule to confirm: the binding must support a single writer with `busy_timeout` and read-only opens; the stdlib module does both.

### 1.2 Config and price-table format

Measured: `tomllib` is present (stdlib, **read-only**); PyYAML and `tomli_w` are **not** installed; the `pip`/`pip3` shims are broken mise shims, while `uv`/`uvx` 0.12.5 and `python3 -m ensurepip` (pip 26.2.1) are available for a session install. So TOML reads with zero dependencies and does **not** write with zero dependencies.

Candidate lean: TOML for the checked-in price table and settings — it takes comments, expresses per-Mtok rates unambiguously, and its `[[price]]` array-of-tables maps onto the append-only rows of ([§5.1](usage-ledger.md#51-the-price-table)). Writing the file needs either a hand-rolled emitter or a new dependency, which is a `yolo-jail.jsonc` change.

Dispositions:

- **YAML — rejected.** No parser present, and it would make a price an indentation accident.
- **JSON — rejected for the price table.** No comments, and each row wants the `source` note the design requires.
- **TOML — lean**, with the caveat that *applied* derivations live in the ledger, not the file. The file is the source of truth for price rows; the database is the source of truth for which version priced which event ([§5.3](usage-ledger.md#53-when-a-price-changes-retroactively)).

### 1.3 `ccusage` as a reuse candidate — licence MIT

Measured 2026-09-21: `npm view ccusage version license repository.url` returns `20.0.23`, `MIT`, `git+https://github.com/ccusage/ccusage.git`; it runs without install as `npx --yes ccusage@20.0.23 --version` (prints `ccusage 20.0.23`).

The design already ruled on it — rejected as the engine, adopted as prior art ([§10](usage-ledger.md#10-alternatives-considered)) — so the reuse candidate is narrow: its **per-agent parsers as field-name references** when writing adapter fingerprints. Its cost model is not reusable for this ledger, because it models a token count and an estimate, not a per-field fidelity, and would report Claude's gutted tokens as an output-only count ([§3.1](usage-ledger.md#31-blind-spot-one-claude-zeroes-its-own-accounting)).

Licence note for whoever reuses it: MIT permits reuse and modification provided the copyright notice and licence text travel with any copied code. Reading it for field names and re-deriving them carries no obligation, but recording the version read keeps provenance.

### 1.4 Other utilities present (measured)

`jq` 1.8.2, `rg`, `git`, `uv`/`uvx` 0.12.5, `node` 24.19.0, `npm` 11.17.0. `just` is not usable in this jail: a mise shim exists but `just --version` fails with *"No version is set for shim: just"*; the `pip`/`pip3` shims fail the same way. `jq` is for recon and fingerprint design only; it does not belong in the ingest path.

## 2. Schema sketch for `events`

Blocked on [OQ-2](usage-ledger.md#OQ-2) — this is the SQLite translation of the design's storage-neutral field inventory ([§4.1](usage-ledger.md#41-fields)); if [OQ-2](usage-ledger.md#OQ-2) rules for JSONL or columnar, the field set survives and the DDL does not.

Three details carry the design's rules into the schema, and are the reason to write it down before writing the code:

- **Token value and fidelity are a pair**, and the pairing is enforced, not conventional: a `NULL` value is exactly the `unavailable` fidelity ([§4.2](usage-ledger.md#42-fidelity-per-token-field)). The `CHECK` constraints below make "a zero where there is no measurement" unrepresentable.
- **`cost_actual` is nullable and disambiguated by `cost_actual_state`**, never by testing the null ([§4.3](usage-ledger.md#43-what-null-means)).
- **`dedupe_key` is the natural key** and is unique, which is what makes re-ingest a no-op ([§6](usage-ledger.md#6-identity-and-deduplication)).

```sql
-- Candidate SQLite translation of design §4.1. Blocked on OQ-2 (engine unruled).
CREATE TABLE events (
  event_id              TEXT PRIMARY KEY,            -- ledger-assigned; never reused
  dedupe_key            TEXT NOT NULL,               -- §6: gen_* id, else source_store/session/record composite
  occurred_at           TEXT NOT NULL,               -- ISO-8601 UTC
  timestamp_granularity TEXT NOT NULL
    CHECK (timestamp_granularity IN ('ms','s','day','unknown')),
  agent                 TEXT NOT NULL,               -- claude-code | pi | copilot-cli | unknown
  source_store          TEXT NOT NULL,               -- disambiguates the two Copilot eras + the Claude mirror
  source_record_id      TEXT,                        -- NULLABLE: Copilot has none
  session_id            TEXT,                        -- NULLABLE; namespaced by source_store
  project               TEXT,
  repository            TEXT,
  git_branch            TEXT,
  cwd                   TEXT,
  model_id_reported     TEXT NOT NULL,               -- verbatim; normalization is separate + versioned
  provider_id_routed    TEXT,                        -- NULLABLE: only pi records 'kilo'
  credential_id         TEXT NOT NULL,               -- opaque label, e.g. the env var NAME, never its value
  billing_regime        TEXT NOT NULL
    CHECK (billing_regime IN ('metered','subscription','marketplace')),

  input_tokens          INTEGER,                     -- NULL = unavailable, never 0
  input_fidelity        TEXT NOT NULL CHECK
    ((input_tokens IS NULL) = (input_fidelity = 'unavailable')),
  output_tokens         INTEGER,
  output_fidelity       TEXT NOT NULL CHECK
    ((output_tokens IS NULL) = (output_fidelity = 'unavailable')),
  cache_read_tokens     INTEGER,
  cache_read_fidelity   TEXT NOT NULL CHECK
    ((cache_read_tokens IS NULL) = (cache_read_fidelity = 'unavailable')),
  cache_write_tokens    INTEGER,
  cache_write_fidelity  TEXT NOT NULL CHECK
    ((cache_write_tokens IS NULL) = (cache_write_fidelity = 'unavailable')),
  reasoning_tokens      INTEGER,
  reasoning_fidelity    TEXT NOT NULL CHECK
    ((reasoning_tokens IS NULL) = (reasoning_fidelity = 'unavailable')),
  -- each fidelity column also CHECK (… IN ('observed','estimated','unavailable')) (elided for brevity)

  total_tokens_reported INTEGER,                     -- cross-check only; never summed (§4.4)

  cost_actual           REAL,                        -- NULL is first-class
  cost_actual_state     TEXT NOT NULL
    CHECK (cost_actual_state IN ('known','not_yet_reconciled','none_by_regime')),
  CHECK (cost_actual_state <> 'known' OR cost_actual IS NOT NULL),
  cost_shadow           REAL,                        -- see the derived-table note below
  price_version         TEXT,

  seen_in               TEXT NOT NULL,               -- JSON array of source_store (§6.1)
  ingested_at           TEXT NOT NULL,
  ingest_run_id         TEXT NOT NULL,
  schema_version        INTEGER NOT NULL
);

-- The natural key, and what makes re-ingest idempotent (§6.2).
CREATE UNIQUE INDEX events_dedupe_key_uq ON events (dedupe_key);
CREATE INDEX events_occurred_at_ix ON events (occurred_at);
CREATE INDEX events_model_ix       ON events (model_id_reported, occurred_at);
CREATE INDEX events_session_ix     ON events (source_store, session_id);
```

Two open edges in that shape, neither of which this file may settle:

- **Shadow and actual cost want to be derived rows, not columns.** [P2](usage-ledger.md#1-goal) makes events immutable, and [§5.3](usage-ledger.md#53-when-a-price-changes-retroactively) writes "a new derived row per `(event_id, price_version)`", while [§9](usage-ledger.md#9-storage-and-one-writer) lists derived shadow cost as computed on read. If that reading holds, `cost_shadow`/`price_version` move to a `shadow_cost(event_id, price_version, cost_shadow, computed_at)` table and actual cost likewise to a reconciliation-keyed row, leaving `events` with only the observed fields. **The two readings imply different write paths, so this is a design gap, not a sketch choice** — it is now [OQ-6](usage-ledger.md#OQ-6) on the design doc rather than picked here. The DDL above matches the design's field inventory literally so the tension is visible.
- **Fallback uniqueness.** `dedupe_key` folds in the composite for id-less sources ([§6.1](usage-ledger.md#61-the-identity-rule)), so a second unique index on `(source_store, session_id, source_record_id)` is redundant today. It becomes interesting only if the `gen_*` key is found not to be globally unique.

## 3. Price-table file format sketch

Blocked on [OQ-2](usage-ledger.md#OQ-2) only for where it is loaded to; the file itself is format, not behaviour. The design fixes the columns in [§5.1](usage-ledger.md#51-the-price-table) — this sketch only proposes how they are written down.

```toml
# price-table.toml — candidate format; columns are design §5.1, values below are
# PLACEHOLDERS and must not be trusted (see the warning after this block).
version = 1

[[price]]
model_key     = "deepseek/deepseek-v4.1-flash"
input         = 0.0        # USD per 1,000,000 tokens
output        = 0.0
cache_read    = 0.0
cache_write   = 0.0
reasoning     = 0.0        # not priced separately -> same rate as output, and say so
reasoning_basis = "same_as_output"
currency      = "USD"
effective_from = "2026-09-01"
effective_to   = ""        # empty = current
source        = "vendor pricing page URL, read 2026-09-21"
```

> [!WARNING]
> The zeros above are deliberate blanks, not prices. [§5.2](usage-ledger.md#52-matching-and-what-an-unknown-model-does) is explicit that a supplied price must be a row with a source and a date or it is `null`; inventing a plausible rate for `deepseek/deepseek-v4.1-flash` is the exact mistake Claude's own `cost-state` made at an implied $25.00/Mtok. Filling this table is upstream work that needs a real source per row.

Loading rule: the file is the source of truth for rows, the `price_rows` table ([§9](usage-ledger.md#9-storage-and-one-writer)) is the applied version, and a load with `version` ≤ the stored version is a no-op. A change appends a row with a new `effective_from` and closes the prior `effective_to`; the file is never rewritten in place for an existing window.

## 4. Ingest loop shape

This follows design [§7](usage-ledger.md#7-ingestion) at the mechanism level. It is the one place a crash can corrupt the ledger's guarantees, so the commit boundary is the whole design of the loop.

```mermaid
flowchart LR
  A[discover sources] --> B{cursor row?}
  B -- yes --> C[read from last_offset / last_record_id]
  B -- no --> D[read from 0000 / first row]
  C --> E[parse + fingerprint + normalize]
  D --> E
  E --> F[derive dedupe_key + price lookup]
  F --> G[upsert events; enrich seen_in only]
  G --> H[(ONE transaction: events + cursor + findings)]
```

Step shape:

1. Open the ledger as the single ingest writer; open every source read-only. Never hold a source open across runs ([§7.3](usage-ledger.md#73-failure-paths)).
2. For each source, read its `source_cursors` row; absent means this is the backfill and it starts at offset 0 / the first row. The backfill horizon is [OQ-3](usage-ledger.md#14-decision-ledger)'s business.
3. Read forward only to the last **complete** record — the last newline for JSONL, the highest committed row id for the Copilot database. A trailing partial line stays unread and is retried next run.
4. Per record: parse, check the schema fingerprint, normalize through the agent adapter, attach a fidelity to every token field, derive `dedupe_key`, resolve the price row (or record a `price_gap`), and build the event.
5. Upsert on `dedupe_key`: a new key inserts; an existing key only ever enriches `seen_in` ([§6.2](usage-ledger.md#62-behavior-under-repetition-and-concurrency)).
6. Commit **events + cursor + findings in one transaction**. This is the only ordering that makes "crash between event write and cursor write" impossible.
7. Failure is per source, never per run: a malformed line is quarantined and skipped past; an unreadable source leaves its cursor; a fingerprint mismatch **stalls that source** and continues the others.
8. Exit with a bounded `ingest_runs` summary — ingested, quarantined, drift, `price_gap` counts — so a run that ingested nothing says so rather than looking clean.

Two implementation notes that are easy to get wrong and are not design choices:

- **Open the Copilot database `mode=ro`, not `immutable=1`.** The database has a live `-wal` (49,472 bytes measured), and `immutable=1` would silently read a stale snapshot as though it were current.
- **Cursor by monotonic row id for SQLite, byte offset for JSONL** ([§7.2](usage-ledger.md#72-incremental-and-idempotent-cursors)). A byte offset into a live WAL database drifts the moment a checkpoint lands.

## 5. File-format drift risk, per agent

The design's mitigation is a per-source schema fingerprint that fails closed ([§7.3](usage-ledger.md#73-failure-paths), [§11](usage-ledger.md#11-risks)). What follows is what to fingerprint and what a drift would cost, per store, from the shapes measured here.

| Store | Shape measured 2026-09-21 | What to fingerprint | Cost of silent drift |
| :--- | :--- | :--- | :--- |
| Claude `~/.claude/projects/-workspace/*.jsonl` | JSONL with a `type` discriminator; assistant records carry a nested `message.usage` | sorted keys of `message.usage`; the set of top-level `type` values; presence of `apiBlockIndex` | A renamed token field reads as absent, and the adapter starts writing `unavailable` — loud, if the fingerprint checks; silent if it does not. |
| Claude `~/.claude/claude.json` | mirror of the `cost-state` figures under `projects["/workspace"]` | keys under that project node (`lastCost`, `lastTotalOutputTokens`, …) | Wrong `estimated` provenance on an already-unreliable channel. |
| pi `~/.pi/agent/sessions/--workspace--/*.jsonl` | JSONL; assistant `message` carries `usage` with six counters and a nested `cost` | sorted keys of `message.usage` and `message.usage.cost`; the `provider`/`model` pair | pi is the full-fidelity source; a missed rename degrades the ledger's best data. |
| pi `~/.pi/agent/models-store.json` | price catalogue with only `cerebras`, `zai`, `anthropic` | presence of a `kilo` node / the `deepseek` literal | Not a drift risk so much as the measured cause of pi's zero cost ([§3.2](usage-ledger.md#32-blind-spot-two-pi-has-tokens-but-no-price)). |
| Copilot `~/.copilot/session-state/*/events.jsonl` | JSONL, 20 event types; only compaction accounting, no per-request tokens | the set of `type` values; presence of `compactionTokensUsed`, `preCompactionTokens`, `responseTokenLimit` | These are **not** usage fields; a future adapter must not mistake `responseTokenLimit` for a model token count — it is a tool-result truncation budget. |
| Copilot `~/.copilot/session-store.db` | SQLite, `schema_version = 2`; no token/cost/model column anywhere | the `schema_version` row and the table/column set | A new usage column added upstream is the one drift that would change Copilot from content-only to usable; it should be noticed, not ignored. |
| Claude `~/.claude/history.jsonl` | symlink to `~/.claude/jail-history/7c555c4c97fe.jsonl`; prompt-only | its symlink target | Low stakes; it carries no tokens. Listed so nobody mistakes it for the transcript. |
| Wire-bridge stderr | one line per request: method, path, status, duration | not a source — rejected in [§10](usage-ledger.md#10-alternatives-considered) | Would only ever yield request counts, never tokens. |

Fingerprint mechanics that keep this cheap: hash the **sorted key set** of a sampled record (or the sorted table-column set), not file content — content hashes change every session and would cry drift constantly. A representative command is in [§8](#8-paths-and-commands).

## 6. Open dependency questions

These are not design rulings; they are things a builder would need before writing code, and each is either owned by a design question or flagged for one. A row whose Owner column names an `OQ` is **Blocked on** that question — do not assume an answer, and revisit this file when the ruling lands (the design doc's Open Questions are the source of truth for the ids).

| # | Question | Owner |
| :--- | :--- | :--- |
| D1 | Which implementation language and runtime? The design names none; the jail has Python 3.14 and Node 24, and the binding/config notes above assume Python. This changes packaging and dependency surface. | Needs an `OQ-N` — not decided here. |
| D2 | Which storage engine, and therefore which binding and which DDL survives? | [OQ-2](usage-ledger.md#OQ-2) |
| D3 | How far back does backfill reach — which stores, which eras, whether other machines are in scope? It sets the cursor-reset commands below. | [OQ-3](usage-ledger.md#14-decision-ledger) |
| D4 | Is any reconciliation module built in v1, and if so against which provider? The one plausible in-jail path is Copilot's user-level billing API. | [OQ-4](usage-ledger.md#OQ-4) |
| D5 | Does the adapter field-whitelist stay content-free, which decides whether any parsing of `content` is ever written? | [OQ-5](usage-ledger.md#OQ-5) |
| D6 | Is `gen_*` actually unique across stores? Format-verified only; the two sessions here do not overlap in time, so no collision has been observed ([§6.1](usage-ledger.md#61-the-identity-rule)). A second overlapping session would settle it empirically. | Evidence needed; revisit the rule if a collision appears. |
| D7 | Is `ccusage` a runtime dependency or prior art only? The design says prior art; the MIT licence makes either legal, but only prior art keeps ingest dependency-free. | Prior art per [§10](usage-ledger.md#10-alternatives-considered); confirm nothing beyond field names is copied. |
| D8 | Where do shadow/actual cost physically live — columns on `events` or derived rows? The design's [P2](usage-ledger.md#1-goal), [§5.3](usage-ledger.md#53-when-a-price-changes-retroactively) and [§9](usage-ledger.md#9-storage-and-one-writer) do not agree on a physical layout. | [OQ-6](usage-ledger.md#OQ-6) — see [§2](#2-schema-sketch-for-events). |
| D9 | Private tool or publishable project? It changes dependency hygiene and how much packaging (a `pyproject`/`just` recipe) is warranted. | [OQ-1](usage-ledger.md#OQ-1) |

## 7. Check whether `X` still exists before relying on it

Nix store paths are garbage-collectable and agent layouts move. Verify each of these at the start of the work that needs it; do not copy a path from this file into code unreviewed.

- **Bridge source tree** `/nix/store/0530i3gyzj32msyjzjj0342fc1md28w2-source/` — the running binary's source, identified by matching `flake.nix`/`flake.lock` against `/opt/yolo-jail/share/yolo-jail/flake.*`. A GC or a yolo upgrade replaces it. Re-identify with `go version -m /opt/yolo-jail/bin/yolo` and the flake hashes rather than trusting this hash.
- **`~/.copilot/otel/`** — the directory the OTel adapter would need; absent as of 2026-09-21.
- **`~/.codex/sessions`, `~/.gemini/tmp`, `~/.local/share/opencode`** — absent, so Codex, Gemini and OpenCode adapters have no local data to test against in this jail even though those packs are installed.
- **`sqlite3` CLI** — absent; use the Python `sqlite3` module instead of shelling out.
- **PyYAML / `tomli_w`** — absent; do not assume a YAML or a TOML-writing dependency exists.
- **`ccusage`** — not installed; `npx --yes ccusage@20.0.23` reaches the network. Do not make it a runtime dependency of ingest.
- **`~/.claude/history.jsonl`** — a symlink; confirm its target (`~/.claude/jail-history/7c555c4c97fe.jsonl`) before reading it. The target is 1,443 bytes; the 51 bytes is the symlink itself.
- **`~/.claude/.credentials.json` and `~/.copilot/config.json`** — do **not** read either. The former is a symlink into shared credentials; the latter holds a plaintext GitHub OAuth token ([§7.3](usage-ledger.md#73-failure-paths)).
- **Copilot `session-store.db-wal`** — live; the database's sha256 is a point-in-time identity only, and the content can shift between runs.
- **The two Copilot eras** — `session-state/` (2026-02-13 → 2026-02-17) and `session-store.db` (2026-02-28 → 2026-04-07) share **zero** session ids; do not write a join that assumes overlap.

## 8. Paths and commands

### 8.1 Exact local paths measured

| What | Path |
| :--- | :--- |
| Claude transcript | `/home/agent/.claude/projects/-workspace/8a758dc3-971a-48e1-a905-85f1deb2cfd5.jsonl` |
| Claude cost mirror | `/home/agent/.claude/claude.json` |
| Claude prompt-only store | `/home/agent/.claude/history.jsonl` → `/home/agent/.claude/jail-history/7c555c4c97fe.jsonl` |
| pi session | `/home/agent/.pi/agent/sessions/--workspace--/2026-09-21T00-51-10-309Z_01a0c172-0564-7233-9947-44ca9f940874.jsonl` |
| pi model catalogue / price catalogue | `/home/agent/.pi/agent/models.json`, `/home/agent/.pi/agent/models-store.json` |
| Copilot database | `/home/agent/.copilot/session-store.db` (+ `-wal`, `-shm`) |
| Copilot session-state era | `/home/agent/.copilot/session-state/<uuid>/events.jsonl`, `workspace.yaml`, `rewind-snapshots/index.json` |
| Wire-bridge source | `/nix/store/0530i3gyzj32msyjzjj0342fc1md28w2-source/internal/wirebridge/` |
| Wire-bridge binary | `/opt/yolo-jail/bin/yolo` |

### 8.2 Commands future work will need

```bash
# Confirm the bridge source tree is still present before citing it.
test -d /nix/store/0530i3gyzj32msyjzjj0342fc1md28w2-source && echo bridge-source-present

# Read the Copilot database read-only, WITHOUT immutable=1 (the -wal is live).
python3 -c "import sqlite3; c=sqlite3.connect('file:/home/agent/.copilot/session-store.db?mode=ro',uri=True); print(c.execute('select count(*) from sessions').fetchone()[0])"

# Copilot drift fingerprint: the table set a schema change would move.
python3 -c "import sqlite3; c=sqlite3.connect('file:/home/agent/.copilot/session-store.db?mode=ro',uri=True); print(sorted(r[0] for r in c.execute(\"select name from sqlite_master where type='table'\")))"

# Claude: dedupe assistant records by message.id, then sum. Raw-summing 43,450
# instead of this 12,940 is the trap in §3.1.
jq -s '[.[]|select(.type=="assistant")] | group_by(.message.id) | map(.[0].message.usage.output_tokens) | add' /home/agent/.claude/projects/-workspace/*.jsonl

# Claude drift fingerprint: the usage key set, which is what a rename moves.
jq -r 'select(.type=="assistant") | .message.usage | keys_unsorted | sort | join(",")' /home/agent/.claude/projects/-workspace/*.jsonl | sort -u

# pi: full-fidelity counters, for cross-checking any adapter output.
jq -s '[.[]|select(.message.role=="assistant")|.message.usage] | {input:(map(.input)|add), output:(map(.output)|add), cacheRead:(map(.cacheRead)|add)}' /home/agent/.pi/agent/sessions/--workspace--/*.jsonl

# Confirm what is (not) installed before assuming a dependency.
command -v sqlite3 || echo "sqlite3 CLI absent — use the python3 sqlite3 module"
python3 -c "import tomllib; print('tomllib present (read-only)')"
python3 -c "import yaml" 2>/dev/null || echo "PyYAML absent"

# ccusage provenance + a run without installing.
npm view ccusage version license repository.url
npx --yes ccusage@20.0.23 --version
```

Everything except the `npm`/`npx` lines runs offline against local stores. The `npx` invocation fetches from the network and is a probe, not a dependency.
