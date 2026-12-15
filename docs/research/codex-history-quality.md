---
title: "Current-era Codex evidence quality"
date: 2026-12-15
status: in-review
tags: [codex, accounting, quota, transport]
summary: "All-home discovery fixes an 18% token gap; historical reconciliation is useful for an aggregate estimate but cannot price models or prove transport coverage."
---

# Current-era Codex evidence quality

Metadata-only audits of mounted Pi sessions, workflow runs, subagent artifacts, transport diagnostics and quota edges. Window starts at the observed weekly reset, 2026-12-14T23:21:45.307068557Z. Cutoff for the quota fit was 18:24 UTC; the historical inventory extended through 19:03 UTC. No provider calls were made.

## Discovery and deduplication

The prior scan omitted `/ctx/.dotfiles/.yolo/unified-home/.pi`. It contains 1,623 unique current-era Codex responses and **285.1M tokens (18.2% of all-home tokens)**, plus five completed compactions. The corrected discovery includes host `.pi`, that top-level hidden `.yolo` home, and all `code`/`projects` `.yolo` homes. Device/inode deduplication removes 22 duplicate session files and 73 duplicate artifact paths; bind-mounted copies of the same store are not added.

Through 19:03 UTC, 835 shared session/workflow files contain **19,378 unique successful Codex responses, 1,578,302,018 tokens**. Workflow-child sessions account for 13,221 responses and 590,587,962 tokens. Subagent transcript artifacts duplicate all 13,221 workflow responses; files alone are not extra requests. All successful rows have response IDs, integer usage fields and exact raw-to-normalized input/cache/output/total agreement. This checks local interpretation, not independent request coverage.

There are also 64 failed assistant turns with no recorded usage (32 errors, 32 aborted) and 5 failed compactions. Compaction findings are in [the compaction audit](./codex-compaction-cost.md).

## Quota regression

A token-to-quota observation needs both a quota change and attributable tokens in that interval. The current weekly window has 98 successive +1-point edges ending at 98% (18:18:33Z); no reset or multi-point jump occurs inside it. The 89→90 gap spans 07:40–16:30 UTC with no session responses for 477.7 minutes after 08:32. Polling continued, so the plateau is not caused by a stopped collector. Integer rounding or delayed counter reflection cannot be distinguished from these records.

Within the 98 edge windows, all-home assistant usage is 1,569,876,287 tokens: **16.019M tokens per quota point**. Adding completed compaction gives 16.077M; adding failed records gives 16.088M. The prior main-stores-only estimate was 13.115M. Chronological holdouts on the all-home aggregate have errors of −5.0% (first half→second half), +0.9% (first 60→remaining 38) and +10.1% (pre-gap→post-gap); expanding 10-edge blocks still range from −19.5% to +19.2%. This is a descriptive estimate for one partial window, not a contractual constant.

All homes are assumed to belong to the same subscription; account identity was not inspected. If the dotfiles home belongs elsewhere, the main-stores-only sensitivity is the relevant one.

Model exchange rates are not defensible. A full-window diagnostic gives Astra 0.0646 and Sol 6.1 0.0430 quota %/M tokens (ratio about 1.50, 95% CI 0.91–2.10, assuming a stationary model), but a chronological block gives 0.73 and minor-model coefficients flip sign. Model-based holdout underpredicts the second half by 17.8%, worse than the aggregate. Cache/fresh/output coefficients are collinear and unstable; compaction is too small and its fallback model is not proof of per-request pricing. Report the aggregate estimate and keep per-model claims unresolved until a fuller window validates them.

## Transport and auxiliary limits

Only **1,589 of 19,378 session successes (8.2%)** have retained transport attempts. The snapshot of 19 transport files contains 1,943 successful generation attempts (all 1,589 assistant successes match a unique session token/workspace/model vector; the rest are recap, unspecified and compaction auxiliary). There are 1,948 `route_not_instrumented` gap records, not additional requests. Transport diagnostics are an independent subset, not a denominator for missing consumption.

Retention is actively deleting evidence. Two files present in the 18:56 snapshot had disappeared by 19:03, including 643 era successes preserved only because the snapshot copied them first. Files rotated before that freeze are unrecoverable. For durable accounting, do not rely on this diagnostic recorder; the separate receipt contract remains required.

Auxiliary streams are separate: 18 session-name calls (5,839 tokens), 414 recap-usage rows without token counts, and host automode provider-null messages (261 messages, 2.58M tokens, no response IDs). Branch summaries: none retained. Do not add these to ordinary assistant totals or treat absent provider fields as zero-cost.

## Immediate conclusions

1. Old Codex totals and the earlier compaction note were incomplete. Use all-home discovery with explicit roots and dedupe rules.
2. **16.02M tokens/quota point** is the best current aggregate point estimate, with the chronological and discovery caveats above.
3. Do not publish Astra/Sol pricing ratios or fresh/cache/output weights from this window.
4. Preserve content-free metadata before rotation; report transport coverage but never infer missing consumption directly from it.
5. Keep compaction, failed calls, auxiliary calls and ordinary responses distinct; report unknown physical attempt counts where records can overlap.
