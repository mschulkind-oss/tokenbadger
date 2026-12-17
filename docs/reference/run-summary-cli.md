---
title: "One-shot run summary CLI (`tokenbadger run-summary`)"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: cbc3193
covers:
  - internal/derive/run_summary.go
  - cmd/tokenbadger/run_summary.go
tags: [reference, cli, summary, ppi, pricing, performance, offline]
summary: "As-built reference for tokenbadger run-summary: hermetic offline scanning, schema v1 JSON contract, null_reasons semantics, cache and unpooled TTFT derivations, user-derived PPI pricing, and exit codes."
vantage:
  status-chip: true
---

# One-shot run summary CLI (`tokenbadger run-summary`)

**Status:** Verified 2026-12-17 against `cbc3193`. MEASURED: `go test -race ./internal/derive/ -run '^TestBuildRunSummary'` and `go test -race ./cmd/tokenbadger/ -run '^TestRunSummaryCLI'` pass (exit `0`/`1`/`2`, temp-`HOME` isolation, `--agent agy`, `--ppi-shape*`, `--format text`, and JSON parity with `derive.BuildRunSummary`).

`tokenbadger run-summary` is a hermetic, offline, one-shot CLI subcommand that scans one or more agent home directories and emits a single normalized summary of tokens, canonical cache health, unpooled time-to-first-token (TTFT), and user-derived Personal Pricing Index (`PPI`) rollups. A pure derivation function in `internal/derive` performs all calculations over `local.Result`, while the thin CLI wrapper in `cmd/tokenbadger` handles flag validation, disk reads, and JSON or text rendering without mutating any state on disk or reading host user configuration.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Pure run-summary derivation | `internal/derive` | `RunSummarySchemaVersion`, `RunSummaryOptions`, `RunSummary`, `BuildRunSummary` |
| Hermetic CLI, validation, and rendering | `cmd/tokenbadger` | `runRunSummary`, `printRunSummaryHelp`, `loadPPIShapeFile`, `renderRunSummaryText` |
| Offline local store scanner | `internal/local` | `Scan`, `Options`, `Result` |
| User-derived PPI and unified catalog | `internal/pricing` | `WorkloadShape`, `PPIAnchor`, `UnitPPIAnchor`, `DefaultUnifiedCatalog`, `ResolveCard` |

**Reads with:** [`personal-pricing-index-v2.md`](../design/personal-pricing-index-v2.md) (user-derived `PPI` and model-neutral unit anchor), [`docs/charter.md`](../charter.md) (generic public boundary and non-eval-harness rule), [`performance-analytics.md`](performance-analytics.md) (strict unpooled timing grains), and [`usage-report.md`](usage-report.md) (local store extractors and response identity).

---

## Principles and invariants

- **P1. Generic, public, zero-coupling surface.** `run-summary` knows nothing about any specific benchmark harness, sweep format, or external evaluator. It summarizes any isolated agent home directory using standard TokenBadger concepts.
- **P2. Parity by construction.** Every metric reuses existing `internal/local`, `internal/derive`, and `internal/pricing` primitives (`local.Scan`, `derive.CacheRate`, `derive.BuildTTFTDecomposition`, `derive.PriceRollup`, `pricing.NormalizedRate.Compare`, `pricing.DefaultUnifiedCatalog`). No parallel parser or rate table exists.
- **P3. Zero baked-in personal data.** `run-summary` contains no hardcoded token mixes, anchor models, or default marketplace cards. By default, `PPI` evaluates the run's own observed token mix against the model-neutral unit anchor (`pricing.UnitPPIAnchor`), or uses an explicit `--ppi-shape-file` exported from the user's own ledger.
- **P4. `null` with reason, never fabricated `0`.** Every unmeasured, inapplicable, or uncalibrated field serializes as JSON `null` with an explicit machine-readable entry in `null_reasons`. Zero (`0`) is emitted only when a metric was genuinely measured as zero.
- **P5. Strict grain and hermetism boundaries.** Timing grains are never pooled into one TTFT percentile, and pricing grains are never pooled across mixed observation grains. When `--home` or `--no-default-homes` is passed, `run-summary` reads neither default host homes nor host user configuration (`config.json`), making isolated runs reproducible across machines.
- **P6. Content-free by default.** Only counts, timing, model/provider metadata, and costs are emitted; prompt text, tool payloads, and credentials are never read or serialized.

### Concurrency and zero-write invariant

`tokenbadger run-summary` is strictly read-only. It never calls `config.EnsureUserConfig()`, passes `CacheDir: ""` and `NoDefaults: true` to `local.Scan` after resolving homes once via `sourceHomes`, and writes nothing to disk. Multiple concurrent invocations over disjoint or shared `--home` directories are safe and deterministic.

---

## CLI contract and exit codes

The full flag list and syntax live in `tokenbadger run-summary --help` (`printRunSummaryHelp` in `cmd/tokenbadger`). The flags that define the operational contract are:

- **Home isolation (`--home`, `--no-default-homes`):** `--home` is repeatable and automatically disables default host homes (matching `collect` and `report`). `--no-default-homes` skips default host homes explicitly; combining it with no `--home` scans zero homes and exits `1`.
- **Agent filtering (`--agent`):** Accepts `all` (default) or a single supported store selector (`pi`, `claude`, `claude-projects`, `codex`, `copilot`, `gemini`, `agy`).
- **PPI controls (`--ppi-shape`, `--ppi-shape-file`, `--ppi-anchor`, `--card-version`):** `--ppi-shape` selects `run` (default) or `none`; `--ppi-shape-file` loads a JSON `pricing.WorkloadShape` and is mutually exclusive with `--ppi-shape none`. `--ppi-anchor` overrides the model-neutral unit anchor with an active catalog model resolved at `--as-of`. `--card-version` optionally pins a metered rate card via `pricing.ResolveCard`; when omitted, `derive.PriceRollup` receives a `nil` card so metered rows use `ReportedUSD` when present and `rate_unknown` otherwise, while `PPI` resolves rates from `pricing.DefaultUnifiedCatalog`.
- **Time window and encoding (`--since`, `--as-of`, `--format`):** Inclusive UTC RFC3339 bounds parsed by `parseWindow` (`--as-of` defaults to current UTC time); `--format` selects `json` (default) or `text`.

### `--agent agy` alias

In `internal/local`, Antigravity brain transcripts are scanned under the `gemini` store and emitted with `Agent: "gemini"` and `SourceKind: "gemini_antigravity_brain"`. Passing `--agent agy` instructs `runRunSummary` to scan the `gemini` store and instructs `filterResultForRunSummary` in `internal/derive` to keep only observations with `Agent == "gemini"` and `SourceKind == "gemini_antigravity_brain"`, while clearing `SDKObservations` so unrelated Gemini SDK rows cannot leak into Antigravity TTFT.

> [!WARNING]
> Do not pass `Filter.Agent = "agy"` into `internal/derive` filters. `Filter.matches` compares `Observation.Agent` literally and drops every Antigravity row because their `Agent` field is `"gemini"`.

### Exit codes

| Exit | Condition | Stdout / Stderr |
| :-: | :--- | :--- |
| `0` | At least one additive observation collected (even when non-fatal `warnings[]` exist), or `--help`/`-h` requested. | Valid summary payload (or help text) on stdout; stderr empty. |
| `1` | Zero additive observations collected (empty `--home`, no matching agent or window, or `--no-default-homes` without `--home`). | Valid empty summary payload (with `warnings[]`, `coverage[]`, and `null_reasons`) on stdout; stderr empty. |
| `2` | Invalid flags, unexpected positional arguments, incompatible `--ppi-shape` and `--ppi-shape-file`, unreadable or invalid shape file, malformed or inverted RFC3339 window, unknown `--ppi-anchor` or `--card-version`, catalog/derivation error, or JSON encoding failure. | Diagnostic message on stderr; stdout empty. |

> [!WARNING]
> Exit codes `1` and `2` are intentionally inverted relative to `tokenbadger report` and `tokenbadger collect`. Automation harnesses treat exit `1` as "valid empty run" (still parseable JSON on stdout) and exit `2` as "hard CLI or input error" (stderr only).

---

## Output schema (`schema_version: 1`)

`--format json` writes one indented JSON object (`derive.RunSummary`) to stdout:

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-17T16:45:00Z",
  "scope": {
    "homes": ["/path/to/run-home"],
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

Two serialization invariants hold on every payload:

- **Non-nil slices:** `scope.homes`, `by_model`, `coverage`, and `warnings` always serialize as JSON arrays (`[]`), never `null`.
- **Exact `null_reasons` pairing:** Every dotted key in `null_reasons` corresponds to a field whose value is `null` in the same object (`tokens.*`, `cache.*`, `activity.*`, `pricing.*` at top level and inside each `by_model[]` entry). `pruneNullReasons` and `pruneModelNullReasons` strip any key whose field is present.

---

## Metric derivations and edge cases

### Tokens and cache

- **Additive observation:** A local usage record eligible to enter totals; records marked `ambiguous_identity` are excluded by `derive.additiveRows` so conflicting views are never double-counted.
- **Token sums (`sumRunTokens`):** Sums observed values for each token class across matched additive observations. When zero observations carry a given field, that field is `null` with `no_units_with_field`; when at least one observation records `0`, the sum is `0`.
- **Canonical cache hit rate:** Delegates directly to `derive.CacheRate` (`cached/(input+cached)`). When `CacheRate` returns a `nil` percentage, `cache_hit_pct` is `null` with `CacheHitRate.NullReason` (defaulting to `no_units_with_token_fields`).
- **Cold drops (`countColdDropsUnder5m`):** A **cold drop** is a consecutive pair of additive observations within the same session (grouped by `Session`, fallback `Source`, fallback `"_default"`, stable-sorted by `Time`, skipping zero timestamps) whose inter-turn gap falls within the short warm-cache window and whose second prompt meets the minimum prompt-size floor, yet records zero `cache_read` tokens (matching `derive.AnalyzeCacheLifetimes`). When at least one eligible pair exists, `cold_drops` is the integer count (including `0`); when zero eligible pairs exist, `cold_drops` is `null` with `no_eligible_pairs_under_5m`.

### Activity and unpooled timing

- **Turns (`sumRunTurns`):** Counts `1` per non-session-grain observation. For session-grain observations (`Grain == "session"`), adds `*MeteredResponses` if present, else `*Steps` if present; if any session-grain observation lacks both, `turns` is `null` with `session_grain_turn_count_unavailable`.
- **Tool calls:** `internal/local` does not extract content-free tool-call counts into `local.Observation`. `activity.tool_calls` is always `null` with `not_extracted_by_local_scanner`.
- **Wall time (`computeWallMS`):** Uses `max(Time) - min(Time)` in milliseconds when at least two additive observations have non-zero timestamps and `max > min`. When exactly one observation exists, falls back in order to the first positive duration among `Performance.TurnMS` (rounded), `Performance.DecodeSpanMS` (rounded), `TokStats.E2EMS`, and `TokStats.DurationMS`. Otherwise `wall_ms` is `null` with `insufficient_timestamps`.
- **Unpooled TTFT (`selectUnpooledTTFT`):** A **timing grain** is an observation stratum sharing one measurement boundary (see [`performance-analytics.md`](performance-analytics.md#timing-grains-and-local-ingestion)). `selectUnpooledTTFT` calls `derive.BuildTTFTDecomposition`, selects the single most-populated grain with timed samples via `derive.PickGrain`, and computes `p50` and `p90` strictly within that grain using `collectGrain`, `Filter.matchesSpeedSample`, and `speedPair`. If no valid timed samples exist, `ttft_grain`, `ttft_ms_p50`, and `ttft_ms_p90` are all `null` with `no_timed_observations`.

> [!WARNING]
> `BuildTTFTDecomposition` gates per-cell summary rows on `derive.MinMedianN`. `selectUnpooledTTFT` intentionally uses `BuildTTFTDecomposition` + `PickGrain` only to select the single grain and then aggregates valid samples within that grain via `collectGrain` + `speedPair`, so short runs (fewer than `MinMedianN` turns) still report unpooled TTFT without ever pooling across grains.

### Pricing and user-derived PPI

- **Actual, shadow, and blended USD:** Delegated to `derive.PriceRollup` with `subs = nil` (hermetic mode) and the optional `--card-version` card. Null components propagate `Rollup.ActualNull` and `Rollup.ShadowNull` (defaulting to `not_applicable_by_regime`).

> [!WARNING]
> `derive.PriceRollup` refuses mixed observation grains (for example `request` and `session` rows in the same run) by emitting `mixed_grains_not_pooled`. Do not bypass `PriceRollup` or pool grains; propagate its null reasons unchanged.

- **Catalog rate resolution (`resolveCatalogRate`):** When `--card-version` is set and `pricing.RegimeOf(provider, model)` is metered, PPI prices the model from `pricing.FromCard(*card)`. Otherwise it queries `UnifiedCatalog.Lookup` at `asOf`, filters to entries with `HasEffectiveRates()`, and breaks ties deterministically: exact provider match, then `"standard"` tier, then metered or Bedrock over subscription, then `ID` ascending.
- **Personal Pricing Index (`PPI`):** A user-derived relative cost ratio comparing a model's effective price on a chosen `WorkloadShape` against a reference `PPIAnchor` (see [`personal-pricing-index-v2.md`](../design/personal-pricing-index-v2.md)). Three shape modes govern `ppi_*`:
  - **`run` (default):** Each `by_model[]` entry evaluates its own observed token mix via `NormalizedRate.Compare(shape, anchor)`. At the top level, `ppi_cost_usd` sums every `by_model[]` entry's `ppi_cost_usd` only when every group is priced (otherwise `null` with `unpriced_model_in_run`), and computes `ppi_effective_usd_per_mtok` and `ppi_index` against the aggregate run shape and anchor.
  - **`shape_file` (`--ppi-shape-file`):** Every `by_model[]` entry prices the supplied `WorkloadShape`. At the top level, a single-model run copies that model's `ppi_*`; a multi-model run sets top-level `ppi_*` to `null` with `multi_model_shape_file_ambiguity` while each `by_model[]` entry still reports its exact `ppi_*`.
  - **`none` (`--ppi-shape none`):** Sets `ppi_cost_usd`, `ppi_effective_usd_per_mtok`, and `ppi_index` to `null` with `ppi_disabled` at both top level and per-model.

### Ordering and zero observations

- **`by_model[]` ordering:** Sorted deterministically by `(model, provider, agent)` ascending.
- **Zero observations:** Emits `observations: 0`, `by_model: []`, and `null` for all numeric metrics with `no_observations` (except `activity.tool_calls`, which remains `not_extracted_by_local_scanner`, and `pricing.ppi_*`, which carry `ppi_disabled` when `--ppi-shape none`).

---

## Non-goals

- No background daemon, SQLite ledger mutation, or live network calls (no provider API fetches).
- No eval-harness concepts (`sweep_id`, `task_id`, `seat`, `union_score`) in CLI flags or JSON output.
- No new transcript parsers or tool-call body extraction (`activity.tool_calls` stays `null` with `not_extracted_by_local_scanner`).
- No pooling across distinct timing grains or additive versus non-additive SDK views.

---

## Current values

Verified at `cbc3193`. The prose above explains what each of these is for; this table is the single home for the exact numbers and defaults.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Schema version | `1` | `derive.RunSummarySchemaVersion` (`internal/derive/run_summary.go`) |
| Cache hit denominator | `cached/(input+cached)` | `derive.CacheDenominator` (`internal/derive/cache.go`) |
| Cold-drop warm-cache window | `0 <= deltaSec < 300` (5 minutes) | `countColdDropsUnder5m` (`internal/derive/run_summary.go`) |
| Cold-drop minimum prompt floor | `1024` tokens (`input + cache_read`) | `countColdDropsUnder5m` (`internal/derive/run_summary.go`) |
| Default PPI anchor | `unit-1x-5x-0.05x-1.25x` (`1.0` / `5.0` / `0.05` / `1.25` USD/MTok, `ReferenceIndex = 1.0`) | `pricing.UnitPPIAnchor` (`internal/pricing/ppi.go`) |
| Default `--agent` | `all` | `runRunSummary` (`cmd/tokenbadger/run_summary.go`) |
| Default `--ppi-shape` | `run` | `runRunSummary` (`cmd/tokenbadger/run_summary.go`) |
| Default `--format` | `json` | `runRunSummary` (`cmd/tokenbadger/run_summary.go`) |
| Scan cache directory | `""` (disabled; zero disk writes) | `runRunSummary` (`cmd/tokenbadger/run_summary.go`) |
| Exit codes | `0` (`>= 1` obs or `--help`), `1` (`0` obs), `2` (error) | `runRunSummary` (`cmd/tokenbadger/run_summary.go`) |
