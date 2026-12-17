---
title: "One-Shot Run Summary CLI (`tokenbadger run-summary`)"
date: 2026-12-17
status: accepted
stage: BUILT
next: "Align SEATBENCH-2 with ppi_* and --ppi-shape flags"
depends-on: [personal-pricing-index-v2.md]
tags: [design, cli, summary, ppi, pricing, performance, offline]
summary: "Specifies a generic, offline, one-shot CLI (tokenbadger run-summary --home <dir> --format json) that computes normalized token, cache, unpooled TTFT, and user-derived PPI pricing rollups over an isolated agent home without baked-in personal presets."
vantage:
  status-chip: true
---

# One-Shot Run Summary CLI (`tokenbadger run-summary`)

**Status:** 2026-12-17. Implemented in `internal/derive/run_summary.go` and `cmd/tokenbadger/run_summary.go`. MEASURED: `go test -race -v -run '^TestRunSummaryCLI' ./cmd/tokenbadger/` passes (exit `0`/`1`/`2`, temp-`HOME` isolation, `--agent agy`, `--ppi-shape*`, `--format text`, and JSON parity with `derive.BuildRunSummary`). Depends on [`personal-pricing-index-v2.md`](personal-pricing-index-v2.md) for the `PPI` types and model-neutral unit anchor.

> **In short.** External benchmark and automation harnesses that run coding agents inside isolated `HOME` directories need one offline, content-free CLI command (`tokenbadger run-summary --home <dir> --format json`) that emits normalized tokens, cache health, unpooled timing, and `PPI` pricing rollups from TokenBadger's existing scanner and pricing core.

**Why it matters.** Today, external consumers must chain `tokenbadger collect` and `tokenbadger report --show-cost`, reimplement canonical cache-hit and cold-drop (`Drop<5m`) math, and duplicate rate-card lookups. Every consumer that re-derives these metrics risks silent drift on grain boundaries, `null`-vs-`0` semantics, or rate cards.

**The shape.** A pure derivation function (`derive.BuildRunSummary`) over `local.Scan`, `derive.CacheRate`, `derive.BuildTTFTDecomposition`, `derive.PriceRollup`, and `pricing.DefaultUnifiedCatalog`, wrapped by a thin, hermetic CLI subcommand (`tokenbadger run-summary`) with `--format json|text` and strict `0`/`1`/`2` exit semantics.

**Needs your ruling:** None.

**Reads with:** [`run-summary-cli-plan.md`](run-summary-cli-plan.md) (completed implementation plan, Tasks s1–s2), [`personal-pricing-index-v2.md`](personal-pricing-index-v2.md) (user-derived `PPI` and model-neutral unit anchor), [`docs/charter.md`](../charter.md) (generic public boundary and non-eval-harness rule), and [`docs/reference/performance-analytics.md`](../reference/performance-analytics.md) (strict unpooled timing grains).

---

## 1. Principles and Non-Goals

### Principles

- **P1. Generic, public, zero-coupling surface.** `run-summary` knows nothing about any specific benchmark harness, sweep format, or external evaluator. It summarizes any isolated agent home directory using standard TokenBadger concepts.
- **P2. Parity by construction.** Every metric reuses existing `internal/local`, `internal/derive`, and `internal/pricing` primitives (`local.Scan`, `derive.CacheRate`, `derive.BuildTTFTDecomposition`, `derive.PriceRollup`, `pricing.ComputePPI`, `pricing.DefaultUnifiedCatalog`). No parallel parser or rate table is introduced.
- **P3. Zero baked-in personal data.** `run-summary` contains no hardcoded token mixes, anchor models, or default marketplace cards. By default, `PPI` evaluates the run's own observed token mix against the model-neutral `1:5:0.05:1.25` unit anchor, or uses an explicit `--ppi-shape-file` exported from the user's own ledger.
- **P4. `null` with reason, never fabricated `0`.** Every unmeasured, inapplicable, or uncalibrated field serializes as JSON `null` with an explicit machine-readable entry in `null_reasons`. Zero (`0`) is emitted only when a metric was genuinely measured as zero.
- **P5. Strict grain and hermetism boundaries.** Timing grains are never pooled into one TTFT percentile. When `--home` or `--no-default-homes` is passed, `run-summary` reads neither default host homes nor host user config (`config.json`), making isolated runs reproducible across machines.
- **P6. Content-free by default.** Only counts, timing, model/provider metadata, and costs are emitted; prompt text, tool payloads, and credentials are never read or serialized.

### Non-Goals

- No daemon, SQLite ledger mutation, or live network calls (no provider API fetches).
- No eval-harness concepts (`sweep_id`, `task_id`, `seat`, `union_score`) in flags or JSON output.
- No new transcript parsers or tool-call body extraction in V1 (`tool_calls` emits `null` with `not_extracted_by_local_scanner`).
- No pooling across distinct timing grains or additive vs. non-additive SDK views.

---

## 2. CLI Contract and Exit Codes

```text
tokenbadger run-summary \
  [--home <dir>]... \
  [--no-default-homes] \
  [--agent all|pi|claude|claude-projects|codex|copilot|gemini|agy] \
  [--ppi-shape run|none] \
  [--ppi-shape-file <path>] \
  [--ppi-anchor <model>] \
  [--card-version <ver>] \
  [--since <RFC3339>] \
  [--as-of <RFC3339>] \
  [--format json|text]
```

### Flags and Defaults

| Flag | Default | Semantics |
| :--- | :--- | :--- |
| `--home <dir>` | *(none)* | Repeatable explicit agent home root. Passing at least one `--home` disables default host homes automatically (same rule as `collect` and `report`). |
| `--no-default-homes` | `false` | Explicitly skips default host homes. When set with no `--home`, zero homes are scanned (exit `1`). |
| `--agent` | `all` | Filters scanned stores/observations (`all`, `pi`, `claude`, `claude-projects`, `codex`, `copilot`, `gemini`, `agy`). |
| `--ppi-shape` | `run` | Workload shape mode for `PPI`: `run` (use this run's own observed token mix) or `none` (disable `PPI` fields). |
| `--ppi-shape-file <path>` | *(none)* | Path to a JSON `WorkloadShape` file (for example exported via `tokenbadger pricing shape --role builder`). Cannot be combined with `--ppi-shape none`. |
| `--ppi-anchor <model>` | *(unit card)* | Optional catalog model for `PPI` normalization. Defaults to the model-neutral `1:5:0.05:1.25` unit anchor (`UnitPPIAnchor()`). |
| `--card-version` | *(none)* | Optional metered rate-card override passed to `pricing.ResolveCard`; when omitted, prices resolve via `pricing.DefaultUnifiedCatalog`. |
| `--since` | *(unbounded)* | Inclusive UTC RFC3339 lower bound on observation timestamps. |
| `--as-of` | *(now UTC)* | Inclusive UTC RFC3339 upper bound on observation timestamps. |
| `--format` | `json` | Output encoding: `json` (single JSON object on stdout) or `text` (compact human-readable table on stdout). |

### `--agent agy` Alias

In `internal/local`, Antigravity brain transcripts (`~/.gemini/antigravity-cli/brain` and `~/.gemini/antigravity/brain`) are scanned under the `gemini` base and emitted with `Agent: "gemini"` and `SourceKind: "gemini_antigravity_brain"`. Passing `--agent agy` scans the `gemini` store and filters observations to `SourceKind == "gemini_antigravity_brain"`, isolating Antigravity runs from non-AGY Gemini CLI logs without changing `local.Scan`'s storage layout.

### Exit Codes

| Exit | Condition | Stdout / Stderr |
| :-: | :--- | :--- |
| `0` | At least one additive observation was collected, even when non-fatal `warnings[]` exist. | Valid summary payload on stdout; stderr empty. |
| `1` | Zero additive observations were collected (empty `--home`, no matching agent/window, or `--no-default-homes` without `--home`). | Valid empty summary payload (with `warnings[]`, `coverage[]`, and `null_reasons`) on stdout; stderr empty. |
| `2` | Invalid flags, incompatible `--ppi-shape` and `--ppi-shape-file`, unreadable shape file, malformed RFC3339 timestamp, invalid `--card-version`, or output encoding failure. | Diagnostic message on stderr; nothing on stdout. |

---

## 3. JSON Schema (`schema_version: 1`)

Top-level JSON shape emitted by `--format json`:

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-17T16:45:00Z",
  "scope": {
    "homes": ["/tmp/run-home"],
    "defaults": false,
    "agent": "all",
    "ppi_shape_source": "run",
    "ppi_anchor": "unit-1x-5x-0.05x-1.25x",
    "card_version": null,
    "since": null,
    "as_of": "2026-12-17T16:45:00Z"
  },
  "observations": 12,
  "tokens": {
    "input": 42000,
    "cache_read": 380000,
    "cache_write": 0,
    "output": 9500,
    "reasoning": null,
    "total": 431500
  },
  "cache": {
    "cache_hit_pct": 90.047393,
    "denominator": "cached/(input+cached)",
    "cold_drops": 1,
    "eligible_pairs_under_5m": 11
  },
  "activity": {
    "turns": 12,
    "tool_calls": null,
    "wall_ms": 84210,
    "ttft_grain": "sdk_stream_invocation",
    "ttft_ms_p50": 612.5,
    "ttft_ms_p90": 1420.0
  },
  "pricing": {
    "actual_usd": 0.1423,
    "shadow_usd": null,
    "blended_usd": 0.1423,
    "ppi_anchor": "unit-1x-5x-0.05x-1.25x",
    "ppi_shape_source": "run",
    "ppi_shape": { "input": 42000, "output": 9500, "cache_read": 380000, "cache_write": 0 },
    "ppi_cost_usd": 0.1381,
    "ppi_effective_usd_per_mtok": 0.320046,
    "ppi_index": 1.310
  },
  "by_model": [
    {
      "model": "claude-sonnet-5-5",
      "provider": "anthropic",
      "agent": "claude",
      "observations": 12,
      "tokens": { "input": 42000, "cache_read": 380000, "cache_write": 0, "output": 9500, "reasoning": null, "total": 431500 },
      "cache_hit_pct": 90.047393,
      "cold_drops": 1,
      "turns": 12,
      "actual_usd": 0.1423,
      "shadow_usd": null,
      "blended_usd": 0.1423,
      "ppi_cost_usd": 0.1381,
      "ppi_effective_usd_per_mtok": 0.320046,
      "ppi_index": 1.310,
      "null_reasons": {
        "tokens.reasoning": "no_units_with_field",
        "pricing.shadow_usd": "not_applicable_by_regime"
      }
    }
  ],
  "null_reasons": {
    "tokens.reasoning": "no_units_with_field",
    "activity.tool_calls": "not_extracted_by_local_scanner",
    "pricing.shadow_usd": "not_applicable_by_regime"
  },
  "coverage": [],
  "warnings": []
}
```

Every dotted key in `null_reasons` corresponds to a field whose value is `null` in the same object (`tokens.*`, `cache.*`, `activity.*`, `pricing.*` at top level, and the same field names inside each `by_model[]` entry). Present non-null fields never appear in `null_reasons`.

---

## 4. Metric Definitions and Edge Cases

### 4.1 Tokens and Cache

- **Additive filter:** Only additive observations (`Disposition != "ambiguous_identity"`, matching `derive.additiveRows`) enter token, cache, turn, and pricing rollups.
- **Token sums:** `input`, `cache_read`, `cache_write`, `output`, `reasoning`, and `total` each sum observed values across matched additive observations. When zero observations carry a given token field, that field is `null` with `null_reason: "no_units_with_field"` (never `0`). When at least one observation carries `0`, the sum is `0`.
- **Canonical cache hit rate:** `cache_hit_pct` delegates directly to `derive.CacheRate` (`cached / (input + cached) * 100`). When `derive.CacheRate` returns a nil `Pct`, `cache_hit_pct` is `null` with `CacheHitRate.NullReason` (`"no_units_with_token_fields"` or `"zero_denominator"`).
- **Cold drops (`Drop<5m`):** Consecutive additive observations within the same session (grouped by `Session`, fallback `Source`, fallback `"_default"`, sorted by `Time`) with `0 <= deltaSec < 300` and `curr.Input + curr.CacheRead >= 1024` form the eligible pair set (matching `derive.AnalyzeCacheLifetimes`). A pair is a cold drop when `curr.CacheRead == 0`.
  - When `eligible_pairs_under_5m > 0`, `cold_drops` is the integer count (including `0`).
  - When `eligible_pairs_under_5m == 0`, `cold_drops` is `null` with `null_reason: "no_eligible_pairs_under_5m"`.

### 4.2 Activity and Unpooled Timing

- **Turns (`activity.turns`):** Sums turn counts across additive observations: `1` per request-grain observation; for session-grain observations (`Grain == "session"`), uses `*MeteredResponses` if non-nil, else `*Steps` if non-nil. If any session-grain observation has neither field, `turns` is `null` with `null_reason: "session_grain_turn_count_unavailable"`.
- **Tool calls (`activity.tool_calls`):** `internal/local` does not currently extract content-free tool-call counts into `local.Observation`. In V1, `tool_calls` is always `null` with `null_reason: "not_extracted_by_local_scanner"` so consumers see an honest unmeasured state rather than a misleading `0`.
- **Wall time (`activity.wall_ms`):**
  - If `>= 2` additive observations have non-zero timestamps and `max(Time) > min(Time)`, `wall_ms = max(Time).Sub(min(Time)).Milliseconds()`.
  - Else if a single observation carries positive `Performance.TurnMS` (fallback `Performance.DecodeSpanMS`) or `TokStats.E2EMS` (fallback `TokStats.DurationMS`), `wall_ms` uses that duration in milliseconds (rounded to `int64`).
  - Otherwise `wall_ms` is `null` with `null_reason: "insufficient_timestamps"`.
- **Unpooled TTFT (`activity.ttft_ms_p50`, `activity.ttft_ms_p90`, `activity.ttft_grain`):**
  - Selects the single highest-priority populated timing grain via `derive.PickGrain` and computes `p50` and `p90` strictly within that grain via `derive.BuildTTFTDecomposition` (never pooling across grains).
  - If no timed samples exist in any grain, all three fields are `null` with `null_reason: "no_timed_observations"`.

### 4.3 Pricing and User-Derived PPI

- **Actual, shadow, and blended USD:** Delegated to `derive.PriceRollup` (with nil subscription config in hermetic `--home` mode). Null components copy `pricing.Cost`'s canonical `ActualNull` / `ShadowNull` reason (`"not_applicable_by_regime"`, `"none_by_regime"`, `"rate_unknown"`, `"tokens_unknown"`, `"regime_unknown"`, `"fee_unknown"`, `"period_unknown"`, `"capacity_unknown"`, `"capacity_unknown_for_mix"`).
- **PPI shape selection:**
  - `--ppi-shape run` (default): constructs `WorkloadShape` directly from the run's own additive token sums (`tokens.input`, `tokens.output`, `tokens.cache_read`, `tokens.cache_write`).
  - `--ppi-shape-file <path>`: loads the user-supplied JSON `WorkloadShape` (for example a role-stratified shape exported by `tokenbadger pricing shape --role judge`) and sets `ppi_shape_source = "shape_file"`.
  - `--ppi-shape none`: sets `ppi_cost_usd`, `ppi_effective_usd_per_mtok`, and `ppi_index` to `null` with `"ppi_disabled"`.
- **Separating run cost from shape index:**
  - `actual_usd`, `shadow_usd`, and `blended_usd` always reflect the run's own observed tokens.
  - Inside `by_model[]`, `ppi_cost_usd` prices the chosen `ppi_shape` (either the run's tokens or the external shape file's tokens) under that model's resolved `EffectiveRates.CostForShape`, and `ppi_effective_usd_per_mtok` and `ppi_index` evaluate `NormalizedRate.Compare(ppi_shape, anchor)` on that same shape.
  - At the top level: when `--ppi-shape run` is active, `ppi_cost_usd` is the sum of each model's own observed-token `EffectiveRates.CostForShape` only when every group in `by_model[]` is priced (otherwise `null` with `"unpriced_model_in_run"`), `ppi_effective_usd_per_mtok` is `ppi_cost_usd / total_tokens * 1e6`, and `ppi_index` is `anchor.ReferenceIndex * (ppi_effective_usd_per_mtok / anchor_effective_per_mtok_at_run_shape)`. When `--ppi-shape-file` is active and multiple models ran, top-level `ppi_cost_usd` / `ppi_index` are `null` (`"multi_model_shape_file_ambiguity"`) while each `by_model[]` entry reports its exact `ppi_*` on the stated shape file; if a single model ran, top-level `ppi_*` equals that single model's `ppi_*`.

### 4.4 `by_model[]` Ordering and Degenerate Inputs

- `by_model[]` is sorted deterministically by `(model, provider, agent)` ascending.
- **Zero observations:** `observations: 0`, `by_model: []`, all numeric metrics `null` with `null_reason: "no_observations"` (except `tool_calls` which stays `"not_extracted_by_local_scanner"` and PPI fields if `"ppi_disabled"`), exit code `1`.
- **Concurrency and one-writer rules:** Pure read-only CLI over files on disk; no shared mutable state and no writes to disk. Multiple concurrent `tokenbadger run-summary` invocations over disjoint or shared `--home` directories are safe and deterministic.

---

## 5. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| **Silent divergence between `run-summary` and `report`/`performance`/`cache`.** | `derive.BuildRunSummary` calls `derive.CacheRate`, `derive.BuildTTFTDecomposition`, `derive.PriceRollup`, and `pricing.DefaultUnifiedCatalog` directly; unit tests assert parity on a shared `local.Result` fixture. |
| **Host config or default homes leaking into isolated runs.** | `run-summary` never calls `config.EnsureUserConfig()` and disables default homes whenever `--home` or `--no-default-homes` is given; CLI test verifies isolation with a temp `HOME`. |
| **Unpriced models silently understating `ppi_cost_usd`.** | Top-level `ppi_cost_usd` becomes `null` (`"unpriced_model_in_run"`) if any group in `by_model[]` cannot be priced, while priced models still report their individual costs inside `by_model[]`. |

---

## 6. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | **Dedicated `run-summary` subcommand:** One-shot, offline, hermetic CLI (`--home`, `--no-default-homes`, `--agent`, `--ppi-shape`, `--ppi-shape-file`, `--format json\|text`) rather than overloading `collect` or `report`. | 2026-12-11 | [§2](#2-cli-contract-and-exit-codes) | Yes |
| D2 | **Exit codes `0`/`1`/`2`:** Exit `0` on `>= 1` additive observation (even with non-fatal warnings), `1` on zero observations (still emitting JSON), and `2` on invalid flags or runtime errors. | 2026-12-11 | [§2](#2-cli-contract-and-exit-codes) | Yes |
| D3 | **`--agent agy` alias:** Scan the `gemini` store and filter to `SourceKind == "gemini_antigravity_brain"` without altering `local.Scan` storage layout. | 2026-12-11 | [§2](#2-cli-contract-and-exit-codes) | Yes |
| D4 | **User-derived PPI and model-neutral unit anchor:** Default `--ppi-shape run` uses the run's own tokens, `--ppi-shape-file` accepts user-exported stratified shapes, and `--ppi-anchor` defaults to `UnitPPIAnchor()` (`1:5:0.05:1.25`). Notify `SEATBENCH-2` of the `ppi_*` / `--ppi-shape` naming update before building. | 2026-12-17 | [§2](#2-cli-contract-and-exit-codes), [§4.3](#43-pricing-and-user-derived-ppi) | Yes |
| D5 | **Strict unpooled TTFT and `<5m` cold-drop semantics:** TTFT selects one grain via `derive.PickGrain` + `derive.BuildTTFTDecomposition`; `cold_drops` counts `<300s` same-session pairs with `totalPrompt >= 1024` and `cache_read == 0`, returning `null` when zero eligible pairs exist. | 2026-12-11 | [§4.1](#41-tokens-and-cache), [§4.2](#42-activity-and-unpooled-timing) | Yes |
