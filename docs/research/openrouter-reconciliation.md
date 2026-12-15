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

Exact `responseId` matching against deduplicated Pi session records gives **1,477 exact ID matches**: 1,472 inside the query window and five created slightly after 18:00 whose provider rows were visible at query time. Successful matched calls agree exactly: 1,474/1,477 cost within $0.000001, prompt/completion/total exact on 1,474/1,477, cached exact on 1,476/1,477, and session headers agree for every matched row.

The three differences are all **provider-billed aborts with zero local usage**, not token-count or price drift on successful calls. All three are `stopReason=aborted`, error-bearing `code/tillr` subagent-session messages at 2026-12-15T17:32:56Z with zero local input/output/cache/cost. Provider analytics billed them $0.009026 total: one DeepInfra call ($0.001340; 157,647 prompt, 157,440 cached, 2,915 completion) and two Inferact calls ($0.005231 and $0.002455; 91,059 prompt, 1,747 completion on the first). One abort matches a retained transport attempt with HTTP 200, a response handle, aborted outcome, unavailable raw usage and `cost.absentReason=error_or_aborted`. These rows must remain visible as provider-billed work missing from local usage, not be forced into token equality.

**200 provider-only generations** remain, totaling 1,881,897 tokens and $0.061028: 173 belong to 1017, 27 to 1214. None matches a scanned local session header, transport handle or local session. They carry 54 distinct non-local session IDs: one `pi-`-prefixed 44-character session accounts for 99 Dec 14 generations, four use literal `none`, and 52 UUID-shaped sessions cover 97 Dec 15 generations. Their provider mix spans 15 endpoints, led by Particle AI 105, Relace 34 and Inferact 12. Retained evidence cannot distinguish another client/machine, missing Pi roots, uninstrumented calls or historical probes. They are **unattributed**, not presumed absent from Pi.

No successful local response ID inside the window lacks a provider row. There are 278 distinct IDs in a one-hour buffer after 18:00; 283 total outside the provider context (240 inside the extended provider data, 43 beyond), so the apparent session-only count depends on the fixed boundary. There are also 411 in-window Pi error/aborted turns without generation IDs (409 errors, 2 aborts), with zero recorded usage; these are failed turns, not successful requests.

## Transport cross-check

The frozen transport snapshot covers a small subset: 132 OpenRouter attempts in the window, **88 successes, 42 HTTP errors and 2 aborts**. All 88 successes match both a Pi response handle and a provider generation; prompt, completion, cache, total and cost agree exactly within $0.000001 (summed cost difference about $0.00000003). The 42 HTTP errors correspond to 429s previously observed in the 17:16–17:45 UTC burst. Another 63 transport successes are outside the provider window. The snapshot also contains 3,289 route-not-instrumented coverage-gap records, which are not additional requests.

## Freshness and remaining work

The deployed account sync is stale: `/ctx/tokenbadger/openrouter_sync.json` and its 10,915-generation log stop on 2026-10-13, while public endpoint monitoring remains current. The repaired source now handles sanitized failure health, preserves prior data, splits truncated and over-31-day ranges, and queries three valid pairwise dimensions (the prior four-dimension request was rejected with HTTP 400 every run). It validates identical ID sets and agreeing metrics before joining, and session reconciliation now uses exact generation IDs only rather than heuristics that could pair provider-only rows with unrelated local failures. Live scratch validation with the pairwise path imported 2,751 generations for Dec 14–15 without touching the host durable store; a 35-day range had already imported 46,854 before this last query-shape change. Not deployed.

Next: attribute the 200 provider-only rows using other-client logs or metadata, compare the repaired sync against this independent snapshot through owner/sysadmin rollout, and preserve the abort distinction in reports. These findings cover OpenRouter metered API usage only; subscription quotas are separate.
