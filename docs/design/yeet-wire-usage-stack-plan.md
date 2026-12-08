---
title: "Local yeet.cx eBPF Wire-Usage Fallback Stack — Implementation Plan"
date: 2026-12-08
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [yeet-wire-usage-stack.md]
next: "Execute s1 (ledger schema v9 + wire_events) through s4 (Justfile + docs + cross-compile check)"
tags: [plan, ebpf, yeet, ledger, fallback-source]
summary: "Four-slice execution plan for docs/design/yeet-wire-usage-stack.md: ledger schema v9 + wire_events, CLI/collector/doctor integration, optional Linux pack/yeet-tap/, and Justfile/docs verification."
vantage:
  status-chip: true
---

# Plan: Local `yeet.cx` eBPF Wire-Usage Fallback Stack

**Status:** 2026-12-08. Verified against `10cd527`.
**Design:** [`yeet-wire-usage-stack.md`](yeet-wire-usage-stack.md) (`stage: DECIDED`, `status: accepted`).
Precedence: the design wins on behavior, the tree wins on fact, this file is the 4-slice build sequence.

> **In short.** Add an opt-in, 100% local Linux eBPF wire-usage fallback stack: SQLite schema v9 `wire_events` with strict 1-to-1 deduplication against local transcripts, `tokenbadger ledger wire` + 30-second activity-service auto-ingest + `doctor` diagnostics, an optional `pack/yeet-tap/` signed-out `yeetd` TLS uprobe pack, and `Justfile`/doc integration.

## Map

| Path | Change |
| :--- | :--- |
| `internal/ledger/store.go`, `schema.sql`, `migrate.go`, `open.go` | Bump `SchemaVersion` from `8` to `9`; create `wire_events` table and indexes (including `wire_events_matched_unique`); update v8→v9 upgrade guard in `open.go` and invoke `migrateWireEvents`. |
| `internal/ledger/wire_events.go`, `wire_events_test.go` (new) | Implement `WireEvent`, `IngestResult`, `ReconcileWireResult`, `WireCoverageSummary`, `ParseWireEventLine` (64 KiB cap, forbidden-key rejection, SHA-256 `event_id`), `IngestWireJSONL` (per-path `meta` cursor, `(dev, ino, offset)` rotation reset, `O_NOFOLLOW`, catalog pricing), `ReconcileWireEvents` (1-to-1 `request_id` then `(model, ±5s, input, output)`), and unit + v8→v9 migration tests. |
| `internal/activitycli/ledger.go`, `ledger_wire.go`, `ledger_wire_test.go` | Add `tokenbadger ledger wire ingest [--profile P] [--file PATH] [--json]` and `tokenbadger ledger wire status [--profile P] [--days N] [--json]`. |
| `internal/activitycli/ledger_serve.go` | Wire startup + 30-second periodic auto-ingest of `<state_dir>/wire-usage.jsonl` inside `startLedger` (only while holding `config.HoldWriter`). |
| `cmd/tokenbadger/doctor.go` | Add opt-in `wire-tap` health check (`PASS` on non-Linux or when uninstalled; `PASS` with freshness + 7d coverage when active; `WARN` when installed/present but inactive or stale > 24h). |
| `pack/yeet-tap/*` (new) | Add `bpf/tls_tap.bpf.c`, `src/llm_parser.js` (pure ES module), `src/agents.txt`, `src/main.js`, `service.toml`, `Makefile`, `README.md`, and `tests/llm_parser.test.js`. |
| `Justfile`, `README.md`, `roadmap.md`, `docs/design/yeet-wire-usage-stack.md` | Add `test-yeet-tap` target, document optional local wire tap, and stamp design `BUILT` with `MEASURED:`/`UNMEASURED:` clauses. |

## Reuse and boundaries

- **Reuse `internal/ledger/price` (`s.cat.Price`)** with `CacheWriteUnsplit` at ingest time; leave unpriced events at `priced = 0` without retroactive repricing.
- **Reuse `internal/ledger` writer lock (`config.HoldWriter`)** in `internal/activitycli/ledger_serve.go`; never open a second concurrent SQLite writer.
- **Keep `wire_events` strictly isolated** from `facts`, `minute_usage`, and `run_totals`, and enforce `timing_grain = 'ebpf_wire'` so wire timings are never pooled with other timing grains.
- **Keep `tokenbadger` pure-Go and unprivileged:** zero `cilium/ebpf`, zero CGO, and zero Linux-only build breaks (`GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` must remain green).

## Traps

- **`internal/ledger/open.go:127` upgrade upper bound.** Currently checks `if upgrade && (h.version < 1 || h.version > 7)` — must be updated to `8` (or `SchemaVersion - 1`) for v8→v9 migration.
- **Hardcoded schema-version assertions.** Check `internal/ledger/open_test.go` and `internal/ledger/collect/migrate_test.go` for hardcoded `SchemaVersion == 8` assertions before bumping to `9`.
- **Activity service file seam.** `internal/activitycli/serve.go` does not exist; the real activity-service ledger loop is `startLedger` in `internal/activitycli/ledger_serve.go`.
- **Doctor state-directory resolution.** Verify how `cmd/tokenbadger/doctor.go` resolves `stateDir` vs `durableDir` so `wire-tap` checks the exact same `<state_dir>/wire-usage.jsonl` path that `ledger wire` uses.
- **SQLite test contention.** Run multi-package Go tests with `-p 1` and pass `-timeout` on every `go test` invocation.

## Tasks

### Task s1: Add ledger schema v9 wire_events table, JSONL ingest, and 1-to-1 deduplication

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/ledger/wire_events.go`, `internal/ledger/wire_events_test.go`
- **Criteria:**
  - **c1:** `SchemaVersion` is bumped to `9` in `internal/ledger/store.go`, `schema.sql`, `migrate.go`, and `open.go`, with v8→v9 migration creating `wire_events` and `wire_events_matched_unique` idempotently.
  - **c2:** `ParseWireEventLine` enforces the 64 KiB cap, rejects forbidden content keys without logging raw payloads, requires `schema == 1` and `timing_grain == "ebpf_wire"`, and derives deterministic SHA-256 `event_id`s.
  - **c3:** `Store.IngestWireJSONL` maintains per-path `(dev, ino, offset)` cursors in `meta`, opens with `O_NOFOLLOW`, prices events via `s.cat.Price`, and `Store.ReconcileWireEvents` performs deterministic 1-to-1 matching (`request_id` then `(model, ±5s, input, output)`) without mutating `facts`, `minute_usage`, or `run_totals`; `go test -timeout 120s ./internal/ledger/...` passes.

Scope:
- Update `internal/ledger/store.go`, `schema.sql`, `migrate.go`, and `open.go` (including the upgrade upper bound at `open.go:127`) for schema v9.
- Implement `internal/ledger/wire_events.go` (`WireEvent`, `IngestResult`, `ReconcileWireResult`, `WireCoverageSummary`, `ParseWireEventLine`, `IngestWireJSONL`, `ReconcileWireEvents`, `WireCoverageSummary` on `Store` and `Reader`).
- Add comprehensive unit and v8→v9 migration tests in `internal/ledger/wire_events_test.go`.

### Task s2: Wire ledger wire CLI, 30s activity-service auto-ingest, and doctor wire-tap check

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/activitycli/ledger_wire.go`, `internal/activitycli/ledger_wire_test.go`
- **Criteria:**
  - **c1:** `tokenbadger ledger wire ingest [--profile P] [--file PATH] [--json]` and `tokenbadger ledger wire status [--profile P] [--days N] [--json]` work against the default `<state_dir>/wire-usage.jsonl` or explicit `--file` and never overwrite the default cursor on manual `--file` imports.
  - **c2:** `startLedger` in `internal/activitycli/ledger_serve.go` runs startup + 30-second periodic auto-ingest of `<state_dir>/wire-usage.jsonl` only while holding `config.HoldWriter`, silently no-oping when the file is absent.
  - **c3:** `cmd/tokenbadger/doctor.go` adds the `wire-tap` check with opt-in `PASS`/`WARN` semantics (`PASS` on non-Linux or uninstalled Linux, `PASS` with freshness + 7d coverage when active, `WARN` when installed/present but inactive or stale > 24h); `go test -timeout 120s ./internal/activitycli ./cmd/tokenbadger` passes.

Scope:
- Add `internal/activitycli/ledger_wire.go` and register the `wire` subcommand in `internal/activitycli/ledger.go`.
- Hook periodic + startup `IngestWireJSONL` + `ReconcileWireEvents` into `startLedger` in `internal/activitycli/ledger_serve.go`.
- Add the `wire-tap` diagnostic check to `cmd/tokenbadger/doctor.go` and unit tests in `internal/activitycli/ledger_wire_test.go`.

### Task s3: Implement optional local yeet wire-tap pack (pack/yeet-tap/)

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `pack/yeet-tap/bpf/tls_tap.bpf.c`, `pack/yeet-tap/src/llm_parser.js`, `pack/yeet-tap/src/agents.txt`, `pack/yeet-tap/src/main.js`, `pack/yeet-tap/service.toml`, `pack/yeet-tap/Makefile`, `pack/yeet-tap/README.md`, `pack/yeet-tap/tests/llm_parser.test.js`
- **Criteria:**
  - **c1:** `pack/yeet-tap/bpf/tls_tap.bpf.c` attaches OpenSSL/BoringSSL `SSL_write`/`SSL_read`/`_ex` uprobes and process-tree tracepoints (`sched_process_fork`/`sched_process_exec`/`sched_process_exit`) emitting bounded ringbuf events.
  - **c2:** `pack/yeet-tap/src/llm_parser.js` is a pure ES module with zero `yeet:*` imports that reassembles HTTP/1.1 + chunked/SSE streams, detects all 7 providers, extracts token/cache/reasoning/TTFT metadata, and emits allowlist-only JSONL records conforming to the schema v1 contract.
  - **c3:** `node --test pack/yeet-tap/tests/*.test.js` passes across all 7 providers, SSE streaming, partial frames, truncation flagging, and secret-canary non-leakage assertions.

Scope:
- Create the `pack/yeet-tap/` directory with BPF C source, pure ES module parser, agent target allowlist, `yeetd` entrypoint (`src/main.js`), `service.toml`, `Makefile`, and `README.md`.
- Write `pack/yeet-tap/tests/llm_parser.test.js` covering all 7 providers, streaming/chunking edge cases, truncation, and prompt/secret non-leakage.

### Task s4: Add Justfile target, update docs, and run cross-platform verification

- **After:** s2, s3
- **Seat:** build
- **Waits on questions:** none
- **Creates:** none
- **Criteria:**
  - **c1:** `Justfile` includes `test-yeet-tap` running `node --test pack/yeet-tap/tests/*.test.js`.
  - **c2:** `README.md` and `roadmap.md` document the optional local `yeet` wire-usage fallback stack, and `docs/design/yeet-wire-usage-stack.md` is stamped `BUILT` with `MEASURED:` and `UNMEASURED:` clauses.
  - **c3:** `just check-ci`, `just test-yeet-tap`, and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` all pass.

Scope:
- Add `test-yeet-tap` to `Justfile`.
- Update `README.md`, `roadmap.md`, and stamp `docs/design/yeet-wire-usage-stack.md`.
- Run `just check-ci`, `just test-yeet-tap`, and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger`.
