---
title: "A token mix and a rate card are all a price needs — and a null is never a zero"
date: 2026-12-07
status: accepted
stage: BUILT
next: "Graduate to docs/reference/"
tags: [design, pricing, cost, capacity, subscription, repricer]
summary: "The repricer as the project's core primitive: a per-request token mix plus a versioned rate card in, a priced workload out; a subscription capacity model at 100% utilization; base-plus-spill routing; and the three senses of cost — actual, shadow, amortized — kept strictly separate."
vantage:
  status-chip: true
---

# A token mix and a rate card are all a price needs — and a null is never a zero

**Status:** 2026-12-07 (verified against `db72f8f`). Built: the pure repricer, null-never-zero semantics, pinned metered cards, `fee ÷ capacity` subscription shadow model, R0 blended-dollar formula, and unified cross-channel MPI normalization layer (`unified.go`, `mpi.go`, `cmd/tokenbadger/pricing.go` `tokenbadger pricing index`) ship in `internal/pricing/`; schedule-aware rate cards with peak/holiday/adjusted-working-day calendars, separate `fees` lines, served-endpoint mismatch downgrades, and `price_gap` tracking ship in `internal/pricing/schedule.go`; account-pool aliasing (`OQ-PM5`), per-project `estimated` amortization (`OQ-PM3`), and the branch-explicit base-plus-spill greedy allocator ([§7](#7-base-plus-spill)) ship in `internal/pricing/capacity.go`, `internal/config/config.go`, and `internal/pricing/spill.go`; human recorded verdicts (`verdicts` table in schema v8, `CostPerKeptOutcome`, and `tokenbadger verdict record|list`) ship in `internal/ledger/verdicts.go` and `cmd/tokenbadger/verdict.go`; the opt-in, spend-capped cache-quota matched-pair experiment harness (`tokenbadger pricing experiment`) ships in `internal/quota/cache_experiment.go` and `cmd/tokenbadger/pricing.go`; metadata-only work-deployment aggregate ingestion with two-dimensional coverage (`tokenbadger pricing work-import`) ships in `internal/pricing/workmeta.go` and `cmd/tokenbadger/pricing.go`; exact pico-dollar Bedrock and Copilot catalog pricing ships in `internal/ledger/price/`; empirically fitted Claude quota weights are embedded in `internal/ledger/quotaweights/` (via `tools/pricing_index.py`); and quota window/edge tracking and cache-lifetime analysis ship in `internal/quota/`. All seven open questions ([OQ-PM1](#18-decision-ledger)–[OQ-PM7](#18-decision-ledger)) are settled as designer decisions (overturnable by the owner) and built in the [Decision Ledger](#18-decision-ledger). Original rates, limits, and corpus facts were verified 2026-09-21 (with subsequent routing-era updates recorded in [provider-routing-eras](../reference/provider-routing-eras.md)).

> **In short.** The repricer is a pure function from a per-request token mix and a versioned rate card to what that exact workload would have cost on a named provider. Every other number this project produces — a subscription's effective rate, a base-plus-spill routing rule, the three senses of cost — is derived from it, and its one non-negotiable rule is that an unavailable token field makes the price **null**, never zero.

**Why it matters.** The historical corpus is overwhelmingly subscription traffic that produces no marginal dollar cost, so the only way to compare one regime against another is to price the token mix at list rates. Get the mix wrong and the repricer returns a confident, wrong counterfactual — which is exactly what happens today on the Claude path, where the wire-bridge zeroes input and cache tokens, so a naive price over that workload is confidently wrong on three of four fields at once.

**The shape.** A **workload** (a multiset of usage events) and a **rate card** (versioned, named, per-field, with each field marked billed or unbilled) go into the repricer. Its output feeds a **capacity model** (`fee ÷ capacity` per window, at 100% utilization), a **base-plus-spill allocator** (sunk subscription capacity absorbs the tokens most expensive at API rates), and **three cost columns** — actual, shadow, amortized — that answer different questions and are never summed.

**Cost.** It forecloses a single blended $/M and a single "total cost" number: the three cost kinds stay in separate columns, and amortized cost is null wherever capacity is unmeasured — which today is every subscription except where the Codex window-state series gives a lower bound. It commits us to maintaining a sourced, dated rate card **on a pinned route** — prompt caches are per endpoint, so an unpinned marketplace route can invert the saving ([§4.4](#44-pinning-is-a-precondition-of-the-saving)) — and to one experiment that spends quota to settle whether cache reads consume the allowance.

**Start at [§3](#3-the-repricer)** — the repricer. The capacity model, the routing rule and the cost semantics all fall out of it.

**Needs your ruling:** None.

**Reads with:** [`price-model-plan.md`](price-model-plan.md) (execution plan for the remaining unbuilt repricer, allocator, verdict, experiment, and work-metadata surfaces), [usage-ledger](usage-ledger.md) (the event contract this prices; its fields and fidelity labels are assumed here, not redefined), [the SQLite usage ledger](sqlite-usage-ledger.md), [rate-limit-capacity](../research/rate-limit-capacity.md) (the measurement method behind [§5](#5-the-capacity-model-at-100-utilization) — referenced, not restated), [rate-cards](../reference/rate-cards.md) (the data half of [§4](#4-the-rate-card) — the rows and their provenance), [personal-pricing-index](../reference/personal-pricing-index.md) (the workload-anchored MPI built on this model), [provider-routing-eras](../reference/provider-routing-eras.md) (subsequent pinned-route eras), [provider-cost-comparison](../research/provider-cost-comparison.md) (the Kilo-vs-OpenRouter card comparison), [provider-billing-apis](../research/provider-billing-apis.md) (the work-deployment surfaces), [data-sufficiency](../research/data-sufficiency.md) (what the corpus can and cannot price).

**Scope note.** This doc is the pricing half of the pair. The ledger records what happened; this doc turns what happened into a price. It does not restate the event contract, the dedupe identity, or the storage decision — those live in [usage-ledger](usage-ledger.md).

---

## 1. What this decides

One primitive and three derivations:

1. **The repricer** — `price(workload, rate_card) → priced_workload`. Input is a per-request token mix plus a versioned rate card; output is what that exact workload would have cost on the card's named provider. This is the only place tokens become dollars.
2. **The capacity model** — what a subscription's flat fee buys per token, at 100% utilization, per window and per model.
3. **Base plus spill** — a capped subscription as base load and metered API as spillover, with the split, the decision variable, and the routing rule that follows.
4. **The three senses of cost** — actual (nullable), shadow (list-rate equivalent) and amortized (fee ÷ capacity) — and which question each answers.

Two things constrain all four and are stated once, here:

- **Tokens are the primitive.** `cost = Σ(tokens × rate)` over fields. An accurate token mix is the input to every price question, including for providers not yet used, because a card for a provider never called still prices a workload observed elsewhere.
- **A null is never a zero.** An unavailable token field, an unmatched model, or an unmeasured capacity produces a **null**, never a `0`, at every layer: the event price, the workload total, and the aggregate. This is the error mode the project exists to prevent ([usage-ledger §4.3](usage-ledger.md#43-what-null-means)), and it is restated here because pricing is where it is easiest to violate.

## 2. Non-goals

| Out of scope | Why |
| :--- | :--- |
| A single blended $/M headline | It hides the field mix, and the field mix is the lever: at the measured 97.4% cache-hit rate the input side is nearly free and output and fresh input dominate. One blended rate is exactly the number that cannot answer a routing question. |
| A single "total cost" column | The three cost kinds answer different questions ([§8](#8-what-cost-means-per-regime)). Summing them produces a number that is neither a bill nor a comparison. |
| Live enforcement, budget gates, in-path steering | Post-hoc advice is the goal; a repricer reads history. The wire-bridge's own contract forbids in-path recording (2026-09-21 environment inventory). |
| Deriving quality from rework, corrections, retries or diff churn | Rejected by user ruling: the signal is not recoverable from a vibe-coding workflow. Quality is a recorded human verdict ([§9](#9-the-recorded-verdict)). |
| A per-request dollar where the provider exposes none | Kilo returns `cost_microdollars` per response but the wire-bridge drops it, and no read-back exists ([data-sufficiency §2.2](../research/data-sufficiency.md#22-needs-more-logging-or-a-local-change)). The per-event dollar is null there by construction, not by omission. |
| Measuring utilization | The ruled quantity is **capacity** — what one window holds — not how full it currently is ([§5](#5-the-capacity-model-at-100-utilization)). |
| Currencies other than USD | Single-currency by decision; multi-currency is not a v1 concern. |
| Predicting future price or capacity | A card is a dated fact; a capacity is a measurement. Extrapolation is not a price. |

## 3. The repricer

The repricer is the project's core primitive. Everything else in this doc is a consumer of it.

### 3.1 The two inputs

**A workload** *(coined here)* is a finite multiset of usage events over a time window, where each event is the ledger's per-response record: one token mix, one model, one timestamp, one source, one credential, and a **fidelity** per token field. Fidelity is three-valued and comes from the ledger:

| Fidelity | Value | Meaning for pricing |
| :--- | :--- | :--- |
| `observed` | a number | The source reported this field and its route preserves it. A genuine zero is `observed`. |
| `estimated` | a number | A number was computed with a named basis. Priceable, but the price inherits the estimate's provenance. |
| `unavailable` | null | The field was not produced, or its route destroys it. **Not priceable.** |

A workload may be a single event, a session, a project, a day, or a named experiment arm. It is defined by a selection query, and its membership is recorded so a price can be reproduced.

**A rate card** *(coined here)* is a versioned, named schedule of list prices for one provider/model/endpoint, in USD per 1,000,000 tokens, with a validity window per row. Its shape is in [§4](#4-the-rate-card).

### 3.2 The computation

For an event `e`, a card `c`, and the event's timestamp `t`:

```text
cost_event(e, c, t) =
    Σ over fields f in {input, output, cache_read, cache_write} of
        billed(c, f) ? e[f].value × rate(c, f, t) / 1_000_000 : 0
```

with the resolution rules:

- `rate(c, f, t)` selects the card row whose `[effective_from, effective_to)` contains `t`, then applies the peak multiplier if `t` falls inside one of that row's peak windows — resolved in the window's own **timezone** and against the card's **holiday/adjusted-day calendar**, not merely by UTC hour ([§4.5](#45-time-dependent-rates-and-purchase-tax)). A row with no peak term applies one flat rate.
- `cost_event` is **inference only**. A purchase tax or platform fee is a **separate component** applied once to the workload's inference total, never folded into a per-token rate ([§4.5](#45-time-dependent-rates-and-purchase-tax)).
- `billed(c, f)` is a **property of the card**, not of the event. `billed = true` means the provider charges per token for that field, so a missing count makes the price undefined. `billed = false` means the provider's rate for that field is exactly `0` for all values (for example DeepSeek's implicit prefix caching, where a cache miss *is* the write and no write line is billed), so a missing count contributes `0` — and that `0` is a **stated fact about the card**, not a coalesce of a null.
- `reasoning_tokens` is never added. It is a subset of `output_tokens` in every observed store, and no observed card prices it separately; the card must say so explicitly (`billed: false, reason: subset_of_output`) rather than leaving it to a reader.
- `total_tokens_reported` is never added. It is a cross-check field and it already contains the cache reads.

**The load-bearing rule.** If any field with `billed(c, f) = true` has `fidelity = unavailable` on the event, `cost_event` is **undefined — null** — not a partial sum. The reason is recorded (`field_unavailable` with the field name). A partial sum presented as an event price is the confidently-wrong counterfactual this project exists to prevent: an event whose `input_tokens` reads `0` with fidelity `unavailable` (the bridge→Kilo Claude path) would otherwise price as if the prompt were free.

> [!WARNING]
> The trap is a **zero value with `unavailable` fidelity**. Claude's transcripts on the bridge path carry `input_tokens: 0` and `cache_read_input_tokens: 0` with a schema that is intact and values that are not (2026-09-21 corpus inventory). The repricer must branch on fidelity, never on the value. A genuine `observed` zero prices normally; an `unavailable` zero makes the price null. Any implementation that tests `value == 0` instead of `fidelity == unavailable` is wrong in a way that compiles and passes a smoke test.

### 3.3 The output

`price` returns, per event, one of:

- a **complete cost** — every billed field was present with `observed` or `estimated` fidelity; and
- a **null cost** with a reason, otherwise.

The workload total is not a single number. It is the ledger's aggregate shape ([usage-ledger §4.4](usage-ledger.md#44-aggregates-and-null)):

```text
priced_workload {
    card_id, card_version
    events:        [ {event_id, cost: number | null, reason, priced_fields: {...}} ]
    sum_known:     Σ of non-null event costs
    count_known:   number of events with a complete cost
    count_unavailable: number of null events
    coverage:      count_known / (count_known + count_unavailable)
    components:    {input, output, cache_read, cache_write}   # each with its own coverage
    rate_segments: [ {segment_id, effective_from, effective_to, multiplier, events} ]
    fees:          [ {component_id, kind, basis, multiplier, floor, recoverable} ]
}
```

Rules:

- `coverage = 0` ⇒ `sum_known` is **null**, and the report says "no priceable data", not `$0.00`.
- `0 < coverage < 1` ⇒ `sum_known` is reported **with** its coverage, and the report says plainly that it is a partial price, never a total.
- The component breakdown exists so a reader can see *which* field is missing; a component is never presented as the event's price.
- `rate_segments` and `fees` make a reprice self-describing: a historical number can say **which** peak/off-peak window and **which** purchase multiplier produced it ([§4.5](#45-time-dependent-rates-and-purchase-tax)). A segment or fee the run did not apply is absent, never zero.
- An **empty workload** prices to null with reason `empty`, not `0`: a zero would be indistinguishable from a workload that genuinely cost nothing.
- A workload whose events all price to a genuine `$0` (a free model) is `sum_known = 0` with full coverage. That is a real zero and it is reported as one.

### 3.4 Accuracy preconditions

A price is only as good as five preconditions. Each is checkable, and a failure downgrades the result rather than being absorbed silently:

- **A1 — field completeness.** Every billed field is `observed` (preferred) or `estimated` (labelled). `unavailable` ⇒ null.
- **A2 — served-model identity.** The card's model key matches the model the provider *served*, not merely the model requested. The corpus records silent substitution: 108 pi records requested `glm-4.6` and carry `message.responseModel: "glm-5.3-flash"` ([rate-limit-capacity §6.3](../research/rate-limit-capacity.md#63-silent-model-routing-changes)). If only the requested model is known, the price is `estimated`, not `observed`.
- **A3 — temporal validity.** The rate row's effective window contains the event timestamp. A price computed against a row that did not yet exist (or had expired) is a **historical** price, labelled with the card version, not a bill.
- **A4 — dedupe.** The event is one upstream response counted once. Pricing pre-dedupe Claude records multiplies the answer by up to 3.36× on one measured session ([usage-ledger §3.1](usage-ledger.md#31-blind-spot-one-claude-zeroes-its-own-accounting)).
- **A5 — timezone and peak.** Timestamps are UTC, and a card's peak windows are applied in UTC. DeepSeek's peak windows are 01:00–04:00 and 06:00–10:00 UTC Mon–Fri ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21); a local-time interpretation shifts roughly a third of a day into the wrong column.

> **A zeroed input field yields a confidently wrong counterfactual.** That single sentence is the reason the repricer is a pure function with an explicit null path instead of a formula plus a `COALESCE`. It is also why [§15](#15-holes-closed-by-name) closes "a missing rate" and "an unknown model id" as first-class outcomes rather than errors.

### 3.5 Purity, recomputation, one writer

- `price` is a **pure function** of `(workload, card_version)`. The same inputs produce the same output, byte for byte. This is what makes a historical price reproducible.
- Events are never mutated ([usage-ledger P2](usage-ledger.md#1-goal)). A new card or a corrected rate is a **recomputation**, keyed by `(workload_id, card_version)`, whose prior result is retained so a report can name the card that produced a historical number.
- The **pricing job** is the sole writer of derived cost rows; the **card file** is append-only and is the sole writer's own input ([§13](#13-one-writer-and-triggers)). No report writes a price.

## 4. The rate card

### 4.1 Shape

```text
rate_card {
    card_id      # stable name, e.g. "openrouter/deepseek-v4.1-flash/deepinfra"
    provider     # the named provider the output is priced "on"
    model_key    # normalized model identity; may be a marketplace path
    endpoint     # pinned upstream, where a marketplace has many
    currency     # "USD" (single-currency by decision)
    unit         # "USD per 1_000_000 tokens"
    version      # monotonic; the whole card is stamped
    rows: [
        {
            effective_from, effective_to    # UTC; effective_to null = open
            fields: {
                input:       { rate, billed: true }
                output:      { rate, billed: true }
                cache_read:  { rate, billed: true }
                cache_write: { rate: 0,    billed: false }   # stated, not coalesced
                reasoning:   { billed: false, reason: "subset_of_output" }
            }
            peak: { windows: [ {days, start_utc, end_utc, timezone, calendar} ], multiplier } | null
            fees: [ {kind, basis, value, unit, floor, recoverable, source_url} ]
            source_url, source_checked_at
        }
    ]
}
```

- **`billed` is explicit per field.** A card that omits the flag is invalid, because the difference between "this field costs $0" and "this field's count is unknown" is the whole design.
- **`source_url` and `source_checked_at` are mandatory.** A rate without a source and a date is a guess; the project already has one cautionary example of a harness applying its own table and then measuring a perfect fit to it ([data-sufficiency §3.1](../research/data-sufficiency.md#31-a-perfect-fit-is-not-evidence-of-correct-billing)).
- **Units are stated once per card.** Rates are per 1,000,000 tokens; a card in per-1,000 units is rejected rather than silently rescaled.
- **Cache-write semantics vary by provider and need a unit variant.** Most cards price a write per token; Google bills cache as **storage** at $1.00 per million-token-hour ([Gemini pricing](https://ai.google.dev/gemini-api/docs/pricing), checked 2026-09-21). A four-field per-token schema mis-prices Google unless the write field carries a `unit` annotation (`per_token` vs `per_token_hour`). This is a known coercion, documented rather than hidden.
- **A peak window carries a timezone and a calendar, and a card carries its fees.** A `peak` term with no `calendar` prices holidays at peak; a card with no `fees` list understates all-in cost. Both are stated in [§4.5](#45-time-dependent-rates-and-purchase-tax).

### 4.2 Matching and the three outcomes

Matching a model string to a card is versioned and has exactly three outcomes, mirroring the ledger's rule:

1. **Exact** on the served model string.
2. **Normalized** through an explicit alias map: strip a context-window suffix such as `[1m]`, strip a `provider/` prefix, lowercase.
3. **No match** ⇒ `cost = null`, and the run appends one `price_gap` row per distinct `(model_key, card_id)`. It never borrows a nearby model's rate and never writes `0`.

### 4.3 Which cards exist in v1

The **rows** live in the reference document, not here: [rate-cards](../reference/rate-cards.md) is the data half of this section, carrying per-model rates, provenance and the row schema. This section states only the namespace rule that governs them.

Two namespaces, never mixed:

- **Observed routes** — a card per model the corpus actually used, sourced and dated. This is what makes shadow cost non-null for real events. The dominant ones: the Kilo `deepseek/deepseek-v4.1-flash` card, the z.ai GLM family, the `openai-codex` GPTs, and Copilot's bare vendor names.
- **Candidate routes** — cards for providers not yet used, so the repricer can answer "what would this exact workload have cost on X". A candidate card never prices a real event's `shadow` (that would be a counterfactual masquerading as a comparison of what happened); it prices a **comparison report** only.

**The observed-route set loses GLM at lapse.** The operator's GLM subscription lapses on **2026-09-30** and is not renewed (operator ruling, 2026-09-21; see the [Decision Ledger](#18-decision-ledger)). The z.ai rows stay in [rate-cards](../reference/rate-cards.md) as historical comparators, but no GLM route is retained as a default or as a candidate, so a post-lapse workload that names GLM prices to `no_card` — a `price_gap`, never a borrowed rate.

The measured comparison already has a worked example: the same 24-hour workload costs $8.88 on Kilo's flat card and $4.44 on OpenRouter off-peak, where the OpenRouter figure holds the Kilo-measured cache-hit rate **equal by assumption** rather than by measuring `h` on that host ([repricing-method §4.4](../research/repricing-method.md#44-a-hit-rate-is-a-workload-property-not-a-provider-constant)); the hit rate moves the absolute dollars by 12× while leaving the ranking unchanged at equal time-of-day ([provider-cost-comparison](../research/provider-cost-comparison.md); Kilo rates read from the [`/models` API](https://api.kilo.ai/api/gateway/models) and OpenRouter from [`/models`](https://openrouter.ai/api/v1/models), both checked 2026-09-21).

The Kilo side of that comparison has since hardened from a fitted estimate to a measured fact. On the ten days whose token mix is consistent with the card, recomputing `0.30·uncached_input + 1.20·output + 0.006·cache_read` from the day totals reproduces Kilo's reported `total_cost` **to four decimal places** (total $60.4771 recomputed vs $60.4771 reported), and the cache-hit share solved from those days is 97.9% / 97.7% / 97.3% for 2026-09-19/20/21 — independently confirming the 97.4% measured locally. So the Kilo card and the Kilo hit rate are both measured; **default-route migration is evidence-gated, not schedule-gated**: a route becomes the default only after a pinned rehost measures its cache hit rate at or above break-even (≈89.5% vs. Kilo) and its all-in, fee-inclusive cost beats the incumbent on the same window, reporting a comparison rather than a recommendation until then ([OQ-PM6](#18-decision-ledger), designer decision; owner may overturn). On the personal corpus that threshold was subsequently cleared in Era 2 (2026-10-07, StreamLake-pinned OpenRouter at 97.7%–98.2% cache hit) and Era 3 (2026-10-29, Morph-first `:floor` — see [provider-routing-eras](../reference/provider-routing-eras.md)); the measured Kilo-vs-OpenRouter comparison is in [provider-cost-comparison](../research/provider-cost-comparison.md), not restated here.

### 4.4 Pinning is a precondition of the saving

A marketplace card names an **endpoint** ([§4.1](#41-shape)), but a card is a *price list*, not a routing instruction: on its own it does not make a request land there. OpenRouter lists 22 endpoints for `deepseek/deepseek-v4.1-flash` and load-balances across them by default, so an unpinned request is served by whichever endpoint the router picks ([OpenRouter endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints), checked 2026-09-21). Prompt caches, however, live **per provider/endpoint** — a prefix warmed on one endpoint is a cache miss on another. The route, not just the rate, is therefore part of the price.

Two ways to pin, and they are not equivalent:

| Form | Mechanism | Guarantee | Cost |
| :--- | :--- | :--- | :--- |
| **Hard pin** | `only: [<endpoint>]` with `allow_fallbacks: false` | The request is served by the named endpoint or it fails; the card's endpoint is the served endpoint. | No fallback: an endpoint outage is a failed request, not a dearer one. |
| **Ordered preference** | `order: [<endpoint>, …]` with `allow_fallbacks: true` | The named endpoint is preferred, but any other may serve. | Availability is preserved, and so is the risk that the priced card is not the card that served the request. |

**The cache-affinity signal keeps a session on one endpoint.** Even a preference-ordered route can rotate endpoints between requests, discarding the prefix a session just warmed. A session identifier (`x-session-id` / `session_id` / `prompt_cache_key`) tells the router to keep the session sticky so its prefix stays warm.

**Why an unpinned route can invert the saving.** The saving *is* the cache-read price on a large, warm prefix; break the prefix and the input line reverts to the cache-miss rate. On this workload the input line is about **$10 at a 97.3% hit rate and about $110 at 50%** — a >10× swing that exceeds any headline rate difference between the two gateways. Cache-read rates also vary roughly 10× across the 22 endpoints ($0.003 to $0.04/M), worth about $3.90 versus $52 on 1,300M cache-read tokens alone, so pinning also selects which cache-read rate applies. Pinning is therefore a **precondition** of the saving, not an optimisation applied after it. The measurement behind both figures, and the ≈89.5% break-even below which OpenRouter off-peak loses to Kilo, are in [provider-cost-comparison](../research/provider-cost-comparison.md).

**The card names the route it assumes; the event records the route that served.** A card that names a marketplace endpoint is a claim about a pinned route. Pricing a workload on that card without the pin is a counterfactual about a route that did not serve the request. Where the served endpoint is observable, the repricer records it, and where it differs from the card's endpoint the price is downgraded to `estimated` or nulled — the same rule as served-model identity ([§3.4 A2](#34-accuracy-preconditions)).

> [!NOTE]
> **The pi mechanism, as evidence of what the harness can do — not as a build task.** pi exposes the pin as `providers.openrouter.modelOverrides."<model>".compat.openRouterRouting`, an object **sent as-is in the request's `provider` field** — `only`, `order`, `allow_fallbacks`, `ignore`, `sort`, `max_price` and the rest (pi harness docs `docs/models.md`, read in-jail 2026-09-21). Two cache-locality knobs sit beside it: `sendSessionAffinityHeaders` with `sessionAffinityFormat: "openrouter"` sends `x-session-id`, and the **prompt-cache lifetime** tier (`cacheRetention: "short" | "long"`, env default `PI_CACHE_RETENTION`, with `supportsLongCacheRetention` on the model's `compat` block deciding whether the long tier is honored) states the backing cache lifetime. A model whose `compat` does not accept the tier a request used is never warmed, so a newly rehosted model needs that value set once its real cache lifetime is known.

### 4.5 Time-dependent rates and purchase tax

The card schema carries a `peak` term and [§3.2](#32-the-computation) already resolves a rate by event timestamp. Two things a flat, tax-free reading of a per-token rate gets wrong, and both are live on this workload.

**A peak window is a timezone plus a calendar, not a UTC hour list.** DeepSeek's own card is the worked example: peak is 01:00–04:00 and 06:00–10:00 UTC, Monday–Friday, **excluding Chinese public holidays**, and the notice on the top-up page adds that weekends with **adjusted working days** (make-up workdays) and Chinese public holidays are billed at off-peak ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21; the adjusted-working-day notice is operator-supplied, read on the top-up page 2026-09-21). The card's `peak` term must therefore carry:

- the **timezone** the window is expressed in — DeepSeek's is UTC; a card written in local time would shift roughly a third of a day into the wrong column ([§3.4 A5](#34-accuracy-preconditions));
- the **calendar** that suppresses the window (a named public-holiday set and an adjusted-working-day set), so a Chinese holiday prices off-peak instead of at peak by default; and
- the **base column** the multiplier applies to — DeepSeek's off-peak is half of peak, so the card names which column is the base and `peak.multiplier` selects the other.

A card with peak windows but no calendar silently prices holidays at peak. Peak is 35 hours of a 168-hour week (21%), so the error is bounded — and one-way, always overstating cost. In EDT the windows fall at 21:00–00:00 and 02:00–06:00, i.e. overnight locally.

**Purchase tax and platform fees are separate components, never smeared into the per-token rate.** They are charged on the **top-up**, not on tokens: they depend on the payment rail, they carry fee floors, and they are real dollars only when the account is funded. Folding one into a per-token rate would be wrong for a workload that never draws the funded balance, wrong across payment rails, and would hide the floor. The two live examples:

| Component | Route | Value | Basis | Provenance |
| :--- | :--- | :--- | :--- | :--- |
| VAT | DeepSeek direct | 6% | top-up amount | **operator-supplied**: the top-up page reads "Total excluding tax $10.00 + VAT (6%) $0.60", total $10.60, seen on the operator's own page 2026-09-21. Recoverable by a business; the card marks `recoverable`. |
| Platform / credit-purchase fee | OpenRouter | 5.5% on card, 5% on crypto; fee floor $0.80 on card, none on crypto; no minimum spend | purchase amount | published ([rate-cards §7](../reference/rate-cards.md#7-non-token-cost-components); [OpenRouter pricing](https://openrouter.ai/pricing), checked 2026-09-21) |

The card therefore carries a `fees` list beside its per-field rates, and the repricer computes `all_in = inference × k_fee`, reported as its own line. This is why OpenRouter can beat DeepSeek direct **after** tax even though DeepSeek's list rate is lower: DeepSeek's 6% VAT exceeds OpenRouter's 5.5% platform fee, and OpenRouter carries no peak surcharge and so needs no China calendar at all ([provider-cost-comparison](../research/provider-cost-comparison.md)). A card's `rate` fields stay inference-only; the fee never enters them. An unrecoverable VAT and a platform fee are not the same dollar, so the report shows gross and net-of-recoverable separately and never presents one as the other.

**A reprice reports which rate and which fee it applied.** A repriced workload names the `rate_segments` it used (which peak/off-peak window each event fell in, and the multiplier) and the `fees` it applied (which purchase multiplier, and whether the tax is recoverable), so a historical number can say *which* window and *which* top-up assumption produced it ([§3.3](#33-the-output)). The recomputation key stays `(workload_id, card_version)` ([§3.5](#35-purity-recomputation-one-writer)); the segment and fee are outputs, not hidden state.

> [!WARNING]
> **DeepSeek's first-party model id changed on 2026-09-10.** DeepSeek dropped the version from the id, so the direct-API model is now `deepseek-flash`; `deepseek-v4.1-flash` is the marketplace slug. A config that calls DeepSeek directly on the old id must be updated (operator-supplied, 2026-09-21). The card's `model_key` and its `model_id_reported` ([§4.2](#42-matching-and-the-three-outcomes)) must not be collapsed: the marketplace slug and the first-party id are different identities that happen to price the same model.

## 5. The capacity model at 100% utilization

The user's ruling is that **capacity, not utilization, is the quantity of interest**, and every cost figure assumes **100% utilization**. This section states what that means; the measurement method lives in [rate-limit-capacity](../research/rate-limit-capacity.md) and is referenced, not restated.

### 5.1 The arithmetic

A subscription window is `(credential, account, pool, window_class, window_minutes)`. Let `C` be the window's capacity in the provider's own quota units and `fee` the flat charge for that window. Then:

```text
capacity_tokens(mix)  =  C / weighted_average over tokens of a[model, field]
amortized_rate        =  fee / capacity_tokens(mix)          # USD per token
amortized_cost(W)     =  tokens(W) × amortized_rate
```

where `a[model, field]` is the provider's **quota weight per token** for that model and field. The weight is the unpublished primitive; the method for measuring it is [rate-limit-capacity §3.5](../research/rate-limit-capacity.md#35-the-arithmetic).

Three consequences that must be stated, because each is a place a plausible implementation goes wrong:

- **Capacity is per window and per model.** A capacity measured on one model mix does not transfer to another mix; every capacity carries the mix it was measured at. Reporting one capacity for a subscription across all models is a category error.
- **`fee / capacity` is a counterfactual rate, not spend.** At 100% utilization it is the *floor* cost per token. At any utilization below 100% the realized cost per token is higher (`fee / actual_consumption`). The user asked for the floor, so the ledger reports the floor — labelled as a counterfactual, never as a bill.
- **Unmeasured capacity ⇒ null amortized cost.** Today, no subscription publishes its window capacity ([rate-limit-capacity §1](../research/rate-limit-capacity.md#1-what-the-providers-publish-and-what-they-withhold)); the one store with a window *level* is Codex's rollout `rate_limits`, which bounds a 7-day window from below at 94% of a ~721M-token traversal ([rate-limit-capacity §4.1](../research/rate-limit-capacity.md#41-what-the-corpus-already-bounds-without-any-new-instrumentation)). Where there is no measurement, `amortized_rate` is **null**, never a placeholder rate and never `fee / (observed tokens)`.
- **Pool topology: per account pool, defaulting to one pool per distinct credential.** Capacity is modeled per account pool, defaulting to one pool per distinct credential until the operator declares shared-account aliases in config; confirmed shared credentials are merged into one pool and reported explicitly as shared ([OQ-PM5](#18-decision-ledger), designer decision; owner may overturn).
- **Project amortization is an `estimated` allocation, never a bill.** Fleet-level capacity and amortized rate are the canonical account/window truth. Per-project amortization allocates window capacity by observed quota-weight share per window, labelled `estimated` with coverage, never presented as actual spend, and `null` wherever capacity is unmeasured ([OQ-PM3](#18-decision-ledger), designer decision; owner may overturn).

### 5.2 Why window shape matters at the same total

Two windows can hold the same total and not be worth the same per token:

- A **rolling 5-hour window** refills continuously, so a token spent now competes with tokens in the next 5 hours. Its marginal value is roughly steady; the capacity is a *rate*.
- A **fixed weekly cap** has a deadline: unused capacity is lost at the reset. Its marginal value rises as the reset approaches, and the last tokens before a reset are worth close to nothing if they would otherwise go unused — the capacity is *use it or lose it*.

At the 100% utilization assumption both windows are fully used, so the **average** amortized rate is the same arithmetic (`fee / capacity`). What differs is the **marginal** rule that drives [§6](#6-does-a-cache-read-consume-quota) and [§7](#7-base-plus-spill):

- Under a rolling window, base-plus-spill is a steady-state split: the subscription absorbs its capacity every window, and the rest spills.
- Under a fixed cap, the split is **deadline-aware**: as the reset approaches with capacity unused, the subscription should absorb work it would otherwise spill, because the alternative is losing the capacity. A routing rule that ignores the reset treats a fixed cap as if it refilled, and leaves quota on the floor.

Claude's 5-hour session window is documented as rolling; Codex's 5-hour and 7-day windows are observed as fixed (`resets_at` constant within a window) ([rate-limit-capacity §3.3](../research/rate-limit-capacity.md#33-window-boundaries-fixed-versus-rolling)).

## 6. Does a cache read consume quota?

This is a **first-class open empirical question**, not an assumption. It decides whether a high cache-hit rate multiplies capacity or merely cheapens the input line, and therefore it decides the routing rule in [§7](#7-base-plus-spill).

### 6.1 The two branches, modelled

Let `a[cache_read]` be the quota weight of a cache-read token, normalized so `a[input] = 1`. The user's measured hit rate is **97.4%** ([provider-cost-comparison](../research/provider-cost-comparison.md)), so almost all prompt volume is cache reads, and the branch choice changes capacity by roughly an order of magnitude:

- **Branch A — cache reads consume quota (`a[cache_read] > 0`).** The window fills with cache reads. A high hit rate does **not** multiply capacity; it only shifts which field consumes it. If the weight is price-proportional (the Anthropic API prior: cache read 0.1× input), a cache-heavy workload consumes the window at a tenth the rate of fresh input per token — cheap, but not free.
- **Branch B — cache reads do not consume quota (`a[cache_read] ≈ 0`).** A high hit rate **multiplies** capacity: for a prompt-dominated workload the window holds roughly `1 / (1 − h)` times more *total* prompt tokens, because only fresh input and output draw on it. At `h = 0.974` that is a ~38× multiplier on prompt volume.

The model must carry both, because the routing advice inverts between them and the evidence does not yet decide. The capacity equation in [§5.1](#51-the-arithmetic) already accommodates both: it is `a[cache_read]` that is unknown, not the shape of the formula.

### 6.2 The test

The test is a **matched-pair experiment on a window-state channel**, specified in full at [rate-limit-capacity §5](../research/rate-limit-capacity.md#5-the-cache-question-as-a-designed-experiment): read the provider's own consumption fraction `s` immediately before and after each request; run Arm A (warm read: same prompt twice in one session, `cache_read ≈ P`, `cache_write ≈ 0`), Arm B (cold write: same prompt in a fresh session, `cache_read ≈ 0`, `cache_write ≈ P`), and Arm C (output control: same warm prefix, vary output length); repeat at two or three prompt sizes to separate a per-request constant from a per-token term. Hold model, endpoint, system prompt, context length, tool payload, effort, service tier, account and window constant, and let nothing else share the window.

The result is read as a set of weights `a[cache_read]`, `a[input]`, `a[output]`, `a[cache_write]` with fit uncertainty, or as `unmeasured`. A single pair is a detection, not a weight. The decisive observable: if `Δs` for a warm read is zero while a fresh-input request of the same size moves `s`, cache reads are free against the window (Branch B).

**Execution and spend bounds.** The experiment harness runs only as an explicit, on-demand command targeting one operator-selected isolated account that exposes a per-request window-state channel — never automatically and never on a timer ([OQ-PM1](#18-decision-ledger), designer decision; owner may overturn). Each run is capped at **one window on one isolated account and at most 36 matched requests by default** (configurable via an explicit flag, hard ceiling one window), aborting immediately on any window contamination from outside traffic or unexpected quota jump; a full-window burn is treated as a failed/aborted experiment rather than an expected cost ([OQ-PM7](#18-decision-ledger), designer decision; owner may overturn).

> [!IMPORTANT]
> Until this test is run, no routing recommendation may be presented as settled. The design **models both branches**, and any advice derived from a branch carries the branch as an assumption. This is the one place where the honest output is "it depends on an experiment we have not run".

## 7. Base plus spill

A capped subscription is **sunk** capacity; metered API is the **spillover**. The goal is not to minimize tokens but to maximize the API-rate value the sunk capacity absorbs.

### 7.1 The split and the decision variable

For a window with capacity `C` (in quota units) and a workload `W`:

```text
quota_demand(W)  = Σ over events e, fields f of  e[f].value × a[e.model, f]
value_density(e) = shadow_cost(e at the spill card) / quota_demand(e)
```

- `value_density` is the **decision variable**. It is dollars of API-rate value per unit of the scarce resource. It is high for tokens that are expensive at API rates and cheap against the window, and low for the reverse.
- The allocation is a greedy fill: sort workload units by `value_density` descending and absorb into the base until `C` is reached; the remainder spills. For a linear objective this greedy fill is optimal, and it is simple enough to explain in a report.
- `base_share = min(1, C / quota_demand(W))` at 100% utilization; the subscription is full by construction.

### 7.2 The routing rule, and how the cache answer flips it

At the observed rates, output is the most expensive field at API rates ($1.20/M on the Kilo card), fresh input next ($0.30/M), and cache reads are 2% of input ($0.006/M) ([Kilo `/models` API](https://api.kilo.ai/api/gateway/models), checked 2026-09-21; [provider-cost-comparison](../research/provider-cost-comparison.md)). So:

> **Because capped capacity is sunk, it should absorb the tokens most expensive at API rates — which is usually not the most numerous.** Route output-heavy and fresh-input-heavy work to the base; route the rest to the spill.

What happens to cache-heavy work depends on [§6](#6-does-a-cache-read-consume-quota):

| Quota weighting (Branch) | `value_density` of a cache read | Routing rule for cache-heavy work |
| :--- | :--- | :--- |
| Token-weighted, `a[cache_read] = 1` (Branch A) | `0.006 / 1 = 0.006` — the lowest of any field | **Spill it.** Spending quota on cache reads buys almost no API-rate value; cache-heavy work is the worst thing to put on the subscription. |
| Price-weighted, `a[cache_read] = 0.1` (Branch A) | `0.006 / 0.1 = 0.06` — still lowest | Spill it after output and fresh input; if the weight is *exactly* proportional to API price, `value_density` is uniform and any split is equivalent. |
| Cache reads free, `a[cache_read] = 0` (Branch B) | unbounded (`shadow > 0`, `quota ≈ 0`) | **Base it.** Cache-heavy work consumes almost none of the window, so it is the *best* thing to put on the subscription and it frees metered dollars for nothing. |

This is why [§6](#6-does-a-cache-read-consume-quota) is load-bearing: the same workload is the worst or the best base load depending on an unmeasured weight. A design that picks one branch and hides the assumption will produce a confident, wrong routing recommendation.

### 7.3 The split does not change the amortized rate

Spill is not a failure of the subscription and it does not raise the amortized rate. The amortized rate stays `fee / capacity` at 100% utilization; the spilled work carries its own shadow or actual cost at the spill card. A report shows:

```text
window {
    base_fee:        $X            # actual, window/account grain — the subscription charge
    amortized_rate:  fee / capacity # a derived ratio; never added to anything
    spilled_shadow:  $Y            # shadow at the spill card, with coverage
    spilled_actual:  $Z | null     # metered actual where the provider reports it
}
```

`base_fee + spilled_actual` is a legitimate total **spend** — two actual figures at their own grains. `amortized_rate` is a ratio and is never added to a dollar amount. The three cost kinds of [§8](#8-what-cost-means-per-regime) are never summed.

## 8. What cost means per regime

> [!NOTE]
> **Supersession note (2026-10-21, R0).** The owner's 2026-10-21 ruling makes a
> **blended dollar** canonical: `blended = actual(metered) + shadow(subscription)`.
> The prohibition below ("the three are never summed") targets adding a bill to
> a counterfactual **of the same tokens**; blended adds `actual` for metered
> usage to `shadow` for *subscription* usage, so the two operands never
> overlap. `amortized` remains a ratio and is still never a component of a
> total. This note records the ruling; it does not rewrite the argument below,
> which still governs per-row cost kinds.

Three distinct quantities, three different questions, three columns that never merge.

| Cost kind | Definition | Answers | Nullable, and when |
| :--- | :--- | :--- | :--- |
| **Actual** | Dollars actually incurred. | "What did I spend?" | Null by regime: a subscription or a marketplace credential that produces no per-event dollar ⇒ `none_by_regime`; a provider that reports nothing or is not yet reconciled ⇒ `not_yet_reconciled` / `no_provider_api`. |
| **Shadow** | What the tokens would have cost at a named card's **list rates**. | "What is this workload worth at API prices?" / "Which provider is cheaper for this exact mix?" | Null when no card matches the served model ([§4.2](#42-matching-and-the-three-outcomes)). Never a bill. |
| **Amortized** | `fee / capacity` at 100% utilization. | "What does this subscription buy per token?" / "Is the subscription worth it?" / "What should the base absorb?" | Null wherever capacity is unmeasured ([§5.1](#51-the-arithmetic)). A ratio, never a spend. |

**The three are never summed.** A row in a report carries at most one cost kind plus its coverage and its grain; a total that adds an actual to a shadow is a defect, because it adds a bill to a counterfactual.

**Ground the subscription case in the corpus.** The historical volume is overwhelmingly **subscription** usage: the Claude families (Opus, Sonnet, Haiku, Fable), Codex's `gpt-5.x`, and Antigravity's Gemini all produce `cost_actual = null` by regime (2026-09-21 corpus inventory, [data-sufficiency §1.1](../research/data-sufficiency.md#11-coverage-matrix)). Metered and marketplace traffic (GLM via z.ai, DeepSeek via Kilo, Cerebras) is a small share, and the one provider-reported dollar total reachable today is Kilo's account-per-day meter — provider-reported, account grain, not per model and not per request ([data-sufficiency §3.2](../research/data-sufficiency.md#32-what-can-actually-validate-it--and-what-cannot)). So for most events `actual` is null, and `shadow` is the only number that makes the regimes comparable at all. That is not a limitation to apologize for; it is the reason shadow cost exists.

> [!NOTE]
> Shadow is an estimate, never an invoice. The Kilo card is a list rate, and on the ten days whose token mix is consistent with it the account-day meter reproduces the card identity to four decimal places, so the card is **validated** at account grain — while the per-record dollar remains a shadow, and validation is not a settled charge. The same is true of every card in [§4](#4-the-rate-card).

## 9. The recorded verdict

Rework and correction are **rejected** as derived quality metrics: the user vibe-codes, the signal is not recoverable from edit counts, diff churn, or retries, and inferring it would produce a quality number nobody could defend. Quality is captured instead as a **recorded human verdict**.

### 9.1 The minimum viable capture

Coarse enough to actually happen, and nothing more:

- **One verdict per unit of work** — a session or a workflow run — not per request and not per token.
- **Three levels**, one keystroke, no mandatory field: `keep` | `redo` | `discard`. A three-level scale is the smallest that distinguishes "use again", "same task, different approach" and "abandon" ([OQ-PM4](#18-decision-ledger), designer decision; owner may overturn).
- **Non-blocking and optional.** The verdict is written at the end of a unit of work through a CLI command or hook; a unit with no verdict simply has no verdict. Missing is not `discard`.
- **Recorded as ground truth, not inference.** The record carries `verdict_source = human`, `verdict_at`, `verdict_scale_version`, and the session or run id. The ledger **never** derives a verdict from behavior — rework, retries, edit churn, or cost are behavioral facts, never quality.

```text
verdict {
    verdict_id, session_id | run_id
    value            # keep | redo | discard
    source           # always "human"
    recorded_at, scale_version
    note             # optional free text; content policy is the ledger's
}
```

### 9.2 Where quality and price meet

A verdict joins to a priced workload by session/run id, which enables the one query that uses both:

```text
cost_per_kept_outcome   = sum_known(priced_workload) / count(verdict == keep)
```

reported with the coverage of both sides, and never as a single blended rate. This is the only place the two are combined, and it is a ratio, not a sum. A verdict is never priced back into an event, and cost is never used as a proxy for quality.

## 10. The two deployments

The price model serves two environments with different regimes and different privacy postures. Both use the same repricer; only the inputs and the attribution grain differ.

### 10.1 Personal (this machine)

- **Regimes present:** subscription (Claude, Codex, Antigravity, Copilot), metered (z.ai GLM, Cerebras), marketplace (Kilo/DeepSeek), local (qwen, no marginal dollars).
- **Sources:** the agent transcripts and stores already on disk, read post-hoc and read-only (2026-09-21 corpus inventory; [data-sufficiency](../research/data-sufficiency.md)).
- **Cost columns:** `actual` null for subscription and for per-request metered; `shadow` from the observed-route cards; `amortized` from measured capacity where it exists, else null. The Kilo account-day meter is `provider-reported` at account grain.
- **Attribution:** the containing jail path names the project for every agent; a repository field exists only in Copilot ([data-sufficiency §4.1](../research/data-sufficiency.md#41-attributable-to-a-project)).

### 10.2 Work (everything metered at API prices)

Everything is metered, so `actual` dollars exist — but only at the grain a provider Admin API reports: **day × model × workspace/project/key/user**, never per request ([provider-billing-apis §The reconciliation matrix](../research/provider-billing-apis.md#the-reconciliation-matrix)). Two consequences shape the design:

- **Attribution is credential topology, not request metadata.** Provider cost breakdowns key on provider-side identity objects — Anthropic `workspace_id`, OpenAI `project_id`/`api_key_id`, OpenRouter `workspace_id`, GCP project plus labels. Request-level identifiers (`user`, `metadata.user_id`, `safety_identifier`) are **not** cost-grouping dimensions for Anthropic or OpenAI, so a team sharing one key cannot have that key's dollars split by person. The ledger must therefore record `cost_actual_grain ∈ {event, session, day, account}` and `attribution_grain ∈ {request, key, workspace, project, user, day}`, and a day-grain dollar attached to an event row must never masquerade as event-grain actual — it stays in an aggregate, or it is an allocation labelled `estimated`.
- **Coverage becomes two-dimensional.** Token coverage and attribution coverage are separate figures; a report can say "dollars are workspace-grain, tokens are request-grain" and must.

### 10.3 The privacy constraint and the metadata-only fallback

The work deployment is **metadata-only by construction** ([OQ-PM2](#18-decision-ledger), designer decision; owner may overturn): corporate machines may forbid reading transcripts — which carry source code, tool arguments, file paths, and possibly customer data — and per-user transcript inspection is functionally per-employee measurement. The work collector therefore reads only metadata:

- Call the provider Admin usage and cost APIs and store only **aggregates**: provider, UTC day, model, workspace/project/key/user id, tokens where reported, dollars, and coverage.
- Use OTel **metrics** for token and cost counters; the GenAI semantic conventions mark content attributes as opt-in and they are not emitted by default.
- Attribute by **credential structure** (one key/workspace/project per team), never by reading prompts.
- Keep the ledger **out of the request path** and never keep a second copy of traffic.
- Where a provider has no API (Kilo, Cerebras, z.ai at work), accept a manual/CSV import or dashboard-only number and mark `cost_actual` accordingly; write a `no_provider_api` finding once per provider.

The cost of the fallback is grain: per-request token mix is often unobtainable at work, so the work deployment prices at day grain, and the repricer's per-event null path is exercised far more often than in the personal deployment. That is the honest trade, and it is stated rather than hidden.

## 11. Alternatives considered

| Alternative | Verdict |
| :--- | :--- |
| **A single blended $/M per provider** (the shape the Kilo handoff used) | **Rejected.** It hides the field mix, and the mix is the lever: at 97.4% hit rate the same workload costs 12× more at 0% than at 97.4%, and a blended rate cannot express that. The handoff's `$0.02553/M` is a correct *result* for one mix, not a usable *rate*. |
| **Trust Claude's `cost-state` as the price** | **Rejected.** `hasUnknownModelCost: true` on 36 of 280 records, an implied $25.00/Mtok, and an output count unreconcilable with the transcript. It is `estimated` with unknown provenance, never `actual = known` (2026-09-21 corpus inventory). |
| **Hard-code a rate into the event at ingest** | **Rejected.** A card is versioned and separate; baking a rate into an immutable event makes repricing impossible and hides the source. |
| **Report one "total cost" summing actual + shadow + amortized** | **Rejected.** It adds a bill to a counterfactual to a ratio. |
| **Measure utilization instead of capacity** | **Rejected by user ruling.** Utilization is what the provider shows; capacity is what the fee buys, and it is the number the routing rule needs. |
| **Derive quality from rework or corrections** | **Rejected by user ruling.** The signal is not recoverable; quality is the recorded verdict ([§9](#9-the-recorded-verdict)). |
| **Assume cache reads are free against the window** | **Rejected as an assumption.** It is Branch B of an unrun experiment ([§6](#6-does-a-cache-read-consume-quota)); assuming it produces a routing recommendation that inverts if the assumption is wrong. |
| **Price the requested model rather than the served model** | **Rejected.** Silent substitution is measured (108 pi records), and pricing the requested model mis-prices both the rate and, if the tokenizer differs, the tokens. |
| **Coalesce a null field to 0 and price the rest** | **Rejected.** This is the error the project exists to prevent; a partial sum presented as a price is a confidently wrong counterfactual. |

## 12. Risks

| Risk | Consequence | Mitigation |
| :--- | :--- | :--- |
| Capacity unmeasured for every subscription | Amortized cost is null almost everywhere; base-plus-spill has no `C` | `unmeasured` is a legal, reported value; the [rate-limit-capacity](../research/rate-limit-capacity.md) protocol is the path to a number; Codex's window-state series already bounds one window |
| The cache-quota branch is unknown | Routing advice inverts between branches ([§7.2](#72-the-routing-rule-and-how-the-cache-answer-flips-it)) | Model both branches; carry the branch as an assumption on any advice; run the test ([§6.2](#62-the-test)) |
| Rate card rots or is wrong | Shadow cost mis-prices silently | Append-only rows with `source_url` and `source_checked_at`; `price_gap`. The Kilo cache-read conflict (the [`/models` API](https://api.kilo.ai/api/gateway/models) $0.006 vs the [model page](https://kilo.ai/models/deepseek/deepseek-v4.1-flash) $0.01, a 15.1% swing) is now resolved in favor of the API value: the account meter reproduces the $0.006 identity to four decimal places on ten days, so the model page is the wrong source — the episode stands as why the source is mandatory |
| Peak/off-peak misapplied | ~2× on off-peak traffic | UTC everywhere; peak windows as card data with a timezone and a holiday calendar ([§4.5](#45-time-dependent-rates-and-purchase-tax)). Kilo's flat rate is confirmed to equal DeepSeek's peak around the clock by the four-decimal account-meter identity, so the remaining exposure is a switch to a route that has its own calendar |
| An unpinned marketplace route scatters a session's prefixes across endpoints | The cache-hit rate collapses, the input line rises ~10× ($10 → ~$110 on this workload), and the saving inverts | Pin the endpoint (hard pin or ordered preference) and carry a session-affinity signal; price on the endpoint that actually served, and downgrade or null when it differs from the card's ([§4.4](#44-pinning-is-a-precondition-of-the-saving)) |
| Purchase tax or platform fee omitted, or smeared into the rate | All-in cost understated, a route comparison flips, and a fee floor disappears | Fees are a separate card component applied once to the inference total and reported as their own line; tax marked recoverable or not ([§4.5](#45-time-dependent-rates-and-purchase-tax)) |
| Silent model substitution | Wrong rate and wrong token count | Record `model_requested` and `model_served`; price on served; downgrade fidelity to `estimated` when only requested is known |
| A zero value read as an unknown, or vice versa | Wrong price in both directions | Fidelity is the branch, never the value; a genuine observed zero prices normally ([§3.2](#32-the-computation)) |
| Work deployment reads content it must not | Privacy and policy breach | Metadata-only fallback ([§10.3](#103-the-privacy-constraint-and-the-metadata-only-fallback)); content attributes off by default |
| Shared keys destroy per-team attribution | Dollars cannot be split | Credential topology is a prerequisite, not a post-hoc fix; `attribution_grain` makes the limit visible |
| Amortized rate is mistaken for spend | A ratio added to a bill | Separate columns; `amortized_rate` is never summed ([§7.3](#73-the-split-does-not-change-the-amortized-rate)) |

## 13. One writer and triggers

| State | Sole writer | Readers |
| :--- | :--- | :--- |
| `rate_cards` (append-only) | the card editor (a human or a checked-in file) | pricing job, reports |
| derived `priced_workload` rows | the pricing job | reports |
| `verdict` records | the human, via CLI/hook | reports |
| capacity results | the measurement job | reports |

**Triggers.**

- **Pricing run:** on demand (`price run`, the required mode) plus an optional timer with a default interval of **15 minutes** (unit: minutes; `0` disables). There is no in-path trigger and no write-triggered trigger.
- **Capacity measurement run:** on demand only, because it reads a window-state channel and, in the experiment mode, spends quota. Never on a timer.
- **Recompute on a new card version:** when a card is added or amended, the pricing job recomputes every affected workload against the new `card_version`. This is a derived recomputation; events are untouched.

**Idempotency.** A pricing run is keyed by `(workload_id, card_version)`. Re-running with the same key produces the same rows (the function is pure) and is a no-op or a superseding recompute, never a double count. The derived-row store is append-only by key, so a re-run cannot inflate a total. Cursors and commit boundaries are the ledger's ([usage-ledger §7.2](usage-ledger.md#72-incremental-and-idempotent-cursors)); the price model adds no second cursor.

## 14. What I would build, in order

1. **The repricer as a pure function and the rate-card schema**, with `billed`/`unbilled` per field, per-row effective windows, peak windows, and mandatory source and date. This is the only thing expensive to change later.
2. **The observed-route card set**, sourced and dated, plus the `price_gap` queue. This is what makes shadow cost non-null for the models the corpus actually used.
3. **The capacity skeleton with `unmeasured` as the default**, plus a reader for the one window-state series on disk (Codex rollout `rate_limits`). One real bound beats a schema of placeholders.
4. **The cache-quota experiment harness** — a window-state capture plus the matched-pair arms of [§6.2](#62-the-test), run strictly on demand with the one-window / 36-request default cap ([OQ-PM1](#18-decision-ledger), [OQ-PM7](#18-decision-ledger)).
5. **Base-plus-spill allocation** as the greedy value-density fill of [§7.1](#71-the-split-and-the-decision-variable), with the branch as a stated input.
6. **The verdict capture** ([§9.1](#91-the-minimum-viable-capture)), because it is the only quality signal and it is cheap.
7. **The work-deployment metadata-only collector** ([§10.3](#103-the-privacy-constraint-and-the-metadata-only-fallback), [OQ-PM2](#18-decision-ledger)).

The repricer in step 1 is first because every later step consumes it; steps 2–3 are the minimum that makes a report meaningful; steps 4–7 are the three derivations and the work path.

## 15. Holes closed by name

Each of these is a question an implementer must answer to write the code; each is answered here.

| Hole | Answer |
| :--- | :--- |
| **A missing rate** | `cost = null`, reason `no_card`; one `price_gap` row per distinct `(model_key, card_id)`. Never a borrowed rate, never `0`. |
| **A rate change mid-window** | Cards are append-only rows with `[effective_from, effective_to)`. The repricer resolves the rate by the **event timestamp**, so a workload spanning a change prices its segments on their respective rows and the report names every `card_version` used. One rate is never applied to the whole window. |
| **A holiday or an adjusted working day** | The card's `peak.calendar` suppresses the window on a public holiday and on an adjusted working day, and the window resolves in its own `timezone` ([§4.5](#45-time-dependent-rates-and-purchase-tax)). A card with peak windows and no calendar is **invalid**, because it would price every holiday at peak. |
| **A purchase tax or platform fee** | A separate `fees` component applied **once** to the workload's inference total, never folded into a rate ([§4.5](#45-time-dependent-rates-and-purchase-tax)). A fee with a floor carries the floor; tax carries `recoverable`; the repriced workload names the fee it applied. A card with no `fees` list is inference-only, and the report says so. |
| **An unknown model id** | Exact, then normalized, then null ([§4.2](#42-matching-and-the-three-outcomes)). If the *served* model is unknown but the requested model has a card, the price is `estimated` and flagged; it is never silently priced on the requested card. |
| **A route that is not pinned, or an endpoint that differs from the card's** | A card that names a marketplace endpoint is a claim about a pinned route. The event records the endpoint that served; when it differs from the card's endpoint the price is `estimated`, and when it cannot be observed at all the price is a **counterfactual about a route that may not have served the request**, labelled as such ([§4.4](#44-pinning-is-a-precondition-of-the-saving)). A hard pin that fails is a failed request, not a fallback to a dearer card. |
| **A workload exceeding capacity mid-window** | The base/spill split is computed at the window level ([§7.1](#71-the-split-and-the-decision-variable)). Once `quota_demand` exceeds `C`, the remainder spills to the spill card and carries its own shadow or actual. The window's amortized rate is unchanged (`fee / capacity` at 100% utilization); a retry that hit a wall is recorded as a **wall event** and is not a priced response. |
| **A provider that reports nothing** | `cost_actual = null` with `none_by_regime` (subscription/marketplace by design) or `no_provider_api` (a metered provider with no read-back). Shadow is the only number; a `no_provider_api` finding is written once per provider, not per run ([usage-ledger §8.2](usage-ledger.md#82-failure-looks-like-a-named-row)). |
| **Two providers serving the same workload in one window** | Three distinct cases, each handled: (a) one *response* served via a fallback attempt ⇒ one `dedupe_key`, a `served_by` list, priced on the provider that actually served it; a charged fallback attempt that produced its own response is its own event; (b) the same *workload definition* run twice on two providers (an experiment arm) ⇒ two distinct event sets, two prices, compared by the repricer and never merged; (c) base-plus-spill ⇒ a workload unit is either base or spill, never both. |
| **The trigger and idempotency of a measurement run** | Pricing: on demand plus an optional 15-minute timer ([§13](#13-one-writer-and-triggers)). Capacity/experiment: on demand only. Idempotent by `(workload_id, card_version)`; the derived store is append-only, so a re-run cannot inflate a total. |
| **Degenerate inputs** | Empty workload ⇒ null, reason `empty`. An event with no timestamp ⇒ rejected to the ledger's quarantine, not defaulted to now. A workload of one event prices as one event. A card with zero rows is invalid. |
| **Defaults with units** | Pricing timer 15 minutes (`0` disables). Window lengths: 5-hour = 300 minutes, 7-day = 10,080 minutes. Rates USD per 1,000,000 tokens. Peak windows carry a timezone and a holiday calendar (DeepSeek's are UTC). Cache-quota experiment cap: 36 matched requests default, 1 window hard ceiling ([OQ-PM7](#18-decision-ledger)). Capacity result staleness: a capacity carries the UTC date it was measured and is not reused across a provider re-weighting. |
| **State that already exists** | The historical corpus is backfilled; observed-route cards are added with `effective_from` set to the model's first observed use so retroactive shadow cost resolves; every affected workload is recomputed and the prior derivation retained by `card_version`. |
| **One writer, named** | See [§13](#13-one-writer-and-triggers): the card editor writes cards, the pricing job writes derived prices, the human writes verdicts, the measurement job writes capacity results. No report writes. |
| **Forbidden behavior** | Never coalesce a null to `0`; never price on the requested model when the served model is known and differs; never apply a peak rate outside its window; never sum actual + shadow + amortized; never infer quality from behavior; never read prompt or completion content to price an event. |
| **What done looks like** | See [§16](#16-what-done-looks-like). |

## 16. What done looks like

Observable outcomes a human can check against the running system. None are test names.

- A workload repriced on two named cards yields two complete prices **or** explicit nulls with reasons; no field is ever silently zeroed, and the component breakdown shows which field is missing.
- An event whose `input_tokens` is `0` with `unavailable` fidelity prices to **null** on a card that bills input, with reason `field_unavailable` — never a confident number.
- An event whose `cache_read_tokens` is `0` with `observed` fidelity prices normally, because a genuine zero is a value, not an unknown.
- A workload spanning a rate change prices its two segments on their respective `card_version`s, and the report names both.
- An unknown model yields a null price and exactly one `price_gap` row.
- A subscription with measured capacity reports `fee / capacity` as its amortized rate; a subscription without one reports null, never a guess.
- A report never shows an actual, a shadow and an amortized figure in one summed column, and never shows a total without its coverage.
- A base-plus-spill report shows the subscription fee as an actual at window grain, the spilled shadow separately, and the amortized rate as a ratio that is not added to either.
- A recorded verdict joins to a priced session and yields a cost-per-kept-outcome with both sides' coverage — and no quality number is derived from rework, retries, or cost.
- A workload priced on a marketplace card names the endpoint that served each event; where the served endpoint differs from the card's, the price is `estimated` or null, never silently the card's rate.
- A repriced workload names the rate segments it applied — a workload spanning a peak boundary shows two segments with their multipliers — and shows the purchase tax or platform fee as its own line with its floor and `recoverable` flag, never folded into a per-token rate.
- A workload priced on an unpinned route is labelled a **counterfactual about a route that may not have served the request**, not presented as the workload's cost.

## 17. Open Questions

None — all seven questions ([OQ-PM1](#18-decision-ledger)–[OQ-PM7](#18-decision-ledger)) are settled as designer decisions (overturnable by the owner) and compacted into the [Decision Ledger](#18-decision-ledger).

## 18. Decision Ledger

The ledger is append-only and is the compaction target for the questions above. Rows that compact a question carry that question's id. Two kinds of entry sit here: **operator rulings**, recorded by the operator before any question was opened (named `RULING-N`), and **design decisions** that follow from them or settle an open question (named `DESIGN-N` / `OQ-PMN`) — a designer decision is the document's own, not an owner ruling, and the owner may overturn it.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| RULING-1 | All cost figures assume **100% utilization**: **capacity**, not utilization, is the quantity of interest. | 2026-09-21 | [§5](#5-the-capacity-model-at-100-utilization) | `internal/pricing/capacity.go` |
| RULING-3 | **Rework and correction are rejected** as derived quality metrics; quality is a **recorded human verdict** ([§9](#9-the-recorded-verdict)). | 2026-09-21 | [§9](#9-the-recorded-verdict) | `internal/ledger/verdicts.go`, `cmd/tokenbadger/verdict.go` |
| RULING-5 | Optimization is **advice, never in-path enforcement**. | 2026-09-21 | [§2](#2-non-goals), [§7](#7-base-plus-spill) | yes |
| RULING-6 | **"I do not need to reconcile exactly"** — coverage and attribution breadth matter more than penny-exact reconciliation, so a partial price with coverage is a legal output. (Operator ruling; recorded at the user's own words in the 2026-09-21 usage-by-repo audit.) | 2026-09-21 | [§3.3](#33-the-output), [§8](#8-what-cost-means-per-regime) | `internal/pricing/price.go`, `internal/ledger/price/` |
| RULING-7 | **GLM is dropped** when the operator's subscription lapses on 2026-09-30; no GLM route is retained as a default or a candidate. The z.ai rows stay in [rate-cards](../reference/rate-cards.md) as historical comparators. (Operator ruling, 2026-09-21.) | 2026-09-21 | [§4.3](#43-which-cards-exist-in-v1) | yes |
| DESIGN-1 | **Tokens are the primitive** (designer decision; owner may overturn): `cost = Σ(tokens × rate)`, so an accurate token mix is the input to every price question, including for providers not yet used. | 2026-09-21 | [§1](#1-what-this-decides), [§3](#3-the-repricer) | `internal/pricing/`, `internal/ledger/price/` |
| DESIGN-2 | Scope includes the **work environment**, where everything is metered at API prices (designer decision; owner may overturn; metadata-only collection settled under [OQ-PM2](#18-decision-ledger)). | 2026-09-21 | [§10](#10-the-two-deployments) | `internal/pricing/workmeta.go`, `cmd/tokenbadger/pricing.go` |
| OQ-PM1 | **Cache-read quota experiment is on-demand opt-in** on one operator-selected isolated account with a window-state channel, never automatic or timer-driven; until run, both branches remain modelled explicitly (designer decision; owner may overturn). | 2026-12-07 | [§6.2](#62-the-test), [§14](#14-what-i-would-build-in-order) | `internal/quota/cache_experiment.go`, `cmd/tokenbadger/pricing.go` |
| OQ-PM2 | **Work deployment is metadata-only by construction** — provider Admin APIs and OTel counters, no local transcript reading, accepting day/workspace grain and reporting two-dimensional coverage (designer decision; owner may overturn). | 2026-12-07 | [§10.3](#103-the-privacy-constraint-and-the-metadata-only-fallback), [§14](#14-what-i-would-build-in-order) | `internal/pricing/workmeta.go`, `cmd/tokenbadger/pricing.go` |
| OQ-PM3 | **Project amortization is an `estimated` allocation** by observed quota-weight share per window, reported with coverage alongside canonical fleet-level capacity, never presented as actual spend, and `null` where capacity is unmeasured (designer decision; owner may overturn). | 2026-12-07 | [§5.1](#51-the-arithmetic) | `internal/pricing/capacity.go`, `internal/pricing/spill.go` |
| OQ-PM4 | **Recorded-verdict capture uses three levels** (`keep` \| `redo` \| `discard`), optional and non-blocking, captured via CLI/hook at end of session or workflow run; missing is never coalesced to `discard` (designer decision; owner may overturn). | 2026-12-07 | [§9.1](#91-the-minimum-viable-capture) | `internal/ledger/verdicts.go`, `cmd/tokenbadger/verdict.go` |
| OQ-PM5 | **Capacity is modeled per account pool**, defaulting to one pool per distinct credential until shared-account aliases are declared in config; confirmed shared credentials are merged into one pool and reported explicitly as shared (designer decision; owner may overturn). | 2026-12-07 | [§5.1](#51-the-arithmetic) | `internal/config/config.go`, `internal/pricing/capacity.go` |
| OQ-PM6 | **Default-route migration is evidence-gated**: migrate only after a pinned rehost measures cache hit rate at or above break-even (≈89.5% vs. Kilo) and all-in, fee-inclusive cost beats the incumbent on the same window; report comparisons without recommendations until then (designer decision; owner may overturn; threshold subsequently met on the personal corpus in Era 2/3, see [provider-routing-eras](../reference/provider-routing-eras.md)). | 2026-12-07 | [§4.3](#43-which-cards-exist-in-v1) | `internal/pricing/card.go`, `internal/pricing/schedule.go` |
| OQ-PM7 | **Cache-quota experiment spend cap**: at most one window on one isolated account and 36 matched requests by default (hard ceiling: one window), aborting immediately on window contamination or unexpected quota jumps; a full-window burn is treated as a failed run (designer decision; owner may overturn). | 2026-12-07 | [§6.2](#62-the-test), [§15](#15-holes-closed-by-name) | `internal/quota/cache_experiment.go`, `cmd/tokenbadger/pricing.go` |

## 19. Evidence index

Every rate, limit or corpus fact above comes from one of these, checked 2026-09-21 (with routing-era updates through 2026-10-29).

| Source | What it supplies |
| :--- | :--- |
| [usage-ledger](usage-ledger.md) | The event contract, the fidelity vocabulary, the null rule, coverage on aggregates, dedupe identity, one-writer discipline. |
| [rate-limit-capacity](../research/rate-limit-capacity.md) | The capacity measurement method ([§3](../research/rate-limit-capacity.md#3-the-measurement-method)), the cache-quota experiment ([§5](../research/rate-limit-capacity.md#5-the-cache-question-as-a-designed-experiment)), window shape and the Codex window-state series. |
| [rate-cards](../reference/rate-cards.md) | The card rows and their provenance — the data half of [§4](#4-the-rate-card). |
| [provider-routing-eras](../reference/provider-routing-eras.md) | Era 2 (StreamLake-pinned, 2026-10-07) and Era 3 (Morph-first `:floor`, 2026-10-29) cache-hit measurements and routing configuration history. |
| [provider-cost-comparison](../research/provider-cost-comparison.md) | The Kilo and OpenRouter cards, the measured hit rate, the 12× hit-rate sensitivity, the $10-vs-$110 input-line swing, the ≈89.5% break-even, the peak/off-peak asymmetry, and the fee comparison. |
| [data-sufficiency](../research/data-sufficiency.md) | What the corpus can price, the coverage matrix, the account-day Kilo meter, and the peak-vs-off-peak measurement. |
| [provider-billing-apis](../research/provider-billing-apis.md) | The reconciliation matrix and the work-deployment Admin-API surfaces and grains. |
| 2026-09-21 corpus inventory *(pre-open-source reference)* | Per-store schemas, the Claude zeroed-input trap, the dedupe rules, the subscription/metered split. |
| 2026-09-21 environment inventory *(pre-open-source reference)* | Credential topology, billing regimes, the wire-bridge constraint. |
| [Kilo gateway `/models`](https://api.kilo.ai/api/gateway/models) | Kilo's published card for `deepseek/deepseek-v4.1-flash`: input $0.300, output $1.200, cache read $0.006, cache write unbilled. |
| [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) | The off-peak/peak card and the peak UTC windows that Kilo's flat rate equals. |
| [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing) | API cache ratios (0.1× read, 1.25×/2× write) used as the price-weighting prior. |
| [OpenAI pricing](https://platform.openai.com/docs/pricing.md) | The gpt-5.x card, including gpt-5.6-luna's billed cache write. |
| [Gemini pricing](https://ai.google.dev/gemini-api/docs/pricing) | The per-token-hour cache-storage semantics that force the write-field unit variant. |
| [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing) | The only provider that publishes cache read and cache write rates for a subscription. |
| pi harness docs `docs/models.md` | The pin as `openRouterRouting` under a model override `compat` block, sent as-is in the request `provider` field; `sendSessionAffinityHeaders` / `sessionAffinityFormat: "openrouter"` → `x-session-id`; the `cacheRetention` short/long tier and `supportsLongCacheRetention`. Read in-jail 2026-09-21. |
| [OpenRouter endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) | The 22 endpoints for the slug, per-endpoint rates ($0.003–$0.04/M cache read), and which endpoint advertises implicit caching. Checked 2026-09-21. |
| [OpenRouter provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md) | `only` / `order` / `allow_fallbacks`, default price-weighted load balancing, and `session_id` / `prompt_cache_key` stickiness. Checked 2026-09-21. |
| DeepSeek top-up page | **Operator-supplied**, seen on the operator's own page 2026-09-21: the 6% VAT line on the top-up amount, the adjusted-working-day notice, the payment methods, and the 2026-09-10 model-id rename to `deepseek-flash`. |

No credential value was read, printed or quoted while writing this document. No paid inference was run and no provider account was mutated.
