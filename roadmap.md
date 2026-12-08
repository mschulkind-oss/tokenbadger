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
| **Offline multi-store collector & reports** (`collect` schema 3, `report`, `compare`, `requests`, `sources`) | ✅ live | [`cmd/tokenbadger/collect.go`](cmd/tokenbadger/collect.go), [`internal/local/`](internal/local/), [`docs/reference/usage-report.md`](docs/reference/usage-report.md) |
| **Persistent SQLite usage ledger & `spend` CLI** (`spend`, `spend today`, `ledger sync/status/coordinators/series/export/merge/reconcile`) | ✅ live | [`internal/ledger/`](internal/ledger/), [`internal/reconcile/`](internal/reconcile/), [`internal/activitycli/`](internal/activitycli/), [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md), [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md), [`docs/reference/ledger-v1.md`](docs/reference/ledger-v1.md) |
| **Bedrock spend engine & offline CUR2 backtest** | ✅ live | [`engines/bedrock-spend/`](engines/bedrock-spend/), [`tools/bedrock_catalog.py`](tools/bedrock_catalog.py), [`docs/reference/offline-billing-backtest.md`](docs/reference/offline-billing-backtest.md) |
| **Personal Pricing Index (MPI), price model & subscription index** (`pricing index\|experiment\|work-import`, `verdict record\|list`) | ✅ live | [`internal/pricing/`](internal/pricing/), [`internal/ledger/verdicts.go`](internal/ledger/verdicts.go), [`internal/quota/cache_experiment.go`](internal/quota/cache_experiment.go), [`cmd/tokenbadger/pricing.go`](cmd/tokenbadger/pricing.go), [`cmd/tokenbadger/verdict.go`](cmd/tokenbadger/verdict.go), [`tools/pricing_index.py`](tools/pricing_index.py), [`docs/reference/price-model.md`](docs/reference/price-model.md), [`docs/reference/personal-pricing-index.md`](docs/reference/personal-pricing-index.md), [`docs/research/pricing-index-subscription.md`](docs/research/pricing-index-subscription.md) |
| **Quota daemon, native collectors, edge correlation, multi-plan eras, Waybar/Sidescope & AGY capture** (`quota watch`, `quota waybar`, `quota export --json`) | ✅ live | [`internal/quota/`](internal/quota/), [`internal/agy/`](internal/agy/), [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go), [`docs/reference/native-quota-source.md`](docs/reference/native-quota-source.md), [`docs/reference/antigravity-quota-model.md`](docs/reference/antigravity-quota-model.md) |
| **Speed/context/TTFT performance analytics** (timing grains never pooled) | ✅ live | [`internal/derive/speed.go`](internal/derive/speed.go), [`cmd/tokenbadger/performance.go`](cmd/tokenbadger/performance.go), [`docs/reference/performance-analytics.md`](docs/reference/performance-analytics.md) |
| **Live activity observation, bounded discovery & optional observer pack** | ✅ live | [`internal/activity/`](internal/activity/), [`internal/collector/`](internal/collector/), [`internal/config/discovery.go`](internal/config/discovery.go), [`pack/`](pack/), [`docs/reference/activity-v1.md`](docs/reference/activity-v1.md) |
| **Local `yeet` eBPF wire-usage fallback stack** (`ledger wire ingest\|status`, `wire_events` schema v9, `pack/yeet-tap/`, `doctor` `wire-tap`) | ✅ live | [`internal/ledger/wire_events.go`](internal/ledger/wire_events.go), [`internal/activitycli/ledger_wire.go`](internal/activitycli/ledger_wire.go), [`pack/yeet-tap/`](pack/yeet-tap/), [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md) |
| **Web dashboards** (embedded five-surface experienced-user UI + React Activity/Usage/Coordinators UI) | ✅ live | [`cmd/tokenbadger/web/`](cmd/tokenbadger/web/), [`frontend/`](frontend/), [`web/`](web/), [`docs/reference/web-experienced-user.md`](docs/reference/web-experienced-user.md) |
| **Role-based model indices (LiveBench 2.0)** | ✅ live | [`scripts/calculate-role-indices.py`](scripts/calculate-role-indices.py), [`docs/reference/role-based-model-indices.md`](docs/reference/role-based-model-indices.md), [`docs/reference/role-based-model-rankings.md`](docs/reference/role-based-model-rankings.md) |

---

## Prioritized Roadmap

### P0 — Multi-Profile & Cross-Environment Pricing Alignment

| # | Initiative | Why first | Design anchors |
| :-: | :--- | :--- | :--- |
| **1** | **Unified multi-profile support** — first-class named profiles (e.g., personal vs. work) with isolated state dirs, discovery roots, and credentials, plus cross-profile comparison commands | Personal and professional workflows now live in one binary; switching and comparing profiles cleanly is the prerequisite for every cross-setup report | [`docs/reference/tokenbadger-architecture.md`](docs/reference/tokenbadger-architecture.md), [`docs/reference/discovery-walk-bounds.md`](docs/reference/discovery-walk-bounds.md) |
| **2** | ✅ **Complete — Claude subscription ↔ Personal Pricing Index (MPI) alignment & price model** — unified `tools/pricing_index.py`, `internal/ledger/quotaweights/`, `engines/bedrock-spend/catalog.json`, and `internal/pricing/` rate cards + MPI into one Go pricing layer, plus schedule-aware cards/calendars/fees, account-pool aliasing, project amortization, base-plus-spill allocation, human recorded verdicts, opt-in cache-quota experiment harness, and metadata-only work-deployment ingestion | Compares Claude subscriptions (5h/weekly quota bars + list-price equivalent), Bedrock metered, Copilot, OpenRouter, and Antigravity on one normalized scale across profiles | [`docs/reference/personal-pricing-index.md`](docs/reference/personal-pricing-index.md), [`docs/research/pricing-index-subscription.md`](docs/research/pricing-index-subscription.md), [`docs/reference/price-model.md`](docs/reference/price-model.md), [`docs/design/subscription-and-routing-strategy.md`](docs/design/subscription-and-routing-strategy.md) |
| **3** | ✅ **Shipped — Native quota source of truth (drop `ai-usagebar`, feed Waybar & Sidescope)** (`TOKENBADGER-4`) — native collectors for all tracked vendors (`anthropic`, `antigravity`, `metamuse`, `openai-codex`, `openrouter`, `deepseek`) driven by `quota plans`, `binding`-window semantics (`SelectBindingWindow`), cheap state-backed `tokenbadger quota waybar` output (`{text, tooltip, class}` with graceful hide), stable all-plans `tokenbadger quota export --json` (`schema_version: 1`) for Sidescope, and web UI URL for on-click; all credentials from `yolo` (`TOKENBADGER-2` / `YOLO-JAIL-14`) | Inverts the legacy `ai-usagebar` dependency so `tokenbadger` is the single quota and usage source of truth across CLI, Waybar, and Sidescope | [`docs/reference/native-quota-source.md`](docs/reference/native-quota-source.md), [`internal/quota/`](internal/quota/), [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go) |
| **4** | ✅ **Shipped — Local `yeet.cx` eBPF wire-usage fallback stack** — `ledger.sqlite` schema v9 `wire_events` table with `request_id` + heuristic deduplication against local transcripts, `tokenbadger ledger wire ingest\|status`, 30s activity-service auto-ingest, `doctor` `wire-tap` check, and optional local signed-out `pack/yeet-tap/` eBPF TLS uprobe + process-tree observer | Captures unlogged LLM callers (`curl`, scripts, unsupported agents) and measures wire-vs-local coverage gaps 100% locally without proxies or prompt storage | [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md), [`docs/research/ebpf-wire-capture.md`](docs/research/ebpf-wire-capture.md), [`pack/yeet-tap/`](pack/yeet-tap/) |
| **5** | ✅ **Shipped — Agent Efficiency & Resource Observatory** — all four slices landed on `main`: `s1` (`a773ed7`: `spend today --include-wire`, `performance --section wire` / `--grain ebpf_wire`), `s3` (`133c845`: `ledger.sqlite` schema v10 `resource_samples` + read-only Linux cgroup/proc/GPU sampler in `activity serve`), `s2` (`9b44cce`: `ledger efficiency` / `performance --section breakdown` session wall-clock time partitioning), and `s4` (`8165a23`: `ledger cold-cache` / `performance --section cold-cache` cold-cache root-cause attribution) | Expands TokenBadger to optimize both dollars and wall-clock/compute time, directly diagnosing why prompt caches go cold (long local builds/tests vs. human idle vs. provider 429 storms vs. model switches) | [`docs/design/agent-efficiency-observatory.md`](docs/design/agent-efficiency-observatory.md), [`docs/design/agent-efficiency-observatory-plan.md`](docs/design/agent-efficiency-observatory-plan.md) |
| **6** | **Expand `pack/yeet-tap/` wire coverage (HTTP/2 + HPACK & `rustls`)** — queued in `tillr`: add pure-JS HTTP/2 + HPACK frame decoding (for HTTP/2 LLM clients like `curl --http2`, `httpx`, modern Node/undici) and `rustls` uprobe support (for Codex and Rust agents), following the split-BPF / zero-`yeet:*` decoder patterns from `yeet-src/httpscope` while remaining strictly content-free | Covers modern HTTP/2 and Rust-based agents through the same low-maintenance, agent-agnostic wire parser instead of chasing per-agent transcript schemas | [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md), [`pack/yeet-tap/`](pack/yeet-tap/) |

### P1 — Multi-Machine History Unification

| # | Initiative | Why next | Design anchors |
| :-: | :--- | :--- | :--- |
| **3** | **Multi-machine history unification** — ✅ **shipped (`ledger export` / `ledger merge`)**: portable JSONL bundle export, idempotent merge, and deduplication of usage ledger runs, facts, requests, and quota readings across multiple machines sharing the same subscription or billing account (`internal/ledger/export.go`, `internal/ledger/merge_bundle.go`, `internal/activitycli/ledger.go`) | Lifts the v1 single-machine boundary in [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md#storage-one-writer-and-multi-machine-portability) so a Claude subscription or metered account used from laptop + workstation + jails reconciles as one accurate quota/spend history | [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md), [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md) |

### P2 — Codebase & Surface Convergence

| # | Initiative | Why | Design anchors |
| :-: | :--- | :--- | :--- |
| **4** | ✅ **Complete — Unify duplicate internal packages** — merged `internal/activityquota/` into `internal/quota/activity/`, `internal/discovery/` into `internal/config/`, and `internal/deploy/` into `internal/quota/service.go` (`tokenbadger quota service`), and retired `internal/aggregate/` and `internal/report/` into `internal/derive/` and `internal/local/` | Eliminated the transitional package splits created during the merge; aligned with the single-durable-root and one-writer invariants | [`docs/reference/tokenbadger-architecture.md`](docs/reference/tokenbadger-architecture.md), [`docs/reference/activity-quota-backend.md`](docs/reference/activity-quota-backend.md) |
| **5** | ✅ **Complete — Retire legacy `internal/usage` (`usage.sqlite`)** — deleted the October ingestion engine, its tests, and `cache` CLI callers while keeping v1 wire types in `internal/ledger/usagev1/` and `engines/bedrock-spend/` pricing code | Removes ~17k lines of superseded indexing code and speeds up the Go test suite significantly (decided in [`OQ-L4`](docs/reference/sqlite-usage-ledger.md#settled-decisions)) | [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md) |
| **6** | **Converge web dashboards & HTTP servers** — redesign and unify `cmd/tokenbadger/web/static/` (`tokenbadger web`) and `frontend/` (`tokenbadger activity serve`) into one web UI and server | Removes duplicate HTTP serving, replaces the rough current activity UI design, and lets Activity, Coordinators, Usage Ledger, Quota, Explore, and Performance live in one dashboard | [`docs/design/web-ui-redesign.md`](docs/design/web-ui-redesign.md), [`docs/reference/web-experienced-user.md`](docs/reference/web-experienced-user.md), [`docs/design/activity-architecture.md`](docs/design/activity-architecture.md) |

### P3 — Open Design Rulings & Extensions

These operator-gated questions remain open in their source docs; nothing in P0–P2 is blocked from starting, and each ruling unlocks its specific follow-up:

| Doc | Open questions | What ruling releases |
| :--- | :--- | :--- |
| [`docs/design/subscription-and-routing-strategy.md`](docs/design/subscription-and-routing-strategy.md) | [`OQ-SR1`](docs/design/subscription-and-routing-strategy.md#OQ-SR1) | Subscription and routing strategy above the $20/mo AGY baseline ([`price-model.md`](docs/reference/price-model.md#settled-rulings-and-provenance) graduated to `docs/reference/`) |
| [`docs/research/provider-billing-apis.md`](docs/research/provider-billing-apis.md) | `OQ-R1` | Credential provisioning for provider billing API reconciliation (Copilot/OpenRouter) |
