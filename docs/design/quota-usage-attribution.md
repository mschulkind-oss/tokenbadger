---
title: "Antigravity Quota Usage Attribution — Additive Shares and Stable JSON Schema"
date: 2026-12-10
status: accepted
stage: DECIDED
next: "Implement tokenbadger quota usage and additive Antigravity attribution against this spec, then graduate to docs/reference/"
tags: [design, antigravity, quota, usage, attribution, cli]
summary: "Specifies tokenbadger quota usage for Antigravity: window selection (current vs weekly), workspace vs project identity from history.jsonl, additive per-edge percentage share allocation with explicit unattributed remainder, and a stable v1 JSON schema with null-never-zero semantics."
vantage:
  status-chip: true
---

# Antigravity Quota Usage Attribution — Additive Shares and Stable JSON Schema

**Status:** 2026-12-10 (verified against `aa4462f`). Nothing built.

> **In short.** `tokenbadger quota usage` joins Antigravity quota consumption edges (observed percentage-burn intervals from `quota_edges.jsonl`) to brain-transcript segments (per-session activity spans extracted from Antigravity transcripts) and partitions each edge's percentage delta proportionally across its matching segments, guaranteeing that row shares plus an explicit unattributed remainder sum to the window's observed percentage delta while keeping every unknown value `null` rather than `0`.

**Why it matters.** Existing `AttributeAntigravity` adds each edge's full `DeltaPercent` to every matching model or project row (so row shares exceed the observed window burn), collapses raw workspaces into normalized repo labels, and has no stable machine-readable CLI contract for workspace, model, session, or project attribution.

**The shape.** `internal/local` carries raw cleaned workspace paths alongside normalized repo labels on `AntigravitySegment`; `internal/derive` implements additive per-edge share partitioning for a selected window; `cmd/tokenbadger` exposes `tokenbadger quota usage` with `--format json` (`schema_version: 1`) and a human-readable text table.

**Cost.** Adds one subcommand under `tokenbadger quota` and one optional field (`Workspace`) on `AntigravitySegment`. This `quota usage` slice does not alter `tokenbadger quota correlate` output or `AttributeAntigravity` behavior (independent `quota correlate` fixes are scoped separately).

**Start at [§3](#3-additive-share-attribution-model)** — the additive edge-partitioning rule and conservation invariant. The CLI flags, window selection, and JSON schema fall out of it.

**Needs your ruling:** None.

**Reads with:** [AGY Token Accounting](agy-token-accounting.md) (disjoint token totals, nil-never-zero unmetered semantics, and positive-evidence model attribution) and [Antigravity Quota Pool Model](../reference/antigravity-quota-model.md) (300-minute burst vs 10080-minute weekly pools).

---

## 1. Principles and Non-Goals

### Principles

- **P1. Additive conservation.** Across any selected window, the sum of all row `delta_percent` values plus `unattributed_delta_percent` equals `observed_delta_percent` (within floating-point epsilon `1e-9`). No edge's percentage delta is ever double-counted across rows.
- **P2. Unknown stays `null`, never `0`.** Missing workspace, project, model, reasoning level, session, timestamps, unmetered token counts (segments whose transcript records activity presence without token counts), or zero-denominator share ratios are emitted as JSON `null`, never fabricated as `0`, `""`, or `"unknown"`.
- **P3. Separate evidence grains.** An *evidence grain* is the specific measurement source and fidelity level backing a row (for example, metered brain-transcript token counts versus unmetered transcript presence; see [Local Request Evidence](../reference/request-evidence.md)). Quota usage attribution never pools rows captured from incompatible measurement sources or recording boundaries. Each row declares its `evidence_grain` explicitly (`"agy-brain-transcript"` for metered brain-transcript segments, `"agy-brain-transcript-unmetered"` for unmetered segments, or `null` when no session evidence matched).
- **P4. Read-only and content-free.** The command reads only recorded quota edges (`quota_edges.jsonl`), brain transcript metadata/token counters, and `history.jsonl` workspace paths. It never mutates logs, never reads credentials, and never inspects prompt/response bodies.

### Non-Goals

- **Other plans in v1.** Plans other than `antigravity` are out of scope for this slice; passing another `--plan` fails fast with an explicit error rather than emitting zeros.
- **Changing `quota correlate` in this slice.** The `quota usage` implementation does not modify `AttributeAntigravity` or `RenderAntigravityAttribution` in `internal/derive/antigravity.go`; independent `quota correlate` fixes (such as dropping the nonadditive `DELTA%` column from the per-project table of `RenderAntigravityAttribution` per operator request `TOKENBADGER-3`, a designer decision that the owner may overturn) are scoped and landed separately.
- **Retroactive edge log mutation.** `quota_edges.jsonl` remains append-only; attribution is computed on read.
- **API-dollar weighting per model.** Edge partitioning weights segments within an edge by observed tokens (not posted API list prices), keeping attribution free of pricing-catalog coupling.

---

## 2. Current State and the Gap

Verified on 2026-12-10 against `aa4462f` by direct inspection of `cmd/tokenbadger/quota.go`, `internal/derive/antigravity.go`, `internal/local/antigravity.go`, `internal/quota/tracker.go`, and `internal/quota/plan_identity.go`:

1. **No `quota usage` subcommand:** `runQuota` in `cmd/tokenbadger/quota.go` dispatches `status`, `waybar`, `export`, `watch`, `edges`, `resets`, `correlate`, `record-tier`, `backfill`, `analyze`, `cache-lifetime`, `plans`, and `service`, but has no `usage` subcommand and no stable JSON attribution schema.
2. **Non-additive `DeltaPercent`:** When two models or projects both match consumption edge `e`, `AttributeAntigravity` in `internal/derive/antigravity.go` adds the full `e.DeltaPercent` to every matching row in its `models` and `projectModels` aggregation loops, so row deltas sum to more than `TotalDeltaPercent`.
3. **Workspace path discarded:** `antigravityHistoryWorkspaces` in `internal/local/antigravity.go` reads `workspace` from `antigravity-cli/history.jsonl` and immediately reduces it via `normalizeWorkspaceRepo` to `AntigravitySegment.Repo`. The raw cleaned workspace path is not retained, so `--by workspace` cannot distinguish distinct worktrees or paths within the same project.
4. **No `--window current|weekly` or `--until` scoping:** `runQuotaCorrelate` in `cmd/tokenbadger/quota.go` accepts only `--since` and pools all Antigravity edges together without separating the 300-minute burst window from the 10080-minute weekly window or scoping to the active window since the last reset.

---

## 3. Additive Share Attribution Model

### 3.1 Input Filtering and Window Selection

Edges are read from the quota tracker for `quota.NormalizePlanID(e.Plan) == "antigravity"` and filtered in two stages:

1. **Window series selection (`--window`):**
   - `current` (default): selects edges belonging to the short-horizon window (`WindowMinutes == 300`, or when no 300-minute edges exist in the log, the smallest positive `WindowMinutes` other than `10080`). Excludes `10080`-minute weekly edges.
   - `weekly`: selects edges belonging to the weekly window (`WindowMinutes == 10080`, including `WindowSeries == true` edges).
2. **Time boundary selection:**
   - **Explicit bounds (`--since` and/or `--until`):** applies `quota.FilterEdgesByWindow(seriesEdges, since, until)` using half-open `[since, until)` semantics on `EndTime` (falling back to `StartTime`).
   - **Automatic active window (when `--since` is omitted):** finds the latest window-boundary edge in `seriesEdges` — an edge with `IsReset || WindowRoll || WindowSwitch` (excluding `GapRecovery`). Only edges strictly after that boundary edge's `EndTime` are included. If no boundary edge exists in the log, `current` includes all edges in the latest 5-hour span ending at the last edge, and `weekly` includes all edges in the latest 7-day (`168h`) span ending at the last edge.

Within the filtered slice, **consumption edges** are those where `quota.EdgeCountsAsConsumption(e)` is true (`!IsReset && !WindowRoll && !WindowSwitch && !GapRecovery && DeltaPercent > 0`). Non-consumption edges (resets, rolls, switches, gap recoveries) never contribute to `observed_delta_percent`.

### 3.2 Segment Matching

Brain-transcript segments are loaded via `local.Scan` (the same path as `scanAntigravitySegments` in `cmd/tokenbadger/quota.go`) and deduplicated via `dedupeAntigravitySegments` in `internal/derive/antigravity.go`.

Each segment is matched to zero, one, or more consumption edges using the four-tier matching order already established in `AttributeAntigravity` in `internal/derive/antigravity.go`:

1. **Contained:** first consumption edge whose `[StartTime, EndTime]` contains `[seg.First, seg.Last]`.
2. **Bracketed:** all consumption edges whose `[StartTime, EndTime]` falls inside `[seg.First, seg.Last]` (a long segment spanning multiple poll edges). For a bracketed segment matched to multiple edges, the segment's token counts are split across those edges proportionally to each edge's `DeltaPercent` (matching the existing `partTok` split in `AttributeAntigravity`).
3. **Partial overlap:** the consumption edge with the largest positive time overlap with `[seg.First, seg.Last]`.
4. **Accumulation plateau:** the earliest subsequent same-label consumption edge within 5 hours of the prior same-label consumption edge, provided no intervening reset/non-consumption edge occurred for that label.

Segments that match no consumption edge are excluded from row shares (they did not contribute to the window's observed quota burn).

### 3.3 Per-Edge Share Partitioning

For every consumption edge `e` in the selected window (`e.DeltaPercent > 0`), let `S(e)` be the list of segment slices matched to `e`:

| Case | Condition on `S(e)` | Allocation of `e.DeltaPercent` |
| :--- | :--- | :--- |
| **Unmatched edge** | `S(e)` is empty | `100%` of `e.DeltaPercent` goes to `unattributed_delta_percent`; `unattributed_edges` increments by `1`. |
| **Metered match** | `S(e)` has total metered tokens `sumTok > 0` | Each metered slice `s` receives `e.DeltaPercent * (partTok_s / sumTok)`. Unmetered slices co-occurring on the same edge receive `0` of the token-weighted split rather than an invented token weight. |
| **Unmetered-only match** | `S(e)` is non-empty, all slices have unknown (`nil`) tokens (`sumTok == 0`) | `e.DeltaPercent` is partitioned equally (`e.DeltaPercent / len(S(e))`) across all slices in `S(e)`. Those slices carry `evidence_grain: "agy-brain-transcript-unmetered"` and `tokens` fields remain `null`. |

Summing over all consumption edges `e` guarantees:

$$\sum_{r \in \text{rows}} r.\text{delta\_percent} + \text{unattributed\_delta\_percent} = \text{observed\_delta\_percent}$$

within floating-point epsilon (`1e-9`). `attributed_delta_percent` equals $\sum_{r \in \text{rows}} r.\text{delta\_percent}$.

For each row `r`, `share_of_consumed_percent` is `r.delta_percent / observed_delta_percent * 100` when `observed_delta_percent > 0`, and `null` when `observed_delta_percent == 0`. Top-level `unattributed_share_of_consumed_percent` follows the same rule.

---

## 4. Workspace vs. Project Identity and Grouping Dimensions

`antigravityHistoryWorkspaces` in `internal/local/antigravity.go` reads `conversationId` and `workspace` from `<geminiBase>/antigravity-cli/history.jsonl`. To support `--by workspace` and `--by project` cleanly without guessing:

- **Workspace (`AntigravitySegment.Workspace`):** `filepath.Clean(strings.TrimSpace(rec.Workspace))` when non-empty and not a generic placeholder (`""`, `"."`, `"/"`, `"/workspace"`). Stored alongside `AntigravitySegment.Repo`.
- **Project (`AntigravitySegment.Repo`):** the normalized repository label from `normalizeWorkspaceRepo(rec.Workspace)` (for example, `code/tokenbadger` or `dotfiles`). Empty or `"unknown"` maps to `null` in JSON.

Grouping keys by `--by` value:

| `--by` | Grouping key | Null condition (emitted as JSON `null`) |
| :--- | :--- | :--- |
| `workspace` | `seg.Workspace` | `seg.Workspace == ""` |
| `project` | `seg.Repo` | `seg.Repo == ""` or `seg.Repo == "unknown"` |
| `model` | `(seg.Model, seg.ReasoningLevel)` | `seg.Model == ""` or `seg.Model == "unknown"` |
| `session` | `seg.Session` | `seg.Session == ""` |

### Non-Key Dimension Fields on Each Row

Every row carries `workspace`, `project`, `model`, `reasoning_level`, and `session`:

- If all segments in a row share the same single known value for a dimension, that value is emitted.
- If a dimension is unknown or spans multiple distinct values within the row (for example, a `--by workspace` row that used both `Gemini 4 Argon` and `Gemini 3.8 Flash`), that field is emitted as `null` rather than picking an arbitrary winner.

### Ranking and Tie-Breaking

Rows are ranked descending by `delta_percent`, then descending by `tokens.total` (`null` sorts after any non-null value), then ascending by `key` (`null` sorts last), then ascending by `reasoning_level` (`null` sorts last). `rank` is 1-based (`1, 2, ...`).

---

## 5. CLI Surface and Stable JSON Schema

### CLI Flags

```text
tokenbadger quota usage --plan antigravity [--window current|weekly] --by workspace|model|session|project [--since T] [--until T] [--format text|json]
```

| Flag | Default | Validation & Failure Behavior |
| :--- | :--- | :--- |
| `--plan` | *(required)* | Normalized via `quota.NormalizePlanID`. Missing or non-`antigravity` value prints a clear error naming `antigravity` to `stderr` and exits `1`. |
| `--window` | `current` | Must be `current` or `weekly`; any other value prints valid choices to `stderr` and exits `1`. |
| `--by` | *(required)* | Must be `workspace`, `model`, `session`, or `project`; missing or invalid value prints valid choices to `stderr` and exits `1`. |
| `--since` | *(empty)* | Optional RFC3339 timestamp; invalid syntax exits `1`. |
| `--until` | *(empty)* | Optional RFC3339 timestamp; invalid syntax or `until <= since` exits `1`. |
| `--format` | `text` | Must be `text` or `json`; any other value prints valid choices to `stderr` and exits `1`. |

### JSON Schema (`schema_version: 1`)

All nullable fields are serialized explicitly as `null` (never omitted with `omitempty` and never defaulted to `0` or `""`):

```json
{
  "schema_version": 1,
  "plan": "antigravity",
  "window": "current",
  "window_minutes": 300,
  "by": "workspace",
  "since": "2026-12-10T10:00:00Z",
  "until": "2026-12-10T15:00:00Z",
  "observed_delta_percent": 24.0,
  "attributed_delta_percent": 20.0,
  "unattributed_delta_percent": 4.0,
  "unattributed_share_of_consumed_percent": 16.666667,
  "consumption_edges": 12,
  "unattributed_edges": 2,
  "evidence_grain": "agy-brain-transcript",
  "rows": [
    {
      "rank": 1,
      "key": "/home/matt/code/tokenbadger",
      "workspace": "/home/matt/code/tokenbadger",
      "project": "code/tokenbadger",
      "model": "Gemini 4 Argon",
      "reasoning_level": "Medium",
      "session": null,
      "tokens": {
        "input": 420000,
        "cache_read": 8500000,
        "output": 95000,
        "total": 9015000
      },
      "delta_percent": 14.5,
      "share_of_consumed_percent": 60.416667,
      "segments": 6,
      "unmetered_segments": 0,
      "first_observation": "2026-12-10T10:12:04Z",
      "last_observation": "2026-12-10T14:48:19Z",
      "evidence_grain": "agy-brain-transcript"
    }
  ],
  "notes": []
}
```

### Field Invariants

- **`tokens`:** `{input, cache_read, output, total}` where each field is `*int64`. When a row has zero metered segments, all four fields are `null`. When metered segments exist, each component sums the metered segments and `total = input + cache_read + output` (per [AGY Token Accounting](agy-token-accounting.md)). If a row mixes metered and unmetered segments, `unmetered_segments > 0` surfaces the partial coverage without fabricating tokens for unmetered segments.
- **`first_observation` / `last_observation`:** RFC3339 UTC timestamps (`*time.Time`) spanning the earliest `First` and latest `Last` across the row's matched segments; `null` if unknown.
- **`evidence_grain`:** `"agy-brain-transcript"` when at least one metered brain segment backs the row; `"agy-brain-transcript-unmetered"` when only unmetered brain segments back the row; top-level `evidence_grain` is `"agy-brain-transcript"` when any metered row exists, `"agy-brain-transcript-unmetered"` when only unmetered rows exist, and `null` when `rows` is empty.
- **`rows` / `notes`:** always JSON arrays (`[]`), never `null`.
- **`since` / `until` / `window_minutes`:** reflect the effective resolved window bounds and series length; `null` when no edges exist and no explicit flag supplied them.

### Degenerate Inputs and Failure Modes

- **Zero consumption edges in the selected window:** exits `0`, emits `observed_delta_percent: 0`, `attributed_delta_percent: 0`, `unattributed_delta_percent: 0`, `unattributed_share_of_consumed_percent: null`, `rows: []`, and a note explaining no consumption edges were recorded.
- **Consumption edges with no matching session evidence:** exits `0`, emits `rows: []`, `attributed_delta_percent: 0`, `unattributed_delta_percent == observed_delta_percent`, `unattributed_edges == consumption_edges`, `evidence_grain: null`, and a note.
- **Brain transcript scan failure:** warns on `stderr` (matching `scanAntigravitySegments` in `cmd/tokenbadger/quota.go`) and still emits the edge-side report with `unattributed_delta_percent == observed_delta_percent` so the failure is visible rather than masked as zero burn.
- **Concurrency and ordering:** read-only CLI invocation with no shared mutable state; concurrent invocations are independent and safe.

---

## 6. Alternatives Considered

1. **Reuse `AttributeAntigravity`'s non-additive `DeltaPercent` directly.** Rejected: violates the request's conservation requirement ("Shares must sum to the observed percentage delta or explicitly report unattributed remainder").
2. **Weight edge shares by posted Google API list prices instead of observed tokens.** Rejected for v1: couples quota usage reporting to pricing-catalog assumptions and unverified output multipliers ([Antigravity Quota Pool Model](../reference/antigravity-quota-model.md#5-open--caveats)); token-weighted partitioning is deterministic and directly grounded in measured transcript counts.
3. **Omit unknown fields with `omitempty` or serialize `"unknown"` / `0`.** Rejected: violates the request's explicit "unknown stays null, never zero" contract and forces downstream JSON consumers to distinguish missing keys from zero counts.

---

## 7. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| Multi-model segments inside one edge have different API dollar costs per token, so token-weighted shares approximate dollar-weighted burn. | Document the token-weighted partitioning in `notes` when multiple models share an edge; keep conservation exact and avoid pricing-table drift. |
| Historical `history.jsonl` entries may be missing or purged, leaving `workspace` and `project` unknown. | Emit `null` for unknown `workspace`/`project` and group them into an explicit `key: null` row rather than dropping their `delta_percent` or inventing a path. |
| Stale `antigravity-cli/settings.json` fallback in `local.Scan` can mislabel sessions lacking in-transcript `Model Selection` lines. | Tracked independently in [AGY Token Accounting](agy-token-accounting.md); `quota usage` consumes `AntigravitySegment` as produced by `local.Scan` so fixing the fallback improves `quota usage` automatically. |

---

## 8. What Done Looks Like

- Running `tokenbadger quota usage --plan antigravity --by workspace --format json` (and `--by model`, `--by session`, `--by project`, with `--window current` and `--window weekly`, and with `--since`/`--until`) exits `0` and emits valid `schema_version: 1` JSON whose `rows[].delta_percent` plus `unattributed_delta_percent` equals `observed_delta_percent` within `1e-9`.
- Every unknown dimension, unmetered token field, zero-denominator share, and missing timestamp serializes as JSON `null` (never `0` or `""`).
- Invalid `--plan`, `--window`, `--by`, `--format`, or timestamp flags exit `1` with actionable error messages on `stderr`.
- `tokenbadger quota help` documents `usage` alongside the existing subcommands.

---

## 9. Decision Ledger

All entries below are designer decisions derived from the operator request (`TOKENBADGER-4-quota-usage-by-workspace`) and standing repository invariants; the owner may overturn any of them.

| ID | Decision | Rationale | Date | Provenance |
| :--- | :--- | :--- | :--- | :--- |
| **D1** | Partition each consumption edge's `DeltaPercent` proportionally by matched segment tokens (falling back to equal split only when all matched segments on an edge are unmetered), placing unmatched edges in `unattributed_delta_percent`. | Guarantees exact additive conservation (`sum(rows.delta_percent) + unattributed_delta_percent == observed_delta_percent`) without coupling to API pricing tables. | 2026-12-10 | Designer decision (overturnable by owner) |
| **D2** | Retain raw cleaned workspace paths on `AntigravitySegment.Workspace` separately from normalized `AntigravitySegment.Repo`. | Allows `--by workspace` and `--by project` to remain distinct and truthful without discarding worktree paths. | 2026-12-10 | Designer decision (overturnable by owner) |
| **D3** | Serialize all nullable JSON fields explicitly as `null` (no `omitempty`), and emit `null` for non-key row dimensions that span multiple distinct values. | Enforces the operator request's "unknown stays null, never zero" contract and avoids picking arbitrary representative values on multi-value rows. | 2026-12-10 | Designer decision from operator request (overturnable by owner) |
| **D4** | Fail fast (exit `1`) on unsupported `--plan` values other than `antigravity` in v1. | Prevents misleading zero reports for plans whose session-to-edge attribution model is not yet wired to `quota usage`. | 2026-12-10 | Designer decision (overturnable by owner) |
