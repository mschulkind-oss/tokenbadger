---
title: "LiveBench 2.0 Evaluation: The Multi-Turn Agentic Shuffle, Muse Model Breakdown, and the Cost-to-Autonomy Frontier"
author: "Antigravity (livebench-research)"
date: 2026-10-15
status: in-review
tags: [research, livebench, benchmark, muse, deepseek, codex, gemini-argon, agentic-coding]
summary: "An evaluation of LiveBench 2.0 (Release 2026-10-14), dissecting the transition from short-horizon academic tasks to five multi-turn agentic suites. We analyze why Thinking Machines' Muse models (Spark 1.3 and Wonder 1.0) collapse in the Agentic suite (40.4 and 53.2) despite near-frontier Coding (90.2) and Reasoning (89.7-90.6), isolate the token emission and state-drift failure modes, document the scraping pipeline, and compare Muse against DeepSeek V4.1 Flash, OpenAI GPT-6/Codex, and Gemini 4 Argon."
vantage:
  status-chip: true
---

# LiveBench 2.0 Evaluation: The Multi-Turn Agentic Shuffle, Muse Model Breakdown, and the Cost-to-Autonomy Frontier

**Status:** RESEARCH, 2026-10-15. Verified directly from primary benchmark assets at [livebench.ai](https://livebench.ai/) on 2026-10-15 via headless browser inspection and automated scraper ingestion. All dollar figures reflect LiveBench's standardized list-price card for comparative ordering, not private project invoices.

> [!IMPORTANT]
> **The executive thesis.** LiveBench 2.0 fundamentally overhauled the leaderboard by replacing short-horizon synthetic tasks with five long-horizon, tool-using agentic suites. Muse Spark 1.3 and Wonder 1.0 score poorly in **Agentic** (40.4 and 53.2) not because they cannot code—Spark scores **90.2 in Coding**, outperforming Gemini 4 Argon and DeepSeek—but because they suffer from **terse output termination, lack of state-reconciliation loops, and catastrophic drift in multi-turn stateful operations** (scoring 6.9 and 20.8 on simulated multi-month operational tasks). In an orchestrated harness with deterministic gates (`just done`), Muse Spark is a sharp code engine, but at **$0.974 per successful task**, it remains economically dominated by DeepSeek V4.1 Flash at **$0.134**.

**Reads with:** [model-choice.md](./model-choice.md) (the implementer cost frontier and the turns-versus-rate trap), [benchmark-scoring.md](./benchmark-scoring.md) (gates, variance arithmetic, and why public benchmarks cannot substitute for private gates), [planner-implementer-split.md](./planner-implementer-split.md) (cost per completed task), and [price-model.md](../reference/price-model.md) (the recorded verdict and effective route cost).

**Needs your ruling:** [OQ-LB1](#OQ-LB1), [OQ-LB2](#OQ-LB2).

> [!IMPORTANT]
> **Addendum, 2026-10-18 — the dataset was revised in place.** Every number in this document is from the 2026-10-14 capture. LiveBench revised the same `2026_09_02` dataset afterwards: it added three model rows (`deepseek-v4.1-flash-1017`, `muse-spark-open`, `beam-1.0`) and re-ran or re-graded many existing rows. The refreshed capture is archived at [data/livebench/2026-10-18](../../data/livebench/2026-10-18) and the derived role rankings were regenerated from it ([role-based rankings §2.6](../reference/role-based-model-rankings.md#26-what-changed-in-the-2026-10-18-refresh)).
>
> DeepSeek V4.1 Flash is the largest mover. Its re-run changed Design 77.0 → 79.2, Research 85.3 → 86.8, Browser 83.3 → 84.0, Coding 85.4 → 90.2, and Agentic 43.8 → 40.1, for an overall 77.3 → 78.0 (rank 11 → 12, cost per successful task $0.134 → $0.107). The separately named `deepseek-v4.1-flash-1017` entry posts overall **79.2** (rank 10) at the same $0.15/$0.60 list price. Because LiveBench reports one run per row, these are different runs of the same benchmark row, not a measured model upgrade; the Muse failure-mode analysis in §3 below remains a statement about the 2026-10-14 run.

---

## 1. The Benchmark Overhaul: Why All the Models Got Shuffled

On 2026-10-14, LiveBench published **LiveBench 2.0**, updating the entire leaderboard and retiring the legacy LiveBench 1.0 task pool.

### 1.1 From synthetic questions to long-horizon agentic environments

In LiveBench 1.0 (spanning June 2024 through June 2026), the benchmark was dominated by short-horizon, single-turn prompts: synthetic competitive math (`AMPS_Hard`, `olympiad`), short code completion (`code_completion`, `code_generation`), and isolated logic puzzles (`zebra_puzzle`, `theory_of_mind`). Models could top the leaderboard by excelling at single-shot inference or aggressive reasoning scratchpads without ever maintaining persistent application state across time.

LiveBench 2.0 inverted this design. Five of the seven suites now evaluate **multi-turn, tool-using autonomous workflows**:

| Suite | Tasks | Nature of the work | Grading mechanism |
| :--- | ---: | :--- | :--- |
| **Agentic** (Long-Horizon) | 18 | Multi-turn applications: maintain payroll/compliance apps, run operations across simulated months, repair physics simulators, optimize compilers. | Deterministic grading against hidden tests and simulated outcomes. |
| **Coding** | 29 | Real-world bug fixes taken from merged GitHub pull requests on frozen production repositories (API integration, agent loops, cloud infra, UX). | Deterministic execution of repo test suite; regression breaks score 0. |
| **Browser Use** | 25 | Multi-step interactive workflows in live web apps (e-commerce, Jira-style boards, calendars, wiki) driven by screenshot perception. | Verification of resulting application database and UI state. |
| **Research** | 22 | Open-ended analytical briefs with attached files (legal filings, corporate tax, regulatory compliance) requiring cited sourcing. | Multi-dimensional rubric evaluation. |
| **Design** | 25 | Typeset document generation to strict briefs: Word documents (DOCX), publication PDFs, and presentation decks (PPT). | Automated visual and structural document rendering checks. |
| **Data Analysis** | 150 | Short tabular questions (consecutive event detection, obfuscated joins, schema reformats). | Exact string/numerical ground truth. |
| **Reasoning** | 202 | Single-turn logic, spatial, and theory-of-mind puzzles without external tools. | Exact answer ground truth. |

### 1.2 The resulting leaderboard reshuffle

The table below is the **2026-10-14 capture**; see the addendum above for the 2026-10-18 revision.

Because the overall score is computed as the **unweighted arithmetic mean across the seven suites**, models that excelled only at isolated math/logic suffered substantial drops, while models built for multi-turn tool interaction surged:

| Rank | Model | Overall | Agentic | Reasoning | Coding | Browser | Data | Research | Design | Cost / Success |
| :-: | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | **Claude Fable 5.1** | **88.0** | 80.8 | 91.7 | **97.7** | **100.0** | 80.3 | 82.0 | 83.4 | $4.526 |
| 2 | **Claude Opus 5.5** | **86.5** | **85.0** | 92.2 | 96.3 | 80.0 | 80.3 | 85.0 | **86.9** | $4.216 |
| 3 | **GPT-6 Astra** | **86.1** | 82.4 | 92.7 | 93.7 | 84.0 | 83.0 | 85.2 | 82.0 | $3.442 |
| 4 | **GPT-6.1 Sol** | **85.4** | 73.0 | 92.6 | 96.0 | 88.0 | 82.7 | 83.5 | 82.1 | $0.734 |
| 5 | **Gemini 4 Argon** | **84.1** | 69.9 | **95.1** | 89.7 | 92.0 | **85.2** | 83.1 | 73.7 | $1.830 |
| 6 | **Claude Fable 5** | **83.6** | 53.2 | 89.7 | 98.3 | 92.0 | 80.5 | 86.9 | 84.7 | $5.505 |
| 7 | **Claude Sonnet 5.5** | **82.5** | 78.8 | 91.6 | 94.7 | 84.0 | 59.5 | 83.6 | 85.0 | $3.805 |
| 8 | **Claude Opus 5** | **82.1** | 62.1 | 91.2 | 90.8 | 84.0 | 74.6 | 88.9 | 83.0 | $3.907 |
| 9 | **GPT-6 Sol** | **81.9** | 66.9 | 88.7 | 93.1 | 92.0 | 81.2 | 69.3 | 82.2 | $1.099 |
| 10 | **Muse Wonder 1.0** | **78.1** | **53.2** | 90.6 | 86.2 | 72.0 | 81.6 | **88.0** | 75.1 | $1.807 |
| 11 | **DeepSeek V4.1 Flash** | **77.3** | **43.8** | 86.7 | 85.4 | 83.3 | 79.3 | 85.3 | 77.0 | **$0.134** |
| 15 | **Muse Spark 1.3** | **74.9** | **40.4** | 89.7 | 90.2 | 81.0 | 79.6 | 68.6 | 74.8 | $0.974 |
| 19 | **Claude Haiku 5.5** | **74.5** | 56.6 | 84.6 | 84.5 | 88.0 | 51.8 | 73.7 | 82.2 | $0.211 |
| 34 | **Muse Spark 1.2** | **61.8** | **21.3** | 90.0 | 80.6 | 29.4 | 76.5 | 67.7 | 67.1 | $0.805 |

---

## 2. Scraping Pipeline and Dataset Architecture

To support offline analytics and reproducible comparisons without fragile manual exports, the workspace maintains an automated extraction script in [`scripts/scrape-livebench.py`](../../scripts/scrape-livebench.py), validated by unit tests in [`scripts/test_scrape_livebench.py`](../../scripts/test_scrape_livebench.py).

### 2.1 Static data assets

LiveBench serves its entire React frontend state from a set of versioned static assets in `/`:

- `table_<date>.csv`: Matrix of models and raw suite scores (0–100).
- `cost_<date>.csv`: Per-suite token counts (`avg_input_tokens`, `avg_output_tokens`), pricing per million (`input_price_per_million`, `output_price_per_million`), and task counts (`nq_<suite>`).
- `categories_<date>.json`: Declarative mapping of display categories to table columns.
- `breakdown_<date>.json`: Hierarchical JSON containing task counts, glosses, and individual subcategory scores for every evaluated model.
- `notes_<date>.json`: Official release changelog and grading constraints.

For LiveBench 2.0, the current production asset slug is `2026_09_02` (released live on `2026-10-14`; revised in place since — see the addendum above). Historical v1 releases are archived under `/v1/table_<date>.csv`.

### 2.2 CLI tool usage

```bash
# Fetch and compute a LiveBench 2.0 leaderboard snapshot, labeled with the capture date
python3 scripts/scrape-livebench.py --release-label 2026-10-18 --summary

# Fetch all historical LiveBench v1 releases for longitudinal analysis
python3 scripts/scrape-livebench.py --all-releases

# Run automated tests
python3 -m unittest scripts/test_scrape_livebench.py
```

Scraped artifacts land in `data/livebench/<capture-date>/` with a stable pointer at `data/livebench/latest`. The `--release-label` flag exists because LiveBench revises the current slug in place: a refresh is archived beside the earlier snapshot instead of overwriting it. The 2026-10-14 and 2026-10-18 captures are both retained.

---

## 3. Dissecting the Muse Models: Spark and Wonder in the Crosshairs

The central paradox in the user's inquiry: **Why do Muse Spark 1.3 and Muse Wonder 1.0 score so poorly in Agentic (40.4 and 53.2), and what does that actually mean?**

### 3.1 The score divergence

Thinking Machines' Muse models show one of the largest capability splits across the entire benchmark:

```mermaid
xychart-beta
    title "Muse Spark 1.3: Suite Performance Gap"
    x-axis ["Coding", "Reasoning", "Browser", "Data", "Design", "Research", "Agentic"]
    y-axis "Score (0-100)" 0 --> 100
    bar [90.2, 89.7, 81.0, 79.6, 74.8, 68.6, 40.4]
```

- **Muse Spark 1.3 Coding (90.2)** is higher than Gemini 4 Argon (89.7), higher than Muse Wonder 1.0 (86.2), and higher than DeepSeek V4.1 Flash (85.4). On single bug fixes in complex production repositories, Spark 1.3 is top-tier.
- **Muse Wonder 1.0 Reasoning (90.6)** is near frontier level, posting 100.0 on zebra deduction puzzles and 96.0 on spatial reasoning.
- Yet on **Agentic (Long-Horizon)**, Spark 1.3 collapses to **40.4** and Wonder to **53.2**.

### 3.2 Granular autopsy of the 18 Agentic tasks

The Agentic suite comprises 18 long-running tasks across five distinct subcategories. Isolating the subcategory scores reveals exactly where the failure occurs:

| Subcategory | Tasks | Nature of task | Wonder 1.0 | Spark 1.3 | Spark 1.2 | Opus 5.5 | Astra | DeepSeek V4.1 | Argon |
| :--- | ---: | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **Systems Engineering** | 3 | Build compiler from spec, fix physics simulator, incident triage | **88.8** | **69.9** | 67.9 | 98.1 | 98.3 | 85.9 | 97.6 |
| **Performance Optimisation** | 4 | Make compiler output faster, tighten workshop schedules | **65.4** | **61.5** | 36.7 | 87.6 | 75.1 | 60.0 | 68.4 |
| **Finance & Compliance Apps** | 4 | Keep payroll/tax/audit records correct through rule changes | **45.8** | **29.2** | 4.2 | 100.0 | 100.0 | 25.7 | 91.7 |
| **Operations & Commerce Apps**| 4 | Maintain ticketing/stock apps as business requirements shift | **45.8** | **33.3** | 4.2 | 87.5 | 100.0 | 38.5 | 66.7 |
| **Long-Run Operations** | 3 | Run codebase through simulated months of data releases & closes | **20.8** | **6.9** | 0.0 | 45.4 | 29.1 | 11.1 | 19.4 |

### 3.3 Root failure mechanisms

The subcategory divergence proves that Muse models do not fail at programming logic or systems architecture. Rather, they fail when three specific conditions compound:

#### 1. The Token Output Deficit and Terse Early Exit
From `cost_2026_09_02.csv` in `data/livebench/2026-10-14/`, we measure the actual output token generation across all 18 Long-Horizon tasks:

- `claude-opus-5.5`: 463,030 output tokens (~25,720 tokens/task)
- `deepseek-v4.1-flash`: 366,226 output tokens (~26,160 tokens/task across 14 tasks)
- `gemini-4-argon`: 327,753 output tokens (~18,208 tokens/task)
- `gpt-6-astra`: 210,429 output tokens (~12,378 tokens/task)
- **`muse-spark-1.3`**: **165,448 output tokens (~9,191 tokens/task)**
- **`muse-wonder-1.0`**: **140,346 output tokens (~7,797 tokens/task)**
- **`muse-spark-1.2`**: **122,638 output tokens (~6,813 tokens/task)**

Muse models emit **less than half** the output tokens of Claude, DeepSeek, or Argon. In multi-turn autonomous scenarios, Muse models exhibit an aggressive "early exit" behavior: they generate a single edit, run a minimal check, and conclude their turn. They fail to execute thorough verification loops, edge-case probes, or defensive self-auditing.

#### 2. Local Edit Bias and the Absence of Reconciliation Loops
In `Finance & Compliance Apps` and `Operations & Commerce Apps`, the model is asked to take over a running app and apply a sequence of shifting business rules across multiple turns.
- Frontier models (Claude Opus 5.5, GPT-6 Astra) re-read previous turn logs, audit database balances, and ensure that a change to turn 4 does not invalidate payroll records from turn 1.
- Muse models demonstrate **local edit bias**: they modify the requested code block to satisfy the immediate instruction, but fail to reconcile historical state. When the hidden test harness validates retroactive invariant integrity, Muse fails.

#### 3. Compounding Technical Debt in Long-Run Operations
In `Long-Run Operations` (simulating months of billing closes and data releases), Muse Spark 1.3 scores **6.9** and Wonder scores **20.8**.
Any temporary shortcut or unmigrated schema change made in "Month 1" becomes a fatal regression by "Month 4". Without deep forward simulation and conservative refactoring, the model drives the codebase into an unrecoverable state.

---

## 4. Head-to-Head Comparative Analysis

### 4.1 Muse vs DeepSeek V4.1 Flash

DeepSeek V4.1 Flash experienced an identical pattern of degradation in the transition to LiveBench 2.0:

| Dimension | Muse Spark 1.3 | Muse Wonder 1.0 | DeepSeek V4.1 Flash | Advantage |
| :--- | ---: | ---: | ---: | :--- |
| **Overall Score** | 74.9 | **78.1** | 77.3 | Wonder (+0.8 vs DeepSeek) |
| **Agentic (Long-Horizon)** | 40.4 | **53.2** | 43.8 | Wonder (+9.4 vs DeepSeek) |
| **Coding (Real PR Bugs)** | **90.2** | 86.2 | 85.4 | **Spark 1.3 (+4.8 vs DeepSeek)** |
| **Reasoning** | 89.7 | **90.6** | 86.7 | Muse (+3.9 to +4.0) |
| **Browser Use** | 81.0 | 72.0 | **83.3** | DeepSeek (+2.3 vs Spark) |
| **List Input Price ($/M)** | $1.25 | $4.00 | **$0.15** | **DeepSeek (8.3× to 26.7× cheaper)** |
| **List Output Price ($/M)** | $4.25 | $20.00 | **$0.60** | **DeepSeek (7.1× to 33.3× cheaper)** |
| **Cost / Successful Task** | $0.974 | $1.807 | **$0.134** | **DeepSeek (7.3× to 13.5× cheaper)** |

- **Quality:** Muse Spark 1.3 is measurably superior to DeepSeek V4.1 Flash on raw coding (+4.8 points) and reasoning (+3.0 points). Wonder 1.0 is superior on agentic tasks (+9.4 points) and open research (+2.7 points).
- **Economics:** DeepSeek utterly destroys both Muse models on cost. At **$0.134 per successful task**, DeepSeek is 7.3× cheaper than Spark 1.3 and 13.5× cheaper than Wonder 1.0.
- **The Verdict:** In a bounded implementer role where the human or an outer agent orchestrates the workflow and validates each step behind a gate (`just done`), DeepSeek remains the undisputed cost-effectiveness frontier. Muse Spark 1.3 is a compelling alternative only if a specific complex bug resists DeepSeek's attempts and justifies paying a 7× cost multiple.

### 4.2 Muse vs OpenAI "Codex" Models and the GPT-6 Lineup

In LiveBench 1.0, OpenAI maintained dedicated code-specialized slugs (such as `gpt-5.2-codex`, which scored 74.0 overall and 49.4 in Agentic). In LiveBench 2.0, OpenAI has **retired standalone Codex models**, folding specialized code fine-tuning back into its main frontier reasoning engines:

- **Flagship Tier (GPT-6 Astra, GPT-6.1 Sol):**
  - GPT-6 Astra leads the OpenAI fleet with **86.1 overall**, **82.4 Agentic**, and **93.7 Coding**. It scores a perfect **100.0** on both Finance and Operations apps in the Agentic suite.
  - GPT-6.1 Sol achieves **85.4 overall**, **73.0 Agentic**, and **96.0 Coding** at a significantly lower cost ($0.734 vs $3.442 for Astra).
  - Against these flagships, Muse Wonder and Spark are outclassed in sustained multi-turn reliability.
- **Mid-Tier (GPT-5.6 Sol, GPT-5.6 Terra):**
  - GPT-5.6 Sol scores **76.3 overall** and **48.5 Agentic** (Coding 89.7).
  - GPT-5.6 Terra scores **75.0 overall** and **48.4 Agentic** (Coding 86.2).
  - **Muse Wonder 1.0 (78.1 overall, 53.2 Agentic) actively beats both mid-tier OpenAI models** while costing roughly the same ($1.807 vs $1.691–$2.495). Muse Spark 1.3 (Coding 90.2) edges out GPT-5.6 Sol (Coding 89.7) at less than half the cost ($0.974 vs $2.495).

### 4.3 Muse vs Gemini 4 Argon

Gemini 4 Argon ("Argonne" in phonetically transcribed requests) is Google's top-performing multi-modal flagship on LiveBench 2.0:

- **Leaderboard Position:** Ranked **#5 globally** with **84.1 overall**.
- **Reasoning:** Scores **95.1**, the highest reasoning score on the entire board (outscoring Claude Opus 5.5's 92.2 and Astra's 92.7).
- **Agentic Strength:** Scores **69.9** in Agentic, powered by **91.7 in Finance & Compliance Apps** and **97.6 in Systems Engineering**.
- **Browser Perception:** Scores **92.0 in Browser Use** (screenshot navigation), far exceeding Muse Wonder (72.0) and Spark (81.0).
- **Coding Parity:** On raw bug-fixing, Argon scores **89.7**, virtually identical to Muse Spark 1.3's **90.2**.
- **Economics:** Argon costs **$1.830 per successful task** ($2/M input, $12/M output).
- **The Verdict:** Gemini 4 Argon represents what a true general-purpose frontier multimodal model looks like. Where Muse Spark matches Argon on isolated coding edits (90.2 vs 89.7) at half the cost ($0.974 vs $1.830), Argon completely dominates on long-horizon business logic (91.7 vs 29.2), browser execution (92.0 vs 81.0), and single-turn abstract reasoning (95.1 vs 89.7).

---

## 5. What This Truly Means for Real-World Workflows

A common misinterpretation of LiveBench 2.0 is concluding that a 40.4 Agentic score makes Muse Spark 1.3 "unusable for coding." This conflates two completely different software engineering modalities:

1. **Autonomous Unattended Operations (The Benchmark's "Agentic" Test):**
   Leaving an LLM in a 40-turn loop to act as an autonomous site reliability engineer or accountant, mutating live databases and responding to simulated production outages without human check-in.
   *Muse fails here (40.4).* So does DeepSeek (43.8). Only high-context, self-auditing frontier models (Opus 5.5, Astra, Argon) survive.
2. **Orchestrated Implementer Work (The Project's Architecture):**
   An outer harness or human provides a specific task statement, a target repository, and a strict verification gate (`just done` or `pytest`). The model is asked to inspect the diff, write the patch, and ensure the test suite passes on turn 1 or 2.
   *Muse Spark 1.3 excels here (Coding 90.2).*

In an orchestrated, gate-driven development loop, the multi-turn drift penalty of LiveBench's Agentic suite is largely neutralized by the outer orchestrator. However, the economic reality remains decisive: paying $0.974 per success for Muse Spark when DeepSeek delivers 85.4 Coding at $0.134 is rarely justified for everyday implementation.

---

## 6. Fast-Moving — Verify Before Building

- **Benchmark Contamination Dynamics:** LiveBench 2.0 bug fixes were derived from real merged PRs prior to the October 2026 cutoff. As models train on post-October 2026 codebases, contamination will erode the signal.
- **Provider Pricing Volatility:** Muse models are currently hosted via Thinking Machines direct and select aggregators at $1.25/$4.25 (Spark 1.3) and $4.00/$20.00 (Wonder 1.0). If Thinking Machines introduces aggressive prompt caching discounts equivalent to DeepSeek's $0.003/M cache read, the cost differential will compress significantly.
- **Effort Parameter Calibration:** LiveBench models run at their highest supported effort tiers (e.g., Max Effort / xHigh). As documented in the effort-tiering analysis in [model-choice.md](./model-choice.md#21-the-lever-the-benchmark-points-to-effort-tiering-not-a-model-swap), dialling effort tiers down can reduce output token volume by 40–60% without breaking compiler gates.

---

## 7. Open Questions

1. 💬 **OQ-LB1: Is Muse Spark 1.3 worth testing as an implementer challenger to DeepSeek given the 7.3× cost multiple?**

   <!-- vantage: question id=OQ-LB1 leaning="Keep DeepSeek V4.1 Flash as the default implementer; evaluate Muse Spark 1.3 only on a designated subset of high-difficulty bug-fix tasks where DeepSeek fails the compiler gate on pass@1." -->

   _Leaning:_ Keep DeepSeek V4.1 Flash as the default implementer; evaluate Muse Spark 1.3 only on a designated subset of high-difficulty bug-fix tasks where DeepSeek fails the compiler gate on pass@1.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-LB2: Does the Long-Horizon deficit vanish under a planner-implementer decomposed harness?**

   <!-- vantage: question id=OQ-LB2 leaning="Yes — decompose multi-turn operational tasks by using a frontier planner (Claude Opus 5.5 or Gemini 4 Argon) to maintain state invariants, delegating atomic code edits to Muse Spark or DeepSeek." -->

   _Leaning:_ Yes — decompose multi-turn operational tasks by using a frontier planner (Claude Opus 5.5 or Gemini 4 Argon) to maintain state invariants, delegating atomic code edits to Muse Spark or DeepSeek.

   **Answer:**
   > _(empty — fill in when decided)_

---

## Sources

- **LiveBench 2.0 Leaderboard and Assets** — [livebench.ai](https://livebench.ai/) (scraped 2026-10-15; release date 2026-10-14, dataset slug `2026_09_02`). Primary source for all tabular metrics, pricing columns, and task breakdowns.
- **LiveBench Paper** — [arXiv 2406.19314](https://arxiv.org/abs/2406.19314), White et al., "LiveBench: A Challenging, Contamination-Free LLM Benchmark." Explains the contamination-mitigation philosophy and automated grading.
- **Model Choice Research** — [model-choice.md](./model-choice.md), internal evaluation establishing the 44% cost share of output tokens and the cache-read landmine.
- **Benchmark Scoring Specification** — [benchmark-scoring.md](./benchmark-scoring.md), details on the objective spine, vacuous gates, and sample-size power arithmetic.
- **Local Scraping Implementation** — [`scripts/scrape-livebench.py`](../../scripts/scrape-livebench.py), offline reproduction tool for LiveBench datasets.
