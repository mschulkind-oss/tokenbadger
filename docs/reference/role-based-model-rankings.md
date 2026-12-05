---
title: "Role-Based Model Rankings and Portfolio Strategy"
author: "tokenbadger workflow"
date: 2026-10-18
status: accepted
tags: [reference, benchmarks, livebench, routing, portfolio, deepseek, codex, metamuse]
summary: "Bottom-line model rankings and multi-model subscription portfolio strategy across the four vibe-coding operator roles: Architect Partner (general and UX-heavy), Autonomous Implementer, Agentic Scout, and Bounded Leaf Worker."
vantage:
  status-chip: true
---

# Role-Based Model Rankings and Portfolio Strategy

**Status:** CURRENT — ratified 2026-10-15, refreshed 2026-10-18.  
**Companion Design:** [role-based-model-indices.md](../design/role-based-model-indices.md)  
**Dataset:** [role-model-indices.json](../../data/benchmarks/role-model-indices.json) (51 models, from [data/livebench/2026-10-18](../../data/livebench/2026-10-18))

This reference document summarizes the bottom-line rankings and operational portfolio strategy for the four operator roles defined in the role-based model index design. All rankings are calculated mechanically from LiveBench 2.0 raw scores using `scripts/calculate-role-indices.py`.

> [!IMPORTANT]
> **The 2026-10-18 refresh, model canonicalization, and date/version labeling.** LiveBench revises its LiveBench 2.0 dataset **in place**: the asset slug is still `2026_09_02`, but the site added three model rows and re-ran or re-graded many existing ones between the 2026-10-14 capture and the 2026-10-18 capture. To avoid conflation between releases, **all Flash models are explicitly labeled with their date/version** across this document:
> - `deepseek-v4.1-flash (0910)`: Initial DeepSeek V4.1 Flash release from **2026-09-10** (superseded by 1017).
> - `deepseek-v4.1-flash-1017 (1017)`: Canonical DeepSeek V4.1 Flash update from **2026-10-17** (the current official `deepseek-flash` API endpoint).
> - `gemini-3.8-flash (2026-08)`: Google Antigravity fast multimodal baseline (2026-08 GA).
> - `qwen3.8-flash (next)`: Alibaba Qwen fast model (`Qwen3.8-Flash-Next`, 2026-09).
>
> On this LiveBench run, the older `0910` Flash row achieved unusually high subjective rubric scores on Product & UX (88.9) and Strategy (85.5), placing it at **#1 on UX Architect** and **#3 on General Architect**. However, on terminal execution and coding tasks, the canonical `1017` update dominates (`34.7` vs `1.4` on Long-Run Operations, `96.0` vs `90.2` on Coding), securing the Autonomous Implementer seat (#7, 72.6 vs 64.2) and Leaf Worker rank (#6, 96.9 vs 87.8). See [§2.6](#26-what-changed-in-the-2026-10-18-refresh) for the full sub-score analysis.

---

## 1. Executive Bottom Line: The Operator Model

The operator workflow is pure **vibe coding**:
1. **Upfront Architecture & UX Design:** Handled collaboratively with a frontier lead model using Vantage design documents (`docs/design/`), structured roadmaps, and explicit open questions (`OQ-N`).
2. **Autonomous Execution:** Handed off with "Go build it". The operator **never inspects generated code diffs**, relying entirely on mechanical repository test gates (`just check`, `go test ./...`, `uvx vantage-check`).
3. **The Escalation Contract:** The agent must never mask context exhaustion or confabulate solutions. It must surface back to the operator only when a true structural decision or blocker is reached.

```mermaid
flowchart TD
    User(["Operator / Director"]) -->|"Vibe Design & Matcraft"| Lead["Architect Partner<br/>(Codex Sol/Astra or AGY/Opus)"]
    Lead -->|"Settled Plan & Docs"| Dispatcher{"Task Dispatcher"}
    
    Dispatcher -->|"Multi-Turn Terminal Coding"| Impl["Autonomous Implementer<br/>(DeepSeek V4.1 Flash 1017 :floor)"]
    Dispatcher -->|"Web / Competitor Probing"| Scout["Agentic Scout<br/>(Haiku 5.5 / Codex Sol)"]
    Dispatcher -->|"Short Syntax / Leaf Tasks"| Leaf["Bounded Leaf Worker<br/>(Muse Spark 1.3 Contributor)"]
    
    Impl -->|"Compiles & Tests Pass"| Verification["Test Gates<br/>(just check, go test)"]
    Impl -.->|"Blocker / Decision"| User
    
    Leaf -->|"Diff / Patch"| Impl
    Scout -->|"Structured Research"| Lead
```

---

## 2. Model Rankings by Role (Top 10 + Tracked Subscription Models)

All rankings are calculated mechanically from LiveBench 2.0 assets using `scripts/calculate-role-indices.py`. Each table presents the Top 10 models, followed directly by all remaining latest-generation models from the operator's tracked subscriptions (`openai-codex`, `anthropic-claude`, `metamuse-coder`, `antigravity`, and `openrouter` / subagent contenders) at their exact benchmark rank. **Cost / 1k in every table is output price per 1k tokens from the LiveBench cost card — an asserted list price, not a metered cost.** A model the cost card omits shows **n/a** rather than a price: an absent price is unknown, never free.

Corrected 2026-10-16: Spark's asserted confabulation penalty removed (mechanical score 61.9), leaf selection converted from a threshold gate to an ordering, and all asserted per-task dollar figures withdrawn pending TokenBadger metering. Refreshed 2026-10-18 against the revised LiveBench 2.0 dataset (see [§2.6](#26-what-changed-in-the-2026-10-18-refresh)), with all Flash models explicitly dated and version-identified. Ranked using Empirical Bayes (EB) shrinkage to eliminate small-sample noise from 3-to-6 task subcategories, with 95% Confidence Intervals reported.

### 2.1 Role 1: Architect Partner (`I_arch`)

High-altitude system architecture, design doc sparring, trade-off analysis, and invariant verification.

| Rank | Model | EB Score | 95% CI | Raw | Cost / 1k | Operating Assignment |
| :---: | :--- | :---: | :---: | :---: | :---: | :--- |
| **1** | `claude-fable-5` | **91.2** | [75.0, 100.0] | 92.5 | $0.0500 | Frontier Lead Partner |
| **2** | `deepseek-v4.1-flash (0910)` | **89.2** | [72.0, 100.0] | 92.2 | $0.0006 | Initial 2026-09-10 release; shrunk toward 84.0 Browser baseline |
| **3** | `claude-fable-5.1` | **88.0** | [70.4, 100.0] | 84.0 | $0.0500 | Frontier Lead Partner |
| **4** | `gemini-4-argon` | **87.8** | [70.2, 100.0] | 88.7 | $0.0120 | Primary Architect & Reviewer (AGY) |
| **5** | `gpt-6.1-sol` | **87.3** | [69.2, 100.0] | 85.3 | $0.0100 | Primary Architect (Codex) |
| **6** | `muse-wonder-1.0` | **87.0** | [69.6, 100.0] | 92.9 | $0.0200 | Frontier Lead Partner (Metamuse; shrunk from raw 92.9) |
| **7** | `gpt-6-astra` | **86.9** | [68.8, 100.0] | 86.3 | $0.0500 | Primary Architect (Codex) |
| **8** | `claude-opus-5` | **85.0** | [67.0, 100.0] | 84.3 | $0.0250 | Preferred Sparring |
| **9** | `claude-sonnet-5.5` | **84.8** | [66.6, 100.0] | 84.2 | $0.0100 | *Deprecated (Muddle in Middle)* |
| **10** | `claude-opus-4.8` | **83.4** | [65.3, 100.0] | 83.4 | $0.0250 | Preferred Sparring |
| **11** | `claude-opus-5.5` | **83.2** | [64.8, 100.0] | 81.0 | $0.0200 | Lead Partner (Claude Max) |
| **12** | `deepseek-v4.1-flash-1017 (1017)` | **83.2** | [63.9, 100.0] | 84.3 | $0.0006 | Canonical 2026-10-17 update; solid general design |
| **14** | `mimo-v2.6-pro` | **82.3** | [63.0, 100.0] | 83.2 | $0.0009 | High-Value Contender |
| **17** | `claude-haiku-5.5` | **79.0** | [58.3, 99.8] | 76.2 | $0.0005 | Lightweight Subagent Lead |
| **19** | `gpt-6-sol` | **77.6** | [56.3, 98.8] | 74.8 | $0.0100 | Secondary Architect (Codex) |
| **20** | `gpt-6-luna` | **77.1** | [56.0, 98.1] | 74.6 | $0.0005 | Budget Architect |
| **23** | `gemini-3.8-flash (2026-08)` | **73.7** | [52.1, 95.3] | 72.2 | $0.0037 | Fast Multimodal Lead (Antigravity baseline) |
| **26** | `muse-spark-1.3` | **72.1** | [50.4, 93.8] | 69.5 | $0.0000* | Disqualified on High-Level Design |
| **28** | `muse-spark-open` | **67.0** | [44.8, 89.2] | 68.6 | $0.0043 | Open Spark variant — same design limits |
| **31** | `qwen3.8-flash (next)` | **62.7** | [39.7, 85.8] | 60.9 | $0.0005 | Disqualified for Architecture (2026-09 release) |
| **36** | `qwen3.8-27b` | **50.6** | [28.6, 72.5] | 42.3 | $0.0030 | Disqualified for Architecture |

---

### 2.2 Role 1b: Architect Partner (UX-Heavy Variant, `I_arch_ux`)

Frontend workflows, CLI ergonomics, UI state management, and spatial responsive layouts.

| Rank | Model | EB Score | 95% CI | Raw | Cost / 1k | Operating Assignment |
| :---: | :--- | :---: | :---: | :---: | :---: | :--- |
| **1** | `claude-fable-5` | **91.8** | [75.3, 100.0] | 91.9 | $0.0500 | Frontier UX Lead |
| **2** | `claude-fable-5.1` | **91.1** | [75.1, 100.0] | 86.8 | $0.0500 | Frontier UX Lead |
| **3** | `gpt-6.1-sol` | **89.9** | [72.9, 100.0] | 88.1 | $0.0100 | Primary UX Lead (Codex) |
| **4** | `deepseek-v4.1-flash (0910)` | **89.8** | [72.4, 100.0] | 93.4 | $0.0006 | Shrunk from raw 93.4 (fluked by n=3 constraint adherence) |
| **5** | `gemini-4-argon` | **88.6** | [70.8, 100.0] | 88.8 | $0.0120 | Primary UX Lead (AGY) |
| **6** | `gpt-6-astra` | **88.1** | [70.0, 100.0] | 87.5 | $0.0500 | Primary UX Lead (Codex) |
| **7** | `muse-wonder-1.0` | **85.9** | [67.2, 100.0] | 92.3 | $0.0200 | Frontier UX Lead (Metamuse; shrunk from raw 92.3) |
| **8** | `claude-opus-5.5` | **84.8** | [66.2, 100.0] | 83.7 | $0.0200 | Preferred UX Partner (Claude Max) |
| **9** | `claude-sonnet-5.5` | **84.7** | [66.0, 100.0] | 82.3 | $0.0100 | *Deprecated (Muddle in Middle)* |
| **10** | `deepseek-v4.1-flash-1017 (1017)` | **84.4** | [64.9, 100.0] | 84.5 | $0.0006 | Canonical 2026-10-17 update; solid UX flow |
| **11** | `claude-opus-4.8` | **84.0** | [65.0, 100.0] | 85.5 | $0.0250 | Preferred UX Partner |
| **12** | `gpt-6-sol` | **83.6** | [64.5, 100.0] | 80.4 | $0.0100 | Capable UX Backup (Codex) |
| **14** | `mimo-v2.6-pro` | **81.7** | [61.6, 100.0] | 81.0 | $0.0009 | Budget UX Contender |
| **17** | `claude-haiku-5.5` | **78.3** | [56.7, 99.8] | 72.4 | $0.0005 | Fast UI Subagent |
| **18** | `muse-spark-1.3` | **76.7** | [55.5, 97.8] | 73.0 | $0.0000* | Weak Layout / Flow Design |
| **19** | `gpt-6-luna` | **76.5** | [55.6, 97.4] | 81.6 | $0.0005 | Budget UX Candidate |
| **26** | `gemini-3.8-flash (2026-08)` | **69.4** | [46.8, 92.0] | 68.7 | $0.0037 | Moderate UX Flow (Antigravity baseline) |
| **30** | `qwen3.8-flash (next)` | **61.2** | [37.6, 84.8] | 56.5 | $0.0005 | Disqualified for UX (2026-09 release) |
| **31** | `muse-spark-open` | **59.7** | [36.3, 83.1] | 62.9 | $0.0043 | Weak layout / flow design |
| **36** | `qwen3.8-27b` | **47.9** | [26.5, 69.3] | 37.8 | $0.0030 | Disqualified for UX |

---

### 2.3 Role 2: Autonomous Implementer (`I_impl`)

Multi-turn terminal implementation, test-driven repair, and surviving 200k+ cached tokens.

| Rank | Model | EB Score | 95% CI | Raw | Cost / 1k | Economics & Routing |
| :---: | :--- | :---: | :---: | :---: | :---: | :--- |
| **1** | `claude-opus-5.5` | **86.1** | [66.5, 100.0] | 82.9 | $0.0200 | **Frontier Champion (Claude Max)** |
| **2** | `claude-fable-5.1` | **84.1** | [63.6, 100.0] | 81.9 | $0.0500 | Frontier Secondary |
| **3** | `gpt-6-astra` | **81.7** | [61.1, 100.0] | 76.5 | $0.0500 | High-Capacity (Codex quota) |
| **4** | `claude-sonnet-5.5` | **80.9** | [59.4, 100.0] | 76.9 | $0.0100 | *Deprecated on cost at volume — see [§3.2](#32-claude-sonnet-55-deprecation-corrected-2026-10-16)* |
| **5** | `gpt-6.1-sol` | **77.5** | [55.8, 99.2] | 74.3 | $0.0100 | Primary Workhorse (Codex quota) |
| **6** | `gpt-6-sol` | **75.5** | [52.9, 98.1] | 75.9 | $0.0100 | Primary Backup (Codex quota) |
| **7** | `gemini-4-argon` | **72.6** | [50.1, 95.1] | 68.9 | $0.0120 | Long-Context Implementer |
| **8** | `claude-opus-5` | **70.6** | [47.7, 93.6] | 70.8 | $0.0250 | Complex Repair Fallback |
| **9** | `deepseek-v4.1-flash-1017 (1017)` | **68.2** | [44.8, 91.5] | 72.6 | $0.0006 | **Canonical metered workhorse (2026-10-17 update; 34.7 LR-Ops, 96.0 Coding)** |
| **10** | `claude-fable-5` | **66.7** | [44.0, 89.3] | 66.7 | $0.0500 | High-Variance Implementer |
| **11** | `claude-haiku-5.5` | **64.1** | [40.5, 87.7] | 63.5 | $0.0005 | Lightweight Infilling Only |
| **13** | `muse-wonder-1.0` | **63.7** | [39.9, 87.6] | 64.9 | $0.0200 | Moderate (Better as Lead Architect) |
| **17** | `mimo-v2.6-pro` | **61.0** | [37.1, 84.9] | 64.2 | $0.0009 | Moderate Implementation Contender |
| **18** | `deepseek-v4.1-flash (0910)` | **59.5** | [36.6, 82.3] | 64.2 | $0.0006 | Initial 2026-09-10 release; 1.4 LR-Ops on re-run, superseded by 1017 |
| **19** | `muse-spark-1.3` | **58.7** | [35.4, 81.9] | 61.9 | $0.0000* | Weak unsupervised implementer; supervised-worker candidate |
| **20** | `gpt-6-luna` | **57.1** | [32.7, 81.5] | 54.8 | $0.0005 | Single-Turn Infilling Only |
| **22** | `qwen3.8-flash (next)` | **54.8** | [31.1, 78.5] | 58.0 | $0.0005 | Simple Scripting (2026-09 release) |
| **28** | `qwen3.8-27b` | **50.7** | [28.3, 73.2] | 56.4 | $0.0030 | Simple Scripting |
| **29** | `gemini-3.8-flash (2026-08)` | **49.8** | [26.0, 73.5] | 56.0 | $0.0037 | Simple Coding / Infilling (Antigravity baseline) |
| **40** | `muse-spark-open` | **39.4** | [17.6, 61.2] | 43.8 | $0.0043 | Not an implementer |

---

### 2.4 Role 3: Agentic Scout (`I_scout`)

Autonomous web exploration, competitor feature analysis, and live application probing.

| Rank | Model | EB Score | 95% CI | Raw | Cost / 1k | Operating Assignment |
| :---: | :--- | :---: | :---: | :---: | :---: | :--- |
| **1** | `claude-fable-5.1` | **92.6** | [81.4, 100.0] | 90.7 | $0.0500 | Frontier Scout |
| **2** | `claude-opus-4.8` | **91.7** | [79.7, 100.0] | 92.6 | $0.0250 | Primary Deep Scout |
| **3** | `claude-fable-5` | **90.0** | [77.4, 100.0] | 89.9 | $0.0500 | Frontier Scout |
| **4** | `gemini-4-argon` | **86.6** | [72.6, 100.0] | 85.4 | $0.0120 | Multimodal Web Scout |
| **5** | `claude-sonnet-5.5` | **86.2** | [72.3, 100.0] | 88.1 | $0.0100 | *Deprecated* |
| **6** | `claude-opus-5` | **85.7** | [71.5, 99.9] | 85.7 | $0.0250 | Deep Analysis Scout |
| **7** | `gpt-6.1-sol` | **85.7** | [71.6, 99.8] | 84.7 | $0.0100 | Codex Web Scout |
| **8** | `claude-haiku-5.5` | **84.9** | [70.9, 98.9] | 86.7 | $0.0005 | High-Speed Cheap Scout |
| **9** | `mimo-v2.6-pro` | **84.5** | [70.2, 98.7] | 85.4 | $0.0009 | High-Value Web Scout |
| **10** | `gpt-6-sol` | **83.5** | [68.9, 98.2] | 82.7 | $0.0100 | Primary Scout (Codex) |
| **11** | `gpt-6-astra` | **83.1** | [68.2, 98.0] | 82.7 | $0.0500 | Heavy Analysis Scout |
| **12** | `claude-opus-5.5` | **83.0** | [68.0, 98.0] | 84.2 | $0.0200 | Deep Analysis Scout |
| **13** | `deepseek-v4.1-flash (0910)` | **83.0** | [68.5, 97.6] | 81.7 | $0.0006 | Budget Web Crawler (initial 2026-09-10 release; 71.4 Data Aggregation) |
| **14** | `muse-spark-1.3` | **79.6** | [64.1, 95.1] | 81.5 | $0.0000* | Capable Web Traversal Subagent |
| **17** | `deepseek-v4.1-flash-1017 (1017)` | **76.4** | [59.9, 92.9] | 76.0 | $0.0006 | Canonical 2026-10-17 update; 50.0 Data Aggregation |
| **19** | `muse-wonder-1.0` | **75.5** | [59.6, 91.5] | 75.1 | $0.0200 | Competitor Teardown |
| **22** | `gemini-3.8-flash (2026-08)` | **70.3** | [53.3, 87.4] | 71.5 | $0.0037 | Fast Multimodal Probing (Antigravity baseline) |
| **28** | `gpt-6-luna` | **60.7** | [43.1, 78.4] | 60.1 | $0.0005 | Shallow Search Only |
| **29** | `qwen3.8-flash (next)` | **55.7** | [37.2, 74.2] | 54.0 | $0.0005 | Not a scout (re-graded from 0.0) |
| **31** | `muse-spark-open` | **50.3** | [33.3, 67.3] | 49.2 | $0.0043 | Not a scout |
| **34** | `qwen3.8-27b` | **45.3** | [27.9, 62.7] | 47.9 | $0.0030 | Not a scout |

---

### 2.5 Role 4: Bounded Leaf Worker (`I_worker`)

Short-lived (1–3 turn), low-context (<8k token) subagents dispatched by the lead for isolated boilerplate, regexes, and syntax transforms. **Ordering, not a threshold gate** (owner ruling 2026-10-16, [OQ-3](../design/role-based-model-indices.md#7-decision-ledger)): the table orders candidates by leaf score and shows both price legs plus a blended effective cost at the stated 80% input / 20% output leaf mix. Speed is not in the LiveBench assets (shown as —) and is measured by the local benchmark. The pick is the highest-ordered candidate with a route the operator can actually dispatch; a high score on an undispatchable or frontier-priced route does not win the seat. Cost / 1k is output price only, asserted list price.

The **Leaf order** column is the calculator's ordering (leaf EB score first, then blended effective cost, with an unknown price ordered after every known price at the same score), so equal scores are broken by cost. The integer is the model's position in that full ordering, not a dense row number.

| Leaf order | Model | EB Score | 95% CI | Raw | Cost / 1k (out) | Ordering Notes (in / out / blended per Mtok, speed) |
| :---: | :--- | :---: | :---: | :---: | :---: | :--- |
| **1** | `claude-fable-5` | **98.4** | [86.8, 100.0] | 100.0 | $0.0500 | Frontier-priced ($50.00 out) — not a dispatchable leaf route |
| **2** | `claude-fable-5.1` | **98.4** | [86.8, 100.0] | 100.0 | $0.0500 | Frontier-priced — not a dispatchable leaf route |
| **3** | `claude-opus-5.5` | **97.6** | [85.5, 100.0] | 98.8 | $0.0200 | $4.00 / $20.00 / $7.20, speed — |
| **4** | `gpt-6-sol` | **96.7** | [84.0, 100.0] | 100.0 | $0.0100 | $2.00 / $10.00 / $3.60, speed — |
| **5** | `deepseek-v4.1-flash-1017 (1017)` | **96.5** | [83.7, 100.0] | 96.9 | $0.0006 | $0.15 / $0.60 / $0.24, speed — — **canonical Flash workhorse (2026-10-17 update)**; top value leaf pick |
| **6** | `gpt-6.1-sol` | **96.0** | [82.8, 100.0] | 95.8 | $0.0100 | $2.00 / $10.00 / $3.60, speed — |
| **7** | `claude-sonnet-5.5` | **95.1** | [81.5, 100.0] | 95.4 | $0.0100 | $2.00 / $10.00 / $3.60, speed — |
| **8** | `gpt-6-astra` | **93.9** | [79.5, 100.0] | 93.8 | $0.0500 | Frontier-priced — not a dispatchable leaf route |
| **9** | `grok-4.5` | **93.3** | [78.7, 100.0] | 92.3 | $0.0060 | $0.50 / $6.00 / $2.80, speed — |
| **10** | `gemini-4-argon` | **93.0** | [78.1, 100.0] | 95.8 | $0.0120 | $2.00 / $12.00 / $4.00, speed — |
| **11** | `qwen3.8-flash (next)` | **92.2** | [77.1, 100.0] | 96.9 | $0.0005 | $0.15 / $0.47 / $0.21, speed — |
| **12** | `claude-opus-5` | **92.0** | [76.6, 100.0] | 93.8 | $0.0250 | $2.50 / $25.00 / $7.00, speed — |
| **14** | `muse-spark-1.3` | **91.7** | [76.2, 100.0] | 92.7 | $0.0000* | Contributor quota ($0 cash, finite quota), speed — — **current pick when quota is available** |
| **17** | `deepseek-v4.1-flash (0910)` | **89.0** | [72.4, 100.0] | 87.8 | $0.0006 | $0.15 / $0.60 / $0.24, speed — — initial 2026-09-10 release, ordered below its -1017 successor |
| **18** | `qwen3.8-27b` | **87.5** | [70.3, 100.0] | 88.2 | $0.0030 | $0.42 / $3.00 / $0.94, speed — |
| **19** | `claude-haiku-5.5` | **86.9** | [69.4, 100.0] | 88.5 | $0.0005 | $0.10 / $0.50 / $0.18, speed — |
| **21** | `muse-wonder-1.0` | **85.1** | [67.0, 100.0] | 83.3 | $0.0200 | $4.00 / $20.00 / $7.20, speed — |
| **23** | `gpt-6-luna` | **83.3** | [64.8, 100.0] | 81.2 | $0.0005 | $0.10 / $0.50 / $0.18, speed — |
| **26** | `gemini-3.8-flash (2026-08)` | **80.8** | [61.2, 100.0] | 81.2 | $0.0037 | $0.75 / $3.75 / $1.35, speed — (Antigravity baseline) |
| **28** | `mimo-v2.6-pro` | **80.0** | [60.6, 99.5] | 78.1 | $0.0009 | $0.44 / $0.87 / $0.52, speed — |
| **33** | `muse-spark-open` | **72.5** | [51.3, 93.6] | 70.5 | $0.0043 | $1.25 / $4.25 / $1.85, speed — — open Spark variant |

> [!NOTE]
> **Evaluation Note on Mimo v2.6 Flash vs Pro:**
> `mimo-v2.6-pro` is evaluated above directly from LiveBench 2.0 assets. Its lighter sibling, `mimo-v2.6-flash`, is available on OpenRouter and Kilo at $0.14/Mtok input and $0.28/Mtok output (58% cheaper than DeepSeek V4.1 Flash), but is not yet included in the LiveBench 2.0 test suites.

### 2.6 What changed in the 2026-10-18 refresh: Flash Identification and Canonicalization

LiveBench revised the `2026_09_02` dataset in place between the 2026-10-14 capture and the 2026-10-18 capture. Three rows were added and several existing rows were re-run or re-graded. Because LiveBench reports one run per row, an unchanged model name moving is **a different run of the same benchmark row**, not a measured model upgrade: treat a large move as run variance plus any silent vendor revision, and re-measure with the local benchmark before routing on it.

**Added rows:** `deepseek-v4.1-flash-1017`, `muse-spark-open`, `beam-1.0`.

#### Flash Model Identification and Release Dates
To eliminate ambiguity between disparate releases of models sharing the "Flash" designation, all Flash models are canonicalized and labeled with their version / release dates:
- **`deepseek-v4.1-flash (0910)`**: The initial DeepSeek V4.1 Flash release from **2026-09-10** (re-evaluated on LiveBench; superseded by 1017).
- **`deepseek-v4.1-flash-1017 (1017)`**: The canonical updated release from **2026-10-17** (the current target of the official `deepseek-flash` API endpoint).
- **`gemini-3.8-flash (2026-08)`**: Google Antigravity's fast multimodal model (2026-08 GA).
- **`qwen3.8-flash (next)`**: Alibaba Qwen fast model (`Qwen3.8-Flash-Next`, 2026-09 release).
- **`deepseek-v4-flash-vision (exp)`**: DeepSeek's experimental multimodal vision release (2026-07-31).

#### Empirical Bayes Shrinkage and Sample Noise Elimination
As analyzed in [`benchmark-scoring.md §6`](../research/benchmark-scoring.md#6-the-variance-arithmetic), LiveBench 2.0 reports each cell from a **single run ($m=1$)**, with several key subtasks containing tiny sample sizes ($n=3$ for Browser *Constraint Adherence*, $n=3$ for Research *Strategy*, $n=3$ for Long-Horizon *Long-Run Operations*). On $n=3$, a single task outcome represents a 33.3-point swing, with a standard error exceeding $\pm 25\%$.

To eliminate sample noise without discarding evidence, the mechanical calculator applies **Empirical Bayes (EB) shrinkage**:
$$\hat{s}_i = \frac{n_i s_i + M \mu_0}{n_i + M}$$
where each subtask score $s_i$ is shrunk toward the model's broader domain baseline $\mu_0$ (its weighted average across all 25–29 tasks in that suite) with prior weight $M = 4.0$. Each role index additionally propagates binomial variance to report a 95% Confidence Interval:
$$\text{SE}(I) = \sqrt{\sum w_i^2 \frac{p_i(1 - p_i) + \frac{1}{4 n_i}}{n_i + 1}} \times 100, \quad \text{CI}_{95} = [I - 1.96 \cdot \text{SE}(I), I + 1.96 \cdot \text{SE}(I)]$$

#### Why Non-1017 Fluked to the Top of UX Architect (and What Bayes Corrects)
In the raw 2026-10-18 LiveBench refresh, the older `deepseek-v4.1-flash (0910)` row fluked to **#1 on Architect Partner (UX-Heavy, Raw 93.4)** because it happened to pass 3 out of 3 prompts (100.0) on *Constraint Adherence* ($n=3$) and 4 out of 4 (100.0) on *Sequential Planning* ($n=4$). Meanwhile, the canonical `1017` model failed 1 constraint prompt (scoring 66.7 on $n=3$), producing a raw score of 84.5.

**What Bayes tells us:**
- On a 3-task test, 100% is not proof of 100% true competence. Bayes combines this few-shot observation with the model's broader domain baseline (Browser suite 84.0 for `0910` vs 76.0 for `1017`).
- Under EB shrinkage, `0910`'s UX score drops from **93.4 to 89.8 (Rank #4)**, while `muse-wonder-1.0` drops from **92.3 to 85.9 (Rank #7)**. Frontier planning models (`claude-fable-5` at 91.8, `claude-fable-5.1` at 91.1, `gpt-6.1-sol` at 89.9) assume their rightful positions at the top.
- Crucially, the 95% Confidence Intervals for all top-10 models (e.g. $[72.4, 100.0]$ for `0910` vs $[64.9, 100.0]$ for `1017` vs $[66.2, 100.0]$ for `Opus 5.5`) **overlap completely**. Statistically, they occupy a single equivalence band; declaring `0910` a superior architect over `Opus 5.5` or `1017` on raw floats is an illusion of false precision.

#### What These Rankings Tell Us (and What They Do Not)
1. **They do NOT justify fine-grained integer ranking.** Distinguishing Rank 4 (89.8) from Rank 8 (84.8) when the 95% CI is $\pm 16$ points is noise.
2. **They DO establish Coarse Capability Tiers:**
   - **Tier 1 (Frontier Leads, $\ge 85$):** `claude-fable-5`, `claude-opus-5.5`, `gpt-6.1-sol`, `gemini-4-argon`.
   - **Tier 2 (Capable Workhorses, $70–84$):** `deepseek-v4.1-flash-1017`, `claude-sonnet-5.5`, `mimo-v2.6-pro`.
   - **Tier 4 (Catastrophic Regression, $<55$):** Small models that collapse in multi-turn environments.
3. **They DO establish Economic Decision Boundaries:** At roughly comparable capability bands, cost decides the route. In Bounded Leaf Worker, `deepseek-v4.1-flash-1017` posts **EB 96.5** (Rank #5) at **$0.24/Mtok blended**, tying or beating frontier models that cost $3.60 to $18.00/Mtok (15× to 75× more expensive).

#### Head-to-Head Comparison: 0910 vs 1017 Under Empirical Bayes

| Role Index | `deepseek-v4.1-flash (0910)` (EB / Raw) | `deepseek-v4.1-flash-1017 (1017)` (EB / Raw) | 95% CI Overlap? | Reality & Routing Consequence |
| :--- | :---: | :---: | :---: | :--- |
| **Architect (UX)** | **89.8** / 93.4 (#4) | **84.4** / 84.5 (#10) | **Yes** ([72.4, 100.0] vs [64.9, 100.0]) | Statistically tied; `0910` raw lead was an $n=3$ constraint fluke. Route design to Frontier Leads. |
| **Architect (General)** | **89.2** / 92.2 (#2) | **83.2** / 84.3 (#12) | **Yes** ([72.0, 100.0] vs [63.9, 100.0]) | Statistically tied within design noise margin. |
| **Implementer** | **59.5** / 64.2 (#18) | **68.2** / 72.6 (#9) | Narrow overlap | **`1017` is the true implementer.** Outperforms on Long-Run Ops (34.7 vs 1.4) and Coding (96.0 vs 90.2). |
| **Leaf Worker** | **89.0** / 87.8 (#17) | **96.5** / 96.9 (#5) | Minimal overlap | **`1017` dominates.** Top value leaf pick ($0.24/Mtok blended) vs `0910`'s lower syntax score. |
| **Scout** | **83.0** / 81.7 (#13) | **76.4** / 76.0 (#17) | **Yes** ([68.5, 97.6] vs [59.9, 92.9]) | Broadly comparable web traversal; both secondary to dedicated scouts. |

**Other rows that moved:**

- **Browser Use scores that were 0.0** (tasks the earlier run could not measure) were re-graded, which raised `qwen3.8-flash (next)` (Browser 0.0 → 48.0; Scout 21.8 → 54.0, #43 → #29; Architect 43.8 → 60.9, #36 → #31; UX 34.9 → 56.5, #38 → #31), `qwen3.8-27b` (Browser 0.0 → 32.0; Scout 21.6 → 47.9, #44 → #34), and `minimax-m3` (Browser 0.0 → 8.0; Scout 26.3 → 33.4).
- **`muse-spark-1.2` fell** Architect 61.9 (#28) → 48.6 (#38): Browser *Data Aggregation* rose 40.0 → 57.1, but *Constraint Adherence* fell 100.0 → 33.3 and *Structural Integrity* 66.7 → 60.0, and Coding *Agent Loop* fell 75.0 → 60.0.
- **`muse-spark-1.3` slipped** Scout 83.4 (#11) → 81.5 (#14) on Browser *Structural Integrity* 100.0 → 80.0.
- **Cost-card revisions** (they move the leaf ordering, not the scores): `inkling` $0.0045 → $0.0040 per 1k out, `minimax-m3` $0.0013 → $0.0012, `nemotron-ultra-3` $0.0026 → $0.0024, and `nemotron-super-vl-3.5` now carries a price row ($0.0005 per 1k out) where the earlier card had none.

---

## 3. Subscription Economics at 100% Utilization

> [!WARNING]
> **Asserted, not metered.** All figures in this section are theoretical floors at 100% utilization. The operator will not hold all these subscriptions at once, discounted subscription cost may never be decidable per token, and no routing decision should rest on these numbers. The project's cost source going forward is TokenBadger's own telemetry: cost and quota burn **per landed (gate-passing) task**. Earlier per-task figures ($0.13/task, $1.42/task, $6.00/task) were asserted, not derived, and are withdrawn.

Assuming **100% capacity utilization**, subscriptions produce a true floor cost per token and per task across the operator's actual tier options ($100/mo Codex, $100/mo Claude Max, $50/mo Muse, and $20/mo AGY baseline):

| Plan / Service | Monthly Fee | Effective Token Pool (100%) | Amortized Floor Rate | Cost / 150k Task |
| :--- | :---: | :---: | :---: | :---: |
| **OpenAI Codex** (`openai-codex`) | $100.00 | ~24.0B tokens / mo (~6.0B/wk) | **$0.0042 / Mtok** | **$0.00063** |
| **Anthropic Claude Max** (`anthropic-claude`) | $100.00 | ~1.25B tokens / mo (5x allowance) | **$0.0800 / Mtok** | **$0.01200** |
| **Meta Muse Coder** (`metamuse-coder`) | $50.00* | ~12.0B tokens / mo (~3.0B/wk) | **$0.0042 / Mtok** | **$0.00063** |
| **Google Antigravity Baseline** (`antigravity`) | $20.00** | ~500M tokens / mo | **$0.0400 / Mtok** | **$0.00600** |
| **Google Antigravity Pro Tier** (`antigravity`) | $100.00 | ~2.5B tokens / mo (native Argon) | **$0.0400 / Mtok** | **$0.00600** |
| **OpenRouter Floor** (`openrouter`) | $0.00 | Linear pay-as-you-go | **$0.0098 / Mtok** (effective, asserted) | not derived — withdrawn |

*\*Meta Muse Coder is $0.00 out-of-pocket under active contributor quota.*  
*\*\*The $20/mo Google Antigravity seat is retained unconditionally for non-coding reasons, representing $0.00 marginal cost to the coding workflow.*

### 3.1 Primary Subscription Configurations

**Actually held (owner ruling, 2026-10-16):** Meta Muse is the only model subscription, plus the $20/mo AGY baseline held unconditionally for non-coding reasons — that is **Option C below, as held today**. The only subscription changes under consideration are **adding Codex** (Option A as a second subscription) or **switching to Codex alone** (Option A as a replacement). **Claude Max (Option B)** would also be considered, but the agent/harness choice around Claude is an unresolved issue, so it is not a live option today. The remaining configurations are retained as comparisons, not as a portfolio the operator intends to hold.

Depending on which subscription is held as primary, model routing adjusts as follows:

1. **Option A: $100/mo OpenAI Codex Primary**
   - **Lead Architect & UX Sparring:** `gpt-6-astra` (Index 86.3, UX 87.5) or `gpt-6.1-sol` (Index 85.3, UX 88.1).
   - **Autonomous Implementer:** `gpt-6.1-sol` (Index 74.3) / `gpt-6-sol` (Index 75.9).
   - **Bounded Leaf Worker:** `gpt-6-luna` (Index 81.2) or `qwen3.8-flash (next)` (Index 96.9) / `qwen3.8-27b` (Index 88.2).
   - **Scientific / Physics Reviewer:** `gemini-4-argon` (via $20/mo AGY baseline / web interface at $0 marginal cost).
   - **Verdict:** Best standalone commercial setup ($0.0042/Mtok floor). Handles both architecture and implementation inside one subscription with massive token capacity (~24B tokens/mo).

2. **Option B: $100/mo Anthropic Claude Max Primary (5x Tier)**
   - **Lead Architect & UX Sparring:** `claude-fable-5.1` (Index 84.0, UX 86.8) or `claude-opus-5.5` (UX 83.7).
   - **Autonomous Implementer:** `claude-opus-5.5` (Index 82.9 — **#1 in entire benchmark!**).
   - **Agentic Scout:** `claude-fable-5.1` (Index 90.7) / `claude-haiku-5.5` (Index 86.7).
   - **Bounded Leaf Worker:** `claude-haiku-5.5` (Index 88.5).
   - **Scientific / Physics Reviewer:** `gemini-4-argon` (via $20/mo AGY baseline / web interface at $0 marginal cost).
   - **Verdict:** Highest raw capability across all roles. Unlike the $20/mo Pro tier which stalls in 15–30 minutes, the $100/mo Max 5x tier provides ~225 messages per 5 hours, unlocking `claude-opus-5.5` directly for autonomous vibe coding loops without early quota exhaustion.

3. **Option C: $50/mo Meta Muse Primary (+ OpenRouter DeepSeek Implementer)**
   - **Lead Architect & UX Sparring:** `muse-wonder-1.0` (Index 92.9 — **#1 overall on Architect**).
   - **Bounded Leaf Worker:** `muse-spark-1.3` (Index 92.7 — zero marginal cost).
   - **Autonomous Implementer:** **OpenRouter DeepSeek V4.1 Flash** — the canonical `deepseek-v4.1-flash-1017 (1017)` entry (Index 72.6, #7) clears the 65-point implementer line, whereas the older `deepseek-v4.1-flash (0910)` row (64.2, #15) fails to clear it due to Long-Run Operations collapse.
   - **Scientific / Physics Reviewer:** `gemini-4-argon` (via $20/mo AGY baseline / web interface at $0 marginal cost).
   - **Verdict:** The **cost-optimal hybrid**. For $50/mo (or $0 on contributor) plus ~$5–10/mo of pay-as-you-go OpenRouter traffic (~$55–60/mo total), you get the highest-scoring Architect (`muse-wonder-1.0`), unlimited free leaf subagents (`muse-spark-1.3`), and 98% cached StreamLake execution on canonical DeepSeek Flash (`1017`). The canonical `1017` model is the clear implementer and leaf pick.

4. **The Google Antigravity Tiers ($20/mo Baseline vs $100/mo Pro)**
   - **$20/mo Baseline:** Retained unconditionally for non-coding reasons ($0.00 marginal coding cost). Serves `gemini-3.1-pro` and `gemini-3.8-flash`. `gemini-4-argon` is accessed via the web interface.
   - **$100/mo Pro Tier:** Unlocks `gemini-4-argon` directly inside AGY today. However, because Argon is primarily used as an architectural and physical-modeling reviewer for passing documents back and forth at design milestones, the web interface already fulfills this role at $0 marginal cost. Paying an extra $80/mo simply to avoid copying markdown into the web UI is uneconomic, especially given that Argon will roll into base tiers over time.

### 3.2 Claude Sonnet 5.5 Deprecation (corrected 2026-10-16)
- **Decision:** Removed from default agent routing configurations per [`OQ-2`](../design/role-based-model-indices.md#7-decision-ledger).
- **Rationale (corrected):** Capability is not the problem — Sonnet 5.5 ranks **3rd on Implementer (76.9)**, scores **88.1 on Scout**, and its Long-Run Operations sub-score is **36.1**. (The 5.6 figure quoted in earlier editions belongs to Sonnet 5, not 5.5.) The deprecation rests on **cost at implementation volume**: at $2.00/$10.00 per Mtok (input/output, LiveBench card) it is far more expensive than DeepSeek V4.1 Flash ($0.15/$0.60) for work DeepSeek does adequately, and it trails the frontier leads (Wonder 92.9 Architect) for design work. Revisit if its effective route price falls.

---

## 4. The Domain Specialist Reviewer: Gemini Argon vs Wonder Full

A critical operational boundary was discovered during acoustic modeling in `example-repo`:

### 4.1 Acoustic Physics Case Study (`example-repo`)

During the development of the physical Steinway grand piano engine (`piano-core`), complex documents covering mathematical acoustics and contact mechanics were submitted for reviewer critique:
- Wave impedance $Z_0 = \sqrt{T\mu} = 2 f_0 m_{\text{modal}}$ and bass hammer mass ratios ($M_h/M_s \sim 0.12 - 0.20$).
- Outgoing wave reflections throwing the hammer off in 3.5–5 ms (citing Boutillon 1988, Hall 1987 JASA).
- Horizontal string polarization excitation (15–30% initial energy) and asymmetric bridge coupling ($\gamma \sim 0$).
- Detuned unison envelope beating confounding piecewise regression residuals.

`gemini-4-argon` immediately diagnosed the physical laws and cited literature, proving **vastly superior to Meta Muse Wonder Full**.

### 4.2 Why Generic Benchmarks Miss Scientific Review

On LiveBench 2.0 Architect Partner, `muse-wonder-1.0` scores **92.9** while `gemini-4-argon` scores **88.7**.

This occurs because LiveBench tests generic spatial grid pathfinding, LeetCode syntax, and high-school math puzzles. It has **zero coverage of graduate-level physics, partial differential equations, and acoustic mechanics**. Google's extensive training on scientific literature gives Gemini Argon true domain depth that synthetic coding benchmarks miss.

### 4.3 Wonder Full vs Wonder 1.0

- LiveBench tests `muse-wonder-1.0`.
- Metamuse's flagship **Wonder Full** is an unpruned full-parameter model. While Wonder Full excels at pure software design, it defaults to generic conversational reasoning on advanced physics.
- **Routing Rule:**
  - Route **General Software & CLI Architecture** to `muse-wonder-1.0` or `claude-opus-5.5`.
  - Route **Scientific, DSP, and Physical Modeling Review** to `gemini-4-argon`.

---

## 5. Mechanical Pipeline Reproduction

To recalculate all rankings directly from raw LiveBench 2.0 assets:

```bash
# Capture a new snapshot of the (in-place revised) LiveBench 2.0 dataset.
# Label it with the capture date; the 2026-10-14 capture stays untouched.
python3 scripts/scrape-livebench.py --release-label 2026-10-18 --summary

# Verify both script test suites
python3 -m unittest scripts/test_scrape_livebench.py scripts/test_calculate_role_indices.py

# Execute calculation and regenerate JSON artifact (defaults to data/livebench/latest)
python3 scripts/calculate-role-indices.py --out data/benchmarks/role-model-indices.json
```

The generated `source_dataset` field records the resolved snapshot directory, so a later refresh cannot relabel old scores.
