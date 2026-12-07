---
title: "Usage ledger — event contract, per-field fidelity, reconciliation, and multi-machine portability"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: f768607
covers:
  - internal/local/local.go
  - internal/local/antigravity.go
  - internal/report/report.go
  - internal/reconcile/reconcile.go
  - internal/ledger/store.go
  - internal/ledger/reprice.go
  - internal/ledger/reconcile.go
  - internal/ledger/export.go
  - internal/ledger/merge_bundle.go
  - internal/activitycli/ledger.go
tags: [reference, tokenbadger, usage, ledger, fidelity, reconciliation]
summary: "As-built reference for Token Badger's usage-ledger contract: immutable usage events, per-field fidelity (observed/estimated/unavailable), null-vs-zero semantics, coverage-bearing aggregates, deduplication, versioned repricing with append-only price history, general bucketed provider reconciliation, and multi-machine export/merge."
vantage:
  status-chip: true
---

# Usage ledger — event contract, per-field fidelity, reconciliation, and multi-machine portability

**Status:** Verified 2026-12-07 against `f768607`. Covers the shared post-hoc usage-ledger contract implemented across the read-only offline collector (`internal/local/`, `internal/report/`), the persistent single-writer SQLite usage ledger (`internal/ledger/`), the general bucketed provider reconciler (`internal/reconcile/`), and the `tokenbadger collect`/`report`/`ledger` CLI surfaces.

Every usage event carries a value *and* a fidelity for each token field, because local agent transcripts and bridges write missing counts and genuine zeros identically. The ledger's defining invariant is that it never silently turns an unknown into a zero — in an event, in a price lookup, in a reconciliation bucket, or in an aggregate.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Multi-store offline adapters (Claude, Codex, pi, Copilot, Antigravity, OpenCode, Muse) | `internal/local` | `Collect`, `Observation`, `Field`, `Antigravity` |
| Schema-3 report & coverage aggregation | `internal/report` | `Build`, `Report`, `Summary`, `Field`, `Finding`, `CaptureReadiness` |
| Bucketed `(provider, UTC day, model)` reconciliation engine | `internal/reconcile` | `Reconcile`, `ReasonClass`, `ObservedBucket`, `BilledBucket`, `ProviderStatus`, `Finding`, `DefaultThreshold` |
| Persistent SQLite ledger, append-only price history & findings | `internal/ledger` | `Store`, `SchemaVersion`, `Reprice`, `fact_price_history`, `reconciliation_findings` |
| Portable multi-machine bundle export & idempotent merge | `internal/ledger` | `BundleVersion`, `Export`, `MergeBundle`, `BundleHeader`, `BundleFact` |
| Ledger CLI (`sync`, `status`, `reconcile`, `export`, `merge`) | `internal/activitycli` | `runLedger` (`cmd/tokenbadger` / `internal/activitycli/ledger.go`) |

**Reads with:** [`ledger-v1.md`](ledger-v1.md) (SQLite ledger schema, HTTP routes, and operational states), [`usage-report.md`](usage-report.md) (read-only offline `collect`/`report` reference), [`rate-cards.md`](rate-cards.md) (published rate-card rows and provenance), [`request-evidence.md`](request-evidence.md) (local evidence validation and timing boundaries), [`../design/sqlite-usage-ledger.md`](../design/sqlite-usage-ledger.md) (persistent SQLite ledger design), [`price-model.md`](price-model.md) (rate cards, capacity, and repricing model), and [`../design/tokenbadger-architecture.md`](../design/tokenbadger-architecture.md) (overall package layout and honesty invariants).

---

## Principles and invariants

Five principles govern both ephemeral `collect`/`report` runs and the persistent SQLite ledger (`ledger.sqlite`):

- **P1. Fidelity over completeness.** An unknown is recorded as `unavailable` (null). Supplying a plausible number or `0` where the source has none is a defect, not a convenience.
- **P2. Observations are immutable; derivations are recomputed.** Raw observed token counts are written once and never edited. Shadow cost, reconciliation findings, and rollups are derived and recomputed as rate tables or rules change.
- **P3. Never in the path.** Ingestion is read-only and asynchronous. The ledger never sits between an agent and a provider, never mutates requests, and never blocks a caller.
- **P4. One writer per piece of state.** Readers open state read-only; one serialized writer owns mutations per store.
- **P5. Coverage is part of every answer.** Every aggregate reports how much of its input was observed (`count_known`, `count_unavailable`, `coverage`), never only a bare total.

---

## Unit of record and per-field fidelity

The unit of record is a **usage event**: one immutable record of one upstream model response as observed by one source. Each event carries:

- **Identity and provenance:** `event_id`, unique `dedupe_key`, UTC `occurred_at` with explicit `timestamp_granularity` (`ms` | `s` | `day` | `unknown`), `agent`, `source_store`, nullable `source_record_id`, store-namespaced `session_id`, attribution dimensions (`project`, `repository`, `git_branch`, `cwd`), verbatim `model_id_reported`, nullable `provider_id_routed`, opaque local `credential_id` (never a secret value), and `billing_regime` (`metered` | `subscription` | `marketplace`).
- **Token counts:** `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens`, and `reasoning_tokens` — each stored as a nullable `{value, fidelity}` pair — plus `total_tokens_reported` as a verbatim cross-check field that enters no sum.
- **Cost fields:** nullable `cost_actual` paired with `cost_actual_state` (`known` | `not_yet_reconciled` | `none_by_regime`), nullable derived `cost_shadow`, and `price_version` (set when `cost_shadow` resolves).

### Per-field fidelity

**Fidelity** is a three-valued provenance claim assigned by the adapter from explicit per-source, per-route knowledge — never inferred downstream from the numeric value:

| Fidelity | Value | Meaning |
| :--- | :--- | :--- |
| `observed` | number | The source reported the field **and** its route is known to preserve it. A genuine zero is `observed`. |
| `estimated` | number | A number was computed from a named basis (local price table, reconstruction, or agent self-report). |
| `unavailable` | null | The field was not produced, or its route is known to destroy it (for example, wire-bridge-zeroed Claude input/cache tokens or undecodable Antigravity protobuf payloads). |

> [!WARNING]
> **A zero is not evidence of observation.** On routes that zero-fill missing fields (such as Claude transcripts written behind a wire-bridge that drops `input_tokens` and cache fields on streaming responses), a literal `0` on disk is ingested as `{value: null, fidelity: unavailable}`. Conversely, a genuine `cacheWrite: 0` on a route that preserves cache fields (such as pi) is `{value: 0, fidelity: observed}`.

### Null semantics and coverage-bearing aggregates

Every null is disambiguated by a companion state rather than overloaded:

| Field | Null means | Never means |
| :--- | :--- | :--- |
| Token field | Fidelity is `unavailable` (missing or destroyed by route) | Zero tokens consumed |
| `cost_actual` with `none_by_regime` | Subscription or marketplace regime produces no per-request dollar bill | Free |
| `cost_actual` with `not_yet_reconciled` | Metered charge may exist at provider but has not been reconciled | No charge |
| `cost_shadow` | No rate-card row matched `model_id_reported` (`price_gap` recorded) | Model is free |
| `total_tokens_reported` | Source did not emit a total | Total is zero |

Aggregates never coalesce null to zero (`COALESCE(x, 0)` is forbidden in ingest and aggregation queries). Every aggregate emits `sum_known`, `count_known`, `count_unavailable`, and `coverage = count_known / (count_known + count_unavailable)`:

- If `coverage = 0`, the aggregate value is **null**, never `0`.
- If `0 < coverage < 1`, the sum is always reported alongside its coverage.
- `total_tokens_reported` is excluded from all sums and used strictly as a cross-check.
- Deduplication runs before aggregation, never after.

---

## Identity and deduplication

Local transcripts duplicate responses both within a single store (Claude writes one record per content block repeating full usage) and across stores (shared sessions or overlapping homes). Deduplication is mandatory before any sum:

- **Primary key (`dedupe_key`).** Upstream response ID when present (`gen_*` across Claude `message.id` and pi `message.responseId`).
- **Fallback key.** Deterministic composite of `(source_store, session_id, source_record_id)` when no upstream ID exists (for example, Copilot stores, which share no upstream ID namespace).
- **Intra-store grouping.** The Claude adapter groups assistant records by `message.id` and emits one canonical event taking the record with the largest output token count (handling streaming partial vs. final records) rather than summing per-block repeats.
- **Cross-store tie-break and retention.** When two sources report the same `dedupe_key`, the higher fidelity rank wins (`observed` > `estimated` > `unavailable`), breaking ties by earliest ingestion timestamp and deterministic store order. The canonical event retains a `seen_in` provenance list and unions non-conflicting attribution dimensions (`repository`, `git_branch`).
- **Collision visibility.** A genuine collision (same upstream key with conflicting payloads) increments a collision counter and records both source references rather than silently dropping either.

---

## Pricing, shadow cost, and derived price history

Shadow cost makes subscription, marketplace, and metered traffic comparable on a single USD axis without overwriting actual cost:

- **Versioned append-only rate table.** Rates are stored in USD per 1,000,000 tokens for `input`, `output`, `cache_read`, `cache_write`, and `reasoning` with `effective_from`/`effective_to` validity windows, source URL, and monotonic table version. Price changes append a new windowed row rather than editing history; see [`rate-cards.md`](rate-cards.md).
- **Three match outcomes:**
  1. Exact match on `model_id_reported`.
  2. Normalized match through explicit rules (stripping context suffixes such as `[1m]`, stripping `provider/` prefixes, lowercasing).
  3. No match — `cost_shadow` is **null**, `price_version` is empty, and one `price_gap` entry is recorded per distinct unknown model ID. Unknown models never fall back to a nearby model's rate or `0`.
- **Non-mutating repricing and auditability.** Observed token counts are never mutated ([P2](#principles-and-invariants)). In `ledger.sqlite`, `internal/ledger/reprice.go` persists append-only rows in `fact_price_history` keyed by `(fact_id, recorded_at_ms, id)` alongside atomic current-catalog (`catalog_revision`) rollups; ephemeral `collect` runs compute shadow costs on demand against the active rate table.

---

## Provider reconciliation

`internal/reconcile` compares local observed usage against provider-billed totals bucketed by `(provider, UTC day, model)`:

- `token_drift = observed_tokens - billed_tokens`
- `cost_drift = observed_shadow_cost - billed_cost`
- `drift_ratio = cost_drift / billed_cost` (defined only when `billed_cost > 0`; null-safe when either side is absent or zero)

A bucket is **matched** when both sides are non-null and both `|drift_ratio|` and `|token_drift| / billed_tokens` are within threshold (`DefaultThreshold = 0.02`, configurable via `Options`). Every non-matching bucket or unavailable provider produces a named `Finding` row — never an exception and never a silent zero-discrepancy claim:

| `ReasonClass` | Condition |
| :--- | :--- |
| `price_mismatch` | Tokens match within threshold, but shadow cost drifts beyond threshold (rate table error). |
| `missing_events` | Billed tokens exceed observed tokens beyond threshold (local coverage gap). |
| `double_count` | Observed tokens exceed billed tokens beyond threshold (dedupe or adapter bug). |
| `bucket_misalignment` | Window totals match across adjacent days, but individual UTC-day buckets diverge (timezone or granularity mismatch). |
| `no_provider_api` | Provider exposes no post-hoc usage API (such as Kilo, z.ai, Cerebras). Persisted idempotently **once per provider** via unique index `reconciliation_findings_no_api`, not duplicated per run. |
| `provider_unreachable` | Callable provider API failed or could not be reached on this run. |

Findings persist in `ledger.sqlite`'s `reconciliation_findings` table (`internal/ledger/reconcile.go`) and are exposed through both `tokenbadger report` (`internal/report/report.go`) and `tokenbadger ledger reconcile` (`internal/activitycli/ledger.go`), alongside the offline Bedrock CUR2 backtest (`engines/bedrock-spend/`) and OpenRouter generation join.

---

## Storage, one writer, and multi-machine portability

- **Persistent SQLite ledger (`ledger.sqlite`).** `internal/ledger` opens the writer connection in WAL mode with immediate transactions (`busy_timeout=30000`, `foreign_keys=1`) and all readers in `mode=ro` (`query_only=1`, `busy_timeout=5000`). Source cursors (`source_cursors` / per-file byte offsets and SQLite row IDs) advance inside the same transaction as event writes, so crashes between event commit and cursor commit cannot occur and reruns are idempotent.
- **Fail-closed per-source ingestion.** Unreadable files, trailing partial JSONL lines, malformed lines (quarantined without halting the run), and schema drift (stalling only the drifted source) are isolated per source; ingestion never opens source databases read-write and never reads credential files.
- **Storage-neutral offline collector.** `cmd/tokenbadger/collect.go` and `internal/local/` emit schema-3 evidence directly from disk under the same fidelity, dedupe, and coverage invariants without requiring a persistent database.
- **Multi-machine portability (`ledger export` / `ledger merge`).** `internal/ledger/export.go` and `internal/ledger/merge_bundle.go` lift the original v1 single-machine boundary by exporting portable JSONL bundles (`BundleVersion = 1`) of runs, claims, facts, and requests and idempotently merging/deduplicating them across machines sharing a subscription or billing account.

---

## What this subsystem does not do

- Does not perform live enforcement, budget gating, rate-limit pacing, or mid-flight traffic redirection.
- Does not depend on an in-path proxy or gateway; every number the ledger produces is obtainable with no gateway running.
- Does not enforce model allowlists (an external credential-owning policy layer, never an accounting responsibility).
- Does not modify the wire-bridge to log or cache bodies.
- Does not read prompt or completion bodies, tool arguments, or credential files (`~/.copilot/config.json`, OAuth tokens, API keys).
- Does not scrape provider web consoles for providers without a usage API.

---

## Why it's this way

Retained rulings from the settled design's Decision Ledger, kept here so sibling research/design docs and code comments resolve cleanly:

| ID | Why |
| :--- | :--- |
| GOAL | Primary goal is post-hoc accounting, not live quota watching, budget gating, or in-path proxying. |
| GOAL-2 | Cost and usage optimization is post-hoc analysis producing advice on provider, cache, and model choice — sharing the exact same event, fidelity, and dedupe invariants as accounting. |
| OQ-1 | Built as an open-source local toolkit (`tokenbadger`) for personal and professional workflows with content-free privacy defaults. |
| OQ-2 | Persistent v1 store is a single-writer WAL SQLite database (`ledger.sqlite`, `modernc.org/sqlite`) while keeping the event contract storage-neutral for ephemeral `collect` runs. |
| OQ-3 | v1 ingestion backfills every agent home on the local machine (host + project jails); multi-machine unification subsequently shipped via `ledger export` / `ledger merge`. |
| OQ-4 | Providers without a usage API (Kilo, z.ai, Cerebras) are never console-scraped; they use shadow cost plus a single idempotent `no_provider_api` finding, focusing active reconciliation on real billing surfaces. |
| OQ-5 | Permanently content-free by default: adapters whitelist token, timing, cost, and attribution fields and never read prompt/response bodies or credential files. |
| OQ-6 | Historical multi-version cost auditability uses append-only `fact_price_history` rows in `ledger.sqlite` alongside atomic current-catalog (`catalog_revision`) rollups, without ever mutating observed token counts. |
| OQ-7 | Model-allowlist enforcement is out of scope for the ledger and belongs externally at the narrowest credential-owning layer (metered/marketplace paths only, never subscription OAuth). |
| OQ-8 | Provider comparisons report schedules, coverage, and cache-hit break-even sensitivity as advice rather than issuing migration verdicts without a like-for-like measurement. |
| OQ-9 | Codex rollout parsing ships in `internal/local/local.go`; Antigravity (`agy`) ships in `internal/local/antigravity.go` recording undecodable protobuf token fields honestly as `unavailable`. |
| OQ-10 | Transcripts remain the primary source of record with `unavailable` as a first-class value; optional metadata-only observer extensions (`pack/`) and future OTel adapters remain additive only. |

---

## Current values

Verified at `f768607`.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| SQLite ledger schema version | `8` (`PRAGMA user_version`) | `internal/ledger/store.go` (`SchemaVersion`) |
| Offline report JSON schema version | `3` | `internal/report/report.go` (`Report.SchemaVersion`) |
| Portable export/merge bundle version | `1` | `internal/ledger/export.go` (`BundleVersion`) |
| Default reconciliation drift threshold | `0.02` (2% on both cost and token drift) | `internal/reconcile/reconcile.go` (`DefaultThreshold`) |
| SQLite writer busy timeout & journal mode | `30000` ms, `WAL`, `txlock=immediate` | `internal/ledger/open.go` (`writerQuery`) |
| SQLite reader busy timeout & mode | `5000` ms, `mode=ro`, `query_only=1` | `internal/ledger/open.go` (`readerQuery`) |
| `no_provider_api` uniqueness guarantee | One row per `provider` | `internal/ledger/schema.sql` (`reconciliation_findings_no_api`) |
| Append-only price history lookup index | `(fact_id, recorded_at_ms, id)` | `internal/ledger/schema.sql` (`fact_price_history_fact`) |
