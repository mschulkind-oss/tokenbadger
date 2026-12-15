---
title: "OpenRouter three-stream reconciliation"
date: 2026-12-15
status: in-review
tags: [openrouter, accounting, reconciliation]
summary: "Provider analytics and Pi generations share exact IDs for most requests; 97 of 200 provider-only rows trace to prior local headless smoke probes, leaving 103 Dec 14 rows unattributed alongside three small matched anomalies."
---

# OpenRouter three-stream reconciliation

Fixed UTC window: 2026-12-14T00:00Z through 2026-12-15T18:00Z. Provider evidence is OpenRouter management analytics queried read-only on December 15; local evidence is mounted Pi session metadata and the frozen 19-file transport snapshot. No paid inference was made and no raw IDs, prompts or credentials are reproduced here.

## Provider canonical totals

Three separate analytics queries used the same generation IDs grouped by model, provider and session. Each returned the same 1,677 unique IDs with no conflicts; summing all dimensions without canonicalizing them would overcount by 3×.

| Release | Generations | Prompt tokens | Cached tokens | Completion tokens | Cost USD |
|---|---:|---:|---:|---:|---:|
| 1017 | 248 | 13,019,882 | 12,262,912 | 60,297 | 0.123426 |
| 1214 | 1,429 | 110,145,505 | 104,640,504 | 1,049,725 | 1.286738 |
| **Total** | **1,677** | **123,165,387** | **116,903,416** | **1,110,022** | **1.410164** |

Prompt plus completion equals total tokens for every canonical row, and the two day totals reconcile to the provider queries.

## Session match

Exact `responseId` matching against deduplicated Pi session records gives **1,477 exact ID matches**: 1,472 inside the query window and five created slightly after 18:00 whose provider rows were visible at query time. Successful matched calls agree exactly: 1,474/1,477 cost within $0.000001, prompt/completion/total exact on 1,474/1,477, cached exact on 1,476/1,477, and session headers agree for every matched row.

The three differences are all **provider-billed aborts with zero local usage**, not token-count or price drift on successful calls. All three are `stopReason=aborted`, error-bearing `code/tillr` subagent-session messages at 2026-12-15T17:32:56Z with zero local input/output/cache/cost. Provider analytics billed them $0.009026 total: one DeepInfra call ($0.001340; 157,647 prompt, 157,440 cached, 2,915 completion) and two Inferact calls ($0.005231 and $0.002455; 91,059 prompt, 1,747 completion on the first). One abort matches a retained transport attempt with HTTP 200, a response handle, aborted outcome, unavailable raw usage and `cost.absentReason=error_or_aborted`. These rows must remain visible as provider-billed work missing from local usage, not be forced into token equality.

**200 provider-only generations** remain, totaling 1,881,897 tokens and $0.061028: 173 belong to 1017, 27 to 1214. None matches a scanned local session header, transport handle or local session. They carry 54 distinct non-local session IDs: one `pi-`-prefixed 44-character session accounts for 99 Dec 14 generations, four use literal `none`, and 52 UUID-shaped sessions cover 97 Dec 15 generations. Their provider mix spans 15 endpoints, led by Particle AI 105, Relace 34 and Inferact 12.

A follow-up metadata pass (aggregate evidence only, no raw IDs) resolved the split:

- **97 generations (52 UUIDv7 sessions, Dec 15, $0.031149, 921,702 tokens) are prior local headless Pi smoke/probe runs.** 51 of the 52 session IDs match local Pi perf logs under the unified home's `agent/logs`, all one-shot `mode=json` processes in a 07:35–08:08 UTC wave on Dec 15; most loaded debug smoke extensions since removed. Their session-creation timestamps line up with the probe wave and prompt tokens cluster tightly around a fixed probe shape. None left a session transcript, consistent with ephemeral headless runs. **1 session is unlogged** (no perf log) but its timing, provider, model and token shape fit the same probe window; it cannot be proven from a log. These rows are **attributed to prior local smoke probes**, not another client.
- **103 generations remain unattributed, all Dec 14** ($0.029879, 960,195 tokens): 99 under one `pi-`-prefixed 44-character session and 4 with literal `none`. No mounted session header, transport handle, perf log, or bounded metadata scan references the `pi-` session format or the `none` calls. The runtime profile matches the local Dec 14 Pi client (`node/v24.21.0`, `flex`, Particle AI), so it is Pi-client traffic, but retained evidence cannot distinguish a deleted/unscanned Pi transcript, another unmounted home/machine, or a one-off sessionless Pi call. They remain **unattributed**, not presumed absent from Pi or attributed to another client.

No successful local response ID inside the window lacks a provider row. There are 278 distinct IDs in a one-hour buffer after 18:00; 283 total outside the provider context (240 inside the extended provider data, 43 beyond), so the apparent session-only count depends on the fixed boundary. There are also 411 in-window Pi error/aborted turns without generation IDs (409 errors, 2 aborts), with zero recorded usage; these are failed turns, not successful requests.

## Transport cross-check

The frozen transport snapshot covers a small subset: 132 OpenRouter attempts in the window, **88 successes, 42 HTTP errors and 2 aborts**. All 88 successes match both a Pi response handle and a provider generation; prompt, completion, cache, total and cost agree exactly within $0.000001 (summed cost difference about $0.00000003). The 42 HTTP errors correspond to 429s previously observed in the 17:16–17:45 UTC burst. Another 63 transport successes are outside the provider window. The snapshot also contains 3,289 route-not-instrumented coverage-gap records, which are not additional requests.

## Freshness and remaining work

The deployed account sync is stale and currently blocked: `/ctx/tokenbadger/openrouter_sync.json` shows `status: "error"`, `last_error_category: "auth"`, `last_error_component: "analytics"` on the 2026-12-15 ~19:49 UTC auto-sync attempt, while `last_success_at` and its 10,915-generation log stop on 2026-10-13 (~63 days stale). Public endpoint monitoring remains current. Prior data and summary were preserved by the failure path; the failed attempt did not modify the generation log.

- **Blocked on owner/sysadmin provisioning:** the service environment is most likely missing a management-capable key, so management-only `/activity` and `/analytics/query` authenticate with the inference key (or the key lacks analytics permission / was rotated) and return 401/403. Remediation: provision a valid OpenRouter **management key with analytics access**, expose it to the user service as `OPENROUTER_MANAGEMENT_KEY` through the unit's env file or host credential grant without printing it, restart the unit, and confirm `tokenbadger doctor` reports management-key provenance and the next sync clears the auth error and advances past 10,915 generations. The status file cannot distinguish 401 from 403 or missing vs. revoked/insufficient permission.
- **Source hardening is pending in review lanes, not deployed:** repaired source in those lanes handles sanitized failure health, preserves prior data, splits truncated and over-31-day ranges, queries three valid pairwise dimensions (the prior four-dimension request was rejected with HTTP 400 every run), validates identical ID sets and agreeing metrics before joining, and reconciles sessions by exact generation ID only rather than heuristics that could pair provider-only rows with unrelated local failures. Audit findings also flag that a missing management key is misclassified as `auth` rather than `missing_key`, that earlier component failures are dropped when analytics fails, and that auto-sync forces reconciliation and ignores caller cancellation; those fixes are pending, not live. Live scratch validation with the pairwise path imported 2,751 generations for Dec 14–15 without touching the host durable store; a 35-day range had already imported 46,854 before the last query-shape change. None of this is merged or deployed.

Next: provision the management key so deployed sync recovers, land and deploy the pending source hardening through review, obtain other-machine or host Pi logs to attribute the remaining 103 Dec 14 rows, compare the repaired sync against this independent snapshot after rollout, and preserve the abort distinction in reports. These findings cover OpenRouter metered API usage only; subscription quotas are separate.
