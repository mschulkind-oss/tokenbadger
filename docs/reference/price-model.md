---
title: "Price model — repricer, rate cards, subscription capacity, base-plus-spill, verdicts, and work metadata"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: ee0720f
covers:
  - internal/pricing/price.go
  - internal/pricing/card.go
  - internal/pricing/regime.go
  - internal/pricing/schedule.go
  - internal/pricing/capacity.go
  - internal/pricing/spill.go
  - internal/pricing/mpi.go
  - internal/pricing/unified.go
  - internal/pricing/counterfactual.go
  - internal/pricing/workmeta.go
  - internal/ledger/price/price.go
  - internal/ledger/quotaweights/quotaweights.go
  - internal/ledger/verdicts.go
  - internal/quota/cache_experiment.go
  - cmd/tokenbadger/pricing.go
  - cmd/tokenbadger/verdict.go
tags: [reference, pricing, cost, capacity, subscription, repricer, verdicts]
summary: "As-built reference for Token Badger's pricing subsystem: pure repricer and null-never-zero semantics, schedule-aware rate cards and unified MPI catalog, 100%-utilization subscription capacity with account-pool aliasing and project amortization, base-plus-spill allocation, opt-in cache-quota experiment harness, human recorded verdicts, and metadata-only work-deployment ingestion."
vantage:
  status-chip: true
---

# Price model — repricer, rate cards, subscription capacity, base-plus-spill, verdicts, and work metadata

**Status:** Verified 2026-12-07 against `ee0720f`. MEASURED: Go unit and integration suites across `internal/pricing`, `internal/ledger`, `internal/quota`, and `cmd/tokenbadger` verified against the live tree.

Token Badger's pricing subsystem turns per-request token mixes and versioned rate cards into priced workloads across metered APIs, marketplace routers, and flat-fee subscriptions. Every dollar figure is produced by a pure repricer over explicit token fidelity, keeps `actual`, `shadow`, and `amortized` costs strictly separate, and emits `null` rather than `0` whenever inputs or capacity are unavailable.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Pure repricer, rollups, and blended explain | `internal/pricing/price.go`, `card.go`, `regime.go` | `Mix`, `Cost`, `Price`, `Rollup`, `ExplainCost`, `Card`, `ResolveCard`, `RegimeOf`, `ModelFamily` |
| Schedule-aware rate cards, calendars, fees, and `price_gap` | `internal/pricing/schedule.go` | `ScheduleCard`, `ScheduleRow`, `HolidayCalendar`, `PeakSchedule`, `FeeComponent`, `PriceGap`, `EvaluatePeakSchedule` |
| Unified cross-channel catalog, MPI, and counterfactuals | `internal/pricing/unified.go`, `mpi.go`, `counterfactual.go` | `UnifiedCatalog`, `DefaultUnifiedCatalog`, `NormalizedRate`, `ComputeMPI`, `RepriceCounterfactual`, `CompareCounterfactuals` |
| Exact pico-dollar Bedrock/Copilot catalog & Claude quota weights | `internal/ledger/price/price.go`, `internal/ledger/quotaweights/` | `Price`, `PriceRoute`, `Weights` |
| Subscription capacity, account pools, and project amortization | `internal/pricing/capacity.go`, `internal/config/config.go` | `Subscription`, `ResolveSubscription`, `ShadowFromCapacity`, `AccountPoolAlias`, `ResolveAccountPool`, `AmortizeByProject` |
| Base-plus-spill greedy allocator | `internal/pricing/spill.go` | `CacheQuotaBranch`, `QuotaWeightsSpec`, `SpillInput`, `AllocateBasePlusSpill`, `WindowAllocation` |
| Opt-in cache-quota matched-pair experiment harness | `internal/quota/cache_experiment.go` | `ExperimentConfig`, `WindowStateReader`, `ProbeRunner`, `RunCacheQuotaExperiment`, `QuotaWeightsFit` |
| Human recorded verdicts and `cost_per_kept_outcome` join | `internal/ledger/verdicts.go` | `Verdict`, `VerdictValue`, `RecordVerdict`, `ListVerdicts`, `CostPerKeptOutcome` |
| Work-deployment metadata-only ingestion | `internal/pricing/workmeta.go` | `WorkAggregateRecord`, `ParseWorkMetadataJSON`, `ParseWorkMetadataCSV`, `SummarizeWorkMetadata`, `AttachActualToEvent`, `TwoDimCoverage` |
| Pricing and verdict CLIs | `cmd/tokenbadger/pricing.go`, `cmd/tokenbadger/verdict.go` | `runPricing` (`index`, `experiment`, `work-import`), `runVerdict` (`record`, `list`) |

**Reads with:** [`rate-cards.md`](rate-cards.md) (card rows and provenance), [`personal-pricing-index.md`](personal-pricing-index.md) (workload-anchored MPI), [`provider-routing-eras.md`](provider-routing-eras.md) (Era 1–3 pinned routing history), [`ledger-v1.md`](ledger-v1.md) (ledger API and schema), [`usage-report.md`](usage-report.md) (offline collector and report), [`usage-ledger.md`](usage-ledger.md) (event fidelity vocabulary), [`subscription-and-routing-strategy.md`](../design/subscription-and-routing-strategy.md) (routing strategy), [`rate-limit-capacity.md`](../research/rate-limit-capacity.md) (capacity measurement method), [`provider-cost-comparison.md`](../research/provider-cost-comparison.md) (Kilo vs OpenRouter analysis), [`provider-billing-apis.md`](../research/provider-billing-apis.md) (billing surfaces), [`data-sufficiency.md`](../research/data-sufficiency.md) (corpus coverage).

---

## Principles and invariants

- **Tokens are the primitive.** Every cost is derived from `Σ(tokens × rate)` against a version-pinned rate card or measured subscription capacity, so historical workloads can be repriced counterfactually onto any route.
- **Null is never zero.** Repricing branches on token/field fidelity, never on numeric value. An `observed` zero prices as `$0.00`; an `unavailable` zero (such as Claude bridged transcripts with zeroed input/cache fields) yields `null` with a named reason (`unpriced_reason`).
- **Three senses of cost stay strictly separate:**
  - **Actual (`cost_actual`)** — billed USD on metered or marketplace regimes (`null` on subscriptions; never invented from list prices).
  - **Shadow (`cost_shadow`)** — counterfactual or capacity-derived USD (`fee ÷ capacity_tokens` for subscriptions, or list/card repricing for comparisons).
  - **Amortized (`amortized_rate`)** — subscription fee divided by 100%-utilization window capacity (`null` when capacity is unmeasured).
- **Blended cost formula (R0):** `blended = actual(metered) + shadow(subscription)` over disjoint usage (`ExplainFormula` in `internal/pricing/price.go`). Components remain separable on every rollup and explain payload. An amortized ratio (`amortized_rate`) is never added to a dollar amount, a counterfactual price is never blended into an observed total, and a bill is never presented as a comparison or vice versa.
- **100% utilization is the baseline.** Subscription economics measure **capacity**, not personal utilization, so capacity comparisons stay independent of how busy a given week was.
- **Partial prices with coverage are legal outputs.** Coverage and attribution breadth matter more than penny-exact invoice reconciliation; every aggregate reports contributing counts alongside unavailable counts.
- **Advice only, never in-path enforcement.** Token Badger reads history and computes advice post-hoc; it never gates, proxies, or steers live agent requests.
- **GLM is retired.** No `z-ai/glm-*` route is retained as a default or candidate; z.ai rows stay in [`rate-cards.md`](rate-cards.md) solely as historical comparators.

---

## Repricer and schedule-aware rate cards

### Pure repricer (`internal/pricing/price.go`, `card.go`, `regime.go`)

`Price(m Mix, card *Card, subs []Subscription) Cost` and `Rollup(rows []Mix, card *Card, subs []Subscription) Totals` are pure functions with no I/O or global mutable state:

- `RegimeOf(provider, model)` classifies traffic into `RegimeMetered`, `RegimeSubscription`, or `RegimeUnknown`; `ModelFamily(model)` normalizes provider-prefixed and versioned aliases.
- `Card` pins a named route version (e.g., `streamlake-floor@2026-10-21`, `kilo@2026-10-21`) with USD-per-1M-token rates for `Input`, `Output`, `CacheRead`, and `CacheWrite`.
- `ExplainCost(c Cost, card *Card, sub *Subscription, inputs string) Explain` emits the formula, card version, subscription model version, component breakdown, and unpriced reasons.
- Exact integer pico-dollar pricing for Bedrock metered and Copilot catalog entries lives in `internal/ledger/price/price.go` (`Price`, `PriceRoute`), preserving effective date windows, long-context thresholds, cache-write durations, and named unpriced reasons.

### Schedule-aware cards, calendars, fees, and `price_gap` (`internal/pricing/schedule.go`)

`ScheduleCard` extends flat cards with row-versioned, endpoint-scoped pricing:

- **Endpoint scoping and pinning.** Each `ScheduleRow` binds `(provider, model, served_endpoint)` with explicit `effective_from` / `effective_until` timestamps. Served-endpoint mismatches downgrade pricing fidelity rather than silently applying a mismatched card.
- **Time-dependent schedules and holiday calendars.** `PeakSchedule` carries an explicit IANA timezone (e.g., `UTC` for DeepSeek direct), `PeakWindow` clock bounds, and a `HolidayCalendar` supporting both public holidays and adjusted working days (`isSuppressed`). `EvaluatePeakSchedule` computes peak-window exposure over request timestamps.
- **Separate fee lines.** `FeeComponent` models percentage purchase taxes and flat per-request/settlement fees as explicit `AppliedFee` lines on `PricedWorkload`, never baked into token rates.
- **Explicit `PriceGap` tracking.** Any unpriced event, missing fidelity field, or unmatched schedule window records a structured `PriceGap` entry and per-component `ComponentCoverage` instead of coercing to zero.

### Unified catalog, MPI, and counterfactuals (`internal/pricing/unified.go`, `mpi.go`, `counterfactual.go`)

- `DefaultUnifiedCatalog()` loads Bedrock/Copilot catalog rows (`LoadBedrockCatalog`), embedded Claude subscription quota weights (`internal/ledger/quotaweights/weights.json` via `LoadClaudeSubscriptionRates`), and pinned OpenRouter/Kilo cards (`FromCard`, `FromMPIRateCard`) into one `UnifiedCatalog`.
- `ComputeMPI(rates, shape, anchor)` computes the Personal Pricing Index against `DefaultWorkhorseShape()` or a profile's observed workload shape and `DefaultMPIAnchor()` (`WeeksPerMonth = 52.0 / 12.0`).
- `RepriceCounterfactual` and `CompareCounterfactuals` reprice a workload shape across candidate cards at either observed or settled parity cache-hit rates (`ObservedCacheHitRate`) to isolate active-token savings from cache-locality effects.

---

## Subscription capacity, account pools, and project amortization

Implemented in `internal/pricing/capacity.go` (`SubscriptionModelVersion = "fee_over_capacity-v1"`) and configured via `internal/config/config.go`:

- **Capacity arithmetic.** `ShadowFromCapacity(m, sub)` computes `tokens × (fee_usd / capacity_tokens)` at 100% utilization for the active window (`5h` = 300 minutes, `7d` = 10,080 minutes, or monthly). When capacity is unmeasured or invalid (`sub.Valid()`), it returns `null` with a named reason — never a placeholder rate or `fee / observed_tokens`.
- **Account-pool aliasing.** `ResolveAccountPool(credential, aliases)` models capacity per account pool, defaulting to one pool per distinct credential until shared-account aliases (`AccountPoolAlias`) are declared in config. Confirmed shared credentials merge into one pool and report their shared membership explicitly.
- **Project amortization.** `AmortizeByProject(WindowAmortizationInput)` preserves fleet-level capacity and amortized rate as the canonical account/window truth, while allocating per-project shares by observed quota-weight share per window. Every per-project figure is labelled `estimated` with coverage, never presented as actual spend, and stays `null` wherever window capacity is unmeasured.

---

## Cache-read quota experiment harness

Implemented in `internal/quota/cache_experiment.go` and exposed via `tokenbadger pricing experiment` (`cmd/tokenbadger/pricing.go`):

- **Strictly on-demand and opt-in.** The harness never runs automatically or on a timer. It requires an explicit CLI invocation targeting one operator-selected isolated account that exposes a `WindowStateReader` channel.
- **Spend cap and contamination guards.** `ExperimentConfig.Validate()` enforces a default cap of **36 matched requests** (e.g., 3 prompt sizes × 3 arms × 4 repetitions) and a hard ceiling of **one window** on one isolated account. Before and after every probe, `checkBetweenRequestContamination` and `checkDuringRequestAnomaly` abort immediately on outside traffic or anomalous quota jumps; a full-window burn is reported as an aborted/failed run.
- **Weight estimation.** `fitQuotaWeights` solves the 4-component linear system (`a[input]`, `a[output]`, `a[cache_read]`, `a[cache_write]`) via `invert4x4` and classifies whether cache reads consume quota (Branch A) or are free against the window (Branch B).

---

## Base-plus-spill allocation

Implemented in `internal/pricing/spill.go`:

- `AllocateBasePlusSpill(SpillInput)` takes workload units (`SpillUnit`), sunk subscription pools with explicit `WindowShape`, and an explicit `QuotaWeightsSpec` (`NewBranchAWeights`, `NewBranchBWeights`, or empirically fitted `NewMeasuredWeights` from `internal/ledger/quotaweights`).
- Units are ranked by value density (metered dollar savings per unit of quota consumed) and packed greedily into sunk `$0`-marginal subscription windows first, spilling overflow or ineligible units onto metered routes.
- Because the cache-read quota branch is an explicit input on `WindowAllocation`, advice always discloses which branch produced the recommendation.

---

## Human recorded verdicts

Implemented in `internal/ledger/verdicts.go` (SQLite ledger schema v8) and `cmd/tokenbadger/verdict.go`:

- **Three-level scale.** `VerdictValue` accepts `keep`, `redo`, or `discard` — optional and non-blocking, captured at the end of a session or workflow run via `tokenbadger verdict record`. Missing verdicts remain unrecorded and are never coalesced to `discard`.
- **Outcome join.** `CostPerKeptOutcome(ctx, KeptOutcomeFilter)` joins recorded verdicts against priced ledger sessions and emits `KeptOutcomeCost` with both `PricingCoverage` and `VerdictCoverage`, keeping derived rework/correction heuristics out of the quality metric.

---

## Work-deployment metadata-only ingestion

Implemented in `internal/pricing/workmeta.go` and `cmd/tokenbadger/pricing.go`:

- **Metadata-only by construction.** `ParseWorkMetadataJSON` and `ParseWorkMetadataCSV` ingest provider Admin API buckets and OTel metric aggregates without reading local transcripts. `checkJSONNoContentFields` rejects any payload containing prompt/response content fields with `ErrContentFieldForbidden`.
- **Grain discipline.** `AttachActualToEvent` refuses to copy day-grain or workspace-grain actuals onto individual request events (`ErrEventGrainAttachment`).
- **Two-dimensional coverage.** `SummarizeWorkMetadata` emits `TwoDimCoverage` tracking token coverage and attribution coverage independently, alongside structured `ProviderFinding` records (including `ReasonNoProviderAPI` for providers without a billing API).

---

## CLI surface

| Command | Purpose | Owning file |
| :--- | :--- | :--- |
| `tokenbadger pricing index` | Normalized cross-channel rate comparison and MPI table/JSON across Bedrock, Copilot, OpenRouter, and Claude subscriptions | `cmd/tokenbadger/pricing.go` |
| `tokenbadger pricing experiment` | Opt-in, spend-capped cache-read quota matched-pair experiment harness | `cmd/tokenbadger/pricing.go`, `internal/quota/cache_experiment.go` |
| `tokenbadger pricing work-import` | Ingest metadata-only Admin API / OTel JSON or CSV aggregates and report two-dimensional coverage | `cmd/tokenbadger/pricing.go`, `internal/pricing/workmeta.go` |
| `tokenbadger verdict record` | Record an optional `keep` \| `redo` \| `discard` human verdict for a session or workflow run | `cmd/tokenbadger/verdict.go`, `internal/ledger/verdicts.go` |
| `tokenbadger verdict list` | List recorded verdicts with optional session/project/verdict filters | `cmd/tokenbadger/verdict.go`, `internal/ledger/verdicts.go` |

---

## Settled rulings and provenance

Preserved from the graduated design ledger (`docs/design/price-model.md`, settled 2026-12-07):

| ID | Ruling / Decision | Date | Owning code |
| :--- | :--- | :--- | :--- |
| RULING-1 | All cost figures assume **100% utilization**: **capacity**, not utilization, is the quantity of interest. | 2026-09-21 | `internal/pricing/capacity.go` |
| RULING-3 | **Rework and correction are rejected** as derived quality metrics; quality is a **recorded human verdict**. | 2026-09-21 | `internal/ledger/verdicts.go`, `cmd/tokenbadger/verdict.go` |
| RULING-5 | Optimization is **advice, never in-path enforcement**. | 2026-09-21 | `internal/pricing/` |
| RULING-6 | Coverage and attribution breadth matter more than penny-exact reconciliation; partial prices with coverage are legal outputs. | 2026-09-21 | `internal/pricing/price.go`, `internal/ledger/price/` |
| RULING-7 | **GLM is dropped** after 2026-09-30; z.ai rows remain in [`rate-cards.md`](rate-cards.md) only as historical comparators. | 2026-09-21 | `internal/pricing/card.go` |
| DESIGN-1 | **Tokens are the primitive** (designer decision; owner may overturn): `cost = Σ(tokens × rate)`. | 2026-09-21 | `internal/pricing/`, `internal/ledger/price/` |
| DESIGN-2 | Scope includes the **work environment**, metered at API prices (designer decision; owner may overturn). | 2026-09-21 | `internal/pricing/workmeta.go`, `cmd/tokenbadger/pricing.go` |
| OQ-PM1 | **Cache-read quota experiment is on-demand opt-in** on one isolated account with a window-state channel, never automatic or timer-driven (designer decision; owner may overturn). | 2026-12-07 | `internal/quota/cache_experiment.go`, `cmd/tokenbadger/pricing.go` |
| OQ-PM2 | **Work deployment is metadata-only by construction** — Admin APIs and OTel counters, no transcript reading, two-dimensional coverage (designer decision; owner may overturn). | 2026-12-07 | `internal/pricing/workmeta.go`, `cmd/tokenbadger/pricing.go` |
| OQ-PM3 | **Project amortization is an `estimated` allocation** by observed quota-weight share per window, never presented as actual spend, `null` when capacity is unmeasured (designer decision; owner may overturn). | 2026-12-07 | `internal/pricing/capacity.go`, `internal/pricing/spill.go` |
| OQ-PM4 | **Recorded-verdict capture uses three levels** (`keep` \| `redo` \| `discard`), optional and non-blocking, missing never coalesced to `discard` (designer decision; owner may overturn). | 2026-12-07 | `internal/ledger/verdicts.go`, `cmd/tokenbadger/verdict.go` |
| OQ-PM5 | **Capacity is modeled per account pool**, defaulting to one pool per credential until shared-account aliases are declared in config (designer decision; owner may overturn). | 2026-12-07 | `internal/config/config.go`, `internal/pricing/capacity.go` |
| OQ-PM6 | **Default-route migration is evidence-gated** on measured pinned cache hit rate at or above break-even and all-in fee-inclusive cost (designer decision; owner may overturn; threshold subsequently met in Era 2/3, see [`provider-routing-eras.md`](provider-routing-eras.md)). | 2026-12-07 | `internal/pricing/card.go`, `internal/pricing/schedule.go` |
| OQ-PM7 | **Cache-quota experiment spend cap**: at most one window on one isolated account and 36 matched requests by default, aborting immediately on contamination or anomalous jumps (designer decision; owner may overturn). | 2026-12-07 | `internal/quota/cache_experiment.go`, `cmd/tokenbadger/pricing.go` |
