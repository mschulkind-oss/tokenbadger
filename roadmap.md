---
title: "Roadmap — tokenbadger"
date: 2026-12-06
status: accepted
tags: [roadmap, planning]
summary: "Unified prioritized roadmap for tokenbadger after merging personal and professional workflows: shipped capabilities, P0–P3 priorities (multi-profile alignment, Claude subscription/MPI unification, multi-machine history merge, codebase convergence), and open design rulings."
vantage:
  status-chip: true
---

# Roadmap — tokenbadger

**Reconciled 2026-12-06:** `tokenbadger` now unifies the personal and professional LLM accounting toolkits into one open-source binary (`cmd/tokenbadger/`). Both the offline multi-store collector/analytics stack (`collect`, `compare`, `report`, `performance`, `quota`, `web`, `agy`) and the persistent SQLite usage ledger, `spend`/`spend today` tables, Bedrock spend engine, live activity observer, React dashboard, and pricing-index tools now ship in one repository.

Obsolete and superseded design docs (`quota-web-frontend.md`, `quota-web-frontend-plan.md`, `web-dashboard-ux-redesign.md`, `usage-ledger-plan.md`) have been removed; private/historical extraction records live in `swarf/`.

---

## Shipped today

| Capability | Status | Anchors |
| :--- | :--- | :--- |
| **Offline multi-store collector & reports** (`collect` schema 3, `report`, `compare`, `requests`, `sources`) | ✅ live | [`cmd/tokenbadger/collect.go`](cmd/tokenbadger/collect.go), [`internal/local/`](internal/local/), [`docs/design/usage-automation.md`](docs/design/usage-automation.md) |
| **Persistent SQLite usage ledger & `spend` CLI** (`spend`, `spend today`, `ledger sync/status/coordinators/series`) | ✅ live | [`internal/ledger/`](internal/ledger/), [`internal/activitycli/`](internal/activitycli/), [`docs/design/sqlite-usage-ledger.md`](docs/design/sqlite-usage-ledger.md), [`docs/reference/ledger-v1.md`](docs/reference/ledger-v1.md) |
| **Bedrock spend engine & offline CUR2 backtest** | ✅ live | [`engines/bedrock-spend/`](engines/bedrock-spend/), [`tools/bedrock_catalog.py`](tools/bedrock_catalog.py), [`docs/reference/offline-billing-backtest.md`](docs/reference/offline-billing-backtest.md) |
| **Personal Pricing Index (MPI) & subscription index** | ✅ live | [`internal/pricing/`](internal/pricing/), [`tools/pricing_index.py`](tools/pricing_index.py), [`docs/reference/personal-pricing-index.md`](docs/reference/personal-pricing-index.md), [`docs/research/pricing-index-subscription.md`](docs/research/pricing-index-subscription.md) |
| **Quota daemon, edge correlation, multi-plan eras & AGY capture** | ✅ live | [`internal/quota/`](internal/quota/), [`internal/agy/`](internal/agy/), [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go), [`docs/reference/antigravity-quota-model.md`](docs/reference/antigravity-quota-model.md) |
| **Speed/context/TTFT performance analytics** (timing grains never pooled) | ✅ live | [`internal/aggregate/speed.go`](internal/aggregate/speed.go), [`cmd/tokenbadger/performance.go`](cmd/tokenbadger/performance.go), [`docs/design/performance-analytics.md`](docs/design/performance-analytics.md) |
| **Live activity observation, bounded discovery & optional observer pack** | ✅ live | [`internal/activity/`](internal/activity/), [`internal/collector/`](internal/collector/), [`internal/discovery/`](internal/discovery/), [`pack/`](pack/), [`docs/reference/activity-v1.md`](docs/reference/activity-v1.md) |
| **Web dashboards** (embedded Explore/Quota/Performance UI + React Activity/Usage/Coordinators UI) | ✅ live | [`cmd/tokenbadger/web/`](cmd/tokenbadger/web/), [`frontend/`](frontend/), [`web/`](web/), [`docs/design/web-experienced-user.md`](docs/design/web-experienced-user.md) |
| **Role-based model indices (LiveBench 2.0)** | ✅ live | [`scripts/calculate-role-indices.py`](scripts/calculate-role-indices.py), [`docs/design/role-based-model-indices.md`](docs/design/role-based-model-indices.md) |

---

## Prioritized Roadmap

### P0 — Multi-Profile & Cross-Environment Pricing Alignment

| # | Initiative | Why first | Design anchors |
| :-: | :--- | :--- | :--- |
| **1** | **Unified multi-profile support** — first-class named profiles (e.g., personal vs. work) with isolated state dirs, discovery roots, and credentials, plus cross-profile comparison commands | Personal and professional workflows now live in one binary; switching and comparing profiles cleanly is the prerequisite for every cross-setup report | [`docs/design/tokenbadger-architecture.md`](docs/design/tokenbadger-architecture.md), [`docs/reference/discovery-walk-bounds.md`](docs/reference/discovery-walk-bounds.md) |
| **2** | **Claude subscription ↔ Personal Pricing Index (MPI) alignment** — unify `tools/pricing_index.py`, `internal/ledger/quotaweights/`, `engines/bedrock-spend/catalog.json`, and `internal/pricing/` rate cards + MPI into one Go pricing layer | Lets you compare Claude subscriptions (5h/weekly quota bars + list-price equivalent), Bedrock metered, Copilot, OpenRouter, and Antigravity on one normalized scale across profiles | [`docs/reference/personal-pricing-index.md`](docs/reference/personal-pricing-index.md), [`docs/research/pricing-index-subscription.md`](docs/research/pricing-index-subscription.md), [`docs/design/price-model.md`](docs/design/price-model.md), [`docs/design/subscription-and-routing-strategy.md`](docs/design/subscription-and-routing-strategy.md) |

### P1 — Multi-Machine History Unification

| # | Initiative | Why next | Design anchors |
| :-: | :--- | :--- | :--- |
| **3** | **Multi-machine history unification** — export, merge, and deduplicate usage ledger facts and quota readings across multiple machines sharing the same subscription or billing account | Lifts the v1 single-machine boundary in [`docs/design/usage-ledger.md`](docs/design/usage-ledger.md) §2 so a Claude subscription or metered account used from laptop + workstation + jails reconciles as one accurate quota/spend history | [`docs/design/sqlite-usage-ledger.md`](docs/design/sqlite-usage-ledger.md), [`docs/design/usage-ledger.md`](docs/design/usage-ledger.md) |

### P2 — Codebase & Surface Convergence

| # | Initiative | Why | Design anchors |
| :-: | :--- | :--- | :--- |
| **4** | **Unify duplicate internal packages** — merge `internal/activityquota/` into `internal/quota/` and `internal/discovery/` into `internal/config/`, plus `internal/deploy/` into `tokenbadger service` | Eliminates the transitional package split created during the merge; aligns with the single-durable-root and one-writer invariants | [`docs/design/tokenbadger-architecture.md`](docs/design/tokenbadger-architecture.md), [`docs/reference/activity-quota-backend.md`](docs/reference/activity-quota-backend.md) |
| **5** | **Retire legacy `internal/usage` (`usage.sqlite`)** — delete the October ingestion engine once ledger parity is verified across all host profiles | Removes ~17k lines of superseded indexing code and speeds up the Go test suite significantly (gated on [`OQ-L4`](docs/design/sqlite-usage-ledger.md#OQ-L4)) | [`docs/design/sqlite-usage-ledger.md`](docs/design/sqlite-usage-ledger.md) |
| **6** | **Converge web dashboards & HTTP servers** — redesign and unify `cmd/tokenbadger/web/static/` (`tokenbadger web`) and `frontend/` (`tokenbadger activity serve`) into one web UI and server | Removes duplicate HTTP serving, replaces the rough current activity UI design, and lets Activity, Coordinators, Usage Ledger, Quota, Explore, and Performance live in one dashboard | [`docs/design/web-ui-redesign.md`](docs/design/web-ui-redesign.md), [`docs/design/web-experienced-user.md`](docs/design/web-experienced-user.md), [`docs/design/activity-architecture.md`](docs/design/activity-architecture.md) |

### P3 — Open Design Rulings & Extensions

These operator-gated questions remain open in their source docs; nothing in P0–P2 is blocked from starting, and each ruling unlocks its specific follow-up:

| Doc | Open questions | What ruling releases |
| :--- | :--- | :--- |
| [`docs/design/sqlite-usage-ledger.md`](docs/design/sqlite-usage-ledger.md) | `OQ-L1`–`OQ-L5` | Local session/agent ID display, launcher task labels on worker rows, legacy October import, deletion of `internal/usage` |
| [`docs/design/tokenbadger-architecture.md`](docs/design/tokenbadger-architecture.md) | Architecture alignment | One derivation per number, single durable-root resolver, dead-state deletion policy |
| [`docs/design/price-model.md`](docs/design/price-model.md) & [`docs/design/subscription-and-routing-strategy.md`](docs/design/subscription-and-routing-strategy.md) | `OQ-PM1`–`OQ-PM7`, routing strategy | Cache-read quota experiment, pinned-route migration threshold, designer/workhorse capacity mix |
| [`docs/design/usage-ledger.md`](docs/design/usage-ledger.md) & [`docs/research/provider-billing-apis.md`](docs/research/provider-billing-apis.md) | `OQ-4`, `OQ-R1`, `OQ-7`, `OQ-10` | Provider billing API reconciliation (Kilo/Copilot/OpenRouter) and credential provisioning |
| [`docs/design/pi-capture-contract.md`](docs/design/pi-capture-contract.md) | `OQ-PI1`–`OQ-PI3` | Pi-side capture of provider-reported cache split, allowlisted headers, and credential fingerprints |
| [`docs/design/agy-token-accounting.md`](docs/design/agy-token-accounting.md) | `OQ-AGY1`–`OQ-AGY2` | Model attribution fallback and unmetered session handling for AGY totals |
| [`docs/design/detector-registry.md`](docs/design/detector-registry.md) & [`docs/design/hindsight-key-archaeology.md`](docs/design/hindsight-key-archaeology.md) | `OQ-DR1`–`OQ-DR4`, `OQ-HK1`–`OQ-HK6` | Separate design-seat benchmark track (does not gate accounting/quota/pricing work) |
