---
title: "User-Derived Personal Pricing Index (PPI) and Stratified Workload Shapes"
date: 2026-12-17
status: accepted
stage: DECIDED
next: "Complete companion implementation plan against internal/pricing and cmd/tokenbadger, then implement D1-D5 before building tokenbadger run-summary"
tags: [design, pricing, ppi, workload-shape, cli]
summary: "Generalizes the Personal Pricing Index (PPI) so zero personal token mixes, model anchors, or route cards remain baked into TokenBadger: every workload shape is derived from the user's own data (ledger slices by role/model/harness/workspace/window, current run, or external shape file) and normalized against a model-neutral 1:5:0.05:1.25 unit rate card."
vantage:
  status-chip: true
---

# User-Derived Personal Pricing Index (PPI) and Stratified Workload Shapes

**Status:** 2026-12-17. Settled design, not yet implemented in Go. All decisions below are owner rulings.

> **In short.** Replace hardcoded personal snapshots (`MPI`, November 2026 DeepSeek/corpus token mixes, `sol-6.1` anchor, and `streamlake-floor@2026-10-21` default card) with a generic, user-derived **Personal Pricing Index (`PPI`)** whose workload shape comes strictly from the user's own ledger, current run, or explicit shape file, normalized against a model-neutral mathematical unit card.

**Why it matters.** An open-source accounting tool must never bake one developer's historical token mix, anchor model, or marketplace route into its defaults. Worse, a single all-time average hides the fact that different agent roles (such as a judge, a builder, and a designer) have completely different input, cache-read, cache-write, and output ratios, so their true effective cost orderings differ.

**Needs your ruling:** None.

**Reads with:** [`run-summary-cli.md`](run-summary-cli.md) (downstream consumer of `PPI` and `--ppi-shape-file`), [`docs/reference/personal-pricing-index.md`](../reference/personal-pricing-index.md) (original index arithmetic and MPI historical baseline), and [`docs/charter.md`](../charter.md) (open-source, zero-coupling boundary).

---

## 1. Terminology: PPI vs. MPI

- **Personal Pricing Index (`PPI`):** The generic public concept, formula, Go API (`ComputePPI`, `PPIAnchor`, `UnitPPIAnchor`), CLI flags (`--ppi-*`), and JSON fields (`ppi_index`, `ppi_effective_usd_per_mtok`, `ppi_anchor`, `ppi_shape`). Every user computes PPI from their own token mix.
- **`MPI`:** Reserved strictly for private or historical snapshots computed from the author's own November 2026 data (for example in `swarf/` notes). `MPI` must not appear in public CLI flags, JSON output schemas, or new Go identifiers.

---

## 2. Zero Baked-In Personal Data

TokenBadger must contain zero hardcoded personal token mixes, personal model anchors, or personal marketplace default cards at runtime:

1. **Remove personal shape presets:** Delete `DefaultWorkhorseShape()` and `DefaultCorpusShape()` from runtime defaults in `internal/pricing/` and remove `--shape workhorse|corpus` from `tokenbadger pricing index`.
2. **Remove hardcoded model anchor:** Delete `sol-6.1` as the built-in anchor (`DefaultMPIAnchor()`). Replace it with the model-neutral unit anchor ([§3](#3-the-model-neutral-unit-anchor)) plus an optional user override (`--anchor <model>`).
3. **Remove personal default card:** Remove `DefaultCardVersion = "streamlake-floor@2026-10-21"` as a silent fallback when pricing runs without `--card-version`; resolve active rates from the unified catalog instead, and return `null` with `rate_unknown` when a model has no matching rate.
4. **Honest empty state:** When a user's ledger slice or run has zero matching tokens, `pricing index` exits nonzero with a clear diagnostic naming the empty slice, and JSON callers receive `null` with an explicit `null_reason` rather than a fallback constant.

---

## 3. The Model-Neutral Unit Anchor

When the user does not specify `--anchor <model>`, `PPI` normalizes against `UnitPPIAnchor()`:

| Token class | Rate ($ / MTok) | Ratio to input |
| :--- | ---: | ---: |
| Input | `$1.00` | `1.00x` |
| Output | `$5.00` | `5.00x` |
| Cache read | `$0.05` | `0.05x` |
| Cache write (5m) | `$1.25` | `1.25x` |
| **Reference index** | n/a | **`1.00`** |

**Why this unit card:** Across major LLM providers and marketplaces, standard pricing tiers cluster around a collinear `1 : 5 : 0.05 : 1.25` shape (output at `5x` input, cache read at `0.05x` input, short cache write at `1.25x` input). Normalizing against a `$1 / $5 / $0.05 / $1.25` unit card with `reference_index = 1.0` means:

- Any model priced at that standard ratio automatically lands on its exact list input price (`$1.00` input gives `PPI = 1.00`, `$2.00` input gives `PPI = 2.00`, `$4.00` input gives `PPI = 4.00`), regardless of which workload shape the user supplies.
- Models that break that collinearity (for example `0.10x` cache read or `10x` output) move off their list input price in exact proportion to their real cost on the user's workload shape.
- No specific vendor or model name is privileged or hardcoded in the open-source binary.

Users who prefer comparing relative to a specific model in the catalog may pass `--anchor <model>` (which sets `ReferenceIndex` to that model's list input price, or `1.0` if normalizing as a pure multiplier).

---

## 4. Stratified Workload Shapes

A single global token average conflates distinct agent workloads. A judge or reviewer turn has a different cache-hit and output-to-input ratio than a builder turn or a designer turn. TokenBadger supports stratified shapes without hardcoding any fixed list of roles:

### 4.1 `tokenbadger pricing index`

By default, `tokenbadger pricing index` reads the active profile's `ledger.sqlite` (read-only) and derives `WorkloadShape` from the user's own recorded `facts`. Callers can stratify or override the shape with composable filters:

```text
tokenbadger pricing index \
  [--profile <name|path>] \
  [--since <RFC3339>] [--until <RFC3339>] \
  [--role <role>] [--model <model>] [--harness <harness>] [--workspace <path>] \
  [--shape-file <path>] \
  [--anchor <model>] \
  [--as-of <RFC3339>] \
  [--json]
```

- **Mutually exclusive shape sources:** `--shape-file <path>` supplies an explicit JSON `WorkloadShape` (`{"input": ..., "output": ..., "cache_read": ..., "cache_write": ...}`) and cannot be combined with ledger filter flags (`--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`).
- **Echoed provenance:** JSON output always includes `shape_source` (`"ledger"` or `"shape_file"`), the applied filter metadata (profile, time window, role, model, harness, workspace), the exact `shape` counts, and the `anchor` used so every PPI table is self-describing.

### 4.2 `tokenbadger pricing shape`

Add a lightweight read-only subcommand `tokenbadger pricing shape` accepting the same `--profile`, `--since`, `--until`, `--role`, `--model`, `--harness`, and `--workspace` filters and printing a JSON `WorkloadShape` to stdout. Users and external harnesses (such as `seatbench`) can export stratified shapes (for example `judge.json`, `builder.json`, `designer.json`) from their own ledger and pass them into `tokenbadger run-summary --ppi-shape-file`.

---

## 5. Architecture: Pure Math vs. Effectful Reads

- **Pure (`internal/pricing`):** `TokenRates`, `WorkloadShape`, `PPIAnchor`, `UnitPPIAnchor()`, `ComputePPI()`, `UnifiedCatalog.CompareAll()`, and `RepriceCounterfactual()` perform pure arithmetic with zero filesystem, SQLite, or config access.
- **Effectful (`internal/ledger`, `cmd/tokenbadger`):** Reading `ledger.sqlite` (read-only query over `facts` with `WHERE` filters) and reading `--shape-file` JSON live strictly in the CLI/ledger layer and pass the resulting `WorkloadShape` struct into `internal/pricing`.
- **No writes:** Neither `pricing index` nor `pricing shape` mutates `ledger.sqlite`, `config.json`, or any cache file.

---

## 6. Degenerate Inputs, Failure Modes, and Forbidden Behavior

- **Empty ledger or zero matching facts:** Exit nonzero (`1`) with an error naming the active profile and filters (`"pricing index: no ledger facts match the requested slice"`). Never fall back to a hardcoded shape.
- **Zero or negative token sum in `--shape-file`:** Exit `2` on invalid JSON or non-positive `TotalTokens()`.
- **Unknown `--anchor` model:** Exit `1` listing available catalog models or suggesting the default unit anchor.
- **Forbidden behavior:** Never embed personal token counts, personal route card versions, or hardcoded role presets (`judge`, `builder`, `designer`, `workhorse`, `corpus`) as numeric constants in production Go code.

---

## 7. What Done Looks Like

1. `rg "DefaultWorkhorseShape|DefaultCorpusShape|DefaultMPIAnchor|sol-6\.1" internal/pricing cmd/tokenbadger` returns zero matches in production code.
2. `tokenbadger pricing index --role <role> --since <ts>` derives its `WorkloadShape` from `ledger.sqlite` and prints `PPI` normalized to the `1:5:0.05:1.25` unit anchor (or the user's `--anchor`).
3. `tokenbadger pricing shape --role <role> > role-shape.json` produces a valid shape file accepted by `tokenbadger pricing index --shape-file role-shape.json` and `tokenbadger run-summary --ppi-shape-file role-shape.json`.
4. All existing and new unit/CLI tests pass under `just check-ci`.

---

## 8. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | **Rename public index to `PPI`:** Use `Personal Pricing Index` across Go types, CLI flags, JSON keys, and docs; keep `MPI` strictly for historical personal notes. | 2026-12-17 | [§1](#1-terminology-ppi-vs-mpi) | No |
| D2 | **Zero baked-in personal token mixes, model anchors, or route cards:** Derive shapes from user data or explicit input in runtime code, and refuse or emit `null` honestly when empty. | 2026-12-17 | [§2](#2-zero-baked-in-personal-data) | No |
| D3 | **Model-neutral `$1 / $5 / $0.05 / $1.25` unit anchor:** Default `reference_index = 1.0` because it is collinear with standard multi-provider model pricing ratios, with optional `--anchor <model>`. | 2026-12-17 | [§3](#3-the-model-neutral-unit-anchor) | No |
| D4 | **Stratified ledger shapes:** Support `--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`, and `--shape-file`, plus `tokenbadger pricing shape` export. | 2026-12-17 | [§4](#4-stratified-workload-shapes) | No |

---

## Companion Plan Seed

Surfaced during design (for the planner to expand against the tree before implementation):
- `internal/pricing/mpi.go` (rename/replace `DefaultWorkhorseShape`, `DefaultCorpusShape`, `DefaultMPIAnchor`, `ComputeMPI` with `UnitPPIAnchor`, `ComputePPI`, `PPIAnchor`)
- `internal/pricing/unified.go` and `internal/pricing/card.go` (remove `DefaultCardVersion = "streamlake-floor@2026-10-21"` fallback)
- `cmd/tokenbadger/pricing.go` (stratified ledger query in `loadProfileWorkloadShape`, `--shape-file`, `--anchor`, and `pricing shape` subcommand)
- `cmd/tokenbadger/openrouter_endpoints.go` (update `MPI` labels/fields to `PPI`)
- Unit/CLI test fixtures in `internal/pricing/*_test.go` and `cmd/tokenbadger/pricing_test.go` (keep explicit test fixture shapes inside `*_test.go` only).
