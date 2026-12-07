---
title: "Price model — Implementation plan for remaining repricer, allocator, verdict, experiment, and work-metadata surfaces"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [price-model.md]
tags: [plan, pricing, cost, capacity, subscription, repricer]
summary: "Execution plan for the remaining unbuilt scope of docs/design/price-model.md: schedule-aware rate cards with peak/holiday calendars, separate fees, and price_gap tracking; account-pool aliasing, project amortization, and base-plus-spill allocation; human recorded verdicts; opt-in cache-quota matched-pair experiment harness; and metadata-only work-deployment ingestion."
vantage:
  status-chip: true
---

# Plan: Price model — Remaining repricer, allocator, verdict, experiment, and work-metadata surfaces

**Status:** 2026-12-07 (planned against `e430731`).
**Design:** [`price-model.md`](price-model.md) (all seven open questions `OQ-PM1`–`OQ-PM7` are settled in its Decision Ledger; the pure repricer, null-never-zero semantics, pinned metered cards, `fee ÷ capacity` subscription shadow model, R0 blended-dollar formula, unified Bedrock/Copilot/OpenRouter/Claude-quota MPI normalization layer in `internal/pricing/unified.go`, and `tokenbadger pricing index` CLI are already live).
Precedence: the design wins on behavior, the tree wins on fact, this file is the build sequence for the remaining unbuilt scope.

> **In short.** `internal/pricing/` already ships the pure repricer (`Price`, `Rollup`), pinned cards (`ResolveCard`), subscription capacity (`Subscription`, `ShadowFromCapacity`), and the unified cross-channel MPI layer (`unified.go`, `mpi.go`, `cmd/tokenbadger/pricing.go`). What remains unbuilt from [`price-model.md`](price-model.md) is: (1) row-versioned rate cards with peak/holiday/adjusted-working-day calendars, separate `fees` lines, served-endpoint mismatch downgrades, and `price_gap` tracking; (2) account-pool capacity aliasing (`OQ-PM5`), per-project `estimated` amortization (`OQ-PM3`), and the branch-explicit base-plus-spill greedy allocator (§7); (3) human recorded-verdict persistence, CLI/hook, and `cost_per_kept_outcome` join (§9, `RULING-3`, `OQ-PM4`); (4) the strictly on-demand, spend-capped cache-quota matched-pair experiment harness (§6.2, `OQ-PM1`, `OQ-PM7`); and (5) metadata-only work-deployment aggregate ingestion with two-dimensional coverage (§10.2–§10.3, `DESIGN-2`, `OQ-PM2`).

## Map

| Path | Change |
| :--- | :--- |
| `internal/pricing/schedule.go`, `internal/pricing/schedule_test.go` (new) | Row-versioned rate cards (`effective_from`/`effective_to`), per-field `billed` flags, timezone + holiday/adjusted-working-day peak calendars, separate `fees` lines (`floor`, `recoverable`), `rate_segments` output, served-endpoint mismatch downgrade, and deduplicated `price_gap` emission. |
| `internal/pricing/capacity.go`, `internal/config/config.go` | Account-pool aliasing (`OQ-PM5`: default one pool per credential, explicit shared-account alias config and shared reporting) and per-project `estimated` amortization by observed quota-weight share per window (`OQ-PM3`). |
| `internal/pricing/spill.go`, `internal/pricing/spill_test.go` (new) | Base-plus-spill greedy `value_density` allocator (§7) with explicit cache-quota branch input (`BranchA` / `BranchB` / measured weights from `internal/ledger/quotaweights/`), rolling vs fixed deadline-aware window handling (§5.2), and non-summed `base_fee` / `amortized_rate` / `spilled_shadow` / `spilled_actual` output. |
| `internal/ledger/schema.sql`, `internal/ledger/store.go`, `internal/ledger/open.go`, `internal/ledger/migrate.go`, `internal/ledger/verdicts.go`, `internal/ledger/verdicts_test.go` | SQLite schema migration v7 → v8 adding the `verdicts` table (`keep` \| `redo` \| `discard`, `source = 'human'`, `scale_version`), CRUD helpers, and `CostPerKeptOutcome` two-sided coverage join (§9). |
| `cmd/tokenbadger/verdict.go`, `cmd/tokenbadger/verdict_test.go`, `cmd/tokenbadger/main.go` | Non-blocking `tokenbadger verdict record` and `tokenbadger verdict list` CLI subcommands (`OQ-PM4`). |
| `internal/quota/cache_experiment.go`, `internal/quota/cache_experiment_test.go` (new) | On-demand matched-pair cache-quota experiment harness (Arm A warm read, Arm B cold write, Arm C output control) over injectable runner + window-state channel, enforcing `OQ-PM7` spend bounds (36-request default, 1-window hard ceiling, contamination abort). |
| `internal/pricing/workmeta.go`, `internal/pricing/workmeta_test.go` (new) | Metadata-only work-deployment aggregate ingestion (Admin API JSON + CSV/manual fallback, single `no_provider_api` finding per unsupported provider), `cost_actual_grain` + `attribution_grain`, and two-dimensional coverage (`OQ-PM2`). |
| `cmd/tokenbadger/pricing.go`, `cmd/tokenbadger/pricing_test.go` | Wire on-demand `tokenbadger pricing experiment` (`OQ-PM1`) and `tokenbadger pricing work-import` (`OQ-PM2`) subcommands alongside existing `tokenbadger pricing index`. |
| `docs/design/price-model.md`, `roadmap.md` | Stamp `price-model.md` `stage: BUILT`, mark `RULING-3`, `DESIGN-2`, and `OQ-PM1`–`OQ-PM7` built in its Decision Ledger, and update `roadmap.md`. |

## Reuse and boundaries

- **Keep `internal/pricing` pure and clock-free.** Every new pricing function (`schedule.go`, `spill.go`, `workmeta.go`) takes explicit `time.Time` inputs and card/config values; no wall-clock reads, no network I/O, and no mutation of input events.
- **Preserve existing `internal/pricing` public API.** `Card`, `ResolveCard`, `Price`, `Rollup`, `Subscription`, `ShadowFromCapacity`, `NormalizedRate`, and `CompareWorkload` are consumed by `internal/derive/` and `cmd/tokenbadger/pricing.go`; extend beside them rather than breaking existing callers.
- **Reuse `internal/ledger/quotaweights/` for empirical quota weights.** Base-plus-spill allocation (`spill.go`) and project amortization (`capacity.go`) consume `quotaweights` when measured weights exist, while still supporting explicit unmeasured `BranchA` / `BranchB` inputs per §6.1.
- **Reference `scripts/peak-hours.py` for DeepSeek UTC weekday peak rules.** Peak windows (`01:00–04:00` and `06:00–10:00` UTC Mon–Fri) and holiday/adjusted-working-day suppression live in pure Go inside `internal/pricing/schedule.go`; never shell out to Python at runtime.
- **Keep experiment execution strictly offline in tests and opt-in at runtime.** `internal/quota/cache_experiment.go` defines runner and window-state interfaces so unit tests never touch live provider accounts or spend quota, and the CLI runs only when explicitly invoked by the operator (`OQ-PM1`).
- **Keep work-deployment ingestion strictly metadata-only.** `internal/pricing/workmeta.go` reads only aggregate usage/cost records and never opens local transcripts or stores prompt/response content (`OQ-PM2`).

## Traps

- **Never branch on `value == 0` instead of fidelity / `nil`.** An `unavailable` zeroed token count (e.g., Claude bridge path) must yield `null` (`field_unavailable`), whereas an `observed` zero prices normally (§3.2).
- **Never allow a peak card without a calendar.** Per §15, a card row with `peak` windows and no named holiday/adjusted-working-day calendar must fail validation rather than silently pricing holidays at peak.
- **Never fold fees or VAT into per-token rates.** Fees (`fees` list) apply once to the workload's inference total and carry `floor` and `recoverable` separately (§4.5).
- **Never sum actual, shadow, and amortized cost.** `amortized_rate` is a ratio (`fee / capacity`), never a dollar spend; `base_fee + spilled_actual` is the only additive spend figure (§7.3, §8).
- **Never coalesce missing verdicts to `discard` or infer quality from behavior.** Missing means unrated; rework, retries, and edit churn are forbidden quality signals (`RULING-3`, `OQ-PM4`).
- **Never attach day/workspace-grain work actuals as event-grain actuals.** Keep `cost_actual_grain` and `attribution_grain` explicit and report token coverage separately from attribution coverage (§10.2).

## Tasks

### Task s1: Schedule-aware rate cards, peak/holiday calendars, separate fees, and price_gap tracking

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/pricing/schedule.go`, `internal/pricing/schedule_test.go`
- **Criteria:**
  - **c1:** `internal/pricing/schedule.go` implements row-versioned rate cards (`effective_from`, `effective_to`, mandatory `source_url` and `source_checked_at`, explicit per-field `billed` flag, `unit` check rejecting non-per-1M rates), timezone-aware peak windows with holiday and adjusted-working-day calendar suppression (rejecting peak rows with no calendar), and separate `fees` (`kind`, `basis`, `value`, `unit`, `floor`, `recoverable`) applied once to the workload inference total.
  - **c2:** Repricing a workload returns `rate_segments`, `fees`, component coverages, deduplicated `price_gap` records (one per distinct `(model_key, card_id)` on unmatched models), `empty` null reason for empty workloads, `field_unavailable` null when any billed field has `unavailable` fidelity (even if value is `0`), normal pricing for `observed` zero values, and `estimated` / unpinned counterfactual downgrade when the served endpoint differs from or cannot confirm the card's pinned endpoint (§4.4).
  - **c3:** `go test -timeout 60s ./internal/pricing/...` passes with unit tests covering mid-window rate changes, UTC peak boundaries, holiday/adjusted-working-day suppression, fee floors & `recoverable` VAT, `unavailable` vs `observed` zero, endpoint mismatch, and `price_gap` deduplication.

Scope:
- Add `internal/pricing/schedule.go` with `ScheduleCard`, `ScheduleRow`, `FieldRate`, `PeakSchedule`, `HolidayCalendar`, `FeeComponent`, `WorkloadEvent`, `FieldFidelity` (`observed`, `estimated`, `unavailable`), `PricedWorkload`, `RateSegment`, `AppliedFee`, `PriceGap`, and pure `PriceWorkload(events []WorkloadEvent, card ScheduleCard) (PricedWorkload, error)`.
- Validate cards strictly: non-empty rows, mandatory `source_url` and `source_checked_at`, `USD per 1_000_000 tokens` unit, explicit `billed` flag on all four token fields (plus explicit `reasoning: {billed: false, reason: "subset_of_output"}`), and mandatory `calendar` whenever `peak != nil`.
- Add comprehensive table-driven tests in `internal/pricing/schedule_test.go` without breaking any existing `internal/pricing` symbols or tests.

### Task s2: Account-pool aliasing, project amortization, and base-plus-spill greedy allocator

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `internal/pricing/capacity.go`, `internal/pricing/capacity_test.go`, `internal/config/config.go`, `internal/config/config_test.go`
- **Creates:** `internal/pricing/spill.go`, `internal/pricing/spill_test.go`
- **Criteria:**
  - **c1:** `internal/config/config.go` and `internal/pricing/capacity.go` support optional shared-account pool aliases (`OQ-PM5`), defaulting to one pool per distinct credential and merging configured aliases into one explicitly flagged shared pool; per-project amortization (`OQ-PM3`) allocates window capacity by observed quota-weight share labelled `estimated` with coverage, returning `nil` wherever capacity is unmeasured.
  - **c2:** `internal/pricing/spill.go` implements the greedy `value_density` base-plus-spill allocator (§7) accepting an explicit cache-quota branch (`BranchA` with `a[cache_read] > 0`, `BranchB` with `a[cache_read] ≈ 0`, or empirically measured weights from `internal/ledger/quotaweights/`) and window shape (rolling vs fixed deadline-aware), returning `base_fee`, `amortized_rate`, `spilled_shadow` (with coverage), `spilled_actual`, and the stated branch assumption without ever summing `amortized_rate` into a dollar total.
  - **c3:** `go test -timeout 60s ./internal/pricing/... ./internal/config/...` passes, including tests proving cache-heavy work flips between spill (Branch A) and base (Branch B) and proving unmeasured capacity yields `nil` amortized cost.

Scope:
- Extend `PricingConfig` in `internal/config/config.go` with optional `AccountPools` alias declarations and validation.
- Extend `internal/pricing/capacity.go` with pool resolution (`ResolveAccountPool`) and per-project `estimated` amortization (`AmortizeByProject`).
- Create `internal/pricing/spill.go` and `internal/pricing/spill_test.go` implementing `AllocateBasePlusSpill` with `BranchAssumption`, `WindowShape` (`rolling` | `fixed`), `SpillUnit`, and `WindowAllocation`.

### Task s3: Human recorded-verdict store, CLI/hook, and cost-per-kept-outcome join

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `internal/ledger/schema.sql`, `internal/ledger/store.go`, `internal/ledger/open.go`, `internal/ledger/migrate.go`, `cmd/tokenbadger/main.go`
- **Creates:** `internal/ledger/verdicts.go`, `internal/ledger/verdicts_test.go`, `cmd/tokenbadger/verdict.go`, `cmd/tokenbadger/verdict_test.go`
- **Criteria:**
  - **c1:** `internal/ledger/schema.sql`, `internal/ledger/store.go`, `internal/ledger/open.go`, and `internal/ledger/migrate.go` upgrade `user_version` from 7 to 8 (`SchemaVersion = 8`, `PRAGMA user_version = 8`, upgrade guard `h.version > 7` in `Open`) in one transaction, creating the `verdicts` table (`verdict_id`, `session_id`, `run_id`, `value CHECK (value IN ('keep','redo','discard'))`, `source CHECK (source = 'human')`, `recorded_at`, `scale_version`, `note`) with safe idempotent migration on existing v7 databases (leaving existing v1–v7 migrations intact).
  - **c2:** `internal/ledger/verdicts.go` provides `RecordVerdict`, `ListVerdicts`, and `CostPerKeptOutcome` computing `sum_known / count(verdict == keep)` with two-sided coverage (pricing coverage + verdict coverage), never coalescing missing verdicts to `discard` and never inferring verdicts from behavioral signals.
  - **c3:** `cmd/tokenbadger/verdict.go` exposes non-blocking `tokenbadger verdict record` and `tokenbadger verdict list` (supporting `--json`), registered in `cmd/tokenbadger/main.go`, and `go test -timeout 120s ./internal/ledger/... ./cmd/tokenbadger -run 'TestVerdict|TestMain'` passes.

Scope:
- Bump `PRAGMA user_version = 8` in `internal/ledger/schema.sql`, update `SchemaVersion = 8` in `internal/ledger/store.go`, add `migrateVerdicts` (v7→v8) in `internal/ledger/migrate.go`, and wire it into `Open` in `internal/ledger/open.go` (updating the upgrade guard from `h.version > 6` to `h.version > 7` and calling `s.migrateVerdicts(ctx)` after `s.migrateReconciliationAndPriceHistory(ctx)`).
- Implement `internal/ledger/verdicts.go` and `internal/ledger/verdicts_test.go` (covering v7→v8 migration, `keep`/`redo`/`discard` validation, rejecting non-`human` sources, missing-is-not-`discard`, and two-sided coverage on `CostPerKeptOutcome`).
- Implement `cmd/tokenbadger/verdict.go` and `cmd/tokenbadger/verdict_test.go` and dispatch `"verdict"` in `cmd/tokenbadger/main.go`.

### Task s4: Opt-in cache-quota matched-pair experiment harness

- **After:** s2
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `cmd/tokenbadger/pricing.go`, `cmd/tokenbadger/pricing_test.go`
- **Creates:** `internal/quota/cache_experiment.go`, `internal/quota/cache_experiment_test.go`
- **Criteria:**
  - **c1:** `internal/quota/cache_experiment.go` implements the matched-pair experiment protocol (§6.2: Arm A warm read, Arm B cold write, Arm C output control across prompt sizes) against injectable `WindowStateReader` and `ProbeRunner` interfaces, computing `a[cache_read]`, `a[input]`, `a[output]`, `a[cache_write]` with fit uncertainty or `unmeasured`.
  - **c2:** The harness enforces `OQ-PM7` spend bounds: explicit target account required, default cap 36 matched requests (configurable via flag, hard ceiling 1 window), immediate abort on window contamination from outside traffic or unexpected quota jump, and marking full-window burns as `failed`/`aborted` rather than normal completion.
  - **c3:** `tokenbadger pricing experiment` is wired in `cmd/tokenbadger/pricing.go` strictly as an on-demand subcommand (never called by any timer, daemon tick, or background sync), and `go test -timeout 60s ./internal/quota -run TestCacheExperiment && go test -timeout 60s ./cmd/tokenbadger -run TestPricing` passes completely offline.

Scope:
- Implement `internal/quota/cache_experiment.go` with `ExperimentConfig` (default `MaxRequests = 36`, `MaxWindows = 1`, `ContaminationThreshold`), `ArmKind` (`warm_read`, `cold_write`, `output_control`), `ExperimentResult` (weights + fit residuals + abort reason + `unmeasured` state), and `RunCacheQuotaExperiment`.
- Write offline unit tests in `internal/quota/cache_experiment_test.go` covering Branch A detection (`Δs > 0` on warm reads), Branch B detection (`Δs ≈ 0` on warm reads), 36-request cap enforcement, outside-traffic contamination abort, and full-window burn failure classification.
- Add `tokenbadger pricing experiment` flag parsing, safety confirmation/dry-run support, and JSON output in `cmd/tokenbadger/pricing.go` + tests in `cmd/tokenbadger/pricing_test.go`.

### Task s5: Work-deployment metadata-only collector and two-dimensional coverage

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `cmd/tokenbadger/pricing.go`, `cmd/tokenbadger/pricing_test.go`
- **Creates:** `internal/pricing/workmeta.go`, `internal/pricing/workmeta_test.go`
- **Criteria:**
  - **c1:** `internal/pricing/workmeta.go` ingests metadata-only aggregate usage and cost payloads (provider Admin API JSON and CSV/manual fallback) with zero local transcript reading and zero prompt/response content fields, recording `cost_actual_grain ∈ {event, session, day, account}` and `attribution_grain ∈ {request, key, workspace, project, user, day}`.
  - **c2:** Day/workspace-grain actuals are never attached as event-grain actuals; reports emit separate `token_coverage` and `attribution_coverage` (two-dimensional coverage per §10.2), and providers without a billing API produce exactly one `no_provider_api` finding per provider rather than one per run (§10.3, §15).
  - **c3:** `tokenbadger pricing work-import` is wired in `cmd/tokenbadger/pricing.go` (supporting `--json`), and `go test -timeout 60s ./internal/pricing/... && go test -timeout 60s ./cmd/tokenbadger -run TestPricing` passes.

Scope:
- Add `internal/pricing/workmeta.go` with `CostActualGrain`, `AttributionGrain`, `WorkAggregateRecord`, `TwoDimCoverage`, `ProviderFinding`, JSON/CSV parsers, and `SummarizeWorkMetadata`.
- Add unit tests in `internal/pricing/workmeta_test.go` verifying grain preservation, two-dimensional coverage calculation, single `no_provider_api` finding deduplication, and rejection of prompt/content fields.
- Expose `tokenbadger pricing work-import` in `cmd/tokenbadger/pricing.go` with CLI tests in `cmd/tokenbadger/pricing_test.go`.

### Task s6: Verify full suite, stamp price-model.md BUILT, and update roadmap

- **After:** s2, s3, s4, s5
- **Seat:** docs
- **Waits on questions:** none
- **Edits:** `docs/design/price-model.md`, `roadmap.md`
- **Criteria:**
  - **c1:** `docs/design/price-model.md` is updated to `stage: BUILT`, with `Status` verified against the landed commit and `RULING-3`, `DESIGN-2`, and `OQ-PM1`–`OQ-PM7` marked built with owning file paths in the Decision Ledger.
  - **c2:** `roadmap.md` records P0 #2 / price-model completion accurately.
  - **c3:** `just check-doc-anchors` reports zero failures in `docs/design/price-model.md`, `docs/design/price-model-plan.md`, and `roadmap.md` (pre-existing repo-wide anchor failures in unrelated docs are out of scope for this task), and `just check-ci` passes.

Scope:
- Update `docs/design/price-model.md` frontmatter (`stage: BUILT`, updated `next:` pointing to graduation to `docs/reference/`), Status paragraph, and Decision Ledger `Built` column.
- Update `roadmap.md` to reflect the completed unified pricing and price-model work.
- Verify `just check-doc-anchors` reports zero failures in `docs/design/price-model.md`, `docs/design/price-model-plan.md`, and `roadmap.md` (ignoring pre-existing failures in unrelated docs), and run `just check-ci` to verify formatting, vetting, staticcheck, and the full Go test suite.

## Verification

- `go test -timeout 60s ./internal/pricing/... ./internal/config/...`
- `go test -timeout 120s ./internal/ledger/... ./internal/quota -run TestCacheExperiment`
- `go test -timeout 60s ./cmd/tokenbadger -run 'TestPricing|TestVerdict|TestMain'`
- `just check-doc-anchors` (zero failures in `docs/design/price-model.md`, `docs/design/price-model-plan.md`, and `roadmap.md`)
- `just check-ci` (at landing / Task `s6`)
