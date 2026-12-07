---
title: "Rate cards — the price data the repricer consumes"
author: "tokenbadger workflow"
date: 2026-09-21
status: accepted
tags: [reference, rates, pricing, repricer, provenance, cost]
summary: "Per-model token rates, non-token cost components, the row schema the repricer consumes, provenance for every rate, and how to re-verify each row. Data, not argument."
vantage:
  status-chip: true
---

# Rate cards — the price data the repricer consumes

**Status:** CURRENT — every rate in this document was read from the cited source on the date shown in its row, and the whole document was re-verified on 2026-09-21. This is a **reference**: it records prices and their provenance. It does not recommend a provider, rank routes, or argue for a switch. A price claim here is traceable to a URL and a date, or it is marked `unverified`.

This is the data half of the ledger's price table. The usage-ledger reference ([usage-ledger.md](./usage-ledger.md#pricing-shadow-cost-and-derived-price-history)) defines the *shape* of a price row and how shadow cost is derived; this file supplies the *rows* and the provenance behind each one. The vocabulary is the design's: a rate has a **provenance** (where the number came from), a **billing regime** (`metered`, `subscription`, or `marketplace`), and — for rows read from an agent's own local price file — the label **harness price table**, which means the number came from that file; where the file has no published counterpart it is an estimate, not a published price.

> [!IMPORTANT]
> **The rates currently consumed for the Kilo-routed DeepSeek path come from the harness price table, and that table is now validated against Kilo's own published card and meter.** The repricer reads pi's local `~/.pi/agent/models.json` (the same file recorded in [local-sources.md](./local-sources.md#blind-spot-2--pis-tokens-are-complete-but-its-price-lookup-misses)); its `deepseek/deepseek-v4.1-flash` row is byte-identical to the rates Kilo publishes on its [`/models` API](https://api.kilo.ai/api/gateway/models) and, recomputed against Kilo's own per-day token totals, reproduces Kilo's reported `total_cost` to four decimal places on every sampled day ([provider-cost-comparison.md](../research/provider-cost-comparison.md#the-kilo-rate-model-is-validated-against-kilos-own-meter)). The `HT = MP` label marks that the repricer reads the harness file while its value equals Kilo's published marketplace card; it is a validated published rate, not an unverified estimate.

## 1. How to read the tables

Rates are **USD per 1,000,000 tokens** unless the unit column says otherwise. One row is one model on one route; the same model id can appear more than once because the route changes the price. The columns are:

| Column | Meaning |
| :--- | :--- |
| Model id | The string as reported by a local agent, or the catalog id where the model is not yet in the corpus. |
| Provider / route | Who serves it. "First-party" is the model owner's own API; "Kilo" and "OpenRouter" are marketplaces. |
| Input | Uncached (cache-miss) input rate. |
| Output | Output rate. |
| Cache read | Rate for a cache hit. `—` means the provider publishes no separate field. |
| Cache write | Rate for a cache write. `—` means not separately priced. |
| Unit | The unit the four rates are expressed in. |
| Regime | The billing regime the design assigns the route: `metered`, `subscription`, `marketplace`, or `local`. |
| Provenance | One of the five codes in [§4](#4-provenance): `PP` provider pricing page, `PA` provider API, `MP` marketplace listing, `HT` harness price table, `OP` operator-observed. |
| Source (checked) | A link to the URL and the date it was read. |

The design's fidelity rule applies here: a `subscription` route produces **no marginal dollar cost** (the design's `cost_actual = null`, `cost_actual_state = none_by_regime`), so its list rates are **comparators**, not bills. They are on the table because a token-mix comparison needs a list price even when the route itself is flat-fee.

## 2. Per-model rates

### 2.0 Pinned cards — the versions the R0 repricer resolves

`internal/pricing` pins a small set of **metered** cards in Go
(`internal/pricing/card.go`), each with a version string of the form
`<route>@<date>`. A response echoes `rate_card_version`, so every metered
dollar is traceable to the card that produced it, and a deep link can pin one
with `card_version=`. An unknown version is an error, never a silent default.
These cards price metered usage only; a subscription row prices to shadow
(`fee ÷ capacity`), never to a card.

| Card version | Route | Input | Output | Cache read | Unit | Regime |
| :--- | :--- | ---: | ---: | ---: | :--- | :--- |
| `streamlake-floor@2026-10-21` (default) | StreamLake floor | 0.150 | 0.600 | 0.003 | USD/Mtok | marketplace |
| `kilo@2026-10-21` | Kilo gateway | 0.300 | 1.200 | 0.006 | USD/Mtok | marketplace |

The two rows are the marketplace/floor equivalents of the Kilo and DeepSeek
off-peak rows below; the dated rows in [§2.1](#21-kilo-routed-deepseek--the-current-metered-path)
remain the provenance for the underlying list prices.

### 2.1 Kilo-routed DeepSeek — the current metered path

`deepseek/deepseek-v4.1-flash` is the only model on the metered path that carries current volume (pi's `provider: kilo`). Kilo bills a single flat rate that equals DeepSeek's **peak** column around the clock; DeepSeek's own first-party list is time-of-day.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `deepseek/deepseek-v4.1-flash` | Kilo gateway | 0.300 | 1.200 | 0.006 | 0 (not billed) | USD/Mtok | marketplace | `HT` = `MP` | [Kilo catalog](https://api.kilo.ai/api/gateway/models) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash[1m]` | Kilo via Claude Code wire-bridge | 0.300 | 1.200 | 0.006 | 0 (not billed) | USD/Mtok | marketplace | `HT` | [local-sources.md](./local-sources.md#blind-spot-2--pis-tokens-are-complete-but-its-price-lookup-misses) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | DeepSeek first-party — peak | 0.300 | 1.200 | 0.006 | miss = write | USD/Mtok | metered | `PP` | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | DeepSeek first-party — off-peak | 0.150 | 0.600 | 0.003 | miss = write | USD/Mtok | metered | `PP` | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |
| `deepseek/deepseek-v4-pro-0813` | DeepSeek first-party — peak | 1.320 | 3.960 | 0.044 | miss = write | USD/Mtok | metered | `PP` | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |
| `deepseek/deepseek-v4-pro-0813` | DeepSeek first-party — off-peak | 0.660 | 1.980 | 0.022 | miss = write | USD/Mtok | metered | `PP` | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |

> [!NOTE]
> **DeepSeek's cache-write cell is a category note, not a rate.** DeepSeek uses implicit prefix caching: a cache miss *is* the write, so a miss is billed at the input rate and no separate write price exists. Peak windows are 01:00–04:00 and 06:00–10:00 UTC Monday–Friday, excluding Chinese public holidays ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21).
>
> **The `[1m]` suffix is a context-window variant of the same slug**, not a different model. The ledger strips it during normalization ([usage-ledger.md](./usage-ledger.md#pricing-shadow-cost-and-derived-price-history)). Claude Code's own `cost-state` prices this slug at an implied $25.00/Mtok and flags `hasUnknownModelCost: true` — that figure is **not** used here; it is the design's worked example of an unsourceable price.

### 2.2 DeepSeek direct — `deepseek-flash` (first-party, time-of-day)

The model id on DeepSeek's own API is **`deepseek-flash`**. It was renamed on **2026-09-10**, when DeepSeek dropped the version from the id; `deepseek-v4.1-flash` is the *old* spelling and any configuration still naming it is stale (the V4 Flash and V4 Flash Vision Exp variants were retired the same day). The rename is **operator-observed** on the operator's own DeepSeek top-up page, checked 2026-09-21. The first-party rows in [§2.1](#21-kilo-routed-deepseek--the-current-metered-path) carry the pre-rename id; the rows below are the same model under the current id.

DeepSeek's first-party list is **time-of-day**, so it is two rows, never one blended rate:

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `deepseek-flash` | DeepSeek direct — off-peak | 0.150 | 0.600 | 0.003 | miss = write | USD/Mtok | metered | `PP` | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |
| `deepseek-flash` | DeepSeek direct — peak | 0.300 | 1.200 | 0.006 | miss = write | USD/Mtok | metered | `PP` | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |

**Peak-window definition** ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21). Off-peak is exactly half the peak rate:

| Period | Definition (UTC) | Local (EDT, UTC−4) | Share of week |
| :--- | :--- | :--- | ---: |
| Peak | 01:00–04:00 and 06:00–10:00, Monday–Friday, excluding Chinese public holidays | 21:00–00:00 and 02:00–06:00 | 35 h / 168 h = 21% |
| Off-peak | all other hours, including weekends and Chinese public holidays in full | all other hours | 133 h / 168 h = 79% |

> [!NOTE]
> **Two operator-observed facts from DeepSeek's own top-up page (checked 2026-09-21).** (1) **A 6% VAT is added at top-up**, shown as "Total excluding tax $10.00 + VAT (6%) $0.60, Total $10.60". It is a **non-token component** — it taxes the purchase, not the tokens — so it is recorded in [§7](#7-non-token-cost-components) and must **not** be folded into the per-token rates above. (2) The page warns that **Chinese make-up working days are billed at off-peak**, alongside public holidays and weekends, so a naive Monday–Friday peak calendar will overstate the peak share. Payment methods offered are PayPal, debit or credit card (Visa/Mastercard), and Google Pay.
>
> **Cache write is `miss = write`:** DeepSeek's implicit prefix caching means a cache miss is billed at the input rate and no separate write price exists, exactly as in [§2.1](#21-kilo-routed-deepseek--the-current-metered-path).

### 2.3 OpenRouter endpoint spread for `deepseek/deepseek-v4.1-flash`

The identical model is served by **22 endpoints** on OpenRouter, and OpenRouter's model-level card is DeepSeek's **off-peak** price flat (`$0.15 / $0.60 / $0.003`) with no peak surcharge and no China calendar. Per-endpoint rates are read live from the endpoints API and vary widely; the rows below are the decision-relevant ones. OpenRouter still uses the **versioned slug** (`deepseek/deepseek-v4.1-flash`) even though DeepSeek's direct id is now `deepseek-flash`.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → Morph | 0.120 | 0.480 | 0.0036 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → DeepInfra | 0.140 | 0.420 | 0.0042 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → Relace | 0.130 | 0.520 | 0.010 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → DeepSeek | 0.150 | 0.600 | 0.003 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → mid tier (Together, AtlasCloud, Makora, DigitalOcean, SiliconFlow, Modal, Parasail, BaseTen) | 0.300 | 1.200 | 0.006 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → Alibaba | unverified | unverified | 0.015 | miss = write | USD/Mtok | marketplace | `MP` (cache read) | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → Venice | 0.375 | 1.500 | 0.0075 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |

> [!WARNING]
> **Endpoint choice moves the cache-read price by about 10×, and at this workload's ~97% hit rate that is the whole bill.** The full endpoint list spans roughly `$0.003` to `$0.04`/Mtok on cache read; among the rows above Alibaba's `$0.015` is five times DeepSeek's own `$0.003`, and the mid tier sits at `$0.006`. On the measured DeepSeek-consistent cache-read volume (1,300.7M tokens), that spread is the difference between roughly `$3.90` and `$52` on the cache-read line alone. The mid tier's `$0.30 / $1.20 / $0.006` is byte-identical to **Kilo's published card**, so an unpinned OpenRouter request can land on a route that is no cheaper than Kilo. OpenRouter **load-balances across endpoints by default** (inverse-square weighting), and prompt caches live **per provider**, so an unpinned route can scatter a conversation across endpoints and destroy the prefix reuse that produces the hit rate. **Pinning the endpoint is a precondition of the saving, not an optimisation.** (Operationalized on 2026-10-07 via `:floor` and provider priorities, locking traffic 100% to StreamLake at $0.150 / $0.003 / $0.600 flat 24/7; see [provider-routing-eras.md](./provider-routing-eras.md)). Alibaba's input and output rates were not captured in the read; they are marked `unverified` rather than filled.


### 2.4 pi openai-codex and Codex CLI — GPT models (subscription)

These are the models seen in pi workflow records and Codex rollouts. The route is a ChatGPT subscription (`plan_type` `prolite`/`plus`), so actual cost is null; the rates below are OpenAI's published **standard** list comparators.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `gpt-5.6-terra` | openai-codex subscription | 2.00 | 12.00 | 0.20 | 2.50 | USD/Mtok | subscription | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `gpt-5.6-sol` | openai-codex subscription | 4.00 | 20.00 | 0.40 | 5.00 | USD/Mtok | subscription | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `gpt-5.6-luna` | openai-codex subscription | 0.20 | 1.20 | 0.02 | 0.25 | USD/Mtok | subscription | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `gpt-5.3-codex` | Codex CLI (subscription) | 1.75 | 14.00 | 0.175 | — | USD/Mtok | subscription | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `gpt-5-codex` | Codex CLI (subscription) | unverified | unverified | unverified | unverified | USD/Mtok | subscription | — | not on the pages read 2026-09-21 |
| `gpt-6-astra` | Codex CLI (subscription) | unverified | unverified | unverified | unverified | USD/Mtok | subscription | — | not on the pages read 2026-09-21 |
| `gpt-5.3-codex-spark` | openai-codex (Codex CLI pool) | unverified | unverified | unverified | unverified | USD/Mtok | subscription | — | not on the pages read 2026-09-21 |

> [!NOTE]
> OpenAI prices some GPT-5.6 models with a **billed cache write** (`$0.25/Mtok` on luna, `$2.50` on terra, `$5.00` on sol) — a line the current Kilo route does not charge for DeepSeek. Standard short-context rates are shown; Batch and Flex are 50% of Standard and Fast mode is 2x ([OpenAI pricing](https://platform.openai.com/docs/pricing.md), checked 2026-09-21). The subscription route's actual cost is null regardless of these list rates.

### 2.5 Claude families (subscription — the historical volume)

The corpus is overwhelmingly Claude subscription traffic. The route produces no marginal dollars; these are Anthropic's published list comparators. The locally observed model ids are listed individually because that is what the corpus reports.

| Model id | Provider / route | Input | Output | Cache read | Cache write (5m / 1h) | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `claude-opus-5` | Anthropic subscription | 5.00 | 25.00 | 0.50 | 6.25 / 10.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-opus-4-8` | Anthropic subscription | 5.00 | 25.00 | 0.50 | 6.25 / 10.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-opus-4-7` | Anthropic subscription | 5.00 | 25.00 | 0.50 | 6.25 / 10.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-opus-4-6` | Anthropic subscription | 5.00 | 25.00 | 0.50 | 6.25 / 10.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-opus-4-5` | Anthropic subscription | 5.00 | 25.00 | 0.50 | 6.25 / 10.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-sonnet-5` | Anthropic subscription | 2.00 | 10.00 | 0.20 | 2.50 / 4.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-sonnet-4-6` | Anthropic subscription | 3.00 | 15.00 | 0.30 | 3.75 / 6.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-sonnet-4-5` | Anthropic subscription | 3.00 | 15.00 | 0.30 | 3.75 / 6.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-haiku-4-5` | Anthropic subscription | 1.00 | 5.00 | 0.10 | 1.25 / 2.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-fable-5` | Anthropic subscription | 10.00 | 50.00 | 1.00 | 12.50 / 20.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-fable-5-1` | Anthropic subscription | 10.00 | 50.00 | 0.25 | 12.50 / 20.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-mythos-5` | Anthropic subscription | 10.00 | 50.00 | 1.00 | 12.50 / 20.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| `claude-mythos-5-1` | Anthropic subscription | 10.00 | 50.00 | 0.25 | 12.50 / 20.00 | USD/Mtok | subscription | `PP` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |

> [!WARNING]
> **Two Anthropic facts change a token-mix comparison.** Claude 4.7 and later (and Mythos Preview) use a newer tokenizer that emits roughly **30% more tokens for the same text** ([Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md), checked 2026-09-21), so equal text is not equal tokens across Claude generations. And cache hits on Fable 5.1 / Mythos 5.1 are priced at **0.025x** input, not the standard 0.1x. Batch is 50% off; US-only inference carries a 1.1x multiplier.

### 2.6 GLM / z.ai (metered)

GLM appears in the corpus both through pi's `provider: zai` (which carries a zero cost because pi's catalog has no price row) and through Claude-transcript records. z.ai is a real key configured in this environment; the regime is metered, with a subscription plan also offered.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `glm-5.3` | z.ai first-party | 1.40 | 4.40 | 0.26 | 0 (limited-time free storage) | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `glm-5.3[1m]` | z.ai via Claude Code | 1.40 | 4.40 | 0.26 | 0 (limited-time free storage) | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `glm-5.3-flash` | z.ai first-party | 0.15 | 0.50 | 0.03 | 0 | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `glm-4.6` | z.ai first-party | 0.60 | 2.20 | 0.11 | 0 | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `glm-5` | z.ai first-party | 1.00 | 3.20 | 0.20 | 0 | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `glm-4.5-flash` | z.ai first-party | 0 (free) | 0 (free) | — | — | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |

> [!NOTE]
> z.ai lists cache **input storage** as "limited-time Free". The design's rule is not to hard-code 0 for a promotional zero; the row records the current value and the promotion, so a repricing job can pick up the change. A z.ai subscription (GLM Coding Plan, from $18/month, Lite) would move GLM to the `subscription` regime where actual cost is null; Pro and Max prices were not renderable and are `unverified` ([z.ai devpack](https://docs.z.ai/devpack/overview), checked 2026-09-21).

### 2.7 Qwen (local, plus metered comparators)

The corpus's only local Qwen is pi's `provider: local` `qwen3.8-27b`, which is self-hosted and produces no marginal dollars. Claude-transcript `qwen3.8-27b` records carry no provider field, so whether they were local or metered is undetermined ([corpus-inventory.md](./corpus-inventory.md)). No Qwen dollar figure exists anywhere in the local corpus.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `qwen3.8-27b` | local (self-hosted) | 0 marginal | 0 marginal | — | — | — | local | — | [corpus-inventory.md](./corpus-inventory.md) · 2026-09-21 |
| `qwen3.8-27b` | Alibaba Model Studio (intl) | 0.50 | 3.00 | 10% of input | 125% of input | USD/Mtok | metered | `PP` | [Alibaba billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) · 2026-09-21 |
| `qwen3.8-27b` | Cerebras | 0.99 | 1.49 | — (no separate rate) | — | USD/Mtok | metered | `PA` | [Cerebras models API](https://api.cerebras.ai/public/v1/models) · 2026-09-21 |
| `qwen3.8-27b` | Groq | 0.80 | 4.00 | 50% cached-input discount, no field | — | USD/Mtok | metered | `PP` | [Groq models](https://console.groq.com/docs/models) · 2026-09-21 |

### 2.8 Gemini / Antigravity (subscription)

Antigravity (`agy`) records no token fields at all — its token counts are `unavailable` — so these rates are list comparators only, for a model identity recovered from its protobuf metadata. The route is a Google Antigravity subscription.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `gemini-3.8-flash` | Google Antigravity | 0.75 | 3.75 | 0.075 | storage $1.00/Mtok-hour | USD/Mtok | subscription | `PP` | [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · 2026-09-21 |
| `gemini-3.7-flash` | Google Antigravity | 0.75 | 3.75 | 0.075 | storage $1.00/Mtok-hour | USD/Mtok | subscription | `PP` | [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · 2026-09-21 |
| `gemini-3.8-flash-tiered` | Google Antigravity | unverified | unverified | unverified | unverified | USD/Mtok | subscription | — | tiered variant not resolved on the page read 2026-09-21 |
| `gemini-3.7-flash-exp-a` | Google Antigravity | unverified | unverified | unverified | unverified | USD/Mtok | subscription | — | not on the page read 2026-09-21 |

> [!IMPORTANT]
> **Google's cache "write" is not a per-token price — it is per-token-per-hour storage.** Google bills context caching as a per-token cache price **plus** storage at **$1.00 per million tokens per hour**. A flat four-field schema silently mis-prices this as a category error; the schema in [§3](#3-rate-card-schema) carries a `cache_write_unit` variant for exactly this case. The Gemini 3.x Flash prices shown are promotional "through December 31 2026", with a published increase to $1.50/$7.50 on 2027-01-01 ([Google pricing](https://ai.google.dev/gemini-api/docs/pricing), checked 2026-09-21).

### 2.9 GitHub Copilot (marketplace — non-USD units)

Copilot is the one corpus store whose cost field is **not dollars**. The legacy field `requests.cost` is **premium-request units**; the current regime converts tokens into **GitHub AI Credits** (1 credit = $0.01). Neither is a per-token USD rate, so Copilot does not sit in the same unit as the tables above.

| Model id | Provider / route | Input | Cached input | Cache write | Output | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `claude-opus-4.6` | Copilot (premium requests) | unverified | unverified | unverified | unverified | premium requests | marketplace | — | not on the current Copilot rate card, 2026-09-21 |
| `claude-haiku-4.5` | Copilot (AI credits) | 1.00 | 0.10 | 1.25 | 5.00 | AI credits (USD) | marketplace | `PP` | [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md) · 2026-09-21 |
| `gpt-5.4` | Copilot (AI credits) | 2.50 | 0.25 | — | 15.00 | AI credits (USD) | marketplace | `PP` | [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md) · 2026-09-21 |
| `gpt-5-mini` | Copilot (AI credits) | 0.25 | 0.025 | — | 2.00 | AI credits (USD) | marketplace | `PP` | [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md) · 2026-09-21 |
| `gpt-5.3-codex` | Copilot (AI credits) | 1.75 | 0.175 | — | 14.00 | AI credits (USD) | marketplace | `PP` | [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md) · 2026-09-21 |

> [!NOTE]
> The Copilot AI-credit table is per 1M tokens and 1 credit = $0.01, so the numeric columns are USD per Mtok *once converted*. The corpus's own records (`requests.cost`, `totalPremiumRequests`) are in premium-request units under the legacy regime and must never be read as USD; there is no premium-request-to-USD rate on disk. Copilot is the only one of these providers that publishes a **cache-write** rate for OpenAI models as well as Anthropic ones.

### 2.10 Cerebras and Groq — metered comparators

Both publish a small catalog of open-weight models. Included because they are metered routes with a published card, and because Groq publishes a definite cache discount while Cerebras publishes none.

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `gpt-oss-120b` | Cerebras | 0.35 | 0.75 | — (no separate rate) | — | USD/Mtok | metered | `PA` | [Cerebras models API](https://api.cerebras.ai/public/v1/models) · 2026-09-21 |
| `gpt-oss-120b` | Groq | 0.15 | 0.60 | 50% cached-input discount, no field | — | USD/Mtok | metered | `PP` | [Groq models](https://console.groq.com/docs/models) · 2026-09-21 |
| `gpt-oss-20b` | Groq | 0.075 | 0.30 | 50% cached-input discount, no field | — | USD/Mtok | metered | `PP` | [Groq models](https://console.groq.com/docs/models) · 2026-09-21 |
| `gpt-oss-safeguard-20b` | Groq | 0.075 | 0.30 | 50% cached-input discount, no field | — | USD/Mtok | metered | `PP` | [Groq models](https://console.groq.com/docs/models) · 2026-09-21 |

> [!NOTE]
> Groq's prompt cache is automatic, free, and applied as a flat 50% discount on cached input tokens, expiring after 2 hours; the docs state there is no separate cache field ([Groq prompt caching](https://console.groq.com/docs/prompt-caching), checked 2026-09-21). Cerebras caching is automatic with a guaranteed 5-minute TTL (up to 1 hour under load) but publishes **no** cache-read rate, so a cache discount must not be assumed ([Cerebras prompt caching](https://inference-docs.cerebras.ai/capabilities/prompt-caching), checked 2026-09-21).

### 2.11 Candidate models (and historical comparators)

Models from the rate-card survey that are coding-plausible and priced at or below the current DeepSeek output rate on some route. They are listed as **candidates on the same table**, not as recommendations — several carry cache terms that change the effective price, and several are open-weight models of a different capability class from the Opus/GLM mix that dominates the corpus. Model ids here are catalog ids; none is yet observed in the corpus. **The `z-ai/glm-*` rows below are historical comparators, not candidates:** GLM is dropped, and no GLM route is retained as a default or a candidate ([price-model, RULING-7](price-model.md#settled-rulings-and-provenance)).

| Model id | Provider / route | Input | Output | Cache read | Cache write | Unit | Regime | Provenance | Source (checked) |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- | :--- | :--- |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → Morph | 0.120 | 0.480 | 0.0036 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → DeepInfra | 0.140 | 0.420 | 0.0042 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `deepseek/deepseek-v4.1-flash` | OpenRouter → DeepSeek | 0.150 | 0.600 | 0.003 | miss = write | USD/Mtok | marketplace | `MP` | [OR endpoints](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) · 2026-09-21 |
| `z-ai/glm-5.3-flash` | z.ai first-party | 0.150 | 0.500 | 0.030 | 0 | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `z-ai/glm-5.3-flash` | Kilo | 0.150 | 0.500 | 0.030 | 0 | USD/Mtok | marketplace | `MP` | [Kilo catalog](https://api.kilo.ai/api/gateway/models) · 2026-09-21 |
| `z-ai/glm-5.3-flash` | OpenRouter | 0.075 | 0.250 | 0.020 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `z-ai/glm-4.7-flash` | z.ai first-party | 0 (free) | 0 (free) | — | — | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `z-ai/glm-4.7-flashx` | z.ai first-party | 0.070 | 0.400 | 0.010 | — | USD/Mtok | metered | `PP` | [z.ai pricing](https://docs.z.ai/guides/overview/pricing) · 2026-09-21 |
| `openai/gpt-oss-120b` | Kilo | 0.030 | 0.170 | 0.030 | 0 | USD/Mtok | marketplace | `MP` | [Kilo catalog](https://api.kilo.ai/api/gateway/models) · 2026-09-21 |
| `openai/gpt-oss-120b` | OpenRouter | 0.150 | 0.600 | 0.075 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `openai/gpt-oss-20b` | Kilo | 0.018 | 0.090 | — (none published) | 0 | USD/Mtok | marketplace | `MP` | [Kilo catalog](https://api.kilo.ai/api/gateway/models) · 2026-09-21 |
| `openai/gpt-oss-20b` | OpenRouter | 0.030 | 0.130 | 0.030 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `qwen/qwen3.7-flash` | Kilo | 0.030 | 0.130 | 0.006 | 0.038 | USD/Mtok | marketplace | `MP` | [Kilo catalog](https://api.kilo.ai/api/gateway/models) · 2026-09-21 |
| `qwen/qwen3.7-flash` | OpenRouter | 0.030 | 0.130 | 0.006 | 0.038 | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `qwen/qwen3.8-flash` | Alibaba Model Studio | 0.150 | 0.470 | 10% of input | 125% of input | USD/Mtok | metered | `PP` | [Alibaba billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) · 2026-09-21 |
| `qwen/qwen3.8-flash` | OpenRouter | 0.150 | 0.470 | 0.016 | 0.200 | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `qwen/qwen3-coder-next` | OpenRouter | 0.120 | 0.800 | 0.070 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `qwen/qwen3-coder-flash` | Alibaba Model Studio (≤32K) | 0.300 | 1.500 | 10% of input | 125% of input | USD/Mtok | metered | `PP` | [Alibaba billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) · 2026-09-21 |
| `qwen/qwen3-coder-flash` | OpenRouter | 0.195 | 0.975 | 0.039 | 0.24375 | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `google/gemini-2.5-flash-lite` | Google first-party | 0.100 | 0.400 | 0.010 | storage $1.00/Mtok-hour | USD/Mtok | metered | `PP` | [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · 2026-09-21 |
| `google/gemini-2.5-flash-lite` | OpenRouter | 0.100 | 0.400 | 0.010 | 0.08333 | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `openai/gpt-5-nano` | OpenAI first-party | 0.050 | 0.400 | 0.005 | — | USD/Mtok | metered | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `openai/gpt-4.1-nano` | OpenAI first-party | 0.100 | 0.400 | 0.025 | — | USD/Mtok | metered | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `openai/gpt-5.6-luna` | OpenAI first-party | 0.200 | 1.200 | 0.020 | 0.250 | USD/Mtok | metered | `PP` | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| `minimax/minimax-m3` | Kilo | 0.300 | 1.200 | 0.060 | 0 | USD/Mtok | marketplace | `MP` | [Kilo catalog](https://api.kilo.ai/api/gateway/models) · 2026-09-21 |
| `minimax/minimax-m3` | OpenRouter | 0.300 | 1.200 | 0.060 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |
| `deepseek/deepseek-v4-flash` | OpenRouter | 0.055 | 0.111 | 0.011 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 — legacy slug, servability unverified |
| `deepseek/deepseek-v4-flash-0731` | OpenRouter | 0.040 | 0.160 | 0.016 | — | USD/Mtok | marketplace | `MP` | [OpenRouter models](https://openrouter.ai/api/v1/models) · 2026-09-21 |

> [!WARNING]
> **Three traps in the candidate table.** (1) Several of the cheapest output rates carry **no cache-read price at all** (Kilo's `gpt-oss-20b`, OpenRouter `glm-4.7-flash`, Groq's 50%-discount field, Cerebras's absent field). At the measured 97.4% cache hit rate an uncached input price is paid on the full prompt volume, which can erase the headline output saving — a candidate must be evaluated as `base*(1-h) + read*h`, not on output alone. **A missing cache-read field is not a zero:** where the catalog publishes no `input_cache_read` (as Kilo does not for `gpt-oss-20b`), the conservative treatment is the input rate, and the row above marks the cell `— (none published)` rather than filling it with `0`. (2) **Cache write is a real cost** on several otherwise attractive models (Anthropic 1.25x/2x input, OpenAI luna $0.25, Alibaba 125% of input, Google storage at $1.00/Mtok-hour), while the incumbent Kilo DeepSeek route charges $0. (3) The legacy `deepseek/deepseek-v4-flash` and `deepseek-v4-flash-0731` slugs are priced far below first-party V4.1-Flash; DeepSeek states the model is retired and re-served as V4.1-Flash at Flash price, so their availability at these prices is **unverified**.

## 3. Rate card schema

The fields a row must carry for the repricer to consume it. This extends the ledger's price table ([usage-ledger.md](./usage-ledger.md#pricing-shadow-cost-and-derived-price-history)) with the provenance and dating fields this document's rows actually need; `model_key` is the normalized key the design defines, `model_id_reported` is the verbatim string an agent wrote.

```yaml
model_key: deepseek/deepseek-v4.1-flash        # normalized key (design §5.2)
model_id_reported: deepseek/deepseek-v4.1-flash[1m]   # verbatim, incl. [1m] suffix
provider_id_routed: kilo                        # gateway the request was routed through
route: Kilo gateway                             # human-readable route label
billing_regime: marketplace                     # metered | subscription | marketplace | local
input_rate: 0.300                               # USD per 1,000,000 uncached input tokens
output_rate: 1.200
cache_read_rate: 0.006
cache_write_rate: 0.000
reasoning_rate: 1.200                           # same as output where not priced separately
unit: USD_per_mtok                              # the unit the four rates are in
cache_write_unit: per_token                     # per_token | per_token_hour_storage | none
currency: USD
source_kind: harness_price_table                # provider_page | provider_api | marketplace_listing | harness_price_table
source_url: https://api.kilo.ai/api/gateway/models
checked_date: 2026-09-21
effective_from: 2026-09-21
effective_to: null                              # null = current
price_version: 2026-09-21.1
```

Rules the repricer must enforce, carried from the design:

- **`reasoning_rate` is not a separate line in any observed card.** Reasoning tokens are billed as output; set `reasoning_rate = output_rate` and say so. Never leave it 0.
- **A field the vendor does not price separately is not 0.** Set it to the rate of the field it is billed as, or mark it `none` in `cache_write_unit`, and record which. A promotional 0 (z.ai cache storage, `glm-4.7-flash` free) is a real value and must carry its promotion note and `effective_to`.
- **`cache_write_unit` exists because one vendor's write is storage, not tokens.** Google's is `per_token_hour_storage`; every other observed card is `per_token` or `none`.
- **Rows are append-only and dated.** A price change adds a row with a new `effective_from` and closes the old row's `effective_to`; history is never edited. `checked_date` is when a human or agent last read the source; `effective_from` is when the price took effect. They are different fields.
- **`source_kind` is load-bearing.** A `harness_price_table` row is an **estimate**; a `provider_page` or `provider_api` row is a published price; a `marketplace_listing` row is a routing promise, not a guarantee that a given endpoint will be selected.

## 4. Provenance

Every rate in [§2](#2-per-model-rates) came from exactly one of five kinds of source. The distinction is not cosmetic: a **harness price table** is a value read from an agent's own local price file; where it has no published counterpart it is an estimate, not a published price, and must be labelled as such.

| Code | Source kind | What it is | Where it appears here |
| :--- | :--- | :--- | :--- |
| `PP` | Provider pricing page | The model owner's own rendered or `.md` price list. A published price. | DeepSeek first-party, z.ai, Anthropic, OpenAI, Google, Groq, Copilot. |
| `PA` | Provider API | A machine-readable endpoint returning the provider's own rates. A published price. | Cerebras `/public/v1/models`. |
| `MP` | Marketplace listing | An aggregator's catalog (Kilo, OpenRouter). A published *routing* price; the gateway resells upstream inference. | Kilo catalog rows, OpenRouter catalog rows. The Kilo gateway `/models` card for `deepseek/deepseek-v4.1-flash` is a marketplace-published card whose value equals the currently-consumed harness row. |
| `HT` | **Harness price table** | An agent's own local price file (`~/.pi/agent/models.json`). | The Kilo-routed `deepseek/deepseek-v4.1-flash` rows, including the `[1m]` variant. The main slug's value equals Kilo's published marketplace card (`MP`) and reproduces Kilo's own meter; the `[1m]` variant has no separately published counterpart, so it remains harness-only. |
| `OP` | **Operator-observed** | A fact the operator read from their own account or browser — a top-up page, a checkout, a balance — rather than a public price list. Reproducible only on that account. | DeepSeek direct 6% VAT and the `deepseek-flash` rename (top-up page); Kilo credit at par. |

> [!IMPORTANT]
> **The `HT` rows are the ones currently consumed; the decision-driving DeepSeek row's value is validated against Kilo's published card.** The repricer's input for the live DeepSeek path is the card in pi's `~/.pi/agent/models.json` — `input 0.300 / output 1.200 / cache_read 0.006 / cache_write 0`. It is byte-identical to the rates Kilo publishes on its [`/models` API](https://api.kilo.ai/api/gateway/models) (`MP`), and Kilo's own account meter applies that schedule to the microdollar — recomputing the day totals from the card reproduces Kilo's reported `total_cost` to four decimal places on every sampled day ([provider-cost-comparison.md](../research/provider-cost-comparison.md#the-kilo-rate-model-is-validated-against-kilos-own-meter)). The consumed value is therefore a **validated published rate**, not a fitted estimate; validating the schedule does not turn a per-record shadow cost into an invoice, and the `[1m]` variant remains harness-only.

**Provenance is per cell, not per table.** Two rates on one row can come from different sources: the Copilot AI-credit rates are `PP`, but the corpus's own `requests.cost` is premium-request units with no USD rate on disk and is therefore not a rate at all. When a cell is not from one of the five sources it is marked `unverified`, never filled with a plausible number.

## 5. Re-verification

Rates change without notice, so an entry is only as good as its date. Re-check a row by fetching its source and re-reading the four fields; if a number moved, add a new dated row rather than editing the old one.

| Row group | How to re-check |
| :--- | :--- |
| Kilo-routed DeepSeek | `curl -sS https://api.kilo.ai/api/gateway/models \| jq -r '.data[] \| select(.id=="deepseek/deepseek-v4.1-flash") \| .pricing'` — rates are per-token; multiply by 1e6. |
| DeepSeek first-party | Open [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) and read the peak/off-peak columns. |
| OpenRouter routes and endpoints | `curl -sS https://openrouter.ai/api/v1/models \| jq -r '.data[] \| select(.id=="<id>") \| .pricing'`; per-endpoint: `curl -sS https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints`. |
| GLM / z.ai | Open [z.ai pricing](https://docs.z.ai/guides/overview/pricing); the values are in the page payload, not the rendered table. |
| Qwen / Alibaba | Open [Alibaba Model Studio billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio). |
| Claude | `curl -sSL https://platform.claude.com/docs/en/about-claude/pricing.md`. |
| OpenAI / GPT | `curl -sSL -H 'User-Agent: Mozilla/5.0' https://platform.openai.com/docs/pricing.md` (the rendered page is Cloudflare-gated; the `.md` mirror is authoritative). |
| Google / Gemini | Open [Google pricing](https://ai.google.dev/gemini-api/docs/pricing); watch the 2027-01-01 increase note. |
| Cerebras | `curl -sSL https://api.cerebras.ai/public/v1/models \| jq -c '.data[] \| {id, pricing}'`. |
| Groq | Open [Groq models](https://console.groq.com/docs/models) and [Groq prompt caching](https://console.groq.com/docs/prompt-caching). |
| Copilot | Open [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md); `curl -sSL .../models-and-pricing.md` also works. |
| Harness table (`HT`) | `jq '.providers.kilo' ~/.pi/agent/models.json` — the local file the repricer actually consumes. |

> [!CAUTION]
> **An entry is only as good as its date.** Providers publish promotional windows (Google's Gemini 3.x Flash prices run "through December 31 2026" with a scheduled increase on 2027-01-01), change catalogs without a changelog (Groq's public catalog has narrowed; llama-3.x and minimax are now Enterprise contact-sales), and re-price the same slug on the same gateway (Kilo's model page showed $0.01/M cache read while its API returned $0.006/M — a 15.1% swing on the bill). Re-run the command above for any row before a price claim is acted on, and treat a row whose `checked_date` is older than the last provider pricing change as stale, not current.

## 6. Verification stamp

**Snapshot 2026-09-22T01:49Z — one figure moved and two candidates arrived.** This stamp is generated by `scripts/fetch-rate-cards.py`, not typed; the raw rows live in [`data/rate-cards/`](../../data/rate-cards/) as review staging for updating `internal/pricing/card.go` (the legacy `scripts/reprice.py` runtime repricer was retired in favor of `internal/pricing`).

> [!WARNING]
> **OpenRouter's model-level price for `deepseek/deepseek-v4.1-flash` moved from DeepSeek's off-peak card to its peak card during 2026-09-21** — from $0.15 / $0.60 / $0.003 to **$0.30 / $1.20 / $0.006**, i.e. now byte-identical to Kilo's published card. The **DeepSeek first-party endpoint on OpenRouter moved with it**. Any figure in this repository that read the model-level value as "what OpenRouter charges" is stale as of that move; the model-level field is a representative figure, not the routing price, and it is not stable enough to price a decision from.
>
> What did **not** move: the third-party endpoints. Nine of twenty-four routes are still below Kilo, and pinning is what reaches them:

| Route (pinned) | in | out | cache read | Cost on the measured mix | vs Kilo |
| :--- | ---: | ---: | ---: | ---: | ---: |
| Kilo (incumbent) | 0.30 | 1.20 | 0.006 | $60.47 | — |
| OpenRouter → Morph | 0.12 | 0.48 | 0.0036 | $25.75 (+5.5% = $27.17) | −55% |
| OpenRouter → DeepInfra | 0.14 | 0.42 | 0.0042 | $28.59 (+5.5% = $30.16) | −50% |
| OpenRouter → Relace | 0.13 | 0.52 | 0.010 | $35.83 | −41% |
| OpenRouter → default / DeepSeek | 0.30 | 1.20 | 0.006 | $60.47 | **0%** |

**The consequence for the decision is sharper than the price move looks.** The route that was the *safe* reading of the rehost — the DeepSeek endpoint, the only one advertising implicit caching — is no longer cheaper than Kilo. The remaining OpenRouter saving rests entirely on third-party endpoints whose caching is unverified, so the rehost's zero-quality-risk margin is now a pinned-reseller bet rather than a rate arbitrage on a first-party route. Compare against the model swap below, which needs no pinning and no reseller.

### MiMo V2.6, read live on 2026-09-21/22

Xiaomi released and open-sourced the V2.6 series on 2026-09-21 and kept V2.5 API prices. Rates below are from the catalogs, per million tokens.

| Model | Catalog | in | out | cache read | Cost on the measured mix | vs Kilo |
| :--- | :--- | ---: | ---: | ---: | ---: | ---: |
| `xiaomi/mimo-v2.6-flash` | Kilo | **0.14** | **0.28** | **0.0028** | **$25.31** | **−58%** |
| `xiaomi/mimo-v2.6-flash` | OpenRouter | 0.14 | 0.28 | 0.0028 | $26.70 with fee | −56% |
| `xiaomi/mimo-v2.6-pro` | Kilo | 0.435 | 0.87 | 0.0036 | $72.01 | **+19%** |
| `xiaomi/mimo-v2.6-pro-ultraspeed` | Kilo | 4.35 | 8.70 | 0.036 | $720.12 | +1091% |

> [!IMPORTANT]
> **Pro is dearer than the incumbent on this workload, and the reason is the input line.** Uncached input is **66%** of the cost at these rates ($40.20 of $60.47), output 21%, cache read 13%. Pro's output rate is 27% *below* DeepSeek's but its input rate is 45% *above* it, and input is where the money is. This is the same trap the elsewhere-quoted "output is the lever" heuristic walks into: that heuristic was true of the *workflow* mix (44% output) and is false of this *history* mix. Which field dominates is a property of the mix, so a rate card cannot answer it — only the repricer on a real mix can ([price model](price-model.md#repricer-and-schedule-aware-rate-cards)).

**Performance is unmeasured.** LiveBench carried no MiMo entry at all on 2026-09-21 (54 rows, verified after a cache-busting reload), so the only claims are Xiaomi's own: that V2.6-Pro reaches "on par with Claude Opus5 and GPT-5.6 Sol on most Agent Benchmarks" and that Flash "comprehensively outperformed MiMo-V2.5-Pro". Vendor claims, secondary, on a one-day-old release. The price case is verified; the capability case is a bet to be measured.

Every external source below was read on the date shown. This is the stamp for the whole document; the per-row dates in [§2](#2-per-model-rates) are the same date unless a cell says `unverified`.

| Source | URL | Checked |
| :--- | :--- | :--- |
| Kilo model catalog | <https://api.kilo.ai/api/gateway/models> | 2026-09-21 |
| DeepSeek pricing | <https://api-docs.deepseek.com/quick_start/pricing> | 2026-09-21 |
| OpenRouter models + endpoints | <https://openrouter.ai/api/v1/models> | 2026-09-21 |
| z.ai pricing | <https://docs.z.ai/guides/overview/pricing> | 2026-09-21 |
| z.ai GLM Coding Plan | <https://docs.z.ai/devpack/overview> | 2026-09-21 |
| Alibaba Model Studio billing | <https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio> | 2026-09-21 |
| Anthropic pricing | <https://platform.claude.com/docs/en/about-claude/pricing.md> | 2026-09-21 |
| OpenAI pricing | <https://platform.openai.com/docs/pricing.md> | 2026-09-21 |
| Google Gemini pricing | <https://ai.google.dev/gemini-api/docs/pricing> | 2026-09-21 |
| Cerebras models API | <https://api.cerebras.ai/public/v1/models> | 2026-09-21 |
| Groq models | <https://console.groq.com/docs/models> | 2026-09-21 |
| Groq prompt caching | <https://console.groq.com/docs/prompt-caching> | 2026-09-21 |
| GitHub Copilot models and pricing | <https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md> | 2026-09-21 |
| pi harness price table | `~/.pi/agent/models.json` | 2026-09-21 |
| DeepSeek top-up page (operator's own, account-gated) | operator's DeepSeek console — top-up / billing | 2026-09-21 |

## 7. Non-token cost components

These change the effective price of a dollar of inference and must not be folded into per-token rates. They are separate rows because the design's shadow cost is inference-only; the fee, bonus, and floor multipliers live here.

| Component | Provider | Value | Unit | Status | Source (checked) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| Credit-purchase fee | Kilo | 5% ($20 credit costs $21) | % of purchase | published | [Kilo pricing FAQ](https://kilo.ai/pricing) · 2026-09-21 |
| Credit at par | Kilo | $20 paid = $20 credit (0% observed) | % of purchase | **operator-observed** (not a published rate) | operator report, 2026-09-21 |
| Bonus credit (Kilo Pass) | Kilo | Starter $19 → up to $26.60; Pro $49 → $68.60; Expert $199 → $278.60 | monthly credit, ~40% bonus, expires monthly | published | [Kilo Pass](https://kilo.ai/pricing/kilo-pass) · 2026-09-21 |
| BYOK fee | Kilo | $0 on Kilo's side | % | published | [Kilo authentication](https://kilo.ai/docs/gateway/authentication) · 2026-09-21 |
| Purchase minimum | Kilo | none documented | — | unverified | [Kilo usage and billing](https://kilo.ai/docs/gateway/usage-and-billing) · 2026-09-21 |
| Credit-purchase fee | OpenRouter | 5.5% Standard / 8% Business; Stripe min $0.80 | % of purchase | published | [OpenRouter pricing](https://openrouter.ai/pricing) · 2026-09-21 |
| BYOK fee | OpenRouter | free up to $25,000/month list-price inference, then 5% | % | published | [OpenRouter FAQ](https://openrouter.ai/docs/faq.md) · 2026-09-21 |
| Minimum spend / lock-in | OpenRouter | none ("no minimums and no lock-in") | — | published | [OpenRouter pricing](https://openrouter.ai/pricing) · 2026-09-21 |
| Crypto purchase fee | OpenRouter | 5%, no minimum fee, no minimum spend | % of purchase | published | [OpenRouter pricing](https://openrouter.ai/pricing) · 2026-09-21 |
| Subscription plan | z.ai | GLM Coding Plan from $18/month (Lite) | USD/month | published | [z.ai devpack](https://docs.z.ai/devpack/overview) · 2026-09-21 |
| Subscription plan (Pro/Max) | z.ai | not extractable from the rendered page | USD/month | unverified | [z.ai devpack](https://docs.z.ai/devpack/overview) · 2026-09-21 |
| Minimum top-up / payment fee | DeepSeek | not documented on the pages read | — | unverified | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |
| Top-up VAT | DeepSeek direct | 6% added on the top-up amount ("Total excluding tax $10.00 + VAT (6%) $0.60") | % of top-up | **operator-observed** | operator's own DeepSeek top-up page · 2026-09-21 |
| Free credit | Cerebras | $5 on the Developer PAYG tier | USD, one-off | published | [Cerebras pricing](https://www.cerebras.ai/pricing) · 2026-09-21 |
| Credit-purchase fee | Groq | not documented on the pages reachable | % | unverified | [Groq models](https://console.groq.com/docs/models) · 2026-09-21 |
| AI-credit allowance | GitHub Copilot | Pro 1,500; Pro+ 7,000; Max 20,000 per month; Business 1,900/seat; Enterprise 3,900/seat, pooled | AI credits (1 = $0.01) | published | [Copilot billing](https://docs.github.com/en/copilot/concepts/billing-and-usage/individuals/billing) · 2026-09-21 |
| Legacy premium requests | GitHub Copilot | Pro 300/month; Pro+ 1,500/month; extra at $0.04/request | premium requests | published (legacy plans only) | [Copilot request-based billing](https://docs.github.com/en/copilot/reference/copilot-billing/request-based-billing-legacy/copilot-requests) · 2026-09-21 |
| Batch discount | OpenAI / Anthropic / Alibaba | 50% off; on Alibaba mutually exclusive with the cache discount | % | published | provider pricing pages, 2026-09-21 |
| Fast-mode multiplier | OpenAI | 2x standard (Codex `gpt-5.3-codex` $3.50/$0.35/$28.00) | multiplier | published | [OpenAI pricing](https://platform.openai.com/docs/pricing.md) · 2026-09-21 |
| US-only inference multiplier | Anthropic | 1.1x on all token categories | multiplier | published | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) · 2026-09-21 |
| Cache storage | Google | $1.00 per million tokens per hour, on top of the cache-read rate | USD/Mtok-hour | published | [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · 2026-09-21 |
| Explicit cache creation | Alibaba | 125% of standard input; cache hits 10% of input | % of input | published | [Alibaba billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) · 2026-09-21 |
| Free quota | Alibaba | 1M tokens for 90 days (Singapore, selected models) | tokens | published | [Alibaba billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) · 2026-09-21 |
| Promotional expiry | Google | Gemini 3.x Flash prices rise to $1.50/$7.50 on 2027-01-01 | effective date | published | [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · 2026-09-21 |

### Purchase taxes, side by side

The two routes a direct purchase can take — DeepSeek direct and OpenRouter — each add a purchase-side tax on top of the inference list price. They are shown in one place here because the tax, not the token rate, is what decides the cheaper route after payment; neither is folded into [§2](#2-per-model-rates).

| Component | Provider | Value | Unit | Provenance | Source (checked) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| Top-up VAT | DeepSeek direct | 6% added at top-up ("$10.00 + VAT (6%) $0.60 = $10.60") | % of top-up | **operator-observed** (operator's own top-up page) | operator's DeepSeek top-up page · 2026-09-21 |
| Card purchase fee | OpenRouter | 5.5%, with a **$0.80 minimum fee** | % of purchase (fee floor $0.80) | provider-published | [OpenRouter pricing](https://openrouter.ai/pricing) · 2026-09-21 |
| Crypto purchase fee | OpenRouter | 5%, **no minimum fee and no minimum spend** | % of purchase | provider-published | [OpenRouter pricing](https://openrouter.ai/pricing) · 2026-09-21 |
| BYOK fee | OpenRouter | 5% of list-price inference **above a $25,000/month allowance** | % above allowance | provider-published | [OpenRouter FAQ](https://openrouter.ai/docs/faq.md) · 2026-09-21 |
| Credit at par | Kilo | $20 paid = $20 credit (0% observed) | % of purchase | **operator-observed** | operator report · 2026-09-21 |

> [!NOTE]
> **DeepSeek's 6% VAT exceeds OpenRouter's 5.5% card fee, and OpenRouter carries no peak surcharge** — on a tax-aware basis the OpenRouter purchase tax is the lower of the two before endpoint selection, while the DeepSeek direct list price is only lower if every token is off-peak *and* the 6% VAT is recoverable. The `$25,000` figure is OpenRouter's **monthly BYOK allowance**, not a per-transaction maximum; an earlier repo row claiming a "$5 minimum purchase / $25,000 maximum per transaction" was wrong and is superseded here. The `$0.80` is a **fee floor** on the card fee, not a minimum purchase.

### Billing granularity

How each route converts tokens into a charge. This is a cost component because it decides which token fields are billable and at what unit.

| Route | Granularity | Source (checked) |
| :--- | :--- | :--- |
| DeepSeek (first-party and Kilo) | Implicit prefix caching; a cache miss is the write, no separate write price. | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) · 2026-09-21 |
| Kilo | Per-request `cost_microdollars`; automatic prompt caching; cache write not separately priced for this slug. | [Kilo usage and billing](https://kilo.ai/docs/gateway/usage-and-billing) · 2026-09-21 |
| OpenRouter | Pass-through per provider; caching semantics are per-endpoint, so a pinned endpoint is required for predictable cache behaviour. | [OpenRouter FAQ](https://openrouter.ai/docs/faq.md) · 2026-09-21 |
| Groq | Automatic cache, flat 50% discount on cached input, 2-hour expiry, no separate field. | [Groq prompt caching](https://console.groq.com/docs/prompt-caching) · 2026-09-21 |
| Cerebras | Automatic cache, 5-minute TTL guaranteed up to 1 hour, no published cache-read rate. | [Cerebras prompt caching](https://inference-docs.cerebras.ai/capabilities/prompt-caching) · 2026-09-21 |
| Google | Cache billed as a per-token cache price plus per-token-hour storage. | [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · 2026-09-21 |
| Alibaba | Explicit cache creation at 125% of input; hits at 10% of input; batch 50% off and mutually exclusive with the cache discount. | [Alibaba billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) · 2026-09-21 |
| GitHub Copilot | Tokens converted to AI credits (1 credit = $0.01); long-context tiers above 200K/272K input tokens; legacy plans bill premium requests instead. | [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md) · 2026-09-21 |

> [!NOTE]
> **The Kilo credit-at-par cell is an operator-observed fact, not a published rate.** The operator reports that $20 of Kilo credit costs them exactly $20, i.e. no 5% fee is applied. No legacy or grandfathered programme is documented by Kilo; the documented fee exemptions are invoice/wire/ACH payments and Teams/Enterprise seat subscriptions ([Kilo pricing FAQ](https://kilo.ai/pricing), checked 2026-09-21). The observation is recorded as reported and labelled `OP` (operator-observed) rather than attributed to a published source. It does **not** change inference token rates, which are pass-through for everyone.
