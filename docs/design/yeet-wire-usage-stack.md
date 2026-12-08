---
title: "Local yeet.cx eBPF Wire-Usage Fallback Stack"
date: 2026-12-08
status: accepted
stage: BUILT
next: "Shipped — Slices 1–4 implemented; graduate to docs/reference/ when convenient"
tags: [design, ebpf, yeet, ledger, fallback-source]
summary: "Architecture and behavioral contracts for a 100% local, zero-cloud, content-free eBPF wire-usage fallback stack: signed-out yeetd TLS uprobe tap, ledger.sqlite schema v9 wire_events, deterministic deduplication against local transcripts, CLI/collector auto-ingest, and doctor diagnostics."
vantage:
  status-chip: true
---

# Local `yeet.cx` eBPF Wire-Usage Fallback Stack

**Status:** 2026-12-08 (Slices 1–4 built through `3fdf726`). MEASURED: `just check-ci` (`gofmt`, `go vet`, `staticcheck`, and Go test suite across `cmd/...`, `internal/...`, `web/...` including `internal/ledger` schema v9 `wire_events`/reconciliation, `internal/activitycli` `ledger wire` + 30s auto-ingest, and `cmd/tokenbadger` `doctor` `wire-tap`), `just test-yeet-tap` (`node --test pack/yeet-tap/tests/*.test.js` across all 7 providers, SSE/chunked framing, truncation, and secret-canary non-leakage), and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` all pass. UNMEASURED: live Linux host `yeetd` + `clang`/`bpftool` eBPF kernel compilation (`make -C pack/yeet-tap bpf`) and live `SSL_read`/`SSL_write` ringbuf uprobe capture against running host LLM agents.

> **In short.** An optional, signed-out local `yeetd` eBPF tap can observe unlogged LLM API calls off the request path and write strictly content-free usage metadata into a separate `ledger.sqlite` `wire_events` table, where deterministic deduplication against local transcripts measures coverage gaps and fallback spend without ever polluting primary transcript totals.

**Why it matters.** Local agent transcripts miss ad-hoc scripts (`curl`, Python/Go SDKs), unsupported agents, and sub-processes, and cannot prove that no other host process burned metered tokens or subscription quota.

**The shape.** Three decoupled layers: an optional Linux-only `pack/yeet-tap/` eBPF observer writing `<state_dir>/wire-usage.jsonl`; an unprivileged, cross-platform `internal/ledger` schema v9 ingestion and reconciliation engine (`wire_events`); and CLI/service/doctor surfaces (`ledger wire ingest|status`, collector auto-ingest, `doctor` `wire-tap`).

**Cost.** Adds schema v9 to `ledger.sqlite`, a 30-second wire-file check to the activity collector, and a Linux-only optional pack with known v1 blind spots (container TLS, Go `crypto/tls`, HTTP/3 QUIC).

**Start at [§3](#3-wire-usage-jsonl-contract)** — the content-free boundary that decouples the tap from the Go ledger.

**Needs your ruling:** None.

**Reads with:** [`yeet-wire-usage-stack-plan.md`](yeet-wire-usage-stack-plan.md) (companion 4-slice implementation plan; this design wins on behavior), [`../research/ebpf-wire-capture.md`](../research/ebpf-wire-capture.md) (eBPF and `yeet.cx` evaluation), [`../charter.md`](../charter.md) (non-interception and content-free boundaries), [`../reference/sqlite-usage-ledger.md`](../reference/sqlite-usage-ledger.md) (ledger one-writer and schema invariants).

---

## 1. Principles and Non-Goals

### Load-bearing principles

- **P1. 100% local, zero cloud, off the request path.** The entire stack runs on the local Linux host using signed-out `yeetd` (no `yeet login`, no hosted web routes, no listening HTTP server). eBPF uprobes copy buffers asynchronously into a kernel ring buffer; if the tap or collector crashes, LLM calls continue unaffected.
- **P2. Double-enforced content-free boundary.** The `yeet` isolate parses HTTP/SSE usage metadata in memory and discards all auth headers and prompt/completion bodies before writing JSONL. TokenBadger's Go ingest parser independently enforces an allowlist and rejects any record carrying forbidden content or credential fields.
- **P3. Strict grain separation and zero double-counting.** Wire-observed calls land exclusively in `wire_events` (schema v9), never mutating `facts`, `minute_usage`, or `run_totals`. Wire TTFT carries its own `ebpf_wire` timing grain and is never pooled with `sdk`, `tokstats`, `legacy_tokrate`, `core`, or `or-upstream`.
- **P4. One writer, cross-platform core.** Only the process holding `config.HoldWriter` writes `wire_events` and wire ingestion cursors in `ledger.sqlite`. The `tokenbadger` Go binary remains unprivileged and builds/runs on Linux and macOS; only the optional `pack/yeet-tap/` helper requires Linux eBPF and `yeetd`.
- **P5. Honest coverage over false completeness.** Known v1 capture gaps (Podman/Docker container TLS, Go `crypto/tls`, HTTP/3 QUIC, single-call >32 KiB truncation) are surfaced explicitly rather than hidden behind a synthetic 100% coverage figure.

### Non-goals

- **No MITM proxy, CA certificate, or inline request modification.** Violates [docs/charter.md](../charter.md).
- **No stock `httpscope` backend.** Stock `httpscope` exposes unauthenticated `Authorization` headers and request bodies on `:3000`.
- **No embedded `cilium/ebpf` or CGO inside `tokenbadger`.** Keeps the Go binary cross-platform, unprivileged, and free of kernel-header build dependencies.
- **No container-rootfs TLS uprobe attachment or Go `crypto/tls` `pclntab` probing in v1.** Documented as known blind spots pending upstream `yeet` / `httpscope` support.
- **No retroactive repricing of `wire_events`.** Wire events are priced once at ingest time using the active catalog; local `facts` remain the authoritative repriced spend record.

---

## 2. System Architecture and Ownership

```mermaid
flowchart LR
    P["Host LLM Processes\n(OpenSSL / BoringSSL)"] -->|"SSL_read / SSL_write\nuprobes (async ringbuf)"| T["pack/yeet-tap\n(signed-out yeetd +\ntls_tap.bpf.c + llm_parser.js)"]
    T -->|"append-only JSONL\n(mode 0600, content-free)"| J["<state_dir>/wire-usage.jsonl"]
    J -->|"IngestWireJSONL\n(incremental offset)"| L["ledger.sqlite (schema v9)\nwire_events + meta cursor"]
    F["Local Transcripts\n(facts + requests)"] --> R["ReconcileWireEvents\n(1-to-1 request_id -> heuristic)"]
    L --> R
    R --> Q["CLI: ledger wire status\nService: 30s auto-ingest\nDoctor: wire-tap check"]
```

### State ownership (one-writer rules)

| Artifact | Single Writer | Readers | Concurrency / Ordering |
| :--- | :--- | :--- | :--- |
| `<state_dir>/wire-usage.jsonl` | `pack/yeet-tap` isolate (append-only, `O_APPEND`, mode `0600`) | `Store.IngestWireJSONL`, `doctor` stat check | Reader consumes only complete `\n`-terminated lines; trailing partial line is deferred to the next pass. |
| `ledger.sqlite` (`wire_events`, `meta` wire cursor) | Process holding `config.HoldWriter(stateDir)` (activity service or `ledger wire ingest`) | `ledger wire status`, `doctor` (`OpenReadOnly`) | Serialized by `config.HoldWriter` and SQLite WAL immediate transactions; CLI `ingest` returns exit `4` (`exitBusy`) if writer lock is held. |
| `facts`, `minute_usage`, `run_totals` | Existing transcript collector (unchanged) | `ReconcileWireEvents` (read-only lookup) | Wire ingestion never writes to transcript tables. |

---

## 3. Wire-Usage JSONL Contract

**Default path:** `<state_dir>/wire-usage.jsonl` (typically `~/.local/state/tokenbadger/wire-usage.jsonl`), file mode `0600`, parent directory `0700`.

**Framing:** UTF-8 JSON Lines (`\n`-terminated). Maximum line length is **64 KiB** (`65536` bytes). Lines exceeding 64 KiB are skipped as `oversize` without buffering the full line in memory.

### Allowed fields

| Field | Type | Required | Default / Unit | Validation |
| :--- | :--- | :---: | :--- | :--- |
| `schema_version` | `int` | no | `1` | Reject if `> 1` or `< 1` (when present) |
| `event_id` | `string` | no | derived (see below) | Max 128 chars; trimmed |
| `at_ms` | `int64` | **yes** | Unix epoch ms | Must be `> 0` |
| `provider` | `string` | **yes** | lowercase | Normalized to `anthropic`, `openai`, `bedrock`, `gemini`, `openrouter`, `deepseek`, `metamuse`, or `unknown` |
| `model` | `string` | **yes** | — | Non-empty, max 128 chars |
| `request_id` | `string` | no | `""` | Provider header (`request-id`, `x-request-id`, `x-amzn-requestid`), max 128 chars |
| `input_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `output_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `cache_read_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `cache_write_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `reasoning_tokens` | `int64` | no | `0` | Must be `>= 0` |
| `ttft_ms` | `int64` | no | `null` (ms) | Must be `>= 0` when present; time from first TLS write byte to first SSE `data:` frame |
| `duration_ms` | `int64` | no | `null` (ms) | Must be `>= 0` when present; total request-to-final-byte duration |
| `http_status` | `int` | no | `0` | `0` or `100..599` |
| `host` | `string` | no | `""` | Hostname only (no userinfo, path, or query), max 255 chars |
| `path` | `string` | no | `""` | URL path with query string stripped, max 256 chars |
| `pid` | `int` | no | `0` | Must be `>= 0` |
| `ppid` | `int` | no | `0` | Must be `>= 0` |
| `comm` | `string` | no | `""` | Process comm name, max 64 chars |
| `agent` | `string` | no | `""` | Attributed root coding agent or process name, max 64 chars |
| `cwd` | `string` | no | `""` | Best-effort `/proc/<pid>/cwd`, max 512 chars |
| `truncated` | `bool` | no | `false` | `true` if BPF capture hit the 32 KiB per-call cap |

**Non-empty usage rule:** A valid line must have at least one token counter `> 0` OR `http_status >= 400`. Zero-token `200 OK` control frames (e.g. health checks, model list calls) are skipped as `malformed` rather than polluting `wire_events`.

**Deterministic `event_id` derivation:** When `event_id` is omitted, `ParseWireEventLine` computes the first 32 lowercase hex characters of `SHA-256` over the pipe-delimited canonical tuple:

```text
at_ms|provider|model|request_id|pid|input_tokens|output_tokens|cache_read_tokens|cache_write_tokens|reasoning_tokens
```

### Defensive forbidden-field enforcement

`ParseWireEventLine` decodes top-level keys before mapping fields and **rejects** any line containing any forbidden key (case-insensitive match):

`authorization`, `x-api-key`, `api_key`, `apikey`, `cookie`, `set-cookie`, `headers`, `prompt`, `messages`, `body`, `request_body`, `response_body`, `completion`, `content`, `text`, `input_text`, `output_text`.

- A rejected line increments `skipped_forbidden`, is never inserted into SQLite, and **its raw text is never echoed in logs or errors**.
- Unknown non-forbidden keys are ignored (not persisted) so future additive metadata fields do not break older parsers.

---

## 4. Ledger Schema v9 (`wire_events`) and Incremental Ingestion

### Schema v9 table and indexes

`SchemaVersion` bumps from `8` to `9` (`PRAGMA user_version = 9`). All columns use SQLite `STRICT` typing matching existing ledger tables:

```sql
CREATE TABLE IF NOT EXISTS wire_events (
  event_id          TEXT PRIMARY KEY,
  at_ms             INTEGER NOT NULL,
  provider          TEXT NOT NULL,
  model             TEXT NOT NULL,
  request_id        TEXT NOT NULL DEFAULT '',
  input_tokens      INTEGER NOT NULL DEFAULT 0,
  output_tokens     INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens  INTEGER NOT NULL DEFAULT 0,
  ttft_ms           INTEGER,
  duration_ms       INTEGER,
  timing_grain      TEXT NOT NULL DEFAULT 'ebpf_wire' CHECK (timing_grain = 'ebpf_wire'),
  http_status       INTEGER NOT NULL DEFAULT 0,
  host              TEXT NOT NULL DEFAULT '',
  path              TEXT NOT NULL DEFAULT '',
  pid               INTEGER NOT NULL DEFAULT 0,
  ppid              INTEGER NOT NULL DEFAULT 0,
  comm              TEXT NOT NULL DEFAULT '',
  agent             TEXT NOT NULL DEFAULT '',
  cwd               TEXT NOT NULL DEFAULT '',
  truncated         INTEGER NOT NULL DEFAULT 0,
  priced            INTEGER NOT NULL DEFAULT 0,
  cost_pico         INTEGER NOT NULL DEFAULT 0,
  rate_id           TEXT NOT NULL DEFAULT '',
  matched_fact_id   INTEGER REFERENCES facts (id) ON DELETE SET NULL,
  match_method      TEXT NOT NULL DEFAULT '' CHECK (match_method IN ('','request_id','heuristic')),
  ingested_at_ms    INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS wire_events_at ON wire_events (at_ms);
CREATE INDEX IF NOT EXISTS wire_events_request_id ON wire_events (request_id) WHERE request_id != '';
CREATE INDEX IF NOT EXISTS wire_events_matched ON wire_events (matched_fact_id);
CREATE UNIQUE INDEX IF NOT EXISTS wire_events_matched_unique
  ON wire_events (matched_fact_id) WHERE matched_fact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS wire_events_agent_at ON wire_events (agent, at_ms);
```

### Migration (v8 → v9)

- Runs inside `Store.Open` in a single transaction after `backupBefore`, creating `wire_events` and its five indexes, setting `PRAGMA user_version = 9`, and bumping `meta.generation`.
- Existing `facts`, `runs`, `requests`, `minute_usage`, `run_totals`, `fact_price_history`, `reconciliation_findings`, and `verdicts` rows are untouched.
- `OpenReadOnly` on a v8 ledger continues to fail or read per existing schema compatibility rules; `Open` upgrades any v1–v8 ledger forward to v9.

### Incremental ingestion (`Store.IngestWireJSONL`)

1. **Path safety:** Opens `path` with `O_RDONLY | O_NOFOLLOW` (refuses symlinks). If the file does not exist, returns `IngestResult{Missing: true}, nil`.
2. **Per-path cursor in `meta`:** Stores cursor state under `wire_cursor:<sha256_prefix_16(clean_path)>` as a compact JSON value `{"dev":D,"ino":I,"offset":N}`. Keying by canonical path ensures manual `--file /tmp/sample.jsonl` imports never overwrite the default `<state_dir>/wire-usage.jsonl` cursor.
3. **Rotation and truncation handling:** If `(dev, ino)` changed OR current file size `< stored offset`, the reader resets `offset = 0` and reads from the start of the file.
4. **Complete-line framing:** Reads forward from `offset` and advances `new_offset` only to the byte immediately after the last `\n` observed. An incomplete trailing line (writer mid-flush) stays unconsumed until the next pass.
5. **Pricing at ingest:** For each valid `WireEvent`, prices via `s.cat.Price` (using `CacheWriteUnsplit` for `cache_write_tokens` and `At: time.UnixMilli(ev.AtMS)`). If `res.Priced` is true, stores `priced = 1, cost_pico = res.CostPico, rate_id = res.RateID`; otherwise stores `priced = 0, cost_pico = 0, rate_id = ''`. Pricing failure never rejects an event.
6. **Batched idempotent commit:** Commits up to **1,000** parsed events per SQLite transaction using `INSERT OR IGNORE INTO wire_events`, updates the `meta` cursor in the same transaction, and calls `bumpGeneration` only when at least one new row was inserted. Re-ingesting the same file is a zero-duplicate no-op.

---

## 5. Deterministic Deduplication and Coverage Summary

### Reconciliation (`Store.ReconcileWireEvents`)

Runs in a single write transaction over all `wire_events` with `matched_fact_id IS NULL`. A `wire_events_matched_unique` index enforces a strict **1-to-1** mapping between wire events and local `facts` rows so two wire events can never double-claim one transcript response.

**Pass 1 — Exact `request_id` match:**
- Processes unmatched wire events with `request_id != ''` ordered by `at_ms ASC, event_id ASC`.
- Looks up `requests.fact_id` where `requests.request_id = wire_events.request_id` AND `requests.fact_id IS NOT NULL` AND that `fact_id` is not already referenced by any `wire_events.matched_fact_id`.
- On match: updates `matched_fact_id = fact_id`, `match_method = 'request_id'`.

**Pass 2 — Deterministic heuristic match:**
- Processes remaining unmatched wire events ordered by `at_ms ASC, event_id ASC`.
- Finds candidate `facts` rows where:
  1. `facts.id` is not already referenced by any `wire_events.matched_fact_id`,
  2. `facts.at_ms IS NOT NULL` and `ABS(facts.at_ms - wire_events.at_ms) <= 5000` (`±5s`),
  3. Normalized model matches (`lower(facts.model) = lower(wire_events.model)` OR `lower(facts.wire_model) = lower(wire_events.model)`),
  4. `COALESCE(facts.input, 0) = wire_events.input_tokens` AND `COALESCE(facts.output, 0) = wire_events.output_tokens`.
- **Tie-breaker:** smallest `ABS(facts.at_ms - wire_events.at_ms)`, then smallest `facts.id`.
- On match: updates `matched_fact_id = fact_id`, `match_method = 'heuristic'`.

**Late-arriving transcripts:** If a wire event is ingested before its local transcript flushes to `facts`, it remains `unlogged` (`matched_fact_id IS NULL`) until the next `ReconcileWireEvents` pass after the transcript syncs, at which point it transitions to `matched`.

### Coverage summary (`WireCoverageSummary`)

Available on both `*Store` and `*Reader` for `[sinceMs, untilMs)` (when both are `0`, unbounded):

- **Top-level fields:** `since_ms`, `until_ms`, `total`, `matched`, `matched_request_id`, `matched_heuristic`, `unlogged`, `coverage_pct` (`0.0` when `total == 0`, else `100.0 * matched / total`), `unlogged_cost_pico`, `unlogged_usd` (`float64(unlogged_cost_pico) / 1e12`), `unpriced_unlogged`.
- **Breakdowns:** `by_agent`, `by_provider`, `by_model` — each slice contains `{key, total, matched, unlogged, unlogged_cost_pico, unlogged_usd}` sorted deterministically by `unlogged DESC, total DESC, key ASC`.
- **Empty-window honesty:** When `total == 0`, `coverage_pct` is `0.0` and CLI table output explicitly prints `"no wire events observed in window"` rather than `"100% coverage"`.

---

## 6. CLI Surface, Activity Collector Integration, and `doctor`

### CLI (`tokenbadger ledger wire`)

| Subcommand | Flags (defaults) | Lock / Open Mode | Exit Codes |
| :--- | :--- | :--- | :--- |
| `ledger wire ingest` | `--profile ""`, `--file <state_dir>/wire-usage.jsonl`, `--json false` | `config.HoldWriter(stateDir)` + `ledger.Open` | `0` ok, `1` I/O or explicit `--file` missing, `2` bad flags, `4` writer busy |
| `ledger wire status` | `--profile ""`, `--days 7` (`0` = all-time), `--json false` | `ledger.OpenReadOnly` (never blocks on writer lock) | `0` ok (including missing ledger → empty summary), `1` DB error, `2` bad flags (e.g. `--days < 0`) |

- `ledger wire ingest` runs `IngestWireJSONL` then `ReconcileWireEvents` and reports `{file, missing, ingested, duplicates, skipped_malformed, skipped_forbidden, skipped_oversize, matched_request_id, matched_heuristic, unlogged_total}`. When the default file is absent, it exits `0` with `missing: true` and zero counts; when an explicit `--file` path is absent, it exits `1`.
- `ledger wire status` renders the coverage summary (window, total/matched/unlogged, coverage %, estimated unlogged USD, and top unlogged breakdowns by agent/provider/model) or emits the `WireCoverageSummary` JSON.

### Activity service auto-ingest

Inside the ledger collector lifecycle (only when the service holds `config.HoldWriter`):
- **Trigger:** Runs once at startup and on a **30-second** periodic ticker, independent of transcript filesystem events.
- **Behavior:** Checks `<state_dir>/wire-usage.jsonl`. If absent, performs a silent no-op (zero log noise on hosts without `yeet-tap`). If present, runs `IngestWireJSONL` + `ReconcileWireEvents`.
- **Failure path:** Any transient I/O or parse error is logged at warn level and retried on the next 30-second tick; it never crashes or stalls transcript collection.

### `doctor` check (`wire-tap`)

Added to `cmd/tokenbadger/doctor.go`:
- **Non-Linux (`runtime.GOOS != "linux"`):** `PASS` — `"optional Linux eBPF wire tap not applicable on <GOOS>"`.
- **Linux, neither `yeetd` nor `wire-usage.jsonl` present:** `PASS` — `"optional local wire tap not installed"` (opt-in feature never triggers false warnings).
- **Linux, `yeetd` active and `wire-usage.jsonl` updated within `24h`:** `PASS` — reports file freshness age and 7-day wire-vs-local coverage % from `OpenReadOnly` (if ledger exists).
- **Linux, `yeetd` installed or `wire-usage.jsonl` present, but `yeetd` inactive or file stale `> 24h`:** `WARN` — reports exact state and remedy (`systemctl --user status yeetd` / restart `yeet-tap`).

---

## 7. Local `yeet` Wire Tap Pack (`pack/yeet-tap/`)

`pack/yeet-tap/` splits pure protocol parsing from effectful kernel/daemon glue so all provider parsing and redaction invariants are verified deterministically under `node --test` without needing root or `yeetd`.

### Component split

1. **Pure parser (`src/llm_parser.js` — zero `yeet:*` imports):**
   - Reassembles HTTP/1.1 requests and responses (including `Transfer-Encoding: chunked` and `text/event-stream` SSE frames) keyed by `(pid, conn_id)`.
   - **Memory bounds:** Per-connection buffer cap of **256 KiB** (excess body bytes are discarded while retaining SSE tail frames where final `usage` objects appear) and idle-connection eviction after **120 seconds**.
   - **Provider detection:** Matches destination `Host` / request path for Anthropic, OpenAI, AWS Bedrock, Google Gemini, OpenRouter, DeepSeek, and Meta Muse.
   - **Usage & TTFT extraction:** Extracts token counters (input, output, cache read, cache write, reasoning), model, provider request ID header, `http_status`, `duration_ms`, and `ttft_ms` (first SSE `data:` frame minus request start; `null` for non-streaming).
   - **Allowlist emission:** Constructs emitted records strictly from the [§3](#3-wire-usage-jsonl-contract) allowlist. All other headers (including `Authorization`, `x-api-key`, `Cookie`) and prompt/completion text are dropped immediately in memory. Verified by secret-canary unit tests.
2. **Kernel probes (`bpf/tls_tap.bpf.c`):**
   - Attaches uprobes/uretprobes to OpenSSL/BoringSSL `SSL_write`, `SSL_write_ex`, `SSL_read`, `SSL_read_ex`, copying bounded chunks (`<= 4096` bytes per ringbuf record, up to `8` chunks / `32 KiB` per call; marks `truncated = true` when capped).
   - Tracks process trees (`sched_process_fork`, `sched_process_exec`, `sched_process_exit`) against known coding agents in `src/agents.txt` (`claude`, `codex`, `gemini`, `opencode`, `pi`, `aider`, `cursor`, etc.) so child `bash`/`node`/`curl` processes inherit their parent agent label.
3. **Effectful `yeet` isolate (`src/main.js`, `service.toml`, `Makefile`):**
   - Runs under signed-out `yeetd` with zero network listeners and zero cloud credentials.
   - Loads `bin/tls_tap.bpf.o`, feeds ringbuf events into `llm_parser.js`, and appends serialized JSONL lines to `~/.local/state/tokenbadger/wire-usage.jsonl` (creating parent dir `0700` and file `0600`).

---

## 8. Failure Modes, Forbidden Behaviors, and Verification

### Risks and mitigations

| Risk | Consequence | Mitigation |
| :--- | :--- | :--- |
| Container TLS (`yolo-jail` Podman) & Go `crypto/tls` | Calls inside containers or Go binaries are invisible to v1 `yeet` uprobes. | Documented in `pack/yeet-tap/README.md` and [§1](#1-principles-and-non-goals) (P5); never reported as 100% host coverage. |
| Large non-streaming response (`> 32 KiB` per `SSL_read`) | Usage JSON at end of response may be truncated. | BPF sets `truncated = true`; SSE streaming frames are small and unaffected. |
| Secret leakage from TLS plaintext | API keys or prompt text written to disk. | Double boundary: allowlist-only emission in `llm_parser.js` (proven by canary tests) + defensive forbidden-key rejection in Go `ParseWireEventLine`. |
| Unbounded `wire-usage.jsonl` growth | Disk bloat over months. | Standard `logrotate` (copytruncate or rename) is safe: `IngestWireJSONL` detects `(dev, ino)` or size shrink and resets offset to `0` with `INSERT OR IGNORE`. |
| Writer lock contention | CLI `ingest` collides with running `tokenbadger-activity.service`. | `config.HoldWriter` enforces one-writer; CLI returns exit `4` (`exitBusy`) cleanly. |

### Forbidden behaviors

- Never run an HTTP server or listening port in `pack/yeet-tap/`.
- Never log raw rejected JSONL lines (which may contain forbidden secrets or prompt text).
- Never pool `ebpf_wire` timing (`ttft_ms`, `duration_ms`) with `sdk`, `tokstats`, `legacy_tokrate`, `core`, or `or-upstream`.
- Never write wire events into `facts`, `minute_usage`, or `run_totals`.
- Never break macOS cross-compilation (`GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger`).

### What done looks like

- `tokenbadger ledger wire ingest --file <fixture>` ingests valid lines idempotently, rejects forbidden-field lines without echoing them, prices events via the catalog, and reconciles matched vs unlogged events against `facts`/`requests`.
- `tokenbadger ledger wire status --days 7 --json` reports coverage %, unlogged USD, and breakdowns by agent/provider/model without acquiring the writer lock.
- `tokenbadger doctor` reports `wire-tap` `PASS` when uninstalled or on macOS, `PASS` with freshness + coverage % when active, and `WARN` when stale/stopped.
- `node --test pack/yeet-tap/tests/*.test.js` passes for all 7 providers, SSE streaming, partial frames, and secret-canary non-leakage.
- `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` succeeds cleanly.

---

## 9. Decision Ledger

| ID | Decision | Provenance |
| :--- | :--- | :--- |
| `D1` | **100% local signed-out `yeetd` + optional `pack/yeet-tap/`** — no cloud login, no proxy, no embedded `cilium/ebpf` in the Go binary. | Author baseline (`10cd527`) |
| `D2` | **Separate `wire_events` table in `ledger.sqlite` schema v9** — never mutates `facts`, `minute_usage`, or `run_totals`. | Author baseline (`10cd527`) |
| `D3` | **Double content-free boundary** — isolate allowlist emission + Go `ParseWireEventLine` defensive rejection of forbidden keys without logging raw line contents. | Author baseline (`10cd527`), refined by designer (2026-12-08; owner may overturn) |
| `D4` | **Strict 1-to-1 deterministic deduplication** — `request_id` exact match against `requests.fact_id` first, then `(model, ±5s, input, output)` heuristic ordered by `at_ms, event_id` with unique partial index on `matched_fact_id`. | Author baseline (`10cd527`), 1-to-1 tie-breaker by designer (2026-12-08; owner may overturn) |
| `D5` | **Per-path incremental cursor in `meta`** — keyed by canonical path hash with `(dev, ino, offset)` rotation/truncation reset so explicit `--file` imports never clobber the default state-dir cursor. | Designer (2026-12-08; owner may overturn) |
| `D6` | **Price `wire_events` once at ingest time** — uses `price.Catalog` with `CacheWriteUnsplit`; unpriced events are retained with `priced = 0`; no retroactive repricing. | Designer (2026-12-08; owner may overturn) |
| `D7` | **Dedicated `ebpf_wire` timing grain** — enforced via `CHECK (timing_grain = 'ebpf_wire')`; never pooled with other timing grains. | Companion research (`docs/research/ebpf-wire-capture.md`), schema constraint by designer (2026-12-08; owner may overturn) |
| `D8` | **30-second activity-service auto-ingest** — silent no-op when `<state_dir>/wire-usage.jsonl` is absent; warn-and-retry on transient errors. | Designer (2026-12-08; owner may overturn) |
| `D9` | **`doctor` `wire-tap` opt-in PASS semantics** — `PASS` on macOS or when uninstalled on Linux; `WARN` only when installed/present but inactive or stale (`> 24h`). | Designer (2026-12-08; owner may overturn) |
