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
checks are in the [R6 cleanup design](../design/ui/r6-cleanup.md) and its
[implementation plan](../design/ui/r6-cleanup-plan.md).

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
| Calibration regressions | `tokenbadger performance`, `tokenbadger compare` | `/api/v1/performance/speed`, `/api/v1/performance/context`, `/api/v1/performance/ttft`, `/api/v1/performance/providers`, `/api/v1/performance/matrix` |
| Sources tab + doctor | `tokenbadger sources`, `tokenbadger doctor` | `/api/v1/quota/sources`, `/api/v1/system/doctor` |
| Explore raw JSON (agents) | `tokenbadger breakdown`, `tokenbadger insights` | `/api/v1/explore/breakdown`, `/api/v1/explore/buckets`, `/api/v1/explore/detail`, `/api/v1/explore/insights`, legacy `/api/v1/sessions/time-breakdown`, `/api/v1/sessions/time-increment-detail` |
| Breakdown raw JSON (agents) | `tokenbadger breakdown` | legacy `/api/v1/sessions/summary`, `/api/v1/sessions/query`, `/api/v1/sessions/repo` |
| Performance raw JSON (agents) | `tokenbadger performance` | the five `/api/v1/performance/` slices above |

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
| `/api/v1/sessions/summary` | legacy agent JSON contract | pre-R0 session summary; `tokenbadger session` covers the same rows |
| `/api/v1/sessions/query` | legacy agent JSON contract | pre-R0 filtered session query |
| `/api/v1/sessions/repo` | legacy agent JSON contract | pre-R0 per-repo session table |
| `/api/v1/sessions/time-breakdown` | `tokenbadger breakdown` | pre-R0 time buckets, one dimension split |
| `/api/v1/sessions/time-increment-detail` | `tokenbadger breakdown` | pre-R0 detail for one bucket |
| `/api/v1/explore/breakdown` | `tokenbadger breakdown` | period buckets with a per-bucket dimension split |
| `/api/v1/explore/buckets` | `tokenbadger breakdown` | bucket list for a period/dimension |
| `/api/v1/explore/detail` | `tokenbadger breakdown` | filtered detail rows behind one bucket |
| `/api/v1/explore/insights` | `tokenbadger insights` | top drivers, mix shift, anomaly days, expensive sessions |
| `/api/v1/performance/speed` | `tokenbadger performance --section speed` | per-model × provider completion p50/p90 |
| `/api/v1/performance/context` | `tokenbadger performance --section context` | context bins + prefill-tax regression |
| `/api/v1/performance/ttft` | `tokenbadger performance --section ttft` | first-content vs generation decomposition |
| `/api/v1/performance/providers` | `tokenbadger performance --section providers` | upstream share, switching, adherence |
| `/api/v1/performance/matrix` | `tokenbadger performance --section matrix` | cross-provider matrix cells |
| `/api/v1/quota/current` | `tokenbadger quota status`, `tokenbadger doctor` | live plan quota, zero tokens spent |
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
before the silent phase (PA-R6-5); nothing is sent to a server. The parameter
forwarding and dropped-parameter lists are in the
[plan's §3.1](../design/ui/r6-cleanup-plan.md#31-the-redirect-map-permanent-and-the-notice-window-two-releases).

## 4. The `--era` expiry

`tokenbadger performance --era era1|era2|all` is **deprecated**. It keeps
working for the same two-release window and names its expiry on stderr on every
accepted use (PA-R6-4):

```text
tokenbadger: --era is deprecated and expires in 2 releases; use --tag
```

The window is `eraFlagReleases` in `cmd/tokenbadger/performance.go`; it
decrements once per landed release that touches the flag. At zero the flag is
removed, and an explicit `--era` becomes a usage error (the help text plus exit
1) — never a silently ignored filter, because returning an unfiltered report to
a caller who asked for era2 is a wrong number. `--tag` is the replacement: a
routing era is owner data and arrives as a tag, not a built-in constant.

`tokenbadger openrouter timing --era` is **not** in scope: it selects the
provider switching view, not the retired web control, and keeps its own
contract.

## 5. What must not be deleted

The data and the diagnostics outlive the tabs (design
[§6](../design/ui/r6-cleanup.md#6-what-must-not-be-deleted)): the
`quota_telemetry.jsonl` and `quota_edges.jsonl` logs, every endpoint in
[§2](#2-the-retained-endpoint-contract), `tokenbadger doctor`'s checks, and
every `coverage`/`warnings`/`matched`/`limited` field. Deleting a panel removes
a rendering, never evidence.
