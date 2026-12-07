---
title: "Web UI for the experienced user — five surfaces, derivation catalog, and CLI/JSON parity"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: ee0720f
covers:
  - internal/derive/constants.go
  - internal/derive/rollup.go
  - internal/derive/freshness.go
  - internal/derive/projects.go
  - internal/derive/brief.go
  - internal/derive/brief_events.go
  - internal/derive/models.go
  - internal/derive/cache.go
  - internal/derive/cache_surface.go
  - internal/derive/coordination.go
  - internal/derive/session.go
  - internal/serve/envelope.go
  - internal/tags/record.go
  - internal/tags/store.go
  - internal/uistate/scope.go
  - internal/quota/continuity.go
  - cmd/tokenbadger/web.go
  - cmd/tokenbadger/brief.go
  - cmd/tokenbadger/brief_web.go
  - cmd/tokenbadger/projects.go
  - cmd/tokenbadger/projects_web.go
  - cmd/tokenbadger/models.go
  - cmd/tokenbadger/models_web.go
  - cmd/tokenbadger/cache.go
  - cmd/tokenbadger/cache_web.go
  - cmd/tokenbadger/coordination.go
  - cmd/tokenbadger/coordination_web.go
  - cmd/tokenbadger/session.go
  - cmd/tokenbadger/session_web.go
  - cmd/tokenbadger/tags.go
  - cmd/tokenbadger/tags_web.go
  - cmd/tokenbadger/doctor.go
  - cmd/tokenbadger/web/static/index.html
  - cmd/tokenbadger/web/static/app.js
  - cmd/tokenbadger/web/static/brief.js
  - cmd/tokenbadger/web/static/projects_table.js
  - cmd/tokenbadger/web/static/models.js
  - cmd/tokenbadger/web/static/cache.js
  - cmd/tokenbadger/web/static/coordination.js
  - cmd/tokenbadger/web/static/session.js
tags: [reference, web, ux, derive, serve, tags, quota]
summary: "As-built reference for Token Badger's experienced-user web UI (stories S1–S14, slices R0–R6): the five story surfaces plus shared session drill, global URL state and design-system constants, pure backend derivation catalog, append-only tag annotations, envelope serving contract, and CLI/JSON parity."
vantage:
  status-chip: true
---

# Web UI for the experienced user — five surfaces, derivation catalog, and CLI/JSON parity

**Status:** Verified 2026-12-07 against `ee0720f`. MEASURED: Go unit and web suites across `internal/derive`, `internal/serve`, `internal/tags`, `internal/uistate`, `internal/quota`, and `cmd/tokenbadger` plus static JS test suites under `cmd/tokenbadger/web/static/*.test.mjs` verified against the live tree.

Token Badger's experienced-user web UI answers the recurring operational questions of a power user across five story surfaces (**Brief**, **Projects**, **Models**, **Coordination**, and **Cache**) plus a shared **Session detail** drill target. Every figure on screen is produced once in the pure `internal/derive` catalog, wrapped in one `internal/serve.Envelope`, and exposed identically via `/api/v1/*` HTTP handlers and `tokenbadger` CLI subcommands so human operators and agents read the exact same numbers.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Global design-system constants & grain picker | `internal/derive/constants.go` | `MinOutputTokens`, `ShareTopN`, `BriefFloor`, `TrailingWindows`, `MinPriors`, `AnomalyMultiple`, `CacheDropPoints`, `MinMedianN`, `QueueStallTTFT`, `DecodeCollapseRatio`, `CompactionColdPrefillFloor`, `PickGrain` |
| Pure rollups & freshness | `internal/derive/rollup.go`, `freshness.go` | `Filter`, `Rollup`, `PriceRollup`, `MixOf`, `Freshness`, `PartialFromExit` |
| Five-surface derivations | `internal/derive/brief.go`, `brief_events.go`, `projects.go`, `models.go`, `cache_surface.go`, `coordination.go`, `session.go` | `Brief`, `Projects`, `Models`, `ModelMix`, `EffectiveRate`, `CostPerOutput`, `WasteRanking`, `ProviderChoice`, `ComparisonReadiness`, `CounterfactualsFromObservations`, `PeakScheduleExposuresFromObservations`, `Cache`, `CacheSavings`, `CacheFlapping`, `Coordination`, `Sessions`, `SessionDetail` |
| Shared serving envelope | `internal/serve/envelope.go` | `Envelope`, `Params`, `Build`, `ScopeView`, `AgentLink`, `View` |
| Append-only tag annotations | `internal/tags/record.go`, `store.go` | `FileName`, `Record`, `Append`, `Load`, `Current`, `Add`, `Window` |
| Global URL & query scope | `internal/uistate/scope.go`, `cmd/tokenbadger/web/static/url_state.js` | `Scope`, `Route`, `ParseQuery`, `EncodeQuery`, `ParseHash`, `EncodeHash` |
| Quota continuity sentinel | `internal/quota/continuity.go`, `cmd/tokenbadger/doctor.go` | `CheckEdgesContinuity`, `ContinuitySentinelEvent`, `ReadContinuitySentinels` |
| Web handlers, CLI parity & static UI | `cmd/tokenbadger/{brief,projects,models,cache,coordination,session,tags}{,_web}.go`, `cmd/tokenbadger/web/static/` | `/api/v1/{brief,projects/summary,models,cache,coordination/*,sessions/*,tags,costs/price}` and matching CLI commands |

**Reads with:** [`web-url-state.md`](web-url-state.md) (global URL scope grammar and shared test vectors), [`price-model.md`](price-model.md) (pure repricer, blended cost, schedule-aware rate cards, counterfactuals), [`performance-analytics.md`](performance-analytics.md) (timing grains, TTFT, and context-depth analytics), [`usage-report.md`](usage-report.md) (offline schema-3 collector), [`provider-routing-eras.md`](provider-routing-eras.md) (Era 1–3 routing history modeled via tags), [`web-ui-redesign.md`](../design/web-ui-redesign.md) (P2 #6 convergence with the React live activity UI), [`tokenbadger-architecture.md`](../design/tokenbadger-architecture.md) (system-wide layering and honesty invariants), [`docs/design/ui/r0-foundations.md`](../design/ui/r0-foundations.md)–[`r6-cleanup.md`](../design/ui/r6-cleanup.md) (per-slice UI specs), and [`ux-research-synthesis-2026-10-20.md`](../research/ux-research-synthesis-2026-10-20.md) (original UX audit and evidence base).

---

## Principles and honesty invariants

Seven principles govern every surface, backed by six owner ruling principles (**PA–PF**):

1. **Two kinds of question, two kinds of answer.** Event questions (*what happened recently? what hurt cache?*) render as ranked event feeds; ranking and trend questions (*which projects use most? what is my model mix?*) render as sorted tables or share-over-time charts.
2. **One canonical dollar, labeled and drillable.** Every dollar total is a blended figure combining actual metered USD and fully-loaded subscription shadow USD (100%-utilization model, see [`price-model.md`](price-model.md)), always identified as blended and drillable into its actual vs. shadow components and rate-card/subscription-model versions (`PE`: hover summarizes, click explores). Unknown model/rate usage stays `null` (never `$0`), and nonadditive evidence grains (SDK vs. transcript) are never summed.
3. **Caveats are part of the answer, not a banner.** Each panel carries an inline one-line provenance strip (`window · tag scope · grain · n`) instead of glossary walls. Comparison readiness gaps render inline in place of an unclaimable number.
4. **Shared time range, in the URL, everywhere.** One global scope (`range`, `since`, `as_of`, `project`/`repo`, `model`, `provider`, `tag`) persists in the URL hash across all surfaces (see [`web-url-state.md`](web-url-state.md)).
5. **Generic, not owner-specific.** No user-specific routing eras or coordinator vocabulary are built in. Named date ranges are data: append-only **tags** (`internal/tags/`) written via CLI/API, rendered as bands and scope filters.
6. **Agents are first-class readers.** Every web surface has a CLI/JSON counterpart calling the exact same `internal/derive` function and emitting the exact same `internal/serve.Envelope`. A UI-only number is a bug.
7. **Freshness is visible or the number does not ship.** The global freshness strip (`as of HH:MM · coverage X% · partial`) is always visible and never collapsible; stale sources are named explicitly rather than reading as zero.

**Honesty invariants (binding on every surface):**
- Timing grains (`sdk_stream_invocation`, `sdk_assistant_message`, `sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) are never pooled and always named (`PickGrain` selects the most-populated grain when >1 exists).
- Differently-tagged routing regimes are never silently blended into one stability number.
- SDK and transcript observations are never summed into one total.
- Unknown is a schema-level `null` with a named reason (`rate_unknown`, `thinking_unknown`, `usage_unknown`), never coerced to `0`.
- Provider switches are a day-precision lower bound (`SwitchesLabel`); lead metric is sessions-with->1-provider.
- Partial (`exit-2`) evidence is flagged `partial` with the gap named, never silently dropped or treated as complete.
- **Metadata and vitals only (PC):** no API keys, home paths, prompt text, response bodies, or transcript content appear in the web UI or API payloads.
- **Explicit non-features:** no quota headroom gauge or burn-rate projection (`ee69a9cb`), no built-in A/B period-comparison view (`2ebea7a9`, two browser tabs + URL state + tags suffice), no whale-specific UI (`774180ba`), no 0–100 health grade, and no Operator drawer (`PF`: measurement debugging is CLI/doctor only).

---

## Five surfaces and shared session drill

| Surface | Stories covered | Primary answer type | Key widgets & behavior |
| :--- | :--- | :--- | :--- |
| **Brief** (default landing) | S1 recent window, S10 trust, S11 queue stalls, S12 peak schedule warnings, S13 compaction cold-prefill spikes, S14 quota oscillation alerts | Newest-first events feed | Window summary card (blended cost, tokens, sessions, Δ vs. 7 trailing same-length windows), top 3 projects, top 3 sessions, clickable peak-concurrency card with sparkline, and ranked events feed (`anomaly`, `new_provider`, `cache_drop`, `tag_created`, `queue_stall`, `peak_schedule_exposure`, `compaction_prefix_break`, `quota_oscillation`). Global filters only. |
| **Projects** | S2 top projects, S6 per-project coordination entry | Canonical ranking table | Ranked project table (blended cost, in/uncached/out tokens, sessions, share %, Δ vs. previous equal window, cost-dominant model) plus top-8 + Other share bar. Row click sets global `project` scope. Its totals are the canonical totals across all surfaces. |
| **Models** | S3 mix, S4 efficiency, S8 provider choice/pricing, S11 decode bandwidth contention, S12 counterfactuals & schedule traps | Share trend + per-model ledger | Stacked mix trend (Absolute/Percent toggle, hourly <48h else daily); per-model ledger (token/cost/session shares, effective $/Mtok, single named timing grain p50/p90, cost-per-output sparkline, counterfactual reprice candidate picker at settled parity cache hit rates); waste ranking (min-output floor `MinOutputTokens`, cache writes excluded); provider choice & endpoint health panel (TTFT queue stalls vs. decode rate collapse under context, peak-schedule trap badges, tag bands); inline readiness slot for unclaimable head-to-heads. |
| **Coordination** | S6 generic rollups, S7 drill-in entry | Rollup strip + expandable run table | Rollup strip (runs, agents/run median & p90, peak concurrency, coordinator-vs-worker token split %, retry rate, outcome mix from paired observations); per-project coordination share table; per-run table expanding in place to lane rows (no modal, no quality score). |
| **Cache** | S5 cache trend & impact, S8 flapping, S11 failover traps, S13 compaction prefix breaks | Trend + events feed | Single-denominator hit-rate trend (`cached ÷ total input incl. cached`) with tag bands; stacked uncached-vs-cached input split; savings card (rate-card version named, unknown-rate models excluded and counted); flapping & failure events (sessions-with->1-provider, switch lower bound, new providers, cold-heavy sessions, `failover_trap` events, and `compaction_prefix_break` events classified distinctly as `architectural_prefix_break`); tier-2 candidates note until session-keyed route logging exists. |
| **Session detail** *(shared drill target, not a tab)* | S7 outlier drill, S11 per-request vitals, S13 compaction cold-prefill | Timeline + lane tree | Reached from any surface via hashed session key (`SessionKey`) with prior URL scope and scroll position preserved (`scroll_restore.js`); shows header totals/cache split/blended cost, per-request timeline with TTFT queue-wait vs. decode-rate decomposition and compaction cold-prefill warnings, and workflow lane tree. Vitals only (`PC`). |
| *(CLI/doctor only)* | S14 quota continuity & measurement debugging | Internal CLI commands | Quota prober/edges, calibration, source doctor, and `tokenbadger doctor quota-continuity` (confirmation hysteresis against transient 0% resets and upstream unresets). Data endpoints remain available for agents and diagnostics; web panels are removed (`PF`). |

---

## Global chrome and design-system constants

Per owner ruling **PD**, shared thresholds and chrome live once in `internal/derive/constants.go` and `cmd/tokenbadger/web/static/provenance.js` / `url_state.js`, never redefined per surface:

| Constant / Control | Value / Behavior | Owning symbol |
| :--- | :--- | :--- |
| Range presets | `last-seen` (floor `8h`), `8h`, `24h` (default), `7d`, `30d`, `custom` (explicit `since` + `as_of`) | `internal/uistate/scope.go`, `BriefFloor` |
| Small-session floor | `1,000` output tokens (shared by Models waste ranking and Cache cold-heavy ranking) | `MinOutputTokens` |
| Share display cap | Top `8` + `Other` across all share displays | `ShareTopN` |
| Brief comparison window | `7` trailing same-length windows, minimum `3` known priors before Δ is stated; anomaly at `≥ 2.0×` median | `TrailingWindows`, `MinPriors`, `AnomalyMultiple` |
| Cache-drop threshold | `> 2.0` percentage points vs. trailing median (PA-provisional) | `CacheDropPoints` |
| Median sample gate | Minimum `n = 5` samples before stating a median | `MinMedianN` |
| Queue-stall TTFT threshold | `60s` (`60,000 ms`, PA-provisional) | `QueueStallTTFT`, `QueueStallTTFTMS` |
| Decode-collapse ratio | `≤ 0.5` output tok/s ratio vs. short-context baseline p50 (PA-provisional) | `DecodeCollapseRatio` |
| Compaction cold-prefill floor | `100,000` uncached input tokens on sudden `cached_tokens == 0` turn | `CompactionColdPrefillFloor` |
| Grain selection rule | Most-populated grain (`most_populated`), deterministic tie-break (`grainOrder`), never pooled | `GrainDefaultRule`, `PickGrain` |

---

## Backend derivation pipeline and catalog

Data flows strictly one way: **Collect** (`internal/local/`, schema 3 + stat-invalidated accounting cache) → **Reprice** (`internal/pricing/`, pure metered + subscription shadow pricing) → **Derive** (`internal/derive/`, pure functions over collected windows) → **Serve** (`internal/serve/`, one envelope for web and CLI). **Annotate** (`internal/tags/`) feeds Derive only.

| # | Derivation | Canonical definition | Primary function(s) |
| :-: | :--- | :--- | :--- |
| 1 | **Blended cost** | Actual metered USD + fully-loaded subscription shadow USD over disjoint rows; components separable; `null` when rate/model unknown | `pricing.Price`, `derive.PriceRollup` |
| 2 | **Project ranking** | Blended cost, token split, sessions, share %, Δ vs. previous equal window, cost-dominant model grouped by repo | `derive.Projects` |
| 3 | **Model mix share** | Per-model share of tokens, blended cost, and sessions per bucket (hourly <48h, else daily) | `derive.ModelMix` |
| 4 | **Effective $/Mtok** | Cache-adjusted blended cost per million total tokens per model family | `derive.EffectiveRate` |
| 5 | **Speed (per grain)** | Completion tok/s p50/p90 within one named grain (`MinMedianN = 5`), never pooled | `derive.Models` (`ModelSpeedPayload`) |
| 6 | **Cache hit rate** | `cached ÷ total input including cached` (the single denominator); SDK input conventions labeled per source | `derive.Cache` |
| 7 | **Cache savings** | `cached_tokens × (uncached − cached rate)` at pinned card; unknown-rate models excluded and counted | `derive.CacheSavings` |
| 8 | **Flapping** | Sessions-with->1-provider (lead) and switches as labeled day-precision lower bound | `derive.CacheFlapping`, `derive.FirstSeenProviders` |
| 9 | **Provider choice** | Provider share of generations/tokens and blended-cost consequence with tag bands | `derive.ProviderChoice` |
| 10 | **Coordination rollups** | Coordinator/worker token split, agents/run median & p90, retry rate, outcome mix from paired SDK observations, per-run/lane cost | `derive.Coordination` |
| 11 | **Brief events** | Trailing 7-window median comparison: anomalies ≥2×, cache-hit drop >2pts, new provider, tag created, peak concurrency | `derive.Brief` |
| 12 | **Queue stall / TTFT outlier** | Per-grain TTFT > `QueueStallTTFT` separating queue wait from decode time; surfaces failover traps | `derive.Brief`, `derive.Models`, `derive.Cache`, `derive.SessionDetail` |
| 13 | **Decode bandwidth degradation** | Output tok/s collapse (`≤ DecodeCollapseRatio`) correlated with prompt context depth per endpoint | `derive.Models` (`EndpointHealthPayload`), `derive.SessionDetail` |
| 14 | **Counterfactual reprice** | Cross-workload repricing at settled parity cache hit rate, isolating active-token savings; missing rates stay `null` | `derive.CounterfactualsFromObservations`, `pricing.RepriceCounterfactual` |
| 15 | **Peak schedule exposure** | Request/generation timestamps checked against schedule-windowed provider surcharges (e.g. UTC weekday peak windows) | `derive.PeakScheduleExposuresFromObservations`, `pricing.EvaluatePeakSchedule` |
| 16 | **Compaction prefix break** | Context-swollen turn (`≥ CompactionColdPrefillFloor`) with `cached_tokens == 0` following warm context, classified as `architectural_prefix_break` | `derive.Cache`, `derive.SessionDetail`, `derive.Brief` |
| 17 | **Quota oscillation sentinel** | Confirmation hysteresis before committing permanent reset edges; detects transient 0% flips and upstream unresets | `quota.CheckEdgesContinuity`, `quota.ReadContinuitySentinels`, `derive.Brief` |

---

## Serving contract, tags store, and CLI/JSON parity

- **Envelope (`internal/serve/envelope.go`):** `serve.Build(data, params)` wraps every surface response with `as_of`, `coverage`, `warnings`, `stale`, `partial`, `scope` (`ScopeView`), `agent_link` (`AgentLink` carrying the exact CLI command and HTTP path), and per-series `grain` and `n`.
- **Append-only tags store (`internal/tags/`):** Stored as `tag_annotations.jsonl` in the durable directory alongside quota logs (`PB`). Agents and operators append records via `tokenbadger tags` / `/api/v1/tags`; edits and removals are append-only supersede/tombstone records resolved by `tags.Current`.
- **CLI/JSON parity:**

| Surface / Capability | HTTP endpoint | CLI counterpart |
| :--- | :--- | :--- |
| Brief | `GET /api/v1/brief` | `tokenbadger brief --json` |
| Projects | `GET /api/v1/projects/summary` | `tokenbadger projects --json` |
| Models | `GET /api/v1/models` | `tokenbadger models --json` |
| Cache | `GET /api/v1/cache` | `tokenbadger cache --json` |
| Coordination | `GET /api/v1/coordination/{rollups,runs,runs/{runKey}/lanes}` | `tokenbadger coordination --json` |
| Sessions & detail | `GET /api/v1/sessions`, `GET /api/v1/sessions/{sessionKey}` | `tokenbadger session --json` |
| Blended cost explain | `GET /api/v1/costs/price` | `tokenbadger costs` / `compare` |
| Tags | `GET/POST /api/v1/tags` | `tokenbadger tags` |
| Quota continuity sentinel | *(CLI/doctor only per PF; Brief consumes sentinel summary)* | `tokenbadger doctor quota-continuity` |

---

## Settled rulings and provenance

Preserved from the graduated design ledger (`docs/design/web-experienced-user.md`, settled 2026-10-20 through 2026-10-24, verified built 2026-12-07):

| ID | Date | Ruling / Decision | Owning code |
| :--- | :--- | :--- | :--- |
| `72350c72` | 2026-10-20 | No special "last night"/morning feature; Brief is a generic recent-window view (`last-seen`/`8h`/`24h` presets). | `internal/derive/brief.go`, `cmd/tokenbadger/web/static/brief.js` |
| `51cdf2c1` | 2026-10-20 | No built-in eras; named date-range **tags** (agent-written via CLI/API) are the generic mechanism. | `internal/tags/`, `cmd/tokenbadger/tags.go` |
| `774180ba` | 2026-10-20 | No whale-specific surface; generic coordination stats in UI + CLI/JSON parity; whale analysis is agent work. | `internal/derive/coordination.go`, `cmd/tokenbadger/coordination.go` |
| `ee69a9cb` | 2026-10-20 | No quota-wall gauge or burn-rate projection in this UI; quota detail is CLI/doctor debugging only (`PF`). | `cmd/tokenbadger/web.go`, `cmd/tokenbadger/doctor.go` |
| `f624950c` | 2026-10-20 | Provider stability splits by motive: flapping lives on Cache (cache harm), majority choice lives on Models (pricing). | `internal/derive/cache_surface.go`, `internal/derive/models.go` |
| `2ebea7a9` | 2026-10-20 | No built A/B period-comparison view; URL state + two tabs + tags cover it; rigorous comparison stays in `compare` CLI. | `internal/uistate/scope.go`, `cmd/tokenbadger/compare.go` |
| Two-layer design | 2026-10-21 | Backend derivation layer (`internal/derive`) and UI layer (`cmd/tokenbadger/web/static`) are designed at matched levels; neither invents the other's contracts (owner ruling). | `internal/derive/`, `internal/serve/envelope.go` |
| Canonical cost | 2026-10-21 | Canonical cost is one blended dollar (actual metered + fully-loaded subscription shadow at 100% utilization), always identified as blended and drillable into components (owner ruling). | `internal/pricing/price.go`, `internal/derive/rollup.go` |
| `PA` | 2026-10-21 | Reversible decisions never block implementation: decide as provisional, record, and revisit with data (owner ruling). | `internal/derive/constants.go` |
| `PB` | 2026-10-21 | History is append-only; tags use supersede/tombstone JSONL records written via CLI/API with owner override (owner ruling). | `internal/tags/store.go` |
| `PC` | 2026-10-21 | Web UI shows metadata and vitals, never content (no prompts, responses, or transcripts); stable hashed session keys enable any future stage-two content layer (owner ruling). | `internal/derive/session.go`, `cmd/tokenbadger/web/static/session.js` |
| `PD` | 2026-10-21 | Shared design decisions, conventions, and thresholds live once in the design system (`internal/derive/constants.go`, shared chrome), never ad hoc per surface (owner ruling). | `internal/derive/constants.go`, `cmd/tokenbadger/web/static/provenance.js` |
| `PE` | 2026-10-21 | Derived numbers explain themselves: hover gives a one-line summary, click opens a calculation/rollup exploration view (owner ruling, provisional under `PA`). | `cmd/tokenbadger/costs_web.go`, `cmd/tokenbadger/web/static/provenance.js` |
| `PF` | 2026-10-21 | Measurement debugging (quota/edges/calibration/doctor) is CLI/doctor only; no Operator drawer in the web UI; data/diagnostic endpoints remain for agents (owner ruling). | `cmd/tokenbadger/doctor.go`, `cmd/tokenbadger/web.go` |
| Counterfactual parity | 2026-10-24 | Counterfactual reprice normalization evaluates cross-workload pricing at settled parity cache hit rates, isolating active-token savings from cache effects (owner ruling). | `internal/pricing/counterfactual.go`, `internal/derive/models.go` |
| Queue vs. decode | 2026-10-24 | Queue stalls (unbounded TTFT > `60s`) are reported separately from provider decode throughput, exposing failover tail-latency traps (owner ruling). | `internal/derive/models.go`, `internal/derive/cache_surface.go`, `internal/derive/session.go` |
| Compaction prefix breaks | 2026-10-24 | Compaction cold-prefill spikes from out-of-band prompt reformatting are classified as architectural prefix breaks (`architectural_prefix_break`), not provider cache invalidation (owner ruling). | `internal/derive/cache_surface.go`, `internal/derive/session.go` |
| Quota hysteresis | 2026-10-24 | Quota state logging enforces confirmation hysteresis before committing permanent resets, resilient against upstream transient 0% reports and unresets (owner ruling). | `internal/quota/continuity.go`, `cmd/tokenbadger/doctor.go` |
