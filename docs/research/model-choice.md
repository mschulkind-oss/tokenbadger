---
title: "Spending less per unit of work: model choice, honestly assessed"
author: "pi (write-modelchoice)"
date: 2026-09-21
status: in-review
tags: [research, cost, model-choice, routing, deepseek, prompt-caching, optimization]
summary: "The honest prospects for spending less per unit of work than the current DeepSeek-V4.1-Flash setup: the benchmark says there is no cheaper implementer, so the lever is buying the same model at a cheaper rate with effort tiering as the mechanism; the cache-read rate is the trap, role routing is the second lever, and the reasoning-critical path is already at the efficient frontier."
vantage:
  status-chip: true
---

# Spending less per unit of work: model choice, honestly assessed

**Status:** RESEARCH, 2026-09-21. Every external rate was read on 2026-09-21 and carries a link and a check date. Every dollar figure here is a **shadow cost** — a recomputation at a list rate, never an invoice. The baseline Kilo card is the **harness price table** (`HT`), and as of 2026-09-21 that table is no longer merely fitted: Kilo publishes exactly `$0.300 / $1.200 / $0.006` per million for `deepseek/deepseek-v4.1-flash`, identical to the fitted card, and recomputing the day totals from that card reproduces Kilo's own reported per-day cost to four decimal places on all ten days consistent with it (total **$60.4771** recomputed against **$60.4771** reported) — see [section 4.2](#42-the-same-model-on-a-cheaper-host). The one provider-reported dollar total that exists in this environment is Kilo's account-day meter, and it is account grain, not per-model or per-task: for 2026-09-21 it reads **$24.0648** across 8,361 requests against about **$9.38** of remaining balance, where the local transcript estimate for the same day was $4–6 — the coverage gap the ledger design predicts, not a contradiction of it.

**The question.** The operator uses `deepseek/deepseek-v4.1-flash` for everything because it works well, suspects a cheaper model could handle the implementing, accepts that DeepSeek may be hard to beat on price, and wants to know what is out there and whether the answer is to wait.

**Reads with:** [provider-cost-comparison.md](./provider-cost-comparison.md) (Kilo vs OpenRouter on the same model), [data-sufficiency.md](./data-sufficiency.md) (what the corpus can and cannot price), [provider-billing-apis.md](./provider-billing-apis.md) (which provider exposes dollars at all), [kilo-pricing-handoff.md](./kilo-pricing-handoff.md) (the measured 24-hour workload), [usage-ledger.md](../reference/usage-ledger.md) (the fidelity / actual-vs-shadow / regime vocabulary this doc extends), and [environment.md](../reference/environment.md) (the credentials and billing regimes present in the jail).

## 1. The verdict

The central question was whether a cheaper model can do the implementing. The benchmark answer is **no**, and it is sharp: the model already in use is the cost-effectiveness frontier for agentic coding, so there is no cheaper implementer to move to. The implementer lever is therefore not a model swap — it is buying the same model at a cheaper rate, with effort tiering as the mechanism. Four levers are real today, one is not, and waiting is the weakest option of all.

- **Settled by benchmark — there is no cheaper implementer candidate.** LiveBench (read live 2026-09-21; [section 2](#2-the-benchmark-answer-there-is-no-cheaper-implementer)) puts `deepseek-v4.1-flash` at the **highest Agentic Coding score in the field** (77.3, above the best Claude entry's 66.1) and the **lowest cost per successful task of any capable model** ($0.029). The only entries in the cheap region both fail: Union Alpha at $0.000 is degenerate (a zero-cost artifact), and Qwen 3.8 Flash Next at $0.042 is worse *and* dearer. DeepSeek also dominates its own V4 Pro on both axes, so there is no intra-family upgrade to buy either. A model swap for the implementer is ruled out, not merely discouraged.
- **Beatable now, zero quality risk — buy the same model at a cheaper rate (the first experiment).** The same `deepseek/deepseek-v4.1-flash` slug is resold on OpenRouter endpoints at **$0.42–$0.48/M output** against Kilo's **$1.20/M**, with a cache-read rate below Kilo's as well. Priced at this workload's measured token mix and after purchase tax, that is a **36–55% cut in shadow cost with no model change and no change in what the agent does** ([section 4.2](#42-the-same-model-on-a-cheaper-host)) — the 50–55% upper rows rest on endpoints whose implicit caching is unverified, so the DeepSeek endpoint, the one that advertises caching, is the safe reading at 47%. It is the first experiment precisely because it cannot make quality worse.

> [!WARNING]
> **Revised 2026-09-22: this bullet's premise partly collapsed the day it was written.** OpenRouter moved its model-level rate for this slug from DeepSeek's off-peak card onto its **peak** card, and the DeepSeek first-party endpoint moved with it — from $0.15 / $0.60 / $0.003 to **$0.30 / $1.20 / $0.006**, i.e. to Kilo's own rate. So the "same model, cheaper host" lever no longer exists on the first-party route, and what remains is a bet on third-party endpoints (Morph at $0.48/M output, DeepInfra at $0.42) whose implicit caching is unverified. The rehost is therefore **no longer the first experiment**; see [section 2.1](#21-the-lever-the-benchmark-points-to-effort-tiering-not-a-model-swap) as revised, where a model swap on the same gateway displaces it. ([rate-cards §6](../reference/rate-cards.md#6-verification-stamp) has the snapshot.)
- **Beatable now, a different mechanism — effort tiering.** The LiveBench entries that lead are labelled **"Max Effort"**, and reasoning tokens are output tokens priced at the output rate. Mechanical implementation plausibly needs **less** effort than planning or architecture, so dialing the implementer's effort tier down shrinks the output line — the only line with real headroom ([section 3.2](#32-why-output-is-the-lever)) — without changing the model or its quality ceiling. It is a per-role reasoning-budget change, not a model change; [section 2.1](#21-the-lever-the-benchmark-points-to-effort-tiering-not-a-model-swap) states it.
- **Beatable now, some quality risk — the role (the second experiment).** Summarisation and mechanical edits are output-bound and independently verifiable; routing them to a cache-aware cheap-output model can cut a role's cost by roughly 60–75%. But the agents that dominate a run's cost — scouts and reviewers — are the *least* safe to route, because their output is the judgment. **Routing by role is where the model-choice money is; a global model swap is where the quality is lost.** The routing experiment is second, after the rate move; it is named in [section 5.3](#53-routing-by-role-not-a-global-swap).
- **Beatable now, a different kind of saving — already-paid capacity.** A z.ai key and a Cerebras key are configured in this jail, and GLM and Qwen already appear in the corpus. Using capacity already paid for lowers *average* cost without lowering the *rate*, and only counts as a saving where it displaces metered spend. It is not the same lever as a cheaper rate and must not be reported as one. **Operator decision, 2026-09-21: GLM is being dropped when the z.ai subscription lapses on the 30th — it is slow and, at this token mix, not cheaper** ([section 7.1](#71-zai)).
- **Not beatable by a rate swap — the reasoning-critical path.** For reasoning-class work, DeepSeek output at $1.20/M behind a ~97% cache hit rate is at the efficient frontier, and the benchmark says it is the strongest agentic coder in the field. Every candidate with a genuinely lower output rate is either a 20B–120B open-weight model — a capability class below the Opus/GLM mix that dominates the corpus — or, if it is a peer model, it charges a cache-read rate that erases the headline saving. `z-ai/glm-5.3-flash` has an output rate *less than half* the baseline and still costs **15% more per unit of work** at this token mix.
- **Planning is a small token share, so a premium planner is affordable — for planning only.** The output-heavy roles are the implementer and the reviewers ([section 5.2](#52-what-the-18-agent-run-shows)); planning is a small share of a run's tokens, so paying frontier rates for a planner does not move the bill much. But nothing in the LiveBench table beats DeepSeek on the agentic subtask that implementation lives in, so the premium buys planning quality, not implementer throughput.
- **Waiting is a deferral, not a strategy.** The saving available now — a pinned cheaper endpoint for the same model, plus role routing — is larger than any plausible near-term frontier price move, and it is forgone every week one waits. Frontier-class output rates on 2026-09-21 are not falling: Claude Opus 5 is $25/M, Fable 5 is $50/M, `gpt-5.3-codex` is $14/M, Kimi k3 is $15/M. Wait only if a specific measured quality gate fails, and say which gate.

> [!IMPORTANT]
> **The analytical spine, stated once.** Output is **1.4% of the tokens and 44% of the cost**; it is the only line with real headroom. Input is already collapsed by caching and has almost nothing left to save. Cache reads are **93.6% of the tokens and 15% of the cost** — protected today, but a candidate's cache-read rate multiplies all 38M of those tokens, so it is a landmine that can silently dwarf a cheaper output line. Any model comparison that reads only the output rate is measuring the wrong thing.

## 2. The benchmark answer: there is no cheaper implementer

The question "can a cheaper model do the implementing" has a direct benchmark answer, and it is **no**. LiveBench publishes a leaderboard with an **Agentic Coding** column and a **Cost per successful task** column — the two columns that decide whether a cheaper implementer exists — and on 2026-09-21 the incumbent sits at the top of one and the bottom of the other.

**Source and read method.** Read live on **2026-09-21** at <https://livebench.ai/> via headless Chrome (chrome-devtools MCP); the values below are the leaderboard as rendered that day — **secondary** as a source (a third-party benchmark), but read directly rather than taken from someone else's summary.

| Model | Overall | Coding | Agentic Coding | Cost per successful task |
| :--- | ---: | ---: | ---: | ---: |
| Claude Fable 5.1 Max Effort | 83.4 | 86.4 | 66.1 | $1.212 |
| Claude Fable 5 Max Effort | 83.0 | 86.0 | 62.2 | $1.439 |
| GPT-6 Astra Max Effort | 82.2 | 80.4 | 57.3 | $0.736 |
| Muse Spark 1.3 xHigh Effort | 81.6 | 81.1 | 64.1 | $0.219 |
| **DeepSeek V4.1 Flash Max Effort** | **81.1** | **80.0** | **77.3** | **$0.029** |
| GPT-5.6 Sol Max Effort | 81.0 | 83.9 | 56.2 | $0.515 |
| Kimi K3 | 79.2 | 81.4 | 62.2 | $0.348 |
| Gemini 3.7 Flash High | 78.8 | 78.9 | 58.3 | $0.157 |
| Qwen 3.8 Max | 78.5 | 72.9 | 64.6 | $0.275 |
| DeepSeek V4 Pro 0813 | 77.4 | 77.2 | 54.9 | $0.044 |
| Qwen 3.8 Flash Next | 76.2 | 72.6 | 61.6 | $0.042 |
| GLM-5.3 | 76.1 | 79.0 | 60.9 | $0.450 |
| GPT-5.2 Codex | 74.0 | 83.6 | 49.4 | $0.187 |

> [!IMPORTANT]
> **The cost column is a relative ranking on LiveBench's own price card, not this operator's bill.** It is useful for ordering models against one another on the benchmark's cost-per-success metric; it is not a prediction of what any task here would cost, and it is not comparable to the shadow-cost figures in [section 4](#4-the-candidate-table).

**The reading is decisive on both axes.**

- **Highest Agentic Coding score in the table.** DeepSeek V4.1 Flash scores **77.3** on Agentic Coding — 11.2 points above the best Claude entry (Fable 5.1, 66.1) and ahead of every peer. The subtask that "implement things" lives in is the one where it is strongest.
- **Lowest cost per successful task of any capable model.** At **$0.029** it is cheaper per success than every frontier peer, including GPT-6 Astra ($0.736), Kimi K3 ($0.348), Qwen 3.8 Max ($0.275) and GLM-5.3 ($0.450).
- **The cheap region contains no candidate.** Only one entry sits below DeepSeek on the cost column — **Union Alpha** at **$0.000**, which is degenerate: a zero-cost artifact, not a capable general model. The nearest cheap challenger, **Qwen 3.8 Flash Next** at **$0.042**, is in fact **dearer** than DeepSeek ($0.042 > $0.029) *and* **worse** on Agentic Coding (61.6 vs 77.3). Neither is an implementer candidate.
- **No intra-family upgrade path either.** DeepSeek's own **V4 Pro 0813** scores **54.9** agentic — 22.4 points *below* Flash — at a **higher** cost per success ($0.044 vs $0.029). Moving "up" the DeepSeek family is a downgrade on both axes.

**Conclusion, stated plainly: there is no cheaper implementer candidate.** The model in use is already the cost-effectiveness frontier, and implementation is the subtask where it is strongest. A global model swap for the implementer role is not a lever; it is a quality risk with no rate reward.

### 2.1 The lever the benchmark points to: effort tiering, not a model swap

The LiveBench ranking is a **Max Effort** ranking — the leading entries are all labelled with an effort tier, and in an agentic harness the reasoning tokens spent to reach a result are **output tokens**, priced at the output rate. That makes effort a lever the benchmark itself exposes:

- **Reasoning is output.** Every reasoning token is billed on the output line, which is 44% of the measured cost on 1.4% of the tokens ([section 3.1](#31-three-dollars-three-token-volumes)). Effort is therefore a direct control on the only line with real headroom.
- **Mechanical implementation plausibly needs less effort than planning.** A specified edit behind a compile/test gate is a lower-reasoning task than architecture or debugging. Dialing the implementer's effort tier down — while leaving the planner's high — reduces output tokens without changing the model, the prompt, or the cache behaviour.
- **Planning is a small token share, so a premium planner is affordable.** The output-heavy roles are the implementer and the reviewers, not the planner ([section 5.2](#52-what-the-18-agent-run-shows)); planning is a small fraction of a run's tokens, so paying frontier rates for planning costs little in absolute terms. But this premium is for **planning**, not implementation: nothing in the LiveBench table beats DeepSeek on the agentic subtask that implementation lives in.

Effort tiering is the **mechanism** by which the implementer's cost falls without a model change; the rate move of [section 4.2](#42-the-same-model-on-a-cheaper-host) is the **lever** that lowers the price of every token that remains.

## 3. Start from the cost structure, not the headline rate

The headline rate is a rate per token. The bill is a rate times a *volume*, and the three volumes in an agentic run are wildly different in size and in price. That is why the rate card alone cannot answer the question.

### 3.1 Three dollars, three token volumes

The measured field breakdown of the `tokenbadger_data_sufficiency` workflow run — the completed-agent sum, priced by the harness at the fitted Kilo card ($0.300 input / $1.200 output / $0.006 cache read per million) — is:

| Line | Measured dollars | Share of cost | Implied tokens | Share of tokens |
| :--- | ---: | ---: | ---: | ---: |
| Uncached input | $0.6155 | 40.7% | 2,051,667 | 5.0% |
| Output | $0.6684 | 44.2% | 557,000 | 1.4% |
| Cache read | $0.2295 | 15.2% | 38,250,000 | 93.6% |
| **Total** | **$1.5134** | **100%** | **40,858,667** | **100%** |

The token counts are **derived** (`estimated`) from the measured dollars at the fitted harness card; the dollars are the measured input. The derivation implies a run-level cache hit rate of **94.9%**, not the 97.4% reported for the account. The discrepancy is stated rather than smoothed over:

- **38M cache-read tokens at $0.006/M is $0.2295** — exactly the measured cache line, and exactly the operator's "about $0.23". That part is internally consistent.
- The **$0.6155 input line implies 2.05M uncached tokens**, which is a 94.9% hit rate. A 97.4% hit rate on the same 38.25M cache reads would put uncached input at 1.02M and the input line at **$0.3063**, giving a total of $1.2042.
- **The conclusion is insensitive to which is right.** At 97.4%, output is 56% of cost and input 25%; at 94.9%, output is 44% and input 41%. Output is the largest or co-largest line either way, and it is the only one whose volume a different model necessarily changes.

> [!WARNING]
> A derived token count from a dollar figure is a reconstruction, not an observation. It is labelled `estimated` here, and it inherits any error in the fitted card. What is not in doubt is the **shape**: the cache-read line is almost all the tokens and a sixth of the money, and the output line is a rounding error of the tokens and nearly half the money.

### 3.2 Why output is the lever

Three structural facts make output the only line worth attacking:

1. **Output is priced 4x the uncached input rate and 200x the cache-read rate** ($1.200 vs $0.300 vs $0.006 per million). It is the most expensive thing per token by a wide margin.
2. **Output volume is unavoidable.** Every turn produces output — reasoning, tool-call arguments, prose. Caching can eliminate a repeated prompt prefix; it cannot eliminate the response. There is no output-side equivalent of the cache hit.
3. **Input is already solved.** The uncached input line looks large only because its rate is 50x the cache-read rate; its *volume* is 5% of the prompt because the other 95% is already cached. There is no further 95% to win there.

A cheaper model changes output volume in both directions, which is why the per-token rate is not the whole story — [section 6](#6-the-trap-cheaper-per-token-more-expensive-per-task) makes that quantitative.

### 3.3 The cache-read rate is the landmine

The cache-read line is only 15% of the bill *at $0.006/M*. Move a candidate's cache-read rate and the same 38.25M tokens become a different bill entirely:

| Cache-read rate | Cost of the 38.25M cache tokens | As share of the baseline total |
| ---: | ---: | ---: |
| $0.006/M (baseline, DeepSeek via Kilo) | $0.2295 | 15% |
| $0.01/M (Gemini 2.5 Flash-Lite) | $0.3825 | 25% |
| $0.03/M (GLM-5.3-Flash, gpt-oss-120b on Kilo) | $1.1475 | 76% |
| $0.14/M (if a host does not cache, read = input) | $5.3550 | 354% |

That last row is the whole trap in one number. A candidate with a **7x cheaper output rate** can be *more expensive per unit of work* than the incumbent, because the cache-read line grows faster than the output line shrinks. This is not hypothetical — it is what `gpt-oss-120b` and `glm-5.3-flash` do in [Table B](#43-the-same-token-mix-priced-at-each-card).

> [!IMPORTANT]
> **The candidate test is not "is the output rate lower than $1.20?"** It is:
> $$
> \text{cost} = M\,p_{\text{in}} + O\,p_{\text{out}} + C\,p_{\text{cache}} + W\,p_{\text{write}}
> $$
> evaluated at **this workload's** $M$, $O$, $C$ and $W$ — not at a synthetic one. A candidate must beat the baseline on the *whole* expression, and a missing cache-read price is not a free cache read.

### 3.4 The spine instantiated: a cheaper output rate that costs more

Holding the measured mix fixed ($M = 2.05\text{M}$, $O = 0.557\text{M}$, $C = 38.25\text{M}$) and pricing each card:

```text
Baseline (Kilo, $0.30 / $1.20 / $0.006)                      $1.5134   100%
Same model, DeepInfra endpoint ($0.14 / $0.42 / $0.0042)     $0.6818    45%
Same model, DeepInfra, if caching is absent (rd = $0.14)     $5.8762   388%
gpt-oss-120b Kilo ($0.03 / $0.17 / $0.03)                    $1.3037    86%
glm-5.3-flash z.ai ($0.15 / $0.50 / $0.03)                   $1.7338   115%
gpt-oss-20b Kilo ($0.018 / $0.09 / —, conservative at input)  $0.7756    51%
```

Two readings, and they are the point of the whole document:

- **Output rate is not the decision.** `glm-5.3-flash` cuts the output rate by 58% and raises the total by 15%. `gpt-oss-120b` cuts it by 86% and barely moves the total. In both cases the cache-read rate eats the saving.
- **The same-model rehost is the clean win.** DeepInfra cuts the output rate by 65%, the input rate by 53% and the cache-read rate by 30% *at the same time*, so nothing offsets anything. It is the only row that improves every line.
- **A missing cache-read price is not a free cache read.** Kilo publishes no `input_cache_read` for `gpt-oss-20b`, so the conservative treatment prices its cache reads at the input rate. That turns the apparent 6% candidate into **51% of baseline**; filling the cell with `0` would have made it the cheapest row in the table on a field nobody published.

## 4. The candidate table

All rates are **USD per 1,000,000 tokens**, read from primary sources or the machine-readable marketplaces on **2026-09-21**. "Output beats $1.20/M?" is the column the question is usually reduced to — and the next section shows why it is necessary but not sufficient. Cells the scout could not verify are marked **unverified** rather than guessed.

### 4.1 Candidate rate cards

| Model | Route | In $/M | Out $/M | Cache read $/M | Cache write $/M | Output beats $1.20/M? | Source |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | :--- |
| deepseek/deepseek-v4.1-flash | **Kilo (baseline)** | 0.300 | 1.200 | 0.006 | 0 (unbilled) | no — ties | Kilo published card (`HT`, validated) |
| deepseek/deepseek-v4.1-flash | OpenRouter / DeepInfra | 0.14 | **0.42** | 0.0042 | unverified | **yes** | OpenRouter |
| deepseek/deepseek-v4.1-flash | OpenRouter / Morph | 0.12 | **0.48** | 0.0036 | unverified | **yes** | OpenRouter |
| deepseek/deepseek-v4.1-flash | DeepSeek first-party off-peak | 0.15 | 0.60 | 0.003 | n/a (miss = write) | **yes** | DeepSeek |
| deepseek/deepseek-v4.1-flash | OpenRouter / DeepSeek pass-through | 0.15 | 0.60 | 0.003 | n/a | **yes** | OpenRouter |
| openai/gpt-oss-20b | Kilo | 0.018 | **0.09** | **unverified** (none listed) | 0 | **yes** | Kilo API |
| openai/gpt-oss-120b | Kilo | 0.03 | **0.17** | 0.03 | 0 | **yes** | Kilo API |
| openai/gpt-oss-120b | Cerebras | 0.35 | 0.75 | not published | not published | **yes** | Cerebras |
| qwen/qwen3.7-flash | Kilo (flat) / OpenRouter <32K | 0.03 | **0.13** | 0.006 | 0.038 | **yes** | Kilo API / OpenRouter |
| qwen/qwen3.7-flash | OpenRouter ≥32K prompt | 0.10 | 0.40 | 0.02 | 0.125 | **yes** | OpenRouter |
| qwen/qwen3.8-flash | Alibaba Model Studio | 0.15 | 0.47 | 0.015 (10% of input) | 0.1875 (125% of input) | **yes** | Alibaba |
| google/gemini-2.5-flash-lite | Google direct | 0.10 | 0.40 | 0.01 | storage $1.00/M-tok-hour | **yes** | Google |
| openai/gpt-5-nano | OpenAI direct | 0.05 | 0.40 | 0.005 | n/a | **yes** | OpenAI |
| z-ai/glm-5.3-flash | z.ai direct | 0.15 | 0.50 | 0.03 | 0 (limited-time free) | **yes** | z.ai |
| z-ai/glm-4.7-flash | OpenRouter / Kilo | 0.0605 | 0.40 | **unverified** (none listed) | 0 | **yes** | OpenRouter |
| z-ai/glm-4.7-flash | z.ai direct | 0 | 0 | — | — | **yes** (free) | z.ai |
| openai/gpt-5.6-luna | OpenAI direct | 0.20 | 1.20 | 0.02 | 0.25 | no — ties, plus billed write | OpenAI |
| minimax/minimax-m3 | Kilo | 0.30 | 1.20 | 0.03 | 0 | no — ties | Kilo API |
| anthropic/claude-haiku-4.5 | Anthropic direct | 1.00 | 5.00 | 0.10 | 1.25 (5m) | no | Anthropic |
| z-ai/glm-5.3 | z.ai direct | 1.40 | 4.40 | 0.26 | 0 | no | z.ai |
| moonshotai/kimi-k2.7-code | Moonshot direct | 0.95 | 4.00 | 0.19 | 0 | no | Moonshot |
| openai/gpt-5.3-codex | OpenAI direct | 1.75 | 14.00 | 0.175 | n/a | no | OpenAI |

**Source legend** (all checked 2026-09-21): Kilo API — [Kilo gateway `/models`](https://api.kilo.ai/api/gateway/models) (the baseline DeepSeek row is the harness price table `HT`, validated against Kilo's published card by recomputation to four decimals — [section 4.2](#42-the-same-model-on-a-cheaper-host); the candidate Kilo rows are marketplace listings `MP`); OpenRouter — [per-endpoint rates for the slug](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) and [OpenRouter `/models`](https://openrouter.ai/api/v1/models); DeepSeek — [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing); Cerebras — [Cerebras pricing](https://www.cerebras.ai/pricing); Alibaba — [Model Studio billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio); Google — [Gemini API pricing](https://ai.google.dev/gemini-api/docs/pricing); OpenAI — [OpenAI pricing](https://platform.openai.com/docs/pricing.md); z.ai — [z.ai pricing](https://docs.z.ai/guides/overview/pricing); Anthropic — [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md); Moonshot — [Moonshot pricing](https://platform.moonshot.ai/docs/pricing/chat).

**Unverified cells, explicitly.** (1) The OpenRouter same-model endpoints advertise per-endpoint caching, but whether a *default, unpinned* route lands on a caching host is unverified — the router load-balances by price across 22 endpoints. (2) `z-ai/glm-4.7-flash` on OpenRouter lists **no cache-read price**, and Kilo lists none for `openai/gpt-oss-20b`; whether reads are free or billed at input is unverified, and the conservative input-rate reading is used below for both. (3) The legacy `deepseek/deepseek-v4-flash` and `-0731` slugs at $0.11–$0.16/M output are excluded: DeepSeek states the model is retired and re-served as V4.1-Flash, so the price may not be obtainable. (4) Cerebras publishes no per-token cache rate; its caching is documented as a latency feature, so no cache discount is assumed. (5) Groq publishes caching as a flat 50% discount with no separate field — a real discount, but not a rate that fits this table. (6) z.ai GLM Coding Plan Pro/Max prices were not extractable; only the $18/month Lite entry point is known. (7) OpenRouter prices `qwen3.7-flash` in tiers: the base rates shown are the <32K tier, and a `min_prompt_tokens: 32000` override applies $0.10/$0.40/$0.02/$0.125 (with a further 256K override), so at the measured agentic prompt sizes the OpenRouter route is the ≥32K tier, not the base one.

### 4.2 The same model on a cheaper host

This is the **first experiment** in the document: the single lowest-risk lever, and a **host** change, not a model change.

Kilo's flat $0.300/$1.200/$0.006 is byte-identical to DeepSeek's **peak** list rate; Kilo charges peak around the clock and passes through no off-peak. That is no longer a fitted inference. Kilo publishes exactly these three rates for `deepseek/deepseek-v4.1-flash` ([gateway `/models`](https://api.kilo.ai/api/gateway/models), read live 2026-09-21), and recomputing `0.30·uncached + 1.20·output + 0.006·cache_read` from the day totals reproduces Kilo's own reported `total_cost` to four decimal places on every one of the ten days whose token mix is consistent with the card — **$60.4771 recomputed against $60.4771 reported**, with no hidden markup. (Kilo's `total_cache_hit_tokens` field is **unpopulated** — 0 on every day, including days with 1.03B input tokens — so it must not be read as "no caching"; the cache-hit share is solved from the rate identity instead and lands at 97.3–97.9% on the recent days, independently confirming the 97.4% measured locally.) The same slug is available on OpenRouter from third-party hosts at (cost column at the run-level mix of [section 3.1](#31-three-dollars-three-token-volumes)):

| Endpoint | In | Out | Cache read | Cost at this mix | % of baseline |
| :--- | ---: | ---: | ---: | ---: | ---: |
| Kilo (baseline) | 0.300 | 1.200 | 0.006 | $1.5134 | 100% |
| OpenRouter / Morph | 0.12 | 0.48 | 0.0036 | $0.6513 | **43%** |
| OpenRouter / DeepInfra | 0.14 | 0.42 | 0.0042 | $0.6818 | **45%** |
| DeepSeek first-party off-peak | 0.15 | 0.60 | 0.003 | $0.7567 | 50% |
| OpenRouter / DeepSeek pass-through | 0.15 | 0.60 | 0.003 | $0.7567 | 50% |

**Priced on the operator's measured workload and after purchase tax, the move is worth 36–55%.** The measured DeepSeek-consistent history (ten days, from the Kilo API) is **134.0M uncached input, 10.39M output and 1,300.7M cache read**, whose Kilo cost totals **$60.4771**. Recomputed at each route and then taxed at that route's purchase fee:

| Route | Raw cost | Purchase tax | Net saving vs Kilo |
| :--- | ---: | ---: | ---: |
| Kilo (published card, = DeepSeek peak 24/7) | $60.48 | — | — |
| DeepSeek direct, all off-peak | $30.24 | +6% VAT | $28.43 (47%) |
| DeepSeek direct, realistic 79/21 peak blend | $36.59 | +6% VAT | $21.69 (36%) |
| DeepSeek direct, all peak | $60.48 | +6% VAT | −$3.63 (worse) |
| OpenRouter, DeepSeek endpoint | $30.24 | +5.5% | $28.58 (47%) |
| OpenRouter, DeepInfra | $28.59 | +5.5% | $30.32 (50%) |
| OpenRouter, Morph (cheapest) | $25.75 | +5.5% | $33.31 (55%) |

DeepSeek direct prices are verbatim from [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing): input cache hit $0.003/$0.006, cache miss $0.15/$0.30, output $0.60/$1.20 per million, off-peak/peak, where "off-peak rates are half of the peak rates" and peak is 01:00–04:00 and 06:00–10:00 UTC Monday–Friday — 35 of 168 hours, or **21% peak / 79% off-peak**, overnight in US Eastern. The **6% VAT** is operator-supplied: viewed directly in the operator's own browser on the DeepSeek top-up page, which reads "Total excluding tax $10.00 + VAT (6%) $0.60", so DeepSeek list prices exclude a 6% charge on the top-up amount. The OpenRouter **5.5%** is the published card credit-purchase fee ([OpenRouter docs](https://openrouter.ai/docs), read 2026-09-21; a $0.80 minimum fee, not a $5 minimum purchase, and $25,000 is a monthly BYOK allowance, not a per-transaction maximum — an earlier repo row saying otherwise was wrong and is corrected). **OpenRouter beats DeepSeek direct after tax** because DeepSeek's 6% VAT exceeds OpenRouter's 5.5% fee *and* OpenRouter carries no peak surcharge, so it needs no Chinese holiday calendar; DeepSeek direct only wins if every token is off-peak and the VAT is recoverable.

The same-model rehost improves **all three** lines at once, so it cannot be undermined by the cache trap. Its risks are operational, not qualitative, and they are the reason it must be measured rather than assumed:

- **Pin the endpoint.** OpenRouter load-balances across the 22 endpoints for this slug by default, and prompt caches live **per provider**. Pinning is **per-request**, in the request body's `provider` object — not an account or web-profile setting (the OpenRouter web "preferred vendor selections" affects only the chat UI). pi exposes it as `openRouterRouting` under a model override compat block and sends the object as-is (`providers.openrouter.modelOverrides."<model>".compat.openRouterRouting`, per pi's own `docs/models.md`, read in this jail 2026-09-21). pi also carries two cache-locality knobs: `sendSessionAffinityHeaders` / `sessionAffinityFormat: "openrouter"` (sends `x-session-id`) and `promptCache { short, long }`, which states the backing cache lifetime in seconds — a host with no value for the tier a request used is never warmed, so a new host needs a `promptCache` value once its real cache lifetime is known.
- **Re-measure the cache hit rate on the pinned host.** This is the whole ballgame. At 97.3% hits the input line for this workload is about **$10**; at 50% it is about **$110**, which inverts the saving. Cache-read rates also vary 10x across endpoints ($0.003 to $0.04/M), worth **$3.90 versus $52** on 1,300M cache-read tokens alone. Pinning and a cache-affinity signal are a **precondition** of the saving, not an optimisation.
- **If the project ever calls DeepSeek directly, update the model id.** DeepSeek dropped the version on **2026-09-10**, so the id is now `deepseek-flash` (V4 Flash and V4 Flash Vision Exp retired the same day); config using `deepseek-v4.1-flash` against DeepSeek direct would fail.

[OQ-8](../reference/usage-ledger.md#why-its-this-way) in the usage-ledger reference holds the migration decision; this document supplies the structural argument for running the measurement first.

### 4.3 The same token mix priced at each card

Holding the measured mix fixed, so the comparison is like-for-like on tokens and differs only in rates:

| Route | Cost at this mix | % of baseline | Why it lands there |
| :--- | ---: | ---: | :--- |
| qwen3.7-flash, Kilo (flat) | $0.3635 | 24% | output $0.13 with cache read **equal** to baseline |
| gpt-5-nano, OpenAI | $0.5166 | 34% | output $0.40, cache read $0.005 |
| same model, Morph | $0.6513 | 43% | the rehost — every line improves |
| same model, DeepInfra | $0.6818 | 45% | the rehost — every line improves |
| DeepSeek first-party off-peak | $0.7567 | 50% | half the time-of-day, same cache economics |
| gpt-oss-20b, Kilo (no cache price, conservative) | $0.7756 | 51% | output $0.09 but no cache-read price published — conservative at the input rate |
| gemini-2.5-flash-lite | $0.8105 | 54% | output $0.40, cache read $0.01 |
| qwen3.8-flash, Alibaba | $1.1433 | 76% | output $0.47 and a cache read 2.5x baseline ($0.015) |
| qwen3.7-flash, OpenRouter (≥32K tier) | $1.1930 | 79% | the long-context override raises cache read to $0.02 |
| **gpt-oss-120b, Kilo** | **$1.3037** | **86%** | output 7x cheaper, cache read 5x dearer — barely wins |
| **glm-5.3-flash, z.ai** | **$1.7338** | **115%** | output <half, cache read 5x dearer — **loses** |
| glm-4.7-flash, OpenRouter (no cache price, conservative) | $2.6611 **unverified** | 176% | uncached prompt at $0.0605 — the trap |
| gpt-5.6-luna, OpenAI | $1.8437 | 122% | output ties, and the cache write is billed |
| minimax-m3, Kilo | $2.4314 | 161% | output ties, cache read 5x |
| Cerebras gpt-oss-120b (no cache rate, conservative) | $14.5233 | 960% | a throughput play, not a cost play |
| claude-haiku-4.5 | $8.6617 | 572% | the comparator, not a candidate |

> [!WARNING]
> These are **shadow costs at a held token mix**, not predictions. A different model would emit a different number of output tokens and generate a different cache pattern, so the table answers "what would this workload have cost at that card" and *not* "what will this model cost". The turn-count question is [section 6](#6-the-trap-cheaper-per-token-more-expensive-per-task).

## 5. Per-task-class routing: where the model-choice money is

This is the **second lever**. The benchmark answer ([section 2](#2-the-benchmark-answer-there-is-no-cheaper-implementer)) rules out a model swap for the implementer, so the remaining model-choice money is in routing the roles that have an independent check. A run is not one task. It is a set of agents with different jobs, and the jobs differ in exactly the two properties that decide routability: **how output-bound they are**, and **whether a cheaper output can be checked**.

### 5.1 The five task classes inside a run

| Task class | Token shape | Judgment content | Routable to a cheaper model? |
| :--- | :--- | :--- | :--- |
| **Read-heavy reconnaissance** (scouts) | huge input, large output (the report) | medium — selection and framing | **partly**, only behind a verification step; a wrong scout poisons everything downstream |
| **Review and verification** | large input, large output | **highest** — the output *is* the judgment | **no** — a cheaper reviewer that misses a defect is worse than no reviewer |
| **Summarisation** | large input, short output | low — compression, not decision | **yes** — the best routing target: output-bound, cache-friendly, checkable against the source |
| **Mechanical edits** | medium input, medium output | low — the change is specified | **yes**, with a compile/test gate as the verifier |
| **Reasoning-critical path** (design, debugging, architecture) | long context, long output, many turns | highest | **no** — this is the work the model is chosen for |

The classes split cleanly into two groups. Summarisation and mechanical edits are **verifiable**: a human or a test can say whether the output was right, cheaply and independently. Reconnaissance, review and the reasoning path are **unverifiable at the margin** — checking the output costs nearly as much as producing it, which is the definition of a task that should not be routed to a weaker model.

### 5.2 What the 18-agent run shows

The measured workflow run — **roughly $1.6 across 18 agents**, of which **$1.5134 is the 14 completed agents** whose field breakdown is [section 3.1](#31-three-dollars-three-token-volumes) and about **$0.12 is the four interrupted scouts** that a jail restart killed and re-ran — is the evidence for routing by role rather than by model:

- **Scouts and reviewers were among the costliest agents.** Both are large-output roles, which is the cost structure of [section 3](#3-start-from-the-cost-structure-not-the-headline-rate) reappearing at agent grain: the roles that write the most cost the most.
- **But they are the two least routable roles.** Scouts and reviewers are precisely the ones whose output is judgment. A cheaper model on the reviewers is not a saving; it is a quality cut with a price tag.
- **The saving is therefore bounded by the cheap roles' share.** If summarisation and mechanical edits are 20–40% of a run's cost, routing them to `qwen3.7-flash`-on-Kilo pricing (24% of baseline) yields roughly **15–30% off the run**; the expensive roles stay on the model that works. Routing the *whole* run to a cheap model would save more on paper and cost more in practice, because it is the reviewers and the reasoning path that fail first.

### 5.3 Routing by role, not a global swap

> [!IMPORTANT]
> **A global model swap and role routing are different experiments with different risk — and the benchmark has already ruled the global swap out.** A global swap for the implementer would trade the quality of the reasoning-critical path — the one thing the operator says works well — for a rate cut that the benchmark says does not exist: there is no cheaper model that is not also worse ([section 2](#2-the-benchmark-answer-there-is-no-cheaper-implementer)). Role routing trades only the quality of tasks that have an independent check. It is the **second** experiment, after the rate/host move of [section 4.2](#42-the-same-model-on-a-cheaper-host), with effort tiering ([section 2.1](#21-the-lever-the-benchmark-points-to-effort-tiering-not-a-model-swap)) as the mechanism. The measured run says the money is concentrated in the output-heavy roles, which is exactly why the safe roles are worth routing and the expensive ones are not.

The routing candidate must be chosen on the whole expression, not on output, **and on the card, not just the slug**. `qwen3.7-flash` on **Kilo's flat card** ($0.03/$0.13/$0.006) and `gemini-2.5-flash-lite` ($0.10/$0.40/$0.01) are genuinely-cheap-output models whose **cache-read rate is at or near the baseline's**; Kilo's `qwen3.7-flash` card is the stand-out because its cache read is *exactly* $0.006. OpenRouter's listing of the same slug is a **different card**: above 32K prompt tokens it applies a long-context override ($0.10/$0.40/$0.02/$0.125) that prices the measured mix at **$1.1930 — 79% of baseline, not 24%** — so the OpenRouter route is not a cheap-output candidate at agentic prompt sizes. `glm-5.3-flash` and `gpt-oss-120b`, the two most obvious "cheap output" picks, are excluded by [Table B](#43-the-same-token-mix-priced-at-each-card) precisely because their cache-read rate makes them a loss or a wash.

**The single highest-value routing experiment — the second experiment overall — named.** Route the **summarisation role alone** — not scouts, not reviewers, not the reasoning path — to `qwen3.7-flash` **on Kilo's flat card**, with the same system prompt and tool definitions so the prompt prefix and therefore the cache hit rate are held as constant as the harness allows. Score it on **cost per completed task**, with **turn count** and **tool failure rate** reported beside it. The reasons this is the right first *routing* experiment: summarisation is the lowest-judgment, most output-bound, most verifiable class; the Kilo card's cache-read rate equals the baseline's so the trap cannot fire; and if it fails, the failure is contained to the role that is cheapest to check. The **prerequisite** is the pinned same-model rehost of [section 4.2](#42-the-same-model-on-a-cheaper-host): measure `h` on the pinned OpenRouter host first, because if the hit rate collapses there, it will collapse for any routing candidate placed on that host. The rehost is the **first** experiment and the safer, larger single lever (36–55% at zero quality risk); routing is second; and effort tiering ([section 2.1](#21-the-lever-the-benchmark-points-to-effort-tiering-not-a-model-swap)) is the mechanism that compounds with both by shrinking the output line.

## 6. The trap: cheaper per token, more expensive per task

A rate is per token. A task is a number of turns, and each turn re-sends context (more cache reads) and emits output. A cheaper model that needs more turns can cost more per task than an expensive one that needs fewer. This is the single most likely way a routing experiment produces a fake saving.

### 6.1 Turn inflation

Holding the per-turn token shape fixed and scaling turns, the cheaper card loses its advantage quickly:

```text
gpt-oss-120b Kilo, output $0.17/M:
  1.0x turns   $1.3037   86% of baseline
  1.5x turns   $1.9248  127%   <- already worse
  2.0x turns   $2.5459  168%
  3.0x turns   $3.7881  250%

same model, DeepInfra rehost, output $0.42/M:
  1.0x turns   $0.6818   45% of baseline
  1.5x turns   $0.8791   58%
  2.0x turns   $1.0764   71%
  3.0x turns   $1.4710   97%   <- still at par after 3x the turns
```

The rehost survives a 3x turn penalty and still ties the baseline; `gpt-oss-120b` on Kilo is *already worse at 1.5x turns*. The same arithmetic applies to retries and to human correction: every extra turn is more cache reads and more output, and it is charged at the candidate's cache-read rate.

### 6.2 The metric that settles it

The per-token table cannot settle routing. **Cost per completed task** can, and it is the metric this document proposes:

$$
\text{cost per completed task} = \frac{\sum \text{cost of the events in a task}}{\#\text{tasks with a recorded human verdict of success}}
$$

The numerator is the ledger's existing shadow or actual cost summed over the task's events. The denominator is the **recorded human verdict** — the project's 2026-09-21 ruling captures quality as a recorded verdict and **explicitly rejects rework and correction as derived quality metrics**, because the operator vibe-codes and the signal is not recoverable. So the denominator is a verdict, not a reconstruction.

Two mechanical efficiency signals, already established, are reported **beside** cost per completed task rather than folded into it:

- **Turn count per task** — the direct measure of the inflation in [section 6.1](#61-turn-inflation). More turns per completed task is the mechanism by which a cheaper rate becomes a dearer task.
- **Tool failure rate** — the share of tool calls that error or are retried. A cheaper model that cannot drive tools reliably raises this, and every retry is another billed turn.

A routing experiment is only a win if **cost per completed task falls** while **turn count and tool failure rate do not rise materially**. A lower blended $/token with a higher cost per completed task is a loss wearing a discount.

## 7. Already-paid capacity is a different kind of saving

A z.ai key and a Cerebras key are configured in this jail ([environment.md](../reference/environment.md)), and GLM and Qwen already appear in the corpus. This is real money already committed, and it is a genuinely different lever from a cheaper rate.

### 7.1 z.ai

GLM is a substantial family in the corpus (thousands of responses across several repos) and the z.ai key is configured. But the regime is undetermined, and **the regime decides whether GLM is a saving or a loss**:

- **If the z.ai key is a metered API key**, GLM-5.3-Flash at $0.15/$0.50/$0.03 costs **$1.7338 at this mix — 15% more than the baseline**, because its cache-read rate is 5x. "I already have the key" is not evidence of saving; at this token mix it is evidence of the opposite.
- **If the z.ai key is a GLM Coding Plan subscription** (documented from **$18/month**), GLM usage is a *subscription* regime: `cost_actual = null` by construction, and the marginal cost of GLM work is zero until the plan's 5-hour/weekly credit limits bind. Then routing to GLM is not a cheaper rate at all — it is using capacity already paid for.

**Operator decision, 2026-09-21: GLM is being dropped when the z.ai subscription lapses on the 30th.** The reason is decisive and independent of the regime question: GLM is **slow**, and at this token mix it is **not cheaper**. The metered card for `glm-5.3-flash` prices this mix at **$1.7338 — 15% above baseline** — and LiveBench's GLM-5.3 scores 60.9 on Agentic Coding at $0.450 per successful task against DeepSeek's 77.3 at $0.029 ([section 2](#2-the-benchmark-answer-there-is-no-cheaper-implementer)). Slowness plus no price advantage is a drop, not a routing candidate; the regime question below is recorded for completeness rather than as a pending decision.

The two readings point in opposite directions, and the corpus does not settle which applies — but the operator decision above makes the question moot for routing. It remains worth resolving for accounting completeness: one look at the z.ai account's plan, or one metered GLM request against the console's credit consumption.

### 7.2 Cerebras

The Cerebras key is configured with a documented **$5 free credit** on the self-serve tier. Cerebras publishes exactly two public models: `gpt-oss-120b` at $0.35/$0.75 and `qwen3.8-27b` at $0.99/$1.49. Both have output rates that beat $1.20/M, and **both fail the whole-expression test at this cache mix** — `gpt-oss-120b` at $14.52 (960%) conservatively, because no cache rate is published. Cerebras's real advantage is throughput: roughly **3,000 tokens/second** for `gpt-oss-120b` (**secondary** — a vendor claim on [Cerebras's pricing page](https://www.cerebras.ai/pricing), checked 2026-09-21), an order of magnitude above typical serving. That is a **latency** lever, not a cost lever, and it should be reported as one. The $5 credit is capacity already paid for, but only for as long as it lasts.

### 7.3 Qwen

Qwen already appears in the corpus twice: as `qwen3.8-27b` in Claude transcripts (1,158 records, undetermined whether local or metered) and as `local/qwen3.8-27b` in pi (provider `local`, cost 0). Qwen as a **service** is not cheaper — Alibaba lists `qwen3.8-27b` at $0.50/$3.00, Groq at $0.80/$4.00, Cerebras at $0.99/$1.49, all above the baseline on output. Qwen **locally** is a different thing: if it is self-hosted, its marginal token cost is zero but its hardware cost is sunk, which is exactly the already-paid-capacity category. The one Qwen slug that is a genuine cheap-rate candidate is `qwen3.7-flash` at $0.03/$0.13/$0.006 on Kilo's flat card (OpenRouter's ≥32K tier is dearer) — a different model from the one in the corpus.

### 7.4 Do not conflate the two

> [!IMPORTANT]
> **A cheaper rate and already-paid capacity are not the same saving, and reporting them as one number is a defect.** A cheaper rate lowers the cost of work you would do anyway, on every token, and it is comparable across candidates. Already-paid capacity lowers the *average* cost by spreading a fixed cost over more usage; its marginal cost is zero, and it only counts as a saving **where it displaces metered spend**. In the ledger's vocabulary the two land differently: a cheaper rate changes `cost_shadow` for the same events, while already-paid capacity makes `cost_actual = null` with `cost_actual_state = none_by_regime` — a null, never a zero. An aggregate that adds a subscription's zero marginal cost to a metered rate cut and reports one "saving" has coalesced a null into a zero, which is the exact failure the ledger's fidelity rules exist to prevent.

## 8. What would change this conclusion

Each item is a measurement that would move the verdict, stated so a later round can falsify the conclusion rather than re-argue it.

1. **The pinned OpenRouter endpoint does not deliver the measured cache hit rate.** If the same-model rehost lands at 50% cache hits instead of 95%, the rehost saving collapses and can invert — the same trap that kills `glm-5.3-flash`. This is the highest-value thing to measure, and it is why the rehost experiment must measure `h` on the new host, not assume it.
2. **The workload's cache hit rate is materially below 94.9–97.4% on the current path.** Lower `h` raises the uncached input line, making cheap-input candidates more attractive and cheap-cache-read candidates less so.
3. **A cheap-output model completes the same tasks in the same number of turns and passes the recorded human verdict.** If `qwen3.7-flash`-class models do this on summarisation and mechanical edits, role routing expands to more roles and the run-level saving grows toward the cheap-share fraction.
4. **The same model needs more turns, or the tool failure rate rises.** Then cost per completed task rises even though the rate fell, and the routing candidate is rejected — this is the trap of [section 6](#6-the-trap-cheaper-per-token-more-expensive-per-task) firing in practice.
5. **Kilo turns out to pass through DeepSeek off-peak.** *Settled negative, 2026-09-21.* Kilo's published card equals DeepSeek's **peak** rate and the recomputation reproduces Kilo's reported totals to four decimals, so no off-peak pass-through is in effect on the days sampled. The baseline stays at $1.20/M output.
6. **The z.ai key is a GLM Coding Plan subscription, not a metered key.** *Superseded by the operator decision, 2026-09-21:* GLM is being dropped when the subscription lapses on the 30th because it is slow and not cheaper, so the regime question no longer changes the routing calculus ([section 7.1](#71-zai)).
7. **A frontier-class model arrives below ~$0.30/M output with prompt caching and comparable quality.** That would make waiting a strategy instead of a deferral. Nothing on the 2026-09-21 rate cards suggests it is near: the frontier sits at $5–$50/M output.
8. **The token mix shifts** — more reasoning tokens, longer outputs, or a lower cache hit rate — which grows the output line further and strengthens the case for the output-rate lever while leaving the cache-read landmine in place.
9. **A candidate's cache-read price turns out to be absent rather than zero.** Any "free cache read" cell that is actually "no price published" (as `glm-4.7-flash` on OpenRouter may be) is billed at input in the conservative case, which turns an apparent 24% candidate into a 176% trap.
10. **A model beats DeepSeek on this operator's tasks without beating it on LiveBench Agentic Coding.** LiveBench is a public benchmark, not this workload; a model that scores lower there could still win on the specific implementation tasks here, measured as cost per completed task. The benchmark rules out the *plausible* cheaper candidates; it does not prove the operator's task distribution is identical.
11. **Effort tiering does not reduce output tokens, or lower effort breaks the implementer's verdict.** If the harness cannot dial reasoning effort per role, or if a lower effort tier raises turn count or tool failure rate enough to offset the output saving, the mechanism fails and the implementer's cost is rate-only.
12. **The LiveBench cost column diverges from this operator's mix.** The cost column is LiveBench's own price card, not this bill; a candidate's ranking could differ under a ~97% cache hit rate and this output-to-input ratio, so the ordering is corroborating evidence, not a substitute for cost per completed task here.

## 9. Fast-moving — verify before building

Re-read these before acting on any number above; each is a point-in-time rate or an unverified cell.

- **LiveBench's leaderboard and cost column.** Read live 2026-09-21; rankings, effort tiers and the cost card move, and the cost column is LiveBench's own price card, not this bill.
- **OpenRouter's cheap same-model endpoints.** 22 endpoints existed on 2026-09-21; the roster and the per-endpoint cache behaviour move. Pin the endpoint and re-read the card.
- **Whether an unpinned OpenRouter route caches at all.** The router load-balances by price across endpoints with differing cache support; the cheap rows are only cheap if the routed host caches.
- **Kilo's flat vs DeepSeek off-peak.** *Settled negative on the days sampled (2026-09-21):* Kilo's published card equals DeepSeek's peak rate and the recomputation reproduces Kilo's reported totals to four decimals, so no off-peak pass-through is in effect. Re-check only if Kilo changes its card.
- **DeepSeek's model id.** Renamed to `deepseek-flash` on 2026-09-10 (the version was dropped); config pinned to `deepseek-v4.1-flash` against DeepSeek direct would fail.
- **z.ai's regime and cache terms.** GLM is being dropped when the subscription lapses on the 30th (slow, not cheaper); GLM-5.3-Flash's zero cache-write is explicitly "limited-time free"; the GLM Coding Plan Pro/Max prices and the plan actually attached to this key are unknown.
- **Cerebras's cache pricing.** Caching is documented; a per-token cache rate is not. Do not assume a discount.
- **Groq's cache discount.** Documented as a flat 50% on cached input with no separate field, which does not fit a four-field rate card.
- **Google's cache-write model.** Gemini bills cache as *storage* at $1.00/M-token-hour, which is a different unit from a per-token write price — a schema trap for any flat rate table.
- **The frontier prices themselves.** Claude Opus 5 ($25/M), Fable 5 ($50/M), `gpt-5.3-codex` ($14/M) and Kimi k3 ($15/M) are 2026-09-21 values; the cheap end is not converging toward the baseline.
- **Model usability through this harness.** No candidate here was verified as tool-calling, streaming or context-compatible with pi/Kilo; only its advertised rate was read.

## Sources

- [LiveBench](https://livebench.ai/) — the Agentic Coding and cost-per-successful-task leaderboard read live 2026-09-21 via headless Chrome; the cost column is LiveBench's own relative price card, not this operator's bill.
- [Kilo gateway `/models` API](https://api.kilo.ai/api/gateway/models) — the baseline card ($0.300 / $1.200 / $0.006), validated by recomputation against Kilo's own reported day totals, and the cheap `gpt-oss` rows; read live 2026-09-21.
- [Kilo usage API](https://api.kilo.ai/api/profile/usage) (`period=all`) — provider-reported per-day `total_cost`, request counts and token fields; account-day grain, read live 2026-09-21. Its `total_cache_hit_tokens` field is unpopulated and must not be read as "no caching".
- pi's own `docs/models.md` (read in this jail 2026-09-21) — the `openRouterRouting` compat key and the `sendSessionAffinityHeaders` / `promptCache` cache-locality knobs.
- [Kilo usage and billing](https://kilo.ai/docs/gateway/usage-and-billing) and [pricing FAQ](https://kilo.ai/pricing) — per-request `cost_microdollars`, automatic caching, the 5% credit-purchase fee and the operator's unverified $20 = $20 experience.
- [OpenRouter per-endpoint rates](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) and [`/models`](https://openrouter.ai/api/v1/models) — the same-model cheaper hosts, per-endpoint cache terms, and the 22-endpoint roster.
- [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) and [KV cache](https://api-docs.deepseek.com/guides/kv_cache) — peak/off-peak columns, the peak UTC windows, and implicit prefix caching (a miss is the write).
- [z.ai pricing](https://docs.z.ai/guides/overview/pricing) and [GLM Coding Plan](https://docs.z.ai/devpack/overview) — GLM rates, the "limited-time free" cache storage, and the $18/month subscription entry point.
- [Alibaba Model Studio billing](https://www.alibabacloud.com/help/en/model-studio/billing-for-model-studio) — Qwen rates and the 125%-of-input cache-write rule.
- [Google Gemini API pricing](https://ai.google.dev/gemini-api/docs/pricing) — Flash-Lite rates and the per-token-hour cache-storage model.
- [OpenAI pricing](https://platform.openai.com/docs/pricing.md) — nano and luna rates, the billed cache write on luna, and the codex-tier comparators.
- [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing.md) — Haiku/Opus/Fable comparators and the 1.25x/2x cache-write rule.
- [Cerebras pricing](https://www.cerebras.ai/pricing) and [prompt caching](https://inference-docs.cerebras.ai/capabilities/prompt-caching) — the two public models, throughput, and the absence of a published cache rate.
- [Moonshot pricing](https://platform.moonshot.ai/docs/pricing/chat) — the Kimi comparators, none of which beat the baseline on output.
- [provider-cost-comparison.md](./provider-cost-comparison.md) — the Kilo-vs-OpenRouter comparison on the same model, and the cache-hit-rate sensitivity this document's spine depends on.
- [data-sufficiency.md](./data-sufficiency.md) — what the corpus can price, the coverage matrix, and the account-day reconciliation limits.
- [provider-billing-apis.md](./provider-billing-apis.md) and [OQ-R1](./provider-billing-apis.md#OQ-R1) — which provider exposes dollars, and the credential-provisioning decision.
- [usage-ledger.md](../reference/usage-ledger.md) and [OQ-8](../reference/usage-ledger.md#why-its-this-way) — the fidelity / actual-vs-shadow / regime vocabulary, and the migration decision this evidence feeds.
- [environment.md](../reference/environment.md) — the configured keys (`KILO_API_KEY`, `ZAI_API_KEY`, `CEREBRAS_API_KEY`) and the billing regimes present in the jail.
- [corpus-inventory.md](../reference/corpus-inventory.md) — the GLM and Qwen presence in the corpus that the already-paid-capacity section rests on.
- [kilo-pricing-handoff.md](./kilo-pricing-handoff.md) — the measured 24-hour token counts and the provenance of the fitted card.
