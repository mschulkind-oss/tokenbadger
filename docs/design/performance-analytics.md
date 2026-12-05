---
title: "Token Badger speed/performance analytics"
date: 2026-10-14
status: implemented
stage: DESIGN
tags: [design, tokenbadger, performance, speed, analytics]
summary: "Speed/performance analytics for Token Badger: tokStats ingestion prerequisite, a shared speed core in internal/aggregate, five analyses (speed profile, context-size effect + regression, TTFT decomposition, OpenRouter upstream providers, cross-provider matrix), performance CLI with full parity, and a Performance web tab — docs only, no code."
vantage:
  status-chip: true
---

# Token Badger speed/performance analytics

**Status:** Implemented 2026-10-14 (shipped P1→P2→P3; see [§0](#0-as-shipped-2026-10-14)). Coordinator decisions D-P0…D-P6 settled 2026-10-14; resolved questions in [§10](#10-open-questions).

> **In short.** Token Badger knows tokens and cost per request but answers almost no speed questions: direct Pi sessions have no usable timing path (newest `message.tokStats` is dropped at parse; legacy `tokRate` is excluded from compare), and OpenRouter upstream timing (throughput, TTFT, generation time, cache hit rate) is documented but never fetched. This design adds a P0 `tokStats` ingestion prerequisite, a pure speed core in `internal/aggregate` over `local.Result`, five analyses (A–E), a `tokenbadger performance` CLI with full parity, and a Performance web tab. Grain strata (`sdk` / `legacy_tokrate` / `tokstats` / `core` / `openrouter-upstream`) are never pooled.

**Why it matters.** The only speed source `compare` uses today is SDK `completed_ms` (client completion boundary) over paired workflow observations; direct-session traffic and all upstream provider timing are invisible. Any "which route is faster" claim today is an unmatched-cohort observation, not a comparison.

**Non-goals.** No new timing instrumentation or recorder activation (capture stays operator-only per `request-evidence.md`); no causal speed-winner claims; no Era 1 / Era 2 mixing (per `provider-routing-eras.md`); no prompt/response content anywhere; no change to the additive token/cost ledger.

**Start at [§3](#3-speed-core)** — everything else falls out of it.

**Reads with:** [`token-badger-overhaul.md`](token-badger-overhaul.md) (P6 parity-by-construction, D3 core choke point, W-table parity contract — this design extends it), [`../reference/request-evidence.md`](../reference/request-evidence.md) (timing boundaries, nonadditive grains, mechanical-comparison defaults), [`../reference/provider-routing-eras.md`](../reference/provider-routing-eras.md) (era-split obligation).

## 0. As shipped (2026-10-14)

Shipped P1 (tokStats ingestion + A/B/C core + CLI), P2 (OR analytics-timing
fetch + providers/matrix CLI), and P3 (Performance tab + `/api/v1/performance/*`
with CLI-vs-API parity tests) in one build; final QA commit `docs: performance
analytics shipped`.

- **Live findings.** `performance --section speed --grain tokstats` over current
local evidence: `gpt-6-astra` × `openai-codex` n=4,070, p50 ≈ 19.8 output/completion
tok/s — order-of-magnitude agreement with the prior ~19.5 finding; DeepSeek
`:floor` × `openrouter` n≈40.9k, p50 ≈ 80.4 tok/s, much faster as before.
Boundary throughout is output/completion (`e2e`), client-derived/unverified.
Context OLS on the `openrouter` cohort: prefill tax ≈ 35.9 ms/1k prompt tok,
R² ≈ 0.85, n=541 (same order as the earlier ~58 ms/1k, R² 0.79; different
scope). Bins monotone (completion p50 rises, tok/s falls with context).
- **Day-precision generations caveat.** Upstream generation records carry day
precision only, so `total_switches` is an order-dependent lower bound
(same-midnight order falls back to generation id) — the caveat string travels
in every providers/matrix output. An `--era era1` view over a durable window
that starts after 2026-10-07T18:12:00Z is honestly empty (0 sessions), not a
regression: state the window.
- **Spikes: NO-ADOPT.** Companion ingestion spikes measured and rejected —
[ingestion-efficiency](../research/ingestion-efficiency.md): Spike A
(skim-then-parse prefilter, −1.1% bench, noise) and Spike A2
(`GOEXPERIMENT=jsonv2`, wall regressed noisily) both NO-ADOPT; the shipped
scanner stays on stdlib `encoding/json`.
- **Operations note.** In containers the server's default durable dir resolves
to the read-only `/ctx/tokenbadger` mount (which holds a stale generations
log and no timing log, so matrix renders `not_fetched`); point it at live
state with `TOKENBADGER_DB_DIR` (server) or `--durable-dir` (CLI), and pass
`--durable-dir` to `openrouter timing` for the same reason.

---

## 1. Principles and invariants

Inherited from the overhaul (P6 parity by construction, P7 deterministic replays, P8 privacy allowlist, P9 honest numbers) plus:

- **PP1. Never pool grains.** `sdk_stream_invocation` / `sdk_assistant_message`, `legacy_tokrate`, `tokstats`, `transport_generation_attempt`, and `openrouter-upstream` are separate views with separate boundaries. Each panel/section names its grain and boundary inline. Mixed-boundary rollups are rejected the way `Compare` refuses pooled stats across boundaries (`internal/report/compare.go`: it groups by `grain:boundary` and marks a mixed set `mixed_boundaries_not_pooled`).
- **PP2. Client-derived until proven otherwise.** Every locally observed rate carries the existing provenance string ("client-derived; timing boundaries not independently verified"). `tokStats.wait` is NEVER labeled TTFT; `e2e ≈ record-ts minus message-ts` within ~5 ms p90 (Oct-5 finding) stays a measured correspondence, not a definition.
- **PP3. Observational, never causal.** All cross-route speed statements reuse the compare readiness language (`observational_matched_cohorts`, "No causal speed winner"). Thinking level unknown on the SDK grain, cache warmth, and time-of-day are stated confounds wherever they apply.
- **PP4. Parity by construction (inherited P6).** The speed core computes; CLI and web project. Every web panel names its CLI command. Agents get every number without the web UI.
- **PP5. Aggregates only.** No prompt/response bodies, no raw session/request/process IDs (hashed session keys only, existing conventions), no credentials. Analytics fetch uses the management key from the environment; it is never printed, stored, or cached.

## 2. P0 prerequisite: ingest Pi `message.tokStats {wait,e2e}`

**Problem.** `internal/local/performance.go` parses only `message.tokRate` (schema 1); `grep tokStats|e2e|waitMs internal/local` returns nothing. The newest Pi timing is recorded by the producer and dropped by the collector. In current artifacts the tokRate-projected observation count is ~0 (no Pi sessions in that collect scope), so direct-session speed has no path at all.

**Change (projected fields only).**

- New `TokStats` struct beside `Performance` in `internal/local/performance.go` (or an adjacent new file if the implementer prefers — same package): `wait_ms`, `e2e_ms` as pointers (absent ≠ zero), `provenance: "client-derived; unverified boundary"`, plus record-level `responseMetrics.firstDeltaAt` + `startedAt` (epoch-ms ints, verified live) as the TTFT proxy for the tokstats stratum, plus a `message.requestStartedAt` parse list. Parse list: `wait` → `wait_ms`, `e2e` → `e2e_ms` (both pointers); anchors `message.timestamp` / `durationMs` / `requestStartedAt`. **Validation rule:** the reviewer found records with mixed clock/unit epochs (deltas up to epoch-ms magnitude) — any delta outside sane bounds (negative, or larger than the `e2e`/turn duration) becomes `unavailable`, never silently used; the count discarded is carried in coverage.
- Project in `internal/local/pool.go` next to `parsePerformance(msg["tokRate"])`: `x.TokStats = parseTokStats(msg["tokStats"])`. Same allowlist discipline as `project()` — numeric vocabulary only, nesting at most two, no text.
- New grain value `tokstats` on the projected `Observation`, additive-ledger compatible (it is transcript/model-segment evidence, same family as `legacy_tokrate`), but compare/speed must treat it as its own stratum — never merged with `sdk_*` or `legacy_tokrate` rows.
- **Cache-version implications:** transcript/file projections change → bump the `fileCache` version literal in `internal/local/cache.go` from **6 → 7** (`c.Version == 6` read gate ~line 230 and `Version: 6` write literal; there is no named version constant and no `v6` literal anywhere — the reviewer could not locate one because none exists; the workflow cache already sits at its own separate literal `Version: 7` in `cachedWorkflow`). P1 bumps only the fileCache literal 6 → 7. Old caches are reparsed, never silently reused; v5 files already invalid. Cold/warm/revalidate exports must be equivalent (add a test).
- **Provenance labeling:** every downstream consumer prints `grain=tokstats, boundary=client-derived/unverified (wait≠TTFT)` — the panel/CLI section carries this string, not just the JSON.

## 3. Speed core

**Location: `internal/aggregate` (new file(s), e.g. `internal/aggregate/speed.go`).** Justification: D3 already settled the shared core home as `internal/aggregate` (overhaul §11 OQ-1 answer B); speed functions sit beside `BuildBreakdown`/`BuildInsights` and their parity tests. `internal/report` keeps collect/compare schema duties. Reuse `internal/report`'s `bin()` / `quantile` / `modelFamily` where sensible — but those live in package `report`, and `report` imports `aggregate` (check direction before coding): if `aggregate → report` would create a cycle, **duplicate** the ~30-line `quantile`/nearest-rank helper into `aggregate` with a comment naming the source, rather than inverting the dependency. The plan's parity test pattern (CLI vs API byte-equality on fixed scope) applies to every speed section.

**Shape.** Pure functions over `local.Result` + a `SpeedFilter` (since/as-of, repo/model/provider, era, grain, min-n): `BuildSpeedProfile`, `BuildContextEffect` (+ `OLSRegression`), `BuildTTFTDecomposition`, `BuildProviderShare`/`SwitchingStats`, `BuildProviderMatrix`. Outputs are JSON-marshalable structs with per-section coverage counts (`n_timed / n_total`, per grain). Core never touches network or disk; invalid filter → usage error, never a partial aggregate presented as complete.

## 4. Analyses A–E

Conventions reused everywhere: `modelFamily` explicit aliases (no substring matching), nearest-rank `sorted[ceil(q*n)-1]` quantiles, median min-n gate 5 per cell/cohort, cache-share handling per `internal/report/compare.go:138` (SDK openai-completions convention: cache excluded from input; prompt-size binning uses the explicit convention, not raw input). (The `bin()` 100k-prompt / 1k-output / 0.1-cache-share defaults belong to the compare-ledger mechanical comparison, not to speed analysis — speed context bins are the explicit constants in §4B.)

### A. Speed profile

- **Purpose (plain words):** "How fast is each model on each route, typically and at the tail?"
- **Data source + grain:** SDK observations (`completed_ms`, `first_content_ms`, sdk-normalized input/output/cache) — grain `sdk_*`; plus `tokstats` stratum once P0 lands (separate table, same shape, `e2e` standing in for completion with its caveat). Legacy `tokRate` stays out of compare-speed (keep `unsupported_legacy_completion_boundary`); core attempts appear only in their own stratum if collected.
- **Fields:** per model × requested-provider: n, completion p50/p90, first-content p50/p90, output tok/s (`output_tokens / (completed_ms/1000)`) p50/p90 + token-weighted mean.
- **Filters:** model, provider, since/as-of, grain selector, min-n.
- **Output shape:** rows `{model_family, requested_provider, grain, boundary, n_timed, n_total, completion_ms{p50,p90}, first_content_ms{p50,p90}, output_per_s{p50,p90,token_weighted_mean}}`.
- **Caveats:** client completion boundary, not server decode; thinking unknown on the SDK grain only (tokstats carries thinkingLevel/reasoning tokens — see §4B); cache warmth and time-of-day uncontrolled; observational only.

### B. Context-size effect + regression

- **Purpose:** "Does bigger context slow requests down, and by how much per token?"
- **Binned medians (DECIDED — OQ-P2):** prompt-size bins `<10k / 10–50k / 50–100k / 100–200k / 200k+` — printed as explicit constants in every output, no other bin scheme is used in this design. Median completion and tok/s per bin, per model × provider; median cells require **min-n 5**. Cache-share handled per `compare.go` convention (bin it, don't ignore it).
- **Regression (OLS):** `completion_ms ~ prompt_tokens + output_tokens + cached_tokens` (`+ reasoning_tokens` on the tokstats grain), fit per model × provider, **min-n 30**; heteroscedasticity-robust SEs, reported at n ≥ 30 only (below 30: coefficients without SEs; R² is reported but no CIs below 30). Report: `ms_per_1k_prompt_tok` ("prefill tax"), `ms_per_output_tok` → implied marginal tok/s (`1000 / ms_per_output_tok`), robust SEs, R², n. Secondary: Spearman rank correlation for the binned trend (report rho only, no causal gloss).
- **Confounds (stated inline):** thinking unknown on the SDK grain only (the tokstats grain carries `thinkingLevel`/reasoning tokens — reasoning-stratified medians are an option there), cache warmth, time-of-day; observational — coefficients are descriptive, not causal. Cells below min-n print `insufficient_n`, never a rank.

### C. TTFT vs generation decomposition

- **Purpose:** "Is the wait in starting, or in generating?"
- **Fields where allowed:** `first_content_ms` (TTFT proxy at the given grain's boundary) vs `completion_ms − first_content_ms` per output token (generation phase). Available on SDK grain (both offsets present on paired rows); on `tokstats` only if producer fields support it — otherwise the section prints `not_available_for_grain` with the reason, not zeros.
- **Output:** per model × provider: TTFT p50/p90, generation-ms-per-output-tok p50/p90, n. Same caveats as A.

### D. OpenRouter upstream providers

- **Purpose:** "Who actually served the request upstream, did it switch mid-session, and what did upstream timing say?"
- **(i) Synced generations (existing `internal/provider`):** provider share by day × model; switching analysis over per-`session_id` provider sequences: `switches/session`, `sessions_with_>1_provider`. **Era-split at `2026-10-07T18:12:00Z` is a default separate view** (Era 1 vs Era 2 never merged; Era 2 is the default for any stability claim). Reuses `Generation{ID, Session, Model, Provider, Date, …}` and the 3-query analytics join.
- **(ii) NEW analytics timing fetch (OQ-P3 DECIDED):** extend the `POST /api/v1/analytics/query` shape with metrics `avg/p50 throughput`, `total_time_to_first_token`, `generation_time`, `cache_hit_rate`, grouped by **provider × model × day**. Specify: request shape (metrics + dims + day-windowed queries, same `limit:10000` / `truncated=false` / `row_count==len(rows)` strictness as the existing join), storage — timing log at `<durable>/or-analytics-timing.jsonl` with natural merge key **provider × model × day**, written read-merge-atomic-rewrite exactly like the generations path in `internal/provider/sync.go` (`atomicWriteJSONL` + `os.Rename`); auth reuses `ResolveOpenRouterKeys` provisioning with **zero changes** (raw key never written); retention is **'as observed' until upstream TTL is measured**; `report --providers` stays as-is and is NOT this. **No-auth degrade path:** the section prints `upstream_timing: not_fetched` plus the exact command to run.
- **(iii) `or-route-cache.jsonl` local cross-check:** provider per `responseId`, but **no session key** — only sequence-adjacency analysis is honest (adjacent-response provider changes, not session switches). **Decision: DEFER to P3-or-later** (reason: Pi-side prober format, early-schema rows lack provider/endpoints, no session join key, and doctor only stats the file today; wiring a parser now buys an adjacency metric nobody asked for while the era evidence already lives in synced generations). Revisit if a session key appears.
- **Caveats:** upstream attribution exists only for synced generations; `/activity` omits the current day; Era 1 switching rates must never characterize current behavior.

### E. Same-model across providers matrix

- **Purpose:** "Same model, different route — what do the numbers look like side by side?"
- **Shape:** rows = model family, columns = provider — **two separate matrices**: (a) requested local provider (direct vs openrouter route labels), (b) OR upstream provider (StreamLake vs others, Era 2 default). Cells: p50 tok/s + p50 TTFT + n. Matched-cohort note reuses compare readiness language (bins + `RequestedMatch` semantics; requested ≠ effective parity). Insufficient-n cells print `insufficient_n`, never ranked — no "winner" ordering, no bold-fastest styling.

## 5. CLI

`tokenbadger performance` with sections mirroring the page:

```text
tokenbadger performance --section speed|context|ttft|providers|matrix|all
  [--model FAMILY] [--provider NAME] [--since RFC3339] [--as-of RFC3339]
  [--era era1|era2|all] [--grain sdk|tokstats|legacy_tokrate|core|or-upstream|all] [--format json|text]
```

- All JSON output is schema-versioned (`performance` schema 1) with per-section coverage counts (`n_timed / n_total`, per grain).
- `--era` defaults to `era2` for the providers/matrix-upstream sections, `all` (with era column) elsewhere; mixing eras in one view requires explicit `--era all`.
- Every web panel (§6) names its CLI command (e.g. "CLI: `tokenbadger performance --section matrix …`"). Agents get every number without the web UI.

## 6. Web: Performance tab

Layout mirrors §§4A–E as panels: **Speed profile table → Context scatter → TTFT decomposition → Upstream providers (share + switching timeline) → Cross-provider matrix → Anomaly list.**

- **Scatter:** DOM/SVG (no canvas per overhaul linkability rule) tok/s vs context (prompt tokens, log-capable axis) with binned-median overlay + OLS regression line from §4B; the scatter states explicitly whether the fit is in raw or log space. Points link into Explore filtered by the point's cohort.
- **Matrix:** heat-table (color scales but values always printed as text; `insufficient_n` cells styled distinct, never ranked).
- **Switching timeline:** per-day provider share bars + switches/session series, era-split marker line at 2026-10-07T18:12:00Z.
- **Anomaly list:** requests above the cohort p90 (not slowest-n), display capped at 20, with context/output tokens, TTFT/completion times, model/provider, hashed session key — all linking into Explore filtered.
- Every panel shows **grain + boundary + caveats inline** and links into Explore (filtered); drill path: matrix cell → Explore filtered by model/provider; scatter point → Explore filtered by cohort.
- Data arrives via the existing snapshot/WS pattern (120 s snapshot TTL, `X-Snapshot-At` badge); no new WS envelope unless measurement justifies it.

## 7. Slices

Ordering: **P1 → P2 → P3.** Each slice is independently reviewable; fences are hard (a slice must not smuggle the next slice's behavior).

- **P1 — tokStats ingestion + A/B/C core + CLI.** Files: `internal/local/performance.go`, `pool.go`, fileCache literal bump 6→7 in `internal/local/cache.go`, new `internal/aggregate/speed*.go`, `cmd/tokenbadger/performance*.go` (extend the existing `performance.go` stub), tests `performance_test.go` (parse/provenance/absent-vs-zero), `internal/aggregate/speed_test.go` (quantile/OLS/gates), CLI parity test (fixed-scope determinism). Gates: cold/warm/revalidate equivalence; `wait` never labeled TTFT (grep test); grains never pooled (mixed-grain test asserts separate views). Fence: no network, no provider changes, no web.
- **P2 — OR provider analytics (D upstream part + E upstream matrix) + CLI.** Files: `internal/provider/*` (timing-metrics query extension + timing-log storage), `internal/aggregate/speed*.go` (share/switching/matrix-upstream), CLI `--section providers|matrix`. Tests: 3-query join strictness (existing pattern), era-split default (pre/post-cutoff fixture asserts separate views), no-auth degrade (`not_fetched` + command text). Gates: Era 1 rates never appear in Era 2 default view (fixture test); management key never in output/cache (grep test). Fence: no `or-route-cache.jsonl` parser (deferred per §4D(iii)), no web.
- **P3 — web page + parity extension.** Files: `cmd/tokenbadger/web.go` + `web/static/*` (Performance tab, SVG scatter, heat-table, switching timeline, anomaly list), `cmd/tokenbadger/explore.go` if a new API endpoint is needed (`GET /api/v1/explore/performance` preferred over ad-hoc routes). Tests: parity test CLI-vs-API on fixed scope (overhaul §14 pattern); linkability (every panel value is a DOM link); `insufficient_n` never ranked. Gates: vanilla-JS/no-build (D1), hash-routed drill state (D2), snapshot badge. Fence: no core-math changes (projection only).

**Privacy (all slices):** aggregates only; hashed session keys via existing conventions; no prompt/response content in outputs, caches, URLs, or tests.

## 8. Decision ledger

Coordinator decisions, settled 2026-10-14. Do not re-open.

| ID | Ruling |
| :--- | :--- |
| D-P0 | Ingest `message.tokStats {wait,e2e}` in internal/local (projected fields only; cache-version implications analyzed; provenance client-derived/unverified; `wait` never TTFT) |
| D-P1 | Grains never pooled: sdk / legacy_tokrate / tokstats / core / openrouter-upstream always separate views |
| D-P2 | Speed core lives in `internal/aggregate` (new file(s), pure functions over `local.Result`); reuse `bin()`/quantile/modelFamily where sensible (move-vs-duplicate decided by import-cycle check) |
| D-P3 | Analyses A–E as specified in §4 (speed profile; context bins + OLS regression with min-n gate; TTFT decomposition; OR upstream share/switching/analytics-timing/`or-route-cache` deferred; dual cross-provider matrices) |
| D-P4 | CLI `tokenbadger performance --section speed\|context\|ttft\|providers\|matrix\|all` (+ `--model --provider --since --as-of --era`, `--grain sdk\|tokstats\|legacy_tokrate\|core\|or-upstream\|all`, `--format json\|text`); schema-versioned JSON with per-section coverage; every panel names its CLI command |
| D-P5 | Web Performance tab per §6 (SVG scatter + binned-median overlay + regression line, heat-table, switching timeline, Explore drill links, inline grain/boundary/caveats, anomaly list) |
| D-P6 | Slices P1→P2→P3 per §7 with files/tests/gates/fences; privacy: aggregates only, hashed session keys |

## 9. Evidence and references index

- **Scout lanes (2026-10-14):** Lane A local token-speed evidence, Lane B OpenRouter provider surface, Lane C compare/readiness/regression surface — subagent artifacts `task-{1,2,3}.md`.
- **Speed math to reuse:** `internal/report/compare.go` (`promptCounts` cache convention; `quantile`; `metric`/`stats` rate stats; `bin()`; the `Compare` cohort loop; `memberGrain` grains).
- **Ingestion point:** `internal/local/performance.go` (whole file), `internal/local/pool.go` (observation projection), `cmd/tokenbadger/performance.go` (CLI).
- **Upstream fetch:** `internal/provider/provider.go` (`Reader.analytics`, the analytics query join), `internal/provider/sync.go` (`ProviderAdherence` + adherence helpers, generations log), `cmd/tokenbadger/doctor.go` (`checkOpenRouterProber`, the route-cache existence check).
- **References:** `docs/reference/request-evidence.md` (boundaries, nonadditive grains, mechanical comparison, operator-only capture), `docs/reference/provider-routing-eras.md` (Era 1 vs Era 2, rate cards, agent rules).

## 10. Open questions (all resolved)

1. ✅ **OQ-P1 RESOLVED: `tokStats` producer fields are exactly `{wait,e2e}` (int ms) — verified facts.** `e2e ≈ record_ts − message_ts`, median +8 ms / p90 +20 ms (n=113); `wait` is NOT TTFT. P1 projects `wait` → `wait_ms`, `e2e` → `e2e_ms` plus `requestStartedAt`, with the §2 mixed-epoch validation rule.
2. ✅ **OQ-P2 DECIDED: context bins `<10k / 10–50k / 50–100k / 100–200k / 200k+`, median min-n 5, regression min-n 30** (robust SEs reported at n ≥ 30; R² reported but no CIs below 30). Bins are printed as explicit constants everywhere; no other bin scheme appears in this doc.
3. ✅ **OQ-P3 DECIDED: timing log at `<durable>/or-analytics-timing.jsonl`, merge key provider × model × day, read-merge-atomic-rewrite per `internal/provider/sync.go`; reuse `ResolveOpenRouterKeys` with zero changes; retention 'as observed' until upstream TTL is measured.** The no-auth degrade path covers the interim.

<!-- vantage: question id=OQ-P1 leaning="Inspect one live record during P1 and project exactly what the producer emits — no invented fields." -->
<!-- vantage: question id=OQ-P2 leaning="Ship the stated defaults as explicit constants; revisit after the first corpus measurement." -->
<!-- vantage: question id=OQ-P3 leaning="Defer to operator input; the no-auth degrade path keeps P2 shippable without it." -->
