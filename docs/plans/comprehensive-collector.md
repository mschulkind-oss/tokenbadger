---
title: "Comprehensive collector implementation"
status: accepted
date: 2026-10-03
summary: "Implementation contract and completed tasks, grounded in the audited stores."
---

# Comprehensive collector implementation

## Decisions

- Add `collect` as the default automation command. Keep `requests` for bounded
  request inspection and preserve `report` provider behavior.
- Separate cumulative workflow-agent accounting from request/model-segment units.
  Never derive request counts, daily allocation or decode speed from workflow totals.
- Replay legacy records and committed version-2 journals; discard no conflicting
  logical-call view and never add run summary totals.
- Deduplicate filesystem aliases and matching native response identities. Require
  all four primary counters to match before treating a settled single-call aggregate
  as a raw-session cross-check. Uncertain overlaps remain nonadditive.
- Cache only normalized accounting fields and diagnostics, not content. Rebuild
  changed files using identity, size, modification time and Linux change time.
  Offer `--revalidate`; omit offline cache mode and append cursors for now.
- Bound discovery to known homes, repository candidates and declared worktree
  containers. Refuse symlink traversal and cap depth, file count and file sizes.

## Tasks

- [x] Reproduce null-counter, absent-default and missing-workflow failures first.
- [x] Implement explicit legacy/version-2 replay and hashed aggregate identities.
- [x] Preserve ambiguous logical calls, raw overlap and unavailable timing.
- [x] Support nested sessions and version-1 normalized subagent transcripts.
- [x] Add private unchanged-file caches with append/truncate/replacement invalidation.
- [x] Add collection summaries by provider and accounting grain.
- [x] Update automation instructions and run local gates and mounted-corpus checks.
- [x] Exclude conflicting request evidence from additive summaries and reconciliation.
- [x] Share the recognized-file budget between request and workflow parsers.

## Limits deliberately retained

No ledger, provider-price inference, historical provider cache, background daemon,
or append cursor is introduced. No historical aggregate snapshot is fabricated.
Unknown custom homes, archives and temporary stores require an explicit home or
future adapters. The collector does not repair mount permissions or retention gaps.

See [research evidence](../research/comprehensive-collector.md) and
[QA results](../qa/comprehensive-collector.md).
