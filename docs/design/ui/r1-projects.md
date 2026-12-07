# R1 — Projects surface (S2)

Slice: R1 of [`docs/reference/web-experienced-user.md`](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill). Story S2 (which projects use the most); per-project entry to S6. Depends on R0 (`docs/design/ui/r0-foundations.md` when it lands, else parent-doc [global chrome](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants)); no R0 present at write time — this spec assumes R0 contracts by name and does not redefine them.

Parent spec rows: [global chrome](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants), [Projects surface](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill) Projects table + share bar. Research base: `docs/research/ux-research-synthesis-2026-10-20.md` [§2](../../research/ux-research-synthesis-2026-10-20.md#2-current-tokenbadger-ui)–[§3](../../research/ux-research-synthesis-2026-10-20.md#3-data-reality-per-question).

## 1. What exists today (retire/reuse)

- Explore `GET /api/v1/explore/breakdown?group_by=repo` (`cmd/tokenbadger/explore.go:3-15`) — additive-observation buckets by repo; already answers S2 but with its own totals.
- Sessions repo table `GET /api/v1/sessions/repo?repo=` → `RepoDetailResponse` (formerly `cmd/tokenbadger/web.go`, retired in R6); per-repo hero metrics + `ByRole` + `RepoModelStats`.
- Sessions summary `GET /api/v1/sessions/summary` (formerly `web.go`, retired in R6).
- Problem: three totals (Explore buckets, Breakdown time table, Sessions repo rollup) with different evidence bases and denominators — R1 replaces all three with one canonical total. Nothing retires in R1; retirement happens in R6 (see [§7](#7-r6-retirement-note-for-the-cleanup-slice)).

## 2. Widgets

### W1 — Canonical ranked project table

**Purpose.** The one answer to "which projects use the most" and *the* totals every other surface quotes. Correctness beats richness here.

**Exact derivation.**
- Source: `collect` `request_summaries` segments grouped by repo (repo/model/provider/input/output/cached) + `report` accounting; one row per repo over the global window. Evidence base is additive observation evidence only — SDK and transcript evidence never summed (honesty invariant).
- `blended_cost` = actual (metered) cost + fully-loaded subscription shadow cost, components separable: `actual_cost` + `shadow_cost`, where `shadow_cost` = Σ repriced tokens × version-pinned rate card per `docs/reference/price-model.md` (R0 repricer; table consumes it, never reimplements). Rate-card version AND subscription-model version both named in provenance line. Each row exposes a drill affordance (expanded row; tooltip at minimum) showing both components `actual_cost` vs `shadow_cost`.
- `tokens_in` = total input incl. cached; `tokens_uncached`, `tokens_out`, `tokens_cached` as recorded. SDK openai-completions convention (cache excluded from input, `compare.go:139`) labeled on affected rows via footnote marker, not banner.
- `sessions` = count of distinct session keys in window. `share_pct` = row blended_cost ÷ table total (cost-known rows only; see unknown handling). `delta_pct` = (window blended_cost − previous equal-length window blended_cost) ÷ previous; null when previous is empty. Previous-equal-window is used (not the Brief trailing-median) because ranking needs stability while the Brief needs anomaly sensitivity; the basis is labeled in the column header (`Δ vs prev window`) and provenance so the two deltas are never confused. `dominant_model` = model alias with max BLENDED COST in row (per PD: follows the host surface's primary ranking metric — Projects ranks by cost, so dominant follows money, not tokens).
- Unknown cost: rate-card miss → `blended_cost: null` (both components null), renders "cost unknown", row sorts by `tokens_total` = `tokens_in` + `tokens_out` (never $0). Unknown-cost rows excluded from share denominator; denominator footnote reads "share of $X known cost (n rows unknown)".

**Columns + sort defaults.** `project | blended cost (desc default) | tokens in / uncached / out | sessions | share % | Δ vs prev window | dominant model`. All columns sortable; cost desc default; unknown-cost rows pin below known-cost rows when sorting by cost, sort by tokens among themselves. Column set fixed — no configurator.

**Interactions.** Row click (and keyboard Enter) sets the global Project scope chip (`scoped: <repo> ✕`) and stays on Projects; every other surface obeys it (R0 scope contract). Second click / ✕ clears. Row click never navigates away. Deep-link: scope in URL (R0), so the scoped view is shareable. Per PE: blended-cost cells hover = one-line actual/shadow split; click = calculation view (components, card + sub-model versions, inputs beneath).

**Filters inherited.** Global range + Model/Provider/Tag filters apply before aggregation (same predicate as every surface). No Projects-local filters.

**States.** Loading: skeleton with title retained. Empty window: "No project activity in window." Partial (exit-2 evidence): rows shown + "partial" in freshness strip. Stale generations/timing log: named in freshness strip ("generations log: Oct 13"), never silent zero. Unknown cost: "cost unknown" cell, tokens still shown.

**Provenance line.** `"<range> · <tag scope or all> · blended cost (card <card-version> + sub-model <sub-model-version>) · Δ vs prev window · n=<sessions> sessions · <coverage>% coverage · as of <HH:MM>"` + unknown footnote when applicable.

### W2 — Cost-share bar

**Purpose.** 30-second visual answer: concentration at a glance (is one project 80%?).

**Exact derivation.** Same rows as W1: top 8 by blended_cost + Other; segment width = share_pct (known-cost basis). Unknown-cost projects NEVER sized inside the 100% cost bar (token and cost bases must not share one scale). They render as a separate labeled segment OUTSIDE the cost bar (or a second mini-bar), sized by tokens and labeled "cost unknown — sized by tokens, separate scale", never merged into $ segments.

**Columns/sort.** N/A — order follows W1 sort (cost desc). Hover = exact % + absolute blended $ (tooltip breaks out actual vs shadow). Click segment = W1 row click (sets global scope). Keyboard-focusable segments.

**Filters/states.** Same predicate and empty/partial/stale behavior as W1; empty window renders the empty string, not an empty bar.

**Provenance line.** Shared with W1 (one line under the bar references the same window/card-version/n); no duplicate denominator.

## 3. How this kills the triple total

Today Explore (observation buckets), Breakdown (time table + modal), Sessions (repo hero + role cards) each imply a different total. After R1:
- W1 is declared *the* total: Brief (R2), Models (R3), Cache (R4), Coordination (R5) quote W1's window total verbatim, with the same card + subscription-model versions.
- Acceptance ([§5](#5-acceptance-checks)) requires numeric equality across surfaces and CLI for the same window.
- R1 itself removes nothing (R6 cleanup): Explore/Breakdown/Sessions tabs stay live but gain a "canonical total" link pointing at Projects; removal/demotion to Operator happens only in R6 when every story has its replacement.

## 4. API/CLI contract (same numbers, agent-readable)

One endpoint + one CLI form; both return the exact W1 rows including nulls and provenance:

```
GET /api/v1/projects/summary?range=&since=<RFC3339>&as_of=<RFC3339>&project=&model=&provider=&tag=
→ { window:{since,as_of}, rate_card_version, sub_model_version, coverage_pct, as_of,
    total_blended_cost, known_cost, unknown_rows,
    rows:[{repo, blended_cost|null, actual_cost|null, shadow_cost|null, tokens_in, tokens_uncached, tokens_out,
            tokens_cached, sessions, share_pct|null, delta_pct|null, dominant_model}] }
```

```
tokenbadger projects [--range last-seen|8h|24h|7d|30d|custom] [--since … --as_of …] [--project …] [--model … --provider … --tag …] [--format json|text]
```

Rules: identical predicate, identical repricer, identical null-vs-zero semantics as W1; text format prints "unknown" literally; provenance fields mandatory in both formats. This is the per-surface Agent link (R0): Projects shows the exact command/URL reproducing the current view, copyable.

## 5. Acceptance checks

1. Totals match CLI: W1 window total == `projects --format json` total == `collect`+`report` blended total for same `--since/--as_of`, same card + subscription-model versions (exact, not rounded-display equality — compare raw values).
2. Same total everywhere: Brief/R3/R4/R5 quote the W1 total for the same range/window/predicate; any deviation is a bug.
3. Row click sets global scope chip visible on all surfaces; URL round-trips the scope; ✕ clears everywhere.
4. Unknown-cost row renders "cost unknown", sorts by tokens, never contributes $0 to totals or share widths.
5. Partial evidence shows rows + "partial"; stale logs named; provenance line present on both widgets.
6. No keys, home paths, prompt/response bodies in UI or API output.

## 6. Settled by principles (was: Open questions)

1. Delta basis: SETTLED — previous equal window here (ranking stability), Brief uses trailing-median (anomaly sensitivity); basis labeled in header + provenance.
2. `dominant_model`: SETTLED by PD — max blended cost in row (Projects ranks by cost, so dominant follows money).
3. "Other" threshold: SETTLED by PD — fixed top-8 everywhere (global constant from R0); no 2%-collapse variant.
4. Tag bands: SETTLED by PD — none in R1 (bands only on trend surfaces Models/Cache); tag filtering via R0 only.
5. R0 dependency: RESOLVED — follow R0 names for rate-card version string and tags read API; this spec does not redefine them.
6. Drill depth: SETTLED by PE — cost hover = actual/shadow split one-liner; click = calculation view.


## 7. R6 retirement note (for the cleanup slice)

Retire: Explore repo-breakdown view, Breakdown drilldown modal, Sessions repo table + Coordinator-vs-Worker cards as cost answers (role cards rebuilt only as coordination shape in R5). Demote Quota/Edges/Calibration/Sources to CLI/doctor internal commands per PF (NOT an operator drawer — no operator drawer ships). Precondition: R2–R5 each link their totals back to W1 and no story depends on the old widgets.

## 8. Implementation note (R1 landed)

The derivation is `derive.Projects` (`internal/derive/projects.go`): it groups
the additive `local.Result.Observations` the window prices, prices each repo
through `pricing.Rollup`, and takes the window total from `derive.PriceRollup`,
so the CLI and the UI share one function. The endpoint is
`GET /api/v1/projects/summary` (`cmd/tokenbadger/projects_web.go`); the CLI is
`tokenbadger projects` (`cmd/tokenbadger/projects.go`); both attach the same
row `explain` block through `attachExplain`. The Projects surface lives at
`#/projects` (`projects_table.js` holds the pure sort/share/format helpers).
The rival per-project dollar computations named in the plan are deleted
(`quota.RepoSummary` cost fields, `RepoDetailResponse.ActualCostUSD`, the
Explore group sum and the Breakdown KPI sum); the Sessions drilldown and the
Explore repo ribbon read the project's `blended_cost` from the endpoint. The
PA records are in [§10](r1-projects-plan.md#10-pa-provisional-decisions-recorded-here).
