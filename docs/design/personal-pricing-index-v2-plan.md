---
title: "Plan: User-Derived Personal Pricing Index (PPI) and Stratified Workload Shapes"
date: 2026-12-17
status: accepted
stage: DECIDED
planning-actions: none
next: "Execute Task s1 (stratified ledger workload-shape query in internal/ledger/workload_shape.go)"
depends-on: [personal-pricing-index-v2.md]
---

# Plan: User-Derived Personal Pricing Index (PPI) and Stratified Workload Shapes

**Status:** 2026-12-17. Completed against the tree, written against `efaf440`.
**Design:** [`personal-pricing-index-v2.md`](personal-pricing-index-v2.md).
Precedence: the design wins on behavior, the tree wins on fact (cosmetic drift only), this file is advice and is the first thing to be wrong.

**Stop and report; do not commit** when:
- a failing test does not fail the way the task predicted;
- a named file is dirty with someone else's work;
- a named symbol is gone;
- the fix needs a file outside the task's fence;
- a gate fails outside the task's scope.

## Map

| Path | Change |
| :--- | :--- |
| `internal/ledger/workload_shape.go` | **new** — `WorkloadShapeQuery`, `WorkloadShapeCounts`, `(*Reader).WorkloadShape` read-only query over `facts JOIN runs` |
| `internal/ledger/workload_shape_test.go` | **new** — unit tests for time/role/model/harness/workspace filters, `runs.agent_type` role matching, non-double-counted `cw_unsplit`, and empty slices |
| `internal/pricing/ppi.go` | **new (replaces `internal/pricing/mpi.go`)** — `PPIAnchor`, `UnitPPIAnchor()`, `ComputePPI`, `WorkloadShape.Validate()`; removes `DefaultWorkhorseShape`, `DefaultCorpusShape`, `DefaultMPIAnchor`, `MPIAnchor`, `ComputeMPI` |
| `internal/pricing/mpi.go` | **delete** (replaced by `internal/pricing/ppi.go`) |
| `internal/pricing/ppi_test.go` | **new (replaces `internal/pricing/mpi_test.go`)** — unit tests for `UnitPPIAnchor` collinearity, non-collinear rates, `ComputePPI`, and invalid inputs using inline test fixtures only |
| `internal/pricing/mpi_test.go` | **delete** (replaced by `internal/pricing/ppi_test.go`) |
| `internal/pricing/unified.go` | rename `NormalizedComparison.MPI` (`json:"mpi"`) → `PPI` (`json:"ppi_index"`), `FromMPIRateCard` → `FromPPIRateCard`, `Compare`/`CompareAll` take `PPIAnchor`; add `(*UnifiedCatalog).ResolveAnchor` and `(*UnifiedCatalog).ResolveMeteredRate` |
| `internal/pricing/unified_test.go` | rewrite to `PPI`, `UnitPPIAnchor()`, inline fixture shapes, and add `ResolveAnchor` / `ResolveMeteredRate` tests |
| `internal/pricing/card.go` | remove `DefaultCardVersion = "streamlake-floor@2026-10-21"`; make `ResolveCard("")` return an error; add `ResolveOptionalCard(version string) (*Card, error)` and nil-safe `CardVersion(card *Card) string` |
| `internal/pricing/price.go` | when `card == nil` on metered/marketplace rows without `ReportedUSD`, resolve active rates from embedded `UnifiedCatalog` via `ResolveMeteredRate` (preserving the nil-token `ReasonTokensUnknown` guard); return `ActualNull = ReasonRateUnknown` when unmapped |
| `internal/pricing/cards_test.go` | rewrite `TestResolveCardDefaultAndBogus` for explicit empty-version refusal, `ResolveOptionalCard`, and `CardVersion(nil)` |
| `internal/pricing/price_test.go` | add catalog-fallback pricing test (`card == nil` on known catalog model vs unknown model `rate_unknown` vs missing tokens `tokens_unknown`) |
| `internal/pricing/counterfactual_test.go` | replace `DefaultWorkhorseShape()` call (`~counterfactual_test.go:67`) with inline test fixture shape |
| `internal/provider/endpoints.go` | delete hardcoded `ComputeMPI` (`~endpoints.go:81`); rename `EndpointInfo.MPI` (`json:"mpi"`) → `PPI *float64` (`json:"ppi_index,omitempty"`); add `ComputeEndpointPPI` + `ApplyEndpointPPI` delegating to `pricing.ComputePPI`; sort by `PromptMtok` when `PPI == nil`; update `DetectEndpointEvents` summaries |
| `internal/provider/endpoints_test.go` | rewrite `TestComputeMPI` → `TestComputeEndpointPPI` using `pricing.UnitPPIAnchor()` and inline fixture shape |
| `cmd/tokenbadger/pricing.go` | remove `--shape workhorse\|corpus`; default `pricing index` to active profile ledger via `Reader.WorkloadShape`; add `--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`, `--shape-file`, `--anchor`; emit `ppi_anchor`, `ppi_shape`, `shape_source`, `filters`; add `pricing shape` subcommand; rename table column `MPI` → `PPI` |
| `cmd/tokenbadger/pricing_test.go` | rewrite `pricing index` tests for ledger/shape-file/unit-anchor/custom-anchor/empty-slice/exit-2 validation and add `pricing shape` round-trip tests |
| `cmd/tokenbadger/openrouter_endpoints.go` | update `MPI` labels/headers to `PPI` and format nil `*float64` `PPI` as `-`/`n/a` in both watch-mode logs (`~146-147`, `~178-185`, guarding `len(endpoints) > 0`) and `renderEndpointsTable` (`~191-215`) |
| `cmd/tokenbadger/main.go` | remove `(default streamlake-floor@2026-10-21)` from `--card-version` help text (`~main.go:178`) |
| `cmd/tokenbadger/{brief,brief_web,cache,cache_web,coordination,coordination_web,costs_web,models,models_web,projects,projects_web,session,session_web,web}.go` | switch `pricing.ResolveCard(v)` → `pricing.ResolveOptionalCard(v)`, pass `card` directly (not `&card`), and replace `card.Version` with `pricing.CardVersion(card)` |
| `internal/derive/{report,breakdown,compare,models}.go` | switch `pricing.ResolveCard(v)` → `pricing.ResolveOptionalCard(v)` (`&card` → `card`, `card.Version` → `pricing.CardVersion(card)`); in `CounterfactualsFromObservations` (`models.go:1414`), leave `resolvedBase` zero-valued when `baseCard == nil` |
| `internal/derive/{brief_test,rollup_test,models_test}.go`, `internal/serve/envelope_test.go`, `cmd/tokenbadger/compare_test.go` | replace removed `pricing.DefaultCardVersion` / `ResolveCard("")` in test fixtures with explicit `"streamlake-floor@2026-10-21"` (or `ResolveOptionalCard("")` in `compare_test.go:86`), and verify `CounterfactualsFromObservations` with `baseCard == nil` |
| `cmd/tokenbadger/{brief_web_test,cache_web_test,cache_test,models_web_test,projects_web_test,costs_web_test,projects_delete_test}.go` | rewrite assertions that assumed a silent default `streamlake-floor@2026-10-21` card on omitted `card_version`: assert empty `RateCardVersion`/`rate_unknown` when omitted and pass explicit `card_version=streamlake-floor@2026-10-21` where testing pinned-card arithmetic or parity |
| `docs/reference/personal-pricing-index.md` | add v2 status note distinguishing public `PPI` (unit anchor, user-derived shapes) from the historical November 2026 `MPI` tables |

## Reuse

- `(*ledger.Reader).begin(ctx)` (`internal/ledger/read.go:192`) and `ledgerPair(t)` (`internal/ledger/read_test.go:27`) — mirror `(*Reader).UsageRows` (`internal/ledger/read_usage.go:56`) for read-only snapshot transaction handling (`readErr` error wrapping) and test setup in `WorkloadShape`.
- `ledgertest.WriteClaudeTree` (`internal/ledger/ledgertest/ledgertest.go`) and the profile+ledger test harness in `cmd/tokenbadger/pricing_test.go:169-217` — reuse for CLI `pricing index` and `pricing shape` integration tests.
- `parsePricingAsOf` (`cmd/tokenbadger/pricing.go:250`) — reuse for `--since` and `--until` RFC3339/date parsing.
- `config.Load(profileSpec)` (`internal/config/profile.go:254`) — empty `profileSpec` already resolves the active/default profile via `ResolveProfile("")`; do not add separate default-profile plumbing.
- `pricing.DefaultUnifiedCatalog()` (`internal/pricing/unified.go:505`) — pure over embedded `bedrockspend.Catalog`, `quotaweights.Embedded()`, and pinned `Card`s; safe to cache once via `sync.Once` inside `internal/pricing` for `Price()` catalog fallback.
- `internal/provider` does not create an import cycle with `internal/pricing` (`internal/pricing` imports only stdlib, `bedrockspend`, and `internal/ledger/quotaweights`).

## Traps

- **Cache-write double-counting in `facts` (`internal/ledger/read.go:114`).** A `facts` row may populate both `cw5m`/`cw1h` AND `cw_unsplit`. **Constraint:** sum cache writes as `coalesce(sum(cw5m), 0) + coalesce(sum(cw1h), 0) + coalesce(sum(CASE WHEN cw5m IS NULL AND cw1h IS NULL THEN cw_unsplit END), 0)`, never `cw5m + cw1h + cw_unsplit`.
- **`facts.role` only holds `'main'` or `'subagent'` (`internal/ledger/schema.sql:47,100`).** Role names like `judge`, `builder`, `designer`, or `general` live in `runs.agent_type` (`schema.sql:54`). Joining `facts f JOIN runs r ON r.id = f.run_id` (`facts.run_id` is `NOT NULL REFERENCES runs(id)`) and filtering `(f.role = ? OR coalesce(r.agent_type, '') = ?)` handles both structural and named roles without row multiplication.
- **Hidden `ComputeMPI` in `internal/provider/endpoints.go:81`.** `internal/provider/endpoints.go` duplicates a hardcoded November 2026 mix (`outIn = 0.178`, `crIn = 48.3`) and `sol-6.1` `$2/$10/$0.10` anchor outside `internal/pricing`. Deleting only `internal/pricing/mpi.go` leaves personal constants in the binary.
- **Multi-route rows in `engines/bedrock-spend/catalog.json`.** A model like `openai.gpt-6.1-sol` has multiple active rows (`global`, `us_geo`, `mantle_commercial_regional`) and multiple effective date ranges. Both `ResolveAnchor` and `ResolveMeteredRate` must filter to active `RegimeMetered` rows and break ties deterministically (prefer `route == "global"` and `tier == "standard"`, then lowest `ID`).
- **Nil `*pricing.Card` dereferences across 19 call sites.** `ResolveCard` returned a value `Card`, while `ResolveOptionalCard` returns `(*Card, error)` (which is `nil, nil` when `version == ""`). Switching callers without replacing `&card` → `card` and ~30 unconditional `card.Version` dereferences → `pricing.CardVersion(card)` causes nil-pointer panics whenever `--card-version` is omitted.
- **Synthetic `m1`/`m2` and `deepseek-floor` rows in `cmd/tokenbadger` web/CLI tests.** `localfixture.PricedResult()` (wrapping `Result()` in `internal/localfixture/fixture.go:37-46`) contains synthetic `m1`/`openrouter` and `m2`/`direct` rows without `ActualUSD`, and `cache_web_test.go`/`models_web_test.go` add synthetic `deepseek-floor`/`streamlake` rows. None exist in `engines/bedrock-spend/catalog.json`, so omitting `card_version` yields `RateCardVersion == ""` and `ActualNull == ReasonRateUnknown` on those rows. All seven affected `cmd/tokenbadger` test files are listed with exact rewrites in Task s3.
- **`CounterfactualsFromObservations` (`internal/derive/models.go:1414`).** Replacing `pricing.ResolveCard("")` with `pricing.ResolveOptionalCard("")` returns `(nil, nil)` and panics on `c.ToCandidateCard()`. Removing that `else if` branch leaves `resolvedBase` as zero-valued `CandidateCard{}` (all rate pointers `nil`), which `CompareCounterfactuals` already handles safely by returning `NullReason = ReasonRateUnknown` for the baseline while still pricing every candidate card.
- **`TestCardValuesMatchReference` (`internal/pricing/cards_test.go:30`).** This test verifies every `CardVersions()` entry against `docs/reference/rate-cards.md`; keep explicit `ResolveCard("streamlake-floor@2026-10-21")` working for callers that explicitly pass `--card-version`, and only remove the silent empty-string fallback.
- **Stale `streamlake-floor` string in `cmd/tokenbadger/web.go:1301`.** That line is a hardcoded credits-plan display stub unrelated to `ResolveCard`; do not conflate it with `DefaultCardVersion` (out of scope for this plan).

## Tasks

### Task s1: Stratified ledger workload-shape query

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `(*ledger.Reader).WorkloadShape(ctx, q)` executes a read-only SQLite query over `facts JOIN runs` supporting `Since`, `Until`, `Role` (matching `facts.role` or `runs.agent_type`), `Model`, `Harness`, and `Workspace` filters without double-counting `cw_unsplit`.

- **Settled (D4, §5, do not re-open):**
  - Read-only query over `facts` with composable `WHERE` filters (`since`, `until`, `role`, `model`, `harness`, `workspace`); zero writes to `ledger.sqlite`.
  - No hardcoded role list (`judge`, `builder`, `designer`, etc.); any string passed to `Role` filters directly.
  - Undated facts (`at_ms IS NULL`) are excluded when `Since` or `Until` is set, and included when both bounds are nil.
- **Preconditions:** `go test ./internal/ledger` is green at `efaf440`. Stop and report if `facts` or `runs` schema differs from `internal/ledger/schema.sql:42-132`.
- **Tests first:** Create `internal/ledger/workload_shape_test.go` with the full test below, then run `go test -run TestWorkloadShape ./internal/ledger` (red — `WorkloadShapeQuery` / `WorkloadShape` undefined).

```go
package ledger

import (
	"context"
	"testing"
	"time"
)

func TestWorkloadShapeFiltersAndCacheWriteSum(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, harness, session_id, agent_id, role, workspace, agent_type) VALUES
			(1, 'claude', 's1', '',   'main',     '/ws/a', NULL),
			(2, 'claude', 's1', 'a1', 'subagent', '/ws/a', 'judge'),
			(3, 'pi',     's2', '',   'main',     '/ws/b', NULL);
		INSERT INTO facts (harness, response_id, run_id, workspace, role, at_ms, model, wire_model,
			input, output, cache_read, cw5m, cw1h, cw_unsplit, priced, catalog_revision) VALUES
			('claude', 'r1', 1, '/ws/a', 'main',     ?, 'claude-sonnet-5-5', 'claude-sonnet-5-5', 100, 20, 1000, 50, 10, 60, 1, 'rev1'),
			('claude', 'r2', 2, '/ws/a', 'subagent', ?, 'claude-opus-5-5',   'claude-opus-5-5',   200, 40, 2000, NULL, NULL, 75, 1, 'rev1'),
			('pi',     'r3', 3, '/ws/b', 'main',     ?, 'openai.gpt-6.1-sol','openai.gpt-6.1-sol',300, 60, 3000, 0, 0, 999, 1, 'rev1');
	`, t1.UnixMilli(), t2.UnixMilli(), t2.UnixMilli())
	if err != nil {
		t.Fatalf("seed facts: %v", err)
	}

	// Unfiltered: r1 cw=50+10 (cw_unsplit=60 NOT double-counted), r2 cw=75 (unsplit only), r3 cw=0 (cw5m/cw1h non-null).
	all, err := r.WorkloadShape(ctx, WorkloadShapeQuery{})
	if err != nil {
		t.Fatalf("WorkloadShape all: %v", err)
	}
	if all.Input != 600 || all.Output != 120 || all.CacheRead != 6000 || all.CacheWrite != 135 || all.MatchedFacts != 3 {
		t.Fatalf("all = %+v, want in=600 out=120 cr=6000 cw=135 n=3", all)
	}

	// Filter by runs.agent_type ("judge")
	judge, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Role: "judge"})
	if err != nil {
		t.Fatalf("WorkloadShape role=judge: %v", err)
	}
	if judge.Input != 200 || judge.CacheWrite != 75 || judge.MatchedFacts != 1 {
		t.Fatalf("judge = %+v, want in=200 cw=75 n=1", judge)
	}

	// Filter by structural role + workspace + time window
	since := t2
	sliced, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Since: &since, Role: "main", Harness: "pi", Workspace: "/ws/b", Model: "openai.gpt-6.1-sol"})
	if err != nil {
		t.Fatalf("WorkloadShape sliced: %v", err)
	}
	if sliced.Input != 300 || sliced.Output != 60 || sliced.CacheRead != 3000 || sliced.CacheWrite != 0 || sliced.MatchedFacts != 1 {
		t.Fatalf("sliced = %+v, want in=300 out=60 cr=3000 cw=0 n=1", sliced)
	}

	// Empty slice returns zero counts, no error
	empty, err := r.WorkloadShape(ctx, WorkloadShapeQuery{Role: "nonexistent"})
	if err != nil {
		t.Fatalf("WorkloadShape empty: %v", err)
	}
	if empty.MatchedFacts != 0 || empty.Input != 0 || empty.Output != 0 || empty.CacheRead != 0 || empty.CacheWrite != 0 {
		t.Fatalf("empty = %+v, want all zeros", empty)
	}
}
```

- **Change:** Create `internal/ledger/workload_shape.go` defining:
  - `type WorkloadShapeQuery struct { Since, Until *time.Time; Role, Model, Harness, Workspace string }`
  - `type WorkloadShapeCounts struct { Input, Output, CacheRead, CacheWrite, MatchedFacts int64 }`
  - `func (r *Reader) WorkloadShape(ctx context.Context, q WorkloadShapeQuery) (WorkloadShapeCounts, error)` using `r.begin(ctx)`, `FROM facts f JOIN runs r ON r.id = f.run_id`, half-open `[Since, Until)` in Unix milliseconds (`f.at_ms >= ?`, `f.at_ms < ?`), exact matches on `f.model`, `f.harness`, `f.workspace`, and `(f.role = ? OR coalesce(r.agent_type, '') = ?)` for `q.Role`.
  - Keep `internal/ledger` free of any import of `internal/pricing` (advice: preserves one-way dependency direction).
- **Gates:** `go test -run TestWorkloadShape ./internal/ledger` and `go test ./internal/ledger/...`.
- **Fences:** Tier-3 fence: touch only `internal/ledger/workload_shape.go` and `internal/ledger/workload_shape_test.go`. Do not alter `schema.sql` or existing `Reader` methods.
- **Commit:** `feat(ledger): add stratified read-only workload shape query`
- **Report:** red test output, green `go test ./internal/ledger/...` output, and any schema drift noticed.

---

### Task s2: Core PPI API, unit anchor, stratified `pricing index`/`pricing shape` CLI, and OpenRouter PPI

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/pricing` exposes `PPIAnchor`, `UnitPPIAnchor()` (`$1/$5/$0.05/$1.25`, `ReferenceIndex = 1.0`, `ModelKey = "unit-1x-5x-0.05x-1.25x"`), `ComputePPI`, `NormalizedComparison.PPI` (`json:"ppi_index"`), `FromPPIRateCard`, and `(*UnifiedCatalog).ResolveAnchor`; `DefaultWorkhorseShape`, `DefaultCorpusShape`, `DefaultMPIAnchor`, `MPIAnchor`, `ComputeMPI`, and `sol-6.1` are removed from production Go code.
  - **c2:** `tokenbadger pricing index` derives its `WorkloadShape` from the active profile's `ledger.sqlite` (with `--profile`, `--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`), or from `--shape-file <path>` (mutually exclusive with ledger filters), supports `--anchor <model>`, echoes provenance in JSON (`shape_source`, `filters`, `ppi_shape`, `ppi_anchor`), and exits `1` on empty ledger slice / unknown anchor and `2` on `--shape-file` mutual-exclusion violations, invalid `--shape-file` JSON, or non-positive token sum.
  - **c3:** `tokenbadger pricing shape` accepts the same ledger filter flags and emits a JSON `WorkloadShape` accepted by `tokenbadger pricing index --shape-file`.
  - **c4:** `internal/provider/endpoints.go` and `cmd/tokenbadger/openrouter_endpoints.go` replace hardcoded `ComputeMPI` / `MPI` with `PPI` (`ComputeEndpointPPI` delegating to `pricing.ComputePPI`), formatting nil `*float64` `PPI` safely in both watch-mode logs and the table.

- **Settled (D1, D2, D3, D4, §1–§6, do not re-open):**
  - `UnitPPIAnchor()`: `ModelKey: "unit-1x-5x-0.05x-1.25x"`, `ReferenceIndex: 1.0`, `InputPerM: 1.0`, `OutputPerM: 5.0`, `CacheReadPerM: 0.05`, `CacheWritePerM: &1.25`.
  - Any model priced at `1 : 5 : 0.05 : 1.25` lands on its exact list input price (`$2.00` input → `PPI = 2.00`, `$4.00` input → `PPI = 4.00`) on any positive `WorkloadShape`.
  - `--shape-file <path>` is mutually exclusive with `--profile`, `--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace` (exit `2`).
  - Empty ledger slice exits `1` with `"pricing index: no ledger facts match the requested slice"` (naming active profile and filters); invalid JSON or non-positive `TotalTokens()` in `--shape-file` exits `2`; unknown `--anchor` exits `1` listing available catalog models or suggesting the default unit anchor.
  - Neither `pricing index` nor `pricing shape` writes to `ledger.sqlite`, `config.json`, or any cache file.
- **Preconditions:** Task s1 landed; `go test ./internal/pricing ./internal/provider ./cmd/tokenbadger` green before edits.
- **Tests first:**
  1. Create `internal/pricing/ppi_test.go` with the full test below and run `go test -run 'TestUnitPPIAnchor|TestResolveAnchor' ./internal/pricing` (red — `UnitPPIAnchor`, `ComputePPI`, `ResolveAnchor` undefined).
  2. Add `TestPricingShapeAndIndexRoundTrip` and `TestPricingIndexEmptyAndInvalidShapeFile` to `cmd/tokenbadger/pricing_test.go` (below) and run `go test -run 'TestPricingShapeAndIndexRoundTrip|TestPricingIndexEmptyAndInvalidShapeFile' ./cmd/tokenbadger` (red — `pricing shape` unknown subcommand, `--shape-file` unknown flag).

```go
// internal/pricing/ppi_test.go
package pricing

import (
	"math"
	"testing"
	"time"
)

func nearFloat(t *testing.T, got, want, tol float64, what string) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v (tol %v)", what, got, want, tol)
	}
}

func TestUnitPPIAnchorCollinearity(t *testing.T) {
	anchor := UnitPPIAnchor()
	if anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" || anchor.ReferenceIndex != 1.0 {
		t.Fatalf("unexpected unit anchor: %+v", anchor)
	}
	shapes := []WorkloadShape{
		{Input: 1000, Output: 200, CacheRead: 9000, CacheWrite: 500},
		{Input: 50000, Output: 50000, CacheRead: 0, CacheWrite: 0},
		{Input: 100, Output: 10, CacheRead: 100000, CacheWrite: 1000},
	}
	for _, shape := range shapes {
		for _, scale := range []float64{0.5, 1.0, 2.0, 4.0} {
			ppi, err := ComputePPI(anchor.Rates.Scale(scale), shape, anchor)
			if err != nil {
				t.Fatalf("ComputePPI(scale=%v): %v", scale, err)
			}
			nearFloat(t, ppi, scale, 1e-12, "collinear model PPI equals list input price")
		}
	}
}

func TestResolveAnchor(t *testing.T) {
	cat, err := DefaultUnifiedCatalog()
	if err != nil {
		t.Fatalf("DefaultUnifiedCatalog: %v", err)
	}
	at := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	a, err := cat.ResolveAnchor("openai.gpt-6.1-sol", &at)
	if err != nil {
		t.Fatalf("ResolveAnchor known model: %v", err)
	}
	nearFloat(t, a.ReferenceIndex, 2.0, 1e-12, "sol anchor reference index")
	if _, err := cat.ResolveAnchor("does-not-exist-model", &at); err == nil {
		t.Fatal("expected error for unknown anchor model")
	}
}
```

```go
// In cmd/tokenbadger/pricing_test.go
func TestPricingShapeAndIndexRoundTrip(t *testing.T) {
	home := t.TempDir()
	cfgHome := filepath.Join(home, "cfg")
	stateHome := filepath.Join(home, "state")
	ws := filepath.Join(home, "ws")
	for _, dir := range []string{cfgHome, stateHome, ws} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)

	claudeRoot := filepath.Join(ws, ".yolo", "home", "claude", "projects")
	ledgertest.WriteClaudeTree(t, claudeRoot, time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC))

	if err := config.Save("work", config.Profile{Version: 1, Timezone: "UTC", Workspaces: []string{ws}}); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	loaded, err := config.Load("work")
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatalf("price.Load: %v", err)
	}
	store, err := ledger.Open(context.Background(), loaded.StateDir, cat)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	c := collect.New(collect.Options{
		Store:      store,
		Roots:      func() []collect.Root { return collect.HistoryRoots([]string{ws}, nil) },
		Workspaces: func() []string { return []string{ws} },
		Pace:       false,
	})
	if _, err := c.Sync(context.Background()); err != nil {
		store.Close()
		t.Fatalf("collect.Sync: %v", err)
	}
	store.Close()

	// Export stratified shape via `pricing shape`.
	var out, diag bytes.Buffer
	if code := run([]string{"pricing", "shape", "--profile", "work", "--role", "main"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing shape failed (%d): %s", code, diag.String())
	}
	var exported pricing.WorkloadShape
	if err := json.Unmarshal(out.Bytes(), &exported); err != nil {
		t.Fatalf("unmarshal pricing shape: %v\n%s", err, out.String())
	}
	if exported.TotalTokens() <= 0 {
		t.Fatalf("expected positive exported shape, got %+v", exported)
	}

	// Feed exported shape into `pricing index --shape-file`.
	shapePath := filepath.Join(home, "main-shape.json")
	if err := os.WriteFile(shapePath, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", shapePath, "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing index --shape-file failed (%d): %s", code, diag.String())
	}
	var payload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal pricing index: %v\n%s", err, out.String())
	}
	if payload.ShapeSource != "shape_file" || payload.Shape != exported {
		t.Fatalf("round-trip shape mismatch: source=%q got=%+v want=%+v", payload.ShapeSource, payload.Shape, exported)
	}
	if payload.Anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" || len(payload.Comparisons) == 0 {
		t.Fatalf("unexpected anchor/comparisons: anchor=%+v len=%d", payload.Anchor, len(payload.Comparisons))
	}

	// Empty ledger slice exits 1 with settled diagnostic.
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--profile", "work", "--role", "nonexistent", "--json"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("empty ledger slice = %d, want 1 (diag=%q)", code, diag.String())
	}
	if !strings.Contains(diag.String(), "pricing index: no ledger facts match the requested slice") {
		t.Fatalf("expected empty-slice diagnostic, got %q", diag.String())
	}
}

func TestPricingIndexEmptyAndInvalidShapeFile(t *testing.T) {
	dir := t.TempDir()
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	zeroShape := filepath.Join(dir, "zero.json")
	if err := os.WriteFile(zeroShape, []byte(`{"input":0,"output":0,"cache_read":0,"cache_write":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{badJSON, zeroShape} {
		var out, diag bytes.Buffer
		if code := run([]string{"pricing", "index", "--shape-file", path}, &out, &diag, provider.Reader{}); code != 2 {
			t.Fatalf("--shape-file %s = %d, want 2 (diag=%q)", path, code, diag.String())
		}
	}

	// Mutually exclusive: --shape-file + --role
	validShape := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(validShape, []byte(`{"input":1000,"output":200,"cache_read":9000,"cache_write":500}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := run([]string{"pricing", "index", "--shape-file", validShape, "--role", "main"}, &out, &diag, provider.Reader{}); code != 2 {
		t.Fatalf("--shape-file + --role = %d, want 2 (diag=%q)", code, diag.String())
	}

	// Valid --shape-file with unit anchor succeeds
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", validShape, "--json", "--as-of", "2026-11-18T00:00:00Z"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("pricing index --shape-file failed (%d): %s", code, diag.String())
	}
	var payload pricingIndexOutput
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if payload.ShapeSource != "shape_file" || payload.Anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" {
		t.Fatalf("unexpected payload metadata: source=%q anchor=%+v", payload.ShapeSource, payload.Anchor)
	}

	// Unknown --anchor exits 1
	out.Reset()
	diag.Reset()
	if code := run([]string{"pricing", "index", "--shape-file", validShape, "--anchor", "no-such-model"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("unknown --anchor = %d, want 1 (diag=%q)", code, diag.String())
	}
}
```

- **Change:**
  - Replace `internal/pricing/mpi.go` with `internal/pricing/ppi.go` (`PPIAnchor`, `UnitPPIAnchor()`, `ComputePPI`, `WorkloadShape.Validate()`).
  - Update `internal/pricing/unified.go` (`NormalizedComparison.PPI` with `json:"ppi_index"`, `FromPPIRateCard`, `Compare`/`CompareAll` accepting `PPIAnchor`, `(*UnifiedCatalog).ResolveAnchor(model string, at *time.Time) (PPIAnchor, error)`).
  - Update `internal/pricing/counterfactual_test.go:67` and `internal/pricing/unified_test.go` to use inline test fixture `WorkloadShape` and `UnitPPIAnchor()`.
  - Update `cmd/tokenbadger/pricing.go`:
    - `pricingIndexOutput`: `ShapeSource` (`"ledger"` or `"shape_file"`), `Filters` (`*pricingSliceFilters`, omitempty), `AsOf`, `Shape` (`json:"ppi_shape"`), `Anchor` (`json:"ppi_anchor"`), `Comparisons`, `SubscriptionQuotas`.
    - `runPricingIndex`: parse `--profile`, `--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`, `--shape-file`, `--anchor`, `--as-of`, `--json`; enforce mutual exclusion between `--shape-file` and ledger filters (exit `2`); load via `loadProfileWorkloadShape` calling `(*ledger.Reader).WorkloadShape` or via JSON file; return exit `1` on empty slice / unknown anchor, exit `2` on `--shape-file` mutual-exclusion errors, invalid `--shape-file` JSON, or non-positive `TotalTokens()`.
    - `runPricingShape`: dispatch `"shape"` in `runPricing`, accept `--profile`, `--since`, `--until`, `--role`, `--model`, `--harness`, `--workspace`, print JSON `pricing.WorkloadShape` to stdout, exit `1` on empty slice.
    - Update `pricingUsage` and `renderPricingIndexTable` (`MPI` → `PPI`).
  - Update `internal/provider/endpoints.go`, `internal/provider/endpoints_test.go`, and `cmd/tokenbadger/openrouter_endpoints.go`:
    - Remove hardcoded `ComputeMPI`; switch `EndpointInfo.MPI` → `PPI *float64` (`json:"ppi_index,omitempty"`); add `ComputeEndpointPPI(ep EndpointPricing, shape pricing.WorkloadShape, anchor pricing.PPIAnchor) (float64, error)`; sort `FetchEndpoints` by `PromptMtok` ascending (then `CacheReadMtok`, `Tag`); update event summaries to `PPI`.
    - In `cmd/tokenbadger/openrouter_endpoints.go`, update watch-mode logs (`~146-147` initial status line and `~178-185` quiet heartbeat, guarding `len(endpoints) > 0` and formatting `nil` `PPI` as `"n/a"` instead of dereferencing `*float64`) as well as `renderEndpointsTable` (`~191-215`, header `MPI` → `PPI`, render `"-"` when `ep.PPI == nil`).
- **Gates:**
  - `go test ./internal/pricing/... ./internal/provider/... ./cmd/tokenbadger/...`
  - `rg "DefaultWorkhorseShape|DefaultCorpusShape|DefaultMPIAnchor|sol-6\.1" internal/pricing internal/provider cmd/tokenbadger` returns zero matches in non-test `.go` files.
  - `just check-ci`
- **Fences:** Tier-3 fence: do not touch `internal/pricing/card.go`, `internal/pricing/price.go`, `internal/derive/`, or `internal/serve/` (owned by Task s3).
- **Commit:** `feat(pricing): generalize PPI with unit anchor and stratified ledger shapes`
- **Report:** red test runs, green `just check-ci` output, and `rg` match check output.

---

### Task s3: Remove `DefaultCardVersion` fallback and wire unified-catalog rate lookup

- **After:** s2
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `DefaultCardVersion = "streamlake-floor@2026-10-21"` is removed from `internal/pricing/card.go`; `ResolveCard("")` returns an error; `ResolveOptionalCard("")` returns `(nil, nil)`; `CardVersion(card *Card) string` returns `""` when `card == nil` and `card.Version` otherwise.
  - **c2:** When `pricing.Price` runs with `card == nil` on a metered/marketplace row with no `ReportedUSD`, it resolves active rates from the embedded `UnifiedCatalog` (`ResolveMeteredRate`), enforces the nil-token `ReasonTokensUnknown` guard before dereferencing token pointers, and returns `Actual == nil` with `ActualNull == ReasonRateUnknown` when no catalog rate matches.
  - **c3:** All CLI, web, and `internal/derive` callers of `pricing.ResolveCard` switch to `pricing.ResolveOptionalCard` (updating `&card` → `card`, `card.Version` → `pricing.CardVersion(card)`, and `CounterfactualsFromObservations` nil-base handling) so omitting `--card-version` works without panics or falling back to `streamlake-floor@2026-10-21`, `cmd/tokenbadger/main.go` help text no longer advertises `streamlake-floor@2026-10-21` as default, and all existing `cmd/tokenbadger` and `internal/derive` tests are rewritten to match the new omitted-card / explicit-card contract.
  - **c4:** `docs/reference/personal-pricing-index.md` notes the v2 `PPI` generalization and marks the November 2026 `MPI` tables as historical personal baselines.

- **Settled (D2 §2.3, §7, do not re-open):**
  - Remove `DefaultCardVersion = "streamlake-floor@2026-10-21"` as a silent fallback when pricing runs without `--card-version`.
  - Resolve active rates from the unified catalog instead, and return `null` with `rate_unknown` when a model has no matching rate.
  - Explicit `--card-version <ver>` still resolves pinned cards via `ResolveCard(ver)` and fails loudly on unknown card versions.
- **Preconditions:** Task s2 landed; `just check-ci` green.
- **Tests first:** Update `internal/pricing/cards_test.go` and add `TestPriceCatalogFallbackWithoutCard` in `internal/pricing/price_test.go` (below), then run `go test -run 'TestResolveCardExplicitAndOptional|TestPriceCatalogFallbackWithoutCard' ./internal/pricing` (red — `ResolveOptionalCard`/`CardVersion` undefined, `ResolveCard("")` still returns `streamlake-floor@2026-10-21`, `Price(..., nil, nil)` returns `rate_unknown` even for known catalog models).

```go
// In internal/pricing/cards_test.go (replaces TestResolveCardDefaultAndBogus)
func TestResolveCardExplicitAndOptional(t *testing.T) {
	if _, err := ResolveCard(""); err == nil {
		t.Fatal("ResolveCard(\"\") should fail without a silent default card")
	}
	if c, err := ResolveOptionalCard(""); err != nil || c != nil {
		t.Fatalf("ResolveOptionalCard(\"\") = %+v, %v; want nil, nil", c, err)
	}
	if v := CardVersion(nil); v != "" {
		t.Fatalf("CardVersion(nil) = %q, want empty", v)
	}
	if _, err := ResolveOptionalCard("nope@2026-01-01"); err == nil {
		t.Fatal("unknown card version resolved")
	}
	c, err := ResolveOptionalCard("kilo@2026-10-21")
	if err != nil || c == nil || CardVersion(c) != "kilo@2026-10-21" {
		t.Fatalf("ResolveOptionalCard(kilo) = %+v, %v", c, err)
	}
}

// In internal/pricing/price_test.go
func TestPriceCatalogFallbackWithoutCard(t *testing.T) {
	// Known catalog model resolves active rates when card == nil.
	known := Mix{
		Regime: RegimeMetered, Route: "bedrock", Model: "openai.gpt-6.1-sol",
		Input: pi(1_000_000), Output: pi(1_000_000), CacheRead: pi(0),
	}
	c := Price(known, nil, nil)
	if c.Actual == nil || c.Blended == nil {
		t.Fatalf("expected catalog-priced actual for known model, got %+v", c)
	}
	near(t, c.Actual, 2.0+10.0, "catalog fallback actual for openai.gpt-6.1-sol")

	// Known catalog model with missing tokens still returns tokens_unknown (no nil deref).
	missingTok := Mix{
		Regime: RegimeMetered, Route: "bedrock", Model: "openai.gpt-6.1-sol",
		Input: pi(1_000_000), Output: nil, CacheRead: pi(0),
	}
	mt := Price(missingTok, nil, nil)
	if mt.Actual != nil || mt.ActualNull != ReasonTokensUnknown {
		t.Fatalf("expected nil/tokens_unknown for missing tokens, got %+v", mt)
	}

	// Unknown model still yields null with rate_unknown.
	unknown := Mix{
		Regime: RegimeMetered, Model: "mystery-1",
		Input: pi(1_000_000), Output: pi(1_000_000), CacheRead: pi(0),
	}
	u := Price(unknown, nil, nil)
	if u.Actual != nil || u.Blended != nil || u.ActualNull != ReasonRateUnknown {
		t.Fatalf("expected nil/rate_unknown for unmapped model, got %+v", u)
	}
}
```

- **Change:**
  - `internal/pricing/card.go`: delete `DefaultCardVersion`; make `ResolveCard("")` return `fmt.Errorf("card_version_unknown: %s", version)`; add `ResolveOptionalCard(version string) (*Card, error)` (returns `(nil, nil)` for `""`, else resolves pinned card) and `CardVersion(card *Card) string` (returns `""` when `card == nil`, else `card.Version`).
  - `internal/pricing/unified.go`: add `(*UnifiedCatalog).ResolveMeteredRate(model, route string, at *time.Time) (TokenRates, bool)` (matches active `RegimeMetered` entries by `Model`, preferring exact `route`, then `global`/`standard`, then lowest `ID`; also strip common vendor prefix like `"anthropic."` / `"openai."` only if exact match fails — cheap choice, keep deterministic).
  - `internal/pricing/price.go`: in `Price()`, when `m.ReportedUSD == nil`:
    - When `card == nil`, resolve `rates, ok := defaultCatalog().ResolveMeteredRate(m.Model, m.Route, nil)`; if `!ok`, set `c.ActualNull = ReasonRateUnknown` and stop.
    - Before dereferencing `*m.Input`, `*m.Output`, `*m.CacheRead` (for both pinned `card` and catalog-resolved `rates`), keep the existing `m.Input == nil || m.Output == nil || m.CacheRead == nil` → `c.ActualNull = ReasonTokensUnknown` guard (`~price.go:95`).
    - Price using `InputPerM`/`OutputPerM`/`CacheReadPerM` with `ActualBasis = BasisCard`.
  - Switch `pricing.ResolveCard(...)` → `pricing.ResolveOptionalCard(...)`, pass `card` directly instead of `&card`, and replace unconditional `card.Version` dereferences with `pricing.CardVersion(card)` across:
    - `internal/derive/report.go:215,489`, `internal/derive/breakdown.go:332` (`&card` → `card`), `internal/derive/compare.go:114,125,126,138` (`&card` → `card`, `card.Version` → `pricing.CardVersion(card)`).
    - `cmd/tokenbadger/brief.go:130,147,157,174-178`, `brief_web.go:49,54,65,81-85,198`, `cache.go:84`, `cache_web.go:52,57,62,168,235-239`, `coordination.go:137,150,164`, `coordination_web.go:122,127,132,234-238`, `costs_web.go:83,92,101,116,128`, `models.go:128`, `models_web.go:57,62,68,169,368-372,382`, `projects.go:125,147,148,164-166`, `projects_web.go:62,81,99-101,115`, `session.go:131,143,154,161,172`, `session_web.go:57,84,203-207,227-231`, `web.go:766,770`.
  - `internal/derive/models.go:1414` (`CounterfactualsFromObservations`): delete the `else if c, err := pricing.ResolveCard(""); err == nil` branch so when `baseCard == nil`, `resolvedBase` remains zero-valued `pricing.CandidateCard{}` (all rate pointers `nil`). `pricing.CompareCounterfactuals` evaluates the baseline as `NullReason = ReasonRateUnknown` (with `BaselineCard = ""`, `VsBaselinePct = nil`, `SavingsUSD = nil`) while still pricing every candidate card in `suite.Candidates`.
  - Update `cmd/tokenbadger/main.go:178` flag description to `"pinned rate card version override for --show-cost (default: unified catalog)"`.
  - Update test fixtures and assertions for removed `DefaultCardVersion`:
    - `internal/derive/brief_test.go:53`, `internal/derive/rollup_test.go:14`, `internal/derive/models_test.go:54`, `internal/serve/envelope_test.go:22`: replace `pricing.DefaultCardVersion` / `ResolveCard("")` with explicit `"streamlake-floor@2026-10-21"`. Add a test in `internal/derive/models_test.go` asserting `CounterfactualsFromObservations(obs, nil, nil, nil)` does not panic and sets `NullReason == pricing.ReasonRateUnknown` with non-empty `Candidates`.
    - `cmd/tokenbadger/compare_test.go:86`: replace `pricing.ResolveCard("")` with `pricing.ResolveOptionalCard("")` and pass `card` (not `&card`) to `derive.Models`/`derive.Brief` so both sides match `runCompare` without `--card-version`.
    - `cmd/tokenbadger/brief_web_test.go:105` (`TestBriefEnvelope`): assert `env.RateCardVersion == ""` and `env.SubscriptionModelVersion != ""` when `card_version` is omitted; add a request with `&card_version=streamlake-floor@2026-10-21` asserting `env.RateCardVersion == "streamlake-floor@2026-10-21"`.
    - `cmd/tokenbadger/cache_web_test.go:161` (`TestCacheEnvelope`): assert `env.RateCardVersion == ""` when `card_version` is omitted; add a request with `&card_version=streamlake-floor@2026-10-21` asserting `env.RateCardVersion == "streamlake-floor@2026-10-21"`.
    - `cmd/tokenbadger/cache_test.go:50-104` (`TestCacheEndpointMatchesCLI`): remove `served.RateCardVersion == ""` from the line 101 absence check, add `wantCardVersion` (`""` for the two omitted-card subtests), and add a third `"pinned card"` subtest passing `card_version=streamlake-floor@2026-10-21` / `--card-version streamlake-floor@2026-10-21` asserting `served.RateCardVersion == "streamlake-floor@2026-10-21"` on both sides.
    - `cmd/tokenbadger/models_web_test.go:162` (`TestModelsEnvelope`): assert `env.RateCardVersion == ""` and `env.SubscriptionModelVersion != ""` when `card_version` is omitted; add a check with `&card_version=streamlake-floor@2026-10-21` asserting `env.RateCardVersion == "streamlake-floor@2026-10-21"`.
    - `cmd/tokenbadger/projects_web_test.go:166-194` (`TestProjectsRowExplain`): pass `?card_version=streamlake-floor@2026-10-21` for the pinned-card explain assertions (`row.Explain.CardVersion == "streamlake-floor@2026-10-21"` and `beta` null with `pricing.ReasonRegimeUnknown`), and add a second call to `/api/v1/projects/summary` without `card_version` asserting `row.Explain.CardVersion == ""` and `alpha` null with `pricing.ReasonRateUnknown` (for synthetic `m1`/`m2`).
    - `cmd/tokenbadger/costs_web_test.go:100-151` (`TestCostParityReportAndHTTP`): pass `card_version=streamlake-floor@2026-10-21` on the HTTP request and `CardVersion: "streamlake-floor@2026-10-21"` in `derive.CostOptions` so `localfixture.PricedResult()`'s synthetic `m1`/`m2` rows continue testing non-null `Actual`/`Shadow` parity.
    - `cmd/tokenbadger/projects_delete_test.go` (`TestProjectsTotalsMatchReport`, `TestProjectsNullTotalNamesReason`, `TestProjectsDeltaMatchesCLI`): pass `&card_version=streamlake-floor@2026-10-21` on the HTTP queries and `--card-version streamlake-floor@2026-10-21` on the CLI calls so pinned-card totals, null-reason, and delta parity remain exercised explicitly.
  - Update `docs/reference/personal-pricing-index.md` status header to link `docs/design/personal-pricing-index-v2.md` and note that the November 2026 `MPI` tables are historical personal baselines while the public CLI/API uses `PPI` and `UnitPPIAnchor()`.
- **Gates:**
  - `rg "DefaultWorkhorseShape|DefaultCorpusShape|DefaultMPIAnchor|DefaultCardVersion|sol-6\.1" internal/pricing internal/provider cmd/tokenbadger` returns zero matches in non-test `.go` files.
  - `just check-ci`
- **Fences:** Tier-3 fence: do not modify `cmd/tokenbadger/web.go:1301` (unrelated credits-plan display stub) or `tools/pricing_index.py` (historical Python script outside Go binary scope).
- **Commit:** `refactor(pricing): remove DefaultCardVersion fallback in favor of unified catalog`
- **Report:** red test runs, green `just check-ci` output, and `rg` verification output.

**Build order.** `s1` → `s2` → `s3` serially. `s1` is a pure additive ledger query; `s2` switches `internal/pricing`, `internal/provider`, and `cmd/tokenbadger/pricing.go` to `PPI` and consumes `s1`; `s3` removes `DefaultCardVersion` and migrates all `ResolveCard("")` callers to `ResolveOptionalCard` + `CardVersion` + unified-catalog lookup. Each task ends green on `just check-ci`.

## Ships with

- **Unit tests:**
  - `internal/ledger/workload_shape_test.go`: unfiltered sum, `cw5m+cw1h` vs `cw_unsplit` non-double-counting, `runs.agent_type` role filter, combined `Since`/`Until`/`Role`/`Model`/`Harness`/`Workspace` filters, empty slice.
  - `internal/pricing/ppi_test.go`: `UnitPPIAnchor()` collinearity invariant across multiple shapes and scales, non-collinear rate sensitivity, explicit `0.0` vs `nil` `CacheWritePerM`, empty/zero/negative shape refusal, zero/negative anchor refusal.
  - `internal/pricing/unified_test.go`: `ResolveAnchor` (known model, unknown model, multi-route tie-breaking), `ResolveMeteredRate`, `CompareAll` sorted by `PPI` ascending.
  - `internal/pricing/cards_test.go` + `price_test.go`: `ResolveCard("")` fails, `ResolveOptionalCard("")` returns `(nil, nil)`, `CardVersion(nil) == ""`, `Price` with `card == nil` resolves known catalog model, preserves `tokens_unknown` on missing tokens, and returns `rate_unknown` for unmapped model.
  - `internal/derive/models_test.go`: `CounterfactualsFromObservations` with `baseCard == nil` does not panic and returns `NullReason == ReasonRateUnknown` with priced candidates.
  - `internal/provider/endpoints_test.go`: `ComputeEndpointPPI` with `UnitPPIAnchor()` and inline fixture shape, `FetchEndpoints` sorting without hardcoded personal mix.
- **Integration test:** `cmd/tokenbadger/pricing_test.go` (`TestPricingShapeAndIndexRoundTrip`): end-to-end `ledgertest.WriteClaudeTree` → `collect.Sync` → `tokenbadger pricing shape --profile work --role main` → pipe JSON into `tokenbadger pricing index --shape-file <tmp> --json` → verify identical `ppi_shape`, `shape_source: "shape_file"`, `ppi_anchor.model_key == "unit-1x-5x-0.05x-1.25x"`, sorted `comparisons[].ppi_index`, and exit `1` on empty slice.
- **Tests that will break and must be rewritten (not relaxed):**
  - `cmd/tokenbadger/pricing_test.go`: `TestPricingIndexFlagValidation`, `TestPricingIndexTableOutput`, `TestPricingIndexJSONOutput`, `TestPricingIndexProfileLedgerMix` currently assert `--shape workhorse|corpus`, `sol-6.1@2.00`, and `MPI` — rewrite to assert `UnitPPIAnchor()`, ledger-derived shape, `--shape-file`, `--anchor`, and `PPI`.
  - `internal/pricing/cards_test.go:TestResolveCardDefaultAndBogus` asserts `ResolveCard("") == DefaultCardVersion` — rewrite to assert `ResolveCard("")` errors and `ResolveOptionalCard("") == nil`.
  - `internal/provider/endpoints_test.go:TestComputeMPI` asserts `sol-6.1` `$2/$10/$0.10` = `2.000` on hardcoded workhorse mix — rewrite to `TestComputeEndpointPPI`.
  - `cmd/tokenbadger/brief_web_test.go:TestBriefEnvelope` (`:105`), `cache_web_test.go:TestCacheEnvelope` (`:161`), `models_web_test.go:TestModelsEnvelope` (`:162`) assert non-empty `RateCardVersion` without `card_version` — rewrite to assert empty `RateCardVersion` when omitted and `"streamlake-floor@2026-10-21"` when passed explicitly.
  - `cmd/tokenbadger/cache_test.go:TestCacheEndpointMatchesCLI` (`:101`) asserts `served.RateCardVersion != ""` on omitted-card subtests — rewrite to assert empty `RateCardVersion` on omitted-card subtests and add a `"pinned card"` subtest passing `streamlake-floor@2026-10-21`.
  - `cmd/tokenbadger/projects_web_test.go:TestProjectsRowExplain` (`:183-192`) asserts non-empty `row.Explain.CardVersion` and `regime_unknown`-only nulls without `card_version` — rewrite to pass `card_version=streamlake-floor@2026-10-21` for pinned-card explain and add an omitted-card check asserting empty `CardVersion` and `alpha` null with `pricing.ReasonRateUnknown`.
  - `cmd/tokenbadger/costs_web_test.go:TestCostParityReportAndHTTP` (`:106-151`) and `cmd/tokenbadger/projects_delete_test.go` (`TestProjectsTotalsMatchReport`, `TestProjectsNullTotalNamesReason`, `TestProjectsDeltaMatchesCLI`) price synthetic `m1`/`m2` rows without `card_version` — rewrite to pass explicit `card_version=streamlake-floor@2026-10-21` / `--card-version streamlake-floor@2026-10-21`.
- **Docs describing old behavior:** `docs/reference/personal-pricing-index.md` (add v2 `PPI` status note pointing to `docs/design/personal-pricing-index-v2.md` while keeping historical `MPI` tables clearly marked as historical).
- **CLI help & JSON surfaces:** `pricingUsage` in `cmd/tokenbadger/pricing.go:24`, `card-version` help string in `cmd/tokenbadger/main.go:178`, `renderPricingIndexTable` header (`MPI` → `PPI`), and `cmd/tokenbadger/openrouter_endpoints.go` watch-mode logs and `renderEndpointsTable` header (`MPI` → `PPI`).
- **Judgement boundaries:**
  - **Cheap and yours:** exact error message wording listing sample models on unknown `--anchor`, `sync.Once` caching of `DefaultUnifiedCatalog()` inside `internal/pricing/price.go`, and whether `pricingSliceFilters` omits empty string fields via `omitempty`.

## Don't

- **Don't touch `tools/pricing_index.py` or `tests/test_pricing_index.py`:** those are historical Python reference scripts outside the Go binary (`docs/design/personal-pricing-index-v2.md` §7 scopes removal to `internal/pricing` and `cmd/tokenbadger`).
- **Don't import `internal/pricing` from `internal/ledger`:** return `ledger.WorkloadShapeCounts` and convert to `pricing.WorkloadShape` in `cmd/tokenbadger/pricing.go` so `internal/ledger` stays decoupled.
- **Don't hardcode role presets (`judge`, `builder`, `designer`, `workhorse`, `corpus`) anywhere in production Go code:** test fixtures belong exclusively in `*_test.go`.
- **Don't implement `tokenbadger run-summary` here:** it is a separate downstream reference ([`run-summary-cli.md`](../reference/run-summary-cli.md)) that depends on this plan landing first.
