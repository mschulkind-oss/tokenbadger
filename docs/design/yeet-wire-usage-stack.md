---
title: "Local yeet.cx eBPF Wire-Usage Fallback Stack"
date: 2026-12-07
status: accepted
tags: [design, ebpf, yeet, ledger, fallback-source]
summary: "Design and 4-slice build plan for a 100% local, zero-cloud, content-free eBPF wire-usage fallback stack built on yeetd + ledger.sqlite schema v9 wire_events + deterministic deduplication against local agent transcripts."
---

# Local `yeet.cx` eBPF Wire-Usage Fallback Stack

**Companion research:** [docs/research/ebpf-wire-capture.md](../research/ebpf-wire-capture.md).

## Architectural Invariants

1. **100% local, zero cloud, zero proxy:** Runs entirely on the local Linux host using signed-out `yeetd` (no `yeet login`) + existing `tokenbadger-activity.service` and `ledger.sqlite`. Off the request path (read-only eBPF ring-buffer copies).
2. **Content-free boundary:** The `yeet` isolate parses HTTP/SSE `usage` metadata in memory and discards all auth headers (`Authorization`, `x-api-key`, `Cookie`) and prompt/completion bodies before writing to `~/.local/state/tokenbadger/wire-usage.jsonl`. TokenBadger's Go ingest parser also rejects/strips any forbidden fields defensively.
3. **Separate evidence grain & zero double-counting:** Wire-observed calls land in a dedicated `wire_events` table (`ledger.sqlite` schema v9), never polluting primary `facts` from local transcripts. Deterministic deduplication (`request_id` exact match, then `(model, ±5s, input, output)` heuristic) partitions wire events into **matched** (already covered by local stores) vs **unlogged** (fallback spend + coverage-gap audit).
4. **Cross-platform TokenBadger binary:** Only the optional `pack/yeet-tap/` Linux helper needs `yeetd` / eBPF. `tokenbadger` itself remains unprivileged and builds/runs on both Linux and macOS.

## Implementation Plan (4 Slices)

### Slice 1 — Ledger Schema v9 (`wire_events`), JSONL Ingestion & Deduplication (`s1`)
- Bump `SchemaVersion` from `8` to `9` in `internal/ledger/store.go`, `internal/ledger/schema.sql`, and `internal/ledger/migrate.go` with `CREATE TABLE IF NOT EXISTS wire_events` and indexes on `(at_ms)`, `(request_id)`, `(matched_fact_id)`, `(agent, at_ms)`.
- Add `internal/ledger/wire_events.go`:
  - `WireEvent` struct + `ParseWireEventLine` (content-free validation, idempotent `event_id` derivation).
  - `Store.IngestWireJSONL(ctx, path)` (incremental byte-offset tracking in `meta`, idempotent `INSERT OR IGNORE`, pricing via catalog).
  - `Store.ReconcileWireEvents(ctx)` (matches unmatched `wire_events` against `facts`/`requests` by `request_id`, then `(model, ±5s, input, output)`).
  - `Store.WireCoverageSummary(ctx, sinceMs, untilMs)` (total, matched, unlogged, coverage %, unlogged USD, breakdowns by agent/provider/model).
- Add thorough tests in `internal/ledger/wire_events_test.go` (including v8→v9 migration).

### Slice 2 — CLI (`ledger wire`), Activity Service Auto-Ingest & `doctor` (`s2`)
- Add `tokenbadger ledger wire ingest [--file PATH] [--json]` and `tokenbadger ledger wire status [--days N] [--json]` in `internal/activitycli/ledger_wire.go` (wired into `internal/activitycli/ledger.go`).
- Wire automatic incremental ingestion + reconciliation of `<state_dir>/wire-usage.jsonl` (when present) into the activity collector loop (`internal/activitycli/serve.go` / collector).
- Add a `wire-tap` check to `cmd/tokenbadger/doctor.go` reporting `yeetd` availability, `wire-usage.jsonl` freshness, and wire-vs-local coverage %.
- Add unit tests in `internal/activitycli/ledger_wire_test.go`.

### Slice 3 — Local `yeet` Wire Tap Pack (`pack/yeet-tap/`) (`s3`)
- Create `pack/yeet-tap/` with:
  - `bpf/tls_tap.bpf.c` — OpenSSL/BoringSSL `SSL_write`/`SSL_read`/`_ex` uprobes + `agentcap`-style LPM-trie process-tree tracking (`sched_process_fork`/`sched_process_exec`) writing bounded chunks to BPF ringbuf `events`.
  - `src/llm_parser.js` — pure ES module (zero `yeet:*` imports, testable under `node --test`) for HTTP/1.1 + chunked/SSE reassembly, provider detection (Anthropic, OpenAI, Bedrock, Gemini, OpenRouter, DeepSeek, Meta Muse), token/cache/reasoning/TTFT extraction, and hard redaction of auth headers and bodies.
  - `src/agents.txt`, `src/main.js` (`yeet` isolate loading `bin/tls_tap.bpf.o` and appending stripped JSONL to `~/.local/state/tokenbadger/wire-usage.jsonl`), `service.toml`, `Makefile`, and `README.md`.
  - `tests/llm_parser.test.js` — comprehensive Node tests covering all providers, SSE streaming, partial frames, and secret-canary non-leakage.

### Slice 4 — `Justfile`, Docs & Final Verification (`s4`)
- Add `test-yeet-tap` target to `Justfile` (`node --test pack/yeet-tap/tests/*.test.js`), document the optional local `yeet` wire tap in `README.md` and `roadmap.md`, stamp `docs/design/yeet-wire-usage-stack.md` `BUILT`, and verify `just check-ci`, `just test-yeet-tap`, and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger`.
