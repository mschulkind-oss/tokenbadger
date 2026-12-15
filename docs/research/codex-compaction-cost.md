---
title: "Codex context compaction usage"
date: 2026-12-15
status: in-review
tags: [codex, compaction, accounting]
summary: "All known Pi homes roughly double prior compaction coverage; compaction remains under 0.5% of current-era tokens but is not priced separately."
---

# Codex context compaction usage

Metadata-only scan of mounted Pi session and workflow records for the current Codex subscription window, 2026-12-14T23:21:45.307068557Z through 2026-12-15T18:24Z. This starts at the observed weekly reset, not an established resubscription date. The earlier version of this note omitted `/ctx/.dotfiles/.yolo/unified-home/.pi`; that home adds 1,623 assistant responses, 285.1M assistant tokens, and five completed compactions. `audit.py`'s original scan remains reproducible for its narrower scope only.

| Outcome | Records | Reported tokens |
|---|---:|---:|
| Completed compaction | 23 | 5,672,695 |
| Failed compaction | 5 | 1,110,576 |
| Total reported | 28 | 6,783,271 |

Failed records break down into 813,085 uncached input, 206,080 cache reads and 91,411 output tokens.

The completed rows comprise Astra 15 records / 3,680,367 tokens and Sol 6.1 8 records / 1,992,328 tokens. The five failed records identify Astra fallback. Record counts are stored entries: failed records include two one millisecond apart (07:26:30.720Z and .721Z, 449,384 combined), so physical attempt count is uncertain. Failed usage may reflect provider-reported retry accounting; it is not proof of billing.

Comparable positive assistant records total **19,297 responses and 1,570,583,050 tokens**. Completed compactions are **0.36%** of assistant-plus-compaction tokens; including failed records gives **0.43%**. Completed compactions average 246,639 tokens each versus 81,390 for assistant records. Successful entries report no cached reads, so their prompt was reported as fresh input.

Limits: Codex supplies quota percentages, not itemized dollar bills. Token share is not a dollar cost. Converting to quota points requires a workload model that this single partial window cannot validate. Per-request gateway routing, retry count, failed-call billing and unrecorded traffic remain unknown. This is a point-in-time retained scan, not proof of complete historical capture. See [the historical evidence audit](./codex-history-quality.md) for discovery, quota regression and transport limitations.
