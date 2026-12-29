---
title: "Roadmap — tokenbadger"
date: 2026-12-29
status: accepted
tags: [roadmap, planning]
summary: "Prioritized roadmap for tokenbadger: shipped capabilities, P0 core accounting/PPI/wire priorities, P1 downstream CLI and hygiene, and external/approval waits."
vantage:
  status-chip: true
---

# Roadmap — tokenbadger

**Reconciled 2026-12-29:** `tokenbadger` unifies offline agent usage collection, a persistent SQLite usage ledger, native subscription quota collectors, local `yeet.cx` eBPF wire-usage capture, pricing analytics, and a read-only web dashboard into one open-source binary. Priority order places verified static-analysis P0 defects and unblocking dependencies first, followed by P1 remediation, downstream CLI/hygiene, P2 polish, and gap closure.

---

## Shipped today

| Capability | Status | Anchors |
| :--- | :--- | :--- |
| **Offline multi-store collector & reports** (`collect` schema 3, `report`, `compare`, `requests`, `sources`) | ✅ live | [`cmd/tokenbadger/collect.go`](cmd/tokenbadger/collect.go), [`internal/local/`](internal/local/), [`docs/reference/usage-report.md`](docs/reference/usage-report.md) |
| **Named multi-profile support** (`profile` subcommands, isolated state dirs, discovery roots & credentials) | ✅ live | [`internal/config/`](internal/config/), [`docs/reference/tokenbadger-architecture.md`](docs/reference/tokenbadger-architecture.md), [`docs/reference/discovery-walk-bounds.md`](docs/reference/discovery-walk-bounds.md) |
| **Persistent SQLite usage ledger, `spend` CLI & reconciliation matrices** (`spend`, `spend today`, `ledger sync/status/coordinators/series/export/merge/reconcile`, standardized per-provider good-period reconciliation matrices, AGY brain & rotated statusline ingestion, Pi automode/recap-usage sidecars, XDG storage tiering, `paths --json`, bounded WAL & cache caps) | ✅ live | [`internal/ledger/`](internal/ledger/), [`internal/reconcile/`](internal/reconcile/), [`internal/activitycli/`](internal/activitycli/), [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md), [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md), [`docs/reference/ledger-v1.md`](docs/reference/ledger-v1.md) |
| **Bedrock spend engine & offline CUR2 backtest** | ✅ live | [`engines/bedrock-spend/`](engines/bedrock-spend/), [`tools/bedrock_catalog.py`](tools/bedrock_catalog.py), [`docs/reference/offline-billing-backtest.md`](docs/reference/offline-billing-backtest.md) |
| **Price model, subscription index & verdict tracking** (`pricing index\|experiment\|work-import`, `verdict record\|list` with batch JSONL stdin & structured tags) | ✅ live | [`internal/pricing/`](internal/pricing/), [`internal/ledger/verdicts.go`](internal/ledger/verdicts.go), [`internal/quota/cache_experiment.go`](internal/quota/cache_experiment.go), [`cmd/tokenbadger/pricing.go`](cmd/tokenbadger/pricing.go), [`cmd/tokenbadger/verdict.go`](cmd/tokenbadger/verdict.go), [`docs/reference/price-model.md`](docs/reference/price-model.md) |
| **Quota daemon, native collectors, edge correlation, multi-plan eras, Waybar/Sidescope & AGY capture** (`quota watch`, `quota waybar`, `quota export --json` with model-family grouping & expired bucket dedupe, `quota usage --by workspace`, `agy series`, Ultra 5x/20x plan resolution, `statusline.jsonl` tailing & probed `yolo host` systemd units) | ✅ live | [`internal/quota/`](internal/quota/), [`internal/agy/`](internal/agy/), [`internal/derive/antigravity_usage.go`](internal/derive/antigravity_usage.go), [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go), [`docs/reference/native-quota-source.md`](docs/reference/native-quota-source.md), [`docs/reference/antigravity-quota-model.md`](docs/reference/antigravity-quota-model.md), [`docs/reference/agy-token-accounting.md`](docs/reference/agy-token-accounting.md) |
| **Speed/context/TTFT performance analytics** (timing grains never pooled) | ✅ live | [`internal/derive/speed.go`](internal/derive/speed.go), [`cmd/tokenbadger/performance.go`](cmd/tokenbadger/performance.go), [`docs/reference/performance-analytics.md`](docs/reference/performance-analytics.md) |
| **Live activity observation, bounded discovery & optional observer pack** | ✅ live | [`internal/activity/`](internal/activity/), [`internal/collector/`](internal/collector/), [`internal/config/discovery.go`](internal/config/discovery.go), [`pack/`](pack/), [`docs/reference/activity-v1.md`](docs/reference/activity-v1.md) |
| **Local `yeet` eBPF wire-usage fallback stack** (`ledger wire ingest\|status`, `wire_events` schema v14, `pack/yeet-tap/` including OpenSSL, `rustls`, Go `crypto/tls` for `agy` with 91s parallel startup and 100% `S`/`T`→`W` match on `53e82ce`, Bedrock EventStream, and ephemeral loopback bridge auto-detection) | ✅ live | [`internal/ledger/wire_events.go`](internal/ledger/wire_events.go), [`internal/activitycli/ledger_wire.go`](internal/activitycli/ledger_wire.go), [`pack/yeet-tap/`](pack/yeet-tap/), [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md) |
| **Agent Efficiency & Resource Observatory** (`spend today --include-wire`, `performance --section wire\|breakdown\|cold-cache`, `ledger efficiency\|cold-cache`, `resource_samples`) | ✅ live | [`internal/ledger/efficiency.go`](internal/ledger/efficiency.go), [`internal/ledger/cold_cache.go`](internal/ledger/cold_cache.go), [`internal/ledger/resource_samples.go`](internal/ledger/resource_samples.go), [`internal/resstat/`](internal/resstat/), [`docs/reference/agent-efficiency-observatory.md`](docs/reference/agent-efficiency-observatory.md) |
| **Web dashboard** (converged read-only `internal/server` + React/TypeScript `frontend/` shell: Today, Activity, Quota, Projects, Models, Cache, Coordination, Session detail) | ✅ live | [`cmd/tokenbadger/web.go`](cmd/tokenbadger/web.go), [`internal/server/`](internal/server/), [`frontend/`](frontend/), [`web/`](web/), [`docs/reference/web-ui-redesign.md`](docs/reference/web-ui-redesign.md) |
| **Exact-commit pre-tag release gate & `prose-style` `CHANGELOG.md`** (`TOKENBADGER-12`, `43efcbc`) | ✅ live | [`CHANGELOG.md`](CHANGELOG.md), [`tools/release-gate/`](tools/release-gate/), [`docs/reference/release-process.md`](docs/reference/release-process.md) |
| **One-shot hermetic run summary CLI** (`run-summary --home --format json\|text`, schema v1, `<5m` cold drops, unpooled TTFT, user-derived `PPI`) | ✅ live | [`cmd/tokenbadger/run_summary.go`](cmd/tokenbadger/run_summary.go), [`internal/derive/run_summary.go`](internal/derive/run_summary.go), [`docs/reference/run-summary-cli.md`](docs/reference/run-summary-cli.md) |

---

## P0: Core Accounting, PPI, and Wire Reconciliation

1. [Static-analysis audit P0 remediation (7 critical defects)](docs/design/audit-remediation-p0.md) ([implementation plan](docs/design/audit-remediation-p0-plan.md)) — first because it fixes live Bearer-token and demo-mode privacy leaks, runtime crashes/panics, the broken offline Quota UI, and fabricated `fitDecay` analytics.
2. [Eliminate `quota watch` CPU/RSS/D-state hotspot and lower `tokenbadger-activity.service` priority](internal/quota/service.go) — resolve remaining continuous CPU/RSS/D-state disk-scan hotspots in `quota watch` (`internal/quota/`) and apply `Slice=batch.slice` / `Nice=15` / `CPUWeight=idle` to `tokenbadger-activity.service` (`TOKENBADGER-26-quota-watch-continuous-cpu-and-ram`).
3. [Bound unrotated JSONL logs and caches](internal/quota/) — add size caps, rotation, and retention for `quota_telemetry.jsonl` and `quota_probe_debug.jsonl`, prune stale `quota_session_cache.json`, and cap `accounting-cache/`, `quota-cache/`, and OpenRouter cache files (`internal/quota/`, `internal/ledger/`, `TOKENBADGER-27-bound-unrotated-jsonl-and-caches`).
4. [User-derived Personal Pricing Index (`PPI`) and stratified workload shapes](docs/design/personal-pricing-index-v2.md) ([implementation plan](docs/design/personal-pricing-index-v2-plan.md)) — removes all baked-in personal token mixes, `sol-6.1` anchor, and `streamlake-floor` default card in favor of ledger-derived stratified shapes (`--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`), `tokenbadger pricing shape`, and the model-neutral `1:5:0.05:1.25` unit anchor.
5. [Remaining `yeet-tap` and Antigravity reconciliation polish](docs/reference/yeet-wire-usage-stack.md) — price `gemini-4-*` rows in `wire_events`, add `+25–30s` lag handling in `quota correlate` (building on `R² = 0.978–0.985` at `+25s` on `53e82ce`), accumulate multi-hour float32 edges across Hydrogen/Neon/Carbon, and close statically-linked Bun/`claude` blind spots (`SYSADMIN-10`, `TOKENBADGER-11`).
6. [Codex calibration reporting fix](internal/derive/calibration.go) — recognize `gpt-6.3-astra`, use the `$100` Codex subscription fee instead of Metamuse's, and emit honest uncalibrated status without fabricated fit statistics when recent attribution is empty.

## P1: Downstream CLI, Developer Loop, and Doc Hygiene

1. [Static-analysis audit P1 remediation (110 high-impact defects)](docs/design/audit-remediation-p1.md) ([implementation plan](docs/design/audit-remediation-p1-plan.md)) — ahead of new features to eliminate panics, silent data loss, double-counting/grain-pooling bugs, and frontend/backend contract drift.
2. [Configurable extra relative sub-home paths across host and jail home roots](internal/config/home_roots.go) — support a user-configurable list of extra relative sub-home paths (e.g., `.local/state/tillr/agy-home/.gemini/antigravity-cli`) applied across all discovered host, jail, and sandbox home roots (`internal/config/home_roots.go`, `internal/ledger/collect/roots.go`, `internal/agy/series.go`, `TOKENBADGER-29-configurable-extra-agy-subhomes`).
3. [Pricing catalog CLI export and batch session lookup](engines/bedrock-spend/catalog.json) — add `tokenbadger pricing export --json` and `tokenbadger ledger session --sessions id1,id2 --format json` (`TOKENBADGER-16`) so downstream tools pull canonical rates and per-run attribution in one call.
4. [Root `--help` contract](cmd/tokenbadger/main.go) — make `tokenbadger --help` / `-h` exit `0` on stdout with runnable examples (`goldfish check --level 1`) while keeping unknown commands nonzero.
5. [Test timing in `just test` and `internal/activitycli` test speed](Justfile) — surface per-test timing in the normal `just test` loop and reduce `internal/activitycli`'s multi-minute runtime.
6. [Stale doc anchor repair and superseded doc retirement](docs/archive/token-badger-overhaul.md) — repair the 13 stale anchors reported by `just check-doc-anchors` across overhaul/UI docs and QA records.
7. [Per-jail self-cost query endpoint](cmd/tokenbadger/web.go) — expose a workspace-scoped model usage and cost query (`GET /api/v1/workspace-cost` / `tokenbadger cost`) for `yolo-jail`'s host-asserted scoping proxy (`TOKENBADGER-44-in-jail-self-cost-query-endpoint`).
8. [Rewrite Python `bedrock-spend` engine and scripts to Go](engines/bedrock-spend/) — port `engines/bedrock-spend/*.py` and `.pi/skills/spend-breakdown/scripts/spend_breakdown.py` to Go and remove the 30 Python files flagged by `repo-audit --checks stack tokenbadger` (`TOKENBADGER-42-rewrite-bedrock-spend-python-to-go`).

## P2: Static-Analysis Polish and Test/CI Gaps

1. [Static-analysis audit P2 remediation (113 moderate defects)](docs/design/audit-remediation-p2.md) ([implementation plan](docs/design/audit-remediation-p2-plan.md)) — resolves moderate state/hook glitches, accessibility issues, and tooling edge cases across all 10 slices.
2. [Static-analysis audit gap closure (40 unwired controls, dead code, and test/CI gaps)](docs/design/audit-remediation-gaps.md) ([implementation plan](docs/design/audit-remediation-gaps-plan.md)) — closes test/CI blind spots, removes dead legacy modules, and wires unrendered diagnostics.

## Blocked and External Waits

1. [Durable Pi usage receipts and common physical-attempt identity](docs/reference/request-evidence.md) — waits on cross-repo contract agreement (`DOTFILES-21`, `YOLO-JAIL-129`) before schema or rollout activation.
2. [Generalize metered-provider reconciliation](internal/reconcile/reconcile.go) — waits on work-setup validation (Claude, Bedrock, Copilot) and organization billing APIs for OpenAI/Anthropic.
3. [Codex compaction accounting and full-window regression validation](docs/research/codex-history-quality.md) — waits on a fresh full Codex quota window (currently parked at 99% for ~5 days).
4. [Ledger and wire storage retention and compaction policy](docs/reference/sqlite-usage-ledger.md) — proposal-only (~462 MB schema-v14 DB); waits on explicit owner approval after point-in-time reconciliation is trusted.
5. [DeepSeek `1214` FP8 floor comparison](docs/research/deepseek-floor-evidence.md) — ongoing matched-work evaluation (`StepFun FP8 -> Morph FP8`).
