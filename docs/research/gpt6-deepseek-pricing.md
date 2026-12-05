---
title: "GPT-6 Luna and 6.1 Sol vs DeepSeek Flash: API rates and subscriptions"
author: "pi"
date: 2026-09-29
status: in-review
tags: [research, pricing, openai, deepseek, subscriptions]
summary: "Current first-party API cards, Codex subscription limits, and a cautious coding-capability comparison."
vantage:
  status-chip: true
---

# GPT-6 Luna and 6.1 Sol vs DeepSeek Flash

**Verdict, checked 2026-09-29:** GPT-6 Luna is cheaper than DeepSeek V4.1 Flash on **uncached input and output**, but more expensive on **cached input**. At the historical cache-heavy workload and direct off-peak rates, the two are roughly tied *only if* token volumes and cache behavior stay the same. The current LiveBench release makes the quality tradeoff more concrete: Luna nearly ties on one-shot coding (79.0 vs 80.0), but trails sharply on multi-turn repository issue solving (51.2 vs 77.3). Use Luna for scoped work with a reliable gate; keep DeepSeek for autonomous implementation until a local task comparison says otherwise. GPT-6.1 **Sol** (not “Soul”) is a separate, much more expensive tier. Compare the [earlier workload-specific route analysis](./effective-route-cost.md) only after refreshing its older marketplace rates.

## Fast-moving — verify before building

First-party **standard API prices in USD per million tokens**, checked against the [OpenAI API card](https://developers.openai.com/api/docs/pricing) and [DeepSeek direct card](https://api-docs.deepseek.com/quick_start/pricing) on 2026-09-29:

| Model / rate | Uncached input | Cached input (cache hit) | Output | Separately billed cache write |
| :--- | ---: | ---: | ---: | ---: |
| GPT-6 Luna, short context | $0.10 | $0.01 | $0.50 | $0.125 |
| GPT-6.1 Sol, short context | $2.00 | $0.10 | $10.00 | $2.50 |
| DeepSeek V4.1 Flash, direct off-peak | $0.15 | $0.003 | $0.60 | No separate line |
| DeepSeek V4.1 Flash, direct peak | $0.30 | $0.006 | $1.20 | No separate line |

**Cache hit** means input reused from the provider's prompt cache rather than processed as new input; a **cache write** is input stored for reuse and is a distinct OpenAI charge, not another name for a read. DeepSeek's direct API model identifier is `deepseek-flash`, although the version served is V4.1 Flash. Its peak windows are 01:00–04:00 and 06:00–10:00 UTC Monday–Friday, excluding Chinese public holidays; all other hours are off-peak. The operator previously saw **6% VAT at DeepSeek top-up**, which is account/checkout-specific and was **not reverified** in this round. These are **direct API** prices, not Kilo or OpenRouter prices or paid-credit prices.

OpenAI charges **long-context rates on the full request** above 272K input tokens: Luna $0.20 / $0.02 / $0.25 / $0.75 (input / cached input / cache write / output), Sol $4.00 / $0.20 / $5.00 / $15.00. [Luna's model card](https://developers.openai.com/api/docs/models/gpt-6-luna) also says Batch/Flex are half standard price, Fast is double, and regional processing adds 10%. Tool calls can incur additional fees; the table is tokens only. Neither provider guarantees identical cache hits when moving a workload between them.

For a **simple uncached** example, 1M input plus 1M output is $0.60 on Luna, $0.75 DeepSeek off-peak, $1.50 DeepSeek peak, and $12.00 Sol. This is *not* a forecast for the existing agent fleet: its earlier DeepSeek usage was exceptionally cache-heavy, and Luna's $0.01 cached input is **3.3×** DeepSeek's off-peak $0.003 (or **1.7×** peak $0.006). At equal cached-input volume, headline Luna savings can disappear. Reasoning/output token consumption and cache-write charges may also differ by model; the arithmetic above holds tokens constant solely to explain the card.

## Subscriptions are not API credits

[OpenAI's Codex pricing](https://developers.openai.com/codex/pricing) explicitly separates **ChatGPT subscriptions** from **API-key metering**. Plus is [$20/month](https://help.openai.com/en/articles/6950777-what-is-chatgpt-plus); [Pro has $100/month (5× Plus usage) and $200/month (20× Plus usage) tiers](https://help.openai.com/en/articles/9793128-what-is-c). These pay for included Codex/ChatGPT Work access, not a bucket of transferable API tokens. GPT-6 Luna and GPT-6.1 Sol are available in Codex on Plus; Free/Go Luna access in the desktop app is subject to rollout. The Codex page estimates **350–3,000 Luna** versus **15–160 Sol** local messages per five-hour period on Plus, explicitly *not fixed quotas*; weekly caps may also apply and Pro currently has no five-hour limit. Model, task, context and speed affect actual consumption. The account's [usage dashboard](https://chatgpt.com/codex/settings/usage) is authoritative for remaining allowance.

After included usage, eligible users can [purchase credits](https://help.openai.com/en/articles/12642688-using-credits-for-flexible-usage-in-chatgpt-plus-pro); the Codex credit card quotes **2.5 input / 0.25 cached / 12.5 output credits per million** for Luna and **50 / 2.5 / 250** for Sol at standard speed. Those are *credits*, not USD, and are not the subscription's included message allowance. API-key Codex usage is billed independently at the API dollar rates above, with no subscription discount. [DeepSeek's API documentation](https://api-docs.deepseek.com/quick_start/pricing) describes metering deducted from a topped-up or granted balance, not an equivalent flat-price API subscription. Its chat service should not be treated as API access.

## Capability and choice

### LiveBench: the coding split

Read directly on 2026-09-29 from LiveBench's [2026-06-25 release task scores](https://livebench.ai/table_2026_06_25.csv), [category definitions](https://livebench.ai/categories_2026_06_25.json), and [cost data](https://livebench.ai/cost_2026_06_25.csv). This is the **question-set release**, not the models' release date; its current table includes both new GPT models. Scores below are percentage points, with each category an **unweighted mean of its task percentages** and Overall an unweighted mean of seven categories. All three rows are labelled *Max Effort*: `gpt-6-luna-max`, `deepseek-v4.1-flash-max`, `gpt-6.1-sol-max`. This is a specific reasoning configuration, not a default-effort prediction.

| Category | DeepSeek Flash | GPT-6 Luna | GPT-6.1 Sol | What was measured |
| :--- | ---: | ---: | ---: | :--- |
| Overall (seven-category mean) | **81.1** | 72.0 | **81.6** | Broad average, not a coding grade |
| Coding | 80.0 | 79.0 | 80.4 | Code generation and completion, 117 questions total |
| Agentic Coding | **77.3** | 51.2 | 54.6 | Repository issue solving in Python, JavaScript and TypeScript, 72 issues total |
| Reasoning | 86.7 | 81.8 | **92.6** | Four logic/social/spatial tasks |
| Mathematics | 93.3 | 89.1 | **96.8** | Four math tasks |
| Data Analysis | **79.3** | 73.4 | **82.7** | Three structured-data tasks |
| Language | **81.2** | 73.8 | **90.1** | Three word/language tasks |
| Instruction Following | **70.0** | 55.9 | **74.2** | Paraphrase, simplify, story generation, summary |

The difference in the two coding rows is the actionable finding. **Coding** here means answering code-completion and code-generation questions; Luna ties DeepSeek on generation (**77.465 vs 77.465**) and trails slightly on completion (**80.435 vs 82.609**). **Agentic Coding** means operating in a multi-turn development environment to fix real repository issues; [LiveBench's changelog](https://github.com/LiveBench/LiveBench/blob/main/changelog.md) says it uses Mini-SWE-Agent with a 250-step limit and the Multi-SWE-Bench evaluation harness. On its three languages, DeepSeek vs Luna is JavaScript **81.8 vs 63.6** (22 issues), TypeScript **60 vs 40** (30), and Python **90 vs 50** (20). Thus the category gap is broad across its three languages, but individual samples are small; Python alone is 18/20 versus 10/20 and is not a universal language ranking. Sol's **54.6** on that same agentic category despite **81.6** overall is a warning against buying an overall-score upgrade for implementation. The earlier [model-choice comparison](./model-choice.md) predates Luna; its claim that no challenger exists should not be read as a current census.

The category pattern beyond coding supports cautious role routing: Luna is weakest relative to DeepSeek on instruction following (−14.1 points), including paraphrase **49.7 vs 70.7** and summary **55.3 vs 69.7**. It is roughly tied on some structured tasks (table reformat **100 vs 100**, table join **49.6 vs 49.0**) and mathematical short-answer work (AMPS Hard **98 vs 98**, math computation **94.1 vs 96.1**). These ties are *specific benchmark tasks*, not a guarantee of equivalent document editing, production data analysis or real-world mathematics.

The [LiveBench cost CSV](https://livebench.ai/cost_2026_06_25.csv) quotes **$0.0263 Luna** and **$0.0292 DeepSeek** per successful task across the whole board, on its own price card. It lists DeepSeek at **$0.15/$0.60 per million input/output** (off-peak) and Luna at **$0.10/$0.50**; it is *not* the operator's cache-aware bill and does not include the effect of the current workload's cache read/write pattern or OpenAI's >272K-input long-context tier. The reported average input tokens also differ markedly between models, so do not treat this 10% benchmark-cost lead as a measured saving on the operator's tasks. A failed implementation may have a much larger human rework cost than a few cents of inference.

### Independent cross-check and practical placement

[Artificial Analysis's direct comparison](https://artificialanalysis.ai/models/comparisons/gpt-6-luna-vs-deepseek-v4-1-flash) is less lopsided on its broad Intelligence Index (**Luna 37 vs DeepSeek 39**), but its terminal-use and automation tasks point in the same direction: Terminal-Bench 4.0 **13% vs 27%**, AutomationBench-AA **53% vs 69%** at max effort. These are **different benchmarks and harnesses**; the 37/39 and 72/81 numbers cannot be subtracted from each other. [Its GPT-6 analysis](https://artificialanalysis.ai/articles/gpt-6-sol-and-luna-push-the-cost-efficiency-frontier) reports Luna's Coding Agent Index at 41 and notes regressions relative to its predecessor, but that article does not establish a DeepSeek result under the same Codex harness. Its intelligence evaluation also flags shorter deliverables that omit rubric elements, consistent with treating instruction-heavy Luna output as something to verify, not proof of a causal model weakness in this operator's work.

**Shortlist Luna** for narrow functions, small code edits, boilerplate, mechanical transformations and exploratory drafts **when the result is tested or reviewed**. **Keep DeepSeek** for open-ended bug fixes, multi-file implementation, long tool loops and requirements-heavy final prose, particularly when its cache is warm and requests can run off-peak. **Do not infer that Sol 6.1 is the implementation replacement:** it excels on broad reasoning here but trails DeepSeek on this agentic coding set, at a much higher API rate. None of these scores test this repository's tool harness, prompt caching, or human acceptance; a same-task comparison with the same agent/tools/effort and a quality gate is still required before moving the implementer.

## Sources

- [OpenAI API pricing](https://developers.openai.com/api/docs/pricing) and [Luna model card](https://developers.openai.com/api/docs/models/gpt-6-luna) — current dollar rates, long-context and processing modifiers; read 2026-09-29.
- [DeepSeek models and pricing](https://api-docs.deepseek.com/quick_start/pricing) — direct Flash rates, model name and peak hours; read 2026-09-29.
- [Codex pricing and limits](https://developers.openai.com/codex/pricing) — subscription versus API, included usage estimates and purchased-credit units; read 2026-09-29.
- [LiveBench task scores](https://livebench.ai/table_2026_06_25.csv), [category definitions](https://livebench.ai/categories_2026_06_25.json), [cost data](https://livebench.ai/cost_2026_06_25.csv), and [agentic-method changelog](https://github.com/LiveBench/LiveBench/blob/main/changelog.md) — primary benchmark data and how repository issues are run; read 2026-09-29.
- [Artificial Analysis model comparison](https://artificialanalysis.ai/models/comparisons/gpt-6-luna-vs-deepseek-v4-1-flash) and [GPT-6 analysis](https://artificialanalysis.ai/articles/gpt-6-sol-and-luna-push-the-cost-efficiency-frontier) — independent but harness-dependent capability cross-check; read 2026-09-29.
