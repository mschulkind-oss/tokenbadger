---
title: "The Token Badger overhaul in build order"
date: 2026-10-14
status: deprecated
stage: SUPERSEDED
planning-actions: none
next: "Archived — superseded by docs/reference/tokenbadger-architecture.md and docs/reference/web-ui-redesign.md"
depends-on: [token-badger-overhaul.md#OQ-1]
---

> **Superseded (archived 2026-12-17):** Historical October 2026 build plan for [`token-badger-overhaul.md`](token-badger-overhaul.md), superseded by [`docs/reference/tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md) and [`docs/reference/web-ui-redesign.md`](../reference/web-ui-redesign.md).

# Plan: The Token Badger overhaul in build order

**Status:** 2026-10-14. Completed against the tree, written against `1ad9094`.
**Design:** [`token-badger-overhaul.md`](token-badger-overhaul.md).
Precedence: the design wins on behavior, the tree wins on fact (cosmetic drift only), this file is advice and is the first thing to be wrong.

**Stop and report; do not commit** when: a test does not fail the way the task predicted; a named file is dirty with someone else's work (note: `cmd/tokenbadger/web.go`, `web/static/*`, `web_test.go`, `internal/quota/session_cache.go` are dirty at stamp time — rebase tasks onto the landed state first); a named symbol is gone; the fix needs a file outside the task's fence; a gate fails outside the task's scope.

[OQ-1](token-badger-overhaul.md#11-decision-ledger) (core placement) touches S2's paths only: default is a new package; if ruled otherwise, move the map rows. No task is blocked waiting — [OQ-2](token-badger-overhaul.md#11-decision-ledger)/[OQ-3](token-badger-overhaul.md#11-decision-ledger) have measured-default leanings inside their tasks.

## Map

| Path | Change |
| :--- | :--- |
| `internal/aggregate/*.go` (new, default per [OQ-1](token-badger-overhaul.md#11-decision-ledger) leaning) | shared core: filter struct, period bucketing, dimension breakdowns, insights |
| `internal/aggregate/*_test.go` (new) | core unit tests + web↔CLI parity test |
| `internal/local/local.go` (`Scan` and the file worker pool) | file worker pool + deterministic ordered merge |
| `internal/local/cache.go` (`Collection`/`cachedLines`) | single-unmarshal fusion point; 256 KB session read buffer |
| `internal/local/*_test.go` | determinism test, privacy-allowlist test, collector benchmark (new) |
| `cmd/tokenbadger/breakdown.go` (new) | `breakdown` subcommand |
| `cmd/tokenbadger/insights.go` (new) | `insights` subcommand |
| `cmd/tokenbadger/main.go` (`run` dispatcher) | register `breakdown`, `insights` |
| `cmd/tokenbadger/quota.go` (`session-cache query` flags) | `session-cache query --json`; resolve `stats` (implement or remove from usage) |
| `cmd/tokenbadger/*_test.go` | CLI tests: help/flag-error text, `--format`, `--json` |
| `cmd/tokenbadger/web.go` (`NewWebHandler`) | Explore API on core; exact repo match; coverage in responses |
| `cmd/tokenbadger/web/static/app.js` | hash router, Explore views, breadcrumbs, subscribe client, inline definitions |
| `cmd/tokenbadger/web/static/index.html` | Explore shells, breadcrumb bars, coverage indicator |
| `cmd/tokenbadger/websocket.go` (`DeltaHub`) | subscribe envelope, per-client projection, section snapshots, bounded queues, per-client seq |
| `cmd/tokenbadger/websocket_test.go` | subscription/projection/backpressure/resume tests |

## Reuse

- `Summarize` + `SummarizeSDK` (formerly `internal/report/report.go`, now `internal/derive/report.go`) — the core builds on these types, not beside them; mirror their `Field{value,units,unavailable}` shape for missing data.
- `Collection.ElapsedMS` (`cmd/tokenbadger/collect.go:106`, `internal/local/cache.go` `Collection`) — S1's live benchmark reads this; no new timing plumbing.
- `DeltaHub` poll/projection skeleton (`cmd/tokenbadger/websocket.go`) — S4 keeps the global-compute tick, adds per-client projection after it.
- `fetch`/`render` split per tab (`cmd/tokenbadger/web/static/app.js`: `fetchQuota`/`renderQuota`, `fetchEdges`/`renderEdges`, … orchestrated by `fetchAll`) + WS delta patch pattern (`connectWebSocket`) — S3 mirrors for Explore views.
- `session-cache query` flag set (`cmd/tokenbadger/quota.go`) — extend with `--json`, don't rewrite.
- Existing `just check` = `go fmt ./...` + `go vet ./...` + `go test ./...`; build via `just build`.

## Traps

- `seen`/`gen`/conflict logic and the `warn` map are order-sensitive — unordered worker merge silently shifts `Duplicates`/`Conflicts`; S1 merges in path order, always.
- `config is loaded twice`-class trap: Pi two-pass consume (the `consume()` fusion in `internal/local/cache.go`; `newThinkingTree` now lives in `settings_test.go`) — fusion must preserve thinking-settings reconciliation; `settings_test.go` cold/warm/revalidate matrix is the tripwire.
- `checkEdgeDeltas` uses file size as cursor (`cmd/tokenbadger/websocket.go`); rotation/truncation silently misses edges — S4 cursors by identity, not size alone.
- Substring repo match in `repoMatch` (`cmd/tokenbadger/web.go`) bleeds across repos — S3 replaces with exact-key match + disambiguation state.
- `cmd/tokenbadger/quota.go` advertised `stats` with no implementation (removed in S2 — see the overhaul [§8](token-badger-overhaul.md#8-cli-parity--every-view-has-a-command)) — don't leave it for later.
- Most subcommands discard flag errors (`invalid flags`, exit 1) — S2 threads usage text through each touched parser; don't boil the ocean, only subcommands this plan adds or touches.
- `allEdgesCache` grows unbounded in-process (`cmd/tokenbadger/websocket.go`) — S4 caps per-message output; full fix (bounded cache + disk cursor) is out of scope, say so in the commit.

## Tasks

### Task s1: Indexer perf (independent)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `local.Scan` uses a file-level worker pool with sorted paths and ordered merge into dedup state; `project()` is fused into `consume()` with a 256 KB session read buffer; workflow hash chains stay serial and the allowlist stays byte-identical.

- **Settled (D5, do not re-open):** file-level worker pool, sorted paths, ordered merge into dedup state; `project()` fused into `consume()` (one unmarshal); 256 KB session read buffer; workflow hash chains stay serial; allowlist byte-identical; before/after benchmarks (collector benchmark + live `ElapsedMS` warm and cold).
- **Preconditions:** `go test ./internal/local/` green at stamp commit; dirty files listed above reconciled.
- **Tests first:** determinism test (fixed fixture, 1 worker vs N workers, byte-identical aggregates + `Duplicates`/`Conflicts`); privacy test (cache bytes contain no transcript field outside allowlist); `BenchmarkCollectorScan` on a fixed fixture. Red command: `go test -run 'TestDeterministic|TestPrivacyAllowlist' ./internal/local/` then `go test -bench BenchmarkCollectorScan -benchtime 1x ./internal/local/`.
- **Change:** `internal/local/local.go` (pool + ordered merge); `internal/local/cache.go` (fusion, buffer); benchmark + tests.
- **Gates:** `go test ./internal/local/`; `just check`; live `collect` warm + cold elapsed recorded from `collection.elapsed_ms` (numbers in the commit message body).
- **Fences:** nothing under `cmd/`, `internal/report`, `internal/quota`.
- **Commit:** `perf(local): file worker pool with deterministic merge` (+ warm/cold elapsed before→after in body).
- **Report:** red runs, green gates, worker counts tried, before/after table.

### Task s2: Shared core + CLI (after S1 for timing calm, files-disjoint so parallel-safe)

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** One shared aggregation core computes buckets/breakdowns/insights from `Result` + filter, backing `breakdown`/`insights` CLI commands and `session-cache query --json` with `--help` and usage errors on every touched subcommand.

- **Settled (D3+D8, do not re-open):** one core computing buckets/breakdowns/insights from `Result` + filter; `breakdown`/`insights` flags (`--group-by`, `--granularity`, `--since/--as-of`, `--repo/--model/--provider`, `--format json|text`); `session-cache query --json`; every touched subcommand prints real usage on flag error and answers `--help`; `stats` implemented or removed from usage text.
- **Preconditions:** S1 landed (aggregates unchanged); `report.Summarize` signatures as at stamp.
- **Tests first:** parity test — fixed `Result` fixture, core output ≡ `breakdown --format json` output ≡ Explore API JSON (exact bytes modulo key order); CLI tests for `--help`, bad-flag usage text, `--format text|json`, empty-result state. Red: `go test -run 'TestParity|TestBreakdownCLI' ./internal/aggregate/ ./cmd/tokenbadger/`.
- **Change:** new core package (default; see [OQ-1](token-badger-overhaul.md#11-decision-ledger)); `cmd/tokenbadger/breakdown.go`, `insights.go`; `main.go` registration; `quota.go` `--json` + `stats` resolution.
- **Gates:** `go test ./internal/aggregate/ ./cmd/tokenbadger/ ./internal/report/`; `just check`; manual: `tokenbadger breakdown --help`, `tokenbadger insights --format text`, bad-flag invocation prints usage.
- **Fences:** no `web.go`/static/WS changes beyond what the API needs; no `internal/local` behavior changes.
- **Commit:** `feat(tokenbadger): shared aggregation core with breakdown/insights CLI`.
- **Report:** red/green runs, [OQ-1](token-badger-overhaul.md#11-decision-ledger) placement used, parity-test output, `stats` fate.

### Task s3: Web Explore + router (after S2; consumes the core)

- **After:** s2
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Hash routes `#/explore?...` render W1→W2→W3 with breadcrumbs, exact repo match + disambiguation, inline definitions, and persistent coverage indicator.

- **Settled (D2+D4+D9, do not re-open):** hash routes `#/explore?...` for W1→W2→W3 ([§5](token-badger-overhaul.md#5-explore-drilldown-and-hash-routing-d2-d4-d9) table); breadcrumbs every level; every refinable row/number a link; existing drilldowns fold into the chain (no modal dead ends); exact repo match + disambiguation; inline definitions; persistent coverage indicator; empty states naming the fix command.
- **Preconditions:** S2 API stable; dirty `web.go`/static files reconciled with whoever owns them.
- **Tests first:** `web_test.go` — Explore API golden JSON on fixture (≡ CLI JSON from S2 parity fixture); router test (hash ↔ state round-trip incl. back-button sequence); extend with handler tests for exact-match/disambiguation. Red: `go test -run 'TestExplore|TestHashRouter' ./cmd/tokenbadger/` (+ JS harness if the repo gains one — none exists at stamp; state that).
- **Change:** `web.go` Explore handlers on core; `app.js` router + views; `index.html` shells.
- **Gates:** `go test ./cmd/tokenbadger/`; `just check`; manual click-through: month→day→repo→detail, back button, deep-link paste in fresh tab, keyboard-only traversal of chart rows.
- **Fences:** WS protocol untouched (S4); quota/edges/calibration handlers behavior-unchanged (definitions text only).
- **Commit:** `feat(web): Explore drilldown with hash routing on shared core`.
- **Report:** red/green, manual checklist results, any handler whose golden JSON differs from CLI and why.

### Task s4: WS subscriptions (after S2; parallel-safe with S3, disjoint hunks)

- **After:** s2
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** WebSocket `subscribe` envelope performs global-compute → per-client projection with bounded queues, coalescing, and identity-based edge cursors.

- **Settled (D6, do not re-open):** `subscribe` envelope (plans/repos/sections); global-compute → per-client projection; section snapshots; per-client seq; bounded queue + write deadline + coalescing (`coalesced:true`); identity-based edge cursor surviving truncation; stdlib-only.
- **Preconditions:** `websocket_test.go` green at stamp; S2 filter struct reusable for subscription filters.
- **Tests first:** subscription filtering (client A subscribes repo X, repo Y delta doesn't wake it); unsubscribed-field omission (`ByRole` absent unless asked); slow-client coalescing (queue full → latest totals + flag, hub tick unblocked); resume (gap → section resync, no silent loss); protocol-compat (no-subscribe client gets today's behavior). Red: `go test -run 'TestSubscribe|TestProjection|TestBackpressure|TestResume' ./cmd/tokenbadger/`.
- **Change:** `websocket.go` envelope + projection + queues + cursors; `app.js` subscribe send + section-snapshot request on reconnect.
- **Gates:** `go test ./cmd/tokenbadger/`; `just check`; soak: multi-client run with one throttled client, hub tick latency observed flat.
- **Fences:** REST endpoints untouched; no indexer changes.
- **Commit:** `feat(ws): per-client subscriptions with bounded queues`.
- **Report:** red/green, [OQ-2](token-badger-overhaul.md#11-decision-ledger) bound chosen with measured justification, soak observation.

### Task s5: Insights + polish (after S2 core, S3/S4 for surfacing; lands last)

- **After:** s2, s3, s4
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Five caveated insights (drivers, cache efficiency, mix shift, anomaly days, expensive sessions) are computed in the core and surfaced in W4 and `insights` CLI.

- **Settled (D7+D9, do not re-open):** five insights (drivers, cache efficiency, mix shift, anomaly days, expensive sessions) from the core, shown in W4 + `insights`, each with cohort/coverage/era-split caveats inline; Era 2 default filter for OpenRouter stability claims; empty states with capture steps; `docs/qa` numbers for S1 live timings if [OQ-3](token-badger-overhaul.md#11-decision-ledger) rules C.
- **Preconditions:** S2–S4 landed; era-split helper available (see `docs/reference/provider-routing-eras.md`).
- **Tests first:** insight unit tests on fixture (drivers rank order, cache-write waste arithmetic, anomaly flag vs trailing median, era-split exclusion of Era 1 samples); golden `insights --format json` output. Red: `go test -run 'TestInsights' ./internal/aggregate/ ./cmd/tokenbadger/`.
- **Change:** core insights + CLI formatting + W4 panel + definitions text.
- **Gates:** `go test ./...`; `just check`; manual: each insight's caveat visible; Era 1-contaminated fixture correctly excluded/labeled.
- **Fences:** no protocol, routing, or indexer changes.
- **Commit:** `feat(tokenbadger): caveated insights in web and CLI`.
- **Report:** red/green, caveat checklist per insight, [OQ-3](token-badger-overhaul.md#11-decision-ledger) numbers location.

**Build order.** S1 first (risk-free, proves measurement). S2 second (unblocks S3/S4/S5). S3 and S4 parallel-safe after S2 (disjoint hunks; say which lands first in the commits). S5 last. Each task is one commit; parallel tasks touch disjoint files.

## Ships with

- Unit: determinism, allowlist-privacy, core bucket/breakdown/insight cases incl. empty/degenerate inputs, WS projection/backpressure/resume, CLI flag/help cases.
- Integration: web↔CLI parity test (S2, kept green by S3/S5); Explore API golden; multi-client soak note (S4).
- Tests to rewrite, not relax: any asserting substring repo match, unfiltered full-delta shape, or `invalid flags` behavior on touched subcommands — rewrite to the new contract.
- Docs: this plan deleted at graduation; S1 live numbers into commit body (and QA doc iff [OQ-3](token-badger-overhaul.md#11-decision-ledger) → C); CLI `--help` text is the user doc (no separate man page); update any `docs/reference` page whose "only/always" claim the new routes invalidate.
- Surfaces: `breakdown`/`insights` flags + `--help` text; `session-cache query --json`; WS `subscribe` envelope (document in code + design [§7](token-badger-overhaul.md#7-websocket-subscriptions-d6)); hash-route format (document in code); no config keys, no migrations, no generated files.
- Cheap and theirs: in-memory container choices, helper factoring, error wording (past the required usage-text cases), canvas-vs-DOM chart internals (constraint: linked DOM rows regardless).
- **Stop and ask** (blockers): any behavior choice contradicting D1–D9; any new network/disk I/O in the core (violates [§4](token-badger-overhaul.md#4-shared-aggregation-core--the-choke-point)); any transcript-text field entering cache/URL (violates P8/P9); [OQ-1](token-badger-overhaul.md#11-decision-ledger) ruling flipping S2 paths mid-build.

## Don't

- Don't add a framework, bundler, or dependency (D1, stdlib-only WS) — the plan fails closed on new imports.
- Don't parallelize within a workflow hash chain (correctness of commit-mismatch detection).
- Don't re-derive behavior the design settled — quote D1–D9, link the design, move on.
- Don't "fix" `session-cache scan` roots, prober cadence, or heartbeat intervals in passing — out of fence, file separately.

## Blockers

- Dirty-tree overlap: `web.go`, `web/static/*`, `web_test.go`, `session_cache.go` have uncommitted work at stamp — reconcile before S3.
- Settled design questions: [OQ-1](token-badger-overhaul.md#11-decision-ledger) (resolved 2026-10-14), [OQ-2](token-badger-overhaul.md#11-decision-ledger) (resolved 2026-10-14), [OQ-3](token-badger-overhaul.md#11-decision-ledger) (resolved 2026-10-14).
