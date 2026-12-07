---
title: "AGY Token Accounting: Containment, Totals, and Model Attribution"
date: 2026-12-07
status: accepted
stage: DECIDED
next: "Remove the antigravity-cli/settings.json fallback in internal/local/local.go, wire optional statusline conversation_id→model attribution join into local.Scan once live payloads confirm field paths, remove stale No-Total comments, then graduate to docs/reference/"
tags: [design, antigravity, agy, tokens, accounting, collector]
summary: "Settles Antigravity token containment semantics via multi-turn empirical proof, records shipped total computation and warning retirement, settles model attribution integrity and unmetered session rollups, and specifies the remaining statusline attribution join."
vantage:
  status-chip: true
---

# AGY Token Accounting: Containment, Totals, and Model Attribution

**Status:** 2026-12-07 (verified against `43cc26d`). Partially built: trusted total computation (`Total = Input + CacheRead + Output`, [`internal/local/local.go:604`](../../internal/local/local.go)), retirement of `cache_read_containment_unverified` ([`internal/local/antigravity_test.go:63`](../../internal/local/antigravity_test.go)), nil-never-zero unmetered session reporting and `Unavailable` coverage accounting ([`internal/aggregate/aggregate.go:205`](../../internal/aggregate/aggregate.go)), in-transcript `Model Selection` segment splitting ([`internal/local/antigravity.go:118`](../../internal/local/antigravity.go)), and standalone `"agy-statusline"` ingestion ([`internal/agy/statusline.go`](../../internal/agy/statusline.go)) are live. Unbuilt work remains: removing the `antigravity-cli/settings.json` silent fallback (`antigravitySettingsModel` at [`internal/local/local.go:517`](../../internal/local/local.go)), wiring the optional statusline `conversation_id → model` attribution join into `local.Scan` once live payloads confirm field paths, and cleaning up stale "No Total" comments in `internal/local/local.go` and `internal/local/antigravity.go`. Both open questions ([`OQ-AGY1`](#6-decision-ledger), [`OQ-AGY2`](#6-decision-ledger)) are settled as designer decisions (overturnable by the owner) in the [Decision Ledger](#6-decision-ledger).

> **In short.** Antigravity (`agy`) brain transcripts report `input_tokens`, `cache_read_tokens`, and `output_tokens` as strictly disjoint counts (`input_tokens` is net uncached input), which justifies additive session totals (`Input + CacheRead + Output`). Model attribution must rely only on immutable per-session evidence — in-transcript `Model Selection` directives and `conversation_id`-matched statusline captures — never mutable `settings.json` state, while unmetered sessions remain `nil` (never zero) and report an explicit coverage ratio.

**Why it matters.** Historically, Tokenbadger marked Antigravity session totals as `unavailable` because Google API surfaces varied between gross prompt reporting (including cache reads) and net uncached reporting. Empirical proof unlocks additive totals across the collector, CLI reports, and dashboards; enforcing positive-evidence-only model attribution eliminates observed mislabeling such as `gemini-4-argon-low` sessions being attributed to `Gemini 4 Hydrogen (Medium)` via drifted `settings.json` defaults ([Antigravity Quota Pool Model](../reference/antigravity-quota-model.md#5-open--caveats)).

**The shape.** Brain transcripts (`transcript.jsonl` / `transcript_full.jsonl`) feed `parseBrainTranscript` for per-model segment token sums (`Total = Input + CacheRead + Output`), while an optional, read-only statusline index keyed by `conversation_id` supplies verified `model.id` attribution during `local.Scan` without pooling `"agy-statusline"` metrics into session-grain transcript observations.

**Cost.** Removing the `settings.json` fallback means historical AGY sessions that contain neither an in-transcript `Model Selection` directive nor a matching statusline capture report `model: "unknown"` instead of a guessed model label. Zero wire overhead and zero API changes.

**Start at [§2](#2-empirical-proof-of-token-disjointness)** — the multi-turn containment proof. Total derivation, unmetered semantics, and attribution boundaries follow from it.

**Needs your ruling:** None.

**Reads with:** [Antigravity Quota Pool Model](../reference/antigravity-quota-model.md) (quota pool fits and the observed `settings.json` misattribution caveat), [Tokenbadger Architecture](tokenbadger-architecture.md) (grain separation and never-guess total invariants), [Usage Ledger](../reference/usage-ledger.md) (event contract and AGY adapter context), and [`internal/agy/statusline.go`](../../internal/agy/statusline.go) (standalone `"agy-statusline"` ingestor and unconfirmed payload schema).

---

## 1. Principles and Invariants

- **P1. Zero token fabrication.** Tokenbadger never guesses a formula or invents totals without empirical or architectural ground truth. Total tokens are derived only because containment is proven disjoint; missing or unmetered token fields stay `nil` (`unknown`), never `0`.
- **P2. Component preservation.** `input_tokens`, `cache_read_tokens`, and `output_tokens` remain first-class independent ground-truth fields in all raw and aggregate representations.
- **P3. Whitelist extraction only.** Transcript parsers inspect only step metadata, numeric token fields, and the `Model Selection` directive on `USER_INPUT` lines (for per-model segment boundaries). Prompt `content`, `thinking`, and tool parameters are never persisted or emitted.
- **P4. Attribution integrity.** Model identity is attributed only from positive per-session evidence: a `conversation_id`-matched statusline capture or an explicit in-transcript `Model Selection` directive. In the absence of positive proof, model identity remains `unknown` rather than being inferred from mutable `settings.json` configuration.

---

## 2. Empirical Proof of Token Disjointness

In Google Gemini and Vertex AI documentation, `promptTokenCount` has historically included `cachedContentTokenCount` (gross prompt tokens). To determine whether AGY's runtime adopts gross or net uncached semantics, step progressions from active multi-turn sessions were analyzed:

### Proof 1: Gamedev Argon Subagent Run (`8624c8d0-72dc-46e4-9b01-b421b7b7074c`)

| Turn | `cache_read_tokens` | `input_tokens` | `output_tokens` | Cumulative Expected Prefix |
| :--- | :--- | :--- | :--- | :--- |
| **Step 1** | **0** | **16,939** | 299 | ~16.9k (initial system + user prompt) |
| **Step 3** | **16,953** | **5,088** | 1,733 | $16,939 + 299 \approx 17.2\text{k}$ prefix |
| **Step 5** | **22,044** | **2,984** | 99 | $16,953 + 5,088 = 22,041 \approx 22.0\text{k}$ |
| **Step 7** | **25,029** | **2,432** | 75 | $22,044 + 2,984 = 25,028 \approx 25.0\text{k}$ |

### Proof 2: Active Antigravity Conversation (`349fbd10-49a3-4d5d-af3b-4a30bdb0199e`)

| Turn | `cache_read_tokens` | `input_tokens` | `output_tokens` | Observation |
| :--- | :--- | :--- | :--- | :--- |
| **Step 1** | **0** | **17,446** | 429 | Cold start: zero cache read |
| **Step 3** | **17,454** | **3,592** | 183 | Step 1 prompt cached; input is turn delta |
| **Step 165** | **163,074** | **2,092** | 986 | Input is small turn delta (2k), NOT 165k |

### Invariant Deduction

1. **Non-Containment:** If `input_tokens` contained cached tokens, `input_tokens` at Step 165 would exceed 165,000. Because it is 2,092 while `cache_read_tokens` is 163,074, `input_tokens` represents solely the **incremental delta** sent over the wire.
2. **Prefix Conservation:** For every turn $N$:
   $$\text{cache\_read}_{N+1} \approx \text{cache\_read}_{N} + \text{input}_{N}$$
3. **Formulas:**
   $$\text{Total Prompt Tokens} = \text{input\_tokens} + \text{cache\_read\_tokens}$$
   $$\text{Total Processed Tokens} = \text{input\_tokens} + \text{cache\_read\_tokens} + \text{output\_tokens}$$

---

## 3. Architecture & Data Model

```mermaid
flowchart TD
    subgraph AGY Storage
        Brain["brain/<id>/.system_generated/logs/transcript.jsonl"]
        StatuslineLog["Optional statusline capture JSONL"]
    end

    subgraph Tokenbadger Collector
        Parser["local.parseBrainTranscript()"]
        Index["Statusline conversation_id → model index"]
        Joiner["AGY Segment & Attribution Linker"]
        Emitter["Observation & AntigravitySegment Emitter"]
    end

    Brain -->|input, cache_read, output, Model Selection| Parser
    StatuslineLog -->|conversation_id, model.id, observed_at| Index
    Parser -->|Per-segment sums + Total = In + Cache + Out| Joiner
    Index -->|Verified initial/segment model| Joiner
    Joiner -->|Session-grain observations + segments| Emitter
```

### 3.1 Token Derivation & Warning Retirement (Shipped)

At `43cc26d`, the collector already implements the core containment decisions:

1. **Trusted `Total` on Metered Segments:** In [`internal/local/local.go:604`](../../internal/local/local.go), each emitted `Observation` computes `x.Tokens.Total = total(x.Tokens.Input, x.Tokens.CacheRead, x.Tokens.Output)`, yielding a non-nil total when all three component sums are present across every metered step in the segment.
2. **Containment Warning Retired:** `cache_read_containment_unverified` is no longer emitted on metered AGY stores (verified by [`TestGeminiBrainMeteredSessionSums`](../../internal/local/antigravity_test.go)).
3. **Stale Comment Cleanup (Remaining):** Remove the contradictory legacy comments claiming "No Total: whether input_tokens includes cache_read_tokens is unverified" in `internal/local/local.go:595-597` and `internal/local/antigravity.go:62-64`.

### 3.2 Unmetered and Partially Metered Sessions (Shipped)

Settled as a designer decision (owner may overturn) in [`OQ-AGY2`](#6-decision-ledger):

- **Unmetered sessions (`Metered == 0`):** Emit `Input`, `CacheRead`, `Output`, and `Total` as `nil` (`unknown`), never `0`. They remain present in session counts and increment `Unavailable` on `report.Field` / `aggregate.TokenTotals` ([`internal/aggregate/aggregate.go:205-225`](../../internal/aggregate/aggregate.go)) so rollups expose an explicit metered coverage ratio (e.g., `Units` metered out of `Units + Unavailable` total) without fabricating zero-token executions.
- **Partially metered segments:** A component sum (`Input`, `CacheRead`, or `Output`) is emitted only when every metered line in that segment carried that field; otherwise that component stays `nil` and `Total` stays `nil`.

---

## 4. Model and Provider Attribution

Settled as a designer decision (owner may overturn) in [`OQ-AGY1`](#6-decision-ledger): model identity is attributed strictly from positive per-session evidence, never from mutable workspace or home `settings.json` files.

### 4.1 Positive-Evidence Precedence

1. **In-Transcript `Model Selection` Directives (Shipped):** `USER_INPUT` lines matching `"Model Selection ... to <label>."` split a session into contiguous `brainModelSegment`s (`AntigravitySegment`) with trailing ` (High|Medium|Low)` split into `ReasoningLevel` ([`internal/local/antigravity.go:118-127`](../../internal/local/antigravity.go)). These directives are immutable per-session transcript records and remain authoritative for the steps that follow them.
2. **Statusline Stream Correlation (Remaining):** When an optional statusline capture JSONL path is provided to `local.Scan`, Tokenbadger builds an in-memory index keyed by `conversation_id` using the field mapping isolated in [`internal/agy/statusline.go`](../../internal/agy/statusline.go) (currently marked unconfirmed until a live capture payload verifies the exact field paths):
   - **Initial model:** If a conversation has statusline events with non-empty `model.id`, the earliest event (ordered by `observed_at` ascending, stable on file order) supplies the session's initial model before any in-transcript `Model Selection` directive.
   - **Missing timestamps:** If statusline events for a `conversation_id` lack `observed_at`, use `model.id` only when all non-empty `model.id` values for that `conversation_id` agree; if they disagree without timestamps, emit `unknown` rather than guessing.
   - **Grain isolation:** Only `model.id` (with reasoning level split consistently) crosses from the statusline index into `Observation.Model` / `AntigravitySegment.Model`. `"agy-statusline"` token deltas and quota readings are **never** pooled into session-grain transcript observations.
3. **No Silent Fallback to `settings.json` (Remaining):** Remove `antigravitySettingsModel` ([`internal/local/local.go:517`](../../internal/local/local.go)). When neither a matching statusline record nor an in-transcript `Model Selection` directive names the model for a segment, `Model` remains `"unknown"`.

---

## 5. Operational Contract & Edge Cases

- **Degenerate inputs:**
  - Empty or absent statusline capture path: no error and no warning; the statusline index is empty and attribution uses in-transcript `Model Selection` or `"unknown"`.
  - Malformed, oversized, or unterminated JSONL lines in statusline captures: skipped and counted without aborting `local.Scan` (matching `internal/agy/statusline.go` and `parseBrainTranscript`).
  - Corrupt canonical `transcript.jsonl`: falls back to `transcript_full.jsonl` when present and yielding parseable/metered lines (already shipped at `internal/local/local.go:542-546`).
  - Undated sessions (`sess.Last.IsZero()`): rejected with `missing_identity_or_usage` (already shipped at `internal/local/local.go:561-565`).
- **Failure paths:** An unreadable statusline file (permission or I/O error) emits a `source_failure` warning and degrades to an empty statusline index so transcript scanning completes normally.
- **Concurrency and ordering:** `local.Scan` is single-threaded and read-only. The statusline index is built once per `Scan` call before iterating brain directories and treated as immutable thereafter.
- **Defaults and trigger:** Statusline join path defaults to empty string (disabled unless explicitly configured on `local.Options`). Runs on demand during `local.Scan`; no background polling or daemon.
- **Existing state:** Brain transcripts and statusline captures on disk are never modified. Historical sessions lacking both statusline captures and in-transcript `Model Selection` lines transition from `settings.json`-inferred labels to `"unknown"` on subsequent scans.
- **One writer:** AGY owns `transcript.jsonl` / `transcript_full.jsonl`; the external statusline capture recorder owns `statusline.jsonl`. Tokenbadger is strictly read-only on both.
- **Forbidden behavior:**
  - Never read `antigravity-cli/settings.json` to infer a session's model.
  - Never persist prompt `content`, `thinking`, or tool parameters.
  - Never coalesce `nil` (unmetered/unknown) token fields to `0`.
  - Never pool `"agy-statusline"` token or quota metrics with session-grain brain transcript observations.
- **What done looks like:**
  - Scanning a fixture with `antigravity-cli/settings.json` set to a model, no statusline capture, and a brain transcript with no `Model Selection` line emits `Model: "unknown"` on both `Observation` and `AntigravitySegment`.
  - Scanning a fixture with a statusline capture matching `conversation_id` attributes that observed `model.id` to the initial segment while preserving subsequent in-transcript `Model Selection` splits.
  - Scanning metered transcripts computes `Total = Input + CacheRead + Output` with zero `cache_read_containment_unverified` warnings, and scanning unmetered transcripts keeps all token fields `nil` and increments `Unavailable` in aggregate rollups.

---

## 6. Decision Ledger

| ID | Decision | Ruling | Context |
| :--- | :--- | :--- | :--- |
| **DL-AGY1** | Token Containment Semantics | `Total = Input + CacheRead + Output` | Two-turn step arithmetic across multi-turn sessions proves `input_tokens` is net uncached and disjoint from `cache_read_tokens`. Shipped at `internal/local/local.go:604`. |
| **DL-AGY2** | Retiring Containment Warning | Retire `cache_read_containment_unverified` | The warning was an unverified-containment stopgap; empirical proof settles the boundary. Shipped and verified by `internal/local/antigravity_test.go:63`. |
| **OQ-AGY1** | Model Attribution Fallback *(Designer decision — owner may overturn)* | Retain `unknown` when neither statusline (`conversation_id`) nor in-transcript `Model Selection` names a model; remove `settings.json` fallback | Standing invariants (P4 Attribution integrity, no silent fallbacks) prune `settings.json` fallback, which is mutable state already proven to mislabel sessions (e.g., `gemini-4-argon-low` attributed as `Gemini 4 Hydrogen (Medium)` in [Antigravity Quota Pool Model §5](../reference/antigravity-quota-model.md#5-open--caveats)). |
| **OQ-AGY2** | Unmetered Session Rollup Representation *(Designer decision — owner may overturn)* | Keep unmetered session token fields `nil` (non-contributing to token sums); count them in session totals and `Unavailable` for an explicit metered coverage ratio | Standing invariant P1 (zero token fabrication) prunes coalescing `nil` to `0`. Already matches `report.Field` / `aggregate.TokenTotals` (`internal/aggregate/aggregate.go:205-225`). |
