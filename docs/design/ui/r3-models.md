# R3 — Models Surface Design (S3 / S4 / S8-choice)

Source requirements: [`docs/reference/web-experienced-user.md`](../../reference/web-experienced-user.md) ([principles](../../reference/web-experienced-user.md#principles-and-honesty-invariants), [five surfaces](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill), [global chrome](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants)); `docs/research/ux-research-synthesis-2026-10-20.md` [§2](../../research/ux-research-synthesis-2026-10-20.md#2-current-tokenbadger-ui)–[§3](../../research/ux-research-synthesis-2026-10-20.md#3-data-reality-per-question); [`docs/reference/performance-analytics.md`](../../reference/performance-analytics.md) (grains: `sdk` / `tokstats` / `legacy_tokrate` / `core` / `or-upstream`, never pooled).
Depends on: R0 (global state, canonical shadow cost, provenance/freshness, tags, agent contract); consumes R1 totals. Flapping belongs to R4 — this doc covers provider *choice* only.

## 1. Surface scope and layout

Models answers three stories, one primary widget each (plus readiness):

| Story | Widget | Primary answer type |
|---|---|---|
| S3 mix | Mix trend ([§2](#2-mix-trend-s3)) | share trend (Abs/%) |
| S4 efficiency | Model ledger ([§3](#3-model-ledger-table-s3--s4)) + waste ranking ([§4](#4-waste-ranking-s4)) + cost-per-output trend (inside ledger) | per-model ledger + ranking |
| S8 provider-choice | Provider-choice panel ([§5](#5-provider-choice-panel-s8-choice-only)) | share + price consequence |
| S4 honesty | Readiness slot ([§6](#6-readiness-slot-comparison-honesty)) | text in place of number |

Layout order (single surface, top→bottom): mix trend → model ledger → waste ranking → provider-choice panel. Readiness slot renders inline wherever a head-to-head is not claimable (ledger cell or below waste ranking), never as a banner. Global chrome per [`web-experienced-user.md`](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants) (range, Project/Model/Provider/Tag scope, freshness strip, per-panel provenance line, agent link) applies to every widget. No Models-local time range; no built-in eras — tag bands only.

## 2. Mix trend (S3)

- **Purpose:** "Am I routing work the way I think I am?" — model share over time, per project on drill-in. The three shares (tokens / cost / sessions) diverging is the insight.
- **Derivation:** day/repo/model/provider buckets from `collect` request_summaries/model segments, filtered by global range + Project scope + tag scope. Stacked series per model family (explicit aliases, no substring matching). Values: token share; cost share uses canonical shadow cost (repricer × version-pinned rate card; subscription spend lands in the shadow component, never blended into actual; null only for unknown rate/model, never 0); session share from session counts. Same totals as R1 Projects table.
- **Controls:** Absolute/Percent toggle (default Percent; borrowed from AgentsView); legend click toggles a model series (state in URL); global Project scope applies (drill-in); hover shows exact values.
- **Bucketing rule:** hour buckets when window <48h, else day buckets. No smoothing toggle.
- **States:** loading = skeleton with title; empty = "no activity in window" (not zeros); partial (exit-2) = data + "partial" in freshness strip; stale generations note where applicable; unknown-cost models excluded from cost share with count ("excl. N models, rate unknown").

## 3. Model ledger table (S3 + S4)

- **Purpose:** per-model efficiency ledger: is the expensive model earning it?
- **Derivation (per model family × requested provider):**
  - Share of tokens / share of shadow cost / share of sessions — three separate columns.
  - Cost columns are blended cost with components shown; every $ column carries a mandatory sense label — actual, shadow, or blended — and the table never mixes two dollar senses unlabeled in one column. The compare effective $/Mtok (metered-repricing sense) lives in its own clearly-labeled column group (`metered effective $/Mtok`) with its sense stated in the header.
  - Output tok/s p50/p90 **per NAMED grain** — `performance --section speed --grain <grain>`; grains never pooled or merged in a row. One row-group per (model, grain); boundary + caveat string printed per row-group ("client completion boundary", "client-derived; unverified" for tokstats).
  - Completion p50/p90 + first-content p50/p90 where the grain supports them; tokstats `wait` NEVER labeled TTFT; `legacy_tokrate` keeps `unsupported_legacy_completion_boundary` (no speed cells); `or-upstream` cells show upstream throughput/TTFT only in the provider-choice panel context, not merged here.
  - Cost-per-output-token trend sparkline per model (shadow cost ÷ recorded output tokens as billed per bucket; same bucketing rule).
- **Controls:** grain selector where >1 grain exists (SINGLE surface default grain for all model rows — comparability per PD; selector changes it surface-wide, choice in URL + provenance line; never "all merged"); sort by any column (default: shadow cost desc); column set fixed. Dollar cells: hover shows actual/shadow split, click opens calculation view (PE).
- **States:** cells below min-n (median min-n 5, regression min-n 30) print `insufficient_n`, never a rank; unknown thinking on SDK grain noted inline ("thinking unknown"); unknown cost renders "unknown", never $0.

## 4. Waste ranking (S4)

- **Purpose:** sessions with the highest shadow cost per output token — where money burned per unit of output.
- **Derivation:** ranked within cost sense, sense labeled per row — metered sessions by actual $/output, subscription sessions by shadow $/output (sense filter available) — same window/scope as surface. Top sessions by cost-per-output within sense. **Min-output floor** — the one global R0 constant: ≥1k output tokens (shared with Cache cold-heavy; PD), printed in caption to avoid divide-by-tiny noise. Cache-write volume explicitly NOT labeled waste — excluded by construction, stated in caption.
- **Controls:** sort fixed (cost-per-output desc); row click → session detail (R5 drill target) with filter/scroll state preserved.
- **States:** empty = "no sessions above output floor in window"; partial labeled; rows show model, project, output tokens, cost, cost/output, and cost sense (actual/shadow).

## 5. Provider-choice panel (S8-choice ONLY)

- **Purpose:** majority provider choice and its shadow-cost consequence — the pricing reason to care which provider won. Flapping/candidate-cause analysis lives in R4 Cache; this panel shows no switches, no flapping events.
- **Derivation:** provider share of generations/tokens from generations log + `performance --section providers` (tag-scoped view; differently-tagged regimes never blended into one number). Shadow-cost consequence: per-provider effective $/Mtok × tokens. **Day-precision caveat** printed in provenance line ("provider sequences are day-precision; switches are a lower bound — see Cache"). Floor adherence renders `n/a` at zero floor requests, never 100%. Mounted generations staleness named ("generations log: Oct 13") per Principle 7.
- **Controls:** click provider → sets global Provider filter (URL); tag bands (named ranges, e.g. `streamlake-pinned`) render as shaded regions, clickable to scope panel. No era built in.
- **States:** stale generations → panel labeled stale, not zero; zero floor requests → adherence `n/a`.

## 6. Readiness slot (comparison honesty)

- **Purpose:** where S4 head-to-head is not claimable, say what's missing instead of showing a number.
- **Exact conditions (any one triggers the slot instead of a ranked claim):** unknown thinking level on the compared cohorts (n stated); unmatched cohorts (cache warmth / time-of-day uncontrolled, requested ≠ server-applied parity); insufficient n (below min-n gates); missing upstream attribution; unknown-rate models in scope.
- **Copy pattern:** `No head-to-head: <missing field> (n=<n>). <exact action: e.g. run \`tokenbadger compare --grain all …\` with matched cohorts>.` Links via Agent link to the `compare` CLI. Never a bold-fastest style, never a "winner" ordering on `insufficient_n`.

## 7. API/CLI contract (parity by construction)

Every panel names its command; UI projects, CLI computes:

| Panel | CLI | API |
|---|---|---|
| Mix trend | `collect` request_summaries/model segments (window/scope/tag filters) | `GET /api/v1/explore/breakdown?split_by=model…` (existing) |
| Ledger speed cells | `tokenbadger performance --section speed\|context\|ttft --grain <grain> --model F --since … --as-of …` | `GET /api/v1/performance/speed?grain=…` (existing) |
| Effective $/Mtok | `tokenbadger compare --grain all --format text/json` | compare endpoint (as exposed) |
| Provider choice | `tokenbadger performance --section providers\|matrix` with tag-based scoping (existing `--era` is a legacy alias to be retired under R6; design target is tags) + `report --providers` | `GET /api/v1/performance/providers\|matrix` |
| Agent link | exact copyable command per panel | exact endpoint per panel |

URL holds range + Project/Model/Provider/Tag scope + Abs/% toggle + grain selection (S9 two-tab support).

## 8. Acceptance checks (owner-statable)

- S3: owner can state "deepseek-floor is ~X% of tokens but Astra is ~Y% of shadow cost" from one screen, for any chosen week (Abs/% + three share columns).
- S4: owner can name the most and least cost-effective model in use and the top waste sessions, and can see *why* a head-to-head isn't claimable when it isn't (readiness slot with missing field + n + action).
- S8-choice: owner can assert "choice held: P% one provider, M/N sessions multi-provider, cache unaffected → Cache" with the as-of date attached; adherence `n/a` (never 100%) at zero floor requests.

## 8.1 Implementation note (landed 2026-10-22)

The derivations are named: `derive.Models` (one assembler) plus the five
one-number functions `ModelMix`, `EffectiveRate`, `CostPerOutput`,
`WasteRanking` and `ProviderChoice`, with `ComparisonReadiness` for the slot;
per-model speed is `aggregate.ModelSpeed` within one named grain (PA-1). The
two consumers are `GET /api/v1/models` and `tokenbadger models`, byte-identical
for one pinned window/grain/sense/scope. The surface is
`web/static/models.js` on the `#/models` page; its page-local URL params are
`grain`, `sense`, `hide`, `mode` and `panel`. The PA-provisional readings
behind the implementation are recorded in
[the plan's §9](r3-models-plan.md#9-pa-provisional-decisions-recorded-here).

Two R6 follow-ups closed the review's gaps here. The Abs/% toggle now travels
in the URL as `mode` (`pct|abs`, default `pct`), so a shared link reproduces the
table (R3 review P2-4, closed 2026-10-22). `panel`
(`efficiency|providers`) is a scroll-only selector: it scrolls the named card
into view and changes no data (PA-R6-2), which is what lets the retired
`#/performance?view=…` hashes land on the right Models card.

## 9. Settled by principles

1. Settled (PD): min-output floor = the one global R0 constant — 1k output tokens, shared with Cache cold-heavy.
2. Settled (PD): grain default = SINGLE surface default grain for all model rows (comparability); selector changes it surface-wide.
3. Settled (PD): cost-per-output denominator = recorded output tokens as billed.
4. Settled (PB): tags are append-only with supersede/tombstone records; display derives from current state (owner ruling 2026-10-21).
5. Settled (PE): dollar cells hover split + click calculation view (provisional under PA) — see ledger controls.
