---
title: "Tokenbadger architecture — two programs at one seam, one derivation per number"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: c3eaf03
covers:
  - internal/config/config.go
  - internal/config/discovery.go
  - internal/config/session_roots_explicit.go
  - internal/config/writer_hold.go
  - internal/local/local.go
  - internal/local/cache.go
  - internal/local/evidence.go
  - internal/local/performance.go
  - internal/pricing/card.go
  - internal/pricing/regime.go
  - internal/pricing/unified.go
  - internal/derive/rollup.go
  - internal/derive/brief.go
  - internal/derive/projects.go
  - internal/derive/models.go
  - internal/derive/cache.go
  - internal/derive/coordination.go
  - internal/derive/session.go
  - internal/derive/speed.go
  - internal/derive/compare.go
  - internal/derive/report.go
  - internal/derive/attribution.go
  - internal/derive/calibration.go
  - internal/derive/freshness.go
  - internal/serve/envelope.go
  - internal/quota/tracker.go
  - internal/quota/plan.go
  - internal/quota/service.go
  - internal/quota/window_steps.go
  - internal/tags/store.go
  - internal/uistate/scope.go
  - cmd/tokenbadger/main.go
  - cmd/tokenbadger/web.go
  - cmd/tokenbadger/web_orphans_test.go
tags: [reference, tokenbadger, architecture, accounting, quota, derivation]
summary: "As-built architectural reference for tokenbadger: the post-hoc accounting program (Collect, Reprice, Derive, Annotate, Serve) and the quota recorder meeting at a read-only evidence seam, one derivation per number with grains never pooled, honesty invariants H1–H8, the 5-step durable-root resolver, single-writer state ownership, mandatory serve.Envelope, and retained endpoint/CLI contracts."
vantage:
  status-chip: true
---

# Tokenbadger architecture — two programs at one seam, one derivation per number

**Status:** Verified 2026-12-07 against `c3eaf03` (architecture convergence landed at `9034242`). Covers the two-program boundary, package layering, storage and state ownership, the 5-step durable-root resolver, grain separation and honesty invariants H1–H8, the quota/accounting seam, the mandatory `internal/serve` envelope, and the retained HTTP/CLI contracts.

Tokenbadger is a pull-only, post-hoc accounting system for LLM work paired with a quota-recording program. The two programs ship in one binary (`cmd/tokenbadger`) with disjoint subcommand trees and meet only at a read-only durable directory and shared contract types: the recorder never prices or parses transcripts, the accounting program never executes probes, and the web tier never collects or mutates authoritative state. Every reported number has one derivation in `internal/derive`, carries its grain, coverage, and freshness in `serve.Envelope`, and emits null with a named reason — never zero — when evidence is absent or unproven.

| Component | Lives in | Role |
| :--- | :--- | :--- |
| Config, durable-root & session-root resolution, bounded discovery, writer locks | `internal/config/` (`config.go`, `discovery.go`, `session_roots_explicit.go`, `writer_hold.go`, `profile.go`) | One 5-step durable-root resolver, one session-root resolver, bounded workspace discovery, exclusive writer locks |
| Collect (offline multi-store evidence scan & cache) | `internal/local/`, `internal/agy/`, `internal/provider/` | Content-free transcript/store readers, fidelity-carrying observations, incremental accounting cache, explicit provider sync |
| Reprice (unified rate cards & regime classification) | `internal/pricing/` (`card.go`, `regime.go`, `unified.go`) | Single pinned Go rate-card source, schedule/MPI rules, model-family/regime classification |
| Derive (single derivation layer) | `internal/derive/` (`rollup.go`, `brief.go`, `projects.go`, `models.go`, `cache.go`, `coordination.go`, `session.go`, `speed*.go`, `compare.go`, `report.go`, `attribution.go`, `calibration.go`, `freshness.go`) | Every reported cost, cache, speed, TTFT, coordination, comparison, readiness, attribution, and calibration number |
| Annotate & scope grammar | `internal/tags/`, `internal/uistate/` | Owner-authored tag annotations (`tag_annotations.jsonl`) and shared URL/CLI scope grammar (`uistate_vectors.json`) |
| Serve envelope & CLI/HTTP projection | `internal/serve/envelope.go`, `cmd/tokenbadger/` | Mandatory `serve.Envelope` wrapper, CLI subcommand dispatch, read-only web server (`tokenbadger web`) |
| Quota recorder & activity quota | `internal/quota/` (`tracker.go`, `plan.go`, `service.go`, `window_steps.go`, `activity/`) | Subscription quota polling, hysteresis classification, durable telemetry/edge/gap logs, `quota service` |
| Persistent SQLite ledger & live activity stack | `internal/ledger/`, `internal/reconcile/`, `internal/activity/`, `internal/collector/`, `internal/server/`, `internal/activitycli/`, `internal/procstat/`, `internal/diagnostics/`, `internal/buildinfo/`, `internal/routehealth/` | Incremental per-file SQLite usage ledger (`ledger.sqlite`), `spend`/`ledger`/`activity` CLI & HTTP server (converging with `tokenbadger web` under [`web-ui-redesign.md`](../design/web-ui-redesign.md)) |

**Reads with:** [`sqlite-usage-ledger.md`](sqlite-usage-ledger.md) (persistent SQLite ledger and coordinator rollups), [`web-experienced-user.md`](web-experienced-user.md) (stories S1–S14, five surfaces, principles PA–PF, and derivation catalog), [`price-model.md`](price-model.md) (rate cards, capacity, and repricing rules), [`usage-ledger.md`](usage-ledger.md) (null, coverage, identity, and fidelity invariants), [`performance-analytics.md`](performance-analytics.md) (timing grains and TTFT/context analytics), [`web-url-state.md`](web-url-state.md) (global URL scope grammar), [`discovery-walk-bounds.md`](discovery-walk-bounds.md) (bounded workspace discovery), and [`charter.md`](../charter.md) (project scope and non-goals).

---

## Terms

- **Observation:** One normalized record of an upstream model response (or, for non-additive evidence, one invocation, message, or attempt) as reported by a source store.
- **Grain:** The producer-declared measurement boundary an observation belongs to (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`, or session-grain); two observations in different grains measure different things and are never pooled.
- **Derivation:** The single named function in `internal/derive` that turns observations into a reported number.
- **Fidelity:** Per-field claim label — `observed`, `estimated`, `reconstructed`, or `unavailable` — stating how a value came to exist.
- **Durable root:** The single directory resolved by `internal/config` holding every authoritative append-only log and derived cache shared across the seam.
- **Envelope:** The `serve.Envelope` response shape wrapping every HTTP and CLI-JSON derivation result.

---

## Program boundary and layers

### Two programs, one seam

Tokenbadger consists of two programs sharing one durable directory and narrow contract types (`internal/config`, `internal/pricing`), with no cross-imports of internals ([D1](#settled-decisions), [D2](#settled-decisions)):

1. **Accounting program** (`Collect` → `Reprice` → `Derive` → `Annotate` → `Serve`): reads source stores and durable quota logs, prices evidence under `internal/pricing`, derives every answer in `internal/derive`, and projects `serve.Envelope` over CLI and read-only HTTP.
2. **Quota recorder** (`tokenbadger quota watch`, `quota service`): polls configured probes, applies the `IsQuotaReading` gate, classifies transitions with record-time hysteresis, and appends to durable telemetry/edge/gap logs.

**Non-goals enforced at the boundary:**
- **Not a proxy or controller:** never sits in the request path, throttles, or mutates agent settings.
- **Not a benchmark harness:** model evaluations and role indices consume `collect` evidence exports externally ([D15](#settled-decisions), [`OQ-ARCH4`](#settled-decisions), [`charter.md`](../charter.md)).
- **Not a push or alerting system:** pull-only; S11 and S14 alerts surface in Brief events and `doctor` checks, never via webhooks or dispatched remediation ([`OQ-ARCH5`](#settled-decisions)).
- **Not a billing system of record:** provider analytics and invoices remain upstream truth; shadow or blended figures are never presented as bills.

### Layer contract and mandatory envelope

Each accounting layer flows strictly downstream:

1. **Collect** (`internal/local`, `internal/agy`, `internal/provider`): reads source evidence under a content-free allowlist, deduplicates by identity, and emits fidelity-carrying observations with computed `Collection.Mode` and source watermarks.
2. **Reprice** (`internal/pricing`): pure pricing over observations using the single pinned Go rate-card table (`internal/pricing/card.go`, `unified.go`). `data/rate-cards/*.json` and `scripts/fetch-rate-cards.py` serve only as review staging; no second runtime repricer exists ([D10](#settled-decisions)).
3. **Derive** (`internal/derive`): computes every reported number once. Legacy computing packages `internal/aggregate` and `internal/report` have been retired into `internal/derive` and `internal/local` ([D4](#settled-decisions)).
4. **Annotate** (`internal/tags`): appends owner-authored tags (`tag_annotations.jsonl`) joined into derivations at query time.
5. **Serve** (`internal/serve`, `cmd/tokenbadger`): thin argument/HTTP projection. Every HTTP handler and CLI-JSON derivation output is wrapped in `serve.Envelope` carrying `as_of`, `coverage`, `partial`, `stale`, `grain`, `n`, `warnings`, and the derivation payload ([D5](#settled-decisions)).

---

## Storage, state ownership, and durable-root resolution

### Complementary storage paths

Tokenbadger ships two storage paths sharing the same honesty, identity, and single-writer invariants ([D7](#settled-decisions)):

- **Persistent SQLite usage ledger (`internal/ledger/`, `<state>/ledger.sqlite`):** authoritative retained state (class 2) for incremental per-file tailing, `spend` / `spend today`, and coordinator/worker session trees ([`sqlite-usage-ledger.md`](sqlite-usage-ledger.md)). Legacy `internal/usage` (`usage.sqlite`) has been retired.
- **Ephemeral collect-and-derive (`internal/local/`, `collect` schema 3, `compare`, `report`, `performance`):** scans source stores and durable quota logs incrementally through the rebuildable accounting cache (class 3) and derives answers per request.

### State ownership

Every artifact falls into one of three classes — **source evidence** (external producers), **authoritative retained state** (irreplaceable logs and `ledger.sqlite`), or **derived state** (rebuildable caches) — with one writer per durable artifact:

| Artifact | Sole writer | Readers | Class | Missing / corrupt behavior |
| :--- | :--- | :--- | :--- | :--- |
| `<state>/ledger.sqlite` | `internal/ledger` collector (`activity serve` / `ledger sync`) | `spend`, `ledger`, `/api/ledger/*`, `/api/usage` | Authoritative retained | Returns `ledger-not-created` (503) when absent; refuses corrupt/foreign/newer-schema files explicitly |
| `<durable>/quota_telemetry.jsonl` | Quota recorder | Collect, Derive, `quota`, `doctor` | Authoritative retained | Absent reported in `coverage`; corrupt lines counted in `warnings` |
| `<durable>/quota_edges.jsonl` | Quota recorder | Collect, Derive, `quota`, `doctor` | Authoritative retained | Absent reported in `coverage`; corrupt lines counted in `warnings` |
| `<durable>/quota_gaps.jsonl` | Quota recorder | Collect, Derive, `doctor` | Authoritative retained | Write failures surface visibly in tick summaries and `doctor` |
| `<durable>/quota_state.json` | Quota recorder | Quota recorder, read-only `quota/current` | Authoritative retained | Corrupt state fails visibly; never falls back to empty comparison base |
| `<durable>/quota_config.json` | Operator / `quota plans` | Quota recorder, Collect, Derive | Authoritative retained | Missing/corrupt config surfaces visibly |
| `<durable>/tag_annotations.jsonl` | `tokenbadger tags` | Annotate, Derive | Authoritative retained | Unreadable path returns an error; never answers "no tags" |
| `<durable>/edge_attribution.json` | Accounting (`quota backfill`) | Agents, CLI | Derived (class 3) | Rebuildable from Collect + edges; never read by the recorder |
| Accounting / telemetry scan caches | Collect / web (when writable) | Collect / web | Derived (class 3) | Sweepable at any time; degrades to in-memory on read-only mounts |

**Cross-cutting ownership rules:**
- **Enforced single-writer locks ([D8](#settled-decisions)):** The quota recorder acquires an exclusive advisory lockfile in the durable root at startup and refuses to run if the root is read-only or another recorder holds the lock (naming the holder). `internal/ledger` enforces the same exclusive writer lock on `<state>` via `internal/config/writer_hold.go`.
- **Read-only web tier ([D8](#settled-decisions)):** `tokenbadger web` never appends to authoritative logs, never writes tags, never executes quota probes, and never triggers provider autosync. On read-only mounts, derived caches degrade to in-memory operation with the degradation named.
- **Retention follows irreplaceability ([`OQ-ARCH1`](#settled-decisions)):** Irreplaceable authoritative logs (`quota_telemetry.jsonl`, `quota_edges.jsonl`, `tag_annotations.jsonl`) are kept unbounded; `quota_probe_debug.jsonl` is the one log eligible for a retention window and rotation. Any future rotation of an authoritative log produces an archived, checksummed segment readable by Collect rather than deleting history. Derived caches carry no retention policy.

### Durable-root resolver

`internal/config.ResolveDurableDir` is the single pure durable-root resolver used across accounting, quota, provider sync, and CLI commands ([D6](#settled-decisions)). It resolves in strict 5-step precedence and returns both the path and the matched step for `doctor` and `config`, with no git subprocesses or cwd probing:

1. Explicit CLI flag (`--durable-dir`)
2. Environment variable (`$TOKENBADGER_DB_DIR`)
3. User config key (`quota.db_dir`)
4. Read-only mount convention (`/ctx/tokenbadger`, when present as a directory)
5. XDG data directory fallback

Session/collector discovery roots likewise resolve through one canonical resolver in `internal/config` (`session_roots_explicit.go`, `discovery.go`), surfacing explicitly configured missing roots in `coverage`.

---

## One-number rule and honesty invariants

### One derivation and grain separation

- **No grain pooling ([D9](#settled-decisions)):** Timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) and session-grain sources (AGY) are never pooled in averages, medians, percentiles, or cost rollups. Mixed-grain inputs either stratify by grain or refuse to pool.
- **Canonical blended dollar ([D3](#settled-decisions)):** Canonical cost is one blended dollar (actual metered spend + fully-loaded subscription shadow cost), always labeled with its components and drillable. Uncalibrated subscription capacity leaves shadow cost null (`capacity_unknown`) rather than guessing utilization.
- **Session-grain caution ([`OQ-ARCH2`](#settled-decisions)):** Where producer field semantics are unproven (such as AGY token containment), totals remain null with a named reason until proven; estimates are allowed only when a derivation produces them and names the basis in the envelope.

### Honesty invariants H1–H8

Enforced as schema rules across `internal/local`, `internal/derive`, and `internal/serve` ([D11](#settled-decisions)):

- **H1 — Null with reason, never zero:** Unavailable values are `null` with a named reason code, never coerced to `0` or `$0.00`.
- **H2 — Coverage beside every total:** Every aggregate reports source coverage, partial flags, and sample counts (`n`) alongside the number.
- **H3 — Distinct claim fidelities:** `observed`, `estimated`, `reconstructed`, and `unavailable` are distinct claim types; derivations never upgrade fidelity, requested settings never masquerade as observed settings, and boundary labels are separated from upstream provenance.
- **H4 — Computed freshness:** `Collection.Mode` is computed from actual cache hits vs file parses (never hardcoded `"fresh"`), and `as_of` reflects the collection/snapshot instant rather than request time.
- **H5 — Identity before aggregation:** Observations deduplicate at Collect by upstream generation ID (or store/session/record composite); ambiguous rows stay non-additive and excluded from sums.
- **H6 — Labeled selections:** Any representative selection (headline quota window, default grain, dominant model) carries its identity and selection rule in the output.
- **H7 — Absence vs corruption:** Empty observations and unreadable/corrupt stores produce distinct states; loaders return errors and readers surface them.
- **H8 — Determinism & content fence:** Derivations are pure functions of evidence, card version, and scope; Collect enforces the content-free field allowlist so no prompt or completion text crosses into downstream layers.

---

## Quota/accounting seam and endpoint contracts

### Seam contract

Traffic across the seam is one-way ([D12](#settled-decisions), [D13](#settled-decisions)):

- **Recorder → accounting:** `quota_telemetry.jsonl`, `quota_edges.jsonl`, `quota_gaps.jsonl`, `quota_state.json`, and `quota_config.json` are read by Collect and Derive. The recorder records per-window transitions with record-time confirmation hysteresis and never parses session transcripts or computes dollar prices.
- **Accounting → recorder:** none at runtime. Edge token attribution (`internal/derive/attribution.go`) and unified calibration (`internal/derive/calibration.go`) live in Derive; `quota backfill` writes derived `edge_attribution.json` for agent convenience.
- **Four prohibitions:** no provenance-free attribution across gaps; no probe execution from web, Derive, or Collect (read-only `/api/v1/quota/current` reads latest telemetry/state with its age); no collection or provider autosync from the web process; no tokens or dollars inside the recorder.

### Retained HTTP endpoints and orphan contract

Compatibility is owed to the owner's workflows and agents reading current envelopes, with no versioned external legacy tier ([D14](#settled-decisions), [`OQ-ARCH3`](#settled-decisions)). `cmd/tokenbadger/web_orphans_test.go` enforces that every registered route on `tokenbadger web` has a UI caller in `web/static/*.js`, a CLI parity `serve.AgentLink`, or a named agent contract below:

- **Story-surface endpoints (envelope-wrapped, CLI-mirrored):** `brief`, `projects`, `models`, `cache`, `coordination`, `sessions`, `tags`.
- **Quota diagnostic & utility endpoints (read-only, envelope-wrapped agent contracts):** `quota/edges`, `quota/analysis`, `quota/correlate`, `quota/cache-lifetimes`, `quota/sources`, `system/doctor`, `quota/current`, `/api/v1/costs/price` (pure projection of `pricing.Price`), and `/healthz` (process liveness check).
- **Deleted duplicates:** legacy `/api/v1/explore/*`, `/api/v1/performance/*`, and legacy `/api/v1/sessions/{summary,query,repo,time-*}` routes have been removed.

### Command surface and S11–S14 homes

Every subcommand in `cmd/tokenbadger/main.go` maps cleanly onto one layer with one spelling per job (duplicate `session-cache` and top-level `service` subcommands and `--era` flag have been removed):

| Commands | Role |
| :--- | :--- |
| `collect`, `sources`, `requests`, `routes` | Collect entry points: evidence emission, source enumeration, request-row and route-health projections |
| `spend`, `ledger`, `activity` | Persistent SQLite ledger (`internal/ledger`) and live read-only activity observation (`internal/activitycli`) |
| `compare`, `performance`, `report`, `breakdown`, `insights` | Serve projections of Derive derivations |
| `brief`, `projects`, `models`, `cache`, `coordination`, `session` | CLI parity commands for the five surfaces plus the shared session drill |
| `openrouter fetch\|sync\|timing`, `agy ingest` | Explicit source-fetch / capture-ingest writers |
| `tags`, `verdict`, `pricing` | Annotate writer, human verdict log, and unified pricing/MPI tools |
| `quota …` (`watch`, `status`, `edges`, `correlate`, `backfill`, `plans`, `service`, `resets`) | Quota recorder program, service management, and read-only inspection (`backfill` writes Derive attribution) |
| `doctor`, `config`, `web` | Evidence/state diagnostics, configuration inspection, and read-only Serve HTTP process |

Stories S11–S14 live inside the existing five surfaces and CLI without creating new surfaces ([D16](#settled-decisions)):
- **S11 (Queue stalls vs decode throttling):** Derive per-grain TTFT and speed-by-context → Models health panel, Brief stall alerts, Session detail; CLI `performance` and `compare`.
- **S12 (Counterfactuals & schedule traps):** Derive cross-workload reprice at settled parity cache hit rates and peak-schedule exposure → Models counterfactual toggle & peak-trap badges; CLI `compare`.
- **S13 (Compaction prefix breaks):** Derive prefix-break classification over session request series → Cache events, Session detail marker, Brief spike events; CLI `session` and `requests`.
- **S14 (Quota continuity):** Derive continuity sentinel over telemetry/edges (phantom resets, unresets, headline flips) → Brief alert only; CLI `doctor` and `quota` inspection.

---

## Settled decisions

| ID | Date | Decision | Attribution |
| :--- | :--- | :--- | :--- |
| D1 | 2026-11-01 | Two programs — post-hoc accounting and quota recorder — sharing one durable directory and narrow contract types with no cross-imports of internals. | Designer decision (owner may overturn) |
| D2 | 2026-11-01 | Ship both programs in one binary with disjoint subcommand trees while enforcing write authority and import boundaries immediately. | Designer decision (owner may overturn) |
| D3 | 2026-10-21 | Canonical cost is one blended dollar (actual metered + fully-loaded subscription shadow), always labeled and drillable; supersedes blanket no-summing in narrowed form. | Owner ruling (2026-10-21, Principle 2 of [`web-experienced-user.md`](web-experienced-user.md)) |
| D4 | 2026-11-01 | One derivation layer: `internal/derive` computes every reported number; `internal/aggregate` and `internal/report` retired into `internal/derive` and `internal/local`. | Designer decision (owner may overturn) |
| D5 | 2026-11-01 | One mandatory `serve.Envelope` for every HTTP and CLI-JSON derivation result. | Designer decision (owner may overturn) |
| D6 | 2026-11-01 | One pure 5-step durable-root resolver in `internal/config`; git probing, cwd candidates, and alias spellings deleted. | Designer decision (owner may overturn) |
| D7 | 2026-12-07 | Persistent SQLite usage ledger (`internal/ledger/`, `ledger.sqlite`) is live authoritative retained state alongside ephemeral multi-store `collect`/derive; legacy `internal/usage` (`usage.sqlite`) retired. | Designer decision (owner may overturn) |
| D8 | 2026-11-01 | Quota recorder holds an exclusive lock on the durable root; web tier writes only derived caches and runs no sync or probes. | Designer decision (owner may overturn) |
| D9 | 2026-11-01 | Grains are never pooled for timing or dollars; mixed-grain regression tests guard all derivation sites. | Designer decision (owner may overturn) |
| D10 | 2026-11-01 | One rate source: pinned `internal/pricing` card table; Python repricer and JSON dumps are not runtime pricing inputs. | Designer decision (owner may overturn) |
| D11 | 2026-11-01 | Honesty invariants H1–H8 enforced as schema rules on evidence types and envelopes. | Designer decision (owner may overturn) |
| D12 | 2026-11-01 | Edge token attribution and calibration live in `internal/derive`; recorder records transitions only and its session parser/cache are deleted. | Designer decision (owner may overturn) |
| D13 | 2026-11-01 | Confirmation hysteresis completes classification at record time; unclassified decreases are never recorded as resets, and per-window steps are the canonical percent series. | Designer decision (owner may overturn) |
| D14 | 2026-11-01 | Legacy duplicate endpoints deleted; quota diagnostic endpoints retained read-only under `serve.Envelope` per PF. | Designer decision (owner may overturn) |
| D15 | 2026-11-01 | Benchmarks and indices stay outside the program boundary and consume `collect` evidence externally. | Designer decision aligned with [`charter.md`](../charter.md) (owner may overturn) |
| D16 | 2026-11-01 | S11–S14 live inside the existing five surfaces and CLI; no new surface is created. | Designer decision (owner may overturn) |
| D17 | 2026-11-01 | Deletion is the default disposition for duplicate or unconsumed code/state; irreplaceable evidence is archived while superseded mechanisms are deleted. | Designer decision (owner may overturn) |
| OQ-ARCH1 | 2026-12-07 | Retention follows irreplaceability: keep `quota_telemetry.jsonl`, `quota_edges.jsonl`, and `tag_annotations.jsonl` unbounded; `quota_probe_debug.jsonl` is the one log eligible for rotation; any rotated authoritative segment is archived checksummed and stays readable by Collect; build rotation only when `doctor` measures growth demanding it. | Designer decision (owner may overturn) |
| OQ-ARCH2 | 2026-12-07 | When producer field semantics are unproven, emit null with a named reason rather than a guess; estimates are permitted only where a derivation produces them and names the basis in the envelope. | Designer decision aligned with H1–H3 and [`charter.md`](../charter.md) (owner may overturn) |
| OQ-ARCH3 | 2026-12-07 | Compatibility is owed only to the owner's workflows and agents reading current envelopes, with no versioned external legacy tier; schema changes version in-band and evidence files are recollected. | Designer decision (owner may overturn) |
| OQ-ARCH4 | 2026-12-07 | Benchmarks and model evaluations stay outside the program boundary and consume `collect` evidence exports externally. | Designer decision aligned with [`charter.md`](../charter.md) (owner may overturn) |
| OQ-ARCH5 | 2026-12-07 | Tokenbadger is pull-only: no webhooks, notifications, or dispatched remediation; S11 and S14 alerts are Brief events and `doctor` findings. | Designer decision aligned with founding scope and S1 (owner may overturn) |
