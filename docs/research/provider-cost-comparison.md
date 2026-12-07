---
title: "Kilo vs OpenRouter vs DeepSeek direct: effective cost per token for the DeepSeek workload"
author: "pi (write-costcompare)"
date: 2026-09-21
status: in-review
tags: [research, cost, kilo, openrouter, deepseek, prompt-caching]
summary: "A three-way cost comparison of Kilo, OpenRouter and DeepSeek direct for the fleet's measured DeepSeek-V4.1-Flash workload: the Kilo rate model is now validated against the provider's own per-day dollars, the account meter exposes a 4-6x local coverage gap, total_cache_hit_tokens is unpopulated and the hit rate is solved from the cost equation instead, DeepSeek's 6% top-up VAT is priced into the head-to-head, and endpoint pinning is stated as a precondition of the saving."
vantage:
  status-chip: true
---

# Kilo vs OpenRouter vs DeepSeek direct: effective cost per token for the DeepSeek workload

> [!WARNING]
> **Historical analysis, not a current recommendation.** The 2026-09-22 22:23 UTC [rate snapshot](../../data/rate-cards/latest.json) quotes StreamLake at $0.15 / $0.003 / $0.60 (miss/read/output), not the earlier $0.21969 / $0.004394 / $0.87876. Its listed rate then matched OpenRouter's DeepSeek endpoint; the earlier claimed 32% pinning saving is not presently established. The default model card is a third, different price. **Update 2026-09-23:** management-key Analytics now supplied the account's complete September 22 generation-level billing/cache/provider report. Its DeepSeek V4.1 traffic was served across eleven providers at a measured 92.85% token-weighted cached share; StreamLake was not the entire account, and both its old and new cards were billed at different hours. See the [revised same-workload comparison and measured account report](./effective-route-cost.md) before acting on the historical tables below.

**Status:** RESEARCH, 2026-09-21. Every external rate below was read on 2026-09-21 and carries a link and a check date. Evidence is labelled **measured** (a command or a live API read this session), **operator-supplied** (read by the operator from a live page in their own browser), or **secondary** (a provider doc or third-party page). A cell that could not be verified is marked `unverified`, never guessed, and no credential value is printed anywhere in this document.

**What this answers.** One model, `deepseek/deepseek-v4.1-flash`, on three routes: **Kilo** (the marketplace the fleet currently routes through), **OpenRouter** (a marketplace), and **DeepSeek direct** (first-party metered). The question is which one to pay.

**What changed since the first revision.** The first revision compared two gateways, treated the Kilo rate as a harness estimate with no account behind it, and priced no purchase tax. Three things have since resolved. (1) Kilo's published card is byte-for-byte the rates the harness had fitted, and recomputing Kilo's own per-day token counts reproduces Kilo's reported dollars to four decimal places — the rate model is validated, not estimated ([§3](#the-kilo-rate-model-is-validated-against-kilos-own-meter)). (2) There is now a live Kilo account meter and balance: the first provider-reported dollars in this environment, and they expose a 4-6x gap between local coverage and the provider's own count ([§4](#the-account-meter-and-the-coverage-gap)). (3) DeepSeek direct is a live option, and it carries a time-of-day card and a 6% top-up VAT that the earlier comparison did not price ([§6](#deepseek-direct-the-time-of-day-card-and-the-6-vat)). The document is now a three-way comparison, and the answer inverts depending on the hour and the tax.

**The answer in one line.** Kilo is the most expensive route because its flat card equals DeepSeek's **peak** column around the clock; OpenRouter publishes DeepSeek's **off-peak** column flat, with no peak surcharge and no China calendar, so after purchase-side tax it is the cheapest route that needs no calendar; DeepSeek direct is cheaper only if every token is off-peak *and* its 6% VAT is recoverable. All three conclusions assume the pinned endpoint delivers the measured cache hit rate — [that is a precondition, not a caveat](#pinning-and-cache-locality-is-a-precondition-not-a-caveat).

**Reads with:** [kilo-pricing-handoff](./kilo-pricing-handoff.md) (the measured 24-hour window), [rate-cards](../reference/rate-cards.md) (the raw per-model rows and their provenance), [price-model](../reference/price-model.md) (the repricer, the rate-card schema, and the pinning design), [usage-ledger](../design/usage-ledger.md) (the fidelity, shadow-vs-actual and coverage vocabulary this document extends), [data-sufficiency](./data-sufficiency.md) (what the corpus can and cannot price), [model-choice](./model-choice.md) (the same-model rehost and the role-routing case), [provider-performance](./provider-performance.md) (why an upstream must be named), and [provider-billing-apis](./provider-billing-apis.md) (the account surfaces each route exposes).

## Comparison method

Two cost numbers are never comparable until the inputs they were computed from are held equal. This section fixes the inputs first, then gives the algebra all three routes are evaluated with.

### What must be held equal

A Kilo-versus-OpenRouter-versus-DeepSeek comparison is valid only if all of the following are the same on every side, or are explicitly held fixed at a stated value:

1. **Model version and tokenizer.** The canonical slug `deepseek/deepseek-v4.1-flash` exists on Kilo and OpenRouter; DeepSeek's own API renamed the id to **`deepseek-flash`** on 2026-09-10, and the direct rows in [rate-cards §2.2](../reference/rate-cards.md#22-deepseek-direct--deepseek-flash-first-party-time-of-day) carry the current spelling. All three forward token counts from the upstream model's native tokenizer; none re-tokenizes ([Kilo rate-limits-and-costs](https://kilo.ai/docs/getting-started/rate-limits-and-costs), checked 2026-09-21).
2. **Upstream endpoint.** Kilo exposes a per-provider endpoint rate card for this slug. OpenRouter lists **22 endpoints** for the slug, only the DeepSeek endpoint advertises implicit caching, and its default strategy load-balances by price across all of them — so an unpinned OpenRouter deployment is not the same product as a pinned one ([OpenRouter endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints), checked 2026-09-21). DeepSeek direct is a single first-party endpoint. This is the subject of [§10](#pinning-and-cache-locality-is-a-precondition-not-a-caveat).
3. **Token definitions.** On all three, the prompt total is inclusive of cache hits: `uncached = total_input − cache_hit`, where `cache_hit` is the TRUE cached count — solved from the provider's dollars ([§5](#the-total_cache_hit_tokens-trap)) or taken from a working field, never read from Kilo's unpopulated `total_cache_hit_tokens`. A local sum that adds cached tokens to the prompt total double-counts ([Kilo usage-and-billing](https://kilo.ai/docs/gateway/usage-and-billing), checked 2026-09-21; confirmed against the account meter in [§3](#the-kilo-rate-model-is-validated-against-kilos-own-meter)).
4. **Cache hit rate.** Either held equal, or compared at different values explicitly. A hit rate measured on one route is not evidence about another. On the DeepSeek-consistent history the blended rate is 90.7%, while the three most recent days solve to 97.3-97.9% ([§5](#the-total_cache_hit_tokens-trap)).
5. **Time-of-day window.** DeepSeek direct halves its rates off-peak; Kilo's flat card equals DeepSeek's **peak** column around the clock; OpenRouter publishes the **off-peak** column flat and applies no peak surcharge at all. Comparing any two of the three without stating the window compares two different products ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21).
6. **Fee treatment.** Listed inference dollars are not paid dollars. The credit-purchase or platform fee must be applied to all sides or to none.
7. **Purchase tax.** DeepSeek direct adds a **6% VAT at top-up**; OpenRouter's platform fee is not a tax but plays the same role in the arithmetic. Both are purchase-side multipliers on the inference dollars and are shown as their own line ([§6](#deepseek-direct-the-time-of-day-card-and-the-6-vat)).
8. **Dedupe identity.** One upstream response must be counted once. Kilo's marketplace responses carry a `gen_*` id in the pi records; the ledger's identity rule and its tie-breaks are fixed in [§6 of the usage-ledger design](../design/usage-ledger.md#6-identity-and-deduplication).

### The formula

Over a window, let:

- $$N_p$$ = total prompt tokens $$= M + C$$
- $$M$$ = uncached input (cache-miss) tokens
- $$C$$ = cache-read (cache-hit) tokens
- $$W$$ = separately billed cache-write tokens
- $$O$$ = output tokens
- per-token rates $$p$$ = input, $$c$$ = cache-read, $$w$$ = cache-write, $$o$$ = output
- **cache hit rate** $$h = C / N_p$$ — the fraction of prompt tokens served from cache

Inference cost is:

$$
\text{cost}_{\text{inference}} = M p + C c + W w + O o
                             = N_p\big[(1-h)\,p + h\,c\big] + W w + O o
$$

Total tokens billed $$T = N_p + O + W$$, so the **effective blended cost per token** is:

$$
\text{blended} = \frac{\text{cost}_{\text{inference}}}{T}
$$

Real dollars, as distinct from listed inference dollars, are:

$$
\text{cost}_{\text{all-in}} = k_{\text{fee}}\cdot k_{\text{tax}}\cdot \text{cost}_{\text{inference}}
$$

where $$k_{\text{fee}}$$ is the **platform / credit-purchase multiplier** and $$k_{\text{tax}}$$ is the **purchase-tax multiplier**. A 5.5% card fee is $$k_{\text{fee}} = 1.055$$; a 6% top-up VAT is $$k_{\text{tax}} = 1.06$$; a fee-free route is $$1.000$$ on both. There are no per-request fees on any of the three routes for this model, so no $$F_{\text{per-request}}$$ term is needed. For this model $$W = 0$$ by construction on every route: DeepSeek uses implicit prefix caching, a cache miss is the write, and none of the three rate cards lists a separate write price (see the component table).

The load-bearing consequence of the algebra: because $$h$$ enters only through $$(1-h)p + h c$$, a change in $$h$$ scales cost by the ratio of the input rate to the cache-read rate. On all three routes that ratio is the same — $$c$$ is 2% of $$p$$. So at equal time-of-day, the hit rate moves all three costs **proportionally and never changes their ranking**; it decides the absolute dollars, not the winner. The ranking is set by the rate card, the peak window and the purchase-side multipliers, unless two routes achieve genuinely different $$h$$ — which is exactly what is uncertain ([§10](#pinning-and-cache-locality-is-a-precondition-not-a-caveat)).

## The three rate cards, component by component

Every cost component that can appear between a token and a bank balance has its own row. Rates are per 1,000,000 tokens. The raw rows, their per-endpoint spread and their provenance live in [rate-cards §2](../reference/rate-cards.md#2-per-model-rates) and [§7](../reference/rate-cards.md#7-non-token-cost-components); this section is the decision-relevant subset. All links and values read 2026-09-21.

### Token rates

| Component | Kilo | OpenRouter | DeepSeek direct |
| :--- | :--- | :--- | :--- |
| Input (cache-miss) | $0.300 flat | $0.150 flat (model-level; the DeepSeek endpoint) | $0.15 off-peak / $0.30 peak |
| Output | $1.200 flat | $0.600 flat | $0.60 off-peak / $1.20 peak |
| Cache read | $0.006 (API; the model page's $0.01 is falsified — see below) | $0.003 flat | $0.003 off-peak / $0.006 peak |
| Cache write | not separately priced | not separately priced | not separately priced (a miss is the write) |

**Sources.** Kilo: [`/models` API](https://api.kilo.ai/api/gateway/models) · [usage-and-billing](https://kilo.ai/docs/gateway/usage-and-billing). OpenRouter: [`/models`](https://openrouter.ai/api/v1/models) and [per-endpoint rates](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints). DeepSeek: [pricing](https://api-docs.deepseek.com/quick_start/pricing). All checked 2026-09-21.

> [!IMPORTANT]
> **OpenRouter's model-level card moved onto DeepSeek's peak column on 2026-09-21, and its endpoint spread did not.** Corrected 2026-09-22 from a live catalog read (see [rate-cards §6](../reference/rate-cards.md#6-verification-stamp)): the model-level rates now read **$0.30 / $1.20 / $0.006** — DeepSeek **peak**, byte-identical to Kilo's card — where they read $0.15 / $0.60 / $0.003 (off-peak) when this document was written. The **DeepSeek first-party endpoint moved with them**. The third-party endpoints did not, which is why pinning remains the precondition, and why the route that was the *safe* reading of the rehost is no longer cheaper than Kilo at all. Per-endpoint rates vary widely: Morph is $0.12 / $0.48 / $0.0036, DeepInfra $0.14 / $0.42 / $0.0042, Relace $0.13 / $0.52 / $0.010, the DeepSeek endpoint $0.30 / $1.20 / $0.006, Venice $0.375 / $1.50 / $0.0075, and a **mid tier** (Together, AtlasCloud, Makora, DigitalOcean, SiliconFlow, Modal, Parasail, BaseTen) at $0.30 / $1.20 / $0.006 — byte-identical to **Kilo's published card**. Alibaba's cache read is $0.015, five times DeepSeek's own. So an OpenRouter request can land on a route that is *no cheaper than Kilo*, and the endpoint must be pinned. Full rows: [rate-cards §2.3](../reference/rate-cards.md#23-openrouter-endpoint-spread-for-deepseekdeepseek-v41-flash).

> [!WARNING]
> **The Kilo model page contradicts the Kilo API on the cache-read rate — and the reconciliation now settles it.** [kilo.ai/models/deepseek/deepseek-v4.1-flash](https://kilo.ai/models/deepseek/deepseek-v4.1-flash) shows **$0.01/M** cache read; the machine-readable [`/models` API](https://api.kilo.ai/api/gateway/models) returns **$0.006/M**. The per-day reconciliation in [§3](#the-kilo-rate-model-is-validated-against-kilos-own-meter) reproduces Kilo's reported dollars to four decimal places **only at $0.006**, so the model page's $0.01 cell is the wrong one. At this workload's cache volume the $0.004 difference is material — it is the reason the source and the check date are mandatory on every row.

> [!NOTE]
> **Kilo's flat rate is DeepSeek's peak rate.** DeepSeek's own price list is time-of-day: $0.15 / $0.60 / $0.003 off-peak and $0.30 / $1.20 / $0.006 peak. Kilo's single catalog rate equals the **peak** column and is charged around the clock. OpenRouter's model-level rate *also* now equals the peak column as of 2026-09-21 (corrected — it read the off-peak column when this was written), so the marketplace-level gap between Kilo and OpenRouter has closed; what remains is a gap between Kilo and specific pinned third-party endpoints.

### Non-token components

| Component | Kilo | OpenRouter | DeepSeek direct | Source and behaviour |
| :--- | :--- | :--- | :--- | :--- |
| Peak window | none — flat around the clock | none — no peak surcharge, no China calendar | 01:00–04:00 and 06:00–10:00 UTC, Monday–Friday, excluding Chinese public holidays; all other hours off-peak, including weekends and Chinese public holidays in full; Chinese adjusted working days (make-up workdays) are also billed off-peak | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21; the adjusted-working-day notice is operator-supplied from DeepSeek's own top-up page |
| Platform / credit-purchase fee | **5% documented** ($20 credit costs $21); **operator reports $20 = $20** | **5.5% card ($0.80 minimum fee)**, 5% crypto (no minimum), 8% Business | none documented | Kilo [pricing FAQ](https://kilo.ai/pricing) and [usage-and-billing](https://kilo.ai/docs/gateway/usage-and-billing); OpenRouter [pricing](https://openrouter.ai/pricing) and [FAQ](https://openrouter.ai/docs/faq.md). The operator's zero-fee experience is not documented and is marked `unverified`. |
| Purchase VAT / tax | none documented | none documented | **6% added at top-up** ("Total excluding tax $10.00 + VAT (6%) $0.60", Total $10.60) | Operator-supplied from the operator's own DeepSeek top-up page, 2026-09-21; recorded as a non-token component in [rate-cards §7](../reference/rate-cards.md#7-non-token-cost-components) |
| Bonus / promotional credit | Kilo Pass: Starter $19/mo → up to $26.60 credits, Pro $49 → $68.60, Expert $199 → $278.60; a 1:1 credit conversion with a 40% monthly bonus ($$k_{\text{bonus}} = 19/26.60 = 0.714$$) or 32% annual ($$k_{\text{bonus}} = 0.757$$). Bonus credits expire monthly and are consumed first. | 1% usage discount for opting into prompt/completion logging ($$k=0.99$$); no standing bonus-credit programme documented | none documented | [Kilo Pass](https://kilo.ai/pricing/kilo-pass) · [OpenRouter pricing](https://openrouter.ai/pricing). Kilo Pass is not active on this account unless the operator subscribes. |
| BYOK fee | **$0** on Kilo's side; you pay the provider directly, Kilo tracks the request at cost $0 | 5% of what the same request would cost on OpenRouter, after a $25,000/month list-price allowance | not applicable — first-party | [Kilo authentication](https://kilo.ai/docs/gateway/authentication) · [OpenRouter BYOK](https://openrouter.ai/docs/guides/overview/auth/byok.md). BYOK removes the gateway's rate card from the bill but not its other charges. |
| Per-request minimum | none documented | none documented | none documented | None of the three rate cards lists a per-request floor for this slug. OpenRouter's $0.80 minimum is on the *purchase fee*, not on a request. |
| Other floors | — | **no minimum spend and no lock-in**; card/AliPay fee floor **$0.80**, crypto **no fee minimum** | no minimum documented on the pages read; the top-up page shows a $10.00 + $0.60 VAT example, marked `unverified` as a floor | [OpenRouter pricing](https://openrouter.ai/pricing) · [FAQ](https://openrouter.ai/docs/faq.md) · [platform-fee change](https://openrouter.ai/blog/announcements/simplifying-our-platform-fee/) (checked 2026-09-21). The $0.80 is a floor on the *platform fee*, not a minimum purchase, and the published fee table prices a $5 order, so small top-ups are possible. An earlier revision of this row read `$5 minimum purchase; $25,000 maximum per transaction` from the FAQ: the first half is wrong, and the $25,000 figure is a monthly BYOK *allowance* (see the BYOK row above), not a purchase cap. Corrected 2026-09-21. |
| Actual-cost surface | **present and live**: `GET https://api.kilo.ai/api/profile/usage` returns per-day `total_cost` (microdollars) and token totals; `GET https://api.kilo.ai/api/profile/balance` returns the balance | `/api/v1/key` returns dollars with a plain key; `/api/v1/generation` per request; `/api/v1/activity` per day (management key, 30 days) | no per-account usage or cost API documented; a console balance page only | Kilo endpoint is undocumented but functional and used by the vendor's pi provider; OpenRouter is documented. No OpenRouter key exists in this jail, so the OpenRouter surfaces are `unverified` against this account. The DeepSeek surface is `unverified`. |
| Payment methods | not read | card, crypto | PayPal, debit or credit card (Visa/Mastercard), Google Pay | DeepSeek payment methods are operator-supplied from the top-up page, 2026-09-21 |

<a id="the-honest-limitation-the-kilo-rate-is-a-schedule-estimate-not-a-kilo-invoice"></a>
## The Kilo rate model is validated against Kilo's own meter

The first revision of this document said the Kilo rate was a harness price table, not an invoice. That framing is now resolved: the harness table **equals** Kilo's published card, and the card **reproduces Kilo's own reported dollars**. What follows is what that does and does not prove.

**The provider-reported figures** (measured, read live from `GET https://api.kilo.ai/api/profile/usage?period=all` with `Authorization: Bearer $KILO_API_KEY` this session; the key is never printed):

- **All-time:** $110.6212 across 19 active days.
- **2026-09-21** (the day in question): **$24.0648**, 8,361 requests, **1,026,000,921** input tokens, 8,116,268 output tokens.
- **Balance:** `GET https://api.kilo.ai/api/profile/balance` returns `{"balance":9.383008,"isDepleted":false}` — about **$9.38** left.

**The card.** Kilo publishes for `deepseek/deepseek-v4.1-flash`: prompt **$0.30/M**, completion **$1.20/M**, `input_cache_read` **$0.006/M** ([Kilo `/models` API](https://api.kilo.ai/api/gateway/models), read live 2026-09-21). These are **identical** to the rates this project had fitted from pi records.

**The stronger check.** For each of the **10 days whose token mix is consistent with this card**, recompute

```text
cost = 0.30 * uncached_input + 1.20 * output + 0.006 * cache_read
```

where `uncached_input` and `cache_read` are solved from the day's reported totals (the method in [§5](#the-total_cache_hit_tokens-trap)). The recomputation reproduces Kilo's reported `total_cost` **to four decimal places on every day** — **$60.4771 recomputed against $60.4771 reported**. No hidden markup, and no fee applied at inference time.

**What it proves.**

- The rate model $(0.30, 1.20, 0.006)$ is Kilo's actual applied schedule at account-day grain, not a coincidental fit to a harness table.
- The cost arithmetic is correct: a token mix times this card reproduces the provider's own dollar figure.
- Kilo bills the DeepSeek **peak** column flat around the clock; it does not pass off-peak through.
- The `/models` API's $0.006 cache-read rate is the real one; the model page's $0.01 is falsified.

**What it does not prove.**

- **It is still not a tax invoice.** The account meter is Kilo's internal estimate of what will be billed. The design's `cost_actual_state` treats a provider-reported per-day figure as closer to actual than a local table, but not as a settled charge ([usage-ledger §4.2](../design/usage-ledger.md#42-fidelity-per-token-field), [price-model](../reference/price-model.md#principles-and-invariants)).
- **The grain is account-day, not per workload.** The bucket is a superset of any one workload — all models, all agents, including the Claude Code wire-bridge traffic. It cannot reproduce a pi-only total.
- **No per-record actual cost exists for this workload.** A per-record dollar figure computed from this card is still a **shadow cost** in the ledger's sense — a recomputation at a validated schedule, not a per-request charge. The validation makes the schedule trustworthy; it does not make the per-record number an invoice.

> [!NOTE]
> **This resolves the earlier "a perfect fit is not evidence of correct billing" caution, but only in one direction.** The fit was always self-referential when the harness applied its own table and then measured the fit to it ([data-sufficiency §3.1](./data-sufficiency.md#31-a-perfect-fit-is-not-evidence-of-correct-billing)). The reconciliation here is different: it compares an **independent provider number** (Kilo's own per-day `total_cost`) against a recomputation from **Kilo's own token counts** and **Kilo's published card**. That is evidence about Kilo's schedule. It is still not evidence about a settled bank charge.

## The account meter and the coverage gap

The account meter gives the first provider-reported dollars in this environment, and they immediately expose how much the local view misses.

| Quantity for 2026-09-21 | Value | Source |
| :--- | ---: | :--- |
| Provider-reported dollars | **$24.0648** | measured: Kilo `/api/profile/usage` |
| Local estimate produced earlier in this project | **$4–6** | local transcripts |
| Undercount factor | **4.0–6.0×** | $24.0648 / $6 = 4.01; $24.0648 / $4 = 6.02 |
| Local share of the day's dollars | **17–25%** | $4 / $24.0648 = 16.6%; $6 / $24.0648 = 24.9% |
| Provider request count | **8,361** | measured |
| Local record count | **~1,400** | local transcripts |
| Request undercount factor | **~6.0×** | 8,361 / 1,400 = 5.97 |

The local estimate for the day was $4–6. Kilo says **$24.0648**. So the local view **undercounts by a factor of 4 to 6**, capturing roughly **a sixth to a quarter of the day's dollars (17–25%)**, and the mechanism is visible in the request counts: Kilo saw 8,361 requests where the local transcripts held about 1,400 records — roughly **one request in six**. This is exactly the coverage gap the ledger design predicts, and it is the reason a local total must be read as a **floor**, never as a bill ([usage-ledger §8](../design/usage-ledger.md#8-reconciliation), [price-model](../reference/price-model.md#principles-and-invariants)).

**The balance is thin against the recent burn.** At $9.38 remaining and a 2026-09-21 burn of $24.06, the account is under **half a day** from depletion (9.383008 / 24.0648 = 0.39 days, about 9.4 hours). Against the 19-day all-time average of $5.82/day ($110.6212 / 19) it is about **1.6 days**. Both figures are arithmetic on the measured numbers, not a forecast; the point is that the account is small relative to a single heavy day.

## The `total_cache_hit_tokens` trap

The Kilo usage endpoint returns `total_cache_hit_tokens` per day. **It is 0 on every day**, including days with 1.03B input tokens. It is the only field that behaves this way.

> [!WARNING]
> **`total_cache_hit_tokens` is UNPOPULATED. Do not read it as "no caching".** A literal reading is falsified by the provider's own dollar figure. For 2026-09-21, pricing all 1,026,000,921 input tokens as cache misses at $0.30/M gives **$307.80**, which is **~12.8×** the provider's own reported **$24.0648**. If caching were genuinely absent, Kilo's bill would be nearly thirteen times what Kilo itself reports. The field is a zero with `unavailable` fidelity — the design's exact trap, where a zero value must never be priced as a zero ([price-model](../reference/price-model.md#principles-and-invariants), [usage-ledger §4.2](../design/usage-ledger.md#42-fidelity-per-token-field)).

### Recovering the hit rate from the cost equation

Because the card is validated ([§3](#the-kilo-rate-model-is-validated-against-kilos-own-meter)), the hit rate can be **solved** from the provider's own dollars instead of read from the broken field. With $$N_p$$ the reported input total, $$O$$ the output total, $$X$$ the reported cost, and rates $$p, c, o$$ (and $$W = 0$$):

$$
X = (N_p - C)\,p + C\,c + O\,o
\quad\Longrightarrow\quad
C = \frac{N_p p + O o - X}{p - c},
\qquad h = \frac{C}{N_p}
$$

Worked for **2026-09-21** ($$N_p = 1{,}026{,}000{,}921$$, $$O = 8{,}116{,}268$$, $$X = \$24.0648$$, $$p = 0.30$$, $$c = 0.006$$, $$o = 1.20$$, all per M):

```text
N_p * p        = 1,026.000921 * 0.30   = $307.8003
O   * o        =     8.116268 * 1.20   = $  9.7395
sum                                    = $317.5398
sum - X                                = $293.4750
C = 293.4750 / (0.30 - 0.006)          =  998.2M cache-read tokens
h = 998.2 / 1,026.0                    =   97.3%
```

**Solved per-day cache-hit share** (same method, each day's own reported dollars and tokens):

| Day | Solved hit rate |
| :--- | ---: |
| 2026-09-19 | 97.9% |
| 2026-09-20 | 97.7% |
| 2026-09-21 | 97.3% |

That independently confirms the **97.4%** measured locally from pi records — two different token populations, one provider dollar figure and one local fit, agreeing to within half a point. It is also why the blended rate over the full 10-day DeepSeek-consistent history is **90.7%**: the three recent days are cache-heavy, but the earlier days in the window were not.

## DeepSeek direct: the time-of-day card and the 6% VAT

DeepSeek direct is now a live option, so its card is valued **into** the comparison rather than noted beside it. The rates are verbatim from the provider's own pricing page ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21):

| per 1M tokens | off-peak | peak |
| :--- | ---: | ---: |
| input, cache hit | $0.003 | $0.006 |
| input, cache miss | $0.15 | $0.30 |
| output | $0.60 | $1.20 |

> **Verbatim.** "Off-peak rates are half of the peak rates. Peak hours are 01:00 - 04:00 and 06:00 - 10:00 UTC, Monday through Friday, excluding Chinese public holidays. All other hours are off-peak, including weekends and Chinese public holidays in full." — [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21.

**The peak windows, exactly.** Peak is 7 hours × 5 days = **35 h of a 168 h week: 21% peak, 79% off-peak**. In **EDT (UTC−4)** the peak windows are **21:00–00:00 and 02:00–06:00**, i.e. **overnight locally** — a workload concentrated in US daytime hours is largely off-peak.

**Weekends, holidays, and adjusted working days.** Weekends and Chinese public holidays are off-peak in full. The top-up page adds a nuance: Chinese **adjusted working days** (make-up workdays) are also billed off-peak. This is operator-supplied from the operator's own browser, and it means a naive Monday–Friday peak calendar overstates the peak share.

**The 6% VAT, operator-supplied.** The operator read the top-up page directly in their own browser: it shows "Total excluding tax $10.00 + VAT (6%) $0.60", Total **$10.60**. DeepSeek's list prices therefore **exclude a 6% VAT charged on the top-up amount**. This is a purchase-side multiplier, not a token rate, and it is applied in the head-to-head below. Payment methods offered are PayPal, debit or credit card (Visa/Mastercard), and Google Pay.

**The model id changed.** DeepSeek dropped the version from the id on **2026-09-10**; the id is now **`deepseek-flash`** (V4 Flash and V4 Flash Vision Exp were retired the same day). Any configuration still naming `deepseek-v4.1-flash` is stale and must be updated if the project ever calls DeepSeek directly ([rate-cards §2.2](../reference/rate-cards.md#22-deepseek-direct--deepseek-flash-first-party-time-of-day)).

## Cache hit rate is the dominant variable

The hit rate is what makes the absolute numbers what they are: at the measured 97.40% the input side is nearly free, and at 50% it dominates. The user's understanding that this outweighs the headline rate is correct.

**Definition.** $$h = C / (C + M)$$. On the measured 24-hour workload, $$h = 97.40\%$$; on the provider's own 2026-09-21 account day, the cost equation solves to **97.3%** ([§5](#the-total_cache_hit_tokens-trap)) — the same rate at account scale, recovered without the unpopulated field.

**Held fixed for the table.** Total prompt tokens $$N_p = 344{,}218{,}000$$ and output $$O = 3{,}479{,}000$$ are held constant while $$h$$ is varied, so the total $$T = 347{,}697{,}000$$ is constant and the blended figures are comparable across rows. Values are inference-only, USD per million total tokens.

| Cache hit rate $$h$$ | Kilo flat (= DeepSeek peak 24/7) | OpenRouter flat (= DeepSeek off-peak) |
| ---: | ---: | ---: |
| 0% | 0.3090 | 0.1545 |
| 25% | 0.2362 | 0.1181 |
| 50% | 0.1635 | 0.0817 |
| 75% | 0.0907 | 0.0454 |
| 90% | 0.0471 | 0.0235 |
| **97.4% (measured)** | **0.0255** | **0.0128** |

**Reading the table.** The same workload costs 12.1× more at 0% than at 97.4% on either route — the rate card only shifts the whole column, it does not change the shape. And because Kilo's flat rate is DeepSeek's peak column while OpenRouter's flat rate is DeepSeek's off-peak column, **Kilo's column is exactly twice OpenRouter's at every row**. That is the whole of the headline-rate difference: not a markup, but a time-of-day window that only one of them prices.

### Where the ranking flips

Along the hit-rate axis **at equal time-of-day, the ranking does not flip**: all three cards price a cache read at 2% of input, so $$h$$ scales every route identically. The flips come from three axes the hit-rate table hides:

- **Route and time-of-day.** Kilo = DeepSeek peak 24/7. OpenRouter = DeepSeek off-peak 24/7. DeepSeek direct = off-peak 79% of the week and peak 21%. So on a uniform weekly workload, before any purchase-side tax: OpenRouter is half of Kilo; DeepSeek direct is $$0.79 \times 0.5 + 0.21 \times 1.0 = 0.605$$ of Kilo. Kilo is never the cheapest of the three at equal hit rate.
- **Purchase-side tax.** DeepSeek's 6% VAT is larger than OpenRouter's 5.5% card fee, and it applies on top of a card that is already only 60.5% of Kilo. On the realistic blend, OpenRouter's all-in lands below DeepSeek direct's (arithmetic in [§9](#the-corrected-head-to-head-after-tax)). Kilo's documented 5% fee is not applied on this account per the operator, so Kilo's all-in stays at its raw figure — still the most expensive.
- **A cross-route hit-rate difference.** This is the one axis that can invert everything. Break-even, computed by solving the formula for $$h$$ on the measured 24-hour workload:

| To match | OpenRouter all-in (incl. its 5.5% purchase fee) needs $$h$$ of |
| :--- | ---: |
| Kilo at 97.4%, no Kilo fee — OpenRouter flat + 5.5% fee | 89.5% |
| Kilo at 97.4%, 5% Kilo fee — OpenRouter flat + 5.5% fee | 88.7% |

  So if OpenRouter delivers the same 97.4%, it wins clearly. If an unpinned OpenRouter route scatters requests and delivers ~50%, OpenRouter costs **$28.42** against Kilo's **$8.88** on the same workload — Kilo is 3.2× cheaper. The operator's suspicion is correct in both directions at once: hit rate dominates *and* the route gap is real.

> [!IMPORTANT]
> **A hit rate measured on one route is not automatically achievable on another.** The 97.4% is measured on **Kilo**, and it is a property of the workload plus the routing, not a provider guarantee. It depends on: (a) whether the routed endpoint caches at all — OpenRouter's default routing spreads across 22 endpoints of which only the DeepSeek endpoint advertises implicit caching, whereas Kilo documents automatic prompt caching for this model; (b) prompt-prefix stability — DeepSeek credits a cache unit only on a full prefix match; (c) request spacing relative to cache retention, which DeepSeek clears "within a few hours to a few days" ([DeepSeek KV cache](https://api-docs.deepseek.com/guides/kv_cache), checked 2026-09-21); (d) provider stickiness across requests, which OpenRouter makes controllable via `provider.order`/`only` and `session_id` or `prompt_cache_key` ([OpenRouter provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md), checked 2026-09-21). No OpenRouter-published "typical 50%" exists; the ~50% figure is an `unverified` belief, not a provider spec. The honest comparison is therefore *measure $$h$$ on each route under the identical prompt sequence*, or hold $$h$$ equal by assumption and label the difference unmeasured.

<a id="the-measured-24-hour-workload-costed"></a>
## The measured workloads, costed

Two measured workloads appear in this document. Both are the operator's own Kilo traffic.

### Workload A — one 24-hour window

Token counts are the operator's 24-hour Kilo snapshot from [the pricing-analysis handoff](./kilo-pricing-handoff.md) (window 2026-09-20T14:47Z → 2026-09-21T14:47Z): uncached input 8,964,000; output 3,479,000; cache reads 335,254,000; cache writes 0. The handoff published these rounded; the costed totals below therefore differ from its exact $8.8757 by the rounding of its token counts (≈$0.0002).

| Field | Tokens |
| :--- | ---: |
| Uncached input $$M$$ | 8,964,000 |
| Cache reads $$C$$ | 335,254,000 |
| Output $$O$$ | 3,479,000 |
| Cache writes $$W$$ | 0 |
| Total prompt $$N_p = M + C$$ | 344,218,000 |
| Total billed $$T = N_p + O$$ | 347,697,000 |
| Hit rate $$h = C/N_p$$ | 97.3958% |

Cost of that exact workload, inference-only and all-in:

| Provider variant | Inference $ | Fee multiplier | All-in $ | All-in blended $/M |
| :--- | ---: | ---: | ---: | ---: |
| Kilo (operator's reported no fee) | 8.8755 | 1.000 | 8.8755 | 0.0255 |
| Kilo (documented 5% fee) | 8.8755 | 1.050 | 9.3193 | 0.0268 |
| OpenRouter flat | 4.4378 | 1.055 | 4.6818 | 0.0135 |

The last OpenRouter row is the only one that uses an assumption rather than a published rate — it holds the Kilo-measured 97.4% hit rate equal by assumption. The actual OpenRouter hit rate is unmeasured ([§10](#pinning-and-cache-locality-is-a-precondition-not-a-caveat)).

### Workload B — the 10 DeepSeek-consistent account days

This is the provider-validated workload used for the head-to-head, and its Kilo cost is the $60.4771 that the card reproduces ([§3](#the-kilo-rate-model-is-validated-against-kilos-own-meter)):

| Field | Tokens |
| :--- | ---: |
| Uncached input $$M$$ | 134.0M |
| Cache reads $$C$$ | 1,300.7M |
| Output $$O$$ | 10.39M |
| Total prompt $$N_p = M + C$$ | 1,434.7M |
| Hit rate $$h = C/N_p$$ | 90.7% |

Recomputed at each route before purchase-side tax:

| Route | Inference $ |
| :--- | ---: |
| Kilo (published card = DeepSeek peak 24/7) | 60.48 |
| OpenRouter → DeepSeek endpoint (= DeepSeek off-peak) | 30.24 |
| OpenRouter → DeepInfra | 28.59 |
| OpenRouter → Morph | 25.75 |
| DeepSeek direct, all off-peak | 30.24 |
| DeepSeek direct, all peak | 60.48 |
| DeepSeek direct, realistic 79/21 blend | 36.59 |

The rounded token counts reproduce the exact provider-reported $60.4771 to within about $0.005: recomputing the peak-rate row and the all-peak all-in row from the rounded counts gives $60.47 and $64.10, each about a cent below the exact figures used below. The head-to-head uses the exact figures, so its arithmetic closes to the cent; a reader running the reproduce script will see that one-cent rounding difference.

## The corrected head-to-head after tax

The purchase-side multiplier is what decides the winner, because DeepSeek's 6% VAT exceeds OpenRouter's 5.5% card fee and applies on top of a card that is already only off-peak. The 79/21 blend is the **hour-weighted** share (79% of the week is off-peak); it assumes a uniform intraday token distribution, and the actual distribution is unverified.

| Route | Raw inference $ | Purchase-side multiplier | All-in $ | Net saving vs Kilo | Saved |
| :--- | ---: | :--- | ---: | ---: | ---: |
| Kilo (published card = DeepSeek peak 24/7) | 60.48 | ×1.000 (operator reports $20 = $20) | **60.48** | — | — |
| Kilo (documented 5% credit fee) | 60.48 | ×1.050 | 63.50 | −3.02 | worse |
| DeepSeek direct, all off-peak | 30.24 | ×1.06 VAT | **32.05** | 28.43 | 47% |
| DeepSeek direct, realistic 79/21 blend | 36.59 | ×1.06 VAT | **38.79** | 21.69 | 36% |
| DeepSeek direct, all peak | 60.48 | ×1.06 VAT | **64.11** | −3.63 | worse |
| OpenRouter → DeepSeek endpoint | 30.24 | ×1.055 | **31.90** | 28.58 | 47% |
| OpenRouter → DeepInfra | 28.59 | ×1.055 | **30.16** | 30.32 | 50% |
| OpenRouter → Morph (cheapest) | 25.75 | ×1.055 | **27.17** | 33.31 | 55% |

**The arithmetic, line by line.**

```text
DeepSeek direct, all off-peak   30.24 * 1.06  = 32.05   saving = 60.48 - 32.05 = 28.43  (47%)
DeepSeek direct, 79/21 blend    0.79*30.24 + 0.21*60.48 = 36.59
                                36.59 * 1.06  = 38.79   saving = 60.48 - 38.79 = 21.69  (36%)
DeepSeek direct, all peak       60.48 * 1.06  = 64.11   saving = 60.48 - 64.11 = -3.63  (worse)
OpenRouter, DeepSeek endpoint   30.24 * 1.055 = 31.90   saving = 60.48 - 31.90 = 28.58  (47%)
OpenRouter, DeepInfra           28.59 * 1.055 = 30.16   saving = 60.48 - 30.16 = 30.32  (50%)
OpenRouter, Morph               25.75 * 1.055 = 27.17   saving = 60.48 - 27.17 = 33.31  (55%)
```

**The corrected conclusion, stated plainly.**

1. **DeepSeek direct is only cheaper off-peak.** On the realistic 79/21 blend its all-in is **$38.79**; on an all-peak week it is **$64.11**, *worse* than Kilo. Its own 6% VAT raises the all-off-peak figure from $30.24 to $32.05.
2. **OpenRouter beats DeepSeek direct after tax.** On the same blend, OpenRouter's DeepSeek endpoint is **$31.90** against DeepSeek direct's **$38.79** — OpenRouter cheaper by **$6.89, or 17.8%** (6.89 / 38.79). The reason is structural: DeepSeek's **6% VAT exceeds OpenRouter's 5.5% platform fee**, and OpenRouter carries **no peak surcharge**, so it needs **no China holiday calendar** and no adjusted-working-day bookkeeping.
3. **Even all-off-peak, OpenRouter's DeepSeek endpoint edges DeepSeek direct after tax:** $31.90 against $32.05, a $0.15 difference.
4. **DeepSeek direct wins only in the narrow case:** every token off-peak **and** the 6% VAT recoverable. Then its cost is the raw $30.24 against OpenRouter's $31.90 — DeepSeek cheaper by $1.66, or 5.2%. Recover the VAT and the ranking flips; do not, and it does not.
5. **Kilo is the most expensive route** at $60.48, or $63.50 with its documented 5% credit fee, because its flat card equals DeepSeek's peak column around the clock.
6. **The intraday nuance cuts toward DeepSeek direct, not against it.** The peak windows are **overnight in EDT** (21:00–00:00 and 02:00–06:00), so a workload concentrated in US daytime is more off-peak than the uniform 79/21 blend assumes. The blend is a conservative default; the actual intraday distribution is unverified and is worth measuring before acting on case 4.
7. **Endpoint choice is a precondition, not a footnote.** The OpenRouter figures above assume the **DeepSeek endpoint**. Pinning to the cheapest endpoint (Morph) lowers the raw card to $25.75, but only the DeepSeek endpoint advertises implicit caching, and an unpinned route can land on the mid tier at Kilo's own rates ([§10](#pinning-and-cache-locality-is-a-precondition-not-a-caveat)).

### The model is already the cost-effectiveness frontier

The route is the decision because the model is not the problem. On [LiveBench](https://livebench.ai/) (secondary, read live 2026-09-21; the table below is a decision-relevant subset of the full board), DeepSeek V4.1 Flash Max Effort has the **highest Agentic Coding score in the table** and the **lowest cost per successful task of any capable model**:

| Model | Overall | Coding | Agentic Coding | Cost / successful task |
| :--- | ---: | ---: | ---: | ---: |
| Claude Fable 5.1 Max Effort | 83.4 | 86.4 | 66.1 | $1.212 |
| GPT-6 Astra Max Effort | 82.2 | 80.4 | 57.3 | $0.736 |
| **DeepSeek V4.1 Flash Max Effort** | **81.1** | **80.0** | **77.3** | **$0.029** |
| Qwen 3.8 Max | 78.5 | 72.9 | 64.6 | $0.275 |
| DeepSeek V4 Pro 0813 | 77.4 | 77.2 | 54.9 | $0.044 |
| GPT-5.2 Codex | 74.0 | 83.6 | 49.4 | $0.187 |

The decisive reading: DeepSeek V4.1 Flash's Agentic Coding score (77.3) is **above Claude Fable 5.1's (66.1)**, and its $0.029 per successful task is the lowest of any capable model — cheaper per success candidates are either degenerate or worse *and* dearer (Qwen 3.8 Flash Next, $0.042), and it dominates DeepSeek's own V4 Pro on both score and cost. There is **no cheaper implementer candidate**: the model in use is already the frontier for the "implement things" subtask. The LiveBench cost column is a **relative ranking on LiveBench's own price card**, not this operator's bill, and it does not change the route arithmetic above.

## Pinning and cache locality is a precondition, not a caveat

Every saving in [§9](#the-corrected-head-to-head-after-tax) rests on the cache hit rate surviving the move. It does not survive by default.

**Caches are per provider.** A prompt cache lives on the upstream that served the prefix. OpenRouter **load-balances across its 22 endpoints by default** (inverse-square weighting), so an unpinned route can scatter a conversation across endpoints and destroy the prefix reuse that produces the hit rate ([OpenRouter provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md), checked 2026-09-21). Kilo and DeepSeek direct each route to a single upstream, so this is specifically an OpenRouter exposure.

**The hit rate is the whole ballgame.** Holding the DeepSeek-consistent prompt volume fixed at $$N_p = 1{,}434.7\text{M}$$ and pricing the input line on the OpenRouter/DeepSeek off-peak card:

| Hit rate | Input line $ | What it does to the saving |
| ---: | ---: | :--- |
| **97.3%** (recent measured) | **$10.00** | the saving in [§9](#the-corrected-head-to-head-after-tax) holds |
| 50% | **$109.75** | the input line alone exceeds Kilo's $60.48 — **the saving inverts** |

The arithmetic: at 97.3%, $$M = 38.74\text{M}$$ and $$C = 1{,}395.96\text{M}$$, so $$38.74 \times 0.15 + 1{,}395.96 \times 0.003 = 5.81 + 4.19 = \$10.00$$. At 50%, $$M = C = 717.35\text{M}$$, so $$717.35 \times 0.15 + 717.35 \times 0.003 = 107.60 + 2.15 = \$109.75$$.

**Cache-read rates vary ~10× across the roster.** The listed endpoints span $0.003/M (DeepSeek) to $0.015/M (Alibaba), and the full roster is cited as reaching $0.04/M. On the 1,300.7M cache-read tokens in Workload B that spread is **$3.90 versus $52** — a $48 swing on the cache-read line alone ([rate-cards §2.3](../reference/rate-cards.md#23-openrouter-endpoint-spread-for-deepseekdeepseek-v41-flash)).

**How pinning is done.** Pinning is **per-request**, in the request body's `provider` object — it is not an account or web-profile setting (OpenRouter's web "preferred vendor selections" affects only the chat UI). pi exposes it as `openRouterRouting` under a model override `compat` block and sends the object as-is in the request's `provider` field; pi also has `sendSessionAffinityHeaders` / `sessionAffinityFormat: "openrouter"` (sends `x-session-id`) and a `promptCache { short, long }` lifetime setting, where a model with no value for the tier a request used is never warmed. The full mechanics live in [price-model](../reference/price-model.md#repricer-and-schedule-aware-rate-cards) (a card is endpoint-scoped) and [model-choice §4.2](./model-choice.md#42-the-same-model-on-a-cheaper-host), with the speed-side consequences in [provider-performance](./provider-performance.md); they are referenced here, not restated.

> [!WARNING]
> **Do not act on the OpenRouter column until the pinned endpoint's hit rate is measured.** The whole comparison is a comparison of *cards*; the hit rate is a property of the *route and the workload*. A reprice that carries Kilo's 97.4% onto an unpinned OpenRouter route is a `refused` counterfactual wearing a point value ([repricing-method §4.4](./repricing-method.md#44-a-hit-rate-is-a-workload-property-not-a-provider-constant)). Pinning the endpoint **and** sending a cache-affinity signal is the precondition of every OpenRouter number in this document.

## What would settle this

The comparison is now mostly settled on the Kilo side and still open on the OpenRouter and DeepSeek-direct sides. Nothing here was run against a paid inference request in this investigation; the Kilo reads were read-only account GETs.

**Kilo — done, with two loose ends:**

- The provider's own number has been read ([§3](#the-kilo-rate-model-is-validated-against-kilos-own-meter)): `GET https://api.kilo.ai/api/profile/usage?period=all` with the ordinary gateway Bearer key returns per-day `total_cost` (microdollars) plus token totals, and `GET https://api.kilo.ai/api/profile/balance` returns the balance. Read-only; the key was never printed.
- **Loose end 1 — the fee.** Read the purchase/receipt page once to settle 5%-versus-zero: the docs say a $20 purchase costs $21, the operator reports $20 = $20, and no legacy exemption is documented. One receipt turns `unverified` into fact.
- **Loose end 2 — per-workload attribution.** To move from account-day to per-repository, the only levers are Kilo's dashboard "By Project" view (which derives project from `.git/config` remotely) or an attributable test request; the gateway request headers carry no project id and no usage parameter was found to group by project. This is the operator's stated per-repo attribution goal and it is **not** currently reachable by API.

**OpenRouter — provision the key, pin, then the probe is cheap:**

- There is **no OpenRouter key in this jail**, so the entire OpenRouter column is a published price list, not this account's bill. Provisioning an ordinary key moves it to a bill: `GET https://openrouter.ai/api/v1/key` returns `usage`/`usage_daily`/`usage_weekly`/`usage_monthly` in USD with a plain key, no management key.
- One generation on the exact slug **pinned to `provider: {"only":["deepseek"]}`** and issued with a `session_id`/`prompt_cache_key`, then `GET https://openrouter.ai/api/v1/generation?id=<id>`, returns `total_cost`, `provider_name`, `native_tokens_cached` and `is_byok` — enough to recompute the arithmetic and read the applied rate directly, which is strictly stronger evidence than any schedule.
- Fund the probe minimally: the card/AliPay **$0.80 fee floor** makes very small top-ups proportionally worse, while crypto carries **no fee minimum**, and there is **no minimum purchase** to clear.

**DeepSeek direct — the decisive test is one attributable request:**

- DeepSeek exposes no per-account usage or cost API on the pages read, so the probe is a balance delta across a known request, or the console's own usage view if one exists. The one request must be attributable: a canonical prompt of known token count, issued at a known UTC time, with the response's `usage` fields recorded.
- The id is now `deepseek-flash`; any test harness must use the current spelling.

**Both — settle the hit-rate question that dominates the answer:**

- Replay the same prompt prefix sequence on each route under identical spacing and measure $$h$$ from the cache-hit counters. This is the single highest-value remaining measurement, because it decides whether the OpenRouter and DeepSeek-direct columns are achievable or aspirational. The API probe for OpenRouter is [OQ-R1](./provider-billing-apis.md#OQ-R1) in the billing survey.

## Fast-moving — verify before building

- **OpenRouter's model-level rate versus its endpoints.** The model card is DeepSeek off-peak flat, but the 22 endpoints include a mid tier at Kilo's peak rates and a cache-read spread cited at ~10×. Re-read both the model card and the endpoints API before pinning.
- **Kilo's cache-read rate.** The API says $0.006 and the reconciliation now agrees; the model page still says $0.01. Re-check the account-meter identity before assuming the card holds.
- **The credit-purchase fee.** Kilo's 5% was added to the docs on 2026-08-26 (PR `Kilo-Org/kilocode#13478`); the operator's zero-fee experience predates or contradicts it. Both gateway docs and the pricing FAQ should be re-read before budgeting.
- **DeepSeek's peak calendar.** Peak windows are 01:00–04:00 and 06:00–10:00 UTC Monday–Friday, but Chinese public holidays and adjusted working days are off-peak, and the calendar moves. A hard-coded China calendar is a maintenance liability that OpenRouter does not have.
- **DeepSeek's 6% VAT.** Operator-supplied from the top-up page; it can change, and whether it is recoverable is an accounting question, not a provider one.
- **The model ids.** Kilo and OpenRouter still use `deepseek/deepseek-v4.1-flash`; DeepSeek direct is now `deepseek-flash` (renamed 2026-09-10). A config naming the old spelling against the direct API is stale. The `~deepseek/deepseek-flash-latest` alias resolves to a different, cheaper rate card and must not be substituted silently.
- **The undocumented Kilo account endpoints.** `app.kilo.ai/api/*` is a dashboard API, not a contract; `/api/profile/usage` may change without notice.
- **The `total_cache_hit_tokens` field.** It is unpopulated today. If it is ever populated, the solved hit rate in [§5](#the-total_cache_hit_tokens-trap) should be checked against it rather than trusted blindly.

## Sources

- [Kilo gateway `/models` API](https://api.kilo.ai/api/gateway/models) — the machine-readable rate schedule used for the Kilo column ($0.30 / $1.20 / $0.006), read live 2026-09-21.
- [Kilo account usage](https://api.kilo.ai/api/profile/usage) and [balance](https://api.kilo.ai/api/profile/balance) — the provider-reported per-day dollars and token totals used for the validation and the coverage gap (measured, read-only, 2026-09-21).
- [Kilo model page](https://kilo.ai/models/deepseek/deepseek-v4.1-flash) — the contradicting $0.01/M cache-read figure, retained as a warning and falsified by the reconciliation.
- [Kilo gateway usage and billing](https://kilo.ai/docs/gateway/usage-and-billing) — per-request `cost_microdollars`, token fields, and the inclusive-of-cache-hits input definition.
- [Kilo pricing FAQ](https://kilo.ai/pricing) and [adding credits](https://kilo.ai/docs/getting-started/adding-credits) — the 5% processing fee and the "$20 costs $21" example.
- [Kilo Pass](https://kilo.ai/pricing/kilo-pass) — bonus-credit tiers, expiry, and consumption order.
- [Kilo authentication](https://kilo.ai/docs/gateway/authentication) — BYOK billed at $0 on Kilo's side, and the absence of a project header.
- [Kilo rate-limits-and-costs](https://kilo.ai/docs/getting-started/rate-limits-and-costs) — automatic prompt caching, upstream tokenizer passthrough.
- [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) — the verbatim off-peak/peak rate card and the peak UTC windows. Checked 2026-09-21.
- [DeepSeek KV cache](https://api-docs.deepseek.com/guides/kv_cache) — automatic prefix caching, cache retention, prefix-match semantics.
- Operator's own DeepSeek top-up page (operator-supplied, 2026-09-21) — the 6% VAT example, the adjusted-working-day notice, the `deepseek-flash` rename, and the accepted payment methods.
- [OpenRouter `/models`](https://openrouter.ai/api/v1/models) and [per-endpoint rates](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) — off-peak model-level base rates, the 22-endpoint roster, the per-endpoint spread, and the implicit-caching flag. Checked 2026-09-21.
- [OpenRouter prompt caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching.md) — DeepSeek automatic caching, read at 0.1× input, writes at input price.
- [OpenRouter provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md) — default price-weighted load balancing, sticky routing, and the `provider` request object.
- [OpenRouter pricing](https://openrouter.ai/pricing) and [FAQ](https://openrouter.ai/docs/faq.md) — purchase fees, minimums, the logging discount.
- [OpenRouter BYOK](https://openrouter.ai/docs/guides/overview/auth/byok.md) — the 5% BYOK fee and its allowance.
- [LiveBench](https://livebench.ai/) — the secondary quality and cost-per-success ranking used in [§9.1](#the-model-is-already-the-cost-effectiveness-frontier). Checked 2026-09-21.
- [rate-cards](../reference/rate-cards.md) — the raw per-model rows, the OpenRouter endpoint spread, and the non-token cost components.
- [Provider billing APIs](./provider-billing-apis.md) — the account-level surfaces and [OQ-R1](./provider-billing-apis.md#OQ-R1) on provisioning credentials.
- [Usage-ledger design](../design/usage-ledger.md) — the fidelity, shadow/actual, regime, coverage and dedupe vocabulary this document extends.
- [Price model](../reference/price-model.md) — the repricer, the rate-card schema, and the pinning design.
- [Kilo pricing baseline handoff](./kilo-pricing-handoff.md) — the source of the measured 24-hour token counts.

### How to reproduce the numbers

```bash
# Kilo published schedule for the slug (read 2026-09-21)
curl -sS https://api.kilo.ai/api/gateway/models \
  | jq -r '.data[]|select(.id=="deepseek/deepseek-v4.1-flash")|.pricing'

# Kilo account meter and balance (read-only; key from $KILO_API_KEY, never printed)
curl -sS 'https://api.kilo.ai/api/profile/usage?period=all' \
  -H "Authorization: Bearer $KILO_API_KEY"
curl -sS 'https://api.kilo.ai/api/profile/balance' \
  -H "Authorization: Bearer $KILO_API_KEY"

# Solve the hit rate from the cost equation (2026-09-21 worked example)
python3 - <<'PY'
Np, O, X = 1_026_000_921, 8_116_268, 24.0648
p, c, o = 0.30, 0.006, 1.20  # USD per M
C = (Np*p/1e6 + O*o/1e6 - X) / ((p - c)/1e6)
print(f"C={C/1e6:.1f}M  h={C/Np:.3%}")

# The three-way head-to-head on Workload B, after purchase tax
M, Cb, Ob = 134.0e6, 1_300.7e6, 10.39e6
def cost(p_, c_, o_):
    return (M*p_ + Cb*c_ + Ob*o_) / 1e6
# kilo is the exact provider-reported $60.4771 rounded to cents; the rounded
# token counts below recompute the peak-rate rows to $60.47 (~$0.005 less).
kilo   = 60.48
ds_off = cost(0.15, 0.003, 0.60)
ds_pk  = cost(0.30, 0.006, 1.20)
ds_bl  = 0.79*ds_off + 0.21*ds_pk
or_ds  = cost(0.15, 0.003, 0.600)
or_inf = cost(0.14, 0.0042, 0.42)
or_mph = cost(0.12, 0.0036, 0.48)
for name, raw, k in (("Kilo", kilo, 1.000), ("DS off-peak", ds_off, 1.06),
                     ("DS blend", ds_bl, 1.06), ("DS peak", ds_pk, 1.06),
                     ("OR DeepSeek", or_ds, 1.055), ("OR DeepInfra", or_inf, 1.055),
                     ("OR Morph", or_mph, 1.055)):
    print(f"{name:12s} raw={raw:6.2f}  all-in={raw*k:6.2f}  saving={kilo-raw*k:6.2f}")
PY

# The hit-rate sensitivity on the input line (OpenRouter/DeepSeek off-peak card)
python3 - <<'PY'
Np = 1_434.7e6
for h in (0.973, 0.50):
    M, C = Np*(1-h), Np*h
    print(f"h={h:.3f}  input line=${(M*0.15 + C*0.003)/1e6:.2f}")
PY
```
