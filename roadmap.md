---
title: "Roadmap — tokenbadger"
date: 2026-12-11
status: accepted
tags: [roadmap, planning]
summary: "Unified prioritized roadmap for tokenbadger after merging personal and professional workflows: shipped capabilities, P0–P3 priorities (AGY/jail quota attribution, service reliability, web UI convergence), and open design rulings."
vantage:
  status-chip: true
---

# Roadmap — tokenbadger

**Reconciled 2026-12-11:** `tokenbadger` unifies the personal and professional LLM accounting toolkits into one open-source binary (`cmd/tokenbadger/`). Multi-profile support, unified Go pricing/MPI, native quota collectors (replacing `ai-usagebar` for Waybar and Sidescope), local `yeet.cx` eBPF wire-usage fallback, and multi-machine ledger export/merge have all shipped; active work focuses on AGY/jail quota attribution, service/CLI reliability, and converging the two web dashboards into one React shell.

Obsolete and superseded design docs (`quota-web-frontend.md`, `quota-web-frontend-plan.md`, `web-dashboard-ux-redesign.md`, `usage-ledger-plan.md`) have been removed; private/historical extraction records live in `swarf/`.

---

## Shipped today

| Capability | Status | Anchors |
| :--- | :--- | :--- |
| **Offline multi-store collector & reports** (`collect` schema 3, `report`, `compare`, `requests`, `sources`) | ✅ live | [`cmd/tokenbadger/collect.go`](cmd/tokenbadger/collect.go), [`internal/local/`](internal/local/), [`docs/reference/usage-report.md`](docs/reference/usage-report.md) |
| **Named multi-profile support** (`profile` subcommands, isolated state dirs, discovery roots & credentials) | ✅ live | [`internal/config/`](internal/config/), [`docs/reference/tokenbadger-architecture.md`](docs/reference/tokenbadger-architecture.md), [`docs/reference/discovery-walk-bounds.md`](docs/reference/discovery-walk-bounds.md) |
| **Persistent SQLite usage ledger & `spend` CLI** (`spend`, `spend today`, `ledger sync/status/coordinators/series/export/merge/reconcile`, XDG storage tiering, `paths --json`, bounded WAL & cache caps) | ✅ live | [`internal/ledger/`](internal/ledger/), [`internal/reconcile/`](internal/reconcile/), [`internal/activitycli/`](internal/activitycli/), [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md), [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md), [`docs/reference/ledger-v1.md`](docs/reference/ledger-v1.md) |
| **Bedrock spend engine & offline CUR2 backtest** | ✅ live | [`engines/bedrock-spend/`](engines/bedrock-spend/), [`tools/bedrock_catalog.py`](tools/bedrock_catalog.py), [`docs/reference/offline-billing-backtest.md`](docs/reference/offline-billing-backtest.md) |
| **Personal Pricing Index (MPI), price model & subscription index** (`pricing index\|experiment\|work-import`, `verdict record\|list` with batch JSONL stdin & structured tags) | ✅ live | [`internal/pricing/`](internal/pricing/), [`internal/ledger/verdicts.go`](internal/ledger/verdicts.go), [`internal/quota/cache_experiment.go`](internal/quota/cache_experiment.go), [`cmd/tokenbadger/pricing.go`](cmd/tokenbadger/pricing.go), [`cmd/tokenbadger/verdict.go`](cmd/tokenbadger/verdict.go), [`tools/pricing_index.py`](tools/pricing_index.py), [`docs/reference/price-model.md`](docs/reference/price-model.md), [`docs/reference/personal-pricing-index.md`](docs/reference/personal-pricing-index.md), [`docs/research/pricing-index-subscription.md`](docs/research/pricing-index-subscription.md) |
| **Quota daemon, native collectors, edge correlation, multi-plan eras, Waybar/Sidescope & AGY capture** (`quota watch`, `quota waybar`, `quota export --json` with model-family grouping & expired bucket dedupe, `quota usage`, `agy series`, Ultra 5x/20x plan resolution, `statusline.jsonl` tailing & probed `yolo host` systemd units) | ✅ live | [`internal/quota/`](internal/quota/), [`internal/agy/`](internal/agy/), [`internal/derive/antigravity_usage.go`](internal/derive/antigravity_usage.go), [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go), [`docs/reference/native-quota-source.md`](docs/reference/native-quota-source.md), [`docs/reference/yolo-host-capability-probe.md`](docs/reference/yolo-host-capability-probe.md), [`docs/reference/quota-usage-attribution.md`](docs/reference/quota-usage-attribution.md), [`docs/reference/antigravity-quota-model.md`](docs/reference/antigravity-quota-model.md), [`docs/reference/agy-token-accounting.md`](docs/reference/agy-token-accounting.md) |
| **Speed/context/TTFT performance analytics** (timing grains never pooled) | ✅ live | [`internal/derive/speed.go`](internal/derive/speed.go), [`cmd/tokenbadger/performance.go`](cmd/tokenbadger/performance.go), [`docs/reference/performance-analytics.md`](docs/reference/performance-analytics.md) |
| **Live activity observation, bounded discovery & optional observer pack** | ✅ live | [`internal/activity/`](internal/activity/), [`internal/collector/`](internal/collector/), [`internal/config/discovery.go`](internal/config/discovery.go), [`pack/`](pack/), [`docs/reference/activity-v1.md`](docs/reference/activity-v1.md) |
| **Local `yeet` eBPF wire-usage fallback stack** (`ledger wire ingest\|status`, `wire_events` schema v9, `pack/yeet-tap/`, `doctor` `wire-tap`) | ✅ live | [`internal/ledger/wire_events.go`](internal/ledger/wire_events.go), [`internal/activitycli/ledger_wire.go`](internal/activitycli/ledger_wire.go), [`pack/yeet-tap/`](pack/yeet-tap/), [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md) |
| **Agent Efficiency & Resource Observatory** (`spend today --include-wire`, `performance --section wire\|breakdown\|cold-cache`, `ledger efficiency\|cold-cache`, schema v10 `resource_samples`) | ✅ live | [`internal/ledger/efficiency.go`](internal/ledger/efficiency.go), [`internal/ledger/cold_cache.go`](internal/ledger/cold_cache.go), [`internal/ledger/resource_samples.go`](internal/ledger/resource_samples.go), [`internal/resstat/`](internal/resstat/), [`docs/reference/agent-efficiency-observatory.md`](docs/reference/agent-efficiency-observatory.md) |
| **Web dashboard** (converged read-only `internal/server` + React/TypeScript `frontend/` shell: Today, Activity, Quota, Projects, Models, Cache, Coordination, Session detail) | ✅ live | [`cmd/tokenbadger/web.go`](cmd/tokenbadger/web.go), [`internal/server/`](internal/server/), [`frontend/`](frontend/), [`web/`](web/), [`docs/reference/web-ui-redesign.md`](docs/reference/web-ui-redesign.md), [`docs/reference/web-experienced-user.md`](docs/reference/web-experienced-user.md) |
| **Role-based model indices (LiveBench 2.0)** | ✅ live | [`scripts/calculate-role-indices.py`](scripts/calculate-role-indices.py), [`docs/reference/role-based-model-indices.md`](docs/reference/role-based-model-indices.md), [`docs/reference/role-based-model-rankings.md`](docs/reference/role-based-model-rankings.md) |

---

## Prioritized Roadmap

### P0 — Core Accounting, Quota, & Wire Observatory

| # | Initiative | Why first | Design anchors |
| :-: | :--- | :--- | :--- |
| **1** | ✅ **Complete — Claude subscription ↔ Personal Pricing Index (MPI) alignment & price model** — unified [`tools/pricing_index.py`](tools/pricing_index.py), `internal/ledger/quotaweights/`, [`engines/bedrock-spend/catalog.json`](engines/bedrock-spend/catalog.json), and `internal/pricing/` rate cards + MPI into one Go pricing layer, plus schedule-aware cards/calendars/fees, account-pool aliasing, project amortization, base-plus-spill allocation, human recorded verdicts, opt-in cache-quota experiment harness, and metadata-only work-deployment ingestion | Compares Claude subscriptions (5h/weekly quota bars + list-price equivalent), Bedrock metered, Copilot, OpenRouter, and Antigravity on one normalized scale | [`docs/reference/personal-pricing-index.md`](docs/reference/personal-pricing-index.md), [`docs/research/pricing-index-subscription.md`](docs/research/pricing-index-subscription.md), [`docs/reference/price-model.md`](docs/reference/price-model.md) |
| **3** | ✅ **Shipped — Native quota source of truth (drop `ai-usagebar`, feed Waybar & Sidescope)** (`TOKENBADGER-4`) — native collectors for all tracked vendors (`anthropic`, `antigravity`, `metamuse`, `openai-codex`, `openrouter`, `deepseek`) driven by `quota plans`, `binding`-window semantics (`SelectBindingWindow`), cheap state-backed `tokenbadger quota waybar` output (`{text, tooltip, class}` with graceful hide), stable all-plans `tokenbadger quota export --json` (`schema_version: 1`) for Sidescope, Ultra 5x/20x plan resolution and `statusline.jsonl` tailing (`bbdd929`), and web UI URL for on-click; all credentials from `yolo` (`TOKENBADGER-2` / `YOLO-JAIL-14`) | Inverts the legacy `ai-usagebar` dependency so `tokenbadger` is the single quota and usage source of truth across CLI, Waybar, and Sidescope | [`docs/reference/native-quota-source.md`](docs/reference/native-quota-source.md), [`internal/quota/`](internal/quota/), [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go) |
| **4** | ✅ **Shipped — Local `yeet.cx` eBPF wire-usage fallback stack** — `ledger.sqlite` schema v9 `wire_events` table with `request_id` + heuristic deduplication against local transcripts, `tokenbadger ledger wire ingest\|status`, 30s activity-service auto-ingest, `doctor` `wire-tap` check, and optional local signed-out `pack/yeet-tap/` eBPF TLS uprobe + process-tree observer | Captures unlogged LLM callers (`curl`, scripts, unsupported agents) and measures wire-vs-local coverage gaps 100% locally without proxies or prompt storage | [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md), [`docs/research/ebpf-wire-capture.md`](docs/research/ebpf-wire-capture.md), [`pack/yeet-tap/`](pack/yeet-tap/) |
| **5** | ✅ **Shipped — Agent Efficiency & Resource Observatory** — all four slices landed on `main`: `s1` (`a773ed7`: `spend today --include-wire`, `performance --section wire` / `--grain ebpf_wire`), `s3` (`133c845`: `ledger.sqlite` schema v10 `resource_samples` + read-only Linux cgroup/proc/GPU sampler in `activity serve`), `s2` (`9b44cce`: `ledger efficiency` / `performance --section breakdown` session wall-clock time partitioning), and `s4` (`8165a23`: `ledger cold-cache` / `performance --section cold-cache` cold-cache root-cause attribution) | Expands TokenBadger to optimize both dollars and wall-clock/compute time, directly diagnosing why prompt caches go cold (long local builds/tests vs. human idle vs. provider 429 storms vs. model switches) | [`docs/reference/agent-efficiency-observatory.md`](docs/reference/agent-efficiency-observatory.md), [`internal/resstat/`](internal/resstat/), [`internal/ledger/efficiency.go`](internal/ledger/efficiency.go), [`internal/ledger/cold_cache.go`](internal/ledger/cold_cache.go) |
| **6** | ✅ **Shipped — Expand `pack/yeet-tap/` wire coverage (HTTP/2 + HPACK, `rustls`, dual-stream audit, Copilot wire pricing & `pi` exact `request_id`)** — shipped pure-JS HTTP/2 + HPACK frame decoding (`735d41c`), split `rustls` BPF uprobe (`d5c86a5`), symmetric transcript→wire & token-drift audit (`b3f7405`), Copilot wire pricing + automatic backfill (`bbfe0d0`: 99.8% priced), and `pi` `providerResponse.headers['x-request-id']` exact matching (`2111d89`); live-verified on `matt-desktop` (`89.6%` 1d wire→transcript coverage, `0` token drift across `84,000` pairs) | Covers modern HTTP/2 and Rust-based agents through one agent-agnostic wire parser and proves zero token drift between wire capture and local transcripts | [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md), [`pack/yeet-tap/`](pack/yeet-tap/) |
| **7** | **Close remaining dual-stream wire capture & unlogged gaps (47.7% → >90% 1d capture)** (`SYSADMIN-10`, `TOKENBADGER-11`) — measure and close the remaining live gaps: (a) why ~49.5% of `pi`/`github-copilot` transcripts (`34,120/68,985` in 1d) bypass host `yeet-tap` (container/jail `libssl`, statically-linked Node/OpenSSL, or loopback bridge ports), (b) `claude` (`0/3,904`) and `global`/Bedrock (`0/268`) 0% capture (statically-linked Bun / container TLS), and (c) the ~10.4% unlogged `github-copilot` wire events (`4,045` / `$40.27` in 1d — verify unindexed transcript roots vs. non-transcript helper calls) | Closes the remaining half of live LLM wire visibility so wire capture and transcript accounting cross-check >90% of all host + jail traffic | [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md), [`pack/yeet-tap/`](pack/yeet-tap/), [`internal/ledger/wire_events.go`](internal/ledger/wire_events.go) |
| **8** | ✅ **Shipped — AGY & jail quota attribution end-to-end** (`TOKENBADGER-3`, `TOKENBADGER-4`, `TOKENBADGER-5`, `TOKENBADGER-6`, `TOKENBADGER-8`) — scanned both `antigravity-cli/brain` and `antigravity/brain` layouts plus host yolo-jail agent homes (`c6e5e9c`, `3555d1b`), added XDG-state statusline capture discovery and live payload mappings (`e52607f`, `bc45ed3`, `dad9597`, `e5d71e4`), partitioned `quota correlate` strictly by `resets_at` window (`5624854`, `e0cbc58`), and shipped `quota usage --by workspace` (`31acaec`, `03be8d0`) | Answering "who burned the current quota window" across jailed and host sessions is a core quota-tracking workflow and is now wired end-to-end | [`docs/reference/antigravity-quota-model.md`](docs/reference/antigravity-quota-model.md), [`docs/reference/quota-usage-attribution.md`](docs/reference/quota-usage-attribution.md), [`docs/reference/agy-token-accounting.md`](docs/reference/agy-token-accounting.md), [`internal/quota/`](internal/quota/), [`internal/agy/`](internal/agy/), [`internal/local/`](internal/local/) |
| **9** | ✅ **Shipped — Quota CLI polish & Good-Citizen storage tiering** (`TOKENBADGER-7`, `TOKENBADGER-9`, `TOKENBADGER-10`) — clarified `quota status` consumed labels (`a5a92ad`), joined edge attribution in `quota edges` (`a03bbab`), removed stale `session-cache` recipes (`c099619`), surfaced failed `doctor` checks (`9203aae`), normalized Antigravity `quota export --json` groups/labels and expired bucket dedupe (`402dab3`), and enforced XDG cache tiering, `paths --json`, bounded SQLite WAL, and cache caps (`611f86c`, `2fbb9e7`, `db7680c`) | Removes misleading quota CLI output, cleans up Sidescope's Antigravity export contract, and bounds local storage growth | [`cmd/tokenbadger/quota.go`](cmd/tokenbadger/quota.go), [`cmd/tokenbadger/doctor.go`](cmd/tokenbadger/doctor.go), [`cmd/tokenbadger/paths.go`](cmd/tokenbadger/paths.go), [`Justfile`](Justfile) |
| **10** | **One-shot `tokenbadger run-summary --home --format json` CLI (`SEATBENCH-2`, `TOKENBADGER-11`)** — generic one-shot CLI for isolated `--home` directories returning normalized tokens/cache, unpooled per-grain timing, and MPI/pricing with explicit JSON `null` + `null_reasons` (pairing with shipped `verdict record` batch JSONL stdin + structured tags `570ecac`, `b32f310`; verified design draft preserved at `refs/tillr/runs/run-item-request-da34d1e35a8-a10-n2` `379bc2e4`) | Lets benchmark harnesses consume TokenBadger token, timing, and MPI metrics without duplicating parser or pricing logic | [`internal/local/`](internal/local/), [`internal/derive/`](internal/derive/), [`internal/pricing/`](internal/pricing/), [`cmd/tokenbadger/verdict.go`](cmd/tokenbadger/verdict.go) |

| **11** | **Repair OpenRouter account billing sync and reconcile three streams** (`SYSADMIN-19-openrouter-account-sync-freshness`) — restore management-key access without changing host policy unilaterally, surface sanitized errors and last-success age, replace truncated 10,000-row sync with bounded, complete historical backfill, then reconcile Pi sessions, transport receipts and provider generation analytics. Classify every provider-only or session-only request; no forced matches. | Supplies independent metered ground truth before changing the accounting model | [`internal/provider/sync.go`](internal/provider/sync.go), [`internal/reconcile/`](internal/reconcile/), [`internal/derive/report.go`](internal/derive/report.go) |
| **12** | **Durable Pi usage receipts and common physical-attempt identity** (`DOTFILES-21-pi-child-transport-recording`, `YOLO-JAIL-129-pi-transport-retention-gap`) — provider-neutral receipt contract with session and transport sharing one physical-attempt key; separate retry identities; nullable failed counters; child, fork and exit coverage; synthetic success, Bedrock-style cache meters and failure fixtures. Keep diagnostic rotation separate; no rollout or schema activation before agreement. | Retention loss blocks exact bidirectional success coverage | [`docs/reference/request-evidence.md`](docs/reference/request-evidence.md), [`docs/reference/yeet-wire-usage-stack.md`](docs/reference/yeet-wire-usage-stack.md), [`internal/local/pi_transport.go`](internal/local/pi_transport.go) |
| **13** | **Generalize metered-provider reconciliation** — OpenRouter first as the control group; AWS Bedrock compatible daily/aggregate usage and dollar reconciliation, then available organization APIs for OpenAI and Anthropic. Separate subscription quotas from billing; Yeet is optional independent Linux evidence. Report unavailable APIs and incomplete coverage explicitly. | Makes reconciliation provider-independent and validates the other setup without counting overlapping evidence | [`internal/reconcile/reconcile.go`](internal/reconcile/reconcile.go), [`engines/bedrock-spend/`](engines/bedrock-spend/), [`docs/reference/offline-billing-backtest.md`](docs/reference/offline-billing-backtest.md) |
| **14** | **Account for Codex compaction and failed summaries** — [initial recent-window scan](docs/research/codex-compaction-cost.md) found 18 completed records (4.55M tokens) and 5 failed records (1.11M). Verify report and ledger ingestion count them once, attribute to fallback model, distinguish failed billing and unknown attempts, and measure across a full window without treating token share as dollar share. | Context resets consume substantial per-call input and must not disappear from accounting | [`docs/research/codex-compaction-cost.md`](docs/research/codex-compaction-cost.md), [`internal/ledger/extract/pi.go`](internal/ledger/extract/pi.go), [`internal/derive/calibration.go`](internal/derive/calibration.go) |

### P1 — Multi-Machine History Unification

| # | Initiative | Why next | Design anchors |
| :-: | :--- | :--- | :--- |
| **7** | ✅ **Shipped — Multi-machine history unification (`ledger export` / `ledger merge`)** — portable JSONL bundle export, idempotent merge, and deduplication of usage ledger runs, facts, requests, and quota readings across multiple machines sharing the same subscription or billing account ([`internal/ledger/export.go`](internal/ledger/export.go), [`internal/ledger/merge_bundle.go`](internal/ledger/merge_bundle.go), [`internal/activitycli/ledger.go`](internal/activitycli/ledger.go)) | Lifts the v1 single-machine boundary in [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md#storage-one-writer-and-multi-machine-portability) so a Claude subscription or metered account used from laptop + workstation + jails reconciles as one accurate quota/spend history | [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md), [`docs/reference/usage-ledger.md`](docs/reference/usage-ledger.md) |
| **8** | **Adopt exact-commit pre-tag release gate & `prose-style` `CHANGELOG.md` (`TOKENBADGER-12`)** — Wave 1 rollout of `BACKPLANE-3` portfolio standard: `CHANGELOG.md`, `scripts/release-version.sh`, `scripts/changelog-section.sh`, `scripts/test-changelog-section.sh` (in `check-ci`), versionless `Justfile` `release *args:`, `workflow_dispatch` exact-SHA `ci.yml` + `release.yml`, two-phase `release-request.yml` + `tools/release-gate/`, and `docs/reference/release-process.md` | Ensures every tagged release passes exact-SHA CI and ships clean `prose-style` release notes | [`Justfile`](Justfile), [`.github/workflows/ci.yml`](.github/workflows/ci.yml), [`.github/workflows/release.yml`](.github/workflows/release.yml) |

### P2 — Codebase & Surface Convergence

| # | Initiative | Why | Design anchors |
| :-: | :--- | :--- | :--- |
| **4** | ✅ **Complete — Unify duplicate internal packages** — merged `internal/activityquota/` into `internal/quota/activity/`, `internal/discovery/` into `internal/config/`, and `internal/deploy/` into [`internal/quota/service.go`](internal/quota/service.go) (`tokenbadger quota service`), and retired `internal/aggregate/` and `internal/report/` into `internal/derive/` and `internal/local/` | Eliminated the transitional package splits created during the merge; aligned with the single-durable-root and one-writer invariants | [`docs/reference/tokenbadger-architecture.md`](docs/reference/tokenbadger-architecture.md), [`docs/reference/activity-quota-backend.md`](docs/reference/activity-quota-backend.md) |
| **5** | ✅ **Complete — Retire legacy `internal/usage` (`usage.sqlite`)** — deleted the October ingestion engine, its tests, and `cache` CLI callers while keeping v1 wire types in `internal/ledger/usagev1/` and `engines/bedrock-spend/` pricing code | Removes ~17k lines of superseded indexing code and speeds up the Go test suite significantly (decided in [`OQ-L4`](docs/reference/sqlite-usage-ledger.md#settled-decisions)) | [`docs/reference/sqlite-usage-ledger.md`](docs/reference/sqlite-usage-ledger.md) |
| **6** | ✅ **Complete — Converge web dashboards & HTTP servers** — unified `cmd/tokenbadger/web/static/` (`:8080`) and `frontend/` (`:8310`) onto one hardened read-only `internal/server` (`/api/v1/*` `serve.Envelope` + typed SSE `/api/v1/events`) and one design-system React shell (`frontend/` → `web/dist/`) with Today, Activity, Quota, Projects, Models, Cache, Coordination, and Session detail; retired `cmd/tokenbadger/web/static/` and `cmd/tokenbadger/websocket.go` | Removes duplicate HTTP serving, replaces the rough current activity UI design, and lets Activity, Coordinators, Usage Ledger, Quota, Explore, and Performance live in one dashboard | [`docs/reference/web-ui-redesign.md`](docs/reference/web-ui-redesign.md), [`docs/reference/web-experienced-user.md`](docs/reference/web-experienced-user.md), [`docs/design/activity-architecture.md`](docs/design/activity-architecture.md) |

## Ticket follow-ups (December 14, 2026)

1. Review the six dependency updates after the live service repair. These are routine maintenance, below the measurement work above. Check each actual merge candidate locally and in CI before merging:
   [setup-go #5](https://github.com/mschulkind-oss/tokenbadger/pull/5),
   [SQLite #6](https://github.com/mschulkind-oss/tokenbadger/pull/6),
   [Lip Gloss #7](https://github.com/mschulkind-oss/tokenbadger/pull/7),
   [go-isatty #8](https://github.com/mschulkind-oss/tokenbadger/pull/8),
   [x/sys #9](https://github.com/mschulkind-oss/tokenbadger/pull/9), and
   [fsnotify #10](https://github.com/mschulkind-oss/tokenbadger/pull/10).
   Their current heads all have failing Linux and macOS checks. The fsnotify run
   [49157544563](https://github.com/mschulkind-oss/tokenbadger/actions/runs/49157544563)
   failed on the concurrent native-prober test and the cache-directory test.
   Reassess on the current base rather than attributing these failures to the dependency changes.

2. Repair the root help contract in [the CLI entry point](cmd/tokenbadger/main.go).
   `goldfish check <binary> --level 1` found that `--help` exits 1 and writes help to
   stderr, with no runnable examples. Add regression tests for successful stdout help
   and examples before changing behavior; keep unknown commands nonzero.

3. Make timing available from the normal test command in [the Justfile](Justfile),
   using the recommendations in the `agent-friendly-stacks` skill. The existing
   `test-slow` recipe records timings, but `test` does not. Bound retained data and
   record invocation conditions before comparing runs. Investigate the
   `internal/activitycli` package's multi-minute full-gate runtime with per-test
   output rather than another silent run; the existing timing artifact predates
   this session and is not a current measurement.

4. Repair the ten stale source anchors reported by the documentation census:
   deleted web files in [the overhaul design](docs/design/token-badger-overhaul.md)
   and [UI foundations](docs/design/ui/r0-foundations.md), plus two obsolete test
   line references in [the warmer QA record](docs/qa/explore-warmer-isolation-landing.md).
   Reproduce with `just check-doc-anchors`; these are outside the service-policy change.

5. Repair Codex regression reporting in [the calibration derivation](internal/derive/calibration.go).
   A recent-only run with zero attributed tokens still reports calibrated status,
   fixed goodness-of-fit numbers, and historical coefficients. The solver also
   recognizes old Astra but ignores the observed `gpt-6.3-astra` model, and uses the
   Metamuse subscription fee for Codex economics. Add failing coverage for absent
   attribution, unsupported/new model identities, calculated fit statistics, and
   the correct plan fee before changing the implementation. Keep historical data
   separate when its subscription tier is unknown; do not label priors as a fit
   to recent activity.

6. Apply the [floor comparison process](docs/research/effective-route-cost.md#repeatable-floor-comparison)
   to metered routes. Establish which continuations should have reused a warm
   prefix before comparing unexpected cold starts. Keep unknowns visible.
   Current scope is the newer DeepSeek release (1214), FP8 only; older releases
   are historical benchmarks, not production candidates. The 11 routes await
   Dotfiles staging; DeepInfra and Tenstorrent are benched for shared-pool 429s.
7. Repair recent-only Codex subscription calibration after the accounting work:
   remove fabricated confidence statistics, use the $100 monthly fee and current
   model identities, validate unseen-window predictions and report unavailable
   states. Compaction findings are tracked separately above.
8. Treat metered API reconciliation as primary evidence for accounting accuracy.
   OpenRouter and Bedrock provider bills are separate from subscription quota
   analysis; the Pi embedded usage comparison only checks local consistency.

### P3 — Open Design Rulings & Extensions

No P3 rulings remain open ([`OQ-R1`](docs/research/provider-billing-apis.md#OQ-R1) was settled on 2026-12-10):

| Doc | Ruling | Outcome |
| :--- | :--- | :--- |
| [`docs/research/provider-billing-apis.md`](docs/research/provider-billing-apis.md) | [`OQ-R1`](docs/research/provider-billing-apis.md#OQ-R1) | ✅ Settled (2026-12-10) — Local-only shadow cost estimates for v1; add per-credential reconciliation later |
