---
title: "One web server, one React shell, one canonical Today view"
date: 2026-12-07
status: implemented
stage: BUILT
next: "Built — all convergence phases shipped (internal/server, frontend/ design system + converged surfaces, legacy static/WebSocket retired)"
depends-on: [../reference/tokenbadger-architecture.md, activity-architecture.md]
tags: [design, web-ui, frontend, server, convergence]
summary: "Target architecture for converging TokenBadger's two HTTP servers (:8080 and :8310) and two web frontends (cmd/tokenbadger/web/static/ and frontend/) into one hardened read-only server and one profile-aware React/TypeScript dashboard."
vantage:
  status-chip: true
---

# One web server, one React shell, one canonical Today view

**Status:** 2026-12-08 (shipped convergence verified on `main` against `34f9275`; implementation plan executed from [`web-ui-redesign-plan.md`](web-ui-redesign-plan.md)). Built: `internal/uistate` + `serve.Envelope` multi-profile/harness scope (`26cf9dd`), converged `internal/server` `/api/v1/*` + typed SSE `/api/v1/events`, `tokenbadger web` + `--offline`/`--snapshot`/`--ledger` (`b0d1efd`), `frontend/` design system + URL state + Today/Activity/Quota/Projects/Models/Cache/Coordination/SessionDetail surfaces (`2305275`–`9639488`), and retirement of `cmd/tokenbadger/web/static/` and `cmd/tokenbadger/websocket.go` (`60954ea`). All six convergence decisions ([OQ-UI1](#decision-ledger)–[OQ-UI6](#decision-ledger)) are built in the [Decision Ledger](#decision-ledger).

> **In short.** TokenBadger currently ships two separate HTTP servers, two separate frontends, and two real-time transports that split the operator's mental model. Converging them onto one hardened read-only server (`internal/server`, default `127.0.0.1:8310`), one SSE-backed `/api/v1/` envelope contract, and one design-system-driven React shell (`frontend/`) anchored by a scannable **Today** landing view eliminates duplicate plumbing while preserving every honesty invariant and offline snapshot workflow.

**Why it matters.** Today, checking live agents, SQLite ledger spend, and Claude quota requires `:8310` (`frontend/`), while checking model efficiency, cache trends, and coordination rollups requires `:8080` (`cmd/tokenbadger/web/static/`), and neither matches the signal-to-noise ratio of `tokenbadger spend today`.

**The shape.** One read-only Go HTTP/SSE server (`internal/server`) serving one embedded React 19 / TypeScript / Tailwind v4 application (`frontend/` → `web/dist/`) across six top-level surfaces plus a shared vitals-only session drill target, governed by a single URL-persisted scope and capability handshake.

**Cost.** Retires `cmd/tokenbadger/web/static/` (~7.6k LOC vanilla JS), `cmd/tokenbadger/web/embed.go`, and the bespoke WebSocket hub (`cmd/tokenbadger/websocket.go`); deprecates `tokenbadger activity serve`, port `:8080` as a separate server, and legacy `/api/*` aliases after two releases.

**Start at [§3](#3-converged-information-architecture)** — the unified surface map and **Today** landing view. Server convergence ([§5](#5-unified-http-server-api-contract-and-liveoffline-modes)) and frontend stack ([§6](#6-frontend-stack-and-design-system)) follow from it.

**Needs your ruling:** None.

**Reads with:** [`roadmap.md`](../../roadmap.md) (P0–P2 sequencing; P2 #6 owns this convergence), [`tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md) (single derivation layer and mandatory `serve.Envelope`), [`web-experienced-user.md`](../reference/web-experienced-user.md) (as-built reference for stories S1–S14, principles PA–PF, and [derivation catalog](../reference/web-experienced-user.md#backend-derivation-pipeline-and-catalog)), [`activity-architecture.md`](activity-architecture.md) (read-only live observation, SSE, and security boundaries), and [`sqlite-usage-ledger.md`](../reference/sqlite-usage-ledger.md) (persistent SQLite ledger and coordinator rollups).

---

## 1. Guiding principles and inherited invariants

Every surface and endpoint in the converged web UI inherits the settled architectural constraints from [`web-experienced-user.md`](../reference/web-experienced-user.md), [`activity-architecture.md`](activity-architecture.md), and [`tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md). Violating any of these is a correctness defect, not a styling choice.

1. **P1 — Scannable hierarchy before chrome.** The landing view matches the information density and clarity of `tokenbadger spend today` (single-line KPI strip, ranked project and model tables with inline share bars and hourly sparklines, observed quota bars) before introducing secondary tables or collapsible drawers.
2. **P2 — Design system first (`PD`).** Shared visual tokens, numeric formatting (`tabular-nums`), global constants (small-session floor, top-8 + Other cutoff, 8h since-last-seen floor), provenance strips, and hover/click number explanations (`PE`) are defined once in the shared design system — never invented per view.
3. **P3 — Read-only and content-free (`D2`, `PC`).** The web server serves `GET` requests only, never mutates durable state or triggers ingestion, and never displays or transmits prompts, completions, tool payloads, credentials, or raw exception bodies.
4. **P4 — One canonical number, honest provenance (`S10`, `serve.Envelope`).** Every number comes from the single derivation/ledger backend in the mandatory `serve.Envelope` with inline `as_of`, coverage, grain, `n`, and partial/stale disclosure. Blended dollars are labeled as blended and drill into actual vs. shadow components; unknown values render as `unknown`, never `$0` or `0%`; timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) are never pooled.
5. **P5 — URL-persisted scope and CLI/JSON parity (Principles 4 & 6).** Profile, time range, and entity filters live in the URL on every surface so views are deep-linkable and two browser tabs serve side-by-side comparison (`S9`). Every surface exposes a copyable `tokenbadger ... --json` command reproducing the exact on-screen numbers.
6. **P6 — Explicit degradation, no silent fallbacks.** Live-only views (SSE activity) and offline snapshot views declare their mode explicitly from server capabilities. Missing ledgers, stale sources, or offline modes never render as quiet zeros or infinite spinners.

---

## 2. What exists today — the two-server split

Inspection of the current repository (`167a0d5`) confirms two parallel web stacks that share neither HTTP plumbing nor frontend code:

| Dimension | `tokenbadger web` (`:8080`) | `tokenbadger activity serve` (`:8310`) |
| :--- | :--- | :--- |
| **CLI & server** | [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go), default `127.0.0.1:8080` | [`internal/activitycli/main.go`](../../internal/activitycli/main.go) + [`internal/server/server.go`](../../internal/server/server.go), default `127.0.0.1:8310` |
| **Frontend stack** | Vanilla HTML/CSS/ES modules (`cmd/tokenbadger/web/static/`, ~7.6k LOC) + vendored Apache ECharts | React 19 + TypeScript 6 + Vite 8 + Tailwind CSS v4 ([`frontend/`](../../frontend/), ~9.2k LOC) + custom CSS; no charting library |
| **Embed pipeline** | `cmd/tokenbadger/web/embed.go` | [`web/assets.go`](../../web/assets.go) (`//go:embed all:dist*`) |
| **Surfaces rendered** | 5 story surfaces (**Brief**, **Projects**, **Models**, **Coordination**, **Cache**) + shared **Sessions** drill | 4 tabs (**Activity**, **Usage**, **Quota**, **Coordinators**) |
| **API namespace** | 34 routes under `/api/v1/*` (`brief`, `projects/summary`, `models`, `cache`, `coordination/*`, `sessions/*`, `costs/price`, `tags`, `explore/*`, `performance/*`, `quota/*`) | 13 routes under `/api/*` (`snapshot`, `usage`, `quota`, `quota/history`, `health`, `process`, `events`) and `/api/ledger/*` (`capabilities`, `status`, `coordinators`, `series`, `coverage`, `sessions/:id`) |
| **Live transport** | Bespoke WebSocket hub (`/api/v1/ws`, `cmd/tokenbadger/websocket.go`) | SSE (`/api/events`) for Activity + interval/generation polling for Usage, Quota, and Coordinators |
| **URL state** | Full URL hash router + scroll restoration (`url_state.js`, `uistate_vectors.json`) | None — all navigation and filter state lives in React `useState` and resets on reload |
| **HTTP hardening** | Loopback default; lacks Host/Origin whitelists, GET-only guard, and strict CSP | Enforces literal IP bind, `--allow-non-loopback`, GET-only, Host & Origin whitelists, strict CSP, dotfile/traversal rejection, 64-client SSE cap |

### Why this split hurts

- **Split mental model:** Operators open `:8310` to watch live agents or check Claude 5h/weekly quota bars, open `:8080` to inspect cache hit-rate trends or model speed by grain, and fall back to `tokenbadger spend today --watch` in a terminal for a readable spend overview.
- **Duplicated infrastructure:** Two static embed pipelines, two HTTP servers, two systemd service definitions (`tokenbadger quota service` vs. `tokenbadger activity deploy`), and two incompatible real-time transports (WebSocket + SSE).
- **Incomplete invariants in each half:** `frontend/` has strong HTTP security and live SQLite ledger integration but lacks URL state, charting, provenance strips, and the R0–R5 story surfaces; `cmd/tokenbadger/web/static/` has URL state and R0–R5 surfaces but lacks live activity, SQLite ledger series, and HTTP hardening.

---

## 3. Converged information architecture

The converged dashboard exposes **six top-level surfaces** in a compact left navigation rail, grouped into **Overview & Live** and **Analytics**, plus one shared **Session detail** drill target (not a tab). No widget configurator, column picker, or custom workspace builder is included ([OQ-UI1](#decision-ledger)).

| Group | Surface | Primary job & absorbed views | Primary answer shape |
| :--- | :--- | :--- | :--- |
| **Overview & Live** | **Today** *(default landing)* | Unified at-a-glance overview merging [`spend_today.go`](../../internal/activitycli/spend_today.go), Brief (S1/S10/S11/S13/S14), and Usage "Today" | Top KPI strip + compact Project & Model tables with sparklines + observed quota bars + ranked events feed + peak concurrency |
| **Overview & Live** | **Activity** | Live read-only workspace/session/task tree from [`frontend/src/App.tsx`](../../frontend/src/App.tsx) over SSE; attention filters (`all`, `user`, `supervisor`, `error`) and terminal history toggle | Live hierarchical tree with freshness badges |
| **Overview & Live** | **Quota** | Observed read-only provider allowance windows (5h/weekly utilization bars, reset countdowns, extra-usage thresholds, account freshness, recent observed edge timestamps) from [`frontend/src/QuotaView.tsx`](../../frontend/src/QuotaView.tsx) | Account & window cards (observed state only) |
| **Analytics** | **Projects** | Canonical ranked project table (S2, S6 entry) — one total everywhere; row click sets global `project` scope | Ranked table + top-8 share bar |
| **Analytics** | **Models** | Model mix share trend (Abs/%), per-model ledger (token/cost/session shares, effective $/Mtok, per-grain tok/s p50/p90, cost-per-output sparkline, counterfactual reprice), waste ranking, and provider choice + endpoint health (S3, S4, S8-choice, S11, S12) | Share trend + per-model ledger + health panel |
| **Analytics** | **Cache** | Single-denominator hit-rate trend with append-only tag bands, total-vs-uncached split, shadow $ savings, and two-tier honest flapping / compaction prefix-break events (S5, S8-flapping, S11, S13) | Hit-rate trend + stacked split + candidate events list |
| **Analytics** | **Coordination** | Unified coordinator-vs-worker rollups and expandable per-run lane trees merging SQLite ledger coordinator sessions with workflow/SDK ancestry (S6); unlinked worker call disclosure | Rollup strip + expandable run/lane table |
| *(Drill target)* | **Session detail** (`#/sessions/:key`) | Shared vitals-only drill view (S7, S11, S13) reachable from any outlier on Today, Projects, Models, Cache, or Coordination; preserves prior filter & scroll state on Back | Vitals header + request timeline + lane tree |

> [!NOTE]
> **Six or seven nav items:** Counting **Quota** as its own top-level view under **Overview & Live** alongside **Today** and **Activity** keeps the rail at seven short links (three under **Overview & Live**, four under **Analytics**) without burying multi-account quota windows inside Today or overloading Analytics.

### 3.1 The **Today** landing view

**Today** is the default landing screen (`#/today`, with `#/brief` redirecting here). Its layout mirrors the visual hierarchy of `tokenbadger spend today` so an operator gets a 30-second answer without clicking:

1. **Top KPI strip:** One horizontal band with `tabular-nums` figures: blended total (labeled, with hover actual/shadow split and click-to-explore per `PE`), metered channel subtotals (Bedrock, Copilot, OpenRouter), last-hour billed spend, observed plan weekly % + list-price equivalent, response count, and active live agent count (or `offline` badge in snapshot mode).
2. **Observed quota strip (inline):** Compact provider allowance bars (5h bar %, weekly bar %, reset countdown, account label, `observed HH:MM`), clicking through to **Quota** for multi-account detail.
3. **Two compact tables side by side (stacking below `1100px`):**
   - **By project:** Ranked by `max(billed share, plan share)` so subscription-only projects are never starved; columns: Project, Today ($), Last hour ($), Share (% + inline bar), Weekly %, Responses, By hour (24h/window SVG sparkline). Clicking a row sets the global `project` filter.
   - **Billed & plan by model:** Channel badge (`metered`, `subscription`), Today ($ or weekly %), Last hour, Share bar, Responses, By hour sparkline.
4. **Recent events feed + Peak concurrency card (from Brief S1):** Ranked notable events in the selected window (≥2× median spend anomaly, cache hit-rate drop >2 pts, new provider first-seen, TTFT queue stall >60s, compaction cold-prefill spike >100k tokens, quota unreset/oscillation alert) alongside clickable peak concurrency ("N agents at HH:MM" → session list). When nothing is unusual, displays a single quiet line: `"Nothing unusual in this window."`

### 3.2 Reconciling Quota display with `ee69a9cb` and `PF`

In [`web-experienced-user.md`](../reference/web-experienced-user.md#settled-rulings-and-provenance), owner rulings `ee69a9cb` (2026-10-20) and `PF` (2026-10-21) removed speculative quota burn-rate projections and measurement-debugging tabs (quota prober internals, 1% step-edge regression logs, calibration diagnostics, source doctor) from the web UI. Meanwhile, [`activity-architecture.md`](activity-architecture.md#decision-ledger) (`D6`), `tokenbadger spend today`, and [`roadmap.md`](../../roadmap.md) (P2 #6) establish that observed provider allowance windows belong in the unified dashboard.

The converged design reconciles both without contradiction ([OQ-UI4](#decision-ledger)):

- **Included in the web UI:** Read-only, provider-reported allowance observations — current 5-hour and weekly utilization percentages, reset timestamps, extra-usage thresholds, account freshness/cooldown status, and recent observed edge timestamps. These are factual observations, not projections.
- **Excluded from the web UI (CLI/doctor only):** Speculative burn-rate or time-to-exhaustion projections (`ee69a9cb`), quota prober controls, calibration regression tables, edge-attribution debugging, and source doctor (`PF`). Those remain internal CLI commands (`tokenbadger doctor`, `tokenbadger quota`).

---

## 4. Global chrome, URL state, and multi-profile scope

A single persistent header bar sits above all surfaces and owns all cross-cutting state. Surface-local filters are permitted only for view-specific facets (e.g., Activity's `attention` filter or Models' `grain` selector); every shared dimension lives in the global bar and serializes into the URL.

### 4.1 Global controls

| Control | URL key(s) | Behavior |
| :--- | :--- | :--- |
| **Profile selector** | `profile` | Selects a named profile from P0 #1 (e.g., `personal`, `work`) or `all` for read-only cross-profile comparison. Defaults to the server's active/default profile. When `profile=all`, every panel displays per-profile attribution and explicitly discloses coverage differences (e.g., metadata-only work profile vs. local-transcript personal profile per [`OQ-PM2`](../reference/price-model.md#settled-rulings-and-provenance)). |
| **Range control** | `range`, `from`, `to` | Presets: `Since last seen` (8h floor), `Today`, `8h`, `24h`, `7d`, `30d`, `Custom` (two explicit ISO datetime inputs, never a heavy calendar widget). |
| **Scope filters** | `project`, `model`, `provider`, `tag`, `harness` | Multi-value chips; empty = all. Clicking a project row on Today/Projects or a provider on Models mutates the exact same URL scope object. |
| **Freshness strip** | *(read-only)* | Always visible, never collapsible: `as of HH:MM · coverage X% · live|offline · partial` (only applicable tokens render). Stale sources name their last timestamp explicitly (e.g., `generations log: Oct 13`) rather than reading as zero. |
| **CLI/JSON link** | *(read-only)* | Copyable button showing the exact `tokenbadger <subcommand> --profile <p> ... --json` command that reproduces the current surface and scope. |

### 4.2 URL state and navigation parity

The React shell replaces its current ephemeral `useState` navigation with a dedicated URL state module (`frontend/src/urlState.ts`) conforming to the canonical grammar in `internal/uistate` and verified against the shared golden test vectors (`uistate_vectors.json`):

- Every surface route uses hash routing (`#/today`, `#/activity`, `#/quota`, `#/projects`, `#/models`, `#/cache`, `#/coordination`, `#/sessions`, `#/sessions/:key`) with canonical query parameters (`?profile=...&range=...&project=...`).
- Browser Back/Forward restores both the exact prior scope and the scroll offset (`scrollRestore.ts`), so drilling into a session detail and pressing Back returns to the exact table row.
- Legacy hash routes (`#/brief`, `#/explore`, `#/breakdown`, `#/performance`, `#/calibration`, `#/edges`, `#/sources`) redirect cleanly to their converged targets (or show a CLI pointer for doctor-only views) for two releases before expiring silently, matching `PF`.

---

## 5. Unified HTTP server, API contract, and live/offline modes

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
    SSE["GET /api/v1/events\n(SSE push)"]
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

### 5.1 Single server and CLI entrypoint

Per [OQ-UI5](#decision-ledger), one HTTP server replaces both existing listeners:

- **One server package:** [`internal/server/`](../../internal/server/) absorbs all route registrations currently in [`cmd/tokenbadger/web.go`](../../cmd/tokenbadger/web.go) and becomes the sole HTTP server in the binary.
- **CLI surface:** `tokenbadger web` is the primary command to run the dashboard. `tokenbadger activity serve` remains as a deprecated alias forwarding to the same server for two releases.
- **Default bind:** `127.0.0.1:8310` (avoiding `:8080` collisions with local dev servers and matching the existing systemd unit), overridable via `web.port`/`web.host` in config or `--listen` / `--port` / `--host`. Non-loopback binds require explicit `--allow-non-loopback`.
- **Inherited security posture:** Every route — including all migrated analytics endpoints — sits behind `internal/server`'s existing hardening: literal IP validation, strict `GET`-only enforcement (`405`), Host authority whitelist (`403`), Origin whitelist (`403`), strict CSP (`default-src 'self'; script-src 'self'; frame-ancestors 'none'`), `Cache-Control: no-store`, dotfile/traversal rejection, and sanitized `{ "error": "<code>" }` responses.

### 5.2 Unified `/api/v1/` contract and SSE transport

Per [OQ-UI6](#decision-ledger), every endpoint uses one envelope and one live stream:

- **Mandatory envelope:** Every JSON endpoint under `/api/v1/` returns `serve.Envelope` (`data`, `as_of`, `coverage`, `warnings`, `matched`, `limited`, `partial`, `profile`, `scope`, `grain`, `n`, `n_unit`, `rate_card_version`, `subscription_model_version`, `tag_scope`, `stale`, `agent_link`).
- **Consolidated routes:**
  - `GET /api/v1/capabilities` — lightweight descriptor (does not open heavy stores) returning server mode (`live` | `offline`), available profiles, enabled planes (`activity`, `ledger`, `quota`, `analytics`), build metadata, and freshness summary.
  - `GET /api/v1/today` — unified Today projection (dual-query generation-matched `spend today` tables + Brief summary/events + observed quota strip).
  - `GET /api/v1/activity/snapshot` — current live activity snapshot.
  - `GET /api/v1/events` — single **Server-Sent Events** stream carrying typed frames: `activity_snapshot` (live tree updates), `ledger_generation` (monotonic generation bump triggering client revalidation of visible analytics views), `quota_updated`, and `explore_updated`. Replaces both `/api/events` and the bespoke WebSocket hub (`/api/v1/ws`, `cmd/tokenbadger/websocket.go`).
  - `GET /api/v1/quota` and `GET /api/v1/quota/history` — observed provider allowance state and recent edge history.
  - `GET /api/v1/projects/summary`, `GET /api/v1/models`, `GET /api/v1/cache`, `GET /api/v1/coordination/rollups`, `GET /api/v1/coordination/runs`, `GET /api/v1/coordination/runs/{runKey}/lanes`, `GET /api/v1/sessions`, `GET /api/v1/sessions/{sessionKey}`, `GET /api/v1/costs/price`, `GET /api/v1/tags`, `GET /api/v1/health` — canonical analytics and drill endpoints accepting `?profile=<name|all>` plus `internal/uistate` scope params.
  - Retained CLI/agent endpoints (`/api/v1/explore/*`, `/api/v1/performance/*`, `/api/v1/system/doctor`) stay mounted under the same security middleware for agent/script parity.
  - Legacy `/api/*` and `/api/ledger/*` routes remain read-only aliases for two releases before removal.

### 5.3 Live vs. offline snapshot modes

Per [OQ-UI3](#decision-ledger), the UI adapts deterministically to `GET /api/v1/capabilities` with zero silent fallbacks:

| Capability / behavior | Live mode (`tokenbadger web`, systemd daemon) | Offline mode (`tokenbadger web --offline`, `--snapshot <path>`, `--ledger <path>`) |
| :--- | :--- | :--- |
| **SSE `/api/v1/events`** | Connected; repairs missed frames with fresh `GET` snapshot on reconnect | Not opened (`activity` plane marked `unavailable: offline`) |
| **Activity surface** | Live workspace/session tree with 15s staleness tracking | Explicit empty-state banner: `"Offline snapshot — live activity requires the daemon."` (never spins or shows fake idle sessions) |
| **Quota surface & strip** | Live retained quota from daemon + provider freshness badges | Displays retained quota observations frozen at snapshot time with `as of <timestamp>` badge, or `"No quota observations in snapshot"` if absent |
| **Today, Projects, Models, Cache, Coordination, Sessions** | Queries committed `ledger.sqlite` + warm snapshot cache read-only; revalidates on `ledger_generation` SSE events | Queries snapshot / exported SQLite ledger read-only; zero background polling, zero network calls, `offline` pill pinned in freshness strip |
| **Quota probing & OpenRouter auto-sync** | Managed by daemon (respects `--quota-disabled`, `--no-autosync`) | Disabled unconditionally |

---

## 6. Frontend stack and design system

### 6.1 Single shell: React 19 + TypeScript 6 + Vite 8 + Tailwind CSS v4

Per [OQ-UI2](#decision-ledger), the React codebase becomes the sole frontend shell:

- **Keep [`frontend/`](../../frontend/) as the single UI codebase**, compiled into `web/dist/` (`npm --prefix frontend run build`, also run by `just build`) and embedded via [`web/assets.go`](../../web/assets.go).
- **Retire `cmd/tokenbadger/web/static/`** (~7.6k LOC vanilla JS) and `cmd/tokenbadger/web/embed.go` once all five story surfaces and session drill reach functional and test-vector parity in `frontend/`.
- **Why not start from scratch or stay on vanilla JS:** `frontend/` already has strict TypeScript, React 19, Tailwind v4, Vitest + Testing Library (18 test suites), and working Activity/Quota/Coordinators components. Rewriting in vanilla JS forfeits type safety across the multi-profile API contract; starting a third framework discards ~9.2k LOC of tested ledger/activity integration without solving the actual design problem (visual hierarchy and shared design-system primitives).

### 6.2 Design system layer (`PD`)

Replace the current 2,922 LOC of ad-hoc stylesheets (`styles.css`, `coordinators.css`, `quota.css`) with a compact design-system token and primitive layer under `frontend/src/design-system/`:

- **Visual tokens:** High-contrast light/dark semantic tokens (surface, ink, muted ink, border, hairline, accent, billed/metered, subscription/plan, cache-hit, warning/stale, error/stall), strict monospace/`tabular-nums` for every figure, and a dense information grid modeled on `tokenbadger spend today`.
- **Shared primitives (one implementation across every surface):**
  - `KpiStrip` — single-line horizontal metric band with secondary delta/subtext.
  - `NumberExplain` (`PE`) — wraps derived figures; hover renders a one-line actual/shadow or denominator summary, click opens a lightweight side/inline calculation breakdown showing inputs, rate-card version, and subscription-model version.
  - `ProvenanceLine` & `FreshnessStrip` (`S10`) — renders `window · tag scope · grain · n` and global freshness/coverage/mode.
  - `ShareBar` & `Sparkline` — zero-dependency inline SVG bars and 8-level hourly sparklines (matching `spend today` density with minimal DOM overhead).
  - `DataTable` — sortable, sticky-header, keyboard-navigable table with fixed column sets (no column configurator) and explicit `unknown` cell rendering.
  - `SurfaceState` — unified loading skeleton (retaining panel titles), honest empty state, partial-evidence banner, and offline-mode disclosure.
- **Charting:** Use inline SVG for sparklines, share bars, and simple progress meters. Bundle tree-shaken **Apache ECharts** (already vetted and MIT/Apache-licensed in this repository) strictly for interactive multi-series visualizations on **Models** (stacked share trend, Abs/% toggle) and **Cache** (hit-rate trend with tag-band overlays and total-vs-uncached stacked bars).

---

## 7. Operational semantics, failure modes, and invariants

To leave zero behavior ambiguous for the planner and implementer, every operational edge case is specified here:

### 7.1 Degenerate inputs

| Input / condition | Required behavior |
| :--- | :--- |
| **Zero configured profiles** | Server serves the default implicit profile (`config.DefaultPath()` in [`internal/config/profile.go`](../../internal/config/profile.go)); profile selector hides switching chrome and displays `default`. |
| **Empty window (0 sessions / 0 events)** | Panels render `"No activity in window."` with the provenance line intact — never all-zero KPI cards or fabricated `0%` cache hit rates. |
| **Unknown-rate models** | Cost renders `"unknown"` (never `$0.00`); rows sort by tokens in cost tables; totals mark `partial` with a count of excluded unpriced models/events. |
| **Missing `ledger.sqlite` or uninitialized daemon** | Server returns explicit `unavailable: missing_ledger` in capabilities/envelope; UI displays an actionable notice directing the operator to start the daemon or pass `--snapshot` — never triggers ingestion from an HTTP request. |
| **Empty tag store (`tag_annotations.jsonl` absent)** | Treated as 0 tags; tag filter shows `"No tags"`, trend charts render without bands. |
| **Large workspace/session lists (>top N)** | Today tables fold rows beyond top `12` into `<N> more` plus `TOTAL` (matching `spend today`); share bars fold beyond top `8` into `Other` (`PD`); full tables paginate or virtualize at `200` rows per page. |

### 7.2 Failure paths

- **SSE disconnect:** Browser `EventSource` reconnects with native backoff; on `open` after disconnect, the client issues one fresh `GET /api/v1/activity/snapshot` and `GET /api/v1/capabilities` to repair any missed frames. While disconnected >`5s`, the freshness strip displays `reconnecting`.
- **Query timeout / slow SQLite read:** Every `/api/v1/` ledger query runs under a `5s` context deadline. On timeout, the server returns `504 query-timeout` with sanitized JSON; the UI preserves the last good view (if any) marked `stale` with an inline retry action rather than wiping the screen.
- **Partial / exit-2 evidence:** Retained and rendered with `partial` in the freshness strip and panel warnings; never silently promoted to complete.
- **Unbuilt `web/dist` during development:** `internal/server` serves the existing plain-text `503` diagnostic page pointing to the Vite dev server (`http://127.0.0.1:8311`) or building the frontend and rebuilding the binary to embed `web/dist` (`just build`), while keeping the read-only `/api` endpoints available.

### 7.3 Concurrency, ordering, triggers, and defaults

- **One writer per durable artifact:** The daemon writes `ledger.sqlite`, activity snapshots, and quota logs; CLI commands (`tokenbadger tags`) append to `tag_annotations.jsonl`. The HTTP server is strictly read-only on all state (`D9`).
- **Dual-query consistency on Today:** `/api/v1/today` pins workspace and model series queries to the same SQLite ledger generation (retrying up to `3` times on generation skew, matching [`spend_today.go`](../../internal/activitycli/spend_today.go)) so project and model totals never disagree on screen.
- **Update triggers:**
  - *Live Activity:* SSE `activity_snapshot` push (bounded by daemon's `2s` rescan cadence).
  - *Analytics & Today (live mode):* Revalidate on `ledger_generation` SSE event, or on a `15s` fallback poll only while `document.visibilityState === "visible"` and SSE is unavailable.
  - *Scope / filter change:* Immediate on-demand `GET` with `AbortController` canceling any superseded in-flight request so out-of-order responses never overwrite newer filter state.
  - *Offline mode:* Strictly on-demand on navigation/filter change; zero timers.
- **Defaults with units:**
  - Listen address: `127.0.0.1:8310`
  - HTTP timeouts: `5s` read header, `10s` read, `60s` idle, `16 KiB` max header bytes
  - Ledger query timeout: `5s`
  - SSE limits: max `64` concurrent clients, `10s` per-frame write deadline
  - Activity staleness threshold: `15s`; terminal session retention: `5m`
  - Global `PD` constants: since-last-seen floor `8h`; small-session noise floor `1000 output tokens`; share bar top `8` + Other; Today table top `12` + `N more`
  - Deprecation window for `activity serve`, legacy `/api/*` aliases, and legacy `#/*` hash redirects: `2 releases`
- **Existing state on upgrade:** Existing `profile.json`, `ledger.sqlite`, `tag_annotations.jsonl`, and `userCfg.Web.Port` continue to work without migration; if `userCfg.Web.Port` is explicitly set to `8080`, it is honored.

### 7.4 Forbidden behaviors

The converged server and frontend must **never**:

1. Accept mutating HTTP methods (`POST`, `PUT`, `PATCH`, `DELETE`) or trigger ledger ingestion, quota probing, or tag writes from an HTTP handler.
2. Render or transmit prompt text, assistant responses, tool arguments/outputs, credentials, or raw filesystem/home paths.
3. Pool timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) in any chart, table, or rollup.
4. Coerce unknown cost, unknown thinking level, or missing counters to `0` or `$0.00`.
5. Display speculative quota burn-rate projections (`ee69a9cb`), 0–100 health grades ([`web-experienced-user.md`](../reference/web-experienced-user.md#principles-and-honesty-invariants)), whale-specific UI vocabulary (`S6`), built-in user-specific eras (`Principle 5`), or an A/B period-comparison view (`S9`).
6. Bind a non-loopback address without explicit `--allow-non-loopback`.

---

## 8. Alternatives considered, costs, risks, and sequencing

### 8.1 Alternatives considered

| Alternative | Disposition | Rationale |
| :--- | :--- | :--- |
| **Keep both servers behind a reverse proxy or port redirect** | Rejected | Preserves two frontends, two embed pipelines, two CSS systems, and split URL state; doubles maintenance cost. |
| **Port Activity & Quota into vanilla JS (`cmd/tokenbadger/web/static/`)** | Rejected | Gives up TypeScript type safety across multi-profile API contracts, component testing (`@testing-library/react`), and Tailwind v4 tokens while rebuilding ~9.2k LOC of working React views. |
| **Start a greenfield third UI (e.g., Svelte / Solid / HTMX)** | Rejected | High rewrite cost with zero architectural gain; React 19 + Vite 8 + TypeScript 6 is already integrated, tested, and fast to build in `frontend/`. |
| **Configurable drag-and-drop workspace dashboard for landing** | Rejected | Violates `PD` (opinionated design system) and convention-over-configuration; adds layout persistence state without answering any story in S1–S14 faster than the fixed **Today** view. |
| **Keep WebSocket (`/api/v1/ws`) alongside SSE** | Rejected | Dashboard is strictly read-only (`D2`); maintaining ~850 LOC of custom WebSocket framing (`websocket.go`) duplicates SSE (`/api/events`) with no bidirectional requirement. |

### 8.2 Risks and mitigations

| Risk | Mitigation |
| :--- | :--- |
| **Starting UI rebuild before P0 #1 / P0 #2 settle data shapes causes rework** | Hard sequencing gate: P2 #6 implementation starts only after P0 #1 (named profiles) and P0 #2 (unified Go pricing) land their Go API contracts. |
| **Bundle bloat from adding ECharts to `frontend/`** | Import only needed ECharts modules (line, bar, tooltip, grid, markArea, legend) via tree-shakable ESM imports; keep sparklines and share bars as tiny inline SVG components. |
| **Regressing R0–R5 honesty invariants or URL state during React port** | Reuse `uistate_vectors.json` directly in Vitest for `urlState.ts`, and gate every migrated surface on CLI/JSON parity checks against `tokenbadger ... --json`. |
| **Breaking existing scripts or bookmarks on `:8080` or `/api/ledger/*`** | Honor explicit `web.port` config overrides; keep `tokenbadger activity serve`, legacy `/api/*` aliases, and legacy `#/*` hash redirects for two releases. |

### 8.3 Non-goals

- Incremental visual polish on the current `frontend/` layout before P0 #1 and P0 #2 settle the underlying data shapes.
- Transcript/content viewing or full-text search (stage-two candidate per `PC`, separate design).
- Built-in A/B period comparison (`S9`: URL state + two tabs + tags suffice) or agent control/mutation actions (`D2`).

### 8.4 Sequencing (when P0 #1 and P0 #2 land)

1. **Phase 1 — Server & API convergence:** Extend [`internal/server/`](../../internal/server/) to mount all `/api/v1/*` analytics/drill routes, add `/api/v1/capabilities` and `/api/v1/today`, emit `ledger_generation` and `explore_updated` frames on SSE `/api/v1/events`, wire `tokenbadger web` to `internal/server`, and keep `tokenbadger activity serve` + legacy `/api/*` aliases active.
2. **Phase 2 — Frontend foundation (`PD`):** Build `frontend/src/design-system/` tokens and primitives, implement `urlState.ts` + `scrollRestore.ts` verified against `uistate_vectors.json`, add the persistent global chrome (Profile, Range, Scope, Freshness, CLI/JSON link), and wire capability-driven live/offline mode switching.
3. **Phase 3 — Surface convergence:** Ship **Today** (combining `spend today` tables/sparklines, observed quota strip, and Brief events), upgrade **Activity** and **Quota** to the new design system, and port **Projects**, **Models**, **Cache**, **Coordination**, and **Session detail** into `frontend/` with CLI/JSON parity tests.
4. **Phase 4 — Retirement:** Verify `web_orphans_test.go`, Vitest, and offline snapshot parity; delete `cmd/tokenbadger/web/static/`, `cmd/tokenbadger/web/embed.go`, `cmd/tokenbadger/websocket.go`, and legacy server duplication.

### 8.5 Observable done criteria

- Running `tokenbadger web` serves the single converged dashboard on `127.0.0.1:8310` with Host/Origin/CSP/GET-only enforcement verified by HTTP tests.
- Every number displayed on Today, Projects, Models, Cache, Coordination, and Session detail matches its copyable `tokenbadger ... --json` CLI command for the same profile and window.
- Reloading any URL or pressing browser Back from Session detail restores exact profile, range, filters, and scroll position.
- Opening `tokenbadger web --offline --ledger <path>` renders all historical surfaces with zero SSE connection attempts, zero network requests, and explicit offline disclosure on Activity.
- `cmd/tokenbadger/web/static/` and `cmd/tokenbadger/websocket.go` are deleted, and `just check` passes cleanly.

---

## Decision Ledger

All rows below are **designer decisions** made from standing rulings and repository architecture, and may be overturned by the owner before implementation begins.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| OQ-UI1 | *(Designer, overturnable by owner)* Default landing is a fixed, opinionated **Today** overview combining `tokenbadger spend today` density, observed quota bars, and Brief events — no configurable workspace dashboard. | 2026-12-07 | [§3.1 The Today landing view](#31-the-today-landing-view) | yes |
| OQ-UI2 | *(Designer, overturnable by owner)* Keep React 19 + TypeScript 6 + Vite 8 + Tailwind CSS v4 (`frontend/`) as the single web shell with a shared design-system layer (`PD`), inline SVG sparklines/bars, and tree-shaken ECharts; retire `cmd/tokenbadger/web/static/`. | 2026-12-07 | [§6 Frontend stack and design system](#6-frontend-stack-and-design-system) | yes |
| OQ-UI3 | *(Designer, overturnable by owner)* Live vs. offline degradation is driven by `GET /api/v1/capabilities`: offline snapshots skip SSE/polling and show explicit offline disclosure on Activity while rendering all historical surfaces read-only with `as-of` freshness. | 2026-12-07 | [§5.3 Live vs. offline snapshot modes](#53-live-vs-offline-snapshot-modes) | yes |
| OQ-UI4 | *(Designer, overturnable by owner)* Reconcile `ee69a9cb`/`PF` with `D6`/P2 #6: display read-only observed provider quota bars (5h/weekly % and reset times) inline on Today and on the Quota surface, while keeping speculative burn-rate projections and prober/edge/calibration debugging strictly in CLI/doctor. | 2026-12-07 | [§3.2 Reconciling Quota display with ee69a9cb and PF](#32-reconciling-quota-display-with-ee69a9cb-and-pf) | yes |
| OQ-UI5 | *(Designer, overturnable by owner)* Converge onto one hardened read-only HTTP server (`internal/server`) exposed as `tokenbadger web` on default `127.0.0.1:8310`, retaining `tokenbadger activity serve` and legacy `/api/*` aliases for 2 releases. | 2026-12-07 | [§5.1 Single server and CLI entrypoint](#51-single-server-and-cli-entrypoint) | yes |
| OQ-UI6 | *(Designer, overturnable by owner)* Standardize live updates on SSE (`GET /api/v1/events`) with `serve.Envelope` across `/api/v1/*`, retiring the bespoke WebSocket hub (`cmd/tokenbadger/websocket.go`). | 2026-12-07 | [§5.2 Unified /api/v1/ contract and SSE transport](#52-unified-apiv1-contract-and-sse-transport) | yes |
