---
title: "Converged Web UI & HTTP Server: One Server, One React Shell, One Canonical Today View"
status: accepted
stage: CURRENT
verified: 2026-12-08
verified_commit: b3f7405
covers:
  - cmd/tokenbadger/web.go
  - internal/server/server.go
  - internal/server/v1.go
  - internal/server/today.go
  - internal/server/ledger.go
  - internal/serve/envelope.go
  - internal/uistate/scope.go
  - internal/uistate/uistate_vectors.json
  - web/assets.go
  - frontend/src/App.tsx
  - frontend/src/TodayView.tsx
  - frontend/src/QuotaView.tsx
  - frontend/src/ProjectsView.tsx
  - frontend/src/ModelsView.tsx
  - frontend/src/CacheView.tsx
  - frontend/src/CoordinationView.tsx
  - frontend/src/SessionDetailView.tsx
  - frontend/src/urlState.ts
  - frontend/src/scrollRestore.ts
  - frontend/src/apiV1.ts
  - frontend/src/useEvents.ts
  - frontend/src/design-system/index.ts
  - frontend/src/design-system/constants.ts
  - frontend/src/design-system/tokens.css
tags: [reference, web-ui, frontend, server, convergence]
summary: "As-built reference for TokenBadger's converged web dashboard: one hardened read-only HTTP/SSE server (internal/server, default 127.0.0.1:8310), one /api/v1/ serve.Envelope contract with capability-driven live/offline modes, and one design-system React 19 / TypeScript / Tailwind v4 shell (frontend/ -> web/dist/)."
vantage:
  status-chip: true
---

# Converged Web UI & HTTP Server: One Server, One React Shell, One Canonical Today View

**Status:** Verified 2026-12-08 against `b3f7405`. All P2 #6 convergence work is live on `main`: multi-profile/harness `internal/uistate` and `serve.Envelope` (`26cf9dd`), converged `internal/server` `/api/v1/*` routes and typed SSE `/api/v1/events` (`b0d1efd`), `frontend/` design system, URL state, Today + six converged surfaces + Session detail (`2305275`–`9639488`), and retirement of the legacy static UI (`cmd/tokenbadger/web/static/`) and WebSocket hub (`cmd/tokenbadger/websocket.go`) (`60954ea`). All six convergence decisions ([OQ-UI1](#settled-decisions)–[OQ-UI6](#settled-decisions)) are recorded in [Settled Decisions](#settled-decisions).

TokenBadger serves one read-only HTTP/SSE dashboard (`tokenbadger web`, default `127.0.0.1:8310` via `convergedDefaultWebPort` in [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go)) backed by [`internal/server/`](../../internal/server/) and one embedded React 19 / TypeScript 6 / Vite 8 / Tailwind CSS v4 frontend ([`frontend/`](../../frontend/) → `web/dist/` via [`web/assets.go`](../../web/assets.go)). Every surface shares one URL-persisted multi-profile scope (`internal/uistate`), one serving envelope (`internal/serve.Envelope` — the mandatory JSON wrapper carrying `as_of`, coverage, grain, `n`, and partial/stale provenance metadata), and one capability handshake (`GET /api/v1/capabilities`) governing live vs. offline snapshot behavior.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| CLI entrypoint & offline/live wiring | [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go) | `convergedDefaultWebPort` (`8310`), `resolveWebBindDefaults`, `openOfflineOrLiveLedger`, `--offline`, `--snapshot`, `--ledger` |
| Hardened HTTP/SSE server & hub | [`internal/server/server.go`](../../internal/server/server.go) | `Handler`, `NewHub`, `(*Hub).Publish`, `(*Hub).PublishEvent`, `EventActivitySnapshot`, `EventLedgerGeneration`, `EventQuotaUpdated`, `EventExploreUpdated`, `LocalAuthorities`, `safeError` |
| `/api/v1/*` router & capabilities | [`internal/server/v1.go`](../../internal/server/v1.go), [`internal/server/ledger.go`](../../internal/server/ledger.go) | `v1Capabilities`, `v1Health`, `v1ActivitySnapshot`, `v1Quota`, `v1Analytics`, `isAnalyticsV1Route`, `ledgerTimeout` |
| Unified Today projection | [`internal/server/today.go`](../../internal/server/today.go) | `v1Today`, `QueryTodaySeries`, `BuildTodayPayload`, `extractTodayQuota` |
| Mandatory serving envelope & URL scope | [`internal/serve/envelope.go`](../../internal/serve/envelope.go), [`internal/uistate/scope.go`](../../internal/uistate/scope.go) | `Envelope`, `Scope`, `ParseQuery`, `EncodeQuery`, `ParseHash`, `EncodeHash`, `uistate_vectors.json` |
| Embedded SPA & React shell | [`web/assets.go`](../../web/assets.go), [`frontend/src/App.tsx`](../../frontend/src/App.tsx), [`frontend/src/urlState.ts`](../../frontend/src/urlState.ts), [`frontend/src/scrollRestore.ts`](../../frontend/src/scrollRestore.ts), [`frontend/src/useEvents.ts`](../../frontend/src/useEvents.ts) | Hash router, `scrollRestore`, `useEvents` SSE `EventSource` client, `apiV1` |
| Shared design system (`PD`) | [`frontend/src/design-system/`](../../frontend/src/design-system/) | `tokens.css`, `constants.ts` (`PD`), `KpiStrip`, `NumberExplain`, `ProvenanceLine`, `FreshnessStrip`, `ShareBar`, `Sparkline`, `DataTable`, `SurfaceState`, `EChart` |
| Converged surfaces & drill target | [`frontend/src/`](../../frontend/src/) | `TodayView`, `App` (Activity), `QuotaView`, `ProjectsView`, `ModelsView`, `CacheView`, `CoordinationView`, `SessionDetailView` |

**Reads with:** [`tokenbadger-architecture.md`](tokenbadger-architecture.md) (single derivation layer and mandatory `serve.Envelope`), [`web-experienced-user.md`](web-experienced-user.md) (experienced-user stories `S1`–`S14`, principles `PA`–`PF`, and derivation catalog), [`web-url-state.md`](web-url-state.md) (global URL scope grammar and shared test vectors), [`activity-architecture.md`](../design/activity-architecture.md) (read-only live observation, SSE, and security boundaries), [`sqlite-usage-ledger.md`](sqlite-usage-ledger.md) (persistent SQLite ledger and coordinator rollups), [`price-model.md`](price-model.md) (blended vs. shadow pricing), [`performance-analytics.md`](performance-analytics.md) (timing grains), and [`roadmap.md`](../../roadmap.md) (P2 #6 complete).

---

## 1. Standing Invariants

Every surface and HTTP route obeys the inherited invariants from [`web-experienced-user.md`](web-experienced-user.md), [`activity-architecture.md`](../design/activity-architecture.md), and [`tokenbadger-architecture.md`](tokenbadger-architecture.md):

1. **Scannable hierarchy before chrome.** **Today** matches the density of `tokenbadger spend today` (single-line KPI strip, ranked project and model tables with inline share bars and hourly sparklines, observed quota bars, ranked events feed, and peak concurrency).
2. **Design system first (principle `PD` in [`web-experienced-user.md`](web-experienced-user.md)).** Visual tokens, `tabular-nums` formatting, global `PD` constants in [`frontend/src/design-system/constants.ts`](../../frontend/src/design-system/constants.ts) (`SINCE_LAST_SEEN_FLOOR_HOURS = 8`, `SMALL_SESSION_OUTPUT_FLOOR = 1000`, `SHARE_BAR_TOP_N = 8`, `TODAY_TABLE_TOP_N = 12`, `UNKNOWN_LABEL = "unknown"`), provenance strips, and hover/click number explanations (principle `PE` in [`web-experienced-user.md`](web-experienced-user.md)) live once in [`frontend/src/design-system/`](../../frontend/src/design-system/).
3. **Read-only and content-free (decision `D2` in [`activity-architecture.md`](../design/activity-architecture.md) and principle `PC` in [`web-experienced-user.md`](web-experienced-user.md)).** The HTTP server accepts `GET` requests only (`405 method-not-allowed` in `(*handler).ServeHTTP`, [`internal/server/server.go`](../../internal/server/server.go)), never mutates durable state or triggers ledger ingestion/probing, and never transmits or renders prompt text, assistant responses, tool payloads, credentials, or raw home paths.
4. **One canonical number, honest provenance (story `S10` — single canonical number per metric — in [`web-experienced-user.md`](web-experienced-user.md) and `serve.Envelope` in [`internal/serve/envelope.go`](../../internal/serve/envelope.go)).** Every `/api/v1/` JSON response is wrapped in `serve.Envelope` (the shared response envelope carrying `as_of`, coverage, grain, `n`, and partial/stale disclosure; [`tokenbadger-architecture.md`](tokenbadger-architecture.md)). **Blended dollars** (combined actual metered spend plus **shadow** list-price-equivalent cost for subscription usage, defined in [`price-model.md`](price-model.md)) are labeled as blended and drill into actual vs. shadow components; unknown values stay `null` / `"unknown"`, never `$0` or `0%`; **timing grains** (the non-interchangeable client/server speed measurement boundaries `sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`, and `ebpf_wire`, defined in [`performance-analytics.md`](performance-analytics.md)) are never pooled.
5. **URL-persisted scope and CLI/JSON parity.** Profile, range, and entity filters serialize into the URL hash on every surface; opening two browser tabs provides side-by-side comparison (story `S9` — browser-tab comparison instead of a dedicated A/B view — in [`web-experienced-user.md`](web-experienced-user.md)). Every surface exposes a copyable `tokenbadger ... --json` command reproducing the exact on-screen numbers.
6. **Explicit degradation, no silent fallbacks.** Live vs. offline behavior is driven strictly by `GET /api/v1/capabilities` (`(*handler).v1Capabilities` in [`internal/server/v1.go`](../../internal/server/v1.go)). Missing ledgers, stale sources, or offline snapshots render explicit disclosures rather than quiet zeros or infinite spinners.
7. **Forbidden UI behaviors.** Per [`web-experienced-user.md`](web-experienced-user.md), the dashboard never displays speculative quota burn-rate/exhaustion projections (owner decision `ee69a9cb`), measurement-debugging internals such as prober/edge/calibration tabs (principle `PF` — kept in CLI/doctor only), 0–100 health grades, high-volume-only ("whale"-specific) vocabulary (story `S6` — jargon-free copy for general experienced users), built-in user-specific eras, or a dedicated A/B period-comparison view (story `S9`). Non-loopback binds are rejected unless `--allow-non-loopback` is passed (`parseWebOptions` in [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go)).

---

## 2. Converged Information Architecture

The left navigation rail in [`frontend/src/App.tsx`](../../frontend/src/App.tsx) exposes a fixed set of seven top-level surfaces grouped into **Overview & Live** and **Analytics**, plus one shared **Session detail** drill target (not a tab). Absence of any widget configurator, column picker, or custom workspace builder ([OQ-UI1](#settled-decisions)) was verified across `frontend/src/` with `rg -n "configurator|columnPicker|workspaceBuilder" frontend/src/` (0 matches at `b3f7405`).

| Group | Surface | Route | Primary view & answer shape |
| :--- | :--- | :--- | :--- |
| **Overview & Live** | **Today** *(default)* | `#/today` | Single-line KPI strip + inline observed quota strip + side-by-side **By project** (ranked by `max(billed share, plan share)`) and **Billed & plan by model** tables with inline share bars and hourly SVG sparklines + ranked Brief events feed + clickable peak concurrency ([`TodayView.tsx`](../../frontend/src/TodayView.tsx)) |
| **Overview & Live** | **Activity** | `#/activity` | Live read-only workspace/session/task tree over SSE with attention filters (`all`, `user`, `supervisor`, `error`) and terminal history toggle ([`App.tsx`](../../frontend/src/App.tsx)) |
| **Overview & Live** | **Quota** | `#/quota` | Read-only observed provider allowance windows: 5h/weekly utilization bars, reset countdowns, extra-usage thresholds, account freshness, and recent observed edge timestamps ([`QuotaView.tsx`](../../frontend/src/QuotaView.tsx)) |
| **Analytics** | **Projects** | `#/projects` | Canonical ranked project table + top-8 share bar; row click sets global `project` filter ([`ProjectsView.tsx`](../../frontend/src/ProjectsView.tsx)) |
| **Analytics** | **Models** | `#/models` | Stacked model-mix share trend (Abs/% ECharts), per-model ledger (token/cost/session shares, effective $/Mtok, per-grain tok/s p50/p90, cost-per-output sparkline, counterfactual reprice), waste ranking, and provider choice + endpoint health ([`ModelsView.tsx`](../../frontend/src/ModelsView.tsx)) |
| **Analytics** | **Cache** | `#/cache` | Single-denominator hit-rate trend with append-only tag bands (ECharts), total-vs-uncached stacked split, shadow $ savings, and separated provider flapping vs. compaction prefix-break events ([`CacheView.tsx`](../../frontend/src/CacheView.tsx)) |
| **Analytics** | **Coordination** | `#/coordination` | Unified coordinator-vs-worker rollups and expandable per-run lane trees merging SQLite ledger coordinator sessions with workflow/SDK ancestry; explicit unlinked worker call disclosure ([`CoordinationView.tsx`](../../frontend/src/CoordinationView.tsx)) |
| *(Drill target)* | **Session detail** | `#/sessions/:key` | Shared vitals-only drill view reachable from any outlier across surfaces; browser Back restores exact prior scope and scroll offset ([`SessionDetailView.tsx`](../../frontend/src/SessionDetailView.tsx)) |

### Quota Reconciliation (`ee69a9cb` and `PF`)

Per [OQ-UI4](#settled-decisions), the dashboard displays **read-only, provider-reported allowance observations** (5h/weekly utilization %, reset timers, extra-usage thresholds, account freshness, and recent observed edge timestamps) inline on **Today** (`TodayView.tsx`) and in detail on **Quota** (`QuotaView.tsx`). Speculative burn-rate/exhaustion projections (rejected by owner decision `ee69a9cb` in [`web-experienced-user.md`](web-experienced-user.md)) and measurement-debugging internals (quota prober controls, calibration regressions, edge-attribution debugging, source doctor per principle `PF` in [`web-experienced-user.md`](web-experienced-user.md)) remain strictly in CLI/doctor commands (`tokenbadger doctor`, `tokenbadger quota`).

---

## 3. Global Chrome, URL State, and Multi-Profile Scope

A persistent top bar owns all shared scope state and serializes it into the URL hash ([`frontend/src/urlState.ts`](../../frontend/src/urlState.ts), verified against [`internal/uistate/uistate_vectors.json`](../../internal/uistate/uistate_vectors.json)):

| Control | URL key(s) | Behavior |
| :--- | :--- | :--- |
| **Profile selector** | `profile` | Selects a named profile (e.g., `personal`, `work`) or `all` for read-only cross-profile comparison; hides switching chrome when only the default implicit profile exists. Under `profile=all`, panels attribute per-profile rows and disclose coverage differences (e.g., metadata-only work profile per [`OQ-PM2`](price-model.md#settled-rulings-and-provenance)). |
| **Range control** | `range`, `from`, `to` | Presets: `Since last seen` (8h floor per `PD.SINCE_LAST_SEEN_FLOOR_HOURS`), `Today`, `8h`, `24h`, `7d`, `30d`, `Custom` (explicit ISO datetime inputs). |
| **Scope filters** | `project`, `model`, `provider`, `tag`, `harness` | Multi-value filter chips; clicking entities on Today, Projects, or Models updates the shared URL scope. |
| **Freshness strip** | *(read-only)* | Always visible, never collapsible ([`FreshnessStrip.tsx`](../../frontend/src/design-system/FreshnessStrip.tsx)): `as of HH:MM · coverage X% · live|offline · partial · reconnecting` (applicable tokens only). Stale sources name their last timestamp explicitly. |
| **CLI/JSON link** | *(read-only)* | Copyable button emitting the exact `tokenbadger <subcommand> --profile <p> ... --json` command for the active surface and scope. |

Browser Back/Forward restores both URL scope and scroll position ([`frontend/src/scrollRestore.ts`](../../frontend/src/scrollRestore.ts)). Legacy hash routes (`#/brief`, `#/explore`, `#/breakdown`, `#/performance`, `#/calibration`, `#/edges`, `#/sources`) redirect cleanly to their converged targets (or render a CLI pointer for doctor-only views) during the two-release deprecation window.

---

## 4. Unified HTTP Server, API Contract, and Live/Offline Modes

```mermaid
flowchart LR
  subgraph Writers ["Writers (never the HTTP server)"]
    Daemon["tokenbadger daemon\n(ledger sync + activity + quota)"]
    CLI["tokenbadger tags / CLI"]
  end

  subgraph State ["Durable State (per profile)"]
    Ledger["ledger.sqlite\n(WAL, read-only queries)"]
    Snaps["Activity snapshots\n+ quota logs"]
    Tags["tag_annotations.jsonl\n+ offline snapshots"]
  end

  subgraph Server ["Unified HTTP Server (internal/server, 127.0.0.1:8310)"]
    Guard["Security Middleware\nGET-only · Host/Origin · CSP"]
    Caps["GET /api/v1/capabilities"]
    API["GET /api/v1/*\n(serve.Envelope)"]
    SSE["GET /api/v1/events\n(typed SSE)"]
    SPA["Embedded React SPA\n(web/dist)"]
  end

  Daemon --> Ledger
  Daemon --> Snaps
  CLI --> Tags

  Ledger --> API
  Snaps --> API
  Snaps --> SSE
  Tags --> API
  API --> Guard
  Caps --> Guard
  SSE --> Guard
  SPA --> Guard
  Guard --> Browser["Browser (frontend/)"]
```

### 4.1 Entrypoint and HTTP Hardening

- **Single server (`internal/server`):** `tokenbadger web` is the primary dashboard command (`convergedDefaultWebPort = 8310` and `resolveWebBindDefaults` in [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go), honoring explicit `web.port` / `web.host` config or `--listen` / `--port` / `--host`). `tokenbadger activity serve` remains as a deprecated alias forwarding to the same server for two releases ([OQ-UI5](#settled-decisions)).
- **Security middleware:** Literal IP bind validation and `--allow-non-loopback` opt-in are enforced in `parseWebOptions` ([`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go)). Every HTTP request passes through `(*handler).ServeHTTP` in [`internal/server/server.go`](../../internal/server/server.go), which sets `Cache-Control: no-store` and `Content-Security-Policy: default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'`, validates `Host` (`403 host-denied`) and `Origin` (`403 origin-denied`) against `LocalAuthorities`, rejects non-`GET` methods (`405 method-not-allowed`), emits sanitized `{ "error": "<code>" }` responses via `safeError`, and rejects `..` or dotfile path segments in `(*handler).spa`.

### 4.2 `/api/v1/*` Routes and Typed SSE Transport

Every `/api/v1/*` JSON endpoint returns `serve.Envelope` ([`internal/serve/envelope.go`](../../internal/serve/envelope.go), [OQ-UI6](#settled-decisions)):

- `GET /api/v1/capabilities` (`(*handler).v1Capabilities` in [`internal/server/v1.go`](../../internal/server/v1.go)) — lightweight descriptor returning server mode (`live` | `offline`), available profiles, enabled planes (`activity`, `ledger`, `quota`, `analytics`), build metadata, and freshness summary.
- `GET /api/v1/today` (`(*handler).v1Today`, `QueryTodaySeries`, and `BuildTodayPayload` in [`internal/server/today.go`](../../internal/server/today.go)) — unified Today projection pinning the workspace and model series queries to the same **ledger generation** (the monotonic SQLite `ledger.sqlite` ingest counter defined in [`sqlite-usage-ledger.md`](sqlite-usage-ledger.md)); if sequential reads observe **generation skew** (mismatched `Generation` values between the two series), `QueryTodaySeries` retries up to 3 times (`attempt < 3`) before returning the pair plus Brief events and observed quota strip.
- `GET /api/v1/activity/snapshot` (`(*handler).v1ActivitySnapshot` in [`internal/server/v1.go`](../../internal/server/v1.go)) — current live activity snapshot.
- `GET /api/v1/events` (`(*handler).eventsStream` and `(*Hub).PublishEvent` in [`internal/server/server.go`](../../internal/server/server.go)) — single typed Server-Sent Events stream emitting `activity_snapshot`, `ledger_generation`, `quota_updated`, and `explore_updated` frames (replacing the retired WebSocket hub).
- `GET /api/v1/quota` and `GET /api/v1/quota/history` (`(*handler).v1Quota` in [`internal/server/v1.go`](../../internal/server/v1.go)) — observed provider allowance state and recent edge history.
- `GET /api/v1/projects/summary`, `GET /api/v1/models`, `GET /api/v1/cache`, `GET /api/v1/coordination/{rollups,runs,runs/{runKey}/lanes}`, `GET /api/v1/sessions`, `GET /api/v1/sessions/{sessionKey}`, `GET /api/v1/costs/price`, `GET /api/v1/tags`, `GET /api/v1/health` (`(*handler).v1` and `(*handler).v1Analytics` in [`internal/server/v1.go`](../../internal/server/v1.go)) — canonical analytics and drill endpoints accepting `?profile=<name|all>` plus `internal/uistate` query params.
- Retained CLI/agent endpoints (`/api/v1/explore/*`, `/api/v1/performance/*`, `/api/v1/system/doctor`, `/api/v1/quota/{current,edges,correlate,analysis,cache-lifetimes,sources}`) remain mounted under the same security middleware in [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go).
- Legacy `/api/*` and `/api/ledger/*` routes remain read-only aliases for two releases.

### 4.3 Live vs. Offline Snapshot Modes

Per [OQ-UI3](#settled-decisions), the frontend reads `GET /api/v1/capabilities` on boot and adapts deterministically:

| Capability / behavior | Live mode (`tokenbadger web`) | Offline mode (`--offline`, `--snapshot <path>`, `--ledger <path>`) |
| :--- | :--- | :--- |
| **SSE `/api/v1/events`** | Connected (`useEvents` in [`frontend/src/useEvents.ts`](../../frontend/src/useEvents.ts)); on reconnect after disconnect, repairs state with fresh `GET /api/v1/activity/snapshot` and `GET /api/v1/capabilities` | Not opened (`activity` plane marked unavailable) |
| **Activity surface** | Live workspace/session tree with staleness tracking (`StaleAfter` in [`internal/collector/collector.go`](../../internal/collector/collector.go)) | Explicit banner: `"Offline snapshot — live activity requires the daemon."` |
| **Quota surface & strip** | Live retained quota from daemon + provider freshness badges | Frozen snapshot quota with `as of <timestamp>` badge, or explicit empty notice |
| **Today & Analytics** | Read-only `ledger.sqlite` + warm snapshot cache; revalidates on `ledger_generation` SSE events (`fallbackPollMs = 15000` in [`frontend/src/useEvents.ts`](../../frontend/src/useEvents.ts) when SSE is unavailable) | Read-only snapshot/ledger queries; zero timers, zero polling, `offline` pill pinned in freshness strip |
| **Probing & auto-sync** | Managed by daemon (respects `--quota-disabled`, `--no-autosync`) | Disabled unconditionally |

---

## 5. Frontend Stack and Design System

Per [OQ-UI2](#settled-decisions), [`frontend/`](../../frontend/) is the sole web frontend (React 19, TypeScript 6, Vite 8, Tailwind CSS v4, Vitest + Testing Library), built into `web/dist/` (`npm --prefix frontend run build` / `just build`) and embedded via [`web/assets.go`](../../web/assets.go).

- **Design system ([`frontend/src/design-system/`](../../frontend/src/design-system/)):** Semantic light/dark tokens (`tokens.css`), shared `PD` constants (`constants.ts`), and single-implementation primitives: `KpiStrip`, `NumberExplain` (`PE`), `ProvenanceLine`, `FreshnessStrip`, `ShareBar`, `Sparkline`, `DataTable`, `SurfaceState`, and tree-shaken Apache ECharts (`EChart.tsx`, used for interactive multi-series charts on **Models** and **Cache**; sparklines and share bars use lightweight inline SVG).
- **Retired assets:** `cmd/tokenbadger/web/static/`, `cmd/tokenbadger/web/embed.go`, and `cmd/tokenbadger/websocket.go` were removed in `60954ea` (verified absent at `b3f7405` via `git ls-files cmd/tokenbadger/web/static cmd/tokenbadger/web/embed.go cmd/tokenbadger/websocket.go`, which returns empty output).

---

## 6. Operational Semantics, Failure Paths, and Defaults

- **Degenerate inputs:** Empty windows render `"No activity in window."` with provenance intact (never zeroed KPIs or `0%` hit rates); unpriced models render `PD.UNKNOWN_LABEL` (`"unknown"`) and mark totals `partial`; missing `ledger.sqlite` returns `503 ledger-unavailable` (`Config.Ledger` comment in [`internal/server/server.go`](../../internal/server/server.go)) without triggering ingestion; missing `tag_annotations.jsonl` is treated as zero tags; Today tables fold beyond `PD.TODAY_TABLE_TOP_N` (`12`) into `<N> more` + `TOTAL` and share bars fold beyond `PD.SHARE_BAR_TOP_N` (`8`) into `Other` (`foldShareSegments` in [`frontend/src/design-system/constants.ts`](../../frontend/src/design-system/constants.ts)).
- **Failure paths:** SSE disconnects exceeding `reconnectGraceMs = 5000` (`5s`, `useEvents` in [`frontend/src/useEvents.ts`](../../frontend/src/useEvents.ts)) display the `reconnecting` pill in `FreshnessStrip` ([`frontend/src/design-system/FreshnessStrip.tsx`](../../frontend/src/design-system/FreshnessStrip.tsx)) and resnapshot on reconnect (`(*handler).eventsStream` in [`internal/server/server.go`](../../internal/server/server.go)); `/api/v1/` analytics queries enforce `(*handler).queryTimeout()` (default `ledgerTimeout = 5 * time.Second` in [`internal/server/ledger.go`](../../internal/server/ledger.go)) and return `504 query-timeout` via `safeError` (`(*handler).v1Analytics` in [`internal/server/v1.go`](../../internal/server/v1.go)) while the UI preserves the last good view marked `stale` with retry; an unbuilt `web/dist` serves a `503` diagnostic message pointing to `http://127.0.0.1:8311` while keeping `/api` endpoints live (`(*handler).spa` in [`internal/server/server.go`](../../internal/server/server.go)).
- **Request ordering & concurrency:** One writer per durable artifact (daemon writes `ledger.sqlite`, activity snapshots, and quota logs; CLI writes `tag_annotations.jsonl`; HTTP server is strictly read-only). Scope/filter changes cancel superseded in-flight fetches via `AbortController`.
- **Defaults:**
  - Default bind port `8310` (`convergedDefaultWebPort` in [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go)); HTTP server timeouts `ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `IdleTimeout: 60s`, and `MaxHeaderBytes: 16 KiB` (`16 << 10`) in `runWeb` ([`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go)).
  - Ledger/analytics query timeout `ledgerTimeout = 5s` ([`internal/server/ledger.go`](../../internal/server/ledger.go), read by `(*handler).queryTimeout` in [`internal/server/v1.go`](../../internal/server/v1.go)).
  - SSE limits: `maxClients = 64` (`(*Hub).subscribeMode`), `10s` per-frame write deadline (`SetWriteDeadline` in `(*handler).eventsStream`), and default `PingInterval = 15s` (`Handler`), all in [`internal/server/server.go`](../../internal/server/server.go).
  - Live activity collector defaults: `--stale-after` `15s` and `--terminal-retention` `5m` (`parseOptions` in [`internal/activitycli/main.go`](../../internal/activitycli/main.go), passed to `collector.New` in [`internal/collector/collector.go`](../../internal/collector/collector.go)).
  - Deprecation window: `2 releases` for `tokenbadger activity serve`, legacy `/api/*` aliases, and legacy `#/*` redirects ([OQ-UI5](#settled-decisions)).

---

## Settled Decisions

All rows below were settled as **designer decisions** (overturnable by the owner) and shipped on `main`.

| ID | Decision | Date | Where built |
| :--- | :--- | :--- | :--- |
| OQ-UI1 | *(Designer, overturnable by owner)* Default landing is a fixed, opinionated **Today** overview combining `tokenbadger spend today` density, observed quota bars, and Brief events — no configurable workspace dashboard. | 2026-12-07 | [`internal/server/today.go`](../../internal/server/today.go), [`frontend/src/TodayView.tsx`](../../frontend/src/TodayView.tsx) |
| OQ-UI2 | *(Designer, overturnable by owner)* Keep React 19 + TypeScript 6 + Vite 8 + Tailwind CSS v4 (`frontend/`) as the single web shell with a shared design-system layer (`PD`), inline SVG sparklines/bars, and tree-shaken ECharts; retire `cmd/tokenbadger/web/static/`. | 2026-12-07 | [`frontend/src/design-system/`](../../frontend/src/design-system/), [`web/assets.go`](../../web/assets.go) |
| OQ-UI3 | *(Designer, overturnable by owner)* Live vs. offline degradation is driven by `GET /api/v1/capabilities`: offline snapshots skip SSE/polling and show explicit offline disclosure on Activity while rendering all historical surfaces read-only with `as-of` freshness. | 2026-12-07 | [`internal/server/v1.go`](../../internal/server/v1.go), [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go), [`frontend/src/useEvents.ts`](../../frontend/src/useEvents.ts) |
| OQ-UI4 | *(Designer, overturnable by owner)* Reconcile owner decision `ee69a9cb` and principle `PF` ([`web-experienced-user.md`](web-experienced-user.md)) with decision `D6` ([`activity-architecture.md`](../design/activity-architecture.md)) and P2 #6: display read-only observed provider quota bars (5h/weekly % and reset times) inline on Today and on the Quota surface, while keeping speculative burn-rate projections and prober/edge/calibration debugging strictly in CLI/doctor. | 2026-12-07 | [`frontend/src/TodayView.tsx`](../../frontend/src/TodayView.tsx), [`frontend/src/QuotaView.tsx`](../../frontend/src/QuotaView.tsx) |
| OQ-UI5 | *(Designer, overturnable by owner)* Converge onto one hardened read-only HTTP server (`internal/server`) exposed as `tokenbadger web` on default `127.0.0.1:8310`, retaining `tokenbadger activity serve` and legacy `/api/*` aliases for 2 releases. | 2026-12-07 | [`internal/server/server.go`](../../internal/server/server.go), [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go) |
| OQ-UI6 | *(Designer, overturnable by owner)* Standardize live updates on SSE (`GET /api/v1/events`) with `serve.Envelope` across `/api/v1/*`, retiring the bespoke WebSocket hub (`cmd/tokenbadger/websocket.go`). | 2026-12-07 | [`internal/server/server.go`](../../internal/server/server.go), [`internal/server/v1.go`](../../internal/server/v1.go), [`frontend/src/useEvents.ts`](../../frontend/src/useEvents.ts) |
