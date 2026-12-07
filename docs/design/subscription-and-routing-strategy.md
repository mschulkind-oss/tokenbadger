---
title: "Subscription and Routing Strategy: Designer Seats, Workhorse Backstops, and Capacity Economics"
status: in-review
stage: DESIGN
date: 2026-12-07
next: "Rule OQ-SR1 — choose the subscription and routing strategy (Option E trial, Option B Ultra, Option A pure metered, or Option C multi-lab)"
tags: [design, pricing, subscriptions, routing, tokenbadger, openrouter, astra, argon, deepseek, carbon-flex, ai-ultra, muse-ember]
summary: "Decision document evaluating subscription additions and metered routing strategies on top of the fixed $20/mo AGY baseline, integrating both designer (~115M tokens/week) and high-volume workhorse (~1.92B tokens/week) economics, including the $15/mo Muse Ember hybrid."
vantage:
  status-chip: true
design-audit:
  content-sha256: "14536478e7405b30726981bccf902fa335072b94e0a1d88337162f9204c028e3"
  open-oqs:
    - OQ-SR1
---

# Subscription and Routing Strategy: Designer Seats, Workhorse Backstops, and Capacity Economics

**Status:** 2026-12-07 (reconciled against TokenBadger charter and settled architecture at `573d565`; workload telemetry calibrated 2026-11-13 via `tokenbadger breakdown` and [`personal-pricing-index.md`](../reference/personal-pricing-index.md)).

> **In short.** Workhorse token volume (~8.34B tokens/month) — not designer seat pricing — dominates total monthly cash spend, so the optimal subscription strategy depends on whether bundled workhorse pools (AGY Ultra Flash or Muse Ember) pass local code-mutation qualification and displace ~$44–$48/month in metered DeepSeek Flash `:floor` spillover.

**Why it matters.** Above the unconditional $20/month Google Antigravity (AGY) baseline, choosing the wrong mix of subscriptions and metered endpoints costs an extra $33–$99/month for the same workload, or silently degrades code-mutation reliability when a cheap endpoint suffers cache evictions or context cliffs.

**The shape.** Every option applies the **AGY-first base-plus-spill rule**: exhaust sunk $0-marginal AGY Argon (56.4M tok/wk) and Flash/Hydrogen (1.57B tok/mo) first, route qualified bundled workhorse capacity next, and spill excess or failed turns to pinned metered endpoints (Carbon Flex for design, StreamLake DeepSeek Flash `:floor` for implementation).

**Start at [§4](#4-head-to-head-total-cost-comparison-matrix)** — the monthly cash comparison across all options.

**Needs your ruling:** [`OQ-SR1`](#OQ-SR1).

**Reads with:** [`personal-pricing-index.md`](../reference/personal-pricing-index.md) (rate cards, workload shape, and MPI arithmetic), [`price-model.md`](../reference/price-model.md) (repricer, capacity model, and base-plus-spill primitives), [`tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md) (pull-only and non-eval-harness boundaries), and [`charter.md`](../charter.md) (project non-goals).

---

> [!IMPORTANT]
> **Executive Summary:** On top of the unconditional **$20/month Google Antigravity (AGY)** baseline, total monthly cash spend across **both** the Designer tier (~115M tokens/week) and the high-volume Workhorse tier (~1.92B tokens/week) narrows to four concrete paths:
> * **Option E ($15 Muse Starter + Carbon Flex Hybrid):** **$68.53–$82.84 / month** ($20 AGY + $15 Muse + $33.53 Carbon Flex + $0–$14.31 DeepSeek fallback). Lowest cash spend; preserves 100% Gemini 4 architecture for design if Ember clears qualification without hitting the 200k context cliff.
> * **Option A (Metered Pure-Play — Carbon Flex + DeepSeek):** **$101.22 / month** ($20 sub + $33.53 Carbon Flex + $47.70 DeepSeek). Zero new subscription lock-in; proven reliability.
> * **Option B (Google AI Ultra 5× Upgrade):** **$103.31 / month** ($99.99 sub + $0.00 designer + $3.32 DeepSeek). Virtually identical cost to Option A (+$2.09/mo) because the 7.87B Flash pool absorbs ~$44.38/mo in DeepSeek fees.
> * **Option C (AGY Pro + OpenAI ChatGPT Prolite):** **$137.30–$167.70 / month** ($120 sub + $17.30–$47.70 DeepSeek). Adds multi-lab architectural diversity (Astra + Argon) at a +$34–$66/mo premium.

---

## 1. Context and Invariants

Development operates under an **Executive Director / Tiered Delegation Model**:
* **Designer / Architect Tier (Expensive):** Handles system architecture, UX sparring, document-first planning, and negative invariant verification (Argon, Astra, Wonder Full, Opus 5.5).
* **Workhorse / Implementer Tier (High-Volume):** Executes multi-turn tool loops, test-driven bug repairs, file edits, and codebase reconnaissance (DeepSeek Flash `:floor`, Sol, Luna, Flash, Spark, Ember).

```mermaid
flowchart TD
    Human["👤 Human Director"] --> DesignSeat["🎨 Designer / Architect Seat<br/>(Argon, Astra, Wonder Full, Carbon)"]
    DesignSeat --> Plan["Settled Architecture & Design Doc<br/>(docs/design/*.md)"]
    Plan --> Workhorse["⚡ Workhorse Implementer<br/>(DeepSeek Flash :floor, Spark, Luna, Flash, Ember)"]
    Workhorse --> Gate["Automated Gate<br/>(go test, just test, git diff)"]
    Gate -->|Fails| Workhorse
    Gate -->|Passes| Done["Shipped / Landed"]

    subgraph SunkBaseline["Fixed Sunk Baseline ($20/mo AGY)"]
        ArgonBase["Argon Base: 56.4M tok/wk"]
        FlashBase["Flash/Hydrogen Pool: 1.57B tok/mo"]
    end

    subgraph MeteredBackstop["Universal Metered Backstop"]
        DSEndpoint["DeepSeek Flash :floor on OpenRouter<br/>(StreamLake, 98% cache hit, ~$0.00705/Mtok)"]
    end
```

### The Universal AGY-First Baseline Invariant
* **AGY ($20/month) is always held, and every option starts by exhausting it first:**
  1. **Category 1 (Designer):** The first **56.37M tokens / week** (~244.3M tokens / month) of design workload is always routed through AGY Argon at $0 marginal cost.
  2. **Category 2 (Workhorse):** The **~1.57 Billion tokens / month** of Flash + Hydrogen is always leveraged first for background reconnaissance, codebase indexing, search, and read-only subagents.
* **The Decision Scope:**
  * **Designer Tier:** Workload averages **~115M tokens/week** (~498M tokens/month). The AGY Pro baseline covers ~56.4M tokens/week, leaving an **unmet excess of ~58.6M tokens / week** (~254M tokens / month).
  * **Workhorse Tier:** Workload averages **~1,924M tokens/week** (~8,339M tokens/month). AGY Pro covers 1,574M tokens/month (~363M tokens/week), leaving **~6,765M tokens / month** that must either be absorbed by subscription worker allowances or spilled to OpenRouter DeepSeek Flash `:floor`.
* **Tiered Base-Plus-Spill Workhorse Rule ([`OQ-SR2`](#decision-ledger)):** Exhaust sunk $0-marginal subscription worker pools first for every role where the model clears qualification, and spill unqualified roles, failed compiler loops, 200k-cliff prompts, or quota overflow to DeepSeek Flash `:floor`.
* **DeepSeek Flash `:floor` is the universal metered backstop.** Pinned to StreamLake on OpenRouter (Era 2), it operates at a 98%+ cache hit rate ($7.05 per 1 Billion tokens, or ~$0.00705/Mtok effective) and handles autonomous implementation.
* **TokenBadger Boundary (Pull-Only, Non-Proxy, Non-Eval-Harness):** Per [`charter.md`](../charter.md) and [`tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md) ([`OQ-ARCH4`](../reference/tokenbadger-architecture.md#settled-decisions), [`OQ-ARCH5`](../reference/tokenbadger-architecture.md#settled-decisions)), TokenBadger never sits in the request path, never pushes alerts or triggers failovers, and never runs model evaluation harnesses. TokenBadger supplies pull-only evidence (`tokenbadger quota`, `tokenbadger routes health`, `tokenbadger breakdown`, Brief envelope); external operator scripts or agent harnesses own routing failovers and workhorse qualification runs.

---

## 2. Workload Calibration (The Last 7 Days Proxy)

To evaluate subscriptions against reality, we extract the operator's empirical token consumption from TokenBadger telemetry across the 2026-11-06 – 2026-11-12 calibration window (`breakdown_nov.json` via `tokenbadger breakdown`):

### 2.1 Designer / Architect Tier (Nov 6–12)
| Window Definition | Wonder Full Tokens | Gemini 4 Argon Tokens | Total Designer Tokens | Cache Hit Ratio | Scaled Monthly (52/12 wks) |
| :--- | ---: | ---: | ---: | ---: | :---: |
| **Last 7 Completed Days** *(Nov 6–12)* | 113,821,007 | 1,075,514 | **114,896,521** | 95.2% | **497.88M tokens / mo** |
| **Last 7 Rolling Days** *(Nov 7–13)* | 59,542,297 | 51,301,280 | **110,843,577** | 93.1% | **480.32M tokens / mo** |
| **Prior Calendar Week** *(Nov 2–8)* | 122,732,212 | 18,161 | **122,750,373** | 99.1% | **531.92M tokens / mo** |
| **With Wonder 1.0 Included** *(Nov 6–12)* | 113,821,007 | 1,075,514 | **134,432,015** | 95.8% | **582.54M tokens / mo** |

*Core Observation:* Designer workload averages **~111M – 115M tokens per week** (~480M – 500M tokens/month). It is prompt-cache intensive (93%–99% cache hit) with low output token volume (<1.5% of total).

### 2.2 Workhorse / Implementer Tier (Nov 6–12)
| Model / Route | Weekly Tokens | Share of Workhorse | Typical Role | OpenRouter Rate / Marginal Cost |
| :--- | ---: | :---: | :--- | :--- |
| **DeepSeek V4.1 Flash (`:floor`)** | 1,515,640,123 | 78.8% | Autonomous multi-turn implementation | $7.05 / 1B tokens ($0.00705/Mtok) |
| **Meta Muse Ember** | 206,629,915 | 10.7% | Fast repo scans, lint/test triage | Free on Muse / cheap metered |
| **Meta Muse Spark 1.3** | 173,694,772 | 9.0% | Localized bug repairs, subagents | Free on Muse sub |
| **Google AGY Flash 2.5** | 28,410,358 | 1.5% | Context reconnaissance, indexing | Bundled with AGY ($0 marginal) |
| **Total Workhorse Workload** | **1,924,375,168** | **100.0%** | — | **~8,339.0M tokens / month** |

*Core Observation:* The workhorse tier consumes **~1.92 Billion tokens per week (~8.34 Billion tokens/month)**. Even at DeepSeek's ultra-efficient rate card ($7.05/B), this represents ~$47.70/month of metered spend if unabsorbed by subscription allowances.

---

## 3. Candidate Options & Detailed Dual-Tier Pricing

Every option below operates on the **AGY-First Rule**:
1. **AGY Argon absorbs the first 56.37M tokens / week** (~244.3M / mo) at $0 marginal cost.
2. **AGY Flash/Hydrogen absorbs up to 1.57B tokens / month** of background worker tasks at $0 marginal cost.

### Option A: OpenRouter Metered Pure-Play — Carbon Flex + DeepSeek Flash `:floor`
* **Route:** Keep AGY Pro ($20/mo). Spill excess designer tokens (~58.6M tok/wk) to `google/gemini-4-carbon` on OpenRouter `google-ai-studio/flex`. Spill unabsorbed workhorse tokens (6,765M tok/mo) to DeepSeek Flash `:floor`.
* **Rate Cards:**
  * Carbon Flex: $1.00 / Mtok uncached input, $0.05 / Mtok cache read, $5.00 / Mtok output -> **$0.1322 / Mtok effective** on designer mix.
  * DeepSeek Flash `:floor`: $0.150 / Mtok uncached in, $0.003 / Mtok cached in, $0.600 / Mtok out -> **$0.00705 / Mtok effective** ($7.05 / 1B) on workhorse mix.
* **Monthly Financial Breakdown:**
  * Sunk AGY Pro Subscription: **$20.00 / mo**
  * Designer Spillover (253.6M tok/mo on Carbon Flex): **$33.53 / mo**
  * Workhorse Spillover (6,765.4M tok/mo on DeepSeek Flash): **$47.70 / mo**
  * **Total Monthly Cash: $101.22 / month**
* **Pros:** Highly flexible; zero new subscription commitment; pay purely for marginal tokens; DeepSeek is 100% battle-tested.
* **Cons:** Dual-provider orchestration; flex endpoints subject to preemption during peak load.

### Option B: Upgrade AGY to Google AI Ultra 5× (+$80/mo, $99.99/mo total)
* **Route:** Upgrade existing AGY Pro to Google AI Ultra 5× ($99.99/mo).
* **Capacity & Mechanics:**
  * **Argon Weekly Pool (5×):** **281.85M tokens / week** (~1,221.5M tokens / month). Easily absorbs 100% of designer demand ($0 designer spillover).
  * **Flash/Hydrogen Worker Pool (5×):** **~7,868M tokens / month** (7.87B). Absorbs nearly the entire 8,339M workhorse workload.
  * **Remaining Workhorse Spillover to DeepSeek:** 8,339M - 7,868M = **471M tokens / month** ($3.32/mo).
* **Monthly Financial Breakdown:**
  * Google AI Ultra 5× Subscription: **$99.99 / mo**
  * Designer Spillover: **$0.00 / mo**
  * Workhorse Spillover (471M tok/mo on DeepSeek Flash): **$3.32 / mo**
  * **Total Monthly Cash: $103.31 / month**
* **The Breakthrough Parity:** **Option B costs only $2.09/month more than Option A ($103.31 vs $101.22).** The $80/mo upgrade is almost completely self-funding because the 7.87B Flash pool wipes out ~$44.38/mo in DeepSeek fees and eliminates $33.53/mo in Carbon Flex fees.
* **Pros:** Single CLI toolchain (`agy`); massive headroom for design spikes; eliminates dual-routing orchestration complexity.
* **Cons:** Single-lab monoculture (all Google).

### Option C: Add OpenAI Codex Subscription — ChatGPT Prolite ($100/mo, $120/mo total)
* **Route:** Keep AGY Pro ($20/mo) + add ChatGPT Prolite ($100/mo) for `gpt-6-astra`.
* **Capacity:** 56.4M tok/wk Argon (AGY) + 236.35M tok/wk Astra (Prolite) = **292.7M tokens / week total designer capacity** ($0 designer spillover).
* **Workhorse Mechanics:** Sol/Luna burn at ~5.6× lower quota than Astra, yielding **~4.3B tokens/month of Sol/Luna capacity**.
* **Monthly Financial Breakdown:**
  * **Variant C1 (DeepSeek Sole Implementer):** $120.00 sub + $47.70 DeepSeek = **$167.70 / month**.
  * **Variant C2 (Sol Absorbs 4.3B Workhorse Tokens):** $120.00 sub + $17.30 DeepSeek = **$137.30 / month**.
* **Pros:** True multi-lab architectural diversity (OpenAI + Google); frontier-grade reasoning on Astra.
* **Cons:** Highest cash spend ($137 – $168/mo, a +$34 to +$66/mo premium over Google-centric paths).

### Option D: Add Meta Muse Pro Subscription ($50/mo, $70/mo total)
* **Route:** Keep AGY Pro ($20/mo) + add Meta Muse ($50/mo Pro/Contributor) for Wonder Full/1.0 and Spark 1.3.
* **Capacity:** 56.4M tok/wk Argon (AGY) + high-quota Wonder Full/1.0 ($0 designer spillover).
* **Monthly Financial Breakdown:**
  * **Variant D1 (DeepSeek Sole Implementer):** $70.00 sub + $47.70 DeepSeek = **$117.70 / month**.
  * **Variant D2 (Spark 1.3 / Ember Workhorse):** $70.00 sub + $0.00 DeepSeek = **$70.00 / month**.
* **Pros:** Flat $70/mo if Spark 1.3 qualifies as a workhorse.
* **Cons:** Wonder Full exhibits known blind spots on formal mathematical/physical logic compared to Argon/Astra.

### Option E: The $15/mo Muse Starter + Carbon Flex Hybrid (Cost-Optimal & Pure Gemini Architecture)
* **Route:** Keep AGY Pro ($20/mo) + add Meta Muse Starter ($15/mo) strictly for **Ember as the Workhorse**. Route all excess designer tokens (~58.6M tok/wk) to **Gemini 4 Carbon Flex on OpenRouter**.
* **Architecture:**
  * **Designer Tier:** 100% Gemini 4 architecture. The first 56.4M tok/wk runs on AGY Argon ($0), and excess runs on Carbon Flex ($0.1322/Mtok). **No Wonder Full compromise on DSP/math.**
  * **Workhorse Tier:** Muse Ember handles the bulk of workhorse loops under the $15 subscription ($0 marginal cost).
  * **Safety Valve / Fallback:** Any tasks that fail compiler gates or cross the 200k context cliff spill over to OpenRouter DeepSeek Flash `:floor`.
* **Monthly Financial Breakdown:**
  * Sunk Subscriptions: $20.00 (AGY Pro) + $15.00 (Muse Starter) = **$35.00 / mo**
  * Designer Spillover (253.6M tok/mo on Carbon Flex): **$33.53 / mo**
  * Workhorse Execution:
    * **Best Case (100% Ember Success):** $0.00 DeepSeek -> **$68.53 / month total cash**.
    * **Realistic Case (70% Ember, 30% DeepSeek Fallback):** 30% of $47.70 = $14.31 DeepSeek -> **$82.84 / month total cash**.
    * **Worst Case (100% Ember Failure -> DeepSeek):** $47.70 DeepSeek -> **$116.23 / month total cash**.
* **Pros:**
  * **Lowest viable total cash spend ($68.53 – $82.84 / mo)** — saves **~$18 – $33 / month** vs Option A and Option B.
  * **Maintains 100% Gemini 4 architectural purity** for design.
  * Tiny subscription commitment ($15/mo) with maximum downside risk of only $15.
* **Cons:** Ember subject to 200k token 3× quota cliff; requires external gating so Ember does not loop on compiler errors.

---

## 4. Head-to-Head Total Cost Comparison Matrix

All figures represent scaled monthly totals under empirical demand (497.9M Designer tokens/mo, 8,339.0M Workhorse tokens/mo):

| Option | Fixed Sub Fees | Designer Route | Workhorse Route | Total Monthly Cash | Delta vs. Option A | Primary Advantage / Trade-Off |
| :--- | :---: | :--- | :--- | :---: | :---: | :--- |
| **Option A: AGY Pro + Flex + DeepSeek** | $20.00 | AGY Argon + Carbon Flex ($33.53) | DeepSeek Flash `:floor` ($47.70) | **$101.22 / mo** | Baseline | **Zero new commitments**; 100% proven; flex preemption risk |
| **Option B: AGY Ultra 5× + DeepSeek** | $99.99 | AGY Argon (100% covered) | 7.8B AGY Flash + DeepSeek ($3.32) | **$103.31 / mo** | **+$2.09 / mo** | **Virtual cost parity with Option A**; single toolchain; 7.8B Flash pool |
| **Option E: AGY Pro + Muse $15 + Flex** | **$35.00** | **AGY Argon + Carbon Flex ($33.53)** | **Muse Ember + DeepSeek fallback** | **$68.53 – $82.84** | **-$18 to -$33 / mo** | **Lowest total spend**; preserves Gemini 4 design; $15 risk |
| **Option D2: AGY Pro + Muse $50 Pro** | $70.00 | AGY Argon + Wonder Full ($0.00) | Spark 1.3 / Ember ($0.00) | **$70.00 / mo** | -$31.22 / mo | Flat $70 fee; requires accepting Wonder Full for design |
| **Option C2: AGY Pro + Prolite (Sol WH)** | $120.00 | AGY Argon + Astra ($0.00) | Sol 6.1 + DeepSeek ($17.30) | **$137.30 / mo** | +$36.08 / mo | OpenAI frontier reasoning on Astra; multi-lab diversity |
| **Option C1: AGY Pro + Prolite (DS WH)** | $120.00 | AGY Argon + Astra ($0.00) | DeepSeek Flash `:floor` ($47.70) | **$167.70 / mo** | +$66.48 / mo | Astra design; DeepSeek handles all implementation loops |

```mermaid
xychart-beta
    title "Total Monthly Cash Spend by Strategy (USD / Month)"
    x-axis ["Option E (Muse $15+Flex)", "Option D2 (Muse $50)", "Option A (Flex+DS)", "Option B (Ultra 5x)", "Option C2 (Prolite+Sol)", "Option C1 (Prolite+DS)"]
    y-axis "Total Monthly Cost ($)" 0 --> 180
    bar [68.53, 70.00, 101.22, 103.31, 137.30, 167.70]
```

---

## 5. Workhorse Model Evaluation & Qualification Matrix

The financial comparison proves that **workhorse absorption is what drives total cash spend**. A candidate workhorse must be evaluated across both its economic efficiency and its agentic execution capabilities:

| Candidate Workhorse | Lab / Provider | Effective Cost / 1B Tokens | Agentic Coding Score | Context Window | Key Capabilities & Limitations |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **DeepSeek V4.1 Flash (`:floor`)** | DeepSeek / StreamLake | **$7.05** | **77.3** | 128k | **The Benchmark Implementer.** Pinned to StreamLake; 98%+ cache hit; excellent multi-turn tool calling and git repair. |
| **DeepSeek V4.1 Flash (`:particle-flex`)** | DeepSeek / Particle AI | **$4.43** *(paper)* | — | 128k | **Disqualified on Cache Evictions.** Lowest list rate card ($0.03 in / $0.005 cr, paper MPI 0.0509), but failed qualification due to severe cache drops (72.7 resets/1k turns, 24% of spend burned on cold re-reads, realized MPI 0.170). |
| **Meta Muse Ember** | Meta (Muse $15 sub) | **$0.00** *(on sub)* | **68.4** | 64k | **Rapid Scout / Triage.** Fast symbol/file search; suffers from state drift in multi-turn test/compiler loops; subject to 200k token 3× quota cliff. |
| **Gemini 2.5 Flash / Hydrogen** | Google (AGY / Ultra) | **$0.00** *(bundled)* | **76.1** | 1.0M | **Massive Context Recon.** 1.57B (Pro) or 7.87B (Ultra) pool. Unmatched for whole-repo search, AST ingestion, and test logs. |
| **GPT-6 Luna / Sol** | OpenAI (Codex Prolite) | **$0.00** *(within quota)* | **75.4** (Luna) / **79.2** (Sol) | 128k | **High-Fidelity Coding.** Burns at 5.6× lower quota than Astra. Sol matches frontier models on syntax and refactoring. |
| **Meta Muse Spark 1.3** | Meta (Muse $50 sub) | **$0.00** *(on sub)* | **71.8** *(Coding 90.2)* | 128k | **Primary Muse Implementer.** High throughput; strong code syntax; far superior to Ember for modifying code and passing compiler gates. |

### Qualification Protocol for Autonomous Tool Loops ([`OQ-SR3`](#decision-ledger))
Before routing code mutation traffic away from DeepSeek Flash `:floor`, any candidate workhorse must pass an **external** local repo qualification run (outside TokenBadger's program boundary per [`charter.md`](../charter.md)) plus a TokenBadger cache-stability check:
1. **Tool Invocation Fidelity:** At least 99% syntax validity on JSON tool calls across 100 consecutive turns.
2. **Local Regression Gate:** 20 localized bug repairs run under the repository's test and lint suite (`go test ./...` and `golangci-lint`) with at least 90% first-pass pass rate.
3. **Recovery on Failure:** When a compiler or test error is returned, the model inspects the error trace, applies the patch, and re-runs without looping or hallucinations.
4. **Cache-Stability Check (TokenBadger):** Verify empirical cache retention via `tokenbadger routes health` so cold-cache evictions do not invert paper MPI savings (as occurred on Particle AI).

---

## 6. Open Questions

1. 💬 **OQ-SR1: Which subscription and routing strategy should be adopted above the $20/mo AGY Pro baseline?**

   Four concrete monthly spending paths fit the calibrated workload ([§4](#4-head-to-head-total-cost-comparison-matrix)):
   - **Option E (Muse $15 Starter + Carbon Flex @ $68.53–$82.84/mo):** Lowest total cash; keeps 100% Gemini 4 design; trials Ember on workhorse loops with DeepSeek fallback ($15 downside risk).
   - **Option B (AGY Ultra 5× @ $103.31/mo):** Single Google `agy` toolchain, 282M/wk Argon, 7.87B Flash pool, almost identical cost to pure metered.
   - **Option A (Carbon Flex + DeepSeek Pure-Play @ $101.22/mo):** Zero new subscription commitments; pay purely for marginal tokens.
   - **Option C (AGY Pro + OpenAI Prolite @ $137.30–$167.70/mo):** Adds multi-lab diversity (Astra + Argon) for a +$34–$66/mo premium.

   <!-- vantage: question id=OQ-SR1 leaning="Trial Option E ($15 Muse Starter + Carbon Flex) for one month; if Ember fails local qualification, default to Option B (AGY Ultra 5x) for single-toolchain simplicity, reserving Option C only for projects requiring multi-lab cross-examination." -->

   _Leaning:_ Trial Option E ($15 Muse Starter + Carbon Flex) for one month; if Ember fails local qualification, default to Option B (AGY Ultra 5×) for single-toolchain simplicity, reserving Option C only for projects requiring multi-lab cross-examination.

   **Answer:**
   > _(empty — fill in when decided)_

---

## Decision Ledger

| ID | Decision | Date | Settled in |
| :--- | :--- | :--- | :--- |
| OQ-SR2 | Use a tiered base-plus-spill workhorse split: exhaust sunk $0-marginal subscription pools (AGY Flash, Muse Ember, Sol) first for every role where the model clears qualification, and spill unqualified roles, failed compiler loops, 200k-cliff prompts, or overflow to pinned DeepSeek Flash `:floor` (designer decision; owner may overturn — follows the base-plus-spill rule in [`price-model.md`](../reference/price-model.md) and subsumes DeepSeek-only mutation as the fallback when a candidate fails qualification). | 2026-12-07 | [§1](#1-context-and-invariants) |
| OQ-SR3 | Gate workhorse code-mutation privileges with an external 20-task local repo regression harness (`go test ./...`, `golangci-lint`) plus `tokenbadger routes health` cache-stability verification rather than synthetic LiveBench scores alone; keep the eval harness outside TokenBadger's binary (designer decision; owner may overturn — aligns with [`charter.md`](../charter.md) and [`OQ-ARCH4`](../reference/tokenbadger-architecture.md#settled-decisions)). | 2026-12-07 | [§5](#5-workhorse-model-evaluation--qualification-matrix) |

---

## 7. Next Steps

1. **Rule on [`OQ-SR1`](#OQ-SR1):** Choose between the Option E $15 trial, Option B (AGY Ultra 5×), Option A (pure metered), or Option C (multi-lab Prolite).
2. **Run External Workhorse Qualification ([`OQ-SR3`](#decision-ledger)):** Run the 20-task local repo repair gate on **Muse Ember** and **Gemini 2.5 Flash** outside TokenBadger and check cache retention with `tokenbadger routes health`.
3. **Wire External Spillover Polling:** Have the operator's routing script poll TokenBadger's pull-only quota surface (`tokenbadger quota` / Brief envelope) to switch spillover routes cleanly when weekly Argon utilization crosses 85% (TokenBadger itself remains pull-only per [`tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md)).
