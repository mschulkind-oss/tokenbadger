---
title: "Agent Efficiency & Resource Observatory: Wire Reality, Wall-Clock Time, Compute Telemetry, and Cold-Cache Attribution"
date: 2026-12-08
status: implemented
stage: BUILT
next: "Built — all four slices landed on main (s1 a773ed7, s3 133c845, s2 9b44cce, s4 8165a23)"
depends-on:
  - ../charter.md
  - ../reference/yeet-wire-usage-stack.md
  - ../reference/sqlite-usage-ledger.md
  - ../reference/performance-analytics.md
tags: [design, performance, wire, resources, cache, ledger]
summary: "Expands TokenBadger from inference spend accounting into a local, content-free Agent Efficiency & Resource Observatory across four composable shipped slices: unlogged wire spend & ebpf_wire retry analytics (s1), session wall-clock time breakdown (s2), schema v10 per-agent/jail CPU/RAM/GPU telemetry (s3), and cold-cache root-cause attribution (s4)."
vantage:
  status-chip: true
---

# Agent Efficiency & Resource Observatory: Wire Reality, Wall-Clock Time, Compute Telemetry, and Cold-Cache Attribution

**Status:** 2026-12-08 (verified against `2feb3fc`). All four slices have shipped on `main`: [Slice 1 (`s1`)](#2-slice-1-s1--unlogged-wire-spend--ebpf_wire-performance-shipped) at `a773ed7`, [Slice 3 (`s3`)](#4-slice-3-s3--per-agent--per-jail-cpu-ram-and-gpu-telemetry-schema-v10-shipped) at `133c845`, [Slice 2 (`s2`)](#3-slice-2-s2--session-wall-clock-time-breakdown-shipped) at `9b44cce`, and [Slice 4 (`s4`)](#5-slice-4-s4--cold-cache-root-cause-attribution-shipped) at `8165a23`. All architectural decisions ([D-E1](#decision-ledger)–[D-C3](#decision-ledger)) are settled as designer decisions (overturnable by the owner) in the [Decision Ledger](#decision-ledger).

> **In short.** Joining local eBPF (extended Berkeley Packet Filter) wire events (`wire_events`), transcript `facts`, and read-only Linux cgroup v2 (control groups v2), `/proc`, and GPU telemetry (`resource_samples`) on one `ledger.sqlite` timeline turns TokenBadger into a local, content-free observatory. It attributes both dollars and wall-clock time, and it explains *why* prompt caches go cold.

**Why it matters.** Roughly a third of jailed-agent calls (ephemeral subagents, `--no-session` runs) and 100% of HTTP 429/5xx retries never appear in local transcripts. Wall-clock session time is currently unattributed. Cold prompt caches show up only as silent cost spikes with no link to the local build, retry storm, or idle gap that caused them.

**The shape.** Four composable shipped slices layer onto the single-writer SQLite ledger: ([s1](#2-slice-1-s1--unlogged-wire-spend--ebpf_wire-performance-shipped)) unmatched wire spend and `ebpf_wire` retry analytics; ([s2](#3-slice-2-s2--session-wall-clock-time-breakdown-shipped)) non-overlapping session wall-clock partitioning; ([s3](#4-slice-3-s3--per-agent--per-jail-cpu-ram-and-gpu-telemetry-schema-v10-shipped)) `ledger.sqlite` schema v10 `resource_samples` fed by a 30 s read-only Linux sampler in `activity serve`; and ([s4](#5-slice-4-s4--cold-cache-root-cause-attribution-shipped)) deterministic cold-cache root-cause classification priced via `price.Catalog` in `internal/ledger/price/price.go`.

**Cost.** Adds one new SQLite table (`resource_samples`, ~2–5 MB/month at 30 s cadence with 30-day pruning) and a Linux-only sampler reading `/proc`, cgroup v2 (Linux control groups v2 resource-accounting hierarchy), DRM (Linux Direct Rendering Manager sysfs), and optional `nvidia-smi` (NVIDIA GPU management CLI). Non-Linux builds compile via stubbed build tags with zero runtime overhead.

**Start at [§2](#2-slice-1-s1--unlogged-wire-spend--ebpf_wire-performance-shipped)** for the four shipped slices, or [§6](#6-observable-done-criteria--verification) for verification outcomes.

**Needs your ruling:** None.

**Reads with:** [`agent-efficiency-observatory-plan.md`](agent-efficiency-observatory-plan.md) (4-slice build plan), [`charter.md`](../charter.md) (Pillar 5 mandate and non-goals), [`yeet-wire-usage-stack.md`](../reference/yeet-wire-usage-stack.md) (`wire_events` schema v9 contract), [`sqlite-usage-ledger.md`](../reference/sqlite-usage-ledger.md) (one-writer SQLite invariants), and [`performance-analytics.md`](../reference/performance-analytics.md) (timing-grain isolation).

---

## 1. Non-Goals & Inherited Invariants

Every slice obeys the settled invariants of TokenBadger's [Charter](../charter.md), [SQLite Usage Ledger](../reference/sqlite-usage-ledger.md), and [Performance Analytics](../reference/performance-analytics.md):

1. **Never in the request path.** All observation is read-only and out-of-band (SQLite queries, eBPF ring buffers, Linux cgroup v2, `/proc`, and GPU sysfs). If TokenBadger stops, coding agents run unaffected.
2. **Content-free by construction.** Zero prompt bodies, completion bodies, command arguments (`/proc/[pid]/cmdline`), environment variables (`/proc/[pid]/environ`), or auth headers are read or stored.
3. **No double-counting.** `wire_events` enter spend totals strictly via `WHERE matched_fact_id IS NULL` and are always rendered under an explicit `Unlogged (wire)` label separate from billed transcript totals.
4. **Timing grains never pooled.** `ebpf_wire` (eBPF socket/TLS write-to-read boundary) remains a distinct, labeled grain in `tokenbadger performance`; it is never averaged with `sdk`, `tokstats`, `legacy_tokrate`, `core`, or `or-upstream`.
5. **Single writer, serialized mutations.** Only the `ledger.Store` held by `tokenbadger activity serve` (`internal/activitycli/ledger_serve.go`, `db.SetMaxOpenConns(1)`) writes `resource_samples` alongside `(*collect.Collector).Run` (`internal/ledger/collect/collect.go`) and `runWireIngestLoop`. CLI query commands open `ledger.sqlite` read-only (`OpenReadOnly`).
6. **Honest degradation, no silent fallbacks.** Missing `wire_events`, missing `resource_samples`, or unpriced models are surfaced explicitly as `null` / `unknown` / coverage flags — never fabricated as `$0` or `0%`.
7. **Cross-platform builds.** Non-Linux targets (macOS/Darwin) remain green via `//go:build linux` and `//go:build !linux` build tags; non-Linux samplers return an empty slice and `nil` error.

---

## 2. Slice 1 (`s1`) — Unlogged Wire Spend & `ebpf_wire` Performance (Shipped)

*Shipped at `a773ed7`.*

1. **Wire analytics queries (`internal/ledger/wire_events.go`):**
   - `UnloggedWireSummary(ctx, sinceMS, untilMS)` aggregates `wire_events` where `matched_fact_id IS NULL` grouped by `(provider, model, agent)`. It returns request counts, token counts, priced `cost_pico` (exact integer picodollars, where `1 USD = 10^12` picodollars per `picoPerUSD` in `internal/ledger/price/price.go`) / USD, and `unpriced` count.
   - `WirePerformanceSummary(ctx, sinceMS, untilMS, providerFilter, modelFilter)` computes per-`(provider, model)` `ebpf_wire` p50/p95 TTFT (Time to First Token), p50/p95 total duration, mean output tok/s, cache hit percentage (`cache_read / (input + cache_read)`), and HTTP error counts (`429`, `5xx`, `>= 400`, and `wasted_retry_ms`).
2. **Spend view (`internal/activitycli/spend_today.go`):**
   - `tokenbadger spend today --include-wire` renders a clearly separated **`Unlogged (wire)`** section below the billed transcript tables without mutating billed totals.
3. **Performance CLI (`cmd/tokenbadger/performance.go`):**
   - Accepts `--grain ebpf_wire` and `--section wire` (auto-included in `--section all` when `wire_events` exist in the requested window), keeping `ebpf_wire` isolated from all other timing grains.

---

## 3. Slice 2 (`s2`) — Session Wall-Clock Time Breakdown (Shipped)

*Shipped at `9b44cce`.*

### 3.1 Pure Timeline Derivation (`internal/ledger/efficiency.go`)

Given a query window `[sinceMS, untilMS)` (optional filters: `agent`, `provider`, `session_id`; configurable `IdleThresholdMS`, default `DefaultIdleThresholdMS` = `15m` / `900_000 ms`, and `RetryBackoffMaxMS`, default `DefaultRetryBackoffMaxMS` = `60s` / `60_000 ms`), separate pure timeline partitioning from SQLite I/O:

1. **Source Precedence & Session Grouping (`D-E1`):**
   - **Wire-enriched sessions (default when `wire_events` exist in the window):**
     - Load transcript `facts` joined with `runs` (grouped by `(runs.harness, runs.session_id)`) and `LEFT JOIN wire_events` on `wire_events.matched_fact_id = facts.id`.
     - For each transcript session span `[session_first_ms - 60s, session_last_ms + 60s]`, attach unmatched non-2xx (`http_status >= 400`) `wire_events` whose `agent` matches `runs.harness` (or whose `cwd` matches the session workspace) so HTTP 429/5xx retries — which never produce transcript lines — are attributed to the session that triggered them.
     - Remaining unmatched `wire_events` (`matched_fact_id IS NULL` and not absorbed as a transcript retry) are grouped by `(agent, cwd)` — falling back to `(comm, pid)` when `agent == ""` — and split into synthetic sessions at inter-event gaps `> idleThreshold`.
   - **Facts-only fallback (when zero `wire_events` exist in the window):**
     - Group `facts` by `(runs.harness, runs.session_id)`.
     - Because transcripts do not carry exact wire `ttft_ms`, `duration_ms`, or HTTP 429/5xx retries, set `ttft_ms = 0`, `streaming_ms = 0`, `retry_ms = 0`, `timing_source = "facts_only"`, and `wire_coverage_pct = 0`. Only inter-turn `local_exec_ms` and `idle_ms` are populated — **never** fabricate TTFT or streaming splits from transcript timestamps.

2. **Span Bounds & Overlap Resolution:**
   - For a wire-backed event with `duration_ms > 0`: `end_ms = at_ms`, `start_ms = max(0, at_ms - duration_ms)`.
     - On `2xx` (`200 <= http_status < 300`, or `http_status == 0` when wire status is absent):
       - If `ttft_ms` is present and `> 0`: `ttft_span = [start_ms, start_ms + min(ttft_ms, duration_ms))`, `stream_span = [start_ms + min(ttft_ms, duration_ms), end_ms)`.
       - If `ttft_ms` is `NULL` or `<= 0`: entire `[start_ms, end_ms)` is `streaming_ms` and `missing_ttft_count` is incremented.
     - On non-2xx (`http_status >= 400`): entire `[start_ms, end_ms)` is `retry_ms`.
   - For events with `duration_ms` absent or `<= 0`: zero-width point at `at_ms` (contributes only to inter-event gap calculation).
   - **Parallelism / overlapping spans:** Sessions with parallel tool calls or concurrent subagents can have overlapping request intervals. Sweep intervals chronologically so each millisecond of active wall clock belongs to **at most one** bucket, with deterministic precedence `retry > ttft > streaming > local_exec`. Active buckets therefore always sum to `100%` of `active_ms` and never exceed wall-clock elapsed time.

3. **Inter-Event Gap Partitioning (`D-E2`, `D-E3`):**
   - For each positive gap `(prev_end_ms, next_start_ms)` between consecutive merged request spans in a session:
     - **`retry_ms` (backoff):** `prev` ended with HTTP `429` or `5xx` (`500 <= status < 600`), `next` targets the same `(provider, model)` (or same `provider` if `model == ""`), and `gap_ms <= RetryBackoffMaxMS` (`60s`).
     - **`idle_ms`:** `gap_ms > IdleThresholdMS` (`15m`). Tracked **outside** `active_ms` so overnight or lunch pauses do not distort active session percentages.
     - **`local_exec_ms`:** all other positive gaps `<= IdleThresholdMS`.
   - **Optional compute vs. wait sub-split (`D-E3`):** When `resource_samples` ([Slice 3](#4-slice-3-s3--per-agent--per-jail-cpu-ram-and-gpu-telemetry-schema-v10-shipped)) exist in `[gap_start, gap_end]`, sub-classify each `local_exec` gap into:
     - `local_compute_ms`: gap overlaps at least one matching `jail`/`agent` (or `host` fallback) sample with `cpu_pct >= 50.0` or `gpu_util_pct >= 25.0`.
     - `local_wait_ms`: gap has resource samples, all below compute thresholds (low-CPU tool I/O, network waits, human reading).
     - When no `resource_samples` exist for the window, set `resource_coverage = false` and leave `local_compute_ms` / `local_wait_ms` as `null` (`null` in JSON, `—` in text).

4. **Degenerate Inputs:**
   - Zero events in window: `sessions: 0`, `active_ms: 0`, `idle_ms: 0`, all percentage fields `null` (rendered as `—`, never `NaN` or `0.0%`).
   - Single-event session: `local_exec_ms = 0`, `idle_ms = 0`, `active_ms = ttft_ms + streaming_ms + retry_ms`.
   - Undated facts (`at_ms IS NULL`): excluded from timeline and counted in `undated_excluded`.

### 3.2 CLI Surface

- `tokenbadger ledger efficiency [--days N] [--agent NAME] [--provider NAME] [--session ID] [--idle-threshold DURATION] [--json]` (defaults: `--days 7`, `--idle-threshold 15m`).
- `tokenbadger performance --section breakdown [--since RFC3339] [--as-of RFC3339] [--provider NAME] [--format text|json]`. Included in `--section all` only when the ledger exists and has `>= 1` session in the window.
- Output always discloses `timing_source` (`wire_enriched` vs. `facts_only`), `wire_coverage_pct`, `resource_coverage`, `sessions`, `active_ms`, `idle_ms`, and the four active-time percentages (`ttft_pct`, `streaming_pct`, `retry_pct`, `local_exec_pct`, summing to `100%` when `active_ms > 0`).

---

## 4. Slice 3 (`s3`) — Per-Agent & Per-Jail CPU, RAM, and GPU Telemetry (Schema v10, Shipped)

*Shipped at `133c845`.*

### 4.1 Schema v10 & Migration (`D-R1`)

Bump `SchemaVersion` from `9` → `10` in `internal/ledger/store.go`, update `internal/ledger/schema.sql`, add `migrateResourceSamples` in `internal/ledger/migrate.go`, and wire it into `Open` in `internal/ledger/open.go` (preceded by the existing `backupBefore` copy):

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

- **Migration semantics:** `migrateResourceSamples` runs inside one `s.write` transaction, checks `PRAGMA user_version == 9`, executes the `CREATE TABLE IF NOT EXISTS` and `CREATE INDEX IF NOT EXISTS` statements, sets `PRAGMA user_version = 10`, and bumps `generation`.
- **Pre-v10 read-only compatibility:** `OpenReadOnly` on an unmigrated v9 database does not fail; `QueryResourceSamples` detects the missing table (`sqlite_master` or `no such table`) and returns an empty slice with `nil` error.

### 4.2 Read-Only Resource Sampler (`internal/resstat/`, `D-R3`)

Keep OS parsing pure and testable by accepting injectable filesystem roots (`/proc`, `/sys/fs/cgroup`, `/sys/class/drm`) and an injectable GPU command runner in tests:

1. **Linux implementation (`sampler_linux.go`, `//go:build linux`):**
   - **Host scope (`scope='host', scope_id='host'`):**
     - CPU: delta of busy jiffies / total jiffies from `/proc/stat`, scaled by `runtime.NumCPU() * 100.0` so `100.0 = 1 full core` across all three scopes.
     - Memory: `MemTotal - MemAvailable` (in bytes) from `/proc/meminfo`.
     - GPU (best-effort, host scope only): read `/sys/class/drm/card*/device/gpu_busy_percent` and `mem_info_vram_used` (taking max utilization and sum of VRAM across readable cards). Only if no DRM card reports utilization AND `nvidia-smi` is discovered via `exec.LookPath` once at sampler construction, invoke `nvidia-smi --query-gpu=utilization.gpu,memory.used --format=csv,noheader,nounits` with a `2s` context timeout (converting MiB → bytes). If neither succeeds, emit `NULL` for both GPU columns.
   - **Jail scope (`scope='jail', scope_id=<cgroup_name>`):**
     - Bounded walk of `/sys/fs/cgroup`: maximum depth `4`, maximum `256` directories visited.
     - Match leaf cgroups whose name matches known jail/container patterns (`yolo-jail*`, `libpod-*`, `docker-*`, `containerd-*`, or `*.scope` containing `yolo`/`podman`).
     - Read `cpu.stat` (`usage_usec` delta / wall `delta_usec` * `100.0`), `memory.current` (bytes), and line count of `cgroup.procs` (`active_procs`).
   - **Agent scope (`scope='agent', scope_id=<agent_name>`):**
     - Walk numeric PID directories in `/proc`. Read **only** `/proc/[pid]/comm` and `/proc/[pid]/stat` (utime + stime jiffies delta, and Resident Set Size (`RSS`) pages × `os.Getpagesize()`).
     - **Forbidden:** never open `/proc/[pid]/cmdline` or `/proc/[pid]/environ`.
     - Group matching processes by known agent binary names (`pi`, `claude`, `codex`, `opencode`, `gemini`, `copilot`) and sum CPU%, RSS bytes, and `active_procs` per agent.
   - **Baseline & counter-reset handling:**
     - The first `Sample()` call seeds previous CPU counters and returns no CPU-delta rows (preventing bogus `0%` or cold-start spikes).
     - If a PID exits, wraps, or a cgroup is recreated (negative delta), clamp delta to `0` and evict vanished PIDs/cgroups from the sampler's previous-state map on every tick so memory stays bounded.
2. **Non-Linux implementation (`sampler_other.go`, `//go:build !linux`):**
   - Returns `nil, nil` with zero OS dependencies.

### 4.3 Daemon Integration & Retention (`D-R2`)

- **Trigger:** In `internal/activitycli/ledger_serve.go`, start `runResourceSampleLoop(ctx, store, sampler, 30*time.Second)` alongside `runWireIngestLoop` inside `startLedger`, and wait for its `done` channel on shutdown before closing `store`.
- **Single-writer safety:** Writes go through `store.InsertResourceSamples(ctx, samples)` inside `s.write(...)` on the single `ledger.Store` handle (`db.SetMaxOpenConns(1)`).
- **Retention pruning:** Retention is `30 days` (`ledger.ResourceRetentionDays = 30` in `internal/ledger/resource_samples.go`). Prune `WHERE at_ms < nowMS - 30d` once after the first successful sample insert and every `120` ticks (~1 hour) thereafter, keeping database growth bounded (~2–5 MB/month) without per-tick delete overhead.
- **Failure path:** Individual unreadable cgroups, vanished PIDs, or missing GPU files are skipped silently (`slog.Debug`). A failed SQLite write logs a warning (`slog.Warn`) and retries on the next 30 s tick; it never crashes or blocks `activity serve`.

---

## 5. Slice 4 (`s4`) — Cold-Cache Root-Cause Attribution (Shipped)

*Shipped at `8165a23`.*

### 5.1 Detection Algorithm (`internal/ledger/cold_cache.go`, `D-C1`)

Scan `facts` joined with `runs` within `[sinceMS, untilMS)`, excluding undated rows (`facts.at_ms IS NULL`), ordered by `(runs.harness, runs.session_id, facts.at_ms ASC, facts.id ASC)`:

- Define per-fact token quantities:
  - `cache_read = COALESCE(facts.cache_read, 0)`
  - `cache_write = COALESCE(facts.cw5m, 0) + COALESCE(facts.cw1h, 0) + COALESCE(facts.cw_unsplit, 0)`
  - `input = COALESCE(facts.input, 0)`
  - `prompt_total = input + cache_read + cache_write`
  - `warm_tokens = max(cache_read, cache_write)`
- Effective provider identity for a fact: matched `wire_events.provider` (if non-empty); else `"bedrock"` when `facts.bedrock == 1`; else `facts.other_provider` (if non-empty and not `"?"`); else `"anthropic"` when `facts.harness == "claude"` and `facts.bedrock == 0`; else `""`.
- A **cold-cache event** occurs on consecutive turns `(prev, curr)` in the same `(harness, session_id)` when all three hold:
  1. `prev.warm_tokens >= MinWarmTokens` (default `2000` tokens),
  2. `curr.cache_read < 0.25 * prev.warm_tokens`, and
  3. `curr.cache_write >= MinWarmTokens` OR `curr.input >= MinWarmTokens`.

Using `prev.warm_tokens = max(prev.cache_read, prev.cache_write)` catches both steady-state cache drops (warm read → cold miss) and turn-2 misses immediately following a large initial cache write.

### 5.2 Incremental Rebuild Cost (`rebuild_cost_pico`, `D-C2`)

Compute the dollar cost of each cold-cache event using the existing `price.Catalog` in `internal/ledger/price/price.go` — never a hardcoded multiplier:

- Let `actual_prompt` price `curr`'s prompt tokens (`input`, `cache_read`, `cw5m`, `cw1h`, `cw_unsplit`, with `output = 0`) using `Catalog.Price` (Bedrock) or `Catalog.PriceRoute` (non-Bedrock provider) at `curr`'s model, wire_model, tier, and timestamp.
- Construct the counterfactual warm prompt `warm_prompt` (`output = 0`):
  - If `curr.cache_write >= MinWarmTokens`: set `cw5m = cw1h = cw_unsplit = 0` and add `curr.cache_write` to `cache_read`.
  - Else (`curr.input >= MinWarmTokens`): set `input = 0` and add `curr.input` to `cache_read`.
- If both `actual_prompt.Priced` and `warm_prompt.Priced`:
  - `rebuild_cost_pico = max(0, actual_prompt.CostPico - warm_prompt.CostPico)`
  - `rebuild_cost_priced = true`
- Otherwise: `rebuild_cost_pico = 0`, `rebuild_cost_priced = false`, and increment `unpriced_events` in the report summary.

### 5.3 Root-Cause Classification (`D-C3`)

For each cold-cache event with `gap_ms = curr.at_ms - prev.at_ms` (clamped `>= 0`) and configurable cache time-to-live (TTL) threshold `ttl_ms` (default `4m30s` = `270_000 ms`, giving a 30 s margin on Anthropic's 5-minute ephemeral TTL), classify into exactly one cause in strict priority order:

| Priority | Cause | Condition |
| :---: | :--- | :--- |
| 1 | `model_switch` | `curr.model != prev.model` OR (`effective_provider(curr) != ""` AND `effective_provider(prev) != ""` AND `effective_provider(curr) != effective_provider(prev)`). |
| 2 | `provider_retry_storm` | `wire_events` in `[prev.at_ms, curr.at_ms]` (matching the session's `agent`/`harness` or matched to `curr.id`) contains `>= 1` HTTP `429`/`5xx` event, OR a single wire event with `duration_ms >= 0.5 * gap_ms` and `gap_ms >= 30_000`. |
| 3 | `local_build_or_test` | `gap_ms >= ttl_ms` AND `resource_samples` in `[prev.at_ms, curr.at_ms]` (preferring matching `jail`/`agent` scope when present, else `host`) show `avg_cpu_pct >= 50.0` OR `max_cpu_pct >= 100.0` OR `avg_gpu_util_pct >= 25.0`. |
| 4 | `context_compaction` | `gap_ms < ttl_ms` AND `curr.prompt_total <= 0.70 * prev.prompt_total` (`>= 30%` prompt size drop on the same model/provider). |
| 5 | `human_idle` | (`gap_ms >= ttl_ms` AND `resource_samples` exist in `[prev.at_ms, curr.at_ms]` with `avg_cpu_pct < 50.0`, `max_cpu_pct < 100.0`, and `avg_gpu_util_pct < 25.0` or `NULL`) OR (`gap_ms >= 15m` when no `resource_samples` exist, since long pauses without retries are human idle). |
| 6 | `unknown` | All remaining events (including `4m30s <= gap_ms < 15m` without `resource_samples`, or `< 4m30s` provider-side cache evictions). |

### 5.4 CLI Surface

- `tokenbadger ledger cold-cache [--days N] [--ttl DURATION] [--top N] [--json]` (defaults: `--days 7`, `--ttl 4m30s`, `--top 10`).
- `tokenbadger performance --section cold-cache [--since RFC3339] [--as-of RFC3339] [--format text|json]` (included in `--section all` when the ledger exists and has `>= 1` cold-cache event in the window).
- Reports total cold-cache events, total estimated rebuild USD (plus `unpriced_events` count when non-zero), cause breakdown table across all six causes (count, share %, rebuild USD), and top offending sessions/workspaces.
- Degenerate input (zero cold-cache events): prints a clear empty-state note and valid JSON with `events: 0`, `rebuild_cost_usd: 0`, empty `by_cause` / `top_sessions` arrays.

---

## 6. Observable Done Criteria & Verification

Each slice is complete when an operator can verify these outcomes directly:

- **s1 (shipped at `a773ed7`):** `tokenbadger spend today --include-wire` displays `Unlogged (wire)` without changing billed totals; `tokenbadger performance --section wire` and `--grain ebpf_wire` report `ebpf_wire` latency and 429/5xx retry stats without pooling into SDK grains.
- **s2 (shipped at `9b44cce`):** `tokenbadger ledger efficiency --days 7` and `tokenbadger performance --section breakdown` partition active session time into percentages summing to `100%` (disclosing `wire_enriched` vs. `facts_only` and `idle_ms` separately), verified by unit tests covering 2xx streaming, overlapping parallel turns, 429 retry + backoff, local execution, overnight idle, and empty/single-event sessions.
- **s3 (shipped at `133c845`):** Opening a v9 ledger migrates idempotently to schema v10 (`resource_samples` `STRICT`), `tokenbadger activity serve` populates host/jail/agent samples every 30 s and prunes rows older than 30 days hourly, and `GOOS=darwin GOARCH=arm64 go build ./cmd/tokenbadger` succeeds alongside Linux `/proc`/cgroup/DRM parser unit tests.
- **s4 (shipped at `8165a23`):** `tokenbadger ledger cold-cache --days 7` and `tokenbadger performance --section cold-cache` detect cold-cache transitions, price rebuild cost via `price.Catalog` (disclosing unpriced events), and classify all six root causes accurately, verified by unit tests covering each cause and priority tie-breaking.

---

## Decision Ledger

All entries below are **designer decisions** dated `2026-12-08` (overturnable by the owner), derived from TokenBadger's Charter and standing engineering invariants.

| ID | Date | Decision | Rejected alternatives | Rationale | Provenance |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **D-E1** | 2026-12-08 | Session breakdown joins `facts`+`runs` with matched `wire_events`, absorbs nearby unmatched non-2xx retries, groups remaining unlogged wire events by `(agent, cwd)`, and falls back to `facts_only` (no fabricated TTFT/streaming) when wire data is absent. | (a) Grouping exclusively by `wire_events` (loses `session_id` and breaks hosts without eBPF); (b) synthesizing TTFT/streaming splits from transcript timestamps (fabricates unmeasured timing). | `wire_events` lacks `session_id`; absorbing retries keeps 429 storms visible while `facts_only` honors no-silent-fallbacks. | Designer decision (overturnable by owner) |
| **D-E2** | 2026-12-08 | Overlapping spans resolve by strict millisecond sweep with priority `retry > ttft > streaming > local_exec`; retry backoff requires prior `429`/`5xx`, same `(provider, model)`, and gap `<= 60s`; gaps `> 15m` are reported separately as `idle_ms`. | (a) Summing overlapping spans directly (pushes percentages above 100% during parallel subagents); (b) folding `> 15m` pauses into `local_exec_ms` (distorts active ratios with overnight idle). | Keeps active buckets bounded at 100% of wall-clock active time and isolates long human pauses. | Designer decision (overturnable by owner) |
| **D-E3** | 2026-12-08 | `local_exec_ms` splits into `local_compute_ms` / `local_wait_ms` only when overlapping `resource_samples` exist (`cpu_pct >= 50%` or `gpu_util_pct >= 25%`); otherwise reports `resource_coverage: false` and `null` sub-fields. | Defaulting `local_compute_ms` to `0` when `resource_samples` are absent (misleads readers into seeing 0% compute on unsampled hosts). | Preserves honest degradation on hosts where [Slice 3](#4-slice-3-s3--per-agent--per-jail-cpu-ram-and-gpu-telemetry-schema-v10-shipped) telemetry is not running. | Designer decision (overturnable by owner) |
| **D-R1** | 2026-12-08 | `resource_samples` uses SQLite `STRICT`, `INTEGER PRIMARY KEY`, and `CHECK (scope IN ('host','jail','agent'))` in schema v10 (`migrateResourceSamples` in `internal/ledger/migrate.go`), with graceful empty reads on pre-v10 read-only DBs. | (a) Non-`STRICT` SQLite table or `AUTOINCREMENT` (breaks schema convention); (b) failing `OpenReadOnly` on pre-v10 databases (breaks CLI queries before daemon restart). | All 15 tables in `internal/ledger/schema.sql` (including `CREATE TABLE IF NOT EXISTS wire_events (...) STRICT;` and `CREATE TABLE IF NOT EXISTS resource_samples (...) STRICT;`, verified via `rg -n "CREATE TABLE\|STRICT" internal/ledger/schema.sql` returning 15 tables, all `STRICT`, on 2026-12-08) use `STRICT`, and graceful empty reads preserve read-only compatibility during rollout. | Designer decision (overturnable by owner) |
| **D-R2** | 2026-12-08 | Resource sampling runs every 30 s inside `internal/activitycli/ledger_serve.go` on the single `ledger.Store` writer, seeding CPU baselines on tick 0 and pruning rows `> 30d` hourly (every 120 ticks). | (a) A separate SQLite writer process (violates single-writer invariant); (b) per-tick `DELETE` pruning (unnecessary write churn); (c) emitting tick-0 CPU deltas (produces cold-start spikes). | Upholds the one-writer invariant (`db.SetMaxOpenConns(1)`), avoids cold-start spikes, and bounds DB size. | Designer decision (overturnable by owner) |
| **D-R3** | 2026-12-08 | Linux sampler bounds `/sys/fs/cgroup` walks (depth `<= 4`, `<= 256` dirs), reads only `/proc/[pid]/comm` + `stat` (never `cmdline` or `environ`), scales CPU consistently (`100.0 = 1 core`), and probes DRM sysfs before optional `nvidia-smi` (2 s timeout). | (a) Unbounded `/sys/fs/cgroup` traversal (risks unbounded tick latency); (b) reading `/proc/[pid]/cmdline` or `environ` (violates content-free privacy); (c) invoking `nvidia-smi` unconditionally every tick (adds subprocess overhead on non-NVIDIA hosts). | Guarantees bounded latency, strict content-free privacy, and zero hard GPU dependencies. | Designer decision (overturnable by owner) |
| **D-C1** | 2026-12-08 | Cold-cache detection uses `prev.warm_tokens = max(prev.cache_read, prev.cache_write) >= 2000`, `curr.cache_read < 0.25 * prev.warm_tokens`, and `curr.cache_write >= 2000 \|\| curr.input >= 2000` (with `cache_write = cw5m + cw1h + cw_unsplit`). | (a) Checking only `prev.cache_read` (misses turn-2 drops immediately after a large initial cache write); (b) reading only `cw5m` (ignores `cw1h` and `cw_unsplit` writes). | Matches actual `facts` columns in `internal/ledger/schema.sql` and catches turn-2 misses. | Designer decision (overturnable by owner) |
| **D-C2** | 2026-12-08 | `rebuild_cost_pico` is computed as `max(0, actual_prompt_pico - counterfactual_warm_pico)` through `price.Catalog` (`internal/ledger/price/price.go`), marking unpriced turns explicitly rather than assuming `$0`. | (a) Hardcoded `1.25x`–`2x` cache-write multiplier (drifts across providers and 5m/1h tiers); (b) pricing unknown models as `$0` (violates pricing honesty). | Reuses the single authoritative rate-card engine across Bedrock and non-Bedrock providers. | Designer decision (overturnable by owner) |
| **D-C3** | 2026-12-08 | Root-cause classification applies deterministic priority `model_switch > provider_retry_storm > local_build_or_test > context_compaction > human_idle > unknown`; gaps `4m30s..15m` without `resource_samples` classify as `unknown` while `>= 15m` classify as `human_idle`. | (a) Attributing all `>= 4m30s` gaps without `resource_samples` to `human_idle` (falsely blames the user for unmonitored 6-minute builds); (b) multi-label cause assignment (prevents cause shares from summing to 100%). | Prevents misattribution on unsampled hosts while still classifying multi-hour pauses accurately. | Designer decision (overturnable by owner) |
