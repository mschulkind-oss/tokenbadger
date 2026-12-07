---
title: "What would this workload cost somewhere else? — a repricing method"
author: "pi (write-repricing)"
date: 2026-09-21
status: in-review
tags: [research, method, cost, repricing, counterfactual, fidelity, caching]
summary: "The method for answering 'what would this workload cost somewhere else', personal and work: the input contract and how a missing field degrades the answer to bounded or refused, the versioned rate-card contract, the cache component that dominates, how to validate a reprice, the org deployment, and a worked example on the measured 24-hour workload."
vantage:
  status-chip: true
---

# What would this workload cost somewhere else? — a repricing method

**Status:** RESEARCH, method, 2026-09-21. This document specifies *how* to compute a counterfactual cost and how to know when the computation is trustworthy. It is not the Kilo-versus-OpenRouter decision — that is [provider cost comparison](./provider-cost-comparison.md) — and it is not the rate table — that is [rate cards](../reference/rate-cards.md). Every rate, limit and performance claim below carries a source and a checked date; a cell that could not be verified is marked `unverified` rather than guessed.

**Reads with:** [usage-ledger](../reference/usage-ledger.md) (the fidelity, actual-vs-shadow, regime and coverage vocabulary this method extends), [sqlite-usage-ledger](../reference/sqlite-usage-ledger.md) (the built SQLite ledger & price table), [data sufficiency](./data-sufficiency.md) (what the corpus can and cannot answer), [provider cost comparison](./provider-cost-comparison.md) (the one worked provider decision), [provider billing APIs](./provider-billing-apis.md) (the reconciliation surfaces), [Kilo pricing handoff](./kilo-pricing-handoff.md) (the measured 24-hour workload and its provenance), and [corpus inventory](../reference/corpus-inventory.md) (the stores the inputs come from).

> [!IMPORTANT]
> A reprice is a **derived** number, never an observed one. Its inputs are observed usage events plus a hypothetical rate card; its output is a **counterfactual cost** that is `estimated` by construction. The design's rule that a null is never coalesced to 0 ([usage-ledger](../reference/usage-ledger.md#null-semantics-and-coverage-bearing-aggregates)) applies with extra force here: a counterfactual computed from a missing input must come out **bounded** (an interval) or **refused** (null with a named reason), never a plausible-looking point value.

## The vocabulary this method adds

The ledger's vocabulary — per-field **fidelity** (`observed` / `estimated` / `unavailable`), nullable **actual** cost (`null` = this regime produces no dollars), **shadow** cost (list-rate equivalent), **billing regime** (`metered` / `subscription` / `marketplace`), aggregates that carry **coverage**, and null never coalesced to 0 ([usage-ledger](../reference/usage-ledger.md#unit-of-record-and-per-field-fidelity)) — is the base. Repricing needs four terms on top of it, and they are used throughout this document.

- **Counterfactual cost** *(coined here)* — the derived cost of a set of observed usage events under a rate card other than the one actually applied. It is always `estimated` and always nullable. "What would this have cost on X" produces a counterfactual; "what did this cost" produces an actual or a shadow.
- **Counterfactual state** *(coined here)* — `point` \| `bounded` \| `refused`. A `point` counterfactual is a single derived value computed from a complete input set and a matched rate row; it is exact *as arithmetic* and still `estimated` *as evidence*. A `bounded` counterfactual is an interval `[lo, hi]` produced when an input is `unavailable` but the observed fields constrain the range. A `refused` counterfactual is null with a named reason code, produced when a required input is `unavailable` with no useful bound, or when no rate row matches.
- **Assumption set** *(coined here)* — every input a reprice takes beyond the events themselves: the cache hit rate (measured or assumed), the time-of-day assumption, the fee / bonus / BYOK parameters, and the window boundary. A counterfactual is meaningless without its assumption set, so the set travels with the result.
- **Coverage, two-dimensional** — `input_coverage` is the fraction of events whose required fields are `observed`; `attribution_coverage` is the fraction of cost that lands on a named team or project rather than an explicit `unattributed` bucket. Both are reported, and neither is ever inferred to 1.

## 1. The question, named precisely

The two cases ask different questions, and naming them precisely is the first step because their inputs differ.

### 1.1 Personal — "what would my tokens have cost elsewhere, and what would a flat fee buy?"

Given the tokens actually consumed, what would they have cost on each provider, and what would a subscription cost at full utilization. That is two sub-questions.

1. **Token-based counterfactual.** Given the observed token mix per model — uncached input, cache read, cache write, output — price it at each candidate provider's card. This is the repricing function proper, and it is the subject of [§2](#2-the-input-contract) through [§4](#4-the-cache-component-which-dominates).
2. **Subscription counterfactual.** Given a flat fee, what is the effective rate at 100% utilization? The subscription's cost is the fee itself; the derived quantity is `effective_rate = fee / capacity`, where capacity is the window's token or credit denominator. Capacity is the input most subscription providers do not publish ([§3.5](#35-the-subscription-counterfactual-and-capacity)). The user's ruling fixes the frame: **capacity, not utilization, is the quantity of interest**, so the comparison is `fee / capacity`, never `fee / tokens-actually-used`.

### 1.2 Work — "what would this workload cost on X instead of Y, per team or project?"

Everything is metered at API prices, so actual dollars exist — at the provider, at day grain. The question becomes two more.

1. **Substitution.** The same token mix, candidate provider X instead of incumbent Y, at X's list rate plus X's fee terms. This is the same arithmetic as the personal token-based counterfactual, run over provider-reported token aggregates instead of local events.
2. **Allocation.** The same reprice grouped by team or project. This requires attribution the provider actually reports — a workspace, project or key object — not request metadata ([§6](#6-the-work-deployment)).

At work the local transcript may not exist at all: the agent runs on a corporate-managed machine, server-side, or in CI, and the ledger cannot be installed on every laptop or read every agent home. So the provider's own usage/cost API is the **primary** source, and the reprice is a schedule computation over provider-reported daily aggregates rather than over per-request events. That changes the input contract's grain, and [§6](#6-the-work-deployment) says exactly how.

```mermaid
flowchart TD
    A[observed usage events] --> B{required fields observed?}
    B -- no --> C[bound or refuse the counterfactual]
    B -- yes --> D[normalize the reported model id]
    D --> E{rate row matched?}
    E -- no --> F[one price_gap row; refuse]
    E -- yes --> G[apply the assumption set: h, time-of-day, fees]
    G --> H[counterfactual cost + state + coverage]
```

## 2. The input contract

This is the section that makes the tool trustworthy. A reprice can be no more trustworthy than the events it consumes, and in this environment a missing count and a genuine zero are written identically, so the contract is stated per field with an explicit degradation rule.

### 2.1 The fields

| Field | What it is | Fidelity | Required for |
| :--- | :--- | :--- | :--- |
| `input_tokens` (uncached) | prompt tokens not served from cache | `observed` \| `estimated` \| `unavailable` | the input line of any candidate that prices a cache miss |
| `cache_read_tokens` | prompt tokens served from cache | same | the cache line; the hit rate `h` |
| `cache_write_tokens` | tokens written into cache, where separately billed | same | the write line — but only for candidates that price writes ([§2.3](#23-degradation-when-a-field-is-missing)) |
| `output_tokens` | completion tokens | same | the output line, and the largest single cost line at the measured workload |
| `total_tokens_reported` | the source's own total, verbatim | same | cross-check only; never summed into a cost |
| `occurred_at` + `timestamp_granularity` | when the response completed | `ms` \| `s` \| `day` \| `unknown` | time-of-day rate selection and subscription-window bucketing |
| `model_id_reported` | the model string exactly as written | `observed` | rate-row matching; stored verbatim |
| `provider_id_routed` | the gateway that served it, where known | `observed` \| `unavailable` | choosing which card applies when a model is reachable through more than one route |
| `dedupe_key` | the upstream response identity (`gen_*`, else a composite) | `observed` \| `estimated` | counting one upstream response once |
| `source_store` + `source_record_id` | which store the event came from | `observed` | provenance and fallback identity |
| `project` / `repository` / `team` | attribution dimensions | `observed` \| `unavailable` | per-team and per-project allocation |

The first four are the token fields the design already defines, each carrying its own fidelity ([usage-ledger](../reference/usage-ledger.md#per-field-fidelity)); the rest are the repricing-relevant members of the event. The event deliberately carries no prompt or completion text ([usage-ledger](../reference/usage-ledger.md#unit-of-record-and-per-field-fidelity)), and a reprice never needs any.

### 2.2 The model id and the normalization rule

`model_id_reported` is stored **verbatim**, and normalization is a separate, **versioned** mapping — the same split the design fixes ([usage-ledger](../reference/usage-ledger.md#pricing-shadow-cost-and-derived-price-history)). Matching has three outcomes:

1. **Exact match** on the reported id.
2. **Normalized match** through the alias map: strip a context-window suffix such as the `[1m]` in `deepseek/deepseek-v4.1-flash[1m]`, strip a `provider/` prefix, lowercase.
3. **No match** — the counterfactual is **refused**, `cost_shadow` is null, and the run appends exactly one `price_gap` row for the distinct model id. It never borrows a nearby model's price and never writes 0.

One extension the repricer needs beyond the design's rule: **normalize only where the normalized id provably shares one rate card.** A suffix can mark a *priced tier*, not a formatting artifact. Anthropic and OpenAI both price long-context tiers differently above a threshold ([OpenAI pricing](https://platform.openai.com/docs/pricing.md), checked 2026-09-21; [GitHub Copilot model pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing), checked 2026-09-21, lists long-context tiers above 200K/272K input tokens), and a marketplace `-latest` alias can resolve to a different, cheaper slug than the pinned one, as the baseline slug's own `~deepseek/deepseek-flash-latest` alias does ([provider cost comparison](./provider-cost-comparison.md#fast-moving--verify-before-building), checked 2026-09-21). So the rule is: strip a suffix only when the rate table records the same card for both forms; otherwise keep the suffix as a distinct key. The normalization map is versioned, and the version used travels with the counterfactual.

### 2.3 Degradation: when a field is missing

An `unavailable` field must yield a **bounded** or **refused** counterfactual, never a silent zero. Whether a missing field degrades the answer depends on the candidate card, because a field one provider prices may be immaterial to another. The rule is per `(missing field, candidate card)`, not per missing field.

| Missing field | Degradation of the counterfactual |
| :--- | :--- |
| `output_tokens` | **Refuse a point total.** Output is a non-negative cost line, so the input+cache line is a **floor**, not the total. Never assume zero output. |
| `input_tokens` or `cache_read_tokens`, but the prompt total `N_p` is known | **Bound.** With `h` unknown but `N_p` known, the input+cache line lies in `[N_p·c, N_p·p]` — at the baseline card that is $2.07 to $103.27 for the measured workload, a 50× span. Report the interval and `counterfactual_state = bounded`. |
| `input_tokens` and `cache_read_tokens` both missing and `N_p` unknown | **Refuse** the total; report the output line alone as a floor. |
| `cache_write_tokens` | **Candidate-dependent.** If the candidate does not price writes (DeepSeek uses implicit prefix caching — a miss *is* the write, [DeepSeek KV cache](https://api-docs.deepseek.com/guides/kv_cache), checked 2026-09-21), the field is immaterial and the counterfactual stays a point. If the candidate does price writes (Anthropic 1.25×/2× input, [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md), checked 2026-09-21; OpenAI `gpt-5.6-luna` $0.25/M; Alibaba 125% of input, [Alibaba Model Studio billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio), checked 2026-09-21), the missing field makes the result a **lower bound**. |
| `occurred_at` / granularity coarser than the candidate's rate windows | **Bound or refuse.** A time-of-day card (DeepSeek off-peak is half its peak rate in two weekday UTC windows, [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21) cannot be selected from a day-granularity row. Use the **peak** (conservative) rate and mark `bounded`; refuse if the candidate is off-peak-only. |
| `model_id_reported` unmatched | **Refuse**; exactly one `price_gap` row. Never substitute a nearby model. |
| `dedupe_key` missing or the dedupe rule unstated | **Refuse a total.** Summing records that may repeat double-counts; a reprice over an undeduped set is refused and a `dedupe_coverage` figure is reported. The measured scale of the hazard is large: one upstream Claude response is written once per content block, 283,885 records collapse to 134,836 distinct ids, and raw-summing overcounts output 1.64× ([corpus inventory §3.1](../reference/corpus-inventory.md#31-claude-code)). |
| `project` / `team` missing | **Total still computable; the per-team answer is refused** for those events. They land in an explicit `unattributed` bucket and lower `attribution_coverage`. A team is never inferred from a path, a branch, or a model. |

The load-bearing consequences:

- **A missing token field never becomes a zero.** If `cache_read_tokens` is `unavailable`, the reprice does not treat the prompt as uncached (which would overprice it at the miss rate) and does not treat it as cached (which would underprice it); it bounds.
- **A zero is only usable as a zero when its fidelity is `observed`.** The wire-bridge zeroes input and cache on the Claude→Kilo path ([environment](../reference/environment.md#what-the-bridge-does-and-does-not-preserve)), so a zero there is `unavailable`, while a genuine `observed` zero — pi reporting `cacheWrite: 0` — is a real zero and may be used as one.
- **The candidate card decides which fields are required.** A repricer that demands `cache_write_tokens` for a DeepSeek candidate refuses work it could have done; one that ignores it for an Anthropic candidate produces an unbounded lower bound and calls it a point.

### 2.4 The reprice result

A reprice returns a record, not a bare number:

| Output | Meaning |
| :--- | :--- |
| `cost_counterfactual` | nullable USD; null when refused |
| `counterfactual_state` | `point` \| `bounded` \| `refused` |
| `cost_bounds` | `[lo, hi]` when `bounded` |
| `refusal_reason` | a named code when `refused` (e.g. `no_rate_row`, `output_unavailable`, `undeduped`) |
| `input_coverage` | fraction of events whose required fields were `observed` |
| `attribution_coverage` | fraction of cost on a named team/project |
| `assumption_set` | the cache hit rate, time-of-day assumption, fee parameters, window boundary |
| `rate_card_version` | the table version that priced it |
| `findings` | `price_gap`, `missing_field`, `bucket_misalignment`, … |

## 3. The rate card contract

A counterfactual is only as good as the card it is priced against. The card's row-level values live in the checked-in table at [rate cards](../reference/rate-cards.md); this section fixes the *contract* those rows obey, and does not duplicate the table.

### 3.1 A row is versioned, sourced and dated

Each row carries the design's fields ([usage-ledger](../reference/usage-ledger.md#pricing-shadow-cost-and-derived-price-history)) plus two the repricer needs:

| Field | Meaning |
| :--- | :--- |
| `model_key` | the normalized model key the row prices |
| `input`, `output`, `cache_read`, `cache_write`, `reasoning` | USD per 1,000,000 tokens |
| `unit` | `per_mtok` by default; a **unit variant** is mandatory where the vendor does not price per token ([§3.4](#34-what-a-row-must-not-do)) |
| `currency` | `USD` |
| `effective_from`, `effective_to` | the validity window; null `effective_to` means current |
| `source` | the URL and the **date it was read** |
| `version` | monotonic table version |

Rows are **append-only**. A price change adds a row with a new `effective_from` and closes the old row's `effective_to`; it never edits history. That is what makes retroactive repricing answerable.

### 3.2 An unknown model refuses, and leaves one trace

A model with no matching row produces a **refused** counterfactual, a null `cost_shadow`, an empty `price_version`, and exactly one `price_gap` row per distinct model id. The repricer never falls back to a nearby model's price and never writes 0. This is not a corner case in this corpus: pi's `zai/*` and `local/*` records report `cost.total = 0` for every record precisely because the harness's catalogue has no row for those provider paths ([data sufficiency §3.1](./data-sufficiency.md#31-a-perfect-fit-is-not-evidence-of-correct-billing)). The correct ledger outcome for those events is a null shadow and a `price_gap`, not a zero.

### 3.3 A rate change is handled twice, and the two are different

- **Retroactively**, repricing is a derived recomputation keyed on `price_version`: the job recomputes the counterfactual for every event whose matched row's window changed, or whose previously-missed model now resolves, and derives a value per `(event_id, price_version)`. Events are never mutated. A report can therefore name the table version that produced a historical number.
- **Prospectively**, the new row takes effect from its `effective_from`; a reprice at a given instant selects the row whose window contains `occurred_at`, so a rate change mid-window splits the window rather than repricing the whole of it.

The failure to avoid is a rate change that is indistinguishable from a fee change. That is why the next subsection keeps fees out of the per-token rate.

### 3.4 What a row must not do

- **It must not fold fees, bonuses, BYOK charges or minimums into a per-token rate.** Those enter as a separate multiplier and separate terms ([§3.6](#36-fees-bonuses-byok-and-minimums-are-separate-components)). Folding them in makes "the rate" mean a different thing per provider and destroys comparability.
- **It must not pretend every vendor prices per token.** Google's context cache is billed as **storage at $1.00 per 1,000,000 tokens per hour** plus a context-caching price ([Google Gemini pricing](https://ai.google.dev/gemini-api/docs/pricing), checked 2026-09-21) — a per-token-per-hour unit, not a per-token rate. Groq's prompt caching is a flat **50% discount on cached input** with no separate cache field ([Groq prompt caching](https://console.groq.com/docs/prompt-caching), checked 2026-09-21). Alibaba bills explicit cache creation at **125% of input** and hits at **10% of input**. A flat four-field schema silently mis-prices at least Google and Groq, so the write field carries a **unit annotation** and a documented coercion rule where a candidate's unit differs.

### 3.5 The subscription counterfactual and capacity

A subscription's counterfactual is the flat fee; its derived rate is `fee / capacity`. Capacity is the missing input, and the method has three routes to it:

- **Published capacity.** GitHub Copilot publishes monthly AI-credit allowances (Pro 1,500; Pro+ 7,000; Max 20,000) with 1 AI credit = $0.01 ([Copilot billing](https://docs.github.com/en/copilot/concepts/billing-and-usage/individuals/billing), checked 2026-09-21). z.ai's GLM Coding Plan starts at $18/month (Lite; Pro and Max prices were not renderable and are `unverified`) ([z.ai devpack](https://docs.z.ai/devpack/overview), checked 2026-09-21). Codex publishes a token-credit rate card for credit-based plans ([ChatGPT pricing](https://learn.chatgpt.com/docs/pricing), checked 2026-09-21).
- **Derived capacity from window state.** Codex rollouts carry a per-response `rate_limits` snapshot (`used_percent`, `window_minutes`, `resets_at`) — measured in this corpus over 7,613 `token_count` events ([corpus inventory](../reference/corpus-inventory.md)). A 7-day window traced from 1% to 94% over about 677.6M cumulative tokens, but tokens-per-percentage-point is **not constant** (roughly 3.5M–12.6M/pt across the window), so the derived capacity is a **range**, not a point. The method reports `bounded`, and Codex is the only agent in the corpus with a per-response window-state series.
- **Refused.** Claude's 5-hour and weekly windows publish only a percentage with no denominator ([Claude Max plan](https://support.claude.com/en/articles/11049741-what-is-the-max-plan), checked 2026-09-21); Antigravity publishes quota fractions only ([Antigravity plans](https://antigravity.google/docs/plans), checked 2026-09-21). The community `claude-meter` work infers a Max-20x 5-hour budget median of about **$164 API-list value** (IQR $104–272, n=63) and a 7-day median of about **$1,378** (n=8), but that is secondary, single-account, and explicitly labelled rough order-of-magnitude by its author ([claude-meter write-up](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits) and [claude-meter](https://github.com/abhishekray07/claude-meter), checked 2026-09-21). Where no capacity series exists, the subscription counterfactual is **refused**, not guessed.

### 3.6 Fees, bonuses, BYOK and minimums are separate components

The all-in cost is the inference schedule times a fee multiplier plus separate terms, never a modified per-token rate:

$$
\text{cost}_{\text{all-in}} = k_{\text{fee}} \cdot k_{\text{bonus}} \cdot \text{cost}_{\text{inference}} + \text{fee}_{\text{BYOK}}
$$

- **`k_fee`, the credit-purchase multiplier** — dollars paid per dollar of inference-funded balance. Kilo documents a **5%** fee ($20 credit costs $21) but the operator reports $20 = $20, which is `unverified` and consistent with the documented fee exemptions (invoice, wire, ACH, or Teams/Enterprise seats) ([Kilo pricing FAQ](https://kilo.ai/pricing), [Kilo adding credits](https://kilo.ai/docs/getting-started/adding-credits), checked 2026-09-21). OpenRouter charges **5.5% Standard / 8% Business**, with a **$0.80 Stripe minimum** ([OpenRouter pricing](https://openrouter.ai/pricing), [OpenRouter FAQ](https://openrouter.ai/docs/faq.md), checked 2026-09-21).
- **`k_bonus`, the bonus-credit multiplier** — Kilo Pass converts credits 1:1 with up to a 40% bonus (Starter $19 → up to $26.60), so `k_bonus = 19/26.60 = 0.714` **only if the subscription is active**; bonus credits expire monthly ([Kilo Pass](https://kilo.ai/pricing/kilo-pass), checked 2026-09-21).
- **`fee_BYOK`** — a separate term, not a rate. BYOK is $0 on Kilo's side ([Kilo authentication](https://kilo.ai/docs/gateway/authentication), checked 2026-09-21); OpenRouter charges 5% of what the same request would cost on OpenRouter after a $25,000/month list-price allowance ([OpenRouter BYOK](https://openrouter.ai/docs/guides/overview/auth/byok.md), checked 2026-09-21).
- **Minimums and maxima** — OpenRouter's Standard and Business tiers have **no minimum spend and no lock-in**; you pay only for what you use ([OpenRouter pricing](https://openrouter.ai/pricing), checked 2026-09-21). The large figure sometimes read as a "maximum" is the BYOK allowance: BYOK is free up to **$25,000/month** of list-price inference, then 5% ([OpenRouter BYOK](https://openrouter.ai/docs/guides/overview/auth/byok.md), checked 2026-09-21). These are constraints on a spend plan, not on a per-token reprice; they are recorded beside the result and never divided into it.

## 4. The cache component, which dominates

The cache hit rate is the input that moves the absolute answer more than any rate, so it gets its own formula and its own warning.

### 4.1 The effective-rate formula

Over a window, let `N_p = M + C` be total prompt tokens (`M` uncached, `C` cache reads), `W` cache writes, `O` output, `h = C / N_p` the hit rate, and `p`, `c`, `w`, `o` the input, cache-read, cache-write and output rates. Then:

$$
\text{cost}_{\text{inference}} = N_p\big[(1-h)\,p + h\,c\big] + W w + O o
$$

The term in brackets is the **effective input rate**: a hit-rate-weighted blend of the miss and hit rates. Because `c` is a small fraction of `p` (2% on the baseline card), the input line spans a factor of `p/c` as `h` moves from 0 to 1, and `h` decides the absolute dollars without changing the ranking between two cards that price `c` as the same fraction of `p`.

### 4.2 The sensitivity is large, and asymmetric

At the measured `h = 97.40%` the input side is nearly free; at 50% it dominates. Holding `N_p = 344.218M` and `O = 3.479M` constant and varying `h` on the baseline card:

| Cache hit rate `h` | Input+cache line | Total (with output) |
| ---: | ---: | ---: |
| 0% | $103.27 | $107.44 |
| 50% | $52.67 | $56.84 |
| 90% | $12.19 | $16.36 |
| **97.40% (measured)** | **$4.70** | **$8.88** |

The same workload costs **12.1×** more at 0% than at 97.4%. The full sweep across providers is in [provider cost comparison](./provider-cost-comparison.md#cache-hit-rate-is-the-dominant-variable); this method only fixes the formula and the direction.

### 4.3 The measured cache fact

On the measured workload run the field breakdown was input **$0.6155**, output **$0.6684**, cache read **$0.2295**: roughly 38.25M cache-read tokens cost about **$0.23**, while the output line cost about **$0.67** on roughly 0.56M tokens. Cache reads were about **69× the output token volume** and about **one third** the output cost. That is the arithmetic behind the lever: at a cache-read rate that is 2% of input, the **output rate dominates the comparison**, and the cheapest-output candidate — not the cheapest-input one — is the one that moves the bill. A candidate that undercuts on input while charging more for output is a trap for this workload.

### 4.4 A hit rate is a workload property, not a provider constant

> [!WARNING]
> A cache hit rate measured on one provider must **not** be transplanted to another without evidence. The measured 97.4% is a property of the workload and the prompt shape *as much as* of the provider: it depends on whether the routed endpoint caches at all, on prompt-prefix stability (a cache unit is credited only on a full prefix match), on request spacing relative to cache retention, and on provider stickiness across requests. OpenRouter lists 22 endpoints for the baseline slug and only the DeepSeek endpoint advertises implicit caching, while its default routing load-balances by price across all of them ([OpenRouter endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints), checked 2026-09-21). An unpinned deployment can land on a host without implicit caching, and the same prompt sequence can produce a materially different `h`. The honest comparison is to **measure `h` on the candidate under the identical prompt sequence**, or to hold `h` equal by assumption and label the difference unmeasured. A reprice that silently carries 97.4% across providers is a `refused` counterfactual wearing a point value.

## 5. Validation

A reprice is plausible when the arithmetic is consistent; it is **right** only when an independent provider number agrees. This section says which ground truth exists per regime, what reconciles exactly, what can only be sanity-checked, and how to catch the specific failure where a harness price table disagrees with a provider invoice.

### 5.1 Ground truth, per regime

| Regime | Ground-truth surface | Grain | What it reconciles |
| :--- | :--- | :--- | :--- |
| Marketplace — Kilo | `GET https://api.kilo.ai/api/profile/usage?period=all&viewType=personal` (undocumented; Bearer `$KILO_API_KEY`) returns per-UTC-day `total_cost` in microdollars plus token totals | account × UTC day | the rate schedule, at account-day grain; **not** per-model or per-project |
| Marketplace — OpenRouter | `GET /api/v1/key` (plain key) returns USD day/week/month; `/generation?id=` per request; `/activity` per day × model × provider | key / request / day | USD at request and day grain — but no key exists in this jail |
| Metered first-party — z.ai, Cerebras | per-response `usage` tokens; console CSV for dollars | response / month | token cross-check only; no dollar API |
| Subscription — Claude, Codex, agy | no dollar surface for an individual; quota percentages only | session / window | nothing dollar-denominated |
| Subscription — Copilot | user billing endpoints return USD/AI credits per model per day/month, with a fine-grained PAT (`Plan:read`) | user × model × day | dollars, if an eligible token can be minted |
| Org — Anthropic | `GET /v1/organizations/cost_report` (USD/day, grouped by workspace and description) + `usage_report/messages` (tokens) | org × day × workspace × model | dollars by workspace, tokens by key/workspace/model |
| Org — OpenAI | `/organization/costs` (USD/day, grouped by project/api_key/line_item) + `/organization/usage/completions` (tokens, grouped by project/user/key/model) | org × day | dollars by project/key; tokens by user |
| Org — OpenRouter | `/activity` per day × model × provider, `group_by=workspace`; `/analytics/query` | org × day × workspace | dollars by workspace |
| Org — Google | Cloud Billing → BigQuery export, with `project.id` and labels | billing account × project × SKU | dollars by project/label |

Sources for the org rows are in [provider billing APIs](./provider-billing-apis.md); the Kilo endpoint is the one surface reachable with the credentials present, and it is a non-contract dashboard route.

### 5.2 What reconciles exactly

One number reconciles to the microdollar today: **the Kilo account-day total**, on days when a single model dominates. The provider-reported `total_cost` equals the flat-peak schedule identity `(input − cache_hit)·0.30 + output·1.20 + cache_hit·0.006` on the sampled days:

| UTC day | Provider-reported | Local schedule identity |
| :--- | ---: | ---: |
| 2026-09-19 | $1.039107 | $1.039106 |
| 2026-09-16 | $0.109951 | $0.109950 |
| 2026-09-20 | $3.477694 | $3.477470 |
| 2026-09-21 (live read) | $17.375172 | $17.375174 |

This is direct evidence that Kilo applied the flat peak schedule and did not pass DeepSeek off-peak through, and it is a provider number, not a local table ([data sufficiency §3.2](./data-sufficiency.md#32-what-can-actually-validate-it--and-what-cannot), [provider cost comparison](./provider-cost-comparison.md#the-honest-limitation-the-kilo-rate-is-a-schedule-estimate-not-a-kilo-invoice)). It also proves the semantics the reprice depends on: `total_input_tokens` is **inclusive** of cache hits, so `uncached = total_input − cache_hit` -- with `cache_hit` the true cached count (solved from the provider's dollars, per [provider cost comparison §5](./provider-cost-comparison.md#the-total_cache_hit_tokens-trap)), never Kilo's unpopulated `total_cache_hit_tokens` field; a naive local sum that adds cache reads to the prompt total double-counts most of the prompt.

The account-day total is a **superset** of any one workload — all models, all agents, including the Claude Code wire-bridge traffic — so it validates the *rate*, never the per-record amount. A reprice of one workload cannot be reconciled exactly against it.

### 5.3 What can only be sanity-checked

- **Per-record dollars against Kilo.** Kilo computes `cost_microdollars` per request server-side but exposes no per-request read-back, and the wire-bridge drops the field before it reaches any agent. So the per-record figure stays a shadow estimate forever against Kilo ([data sufficiency §3.2](./data-sufficiency.md#32-what-can-actually-validate-it--and-what-cannot)).
- **Any subscription regime.** Claude Max/Pro, ChatGPT/Codex, and Antigravity have no dollar surface for an individual. Claude Code's OpenTelemetry `claude_code.cost.usage` is a local list-price approximation that the vendor's own docs call an approximation, not a bill.
- **agy and Copilot per-request.** agy carries no token fields at all; Copilot writes per-model totals only at session shutdown, with no per-request record.

### 5.4 The failure this method exists to catch: a table that agrees with itself

A harness that applies its own price table and then measures the fit to it produces R² = 1.000000 with residuals below 4e-16 — and proves exactly one thing: **one invariant schedule was applied.** It does not prove the provider billed those amounts. That is the measured history of the Kilo baseline: the handoff fitted a three-variable schedule to 171 pi records, and the schedule turned out to be pi's own `~/.pi/agent/models.json` row, which in turn equals Kilo's published catalog ([data sufficiency §3.1](./data-sufficiency.md#31-a-perfect-fit-is-not-evidence-of-correct-billing)). The self-referential fit is the failure mode, and a reprice built on the same table inherits it.

Detection is a comparison against a **provider-computed** number, bucketed to the same `(provider, UTC day, model)` and deduped by the same rule, with the design's named findings ([usage-ledger](../reference/usage-ledger.md#provider-reconciliation)):

- `price_mismatch` — tokens match but cost drifts: the rate table is wrong.
- `missing_events` — provider tokens exceed local: traffic the ledger never saw.
- `double_count` — local exceeds provider: a dedupe or adapter bug.
- `bucket_misalignment` — totals match across a window but not per day: a timezone or granularity error.
- `no_provider_api` — the provider exposes no surface; recorded once, never as "0 discrepancies".

### 5.5 The measured gap is the calibration signal

> [!IMPORTANT]
> The Kilo rates currently available come from a **harness table** — `~/.pi/agent/models.json` — and the measured 24-hour figure of **$8.8755** is a shadow cost at that table, not an invoice. The one provider-reported number is the account-day meter.

The local estimate for the current day and the user's dashboard figure differ in a way that is itself informative:

| Basis | Window | Local estimate | Note |
| :--- | :--- | ---: | :--- |
| local-day | local midnight → now | ~$4.18 | sums the project's own agent work |
| UTC-day | 00:00Z → now | ~$6.47 | the same traffic, bucketed by UTC day |
| dashboard | Kilo's own day bucket | ~$5 | a **user report**, not a fetched provider number |

The local estimate **straddles** the dashboard figure. That is the expected shape of a boundary-and-coverage difference: the two local buckets differ because they start at different midnights and cover different traffic, and the provider's bucket sits between them. A **rate** error would scale with tokens and move all three together; a **boundary or coverage** difference moves the two local buckets apart and leaves the provider figure between them. So the gap is the calibration signal — it says the rate table is in the right order of magnitude — and it does **not** establish penny-exactness. Only the account-day identity in [§5.2](#52-what-reconciles-exactly) does that, and only for the rate.

## 6. The work deployment

At work every source is metered at API prices, which changes the method in four ways.

### 6.1 What changes

1. **Actual dollars exist**, but at day/account grain rather than per event. The provider's usage and cost APIs become the **primary** source, and the ledger is daily-grain by construction. The event schema needs a companion **`cost_actual_grain`** ∈ {`event`, `session`, `day`, `account`} plus the provider object id (workspace/project/key): a day-grain dollar figure must never masquerade as an event-grain actual. It stays null on the event and lives in an aggregate, or an allocation is computed and its fidelity is `estimated`.
2. **The local transcript may be absent.** Corporate MDM, server-side runs, and CI mean the personal-machine evidence base — the ~45 jail homes and host homes the project reads today — does not exist. Reading agent session stores at work also means reading prompt text, source code, and frequently customer data or PII, which is governed by acceptable-use, DLP, residency and, in some jurisdictions, employee-monitoring rules. The metadata-only route ([§6.4](#64-the-metadata-only-minimum-viable-version)) exists for that reason.
3. **Attribution is the hard part**, because provider cost breakdowns key on provider-side identity objects, not on request metadata ([§6.2](#62-attribution-when-the-provider-reports-only-per-key-totals)).
4. **Capacity is still unpublished.** Org spend limits, budgets and seats are capacity artifacts, but the usage/cost APIs report **consumption**, not capacity, so the `fee / capacity` frame still needs committed capacity entered separately as a first-class input.

### 6.2 Attribution when the provider reports only per-key totals

The governing rule: **provider cost and usage breakdowns are keyed on provider-side identity objects**, not on arbitrary request metadata.

| Provider | Token grouping | Dollar grouping | Attribution unit |
| :--- | :--- | :--- | :--- |
| Anthropic | `api_key_id`, `workspace_id`, `model`, `service_tier`, … | `workspace_id` + `description` (parsed to model/token type) | workspace or key |
| OpenAI | `project_id`, `user_id`, `api_key_id`, `model` | `project_id`, `api_key_id`, `line_item` — **not** `user_id` | project or key |
| OpenRouter | workspace + model + provider | workspace + model + provider | workspace |
| Google | GCP project + labels | GCP project + labels + SKU | project/label |
| Kilo | dashboard By Day / By Model / By Project, expanding to per-user | same, dashboard-only | org/user/project |

The trap: request-level identity fields do **not** become cost dimensions. OpenAI accepts `metadata` (up to 16 key/value pairs) and `safety_identifier`/`prompt_cache_key`, but `/organization/costs` cannot group by them, and its `user_id` is the **org member** id, not the request `user` value; Anthropic's `metadata.user_id` is likewise not a grouping dimension ([provider billing APIs](./provider-billing-apis.md)). So if a team shares one key, **no provider API can split that key's dollars by person**. Attribution must be designed into the **credential topology** — one Anthropic workspace, OpenAI project, OpenRouter workspace, or GCP project per team or project, and a per-user key only where per-user dollars are required — which is an org policy the ledger can demand but not create. OpenRouter is the one exception: its request `user` surfaces as `external_user` in `/generation` alongside `total_cost`.

### 6.3 What org-level cost APIs buy

They buy the thing an individual cannot get: **provider-computed dollars per day by workspace, project, key or model**. That is the calibration signal [§5](#5-validation) needs. It also makes three reconciliation conclusions reachable that a single operator cannot reach: price-table validity (compare provider daily USD to `sum(tokens × table rate)` per model), missing events (billed tokens exceeding observed means untracked consumers), and shared-key leakage (a key whose provider total exceeds the sum of locally attributed sessions). It does **not** buy per-request dollars or per-request token mix; the only per-request path is an in-path gateway, which the project's post-hoc posture excludes and an employer may forbid or route through its own gateway.

### 6.4 The metadata-only minimum viable version

Do not read transcripts. The minimum viable work deployment is:

1. **Run one daily (or hourly) collector** that calls the org admin APIs: Anthropic `cost_report` + `usage_report` (+ Claude Code analytics for per-user), OpenAI `/organization/costs` + `/organization/usage/completions`, OpenRouter `/activity` (+ `/generation` when per-request detail is needed), and the GCP BigQuery export.
2. **Enforce attribution structure as a prerequisite**: one workspace/project/key per team, per-user keys only where needed.
3. **Store only aggregates** keyed by `provider × day × model × workspace/project/key/user`, with tokens, dollars, `cost_actual_grain`, `attribution_grain`, and coverage.
4. **Reconcile at `day × provider × model × dimension`**; emit explicit `no_provider_api` and coverage findings; **never coalesce a null to 0**.
5. **Use shadow cost only where the provider genuinely produces no dollars** (residual subscription seats, API-less metered providers), and keep the collector out of the request path and out of content. Document that per-user attribution is a management decision with employee-monitoring implications.

## 7. A worked example, end to end

The measured 24-hour workload from [Kilo pricing handoff](./kilo-pricing-handoff.md) (window 2026-09-20T14:47Z → 2026-09-21T14:47Z), repriced on two cards. Every input is labelled as an observation or an estimate.

### 7.1 The inputs, and their provenance

| Field | Value | Provenance |
| :--- | ---: | :--- |
| Uncached input `M` | 8,964,000 | **observed** token fields in local pi records; the 24-hour window is an **estimate** (a snapshot, not a closed period) |
| Output `O` | 3,479,000 | same |
| Cache reads `C` | 335,254,000 | same |
| Cache writes `W` | 0 | same; a genuine observed zero for this route |
| Total prompt `N_p = M + C` | 344,218,000 | derived |
| Total billed `T = N_p + O` | 347,697,000 | derived |
| Hit rate `h = C / N_p` | 97.3958% | derived from observed tokens on **Kilo**, not transplantable ([§4.4](#44-a-hit-rate-is-a-workload-property-not-a-provider-constant)) |
| Kilo rates `p/c/o` | 0.300 / 0.006 / 1.200 | **estimated** — the harness table (`~/.pi/agent/models.json`), byte-equal to Kilo's published catalog ([Kilo `/models`](https://api.kilo.ai/api/gateway/models), checked 2026-09-21) |
| DeepSeek off-peak `p/c/o` | 0.150 / 0.003 / 0.600 | **published list**, read 2026-09-21; the window's intraday split is **unverified** |
| Fee `k_fee` | 1.000 (Kilo, operator report) / 1.05 (Kilo documented) / 1.055 (OpenRouter) | operator report is `unverified`; documented values are sourced |
| `cost_actual` per record | **unavailable** | no per-record provider dollar exists on this route |

### 7.2 The counterfactual

Using `cost = M·p + C·c + O·o` (no write line, since `W = 0` and neither card prices writes for this slug):

| Card | Inference $ | `k_fee` | All-in $ | Blended $/M total |
| :--- | ---: | ---: | ---: | ---: |
| Kilo flat = DeepSeek peak | 8.8755 | 1.000 | 8.8755 | 0.0255 |
| Kilo flat, documented 5% fee | 8.8755 | 1.050 | 9.3193 | 0.0268 |
| OpenRouter / DeepSeek off-peak | 4.4378 | 1.055 | 4.6818 | 0.0135 |
| OpenRouter peak | 8.8755 | 1.055 | 9.3637 | 0.0269 |

The component split on the Kilo card: input **$2.6892** (30.3%), cache read **$2.0115** (22.7%), output **$4.1748** (47.0%). Output is the largest single line on 1% of the tokens; cache reads are 97.4% of the tokens for 22.7% of the cost. The same comparison and its break-even analysis are in [provider cost comparison](./provider-cost-comparison.md#the-measured-24-hour-workload-costed); this method does not repeat it.

### 7.3 The degradation, demonstrated

Suppose the same workload's cache split were `unavailable` — as it is on the Claude wire-bridge path, where input and cache are structurally zeroed ([environment](../reference/environment.md#what-the-bridge-does-and-does-not-preserve)). The observed total prompt `N_p = 344.218M` and output `O = 3.479M` still constrain the answer:

- **All-miss bound (`h = 0`):** input line `N_p · p = 344.218 × 0.30 = $103.27`; total `$107.44`.
- **All-hit bound (`h = 1`):** cache line `N_p · c = 344.218 × 0.006 = $2.07`; total `$6.24`.

So the counterfactual is **bounded** to **$6.24–$107.44**, not a point and not a zero. If `output_tokens` were also `unavailable`, the input+cache line alone would be a **floor** ($2.07 at the baseline — the all-hit bound, because the cache split is exactly what is missing) and the total would be **refused**. If the model id matched no row, the counterfactual would be **refused** with one `price_gap`. None of these paths writes a plausible-looking number.

### 7.4 What the worked example does not claim

- It does **not** claim Kilo billed $8.8755. That is a shadow cost at a harness table that equals Kilo's published schedule; the provider-reported account-day meter is a different, coarser number ([§5.5](#55-the-measured-gap-is-the-calibration-signal)).
- It does **not** claim the off-peak figure is achievable without measuring `h` on the candidate; the 97.4% is a Kilo observation.
- It does **not** claim the 24-hour window is a closed accounting period; the handoff's own note says the run files were still being appended.
- It does **not** claim the dashboard figure is a fetched provider number; it is a user report.

## 8. Fast-moving — verify before building

Prices, windows and limits are point-in-time. Re-check each before a reprice is trusted.

- **Kilo's flat vs off-peak.** The single most valuable cell. Kilo documents one flat rate; the upstream halves it off-peak. The account-day identity evidence says Kilo bills flat, on the days sampled — re-check before assuming it holds.
- **Kilo's cache-read rate.** The machine-readable `/models` API says $0.006/M; the model page shows $0.01/M. At this cache volume the difference is 15.1% of the Kilo bill.
- **The credit-purchase fee.** Kilo's 5% was added to the docs on 2026-08-26; the operator's zero-fee experience is `unverified`. One receipt settles it.
- **OpenRouter's peak overrides and endpoint roster.** 22 endpoints on 2026-09-21, only the DeepSeek endpoint advertising implicit caching; the roster moves, and the peak windows are two weekday UTC periods.
- **The undocumented Kilo account endpoint.** `api.kilo.ai/api/profile/usage` is a dashboard route, not a contract; it may change without notice.
- **Model slugs and tokenizers.** Pin the slug and the endpoint; a `-latest` alias or a different tokenizer moves every token count and therefore every dollar.
- **Subscription capacities.** Copilot allowances, the Codex token-credit card, the z.ai GLM Coding Plan Pro/Max prices, and the Claude/Antigravity denominators are all either perishable or unpublished.
- **Provider API grouping dimensions and retention.** Anthropic and OpenAI bucket caps and group-by lists change; retention is unstated for most reports.

## 9. Sources

- [usage-ledger](../reference/usage-ledger.md) — the fidelity, null, shadow/actual, regime, coverage, identity and reconciliation vocabulary this method extends.
- [sqlite-usage-ledger](../reference/sqlite-usage-ledger.md) — the built SQLite ledger, pricing, and ingest commit boundary.
- [rate cards](../reference/rate-cards.md) — the checked-in row-level table this method references instead of duplicating.
- [data sufficiency](./data-sufficiency.md) — the self-referential-fit failure, the account-day reconciliation, and the per-regime validatability table.
- [provider cost comparison](./provider-cost-comparison.md) — the Kilo-versus-OpenRouter decision, the full hit-rate sweep, and the measured 24-hour costing.
- [provider billing APIs](./provider-billing-apis.md) — the per-provider usage/cost surfaces and the org credential prerequisites.
- [Kilo pricing handoff](./kilo-pricing-handoff.md) — the measured 24-hour token counts and their provenance.
- [corpus inventory](../reference/corpus-inventory.md) — the stores, schemas and dedupe traps the input contract must survive.
- [environment](../reference/environment.md) — why the wire-bridge zeroes input and cache, which is the canonical `unavailable` field.
- [Kilo `/models` API](https://api.kilo.ai/api/gateway/models) — the machine-readable rate schedule, read 2026-09-21.
- [Kilo pricing FAQ](https://kilo.ai/pricing), [adding credits](https://kilo.ai/docs/getting-started/adding-credits), [Kilo Pass](https://kilo.ai/pricing/kilo-pass), [authentication](https://kilo.ai/docs/gateway/authentication) — the credit fee, the bonus tiers, and BYOK at $0, read 2026-09-21.
- [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) and [KV cache](https://api-docs.deepseek.com/guides/kv_cache) — the off-peak/peak windows and implicit prefix caching, read 2026-09-21.
- [OpenRouter pricing](https://openrouter.ai/pricing), [FAQ](https://openrouter.ai/docs/faq.md), [BYOK](https://openrouter.ai/docs/guides/overview/auth/byok.md), [endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) — purchase fees, minimums, BYOK terms, and the 22-endpoint roster, read 2026-09-21.
- [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) — cache read 0.1× input and cache write 1.25×/2×, read 2026-09-21.
- [OpenAI pricing](https://platform.openai.com/docs/pricing.md) — cached-input discounts, cache writes on some models, and batch at 50%, read 2026-09-21.
- [Google Gemini pricing](https://ai.google.dev/gemini-api/docs/pricing) — context-cache storage at $1.00 per M-token-hour, read 2026-09-21.
- [Alibaba Model Studio billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) — explicit cache creation at 125% and hits at 10% of input, read 2026-09-21.
- [Groq prompt caching](https://console.groq.com/docs/prompt-caching) — free 50% cached-input discount with no separate field, read 2026-09-21.
- [Copilot billing](https://docs.github.com/en/copilot/concepts/billing-and-usage/individuals/billing) and [model pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing) — credit allowances and long-context tiers, read 2026-09-21.
- [ChatGPT pricing](https://learn.chatgpt.com/docs/pricing) — the token-credit rate card, read 2026-09-21.
- [z.ai devpack](https://docs.z.ai/devpack/overview) — the GLM Coding Plan entry point; Pro/Max prices `unverified`, read 2026-09-21.
- [Anthropic usage/cost API](https://platform.claude.com/docs/en/manage-claude/usage-cost-api) and [OpenAI Admin APIs](https://developers.openai.com/api/docs/guides/admin-apis.md) — the org dollar surfaces and their grouping dimensions, read 2026-09-21.
- [claude-meter write-up](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits) and [claude-meter](https://github.com/abhishekray07/claude-meter) — the community, single-account inference of Claude window budgets, labelled secondary, read 2026-09-21.
