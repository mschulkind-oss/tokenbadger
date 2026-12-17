---
title: "Plan: One-Shot Run Summary CLI (`tokenbadger run-summary`)"
date: 2026-12-17
status: accepted
stage: DECIDED
planning-actions: none
next: "After personal-pricing-index-v2.md lands, start Task s1 (derive.BuildRunSummary + parity tests)"
depends-on: [run-summary-cli.md, personal-pricing-index-v2.md]
tags: [plan, cli, summary, ppi, pricing, performance, offline]
summary: "Implementation hand-off for tokenbadger run-summary grounded against commit 7b83bd1: pure derive.BuildRunSummary core (s1) and hermetic CLI + docs (s2)."
vantage:
  status-chip: true
---

# Plan: One-Shot Run Summary CLI (`tokenbadger run-summary`)

**Status:** 2026-12-17. Completed against the tree, written against `7b83bd1`.
**Design:** [`run-summary-cli.md`](run-summary-cli.md).
**Upstream dependency:** [`personal-pricing-index-v2.md`](personal-pricing-index-v2.md) (unbuilt at `7b83bd1`; supplies `PPIAnchor`, `UnitPPIAnchor()`, `ComputePPI()`, and removal of `DefaultCardVersion`).

Precedence: the design doc wins on behavior, the tree wins on fact (cosmetic drift only), and this file is advice and is the first thing to be wrong. Never twist code to match an overtaken plan.

**Stop and report; do not commit** when:
- `personal-pricing-index-v2.md` has not landed (`pricing.UnitPPIAnchor`, `pricing.PPIAnchor`, or `pricing.ComputePPI` is missing from `internal/pricing/`);
- a red test does not fail the way the task predicted;
- a file named by the task is dirty with unrelated work;
- a named symbol is gone;
- the fix needs a file outside the task's fence;
- a gate fails outside the task's scope.

## Map

| Path | Change |
| :--- | :--- |
| `internal/derive/run_summary.go` | new — `RunSummaryOptions`, `RunSummary` schema types, `BuildRunSummary` pure derivation |
| `internal/derive/run_summary_test.go` | new — unit, edge-case, `null_reasons`, and parity tests (`CacheRate`, `PriceRollup`, `BuildTTFTDecomposition`) |
| `cmd/tokenbadger/run_summary.go` | new — `runRunSummary` CLI handler, flag parsing, shape-file loader, `--format json\|text` renderer, usage/help |
| `cmd/tokenbadger/run_summary_test.go` | new — CLI integration tests (hermetic `--home`, exit `0`/`1`/`2`, `--agent agy`, `--ppi-shape*`, parity with core) |
| `cmd/tokenbadger/main.go` | register `run-summary` in `runWithInput` (~`:153`) and add `run-summary` to the usage line (~`:157`) |
| `README.md` | document `tokenbadger run-summary` usage and exit codes |
| `docs/design/run-summary-cli.md` | flip Decision Ledger `Built` column D1–D5 from `No` to `Yes` in Task s2 |

## Reuse

- **Scanning & homes:** `local.Scan` (`internal/local/local.go`), `local.Options` (`internal/local/local.go`), `homes` flag type (`cmd/tokenbadger/main.go`), `includeDefaultHomes` (`cmd/tokenbadger/main.go`), `sourceHomes` and `parseWindow` (`cmd/tokenbadger/requests.go`).
- **Additive filter & cache:** `derive.additiveRows` (`internal/derive/rollup.go`), `derive.CacheRate` and `derive.CacheDenominator` (`internal/derive/cache.go`), `derive.AnalyzeCacheLifetimes` pair rules (`internal/derive/cache_analysis.go`: session key `Session -> Source -> "_default"`, `0 <= deltaSec < 300`, `input + cache_read >= 1024`, drop when `cache_read == 0`).
- **Unpooled TTFT:** `derive.BuildTTFTDecomposition` (`internal/derive/speed_ttft.go`), `derive.PickGrain` and `derive.GrainPopulation` (`internal/derive/constants.go`), same-package helpers `collectGrain`, `Filter.matchesSpeedSample`, and `speedPair` (`internal/derive/speed.go`).
- **Pricing & PPI:** `derive.PriceRollup` (`internal/derive/rollup.go:119`), `pricing.DefaultUnifiedCatalog` (`internal/pricing/unified.go:505`), `pricing.UnifiedCatalog.Lookup` (`internal/pricing/unified.go:552`), `pricing.FromCard` (`internal/pricing/unified.go`), `pricing.ResolveCard` (`internal/pricing/card.go:64`), `pricing.WorkloadShape` (`internal/pricing/mpi.go:70`), plus `pricing.PPIAnchor`, `pricing.UnitPPIAnchor()`, `pricing.ComputePPI()` from `personal-pricing-index-v2.md`.
- **CLI pattern & test fixture:** mirror `cmd/tokenbadger/breakdown.go:16-95` for `flag.NewFlagSet(..., flag.ContinueOnError)` with `fs.SetOutput(io.Discard)` and explicit help/error printing; mirror `breakdownFixture` in `cmd/tokenbadger/breakdown_test.go:17-31` for temp `--home` session JSONL fixtures.

## House style that isn't obvious

- **Pure derivation, effectful CLI:** `internal/derive` never touches disk, clock, or network (`docs/design/run-summary-cli.md` §1 P2/P5; `internal/derive/constants.go:1-2`). Pass `GeneratedAt`, `AsOf`, loaded `*pricing.WorkloadShape`, `*pricing.UnifiedCatalog`, and optional `*pricing.Card` into `BuildRunSummary`.
- **Non-nil JSON slices:** initialize `Scope.Homes`, `ByModel`, `Coverage`, and `Warnings` as empty slices (`[]T{}`), never `nil`, so JSON encodes `[]` rather than `null`.
- **Pointer fields for nullable metrics:** every nullable scalar in `RunSummary` is `*int64`, `*float64`, or `*string`; omit `omitempty` on those metric fields so they serialize as explicit JSON `null` when absent.

## Traps

1. **`personal-pricing-index-v2.md` is unbuilt at `7b83bd1`.** `internal/pricing/mpi.go` still exports `MPIAnchor`/`DefaultMPIAnchor`/`ComputeMPI` and `internal/pricing/card.go:34` still has `DefaultCardVersion`. **Constraint:** do not build `run-summary` against `MPI` symbols or `DefaultCardVersion`; stop if `personal-pricing-index-v2.md` has not landed.
2. **`derive.PriceRollup` refuses mixed grains (`internal/derive/rollup.go`).** When matched observations span more than one `Observation.Grain` (e.g., `request` + `session`), `PriceRollup` sets `ActualNull = "mixed_grains_not_pooled"` and `ShadowNull = "mixed_grains_not_pooled"`. Do not bypass `PriceRollup` or pool grains; propagate its `ActualNull`/`ShadowNull` into `null_reasons`.
3. **`--card-version` empty must pass `card = nil` to `derive.PriceRollup`.** Only call `pricing.ResolveCard(ver)` when `--card-version` is non-empty (exit `2` on unknown card). When empty, pass `nil` so metered rows use `ReportedUSD` when present and `rate_unknown` otherwise, while PPI uses `pricing.DefaultUnifiedCatalog()`.
4. **`BuildTTFTDecomposition` gates per-cell rows on `MinMedianN = 5` (`internal/derive/speed_ttft.go`).** Use `BuildTTFTDecomposition` + `PickGrain` (using `g.Coverage.NTimed`) to pick the single populated grain, then compute `ttft_ms_p50`/`ttft_ms_p90` over all valid timed samples in that single grain via `collectGrain(res, picked)` + `f.matchesSpeedSample` + `speedPair`. This preserves strict unpooled grain selection while still reporting TTFT on short (`< 5` turn) or multi-model runs in one grain.
5. **`--agent agy` is a CLI/derivation alias, not a `local.Scan` store name (`internal/local/local.go:373-376`, `internal/local/antigravity.go:460`).** Pass `Agent: "gemini"` to `local.Scan`, then filter observations to `o.Agent == "gemini" && o.SourceKind == "gemini_antigravity_brain"`. Do not set `derive.Filter.Agent = "agy"` — `Filter.matches` (`internal/derive/rollup.go`) compares `o.Agent != f.Agent` and would drop every AGY row.
6. **Exit codes are inverted from `collect` and differ from `breakdown`.** `0` = `>= 1` additive observation (even with non-fatal `warnings[]`); `1` = `0` additive observations (still writes valid JSON/text payload to stdout, stderr empty); `2` = flag/config/shape/anchor/card/encoding error (writes diagnostic to stderr, nothing to stdout).
7. **`UnifiedCatalog.Lookup` returns multiple rows per model (`internal/pricing/unified.go:552-573`).** Subscription entries may have `EffectiveRates == nil` (`!r.HasEffectiveRates()`). Filter `IsActiveAt(asOf)` and `HasEffectiveRates()`; when `--card-version` is set, prefer `pricing.FromCard(*card)` for metered routes; otherwise prefer exact `(model, provider)` match → `"standard"` tier → metered/bedrock over subscription → deterministic tie-break by `ID` ascending.
8. **Hermeticity and zero writes.** Never call `config.EnsureUserConfig()`. Resolve homes once via `sourceHomes(roots, noDefaults, "")`, then call `local.Scan` with `NoDefaults: true` and `CacheDir: ""` so no default host homes are re-added and no cache files are written.

## Tasks

### Task s1: Core `derive.BuildRunSummary` derivation and parity tests

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `derive.BuildRunSummary` produces `schema_version: 1` `RunSummary` over `local.Result` reusing `derive.CacheRate`, `derive.PriceRollup`, `derive.PickGrain`, `derive.BuildTTFTDecomposition`, and `pricing.UnifiedCatalog`/`pricing.UnitPPIAnchor`, with exact `null_reasons` invariants and deterministic `by_model[]` sorting.
  - **c2:** Unit tests cover parity with `CacheRate`/`PriceRollup`/`BuildTTFTDecomposition`, `<5m` cold drops, `--agent agy` filtering, session-grain turns, wall-time fallback, single-model vs multi-model `--ppi-shape run|none|shape_file`, unpriced model nulling top-level PPI, and zero-observation output.

- **Settled (D3–D5, §3–§4, do not re-open):**
  - Additive filter: exclude `Disposition == "ambiguous_identity"` (`derive.additiveRows`).
  - Tokens: sum observed values; if zero observations carry a field, emit `null` with `"no_units_with_field"` (never `0`).
  - Cache: `cache_hit_pct` delegates to `derive.CacheRate` (`"cached/(input+cached)"`, `NullReason` copied on nil). `cold_drops`: consecutive same-session additive pairs (`Session -> Source -> "_default"`, sorted by `Time`) with `0 <= deltaSec < 300` and `curr.Input + curr.CacheRead >= 1024`; drop when `curr.CacheRead == 0`; `null` with `"no_eligible_pairs_under_5m"` when `eligible_pairs_under_5m == 0`.
  - Activity: `turns` = `1` per non-session observation, `*MeteredResponses` else `*Steps` for `Grain == "session"`, else `null` with `"session_grain_turn_count_unavailable"`; `tool_calls` always `null` with `"not_extracted_by_local_scanner"`; `wall_ms` = `max(Time).Sub(min(Time)).Milliseconds()` if `>= 2` non-zero timestamps with `max > min`, else single-obs `Performance.TurnMS` → `Performance.DecodeSpanMS` → `TokStats.E2EMS` → `TokStats.DurationMS` (positive, rounded `int64`), else `null` with `"insufficient_timestamps"`; unpooled TTFT picks one grain via `PickGrain` + `BuildTTFTDecomposition`, else `null` with `"no_timed_observations"`.
  - Pricing & PPI: `actual_usd`/`shadow_usd`/`blended_usd` delegate to `derive.PriceRollup` (`subs = nil`). `--ppi-shape run` uses run's own additive token sums; `--ppi-shape-file` uses supplied `WorkloadShape` (`ppi_shape_source = "shape_file"`); `--ppi-shape none` sets `ppi_cost_usd`, `ppi_effective_usd_per_mtok`, `ppi_index` to `null` with `"ppi_disabled"`. Top-level `ppi_cost_usd` under `run` is sum of per-model observed-token `EffectiveRates.CostForShape` only if every `by_model[]` group is priced (else `null` with `"unpriced_model_in_run"`). Under `shape_file`, single-model run copies that model's `ppi_*`; multi-model run sets top-level `ppi_*` to `null` with `"multi_model_shape_file_ambiguity"` while each `by_model[]` entry reports its exact `ppi_*`.
  - `by_model[]`: sorted by `(model, provider, agent)` ascending. Zero observations: `observations: 0`, `by_model: []`, numeric metrics `null` with `"no_observations"` (except `activity.tool_calls = "not_extracted_by_local_scanner"` and PPI fields `"ppi_disabled"` if disabled). Present non-null fields never appear in `null_reasons`.

- **Preconditions:**
  - Verify `personal-pricing-index-v2.md` has landed: `rg "func UnitPPIAnchor|func ComputePPI|type PPIAnchor" internal/pricing/` returns matches. If empty, stop and report.
  - `go test ./internal/derive/` passes before edits.

- **Contract signatures (`internal/derive/run_summary.go`):**
  ```go
  const RunSummarySchemaVersion = 1

  type RunSummaryOptions struct {
      Homes          []string
      Defaults       bool
      Agent          string // "all", "pi", "claude", "claude-projects", "codex", "copilot", "gemini", "agy"
      Since          time.Time
      AsOf           time.Time
      GeneratedAt    time.Time
      PPIShapeMode   string                 // "run" | "none" | "shape_file"
      PPIShape       *pricing.WorkloadShape // non-nil when PPIShapeMode == "shape_file"
      PPIAnchor      pricing.PPIAnchor      // defaults to pricing.UnitPPIAnchor() if zero
      Catalog        *pricing.UnifiedCatalog
      Card           *pricing.Card          // nil unless --card-version specified
      CardVersion    *string
  }

  func BuildRunSummary(res local.Result, opts RunSummaryOptions) (RunSummary, error)
  ```

- **Tests first (`internal/derive/run_summary_test.go`):**
  ```go
  package derive

  import (
      "encoding/json"
      "testing"
      "time"

      "github.com/mschulkind-oss/tokenbadger/internal/local"
      "github.com/mschulkind-oss/tokenbadger/internal/pricing"
  )

  func i64p(v int64) *int64 { return &v }

  func TestBuildRunSummaryZeroObservations(t *testing.T) {
      now := time.Date(2026, 12, 17, 16, 45, 0, 0, time.UTC)
      cat, err := pricing.DefaultUnifiedCatalog()
      if err != nil {
          t.Fatal(err)
      }
      got, err := BuildRunSummary(local.Result{}, RunSummaryOptions{
          Homes:        []string{"/empty"},
          Agent:        "all",
          AsOf:         now,
          GeneratedAt:  now,
          PPIShapeMode: "run",
          PPIAnchor:    pricing.UnitPPIAnchor(),
          Catalog:      cat,
      })
      if err != nil {
          t.Fatalf("unexpected error: %v", err)
      }
      if got.SchemaVersion != RunSummarySchemaVersion || got.Observations != 0 {
          t.Fatalf("unexpected header: schema=%d obs=%d", got.SchemaVersion, got.Observations)
      }
      if got.ByModel == nil || len(got.ByModel) != 0 {
          t.Fatalf("expected non-nil empty by_model, got %#v", got.ByModel)
      }
      if got.NullReasons["tokens.input"] != "no_observations" {
          t.Fatalf("want no_observations for tokens.input, got %q", got.NullReasons["tokens.input"])
      }
      if got.NullReasons["activity.tool_calls"] != "not_extracted_by_local_scanner" {
          t.Fatalf("want not_extracted_by_local_scanner, got %q", got.NullReasons["activity.tool_calls"])
      }
      raw, err := json.Marshal(got)
      if err != nil {
          t.Fatal(err)
      }
      var m map[string]any
      if err := json.Unmarshal(raw, &m); err != nil {
          t.Fatal(err)
      }
      if _, ok := m["by_model"].([]any); !ok {
          t.Fatalf("by_model must serialize as [], got %s", raw)
      }
  }

  func TestBuildRunSummaryParityAndColdDrops(t *testing.T) {
      t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
      t1 := t0.Add(60 * time.Second)
      t2 := t1.Add(60 * time.Second)
      tok := func(in, cr, cw, out int64) local.Tokens {
          tot := in + cr + cw + out
          return local.Tokens{
              Input:      local.Token{Value: i64p(in), Fidelity: "observed"},
              CacheRead:  local.Token{Value: i64p(cr), Fidelity: "observed"},
              CacheWrite: local.Token{Value: i64p(cw), Fidelity: "observed"},
              Output:     local.Token{Value: i64p(out), Fidelity: "observed"},
              Total:      local.Token{Value: i64p(tot), Fidelity: "observed"},
          }
      }
      res := local.Result{
          Observations: []local.Observation{
              {Agent: "claude", Model: "claude-sonnet-5-5", Provider: "anthropic", Grain: "request", Session: "s1", Time: t0, Tokens: tok(2000, 0, 0, 500)},
              {Agent: "claude", Model: "claude-sonnet-5-5", Provider: "anthropic", Grain: "request", Session: "s1", Time: t1, Tokens: tok(1000, 4000, 0, 400)},
              {Agent: "claude", Model: "claude-sonnet-5-5", Provider: "anthropic", Grain: "request", Session: "s1", Time: t2, Tokens: tok(2000, 0, 0, 300)},
              {Agent: "claude", Model: "claude-sonnet-5-5", Provider: "anthropic", Grain: "request", Session: "s1", Time: t2, Disposition: "ambiguous_identity", Tokens: tok(9999, 0, 0, 999)},
          },
      }
      cat, err := pricing.DefaultUnifiedCatalog()
      if err != nil {
          t.Fatal(err)
      }
      got, err := BuildRunSummary(res, RunSummaryOptions{
          Agent:        "all",
          AsOf:         t2,
          GeneratedAt:  t2,
          PPIShapeMode: "run",
          PPIAnchor:    pricing.UnitPPIAnchor(),
          Catalog:      cat,
      })
      if err != nil {
          t.Fatal(err)
      }
      if got.Observations != 3 {
          t.Fatalf("want 3 additive observations, got %d", got.Observations)
      }
      wantCache := CacheRate(res, Filter{AsOf: t2})
      if got.Cache.CacheHitPct == nil || *got.Cache.CacheHitPct != *wantCache.Pct {
          t.Fatalf("cache parity mismatch: got=%v want=%v", got.Cache.CacheHitPct, wantCache.Pct)
      }
      if got.Cache.EligiblePairsUnder5m == nil || *got.Cache.EligiblePairsUnder5m != 2 {
          t.Fatalf("want 2 eligible pairs under 5m, got %v", got.Cache.EligiblePairsUnder5m)
      }
      if got.Cache.ColdDrops == nil || *got.Cache.ColdDrops != 1 {
          t.Fatalf("want 1 cold drop, got %v", got.Cache.ColdDrops)
      }
      if got.Activity.WallMS == nil || *got.Activity.WallMS != 120000 {
          t.Fatalf("want wall_ms=120000, got %v", got.Activity.WallMS)
      }
      if _, present := got.NullReasons["tokens.input"]; present {
          t.Fatalf("present field tokens.input must not appear in null_reasons")
      }
      if got.NullReasons["tokens.reasoning"] != "no_units_with_field" {
          t.Fatalf("want no_units_with_field for tokens.reasoning, got %q", got.NullReasons["tokens.reasoning"])
      }
  }
  ```
  Red command: `go test -run TestBuildRunSummary ./internal/derive/` (fails to compile: `BuildRunSummary` undefined).

- **Change:**
  - `internal/derive/run_summary.go` (new): schema structs + pure `BuildRunSummary` + unexported helpers (`sumRunTokens`, `countColdDropsUnder5m`, `computeWallMS`, `selectUnpooledTTFT`, `resolveCatalogRate`, `computeRunPPI`, `pruneNullReasons`).
  - `internal/derive/run_summary_test.go` (new): above tests plus cases for `--agent agy` filtering (`SourceKind == "gemini_antigravity_brain"`), session-grain `turns` (`MeteredResponses`, `Steps`, neither → `null`), single-obs `wall_ms` fallback, `--ppi-shape none`, single-model vs multi-model `shape_file`, unpriced model nulling top-level PPI, mixed-grain `PriceRollup` propagation, and `by_model[]` sort order.

- **Gates:** `go test -race -v -run TestBuildRunSummary ./internal/derive/` and `go test ./internal/derive/`.
- **Fences:** only `internal/derive/run_summary.go` and `internal/derive/run_summary_test.go` (tier-3 rule; do not modify existing `internal/derive/*.go` or `internal/pricing/`).
- **Commit:** `feat(derive): add pure BuildRunSummary derivation with PPI and null_reasons`
- **Report:** red command output, green gate output, and any cosmetic drift against `personal-pricing-index-v2.md` symbol names.

---

### Task s2: Hermetic `tokenbadger run-summary` CLI, integration tests, and docs

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `tokenbadger run-summary` implements all flags in `docs/design/run-summary-cli.md` §2 (`--home`, `--no-default-homes`, `--agent`, `--ppi-shape`, `--ppi-shape-file`, `--ppi-anchor`, `--card-version`, `--since`, `--as-of`, `--format json|text`, `--help`) with hermetic scanning (no `config.EnsureUserConfig()`, `CacheDir: ""`), `--agent agy` alias, and strict `0`/`1`/`2` exit semantics.
  - **c2:** CLI integration tests verify exit `0`/`1`/`2`, temp-`HOME` isolation, `--agent agy`, `--ppi-shape*`, `--format text`, and JSON parity with `derive.BuildRunSummary`; `README.md` and `docs/design/run-summary-cli.md` Decision Ledger are updated.

- **Settled (D1–D4, §2, do not re-open):**
  - Flags & defaults: `--home` (repeatable, disables defaults), `--no-default-homes` (`false`), `--agent` (`all`; valid: `all|pi|claude|claude-projects|codex|copilot|gemini|agy`), `--ppi-shape` (`run`; valid: `run|none`), `--ppi-shape-file` (mutually exclusive with `--ppi-shape none`), `--ppi-anchor` (default `pricing.UnitPPIAnchor()`; unknown catalog model → exit `2`), `--card-version` (default none; unknown → exit `2`), `--since` / `--as-of` (RFC3339 UTC; malformed or inverted → exit `2`), `--format` (`json|text`, default `json`).
  - `--help` / `-h`: prints usage to stdout and exits `0`.
  - Exit codes: `0` when `summary.Observations >= 1` (even with warnings); `1` when `summary.Observations == 0` (valid JSON/text payload on stdout, stderr empty); `2` on flag/validation/file/anchor/card/encoding errors (diagnostic on stderr, stdout empty).
  - Never call `config.EnsureUserConfig()`. Never write to disk.

- **Preconditions:**
  - Task s1 landed; `go test ./internal/derive/` green.
  - `cmd/tokenbadger/main.go` clean at dispatch block (~`:150-160`).

- **Tests first (`cmd/tokenbadger/run_summary_test.go`):**
  ```go
  package main

  import (
      "bytes"
      "encoding/json"
      "os"
      "path/filepath"
      "strings"
      "testing"

      "github.com/mschulkind-oss/tokenbadger/internal/derive"
      "github.com/mschulkind-oss/tokenbadger/internal/provider"
  )

  func TestRunSummaryCLIExitCodesAndHermeticity(t *testing.T) {
      emptyHome := t.TempDir()
      // 1. Empty home -> exit 1 with valid JSON on stdout, empty stderr.
      var out, diag bytes.Buffer
      code := run([]string{"run-summary", "--home", emptyHome, "--format", "json"}, &out, &diag, provider.Reader{})
      if code != 1 {
          t.Fatalf("empty home: want exit 1, got %d (stderr=%q)", code, diag.String())
      }
      if diag.Len() != 0 {
          t.Fatalf("empty home: want empty stderr, got %q", diag.String())
      }
      var emptySummary derive.RunSummary
      if err := json.Unmarshal(out.Bytes(), &emptySummary); err != nil {
          t.Fatalf("empty home stdout invalid JSON: %v\n%s", err, out.String())
      }
      if emptySummary.Observations != 0 || emptySummary.Scope.Defaults {
          t.Fatalf("unexpected empty summary: obs=%d defaults=%v", emptySummary.Observations, emptySummary.Scope.Defaults)
      }

      // 2. Incompatible --ppi-shape none + --ppi-shape-file -> exit 2, empty stdout.
      out.Reset()
      diag.Reset()
      code = run([]string{"run-summary", "--home", emptyHome, "--ppi-shape", "none", "--ppi-shape-file", "/nonexistent.json"}, &out, &diag, provider.Reader{})
      if code != 2 || out.Len() != 0 || diag.Len() == 0 {
          t.Fatalf("bad flags: want exit 2, empty stdout, non-empty stderr; got code=%d out=%q diag=%q", code, out.String(), diag.String())
      }

      // 3. Populated home -> exit 0, valid JSON, zero files written in home.
      root := breakdownFixture(t)
      out.Reset()
      diag.Reset()
      code = run([]string{"run-summary", "--home", root, "--format", "json"}, &out, &diag, provider.Reader{})
      if code != 0 || diag.Len() != 0 {
          t.Fatalf("populated home: want exit 0 and empty stderr, got %d (%q)", code, diag.String())
      }
      var got derive.RunSummary
      if err := json.Unmarshal(out.Bytes(), &got); err != nil {
          t.Fatalf("invalid JSON: %v\n%s", err, out.String())
      }
      if got.Observations != 2 || got.SchemaVersion != derive.RunSummarySchemaVersion {
          t.Fatalf("unexpected summary: obs=%d schema=%d", got.Observations, got.SchemaVersion)
      }

      // 4. --help -> exit 0 on stdout.
      out.Reset()
      diag.Reset()
      code = run([]string{"run-summary", "--help"}, &out, &diag, provider.Reader{})
      if code != 0 || !strings.Contains(out.String(), "usage: tokenbadger run-summary") {
          t.Fatalf("--help: code=%d out=%q", code, out.String())
      }
  }

  func TestRunSummaryCLIShapeFileAndTextFormat(t *testing.T) {
      root := breakdownFixture(t)
      shapePath := filepath.Join(t.TempDir(), "shape.json")
      if err := os.WriteFile(shapePath, []byte(`{"input":10000,"output":2000,"cache_read":80000,"cache_write":0}`), 0600); err != nil {
          t.Fatal(err)
      }
      var out, diag bytes.Buffer
      code := run([]string{"run-summary", "--home", root, "--ppi-shape-file", shapePath, "--format", "text"}, &out, &diag, provider.Reader{})
      if code != 0 || diag.Len() != 0 || !strings.Contains(out.String(), "Observations:") {
          t.Fatalf("text format failed: code=%d out=%q diag=%q", code, out.String(), diag.String())
      }
  }
  ```
  Red command: `go test -run TestRunSummaryCLI ./cmd/tokenbadger/` (fails: `run-summary` falls through to usage in `runWithInput` in `cmd/tokenbadger/main.go`, returning exit `1` with stderr usage).

- **Change:**
  - `cmd/tokenbadger/run_summary.go` (new): `printRunSummaryHelp`, `runRunSummary`, `loadPPIShapeFile` (validates JSON + `TotalTokens() > 0` + non-negative counts), `resolvePPIAnchor` (empty → `pricing.UnitPPIAnchor()`, else lookup active catalog model with `HasEffectiveRates()` and set `ReferenceIndex` per `personal-pricing-index-v2.md` §3), `renderRunSummaryText`.
  - `cmd/tokenbadger/main.go`: add `if len(args) > 0 && args[0] == "run-summary" { return runRunSummary(args[1:], out, diag) }` near `:153` and append `| run-summary` to the usage line at `:157`.
  - `cmd/tokenbadger/run_summary_test.go` (new): above tests plus `--no-default-homes` with no `--home` (exit `1`), `--agent agy` filtering, invalid `--card-version` / `--ppi-anchor` / `--since` / `--as-of` / malformed shape file (exit `2`), and CLI↔`derive.BuildRunSummary` parity test.
  - `README.md`: add a concise `tokenbadger run-summary` section with flags and exit codes.
  - `docs/design/run-summary-cli.md`: mark Decision Ledger D1–D5 `Built` as `Yes`, update frontmatter `stage: BUILT`, and record a `MEASURED:` clause on the `**Status:**` line.

- **Gates:**
  - `go test -race -v -run TestRunSummaryCLI ./cmd/tokenbadger/`
  - `go test ./internal/derive/ ./cmd/tokenbadger/`
  - `just check-ci` (full format, vet, staticcheck, Go + Python + frontend tests)
  - Manual smoke: `go run ./cmd/tokenbadger run-summary --help` and `go run ./cmd/tokenbadger run-summary --no-default-homes --format json` (verify exit `1` and valid JSON).
- **Fences:** only `cmd/tokenbadger/run_summary.go`, `cmd/tokenbadger/run_summary_test.go`, `cmd/tokenbadger/main.go`, `README.md`, and `docs/design/run-summary-cli.md` (tier-3 rule; do not touch `internal/local/`, `internal/pricing/`, or `internal/ledger/`).
- **Commit:** `feat(cli): add hermetic tokenbadger run-summary subcommand`
- **Report:** red command output, green gate output (`go test` and `just check-ci`), manual smoke output, and any tree drift encountered.

## Ships with

- **Tests by level and case:**
  - Unit (`internal/derive/run_summary_test.go`): zero observations, parity with `CacheRate`/`PriceRollup`/`BuildTTFTDecomposition`, `<5m` cold drops (eligible pairs `0` vs `>0`), `turns` for request vs session grain (missing both → `null`), `wall_ms` multi-obs vs single-obs fallback vs `null`, unpooled TTFT grain selection, `--agent agy` `SourceKind` filter, `--ppi-shape run|none|shape_file` (single-model vs multi-model), unpriced model nulling top-level PPI, mixed-grain `PriceRollup`, `by_model[]` sort order, `null_reasons` invariant (no present field listed).
  - Integration (`cmd/tokenbadger/run_summary_test.go`): exit `0`/`1`/`2`, temp-`HOME` hermeticity (no host config read, no files written), `--no-default-homes`, `--agent agy`, `--ppi-shape-file`, `--ppi-anchor`, `--card-version`, `--format json|text`, `--help`, CLI↔core JSON parity.
- **Docs updated / checked:**
  - Update `README.md` (document `run-summary` flags, examples, exit codes) and `docs/design/run-summary-cli.md` (Decision Ledger `Built: Yes`, `stage: BUILT`).
  - Checked overlapping reference docs at `7b83bd1`: `docs/reference/usage-report.md` (scoped specifically to `tokenbadger report`), `docs/reference/performance-analytics.md` (timing grain boundaries remain unchanged), and `docs/reference/personal-pricing-index.md` (owned by `personal-pricing-index-v2.md`) — no false "only" claims created by adding `run-summary`.
- **CLI surface:** `cmd/tokenbadger/main.go` (`runWithInput` root usage string), `run-summary --help` output, exit codes `0`/`1`/`2`.
- **Norms enforced mechanically:** `just check-ci` (gofmt, go vet, staticcheck, unit/CLI tests).
- **Cheap and yours:** exact column layout of `--format text` (compact key-value + `by_model` table via `text/tabwriter`), internal helper decomposition inside `internal/derive/run_summary.go`, and tie-break order among equal-tier catalog entries for the same `(model, provider)` as long as it is deterministic by `ID`.
- **Stop and ask:** if `personal-pricing-index-v2.md` changed `WorkloadShape` JSON field names or `NormalizedRate.Compare` return fields in a way that conflicts with `docs/design/run-summary-cli.md` §3.

## Don't

- Don't call `config.EnsureUserConfig()` or read `config.json` — `run-summary` must be hermetic across machines (P5).
- Don't pool timing grains or pricing grains — always delegate to `PickGrain` + `BuildTTFTDecomposition` and `derive.PriceRollup` (P2, P5).
- Don't emit `0` for unmeasured, inapplicable, or unpriced fields — emit `null` with a matching `null_reasons` key (P4).
- Don't bake in personal token mixes, `sol-6.1`, `streamlake-floor@2026-10-21`, or `MPI` identifiers (P3).
- Don't add eval-harness flags (`--sweep-id`, `--task-id`, `--seat`) or tool-call extraction in V1 (Non-Goals).

## Blockers

- **Upstream code dependency:** [`personal-pricing-index-v2.md`](personal-pricing-index-v2.md) must land before Task s1 starts (`UnitPPIAnchor`, `PPIAnchor`, `ComputePPI`, removal of `DefaultCardVersion`).
- **External coordination (non-blocking for code):** notify `SEATBENCH-2` of the `ppi_*` / `--ppi-shape` flag naming per [`run-summary-cli.md` D4](run-summary-cli.md#6-decision-ledger).
