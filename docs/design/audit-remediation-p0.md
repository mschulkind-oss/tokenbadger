---
title: "Static-Analysis Audit P0 Remediation"
date: 2026-12-29
status: accepted
stage: DECIDED
next: "Execute Tasks s1-s7 in audit-remediation-p0-plan.md"
tags: [design, audit, remediation]
summary: "Fixes all 7 P0 critical defects found across the 10-slice full-repo static-analysis audit (security leaks, crashes/panics, broken offline Quota UI, and broken fitDecay regression)."
vantage:
  status-chip: true
---

# Static-Analysis Audit P0 Remediation

**Status:** 2026-12-29. Settled remediation batch generated from the 10-slice full-repo static-analysis audit (445/445 non-test files read line-by-line).

**Needs your ruling:** None.

**Reads with:** [`audit-remediation-p0-plan.md`](audit-remediation-p0-plan.md) (companion build plan with exact `file:line` references, defect mechanisms, and fixes).

Fixes the 7 critical (P0) defects identified during the full-repo static-analysis audit:

1. Bearer/OAuth token redaction leak (`internal/quota/probe_debug.go`).
2. Personal data leak in `tokenbadger web --demo` (`cmd/tokenbadger/web.go`).
3. Nullable SQL scan crash in `wirePerformanceSummary` (`internal/ledger/wire_events.go`).
4. `Store.MergeBundle` FK violation and orphan background fact (`internal/ledger/merge_bundle.go`).
5. Nil-pointer dereference panic in `RenderComparisonText` (`internal/derive/compare.go`).
6. Offline `mode: "offline"` rejection in frontend quota/snapshot parsers (`frontend/src/quotaApi.ts`, `frontend/src/api.ts`).
7. `fitDecay` regression slope typo and fabricated fallback constants (`internal/derive/cache_analysis.go`).

All 7 tasks touch disjoint files and execute in parallel across the 5-lane drain.
