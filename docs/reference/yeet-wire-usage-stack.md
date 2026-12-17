---
title: "Local yeet.cx eBPF Wire-Usage Fallback Stack"
status: accepted
stage: CURRENT
verified: 2026-12-15
verified_commit: 135d892
covers:
  - internal/ledger/wire_events.go
  - internal/ledger/schema.sql
  - internal/ledger/migrate.go
  - internal/ledger/open.go
  - internal/activitycli/ledger_wire.go
  - internal/activitycli/ledger_serve.go
  - cmd/tokenbadger/doctor.go
  - pack/yeet-tap/bpf/tls_common.h
  - pack/yeet-tap/bpf/tls_classic.bpf.c
  - pack/yeet-tap/bpf/tls_ex.bpf.c
  - pack/yeet-tap/bpf/tls_rustls.bpf.c
  - pack/yeet-tap/bpf/tls_gotls.bpf.c
  - pack/yeet-tap/bpf/loopback_tap.bpf.c
  - pack/yeet-tap/bpf/proc_tree.bpf.c
  - pack/yeet-tap/src/llm_parser.js
  - pack/yeet-tap/src/http2.js
  - pack/yeet-tap/src/bridge.js
  - pack/yeet-tap/src/main.js
  - pack/yeet-tap/scripts/discover-ssl-targets.sh
  - pack/yeet-tap/scripts/discover-gotls-targets.py
  - pack/yeet-tap/scripts/run-yeet-tap.py
  - pack/yeet-tap/tokenbadger-yeet-tap.service.in
tags: [reference, ebpf, yeet, ledger, fallback-source]
summary: "As-built reference for TokenBadger's optional, 100% local Linux eBPF wire-usage fallback stack: signed-out yeetd TLS uprobe tap (pack/yeet-tap/), content-free JSONL contract, ledger.sqlite schema v14 (wire_events introduced in schema 9) with 1-to-1 deduplication, CLI/30s auto-ingest, and doctor wire-tap diagnostics."
vantage:
  status-chip: true
---

# Local `yeet.cx` eBPF Wire-Usage Fallback Stack

**Historical verification:** On 2026-12-08 against `cc018c3`, the test measured ingestion, not the fraction of all requests captured. **MEASURED:** (1) `just check-ci` (all 33 Go packages), `just test-yeet-tap` (15/15 pure-JS parser + BTF bridge + reorder-buffer tests across 8 providers including `github-copilot`), and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` pass; (2) live Linux 7.3 host verification with signed-out `yeet` 0.26.0 and `tokenbadger-yeet-tap.service` (`TOKENBADGER-5`/`6`/`7`) passed: 20/20 synthetic API capture, 279/279 live jailed-`pi` `github-copilot` records ingested with zero duplicates or content leaks, and `tokenbadger doctor` `wire-tap` PASS.

An optional, signed-out local `yeetd` eBPF tap observes unlogged LLM API calls off the request path and writes strictly content-free usage metadata into a separate `ledger.sqlite` `wire_events` table, where deterministic 1-to-1 deduplication against local transcripts measures coverage gaps and fallback spend without mutating primary transcript totals.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Schema v14 (current; `wire_events` introduced in v9) & migration | `internal/ledger/store.go`, `schema.sql`, `migrate.go`, `open.go` | `SchemaVersion` (`14`), `migrateWireEvents` |
| Wire JSONL parser, ingest, pricing & 1-to-1 reconciliation | `internal/ledger/wire_events.go` | `MaxWireLineBytes`, `WireTimingGrain`, `ErrWireOversize`, `ErrWireForbidden`, `ErrWireMalformed`, `WireEvent`, `IngestResult`, `ReconcileWireResult`, `WireCoverageSummary`, `ParseWireEventLine`, `(*Store).IngestWireJSONL`, `(*Store).ReconcileWireEvents`, `(*Store).WireCoverageSummary`, `(*Reader).WireCoverageSummary` |
| `ledger wire` CLI subcommands | `internal/activitycli/ledger.go`, `ledger_wire.go` | `runLedgerWire`, `runLedgerWireIngest`, `runLedgerWireStatus` |
| 30s activity-service auto-ingest | `internal/activitycli/ledger_serve.go` | `startLedger` |
| `doctor` `wire-tap` check | `cmd/tokenbadger/doctor.go` | `checkWireTap`, `checkWireTapWith` |
| Optional Linux eBPF tap pack | `pack/yeet-tap/` | `bpf/tls_common.h`, `bpf/tls_classic.bpf.c`, `bpf/tls_ex.bpf.c`, `bpf/tls_rustls.bpf.c`, `bpf/loopback_tap.bpf.c`, `bpf/proc_tree.bpf.c`, `src/llm_parser.js`, `src/http2.js`, `src/bridge.js`, `src/main.js`, `scripts/discover-ssl-targets.sh`, `tokenbadger-yeet-tap.service.in` |

**Reads with:** [`yeet-tap-ebpf.md`](yeet-tap-ebpf.md) (eBPF probes, target discovery, `yeet` bridge, and HTTP/2+HPACK parser internals), [`../research/ebpf-wire-capture.md`](../research/ebpf-wire-capture.md) (eBPF and `yeet.cx` evaluation), [`../charter.md`](../charter.md) (non-interception and content-free boundaries), [`sqlite-usage-ledger.md`](sqlite-usage-ledger.md) (ledger one-writer and schema invariants), [`../../pack/yeet-tap/README.md`](../../pack/yeet-tap/README.md) (Linux installation and blind spots), and [`../../roadmap.md`](../../roadmap.md).

---

## Architecture and Standing Invariants

```mermaid
flowchart LR
    P["Host LLM Processes<br/>(OpenSSL / BoringSSL / rustls)"] -->|"TLS uprobes + loopback kprobes<br/>(async ringbuf)"| T["pack/yeet-tap<br/>(signed-out yeetd +<br/>tls_classic/tls_ex/tls_rustls/loopback_tap<br/>+ llm_parser.js + http2.js)"]
    T -->|"append-only JSONL<br/>(mode 0600, content-free)"| J["<state_dir>/wire-usage.jsonl"]
    J -->|"IngestWireJSONL<br/>(incremental offset)"| L["ledger.sqlite (schema v14;<br/>wire_events added in v9) + meta cursor"]
    F["Local Transcripts<br/>(facts + requests)"] --> R["ReconcileWireEvents<br/>(1-to-1 request_id -> heuristic)"]
    L --> R
    R --> Q["CLI: ledger wire status<br/>Service: 30s auto-ingest<br/>Doctor: wire-tap check"]
```

- **P1. 100% local, zero cloud, off the request path.** Runs entirely on the local Linux host using signed-out `yeetd` (no `yeet login`, no hosted web routes, no listening HTTP server). eBPF uprobes copy buffers asynchronously into a kernel ring buffer; if the tap or collector crashes, LLM calls continue unaffected.
- **P2. Double-enforced content-free boundary.** `pack/yeet-tap/src/llm_parser.js` parses HTTP/SSE usage metadata in memory and discards all auth headers and prompt/completion bodies before writing JSONL. Go's `ParseWireEventLine` independently enforces an allowlist and rejects any record carrying forbidden content or credential keys without logging raw lines.
- **P3. Strict grain separation and zero double-counting.** Wire-observed calls land exclusively in `wire_events` (introduced in ledger schema v9; current schema v14), never mutating `facts`, `minute_usage`, or `run_totals`. Wire TTFT carries its own `ebpf_wire` timing grain (`CHECK (timing_grain = 'ebpf_wire')`) and is never pooled with `sdk`, `tokstats`, `legacy_tokrate`, `core`, or `or-upstream`.
- **P4. One writer, cross-platform core.** Only the process holding `config.HoldWriter` writes `wire_events` and wire ingestion cursors in `ledger.sqlite`. The `tokenbadger` Go binary remains unprivileged and pure-Go (no `cilium/ebpf`, no CGO) across Linux and macOS; only the optional `pack/yeet-tap/` helper requires Linux eBPF and `yeetd`.
- **P5. Measure both directions.** Report how many wire records match transcripts and how many transcript requests match wire records. If either source is unavailable, report that limitation instead of inferring coverage.

### State Ownership (One-Writer Rules)

| Artifact | Single Writer | Readers | Concurrency / Ordering |
| :--- | :--- | :--- | :--- |
| `<state_dir>/wire-usage.jsonl` | `pack/yeet-tap` isolate (append-only, `O_APPEND`, mode `0600`) | `Store.IngestWireJSONL`, `doctor` stat check | Reader consumes only complete `\n`-terminated lines; trailing partial lines are deferred to the next pass. |
| `ledger.sqlite` (`wire_events`, `meta` wire cursor) | Process holding `config.HoldWriter(stateDir)` (activity service or `ledger wire ingest`) | `ledger wire status`, `doctor` (`OpenReadOnly`) | Serialized by `config.HoldWriter` and SQLite WAL immediate transactions; CLI `ingest` returns exit `4` (`exitBusy`) if the writer lock is held. |
| `facts`, `minute_usage`, `run_totals` | Transcript collector (unchanged) | `ReconcileWireEvents` (read-only lookup) | Wire ingestion never writes to transcript tables. |

---

## Wire-Usage JSONL Contract

- **Default path:** `<state_dir>/wire-usage.jsonl` (typically `~/.local/state/tokenbadger/wire-usage.jsonl`), file mode `0600`, parent directory `0700`.
- **Framing:** UTF-8 JSON Lines (`\n`-terminated). Maximum line length is **64 KiB** (`MaxWireLineBytes = 65536`). Lines exceeding 64 KiB are skipped as `oversize` (`ErrWireOversize`) without buffering the full line in memory.

### Allowed Fields

| Field | Type | Required | Default / Unit | Validation |
| :--- | :--- | :---: | :--- | :--- |
| `schema_version` | `int` | no | `1` | Reject if `> 1` or `< 1` (when present) |
| `event_id` | `string` | no | derived (see below) | Max 128 chars; trimmed |
| `at_ms` | `int64` | **yes** | Unix epoch ms | Must be `> 0` |
| `provider` | `string` | **yes** | lowercase | Normalized to `anthropic`, `openai`, `bedrock`, `gemini`, `openrouter`, `deepseek`, `metamuse`, `github-copilot`, or `unknown` |
| `model` | `string` | **yes** | — | Non-empty, max 128 chars |
| `request_id` | `string` | no | `""` | Provider-scoped per-request identity, max 128 chars, two provenance sources: for OpenRouter `/api/v1/chat/completions` the validated top-level response-body generation ID (`^gen[-_][A-Za-z0-9][A-Za-z0-9-]{0,123}$`; body-first, first valid ID wins) else the response-header allowlist (`request-id`, `x-request-id`, `x-amzn-requestid`, `x-goog-request-id`, `x-openrouter-request-id`); all other providers/paths use the header allowlist only. Nested `id` values are never read; malformed/overlong body IDs are rejected, not trimmed or sliced. Pi extraction applies the identical body-first precedence. |
| `input_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `output_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `cache_read_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `cache_write_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `reasoning_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `ttft_ms` | `int64` | no | `null` (ms) | Must be `>= 0` when present; first TLS write byte to first SSE `data:` frame |
| `duration_ms` | `int64` | no | `null` (ms) | Must be `>= 0` when present; total request-to-final-byte duration |
| `http_status` | `int` | no | `0` | `0` or `100..599` |
| `host` | `string` | no | `""` | Hostname only (no userinfo, path, or query), max 255 chars |
| `path` | `string` | no | `""` | URL path with query string stripped, max 256 chars |
| `pid` | `int` | no | `0` | Must be `>= 0` |
| `ppid` | `int` | no | `0` | Must be `>= 0` |
| `comm` | `string` | no | `""` | Process comm name, max 64 chars |
| `agent` | `string` | no | `""` | Attributed root coding agent or process name, max 64 chars |
| `cwd` | `string` | no | `""` | Best-effort `/proc/<pid>/cwd`, max 512 chars |
| `truncated` | `bool` | no | `false` | `true` if BPF capture hit the 64 KiB per-call read cap |

- **Non-empty usage rule:** A valid line must have at least one token counter `> 0` OR `http_status >= 400`. Zero-token `200 OK` control frames are skipped as `malformed` (`ErrWireMalformed`).
- **Deterministic `event_id`:** When `event_id` is omitted, `ParseWireEventLine` derives the first 32 lowercase hex characters of `SHA-256` over:
  ```text
  at_ms|provider|model|request_id|pid|input_tokens|output_tokens|cache_read_tokens|cache_write_tokens|reasoning_tokens
  ```
- **Defensive forbidden-field rejection:** `ParseWireEventLine` rejects (`ErrWireForbidden`) any line carrying any forbidden top-level key (case-insensitive): `authorization`, `x-api-key`, `api_key`, `apikey`, `cookie`, `set-cookie`, `headers`, `prompt`, `messages`, `body`, `request_body`, `response_body`, `completion`, `content`, `text`, `input_text`, `output_text`. Rejected lines increment `skipped_forbidden`, are never inserted into SQLite, and their raw text is never echoed in logs or errors. Unknown non-forbidden keys are ignored.

---

<a id="ledger-schema-v9-wire_events-and-incremental-ingestion"></a>

## Ledger Schema v14 (`wire_events` introduced in v9) and Incremental Ingestion

`SchemaVersion` is `14` (`PRAGMA user_version = 14`). `wire_events` was introduced by `migrateWireEvents` at schema 9; `Open()` upgrades older ledgers forward through v14 with ordered migrations after `backupBefore`, without touching existing transcript tables.

### Schema (`internal/ledger/schema.sql`)

```sql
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
CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_unique
  ON wire_events (matched_fact_id) WHERE matched_fact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS wire_events_agent_at ON wire_events (agent, at_ms);
CREATE INDEX IF NOT EXISTS wire_events_unmatched
  ON wire_events (at_ms, event_id) WHERE matched_fact_id IS NULL;
CREATE INDEX IF NOT EXISTS wire_events_unchecked
  ON wire_events (at_ms, event_id) WHERE matched_fact_id IS NULL AND reconcile_checked = 0;
```

### Incremental Ingestion (`Store.IngestWireJSONL`)

1. **Path safety:** Opens `path` with `O_RDONLY | O_NOFOLLOW` (refuses symlinks). Missing files return `IngestResult{Missing: true}, nil`.
2. **Per-path cursor in `meta`:** Stored under `wire_cursor:<sha256_prefix_16(clean_path)>` as `{"dev":D,"ino":I,"offset":N}` so manual `--file` imports never overwrite the default `<state_dir>/wire-usage.jsonl` cursor.
3. **Rotation / truncation reset:** If `(dev, ino)` changes OR current file size `< stored offset`, `offset` resets to `0`.
4. **Complete-line framing:** Advances `offset` only to the byte after the last `\n` observed; incomplete trailing lines wait for the next pass.
5. **Pricing:** Prices each event at ingest via `s.cat.Price` (`CacheWriteUnsplit`, `At: time.UnixMilli(ev.AtMS)`). Unpriced events are kept with `priced = 0, cost_pico = 0, rate_id = ''`. `ReconcileWireEvents` also calls `RepriceUnpricedWireEvents` once per catalog revision (meta key `wire_reprice_catalog_rev`) so rows unpriced at ingest can be backfilled when provider-route pricing changes; unpriced rows otherwise stay `priced = 0` until such a backfill.
6. **Batched idempotent commit:** Commits up to `1000` events per SQLite transaction via `INSERT OR IGNORE`, updating the `meta` cursor in the same transaction and calling `bumpGeneration` only when at least one new row was inserted.

---

## Deterministic Deduplication and Coverage Summary

`Store.ReconcileWireEvents` reads candidates from a lock-free WAL read snapshot and commits matches and `reconcile_checked = 1` updates in short chunked write transactions. `wire_events_matched_unique` enforces a strict **1-to-1** mapping against `facts.id` (the non-unique, non-partial `wire_events_matched` index remains in the schema; lookups use the unique partial index):

1. **Pass 1 — Exact `request_id`:** Unmatched events with `request_id != ''` ordered by `at_ms ASC, event_id ASC` match `requests.fact_id` where `requests.request_id = wire_events.request_id`, `requests.fact_id IS NOT NULL`, and `fact_id` is unclaimed (`match_method = 'request_id'`).
2. **Pass 2 — Heuristic:** Remaining unmatched events ordered by `at_ms ASC, event_id ASC` match unclaimed `facts` rows where `ABS(facts.at_ms - wire_events.at_ms) <= 10_000 + clamp(duration_ms, 0, 120_000)` ms (10–130 s), normalized model matches (`lower(facts.model)` or `lower(facts.wire_model)`), `COALESCE(facts.output, 0) = output_tokens`, and either `COALESCE(facts.input, 0) = input_tokens` or the prompt-token convention `COALESCE(facts.input, 0) + COALESCE(facts.cache_read, 0) = input_tokens AND COALESCE(facts.cache_read, 0) = cache_read_tokens`. Events with a non-empty `request_id` do not heuristic-match a fact whose `requests` row carries a different non-empty request ID. Tie-breaker: smallest `ABS(facts.at_ms - wire_events.at_ms)`, then smallest `facts.id` (`match_method = 'heuristic'`).
3. **Incremental delta passes:** After the unchecked-event pass, checked unmatched events are retried against newly-added `requests` (exact) and newly-added `facts` (heuristic) via delta passes, and processed rows are marked `reconcile_checked = 1`.
4. **Late-arriving transcripts:** Events ingested before their local transcript flushes stay `unlogged` until a later `ReconcileWireEvents` pass (once the matching fact/request lands) after transcript sync.

> **OpenRouter exact-ID capture and historical limits:** the tap now captures the validated top-level OpenRouter chat-completions response-body generation ID into `request_id` (body-first, header fallback), and `internal/ledger/extract/pi.go` applies the same precedence to Pi `message.responseId` so new Pi facts populate `requests.request_id`. Historical `wire_events` rows emitted before this capture cannot be backfilled (they retained neither headers nor body ID) and remain heuristic-only; already-ingested Pi facts need a full re-collect/rebuild to gain `requests.request_id`. Duplicate/forked response IDs are not ambiguity-detected: `requests` keeps the first fact and the exact pass picks the first unclaimed fact by `fact_id ASC`; the exact pass has no provider/harness predicate and relies on the bounded generation-ID shape and ID distinctness.

`WireCoverageSummary` (on both `*Store` and `*Reader` for `[sinceMs, untilMs)`) reports `total`, `matched`, `matched_request_id`, `matched_heuristic`, `unlogged`, `coverage_pct` (`0.0` when `total == 0`), `unlogged_cost_pico`, `unlogged_usd`, `unpriced_unlogged`, `transcript_total`, `transcript_captured`, `transcript_missed`, `wire_capture_pct`, `transcript_missed_cost_pico`, `transcript_missed_usd`, `token_drift_count`, `token_drift_max_delta`, `token_drift_samples`, and deterministic breakdowns (`by_agent`, `by_provider`, `by_model`, `missed_by_harness`, `missed_by_provider`, `missed_by_model`; wire breakdowns sorted by `unlogged DESC, total DESC, key ASC`).

---

## CLI, Activity Service Auto-Ingest, and `doctor`

| Surface | Invocation / Seam | Lock / Open Mode | Behavior & Exit Codes |
| :--- | :--- | :--- | :--- |
| CLI ingest | `tokenbadger ledger wire ingest [--profile P] [--file PATH] [--reset] [--json] [--format json|table] [--timeout D]` | `config.HoldWriter(stateDir)` + `ledger.Open` | Runs `IngestWireJSONL` + `ReconcileWireEvents`. `--reset` clears `wire_events` and wire cursors before re-ingesting from byte 0. Default missing file → exit `0` (`missing: true`); explicit missing `--file` → exit `1`; bad flags → `2`; writer busy → `4`. |
| CLI status | `tokenbadger ledger wire status [--profile P] [--days 7] [--json]` | `ledger.OpenReadOnly` (never blocks on writer lock) | Prints coverage summary & breakdowns (or `"no wire events observed in window"` when `total == 0`). Missing ledger → empty summary (exit `0`); `--days < 0` → exit `2`. |
| Activity service | `startLedger` in `internal/activitycli/ledger_serve.go` | Only while holding `config.HoldWriter` | Startup + **30-second** periodic ticker ingesting `<state_dir>/wire-usage.jsonl`. Silent no-op when absent; transient errors logged at warn level and retried on the next tick. |
| Doctor | `checkWireTap` (`wire-tap`) in `cmd/tokenbadger/doctor.go` | Read-only (`OpenReadOnly`) | `PASS` on non-Linux or when uninstalled on Linux; `PASS` with freshness + 7d coverage when `yeetd` is active and file updated within `24h`; `WARN` when installed/present but `yeetd` inactive or file stale `> 24h`. When `readCoverage` is available, doctor also reports transcript→wire capture percentage and token-drift count/max delta. |

---

## Optional Linux Wire Tap Pack (`pack/yeet-tap/`)

`pack/yeet-tap/` keeps pure protocol parsing separate from kernel/daemon glue so provider parsing and redaction invariants run cross-platform under `just test-yeet-tap` (`node --test pack/yeet-tap/tests/*.test.js`). See [`yeet-tap-ebpf.md`](yeet-tap-ebpf.md) for the full eBPF probe, discovery, and protocol-parser reference.

- **Pure parser (`src/llm_parser.js`, zero `yeet:*` imports, with `src/http2.js` for HTTP/2 + HPACK frame decoding):** Reassembles HTTP/1.1, chunked, `text/event-stream` SSE, AWS EventStream, and HTTP/2 + HPACK responses keyed by `(pid, conn_id)` with a 256 KiB per-connection buffer cap and 5m HTTP/1 / 4h HTTP/2 idle eviction; detects Anthropic, OpenAI, AWS Bedrock, Google Gemini, OpenRouter, DeepSeek, Meta Muse, and GitHub Copilot; extracts token/cache/reasoning counts, model, request ID (validated top-level OpenRouter chat-completions body generation ID, else the five-name response-header allowlist; see the `request_id` contract above), `http_status`, `duration_ms`, and `ttft_ms`; emits strictly allowlisted fields and drops all credentials and prompt/completion bodies in memory.
- **Kernel probes (`bpf/tls_classic.bpf.c`, `bpf/tls_ex.bpf.c`, `bpf/tls_rustls.bpf.c`, `bpf/tls_gotls.bpf.c`, `bpf/loopback_tap.bpf.c`, `bpf/proc_tree.bpf.c`, sharing `bpf/tls_common.h`):** OpenSSL/BoringSSL `SSL_write`/`SSL_write_ex`/`SSL_read`/`SSL_read_ex` uprobes, a split `rustls` uprobe, Go `crypto/tls` entry and `ret`-offset uprobes, and loopback `tcp_sendmsg`/`tcp_recvmsg` kprobes (up to `16 × 4096` = 64 KiB per read call; sets `truncated = true` when capped) plus `sched_process_fork`/`sched_process_exec`/`sched_process_exit` process-tree attribution against `src/agents.txt`.
- **Signed-out isolate (`src/main.js`, `Makefile`, `scripts/discover-ssl-targets.sh`, `scripts/discover-gotls-targets.py`, `scripts/run-yeet-tap.py`):** Runs under local `yeetd` with zero listening sockets and zero cloud credentials, appending mode-`0600` JSONL to `~/.local/state/tokenbadger/wire-usage.jsonl`.

### Known v1 Blind Spots

- **Container coverage is unverified.** The 279 jailed Pi records establish that Copilot records reached the ledger. The report does not identify the host, the total number of requests made, or the transport. It establishes neither universal Podman support nor universal failure. Evaluate host and container requests separately, and distinguish Pi Codex HTTP from WebSocket traffic. Neither Codex path was verified by that test. On the 2026-12-15 restore, all observed wire rows were OpenRouter `/api/v1/chat/completions`; Codex HTTP/WebSocket and host-vs-Podman strata remain unverified, and `wire_events` has no host/container column.
- **HTTP/3 (QUIC)** traffic is not captured.
- **Large non-streaming responses (`> 64 KiB` per read)** may truncate trailing usage JSON (flagged with `truncated: true`); SSE streaming responses are unaffected.

---

## Settled Decisions

| ID | Decision | Provenance |
| :--- | :--- | :--- |
| `D1` | **100% local signed-out `yeetd` + optional `pack/yeet-tap/`** — no cloud login, no MITM proxy, no embedded `cilium/ebpf` or CGO in `tokenbadger`. | Author baseline (`10cd527`) |
| `D2` | **Separate `wire_events` table in `ledger.sqlite` schema v14 (wire_events table added at schema 9)** — never mutates `facts`, `minute_usage`, or `run_totals`. | Author baseline (`10cd527`) |
| `D3` | **Double content-free boundary** — isolate allowlist emission + Go `ParseWireEventLine` forbidden-key rejection without logging raw lines. | Author baseline (`10cd527`), refined by designer (2026-12-08; owner may overturn) |
| `D4` | **Strict 1-to-1 deterministic deduplication** — exact `request_id` via `requests.fact_id` first, then `(model, 10s+clamped duration window, input/prompt-token, output)` heuristic ordered by `at_ms, event_id`, enforced by `wire_events_matched_unique`. Historical OpenRouter rows have empty `request_id` and stay heuristic-only; new capture populates the validated body generation ID so exact matches are possible, but duplicate/forked IDs are not ambiguity-detected (first-unclaimed wins). | Author baseline (`10cd527`), 1-to-1 tie-breaker and window/prompt convention by designer (2026-12-08; owner may overturn) |
| `D5` | **Per-path incremental cursor in `meta`** — keyed by canonical path hash with `(dev, ino, offset)` rotation/truncation reset. | Designer (2026-12-08; owner may overturn) |
| `D6` | **Ingest-time catalog pricing with revision backfill** — `s.cat.Price` (`CacheWriteUnsplit`); unpriced events retained at `priced = 0` and backfilled once per catalog revision via `RepriceUnpricedWireEvents` (`wire_reprice_catalog_rev`). | Designer (2026-12-08; owner may overturn) |
| `D7` | **Dedicated `ebpf_wire` timing grain** — enforced via `CHECK (timing_grain = 'ebpf_wire')`; never pooled with other timing grains. | Companion research (`docs/research/ebpf-wire-capture.md`), schema constraint by designer (2026-12-08; owner may overturn) |
| `D8` | **30-second activity-service auto-ingest** — silent no-op when absent; warn-and-retry on transient errors. | Designer (2026-12-08; owner may overturn) |
| `D9` | **`doctor` `wire-tap` opt-in PASS semantics** — `PASS` on non-Linux or when uninstalled on Linux; `WARN` only when installed/present but inactive or stale (`> 24h`). | Designer (2026-12-08; owner may overturn) |
