---
title: "Agent Efficiency & Resource Observatory: Wire Reality, Wall-Clock Time, Compute Telemetry, and Cold-Cache Attribution"
status: accepted
stage: CURRENT
verified: 2026-12-08
verified_commit: 7b06301
covers:
  - internal/ledger/wire_events.go
  - internal/ledger/efficiency.go
  - internal/ledger/resource_samples.go
  - internal/ledger/cold_cache.go
  - internal/ledger/schema.sql
  - internal/ledger/store.go
  - internal/ledger/migrate.go
  - internal/ledger/open.go
  - internal/resstat/resstat.go
  - internal/resstat/sampler_linux.go
  - internal/resstat/sampler_other.go
  - internal/activitycli/spend_today.go
  - internal/activitycli/ledger.go
  - internal/activitycli/ledger_serve.go
  - internal/activitycli/ledger_efficiency.go
  - internal/activitycli/ledger_cold_cache.go
  - cmd/tokenbadger/performance.go
tags: [reference, performance, wire, resources, cache, ledger]
summary: "As-built reference for TokenBadger's Agent Efficiency & Resource Observatory: unmatched wire spend & ebpf_wire retry analytics, non-overlapping session wall-clock time partitioning, schema v10 per-agent/jail/host CPU/RAM/GPU telemetry, and deterministic cold-cache root-cause attribution."
vantage:
  status-chip: true
---

# Agent Efficiency & Resource Observatory: Wire Reality, Wall-Clock Time, Compute Telemetry, and Cold-Cache Attribution

**Status:** Verified against `7b06301`. All four observatory capabilities are live on `main`: unlogged wire spend and `ebpf_wire` retry analytics (`a773ed7`), schema v10 `resource_samples` and Linux compute telemetry (`133c845`), session wall-clock time breakdown (`9b44cce`), and cold-cache root-cause attribution (`8165a23`). All architectural decisions ([D-E1](#settled-decisions)–[D-C3](#settled-decisions)) are recorded in [Settled Decisions](#settled-decisions).

TokenBadger joins local eBPF (extended Berkeley Packet Filter) wire events (`wire_events`), transcript `facts`, and read-only Linux cgroup v2 (control groups v2), `/proc`, and GPU telemetry (`resource_samples`) on one `ledger.sqlite` timeline. This local, content-free observatory attributes both dollars and wall-clock session time, and it explains why prompt caches go cold.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Unlogged wire spend & `ebpf_wire` performance | `internal/ledger/wire_events.go`, `internal/activitycli/spend_today.go`, `cmd/tokenbadger/performance.go` | `UnloggedWireSummary`, `WirePerformanceSummary`, `--include-wire`, `--grain ebpf_wire`, `--section wire` |
| Session wall-clock time breakdown | `internal/ledger/efficiency.go`, `internal/activitycli/ledger_efficiency.go`, `cmd/tokenbadger/performance.go` | `SessionTimeBreakdown`, `SessionTimeBreakdownOptions`, `SessionTimeBreakdownReport`, `partitionSessionTimeline`, `sweepTimelineSpans`, `runLedgerEfficiency` |
| Schema v10 `resource_samples` & read-only sampler | `internal/ledger/schema.sql`, `internal/ledger/migrate.go`, `internal/ledger/resource_samples.go`, `internal/resstat/`, `internal/activitycli/ledger_serve.go` | `SchemaVersion = 10`, `migrateResourceSamples`, `InsertResourceSamples`, `QueryResourceSamples`, `PruneResourceSamples`, `ResourceRetentionDays`, `resstat.Sample`, `runResourceSampleLoop` |
| Cold-cache root-cause attribution | `internal/ledger/cold_cache.go`, `internal/activitycli/ledger_cold_cache.go`, `cmd/tokenbadger/performance.go` | `ColdCacheAttribution`, `ColdCacheOptions`, `ColdCacheReport`, `classifyColdCacheCause`, `priceColdCacheRebuild`, `runLedgerColdCache` |

**Reads with:** [`charter.md`](../charter.md) (Pillar 5 mandate and non-goals), [`yeet-wire-usage-stack.md`](yeet-wire-usage-stack.md) (`wire_events` schema v9 contract), [`sqlite-usage-ledger.md`](sqlite-usage-ledger.md) (one-writer SQLite invariants), [`performance-analytics.md`](performance-analytics.md) (timing-grain isolation), and [`roadmap.md`](../../roadmap.md) (P0 #5 shipped).

---

## 1. Standing Invariants

Every observatory subsystem obeys the invariants of TokenBadger's [Charter](../charter.md), [SQLite Usage Ledger](sqlite-usage-ledger.md), and [Performance Analytics](performance-analytics.md):

1. **Never in the request path.** All observation is read-only and out-of-band (SQLite queries, eBPF ring buffers, Linux cgroup v2, `/proc`, and GPU `sysfs`, the Linux kernel `/sys` virtual filesystem). If TokenBadger stops, coding agents run unaffected.
2. **Content-free by construction.** Prompt bodies, completion bodies, command arguments (`/proc/[pid]/cmdline`), environment variables (`/proc/[pid]/environ`), and auth headers are excluded by construction: `forbiddenWireKeys` in `internal/ledger/wire_events.go` rejects prompt/completion/auth keys at ingest, and `rg -n "ReadFile|Open" internal/resstat/sampler_linux.go` confirms the resource sampler reads only `/proc/stat`, `/proc/meminfo`, `cpu.stat`, `memory.current`, `cgroup.procs`, `/proc/[pid]/comm`, `/proc/[pid]/stat`, and DRM `gpu_busy_percent`/`mem_info_vram_used`.
3. **No double-counting.** `wire_events` enter spend totals strictly via `WHERE matched_fact_id IS NULL` and render under an explicit `Unlogged (wire)` label separate from billed transcript totals.
4. **Timing grains never pooled.** `ebpf_wire` (eBPF socket/TLS write-to-read boundary) remains a distinct, labeled grain in `tokenbadger performance`. It is never averaged with `sdk`, `tokstats`, `legacy_tokrate`, `core`, or `or-upstream`.
5. **Single writer, serialized mutations.** Only the `ledger.Store` held by `tokenbadger activity serve` (`internal/activitycli/ledger_serve.go`, `db.SetMaxOpenConns(1)`) writes `resource_samples` alongside `(*collect.Collector).Run` (`internal/ledger/collect/collect.go`) and `runWireIngestLoop`. CLI query commands open `ledger.sqlite` read-only (`OpenReadOnly`).
6. **Honest degradation, no silent fallbacks.** Missing `wire_events`, missing `resource_samples`, or unpriced models surface explicitly as `null`, `unknown`, or coverage flags — never fabricated as `$0` or `0%`.
7. **Cross-platform builds.** Non-Linux targets (such as macOS/Darwin) compile cleanly via `//go:build linux` and `//go:build !linux` build tags; non-Linux samplers return `nil, nil` with zero runtime overhead.

---

## 2. Unlogged Wire Spend & `ebpf_wire` Performance

1. **Wire analytics queries (`internal/ledger/wire_events.go`):**
   - `UnloggedWireSummary(ctx, sinceMS, untilMS)` aggregates `wire_events` where `matched_fact_id IS NULL` grouped by `(provider, model, agent)`. It returns request counts, token counts, priced `cost_pico` (exact integer picodollars, where `1 USD = 10^12` picodollars per `picoPerUSD` in `internal/ledger/price/price.go`) / USD, and `unpriced` count.
   - `WirePerformanceSummary(ctx, sinceMS, untilMS, providerFilter, modelFilter)` computes per-`(provider, model)` `ebpf_wire` p50/p95 TTFT (Time to First Token), p50/p95 total duration, mean output tok/s, cache hit percentage (`cache_read / (input + cache_read)`), and HTTP error counts (`429`, `5xx`, `>= 400`, and `wasted_retry_ms`).
2. **Spend view (`internal/activitycli/spend_today.go`):**
   - `tokenbadger spend today --include-wire` renders a separated **`Unlogged (wire)`** section below the billed transcript tables without mutating billed totals.
3. **Performance CLI (`cmd/tokenbadger/performance.go`):**
   - Accepts `--grain ebpf_wire` and `--section wire` (auto-included in `--section all` when `wire_events` exist in the requested window), keeping `ebpf_wire` isolated from all other timing grains.

---

## 3. Session Wall-Clock Time Breakdown

### 3.1 Pure Timeline Derivation (`internal/ledger/efficiency.go`)

`SessionTimeBreakdown` separates SQLite loading from pure timeline partitioning (`partitionSessionTimeline` and `sweepTimelineSpans`). It accepts `[sinceMS, untilMS)`, optional `agent`, `provider`, and `session_id` filters, `IdleThresholdMS` (default `DefaultIdleThresholdMS` = `15m` / `900_000 ms`), and `RetryBackoffMaxMS` (default `DefaultRetryBackoffMaxMS` = `60s` / `60_000 ms`):

1. **Source Precedence & Session Grouping ([D-E1](#settled-decisions)):**
   - **Wire-enriched sessions (at least one selected wire event):**
     - Load transcript `facts` joined with `runs` (grouped by `(runs.harness, runs.session_id)`) and `LEFT JOIN wire_events` on `wire_events.matched_fact_id = facts.id`. Both timestamps must fall in `[sinceMS, untilMS)` for a match. If only the fact falls inside, it still counts toward `transcript_facts`.
     - `--provider` prefers an explicit `facts.other_provider` over the wire endpoint. A request recorded as `openai-codex` stays separate from `openai` even if both use the same endpoint. Unmatched wire events lack that transcript evidence, so filtering them by endpoint cannot establish which subscription sent a retry.
     - For each transcript session span `[session_first_ms - 60s, session_last_ms + 60s]`, attach unmatched non-2xx (`http_status >= 400`) `wire_events` whose `agent` matches `runs.harness` (or whose `cwd` matches the session workspace). HTTP 429/5xx retries, which never produce transcript lines, are attributed to the session that triggered them.
     - Remaining unmatched `wire_events` (`matched_fact_id IS NULL` and not absorbed as a transcript retry) are grouped by `(agent, cwd)` — falling back to `(comm, pid)` when `agent == ""` — and split into synthetic sessions at inter-event gaps `> IdleThresholdMS`.
   - **Facts-only fallback (no selected wire events):**
     - Group `facts` by `(runs.harness, runs.session_id)`.
     - Set `ttft_ms = 0`, `streaming_ms = 0`, `retry_ms = 0`, `timing_source = "facts_only"`, and `wire_coverage_pct = 0`. Only inter-turn `local_exec_ms` and `idle_ms` are populated; TTFT and streaming splits are never fabricated from transcript timestamps.

2. **Span Bounds & Overlap Resolution:**
   - For a wire-backed event with `duration_ms > 0`: `end_ms = at_ms`, `start_ms = max(0, at_ms - duration_ms)`.
     - On `2xx` (`200 <= http_status < 300`, or `http_status == 0` when wire status is absent):
       - If `ttft_ms` is present and `> 0`: `ttft_span = [start_ms, start_ms + min(ttft_ms, duration_ms))`, `stream_span = [start_ms + min(ttft_ms, duration_ms), end_ms)`.
       - If `ttft_ms` is `NULL` or `<= 0`: the entire `[start_ms, end_ms)` is `streaming_ms` and `missing_ttft_count` increments.
     - On non-2xx (`http_status >= 400`): the entire `[start_ms, end_ms)` is `retry_ms`.
   - For events with `duration_ms` absent or `<= 0`: zero-width point at `at_ms` (contributes only to inter-event gap calculation).
   - **Parallelism and overlapping spans:** `sweepTimelineSpans` sweeps intervals chronologically so each millisecond of active wall clock belongs to at most one bucket with deterministic precedence `retry > ttft > streaming > local_exec`. Active buckets always sum to `100%` of `active_ms` and never exceed elapsed wall-clock time.

3. **Inter-Event Gap Partitioning ([D-E2](#settled-decisions), [D-E3](#settled-decisions)):**
   - For each positive gap `(prev_end_ms, next_start_ms)` between consecutive merged request spans in a session:
     - **`retry_ms` (backoff):** `prev` ended with HTTP `429` or `5xx` (`500 <= status < 600`), `next` targets the same `(provider, model)` (or same `provider` if `model == ""`), and `gap_ms <= RetryBackoffMaxMS` (`60s`).
     - **`idle_ms`:** `gap_ms > IdleThresholdMS` (`15m`). Tracked outside `active_ms` so overnight or lunch pauses do not distort active session percentages.
     - **`local_exec_ms`:** all other positive gaps `<= IdleThresholdMS`.
   - **Optional compute vs. wait sub-split ([D-E3](#settled-decisions)):** When `resource_samples` ([§4](#4-per-agent--per-jail-cpu-ram-and-gpu-telemetry-schema-v10)) exist in `[gap_start, gap_end]`, `splitLocalExecWithResources` sub-classifies each `local_exec` gap into:
     - `local_compute_ms`: gap overlaps at least one matching `jail`/`agent` (or `host` fallback) sample with `cpu_pct >= 50.0` or `gpu_util_pct >= 25.0`.
     - `local_wait_ms`: gap has resource samples, all below compute thresholds (low-CPU tool I/O, network waits, human reading).
     - When no `resource_samples` exist for the window, `resource_coverage` is `false` and `local_compute_ms` / `local_wait_ms` are `null` (`null` in JSON, `—` in text).

4. **Degenerate Inputs:**
   - Zero events in window: `sessions: 0`, `active_ms: 0`, `idle_ms: 0`, active-time percentage fields `null` (rendered as `—`, never `NaN` or `0.0%`).
   - Single-event session: `local_exec_ms = 0`, `idle_ms = 0`, `active_ms = ttft_ms + streaming_ms + retry_ms`.
   - Undated facts (`at_ms IS NULL`): excluded from the timeline and counted in `undated_excluded`.

### 3.2 CLI Surface

- `tokenbadger ledger efficiency [--days N] [--agent NAME] [--provider NAME] [--session ID] [--idle-threshold DURATION] [--json]` (defaults: `--days 7`, `--idle-threshold 15m`; `internal/activitycli/ledger_efficiency.go`).
- `tokenbadger performance --section breakdown [--since RFC3339] [--as-of RFC3339] [--provider NAME] [--format text|json]` (`cmd/tokenbadger/performance.go`). Included in `--section all` only when the ledger exists and has `>= 1` session in the window.
- `wire_coverage_pct` is the percentage of selected dated transcript facts with an in-window wire match. When `transcript_facts` is zero, even for a wire-only session, text displays `—` and JSON retains numeric `0` for compatibility.
- Output discloses `timing_source` (`wire_enriched` vs. `facts_only`), `wire_coverage_pct`, `resource_coverage`, `sessions`, `active_ms`, `idle_ms`, and the four active-time percentages (`ttft_pct`, `streaming_pct`, `retry_pct`, `local_exec_pct`, summing to `100%` when `active_ms > 0`).

---

## 4. Per-Agent & Per-Jail CPU, RAM, and GPU Telemetry (Schema v10)

### 4.1 Schema v10 & Migration ([D-R1](#settled-decisions))

`SchemaVersion` is `10` in `internal/ledger/store.go`. `internal/ledger/schema.sql` defines `resource_samples`, `migrateResourceSamples` (`internal/ledger/migrate.go`) migrates v9 databases in one `s.write` transaction, and `Open` (`internal/ledger/open.go`) invokes it after the standard `backupBefore` copy:

```sql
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
```

- **Migration semantics:** `migrateResourceSamples` checks `PRAGMA user_version == 9`, executes `CREATE TABLE IF NOT EXISTS` and `CREATE INDEX IF NOT EXISTS`, sets `PRAGMA user_version = 10`, and bumps `generation`.
- **Pre-v10 read-only compatibility:** `OpenReadOnly` on an unmigrated v9 database succeeds; `QueryResourceSamples` (`internal/ledger/resource_samples.go`) detects a missing `resource_samples` table (`isMissingTableErr`) and returns an empty slice with `nil` error.

### 4.2 Read-Only Resource Sampler (`internal/resstat/`, [D-R3](#settled-decisions))

`resstat.Options` accepts injectable filesystem roots (`/proc`, `/sys/fs/cgroup`, `/sys/class/drm`) and an injectable `GPUCommandRunner` so OS parsing stays pure and unit-testable:

1. **Linux implementation (`internal/resstat/sampler_linux.go`, `//go:build linux`):**
   - **Host scope (`scope='host', scope_id='host'`):**
     - CPU: `readHostStat` computes the delta of busy `jiffies` (Linux kernel clock ticks reported in `/proc/stat`) divided by total `jiffies`, scaled by `runtime.NumCPU() * 100.0` so `100.0 = 1 full core` across all three scopes.
     - Memory: `readHostMemUsedBytes` computes `MemTotal - MemAvailable` (in bytes) from `/proc/meminfo`.
     - GPU (best-effort, host scope only): `probeHostGPU` calls `probeDRMGPU` to read `/sys/class/drm/card*/device/gpu_busy_percent` and `mem_info_vram_used` via DRM (Linux Direct Rendering Manager `sysfs`), taking max utilization and sum of VRAM across readable cards. Only if no DRM card reports utilization and `nvidia-smi` (NVIDIA GPU management CLI) is found via `exec.LookPath` once at sampler construction, invokes `nvidia-smi --query-gpu=utilization.gpu,memory.used --format=csv,noheader,nounits` with a `2s` context timeout (`parseNvidiaSMIOutput` converts MiB to bytes). If neither succeeds, emits `NULL` for both GPU columns.
   - **Jail scope (`scope='jail', scope_id=<cgroup_name>`):**
     - `scanCgroups` performs a bounded breadth-first walk of `/sys/fs/cgroup` capped by `maxCgroupDepth = 4` and `maxCgroupDirs = 256` (`internal/resstat/sampler_linux.go`).
     - `isJailCgroupName` matches leaf cgroups for known jail/container patterns (`yolo-jail*`, `libpod-*`, `docker-*`, `containerd-*`, or `*.scope` containing `yolo`/`podman`).
     - `readCgroupDir` reads `cpu.stat` (`usage_usec` delta / wall `delta_usec` * `100.0`), `memory.current` (bytes), and line count of `cgroup.procs` (`active_procs`).
   - **Agent scope (`scope='agent', scope_id=<agent_name>`):**
     - `scanProcs` walks numeric PID directories in `/proc` and opens only `/proc/[pid]/comm` and `/proc/[pid]/stat` (verified via `rg -n "ReadFile|Open" internal/resstat/sampler_linux.go`, scope: `internal/resstat/sampler_linux.go`, and enforced in `internal/resstat/sampler_linux_test.go` by setting `0o000` permissions on `cmdline` and `environ`).
     - `parseProcStat` sums `utime` (user-mode CPU clock ticks) and `stime` (kernel-mode CPU clock ticks) to compute the `jiffies` delta, and multiplies Resident Set Size (`RSS`) pages by `os.Getpagesize()`.
     - Matching processes are grouped by known agent binary names (`pi`, `claude`, `codex`, `opencode`, `gemini`, `copilot`), summing CPU%, RSS bytes, and `active_procs` per agent.
   - **Baseline & counter-reset handling:**
     - Tick 0 seeds previous CPU counters and returns no CPU-delta rows (preventing cold-start spikes).
     - If a PID exits, wraps, or a cgroup is recreated (negative delta), the delta clamps to `0` and vanished PIDs/cgroups are evicted from the sampler's state map on every tick.
2. **Non-Linux implementation (`internal/resstat/sampler_other.go`, `//go:build !linux`):**
   - Imports only `"context"` (verified via `cat internal/resstat/sampler_other.go`, scope: `internal/resstat/sampler_other.go`); `(*Sampler).Sample` returns `nil, nil`.

### 4.3 Daemon Integration & Retention ([D-R2](#settled-decisions))

- **Trigger:** `internal/activitycli/ledger_serve.go` starts `runResourceSampleLoop(ctx, store, sampler, 30*time.Second)` alongside `runWireIngestLoop` inside `startLedger`, and waits for its `done` channel on shutdown before closing `store`.
- **Single-writer safety:** Writes go through `store.InsertResourceSamples(ctx, samples)` inside `s.write(...)` on the single `ledger.Store` handle (`db.SetMaxOpenConns(1)`).
- **Retention pruning:** Retention is `30 days` (`ledger.ResourceRetentionDays = 30` in `internal/ledger/resource_samples.go`). `runResourceSampleLoop` calls `PruneResourceSamples` (`DELETE FROM resource_samples WHERE at_ms < ?`) once after the first successful insert and every `resourcePruneEvery = 120` ticks (~1 hour at the 30 s cadence, `internal/activitycli/ledger_serve.go`), bounding retained history to 30 days (`86,400` 30-second ticks).
- **Failure path:** Unreadable cgroups, vanished PIDs, or missing GPU files are skipped at `slog.Debug`. A failed SQLite write logs `slog.Warn` and retries on the next 30 s tick without blocking `activity serve`.

---

## 5. Cold-Cache Root-Cause Attribution

### 5.1 Detection Algorithm (`internal/ledger/cold_cache.go`, [D-C1](#settled-decisions))

`ColdCacheAttribution` scans `facts` joined with `runs` within `[sinceMS, untilMS)`, excluding undated rows (`facts.at_ms IS NULL`), ordered by `(runs.harness, runs.session_id, facts.at_ms ASC, facts.id ASC)`:

- Per-fact token quantities:
  - `cache_read = COALESCE(facts.cache_read, 0)`
  - `cache_write = COALESCE(facts.cw5m, 0) + COALESCE(facts.cw1h, 0) + COALESCE(facts.cw_unsplit, 0)`, where `cw5m` is 5-minute ephemeral prompt-cache write tokens, `cw1h` is 1-hour prompt-cache write tokens, and `cw_unsplit` is prompt-cache write tokens whose TTL tier was not split by the source.
  - `input = COALESCE(facts.input, 0)`
  - `prompt_total = input + cache_read + cache_write`
  - `warm_tokens = max(cache_read, cache_write)`
- Effective provider identity: matched `wire_events.provider` (if non-empty); else `"bedrock"` when `facts.bedrock == 1`; else `facts.other_provider` (if non-empty and not `"?"`); else `"anthropic"` when `facts.harness == "claude"` and `facts.bedrock == 0`; else `""`.
- A **cold-cache event** fires on consecutive turns `(prev, curr)` in the same `(harness, session_id)` when all three hold:
  1. `prev.warm_tokens >= MinWarmTokens` (default `2000` tokens),
  2. `curr.cache_read < 0.25 * prev.warm_tokens`, and
  3. `curr.cache_write >= MinWarmTokens` OR `curr.input >= MinWarmTokens`.

### 5.2 Incremental Rebuild Cost (`rebuild_cost_pico`, [D-C2](#settled-decisions))

`priceColdCacheRebuild` prices each cold-cache event through `price.Catalog` in `internal/ledger/price/price.go`:

- `actual_prompt` prices `curr`'s prompt tokens (`input`, `cache_read`, `cw5m`, `cw1h`, `cw_unsplit`, with `output = 0`) using `Catalog.Price` (Bedrock) or `Catalog.PriceRoute` (non-Bedrock provider) at `curr`'s model, `wire_model`, tier, and timestamp.
- Counterfactual `warm_prompt` (`output = 0`):
  - If `curr.cache_write >= MinWarmTokens`: sets `cw5m = cw1h = cw_unsplit = 0` and adds `curr.cache_write` to `cache_read`.
  - Else (`curr.input >= MinWarmTokens`): sets `input = 0` and adds `curr.input` to `cache_read`.
- When both `actual_prompt.Priced` and `warm_prompt.Priced`: `rebuild_cost_pico = max(0, actual_prompt.CostPico - warm_prompt.CostPico)` and `rebuild_cost_priced = true`.
- Otherwise: `rebuild_cost_pico = 0`, `rebuild_cost_priced = false`, and `unpriced_events` increments in the summary.

### 5.3 Root-Cause Classification ([D-C3](#settled-decisions))

For each cold-cache event with `gap_ms = curr.at_ms - prev.at_ms` (clamped `>= 0`) and configurable cache time-to-live (TTL) threshold `ttl_ms` (default `4m30s` = `270_000 ms`, giving a 30 s margin on Anthropic's 5-minute ephemeral TTL), `classifyColdCacheCause` assigns exactly one cause in strict priority order:

| Priority | Cause | Condition |
| :---: | :--- | :--- |
| 1 | `model_switch` | `curr.model != prev.model` OR (`effective_provider(curr) != ""` AND `effective_provider(prev) != ""` AND `effective_provider(curr) != effective_provider(prev)`). |
| 2 | `provider_retry_storm` | `wire_events` in `[prev.at_ms, curr.at_ms]` (matching the session's `agent`/`harness` or matched to `curr.id`) contains `>= 1` HTTP `429`/`5xx` event, OR a single wire event with `duration_ms >= 0.5 * gap_ms` and `gap_ms >= 30_000`. |
| 3 | `local_build_or_test` | `gap_ms >= ttl_ms` AND `resource_samples` in `[prev.at_ms, curr.at_ms]` (preferring matching `jail`/`agent` scope when present, else `host`) show `avg_cpu_pct >= 50.0` OR `max_cpu_pct >= 100.0` OR `avg_gpu_util_pct >= 25.0`. |
| 4 | `context_compaction` | `gap_ms < ttl_ms` AND `curr.prompt_total <= 0.70 * prev.prompt_total` (`>= 30%` prompt size drop on the same model/provider). |
| 5 | `human_idle` | (`gap_ms >= ttl_ms` AND `resource_samples` exist in `[prev.at_ms, curr.at_ms]` with `avg_cpu_pct < 50.0`, `max_cpu_pct < 100.0`, and `avg_gpu_util_pct < 25.0` or `NULL`) OR (`gap_ms >= 15m` when no `resource_samples` exist). |
| 6 | `unknown` | All remaining events (including `4m30s <= gap_ms < 15m` without `resource_samples`, or `< 4m30s` provider-side cache evictions). |

### 5.4 CLI Surface

- `tokenbadger ledger cold-cache [--days N] [--ttl DURATION] [--top N] [--json]` (defaults: `--days 7`, `--ttl 4m30s`, `--top 10`; `internal/activitycli/ledger_cold_cache.go`).
- `tokenbadger performance --section cold-cache [--since RFC3339] [--as-of RFC3339] [--format text|json]` (`cmd/tokenbadger/performance.go`; included in `--section all` when the ledger exists and has `>= 1` cold-cache event in the window).
- Reports total cold-cache events, total estimated rebuild USD (plus `unpriced_events` when non-zero), cause breakdown across all six causes (count, share %, rebuild USD), and top offending sessions/workspaces.
- Zero cold-cache events renders an explicit empty-state note and valid JSON with `events: 0`, `rebuild_cost_usd: 0`, and empty `by_cause` / `top_sessions` arrays.

---

## Settled Decisions

All entries below are **designer decisions** dated `2026-12-08` (overturnable by the owner), derived from TokenBadger's [Charter](../charter.md) and standing engineering invariants.

| ID | Date | Decision | Rejected alternatives | Rationale | Provenance |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **D-E1** | 2026-12-08 | Session breakdown joins `facts`+`runs` with matched `wire_events`, absorbs nearby unmatched non-2xx retries, groups remaining unlogged wire events by `(agent, cwd)`, and falls back to `facts_only` (no fabricated TTFT/streaming) when wire data is absent. | (a) Grouping exclusively by `wire_events` (loses `session_id` and breaks hosts without eBPF); (b) synthesizing TTFT/streaming splits from transcript timestamps (fabricates unmeasured timing). | `awk '/CREATE TABLE IF NOT EXISTS wire_events/,/STRICT;/' internal/ledger/schema.sql` confirms `wire_events` has no `session_id` column (only `agent`, `comm`, `pid`, `cwd`, and `matched_fact_id`); absorbing retries keeps 429 storms visible while `facts_only` honors no-silent-fallbacks. | Designer decision (overturnable by owner) |
| **D-E2** | 2026-12-08 | Overlapping spans resolve by strict millisecond sweep with priority `retry > ttft > streaming > local_exec`; retry backoff requires prior `429`/`5xx`, same `(provider, model)`, and gap `<= 60s`; gaps `> 15m` are reported separately as `idle_ms`. | (a) Summing overlapping spans directly (pushes percentages above 100% during parallel subagents); (b) folding `> 15m` pauses into `local_exec_ms` (distorts active ratios with overnight idle). | Keeps active buckets bounded at 100% of wall-clock active time and isolates long human pauses. | Designer decision (overturnable by owner) |
| **D-E3** | 2026-12-08 | `local_exec_ms` splits into `local_compute_ms` / `local_wait_ms` only when overlapping `resource_samples` exist (`cpu_pct >= 50%` or `gpu_util_pct >= 25%`); otherwise reports `resource_coverage: false` and `null` sub-fields. | Defaulting `local_compute_ms` to `0` when `resource_samples` are absent (misleads readers into seeing 0% compute on unsampled hosts). | Preserves honest degradation on hosts where [§4](#4-per-agent--per-jail-cpu-ram-and-gpu-telemetry-schema-v10) telemetry is not running. | Designer decision (overturnable by owner) |
| **D-R1** | 2026-12-08 | `resource_samples` uses SQLite `STRICT`, `INTEGER PRIMARY KEY`, and `CHECK (scope IN ('host','jail','agent'))` in schema v10 (`migrateResourceSamples` in `internal/ledger/migrate.go`), with graceful empty reads on pre-v10 read-only DBs. | (a) Non-`STRICT` SQLite table or `AUTOINCREMENT` (breaks schema convention); (b) failing `OpenReadOnly` on pre-v10 databases (breaks CLI queries before daemon restart). | All 15 tables in `internal/ledger/schema.sql` (including `CREATE TABLE IF NOT EXISTS wire_events (...) STRICT;` and `CREATE TABLE IF NOT EXISTS resource_samples (...) STRICT;`, verified via `rg -n "CREATE TABLE\|STRICT" internal/ledger/schema.sql` on 2026-12-08) use `STRICT`, and graceful empty reads preserve read-only compatibility during rollout. | Designer decision (overturnable by owner) |
| **D-R2** | 2026-12-08 | Resource sampling runs every 30 s inside `internal/activitycli/ledger_serve.go` on the single `ledger.Store` writer, seeding CPU baselines on tick 0 and pruning rows `> 30d` hourly (every 120 ticks). | (a) A separate SQLite writer process (violates single-writer invariant); (b) per-tick `DELETE` pruning (unnecessary write churn); (c) emitting tick-0 CPU deltas (produces cold-start spikes). | Upholds the one-writer invariant (`db.SetMaxOpenConns(1)`), avoids cold-start spikes, and bounds DB size. | Designer decision (overturnable by owner) |
| **D-R3** | 2026-12-08 | Linux sampler bounds `/sys/fs/cgroup` walks (`scanCgroups`, `maxCgroupDepth = 4`, `maxCgroupDirs = 256`), reads only `/proc/[pid]/comm` + `stat` in `scanProcs` (verified via `rg -n "ReadFile\|Open" internal/resstat/sampler_linux.go`), scales CPU consistently (`100.0 = 1 core`), and probes DRM `sysfs` before optional `nvidia-smi` (2 s timeout). | (a) Unbounded `/sys/fs/cgroup` traversal (risks unbounded tick latency); (b) reading `/proc/[pid]/cmdline` or `environ` (violates content-free privacy); (c) invoking `nvidia-smi` unconditionally every tick (adds subprocess overhead on non-NVIDIA hosts). | Guarantees bounded latency, strict content-free privacy, and zero hard GPU dependencies. | Designer decision (overturnable by owner) |
| **D-C1** | 2026-12-08 | Cold-cache detection uses `prev.warm_tokens = max(prev.cache_read, prev.cache_write) >= 2000`, `curr.cache_read < 0.25 * prev.warm_tokens`, and `curr.cache_write >= 2000 \|\| curr.input >= 2000` (with `cache_write = cw5m + cw1h + cw_unsplit`). | (a) Checking only `prev.cache_read` (misses turn-2 drops immediately after a large initial cache write); (b) reading only `cw5m` (ignores `cw1h` and `cw_unsplit` writes). | Matches actual `facts` columns in `internal/ledger/schema.sql` and catches turn-2 misses. | Designer decision (overturnable by owner) |
| **D-C2** | 2026-12-08 | `rebuild_cost_pico` is computed as `max(0, actual_prompt_pico - counterfactual_warm_pico)` through `price.Catalog` (`internal/ledger/price/price.go`), marking unpriced turns explicitly rather than assuming `$0`. | (a) Hardcoded `1.25x`–`2x` cache-write multiplier (drifts across providers and 5m/1h tiers); (b) pricing unknown models as `$0` (violates pricing honesty). | Reuses the single authoritative rate-card engine across Bedrock and non-Bedrock providers. | Designer decision (overturnable by owner) |
| **D-C3** | 2026-12-08 | Root-cause classification applies deterministic priority `model_switch > provider_retry_storm > local_build_or_test > context_compaction > human_idle > unknown`; gaps `4m30s..15m` without `resource_samples` classify as `unknown` while `>= 15m` classify as `human_idle`. | (a) Attributing all `>= 4m30s` gaps without `resource_samples` to `human_idle` (falsely blames the user for unmonitored 6-minute builds); (b) multi-label cause assignment (prevents cause shares from summing to 100%). | Prevents misattribution on unsampled hosts while still classifying multi-hour pauses accurately. | Designer decision (overturnable by owner) |
