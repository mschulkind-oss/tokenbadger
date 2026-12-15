---
title: "SQLite usage ledger — per-file collector, facts, pricing, rollups, and coordinator trees"
status: accepted
stage: CURRENT
verified: 2026-12-15
verified_commit: 135d892
covers:
  - internal/ledger/schema.sql
  - internal/ledger/store.go
  - internal/ledger/open.go
  - internal/ledger/migrate.go
  - internal/ledger/merge.go
  - internal/ledger/write.go
  - internal/ledger/advance.go
  - internal/ledger/link.go
  - internal/ledger/requests.go
  - internal/ledger/read.go
  - internal/ledger/read_series.go
  - internal/ledger/read_session.go
  - internal/ledger/read_usage.go
  - internal/ledger/reprice.go
  - internal/ledger/reconcile.go
  - internal/ledger/verdicts.go
  - internal/ledger/export.go
  - internal/ledger/merge_bundle.go
  - internal/ledger/collect/collect.go
  - internal/ledger/collect/queue.go
  - internal/ledger/collect/roots.go
  - internal/ledger/collect/scan.go
  - internal/ledger/collect/step.go
  - internal/ledger/collect/watch.go
  - internal/ledger/extract/extract.go
  - internal/ledger/extract/claude.go
  - internal/ledger/extract/cloudusage.go
  - internal/ledger/extract/pi.go
  - internal/ledger/extract/piaux.go
  - internal/ledger/price/price.go
  - internal/ledger/price/fingerprint.go
  - internal/ledger/project/usage.go
  - internal/ledger/usagev1/model.go
  - internal/ledger/wire/types.go
  - internal/server/ledger.go
  - internal/activitycli/ledger.go
tags: [reference, usage, ledger, coordinators, sqlite]
summary: "As-built reference for Token Badger's persistent SQLite usage ledger (ledger.sqlite, schema 14; schema history in §Storage): per-file incremental tailing collector, deduplicated response facts, billing channels and one-time pricing with fast advance, auxiliary request logs, coordinator/worker run linkage, incrementally maintained rollups, public /api/usage projection, and failure/degraded states."
vantage:
  status-chip: true
---

# SQLite usage ledger — per-file collector, facts, pricing, rollups, and coordinator trees

**Status:** Verified 2026-12-15 against `135d892`. Covers the persistent SQLite usage ledger (`ledger.sqlite`, `PRAGMA user_version = 14`) in `internal/ledger/`, its background collector inside `tokenbadger activity serve` and one-shot `tokenbadger ledger sync`, the ledger v1 HTTP/CLI interface, the public `GET /api/usage` projection (`internal/ledger/usagev1/`), and the Coordinators UI. The legacy `internal/usage` ingestion engine and `cache` CLI subcommands have been retired; `engines/bedrock-spend/` retains its pricing catalog and offline billing backtest.

Usage accounting operates as a per-file tailing ledger rather than an all-or-nothing index. Each approved transcript file carries its own cursor and becomes current on its own; each model response is stored as one deduplicated fact; each fact is priced once at merge time; and every answer — including coordinator-and-worker spend across model switches — is a sum over incrementally maintained rollups paired with an explicit coverage block.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Schema, open, migrations (v1→v14) & one-writer store | `internal/ledger/` (`schema.sql`, `store.go`, `open.go`, `migrate.go`) | `Store`, `SchemaVersion`, `Open`, `OpenReadOnly`, `ErrNotCreated`, `ErrSchemaNewer`, `ErrForeignFile` |
| Fact merge, run linkage, auxiliary requests & rollups | `internal/ledger/` (`merge.go`, `write.go`, `link.go`, `requests.go`, `advance.go`) | `MergeFacts`, `LinkRuns`, `MergeRequests`, `FastAdvance` |
| Repricing, reconciliation, verdicts & multi-machine sync | `internal/ledger/` (`reprice.go`, `reconcile.go`, `verdicts.go`, `export.go`, `merge_bundle.go`) | `Reprice`, `Reconcile`, `RecordVerdict`, `Export`, `MergeBundle` |
| Readers, series, session trees & `/api/usage` projection | `internal/ledger/` (`read*.go`, `project/usage.go`, `usagev1/model.go`) | `Status`, `Coordinators`, `Session`, `Series`, `ProjectUsage` |
| Incremental per-file collector & commit queue | `internal/ledger/collect/` (`collect.go`, `queue.go`, `roots.go`, `scan.go`, `step.go`, `watch.go`) | `Collector`, `CommitWindow`, `CommitBytes`, `StepBytes` |
| Harness extractors (Claude Code, pi, auxiliary logs) | `internal/ledger/extract/` (`claude.go`, `cloudusage.go`, `pi.go`, `piaux.go`) | `ExtractFile`, `Fact`, `RequestRecord` |
| Embedded price catalog & model fingerprints | `internal/ledger/price/` (`price.go`, `fingerprint.go`) | `Catalog`, `PriceFact`, `Fingerprint` |
| Shared wire types, HTTP routes & CLI commands | `internal/ledger/wire/`, `internal/server/ledger.go`, `internal/activitycli/ledger.go` | `wire.Status`, `wire.Coordinators`, `wire.Session`, `wire.Series` |

**Reads with:** [`ledger-v1.md`](ledger-v1.md) (exact HTTP routes, CLI flags, and wire shapes), [`usage-v1.md`](usage-v1.md) (public `/api/usage` projection), [`usage-ledger.md`](usage-ledger.md) (shared fidelity, reconciliation, and multi-machine portability contract), [`price-model.md`](price-model.md) (rate cards, capacity, and repricing model), and [`offline-billing-backtest.md`](offline-billing-backtest.md) (offline AWS CUR2 invoice reconciliation).

---

## Terms

- **Ledger:** The SQLite file `<state>/ledger.sqlite` holding per-file cursors, deduplicated response facts, run linkage, auxiliary request records, rollups, price history, reconciliation findings, and verdicts.
- **Collector:** The single-writer background loop (in `tokenbadger activity serve`) or one-shot pass (`tokenbadger ledger sync`) that discovers approved history files, tails them incrementally, and commits batches to the ledger.
- **Fact:** One deduplicated model response stored in `facts`, carrying observed token counts, model/provider metadata, billing channel, and list-price estimate — never prompt or completion bodies.
- **Billing channel:** How a response is paid for based on recorded evidence: `metered` (priced at Bedrock list rates) or `subscription` (non-Bedrock providers such as Claude subscription or GitHub Copilot; counted in tokens and kept out of metered cost totals).
- **Carried model:** For a pi response whose JSONL record omitted a model field, the most recent model declared earlier in the same pi session.
- **Rollup:** An incrementally maintained summary table (`minute_usage`, `run_totals`, etc.) updated inside the same transaction as fact merges so reads sum small tables instead of scanning raw facts.
- **Coordinator / Worker:** The main thread of a harness session (`coordinator`) and any subagent thread launched beneath it (`worker`), linked via harness run/session evidence.
- **Segment:** A contiguous span of a coordinator session running on one model before a model switch.
- **Ledger v1:** The read-only HTTP (`GET /api/ledger/*`) and CLI (`tokenbadger ledger ...`) interface serving ledger answers with identical wire shapes.
- **Generation:** A monotonically increasing counter bumped on committed ledger changes; clients use it to avoid redundant refetches.
- **Background fact:** A response recorded in an auxiliary usage log (such as Claude Code cloud-usage or pi auto/recap/work-control/nested-run/fork files) rather than a primary session transcript.
- **Held record:** An auxiliary request record whose matching transcript fact has not yet arrived; held until matched or aged into standalone reporting.
- **Legacy response:** A response written by an older harness format lacking fields present in current transcripts.
- **Unlinked worker run:** Worker usage observed in auxiliary cloud-usage records that cannot be joined to a specific subagent transcript run.

---

## Storage, facts, and merge semantics

`ledger.sqlite` lives in the profile state directory in WAL mode and evolves via forward-only migrations tracked by `PRAGMA user_version` (`SchemaVersion = 14`):

| Schema | Addition |
| :-: | :--- |
| 1 | Per-file cursors (`files`), deduplicated `facts`, `runs`, incremental rollups, generation counter |
| 2 | Billing channels (`metered` vs `subscription`) separating subscription Claude tokens from Bedrock metered spend ([D-L2](#settled-decisions)) |
| 3 | Auxiliary provider request and usage-log readers (`requests`, held records, background facts) |
| 4 | Pi non-Bedrock provider classification (`subscription` when recorded provider is not `amazon-bedrock`) |
| 5 | Pi carried-model attribution for records omitting model |
| 6 | GitHub Copilot per-token published-rate pricing reported in the `subscription` block ([D-L3](#settled-decisions), [OQ-L5](#settled-decisions)) |
| 7 | Append-only `fact_price_history` and `reconciliation_findings` (see [`usage-ledger.md`](usage-ledger.md)) |
| 8 | Human-recorded `verdicts` (`tokenbadger verdict record|list`) |
| 9 | `wire_events` table and `migrateWireEvents` (optional local eBPF wire capture; see [`yeet-wire-usage-stack.md`](yeet-wire-usage-stack.md)) |
| 10 | `resource_samples` (read-only host/jail/agent telemetry) |
| 11 | Wire reconcile state/indexes: `wire_events.reconcile_checked`, `wire_events_unmatched`, `wire_events_unchecked`, `requests_request_id`, `facts_at_ms` |
| 12 | Status summary indexes (`facts_cross_run_dups`, `runs_agent_id`, `requests_status_flags`) |
| 13 | `verdict_tags` key/value metadata |
| 14 | `facts.response_kind` and pi transcript re-read for assistant/compaction/failed/usage kinds |

### Per-file cursors and merge rule

Each approved source file has one row in `files` tracking its path, inode/size/mtime, byte offset, and state (`behind`, `current`, `error`, `gone`). Re-reading any prefix of a file is idempotent: facts merge on their harness deduplication key, keeping the highest observed token counters (monotone replacement for streaming chunks that report partial usage before the final chunk) and applying the delta to affected rollup buckets inside the same SQLite transaction.

**Content-free invariant.** No prompt, completion, tool input, tool result, task description, title, or error text is stored anywhere in `ledger.sqlite`.

### Pricing, billing channels, and fast advance

Each fact is priced once at merge time against the embedded catalog (`internal/ledger/price/`) and tagged with the catalog revision and model fingerprint:

- **Metered responses** (`billing_channel = 'metered'`): Bedrock Claude Code responses and pi responses with `amazon-bedrock` (or no recorded provider) are priced at Bedrock list rates. Missing rates leave cost `null` and mark coverage partial rather than coercing to `$0.00`.
- **Subscription responses** (`billing_channel = 'subscription'`): Claude Code responses without Bedrock evidence and non-Bedrock pi responses (such as `github-copilot`) are counted in tokens and excluded from metered cost totals ([D-L2](#settled-decisions)).
- **Per-token subscription pricing (GitHub Copilot):** Copilot responses remain in the `subscription` channel and are priced at Copilot's published rates beside subscription tokens — never folded into metered cost ([D-L3](#settled-decisions)). Keeping Bedrock metered cost and Copilot subscription cost apart preserves line-for-line reconciliation against the AWS bill and prevents an unpriced Copilot model from marking metered totals partial ([OQ-L5](#settled-decisions)).
- **Fast advance on catalog updates:** When the embedded catalog revision changes, facts whose model fingerprint provably has identical rates advance immediately to the new revision without re-reading source files; only facts with changed or newly added rates are repriced in batches while status reports `mixedPrices` until complete.

### Provider requests and auxiliary usage logs

Beyond primary Claude Code and pi session JSONL transcripts, the collector ingests auxiliary usage sources (`internal/ledger/extract/cloudusage.go`, `piaux.go`, `internal/ledger/requests.go`):

- Claude Code cloud-usage records and workflow subagent logs.
- Pi auto-mode, recap, work-control, nested-run, and fork history files.

Auxiliary records reconcile against transcript facts when both exist (preventing double counting), remain as held records while awaiting their transcript counterpart, and surface as background facts or unlinked worker calls when no primary transcript exists.

### Rollups and generation counter

Every committed batch updates per-minute, per-day, and per-run rollups in the same transaction as `facts` and increments the ledger generation counter. Read queries (`GET /api/ledger/*`, `GET /api/usage`, `tokenbadger ledger ...`, `tokenbadger spend ...`) open `ledger.sqlite` read-only and never scan raw transcript files or trigger collection.

---

## Collector and one-writer discipline

- **Bounded discovery and tailing:** `internal/ledger/collect/` discovers approved Claude Code and pi roots under bounded workspace discovery rules ([`discovery-walk-bounds.md`](discovery-walk-bounds.md)). Newly modified files are prioritized ahead of historical backlog so live sessions become visible within seconds while older files catch up smoothly.
- **Commit queue:** Extracted batches coalesce in `internal/ledger/collect/queue.go` up to `CommitWindow` (2s) or `CommitBytes` (`StepBytes`) before committing in one WAL transaction, bounding SQLite write contention.
- **One writer per state directory:** `tokenbadger activity serve` holds the state-directory writer lock (`internal/config/writer_hold.go`) for the collector and inventory refreshes. `tokenbadger ledger sync` takes the same lock, drains all pending files to current, and exits; if `serve` already holds the lock, `ledger sync` refuses and reports that the collector is already running. Other mutating commands (`inventory add`, `inventory remove`) refuse while `serve` holds the lock; readers never acquire the lock.

---

## Coordinator and worker run linkage

The ledger reconstructs session trees across coordinator and worker threads (`internal/ledger/link.go`, `internal/ledger/read_session.go`):

- **Claude Code:** Links subagent transcripts to their parent session via shared session ID and agent/tool-use launch metadata.
- **Pi:** Links spawned worker JSONL transcripts to their parent coordinator via recorded launch and session references, tracking depth, link evidence, requested model alias, resolved model ID, and observed models.
- **Model-switch segments:** Coordinator sessions split into contiguous model segments so queries can answer spend since a model switch (`sinceModel`).
- **Non-terminal flags:** Runs record counts of non-terminal or incomplete chunks and launches without observed usage so operators see gaps rather than silent zeros.

---

## Read interfaces and public usage projection

Ledger v1 exposes HTTP routes for status, coordinators, series, coverage, capabilities, and sessions (`GET /api/ledger/*`, guarded by the server's loopback, Host, and Origin checks) and matching `tokenbadger ledger` CLI subcommands (`--format json|table`). Every answer carries the effective time range, `listEstimate`, the coverage block (backlog, unpriced facts, `mixedPrices`, oldest observed transcript), and the ledger generation number. Full wire schemas and route parameters live in [`ledger-v1.md`](ledger-v1.md).

- **Local identifier visibility:** Local ledger v1 views (`GET /api/ledger/*`, `tokenbadger ledger coordinators|session`, and the Coordinators tab) include opaque `sessionId` and worker `agentId` identifiers so operators can disambiguate concurrent sessions and pass IDs to CLI commands, while `GET /api/usage` remains ID-free ([OQ-L1](#settled-decisions)).
- **No launcher task labels:** Worker rows omit model-written launcher task labels to uphold the content-free invariant; workers are distinguished by agent type, requested model, start time, and order ([OQ-L2](#settled-decisions)).

### Public usage projection

`GET /api/usage` and `tokenbadger report`-compatible usage windows are projected directly from the ledger's rollups (`internal/ledger/project/usage.go`, `internal/ledger/read_usage.go`, `internal/ledger/usagev1/model.go`). The projection preserves the ID-free `usage-v1` contract ([`usage-v1.md`](usage-v1.md)): `observed` and `pricing` describe metered Bedrock responses only, while `subscription` reports non-Bedrock token counts alongside Copilot's published-rate estimate.

---

## Failure and degraded states

The ledger never silently resets, truncates, or reports fake zeros on error (`internal/ledger/open.go`, `internal/server/ledger.go`):

- **`ledger-not-created` (HTTP 503):** Returned when `ledger.sqlite` does not yet exist; never fabricates empty zero-usage totals.
- **`ledger-schema-newer`, `ledger-foreign-file`, `ledger-unavailable`, `ledger-state-unsafe`, `ledger-migration-failed`, `catalog-load-failed` (HTTP 503):** Corrupt, foreign, unreadable, or newer-schema files are refused explicitly. Activity and quota routes continue serving unaffected. A read-only opener returns `ledger-migration-failed` on an older schema until the writer upgrades it.
- **`root-unresolved`:** Unresolved workspace/root paths are recorded explicitly rather than guessed or dropped.
- **`mixedPrices` and partial coverage:** While catalog repricing is in progress or when any model lacks a published rate, every answer flags `mixedPrices` or partial pricing in its coverage block.

---

## Boundaries and non-goals

- **Legacy `usage.sqlite` is not imported:** Existing pre-ledger `usage.sqlite` files are left untouched and unopened. All-time totals start from the oldest transcript still on disk and report that boundary in coverage ([OQ-L3](#settled-decisions)).
- **No invoice reconciliation inside `ledger.sqlite`:** Line-by-line AWS CUR2 billing backtest remains in `engines/bedrock-spend/` ([`offline-billing-backtest.md`](offline-billing-backtest.md)); multi-provider bucketed reconciliation lives in `internal/reconcile/` ([`usage-ledger.md`](usage-ledger.md)).
- **No coordination-quality grading:** The ledger measures usage by role; evaluating delegation quality is left to the operator.
- **No unlogged calls in transcript-derived ledger totals:** Headless or external API calls that leave no approved history file or auxiliary log are out of scope for the facts/rollups, while the optional `wire_events` fallback can record content-free eBPF wire observations separately (schema 9+) without mutating `facts`, `minute_usage`, or `run_totals`.

---

## Settled decisions

| ID | Decision | Date | Source |
| :--- | :--- | :--- | :--- |
| D-L1 | Build proceeded on initial leanings, reversible on ruling (owner, 2026-11-16: `"implement without delay ... we can go back and change"`). | 2026-11-16 | Owner ruling |
| D-L2 | Subscription Claude usage is counted in tokens and reported apart, never priced as metered Bedrock spend (owner, 2026-11-16: `"for now just count those in tokens and identify them separately"`). | 2026-11-16 | Owner ruling |
| D-L3 | GitHub Copilot responses are priced at Copilot's published rates and reported beside subscription tokens in the `subscription` billing channel, apart from metered cost. | 2026-11-18 | Owner approval |
| OQ-L1 | Show opaque `sessionId` and worker `agentId` on local ledger v1 coordinator views only; keep `GET /api/usage` ID-free. | 2026-12-07 | Designer decision (owner may overturn) |
| OQ-L2 | Omit model-written launcher task labels from worker rows to preserve the content-free charter invariant; identify workers by agent type, requested model, start time, and order. | 2026-12-07 | Designer decision (owner may overturn) |
| OQ-L3 | Leave legacy `usage.sqlite` untouched and do not import pre-ledger October usage; report oldest-transcript coverage honestly while keeping an optional future importer possible without redesign. | 2026-12-07 | Designer decision (owner may overturn) |
| OQ-L4 | Retire and delete the legacy `internal/usage` ingestion engine and `cache` CLI subcommands, moving v1 wire types to `internal/ledger/usagev1/` and retaining `engines/bedrock-spend/` for pricing and offline billing. | 2026-12-07 | Designer decision (owner may overturn) |
| OQ-L5 | Keep GitHub Copilot per-token cost in the `subscription` block, apart from Bedrock metered totals, to preserve line-for-line AWS bill reconciliation and payment-regime separation. | 2026-12-07 | Designer decision (owner may overturn) |
