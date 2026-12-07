---
title: "Performance analytics — timing ingestion, speed core, and upstream provider telemetry"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: 04cdf61
covers:
  - internal/local/performance.go
  - internal/aggregate/speed.go
  - internal/aggregate/speed_profile.go
  - internal/aggregate/speed_context.go
  - internal/aggregate/speed_ttft.go
  - internal/aggregate/speed_models.go
  - internal/provider/upstream.go
  - cmd/tokenbadger/performance.go
  - cmd/tokenbadger/performance_web.go
tags: [reference, tokenbadger, performance, speed, analytics]
summary: "As-built reference for Token Badger speed and performance analytics: timing grains, Pi tokStats ingestion, the shared aggregate speed core, OpenRouter upstream timing and switching, CLI/API parity, and current constants."
vantage:
  status-chip: true
---

# Performance analytics — timing ingestion, speed core, and upstream provider telemetry

**Status:** Verified 2026-12-07 against `04cdf61`. MEASURED: local speed/context/TTFT runs and targeted Go test suites (`internal/local`, `internal/aggregate`, `internal/provider`, `cmd/tokenbadger`) verified against the live tree.

Token Badger's performance analytics subsystem computes latency, throughput, context-scaling, time-to-first-token (TTFT), and upstream provider stability views over local agent evidence and durable OpenRouter telemetry logs. A single pure aggregation core serves the `tokenbadger performance` CLI, the `/api/v1/performance/*` HTTP endpoints, and the Models web ledger so every surface reports identical numbers without pooling incompatible timing boundaries.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Local timing projection (`tokRate`, `tokStats`, `responseMetrics`) | `internal/local` | `Performance`, `TokStats`, `parseTokStats` |
| Shared speed, context, TTFT, and Models-ledger core | `internal/aggregate` | `SpeedFilter`, `BuildSpeedProfile`, `BuildContextEffect`, `BuildTTFTDecomposition`, `BuildProvidersSection`, `BuildMatrixSection`, `BuildPerformance`, `ModelSpeed` |
| OpenRouter upstream timing log, switching, and matrix | `internal/provider` | `EraFilter`, `UpstreamTimingRow`, `NoUpstreamKeyError`, `AnalyzeSwitching`, `BuildUpstreamMatrix` |
| Performance CLI | `cmd/tokenbadger` | `runPerformance`, `selectedPerformanceDirs` |
| Performance HTTP API | `cmd/tokenbadger` | `parsePerformanceWebQuery` (`/api/v1/performance/{speed,context,ttft,providers,matrix}`) |

**Reads with:** [`request-evidence.md`](request-evidence.md) (timing boundaries, nonadditive grains, operator-only capture), [`provider-routing-eras.md`](provider-routing-eras.md) (Era 1 vs Era 2 routing cutoff), [`internal-cli.md`](internal-cli.md) (retained `/api/v1/performance/*` endpoints, `#/performance*` redirect to `#/models`, and `--era` deprecation).

---

## Principles and invariants

- **Grains are never pooled.** Each timing source measures a different client or server boundary. Every builder computes per-grain views; `grain=all` concatenates separate labeled views and never merges rows across grains. `ModelSpeed` selects a single grain via `derive.PickGrain` so no Models-ledger row mixes boundaries.
- **Provenance travels with the numbers.** Every section emits its grain name, boundary description, coverage counts (`n_timed / n_total`), and caveats inline in both JSON and text outputs.
- **Small samples are never ranked.** Cells below the median minimum sample gate render as `insufficient_n` with null quantiles rather than noisy ranks or "fastest" badges. Regression standard errors require the larger regression sample gate.
- **Observational, never causal.** Speed profiles, context regressions, and cross-provider matrices describe observed cohorts without controlling for cache warmth, time of day, or hidden provider load. Outputs never claim a causal speed winner.
- **Era separation is mandatory for upstream stability.** OpenRouter Era 1 (unpinned routing before `EraCutoff`) and Era 2 (pinned routing at or after `EraCutoff`) are never merged in a default view; mixing eras requires an explicit `era=all` request.
- **Parity by construction.** `cmd/tokenbadger/performance.go` and `cmd/tokenbadger/performance_web.go` call the same `internal/aggregate` builders over the same filter grammar; neither surface forks aggregation math.
- **Privacy by projection.** Only numeric timing and token counts survive ingestion. Outputs contain aggregates and hashed session keys only — never prompt/response content or raw API keys.

---

## Timing grains and local ingestion

A **timing grain** is an observation stratum whose timestamps share one measurement boundary:

| Grain | What it measures | Availability notes |
| :--- | :--- | :--- |
| `sdk` | Client-side SDK wrapper completion (`completed_ms`) and first-content (`first_content_ms`) over paired workflow observations | Carries both TTFT proxy and completion; thinking tokens are unknown on this grain |
| `tokstats` | Direct Pi session client timing from `message.tokStats` (`wait`, `e2e`) plus record-level `responseMetrics` (`startedAt`, `firstDeltaAt`) | Carries reasoning tokens / `thinkingLevel`; `e2e` stands in for completion with client-derived caveat |
| `legacy_tokrate` | Legacy Pi `message.tokRate` schema 1 measurements (`Performance`) | Excluded from completion-boundary comparisons (`unsupported_legacy_completion_boundary`) |
| `core` | Core attempt observations when present in collected local evidence | Kept in its own stratum |
| `or-upstream` | OpenRouter server-side daily aggregates (`throughput`, `ttft`, `generation_time`, `cache_hit_rate`) | Served from durable upstream logs in `providers` and `matrix`, never merged with local rows |

In `internal/local`, `parseTokStats` projects `message.tokStats` (`wait` → `wait_ms`, `e2e` → `e2e_ms`), message-level anchors (`durationMs`, `requestStartedAt`), and record-level `responseMetrics` (`startedAt`, `firstDeltaAt`) onto `TokStats` using pointer fields so absent measurements are never conflated with measured zeros.

> [!WARNING]
> **`wait` is never TTFT.** On the `tokstats` grain, `wait_ms` measures client wait, not server time-to-first-token. The TTFT proxy is `FirstDeltaMS` (`responseMetrics.firstDeltaAt - startedAt`). Records can carry mixed clock/unit epochs; any delta that is negative, exceeds `maxSaneTurnMS`, or exceeds the turn duration (`e2e_ms`, else `duration_ms`) is discarded as invalid (`FirstDeltaInvalid: true`) and counted in coverage rather than silently aggregated.

Because transcript projections feed the local line cache, changing projected fields requires advancing `sessionCacheVersion` in `internal/local` so stale caches are reparsed rather than reused.

---

## Shared speed core

`internal/aggregate` exposes pure functions over `local.Result` and `SpeedFilter` (time window, exact model family via `pricing.ModelFamily`, exact requested provider, exact repo, and grain selector). Invalid filters fail closed with an error rather than returning partial aggregates.

- **Speed profile (`BuildSpeedProfile`).** Per model family × requested provider within each grain: timed/total counts, completion p50/p90, first-content p50/p90, and output tokens/sec p50/p90 plus token-weighted mean. Quantiles use nearest-rank indexing (`sorted[ceil(q*n)-1]`).
- **Context-size effect and regression (`BuildContextEffect`).** Computes binned medians over total prompt context (`uncached input + cache` per the SDK `openai-completions` convention) using the explicit `SpeedContextBins` constants, gating each cell at `SpeedMedianMinN`. Fits an ordinary least squares (OLS) model of completion latency against prompt tokens, output tokens, cached tokens (plus reasoning tokens on `tokstats`) per model × provider, reporting implied prefill tax (`ms_per_1k_prompt_tok`), implied marginal decode speed, heteroscedasticity-robust standard errors at `n >= SpeedRegressionMinN` (coefficients and R² without CIs below the gate), and Spearman rank correlation for the binned trend.
- **TTFT vs generation decomposition (`BuildTTFTDecomposition`).** Splits latency into `first_content_ms` (TTFT proxy at the grain's boundary) and generation-phase milliseconds per output token (`(completion_ms - first_content_ms) / output_tokens`). Grains lacking the required boundary fields emit `not_available_for_grain` with a reason rather than zeros.
- **Providers and cross-provider matrices (`BuildProvidersSection`, `BuildMatrixSection`, `BuildPerformance`).** Wraps `internal/provider` switching/adherence and upstream matrix views into the versioned `PerformanceReport` envelope (`PerformanceSchemaVersion`) alongside local requested-provider matrix views.
- **Models-ledger speed (`ModelSpeed`).** Produces `derive.ModelSpeedPayload` for the Models web surface by picking one local grain (`derive.PickGrain`) and computing per-family p50/p90 throughput without pooling.

---

## OpenRouter upstream telemetry

`internal/provider` separates synced generation records from daily analytics timing aggregates:

- **Switching and adherence (`AnalyzeSwitching`).** Computes provider share by day × model and per-session provider switches over synced generations filtered by `EraFilter`. Synced generations carry day-level timestamps, so same-day switch counts are tagged with `SwitchesOrderCaveat` (`order-dependent lower-bound`).
- **Analytics timing fetch.** Queries `POST /api/v1/analytics/query` with metrics chosen dynamically from `GET /api/v1/analytics/meta` (`TimingMetricSelection`: throughput, TTFT, generation time, cache hit rate) grouped by **provider × model × day**, enforcing the same truncation and row-count checks as the generations join. Rows merge into `<durable>/or-analytics-timing.jsonl` by `provider × model × day` using read-merge-atomic-rewrite (`os.CreateTemp` + `os.Rename`). Auth reuses `ResolveOpenRouterKeys` unchanged and never persists raw keys. When no management key is available, the code returns `NoUpstreamKeyError`, which renders as `upstream_timing: not_fetched` with the exact operator command to run.
- **Upstream matrix (`BuildUpstreamMatrix`).** Combines timing rows (`TimingAggregationNote`: unweighted median of daily aggregates; `CacheAggregationNote`: request-weighted mean of daily ratios) and synced generation cache-token metrics into separate labeled cells.

> [!WARNING]
> **`or-route-cache.jsonl` is intentionally not parsed for switching.** That Pi-side prober file keys entries by `responseId` with no session key, so it cannot support session-switch attribution. Do not wire a switching parser over it unless a session key is introduced.

---

## CLI and web API surface

- **CLI (`tokenbadger performance`).** Supports `--section speed|context|ttft|providers|matrix|all`, `--grain`, `--model`, `--provider`, `--repo`, `--since`, `--as-of`, `--tag`, `--format json|text`, `--durable-dir`, and `--revalidate`. `--era` is deprecated in favor of `--tag` and carries a bounded release-countdown warning (`eraFlagReleases`). When `--home` is omitted, `selectedPerformanceDirs` honors `PI_API_PERFORMANCE_DIR` without enabling or mutating any recorder.
- **Web API (`GET /api/v1/performance/{speed,context,ttft,providers,matrix}`).** Parses canonical scope parameters (`range`, `since`, `as_of`, `model`, `provider`, `repo`, `tag`) through `internal/uistate` so invalid values return HTTP `400` rather than silently falling back to all data. Scan-backed sections (`speed`, `context`, `ttft`) share the Explore snapshot cache (`X-Snapshot-At`), while `providers` and `matrix` read durable upstream logs without scanning local stores.
- **Web UI routing.** The standalone `#/performance*` tab was retired and permanently redirects to `#/models` (efficiency panel, or providers panel for `?view=providers`); see [`internal-cli.md`](internal-cli.md) for the redirect contract.

---

## What this subsystem does not do

- Does not activate, configure, or write to any external timing recorder or read auth files during local collection.
- Does not pool timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) or merge Era 1 and Era 2 in default stability views.
- Does not emit prompt or response bodies, unhashed session identifiers, or OpenRouter management keys in outputs, caches, or URLs.
- Does not modify the additive token/cost accounting ledger.

---

## Why it's this way

Retained rulings whose original IDs are cited in code comments or that prevent accidental regressions:

| ID | Why |
| :--- | :--- |
| OQ-P1 | `message.tokStats` emits `{wait, e2e}` (int ms), where `wait` is not TTFT. Project `wait_ms`/`e2e_ms` alongside `responseMetrics` with the mixed-epoch validation rule; never alias `wait` to TTFT. |
| OQ-P2 | Context binning uses the five explicit constants in `SpeedContextBins` with `SpeedMedianMinN` and `SpeedRegressionMinN` gates rather than `internal/report`'s mechanical-comparison `bin()` defaults. |
| OQ-P3 | Upstream timing lives in `<durable>/or-analytics-timing.jsonl` merged by `provider × model × day` via atomic rewrite, reusing `ResolveOpenRouterKeys` unchanged and degrading to `not_fetched` when unauthenticated. |
| D-P5 | `/api/v1/performance/*` remains a live, parity-tested HTTP projection of `internal/aggregate` even though the standalone `#/performance` web tab was consolidated into Models. |
| D-P6 | Projection layers (CLI and HTTP handlers) contain zero core aggregation math; all statistical calculations stay pure in `internal/aggregate` and `internal/provider`. |

---

## Current values

Verified at `04cdf61`. The prose above explains what each setting is for; this table is the only place the exact values live.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Maximum sane turn duration | `86400000` ms (24 h) | `internal/local` (`maxSaneTurnMS`) |
| Local session line-cache version | `9` (read-compatible with `7`) | `internal/local` (`sessionCacheVersion`, `sessionCacheVersionV7`) |
| Performance JSON schema version | `1` | `internal/aggregate` (`PerformanceSchemaVersion`) |
| Context-size prompt bins | `<10k`, `10-50k`, `50-100k`, `100-200k`, `200k+` | `internal/aggregate` (`SpeedContextBins`) |
| Median minimum sample gate | `5` | `internal/derive` (`MinMedianN`), aliased as `internal/aggregate` (`SpeedMedianMinN`) |
| Regression robust-SE sample gate | `30` | `internal/aggregate` (`SpeedRegressionMinN`) |
| OpenRouter Era 1 / Era 2 cutoff | `2026-10-07T18:12:00Z` | `internal/provider` (`EraCutoff`, `CutoffDay`) |
| Durable upstream timing log | `<durable>/or-analytics-timing.jsonl` | `internal/provider` (`TimingLogFile`) |
| `--era` deprecation window | `2` releases | `cmd/tokenbadger` (`eraFlagReleases`) |
| Snapshot cache TTL (scan-backed API) | `120` s (`X-Snapshot-At`) | `cmd/tokenbadger/performance_web.go` |
| Durable directory override env var | `TOKENBADGER_DB_DIR` | `cmd/tokenbadger` (`--durable-dir`) |
| Performance capture directory env var | `PI_API_PERFORMANCE_DIR` | `cmd/tokenbadger` (`selectedPerformanceDirs`) |
