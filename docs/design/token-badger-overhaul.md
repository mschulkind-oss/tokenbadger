---
title: "One aggregation core behind every Token Badger surface — the overhaul"
date: 2026-10-14
status: superseded
stage: SHIPPED
tags: [design, tokenbadger, web, cli, indexer, websocket, insights]
summary: "Token Badger overhaul: a shared aggregation core serving hash-routed Explore drilldown, CLI parity commands, filtered WebSocket subscriptions, a parallelized indexer, and caveated insights — vanilla JS, stdlib-only, no scope beyond docs."
vantage:
  status-chip: true
---

> **Superseded:** This historical October 2026 overhaul design has been superseded by [`docs/reference/tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md) and [`docs/reference/web-ui-redesign.md`](../reference/web-ui-redesign.md).

# One aggregation core behind every Token Badger surface — the overhaul

**Status:** Implemented 2026-10-14 (commits `262a2df`..`37ef80d` on `main`, on top of pre-overhaul base `a30ca34`). Verified against `1ad9094` (web routes in `cmd/tokenbadger/web.go` (`NewWebHandler`), WS hub in `cmd/tokenbadger/websocket.go` (`DeltaHub`), `local.Scan` in `internal/local/local.go`, `report.Summarize` in `internal/report/report.go`). Coordinator rulings D1–D9 settled 2026-10-14; three questions remain open ([§11](#11-open-questions)).

> **In short.** Every number Token Badger shows — web or CLI — comes from one shared aggregation core, so parity holds by construction; the web becomes a deep-linkable Explore drilldown over that core, the indexer gets faster without getting wrong, and the WebSocket stops shouting every delta at every client.

**Why it matters.** Today the dashboard and the CLI compute similar-but-different answers (web-only breakdown/repo detail with no CLI equivalent, substring repo matching, canvas charts with no URL state), the collector is fully serial, and every WS client receives the identical full delta at a 500 ms tick. Each surface drifts on its own; each fix lands twice or not at all.

**The shape.** One aggregation core (`internal/report` extension or new internal package) → three consumers: existing web handlers, new `breakdown`/`insights` CLI commands, and a filtered WS projection layer. Around it: hash-routed Explore UI, file-level worker-pool indexer, per-client WS subscriptions, caveated insights.

**Cost.** New shared-core API becomes the choke point every surface must go through (good friction, but it slows the first stage). WS protocol gains a subscribe envelope — old clients that ignore it keep working but keep receiving unfiltered deltas. Indexer concurrency adds a determinism obligation (ordered merge) on every future parse change.

**Start at [§4](#4-shared-aggregation-core--the-choke-point)** — everything else falls out of it.

**Needs your ruling:** [OQ-1](#OQ-1), [OQ-2](#OQ-2), [OQ-3](#OQ-3).

**Reads with:** [`token-badger-overhaul-plan.md`](token-badger-overhaul-plan.md) (the build hand-off — file map, reuse, traps, S1–S5 gates; takes precedence on nothing, the design wins on behavior), [`../reference/provider-routing-eras.md`](../reference/provider-routing-eras.md) (era-split obligation for all insights), [`../qa/quota-token-attribution.md`](../qa/quota-token-attribution.md) (why the edge/session index lost its token totals and what is still open).

---

## 1. Principles and invariants

Inherited web invariants (zero-token overhead, read-only GET/HEAD, zero content disclosure, single binary, empirical ground truth). This overhaul adds:

- **P6. Parity by construction.** No breakdown, insight, or total exists in two implementations. The shared core computes; handlers and commands project. A parity test enforces it; a reviewer finding two implementations rejects the change.
- **P7. Deterministic replays.** Same evidence in → byte-identical aggregates out, regardless of worker count, tick timing, or client mix. Concurrency must never move a `Duplicates`/`Conflicts` count.
- **P8. Privacy allowlist preserved.** The `project()` field allowlist is the boundary between transcript text and cache/aggregates. Any parse fusion (S1) must keep byte-identical allowlist behavior; the plan names the test that proves it.
- **P9. Honest numbers.** Every insight carries its caveats where it is shown: coverage, nonadditive SDK views, era splits. An insight whose caveats are unknown is not shown — the empty state says what is missing and how to capture it.
- **Forbidden behavior.** The indexer never parallelizes within a workflow hash chain (sequential by construction). The WS layer never blocks the poll loop on a slow client (bounded queue, drop-coalescible, resync by cursor). The web layer never stores prompt/response text in URL state (ids and filter keys only).

## 2. Non-goals

- No framework, bundler, or npm step (D1); no SSR or server templates.
- No persistent DB engine, no multi-user auth, no agent process control (inherited).
- No new timing instrumentation: benchmarks reuse existing `Collection.ElapsedMS` (`cmd/tokenbadger/collect.go:91`) plus a new collector benchmark; no core-attempt activation changes.
- No causal claims across unmatched cohorts; no mixing of OpenRouter Era 1 / Era 2 samples (per `AGENTS.md`).
- No `session-cache stats` rescue beyond deciding its fate (see [§8](#8-cli-parity--every-view-has-a-command), CLI-7).

## 3. System architecture

```mermaid
flowchart TD
    Evidence["Evidence (local.Scan → Result)"]
    Core["Shared aggregation core\n(breakdowns, insights, filters)"]
    Web["Web handlers\n(Explore API + existing 12 routes)"]
    CLI["CLI (breakdown, insights,\n--json session-cache query)"]
    WS["WS DeltaHub\n(global compute → per-client project)"]
    UI["Explore SPA (hash router,\nvanilla JS, breadcrumbs)"]

    Evidence --> Core
    Core --> Web
    Core --> CLI
    Web --> WS
    WS --> UI
    Web --> UI
```

One-writer rules: the indexer owns `Result`; the core owns aggregates (pure function of `Result` + filter); the hub owns per-client cursors; each client owns its URL state. State already on disk (caches v1/v6/v7, edge log, quota state) is reused as-is; no migration.

## 4. Shared aggregation core — the choke point

A pure, side-effect-free package computing, at minimum: period bucketing (month/day/hour), breakdown by dimension (repo, model, provider, agent, role), top drivers, cache-efficiency stats, mix-shift series, anomaly days vs trailing median, expensive sessions. Inputs: `local.Result` (or current `report` inputs) + a filter struct (since/as-of, repo/model/provider/agent/role, granularity, group-by). Outputs: JSON-marshalable structs shared by web handlers and CLI formatters.

Degenerate inputs: empty evidence → empty buckets with coverage explanation, never a zero that reads as "no usage". Filter matching nothing → explicit empty state naming the filter. Duplicate/conflicting observations → counted through existing `Duplicates`/`Conflicts` semantics, surfaced in coverage.

Failure paths: core never touches network or disk, so failure is limited to invalid filter (rejected with usage text, exit non-zero for CLI / 400 for HTTP) — never a partial aggregate presented as complete.

## 5. Explore drilldown and hash routing (D2, D4, D9)

Route shape (hash-based, order-stable encoding): `#/explore?granularity=month&...` → `#/explore?granularity=day&period=2026-10&...` → `#/...&dimension=repo&...` → `#/...&repo=X` (detail). Back/forward buttons traverse drill levels; every filter change replaces or pushes hash state consistently (one rule, stated in the plan). Breadcrumbs render the full trail at every level; every number or row that has a finer view is a link.

Views and their CLI equivalents (each row is a parity pair; the plan's parity test covers them):

| # | Web view | CLI equivalent | API endpoint | Core function |
| :--- | :--- | :--- | :--- | :--- |
| W1 | Explore period table (month/day/hour buckets) | `breakdown --granularity month\|day\|hour` | `GET /api/v1/explore/buckets` (S3; supersedes read-only use of `/api/v1/sessions/time-breakdown`) | `aggregate.BuildBreakdown` |
| W2 | Bucket breakdown by dimension (repo/model/provider/agent/role/model-type) | `breakdown --granularity day --group-by repo` (etc.) | `GET /api/v1/explore/buckets` (S3) | `aggregate.BuildBreakdown` |
| W3 | Dimension-row filtered detail (repo detail) | canonical: `breakdown --repo X ...`; `session-cache query --repo X --json` is a raw turn listing, not the parity pair | `GET /api/v1/explore/detail` (S3; supersedes `/api/v1/sessions/repo`) | `aggregate.BuildBreakdown` with `Filter.Repo` |
| W4 | Insights panel (drivers, cache efficiency, mix shift, anomalies, expensive sessions) | `insights [--group-by repo\|model]` | `GET /api/v1/explore/insights` (S3) | `aggregate.BuildInsights` |
| W5a | Quota tab | `quota status` (unchanged; definitions added) | `GET /api/v1/quota/current` | no equivalent — live prober, not the aggregate core |
| W5b | Edges tab | `quota edges` (unchanged; definitions added) | `GET /api/v1/quota/edges` | no equivalent — edge log, not the aggregate core |
| W5c | Calibration tab | `quota analyze` (unchanged; definitions added) | `GET /api/v1/quota/analysis` | no equivalent — regression engine, not the aggregate core |
| W5d | Sources tab | `sources` (unchanged; definitions added) | `GET /api/v1/quota/sources` | no equivalent — coverage inventory, not the aggregate core |
| W5e | Doctor section | `doctor` (unchanged; definitions added) | `GET /api/v1/system/doctor` | no equivalent — diagnostics, not the aggregate core |
| W5f | Cache-lifetime view | `quota cache-lifetime` (unchanged; definitions added) | `GET /api/v1/quota/cache-lifetimes` | no equivalent — lifetime analysis, not the aggregate core |

Existing one-level drilldowns (repo box, increment modal) fold into the W1→W2→W3 chain; the modal's day→project hop becomes a real route instead of a dead end. Canvas charts stay where they are but every charted value also appears as a linked DOM row (keyboard/AT access + linkability). Substring repo matching (`repoMatch` in `cmd/tokenbadger/web.go`) is replaced by exact-key match with an explicit disambiguation state when a filter matches several repos.

Trigger: hash change renders synchronously from the last snapshot/delta; data refresh arrives via WS deltas or REST refetch, never via route change alone.

## 6. Indexer performance (D5)

Worker pool over **files**, deterministic merge (paths sorted; per-worker results merged in order into the existing dedup state), single-unmarshal fusion of `project()` into `consume()`, 256 KB read buffer on the session path (matching `core.go:438`). Discovery stays serial; workflow journal chain verification stays serial within each file. Before/after benchmarks required: a new collector benchmark plus live `collect` elapsed via `Collection.ElapsedMS`, warm and cold where feasible.

Concurrency and ordering: two files never share mutable state (per-worker scratch, ordered merge); cache temp+rename stays per-path exclusive; fingerprint comparison logic untouched. Done looks like: identical aggregates on fixed input at 1 worker vs N (the determinism test), plus measured wall-clock improvement reported warm and cold.

## 7. WebSocket subscriptions (D6)

Client `subscribe` envelope declares per-client filters (plans, repos, sections) after connect; server computes the global delta once per tick, then projects it per client (edges filtered, sessions narrowed to subscribed repos, `ByRole`/quota sections omitted unless subscribed). Section-scoped snapshots (`request_snapshot{section,...}`) replace full resends; per-client `seq` replaces the shared global for loss detection; bounded per-client send queue (write deadline, coalesce quota/session totals, drop-coalescible-first, cursor resync on overflow).

Failure paths: slow client → coalesced deltas with `coalesced:true`, never stalled hub; cursor gap beyond buffer → section resync, never silent loss; log rotation/truncation → cursor reset by identity (not size alone), never silent miss. Heartbeat and cadence stay as today unless measurement justifies change; any change names its numbers.

## 8. CLI parity — every view has a command

New `breakdown` and `insights` subcommands with `--group-by`, `--granularity`, `--since/--as-of`, `--repo/--model/--provider` filters, `--format json|text`. `session-cache query` gains `--json`. Every subcommand answers `--help` and prints real usage text on flag errors (replacing bare `invalid flags`). `session-cache stats` is either implemented or removed from usage text — advertised-but-absent is not a state that survives this overhaul. (S2 resolution, 2026-10-14: removed from usage text; `stats` was never implemented and `session-cache help` now lists only `scan`/`query`.) Table in [§5](#5-explore-drilldown-and-hash-routing-d2-d4-d9) is the parity contract: a web view with no CLI row is a scope addition requiring a design amendment.

## 9. Insights with caveats (D7)

Shared-core insights, shown in W4 and `insights`: top cost/token drivers by repo and model; cache efficiency (hit rate, cache-write waste); model/provider mix shift over time; anomaly days vs trailing median; expensive sessions. Each insight states: cohort definition, coverage (`matched`/`limited`, SDK vs transcript views marked nonadditive), era split applied (Era 2 filter default for OpenRouter stability claims), and why an empty/unknown state occurred with the capture step that would fill it. No insight mixes Era 1 switching rates or cold-miss behavior into current-stability claims.

## 10. Explainability (D9)

Inline definitions at point of use (term + one-line meaning, defined where used — not a separate glossary page to lose). Coverage and warnings surface in the UI chrome (a persistent coverage indicator, not a tab to discover). Empty states explain why (no evidence / filter excludes all / section unsubscribed / recording not enabled) and name the command or setting that changes it.

## 11. Open questions

1. 💬 **OQ-1: Where should the shared aggregation core live — new internal package or `internal/report` extension?**

   D3 settles that one core exists and both surfaces call it; the directory it lives in is still open.

   - **A — Extend `internal/report`.** Breakdown/insight types sit beside `Summary`/`SDKRequestSummary`; smallest import churn.
   - **B — New package (e.g. `internal/aggregate`).** `internal/report` keeps collect/compare schema duties; the core gets its own API boundary and parity-test home.
   - **C — Either, implementer's choice.** The design constrains the API shape and parity test, not the path.

   <!-- vantage: question id=OQ-1 leaning="New package — the core's API boundary and parity test deserve a home distinct from collect/compare schema duties." -->

   _Leaning:_ New package — the core's API boundary and parity test deserve a home distinct from collect/compare schema duties.

   **Answer (2026-10-14):** **B — new package `internal/aggregate`.** `BuildBreakdown`/`BuildInsights` live beside the parity tests in `internal/aggregate`; `internal/report` keeps collect/compare schema duties.

2. 💬 **OQ-2: What bounds the WS per-client resync buffer (edge-count cap vs byte cap vs time window)?**

   D6 settles bounded queue + cursor resync; the bound's unit and default are open. Candidates: cap `new_edges` per message with `truncated:true` + `resume_edge_id` (count-based, simplest); byte cap (protects slow links against fat deltas); time window (matches quota pacing). Default magnitude unknown until the first steady-state measurement.

   - **A — Count-based (N edges per message, cursor resume).**
   - **B — Byte-based (per-message byte cap, section resync on overflow).**
   - **C — Measure first, rule after S4 benchmarks.**

   <!-- vantage: question id=OQ-2 leaning="Count-based with cursor resume — simplest to reason about, and the truncation signal is already in the proposal." -->

   _Leaning:_ Count-based with cursor resume — simplest to reason about.

   **Answer (2026-10-14):** **A — count-based.** `maxEdgesPerMessage = 100` caps `new_edges` per message with `truncated:true` + `resume_edge_id` (`cmd/tokenbadger/websocket.go:315-320,496-500`); the client resumes via `request_snapshot` (`cmd/tokenbadger/websocket.go:1319,1353`).

3. 💬 **OQ-3: What is the indexer benchmark corpus and where do its numbers live?**

   D5 requires before/after benchmarks (collector benchmark + live `Collection.ElapsedMS`, warm and cold). Open: which corpus (fixed fixture vs live stores), which worker counts are reported, and whether numbers land in a QA doc, the plan's gate output only, or both.

   - **A — Fixed fixture benchmark in-tree + live elapsed in the S1 report.**
   - **B — Live-store numbers only (music + all-stores, warm + cold).**
   - **C — Both: fixture benchmark committed, live numbers in QA doc.**

   <!-- vantage: question id=OQ-3 leaning="Both — the committed fixture benchmark guards regressions in CI while live warm/cold numbers prove the wall-clock claim." -->

   _Leaning:_ Both — fixture benchmark for CI, live numbers for the wall-clock claim.

   **Answer (2026-10-14):** **C — both.** Committed fixture benchmark `BenchmarkCollectorScan` over `internal/local/testdata/scanbench` (`internal/local/s1_perf_test.go:185`) guards regressions in CI; live wall-clock comes from `Collection.ElapsedMS` (`cmd/tokenbadger/collect.go:91`). Measured 2026-10-14: fixture `173783052 ns/op, 36159280 B/op, 447766 allocs/op` (12-core i7-8700K); live full-home scan ~110-150 s cold, ~0.3 s warm from the Explore snapshot.

## 12. Decision ledger

Coordinator rulings, settled 2026-10-14. Recorded here; the plan quotes them as **do not re-open**.

| ID | Ruling | Date |
| :--- | :--- | :--- |
| D1 | Keep vanilla-JS embedded SPA (no framework/bundler) | 2026-10-14 |
| D2 | Hash-based URL routing encoding view+filters (deep-linkable, back-button works, drilldown state in URL) | 2026-10-14 |
| D3 | ONE shared aggregation core (new internal package or `internal/report` extension) computing breakdowns/insights; BOTH web handlers and new CLI commands call it — parity by construction, plus a parity test | 2026-10-14 |
| D4 | Unified Explore drilldown: period (month/day/hour) → bucket breakdown by dimension → filtered detail; breadcrumbs everywhere; every refinable number/row is a link | 2026-10-14 |
| D5 | Indexer: file-level worker pool with deterministic merge (sorted paths, ordered merge into dedup state), single-unmarshal fusion of `project()` into `consume()`, 256 KB read buffer; NEVER parallelize within a workflow hash chain; privacy allowlist invariant preserved; before/after benchmarks required | 2026-10-14 |
| D6 | WebSocket: client `subscribe` envelope with per-client filters, server-side per-client projection, section-scoped snapshots, bounded per-client send queue with write deadline + coalescing, per-client seq; drop redundant whole-map fields unless subscribed; stdlib-only | 2026-10-14 |
| D7 | Insights (shared core, web+CLI): top drivers, cache efficiency, mix shift, anomaly days, expensive sessions — each with honest caveats (coverage, nonadditive SDK views, era splits; do NOT mix OpenRouter eras) | 2026-10-14 |
| D8 | CLI parity: new `breakdown` and `insights` subcommands (filters + `--format json\|text`), `--json` for session-cache query, real usage text on flag errors / `--help` for every subcommand | 2026-10-14 |
| D9 | Explainability: inline definitions where used, coverage/warning surfacing in UI, empty states that explain why | 2026-10-14 |

## 13. Evidence and references index

- **Scout reports (2026-10-14):** web inventory (Lane A), indexer pipeline/bottlenecks (Lane B), WS protocol map (Lane C), CLI/test parity gaps (Lane D) — subagent artifacts, task-{1,2,3,4}.md.
- **Web server:** `cmd/tokenbadger/web.go` (`NewWebHandler`, which registers the full route map; embedded static serving via `http.FileServer(http.FS(web.FS()))`).
- **Frontend:** `cmd/tokenbadger/web/static/app.js` (tab nav and hash read-once via `routeAction`; WS client in `connectWebSocket`; repo drilldown in `openRepoDrilldown`; temporal breakdown and increment modal in `fetchTemporalBreakdown`/`openIncrementDrilldown`).
- **WebSocket:** `cmd/tokenbadger/websocket.go` (message envelopes `RollupDeltaMessage`/`DeltaBundle`/`EdgesDelta`/`SessionsDelta`/`FullSnapshot`; `DeltaHub` and its poll loop in `Run`/`broadcastTick`; `ServeWS` + `BroadcastExploreUpdated`).
- **Indexer:** `internal/local/local.go` (`Scan`; `readLines` line reader with the 256 KB buffer); `internal/local/cache.go` (`cachedLines`, `Collection`); `internal/local/workflows.go` (`readWorkflow` journal replay); `internal/local/core.go` (`readCoreStream`, the 256 KB buffer precedent).
- **CLI/report:** `cmd/tokenbadger/main.go` (`run` dispatcher), `collect.go` (`Collection.ElapsedMS`), `quota.go` (`session-cache` usage text now lists only `scan`/`query`; `stats` was advertised but never implemented and was removed — see [§8](#8-cli-parity--every-view-has-a-command) CLI-7); `internal/report/report.go` (`Summary`/`Field` dims, `Summarize`, `SummarizeSDK`).
- **Invariants:** `docs/reference/provider-routing-eras.md` (Era 1 vs Era 2, quota eras).

## 14. As shipped (2026-10-14)

Deltas from the proposal, all within the D1–D9 rulings:

- **Snapshot cache 120 s + as-of badge.** Explore API serves one shared `local.Result` per 120 s TTL (`exploreSnapshotTTL`, `cmd/tokenbadger/explore.go`); snapshot age travels in the `X-Snapshot-At` response header (never in the parity-compared body) and the UI renders it as a "data as of …" badge. Cold full-home scan ~110–150 s; warm drilldown ~0.1–0.9 s.
- **Role and model-type filters.** `aggregate.Filter` carries exact-match `Role` (`transcript` units bucket as `unassigned`) and `ModelType` (shared `quota.ClassifyModelType`: `gpt-6`, `deepseek`, `muse`, `claude`, `gemini`, `qwen`, `other`); both are CLI flags and API params, and `model-type` is a group-by dimension.
- **Exact-repo param.** `GET /api/v1/sessions/repo` keeps substring matching by default but accepts `exact=1` to disable the fallback, with an explicit disambiguation state on multi-match.
- **Handshake grace 250 ms.** The WS server waits up to `subscribeGracePeriod` (250 ms) for a `subscribe` before sending the initial snapshot; a late subscribe re-sends the projected snapshot (`cmd/tokenbadger/websocket.go:324-328,1437-1440`).
- **Parity proof.** CLI `breakdown` vs API `explore/breakdown` on identical scope+filter (September 2026, month/repo): 56008 additive units, identical per-bucket units and token totals. Live-month scopes drift by ~0.01% between snapshot instants from concurrent agent writes; the windowed `duplicates` caveat counts within-window on CLI vs full-snapshot on the server by design.
