---
title: "Internal CLI and doctor — the measurement path the web no longer shows"
date: 2026-10-22
status: accepted
tags: [reference, cli, doctor, web, r6, quota, performance, redirects]
summary: "The retained data and diagnostic endpoints, the command that answers each retired web measurement surface, the permanent redirect map with its two-release notice window, and the --era flag's expiry. Measurement debugging is CLI/doctor only: no drawer, no #/operator, no #/cli page."
vantage:
  status-chip: true
---

# Internal CLI and doctor — the measurement path the web no longer shows

**Status:** CURRENT (R6, 2026-10-22). R6 retired seven web measurement routes
and kept every endpoint behind them: quota, edges, calibration regressions and
sources are answered by the commands below, not by a tab. This document is the
durable list the web notice points at (PA-R6-3); the decision and its story
checks are in the [R6 cleanup design](../design/ui/r6-cleanup.md).

Measurement debugging is **CLI/doctor only**. There is no operator drawer, no
`#/operator` route, and no `#/cli` page: the web notice names a command, and
this file is the reference for that command.

## 1. Commands by retired surface

One row per web surface R6 removed. The endpoint column is what an agent or a
script reads when a command's text output is not the right shape.

| Retired web surface | Command | Retained endpoints |
| :--- | :--- | :--- |
| Quota tab | `tokenbadger quota`, `tokenbadger quota status`, `tokenbadger doctor` | `/api/v1/quota/current`, `/api/v1/quota/analysis`, `/api/v1/quota/cache-lifetimes`, `/api/v1/quota/sources` |
| Edges tab | `tokenbadger quota`, `tokenbadger doctor` | `/api/v1/quota/edges`, `/api/v1/quota/correlate` |
| Calibration regressions | `tokenbadger performance`, `tokenbadger compare` | — (CLI only; canonical surface is `/api/v1/models`) |
| Sources tab + doctor | `tokenbadger sources`, `tokenbadger doctor` | `/api/v1/quota/sources`, `/api/v1/system/doctor` |
| Explore raw JSON (agents) | `tokenbadger breakdown`, `tokenbadger insights` | — (CLI only; canonical surface is `/api/v1/brief`, `/api/v1/projects/summary`) |
| Breakdown raw JSON (agents) | `tokenbadger breakdown` | — (CLI only; canonical surface is `/api/v1/sessions`) |
| Performance raw JSON (agents) | `tokenbadger performance` | — (CLI only; canonical surface is `/api/v1/models`) |

The story surfaces answer the same questions without a command: Brief (S1,
S10), Projects (S2), Models (S3, S4, S8-choice), Cache (S5, S8-flapping),
Coordination (S6), and the session drill (S7). A command above is for the raw
grain detail those surfaces deliberately do not render.

## 2. The retained endpoint contract

Every route `tokenbadger web` registers, the consumer that keeps it alive, and
what it answers. `TestEveryEndpointHasConsumer` asserts this table covers the
registrations: a route with no surface fetch must be named here, so a retired
panel cannot leave a dead endpoint behind.

| Endpoint | Consumer | Answers |
| :--- | :--- | :--- |
| `/healthz` | deployment liveness probe | `{"status":"ok","time":...}`; no data, never a number |
| `/api/v1/ws` | `app.js` delta stream | projected plan/repo/section deltas and section snapshots |
| `/api/v1/brief` | `#/brief`, `tokenbadger brief` | S1 events + window totals; S10 freshness |
| `/api/v1/projects/summary` | `#/projects`, `tokenbadger projects` | S2 canonical totals per project |
| `/api/v1/models` | `#/models`, `tokenbadger models` | S3 mix, S4 efficiency/waste, S8-choice provider panel |
| `/api/v1/cache` | `#/cache`, `tokenbadger cache` | S5 hit-rate trend, total-vs-uncached, savings, flapping |
| `/api/v1/coordination/rollups` | `#/coordination`, `tokenbadger coordination --view rollups` | S6 rollup strip + per-project share |
| `/api/v1/coordination/runs` | `#/coordination`, `tokenbadger coordination --view runs` | S6 per-run rows |
| `/api/v1/coordination/runs/{runKey}/lanes` | `#/coordination` lane expansion, `tokenbadger coordination --view lanes --run <runKey>` | one run's lanes |
| `/api/v1/sessions` | `#/sessions`, `tokenbadger session` | S7 ranked additive session list |
| `/api/v1/sessions/{sessionKey}` | `#/sessions/<key>`, `tokenbadger session --key <key>` | S7 one session's vitals |
| `/api/v1/quota/current` | `tokenbadger quota status`, `tokenbadger doctor` | live plan quota from durable state, zero tokens spent |
| `/api/v1/quota/analysis` | `tokenbadger quota`, `tokenbadger doctor` | plan health analysis over recorded edges |
| `/api/v1/quota/cache-lifetimes` | `tokenbadger quota`, `tokenbadger doctor` | empirical cache-lifetime estimates |
| `/api/v1/quota/edges` | `tokenbadger quota`, `tokenbadger doctor` | recorded quota transition edges |
| `/api/v1/quota/correlate` | `tokenbadger quota correlate` | edge correlation and empirical model weights |
| `/api/v1/quota/sources` | `tokenbadger sources`, `tokenbadger doctor` | recognized agent homes, hashed source keys |
| `/api/v1/system/doctor` | `tokenbadger doctor` | environment, service and quota diagnostics |
| `/api/v1/costs/price` | `tokenbadger report --show-cost` (parity) | priced rollup: actual, shadow, blended |
| `/api/v1/tags` | `tokenbadger tags add`, `tokenbadger tags list` | the append-only tag store's current records |

Every endpoint keeps its envelope: `data` plus `coverage`, `warnings`,
`matched`, `limited`, `sdk_limited`, `partial`, `as_of`, `scope`, `grain`, `n`,
`n_unit`, `rate_card_version`, `subscription_model_version`, `tag_scope`,
`stale` and `agent_link` ([URL grammar](web-url-state.md#7-endpoints)). An
unknown tag is a `400`, never all data; `range=last-seen` is a `400` because the
token is resolved in the browser. Partial evidence stays labeled partial.

## 3. The redirect map and the two-release notice window

The seven retired hashes redirect **permanently** onto a live surface. The
notice and the hit counter are the parts that expire (PA-R6-1): after two
landed releases that touch `web/static`, `legacyRedirect()` returns the target
with no notice, and the counter stops.

| Old hash | Target | Notice |
| :--- | :--- | :--- |
| `#/explore*` | `#/projects` | Explore moved to Projects. |
| `#/breakdown*` | `#/brief` | Breakdown moved to Brief. |
| `#/performance*` | `#/models` (`?view=providers` → `?panel=providers`, else `?panel=efficiency`) | Performance moved to Models; per-grain detail is `tokenbadger performance`. |
| `#/calibration*` | `#/models` | Calibration economics moved to Models; regressions are `tokenbadger performance` / `compare`. |
| `#/quota*` | `#/brief` | Quota is internal: `tokenbadger quota`, `tokenbadger doctor`. |
| `#/edges*` | `#/brief` | Edges are internal: `tokenbadger quota`, `tokenbadger doctor`. |
| `#/sources*` | `#/brief` | Sources are internal: `tokenbadger sources`, `tokenbadger doctor`. |
| unknown `#/*` | `#/brief` | That view moved; the retired views are listed in this file. |

`#/sessions/<key>` never redirects: the R5 session list and detail stay as a
route, and only their nav link is gone. A redirect target is always a live
`PAGES` entry or that drill route, never another redirect. Hits are counted
client-side in `localStorage['tb.legacyHits']` (`{from: count}`) and reviewed
before the silent phase (PA-R6-5); nothing is sent to a server. The redirect
policy and notice window are specified in the
[R6 cleanup design](../design/ui/r6-cleanup.md).

## 4. The `--era` expiry

`tokenbadger performance --era` has been **removed** (after its two-release
deprecation window): `runPerformance` in `cmd/tokenbadger/performance.go`
defines `flag.NewFlagSet("performance", flag.ContinueOnError)` without an
`--era` flag, so `fs.Parse(args)` rejects `--era` as an unknown flag and
returns exit 1 — never a silently ignored filter, because returning an
unfiltered report to a caller who asked for `era2` is a wrong number. `--tag`
(`cmd/tokenbadger/performance.go`) is the replacement: a routing era is owner
data and arrives as a tag, not a built-in constant.

`tokenbadger openrouter timing --era` and `tokenbadger quota correlate --era`
are **not** in scope: they keep their own contracts.

## 5. What must not be deleted

The data and the diagnostics outlive the tabs (design
[§6](../design/ui/r6-cleanup.md#6-what-must-not-be-deleted)): the
`quota_telemetry.jsonl` and `quota_edges.jsonl` logs, every endpoint in
[§2](#2-the-retained-endpoint-contract), `tokenbadger doctor`'s checks, and
every `coverage`/`warnings`/`matched`/`limited` field. Deleting a panel removes
a rendering, never evidence.
