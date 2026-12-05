---
title: "AGY Token Accounting: Containment, Totals, and Model Attribution"
date: 2026-10-26
status: in-review
tags: [design, antigravity, agy, tokens, accounting, collector]
summary: "Settles Antigravity token containment semantics via multi-turn empirical proof, unblocks trusted total computation in the brain transcript collector, defines statusline model attribution correlation, and closes the AGY token visibility gap."
vantage:
  status-chip: true
---

# AGY Token Accounting: Containment, Totals, and Model Attribution

> **In short.** Antigravity (`agy`) brain transcripts report `input_tokens`, `cache_read_tokens`, and `output_tokens`. Multi-turn step analysis proves `input_tokens` is strictly **net uncached input tokens** and completely disjoint from `cache_read_tokens`. This unblocks calculating trusted total prompt and session token totals, lifting Tokenbadger's conservative `cache_read_containment_unverified` block.

**Why it matters.** Historically, Tokenbadger marked Antigravity session totals as `unavailable` because Google API surfaces have varied between gross prompt reporting (including cache reads) and net uncached reporting. Summing without proof risked double-counting cache reads. Consequently, AGY usage could only report individual component fields, leaving Antigravity absent from total volume and comparative efficiency rollups across the fleet.

**The shape.** Update [`internal/local/antigravity.go`](../../internal/local/antigravity.go) to compute `Total = Input + CacheRead + Output`, retire the `cache_read_containment_unverified` warning on metered AGY stores, and define a join between transcript sessions and statusline captures on `conversation_id` to supply model attribution.

**Cost.** Zero wire overhead and zero API changes. The collector continues reading local JSONL files directly. Upgrading the calculation converts metered AGY sessions into fully additive token observations across the collector, CLI reports, and web dashboard.

**Needs your ruling:** [`OQ-AGY1`](#OQ-AGY1), [`OQ-AGY2`](#OQ-AGY2).

**Reads with:** [AGY Brain Transcript QA](../qa/agy-brain-transcript-collector.md), [AGY Capture Evidence](../research/agy-capture-evidence.md), [AGY Statusline Capture Handoff](../handoffs/agy-statusline-capture.md), and [Tokenbadger Overhaul](token-badger-overhaul.md).

---

## 1. Principles and Invariants

- **P1. Zero token fabrication.** Tokenbadger never guesses a formula or invents totals without empirical or architectural ground truth. Total tokens are derived only because containment is proven disjoint.
- **P2. Component preservation.** `input_tokens`, `cache_read_tokens`, and `output_tokens` remain first-class independent ground-truth fields in all raw and aggregate representations.
- **P3. Whitelist extraction only.** As established in [AGY Brain Transcript QA](../qa/agy-brain-transcript-collector.md), transcript parsers inspect only step metadata and numeric token fields; `content`, `thinking`, and tool parameters are never read or stored.
- **P4. Attribution integrity.** Model identity is attributed only when verified via statusline payload or explicit run metadata. In the absence of positive proof, model identity remains `unknown` rather than inferred from current workspace settings.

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
        StatuslineLog["~/agy-capture/statusline.jsonl"]
    end

    subgraph Tokenbadger Collector
        Parser["local.parseBrainTranscript()"]
        Joiner["AGY Session & Attribution Linker"]
        Emitter["LocalUnit & RequestSummary Emitter"]
    end

    Brain -->|input, cache_read, output| Parser
    StatuslineLog -->|conversation_id, model.id| Joiner
    Parser -->|Total = In + Cache + Out| Joiner
    Joiner -->|Additive Session & Token Totals| Emitter
```

### 3.1 Collector Updates (`internal/local/antigravity.go`)

1. **Calculate `Total` on Metered Sessions:**
   In [`parseBrainTranscript`](../../internal/local/antigravity.go), when all three fields (`input`, `cache_read`, `output`) are non-nil across metered lines:
   ```go
   tot := inSum + cacheSum + outSum
   s.Total = &tot
   ```
2. **Retire Containment Warning:**
   Remove `cache_read_containment_unverified` from metered AGY stores. Replace with clean `available` status when metered steps are present.
3. **Preserve Unknown for Unmetered Sessions:**
   Sessions without metered steps continue to report `Input`, `CacheRead`, `Output`, and `Total` as `nil` (unknown), ensuring historical unmetered files are never converted to spurious zero counts.

---

## 4. Model and Provider Attribution

While brain transcripts record step tokens with high precision, they record the actor generically as `"source": "MODEL"`. To supply model attribution:

1. **Statusline Stream Correlation:**
   AGY statusline captures ([`internal/agy/statusline.go`](../../internal/agy/statusline.go)) record:
   - `conversation_id` (matching brain transcript directory UUID).
   - `model.id` (e.g., `gemini-3.8-flash`, `gemini-4-argon`, or `Gemini 3.8 Flash (Medium)`).
2. **Attribution Join:**
   When ingesting a local store, Tokenbadger indexes statusline captures by `conversation_id`. If a matching statusline event exists, the session's model identity is populated from the observed `model.id`.
3. **Fallback:**
   If no statusline record exists for a conversation UUID, the model remains `unknown`.

---

## 5. Open Questions

<a id="OQ-AGY1"></a>
<!-- vantage: question id=OQ-AGY1 leaning="Join on conversation_id against statusline logs when present; otherwise emit model unknown. Never infer model from current workspace settings.json." -->
### 💬 [`OQ-AGY1`](#OQ-AGY1): How should model identity be attributed when statusline logs are absent?

- **Option A (Leaning):** Retain `unknown` when no statusline capture matches `conversation_id`. Preserves the audit invariant that Tokenbadger never guesses.
- **Option B:** Fallback to the model specified in `.gemini/antigravity-cli/settings.json` for that workspace. Fails if the user switched models mid-session or if global settings drifted.

<a id="OQ-AGY2"></a>
<!-- vantage: question id=OQ-AGY2 leaning="Exclude unmetered sessions from token sums; report them in session count with an explicit unmetered coverage ratio." -->
### 💬 [`OQ-AGY2`](#OQ-AGY2): How should historical unmetered AGY sessions be represented in aggregate rollups?

- **Option A (Leaning):** Treat unmetered sessions as non-contributing to token sums (nil, not zero). Display them in session counts with a coverage ratio (e.g. `217/499 metered`).
- **Option B:** Coalesce unmetered sessions to zero tokens in totals with a prominent footnote. Violates P1 by implying free execution.

---

## 6. Decision Ledger

| ID | Decision | Ruling | Context |
| :--- | :--- | :--- | :--- |
| **DL-AGY1** | Token Containment Semantics | `Total = Input + CacheRead + Output` | Two-turn step arithmetic across multi-turn sessions proves `input_tokens` is net uncached and disjoint from `cache_read_tokens`. |
| **DL-AGY2** | Retiring Containment Warning | Retire `cache_read_containment_unverified` | The warning was an unverified-containment stopgap; empirical proof settles the boundary. |

---

## 7. The Companion Seed — Implementation Staging

- [ ] **S1: Parser Token Derivation**
  - Update `internal/local/antigravity.go` to compute `s.Total = ptr(inSum + cacheSum + outSum)`.
  - Update `internal/local/antigravity_test.go` with multi-turn disjoint fixtures.
- [ ] **S2: Warning Retirement**
  - Remove `cache_read_containment_unverified` emission from `antigravity.go` and `local.go`.
  - Re-verify against test corpora (`example-repo`).
- [ ] **S3: Statusline Attribution Join**
  - Wire statusline index lookup into `Scan` to populate `model` on `LocalUnit` where `conversation_id` matches.
