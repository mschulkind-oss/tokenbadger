---
title: "Implementation Plan — Agent Efficiency & Resource Observatory"
date: 2026-12-08
status: accepted
stage: DECIDED
planning-actions: none
depends-on:
  - agent-efficiency-observatory.md
tags: [plan, performance, wire, resources, cache]
summary: "Four-slice build plan implementing docs/design/agent-efficiency-observatory.md: (s1, shipped) unlogged wire spend + ebpf_wire performance/retries, (s3) schema v10 resource_samples + Linux cgroup/proc/GPU sampler, (s2) session wall-clock time breakdown, and (s4) cold-cache root-cause attribution."
vantage:
  status-chip: true
---

# Plan: Agent Efficiency & Resource Observatory

**Status:** 2026-12-08 (synchronized with [`agent-efficiency-observatory.md`](agent-efficiency-observatory.md) at `0c5fac6`). `s1` shipped at `a773ed7`; `s3`, `s2`, and `s4` are queued to build.
**Design:** [`agent-efficiency-observatory.md`](agent-efficiency-observatory.md) (all decisions `D-E1`–`D-C3` are settled at `DECIDED`).
Precedence: the design wins on behavior, the tree wins on fact, this file is the build sequence.

> **In short.** Layer schema v10 Linux compute telemetry (`s3`), non-overlapping session wall-clock time breakdown (`s2`), and deterministic cold-cache root-cause attribution (`s4`) onto the single-writer SQLite ledger alongside the already-shipped `s1` wire spend and `ebpf_wire` retry analytics.

## Shipped

- **s1 — Unlogged Wire Spend + `ebpf_wire` Performance & Retries (shipped at `a773ed7`):**
  - `internal/ledger/wire_events.go`, `internal/ledger/wire_events_test.go`: `UnloggedWireSummary` (`WHERE matched_fact_id IS NULL`) and `WirePerformanceSummary` (p50/p95 TTFT, p50/p95 duration, cache hit ratio, HTTP 429/5xx retry counts & wasted duration).
  - `internal/activitycli/spend_today.go`: `--include-wire` opt-in flag rendering a separate `Unlogged (wire)` section without double-counting billed transcript totals.
  - `cmd/tokenbadger/performance.go`: `--grain ebpf_wire` and `--section wire` reading `wire_events` from the ledger when present (never pooled with other grains).

## Map

| Path | Change |
| :--- | :--- |
| `internal/ledger/schema.sql`, `store.go`, `migrate.go`, `open.go`, `resource_samples.go`, `resource_samples_test.go` | Bump `SchemaVersion` `9 → 10`, add `STRICT` `resource_samples` table + `v9 → v10` `migrateResourceSamples` migration, `InsertResourceSamples`, `QueryResourceSamples` (graceful empty on pre-v10 read-only DBs), and 30-day pruning. |
| `internal/resstat/resstat.go`, `sampler_linux.go`, `sampler_other.go`, `sampler_linux_test.go` | Read-only Linux cgroup v2 (`cpu.stat`, `memory.current`, bounded walk depth `<= 4` / `<= 256` dirs), `/proc/[pid]/comm` + `stat` agent rollup (never `cmdline`/`environ`), best-effort DRM sysfs + optional `nvidia-smi` (2 s timeout) GPU stats, tick-0 baseline seeding, and non-Linux stub. |
| `internal/activitycli/ledger_serve.go` | Run `runResourceSampleLoop` (30 s cadence, hourly 30-day prune) alongside `runWireIngestLoop` on the single `ledger.Store` writer in `startLedger`. |
| `internal/ledger/efficiency.go`, `efficiency_test.go` | Implement `SessionTimeBreakdown(ctx, opts)` joining `facts`+`runs` with matched `wire_events` (plus nearby unmatched 429/5xx retries and `(agent, cwd)` unlogged wire streams, with honest `facts_only` fallback), sweeping overlapping spans with priority `retry > ttft > streaming > local_exec`, classifying `<= 60s` retry backoff and `> 15m` `idle_ms`, and splitting `local_exec_ms` into `local_compute_ms`/`local_wait_ms` when `resource_samples` exist. |
| `internal/activitycli/ledger_efficiency.go`, `ledger.go`, `cmd/tokenbadger/performance.go` | Expose `tokenbadger ledger efficiency [--days N] [--agent NAME] [--provider NAME] [--session ID] [--idle-threshold 15m] [--json]` and `tokenbadger performance --section breakdown`. |
| `internal/ledger/cold_cache.go`, `cold_cache_test.go` | Detect cold-cache transitions in `facts` (`cw5m + cw1h + cw_unsplit`, `warm_tokens = max(cache_read, cache_write) >= 2000`), price `rebuild_cost_pico` via `internal/ledger/price/price.go` (`price.Catalog`, tracking `unpriced_events`), and classify all six root causes in deterministic priority order joining `wire_events` and `resource_samples`. |
| `internal/activitycli/ledger_cold_cache.go`, `ledger.go`, `cmd/tokenbadger/performance.go` | Expose `tokenbadger ledger cold-cache [--days N] [--ttl 4m30s] [--top N] [--json]` and `tokenbadger performance --section cold-cache`. |

## Tasks

### Task s3: Add schema v10 resource_samples and read-only Linux CPU/RAM/GPU sampler

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/ledger/resource_samples.go`, `internal/ledger/resource_samples_test.go`, `internal/resstat/resstat.go`, `internal/resstat/sampler_linux.go`, `internal/resstat/sampler_other.go`, `internal/resstat/sampler_linux_test.go`
- **Criteria:**
  - **c1:** `internal/ledger` bumps `SchemaVersion` to `10` with the `STRICT` `resource_samples` table (`CHECK (scope IN ('host','jail','agent'))`), idempotent `v9 → v10` `migrateResourceSamples` migration, `InsertResourceSamples`, `QueryResourceSamples` (returning empty slice without error on pre-v10 read-only DBs), and 30-day retention pruning.
  - **c2:** `internal/resstat` implements a read-only Linux sampler (`//go:build linux`) with injectable filesystem roots for bounded cgroup v2 walks (depth `<= 4`, `<= 256` dirs), `/proc/[pid]/comm` + `stat` agent rollups (never reading `cmdline` or `environ`), DRM sysfs + optional `nvidia-smi` (2 s timeout) host GPU probes, tick-0 baseline seeding, counter-reset clamping, and a non-Linux stub (`//go:build !linux`).
  - **c3:** `internal/activitycli/ledger_serve.go` runs `runResourceSampleLoop` (30 s cadence, hourly 30-day prune) on the single `ledger.Store` writer alongside `runWireIngestLoop`; `go test -timeout 120s ./internal/ledger ./internal/resstat ./internal/activitycli` and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` pass.

Scope:
- Update `internal/ledger/schema.sql`, `store.go`, `migrate.go`, and `open.go` for schema v10 (`resource_samples`) and add `resource_samples.go` + `resource_samples_test.go` testing v9→v10 migration, pre-v10 read-only queries, insert, query, and 30-day prune.
- Implement `internal/resstat` (`resstat.go`, `sampler_linux.go`, `sampler_other.go`, `sampler_linux_test.go`) with unit tests over synthetic `/proc`, `/sys/fs/cgroup`, and `/sys/class/drm` trees.
- Wire `runResourceSampleLoop` into `startLedger` in `internal/activitycli/ledger_serve.go` with clean context cancellation and graceful shutdown wait.

### Task s2: Implement session wall-clock time breakdown across wire events, facts, and resource samples

- **After:** s3
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/ledger/efficiency.go`, `internal/ledger/efficiency_test.go`, `internal/activitycli/ledger_efficiency.go`
- **Criteria:**
  - **c1:** `internal/ledger/efficiency.go` implements `SessionTimeBreakdown(ctx, opts)` joining `facts`+`runs` with matched `wire_events`, absorbing nearby unmatched non-2xx retries, grouping remaining unmatched wire events by `(agent, cwd)` (fallback `(comm, pid)`), and falling back honestly to `timing_source: "facts_only"` (zero fabricated TTFT/streaming) when wire data is absent.
  - **c2:** Timeline partitioning resolves overlapping spans via millisecond sweep (`retry > ttft > streaming > local_exec`), classifies `<= 60s` same-`(provider, model)` post-429/5xx gaps as `retry_ms`, tracks `> 15m` gaps as `idle_ms` outside `active_ms`, optionally splits `local_exec_ms` into `local_compute_ms`/`local_wait_ms` via `QueryResourceSamples` (setting `resource_coverage: false` and `null` sub-fields when absent), and handles empty and single-event windows without `NaN`.
  - **c3:** `tokenbadger ledger efficiency` (`--days`, `--agent`, `--provider`, `--session`, `--idle-threshold`, `--json`) and `tokenbadger performance --section breakdown` expose the breakdown; `go test -timeout 120s ./internal/ledger ./internal/activitycli ./cmd/tokenbadger -run "Test.*(Efficiency|Breakdown|Performance)"` passes.

Scope:
- Add `internal/ledger/efficiency.go` with pure timeline partitioning helpers and SQLite query orchestration, plus `efficiency_test.go` covering 2xx streaming, overlapping parallel turns, 429 retry + backoff, local execution (with and without `resource_samples`), overnight idle, `facts_only` fallback, and empty/single-event sessions.
- Add `internal/activitycli/ledger_efficiency.go` and register `efficiency` in `internal/activitycli/ledger.go`.
- Add `--section breakdown` (and auto-inclusion in `--section all` when sessions exist) in `cmd/tokenbadger/performance.go`.

### Task s4: Implement cold-cache root-cause attribution and CLI reporting

- **After:** s2, s3
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/ledger/cold_cache.go`, `internal/ledger/cold_cache_test.go`, `internal/activitycli/ledger_cold_cache.go`
- **Criteria:**
  - **c1:** `internal/ledger/cold_cache.go` detects cold-cache transitions in `facts` joined with `runs` using `cache_write = cw5m + cw1h + cw_unsplit`, `prev.warm_tokens = max(cache_read, cache_write) >= 2000`, `curr.cache_read < 0.25 * prev.warm_tokens`, and `curr.cache_write >= 2000 || curr.input >= 2000`.
  - **c2:** Incremental `rebuild_cost_pico` is priced via `internal/ledger/price/price.go` (`price.Catalog`: `max(0, actual_prompt_pico - counterfactual_warm_pico)`, tracking `unpriced_events` explicitly), and each event is classified into exactly one root cause in strict priority order: `model_switch > provider_retry_storm > local_build_or_test > context_compaction > human_idle > unknown`.
  - **c3:** `tokenbadger ledger cold-cache` (`--days`, `--ttl`, `--top`, `--json`) and `tokenbadger performance --section cold-cache` render cause breakdowns and top offending sessions/workspaces; `go test -timeout 120s ./internal/ledger ./internal/activitycli ./cmd/tokenbadger -run "Test.*(ColdCache|Performance)"` and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` pass.

Scope:
- Add `internal/ledger/cold_cache.go` and `cold_cache_test.go` covering all six root causes, priority tie-breaking, `4m30s..15m` gap without `resource_samples` (`unknown`) vs `>= 15m` (`human_idle`), `price.Catalog` rebuild cost math, and unpriced model accounting.
- Add `internal/activitycli/ledger_cold_cache.go` and register `cold-cache` in `internal/activitycli/ledger.go`.
- Add `--section cold-cache` (and auto-inclusion in `--section all` when cold-cache events exist) in `cmd/tokenbadger/performance.go`.
