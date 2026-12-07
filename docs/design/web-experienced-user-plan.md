---
title: "Web UI for the experienced user — Remaining S11–S14 implementation plan"
date: 2026-12-07
status: accepted
stage: DECIDED
planning-actions: none
depends-on: [web-experienced-user.md]
tags: [plan, tokenbadger, web, derive, ux, quota]
summary: "Execution plan for the remaining unbuilt scope of docs/design/web-experienced-user.md (2026-10-24 additions): stories S11–S14, their four Decision Ledger rulings, the six new §7.2 derivations, corresponding Brief/Models/Cache/Session UI widgets, and `tokenbadger doctor quota-continuity`."
vantage:
  status-chip: true
---

# Plan: Web UI for the experienced user — S11–S14

**Status:** 2026-12-07 (planned against `12d08bc`).
**Design:** [`web-experienced-user.md`](web-experienced-user.md) (slices R0–R6 covering S1–S10, Principles 1–7, owner rulings PA–PF, `docs/design/ui/r0-foundations.md`–`r6-cleanup.md`, `internal/derive/` catalog entries 1–11, `cmd/tokenbadger/` CLI/web handlers, and the five-surface static UI are already shipped).
Precedence: the design wins on behavior, the tree wins on fact, this file is the build sequence for the remaining 2026-10-24 additions (S11–S14).

> **In short.** R0–R6 already deliver Brief, Projects, Models, Coordination, Cache, and Session detail for S1–S10. What remains unbuilt in `docs/design/web-experienced-user.md` is the 2026-10-24 extension: four stories (S11–S14), four Decision Ledger rulings, six §7.2 derivations (queue stall / TTFT outlier, decode bandwidth degradation, counterfactual reprice, peak schedule exposure, compaction prefix break, quota oscillation sentinel), their widgets across Brief/Models/Cache/Session detail, and `tokenbadger doctor quota-continuity`.

## Map

| Path | Change |
| :--- | :--- |
| `internal/derive/constants.go`, `internal/derive/brief_events.go` | Add threshold constants and `BriefEvent` types for `queue_stall`, `compaction_prefix_break`, `peak_schedule_exposure`, and `quota_oscillation`; extend `briefEvents` and `brief_test.go`. |
| `internal/derive/models.go`, `internal/derive/models_test.go` | Add per-grain TTFT queue-stall vs decode-bandwidth degradation breakdown, counterfactual parity-cache repricing, and peak-schedule exposure flags to `ModelsPayload`. |
| `internal/derive/cache_surface.go`, `internal/derive/cache_surface_test.go` | Surface `failover_trap` and `compaction_prefix_break` events in `CacheFlapping` / `CachePayload` (classified as architectural prefix breaks, not provider cache invalidation). |
| `internal/derive/session.go`, `internal/derive/session_test.go` | Add per-request TTFT queue-wait vs decode-rate decomposition (S11) and compaction cold-prefill warning (`cached_tokens == 0` on context-swollen turns, S13) to `SessionPayload`. |
| `internal/pricing/` | Add schedule-aware peak-window surcharge rules (e.g. 35h/wk 2× UTC weekday windows) and parity-cache counterfactual reprice helper consumed by `internal/derive` and `compare`. |
| `internal/quota/continuity.go`, `internal/quota/tracker.go` | Enforce confirmation hysteresis before committing permanent reset edges when upstream reports transient 0% or unresets; record rollback/oscillation sentinel events. |
| `cmd/tokenbadger/doctor.go`, `cmd/tokenbadger/doctor_continuity_test.go` | Expose `tokenbadger doctor quota-continuity` subcommand/target and wire Brief/JSON quota oscillation sentinel reading. |
| `cmd/tokenbadger/brief_web.go`, `models_web.go`, `cache_web.go`, `session_web.go`, `compare.go` | Preserve CLI/JSON envelope parity (Principle 6) for all new §7.2 fields and counterfactual `compare` output. |
| `cmd/tokenbadger/web/static/brief.js`, `models.js`, `cache.js`, `session.js`, `style.css` | Render S11–S13 widgets and S14 Brief alert in the five-surface UI (embedded via `cmd/tokenbadger/web/embed.go`) without adding new top-level tabs or an operator drawer. |
| `docs/design/web-experienced-user.md` | Stamp `stage: BUILT` once S11–S14 land and verify. |

## Reuse and boundaries

- **Reuse `internal/aggregate` for TTFT and context-depth analytics.** `internal/aggregate/speed_ttft.go` (`BuildTTFTDecomposition`) and `internal/aggregate/speed_context.go` (`BuildContextEffect`) already compute per-grain first-content vs generation-time decomposition and binned prompt-depth throughput. `internal/derive` must consume or mirror their per-grain logic rather than inventing a second speed/TTFT definition, and must never pool timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`).
- **Reuse `internal/derive/constants.go` as the single home for thresholds (PD).** Any new provisional thresholds (e.g. `QueueStallTTFT`, `CompactionColdPrefillFloor`, `QuotaHysteresisWindow`) live in `internal/derive/constants.go` with `PA` provisional comments, never duplicated in handlers or JS.
- **Reuse `internal/pricing/` and reference `scripts/peak-hours.py` + `scripts/reprice.py`.** The UTC weekday peak-schedule rule (`01:00–04:00` and `06:00–10:00` UTC Mon–Fri) and unpriced-field null semantics (`unknown ≠ 0`) are already documented in `scripts/peak-hours.py` and `scripts/reprice.py`; implement the Go equivalents cleanly in `internal/pricing/` without shelling out to Python at runtime.
- **Reuse `internal/quota/continuity.go` and `cmd/tokenbadger/doctor.go` (`checkEdgesContinuity`).** Build `tokenbadger doctor quota-continuity` on the existing edge-continuity audit rather than creating a parallel JSONL parser.
- **Respect PC, PD, PE, and PF rulings.** No prompts, responses, or transcript text in UI or API payloads (PC); derived numbers keep hover summary + click exploration (PE); measurement debugging (`doctor quota-continuity`) stays CLI/doctor-only with no web tab or operator drawer (PF).

## Traps

- **Never pool timing grains.** When `ModelsPayload` or `SessionPayload` adds queue-stall vs decode-rate decomposition, rows without timing on the active grain must stay `null` / `timing n/a (grain)` rather than falling back to another grain.
- **Never classify compaction prefix breaks as provider flapping.** S13 requires `cached_tokens == 0` on context-swollen compaction boundaries to be labeled as architectural prefix breaks (e.g. prompt template reformatting), distinct from multi-provider flapping.
- **Never coerce unknown candidate rates to zero in counterfactuals.** Missing cache-read or active-token rates on a candidate rate card must render `unknown` (`rate_unknown`) and exclude/flag the affected slice rather than pricing it as free.
- **Static web assets are embedded.** `cmd/tokenbadger/web/embed.go` embeds `cmd/tokenbadger/web/static/*`; JS changes must keep passing the `*.test.mjs` suite under `cmd/tokenbadger/web/static/` and Go static/web tests.

## Tasks

### Task s1: S11 derivations — queue stalls and decode bandwidth degradation

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `internal/derive/constants.go`, `internal/derive/brief_events.go`, `internal/derive/models.go`, `internal/derive/cache_surface.go`, `internal/derive/session.go`
- **Criteria:**
  - **c1:** `internal/derive` implements §7.2 `Queue stall / TTFT outlier` (separating TTFT queue wait > threshold from decode time, per named grain) and `Decode bandwidth degradation` (output tok/s collapse vs prompt context depth, consuming `internal/aggregate` per-grain analytics without pooling).
  - **c2:** `BriefEvents` emits `queue_stall` events; `ModelsPayload` exposes per-endpoint health/degradation breakdown; `CachePayload` exposes `failover_trap` events; `SessionPayload` exposes per-request TTFT queue-wait vs decode-rate decomposition.
  - **c3:** `go test -timeout 60s ./internal/derive ./internal/aggregate` passes.

Scope:
- Add provisional `QueueStallTTFT` threshold constant in `internal/derive/constants.go`.
- Add `queue_stall` event generation and ranking in `internal/derive/brief_events.go` and `failover_trap` classification in `internal/derive/cache_surface.go`.
- Extend `ModelsPayload` (`internal/derive/models.go`) with endpoint health/uptime and queue-stall vs decode-collapse cells, and `SessionPayload` (`internal/derive/session.go`) with per-request TTFT vs decode vitals.
- Add unit tests in `brief_test.go`, `models_test.go`, `cache_surface_test.go`, and `session_test.go`.

### Task s2: S12 derivations — counterfactual reprice and peak schedule exposure

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `internal/pricing/`, `internal/derive/models.go`, `internal/derive/brief_events.go`, `cmd/tokenbadger/compare.go`
- **Criteria:**
  - **c1:** `internal/pricing` and `internal/derive` implement §7.2 `Counterfactual reprice` (evaluating workload A on candidate rate card B at settled parity cache hit rate, isolating active-token savings from cache effects, keeping missing rates `null`/`rate_unknown`).
  - **c2:** `internal/pricing` and `internal/derive` implement §7.2 `Peak schedule exposure` (detecting generation/observation timestamps falling in windowed provider surcharges such as UTC weekday peak hours vs flat 24/7 promo tiers).
  - **c3:** `ModelsPayload`, `BriefEvents` warnings, and `compare` CLI expose identical counterfactual and schedule-exposure numbers; `go test -timeout 60s ./internal/pricing ./internal/derive ./cmd/tokenbadger -run "Test.*(Model|Price|Compare|Brief)"` passes.

Scope:
- Add schedule-window rule evaluation (UTC weekday intervals) and parity-cache counterfactual reprice helper in `internal/pricing/`.
- Wire candidate-card counterfactual results and peak-schedule exposure badges/counts into `ModelsPayload` (`internal/derive/models.go`) and `peak_schedule_exposure` warnings into `BriefEvents`.
- Ensure `cmd/tokenbadger/compare.go` and `models_web.go` / `models.go` share the exact derivation envelope.

### Task s3: S13 derivation — compaction prefix break detection

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `internal/derive/constants.go`, `internal/derive/brief_events.go`, `internal/derive/cache_surface.go`, `internal/derive/session.go`
- **Criteria:**
  - **c1:** `internal/derive` implements §7.2 `Compaction prefix break` (detecting context-swollen turns where `cached_tokens == 0` at a compaction/template boundary, quantifying cold-prefill token volume and latency cost, and classifying them as architectural prefix breaks rather than provider cache invalidation).
  - **c2:** `BriefEvents` emits `compaction_prefix_break` for spikes above the PD cold-prefill floor; `CachePayload` lists compaction prefix-break events separately from provider flapping; `SessionPayload` flags affected turns in the request timeline.
  - **c3:** `go test -timeout 60s ./internal/derive` passes with regression tests covering S13 classification vs provider flapping.

Scope:
- Add provisional `CompactionColdPrefillFloor` in `internal/derive/constants.go`.
- Detect compaction cold-prefill transitions across ordered session request series in `internal/derive/session.go` and `internal/derive/cache_surface.go`, surfacing summary events to `internal/derive/brief_events.go`.

### Task s4: S14 quota continuity hysteresis and `tokenbadger doctor quota-continuity`

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `internal/quota/continuity.go`, `internal/quota/tracker.go`, `cmd/tokenbadger/doctor.go`, `cmd/tokenbadger/doctor_continuity_test.go`, `internal/derive/brief_events.go`
- **Criteria:**
  - **c1:** `internal/quota` enforces confirmation hysteresis before committing permanent reset edges, resilient to upstream transient 0% reports and unresets (S14 Decision Ledger ruling), and records rollback/oscillation sentinel events.
  - **c2:** `tokenbadger doctor quota-continuity` runs the continuity & unreset sentinel check (`cmd/tokenbadger/doctor.go`) with deterministic exit codes and JSON output.
  - **c3:** `BriefEvents` surfaces `quota_oscillation` alerts when unreset/oscillation sentinel events occur in the window; `go test -timeout 60s ./internal/quota ./cmd/tokenbadger -run "Test.*(Continuity|Unreset|Oscillation|Doctor)"` passes.

Scope:
- Extend `internal/quota/tracker.go` and `internal/quota/continuity.go` with confirmation hysteresis state so transient 0% / early-deadline flips followed by rollback do not commit permanent reset edges.
- Add the `quota-continuity` subcommand/check wiring in `cmd/tokenbadger/doctor.go` and expose oscillation sentinel summaries to `internal/derive/brief_events.go`.

### Task s5: Web UI widgets and CLI/JSON parity for S11–S14

- **After:** s1, s2, s3, s4
- **Seat:** build
- **Waits on questions:** none
- **Edits:** `cmd/tokenbadger/brief_web.go`, `cmd/tokenbadger/models_web.go`, `cmd/tokenbadger/cache_web.go`, `cmd/tokenbadger/session_web.go`, `cmd/tokenbadger/web/static/brief.js`, `cmd/tokenbadger/web/static/models.js`, `cmd/tokenbadger/web/static/cache.js`, `cmd/tokenbadger/web/static/session.js`, `cmd/tokenbadger/web/static/style.css`
- **Criteria:**
  - **c1:** Brief (`brief.js`) renders S11 queue-stall, S12 peak-schedule, S13 compaction cold-prefill, and S14 quota-oscillation events with deep links to owning surfaces.
  - **c2:** Models (`models.js`) renders the S12 counterfactual candidate card picker/toggle, S11 endpoint health & queue-vs-decode breakdown, and S12 peak-schedule trap badges, all with PE hover/click provenance and no pooled grains.
  - **c3:** Cache (`cache.js`) renders S11 failover-trap and S13 compaction prefix-break events distinctly from flapping; Session detail (`session.js`) renders per-request TTFT queue-vs-decode vitals and compaction cold-prefill warnings with zero transcript content (PC).
  - **c4:** Static JS tests (`node --test cmd/tokenbadger/web/static/*.test.mjs`) and Go web/envelope tests (`go test -timeout 60s ./cmd/tokenbadger -run "Test.*(Brief|Models|Cache|Session|Envelope|Web)"`) pass.

Scope:
- Wire new `internal/derive` payload fields through `brief_web.go`, `models_web.go`, `cache_web.go`, `session_web.go` (and matching CLI commands).
- Update `brief.js`, `models.js`, `cache.js`, `session.js`, and their `*.test.mjs` test files without adding any new nav tabs, quota gauges, or operator drawers.

### Task s6: Full verification and stamp `web-experienced-user.md` BUILT

- **After:** s5
- **Seat:** docs
- **Waits on questions:** none
- **Edits:** `docs/design/web-experienced-user.md`, `roadmap.md`
- **Criteria:**
  - **c1:** `docs/design/web-experienced-user.md` is stamped `stage: BUILT` with S11–S14 recorded complete.
  - **c2:** `just check-ci` passes with zero failures.

Scope:
- Update `docs/design/web-experienced-user.md` frontmatter (`stage: BUILT`) and status note.
- Update `roadmap.md` if any web-UI follow-up entry is tracked there, and run `just check-ci`.

## Verification

- `go test -timeout 60s ./internal/derive ./internal/aggregate ./internal/pricing ./internal/quota`
- `go test -timeout 120s ./cmd/tokenbadger -run "Test.*(Brief|Models|Cache|Session|Doctor|Continuity|Envelope|Web)"`
- `node --test cmd/tokenbadger/web/static/*.test.mjs`
- `just check-ci` (at landing / Task `s6`)
