---
title: "Static-Analysis Audit Gap Closure"
date: 2026-12-29
status: accepted
stage: DECIDED
next: "Execute Tasks s1-s10 in audit-remediation-gaps-plan.md"
tags: [design, audit, remediation]
summary: "Closes all 40 gap findings across all 10 audit slices (unwired controls/diagnostics, dead legacy code, and test/CI coverage blind spots)."
vantage:
  status-chip: true
---

# Static-Analysis Audit Gap Closure

**Status:** 2026-12-29. Settled remediation batch generated from the 10-slice full-repo static-analysis audit (445/445 non-test files read line-by-line).

**Needs your ruling:** None.

**Reads with:** [`audit-remediation-gaps-plan.md`](audit-remediation-gaps-plan.md) (companion build plan with exact `file:line` references, defect mechanisms, and fixes).

Addresses all 40 gap findings identified during the full-repo static-analysis audit: unwired controls and diagnostics, dead legacy modules, missing regression tests, and CI/gate coverage omissions (`engines/bedrock-spend`, `tools/release-gate/...`, `scripts/test_*.py`). Grouped into 10 disjoint slice-scoped tasks.
