---
title: "Design — Agent Efficiency & Resource Observatory"
date: 2026-12-08
status: accepted
tags: [design, performance, wire, resources, cache]
summary: "Expands TokenBadger from inference spend accounting into a local, content-free Agent Efficiency & Resource Observatory: unlogged wire spend in spend/today, ebpf_wire latency & 429/5xx retries in performance, session wall-clock time breakdown, per-agent/jail CPU/RAM/GPU telemetry (ledger schema v10), and cold-cache root-cause attribution."
---

# Design — Agent Efficiency & Resource Observatory

## Motivation

TokenBadger's expanded [Charter](../charter.md) optimizes coding agents across **both** budgets: **dollars** and **wall-clock / compute time**. With local eBPF wire capture (`pack/yeet-tap/`, ~0.13% CPU) now streaming into `ledger.sqlite` (`wire_events`, schema v9), we have three major blind spots we can close cleanly and locally:

1. **Unlogged wire spend & HTTP retries are trapped in `ledger wire status`.** Roughly ~38% of jailed-agent calls (e.g. ephemeral subagents / `--no-session`) never appear in local transcripts, and HTTP 429/5xx retries never appear in transcripts at all.
2. **Wall-clock time is unattributed.** Developers cannot see what percentage of a session was spent waiting on provider TTFT, streaming output, retrying 429/5xx errors, running local tools/builds, or sitting idle.
3. **Cold prompt caches have no root-cause diagnosis.** When a session suffers a sudden cache miss (e.g. Anthropic 5-minute TTL expiry), transcripts only show a timestamp gap—never whether the gap was a 6-minute `go test` / `clang` CPU spike inside a jail, human idle time, a provider 429 retry storm, or a mid-session model switch.

## Non-Goals & Invariants

- **Never in the request path:** all observation remains read-only (SQLite reads, eBPF ringbufs, Linux cgroup v2 / `/proc` / GPU sysfs).
- **Content-free:** zero prompt bodies, completion bodies, command arguments, or auth headers stored.
- **No double-counting:** `wire_events` are joined into spend views **only** for `WHERE matched_fact_id IS NULL` (unmatched/unlogged calls) and clearly labeled `Unlogged (wire)`.
- **Timing grains never pooled:** `ebpf_wire` stays a distinct, labeled grain in `tokenbadger performance`; it is never averaged with `sdk`, `tokstats`, `legacy_tokrate`, `core`, or `or-upstream`.
- **Cross-platform builds:** Darwin/non-Linux builds remain green via `_linux.go` / `_other.go` build tags (non-Linux resource samplers return empty/unsupported gracefully).

---

## Architecture — Four Composable Slices

### Slice 1 (A): Unlogged Wire Spend + `ebpf_wire` Performance & Retry Visibility

1. **`internal/ledger/wire_events.go` — Wire Analytics Queries:**
   - Add `UnloggedWireSummary(ctx, sinceMS, untilMS)` returning unmatched (`matched_fact_id IS NULL`) request count, tokens, and `cost_pico` grouped by `(provider, model, agent)`.
   - Add `WirePerformanceSummary(ctx, sinceMS, untilMS)` returning per-`(provider, model)` `ebpf_wire` latency percentiles (p50/p95 TTFT, p50/p95 total duration, mean tok/s), cache hit ratio (`cache_read / (input + cache_read)`), and HTTP error/retry counts (`http_status == 429`, `500 <= http_status < 600`, `http_status >= 400`, wasted duration on non-2xx calls).
2. **`internal/activitycli/spend_today.go` & `spend.go` — `--include-wire`:**
   - Add opt-in `--include-wire` flag on `tokenbadger spend today` (and JSON output). When enabled (or when unmatched wire events exist in today's window), render a clearly separated **"Unlogged (wire)"** section/row showing unmatched wire requests, tokens, and estimated USD without mutating or double-counting billed transcript totals.
3. **`cmd/tokenbadger/performance.go` — `ebpf_wire` Grain & `wire-retries` Section:**
   - Accept `--grain ebpf_wire` (and include `ebpf_wire` as its own labeled grain under `--grain all` when `ledger.sqlite` has `wire_events` in the window).
   - Add `--section wire` (also included in `--section all` when wire data exists) reporting `ebpf_wire` TTFT/duration/cache-hit/429/5xx retry stats by provider and model.

### Slice 2 (B): Session Wall-Clock Time Breakdown

1. **`internal/ledger/efficiency.go` — Timeline Derivation:**
   - Given a time window `[sinceMS, untilMS]` (optionally filtered by `agent`, `provider`, or `session_id`), reconstruct non-overlapping session spans from `wire_events` (preferred when present, since `ttft_ms`, `duration_ms`, and `http_status` are exact) and `facts` (fallback for hosts without `yeet-tap`).
   - Partition elapsed session time (ignoring inter-session idle gaps `> idleThreshold`, default `15m`) into five mutually exclusive buckets summing to `100%` of active session wall time:
     - `ttft_ms`: time waiting for first token on successful (`2xx`) calls (`min(ttft_ms, duration_ms)`).
     - `streaming_ms`: time receiving tokens (`duration_ms - ttft_ms`) on `2xx` calls.
     - `retry_ms`: total `duration_ms` of non-2xx (`429`/`5xx`) calls plus short backoff gaps (`<= 60s`) immediately preceding a retry to the same `(provider, model)`.
     - `local_exec_ms`: inter-turn gaps `<= idleThreshold` that are NOT retry backoff (builds, tests, tool execution, subagent work). When `resource_samples` (Slice 3) exist, sub-classify high-CPU/GPU local execution vs. low-CPU wait.
     - `idle_ms`: gaps `> idleThreshold` (reported separately from active session time so overnight pauses do not distort active percentages).
2. **CLI & API Surface:**
   - `tokenbadger performance --section breakdown [--since ...] [--as-of ...] [--format text|json]` (and `tokenbadger ledger efficiency [--days N] [--json]`).

### Slice 3 (C): Per-Agent & Per-Jail CPU, RAM, and GPU Telemetry (`ledger.sqlite` Schema v10)

1. **Schema v10 (`internal/ledger/schema.sql` & `internal/ledger/open.go`):**
   - Bump `SchemaVersion` from `9` → `10` with an idempotent `v9 → v10` migration adding `resource_samples`:
     ```sql
     CREATE TABLE IF NOT EXISTS resource_samples (
         id             INTEGER PRIMARY KEY AUTOINCREMENT,
         at_ms          INTEGER NOT NULL,
         scope          TEXT    NOT NULL, -- 'host' | 'jail' | 'agent'
         scope_id       TEXT    NOT NULL, -- e.g. 'host', container/cgroup name, or 'pi'/'claude'
         cpu_pct        REAL    NOT NULL DEFAULT 0, -- 100.0 = 1 full core
         mem_rss_bytes  INTEGER NOT NULL DEFAULT 0,
         gpu_util_pct   REAL,             -- NULL when no GPU or unavailable
         gpu_mem_bytes  INTEGER,          -- NULL when no GPU or unavailable
         active_procs   INTEGER NOT NULL DEFAULT 0
     );
     CREATE INDEX IF NOT EXISTS idx_resource_samples_at ON resource_samples(at_ms, scope, scope_id);
     ```
   - Retention: prune `resource_samples` older than 30 days during periodic sampling so DB growth stays bounded (~2–5 MB/month at 15 s / 30 s cadence).
2. **Read-Only Resource Sampler (`internal/resstat/`):**
   - `sampler_linux.go` (`//go:build linux`):
     - Host + jail cgroup v2 reader: reads `/sys/fs/cgroup/.../cpu.stat` (`usage_usec` delta → `cpu_pct`) and `memory.current`, discovering active `yolo-jail` / podman / container cgroups cleanly with bounded directory walk.
     - Agent process group rollup: scans `/proc/[pid]/stat` + `/proc/[pid]/comm` for known agent names (`pi`, `claude`, `codex`, `opencode`, `gemini`, `copilot`) to emit `scope='agent'` samples.
     - GPU reader (best-effort, zero hard dependency): reads AMD/Intel `/sys/class/drm/card*/device/gpu_busy_percent` & `mem_info_vram_used`, and falls back to `nvidia-smi --query-gpu=utilization.gpu,memory.used --format=csv,noheader,nounits` only if present on `PATH`.
   - `sampler_other.go` (`//go:build !linux`): returns empty slice with no error so macOS builds and tests stay 100% green.
3. **Daemon Integration (`internal/activitycli/serve.go` / `tokenbadger-activity.service`):**
   - Sample every 30 s alongside the existing 30 s wire-ingest ticker and write to `resource_samples` via the single `ledger.Store` writer.

### Slice 4 (D): Cold-Cache Root-Cause Attribution

1. **Cold-Cache Detection & Cause Classifier (`internal/ledger/cold_cache.go`):**
   - Scan ordered turns within each session (`facts` joined with `wire_events` and `resource_samples` over the preceding inter-turn gap `[prev_at_ms, at_ms]`):
   - A **cold-cache event** occurs when a session previously had a warm cache (`prev_cache_read >= 2000` or `prev_cache_write >= 2000`) and the next turn drops to `cache_read < 0.25 * prev_cache_read` while paying `cache_write >= 2000` (or uncached `input >= 2000`).
   - Estimate the **cold-cache rebuild cost (`rebuild_cost_pico`)**: the incremental cost of writing/reading those tokens uncached vs. what a warm cache read would have cost.
   - Classify each cold-cache event into one primary root cause:
     1. **`model_switch`**: `model` or `provider` changed vs. previous turn.
     2. **`provider_retry_storm`**: `wire_events` in `[prev_at_ms, at_ms]` contains HTTP `429`/`5xx` retries or a single stalled call spanning `>= 50%` of the gap.
     3. **`local_build_or_test`**: gap `>= 4m30s` (default 5m TTL threshold) AND `resource_samples` in `[prev_at_ms, at_ms]` show sustained local compute (`avg_cpu_pct >= 50%` or `max_cpu_pct >= 100%` or `avg_gpu_util_pct >= 25%`).
     4. **`context_compaction`**: gap `< 4m30s`, same model/provider, and total prompt size (`input + cache_read + cache_write`) dropped by `>= 30%`.
     5. **`human_idle`**: gap `>= 4m30s` with low local CPU/GPU (`avg_cpu_pct < 50%`) and no retry storm.
     6. **`unknown`**: no resource samples available or ambiguous trigger.
2. **CLI Surface:**
   - `tokenbadger ledger cold-cache [--days N] [--json]` (and `--section cold-cache` in `tokenbadger performance`): prints total cold-cache count, estimated rebuild USD, and a clean breakdown table by root cause (`local_build_or_test`, `human_idle`, `provider_retry_storm`, `model_switch`, `context_compaction`, `unknown`) with top offending sessions/projects.

## Verification Strategy

- Every slice lands with targeted Go unit tests (including SQLite schema v9→v10 migration tests, synthetic timeline/retry/cold-cache fixtures, and Linux `/proc`/cgroup parser unit tests) and passes `just check-ci` + `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger`.
