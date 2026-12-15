---
title: "OpenRouter three-stream reconciliation"
date: 2026-12-15
status: in-review
tags: [openrouter, accounting, reconciliation]
summary: "Provider analytics and Pi generations share exact IDs for most requests, with 200 provider-only rows and three small matched anomalies still unexplained."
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

Exact `responseId` matching against deduplicated Pi session records gives **1,477 exact ID matches**: 1,472 inside the query window and five created slightly after 18:00 whose provider rows were visible at query time. Within the 1,472 window matches:

- Provider and local fees agree within $0.000001 for 1,469 rows. Three differ, with maximum absolute difference $0.005231 and total difference $0.009026. These are not yet explained.
- Prompt plus cache, cached count and completion tokens are exact on 1,469 rows; cached tokens match on 1,471. Three rows have a token difference and need individual classification before claiming zero discrepancy.
- Session headers match for all 1,472 records.

**200 provider-only generations** remain, totaling 1,881,897 tokens and $0.061028: 173 belong to 1017, 27 to 1214. None carries a matching local session ID in the provider dimensions. Their provider mix is spread across 15 endpoints, with the largest group (Particle AI, 105) on 1017. Retained evidence cannot yet distinguish other clients, historical probes, missing local session files, or uninstrumented requests. They are **unattributed**, not presumed absent from Pi.

No successful local response ID inside the window lacks a provider row. There are 278 distinct IDs in a one-hour buffer after 18:00; 283 total outside the provider context (240 inside the extended provider data, 43 beyond), so the apparent session-only count depends on the fixed boundary. There are also 411 in-window Pi error/aborted turns without generation IDs (409 errors, 2 aborts), with zero recorded usage; these are failed turns, not successful requests.

## Transport cross-check

The frozen transport snapshot covers a small subset: 132 OpenRouter attempts in the window, **88 successes, 42 HTTP errors and 2 aborts**. All 88 successes match both a Pi response handle and a provider generation; prompt, completion, cache, total and cost agree exactly within $0.000001 (summed cost difference about $0.00000003). The 42 HTTP errors correspond to 429s previously observed in the 17:16–17:45 UTC burst. Another 63 transport successes are outside the provider window. The snapshot also contains 3,289 route-not-instrumented coverage-gap records, which are not additional requests.

## Freshness and remaining work

The deployed account sync is stale: `/ctx/tokenbadger/openrouter_sync.json` and its 10,915-generation log stop on 2026-10-13, while public endpoint monitoring remains current. The current source change addresses sanitized failure health, preserving prior data, and splitting truncated or over-31-day analytics ranges; it has not been deployed. Live scratch validation imported 46,854 historical generations from a 35-day range and 2,662 from a two-day range without touching the host durable store.

Next: classify the 200 provider-only rows and the three token/cost anomalies, verify the repaired sync against a bounded historical backfill, and deploy only through the owner/sysadmin rollout. These findings cover OpenRouter metered API usage only; subscription quotas are separate.
