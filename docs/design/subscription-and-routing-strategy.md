---
title: "Subscription and Routing Strategy: Designer Seats, Workhorse Backstops, and Capacity Economics"
status: in-review
stage: DRAFT
date: 2026-11-13
tags: [design, pricing, subscriptions, routing, tokenbadger, openrouter, astra, argon, deepseek, carbon-flex, ai-ultra, muse-ember]
summary: "Decision document evaluating subscription additions and metered routing strategies on top of the fixed $20/mo AGY baseline, integrating both designer (~115M tokens/week) and high-volume workhorse (~1.92B tokens/week) economics, including the $15/mo Muse Ember hybrid."
vantage:
  status-chip: true
---

# Subscription and Routing Strategy: Designer Seats, Workhorse Backstops, and Capacity Economics

**Status:** 2026-11-13. DRAFT — awaiting user rulings on [OQ-1](#oq-1-designer-tier-routing-strategy) through [OQ-4](#oq-4-workhorse-evaluation-and-qualification-protocol). Calibrated against Tokenbadger telemetry and the Personal Pricing Index ([personal-pricing-index.md](docs/reference/personal-pricing-index.md)).

> [!IMPORTANT]
> **Executive Summary:** The operator maintains an unconditional **$20/month Google Antigravity (AGY)** baseline, using its quotas first at $0 marginal cost. When evaluating the total development workload across **both** the Designer tier (~115M tokens/week) and the high-volume Workhorse tier (~1.92B tokens/week):
> * **Option A (Metered Pure-Play — Carbon Flex + DeepSeek):** Costs **$101.22 / month** ($20 sub + $33.53 Carbon Flex + $47.70 DeepSeek). Zero new sub lock-in; proven reliability.
> * **Option B (Google AI Ultra 5× Upgrade):** Costs **$103.31 / month** ($99.99 sub + $0.00 designer + $3.32 DeepSeek). **Virtually identical cost to Option A (+$2.09/mo)** because the 7.87B Flash pool absorbs ~$44/mo in DeepSeek fees.
> * **Option E (The $15 Muse Ember + Carbon Flex Hybrid):** Costs **$68.53 / month** ($20 AGY + $15 Muse + $33.53 Carbon Flex + $0 Ember). Saves **~$32.70 / month** while preserving 100% Gemini 4 architecture for design, provided Ember handles workhorse loops without crossing the 200k context cliff.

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
* **DeepSeek Flash `:floor` is the universal metered backstop.** Pinned to StreamLake on OpenRouter (Era 2), it operates at a 98%+ cache hit rate ($7.05 per 1 Billion tokens, or ~$0.00705/Mtok effective) and handles autonomous implementation.

---

## 2. Workload Calibration (The Last 7 Days Proxy)

To evaluate subscriptions against reality, we extract the operator's actual empirical token consumption from Tokenbadger telemetry across the last 7 days (`breakdown_nov.json` via `./cmd/tokenbadger breakdown`):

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
  * Carbon Flex: $1.00 / Mtok uncached input, $0.05 / Mtok cache read, $5.00 / Mtok output $\to$ **$0.1322 / Mtok effective** on designer mix.
  * DeepSeek Flash `:floor`: $0.150 / Mtok uncached in, $0.003 / Mtok cached in, $0.600 / Mtok out $\to$ **$0.00705 / Mtok effective** ($7.05 / 1B) on workhorse mix.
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
  * **Flash/Hydrogen Worker Pool (5×):** **~7,868M tokens / month** (7.87B). Absorbs nearly the entire 8,339M workhorse workload!
  * **Remaining Workhorse Spillover to DeepSeek:** 8,339M - 7,868M = **471M tokens / month** ($3.32/mo).
* **Monthly Financial Breakdown:**
  * Google AI Ultra 5× Subscription: **$99.99 / mo**
  * Designer Spillover: **$0.00 / mo**
  * Workhorse Spillover (471M tok/mo on DeepSeek Flash): **$3.32 / mo**
  * **Total Monthly Cash: $103.31 / month**
* **The Breakthrough Parity:** **Option B costs only $2.09/month more than Option A ($103.31 vs $101.22)!** The $80/mo upgrade is almost completely self-funding because the 7.87B Flash pool wipes out ~$44.38/mo in DeepSeek fees and eliminates $33.53/mo in Carbon Flex fees.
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
* **Cons:** Highest cash spend ($137 – $168/mo).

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
  * **Designer Tier:** 100% Gemini 4 architecture! The first 56.4M tok/wk runs on AGY Argon ($0), and excess runs on Carbon Flex ($0.1322/Mtok). **No Wonder Full compromise on DSP/math.**
  * **Workhorse Tier:** Muse Ember handles the bulk of workhorse loops under the $15 subscription ($0 marginal cost).
  * **Safety Valve / Fallback:** Any tasks that fail compiler gates or cross the 200k context cliff spill over to OpenRouter DeepSeek Flash `:floor`.
* **Monthly Financial Breakdown:**
  * Sunk Subscriptions: $20.00 (AGY Pro) + $15.00 (Muse Starter) = **$35.00 / mo**
  * Designer Spillover (253.6M tok/mo on Carbon Flex): **$33.53 / mo**
  * Workhorse Execution:
    * **Best Case (100% Ember Success):** $0.00 DeepSeek $\to$ **$68.53 / month total cash**.
    * **Realistic Case (70% Ember, 30% DeepSeek Fallback):** 30% of $47.70 = $14.31 DeepSeek $\to$ **$82.84 / month total cash**.
    * **Worst Case (100% Ember Failure $\to$ DeepSeek):** $47.70 DeepSeek $\to$ **$116.23 / month total cash**.
* **Pros:**
  * **Lowest viable total cash spend ($68.53 – $82.84 / mo)** — saves **~$18 – $33 / month** vs Option A and Option B.
  * **Maintains 100% Gemini 4 architectural purity** for design.
  * Tiny subscription commitment ($15/mo) with maximum downside risk of only $15.
* **Cons:** Ember subject to 200k token 3× quota cliff; requires gating to ensure Ember doesn't loop on compiler errors.

---

## 4. Head-to-Head Total Cost Comparison Matrix

All figures represent scaled monthly totals under empirical demand (497.9M Designer tokens/mo, 8,339.0M Workhorse tokens/mo):

| Option | Fixed Sub Fees | Designer Route | Workhorse Route | Total Monthly Cash | Delta vs. Option A | Primary Advantage / Trade-Off |
| :--- | :---: | :--- | :--- | :---: | :---: | :--- |
| **Option A: AGY Pro + Flex + DeepSeek** | $20.00 | AGY Argon + Carbon Flex ($33.53) | DeepSeek Flash `:floor` ($47.70) | **$101.22 / mo** | Baseline | **Zero new commitments**; 100% proven; flex preemption risk |
| **Option B: AGY Ultra 5× + DeepSeek** | $99.99 | AGY Argon (100% covered) | 7.8B AGY Flash + DeepSeek ($3.32) | **$103.31 / mo** | **+$2.09 / mo** | **Virtual cost parity with Option A!** Single toolchain; 7.8B Flash pool |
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

### Qualification Protocol for Autonomous Tool Loops
Before routing code mutation traffic away from DeepSeek Flash `:floor`, any candidate workhorse must satisfy three automated gates:
1. **Tool Invocation Fidelity:** $\ge 99\%$ syntax validity on JSON tool calls across 100 consecutive turns.
2. **Local Regression Gate:** 20 localized bug repairs run under the repository's test suite (`go test ./...`) with $\ge 90\%$ first-pass pass rate.
3. **Recovery on Failure:** When a compiler or test error is returned, the model must inspect the error trace, apply the patch, and re-run without looping or hallucinations.

---

## 6. Open Questions (Decision Ledger)

### 💬 `OQ-1`: Designer Tier Routing Strategy
* **Question:** Between the three leading contenders—Option A (Metered Pure-Play @ $101/mo), Option B (AGY Ultra 5× @ $103/mo), and Option E (Muse $15 + Carbon Flex @ $68.50/mo)—which architectural path should be adopted?
* **Options:**
  * **Option 1 (Option E — Muse $15 + Flex @ $68.53/mo):** Lowest total cash spend. Preserves 100% Gemini 4 architecture for design; uses Ember for workhorse loops with DeepSeek fallback.
  * **Option 2 (Option B — AGY Ultra 5× @ $103.31/mo):** Single Google toolchain (`agy`), massive 282M/wk Argon ceiling, 7.87B Flash pool, zero spillover orchestration.
  * **Option 3 (Option A — Carbon Flex Pure-Play @ $101.22/mo):** Zero new subscriptions, 100% pay-as-you-go, DeepSeek is 100% battle-tested.
* **Leaning:** Test **Option E** on a 1-month $15 trial. If Ember successfully handles workhorse loops, lock in the $33/mo savings. If Ember proves too brittle, default to **Option B** for single-toolchain simplicity.

### 💬 `OQ-2`: Workhorse Implementer Sourcing
* **Question:** How should high-volume workhorse execution be distributed between bundled subscription pools (Flash/Sol/Ember) and DeepSeek Flash `:floor`?
* **Options:**
  * **Option 1 (Tiered Split):** Exhaust bundled subscription pools (AGY Flash or Muse Ember) for reconnaissance and first-pass code edits, spilling residual multi-turn loops to DeepSeek Flash `:floor`.
  * **Option 2 (DeepSeek Sole Backstop):** Use bundled Flash/Ember strictly for read-only scouting, routing 100% of code mutation loops to DeepSeek Flash `:floor`.
* **Leaning:** Option 1. Bundled tokens have zero marginal cost; utilizing them directly reduces metered API bills.

### 💬 `OQ-3`: Model Redundancy and Architectural Diversity
* **Question:** Is independent multi-lab validation (Astra vs. Argon) worth the +$34 – $66/month premium over Google-centric solutions?
* **Options:**
  * **Option 1 (Google Monoculture):** Rely entirely on Gemini 4 (Argon for design, Carbon Flex for backup, Flash for workers).
  * **Option 2 (Multi-Lab Pair):** Pair AGY Pro with OpenAI Prolite for multi-lab cross-examination.
* **Leaning:** Option 1 unless current projects involve safety-critical or adversarial logic where a single lab's blind spots present unacceptable risk.

### 💬 `OQ-4`: Workhorse Evaluation and Qualification Protocol
* **Question:** What test harness should gate candidate workhorses (Flash, Luna, Spark, Ember) before granting them code mutation privileges?
* **Options:**
  * **Option 1 (Repo Gate):** 20 standard bug repairs evaluated against `go test ./...` and `golangci-lint`.
  * **Option 2 (LiveBench Synthetic):** Accept models scoring $\ge 75.0$ on LiveBench Agentic Coding without local gating.
* **Leaning:** Option 1. Synthetic benchmarks do not capture repo-specific build tools, flags, and error formats.

---

## 7. Next Steps & Action Plan

1. **Rule on `OQ-1`:** Confirm whether to trial Option E ($15 Muse Starter + Carbon Flex @ $68.53/mo) or adopt Option B ($103.31/mo AGY Ultra).
2. **Execute Workhorse Qualification Test (`OQ-4`):** Run the 20-task local repo repair benchmark on **Muse Ember** and **Gemini 2.5 Flash** to measure first-pass compiler success rates.
3. **Implement Spillover Monitoring:** Ensure Tokenbadger alerts when weekly Argon quota crosses 85% to trigger spillover failovers smoothly.
