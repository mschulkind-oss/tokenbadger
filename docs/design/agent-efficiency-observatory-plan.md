---
title: "Implementation Plan — Agent Efficiency & Resource Observatory"
date: 2026-12-08
status: accepted
tags: [plan, performance, wire, resources, cache]
summary: "Four-slice build plan implementing docs/design/agent-efficiency-observatory.md: (s1) unlogged wire spend + ebpf_wire performance/retries, (s2) session wall-clock time breakdown, (s3) schema v10 resource_samples + Linux cgroup/proc/GPU sampler, and (s4) cold-cache root-cause attribution."
---

# Implementation Plan — Agent Efficiency & Resource Observatory

Design anchor: [`docs/design/agent-efficiency-observatory.md`](agent-efficiency-observatory.md).

## Slices

### s1 — Unlogged Wire Spend + `ebpf_wire` Performance & Retries
- **Files:**
  - `internal/ledger/wire_events.go`, `internal/ledger/wire_events_test.go`: add `UnloggedWireSummary` (`WHERE matched_fact_id IS NULL`) and `WirePerformanceSummary` (p50/p95 TTFT, p50/p95 duration, cache hit ratio, HTTP 429/5xx retry counts & wasted duration).
  - `internal/activitycli/spend_today.go`, `internal/activitycli/spend_today_test.go`: add `--include-wire` flag rendering a separate `Unlogged (wire)` section without double-counting billed transcript totals.
  - `cmd/tokenbadger/performance.go`, `cmd/tokenbadger/performance_cli_test.go`: support `--grain ebpf_wire` and `--section wire` reading `wire_events` from the ledger when present (never pooled with other grains).
- **Done when:** `go test ./internal/ledger/... ./internal/activitycli/... ./cmd/tokenbadger/...` passes with new tests covering unmatched-only spend, 429/5xx retry stats, and `ebpf_wire` grain isolation.

### s2 — Session Wall-Clock Time Breakdown
- **Files:**
  - `internal/ledger/efficiency.go`, `internal/ledger/efficiency_test.go`: implement `SessionTimeBreakdown(ctx, opts)` partitioning active session time into `ttft_ms`, `streaming_ms`, `retry_ms`, `local_exec_ms`, and `idle_ms` (separately tracked for gaps > 15m).
  - `internal/activitycli/ledger_efficiency.go`, `internal/activitycli/ledger.go`, `cmd/tokenbadger/performance.go`: expose `tokenbadger ledger efficiency [--days N] [--json]` and `tokenbadger performance --section breakdown`.
- **Done when:** unit tests verify exact partition math across 2xx streaming, 429 retry + backoff, local execution gaps, and overnight idle gaps; `just check-ci` passes.

### s3 — Per-Agent & Per-Jail CPU, RAM, and GPU Telemetry (Schema v10)
- **Files:**
  - `internal/ledger/schema.sql`, `internal/ledger/open.go`, `internal/ledger/store.go`, `internal/ledger/resource_samples.go`, `internal/ledger/resource_samples_test.go`: bump `SchemaVersion` `9 → 10`, add v9→v10 migration for `resource_samples`, add `InsertResourceSamples`, `QueryResourceSamples`, and 30-day pruning.
  - `internal/resstat/resstat.go`, `internal/resstat/sampler_linux.go`, `internal/resstat/sampler_other.go`, `internal/resstat/sampler_linux_test.go`: read-only Linux cgroup v2 (`cpu.stat`, `memory.current`), `/proc` agent rollup, and best-effort DRM/NVML GPU stats, plus stub on non-Linux.
  - `internal/activitycli/serve.go`: run the 30 s resource sampler alongside the 30 s wire-ingest ticker in `tokenbadger-activity.service`.
- **Done when:** v9→v10 migration test, cgroup/proc/DRM parser tests, `just check-ci`, and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` all pass.

### s4 — Cold-Cache Root-Cause Attribution
- **Files:**
  - `internal/ledger/cold_cache.go`, `internal/ledger/cold_cache_test.go`: detect cold-cache transitions in `facts`, compute incremental `rebuild_cost_pico`, and classify root cause (`model_switch`, `provider_retry_storm`, `local_build_or_test`, `context_compaction`, `human_idle`, `unknown`) by joining `wire_events` and `resource_samples`.
  - `internal/activitycli/ledger_cold_cache.go`, `internal/activitycli/ledger.go`: add `tokenbadger ledger cold-cache [--days N] [--json]` with cause summary table and top offending sessions/projects.
- **Done when:** unit tests cover all 6 root-cause classifications + rebuild cost math; `just check-ci` and cross-platform Darwin build pass.
