---
title: "Native Quota Source of Truth — implementation plan"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [native-quota-source.md]
tags: [plan, quota, waybar, sidescope, collectors, yolo, credentials]
summary: "Execution plan for docs/design/native-quota-source.md (TOKENBADGER-4): finish OQ-NQ3 tie-breaking in SelectBindingWindow, remove ai-usagebar everywhere and wire Registry-backed NativeProber + doctor/service updates, add state-backed tokenbadger quota waybar, add versioned v1 tokenbadger quota export --json for Sidescope, and stamp the design BUILT."
vantage:
  status-chip: true
---

# Plan: Native Quota Source of Truth

**Status:** 2026-12-07 (planned against `a647cb3`). Slice 1 (`NativeProber` and all 6 native vendor collectors, HTTP hygiene `OQ-NQ1`, and per-vendor backoff `OQ-NQ2`) landed in `a647cb3`; initial Slice 3 (`SelectBindingWindow`, `QuotaSnapshot.Binding()`, and `quota status` surfacing) landed in `455a0ff` prior to `OQ-NQ3`. Remaining work: `OQ-NQ3` binding tie-breaker completion (`s3`), full `ai-usagebar` removal + `Registry`-backed `NativeProber` + `doctor`/`service` updates (`s2`), `tokenbadger quota waybar` (`s4`), `tokenbadger quota export --json` v1 contract (`s5`), and design/roadmap graduation (`s6`).
**Design:** [`native-quota-source.md`](native-quota-source.md) (settled at `DECIDED`; `OQ-NQ1`–`OQ-NQ4` recorded in the Decision Ledger with zero open questions).
Precedence: the design wins on behavior, the tree wins on fact, this file is the build sequence.

> **In short.** Complete the inversion off `ai-usagebar` so `tokenbadger` is the single source of truth for LLM quota across CLI, Waybar, and Sidescope: finish deterministic binding-window tie-breaking (`OQ-NQ3`), delete `ai-usagebar` and its collection gate everywhere while wiring `Registry.EnabledPlans()` into `NativeProber` and updating `doctor`/`service install` (`OQ-NQ4`), then add state-backed `< 10 ms` zero-network `tokenbadger quota waybar` and `tokenbadger quota export --json` (`schema_version: 1`) subcommands.

## Map

| Path | Change |
| :--- | :--- |
| `internal/quota/binding.go`, `internal/quota/binding_test.go` | Finish `OQ-NQ3` in `SelectBindingWindow`: `|a - b| <= 1e-9` float tolerance on `UsedPercent`, `0` sorting after positive `WindowMinutes`, and lexicographically smallest `Label` as final deterministic tie-breaker; add unit tests. |
| `internal/quota/aiusagebar.go`, `aiusagebar_test.go`, `aiusagebar_collection_test.go`, `cmd/tokenbadger/aiusagebar_filter_test.go` | Delete `ai-usagebar` config/binary loader, collection gate, and filter tests. |
| `internal/quota/probe.go`, `probe_debug.go`, `plan.go`, `plan_health.go`, `tracker.go`, `continuity.go`, `service.go` | Remove `AIUsageBarProber`, `LoadAIUsageBarConfig`, `AIUsageBarConfigFingerprint`, and `ai-usagebar` gating; back `NewDefaultProber` / `NewDefaultProberForRegistry` solely by `NativeProber` reading `Registry.EnabledPlans()`; default `UseYoloHost: true` in `service.go`. |
| `internal/derive/antigravity.go` | Update comments referencing `ai-usagebar` labels to native Antigravity telemetry terminology (behavior unchanged). |
| `cmd/tokenbadger/quota.go`, `cmd/tokenbadger/web.go`, `cmd/tokenbadger/doctor.go` | Remove `ai-usagebar` config/binary/gate references (`PlanCollectionFor`, `ActiveInAIUsageBar`, `AIUsageBarPath`, `aiUsageBarExclusionFix`); default `--yolo-host` to `true` in `quota service install`/`cat`; update `doctor` to report env/`yolo` credential provenance for all 6 native vendors (flagging Claude `.credentials.json` read-only fallback). |
| `internal/quota/plan_collection_test.go`, `plan_health_test.go`, `testmain_test.go`, `cmd/tokenbadger/testmain_test.go`, `doctor_test.go`, `doctor_plan_health_test.go`, `quota_plan_remedy_test.go`, `quota_status_cache_age_test.go`, `quota_test.go`, `web_liveness_test.go` | Remove `setAIUsageBarConfig` / `ResetAIUsageBarConfigCacheForTest` scaffolding and rewrite `ai-usagebar` gate assertions to `Registry.EnabledPlans()` while preserving historical `"source": "ai-usagebar"` read-compatibility tests. |
| `cmd/tokenbadger/quota_waybar.go` (new), `cmd/tokenbadger/quota_waybar_test.go` (new), `cmd/tokenbadger/quota.go` | Add state-only `tokenbadger quota waybar` subcommand (fast-pathed before `NewTracker`/`EnsureUserConfig`), Pango/CSS formatting, relative `{binding_reset}` recomputation, `--max-age`, `--exec-if`, and unit tests. |
| `cmd/tokenbadger/quota_export.go` (new), `cmd/tokenbadger/quota_export_test.go` (new), `cmd/tokenbadger/quota.go` | Add `tokenbadger quota export --json` (`schema_version: 1`) subcommand (state-backed default fast-path + optional `--live`, `--max-age`, `--web-url`), canonical `id` sort (`OQ-NQ3`), degenerate missing-state handling, and unit tests. |
| `docs/design/native-quota-source.md`, `roadmap.md` | Stamp `stage: BUILT`, mark `OQ-NQ1`–`OQ-NQ4` built in Decision Ledger, and mark `TOKENBADGER-4` / P0 #3 shipped in `roadmap.md`. |

## Reuse and boundaries

- **Reuse `quota.LoadTrackerState(dbDir)` (`internal/quota/tracker.go`)** for read-only `<durable>/quota_state.json` loading in both `quota waybar` and `quota export --json` without acquiring `quota_recorder.lock` or making network calls (`P3`).
- **Reuse `quota.NewNativeProberWithRegistry(reg)` (`internal/quota/native_prober.go`)** so `NewDefaultProber` / `Tracker` probes strictly `Registry.EnabledPlans()` (`P1`) with bounded concurrency (`maxConcurrency = 6`), HTTP hygiene (`OQ-NQ1`), and per-vendor backoff (`OQ-NQ2`).
- **Reuse `QuotaSnapshot.Binding()` / `SelectBindingWindow` (`internal/quota/binding.go`)** in `quota status`, `quota waybar`, and `quota export --json` so every surface agrees on which window gates the user, while leaving `HeadlineWindowRule` / `pinHeadlineWindow` untouched for `quota_edges.jsonl` series continuity.
- **Reuse `internal/quota/activity/credentials.go` and `internal/quota/metamuse.go`** for `tokenbadger doctor` credential provenance checks without duplicating env variable precedence or introducing token refresh (`P2`).
- **Preserve read-side backward compatibility (`s2`):** Historical `quota_telemetry.jsonl`, `quota_edges.jsonl`, `plan_eras.jsonl`, and `quota_state.json` rows carrying `"source": "ai-usagebar"` or legacy plan aliases (`internal/quota/plan_identity.go`, `probeWarningGlyph`) must remain readable without migration.

## Traps

- **`runQuota` in `cmd/tokenbadger/quota.go` eagerly constructs `Tracker` and calls `config.EnsureUserConfig()` before dispatching `sub`.** `quota waybar` and `quota export` (default state-backed mode) must fast-path before `NewTracker` / `EnsureUserConfig` / OpenRouter auto-sync registration so they stay strictly read-only, zero-network, lock-free, and `< 10 ms` (`P3`).
- **Deleting `internal/quota/aiusagebar.go` touches both `internal/quota/` and `cmd/tokenbadger/`.** `cmd/tokenbadger/{quota,web,doctor,testmain_test}.go` and multiple `*_test.go` files call `quota.LoadAIUsageBarConfig`, `quota.PlanCollectionFor`, `quota.ResetAIUsageBarConfigCacheForTest`, `quota.MapPlanToAIUsageBarVendor`, and `quota.IsPlanEnabledInAIUsageBar`. Remove the package API and update all `cmd/tokenbadger/` callers in one atomic commit (`s2`) so the tree always compiles.
- **Do not break `sentinel` / historical `"source": "ai-usagebar"` handling.** `probeWarningGlyph` (`"\u26a0"`) in `internal/quota/plan_health.go` and `"source": "ai-usagebar"` rows in historical JSONL tests still exist on disk from pre-migration runs; keep read-side decoding and sentinel filtering intact while removing the live `ai-usagebar` prober and config gate.
- **`{binding_reset}` in `quota waybar` must be recomputed from `ResetsAt` relative to `now`, never copied from stale `ResetsIn` text.** When `ResetsAt` is in the past or nil, handle gracefully without emitting negative countdowns.
- **Honesty invariants (`P4`) on missing state or missing credentials.** Neither `quota waybar` nor `quota export --json` may fabricate `0%` or `$0.00` when `quota_state.json` is absent or a plan has no real reading (`quota waybar` emits `{}` and exits `0`, or exits `1` under `--exec-if`; `quota export --json` exits `0` and emits every enabled plan with `status: "unavailable"`, `stale: true`, and empty `metrics`/`balances`).

## Tasks

### Task s3: Complete OQ-NQ3 deterministic tie-breaking in SelectBindingWindow

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `SelectBindingWindow` in `internal/quota/binding.go` breaks `UsedPercent` ties within `|a - b| <= 1e-9` by longest positive `WindowMinutes` (`0` sorts after positive durations), then latest non-nil `ResetsAt`, then lexicographically smallest `Label` (`OQ-NQ3`).
  - **c2:** `internal/quota/binding_test.go` covers `1e-9` float-epsilon ties, `WindowMinutes == 0` vs positive durations, `ResetsAt` ties, and deterministic `Label` tie-breaking regardless of input slice order, and `go test -timeout 60s ./internal/quota -run TestSelectBindingWindow\|TestSnapshotBinding` passes.

Scope:
- Update `isBetterBindingWindow` in `internal/quota/binding.go` to compare `UsedPercent` with `1e-9` tolerance (`math.Abs(cand.UsedPercent-best.UsedPercent) > 1e-9`), keep positive `WindowMinutes` ahead of `0`, compare `ResetsAt`, and fall back to `cand.Label < best.Label`.
- Add unit tests in `internal/quota/binding_test.go` covering epsilon ties, zero-minute windows, and permutation-invariant `Label` tie-breaking.

### Task s2: Remove ai-usagebar dependency everywhere, wire Registry-backed NativeProber, and update doctor/service

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/quota/aiusagebar.go`, `internal/quota/aiusagebar_test.go`, `internal/quota/aiusagebar_collection_test.go`, and `cmd/tokenbadger/aiusagebar_filter_test.go` are deleted, and zero live `AIUsageBarProber`, `LoadAIUsageBarConfig`, `FindAIUsageBarConfigFile`, or `ai-usagebar` config-gate references remain in `internal/` or `cmd/` (historical `"source": "ai-usagebar"` read-side compatibility and sentinel handling remain intact).
  - **c2:** `NewDefaultProber` / `NewDefaultProberForRegistry` is backed solely by `NativeProber` probing `Registry.EnabledPlans()` (`P1`), `internal/quota/service.go` and `cmd/tokenbadger/quota.go` default `--yolo-host` to `true` (`OQ-NQ4`), and `cmd/tokenbadger/doctor.go` reports env/`yolo` credential provenance for all six native vendors (`anthropic-claude`, `openrouter`, `deepseek`, `metamuse-coder`, `antigravity`, `openai-codex`), explicitly flagging any Claude `.credentials.json` read-only fallback (`P2`, `OQ-NQ4`).
  - **c3:** Updated unit tests in `internal/quota/` and `cmd/tokenbadger/` pass (`go test -timeout 120s ./internal/quota/... ./internal/derive/... ./cmd/tokenbadger/...`).

Scope:
- Delete `internal/quota/aiusagebar.go`, `internal/quota/aiusagebar_test.go`, `internal/quota/aiusagebar_collection_test.go`, and `cmd/tokenbadger/aiusagebar_filter_test.go`.
- Remove `AIUsageBarProber` from `internal/quota/probe.go`, remove `AIUsageBarConfig` / `PlansExcluded` gate plumbing from `internal/quota/{probe_debug,plan,plan_health,tracker,continuity}.go`, wire `Registry` into `NativeProber` via `NewDefaultProberForRegistry(reg)` (and keep `NewDefaultProber` backed solely by `NativeProber`), and update `internal/derive/antigravity.go` comment.
- Remove `PlanCollectionFor` / `ActiveInAIUsageBar` / `AIUsageBarPath` / `aiUsageBarExclusionFix` / `ai-usagebar` binary fallback from `cmd/tokenbadger/{quota,web,doctor}.go`, using `Registry.EnabledPlans()` directly.
- Default `UseYoloHost` / `--yolo-host` to `true` in `internal/quota/service.go` and `cmd/tokenbadger/quota.go` (`quota service install` and `quota service cat`).
- Add per-vendor env/`yolo` credential provenance checks for all six vendors in `cmd/tokenbadger/doctor.go`, flagging read-only `.credentials.json` fallback for Anthropic/Claude.
- Remove `TestMain` ambient `ai-usagebar` config pins (`internal/quota/testmain_test.go`, `cmd/tokenbadger/testmain_test.go`) and update affected tests across `internal/quota/` and `cmd/tokenbadger/` without dropping historical `"source": "ai-usagebar"` read-compatibility coverage.

### Task s4: Implement state-backed tokenbadger quota waybar command

- **After:** s2, s3
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `cmd/tokenbadger/quota_waybar.go`, `cmd/tokenbadger/quota_waybar_test.go`
- **Criteria:**
  - **c1:** `tokenbadger quota waybar` supports `--plan <id|vendor>`, `--format <tmpl>`, `--color-low`, `--color-mid`, `--color-high`, `--color-critical`, `--max-age <dur>` (default `10m`), `--exec-if`, and `--web-url <url>`, fast-pathing in `runQuota` to read `<durable>/quota_state.json` and `quota_config.json` directly with zero network calls and no lock acquisition (`< 10 ms`).
  - **c2:** Formatting substitutes `{binding_pct}`, `{binding_reset}` (recomputed relative to `now` from `ResetsAt`), `{binding_label}`, `{plan}`, `{vendor}`, `{balance}`, and `{used_usd}`, applies Pango color markup and CSS classes (`low` `< 50`, `mid` `50–74`, `high` `75–89`, `critical` `>= 90`, `stale` when reading age exceeds `--max-age`), and emits valid Waybar JSON `{"text", "tooltip", "class"}`.
  - **c3:** When `quota_state.json` is missing/unreadable or the target plan is disabled, missing, or has no usable reading, `quota waybar` emits `{}` (exit `0` normally, exit `1` under `--exec-if`) without fabricating `0%`; `go test -timeout 60s ./cmd/tokenbadger -run TestQuotaWaybar` passes.

Scope:
- Add `cmd/tokenbadger/quota_waybar.go` implementing `runQuotaWaybar` with injectable `now` / durable-dir helpers for deterministic testing.
- Fast-path `case "waybar":` in `cmd/tokenbadger/quota.go` before `NewTracker` / `EnsureUserConfig` and document `waybar` in `printQuotaHelp`.
- Add comprehensive unit tests in `cmd/tokenbadger/quota_waybar_test.go` covering template placeholders, relative reset countdown recomputation, threshold/stale classes, Pango colors, missing/corrupt state, disabled/missing plan, `--exec-if` exit codes, and zero-network execution.

### Task s5: Implement tokenbadger quota export --json v1 contract for Sidescope

- **After:** s4
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `cmd/tokenbadger/quota_export.go`, `cmd/tokenbadger/quota_export_test.go`
- **Criteria:**
  - **c1:** `tokenbadger quota export --json` emits a `schema_version: 1` JSON envelope containing `generated_at` (RFC 3339), `web_url` (default `http://127.0.0.1:8099/#quota`, overridable via `--web-url`), and `plans` sorted by canonical `id` ascending (`OQ-NQ3`), with per-plan `id`, `vendor`, `display_name`, `plan`, `enabled`, `status` (`"ok"` | `"error"` | `"unavailable"`), `error` (`omitempty`), `stale` (`bool`), `fetched_at` (RFC 3339), optional `binding`, `metrics` (`[{label, percent, value, reset_at, window_secs}]`), and `balances` (`[{label, amount, currency, formatted}]`).
  - **c2:** Default mode reads `<durable>/quota_state.json` and `quota_config.json` directly (fast-pathed in `runQuota`, zero network calls, no lock acquisition, `< 10 ms`); `--live` probes enabled plans via `NativeProber` on explicit request; `--max-age` controls `stale` (default `10m`).
  - **c3:** When `quota_state.json` is missing, `quota export --json` exits `0` and emits every enabled plan with `status: "unavailable"`, `stale: true`, and empty `metrics`/`balances` without fabricating `0%` or `$0.00`; `go test -timeout 60s ./cmd/tokenbadger -run TestQuotaExport` passes.

Scope:
- Add `cmd/tokenbadger/quota_export.go` implementing `runQuotaExport` and the versioned v1 JSON types.
- Fast-path `case "export":` in `cmd/tokenbadger/quota.go` before `NewTracker` / `EnsureUserConfig` (constructing `NativeProber` only when `--live` is passed) and document `export` in `printQuotaHelp`.
- Add unit tests in `cmd/tokenbadger/quota_export_test.go` covering v1 envelope schema, canonical `id` sort order, `binding` / `metrics` / `balances` projection, `--max-age` staleness, `--web-url`, degenerate missing-state output, and `--live` mode with mock prober.

### Task s6: Stamp native-quota-source.md BUILT and update roadmap.md

- **After:** s5
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `docs/design/native-quota-source.md` is updated to `stage: BUILT`, its Status reflects completion of Slices 1–5, and `OQ-NQ1`–`OQ-NQ4` are marked built (`yes`) in its Decision Ledger.
  - **c2:** `roadmap.md` marks `TOKENBADGER-4` / P0 #3 (Native Quota Source of Truth) shipped.

Scope:
- Update `docs/design/native-quota-source.md` frontmatter (`stage: BUILT`), Status header, and Decision Ledger `Built` column.
- Update `roadmap.md` to record P0 #3 (`TOKENBADGER-4`) as shipped.

## Verification

- `go test -timeout 60s ./internal/quota -run 'TestSelectBindingWindow|TestSnapshotBinding'`
- `go test -timeout 120s ./internal/quota/... ./internal/derive/...`
- `go test -timeout 120s ./cmd/tokenbadger -run 'TestQuotaWaybar|TestQuotaExport|TestQuota|TestDoctor|TestWeb'`
- `just check-ci`
