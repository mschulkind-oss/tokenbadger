---
title: "Codex context compaction usage"
date: 2026-12-15
status: in-review
tags: [codex, compaction, accounting]
summary: "Recent session metadata shows small observed compaction token volume; failed summaries cost 20% of that volume."
---

# Codex context compaction usage

Metadata-only scan of mounted Pi session records for the current Codex subscription window, 2026-12-14T23:21:45.307068557Z through 2026-12-15T18:24Z. This starts at the observed weekly reset, not an established resubscription date. Counts use stored usage fields; they do not establish provider billing or quota weight. Session artifacts were deduplicated by path identity; response records by their stored identity or timestamp/model/token tuple, and compaction records by entry identity and timestamp. Two failed records one millisecond apart cannot be treated as two proven physical calls.

| Outcome | Records | Fallback model | Input (uncached) | Cache read | Output | Total |
|---|---:|---|---:|---:|---:|---:|
| Completed compaction | 18 | Astra 15, Sol 6.1 3 | 4,185,944 | 0 | 360,472 | 4,546,416 |
| Failed compaction | 5 | Astra 5 | 813,085 | 206,080 | 91,411 | 1,110,576 |
| Total reported | 23 | | 4,999,029 | 206,080 | 451,883 | 5,656,992 |

Comparable positive assistant records in the same scan: 17,674 calls, 1,285,531,471 tokens (49,613,966 uncached input, 1,231,497,111 cache read, 4,420,394 output). Compaction records therefore account for 0.35% of combined completed-assistant plus completed-compaction tokens and 0.10% of calls. Including failed usage gives 0.44%. A completed compaction averages 252,578 tokens versus 72,738 for an assistant record. Successful entries have no reported cached reads, making their full prompt fresh input.

| Completed model | Records | Tokens |
|---|---:|---:|
| gpt-6.3-astra | 15 | 3,680,367 |
| gpt-6.1-sol | 3 | 866,049 |

Limits: Codex supplies quota percentages, not itemized dollar bills. Token share is not a dollar cost, and converting these totals to quota points would require a validated workload model. The session model field identifies the fallback used; per-request gateway routing, retry attempt counts, aborted calls' billing and hidden telemetry are not established here. The failed records may contain retry-accounted usage; unknown is not zero. No prompts or raw response bodies were inspected. This is a point-in-time retained scan, not proof that no eligible records were pruned.

Next stop: verify TokenBadger report and ledger accounting includes these usage rows exactly once, keeps failed totals and unknown attempts distinct, and attributes them to the session's selected model without confusing them with assistant responses. Re-measure after a full quota window and compare with recent-only aggregate quota regression before attributing dollars or quota points.
