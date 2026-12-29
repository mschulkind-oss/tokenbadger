---
title: "Static-Analysis Audit P1 Remediation"
date: 2026-12-29
status: accepted
stage: DECIDED
next: "Execute Tasks s1-s15 in audit-remediation-p1-plan.md"
tags: [design, audit, remediation]
summary: "Fixes all 110 high-impact (P1) defects across all 10 audit slices, grouped into 15 disjoint package-scoped tasks ordered by risk."
vantage:
  status-chip: true
---

# Static-Analysis Audit P1 Remediation

**Status:** 2026-12-29. Settled remediation batch generated from the 10-slice full-repo static-analysis audit (445/445 non-test files read line-by-line).

**Needs your ruling:** None.

**Reads with:** [`audit-remediation-p1-plan.md`](audit-remediation-p1-plan.md) (companion build plan with exact `file:line` references, defect mechanisms, and fixes).

Remediates all 110 high-impact (P1) findings from the full-repo static-analysis audit, covering security/privacy leaks, crashes/panics/data races, silent data loss, double-counting/grain-pooling/pricing math defects, frontend/backend contract mismatches, and tooling bugs.

Tasks are grouped into 15 disjoint package-scoped units ordered by risk (security and crashes first, then data loss, accounting/math, CLI/web, frontend, and tooling) so 5 drain lanes execute in parallel without merge conflicts.
