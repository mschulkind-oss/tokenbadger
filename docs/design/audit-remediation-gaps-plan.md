---
title: "Plan: Static-Analysis Audit Gap Closure"
date: 2026-12-29
status: accepted
stage: DECIDED
planning-actions: none
next: "Execute Task s1 (Close audit gaps in Ledger Core (Slice 1))"
depends-on: [audit-remediation-gaps.md]
---

# Plan: Static-Analysis Audit Gap Closure

**Status:** 2026-12-29. Companion execution plan for [`audit-remediation-gaps.md`](audit-remediation-gaps.md).
All 10 tasks target disjoint slice subtrees (`After: none`) and contain all 40 Gap findings verbatim.

**Stop and report; do not commit** when:
- a finding's defect is no longer present at HEAD (explain what changed instead of inventing a fix);
- a fix requires changing an unrelated subsystem outside this task's scope;
- a gate fails outside this task's scope.

## Tasks

### Task s1: Close audit gaps in Ledger Core (Slice 1)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 4 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `internal/ledger/`
- **Findings (4):**

- `[Severity: Gap] internal/ledger/project/usage.go:33-38, 292-300 — reasonKeys / harnessID — Schema 14/15 additions are unwired in the public usage v1 projection: (1) harnessID only maps "pi" and "claude", collapsing "antigravity" (schema 15) into "(unknown)" / "Unknown harness" in ByAgent; (2) reasonKeys omits "failed-attempt" (emitted by merge.go:248 for schema 14 compaction_failed facts), dropping the reason and emitting a false "history-pricing-reason-unknown" diagnostic — Add "antigravity" to harnessID and "failed-attempt": true to reasonKeys, with tests in project/usage_test.go.`

- `[Severity: Gap] internal/ledger/wire/params.go:114-121 — ParseSession — Hardcodes case event.Claude, event.Pi: when validating ?harness=..., rejecting ?harness=antigravity with HTTP 400 invalid-harness despite schema 15 adding event.Antigravity as a first-class harness in files/runs/facts and Reader.Session — Add event.Antigravity to the switch in ParseSession and add a test in wire/params_test.go.`

- `[Severity: Gap] internal/ledger/read_usage.go:231-244 — answer.usageRows — Populates UsageCell.Reasons only for metered unpriced facts (m.unpriced > 0 AND f.priced = 0 AND f.channel = 'metered'); UsageCell.Subscription.Reasons is initialized to an empty map in subCounts() but never populated when m.sub_unpriced > 0 (e.g., an uncataloged github-copilot model) — Populate Subscription.Reasons for per-token subscription rows (m.sub_unpriced > 0 AND f.priced = 0 AND perTokenSQL) or remove the unused field.`

- `[Severity: Gap] internal/ledger/wire_events.go:689-715 — Store.RepriceUnpricedWireEvents — Commits raw s.db.BeginTx transactions directly instead of using s.write(...), bypassing writeErr classification (ErrDiskFull/ErrWriteFailed), periodic WAL TRUNCATE checkpointing (maybeCheckpoint), and generation bumping (unlike IngestWireJSONL, ResetWireIngest, and ReconcileWireEvents) — Commit chunks via s.write(...) and bump generation when updated > 0.`

### Task s2: Close audit gaps in CLI & Web Entrypoints (Slice 2)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 4 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `cmd/tokenbadger/`
- **Findings (4):**

- [Severity: Gap] `cmd/tokenbadger/pricing.go:520` — `runPricingExperiment` — Live execution is completely unwired in the CLI binary: `runPricingExperiment` hardcodes `runPricingExperimentWithDeps(args, out, diag, nil, nil)`, so any invocation without `--dry-run` unconditionally fails with `"live execution requires a configured window-state reader and probe runner"`. — Wire concrete `WindowStateReader` and `ProbeRunner` implementations or mark `pricing experiment` as dry-run-only in CLI help/usage.

- [Severity: Gap] `cmd/tokenbadger/web.go:793,914` — `resolveWebBindDefaults` / `hasOfflineFlag` — The `offline bool` parameter of `resolveWebBindDefaults` is never used inside the function, making `hasOfflineFlag(args)` dead work. — Remove the unused parameter and `hasOfflineFlag`, or apply offline-specific behavior if intended.

- [Severity: Gap] `cmd/tokenbadger/routes.go:1-121` — `runRoutes` (and `cmd/tokenbadger/quota_resets.go:1-156` — `runQuotaResets`) — Zero test coverage anywhere in `cmd/tokenbadger/*_test.go`. `routes.go` also lacks `fs.NArg() != 0` and inverted-window (`sinceT.After(asOfT)`) validation. — Add unit tests covering flag parsing, window bounds, JSON/text output, and empty/error states for both commands.

- [Severity: Gap] `cmd/tokenbadger/web_demo_test.go:10-61` — `TestWebDemoEndpoints` (and `web_orphans_test.go:20-50`, `web_test.go:240-244`, `brief_web_test.go:191-250`, `edge_attribution_path_test.go`) — Key test blind spots and false-green checks:
  - `web_demo_test.go` calls `NewWebHandler` directly and only checks 6 analytics routes, never exercising `runWeb("--demo")` or `/api/v1/today`/`/api/v1/quota/*`, which allowed the `--demo` personal-data leak to pass CI.
  - `web_orphans_test.go` only scans `internal/server`, ignoring routes registered in `cmd/tokenbadger/web.go`.
  - `web_test.go:240` claims `// Test 5-second prober cache debouncing` while only asserting `rec2.Code == 200` (false-green comment/assertion).
  - `brief_web_test.go` never writes actual generation records to `openrouter_generations.jsonl`, missing the `ReadGenerationsLog` file-vs-dir bug.
  - `edge_attribution_path_test.go` never tests `quota backfill --json`, missing the stdout JSON corruption bug.
  — Add targeted regression tests covering each of these paths.

### Task s3: Close audit gaps in Quota Daemon & Activity (Slice 3)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 2 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `internal/quota/`
- **Findings (2):**

- `[Severity: Gap] internal/quota/native_prober.go:67,400-445,500-560 — NativeProber.Probe / ProbeAllWithDebug / vendorBackoff — (1) canonicalVendorForPlan supports custom plan IDs via plan.Vendor, but Probe switches on planID instead of vendor, returning ErrUnsupportedPlan for any custom plan ID; (2) vendorBackoff.consecutive2xx is dead (only reset to 0, never incremented or read); (3) ProbeAllWithDebug never populates BulkProbeDebug.PlansMissing even though ComputePlanHealth (plan_health.go:228-235) uses PlansMissing to attribute bulk failures. — Switch on vendor in Probe, remove or wire consecutive2xx, and populate PlansMissing in ProbeAllWithDebug from enabledPlans() minus found.`

- `[Severity: Gap] internal/quota/probe_debug_test.go, window_group_series_test.go, reset_audit_test.go, plan_health_test.go, activity/credentials_test.go, activity/service_test.go — Missing Critical Tests — Key test gaps directly masked the P0/P1 bugs above: (1) probe_debug_test.go never tests Bearer / Authorization: Bearer redaction in plain text; (2) window_group_series_test.go only checks in-memory Tick returns and never round-trips grouped WindowSeries edges through ReadEdges, MarkWindowRolls, WindowSeriesForPlan, or CheckEarlyResets; (3) reset_audit_test.go never tests a jittering window that subsequently resets early or grouped Antigravity rows; (4) plan_health_test.go never tests recovery after a transient tick_skip within 15m; (5) activity/credentials_test.go only places ClaudeConfigDir inside HomeDir; (6) activity/service_test.go never tests requestClaude end-to-end for ignoredKeys/ignoredShape or state hydration across restarts. — Add targeted regression tests covering each of these six paths.`

### Task s4: Close audit gaps in Frontend UI (Slice 4)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 5 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `frontend/, web/`
- **Findings (5):**

- [Severity: Gap] `frontend/src/useActivity.ts:1`, `frontend/src/useUsage.ts:1`, `frontend/src/usageApi.ts:1`, `frontend/src/usageTypes.ts:1`, `frontend/src/useLedger.ts:1`, `frontend/src/ledgerApi.ts:1`, `frontend/src/ledgerFormat.ts:1`, `frontend/src/ledgerTypes.ts:1` — Dead legacy modules — All 8 non-test modules (~2,285 LOC total) from the pre-v1 dashboard are completely unreachable from `main.tsx`/`App.tsx` and are only imported by their own unit tests (along with ~7.7k lines of legacy fixtures in `frontend/src/testdata/` and `frontend/src/test/fixtures/`). — Either remove the dead modules and legacy fixtures or document/isolate them if intentionally kept as wire-contract libraries.

- [Severity: Gap] `frontend/src/ModelsView.tsx:246` — `ModelsView` — `urlState.ts:318-329` (`legacyRedirect`) specifically translates `#/performance?grain=sdk&view=providers` into `#/models?grain=sdk&panel=providers`, yet `ModelsView` initializes `grain` to `""` and never reads `grain` or `panel` from the URL hash, silently dropping the redirected query parameters. — Read initial `grain` and `panel` from `window.location.hash` query parameters (and optionally sync `grain` back to URL).

- [Severity: Gap] `frontend/src/TodayView.tsx:754` & `frontend/src/SessionDetailView.tsx:134` — Peak concurrency `?at=` drill & Brief links/omissions — Clicking the Peak concurrency card navigates to `#/sessions` without passing `at={peak_concurrency.at}`, and `SessionDetailView` never reads or forwards `?at=` to `GET /api/v1/sessions` (even though `cmd/tokenbadger/session_web.go:53-55` explicitly implements `?at=` for peak-concurrency drill-down). Also, `TodayView` ignores `BriefEvent.link` when `session_key` is absent and never renders `payload.brief.events_omitted`. — Forward `at` to `/api/v1/sessions`, honor `BriefEvent.link` for non-session targets, and disclose `events_omitted` when non-empty.

- [Severity: Gap] `frontend/src/CacheView.tsx:444` & `frontend/src/SessionDetailView.tsx:396` — Unrendered backend diagnostic fields — `CacheView` types but never renders `flapping.failover_traps`, `flapping.first_seen`, `flapping.switches_caveat`, or `savings.excluded_models`; `SessionDetailView` types but never renders `ttft_ms`, `queue_stall`, `compaction_prefix_break`, `detail.queue_stalls`, or `listEnv.data.rows_without_session` (and renders `r.time` as raw ISO strings). — Surface these fields in the respective tables/headers and format request timestamps consistently via `time.ts`.

- [Severity: Gap] `frontend/src/test/setup.ts:1` & `frontend/src/ModelsView.test.tsx:35`, `frontend/src/QuotaView.test.tsx:130`, `frontend/src/CoordinationView.test.tsx:35`, `frontend/src/SessionDetailView.test.tsx:35` — Test hygiene and missing coverage — `vitest.config.ts` does not enable `globals: true` and `src/test/setup.ts` does not register `afterEach(cleanup)`, so `ModelsView.test.tsx` and `QuotaView.test.tsx` leak rendered DOM trees across tests in the same file (and multiple view tests call `vi.stubGlobal("fetch", ...)` without `vi.unstubAllGlobals()`). Critical missing test cases include: (1) `mode: "offline"` passed through `parseQuotaSnapshot`/`parseQuotaHistory` (would have caught the P0); (2) `SessionDetailView` list mode and session-A → session-B navigation; (3) `CoordinationView` async `/lanes` fetch, error, and scope-change cache invalidation; (4) negative values in `formatCost`. — Add global `afterEach(() => { cleanup(); vi.unstubAllGlobals(); })` in `src/test/setup.ts` and add regression tests for the listed gaps.

### Task s5: Close audit gaps in Bedrock Spend Engine (Slice 5)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 4 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `engines/bedrock-spend/`
- **Findings (4):**

- `[Severity: Gap] engines/bedrock-spend/internal/cli/cli.go:53` (lines 63–129) — `parseArgs` — **Go CLI registers `report`/`watch` flags on `scan` and silently ignores invalid values.** Unlike Python `cli.py:37-54` (which registers report/watch flags only on applicable subcommands), Go registers `--mode`, `--from`, `--to`, `--poll-seconds`, `--max-updates`, `--catalog`, `--assumptions-file`, `--project`, `--agent`, `--model`, `--now` on all subcommands and skips their validation when `o.command == "scan"`. Invoking `bedrock-spend scan --mode bogus --from 2026-10-08 --poll-seconds -5` exits 0 silently. — Register report-only flags only for `report`/`watch` and watch-only flags only for `watch` to match `cli.py` and fail fast on misuse.

- `[Severity: Gap] engines/bedrock-spend/internal/spend/claude_metadata_ingest.go:283` — `Engine.updateClaudeMetadata` — **Bounded `batch_class` alternation wastes every second `Advance()` call when transcripts are idle.** Checking `class == "metadata" && len(d.Sources) > 0` skips metadata work even when zero transcript jobs are pending, causing every other `Advance()` batch to be a no-op while metadata files remain pending. — Gate the yield on whether any transcript source actually needs work, or reset `batch_class` when the transcript phase has zero pending jobs.

- `[Severity: Gap] engines/bedrock-spend/catalog.json:4` — top-level `checked_on` — **Stale top-level `checked_on` (`"2026-11-17"`) lags `revision` (`"aws-list-2026-12-21-v1"`) and entry-level `checked_on` (`"2026-12-18"`).** While current `.entries` have `effective_from <= 2026-11-05T18:00:00Z`, `as_of_current_rates` selects rates using top-level `checked_on`; any newly added Bedrock rate with `effective_from > 2026-11-17` will return `effective-rate-unknown` under `as_of_current_rates`. — Keep top-level `checked_on` synchronized with catalog updates and add a validation check ensuring `top-level checked_on >= max(entry effective_from)` for active entries.

- `[Severity: Gap] engines/bedrock-spend/internal/spend/pricing_test.go` (and `engines/bedrock-spend/internal/spend/replacement_*_test.go`, `engines/bedrock-spend/internal/backtest/compare_test.go`) — **Missing critical regression tests** for:
  1. Sub-day `effective_from`/`effective_before` cutover boundaries (`2026-11-05T17:59:59Z` vs `2026-11-05T18:00:00Z` / `20:00:00Z`).
  2. Bounded `Advance()` with `changedAttribution` or `selection_version` upgrade exceeding `2*MaxLines` (verifying all files are reselected, not only deferred ones).
  3. `Engine.Report()` with non-default pricing query while a bounded replacement job is active/suspended.
  4. Bounded replacement merging workspace + native snapshots where the native snapshot has higher output tokens.
  5. Backtest `export` + `compare` with `"30m"` cache-write TTLs.

### Task s6: Close audit gaps in Derive & Analytics (Slice 6)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 5 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `internal/derive/`
- **Findings (5):**

- `[Severity: Gap] internal/derive/report.go:45,349,410-452 — Summary.ActualUSD / RenderReport — Summary.ActualUSD is never populated by Summarize (always nil), and RenderReport hardcodes "actual USD unavailable" in text output even when --show-cost computed r.Local.Cost. — Either populate/render actual/blended cost or remove the dead Summary.ActualUSD field.`

- `[Severity: Gap] internal/derive/readiness.go:108-115,216,241 & internal/derive/helpers.go:63-68 — readiness / coreSamples / record — readiness hardcodes r.Status = "NOT settings-ready" and v.Settings/Attribution/Upstream = "blocked"/"unavailable" with no code path ever marking a route ready when all fields are known and denominator >= min. Also coreSamples and helpers.record silently discard json.Marshal/json.Unmarshal errors. — Compute readiness states from field counts (or explicitly document as static-blocked) and avoid silent JSON round-trip error swallowing.`

- `[Severity: Gap] internal/derive/rollup.go:34 — Filter.Tags — Declared on Filter and echoed in FiltersEcho, but never evaluated in Filter.matches (tag filtering only works if caller separately populates TagSince/TagUntil). — Document clearly or enforce tag window resolution where Filter.Tags is non-empty.`

- `[Severity: Gap] internal/derive/speed_context.go:88 & internal/derive/speed_ttft.go:255 — BuildContextEffect / BuildPerformance — BuildContextEffect lacks the explicit not_available_for_grain handling for SpeedGrainUpstream present in BuildSpeedProfile and BuildTTFTDecomposition; BuildPerformance does not validate section and silently returns an empty report for unknown section names. — Add explicit SpeedGrainUpstream status to BuildContextEffect and validate section in BuildPerformance.`

- `[Severity: Gap] internal/derive/projects_test.go:296 & internal/derive/calibration_test.go:108 & internal/derive/models_test.go:153 & internal/derive/session_test.go & internal/derive/run_summary_test.go — False-green & missing tests — (1) projects_test.go:296 tests only a single nil-token row, missing the multi-row partial-sum bug in projectRows/addToken; (2) calibration_test.go:108 never asserts EstimatedHalfLifeMins/EstimatedCutoffTTL10PctMins/ComparisonVerdict, missing the completely broken fitDecay regression; (3) models_test.go:153 only asserts len(CostPerOutput(...)) == 2, missing that every value is nil for metered/marketplace models; (4) session_test.go never tests legacy_tokrate with Performance timing, missing the broken requestCompletedMS switch; (5) calibration_test.go lacks tests for WindowRoll edges, WindowSeries in empirical/regression projections, and multi-model Muse OLS; (6) run_summary_test.go lacks tests for --agent <non-agy> TTFT isolation and nil CacheRead in countColdDropsUnder5m. — Add regression tests for each of these scenarios.`

### Task s7: Close audit gaps in Activity & Server (Slice 7)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 3 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `internal/activitycli/, internal/server/, internal/activity/, internal/collector/, internal/serve/, internal/uistate/`
- **Findings (3):**

- **[Severity: Gap] `internal/activitycli/ledger_matrix.go:1054-1065` — `matrixSourceLoader.genericWorkDatasets` —** `--matrix` advertises and accepts `--provider claude`, `bedrock`, `github-copilot`, and `work` (`ledger.go:228`, `ledger_matrix.go:130-165`), but `genericWorkDatasets` is completely stubbed and unconditionally returns `Available: false` (`"work setup source not configured in this environment"`) without querying `ledger.sqlite`, `wire-usage.jsonl`, or local transcripts. — Implement work-provider dataset loaders or clearly mark those providers as unsupported in CLI help/validation until wired.

- **[Severity: Gap] `internal/activitycli/ledger.go:1265-1299` — `ledgerReconcile` —** Non-three-stream `ledger reconcile` accepts `--provider`, `--since`, and `--until` flags on the shared `FlagSet` (`ledger.go:228-231`) but silently ignores all three unless `--three-stream`, `--bedrock-ce`, `--bedrock-cw`, or `--matrix` is also set, reconciling and persisting findings for all providers and all dates. — Either apply the filters to two-stream reconciliation or return a usage error when those flags are passed without a mode that honors them.

- **[Severity: Gap] `internal/server/v1_test.go:257-281` & `internal/activitycli/*_test.go` — Test coverage & false-green assertions —**
  1. `TestV1TodayGenerationMatchRetryBriefAndQuota` (`internal/server/v1_test.go:257-278`) sends `GET /api/v1/today?profile=personal&project=alpha` and asserts `len(payload.Projects.Rows) == 2` (both `alpha` and `beta`), creating a false-green test that hides the ignored `scope` filters. It also only checks `strings.Contains(env.AgentLink.CLI, "spend today")`, missing that `--json` is an invalid flag on `spend today`.
  2. Missing tests for: `ledger reconcile --bedrock-cw`, `ledger reconcile --three-stream --since/--until`, `ledger cache-retention --db <custom.sqlite>`, `lazyReader` recovery after transient open error, `v1Analytics` panic recovery, and `spend today` DST/midnight-rollover bucket hour shapes.
  — Replace the false-green assertions in `v1_test.go` with real scope-filtering and CLI flag-parsing checks (like `TestAgentLinkCLIParsesOnItsVerb` in `cmd/tokenbadger/costs_web_test.go`), and add regression tests for each P1 bug above.

### Task s8: Close audit gaps in Local Readers & Reconcile (Slice 8)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 4 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `internal/agy/, internal/local/, internal/localfixture/, internal/provider/, internal/reconcile/`
- **Findings (4):**

- `[Severity: Gap] internal/provider/sync_rotation_test.go:258` — `TestSyncOpenRouterSkipsUnchangedRewriteAndScan` — **False-green test assertion for skipping `local.Scan`.** The test writes a Claude transcript line with `"requestId":"gen-steady-1"` at top level instead of `message.id` (`pool.go:193` reads `msg["id"]`) and returns mock analytics fields `"provider_name"` / `"total_cost"` instead of `"provider"` / `"total_usage"`. Even if `local.Scan` ran on the second sync, `sess.jsonl` would be rejected with `missing_identity_or_usage` and produce `MatchedTurns == 0`, so the assertion `second.Reconciliation.MatchedTurns != 0` passes regardless of whether the scan was skipped. — Fix the fixture to put `"id":"gen-steady-1"` inside `"message"` and verify via a cold scan (or changed generation) that the fixture actually matches (`MatchedTurns == 1`) when scanned.

- `[Severity: Gap] internal/provider/sync.go:356` — `ParseDotEnv` — **Dead exported helper.** `ParseDotEnv` is never called in non-test code anywhere in the repository (only tested in `sync_test.go:968`), and `ResolveOpenRouterKeys` explicitly reads only the process environment (`sync.go:383`) rather than `.env` files, though the error message at `sync.go:1792` still instructs users to set keys *"in environment or .env"*. — Either remove `ParseDotEnv` and update the error message at line 1792, or clarify its intended caller.

- `[Severity: Gap] internal/agy/discover.go:147,159` — `discoverStatuslineLogs` — **Rotated `agy-statusline.jsonl.N` files outside `agy-capture/` directories are ignored.** `scanHome` and `dataDirs` use `addFile(..., "agy-statusline.jsonl")`, which skips rotated `agy-statusline.jsonl.1` etc., whereas `agy-capture/` directories use `addJSONLDir` and discover rotated logs oldest-first. — Discover rotated `agy-statusline.jsonl.<N>` siblings alongside `agy-statusline.jsonl` in oldest-first order.

- `[Severity: Gap] internal/reconcile/reconcile_test.go` & `internal/reconcile/three_stream_test.go` — **Missing test coverage for token-only/cost-only `Reconcile` buckets, mixed-case `ProviderStatus` canonicalization, and `ReconcileThreeStreams` RFC3339 day normalization.** Adding tests for these directly covers the three P1/P2 defects above in `internal/reconcile/`.

### Task s9: Close audit gaps in Pricing & Core Internals (Slice 9)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 3 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `internal/buildinfo/, internal/config/, internal/diagnostics/, internal/pricing/, internal/resstat/, internal/tags/`
- **Findings (3):**

- `[Severity: Gap]` `internal/pricing/schedule.go:157-960`, `internal/pricing/spill.go:1-438`, `internal/pricing/capacity.go:147-374`, `internal/config/config.go:46`, `internal/pricing/workmeta.go:197-214` — `PriceWorkload`, `AllocateBasePlusSpill`, `ResolveAccountPool`, `AmortizeByProject`, `PricingConfig.AccountPools`, `AttachActualToEvent` — Roughly 1,500 LOC of pricing logic plus the user-configurable `pricing.account_pools` config field have zero callers outside `*_test.go`. Operators who configure `pricing.account_pools` in `config.json` get validation on load but no runtime effect — Wire these modules into the CLI/API pricing paths or mark/gate unused config fields until integrated.

- `[Severity: Gap]` `Justfile:254-299` — `format` / `lint` / `lint-ci` / `test` / `test-all` (and `AGENTS.md:14`) — (1) `engines/bedrock-spend/` is an independent Go sub-module (`engines/bedrock-spend/go.mod`, 50+ test files) imported via `replace` by the root module, yet `format`, `lint`, `lint-ci`, `test`, and `test-all` never format, vet, staticcheck, or test `engines/bedrock-spend`; (2) `test-all` (line 299) omits `test-yeet-tap` (line 291) and `check-doc-anchors`/`check-doc-anchors-selftest`; (3) `AGENTS.md:14` references `just activity-web-sync`, which does not exist in `Justfile` — Add `engines/bedrock-spend` to `format`/`lint`/`lint-ci`/`test`/`test-all`, include `test-yeet-tap` in `test-all`, and reconcile `AGENTS.md:14` with `Justfile`.

- `[Severity: Gap]` `internal/tags/store_test.go`, `internal/buildinfo/buildinfo_test.go`, `internal/pricing/spill_test.go` — Missing critical test coverage — `tags.Window` (called by 10+ CLI/HTTP handlers) has zero unit tests (allowing the P1 open-ended union bug above to ship); `buildinfo.Read`, `infoFrom`, `Info.Short`, and `Info.String` have zero unit tests (only `Version()` is tested); and `spill_test.go` never verifies `json.Marshal` on `WindowAllocation` (missing the `+Inf` marshal failure under `BranchB`) — Add unit tests covering `tags.Window` edge cases, `buildinfo.infoFrom`/`Short`/`String`, and JSON marshaling across all `AllocateBasePlusSpill` branches.

### Task s10: Close audit gaps in Pack, Tools & Scripts (Slice 10)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All 6 finding(s) listed in this task are fixed in the owning files without unrelated edits.
  - **c2:** Every bug fix or changed behavior has a targeted regression test added or updated in the same commit.
  - **c3:** Relevant package tests pass cleanly with zero regressions.

- **Scope:** `pack/, tools/, scripts/, .pi/`
- **Findings (6):**

- `[Severity: Gap] pack/yeet-tap/src/agents.txt:1-19 & pack/yeet-tap/Makefile:76-82 & pack/yeet-tap/src/llm_parser.js:126 — parseAgentsList — agents.txt is never read at runtime (src/main.js uses hardcoded DEFAULT_AGENTS, Makefile install-user only copies src/*.js, and parseAgentsList is only called by unit tests). Edits to agents.txt silently have no effect in deployed taps. — Either remove agents.txt and parseAgentsList to keep DEFAULT_AGENTS as the single source of truth, or generate/check parity with agents.txt in unit tests.`

- `[Severity: Gap] tools/gate/checks/go-test.json,go-vet.json,gofmt.json,staticcheck.json,go-affected.json,python-test.json & Justfile:256 & pack/yeet-tap/Makefile:65 — Gate and CI coverage blind spots — (1) All Go checks in tools/gate/checks/ cover only cmd/, internal/, web/ and omit ./tools/release-gate/... (unlike Justfile); (2) tools/gate/checks/python-test.json and Justfile test-python only run tests/, omitting scripts/test_calculate_role_indices.py, scripts/test_check_doc_anchors.py, and scripts/test_scrape_livebench.py; (3) Justfile test-all omits test-yeet-tap; (4) pack/yeet-tap/Makefile test omits compiling/running pack/yeet-tap/tests/tls_common_bucket_test.c; (5) .github/workflows/ci.yml runs only just check-ci, leaving pack/tests, pack/yeet-tap/tests, tests/ (Python), frontend, and scripts/test_*.py unexecuted in CI. — Add ./tools/release-gate/... to tools/gate/checks/go*.json and staticcheck.json, add test-yeet-tap and check-doc-anchors-selftest to Justfile test-all and gate checks, and compile/run tls_common_bucket_test.c in pack/yeet-tap/Makefile test.`

- `[Severity: Gap] scripts/test_scrape_livebench.py:20-61 — ScrapeLiveBenchTests.test_local_scraping_and_summary — Hits live https://livebench.ai over the network with zero mocking and asserts exact mutable rankings (top1["model"] == "claude-fable-5.1", top1["overall"] == 88.0), failing offline or whenever LiveBench revises the in-place 2026_09_02 slug. — Serve local fixture CSV/JSON assets from an ephemeral http.server (or mock fetch_url) so the test is deterministic and offline.`

- `[Severity: Gap] pack/yeet-tap/scripts/discover-boringssl-targets.py:323-325 — _default_candidate_paths — Hardcodes only ~/code/*/.yolo/setups/*/home/local/share/claude/versions, ignoring ~/.local/state/tokenbadger/discovery.json, ~/projects/*, unified-home, and .yolo/home layouts that discover-gotls-targets.py:263-295 already supports. — Share workspace discovery logic with discover-gotls-targets.py so cold-start BoringSSL discovery covers all registered workspaces.`

- `[Severity: Gap] pack/yeet-tap/README.md:57,60 — Stale coverage/limit docs — README still states "Claude Code native binary (Bun, statically linked): Not covered" (despite discover-boringssl-targets.py + --boringssl shipping) and "Capped at 8 × 4096 bytes per call (> 32 KiB)" (while tls_common.h:16 now caps at MAX_CHUNKS = 16 / 64 KiB). — Update README.md to reflect BoringSSL offset discovery and the 64 KiB per-read cap.`

- `[Severity: Gap] .pi/skills/spend-breakdown/scripts/spend_breakdown.py, tools/reconcile_audit.py, scripts/fetch-rate-cards.py, scripts/peak-hours.py, scripts/render-cli-hero.py, pack/yeet-tap/src/inflate.js — Missing critical unit tests — Five standalone scripts have zero unit tests (which directly allowed the wrong 'failed_compaction' literal in reconcile_audit.py, the missing endpoint key in fetch-rate-cards.py, >24h bucket collision in spend_breakdown.py, and peak-hours.py boundary/table bugs to ship). Additionally, inflate.js is only tested on a small ~1.5 KiB payload without >16 KiB back-references or incomplete-tree 1-byte chunk splits, and http2.test.js lacks a multi-frame HTTP/2 Bedrock InvokeModelWithResponseStream test. — Add offline unit tests covering these scripts and edge cases.`
