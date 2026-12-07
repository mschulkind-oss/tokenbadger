---
title: "Web UI redesign and dashboard convergence — implementation plan"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [web-ui-redesign.md]
tags: [plan, web-ui, frontend, server, convergence]
summary: "Execution plan for P2 #6 in docs/design/web-ui-redesign.md: extend uistate/envelope for multi-profile scope, converge HTTP/SSE onto internal/server, build the frontend/ design system and URL-persisted shell, ship Today + six converged surfaces + Session detail, and retire cmd/tokenbadger/web/static/ and cmd/tokenbadger/websocket.go."
vantage:
  status-chip: true
---

# Plan: Web UI redesign and dashboard convergence

**Status:** 2026-12-07 (planned against `5abbeaa`). P0 #1 (named multi-profile support: `4cdbeb9`, `e430731`) and P0 #2 (unified Go pricing/MPI layer: `be090ed`, `3317ff8`, `05f16d9`) have landed, lifting the sequencing hold in [`web-ui-redesign.md`](web-ui-redesign.md).
**Design:** [`web-ui-redesign.md`](web-ui-redesign.md) (all six convergence decisions `OQ-UI1`–`OQ-UI6` are settled at `DECIDED`).
Precedence: the design wins on behavior, the tree wins on fact, this file is the P2 #6 build sequence.

> **In short.** Converge TokenBadger's two HTTP servers (`cmd/tokenbadger/web.go` on `:8080` and `internal/server/` on `:8310`), two live transports (WebSocket + SSE), and two frontends (`cmd/tokenbadger/web/static/` and `frontend/`) onto one hardened read-only server (`internal/server`, default `127.0.0.1:8310`), one `serve.Envelope` `/api/v1/` + SSE contract, and one design-system-driven React/TypeScript shell (`frontend/` → `web/dist/`) anchored by the **Today** landing view.

## Map

| Path | Change |
| :--- | :--- |
| `internal/uistate/scope.go`, `scope_test.go`, `uistate_vectors.json` | Add `profile`, `harness`, `RangeToday`, and converged route pages (`today`, `activity`, `quota`, `projects`, `models`, `cache`, `coordination`, `sessions`); relocate canonical `uistate_vectors.json` into `internal/uistate/` so Go and Vitest share one golden file after `cmd/tokenbadger/web/static/` is retired. |
| `internal/serve/envelope.go`, `envelope_test.go` | Add `Profile` field to `Envelope` and `Params` and `Harnesses` to `ScopeView` so every `/api/v1/` response carries profile attribution. |
| `internal/server/server.go`, `v1.go`, `today.go`, `*_test.go` | Mount `/api/v1/capabilities`, `/api/v1/today` (dual-query generation-matched), `/api/v1/activity/snapshot`, `/api/v1/quota`, `/api/v1/quota/history`, `/api/v1/health`, typed SSE `/api/v1/events`, and all migrated analytics/drill `/api/v1/*` handlers behind `internal/server`'s GET-only/Host/Origin/CSP middleware; keep legacy `/api/*` and `/api/ledger/*` aliases for 2 releases. |
| `cmd/tokenbadger/web.go`, `internal/activitycli/main.go` | Rewire `tokenbadger web` to `internal/server.Handler` on default `127.0.0.1:8310` (honoring explicit `userCfg.Web.Port` and `--allow-non-loopback`), add `--offline` / `--snapshot` / `--ledger` modes, and keep `tokenbadger activity serve` as a deprecated alias for 2 releases. |
| `frontend/src/design-system/*` (new) | Shared design-system tokens and primitives (`KpiStrip`, `NumberExplain`, `ProvenanceLine`, `FreshnessStrip`, `ShareBar`, `Sparkline`, `DataTable`, `SurfaceState`). |
| `frontend/src/urlState.ts`, `scrollRestore.ts`, `apiV1.ts`, `useEvents.ts` (new) | URL hash/query state verified against `internal/uistate/uistate_vectors.json`, legacy `#/*` redirects, Back/Forward scroll restoration, `serve.Envelope` client with `AbortController` and `504` stale-preservation, and typed SSE `/api/v1/events` hook. |
| `frontend/src/App.tsx`, `TodayView.tsx`, `QuotaView.tsx`, `ProjectsView.tsx`, `ModelsView.tsx`, `CacheView.tsx`, `CoordinationView.tsx`, `SessionDetailView.tsx` | Converged left-rail shell, persistent global chrome, **Today** landing view, upgraded **Activity** and **Quota** views, and React ports of **Projects**, **Models**, **Cache**, **Coordination**, and **Session detail** (`#/sessions/:key`) with tree-shaken ECharts. |
| `cmd/tokenbadger/web/static/`, `cmd/tokenbadger/web/embed.go`, `cmd/tokenbadger/websocket.go` | Delete retired vanilla JS frontend, embed wrapper, bespoke WebSocket hub, and obsolete tests; update `cmd/tokenbadger/web_orphans_test.go` and `Justfile`. |
| `docs/design/web-ui-redesign.md`, `roadmap.md` | Stamp `stage: BUILT`, mark `OQ-UI1`–`OQ-UI6` built, and mark P2 #6 complete in `roadmap.md`. |

## Reuse and boundaries

- **Reuse `internal/server` security middleware verbatim.** All migrated `/api/v1/*` routes must sit behind `internal/server`'s existing literal-IP bind, GET-only (`405`), Host authority whitelist (`403`), Origin whitelist (`403`), strict CSP, `Cache-Control: no-store`, and sanitized `{ "error": "<code>" }` responses.
- **Reuse `internal/derive` and `internal/activitycli/spend_today.go` projection logic.** Extract shared Today dual-query generation-matching logic (retrying up to `3` times on SQLite ledger generation skew) so `tokenbadger spend today` and `GET /api/v1/today` produce identical project/model totals.
- **Reuse `internal/discovery` named profile APIs.** `GET /api/v1/capabilities` and profile-scoped `/api/v1/*` handlers resolve named profiles (`personal`, `work`, `all`, or implicit default) via `internal/discovery/profile.go` (`ProfilesDir`, `NamedProfilePath`, `NamedProfileState`, `DefaultPath`).
- **Reuse `web/assets.go` and Vite build output (`web/dist/`).** `frontend/vite.config.ts` already builds directly into `../web/dist`, embedded via `//go:embed all:dist*` in `web/assets.go`.
- **Honor inherited invariants (`P1`–`P6`, `PC`–`PF`, `ee69a9cb`).** Read-only HTTP only; never emit prompts/completions/credentials/raw home paths; never pool timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`); render unknown cost as `"unknown"`, never `$0`; never display speculative quota burn-rate projections or prober/calibration debugging in the web UI.

## Traps

- **`uistate_vectors.json` currently lives inside `cmd/tokenbadger/web/static/`.** Deleting `cmd/tokenbadger/web/static/` in Phase 4 will break `internal/uistate/scope_test.go` unless the golden vector file is moved to `internal/uistate/uistate_vectors.json` first and referenced by both Go and Vitest.
- **`cmd/tokenbadger/web_orphans_test.go` scans `mux.HandleFunc` in `cmd/tokenbadger/*.go` and `web/static/*.js`.** Moving routes into `internal/server` and retiring `web/static/` requires updating `web_orphans_test.go` to scan the converged server routes and `frontend/src/**/*.{ts,tsx}` + `docs/reference/internal-cli.md`.
- **Two-release backward compatibility.** Existing bookmarks, scripts, and systemd units expect `tokenbadger activity serve`, legacy `/api/*` + `/api/ledger/*` endpoints, legacy `#/*` hash routes (`#/brief`, `#/explore`, etc.), and explicit `userCfg.Web.Port` overrides (e.g. `8080`). Keep all of these working across the convergence.
- **ECharts bundle size and CSP.** Import only tree-shaken ECharts ESM modules (`line`, `bar`, `tooltip`, `grid`, `markArea`, `legend`, canvas/svg renderer) and verify ECharts rendering works under `internal/server`'s strict CSP (`script-src 'self'`, `style-src 'self' 'unsafe-inline'`).
- **SQLite IO contention in Go tests.** Run multi-package Go tests with `-p 1` (matching `Justfile`'s `just test`) and pass `-timeout` on every `go test` invocation.

## Tasks

### Task s1: Extend uistate.Scope and serve.Envelope with multi-profile and harness scope

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/uistate/uistate_vectors.json`
- **Criteria:**
  - **c1:** `internal/uistate/scope.go` supports `Profile` (`profile` query/hash key, including named profiles and `"all"`), `Harnesses` (`harness` multi-value filter), `RangeToday` (`"today"`), and converged route page names (`today`, `activity`, `quota`, `projects`, `models`, `cache`, `coordination`, `sessions`).
  - **c2:** Canonical golden test vectors live at `internal/uistate/uistate_vectors.json` (with `scope_test.go` reading them) and cover profile, harness, `today` range, and converged routes.
  - **c3:** `internal/serve/envelope.go` includes `Profile` on `Envelope`/`Params` and `Harnesses` on `ScopeView`, and `go test -timeout 60s ./internal/uistate ./internal/serve` passes.

Scope:
- Copy `cmd/tokenbadger/web/static/uistate_vectors.json` to `internal/uistate/uistate_vectors.json`, extend vectors for `profile`, `harness`, `range=today`, and converged route pages (`#/today`, `#/activity`, `#/quota`, `#/projects`, `#/models`, `#/cache`, `#/coordination`, `#/sessions/:key`).
- Update `internal/uistate/scope.go` and `scope_test.go` to parse/encode `profile` and `harness` and validate converged route pages while preserving legacy page parsing for redirect compatibility.
- Extend `internal/serve/envelope.go` and `envelope_test.go` to serialize `profile` on `Envelope` and `harness` on `ScopeView`.

### Task s2: Converge HTTP server, capabilities, Today endpoint, and typed SSE in internal/server

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/server/v1.go`, `internal/server/today.go`, `internal/server/v1_test.go`
- **Criteria:**
  - **c1:** `internal/server` serves `GET /api/v1/capabilities` (mode `live|offline`, available profiles, enabled planes, build info, freshness summary) without opening heavy stores, and `GET /api/v1/today` with dual-query generation-matched project/model tables (retrying up to 3× on generation skew), Brief events, and observed quota strip inside `serve.Envelope`.
  - **c2:** `internal/server` serves typed SSE on `GET /api/v1/events` (`activity_snapshot`, `ledger_generation`, `quota_updated`, `explore_updated`) respecting the 64-client cap and 10s per-frame write deadline, and mounts `/api/v1/activity/snapshot`, `/api/v1/quota`, `/api/v1/quota/history`, `/api/v1/health`, and all migrated analytics/drill `/api/v1/*` routes (`projects/summary`, `models`, `cache`, `coordination/*`, `sessions`, `sessions/{sessionKey}`, `costs/price`, `tags`, `explore/*`, `performance/*`, `system/doctor`) behind GET-only, Host/Origin whitelist, and strict CSP middleware with 5s ledger query timeouts (`504 query-timeout`).
  - **c3:** Legacy `/api/*` and `/api/ledger/*` endpoints remain functional read-only aliases; `go test -timeout 120s ./internal/server ./internal/activitycli` passes.

Scope:
- Extend `internal/server/server.go` `Hub` and `Config` to publish typed SSE events (`activity_snapshot`, `ledger_generation`, `quota_updated`, `explore_updated`) on `/api/v1/events` while keeping `/api/events` as a legacy alias.
- Add `internal/server/v1.go` mounting `/api/v1/capabilities`, `/api/v1/activity/snapshot`, `/api/v1/quota`, `/api/v1/quota/history`, `/api/v1/health`, and delegating analytics/drill `/api/v1/*` routes (accepting `?profile=<name|all>` and `uistate.Scope`) under the unified security middleware.
- Add `internal/server/today.go` sharing generation-matched Today table projection logic with `internal/activitycli/spend_today.go` and returning `serve.Envelope`.
- Add HTTP security, timeout (`504 query-timeout`), offline capability, and envelope tests in `internal/server/v1_test.go`.

### Task s3: Wire tokenbadger web and offline/snapshot modes onto internal/server

- **After:** s2
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `tokenbadger web` (`cmd/tokenbadger/web.go`) runs the unified `server.Handler` (`internal/server/server.go`) serving `web.Assets()` on default `127.0.0.1:8310` (honoring explicit `userCfg.Web.Port` overrides and requiring `--allow-non-loopback` for non-loopback binds).
  - **c2:** `tokenbadger web --offline`, `--snapshot <path>`, and `--ledger <path>` start in explicit `offline` capability mode with SSE, quota probing, and OpenRouter auto-sync unconditionally disabled and zero write/ingest side effects.
  - **c3:** `tokenbadger activity serve` (`internal/activitycli/main.go`) forwards to the converged server with a deprecation notice; `go test -timeout 120s ./cmd/tokenbadger -run "Test.*(Web|Envelope|Brief|Models|Cache|Projects|Coordination|Session|Costs)"` passes.

Scope:
- Rewire `runWeb` and `NewWebHandler` in `cmd/tokenbadger/web.go` to construct `server.Handler` (`internal/server/server.go`) with analytics/drill handlers, ledger reader, activity hub, quota snapshots, and `web.Assets()`.
- Add `--offline`, `--snapshot`, `--ledger`, `--listen`, and `--allow-non-loopback` flags to `tokenbadger web`, enforcing read-only startup and `mode: "offline"` capabilities when offline.
- Update `internal/activitycli/main.go` so `tokenbadger activity serve` delegates to the converged server configuration and emits a concise deprecation warning on stderr.

### Task s4: Build frontend design-system primitives, URL state, and capability-driven shell

- **After:** s1, s2
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `frontend/src/design-system/tokens.css`, `frontend/src/design-system/index.ts`, `frontend/src/urlState.ts`, `frontend/src/scrollRestore.ts`, `frontend/src/apiV1.ts`, `frontend/src/useEvents.ts`
- **Criteria:**
  - **c1:** `frontend/src/design-system/` provides semantic light/dark tokens (`tabular-nums` figures) and shared primitives (`KpiStrip`, `NumberExplain`, `ProvenanceLine`, `FreshnessStrip`, `ShareBar`, `Sparkline`, `DataTable`, `SurfaceState`) with Vitest unit tests.
  - **c2:** `frontend/src/urlState.ts` and `frontend/src/scrollRestore.ts` pass every golden vector in `internal/uistate/uistate_vectors.json` in Vitest, redirect legacy `#/*` routes (`#/brief` → `#/today`, etc.), and restore scope + scroll offset on Back/Forward.
  - **c3:** `frontend/src/apiV1.ts`, `frontend/src/useEvents.ts`, and the persistent global chrome in `frontend/src/App.tsx` (7-link left rail, Profile selector, Range presets + Custom ISO inputs, Scope chips, Freshness strip, copyable CLI/JSON link) adapt deterministically to `GET /api/v1/capabilities` (canceling superseded fetches via `AbortController`, preserving stale views on `504`, skipping SSE in offline mode), and `npm --prefix frontend run typecheck && npm --prefix frontend test` passes.

Scope:
- Create `frontend/src/design-system/` tokens and components implementing `PD` constants (8h floor, 1000-output-token small-session floor, top-8 + Other share bar, top-12 + `N more` Today fold, explicit `"unknown"` cell formatting) and `PE` hover/click `NumberExplain`.
- Implement `urlState.ts` + `urlState.test.ts` (importing `../../internal/uistate/uistate_vectors.json`) and `scrollRestore.ts` + `scrollRestore.test.ts`.
- Implement `apiV1.ts` (`serve.Envelope` parser, `AbortController`, `504` stale-preservation + retry) and `useEvents.ts` (typed `/api/v1/events` SSE with reconnect snapshot repair and 15s visibility-gated fallback poll; no-op in offline mode).
- Refactor `frontend/src/App.tsx` into the persistent converged shell hosting the left navigation rail and global scope header bar.

### Task s5: Implement Today landing view and upgrade Activity and Quota surfaces

- **After:** s3, s4
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `frontend/src/TodayView.tsx`, `frontend/src/TodayView.test.tsx`
- **Criteria:**
  - **c1:** `frontend/src/TodayView.tsx` (`#/today`, default landing) renders the single-line KPI strip (with `NumberExplain` blended actual/shadow breakdown), inline observed quota bars, side-by-side **By project** and **Billed & plan by model** tables with inline `ShareBar` and hourly `Sparkline` (stacking below `1100px`, clicking a project row sets global `project` scope), and the Brief recent events feed + clickable peak concurrency card (or `"Nothing unusual in this window."`).
  - **c2:** Activity view renders live SSE workspace/session/task tree in live mode and an explicit offline banner (`"Offline snapshot — live activity requires the daemon."`) with zero SSE attempts or spinners in offline mode.
  - **c3:** `frontend/src/QuotaView.tsx` uses design-system primitives to render read-only observed allowance windows (5h/weekly %, reset countdowns, extra-usage thresholds, freshness, recent observed edge timestamps) with zero speculative burn-rate projections (`ee69a9cb`/`PF`); `npm --prefix frontend test` passes.

Scope:
- Build `TodayView.tsx` consuming `GET /api/v1/today` and revalidating on `ledger_generation` SSE events.
- Upgrade Activity tree and `QuotaView.tsx` to `design-system` primitives and `/api/v1/` endpoints (`activity/snapshot`, `quota`, `quota/history`).
- Add Vitest coverage for Today (live, offline, empty window, unknown-rate models), Activity offline disclosure, and Quota observed-only invariants.

### Task s6: Port Projects, Models, Cache, Coordination, and Session detail into frontend/

- **After:** s3, s4
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `frontend/src/design-system/EChart.tsx`, `frontend/src/ProjectsView.tsx`, `frontend/src/ModelsView.tsx`, `frontend/src/CacheView.tsx`, `frontend/src/CoordinationView.tsx`, `frontend/src/SessionDetailView.tsx`
- **Criteria:**
  - **c1:** `frontend/package.json` adds tree-shaken `echarts` (importing only line, bar, tooltip, grid, markArea, legend modules) used strictly for multi-series charts on **Models** (stacked share trend Abs/%) and **Cache** (hit-rate trend with tag bands + total-vs-uncached split).
  - **c2:** All five analytics/drill surfaces (**Projects**, **Models**, **Cache**, **Coordination**, **Session detail** `#/sessions/:key`) reach functional parity with `docs/design/web-ui-redesign.md` §3 and §7: single canonical project totals, per-grain tok/s p50/p90 never pooling grains, counterfactual reprice with `"unknown"` for missing rates, separate provider flapping vs compaction prefix-break events, unified coordinator rollups + expandable run lane trees with unlinked worker disclosure, and vitals-only Session detail preserving prior scope & scroll on Back.
  - **c3:** Superseded ad-hoc CSS (`styles.css`, `coordinators.css`, `quota.css`) and replaced views (`UsageView.tsx`, `CoordinatorsView.tsx`) are removed; `npm --prefix frontend run lint && npm --prefix frontend run typecheck && npm --prefix frontend test && npm --prefix frontend run build` passes.

Scope:
- Install `echarts` in `frontend/package.json` and add a small tree-shaken wrapper under `frontend/src/design-system/EChart.tsx`.
- Implement `ProjectsView.tsx`, `ModelsView.tsx`, `CacheView.tsx`, `CoordinationView.tsx`, and `SessionDetailView.tsx` with companion `*.test.tsx` Vitest suites verifying CLI/JSON envelope parity, empty windows, unknown-rate `"unknown"` cells, non-pooled timing grains, and Back-button scroll/scope restoration.
- Remove replaced legacy frontend views and stylesheets once all tests pass on the converged surfaces.

### Task s7: Retire legacy static frontend, WebSocket hub, and duplicate server plumbing

- **After:** s5, s6
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `cmd/tokenbadger/web/static/`, `cmd/tokenbadger/web/embed.go`, `cmd/tokenbadger/websocket.go`, and obsolete static/WebSocket test files are deleted with zero remaining references in Go or `Justfile`.
  - **c2:** `cmd/tokenbadger/web_orphans_test.go` verifies every registered `/api/v1/*` route in `internal/server` has a consumer in `frontend/src/` or `docs/reference/internal-cli.md`.
  - **c3:** The embedded SPA bundle (`web/assets.go`) is rebuilt from `frontend/` via `npm --prefix frontend run build`, `go test -timeout 300s -p 1 ./cmd/... ./internal/... ./web/...` and `just test-frontend` pass, and `tokenbadger web --offline --ledger <path>` serves historical surfaces with zero SSE requests.

Scope:
- Delete `cmd/tokenbadger/web/static/`, `cmd/tokenbadger/web/embed.go`, `cmd/tokenbadger/websocket.go`, `cmd/tokenbadger/websocket_test.go`, `cmd/tokenbadger/websocket_subscribe_test.go`, and static-JS-only tests (`brief_static_test.go`, `coordination_static_test.go`, `session_static_test.go`, `contrast_test.go`, `web_chrome_test.go` where superseded by Vitest).
- Update `cmd/tokenbadger/web_orphans_test.go` and `Justfile` (`dev` recipe) for the converged server and Vite dev workflow.
- Rebuild the embedded SPA bundle (`npm --prefix frontend run build`) and run full Go + frontend verification.

### Task s8: Stamp web-ui-redesign.md BUILT and update roadmap.md

- **After:** s7
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `docs/design/web-ui-redesign.md` is updated to `stage: BUILT` with `OQ-UI1`–`OQ-UI6` marked `yes` in its Decision Ledger and Status updated to reflect shipped convergence.
  - **c2:** `roadmap.md` marks P2 #6 complete under Shipped today / P2.

Scope:
- Update `docs/design/web-ui-redesign.md` frontmatter (`stage: BUILT`), Status note, and Decision Ledger `Built` column.
- Update `roadmap.md` to record P2 #6 web dashboard & HTTP server convergence as shipped.

## Verification

- `go test -timeout 120s ./internal/uistate ./internal/serve ./internal/server ./internal/activitycli`
- `go test -timeout 300s -p 1 ./cmd/... ./internal/... ./web/...`
- `npm --prefix frontend run lint && npm --prefix frontend run typecheck && npm --prefix frontend test && npm --prefix frontend run build`
- `just check-ci`
