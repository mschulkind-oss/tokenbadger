---
title: "Usage ledger — Provider reconciliation and derived price-history plan"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [usage-ledger.md]
tags: [plan, usage, ledger, reconciliation, pricing]
summary: "Execution plan for the remaining unbuilt scope of docs/design/usage-ledger.md: general bucketed provider reconciliation (§8.1–§8.3, OQ-4), append-only derived price history in ledger.sqlite (§5.3, §9, OQ-6), CLI/report wiring, and graduating usage-ledger.md to BUILT."
vantage:
  status-chip: true
---

# Plan: Usage ledger — Provider reconciliation and derived price history

**Status:** 2026-12-07 (planned against `e430731`).
**Design:** [`usage-ledger.md`](usage-ledger.md) (all nine open questions `OQ-1`, `OQ-2`, `OQ-4`–`OQ-10` plus `OQ-3`, `GOAL`, and `GOAL-2` are settled in its Decision Ledger; the event model, null-vs-zero per-field fidelity, dedupe identity, multi-store adapters, SQLite ledger `ledger.sqlite`, and multi-machine `ledger export`/`merge` are already shipped).
Precedence: the design wins on behavior, the tree wins on fact, this file is the build sequence for the remaining unbuilt pieces (`OQ-4` general provider reconciliation and `OQ-6` append-only price-version audit history).

> **In short.** Most of `docs/design/usage-ledger.md` already ships across `internal/local/`, `internal/aggregate/`, `internal/pricing/`, `internal/report/`, and `internal/ledger/` (including `ledger export` and `ledger merge`). What remains unbuilt to graduate the design to `BUILT` is: (1) the general `(provider, UTC day, model)` reconciliation engine and its five named finding classes (`§8.1`–`§8.3`, `OQ-4`), (2) `reconciliation_findings` and append-only `fact_price_history` persistence in `ledger.sqlite` (`§5.3`, `§9`, `OQ-6`), and (3) `report` + `ledger reconcile` CLI exposure.

## Map

| Path | Change |
| :--- | :--- |
| `internal/reconcile/reconcile.go`, `internal/reconcile/reconcile_test.go` (new) | Pure bucketed reconciliation engine (`§8.1`–`§8.2`): `(provider, UTC day, model)` bucketing, `token_drift`, `cost_drift`, nullable `drift_ratio`, configurable match threshold (default `0.02`), window-level `bucket_misalignment`, and named finding classes (`price_mismatch`, `missing_events`, `double_count`, `bucket_misalignment`, `no_provider_api`, `provider_unreachable`). |
| `internal/ledger/schema.sql`, `internal/ledger/store.go`, `internal/ledger/migrate.go`, `internal/ledger/open.go` | Bump `SchemaVersion` from `6` to `7` with transactional migration adding `fact_price_history` (append-only `(fact_id, catalog_revision)`) and `reconciliation_findings`. |
| `internal/ledger/merge.go`, `internal/ledger/reprice.go`, `internal/ledger/reconcile.go`, `internal/ledger/reconcile_test.go` | Append price-history rows on fact insert/reprice without mutating observed token counts (`OQ-6`), and add `RecordReconciliationFindings`, `ReconciliationFindings`, and `FactPriceHistory` methods on `Store`. |
| `internal/report/report.go`, `internal/report/report_test.go` | Run `internal/reconcile` when `providers == true` so `report` emits §8.2 findings (including `no_provider_api` for Kilo/z.ai/Cerebras and transport findings on unreachable providers) rather than only OpenRouter day counts. |
| `internal/activitycli/ledger.go`, `internal/activitycli/ledger_reconcile_test.go` | Add `ledger reconcile` subcommand (supporting callable provider surfaces or offline billed-bucket JSON input, `--threshold`, and `--json`) and findings rendering. |
| `docs/design/usage-ledger.md`, `roadmap.md` | Stamp `usage-ledger.md` `stage: BUILT`, mark `OQ-4` and `OQ-6` `Built: yes`, and reconcile `roadmap.md` P1 #3 (`ledger export`/`merge` shipped). |

## Reuse and boundaries

- **Reuse existing `provider.Result` and `report.Report`.** Do not build a second HTTP client or credential reader; `internal/provider/provider.go` already fetches OpenRouter activity/generations without reading credential files (`OQ-5`, `P3`).
- **Preserve `internal/ledger` single-writer and migration conventions.** Follow the existing transactional migration pattern in `internal/ledger/migrate.go` (`PRAGMA user_version = 6 -> 7`, bumping `generation` in `meta`, taking a backup before migrating) and the read-only reader connection in `internal/ledger/open.go`.
- **Keep `engines/bedrock-spend/` and `cmd/tokenbadger/openrouter.go` intact.** They remain the specialized offline Bedrock CUR2 backtest and OpenRouter generation sync surfaces; `internal/reconcile` provides the general `(provider, UTC day, model)` reconciliation contract across providers.
- **No console scraping for API-less providers (`OQ-4`).** Kilo, z.ai, and Cerebras record `no_provider_api` once per provider (not once per run) and rely on shadow cost.
- **Never coalesce nulls to zero (`P1`, `§4.3`).** When `billed_cost <= 0` or either side is unavailable, `drift_ratio` is `nil` (JSON `null`), never `0`.

## Traps

- **Do not duplicate `no_provider_api` on every reconciliation run.** `usage-ledger.md` §8.2 explicitly specifies that `no_provider_api` is recorded *once per provider, not per run*. Enforce idempotent upsert/uniqueness for `(provider, reason_class = 'no_provider_api')` in `reconciliation_findings`.
- **Never report "0 discrepancies" when a provider API is unreachable.** Transport/HTTP/auth errors on a callable provider must write a `provider_unreachable` finding row and set partial exit status, never an empty findings slice.
- **Keep `facts` token counters immutable during repricing (`P2`, `OQ-6`).** Appending to `fact_price_history` on `merge.go` insert and `reprice.go` update must leave `input`, `output`, `cache_read`, `cw5m`, `cw1h`, `cw_unsplit` untouched and must not break `Store.Verify` or `RepriceRemaining`.
- **Preserve backward-compatible JSON in `internal/report/report.go`.** Existing tests assert `Report.Reconciliation` JSON shape; extend `report.Finding` cleanly with `omitempty` fields (`provider`, `model`, `reason_class`, `token_drift`, `cost_drift_usd`, `drift_ratio`) rather than breaking existing callers.

## Tasks

### Task s1: Implement general bucketed provider reconciliation engine

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/reconcile/reconcile.go`, `internal/reconcile/reconcile_test.go`
- **Criteria:**
  - **c1:** `internal/reconcile` buckets observed and billed records by `(provider, UTC day, model)` and computes `token_drift = observed_tokens - billed_tokens`, `cost_drift = observed_shadow_cost - billed_cost`, and `drift_ratio = cost_drift / billed_cost` (nil when `billed_cost <= 0` or missing).
  - **c2:** A bucket is matched iff both sides are non-null and `|drift_ratio| <= threshold` and `|token_drift| / billed_tokens <= threshold` (default `0.02`, configurable); unmatched buckets emit named findings for `price_mismatch`, `missing_events`, `double_count`, `bucket_misalignment` (window totals match within threshold while per-day buckets drift), `no_provider_api`, and `provider_unreachable`.
  - **c3:** Clean runs with all buckets matched emit zero findings; `go test -timeout 60s ./internal/reconcile/...` passes with unit tests covering every reason class, null-safe `drift_ratio`, window-level `bucket_misalignment`, and custom thresholds.

Scope:
- Create `internal/reconcile/reconcile.go` defining `ObservedBucket`, `BilledBucket`, `ProviderStatus`, `Options` (with `DefaultThreshold = 0.02`), `ReasonClass` constants, `Finding`, and `Reconcile(observed, billed, statuses, opts) Result`.
- Ensure `Reconcile` is deterministic (sorted by `(provider, day, model, reason_class)`), never panics on zero/nil values, and never coalesces null to zero.
- Add thorough table-driven unit tests in `internal/reconcile/reconcile_test.go`.

### Task s2: Persist `reconciliation_findings` and append-only `fact_price_history` in `ledger.sqlite`

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/ledger/reconcile.go`, `internal/ledger/reconcile_test.go`
- **Edits:** `internal/ledger/schema.sql`, `internal/ledger/store.go`, `internal/ledger/migrate.go`, `internal/ledger/open.go`, `internal/ledger/merge.go`, `internal/ledger/reprice.go`
- **Criteria:**
  - **c1:** `SchemaVersion` advances from `6` to `7`; opening a schema-6 database migrates cleanly in one transaction, creating `fact_price_history` (keyed by `(fact_id, catalog_revision)`) and `reconciliation_findings` while preserving all existing rows and passing `Store.Verify`.
  - **c2:** Pricing a fact on ingest (`merge.go`) or repricing (`reprice.go`) appends a `(fact_id, catalog_revision)` derivation row to `fact_price_history` without mutating observed token counts, and `Store.FactPriceHistory(ctx, factID)` returns all retained revisions in chronological order (`OQ-6`).
  - **c3:** `Store.RecordReconciliationFindings` writes findings atomically (deduplicating `no_provider_api` to one row per provider rather than one per run) and `Store.ReconciliationFindings` queries them read-only; `go test -timeout 120s ./internal/ledger/...` passes.

Scope:
- Update `internal/ledger/schema.sql` (`PRAGMA user_version = 7`, `fact_price_history`, `reconciliation_findings`) and `internal/ledger/store.go` (`SchemaVersion = 7`).
- Add `migrateReconciliationAndPriceHistory` in `internal/ledger/migrate.go` (backfilling initial `fact_price_history` rows from existing `facts` so historical revisions are never lost on upgrade) and wire it into `internal/ledger/open.go`.
- Update `internal/ledger/merge.go` and `internal/ledger/reprice.go` to append `fact_price_history` rows on price assignment/reprice.
- Add `internal/ledger/reconcile.go` and `internal/ledger/reconcile_test.go` covering schema-6→7 migration, multi-revision `FactPriceHistory` across a catalog reprice, and `no_provider_api` deduplication.

### Task s3: Wire provider reconciliation into `report` and `ledger reconcile` CLI

- **After:** s1, s2
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/activitycli/ledger_reconcile_test.go`
- **Edits:** `internal/report/report.go`, `internal/report/report_test.go`, `internal/activitycli/ledger.go`
- **Criteria:**
  - **c1:** `report.Build` (in `internal/report/report.go`, when `providers == true`) uses `reconcile.Reconcile` (from `internal/reconcile`) to populate `Report.Reconciliation` with §8.2 reason classes (including `no_provider_api` for API-less providers and `provider_unreachable` on transport failures, never silent zero-finding success) while keeping existing JSON fields intact.
  - **c2:** `tokenbadger ledger reconcile` (supporting `--billed-file` JSON input for offline/deterministic reconciliation, `--threshold`, and `--json`) reconciles ledger observed buckets against billed buckets, persists findings into `reconciliation_findings`, and renders text/JSON findings with non-zero exit only on errors (never crashing on `no_provider_api`).
  - **c3:** `go test -timeout 120s ./internal/report/... ./internal/activitycli/...` passes with tests covering every §13 reconciliation outcome.

Scope:
- Extend `report.Finding` in `internal/report/report.go` with optional §8.2 fields (`provider`, `model`, `reason_class`, `token_drift`, `cost_drift_usd`, `drift_ratio`) and call `reconcile.Reconcile` in `Build` when `providers == true`.
- Add `"reconcile"` subcommand handling in `internal/activitycli/ledger.go` (acquiring the writer lock when persisting findings, reading observed `(provider, UTC day, model)` buckets from `ledger.sqlite`, running `reconcile.Reconcile`, storing findings via `RecordReconciliationFindings`, and rendering text/JSON).
- Add regression tests in `internal/report/report_test.go` and `internal/activitycli/ledger_reconcile_test.go`.

### Task s4: Verify full suite, stamp `usage-ledger.md` BUILT, and update `roadmap.md`

- **After:** s3
- **Seat:** docs
- **Waits on questions:** none
- **Edits:** `docs/design/usage-ledger.md`, `roadmap.md`
- **Criteria:**
  - **c1:** `docs/design/usage-ledger.md` is updated to `stage: BUILT` with `OQ-4` and `OQ-6` marked `yes` in the Decision Ledger and Status updated to reflect shipped `internal/reconcile`, `reconciliation_findings`, `fact_price_history`, and multi-machine `ledger export`/`merge`.
  - **c2:** `roadmap.md` reflects P1 #3 (`ledger export`/`merge`) status accurately.
  - **c3:** `just check-ci` passes, and `python3 scripts/check-doc-anchors.py` reports zero failures for `docs/design/usage-ledger.md`, `docs/design/usage-ledger-plan.md`, and `roadmap.md` (pre-existing anchor failures in unrelated docs are out of scope for this task).

Scope:
- Update `docs/design/usage-ledger.md` frontmatter (`stage: BUILT`, updated `next:` pointing to graduation to `docs/reference/`), Status paragraph, and Decision Ledger rows `OQ-4` and `OQ-6`.
- Update `roadmap.md` to record shipped multi-machine ledger export/merge where appropriate.
- Run `just check-ci` and verify `python3 scripts/check-doc-anchors.py` reports zero failures for `docs/design/usage-ledger.md`, `docs/design/usage-ledger-plan.md`, and `roadmap.md` (do not block on or edit unrelated docs with pre-existing anchor drift).

## Verification

- `go test -timeout 60s ./internal/reconcile/...`
- `go test -timeout 120s ./internal/ledger/... ./internal/report/... ./internal/activitycli/...`
- `python3 scripts/check-doc-anchors.py` reports zero failures for `docs/design/usage-ledger.md`, `docs/design/usage-ledger-plan.md`, and `roadmap.md`
- `just check-ci` (at landing / Task `s4`)
