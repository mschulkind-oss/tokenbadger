---
title: "Plan: Static-Analysis Audit P0 Remediation"
date: 2026-12-29
status: accepted
stage: DECIDED
planning-actions: none
next: "Execute Task s1 (Fix redactBearer typo and redaction order in probe_debug.go)"
depends-on: [audit-remediation-p0.md]
---

# Plan: Static-Analysis Audit P0 Remediation

**Status:** 2026-12-29. Companion execution plan for [`audit-remediation-p0.md`](audit-remediation-p0.md).
All 7 tasks are independent (`After: none`) and target disjoint files.

**Stop and report; do not commit** when:
- a finding's defect is no longer present at HEAD (explain what changed instead of inventing a fix);
- a fix requires changing an unrelated subsystem outside this task's scope;
- a gate fails outside this task's scope.

## Tasks

### Task s1: Fix redactBearer typo and redaction order in probe_debug.go

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** Bearer and Authorization tokens are redacted verbatim before hitting JSONL logs.

- **Scope:** `internal/quota/probe_debug.go`
- **Findings (1):**

- `[Severity: P0] internal/quota/probe_debug.go:258-268 — redactBearer / redactTextFallback — Two compounding bugs leak Bearer/OAuth tokens verbatim into quota_probe_debug.jsonl and quota_gaps.jsonl when plain-text errors or stderr contain Authorization headers or Bearer tokens: (1) redactBearer is compiled with the typo (?i)\bearer\s+[A-Za-z0-9._~+/=-]+ where \b eats the leading b (matching word-boundary + "earer" instead of "bearer"), so it never matches "Bearer <token>"; (2) redactTextKV runs before redactBearer and stops at whitespace ([^"\s,;}]+), rewriting "Authorization: Bearer eyJ..." to "Authorization: ***REDACTED*** eyJ..." and leaving the actual token unredacted. — Fix redactBearer to (?i)\bbearer\s+[A-Za-z0-9._~+/=-]+, run redactBearer before redactTextKV in redactTextFallback, and add regression tests for both "Authorization: Bearer <token>" and standalone "Bearer <token>".`

### Task s2: Isolate tokenbadger web --demo from real user config, ledger, and quota state

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** Demo mode performs zero reads from personal config, ledger, quota, or edge attribution files.

- **Scope:** `cmd/tokenbadger/web.go`
- **Findings (1):**

- [Severity: P0] `cmd/tokenbadger/web.go:944-1127` — `runWeb` — `--demo` promises deterministic synthetic data with "no local store scan or personal files read" (`web.go:836,1168`), yet `runWeb` still loads the user's real config (`resolveWebBindDefaults` at line 933), real profile (`config.Load` at line 944), real quota registry (`quota.NewRegistry("")` at line 995), real SQLite ledger (`openOfflineOrLiveLedger` at line 1011), real retained quota snapshots under `stateDir/quota` (lines 1031–1049), and real `edgeAttributionReadPath(userCfg, durableDir)` (line 1126). As a result, `/api/v1/today`, `/api/v1/spend`, `/api/v1/quota/current`, `/api/v1/quota/edges`, `/api/v1/quota/correlate`, `/api/v1/quota/analysis`, and `/api/v1/system/doctor` leak real personal spend, workspaces, and quota state in `--demo` mode. — Short-circuit all personal file/store loading when `o.demoMode` is true: skip `config.Load`, `quota.NewRegistry`, `openOfflineOrLiveLedger`, `stateDir/quota`, and `edgeAttributionReadPath`, and wire synthetic/nil demo fixtures into `NewWebHandler` (plus guard `/api/v1/system/doctor` and `/api/v1/quota/*` when `opts.DemoMode` is set).

### Task s3: Scan nullable ttft_ms and duration_ms safely in wirePerformanceSummary

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** Rows with NULL ttft_ms or duration_ms no longer fail WirePerformanceSummary.

- **Scope:** `internal/ledger/wire_events.go`
- **Findings (1):**

- `[Severity: P0] internal/ledger/wire_events.go:1750-1776 — wirePerformanceSummary — wire_events.ttft_ms and wire_events.duration_ms are nullable INTEGER columns (schema.sql:331-332) stored as NULL whenever WireEvent.TTFTMS or DurationMS is omitted (valid for non-streaming calls and HTTP 4xx/5xx responses per ParseWireEventLine), yet wirePerformanceSummary selects them without COALESCE and scans directly into non-nullable int64 variables (ttftMS, durMS). Any single row in the queried window with NULL ttft_ms or duration_ms causes WirePerformanceSummary to fail with a SQL scan error ("converting NULL to int64 is unsupported"). False-green test gap: wire_events_test.go:467-517 (TestUnloggedWireSummaryAndPerformance) supplies explicit non-null ttft_ms and duration_ms on every row — Scan into sql.NullInt64 (or COALESCE(ttft_ms, 0), COALESCE(duration_ms, 0)) and add a regression test with omitted/NULL ttft_ms and duration_ms.`

### Task s4: Fix Store.MergeBundle FK constraint violation and orphan background fact

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** Bidirectional background-vs-twinned MergeBundle tests pass without FK error or double-counting.

- **Scope:** `internal/ledger/merge_bundle.go`
- **Findings (1):**

- `[Severity: P0] internal/ledger/merge_bundle.go:467-526 — Store.MergeBundle — Two defects in background-fact absorption when merging bundles containing Claude requests: (1) When an existing untwinned request (!oldTwin) becomes twinned (bq.Twin) to a different transcript fact (oldFactID != resolvedFactID), line 467 calls a.dropFact(oldFactID.Int64) BEFORE line 521 executes UPDATE requests SET fact_id = .... Because writerQuery enables PRAGMA foreign_keys = 1 (open.go:33) and requests.fact_id REFERENCES facts(id) has no ON DELETE clause (schema.sql:232), dropFact's DELETE FROM facts unconditionally fails with SQLITE_CONSTRAINT_FOREIGNKEY (contrast requests.go:244 twin() and requests.go:484 hold(), which update requests before calling dropFact). (2) Symmetrically, if the target store already holds a twinned request (oldTwin=true, oldFactID=transcriptFact) and the incoming bundle carries the untwinned background fact (response_id="request:<req_id>", bq.Twin=false), the fact loop inserts the background fact into facts/minute_usage/run_totals, and the request loop never drops it (!oldTwin && bq.Twin is false), permanently leaving an orphan duplicate background fact that double-counts tokens and cost — Update requests.fact_id before calling a.dropFact(oldFactID.Int64), and in the symmetric case (oldTwin && !bq.Twin && resolvedFactID.Valid && resolvedFactID != oldFactID) drop or skip inserting the background fact; add bidirectional background-vs-twinned MergeBundle tests.`

### Task s5: Guard nil ActiveBlendedPerMUSD and BlendedPerMUSD in RenderComparisonText

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** Rendering comparison text with zero active tokens does not panic.

- **Scope:** `internal/derive/compare.go`
- **Findings (1):**

- `[Severity: P0] internal/derive/compare.go:453 — RenderComparisonText — Dereferences *c.ActiveBlendedPerMUSD (and *c.BlendedPerMUSD) without nil checks whenever c.NullReason == "". In internal/pricing/counterfactual.go:196-199, ActiveBlendedPerMUSD stays nil whenever activeTokens == parityUncachedInput + shape.Output == 0 (e.g., 100% cache-hit or cache-only workload with zero output tokens and totalTokens > 0) while NullReason remains "", causing a nil-pointer dereference panic during text rendering. — Guard both *c.BlendedPerMUSD and *c.ActiveBlendedPerMUSD against nil (e.g., format via value(...) or "n/a").`

### Task s6: Accept mode offline in quota and snapshot frontend parsers

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** Offline quota responses parse cleanly instead of staying stuck loading.

- **Scope:** `frontend/src/quotaApi.ts, frontend/src/quotaTypes.ts, frontend/src/api.ts`
- **Findings (1):**

- [Severity: P0] `frontend/src/quotaApi.ts:359` — `parseQuotaSnapshot`, `parseQuotaHistory` (also `frontend/src/quotaTypes.ts:1` `QuotaMode`) — Both parsers reject any payload whose `mode` is not `"live"` or `"demo"` (`!["live", "demo"].includes(value.mode)` at lines 359 and 401). In offline mode (`--offline`, `--snapshot`, `--ledger`), the Go server explicitly sets `s.Mode = "offline"` and `h.Mode = "offline"` (`cmd/tokenbadger/web.go:1073-1083`, `internal/server/v1.go:267`). Consequently, `useQuota` rejects every offline `/api/v1/quota` and `/api/v1/quota/history` response as malformed (`null`), rendering the Quota page completely broken and stuck on `"Loading quota coverage…"` in offline mode. (Also note `frontend/src/api.ts:183` `parseSnapshot` similarly rejects `mode: "offline"` emitted by `cmd/tokenbadger/web.go:706,991`.) — Add `"offline"` to `QuotaMode` (`"live" | "demo" | "offline"`), accept `"offline"` in `parseQuotaSnapshot` and `parseQuotaHistory` (and `parseSnapshot`), and add unit tests passing `mode: "offline"` through the real parsers.

### Task s7: Fix fitDecay regression slope numerator and remove hardcoded fallbacks

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 1 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.
  - **c4:** fitDecay accumulates sumWTY and returns real slope or insufficient-fit instead of fabricated constants.

- **Scope:** `internal/derive/cache_analysis.go`
- **Findings (1):**

- `[Severity: P0] internal/derive/cache_analysis.go:292 — fitDecay — Weighted linear regression slope numerator is written (sumW*sumWY - sumWT*sumWY) / denom instead of (sumW*sumWTY - sumWT*sumWY) / denom; sumWTY (∑ w·t·y) is never accumulated. Because midSec >= 30 implies sumWT > sumW and y = ln(p) <= 0 implies sumWY <= 0, slope is always >= 0, lambda stays 0.0 on all real data, and fitDecay unconditionally falls through to hardcoded fabricated constants (35.0m/4.8m half-life, 75.0m/8.5m TTL). Additionally, the allHigh branch checks HitRatePct >= 70.0 for bins with MinSeconds >= 300 while reporting ">90% hit rate maintained past 20 minutes", and deltaSec == 86400 is included in TotalCacheableTurns but excluded from all bins (< 86400). — Accumulate sumWTY += w * midSec * y, compute slope = (sumW*sumWTY - sumWT*sumWY) / denom, remove hardcoded fallback numbers (report nil/insufficient fit instead), align the long-tail threshold/prose, and handle the upper bin boundary consistently.`
