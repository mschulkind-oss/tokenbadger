---
title: "Internal CLI and doctor — the measurement path the web no longer shows"
date: 2026-10-22
status: accepted
tags: [reference, cli, doctor, web, r6, quota, performance, redirects]
summary: "The retained data and diagnostic endpoints, the CLI command that answers each excluded web measurement surface, the permanent redirect map with its two-release notice window, and the --era flag contract."
vantage:
  status-chip: true
---

# Internal CLI and doctor — the measurement path the web no longer shows

**Status:** CURRENT (2026-10-22). Under `R6` (the web cleanup specification in
[the R6 cleanup design](../design/ui/r6-cleanup.md#1-disposition-table-per-existing-tabwidget)),
the web UI excludes seven internal measurement views while keeping every API
endpoint behind them: quota, quota transition edges (observed quota-state
transitions recorded in `quota_edges.jsonl`), calibration regressions (changes
in empirical token-rate calibration across timing grains), and sources are
answered by the CLI commands below rather than a web tab. This document is the
durable list the web notice points at (provisional acceptance decision
`PA-R6-3` in [the R6 cleanup design](../design/ui/r6-cleanup.md#implementation-note-as-built)).

Measurement debugging is **CLI/doctor only**. Running
`rg -n 'operator|#/cli' frontend/src/` returns zero matches (exit 1),
confirming there is no operator drawer, no `#/operator` route, and no `#/cli`
page: the web notice names a command, and this file is the reference for that
command.

## 1. Commands by excluded surface

One row per internal measurement surface excluded from the web UI under
[R6](../design/ui/r6-cleanup.md#1-disposition-table-per-existing-tabwidget).
The endpoint column is what an agent or a script reads when a command's text
output is not the right shape.

| Excluded web surface | Command | Retained endpoints |
| :--- | :--- | :--- |
| Quota tab | `tokenbadger quota`, `tokenbadger quota status`, `tokenbadger doctor` | `/api/v1/quota/current`, `/api/v1/quota/analysis`, `/api/v1/quota/cache-lifetimes`, `/api/v1/quota/sources` |
| Edges tab | `tokenbadger quota`, `tokenbadger doctor` | `/api/v1/quota/edges`, `/api/v1/quota/correlate` |
| Calibration regressions | `tokenbadger performance`, `tokenbadger compare` | — (CLI only; canonical surface is `/api/v1/models`) |
| Sources tab + doctor | `tokenbadger sources`, `tokenbadger doctor` | `/api/v1/quota/sources`, `/api/v1/system/doctor` |
| Explore raw JSON (agents) | `tokenbadger breakdown`, `tokenbadger insights` | — (CLI only; canonical surface is `/api/v1/brief`, `/api/v1/projects/summary`) |
| Breakdown raw JSON (agents) | `tokenbadger breakdown` | — (CLI only; canonical surface is `/api/v1/sessions`) |
| Performance raw JSON (agents) | `tokenbadger performance` | — (CLI only; canonical surface is `/api/v1/models`) |

The story surfaces defined in
[the experienced-user stories](web-experienced-user.md#five-surfaces-and-shared-session-drill)
(`S1`–`S10`, the numbered user stories in that specification) answer the same
questions without a command: Brief (`S1` recent window, `S10` trust/freshness),
Projects (`S2` project totals), Models (`S3` model mix, `S4`
efficiency/waste, `S8-choice` provider choice), Cache (`S5` hit-rate/savings,
`S8-flapping` instability), Coordination (`S6` rollups/runs), and the session
drill (`S7` session vitals). A command above provides the raw timing-grain
detail (client/server measurement boundaries such as `sdk`, `tokstats`, and
`or-upstream`, defined in [performance analytics](performance-analytics.md))
that those surfaces omit.

## 2. The retained endpoint contract

Every route `tokenbadger web` registers, the consumer that keeps it alive, and
what it answers. `TestEveryEndpointHasConsumer` in
`cmd/tokenbadger/web_orphans_test.go` asserts this table covers the
registrations: a route with no surface fetch must be named here, so an excluded
panel cannot leave a dead endpoint behind. Story IDs (`S1`–`S10`) refer to
[the experienced-user stories](web-experienced-user.md#five-surfaces-and-shared-session-drill).

| Endpoint | Consumer | Answers |
| :--- | :--- | :--- |
| `/healthz`, `/api/v1/health` | deployment liveness probe | `ServeHTTP` (`case "/api/health", "/healthz":` in `internal/server/server.go`) writes `{"status":"ok","build":...}`; `v1Health` (`internal/server/v1.go`) wraps `Status: "ok"`, `Mode`, and `Build` via `serve.Build` |
| `/api/v1/brief` | `#/brief`, `tokenbadger brief` | `S1` events + window totals; `S10` freshness |
| `/api/v1/projects/summary` | `#/projects`, `tokenbadger projects` | `S2` canonical totals per project |
| `/api/v1/models` | `#/models`, `tokenbadger models` | `S3` mix, `S4` efficiency/waste, `S8-choice` provider panel |
| `/api/v1/cache` | `#/cache`, `tokenbadger cache` | `S5` hit-rate trend, total-vs-uncached, savings, `S8-flapping` |
| `/api/v1/coordination/rollups` | `#/coordination`, `tokenbadger coordination --view rollups` | `S6` rollup strip + per-project share |
| `/api/v1/coordination/runs` | `#/coordination`, `tokenbadger coordination --view runs` | `S6` per-run rows |
| `/api/v1/coordination/runs/{runKey}/lanes` | `#/coordination` lane expansion, `tokenbadger coordination --view lanes --run <runKey>` | one run's lanes |
| `/api/v1/sessions` | `#/sessions`, `tokenbadger session` | `S7` ranked additive session list |
| `/api/v1/sessions/{sessionKey}` | `#/sessions/<key>`, `tokenbadger session --key <key>` | `S7` one session's vitals |
| `/api/v1/quota/current` | `tokenbadger quota status`, `tokenbadger doctor` | live plan quota from durable state, zero tokens spent |
| `/api/v1/quota/analysis` | `tokenbadger quota`, `tokenbadger doctor` | plan health analysis over recorded quota transition edges |
| `/api/v1/quota/cache-lifetimes` | `tokenbadger quota`, `tokenbadger doctor` | empirical cache-lifetime estimates |
| `/api/v1/quota/edges` | `tokenbadger quota`, `tokenbadger doctor` | recorded quota transition edges |
| `/api/v1/quota/correlate` | `tokenbadger quota correlate` | edge correlation and empirical model weights |
| `/api/v1/quota/sources` | `tokenbadger sources`, `tokenbadger doctor` | recognized agent homes, hashed source keys |
| `/api/v1/system/doctor` | `tokenbadger doctor` | environment, service and quota diagnostics |
| `/api/v1/costs/price` | `tokenbadger report --show-cost` (parity) | priced rollup: `actual` (billed provider cost), `shadow` (counterfactual rate-card cost), and `blended` (actual where recorded, shadow otherwise), defined in [the price model](price-model.md#principles-and-invariants) |
| `/api/v1/tags` | `tokenbadger tags add`, `tokenbadger tags list` | the append-only tag store's current records |
| `/api/v1/explore/*` | `tokenbadger breakdown`, `tokenbadger insights` (agent parity) | retained explore breakdown and insights payloads |
| `/api/v1/performance/*` | `tokenbadger performance` (agent parity) | retained speed, context, time to first token (`TTFT`, elapsed time from request start to first output token in [performance analytics](performance-analytics.md)), and provider matrix payloads |

Every endpoint keeps its envelope: `data` plus `coverage`, `warnings`,
`matched`, `limited`, `sdk_limited`, `partial`, `as_of`, `scope`, `grain`, `n`,
`n_unit`, `rate_card_version`, `subscription_model_version`, `tag_scope`,
`stale` and `agent_link` ([URL grammar](web-url-state.md#7-endpoints)). An
unknown tag returns HTTP `400 Bad Request` rather than all data, and
`range=last-seen` returns HTTP `400 Bad Request` because the token is resolved
in the browser ([URL grammar](web-url-state.md#7-endpoints)). Partial evidence
stays labeled partial.

## 3. The redirect map and the two-release notice window

The seven legacy hashes redirect **permanently** onto a live surface. The
notice and the hit counter are the parts that expire (provisional acceptance
decision `PA-R6-1` in
[the R6 cleanup design](../design/ui/r6-cleanup.md#implementation-note-as-built)):
after two landed releases that touch the frontend, `legacyRedirect()` in
`frontend/src/urlState.ts` returns the target with no notice, and the counter
stops.

| Old hash | Target | Notice |
| :--- | :--- | :--- |
| `#/explore*` | `#/projects` | Explore moved to Projects. |
| `#/breakdown*` | `#/brief` | Breakdown moved to Brief. |
| `#/performance*` | `#/models` (`?view=providers` → `?panel=providers`, else `?panel=efficiency`) | Performance moved to Models; per-grain detail is `tokenbadger performance`. |
| `#/calibration*` | `#/models` | Calibration economics moved to Models; regressions are `tokenbadger performance` / `compare`. |
| `#/quota*` | `#/brief` | Quota is internal: `tokenbadger quota`, `tokenbadger doctor`. |
| `#/edges*` | `#/brief` | Edges are internal: `tokenbadger quota`, `tokenbadger doctor`. |
| `#/sources*` | `#/brief` | Sources are internal: `tokenbadger sources`, `tokenbadger doctor`. |
| unknown `#/*` | `#/brief` | That view moved; the excluded views are listed in this file. |

`#/sessions/<key>` routes directly to session detail: `rg -n 'sessions' frontend/src/App.tsx`
matches `case "sessions":` in route rendering, while `rg -n -A 25 'const NAV_GROUPS' frontend/src/App.tsx`
lists only `today`, `activity`, `quota`, `projects`, `models`, `cache`, and
`coordination` (confirming `"sessions"` is absent from the nav links). A
redirect target in `legacyRedirect` (`frontend/src/urlState.ts`) is always a
`CONVERGED_PAGES` entry (`CONVERGED_PAGES` in `frontend/src/urlState.ts`) or
that drill route, never another redirect. Hits are counted client-side in
`localStorage['tb.legacyHits']` (`{from: count}`) by `recordLegacyHit` in
`frontend/src/urlState.ts` (provisional acceptance decision `PA-R6-5` in
[the R6 cleanup design](../design/ui/r6-cleanup.md#implementation-note-as-built));
`rg -n 'legacyHits' frontend/src/` returns only
`storage.getItem("tb.legacyHits")` and `storage.setItem("tb.legacyHits", ...)`
in `frontend/src/urlState.ts`, confirming no server request sends
`tb.legacyHits`.

## 4. The `--era` flag contract

`tokenbadger performance` does not accept `--era`:
`rg -n 'fs\.(String|Bool|Int)' cmd/tokenbadger/performance.go` lists all 14
registered flags in `runPerformance` (`cmd/tokenbadger/performance.go`) and
contains no `"era"` flag, so `fs.Parse(args)` returns a flag parse error (exit
1) when `--era` is passed instead of silently ignoring an unknown filter (which
would return an unfiltered report to a caller who asked for a routing era tag
such as `era2`, defined in [provider routing eras](provider-routing-eras.md)).
`--tag` is the replacement: a routing era is owner data and arrives as a tag,
not a built-in constant.

`tokenbadger openrouter timing --era` (`runOpenRouterTiming` in
`cmd/tokenbadger/openrouter.go`: `fs.String("era", "era2", ...)`) and
`tokenbadger quota correlate --era` (`runQuotaCorrelate` in
`cmd/tokenbadger/quota.go`: `fs.String("era", "", ...)`) keep their own
`--era` flag contracts.

## 5. What must not be deleted

The data and the diagnostics outlive the tabs (design
[§6](../design/ui/r6-cleanup.md#6-what-must-not-be-deleted)): the
`quota_telemetry.jsonl` and `quota_edges.jsonl` logs, every endpoint in
[§2](#2-the-retained-endpoint-contract), `tokenbadger doctor`'s checks, and
every `coverage`/`warnings`/`matched`/`limited` field. Deleting a panel removes
a rendering, never evidence.
