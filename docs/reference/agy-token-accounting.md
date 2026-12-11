---
title: "AGY Token Accounting — Containment, Totals, and Model Attribution"
status: accepted
stage: CURRENT
verified: 2026-12-11
verified_commit: 2fbb9e7
covers:
  - internal/local/antigravity.go
  - internal/local/local.go
  - internal/agy/statusline.go
  - internal/derive/report.go
tags: [reference, antigravity, agy, tokens, accounting, collector]
summary: "As-built reference for Antigravity (AGY) token accounting: disjoint net-uncached token containment and additive totals, nil-never-zero unmetered coverage, dual-root brain transcript scanning, and positive-evidence model attribution via in-transcript Model Selection directives and optional statusline correlation."
vantage:
  status-chip: true
---

# AGY Token Accounting — Containment, Totals, and Model Attribution

**Status:** Verified 2026-12-11 against `2fbb9e7`.

Antigravity (`agy`) token accounting scans read-only local brain transcripts and optional statusline captures to emit session-grain token observations and per-model activity segments. Because AGY reports `input_tokens` as net uncached prompt input disjoint from `cache_read_tokens`, TokenBadger derives additive session totals (`Input + CacheRead + Output`), keeps unmetered token fields `nil` (never zero) with explicit `Unavailable` coverage counts, and attributes model identity strictly from immutable per-session evidence rather than mutable configuration files.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Brain transcript parser, dual-root scanner & workspace metadata | `internal/local` | `scanAntigravityGemini`, `parseBrainTranscript`, `AntigravitySegment`, `modelSelection`, `splitReasoningLevel`, `antigravityHistoryWorkspaces` |
| Scan orchestration & optional statusline hook | `internal/local` | `Scan`, `Options` (`AGYStatuslinePath`), `Observation`, `Tokens`, `Coverage` |
| Statusline attribution index & standalone statusline ingestor | `internal/agy` | `BuildModelAttributionIndex`, `Ingest`, `IngestFiles`, `QuotaEdge`, `TokenDelta` |
| Unmetered coverage rollup | `internal/derive` | `Field`, `FloatField`, `Summary` |

**Reads with:** [`antigravity-quota-model.md`](antigravity-quota-model.md) (Antigravity quota pools and API-dollar caps), [`quota-usage-attribution.md`](quota-usage-attribution.md) (additive per-edge quota share attribution), [`tokenbadger-architecture.md`](tokenbadger-architecture.md) (grain separation and never-guess total invariants), [`usage-ledger.md`](usage-ledger.md) (ledger event contract), and [`request-evidence.md`](request-evidence.md) (local evidence grains).

---

## Principles and Invariants

- **P1. Zero token fabrication.** TokenBadger never guesses a formula or invents totals without empirical or architectural ground truth. Total tokens are derived only because containment is proven disjoint; missing or unmetered token fields stay `nil` (`unknown`), never `0`.
- **P2. Component preservation.** `input_tokens`, `cache_read_tokens`, and `output_tokens` remain first-class independent ground-truth fields in all raw and aggregate representations.
- **P3. Whitelist extraction only.** Transcript parsers inspect only step metadata, numeric token fields, and the `Model Selection` directive on `USER_INPUT` lines (for per-model segment boundaries). Prompt `content`, `thinking`, and tool parameters are never persisted or emitted.
- **P4. Attribution integrity.** Model identity is attributed only from positive per-session evidence: a `conversation_id`-matched statusline capture or an explicit in-transcript `Model Selection` directive. In the absence of positive proof, model identity remains `"unknown"` rather than being inferred from mutable `settings.json` configuration.

---

## Vocabulary

- **Brain transcript** — a per-conversation JSONL step log written by AGY under a brain root's `.system_generated/logs/` directory. Not a statusline capture (which records external agent-state snapshots) and not a prompt archive (TokenBadger never persists prompt or response bodies).
- **Metered step** — a parsed transcript line that carries at least one numeric token counter (`input_tokens`, `cache_read_tokens`, or `output_tokens`). Not an unmetered activity step, which records session presence and timestamps without token counts.
- **Model segment** — a contiguous run of transcript steps attributed to a single `(Model, ReasoningLevel)` pair, emitted as one `Observation` and one `AntigravitySegment`. A conversation that switches models mid-session produces multiple segments in transcript order.
- **Evidence grain** — the measurement source and recording boundary backing an observation (such as session-grain brain transcripts versus `"agy-statusline"` snapshots). Observations from different grains are never pooled.
- **Statusline capture** — an optional append-only JSONL stream of AGY statusline payloads (either wrapped in a capture envelope carrying `received_at` and `payload`, or bare payload JSON) keyed by `conversation_id`.

---

## Token Containment and Total Derivation

AGY brain transcripts report `input_tokens`, `cache_read_tokens`, and `output_tokens` as strictly disjoint counters: `input_tokens` is the net uncached turn delta sent over the wire, and each subsequent turn's `cache_read_tokens` grows by approximately the previous turn's `cache_read_tokens + input_tokens`.

For every metered segment where all three component sums are present:

$$\text{Total Prompt Tokens} = \text{input\_tokens} + \text{cache\_read\_tokens}$$

$$\text{Total Processed Tokens} = \text{input\_tokens} + \text{cache\_read\_tokens} + \text{output\_tokens}$$

`scanAntigravityGemini` (`internal/local`) populates `Observation.Tokens.Total` from `Input`, `CacheRead`, and `Output`, leaving `CacheWrite` and `Reasoning` as unobserved (`nil`). No `cache_read_containment_unverified` warning is emitted.

### Unmetered and Partially Metered Coverage

- **Unmetered sessions (`Metered == 0`):** All token fields (`Input`, `CacheRead`, `Output`, `Total`) stay `nil`, never `0`. The session still emits an `Observation` and an `AntigravitySegment` so session counts and time spans remain accurate. In `internal/derive`, `Field` and `FloatField` increment `Unavailable` alongside `Units`, exposing the metered coverage ratio without fabricating zero-token runs.
- **Partially metered segments:** A component sum (`Input`, `CacheRead`, or `Output`) is emitted only when every metered step in that segment carried that field. If any metered step omits a field, that component sum is reset to `nil` and `Total` stays `nil`.

---

## Dual-Root Brain Transcript Scanning and Workspace Metadata

```mermaid
flowchart TD
    subgraph AGY Storage
        Brain["brain/<id>/.system_generated/logs/transcript*.jsonl"]
        History["history.jsonl (conversationId, workspace)"]
        StatuslineLog["Optional statusline capture JSONL"]
    end

    subgraph TokenBadger Collector
        Parser["local.parseBrainTranscript"]
        WS["local.antigravityHistoryWorkspaces"]
        Index["agy.BuildModelAttributionIndex"]
        Scanner["local.scanAntigravityGemini"]
    end

    Brain -->|"tokens, timestamps, Model Selection"| Parser
    History -->|"conversationId -> Workspace, Repo"| WS
    StatuslineLog -->|"conversation_id -> model.id"| Index
    Parser -->|"per-segment sums + Total"| Scanner
    WS --> Scanner
    Index -->|"verified initial model"| Scanner
    Scanner -->|"Observation + AntigravitySegment"| Out["local.Result"]
```

- **Dual brain roots and deduplication:** `scanAntigravityGemini` (`internal/local`) scans both the CLI and IDE brain roots under each discovered Gemini directory, recording home-relative `ScannedRoots` and `AbsentRoots` on `Coverage`. Identical brain directories and conversation directories are deduplicated by filesystem device/inode (`dirIdentity`), and conversation IDs are tracked across roots so transcripts present under both roots are never double-counted. Symlinks are skipped at every level.
- **Canonical transcript with `_full` fallback:** `brainTranscriptCandidates` prefers `transcript.jsonl` and falls back to `transcript_full.jsonl` when the canonical file fails to parse or yields only malformed/unmetered lines while the `_full` mirror parses cleanly (or yields metered steps). At most one file is counted per conversation.
- **Multi-segment observation keys:** Single-segment sessions keep the bare conversation ID as `Observation.ID`. Multi-segment sessions append a 1-based `#<index>` suffix so each segment has a unique request key and `IdentityKey` while preserving the shared `Observation.Session`.
- **Workspace and repo metadata:** `antigravityHistoryWorkspaces` reads only `conversationId` and `workspace` from `history.jsonl` under both AGY subdirectories (never prompt display text). `AntigravitySegment` retains both the raw cleaned workspace path (`cleanWorkspacePath`, rejecting empty, `.`, `/`, and `/workspace`) and the normalized repository label (`normalizeWorkspaceRepo`, falling back to `Home.Repo`).

---

## Positive-Evidence Model Attribution

Model identity for each conversation segment follows a strict precedence order:

1. **In-transcript `Model Selection` directives:** `modelSelection` (`internal/local`) scans `USER_INPUT` lines for `"Model Selection ... to <label>"` transitions. Each change starts a new contiguous `brainModelSegment` for subsequent steps (suppressing an empty leading segment if the switch occurs before any step). Trailing reasoning-level suffixes are separated by `splitReasoningLevel` into `AntigravitySegment.ReasoningLevel` so `Model` stays stable across reasoning-level changes.
2. **Optional statusline stream correlation:** When `Options.AGYStatuslinePath` is non-empty, `local.Scan` opens the file once before iterating homes and calls `agy.BuildModelAttributionIndex` (`internal/agy`) to map `conversation_id` to `model.id`. Live AGY statusline payload paths are confirmed and isolated inside `internal/agy/statusline.go`.
   - **Dated records:** When a conversation has records with a parseable `received_at` timestamp, the earliest timestamp ascending (stable on file order) supplies the initial model before any in-transcript `Model Selection` directive.
   - **Undated records:** When all records for a conversation lack timestamps, `model.id` is emitted only if every non-empty `model.id` for that conversation agrees; conflicting undated records omit the conversation so it stays `"unknown"`.
   - **Reasoning level normalization:** Statusline `model.id` passes through the same `splitReasoningLevel` helper as in-transcript directives.
3. **Unknown fallback:** When neither a matching statusline entry nor an in-transcript `Model Selection` directive names a model, `Model` remains `"unknown"` (`unknownModel`) and `ReasoningLevel` remains empty.

> [!WARNING]
> **Never fall back to `antigravity-cli/settings.json`.** That file holds mutable user-default state that drifts across sessions and previously mislabeled historical runs (such as attributing `gemini-4-argon-low` sessions to `Gemini 4 Hydrogen (Medium)`).

> [!WARNING]
> **Keep statusline and transcript grains strictly isolated.** `internal/local` must never import `statuslinePayload` or call `agy.Ingest` during `local.Scan`. Only `model.id` crosses from `BuildModelAttributionIndex` into `Observation` and `AntigravitySegment`; `"agy-statusline"` `TokenDelta` and `QuotaEdge` records remain on their own grain.

> [!WARNING]
> **Do not resolve undated statusline conflicts by file order.** When a `conversation_id` has multiple conflicting `model.id` values with no timestamps, omitting the entry (`"unknown"`) is intentional — picking first-seen or last-seen fabricates attribution.

---

## Operational Contract, Failure Modes, and Non-Goals

- **One writer:** AGY owns `transcript.jsonl`, `transcript_full.jsonl`, and `history.jsonl`; the external statusline capture recorder owns the statusline JSONL file. TokenBadger is strictly read-only on all of them.
- **Degenerate inputs and failure paths:**
  - Empty `Options.AGYStatuslinePath`: silent no-op; attribution relies on in-transcript `Model Selection` or `"unknown"`.
  - Unreadable non-empty `Options.AGYStatuslinePath`: emits a `source_failure` warning for `"agy-statusline"` and degrades to an empty index so transcript scanning completes.
  - Malformed, oversized, or unterminated JSONL lines: skipped and counted as `Malformed` in `parseBrainTranscript` (emitting `parse_failure`), and skipped without aborting in `BuildModelAttributionIndex`.
  - Undated sessions (`sess.Last.IsZero()`): rejected with `missing_identity_or_usage` regardless of metered status so zero timestamps never bypass `--since`/`--as-of` bounds.
  - Unparseable Gemini store (`parseable == 0`): marked `unsupported` on `Coverage`, emitting `unsupported_store` (when non-empty) and `tokens_unavailable` (when conversation files were found).
- **Concurrency:** `local.Scan` builds the statusline index once before iterating homes and treats it as immutable for the rest of the scan.
- **Non-goals / forbidden behavior:**
  - Never read `antigravity-cli/settings.json` to infer a session's model.
  - Never persist prompt `content`, `thinking`, or tool parameters.
  - Never coalesce `nil` token fields to `0`.
  - Never pool `"agy-statusline"` token or quota metrics with session-grain brain transcript observations.
  - `Options.AGYStatuslinePath` is an internal programmatic seam on `local.Options`; no `cmd/tokenbadger/` CLI flag is wired to it (verified at `2fbb9e7` via `rg -n 'AGYStatuslinePath' cmd/tokenbadger/`, returning zero matches).

---

## Why it's this way

| ID | Ruling |
| :--- | :--- |
| DL-AGY1 | `Total = Input + CacheRead + Output` because multi-turn step arithmetic proves `input_tokens` is net uncached and disjoint from `cache_read_tokens`. |
| DL-AGY2 | `cache_read_containment_unverified` is permanently retired once disjointness is established; do not reintroduce it on metered AGY stores. |
| OQ-AGY1 | Retain `"unknown"` when neither statusline (`conversation_id`) nor in-transcript `Model Selection` names a model; never fall back to mutable `settings.json`. |
| OQ-AGY2 | Keep unmetered session token fields `nil` (non-contributing to token sums) and expose metered coverage via `Unavailable` counts rather than coalescing `nil` to `0`. |

---

## Current values

Verified at `2fbb9e7`. The prose above explains what each of these is for; this table is the only place the exact values live.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Unknown model literal | `"unknown"` | `internal/local` (`unknownModel`) |
| Brain root relative paths | `antigravity-cli/brain`, `antigravity/brain` | `internal/local` (`antigravityBrainRoots`) |
| Transcript candidate preference | `transcript.jsonl`, then `transcript_full.jsonl` | `internal/local` (`brainTranscriptCandidates`) |
| History metadata files | `antigravity-cli/history.jsonl`, `antigravity/history.jsonl` | `internal/local` (`antigravityHistoryWorkspaces`) |
| Reasoning-level suffixes | `High`, `Medium`, `Low` | `internal/local` (`splitReasoningLevel`) |
| Brain transcript observation grain / source kind | `"session"` / `"gemini_antigravity_brain"` | `internal/local` (`scanAntigravityGemini`) |
| Statusline grain / source / provenance | `"agy-statusline"` / `"agy-statusline"` / `"statusline-observed"` | `internal/agy` (`Grain`, `Source`, `Provenance`) |
| `Options.AGYStatuslinePath` default | `""` (disabled) | `internal/local` (`Options`) |
| Transcript line cap (`readLines`) | `8 MiB` (`8 << 20`) | `internal/local` (`maxLine`) |
| Statusline & history `bufio.Scanner` cap | `4 MiB` (`4 * 1024 * 1024`) | `internal/agy` (`BuildModelAttributionIndex`), `internal/local` (`antigravityHistoryWorkspaces`) |
| Confirmed live statusline payload version | AGY `1.5.28` (`model.id`, `conversation_id`, `quota.*`, `context_window.*`) | `internal/agy` (`statuslinePayload`) |
| Warning codes | `source_failure`, `parse_failure`, `missing_identity_or_usage`, `unsupported_store`, `tokens_unavailable` | `internal/local` (`Scan`, `scanAntigravityGemini`) |
