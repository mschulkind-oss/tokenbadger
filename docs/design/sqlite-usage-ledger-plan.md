---
title: "SQLite usage ledger Slice 3 — retiring the legacy internal/usage ingestion engine"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [sqlite-usage-ledger.md]
tags: [plan, usage, ledger, cleanup]
summary: "Execution plan for Slice 3 of docs/design/sqlite-usage-ledger.md: decouple the usage v1 wire types and Demo() from bedrock-spend/bridge, remove legacy cache CLI callers, migrate the frontend decimal wire test, delete the superseded internal/usage ingestion engine, and stamp the design BUILT."
---

# Plan: SQLite usage ledger Slice 3 — retiring the legacy `internal/usage` ingestion engine

**Status:** 2026-12-07 (planned against `25d5bde`).
**Design:** [`sqlite-usage-ledger.md`](sqlite-usage-ledger.md) (Slices 1 and 2 are built and live; all five open questions `OQ-L1`–`OQ-L5` are settled in its Decision Ledger).
Precedence: the design wins on behavior, the tree wins on fact, this file is the Slice 3 build sequence.

> **In short.** `serve`, `GET /api/usage`, and `report` already run exclusively on `internal/ledger/`. Slice 3 removes the superseded `internal/usage` ingestion engine (~5k lines in `internal/usage/` plus its `usage.sqlite` / `bridge` ingestion callers) while keeping `internal/usage/model.go` (the public v1 wire contract), `internal/usage/demo.go` (rewritten without `bridge`), and `engines/bedrock-spend/` (catalog, pricing, and offline CUR2 backtest per `OQ-L4`).

## Map

| Path | Change |
| :--- | :--- |
| `internal/usage/model.go` | Keep intact as the zero-`bridge`-dependency v1 wire contract (`Snapshot`, `Window`, `Observed`, `Pricing`, `Subscription`, `Cache`, `Diagnostic`, `Initial`, etc.). |
| `internal/usage/demo.go` | Rewrite `Demo(now time.Time) Snapshot` directly on `model.go` types with zero `bridge` or `projection.go` dependency. |
| `internal/usage/demo_test.go` (new) | Unit test for `Demo(now)` JSON contract, `history-demo-synthetic` diagnostic, and zero filesystem side effects. |
| `internal/usage/*.go` (legacy engine & tests) | Delete `defaults.go`, `discovery.go`, `evidence.go`, `generations.go`, `projection.go`, `service.go`, `status.go`, and all 18 legacy ingestion/repair/replay/publication/oracle tests. |
| `internal/activitycli/defaults.go`, `internal/activitycli/main.go` | Remove `cache status` / `cache rebuild` subcommand routing, `publicCache(bridge.UpdateState, ...)`, and `usage.Rebuild` / `usage.CacheStatus` / `usage.CacheProjection` calls; update `--history-db` deprecation message to reference `ledger.sqlite` / `ledger sync`. |
| `internal/activitycli/*_test.go` | Update `defaults_test.go`, `presentation_test.go`, `placement_preflight_test.go`, and `repair_test.go` to remove `cache` subcommand and `bridge.Open` assertions while keeping `inventory`, `report`, and `serve`-never-creates-`usage.sqlite` coverage. |
| `frontend/src/decimalProducer.test.ts`, `internal/ledger/usagev1/wire_test.go` | Restore the Go-to-frontend decimal-wire round-trip test against a lightweight pure-Go `usagev1.Snapshot` fixture test (`TestFocusedDecimalProducerWire`) in `internal/ledger/usagev1/` (replacing the retired `internal/usage` shell-out). |
| `docs/design/sqlite-usage-ledger.md`, `roadmap.md` | Stamp design `stage: BUILT`, mark `OQ-L4` built in the Decision Ledger, and mark roadmap P2 #5 complete. |

## Reuse and boundaries

- **Keep `internal/usage` package path for v1 wire types.** `internal/ledger/project`, `internal/server`, and `internal/activitycli` all import `github.com/mschulkind-oss/tokenbadger/internal/usage` for `Snapshot` and its nested wire structs. Keeping `model.go` + `demo.go` in `internal/usage` avoids churning unrelated packages while eliminating 100% of the legacy ingestion engine and its `bridge` imports.
- **Keep `engines/bedrock-spend/` intact (`OQ-L4`).** `internal/ledger/price` imports `github.com/mschulkind-oss/bedrock-spend` for `catalog.json` loading, and the offline CUR2 backtest + Python parity tests (`tests/test_bedrock_spend*.py`, `tests/test_bedrock_billing_backtest.py`) depend on `engines/bedrock-spend/`. Do not delete `engines/bedrock-spend/` in Slice 3.
- **Leave `internal/diagnostics/log.go` and `internal/activitycli/discovery.go` `bridge` helpers untouched.** They use `bridge.Diagnostic`, `bridge.TraceEvent`, `bridge.ScanStats`, and `bridge.DefaultClaudeProjectsRoot` outside the `usage.sqlite` ingestion loop; decoupling `diagnostics`/`discovery` from `bridge` is separate follow-up work, not part of Slice 3.
- **Never touch retained `usage.sqlite` on disk (`OQ-L3`).** Deletion is strictly code deletion; nothing in the CLI or server deletes, opens, or migrates existing `usage.sqlite` files.
- **Keep `writeCacheHuman` in `internal/activitycli/presentation.go`.** `report` still renders `snapshot.Cache` (`*usage.Cache`, populated from the ledger) through `writeCacheHuman`.

## Traps

- `frontend/src/decimalProducer.test.ts` shells out to `go test ./internal/usage -run ^TestFocusedDecimalProducerWire$ -count=1`. Deleting `internal/usage/focused_boundary_test.go` before migrating that test breaks the frontend Vitest suite.
- `internal/activitycli/placement_preflight_test.go` loops over `[]string{"serve", "report", "rebuild", "inventory", "cached-report", "status"}` and invokes `cache rebuild` / `cache status`; removing the `cache` subcommand must update that matrix rather than leaving dead subcases.
- `internal/activitycli/presentation_test.go` calls `bridge.Open(..., "usage.sqlite", ...)` only to seed the legacy `cache status` / `cache rebuild` tests; keep `TestWriteCacheHuman` (which exercises `writeCacheHuman` directly on `*usage.Cache`) and the `inventory` presentation tests.
- `usage.Demo(now)` must keep exact wire parity with `frontend/src/usageApi.ts` (`parseUsageSnapshot`) and `frontend/src/test/fixtures/usage-demo.json` (7 daily windows, `today`/`lastHour`/`monthToDate`/`allTime`, `byModel`/`byAgent`/`byWorkspace`, `history-demo-synthetic` diagnostic, `mode: "demo"`).

## Tasks

### Task s1: Decouple usage v1 wire types and Demo() from bedrock-spend/bridge

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/usage/demo_test.go`
- **Criteria:**
  - **c1:** `internal/usage/demo.go` constructs `usage.Snapshot` directly from `internal/usage/model.go` types with zero `github.com/mschulkind-oss/bedrock-spend/bridge` import and zero calls to `projection.go`.
  - **c2:** `internal/usage/demo_test.go` verifies the v1 JSON shape, `Mode == "demo"`, `history-demo-synthetic` diagnostic, non-nil `Windows` and 7-day `Daily` slice, and no disk writes.
  - **c3:** `go test -timeout 60s ./internal/usage ./internal/ledger/project ./internal/server` passes.

Scope:
- Leave `internal/usage/model.go` unchanged.
- Rewrite `internal/usage/demo.go` so `Demo(now time.Time) Snapshot` populates `Windows` (`Today`, `LastHour`, `MonthToDate`, `AllTime`), `Daily` (7 days), `ByModel`/`ByAgent`/`ByWorkspace`, `Observed`, `Pricing`, and `Diagnostics` directly using `model.go` structs.
- Add `internal/usage/demo_test.go` asserting the v1 contract and verifying `Demo` matches the fields required by `frontend/src/usageApi.ts`.

### Task s2: Remove legacy cache subcommand and usage.sqlite ingestion callers from activitycli

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** No production or test file under `internal/activitycli/` references `usage.Rebuild`, `usage.CacheStatus`, `usage.CacheProjection`, `publicCache`, or `bridge.Open`.
  - **c2:** `cache` is removed from the subcommand dispatcher in `internal/activitycli/main.go` and `internal/activitycli/defaults.go`, and the `--history-db` deprecation message points to the profile `stateDir` (`ledger.sqlite`).
  - **c3:** `writeCacheHuman` and `report` continue to work unchanged, and `go test -timeout 120s ./internal/activitycli/...` passes.

Scope:
- Edit `internal/activitycli/main.go` to remove `"cache"` from the `case "report", "inventory", "cache":` switch and update the `--history-db` error message.
- Edit `internal/activitycli/defaults.go` to remove the `if command == "cache"` branch, the `publicCache` helper, the unused `database := filepath.Join(p.StateDir, "usage.sqlite")` variable, and the `bridge` import if no longer used.
- Update `internal/activitycli/defaults_test.go`, `internal/activitycli/presentation_test.go`, `internal/activitycli/placement_preflight_test.go`, and `internal/activitycli/repair_test.go` to drop `cache status` / `cache rebuild` cases and `bridge.Open` setup while keeping all `inventory`, `report`, `serve`, and `writeCacheHuman` coverage.

### Task s3: Migrate frontend decimal wire test off internal/usage ingestion engine

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Creates:** `internal/ledger/usagev1/wire_test.go`
- **Criteria:**
  - **c1:** `frontend/src/decimalProducer.test.ts` runs `go test ./internal/ledger/usagev1 -run ^TestFocusedDecimalProducerWire$ -count=1` with `ACTIVITY_DECIMAL_WIRE_FIXTURE` (with zero references to `internal/usage`, `usage.Refresh`, `usage.ReadReport`, or `usage.sqlite`) and verifies `parseUsageSnapshot` preserves the emitted 4098-char `clientCost.knownUSD` (`records: 4`) without rounding.
  - **c2:** `internal/ledger/usagev1/wire_test.go` implements `TestFocusedDecimalProducerWire` in package `usagev1`, emitting a bounded-decimal `usagev1.Snapshot` fixture from pure wire types (`usagev1.Demo` + `usagev1.ClientCost`, with zero SQLite DB or `bridge` imports), and both `go test -timeout 60s ./internal/ledger/usagev1` and `npm --prefix frontend test -- decimalProducer.test.ts` pass.

Scope:
- Trunk commit `43d0c0f` retired `internal/usage/`, moved `model.go`, `demo.go`, and `demo_test.go` to `internal/ledger/usagev1/`, and deleted the legacy `go test ./internal/usage` shell-out from `frontend/src/decimalProducer.test.ts`.
- Add `TestFocusedDecimalProducerWire` in `internal/ledger/usagev1/wire_test.go` that constructs a `usagev1.Snapshot` (from `usagev1.Demo(...)` with `Windows.Today.ClientCost` carrying a 4098-char bounded decimal `KnownUSD`, `Records: 4`, `Missing: 0`, `NonAdditive: true`), marshals it to JSON, and writes it to `ACTIVITY_DECIMAL_WIRE_FIXTURE` when set, without opening any SQLite DB or importing `bridge`.
- Update `frontend/src/decimalProducer.test.ts` to invoke `go test ./internal/ledger/usagev1 -run ^TestFocusedDecimalProducerWire$ -count=1` with `ACTIVITY_DECIMAL_WIRE_FIXTURE` pointing to a temp file and verify `parseUsageSnapshot` accepts the emitted JSON without rounding, keeping the existing pure-JS boundary test intact.

### Task s4: Delete legacy internal/usage ingestion engine and its tests

- **After:** s1, s2, s3
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/usage/` contains only `model.go`, `demo.go`, and their unit tests (`demo_test.go` / `wire_test.go`) with zero `github.com/mschulkind-oss/bedrock-spend/bridge` imports.
  - **c2:** `engines/bedrock-spend/` is untouched.
  - **c3:** `go test -timeout 120s ./internal/usage ./internal/ledger/... ./internal/server ./internal/activitycli/...` passes.

Scope:
- Delete the superseded legacy ingestion files in `internal/usage/`:
  `defaults.go`, `discovery.go`, `evidence.go`, `generations.go`, `projection.go`, `service.go`, `status.go`.
- Delete their legacy tests in `internal/usage/`:
  `cold_start_test.go`, `defaults_test.go`, `discovery_test.go`, `durable_scale_replay_test.go`, `focused_boundary_test.go`, `focused_integration_test.go`, `harness_test.go`, `incomplete_inventory_publication_test.go`, `integration_test.go`, `integration_wire_test.go`, `native_grouping_test.go`, `projection_test.go`, `publication_lock_test.go`, `publication_ready_test.go`, `repair_cost_test.go`, `repair_lifecycle_test.go`, `repair_test.go`, `service_test.go`, `synthetic_qualification_oracle_test.go`.
- Run `go vet ./...` and targeted Go + frontend tests to confirm zero dangling references.

### Task s5: Verify full suite, stamp sqlite-usage-ledger.md BUILT, and update roadmap

- **After:** s4
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `docs/design/sqlite-usage-ledger.md` is updated to `stage: BUILT` with `OQ-L4` marked `yes` in the Decision Ledger and Slice 3 recorded as completed in Status, §4.4, §8, and §11.
  - **c2:** `roadmap.md` marks P2 #5 complete.
  - **c3:** `just check-ci` passes, and `python3 scripts/check-doc-anchors.py` reports zero failures for `docs/design/sqlite-usage-ledger.md`, `docs/design/sqlite-usage-ledger-plan.md`, and `roadmap.md` (pre-existing stale anchors in unrelated `docs/` files are out of scope for Slice 3).

Scope:
- Update `docs/design/sqlite-usage-ledger.md` frontmatter (`stage: BUILT`, updated `next:` pointing to graduation to `docs/reference/`), Status paragraph, §4.4 (remove "and, until it is removed, the earlier usage index" and `cache rebuild`), §8, §11, and Decision Ledger row `OQ-L4` (`Built: yes`).
- Update `roadmap.md` to record P2 #5 (retire legacy `internal/usage`) as done.
- Run `python3 scripts/check-doc-anchors.py` and confirm zero failures are reported for `docs/design/sqlite-usage-ledger.md`, `docs/design/sqlite-usage-ledger-plan.md`, and `roadmap.md` (do not fix pre-existing stale anchors in unrelated docs).

## Verification

- `go test -timeout 120s ./internal/usage ./internal/ledger/... ./internal/server ./internal/activitycli/...`
- `npm --prefix frontend test -- decimalProducer.test.ts`
- `! (python3 scripts/check-doc-anchors.py || true) | grep -E '^\s+(docs/design/sqlite-usage-ledger(-plan)?\.md|roadmap\.md):'` (zero doc-anchor failures in files touched by this plan; repo-wide `just check-doc-anchors` has unrelated failures in other `docs/` files)
- `just check-ci` (at landing / Task `s5`)
