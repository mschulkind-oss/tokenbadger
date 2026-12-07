---
title: "How to measure the capacity of a subscription that does not publish one"
author: "pi (write-capacity)"
date: 2026-09-21
status: in-review
tags: [research, rate-limits, quota, capacity, measurement, subscription, llm-usage]
summary: "A measurement protocol, not a documentation summary: what each provider publishes and withholds about allowance windows, the full method for measuring a window's capacity from provider state or from a wall, the arithmetic and its error bars, the cheapest retrospective evidence already in the corpus, a designed experiment for whether cache reads consume quota, and the confounds that limit every result to one account and tier."
vantage:
  status-chip: true
---

# How to measure the capacity of a subscription that does not publish one

**Status:** CURRENT protocol, written **2026-09-21**. This document is a *method*, not a result. Every capacity number it could produce is marked `unmeasured` until someone runs the method and records the evidence. Provider documentation claims were read by the limits and rate-card scouts on 2026-09-21 and are cited with that check date; corpus facts were measured in this environment on the same date and are labelled so.

**Why.** The user exhausts quota, so the quantity of interest is **capacity** — how much work one window holds — and not **utilization** — how much of it has been used. Utilization is the number the provider shows; capacity is the number nobody publishes. Providers are not upfront about it, so the only route is to measure it. This protocol says exactly how, with the honesty rules the ledger already enforces: a number nobody measured stays `unmeasured`; an inference is labelled an inference; a bound is labelled a bound.

**Reads with:** [usage-ledger](../reference/usage-ledger.md) (the fidelity / actual-vs-shadow / coverage vocabulary this doc extends), [corpus-inventory](../reference/corpus-inventory.md) (raw store shapes and the rate-limit fields), [data-sufficiency](./data-sufficiency.md) (what the corpus can and cannot answer, and the one store that carries window state), [provider-billing-apis](./provider-billing-apis.md) (what each provider exposes programmatically), [environment](../reference/environment.md) (credential topology and the wire-bridge), and [prior-art](./prior-art.md) (the quota-monitor ecosystem and why it reads percentages, not tokens).

**Regime reminder.** A **metered** credential (z.ai API, DeepSeek via Kilo, Cerebras) has no window at all; its constraint is a credit balance and its "capacity" is `balance / rate`, a budget question, not a measurement. A **marketplace** credential (Kilo, OpenRouter) is the same. Capacity measurement applies to **subscription** credentials, where a flat fee buys a bounded window and the window's size is unpublished. One provider — z.ai's GLM Coding Plan — is a subscription with documented window shapes and a documented credit formula, so it sits between the two.

> [!IMPORTANT]
> **The measurement is meaningful because the user hits walls.** A wall is a natural experiment that runs the window to its ceiling for free. The protocol below turns wall events and (where they exist) provider window-state snapshots into a capacity number with an explicit bound and an explicit workload mix. It never turns an assumption into a measurement.

---

## 1. What the providers publish, and what they withhold

This section is the starting point, not the answer. Every cell is **documented** on the provider's own pages (checked 2026-09-21) unless marked otherwise. The one published capacity is Copilot's, and it is published in the provider's own unit (AI credits), not tokens.

| Provider (plan) | Window shape | Metered basis | Model / field weighting | Cache treatment | Capacity published? |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Claude** Pro / Max | Rolling 5-hour *session* window plus a per-account weekly window "across all models"; at least one model-scoped weekly pool (Opus vs all other models). Max 5x / 20x scale the per-session allowance by 5x / 20x of Pro's. ([Pro](https://support.claude.com/en/articles/8325606-what-is-the-pro-plan), [Max](https://support.claude.com/en/articles/11049741-what-is-the-max-plan), [usage limits](https://support.claude.com/en/articles/11647753-understanding-usage-and-length-limits), checked 2026-09-21) | Anthropic does not call it token-, request- or premium-request-based. It describes consumption as a function of "message length … length of files … length of your current conversation, and the model or feature you use", plus effort. ([usage limits](https://support.claude.com/en/articles/11647753-understanding-usage-and-length-limits), checked 2026-09-21) | Model-family pools exist (Opus-only weekly pool); per-token weights are **not published**. API list prices — 1.25x / 2x cache write, 0.1x cache read — are the only published ratio and are not stated to equal the subscription weights. ([pricing](https://platform.claude.com/docs/en/about-claude/pricing), checked 2026-09-21) | Subscription cache weight **not published**. claude.ai chat says cached project content "doesn't count against your limits when reused"; Claude Code `/usage` flags "long context or cache misses". ([best practices](https://support.claude.com/en/articles/9797557-usage-limit-best-practices), [costs](https://code.claude.com/docs/en/costs), checked 2026-09-21) | **No** — a percentage with no denominator; the user complaint [anthropics/claude-code#28848](https://github.com/anthropics/claude-code/issues/28848) states exactly that. |
| **ChatGPT / Codex** Plus / Pro / Business | 5-hour window with per-model *message* ranges per plan; "weekly limits may also apply" with no numbers; local and cloud share one allowance. ([pricing](https://learn.chatgpt.com/docs/pricing), checked 2026-09-21) | Message ranges (estimates, explicitly "not fixed limits"). Credit-based plans publish a **credits per 1M tokens** rate card. ([rate card](https://help.openai.com/en/articles/11481834-chatgpt-rate-card-business-enterpriseedu-credit-based-pricing), checked 2026-09-21) | Per-model rate card on credit plans; multipliers (Fast 2.5x, image generation 3–5x, voice $0.05/min). Included Plus/Pro allowance weighting **not published**. | Published rate card: cached input = **10% of input**, **no separate cache-write line**. | **No** for the included Plus/Pro allowance. The token→percent conversion is explicitly unpublished; the client receives only a percentage and a reset. |
| **GitHub Copilot** Pro / Pro+ / Max / Business / Enterprise | Monthly **AI-credit** allowance: Pro 1,500, Pro+ 7,000, Max 20,000; Business 1,900/seat and Enterprise 3,900/seat, pooled at the billing entity; reset 00:00:00 UTC on the 1st. ([individual billing](https://docs.github.com/en/copilot/concepts/billing-and-usage/individuals/billing), [plans](https://docs.github.com/en/copilot/get-started/plans), checked 2026-09-21) | Token-priced: 1 AI credit = $0.01; per-model **input / cached input / cache write / output** rate card, with long-context tiers. ([models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing), checked 2026-09-21) | Per-model rates, long-context tiers above ~200K/272K input, 10% discount for auto model selection. | **Published**, and the only one entirely so: cache reads and cache writes are both billed; on GPT-5.6/6 and all Anthropic models cached input = 10% of input; cache write is a separate published line. | **Yes, in credits** — the allowance is published and rates are published, so a credit capacity is computable for a given mix. Per-interaction tokens/credits are still not published. |
| **Google Antigravity** (AI Pro / Ultra) | 5-hour refresh plus a weekly limit for AI Pro/Ultra; non-paid plans weekly only; **two independent pools** ("Gemini models" and "Claude and GPT models"), each with weekly and five-hour remaining. ([plans](https://antigravity.google/docs/plans), [models](https://antigravity.google/docs/models), checked 2026-09-21) | Quota **fractions**, never tokens: consumption is "correlated with the amount of work done by the agent, which can differ from prompt to prompt". Overage billed as AI credits at Gemini Enterprise Agent Platform prices. | Not published. | Not published. | **No** — percentages and reset times only. |
| **z.ai GLM Coding Plan** (Lite / Pro / Max; Team Plan ≥2 seats) | Both a **5-hour** and a **weekly** credit limit per tier. ([devpack](https://docs.z.ai/devpack/overview), [team plan](https://docs.z.ai/devpack/teamplan), checked 2026-09-21) | Credit formula documented in-console: (input × input multiplier + cached input × cached multiplier + output × output multiplier) / 10,000, off-peak 50%. ([team plan](https://docs.z.ai/devpack/teamplan), checked 2026-09-21) | Per-token-type multipliers. | Cached-input multiplier exists and is published in the formula. | **Partially** — the formula is published, the per-plan window budget is not. Pro/Max prices were not renderable and are `unverified`. |
| **Kilo** (metered marketplace) | No window; per-request `cost_microdollars`; free models capped at 200 requests/hour/IP. ([rate limits and costs](https://kilo.ai/docs/getting-started/rate-limits-and-costs), checked 2026-09-21) | Tokens × published per-model rates, pass-through with no inference markup. | Per-model list rates. | Per-model cache-read and cache-write rates; for DeepSeek implicit prefix caching makes a miss the write. | **N/A** — no window; "capacity" is `balance / rate`. |
| **OpenRouter** (prepaid marketplace) | No subscription window; per-key daily/weekly/monthly USD via `GET /api/v1/key`. | Tokens × per-endpoint list price. | Per-endpoint rates. | Per-endpoint; not uniform. | **N/A** — prepaid credits. |

**The common withheld primitive.** Across all five subscription providers the withheld quantity is the same: **the capacity of the window and the weighting function that maps a request to a fraction of it.** Where a community has recovered it, it was from a state or header channel the vendor does not document — Claude's `anthropic-ratelimit-unified-*` response headers ([claude-meter](https://github.com/abhishekray07/claude-meter), [claudecodecamp](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits), both community, checked 2026-09-21), Codex's local `rate_limits` telemetry, or a decoded local database (Antigravity). Everything in [§3](#3-the-measurement-method) is the provider-agnostic form of that recovery.

### 1.1 What the user's own environment already tells us

Three facts from this corpus change how the protocol is applied, and all three are **measured**:

- **Exactly one store records a window level, not just a wall.** Codex rollouts write a per-response snapshot in `event_msg`/`token_count`: `payload.rate_limits.primary.{used_percent,window_minutes,resets_at}`, plus `secondary`, `credits`, `plan_type`, `limit_id`. Measured this session: 7,613 snapshots across 93 of 100 rollout files, `used_percent` 0–94, window lengths 300 minutes (5-hour) and 10,080 minutes (7-day). No other store does this. ([data-sufficiency §2.1](./data-sufficiency.md), recapped from the signals scout.)
- **Four stores record only the wall.** Claude writes a `quotaLimits` object (status always `rejected`, `rateLimitType` `five_hour`/`seven_day`, `resetsAt`, no percentage) on a synthetic rejection record; pi writes the provider's 429 body string (z.ai codes 1308 and 1310 carry a human reset time); Copilot writes `session.error errorType=rate_limit` with a prose retry-after and session-grain `totalPremiumRequests`; agy writes nothing on disk.
- **No subscription publishes dollars.** Subscription events carry `cost_actual_state = none_by_regime` ([usage-ledger](../reference/usage-ledger.md#null-semantics-and-coverage-bearing-aggregates)). Capacity is the substitute budget: it is what a flat fee actually buys, expressed in the workload that exhausts the window.

---

## 2. Vocabulary this document adds

The ledger's fidelity vocabulary (`observed` / `estimated` / `unavailable`, nullable actual cost, coverage on every aggregate) is extended with capacity terms. They are defined here so a results row can carry them without ambiguity.

| Term | Definition |
| :--- | :--- |
| **Allowance window** (`window`) | A bounded period in which a provider meters consumption against a fixed capacity. Identified by `(credential, limit pool, window class)`. Window classes observed: `five_hour` (300 min), `seven_day` (10,080 min), `monthly` (Copilot credits). |
| **Window state** (`s`) | The provider's own consumption measure within a window at a point in time: a used fraction `s ∈ [0,1]` (Claude headers, Codex `used_percent`), a remaining fraction `r = 1 − s` (Antigravity), or a used count in the window's unit (Copilot premium requests / AI credits). It is **the provider's number**, so its fidelity is `observed` only when the provider emitted it and we captured it. |
| **Wall** (`wall_event`) | An allowance refusal. Must be distinguished from a **throughput throttle** (a transient rate limit, e.g. z.ai code 1302 `Rate limit reached for requests`) and from a transport or user abort. Only an allowance refusal bounds capacity. |
| **Binding pool** | Which pool is closest to its cap, or enforced the wall. Claude exposes a `representative_claim` naming the binding window; Antigravity has two pools; Codex exposes `x-codex-active-limit` per request and the rollout's `limit_id`. |
| **Weighting basis** | How the provider converts a request into consumption: `token`, `request`, `model_weighted`, `price_weighted`, or `unknown`. Which one it is must be measured, not assumed ([§3.4](#34-distinguishing-a-token-cap-from-a-request-cap-from-a-model-weighted-cap)). |
| **Capacity** (`C`) | The consumption corresponding to one full window, in a stated unit and **at a stated workload mix**. `capacity_state ∈ {measured, bounded, unmeasured}`: `measured` when a wall or a full-window state traversal was observed; `bounded` when only a partial traversal exists (state it as lower or upper); `unmeasured` when no signal exists. |
| **Capacity fidelity** | Parallel to token fidelity: `observed` (provider state traversed the window), `estimated` (inferred from local tokens plus a weighting assumption), `unavailable` (no number). A capacity is never `actual` in dollars for a subscription — there is no per-window dollar figure to reconcile. |

The load-bearing rule, mirrored from the ledger: **`used_percent` is not a token count, and a token count is not a capacity.** They are different quantities until a weighting basis is measured that connects them.

---

## 3. The measurement method

The method has two inputs: a **window-state signal** (best) and **local token consumption** (always available for claude/pi/codex). A wall is what happens when the first input reaches 1 while the second is being recorded.

```mermaid
flowchart TD
    A["Pick a provider window"] --> B{"Window-state signal captured?"}
    B -->|yes| C{"Traversed to a wall?"}
    B -->|no| D{"Wall event observed?"}
    C -->|yes| E["capacity measured: X / delta-s<br/>or X over the window"]
    C -->|no| F["capacity bounded below: X / delta-s"]
    D -->|yes| G{"Window start known?"}
    G -->|yes| H["capacity estimated from X over the window<br/>soft bound"]
    G -->|no| I["lower bound only: X is an undercount"]
    D -->|no| J["unmeasured: instrument first"]
```

### 3.1 What to record

**Per response, with full field fidelity.** The ledger event ([usage-ledger](../reference/usage-ledger.md#unit-of-record-and-per-field-fidelity)) already carries almost all of it; the additions below are the ones capacity measurement specifically needs. Each token field is a `{value, fidelity}` pair, and null is never coalesced to 0.

```text
timestamp_dispatch     ms UTC, when the request was sent (pi: message.timestamp)
timestamp_complete     ms UTC, when the response finished (pi: record timestamp)
model_requested        the model string as requested, verbatim
model_served           the model the provider reported serving (pi: message.responseModel)
provider_routed        gateway/provider that served it (pi: provider = 'kilo'; absent for claude)
request_id             upstream id (gen_* / message.id / responseId / message.id)
credential_id          opaque local label, e.g. the env-var NAME — never its value
account_id / tier      WHICH account and plan this belongs to (section 6.4)
input_tokens           {value, fidelity}
output_tokens          {value, fidelity}
cache_read_tokens      {value, fidelity}
cache_write_tokens     {value, fidelity}
reasoning_tokens       {value, fidelity}
total_tokens_reported  verbatim, cross-check only, never summed
wall_signal            error code / status / body, or null
window_state           {pool, window_class, window_minutes, used, resets_at, captured_at, fidelity}
```

The last line is the one no current store fills except Codex. It is the single highest-value field to add prospectively ([§4.3](#43-the-minimum-prospective-capture)).

**Per window, per observation:** a monotone sequence of `(captured_at, window_state)` samples. Snapshots must be recorded *verbatim*, including quantization (Codex `used_percent` is integer-valued) and `resets_at` jitter (±1 s between consecutive samples of the same window).

**What not to record:** prompt or completion text, tool arguments, credential values. Capacity measurement needs counts and state, not content; the ledger's `P3` (never in the path) and its no-content rule ([usage-ledger](../reference/usage-ledger.md#unit-of-record-and-per-field-fidelity)) apply unchanged.

### 3.2 Detecting that a wall was hit

A wall is not always a clean 429. The signals found in this corpus, in decreasing reliability:

1. **An explicit allowance refusal with a reset time.**
   - Claude: a synthetic assistant record carrying `quotaLimits.{status:"rejected", rateLimitType:"five_hour"|"seven_day", resetsAt}`, with the user-visible text "You've hit your session limit · resets 7:40pm". 162 records across 3,154 Claude transcript files, 148 `five_hour` over 14 distinct windows and 14 `seven_day` over 1 window, 2026-08-20 → 2026-09-14.
   - pi / z.ai: an assistant record `message.errorMessage` with a code and a reset string — `1308 Usage limit reached for 5 hour. Your limit will reset at …` (44), `1310 Weekly/Monthly Limit Exhausted…` (26). 114 zai and 9 kilo records total.
   - pi / Kilo: a `402` `"Low Credit Warning!"` body with a negative `balance` — this is a *credit* wall, not a window wall; record it as such.
   - pi workflows: a structured `agents[].errorCode == "PROVIDER_USAGE_LIMIT"` (`recoverable:false`), already emitted by the harness.
   - Copilot: `session.error data.errorType == "rate_limit"`, message "…try again in 4 hours…"; 74 events across 16 files. Parse the retry-after from prose.
   - Codex: a non-null `rate_limits.rate_limit_reached_type` or `spend_control_reached`. **Measured: these are null in all 7,613 snapshots** — Codex has no recorded hard wall, and its ceiling is bounded only from below at `used_percent` 94.0.
2. **Window state reaching the cap.** `used_percent == 100` (Codex), Claude header `utilization == 1.0`, Antigravity remaining fraction `== 0`. This is the provider saying it directly, and it is the cleanest wall when captured.
3. **A silent degradation, if no explicit refusal exists.** Anomalous latency before failure (a throttle often manifests as queueing first), empty output, an aborted turn, or an unexpected model downgrade. These are **weak** evidence and must be corroborated; on their own they are not a wall. Local latency channels that make this measurable:
   - pi: `record.timestamp − message.timestamp` is the request round trip; per-model medians were measured this session (deepseek-v4.1-flash 112 tok/s naive, glm-5.3 37.8), with a large TTFT intercept.
   - Claude: `cost-state` carries `totalAPIDuration` and `totalAPIDurationWithoutRetries`; the difference is retry time and is a soft throttle proxy. Coverage is 119 of 257 top-level session files.
   - Codex: `event_msg task_complete` carries `duration_ms` and `time_to_first_token_ms` per turn.
4. **A window-state *drop* to zero at a reset boundary** is not a wall; it is the reset that proves the boundary ([§3.3](#33-window-boundaries-fixed-versus-rolling)).

**Separate the wall from the throttle.** z.ai distinguishes them explicitly (1308/1310 are usage; 1302 and bare `429` are request-rate). Conflating a rate limit with an allowance wall is how a throughput cap gets mistaken for a capacity. Record the raw code and classify it; never sum a throttle into the consumption that led to a wall.

### 3.3 Window boundaries: fixed versus rolling

The same allowance name can be a fixed or a rolling window, and the difference changes the arithmetic.

- A **fixed window** starts at a reset boundary and ends at the next; `resets_at` is constant across the window, `used_percent` sawtooths to 0 at the boundary, and consumption before you joined still counts.
- A **rolling window** is a trailing duration; `resets_at` advances continuously, and a wall fires when the *trailing* (`window_minutes`) sum reaches capacity. A rolling window's capacity in tokens is therefore the trailing-window sum *at the moment of the wall*.

**How to establish which, from data:** collect the `(captured_at, used_percent, resets_at, window_minutes)` series and test the two hypotheses. A constant `resets_at` over a segment ⇒ fixed. A `resets_at` that advances one-for-one with `captured_at` ⇒ rolling. A discrete drop to 0 at a repeating offset ⇒ fixed; a continuous decay with no drop ⇒ rolling. Claude's 5-hour session window is documented as rolling; Codex's 5-hour and 7-day windows are observed as fixed (`resets_at` constant within a window). z.ai's 5-hour and weekly windows are documented but their rolling/fixed character is **unverified**.

**Bucketing the window key.** Because `resets_at` jitters by ±1 s between samples of the same window, the window key is `(pool, window_minutes, round(resets_at, tolerance))` with a tolerance of a few seconds, not raw `resets_at`. Getting this wrong splits one window into two and corrupts every per-window sum.

### 3.4 Distinguishing a token cap from a request cap from a model-weighted cap

This is a designed test, not a deduction. Run it inside a window with a state signal, varying one factor at a time and reading Δs per request (the change in provider-reported consumption across that request).

| Hypothesis | Prediction when you vary… | What capacity means |
| :--- | :--- | :--- |
| **Request cap** | Δs is ~constant across requests of wildly different token volume | Capacity = a number of requests, at any size. |
| **Token cap** | Δs scales with total tokens, and per-token Δs is the same for every model and field | Capacity = a token count. |
| **Model-weighted cap** | Δs per token differs by model (and/or by field: cache read / cache write / output / reasoning) | Capacity = 1 / (weighted average weight per token) for the measured mix. |
| **Price-weighted cap** | Δs per token tracks API list price, not raw count | Capacity = a shadow-dollar budget; tokens per window falls as the mix gets more expensive. |

Evidence already in hand for the weighting question:

- **Documented:** Copilot publishes per-model per-field rates, so Copilot capacity is computable in credits for a given mix. Codex credit plans publish a per-model credits/1M-token card with cached input at 10% of input. Anthropic publishes API cache ratios (0.1x read, 1.25x/2x write).
- **Measured, but not conclusive:** the Codex 7-day window from 2026-09-15T02:47Z to 2026-09-21T15:50Z moved 1% → 94% over 677,606,835 cumulative tokens, and **tokens per percentage point was not constant** — between 3.5M and 12.6M/pt depending on the segment. That non-constancy is consistent with model/field weighting or with a changing model mix; the signals scout could not separate the two, and neither can this document. It is *the* open question the designed test answers.
- **Community-measured (secondary):** Claude's subscription meter behaved price-weighted over a week in which 95.2% of traffic was cache reads; implied Max 20x budgets were a 5-hour median ≈$164 (IQR $104–272) and a 7-day median ≈$1,378 ([claudecodecamp](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits), checked 2026-09-21). Single account, author-labelled "rough order of magnitude"; treat as a hypothesis to test, not a number to use.

### 3.5 The arithmetic

Let `X` be the locally observed consumption over an interval, as a vector of token counts by model and field, and let Δs be the change in provider-reported consumption fraction over the same interval (no reset, no other consumer). All quantities carry fidelity.

**A. Window-state observed, no wall yet (the workhorse).**

```text
capacity_tokens(mix)  ≈  X_obs / Δs                 (central estimate)
tokens per point      =  X_obs / (100 * Δs)         (the marginal rate)
```

This is valid because `s` is the provider's own accounting: it converts the provider's dimensionless fraction into tokens for the observed mix. It needs `Δs` to be large enough that quantization is not the whole signal ([§3.6](#36-honest-error-bars)).

**B. Wall observed, window start known.**

```text
capacity_tokens(mix)  ≈  X_window                       (fixed window)
```

where `X_window` is the local sum from the window start to the wall. Window start is `resets_at − window_minutes` for a fixed window. If local capture began after window start, the sum is an **undercount** and the result is a lower bound, not an estimate.

**C. Wall observed on a rolling window.**

```text
capacity_tokens(mix)  ≈  X_trailing(window_minutes)     (sum over the trailing window at the wall)
```

This is the cleanest wall-only estimate, because a rolling window has no unobserved pre-history inside the trailing interval — provided the local capture covers the whole trailing interval.

**D. Model-weighted decomposition.** When Δs is not linear in raw tokens, fit

```text
Δs  ≈  sum over (model m, field f) of  a[m,f] * x[m,f]
```

across many intervals with varied mixes. The fitted `a[m,f]` are the weights; capacity for a target workload mix is

```text
capacity_workload  =  1 / ( average over tokens of a[m,f] )
```

i.e. the window holds however many tokens the mix's weighted average `a` allows. Report `a` as measured coefficients with their fit uncertainty, or as `unmeasured` if the design does not vary the factors enough to identify them.

**E. Illustrative worked example (synthetic — not a measurement).** Suppose a window's state moves from `s = 0.30` to `s = 0.70` (Δs = 0.40) while local capture records 300M tokens at a stable model mix. Then the central estimate is `300M / 0.40 = 750M` tokens per full window, and the marginal rate is `7.5M` tokens per percentage point. If the same window later hits a wall after another 225M tokens, `s = 1.00` and the wall-arithmetic check gives `300M + 225M = 525M` over Δs = 0.70 ⇒ `750M`, consistent. If those two disagree by a factor of two, the weighting is not token-linear (go to D) or a second consumer shares the window ([§6.1](#61-shared-accounts)).

**F. What capacity is *not*.** For a metered credential there is no window and no capacity; the analogous number is `credit_balance / rate`, a budget. For a subscription, capacity is never a dollar amount — `cost_actual` stays null by regime. Capacity can be *expressed* as a shadow dollar value (`capacity_tokens × shadow rate`) to compare windows across providers, but that is a derived convenience and must be labelled `estimated`.

### 3.6 Honest error bars

Every capacity number is an interval, and the interval is dominated by causes that are not statistical noise. Report each term separately rather than collapsing them into one `±`.

| Source | Effect | Direction |
| :--- | :--- | :--- |
| **State quantization.** Codex `used_percent` is integer-valued, and Claude header utilization is a float but sampled. An observed change `d` has true value in roughly `[d − q, d + q]` with `q` the quantum (0.01 for a percentage point). | Relative capacity error ≈ `q / d`. For `d = 0.40` ⇒ ±2.5%; for `d = 0.05` ⇒ ±20%. | two-sided |
| **Undercount of local X.** Missing cache fields (Claude-on-bridge zeroes input and cache), dedupe rules, records written per content block, agents killed mid-flight. | `X_obs ≤ X_true`, so the estimate is biased **low**. | one-sided |
| **A second consumer of the same account** (another device, another agent, a teammate). | `X_obs` misses their consumption ⇒ biased low. | one-sided |
| **Mix mismatch.** Weights vary by model/field, so a capacity measured on one mix does not transfer to another. | Report capacity *at a stated mix*; do not extrapolate. | definitional |
| **Wall below 100%.** Peak-hour throttling, a soft cap, or overage fallback can refuse before `s = 1`. | Wall arithmetic understates capacity. | one-sided |
| **Reset-boundary error.** `resets_at` jitter (±1 s) and timezone/granularity mismatches. | Negligible for 5-hour and longer windows; material only for short ones. | two-sided |
| **Provider-side re-weighting mid-window** ([§6.2](#62-provider-side-change-mid-measurement)). | The number is valid only for the segment measured. | validity limit |

**Reporting rule.** State `capacity_state`, the interval or bound kind, the workload mix, the account and tier, and the UTC date. A capacity quoted without all five is not a measurement; it is a number.

```text
Prefer a lower bound stated as a lower bound over a point estimate stated as a fact.
C_lower  =  X_obs / (Δs + q)      # quantization only; undercount makes this looser still
```

---

## 4. Retrospective versus prospective

### 4.1 What the corpus already bounds, without any new instrumentation

The cheapest evidence is the sessions that died at a wall. The signals scout found them, and the honest result is mixed: exactly one provider has a real level series, two have soft wall bounds, and two have nothing quotable.

| Provider / window | Retrospective evidence on disk | capacity_state | Fidelity | Why it is not a measurement |
| :--- | :--- | :--- | :--- | :--- |
| **Codex 7-day** (10,080 min) | 5,783 snapshots from 2026-09-15T02:51Z (`1.0`) to 2026-09-21T15:50Z (`94.0`), 677,606,835 cumulative tokens; tokens/pt 3.5M–12.6M | **bounded** (lower) | provider-reported state, local token undercount | Never reached 100 (`rate_limit_reached_type` null in all 7,613 snapshots), so only a lower bound: `677.6M / 0.94 ≈ 721M` tokens if token-linear — an assumption the non-constant tokens/pt contradicts. |
| **Codex 5-hour** (300 min) | 521 snapshots 2025-11-05T20:17Z→22:40Z, `0.0`→`40.0`, tokens 15,617→45,462, paired 7-day `0.0`→`12.0` | **bounded** (lower) | provider-reported state | Same: partial traversal, old schema. |
| **Claude 5-hour** | 148 wall records across 14 distinct `resetsAt` values. Two costed windows: 5,226,914 tokens and 13,661,183 tokens | **soft-bounded** | local tokens + a window-start assumption | The two windows disagree by **2.6x** on the same nominal allowance. Either the `resetsAt − 5h` start assumption is wrong, the metric is not a raw token sum, or another device consumed the window. The scout could not distinguish these. |
| **Claude 7-day** | 14 wall records in one window resetting 2026-08-29T18:00Z; local consumption 2026-08-22→wall = 59,525,473 tokens | **soft-bounded** | local tokens + assumption | Same assumptions; one window, so no cross-check. |
| **pi / z.ai 5-hour and weekly** | 44 (`1308`) + 26 (`1310`) wall records with reset strings | **unmeasured** (wall only, no tokens-per-pointer, no window key) | wall events observed | No window-state series, so no `Δs`; the reset string has no numeric field. |
| **Copilot monthly credits** | 55 `session.shutdown` events totalling 892 premium requests; 74 `rate_limit` errors with prose retry-after | **unmeasured** | consumption in the quota's unit | The monthly allowance is not on disk, and the retry-after is prose. Under the new AI-credits regime the allowance is published (Pro 1,500 etc.), but the local records are legacy premium-request units. |
| **Antigravity 5-hour / weekly** | 137 sessions / 140 conversation DBs, **zero** token fields; nothing quota-shaped is persisted | **unmeasured** | — | No level and no tokens on disk. |

**So the retrospective answer is:** a capacity model *can* be partly built for Codex today (a lower bound, not a measurement) and *soft-bounded* for Claude today, from data already on disk; the other three providers yield wall events but no capacity. The design doc's earlier claim that "usage percentages … are not stored on disk anyway" is wrong for Codex ([usage-ledger](../reference/usage-ledger.md#what-this-subsystem-does-not-do), line corrected here) — but it remains true for Claude, z.ai/Kilo, Copilot and Antigravity, which store the wall and not the level.

### 4.2 What a prospective measurement adds

1. **A level series where only a wall exists** (Claude, z.ai/Kilo, Copilot, Antigravity). This converts soft bounds into `Δs`-based estimates and enables the designed weighting and cache experiments, which no amount of wall arithmetic can run.
2. **A controlled model mix.** Retrospective windows have whatever mix the user happened to run; the model-weighted questions in [§3.4](#34-distinguishing-a-token-cap-from-a-request-cap-from-a-model-weighted-cap) need deliberate variation.
3. **The cache answer** ([§5](#5-the-cache-question-as-a-designed-experiment)), which is a direct consequence of having a fine-grained state channel.
4. **Boundary truth.** A captured reset event confirms fixed-versus-rolling without inferring it.

### 4.3 The minimum prospective capture

Nothing in-path, nothing new between the agent and the provider. The minimum is **one window-state snapshot per turn, appended to the existing per-agent store**, carrying:

```text
{ ts_utc, credential_id, account_id, tier, provider, pool, window_class,
  window_minutes, used_or_remaining, resets_at, model_served, request_id }
```

where the existing store already supplies the token mix keyed by `request_id`. Per agent, the cheapest channel that already exists:

- **Codex — nothing to add.** The rollout `rate_limits` snapshot is already on disk; only an ingester is needed. Caveat: the HTTP-header channel in `logs_2.sqlite` captures three pools at once (`x-codex-primary-*`, `x-codex-bengalfox-*`, `x-base-model-inference-*`) but only on the `responses_http` transport and only in one jail; the WebSocket transport has no HTTP response to log, so a change would be to force the HTTP transport or log the headers on the WebSocket path. **Whitelist `x-codex-*` only** — the same blobs carry `set-cookie` JWTs.
- **Claude — one hook.** The status-line JSON carries `rate_limits.five_hour.used_percentage`, `rate_limits.seven_day.used_percentage` and their `resets_at` ([statusline docs](https://docs.claude.com/en/docs/claude-code/statusline.md), checked 2026-09-21); a hook teeing that to a file is the cheapest capture. Enabling OTel (`CLAUDE_CODE_ENABLE_TELEMETRY=1`) adds per-request tokens/latency but **no percentage**, so it does not substitute. The undocumented `anthropic-ratelimit-unified-*` response headers are richer but require a local proxy.
- **pi (zai / Kilo / openai-codex / copilot) — one extension on the turn-end/error hook.** The harness already parses the z.ai reset string (codes 1308/1310) and the Codex `resets_at`, and the Kilo provider already fetches account-day dollars; it simply does not persist window state. One extension appending the object above is the whole change.
- **Antigravity — a statusline hook or headless JSON.** The binary exposes `RetrieveUserQuotaSummary` and `QuotaInfo.remaining_fraction`/`reset_time` and can render `StatusLineQuotaBucket`; whether `agy -p … --output-format json` emits quota fields is **unverified** (not run, because it spends quota).
- **Copilot — no local percentage exists.** The only route is the provider billing endpoint (`ai_credits_used` per user per day), which is an aggregate, not a live fraction ([provider-billing-apis](./provider-billing-apis.md)).

**Cost of the minimum capture:** zero inference dollars; it changes invocation only for Claude (a hook) and Antigravity (headless JSON). The capture is observational, so it never sits in the request path.

---

## 5. The cache question as a designed experiment

**The question.** Does a cache read consume quota, and if so at what weight relative to a fresh input token, an output token and a cache write? This matters because the user's measured cache-hit rate is 97.4% on the Kilo path, so if cache reads consume quota at even a small weight they dominate window consumption; if they do not, the window is spent by output and fresh input.

**The prior (documented, not measured for subscriptions).** API list prices put cache reads at 0.1x input (Anthropic), cached input at 10% of input (Codex credit plans), and both cached-input and cache-write at published per-model rates (Copilot). So the *API* prior is price-weighting with a cheap read. Whether a **subscription** meter uses the same weights is unpublished for every provider, and community work on Claude concluded price-weighting without controlling the model mix ([claudecodecamp](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits), checked 2026-09-21). Anthropic users report expired-cache re-warming "disproportionately consumes 5-Hour & Weekly usage limits" ([anthropics/claude-code#95222](https://github.com/anthropics/claude-code/issues/95222), checked 2026-09-21), which is evidence that cache **writes** count, not that reads do.

**The requirement.** A window-state channel with enough resolution to read `Δs` across a small number of requests. Without it, the experiment is not runnable; filling a whole window per arm is the expensive fallback.

**Design (matched pairs, one factor varying).**

1. Start in a fresh or low-`s` window on an isolated account ([§6.1](#61-shared-accounts)). Read `s` immediately before and immediately after each request; `Δs` is attributed to that single request.
2. **Arm A (warm read).** Send the *same* prompt twice in the same session; the second request has `cache_read ≈ P`, `cache_write ≈ 0`, and a fixed output length. Record `Δs_warm(P)`.
3. **Arm B (cold write).** Send the same prompt in a fresh session with no cache; `cache_read ≈ 0`, `cache_write ≈ P`. Record `Δs_cold(P)`.
4. **Arm C (output control).** Same warm prefix, vary output length; record how `Δs` scales with output tokens alone.
5. Repeat with `P` at two or three sizes to separate a per-request constant (a request cap!) from a per-token term.

**Hold constant:** model and model version, provider/endpoint pinned (no load-balanced routing — see [§6.3](#63-silent-model-routing-changes)), system prompt, context length, tool-definition payload, reasoning effort, service tier, streaming on, account and window, and wall-clock proximity (peak weighting is a known confound for Claude). Nothing else may share the window during the test.

**How to read the result.**

| Observed | Conclusion |
| :--- | :--- |
| `Δs_warm(P) ≈ 0` while `Δs` for the equivalent fresh-input request is > 0 | cache reads do **not** consume quota. |
| `Δs_warm(P) / P ≈ 0.1 × Δs_fresh_input_token` | price-weighted read at the Anthropic API ratio. |
| `Δs_warm(P)` scales with output only, insensitive to `P` and to `cache_read` | output-weighted; caching is free against quota. |
| `Δs` ~constant regardless of `P` and output | request cap; the whole token framing is wrong. |
| `Δs_cold(P) > Δs_warm(P)` and `Δs_cold` scales with `P` | cache **writes** are the cost (consistent with #95222); reads may or may not be. |

Report the weights as `a[cache_read]`, `a[input]`, `a[output]`, `a[cache_write]` with fit uncertainty, or `unmeasured`. A single pair is a detection, not a weight; the weight needs the size sweep.

**Honest limitation.** If a provider quantizes state coarsely (Codex at 1%), a single small request may not move `s` at all, so the experiment needs either a larger probe or many bundled requests per arm — and then per-request attribution is lost. Prefer a provider/plan whose state moves per request; if none exists, treat the cache question as `unmeasured` and say so.

---

## 6. Confounds

Each confound is a reason a capacity number is true of *something narrower* than "the provider". Every result row must name the confound(s) in force.

### 6.1 Shared accounts

A window is per **account**, not per device or per session. If any other machine, agent or person consumes the same account, `X_obs` undercounts and the capacity estimate is biased low, potentially by an unbounded amount. The correction is either an isolated account for measurement, or a state-delta design (`X_obs / Δs`) that tolerates other consumers as long as their consumption is inside `Δs` — which makes the *weighting* result (a ratio) robust even when the *absolute* capacity is not. Record whether the account is shared and, if so, which of the two designs was used.

### 6.2 Provider-side change mid-measurement

The same window can be re-weighted without notice. Community reports show the Codex token→percent cost changing by 10–20x between builds ([openai/codex#28879](https://github.com/openai/codex/issues/28879), checked 2026-09-21), and Claude users report the ceiling being "silently reduced" ([anthropics/claude-code#28848](https://github.com/anthropics/claude-code/issues/28848), checked 2026-09-21). Peak-hour weighting is acknowledged for Claude (5am–11am PT burns faster), and DeepSeek prices peak/off-peak explicitly. **Consequence:** capacity is not a constant; it is valid for the window and the segment measured. Record `effective_from` and the UTC time; re-measure after any provider change. A capacity measured before a re-weighting is not wrong, it is historical.

### 6.3 Silent model routing changes

The provider may serve a different model (or a different quantization/endpoint) than requested, changing both the token count and the weight. This is **measured** locally: pi recorded 108 records that requested `glm-4.6` but carried `message.responseModel: "glm-5.3-flash"`. Antigravity flags `used_claude` and `used_non_gemini_model` on traffic a user thought was Gemini. Marketplace aliases can be retired and re-served under a new slug. **Mitigation:** record `model_requested` *and* `model_served` on every event; pin an explicit endpoint/provider where the marketplace allows it; and treat any measurement whose mix is uncertain as mix-specific rather than general.

### 6.4 A measurement is valid only for the account and tier it was taken on

Allowances scale by tier and are not transferable: Claude Max 5x/20x scale the per-session allowance; Codex `plan_type` was observed as `prolite` (6,188) and `plus` (297) in the same corpus; Copilot Pro/Pro+/Max have different credit allowances; z.ai Lite/Pro/Max differ; Antigravity AI Pro vs Ultra differ and have different pools. **Therefore a published number from another user is not applicable to this account**, and even two of this user's own accounts are not interchangeable. Every results row records `account_id` and `tier`; a capacity without them is unusable.

### 6.5 The user's suspicion that the Kilo account is grandfathered

The user suspects their Kilo account is grandfathered, which — if true — would make another user's published Kilo number inapplicable. The evidence is mixed and must be stated as such:

- **Documented:** Kilo is **metered pass-through, not a subscription window**, so "capacity" for Kilo is a credit balance divided by a rate, not an allowance. The only documented per-account economic variation is the **5% credit-purchase fee**, which the pricing FAQ says does **not** apply to invoice/wire/ACH payments or Teams/Enterprise seat subscriptions (`$20 → $21` otherwise), plus Kilo Pass bonus credits (1:1 conversion, up to **40%** bonus on monthly plans / 50% on annual plans; the $19 monthly plan yields $26.60 of usage). ([pricing FAQ](https://kilo.ai/pricing), [adding credits](https://kilo.ai/docs/getting-started/adding-credits), checked 2026-09-21.)
- **Not documented:** no Kilo page found mentions grandfathered, legacy, or pre-gateway accounts, and no per-account difference was found that touches the **inference token rates**. Inference is pass-through per-model list price for every account on a given model slug/endpoint.
- **Observed, unexplained:** the operator reports `$20 = $20` rather than `$21`. That is fully explained by a documented exemption (invoice/wire/ACH, or a seat subscription) without invoking account age — but which path applies is **unverified**.

**Consequence for this protocol:** for Kilo specifically, *another user's token-per-dollar figure is transferable as long as the same model slug and endpoint are used*, because the token rates are pass-through and per-account variance is confined to the credit-purchase multiplier and bonus credits. If the suspicion is about capacity in the sense of *how many credits a given spend buys*, then the decisive evidence is the user's own purchase receipt(s), not any public page — and that is a `$`-per-credit question, not a window-capacity question. Mark it `unverified` until the receipt is read.

### 6.6 Other confounds to record

- **Peak/off-peak and time-of-day.** Capacity can be lower at peak; always record UTC and, where the provider documents windows (DeepSeek peak hours, Claude peak hours), the segment.
- **Cache re-warming.** An expired prefix re-writes a large cache and can consume the window quickly ([#95222](https://github.com/anthropics/claude-code/issues/95222)); a wall may be a cache-write event, not a volume event. Record `cache_write_tokens` at the wall.
- **Retries and aborts.** A retried request may be billed twice; record `totalAPIDurationWithoutRetries`/`retry` where available, and exclude user aborts (Codex `turn_aborted` reason `interrupted`) from consumption.
- **Coverage.** Every aggregate over a mix of observed and unavailable fields carries coverage ([usage-ledger](../reference/usage-ledger.md#null-semantics-and-coverage-bearing-aggregates)). A capacity computed from a mix with low token coverage is `bounded`, not `measured`.
- **Dedupe.** Claude writes one record per content block; capacity arithmetic must use deduped events ([usage-ledger](../reference/usage-ledger.md#identity-and-deduplication)) or it will double- or triple-count the tokens that led to the wall.

---

## 7. Results table

**This table is empty by design.** It is the record a future measurement fills. Every capacity cell is `unmeasured` until a run produces evidence; do not pre-fill it with estimates, community numbers, or the retrospective bounds (those are in [§4.1](#41-what-the-corpus-already-bounds-without-any-new-instrumentation) and are bounds, not measurements). The columns are the minimum needed for a result to be usable.

| Provider | Account (opaque id) | Plan / tier | Pool | Window class | Length | Weighting basis | Workload mix measured | Capacity (window unit) | Capacity (tokens) | Capacity (shadow USD) | Bound / 95% interval | `capacity_state` | Fidelity | Method | UTC date measured | Evidence |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Claude | — | — | `unverified` (Opus-scoped pool documented) | `five_hour` | 5 h (rolling) | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Claude | — | — | all-models | `seven_day` | 7 d | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Codex | — | — | `codex` | `five_hour` | 300 min | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `n/a` (subscription) | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Codex | — | — | `codex` | `seven_day` | 10,080 min | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `n/a` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Copilot | — | Pro / Pro+ / Max | `ai_credits` | `monthly` | 1 month | `model_weighted` (documented rates) | `unmeasured` | **published** (1,500 / 7,000 / 20,000 credits) | `unmeasured` | `unmeasured` | — | `bounded` (documented allowance; token mix unmeasured) | `unmeasured` | — | `unmeasured` | — |
| z.ai / GLM Coding Plan | — | Lite / Pro / Max | `unverified` | `five_hour` | 5 h | `model_weighted` (documented formula) | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| z.ai / GLM Coding Plan | — | Lite / Pro / Max | `unverified` | `weekly` | 7 d | `model_weighted` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Antigravity | — | AI Pro / Ultra | Gemini models | `five_hour` | 5 h | `unknown` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Antigravity | — | AI Pro / Ultra | Claude & GPT models | `five_hour` | 5 h | `unknown` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | `unmeasured` | — |
| Kilo | — | metered (no window) | — | — | — | `token` (pass-through) | `unmeasured` | `n/a` | `n/a` | `n/a` | — | `n/a` | — | — | — | — |

**Result-record fields, in words** (so a measurement can be written down without a schema): provider, opaque `account_id`, `tier`, `pool`, `window_class`, window length, `weighting basis`, the `workload mix` with per-model shares, capacity in the window's own unit, capacity in tokens, capacity in shadow USD (always `estimated`, since a subscription produces no dollars), the bound kind or interval, `capacity_state`, `fidelity`, `method` (A–E from [§3.5](#35-the-arithmetic)), the `UTC date/time` measured with `effective_from`, and the evidence (commands or capture ids). A row missing any of `tier`, `workload mix`, `bound kind`, or `date` is not a result.

**How a cell becomes non-`unmeasured`.** Only by running a method in [§3](#3-the-measurement-method) or [§5](#5-the-cache-question-as-a-designed-experiment) and recording its evidence in this session or a later one. Nothing in this document fills a cell.

---

## 8. Fast-moving — verify before building

These will change; re-check before trusting any capacity number derived from them.

- **Every published window shape and allowance.** Claude Pro/Max per-session scaling, Codex per-model message ranges and credit rate card, Copilot AI-credit allowances and legacy premium-request limits, Antigravity pool split, z.ai credit formula. All checked 2026-09-21; all are living docs.
- **Whether a provider exposes a state channel at all.** Claude's `anthropic-ratelimit-unified-*` headers are undocumented and could be renamed or removed; Codex's `rate_limits` schema is a client contract that has changed by 10–20x in cost before; Antigravity's quota RPC and `agy --output-format json` fields are unverified.
- **Retention of any state channel.** Codex rollout history is local and durable; OpenRouter `/generation` retention is undocumented; Claude status-line history is a single overwritten slot in `~/.claude/claude.json` unless a hook tees it.
- **The peak/off-peak and re-weighting behavior.** Record the UTC time and re-measure after any provider announcement.

---

## Sources and See also

- [usage-ledger](../reference/usage-ledger.md) — the fidelity, null-means-unavailable, actual-vs-shadow, regime, coverage and dedupe rules this protocol extends; its earlier claim that usage percentages are not stored on disk is corrected here for Codex.
- [data-sufficiency](./data-sufficiency.md) — what the corpus can and cannot answer, and the one store (Codex `rate_limits`) that carries window state.
- [corpus-inventory](../reference/corpus-inventory.md) — raw store shapes, the codex token schema, and the rate-limit fields.
- [provider-billing-apis](./provider-billing-apis.md) — the per-provider programmatic surfaces, including the Copilot billing endpoint and the Kilo account-day endpoint.
- [environment](../reference/environment.md) — credential topology and the wire-bridge constraint that keeps this measurement out of the request path.
- [prior-art](./prior-art.md) — the quota-monitor ecosystem, and why it reads percentages rather than tokens.
- Provider documentation (all checked 2026-09-21): [Claude usage limits](https://support.claude.com/en/articles/11647753-understanding-usage-and-length-limits), [Claude Max plan](https://support.claude.com/en/articles/11049741-what-is-the-max-plan), [Claude Code costs](https://code.claude.com/docs/en/costs), [Codex/ChatGPT pricing](https://learn.chatgpt.com/docs/pricing), [ChatGPT rate card](https://help.openai.com/en/articles/11481834-chatgpt-rate-card-business-enterpriseedu-credit-based-pricing), [Copilot billing](https://docs.github.com/en/copilot/concepts/billing-and-usage/individuals/billing), [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing), [Antigravity plans](https://antigravity.google/docs/plans), [Antigravity models](https://antigravity.google/docs/models), [z.ai devpack](https://docs.z.ai/devpack/overview), [z.ai team plan](https://docs.z.ai/devpack/teamplan), [Kilo rate limits and costs](https://kilo.ai/docs/getting-started/rate-limits-and-costs), [Kilo usage and billing](https://kilo.ai/docs/gateway/usage-and-billing).
- Community and secondary evidence (checked 2026-09-21, labelled secondary throughout): [claude-meter](https://github.com/abhishekray07/claude-meter) and [claudecodecamp](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits) (Claude header channel and price-weighted hypothesis), [anthropics/claude-code#28848](https://github.com/anthropics/claude-code/issues/28848) and [#95222](https://github.com/anthropics/claude-code/issues/95222), [openai/codex#28879](https://github.com/openai/codex/issues/28879), [relux.works](https://relux.works/en/blog/codex-goal-token-burn/), [antigravity-usage-intelligence](https://github.com/Nir-Bhay/antigravity-usage-intelligence) (Antigravity DB decoding claim, unverified).
