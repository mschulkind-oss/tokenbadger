---
title: "Tokenbadger architecture convergence — implementation plan"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [tokenbadger-architecture.md]
tags: [plan, tokenbadger, architecture, accounting, quota, derive, cleanup]
summary: "Execution plan for docs/design/tokenbadger-architecture.md: single durable-root/session-root resolver in internal/config, single-writer recorder lock and read-only web tier, honesty invariants H1–H8 and grain-pooling removal, retirement of internal/aggregate and internal/report into internal/derive, quota/accounting seam separation, mandatory serve envelope and legacy endpoint/package cleanup, and doc reconciliation."
vantage:
  status-chip: true
---

# Plan: Tokenbadger architecture convergence

**Status:** 2026-12-07 (planned against `26bdb74`).
**Design:** [`tokenbadger-architecture.md`](tokenbadger-architecture.md) (all architectural decisions `D1`–`D17` and `OQ-ARCH1`–`OQ-ARCH5` are settled at `DECIDED`).
Precedence: the design wins on behavior, the tree wins on fact, this file is the build sequence for architecture convergence.

> **In short.** Since the `4daecce` reconciliation, several prerequisites have already landed or have dedicated companion plans: legacy `internal/usage` (`usage.sqlite`) was retired (`43d0c0f`, graduated into [`docs/reference/sqlite-usage-ledger.md`](../reference/sqlite-usage-ledger.md)), `internal/activityquota` merged into `internal/quota/activity`, unified MPI/Bedrock pricing landed in `internal/pricing/unified.go` (`3317ff8`), S11–S14 stories have landed and graduated into [`docs/reference/web-experienced-user.md`](../reference/web-experienced-user.md), and web dashboard convergence is tracked in [`web-ui-redesign.md`](web-ui-redesign.md). This plan sequences the core architectural convergence of `tokenbadger-architecture.md`: one durable-root resolver, enforced single-writer recorder discipline and a read-only web tier, honesty invariants H1–H8 and removal of the four grain-pooling sites, retirement of `internal/aggregate` and `internal/report` into `internal/derive`, severing the quota/accounting cross-imports (deleting `internal/quota/session_cache.go`), mandatory `internal/serve` envelopes with legacy endpoint/CLI/package cleanup, and final doc reconciliation.

## Map

| Path | Change |
| :--- | :--- |
| `internal/config/config.go`, `internal/config/session_roots_explicit.go` | Own the one 5-step pure durable-root resolver (reporting matched step) and one session-root resolver; remove dead config keys (`web.auto_refresh_sec`, `quota.interval_sec`, `openrouter.since_hours`, `quota.durable_dir`); absorb `internal/discovery/`. |
| `internal/quota/plan.go`, `tracker.go`, `gaps.go`, `service.go`, `probe.go` | Remove `DefaultDurableDir` / git probe / cwd candidates; enforce exclusive advisory lock on durable root; make corrupt `quota_state.json`, failed `quota_gaps.jsonl` writes, and unknown probe vendors fail/record visibly; delete `quota_edges.log` writer, `Tracker.EdgesTxt`, `EdgeRecord.ResetCredit`, and `fabricated_reset.go`; absorb `internal/deploy/` into `quota service`. |
| `internal/quota/session_cache.go`, `correlate.go`, `regression.go`, `edge_backfill.go` | Delete after moving edge attribution and unified calibration into `internal/derive/`, model-type classification into `internal/pricing/regime.go`, and `internal/provider/sync.go` reconciliation onto `internal/local`. |
| `internal/local/local.go`, `evidence.go`, `performance.go` | Compute `Collection.Mode` from actual cache hits vs parses (H4); remove constant `"unknown"` on `SDKObservation.ReasoningSettings` (H3); separate boundary labels from provenance; own the Collect evidence schema types moved out of `internal/report/`. |
| `internal/pricing/regime.go`, `scripts/reprice.py` | Absorb model-type classification from `internal/quota/session_cache.go`; delete `scripts/reprice.py` as a runtime pricing path (§4.6). |
| `internal/derive/` | Fix `PriceRollup` grain pooling; absorb speed/context/TTFT/provider/breakdown/insights from `internal/aggregate/`, compare/readiness/report from `internal/report/`, and edge attribution/calibration from `internal/quota/`; own window/scope rules moved out of `cmd/tokenbadger/web_scope.go`. |
| `internal/aggregate/`, `internal/report/` | Delete both packages once all derivations and callers move to `internal/derive/` and `internal/local/`. |
| `internal/discovery/`, `internal/deploy/` | Merge into `internal/config/` and `internal/quota/service.go` (`quota service`) respectively, then delete the transitional packages (Roadmap P2 #4). |
| `internal/provider/sync.go`, `upstream.go` | Replace `quota.DefaultDurableDir()` with `internal/config` resolver; migrate `ReconcileSessions` off `quota.SessionCache` onto `internal/local` observations. |
| `cmd/tokenbadger/main.go`, `web.go`, `websocket.go`, `web_scope.go`, `web_orphans_test.go`, `explore.go`, `performance_web.go`, `quota.go`, `doctor.go` | Remove in-process tracker, HTTP-path probe execution, and OpenRouter autosync from `web`; wrap retained quota diagnostic endpoints in `internal/serve` envelopes; delete legacy duplicate endpoints (`/api/v1/explore/*`, `/api/v1/performance/*`, legacy `/api/v1/sessions/*`); fix orphan test consumer definition; delete `session-cache` and `service` subcommands and `--era` flag. |
| `docs/design/tokenbadger-architecture.md`, `docs/reference/price-model.md`, `docs/reference/usage-ledger.md`, `roadmap.md` | Reconcile diverged normative claims (§8.2), mark Roadmap P2 #4 done, and stamp `tokenbadger-architecture.md` `stage: BUILT`. |

## Reuse and boundaries

- **Respect already-completed and separately-planned work.** Do not re-do `internal/usage` deletion (already done at `43d0c0f`), `internal/activityquota` merge (already under `internal/quota/activity`), unified MPI pricing (`internal/pricing/unified.go` at `3317ff8`), S11–S14 feature additions (already landed; see `docs/reference/web-experienced-user.md`), or React/static web UI convergence (`web-ui-redesign.md`).
- **Preserve the quota/accounting contract boundary (D1, §1.3, §6.2).** Once converged, `internal/quota` and accounting packages (`internal/local`, `internal/pricing`, `internal/derive`, `internal/provider`, `internal/serve`) must not import each other's internals. Shared types live strictly in `internal/config` (root resolution), `internal/pricing` (model-family/type classification), and a narrow quota evidence contract (record structs + plan identity normalizer).
- **Keep `internal/ledger/` and `internal/activitycli/` invariants intact (D7).** When merging `internal/discovery/` into `internal/config/` and `internal/deploy/` into `quota service`, preserve bounded workspace discovery (`docs/reference/discovery-walk-bounds.md`), profile state isolation, and `ledger.sqlite` single-writer semantics.
- **Keep `data/rate-cards/*.json` as review staging only (§4.6).** Deleting `scripts/reprice.py` removes the second runtime pricing path; `scripts/fetch-rate-cards.py` and `data/rate-cards/*.json` remain review staging for updating `internal/pricing/card.go`.
- **Keep `internal/uistate` test vectors pinned (§4.5).** Moving window/scope rules out of `cmd/tokenbadger/web_scope.go` must preserve shared `uistate_vectors.json` parity between Go and static JS.

## Traps

- **`internal/provider/sync.go` depends on `quota.SessionCache`.** `ReconcileSessions` and `sync_test.go` currently construct `*quota.SessionCache` and `*quota.CachedTurn`. Migrate `internal/provider/sync.go` onto `internal/local` observations before deleting `internal/quota/session_cache.go` (Task `s5`).
- **`internal/quota/service.go` vs `internal/deploy/deploy.go`.** `Justfile` recipes (`install-service`, `service`) currently invoke `tokenbadger service ...`; deleting the top-level `service` subcommand in favor of `tokenbadger quota service` requires updating `Justfile` and `internal/activitycli/deploy.go` callers in the same task (`s6`).
- **Four grain-pooling regression tests must precede or accompany package moves.** `internal/aggregate/speed.go` and `internal/report/compare.go` contain pooling violations that must be fixed (not copied verbatim) when their logic moves into `internal/derive/` (`s3`–`s4`).
- **`cmd/tokenbadger/web_orphans_test.go` asserts `len(routes) >= 20`.** Deleting legacy `/api/v1/explore/*`, `/api/v1/performance/*`, and `/api/v1/sessions/{summary,query,repo,time-*}` routes drops the registered route count; update the test's sanity threshold and consumer corpus simultaneously (`s6`).
- **`docs/reference/internal-cli.md` and `scripts/check-doc-anchors.py`.** Deleting packages, files, and endpoints will break line-anchored references in docs; run `just check-doc-anchors` in `s7` and update affected doc anchors.

## Tasks

### Task s1: Unify durable-root and session-root resolution in `internal/config` and delete dead config keys

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/config` exposes one pure durable-root resolver implementing the exact 5-step precedence (`--durable-dir` → `$TOKENBADGER_DB_DIR` → `quota.db_dir` → `/ctx/tokenbadger` if dir → XDG data dir) and returning the matched step for `doctor` and `config`; git probing, cwd candidates, `TOKENBADGER_DATA_DIR`, `quota.durable_dir`, and `quota.DefaultDurableDir` are deleted.
  - **c2:** `DefaultSessionRoots` and `DefaultCollectorRoots` collapse into one session-root resolver in `internal/config`; dead keys (`web.auto_refresh_sec`, `quota.interval_sec`, `openrouter.since_hours`, `quota.durable_dir`) are removed; explicitly configured missing roots surface in `coverage` instead of printing "missing (skipped)".
  - **c3:** Zero accounting files (`cmd/tokenbadger/main.go`, `doctor.go`, `openrouter*.go`, `performance.go`, `internal/provider/*`) call `quota.DefaultDbDir()` or `quota.DefaultDurableDir()`, and `go test -timeout 90s ./internal/config ./internal/quota ./internal/provider ./cmd/tokenbadger -run "Test.*(Config|Root|Doctor|Durable)"` passes.

Scope:
- Add `ResolveDurableDir(flagVal string, cfg *UserConfig) (path string, source string)` in `internal/config/config.go` with unit tests covering all five precedence steps and zero subprocess/cwd dependence.
- Collapse `DefaultSessionRoots` and `DefaultCollectorRoots` into one canonical root list + resolver in `internal/config/config.go` and `session_roots_explicit.go`.
- Remove `AutoRefreshSec`, `SinceHours`, `IntervalSec`, and `DurableDir` from `UserConfig` and `config get/set` handling.
- Delete `DefaultDurableDir`, git-subprocess probing, and cwd candidates from `internal/quota/plan.go`; update all callers across `internal/quota/`, `internal/provider/`, and `cmd/tokenbadger/`.

### Task s2: Enforce single-writer recorder lock, fail-visible state, and read-only web tier

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Quota recorder startup acquires an exclusive advisory lockfile in the durable root and refuses to start if the root is read-only or another recorder holds the lock (naming the holder in the error).
  - **c2:** Corrupt `quota_state.json`, missing/corrupt `quota_config.json`, and failed `quota_gaps.jsonl` writes fail visibly / surface in tick summaries and `doctor` (no silent empty-state fallback); unknown probe vendors record telemetry naming the unknown source without synthesizing a plan.
  - **c3:** Dead recorder state (`quota_edges.log` writer, `Tracker.EdgesTxt`, `EdgeRecord.ResetCredit`, standing `fabricated_reset.go` audit) is deleted.
  - **c4:** `cmd/tokenbadger/web.go` and `websocket.go` never construct a tracker, execute the quota probe, or run OpenRouter autosync; `/api/v1/quota/current` reads durable telemetry/state labeled with its age, and `go test -timeout 90s ./internal/quota ./cmd/tokenbadger -run "Test.*(Quota|Tracker|Gap|Web|Liveness|Websocket)"` passes.

Scope:
- Add exclusive advisory file locking (`syscall.Flock` / lockfile with PID metadata) to quota recorder startup in `internal/quota/` and `cmd/tokenbadger/quota.go`.
- Fix silent corruption/error swallows in `internal/quota/tracker.go`, `internal/quota/gaps.go`, and `internal/quota/plan.go`.
- Delete `quota_edges.log` writing, `Tracker.EdgesTxt`, `EdgeRecord.ResetCredit`, and `internal/quota/fabricated_reset.go` (+ `cmd/tokenbadger/doctor_fabricated_reset.go` if superseded by ingest gate; keep historical record in docs if needed).
- Remove in-process tracker construction, live probe execution, and OpenRouter autosync from `cmd/tokenbadger/web.go` and `cmd/tokenbadger/websocket.go`; serve `/api/v1/quota/current` strictly from durable files with staleness/age metadata.

### Task s3: Enforce Collect/Reprice honesty invariants H1–H8 and eliminate the four grain-pooling sites

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/local` computes `Collection.Mode` from actual cache reuse vs fresh parse counts (never hardcoded `"fresh"`), removes constant `"unknown"` from `SDKObservation.ReasoningSettings` (absent when unobserved), and separates hardcoded boundary labels from producer-supplied provenance in `internal/local/performance.go`.
  - **c2:** All four pooling violations in §4.3 (`derive.PriceRollup`, `sdk` speed grain merging `sdk_stream_invocation`/`sdk_assistant_message`, `report.Compare` mixed-boundary distribution pooling, and `aggregate.CostTotal` grainless/nil-capacity pricing) are fixed with mixed-grain regression tests asserting per-grain separation.
  - **c3:** `scripts/reprice.py` is deleted as a runtime pricing path (`internal/pricing` is the sole rate source), and `go test -timeout 90s ./internal/local ./internal/pricing ./internal/derive ./internal/aggregate ./internal/report` passes.

Scope:
- Update `internal/local/local.go`, `evidence.go`, `performance.go`, and `cmd/tokenbadger/collect.go` for H3/H4 compliance.
- Refactor `derive.PriceRollup` (`internal/derive/rollup.go`) to compute per additive evidence class without relabeling pooled sums, and add mixed-grain regression tests.
- Fix `sdk` speed grain series splitting in `internal/aggregate/speed.go` and mixed-boundary non-pooling in `internal/report/compare.go` with regression tests (preparing for their clean move into `internal/derive/` in `s4`).
- Remove `scripts/reprice.py` and verify no test or script invokes it.

### Task s4: Retire `internal/aggregate` and `internal/report` into `internal/derive` and `internal/local`

- **After:** s3
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Speed, context, TTFT, provider performance, breakdown, and insights derivations live in `internal/derive/` over the single `derive.Filter`, single quantile/prompt-context helpers, and `derive.PriceRollup`; `internal/aggregate/` is deleted.
  - **c2:** Collected evidence schema types live in `internal/local/` (shared by `collect` and `compare`), and `Compare`, `Readiness`, and priced report derivations live in `internal/derive/`; `internal/report/` is deleted.
  - **c3:** Model-type classification moves from `internal/quota/session_cache.go` into `internal/pricing/regime.go`, and `go test -timeout 120s ./internal/local ./internal/pricing ./internal/derive ./internal/provider ./cmd/tokenbadger` passes.

Scope:
- Move speed/context/TTFT/provider/breakdown/insights derivations from `internal/aggregate/` into `internal/derive/`, collapsing duplicate filter, additive-row, quantile, and prompt-context helpers.
- Move evidence schema structs from `internal/report/` to `internal/local/` and `Compare`/`Readiness`/priced report logic into `internal/derive/`.
- Move model-type classification into `internal/pricing/regime.go`.
- Update all imports in `cmd/tokenbadger/` and `internal/provider/`, then delete `internal/aggregate/` and `internal/report/`.

### Task s5: Move edge attribution and calibration to `internal/derive` and sever quota/accounting cross-imports

- **After:** s2, s4
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Edge token attribution (over `local.Scan` observations from `internal/local/local.go`) and unified calibration (collapsing `correlate.go` and `regression.go` into one derivation) live in `internal/derive/`; gap-recovery attribution is labeled `reconstructed` with gap duration (or withheld) and excluded from calibration (H3, §6.4).
  - **c2:** `internal/provider/sync.go` (`ReconcileSessions`) migrates off `quota.SessionCache` onto `internal/local` observations.
  - **c3:** `internal/quota/session_cache.go`, `correlate.go`, `regression.go`, `edge_backfill.go`, and the `session-cache` CLI subcommand are deleted; `go list -f '{{.Imports}}' ./internal/quota/...` shows zero imports of `internal/derive`, `internal/local`, or `internal/provider`, and `go test -timeout 120s ./internal/quota/... ./internal/derive ./internal/provider ./cmd/tokenbadger` passes.

Scope:
- Extract a minimal quota evidence contract (record types + plan identity normalizer) readable by `internal/derive` and `internal/local` without importing recorder internals.
- Implement Derive edge attribution and unified calibration in `internal/derive/` (keeping the operator-facing `tokenbadger quota backfill` command name wired to Derive).
- Refactor `internal/provider/sync.go` and `sync_test.go` to reconcile upstream generations against `internal/local` observations.
- Delete `internal/quota/session_cache.go` (+ tests), `correlate.go`, `regression.go`, `edge_backfill.go`, and `session-cache` CLI dispatch in `cmd/tokenbadger/main.go`.

### Task s6: Enforce mandatory `internal/serve` envelope, delete legacy endpoints/commands, and unify transitional packages

- **After:** s5
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All retained quota diagnostic endpoints (`/api/v1/quota/current|edges|analysis|correlate|cache-lifetimes|sources`, `/api/v1/system/doctor`) emit `internal/serve` envelopes (no hand-written raw JSON); window/scope rules leave `cmd/tokenbadger/web_scope.go` for `internal/derive` / `internal/uistate`.
  - **c2:** Duplicate legacy HTTP endpoints (`/api/v1/explore/*`, `/api/v1/performance/*`, `/api/v1/sessions/summary|query|repo|time-breakdown|time-increment-detail`) are deleted; `/api/v1/costs/price` is a pure `pricing.Price` projection (or deleted); `cmd/tokenbadger/web_orphans_test.go` counts only UI callers, CLI parity commands, or named agent contracts as consumers.
  - **c3:** Retired CLI spellings (`tokenbadger service` duplicate of `quota service`, `--era` flag as usage error) are removed; `internal/deploy/` merges into `internal/quota/service.go` (`quota service`) and `internal/discovery/` merges into `internal/config/` (updating `Justfile`, `internal/activitycli/`, `internal/ledger/`, and `cmd/tokenbadger/`).
  - **c4:** `go test -timeout 120s ./...` passes.

Scope:
- Wrap retained quota/doctor HTTP handlers in `internal/serve` envelopes and move scope/window parsing logic out of `cmd/tokenbadger/web_scope.go`.
- Remove legacy duplicate handlers from `cmd/tokenbadger/web.go`, `explore.go`, and `performance_web.go`, and update `web_orphans_test.go`.
- Make `--era` a usage error across CLI commands; remove top-level `service` dispatch in `cmd/tokenbadger/main.go` and update `Justfile` to invoke `tokenbadger quota service`.
- Merge `internal/deploy/` into `internal/quota/` and `internal/discovery/` into `internal/config/`, updating all callers and deleting the transitional directories.

### Task s7: Reconcile diverged documents, update roadmap, and stamp `tokenbadger-architecture.md` BUILT

- **After:** s6
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Diverged normative documents named in §8.2 (`docs/reference/price-model.md`, `docs/reference/usage-ledger.md`, `docs/reference/internal-cli.md`, durable-dir / mount-liveness instructions, `openrouter-upstream` → `or-upstream` spellings, and transcript-cache version claims) are reconciled with the converged tree.
  - **c2:** `docs/design/tokenbadger-architecture.md` is stamped `stage: BUILT` and `roadmap.md` marks P2 #4 complete.
  - **c3:** `just check-doc-anchors` and `just check-ci` pass with zero failures.

Scope:
- Update `docs/reference/price-model.md` (narrowed cost-summing rule per D3) and `docs/reference/usage-ledger.md` (storage architecture per D7).
- Update `docs/reference/internal-cli.md` and any remaining docs referencing deleted endpoints, the removed Python repricer, `openrouter-upstream`, or old durable-dir/cache-version rules.
- Stamp `docs/design/tokenbadger-architecture.md` `stage: BUILT`, update `roadmap.md` P2 #4, and run `just check-doc-anchors` and `just check-ci`.

## Verification

- `go test -timeout 120s ./internal/config ./internal/local ./internal/pricing ./internal/derive ./internal/quota/... ./internal/provider ./internal/serve ./internal/ledger/... ./internal/activitycli/...`
- `go test -timeout 120s ./cmd/tokenbadger`
- `just check-doc-anchors`
- `just check-ci` (at landing / Task `s7`)
