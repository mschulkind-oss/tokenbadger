---
title: "Antigravity quota usage attribution"
status: accepted
stage: CURRENT
verified: 2026-12-11
verified_commit: 0332c2b
covers:
  - internal/local/antigravity.go
  - internal/derive/antigravity.go
  - internal/derive/antigravity_usage.go
  - cmd/tokenbadger/quota.go
  - cmd/tokenbadger/quota_usage.go
tags: [reference, antigravity, quota, usage, attribution, cli]
summary: "As-built reference for tokenbadger quota usage on Antigravity: window series and active-window selection, four-tier segment matching, additive per-edge share partitioning with explicit unattributed remainder, workspace vs. project identity from history.jsonl, and the v1 JSON schema with null-never-zero semantics."
vantage:
  status-chip: true
---

# Antigravity quota usage attribution

**Status:** Verified 2026-12-11 against `0332c2b`. Unit tests in `internal/local`, `internal/derive`, and `cmd/tokenbadger` verify raw workspace retention, window filtering, additive conservation, unmetered equal-split fallback, null-never-zero JSON serialization, and CLI flag validation.

`tokenbadger quota usage` attributes observed Antigravity quota consumption across workspaces, models, sessions, or projects for a selected quota window. It joins recorded quota consumption edges from `quota_edges.jsonl` to brain-transcript segments extracted from Antigravity session logs and partitions each edge's percentage delta across its matching segments so row shares plus an explicit unattributed remainder sum to the window's observed burn.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Raw workspace & repo extraction | `internal/local` (`antigravity.go`) | `AntigravitySegment`, `antigravityHistoryWorkspaces`, `cleanWorkspacePath`, `normalizeWorkspaceRepo` |
| Segment deduplication & four-tier matcher | `internal/derive` (`antigravity.go`) | `dedupeAntigravitySegments`, `matchAntigravitySegments` |
| Additive usage engine & text renderer | `internal/derive` (`antigravity_usage.go`) | `ComputeAntigravityUsage`, `RenderAntigravityUsageText`, `AntigravityUsageOptions`, `AntigravityUsageReport`, `AntigravityUsageRow`, `AntigravityUsageTokens` |
| CLI dispatch, flag validation & JSON/text output | `cmd/tokenbadger` (`quota.go`, `quota_usage.go`) | `runQuota`, `runQuotaUsage`, `runQuotaUsageWithData`, `printQuotaHelp` |

**Reads with:** [`antigravity-quota-model.md`](antigravity-quota-model.md) (Antigravity burst vs. weekly pools and API-dollar caps), [`request-evidence.md`](request-evidence.md) (evidence grains and content-free local evidence), and [`agy-token-accounting.md`](../design/agy-token-accounting.md) (disjoint token totals and nil-never-zero unmetered semantics).

---

## Principles and invariants

### Principles

- **P1. Additive conservation.** Across any selected window, the sum of all row `delta_percent` values plus `unattributed_delta_percent` equals `observed_delta_percent` within floating-point epsilon. No edge's percentage delta is ever double-counted across rows.
- **P2. Unknown stays `null`, never `0`.** Missing workspace, project, model, reasoning level, session, timestamps, unmetered token counts (segments whose transcript records activity presence without token counts), or zero-denominator share ratios serialize as JSON `null`, never fabricated as `0`, `""`, or `"unknown"`.
- **P3. Separate evidence grains.** An **evidence grain** is the specific measurement source and fidelity level backing a row (for example, metered brain-transcript token counts versus unmetered transcript presence; see [`request-evidence.md`](request-evidence.md)). Quota usage attribution never pools rows from incompatible measurement sources or recording boundaries; each row declares its `evidence_grain` explicitly.
- **P4. Read-only and content-free.** The command reads only recorded quota edges (`quota_edges.jsonl`), brain-transcript metadata and token counters, and `history.jsonl` workspace paths. It never mutates logs, reads credentials, or inspects prompt or response bodies.

### Invariants

- **Exact per-edge conservation:** Every consumption edge's `DeltaPercent` is either allocated completely across its matched segment slices (summing to `e.DeltaPercent`) or added completely to `unattributed_delta_percent`.
- **Explicit `null` serialization:** Every nullable field on `AntigravityUsageReport`, `AntigravityUsageRow`, and `AntigravityUsageTokens` is a pointer without `omitempty`, so JSON output always emits the key with an explicit `null` value when unknown.
- **Non-null collection arrays:** `rows` and `notes` are always serialized as JSON arrays (`[]`), never `null`.
- **No workspace fabrication:** `AntigravitySegment.Workspace` comes only from cleaned `history.jsonl` workspace paths; when absent or a generic placeholder, `Workspace` stays empty (`null` in JSON) even when `AntigravitySegment.Repo` falls back to the home's repo label.
- **Isolation from `quota correlate`:** `ComputeAntigravityUsage` and `runQuotaUsage` do not alter `AttributeAntigravity` or `RenderAntigravityAttribution` behavior.

### Non-goals

- **Other plans in v1.** Only `antigravity` is supported; passing any other `--plan` fails fast with an error rather than emitting zeros.
- **Retroactive edge log mutation.** `quota_edges.jsonl` remains append-only; attribution is computed on read.
- **API-dollar weighting per model.** Edge partitioning weights segments within an edge by observed tokens rather than posted API list prices, keeping attribution independent of pricing catalogs and unverified output multipliers.

---

## How it works

A **consumption edge** is a recorded quota transition in `quota_edges.jsonl` where `quota.EdgeCountsAsConsumption` holds — positive `DeltaPercent` and not a reset, window roll, window switch, or gap recovery. Non-consumption edges bound windows without contributing to `observed_delta_percent`.

A **brain-transcript segment** is a per-session, per-model activity span (`local.AntigravitySegment`) extracted from local Antigravity transcripts, carrying timestamps, optional token counts, a normalized repository label (`Repo`), and an optional raw cleaned workspace path (`Workspace`). It is not a raw quota poll sample and carries no percentage meter reading of its own.

```mermaid
flowchart LR
    Edges["quota_edges.jsonl<br/>(antigravity)"] --> Series["Window series filter<br/>(current vs. weekly)"]
    Series --> Bounds["Time window selector<br/>(explicit bounds or active window)"]
    Bounds --> Burn["Consumption edges<br/>(EdgeCountsAsConsumption)"]
    Logs["Brain transcripts &<br/>history.jsonl"] --> Scan["local.Scan &<br/>dedupeAntigravitySegments"]
    Scan --> Match["Four-tier matcher<br/>(matchAntigravitySegments)"]
    Burn --> Match
    Match -->|"unmatched edge"| Unattr["unattributed_delta_percent"]
    Match -->|"matched slices"| Part["Per-edge share partition<br/>(token-weighted or equal unmetered)"]
    Part --> Group["Group by --by dimension<br/>& deterministic rank"]
    Group --> Report["AntigravityUsageReport<br/>(JSON v1 or text table)"]
    Unattr --> Report
```

### Window series and time-boundary selection

`ComputeAntigravityUsage` filters edges where `quota.NormalizePlanID(e.Plan) == "antigravity"` in two stages:

1. **Window series (`selectAntigravityWindowSeries`):**
   - `current` (default): selects the short-horizon burst series (the standard burst window length when present in the log, otherwise the smallest positive `WindowMinutes` other than the weekly length). Weekly edges are excluded.
   - `weekly`: selects the weekly window series (including `WindowSeries` edges).
   - Matching edges are sorted chronologically by `EndTime` (falling back to `StartTime`).
2. **Time boundaries (`selectAntigravityTimeWindow`):**
   - **Explicit bounds (`--since` and/or `--until`):** applies `quota.FilterEdgesByWindow` with half-open `[since, until)` semantics.
   - **Automatic active window (when both bounds are omitted):** scans backward for the latest window-boundary edge (`IsReset || WindowRoll || WindowSwitch`, explicitly excluding `GapRecovery`) and includes only edges strictly after that boundary edge's timestamp. When no boundary edge exists in the series, `current` takes the trailing burst-length span and `weekly` takes the trailing week-length span ending at the last edge.

> [!WARNING]
> Do not include `GapRecovery` as a window boundary in automatic active-window selection. A gap recovery records a collector interruption, not a quota reset; treating it as a reset drops valid pre-gap burn from the active window.

### Segment matching and bracketed splitting

Brain-transcript segments are deduplicated via `dedupeAntigravitySegments` (which preserves a non-empty `Workspace` when repository specificity ties) and matched to consumption edges via `matchAntigravitySegments` in four-tier priority order:

1. **Contained:** first consumption edge whose `[StartTime, EndTime]` contains the segment span `[First, Last]`.
2. **Bracketed:** all consumption edges whose `[StartTime, EndTime]` fall inside `[First, Last]`. For a metered segment spanning multiple edges, `splitSegmentAcrossEdges` distributes `Input`, `CacheRead`, and `Output` proportionally to each edge's `DeltaPercent` (falling back to an equal split if total delta is non-positive), assigning integer rounding remainder to the final edge so integer token totals are conserved.
3. **Partial overlap:** the consumption edge with the largest positive time overlap with `[First, Last]`.
4. **Accumulation plateau:** the earliest subsequent same-label consumption edge within the plateau horizon of the prior same-label consumption edge, provided no intervening non-consumption edge occurred for that label.

Segments that match no consumption edge are excluded from row shares.

### Per-edge share partitioning

For each consumption edge `e` in the selected window, let `S(e)` be the segment slices matched to `e`:

| Case | Condition on `S(e)` | Allocation of `e.DeltaPercent` |
| :--- | :--- | :--- |
| **Unmatched edge** | `S(e)` is empty | `100%` goes to `unattributed_delta_percent`; `unattributed_edges` increments by `1`. |
| **Metered match** | `S(e)` has total metered tokens `sumTok > 0` | Each metered slice `s` with positive tokens receives `e.DeltaPercent * (partTotal_s / sumTok)`. Co-occurring unmetered slices receive `0` rather than an invented token weight. |
| **Unmetered-only match** | `S(e)` is non-empty and `sumTok == 0` | Partitioned equally (`e.DeltaPercent / len(S(e))`) across all slices in `S(e)`. Rows backed only by unmetered segments keep `tokens` fields `null`. |

`attributed_delta_percent` equals the sum of all row `delta_percent` values. `share_of_consumed_percent` (per row) and `unattributed_share_of_consumed_percent` (top level) divide by `observed_delta_percent * 100` when `observed_delta_percent > 0`, and emit `null` when `observed_delta_percent == 0`.

### Workspace vs. project identity and grouping

`antigravityHistoryWorkspaces` reads `conversationId` and `workspace` from both `<geminiBase>/antigravity-cli/history.jsonl` and `<geminiBase>/antigravity/history.jsonl` (first entry per conversation wins; prompt display text is never decoded):

- **`Workspace`:** `cleanWorkspacePath` trims whitespace, normalizes with `filepath.Clean`, and rejects empty or generic placeholder paths. Stored separately from `Repo` so distinct worktrees in the same repository remain distinguishable under `--by workspace`.
- **`Project` (`Repo`):** normalized repository label from `normalizeWorkspaceRepo` (for example, `code/tokenbadger`). Empty strings and `"unknown"` map to `null` in JSON.

Grouping keys by `--by`:

| `--by` | Grouping key | Emitted as JSON `null` when |
| :--- | :--- | :--- |
| `workspace` | `seg.Workspace` | `seg.Workspace == ""` |
| `project` | `seg.Repo` | `seg.Repo == ""` or `seg.Repo == "unknown"` |
| `model` | `(seg.Model, seg.ReasoningLevel)` | `seg.Model == ""` or `seg.Model == "unknown"` |
| `session` | `seg.Session` | `seg.Session == ""` |

Every row carries `workspace`, `project`, `model`, `reasoning_level`, and `session`. Each dimension emits its single known value when every segment in the row agrees on it, and `null` if any segment lacks a known value or if segments span multiple distinct values.

Rows are sorted deterministically (`sortUsageRows`): descending by `delta_percent`, descending by `tokens.total` (`null` last), ascending by `key` (`null` last), then ascending by `reasoning_level` (`null` last), with 1-based `rank`.

### CLI surface, JSON v1 contract, and failure modes

```text
tokenbadger quota usage --plan antigravity [--window current|weekly] --by workspace|model|session|project [--since T] [--until T] [--format text|json]
```

`runQuotaUsage` validates all flags strictly before reading edges or transcripts: missing or non-`antigravity` `--plan`, missing or invalid `--by`, invalid `--window` or `--format`, unexpected positional arguments, invalid RFC3339 `--since`/`--until`, or `until <= since` each print an actionable error to `stderr` and exit `1`. `-h`/`--help` prints usage and exits `0`.

`--format json` emits indented `schema_version: 1` JSON from `AntigravityUsageReport` (authoritative struct definitions live in `internal/derive/antigravity_usage.go`). `--format text` renders a human-readable summary and aligned table via `RenderAntigravityUsageText`.

> [!WARNING]
> Do not add `omitempty` to any nullable field in `AntigravityUsageReport`, `AntigravityUsageRow`, or `AntigravityUsageTokens`. Downstream JSON consumers rely on explicit `null` keys to distinguish missing values from zero counts.

Degenerate inputs and operational failure modes:

- **Zero consumption edges in the selected window:** exits `0`, emits zero deltas, `unattributed_share_of_consumed_percent: null`, `evidence_grain: null`, `rows: []`, and a note explaining no consumption edges were recorded.
- **Consumption edges with no matching segments:** exits `0`, emits `rows: []`, `attributed_delta_percent: 0`, `unattributed_delta_percent == observed_delta_percent`, `unattributed_edges == consumption_edges`, `evidence_grain: null`, and a note.
- **Multi-model shared consumption edge:** appends a note stating that edge `delta_percent` was partitioned proportionally by observed tokens.
- **Brain transcript scan failure:** `scanAntigravitySegments` warns on `stderr` and `runQuotaUsage` still emits the edge-side report with unmatched burn in `unattributed_delta_percent` rather than masking the burn as zero.
- **Concurrent invocations:** read-only with no shared mutable state; concurrent runs are independent and safe.

---

## Current values

Verified at `0332c2b`. The prose above explains what each setting is for; this table is the single home for the exact values.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| JSON schema version | `1` | `AntigravityUsageSchemaVersion` in `internal/derive/antigravity_usage.go` |
| Metered evidence grain | `"agy-brain-transcript"` | `evidenceGrainMetered` in `internal/derive/antigravity_usage.go` |
| Unmetered evidence grain | `"agy-brain-transcript-unmetered"` | `evidenceGrainUnmetered` in `internal/derive/antigravity_usage.go` |
| Short-horizon (`current`) preferred window length | `300` minutes (`5h`) | `selectAntigravityWindowSeries`, `selectAntigravityTimeWindow` in `internal/derive/antigravity_usage.go` |
| Weekly window length | `10080` minutes (`168h`) | `selectAntigravityWindowSeries`, `selectAntigravityTimeWindow` in `internal/derive/antigravity_usage.go` |
| Accumulation plateau horizon | `5h` | `matchAntigravitySegments` in `internal/derive/antigravity.go` |
| Excluded workspace placeholders | `""`, `"."`, `"/"`, `"/workspace"` | `cleanWorkspacePath` in `internal/local/antigravity.go` |
| History file search subdirs | `antigravity-cli`, `antigravity` | `antigravityHistoryWorkspaces` in `internal/local/antigravity.go` |
| Default `--window` flag | `"current"` | `runQuotaUsageWithLoader` in `cmd/tokenbadger/quota_usage.go` |
| Default `--format` flag | `"text"` | `runQuotaUsageWithLoader` in `cmd/tokenbadger/quota_usage.go` |

---

## Why it's this way

| ID | Ruling |
| :--- | :--- |
| D1 | Partition consumption edges by observed tokens (equal split only when all matched slices are unmetered) rather than posted API list prices — preserves exact additive conservation without coupling attribution to pricing catalogs or unverified output multipliers. |
| D2 | Keep raw cleaned `AntigravitySegment.Workspace` distinct from normalized `AntigravitySegment.Repo` and never fabricate `Workspace` from `h.Repo` — preserves worktree-level `--by workspace` attribution without breaking existing `Repo` fallbacks. |
| D3 | Serialize every nullable JSON field explicitly as `null` (no `omitempty`) and emit `null` for non-key row dimensions that span multiple distinct values — prevents downstream consumers from confusing unknown or mixed values with zeros or arbitrary winners. |
| D4 | Fail fast (exit `1`) on `--plan` values other than `antigravity` in v1 — avoids emitting misleading zero reports for plans whose session-to-edge attribution model is not yet wired to `quota usage`. |
