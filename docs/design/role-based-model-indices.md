---
title: "Four roles, four indices: scoring models by how we actually work"
status: accepted
stage: DECIDED
next: "Corrections of 2026-10-16 landed in calculator and Rankings; open empirical questions move to local-benchmark.md"
---

# Four roles, four indices: scoring models by how we actually work

**Status:** 2026-10-16. DECIDED, as corrected. All rulings settled ([OQ-1](#7-decision-ledger)…[OQ-4](#7-decision-ledger)); the 2026-10-16 correction replaced the stale [§3](#3-empirical-model-evaluation-across-the-four-roles) table with mechanically calculated latest-generation rows, removed the asserted confabulation penalty from the calculator, retired the leaf threshold gate for an ordering, and withdrew asserted per-task costs. Evidence verified against `data/benchmarks/role-model-indices.json` regenerated this date.

> **In short.** Public benchmark composites fail because they average across roles that have conflicting requirements: architectural reasoning, autonomous repository execution, open-ended web research, and bounded leaf-task delegation. We define four decoupled **Role Indices** *(coined here)* derived from filtered LiveBench 2.0 sub-tasks, matching models to the exact director-to-agent workflows used in real development.

**Why it matters.** The operator never manually reviews code diffs, relying entirely on upfront design docs and automated repo test gates. One generic "Coding" or "Overall" score completely obscures whether a model is an elite design partner, a reliable autonomous implementer, a thorough scout, or a cheap subagent. It also exposes why mid-tier models like Claude Sonnet 5.5 sit in an awkward dead zone (capable, but neither cheap enough for volume nor rigorous enough for frontier architecture).

**The shape.** Four independent evaluation pipelines: the **Architect Partner Index** (systems & UX design), the **Autonomous Implementer Index** (vibe coding with clean test-driven escalation), the **Agentic Scout Index** (open-ended web and competitor research), and the **Bounded Leaf Worker Index** (cheap sub-agents for modular execution).

**Cost.** Compute-only metric aggregation over existing LiveBench 2.0 assets and TokenBadger session telemetry. Zero external API spend.

**Start at [§2](#2-the-four-role-indices)** — the four index definitions and their LiveBench mappings.

**Needs your ruling:** None.

**Reads with:** [`role-based-model-indices-plan.md`](role-based-model-indices-plan.md) (the companion implementation sketch), [`operator-coding-index.md`](operator-coding-index.md) (the earlier single-track coding index), [`../research/livebench-2.0.md`](../research/livebench-2.0.md) (underlying LiveBench 2.0 scraped assets), [`benchmark-tracks.md`](benchmark-tracks.md) (the three-track lifecycle principles).

---

## 1. The Director/Orchestrator development workflow

In the operator's actual development workflow, software is never written via manual autocomplete or line-by-line PR reviews. Development follows an **Executive Director Model** *(coined here)*:

```mermaid
flowchart TD
    Human["👤 Human Director / Architect<br/>(Sets intent, rules on OQ-N, reviews UX)"]

    subgraph Phase1["Phase 1: Architecture & UX Sparring"]
        Arch["Role 1: Architect Partner<br/>(Claude Opus 5, GPT-6)<br/>• Evaluates trade-offs & edge cases<br/>• Structures Vantage design docs & roadmaps<br/>• Formulates crisp OQ-N open questions"]
    end

    subgraph Phase2["Phase 2: Autonomous Implementation (Vibe Coding)"]
        Lead["Role 2: Autonomous Implementer<br/>(DeepSeek V4.1 Flash, Claude Opus 5)<br/>• Receives settled plan: 'Go build it'<br/>• Runs multi-turn bash, edits, compilers<br/>• Survives 200k+ token context without drift"]
        
        Worker["Role 4: Bounded Leaf Worker<br/>(Muse Spark on quota, Haiku 4.5, Luna 3)<br/>• Small <8k context, 1-3 turn lifetime<br/>• Fast syntax infilling & regex extraction<br/>• Free or near-zero marginal cost"]
        
        Gate["Automated Repo Test Gate<br/>(just done, go test ./..., vantage-check)"]
        
        Lead -->|Dispatches modular leaf tasks| Worker
        Worker -->|Returns structured results| Lead
        Lead -->|Executes changes| Gate
        Gate -->|Failing: self-repair loop| Lead
    end

    subgraph Phase3["Phase 3: Open-Ended Discovery"]
        Scout["Role 3: Agentic Scout & Researcher<br/>(Claude Opus 5, Sonnet 5, Gemini 4)<br/>• Scours web for competitor teardowns<br/>• Tests live web apps and games<br/>• Synthesizes unstructured reports"]
    end

    Human <-->|1. High-altitude design debate| Arch
    Arch -->|Settled spec & roadmap| Human
    Human -->|2. Handoff: 'Go build it'| Lead
    Gate -->|Passed: Clean commit| Human
    Lead -.->|3. Clean escalation ONLY on genuine blocker| Human
    Human <-->|4. Ad hoc investigation briefs| Scout
```

### The Three Operational Invariants
1. **Zero Line-by-Line Code Review:** Correctness is verified by repo test gates ([`Justfile`](../../Justfile), compilers, static linters).
2. **The Escalation Contract:** The implementer must never hallucinate fictions to hide failures. It must surface a clean Open Question (`OQ-N`) only when hit by a genuine architectural fork.
3. **Context-Length Isolation:** Primary implementers must survive 200,000+ cached tokens, while leaf workers must be restricted to fresh <8k contexts.

---

## 2. The four role indices

Instead of a single misleading "Overall" score, we establish four decoupled indices mapped directly to the 37 sub-tasks in LiveBench 2.0:

```mermaid
flowchart LR
    LB["LiveBench 2.0 Sub-Tasks (37 Tasks)"]

    subgraph Roles["The Four Role Indices"]
        R1["1. Architect Partner Index<br/>(UX, Strategy, Negative Constraints)"]
        R2["2. Autonomous Implementer Index<br/>(Systems, Long-Run Ops, Test Loops)"]
        R3["3. Agentic Scout Index<br/>(Browser Traversal, Market Research)"]
        R4["4. Bounded Leaf Worker Index<br/>(Wire Formats, Cloud Infra, Fast Syntax)"]
    end

    LB -->|Strategy, Product UX, Constraints| R1
    LB -->|Systems Eng, Long-Run Ops, Agent Loop| R2
    LB -->|Browser Traversal, Compliance, Research| R3
    LB -->|Memory & Tools, Cloud Infra, Billing| R4
```

### 2.1 Role 1: The Architect Partner Index
*Evaluates capability to spar at high conceptual altitude, weigh trade-offs, identify failure modes, and shape design docs.*

- **LiveBench Task Composition (General Baseline):**
  - `Product & UX` (Coding suite) — **25%**: User-facing behavior and interaction edge cases.
  - `Strategy` (Research suite) — **25%**: Competitive analysis and architectural trade-offs.
  - `Constraint Adherence` (Browser suite) — **20%**: Exact fidelity to rules; correctly declining disallowed operations.
  - `Sequential Planning` (Browser suite) — **15%**: Order-dependent steps where earlier decisions constrain the next.
  - `Science & Evidence` (Research suite) — **15%**: Empirical grounding from primary facts.

$$
I_{\text{arch}} = 0.25 s_{\text{ux}} + 0.25 s_{\text{strat}} + 0.20 s_{\text{const}} + 0.15 s_{\text{plan}} + 0.15 s_{\text{sci}}
$$

- **Specialized UX-Heavy Variant ($$I_{\text{arch-ux}}$$):**
  For frontend- and interaction-intensive systems (settled per [OQ-1](#7-decision-ledger)), we compute a companion UX-dominant index:
  - `Product & UX` (Coding suite) — **40%**
  - `Constraint Adherence` (Browser suite) — **25%**
  - `Sequential Planning` (Browser suite) — **20%**
  - `Strategy` (Research suite) — **15%**

$$
I_{\text{arch-ux}} = 0.40 s_{\text{ux}} + 0.25 s_{\text{const}} + 0.20 s_{\text{plan}} + 0.15 s_{\text{strat}}
$$

### 2.2 Role 2: The Autonomous Implementer Index
*Evaluates autonomous multi-turn execution, test-driven bug repair, and long-horizon plan adherence in a terminal.*

- **LiveBench Task Composition:**
  - `Systems Engineering` (Long-Horizon suite) — **30%**: Building and repairing complex systems under load and failure.
  - `Long-Run Operations` (Long-Horizon suite) — **25%**: Compounding multi-turn changes to existing code without regression.
  - `Agent Loop` (Coding suite) — **15%**: Agent runtime control flow and error traps.
  - `Memory & Tools` (Coding suite) — **15%**: Tool integration and parameter marshaling.
  - `Performance Optimisation` (Long-Horizon suite) — **15%**: Program speedups scored on measured runtime results.
- **No asserted modifiers.** An earlier draft specified a Context Saturation Penalty ($$\delta_{\text{ctx}}$$) past 100k tokens and a linear Confabulation Penalty ($$\delta_{\text{confab}}$$) of 10 points per masking event. Neither was ever measured: $$\delta_{\text{ctx}}$$ was never implemented, and the confabulation deduction was a hardcoded assumption about one model with no event log, rubric, or coder behind it. Per the owner ruling of 2026-10-16 ([OQ-4](#7-decision-ledger)), both are removed from the mechanical score. Escalation honesty and context survival are real properties worth measuring — they are measured directly by the local benchmark ([local-benchmark.md](local-benchmark.md)), not asserted inside this index.

$$
I_{\text{impl}} = \sum_{i=1}^{5} w_i s_i
$$

### 2.3 Role 3: The Agentic Scout Index
*Evaluates open-ended web exploration, competitor product teardowns, and testing live web apps and games.*

- **LiveBench Task Composition:**
  - `Data Aggregation` (Browser suite) — **25%**: Exhaustive traversal of large, messy record sets.
  - `Analysis-Driven Action` (Browser suite) — **25%**: Deriving facts from data, then acting on them.
  - `Regulatory & Compliance` (Research suite) — **20%**: Answering questions from primary source documents.
  - `Strategy` (Research suite) — **15%**: Market positioning and competitive teardowns.
  - `Structural Integrity` (Browser suite) — **15%**: Maintaining consistent record graphs across actions.

$$
I_{\text{scout}} = 0.25 s_{\text{agg}} + 0.25 s_{\text{act}} + 0.20 s_{\text{reg}} + 0.15 s_{\text{strat}} + 0.15 s_{\text{struct}}
$$

### 2.4 Role 4: The Bounded Leaf Worker Index
*Evaluates cheap, fast sub-agents executing small (<8k token), short-lived (1–3 turn) modular tasks dispatched by the lead agent.*

- **LiveBench Task Composition:**
  - `Cloud Infrastructure` (Coding suite) — **25%**: Storage, compute, paths, and CLI service plumbing.
  - `Memory & Tools` (Coding suite) — **25%**: Exact parameter marshaling and schema serialization.
  - `Billing & Limits` (Coding suite) — **25%**: Quota, metering, and limit calculations.
  - `LLM API Integration` (Coding suite) — **25%**: Wire formats and request/response transformations.
- **Ordering, not a threshold gate.** An earlier draft gated the leaf pool at score $$\ge 85.0$$ and cost $$<\$1.00\text{/Mtok}$$; per the owner ruling of 2026-10-16 ([OQ-3](#7-decision-ledger)) that gate is retired — a threshold here is arbitrary, and as implemented it silently tested input price only. Candidates are instead **ordered** by leaf score, with both price legs, a blended effective cost (80% input / 20% output, the stated leaf mix), and speed shown beside the score. The pick is the highest-ordered candidate with a route the operator can actually dispatch (held quota, a priced metered route, or a local route); speed is not in the LiveBench assets and is reported as unknown until the local benchmark measures it.

$$
I_{\text{worker}} = 0.25 s_{\text{cloud}} + 0.25 s_{\text{mem}} + 0.25 s_{\text{bill}} + 0.25 s_{\text{wire}}
$$

---

## 3. Empirical model evaluation across the four roles

Applying the four indices to the scraped LiveBench 2.0 dataset demonstrates why a single leaderboard number is deceptive:

All rows below are the **latest generation of each line**, calculated mechanically by `scripts/calculate-role-indices.py` from the 2026-10-18 snapshot of the LiveBench 2.0 assets (regenerate: [rankings §5](../reference/role-based-model-rankings.md#5-mechanical-pipeline-reproduction)). An earlier version of this table mixed older generations and suite-level aggregates and disagreed with the Rankings; it was replaced on 2026-10-16 and refreshed on 2026-10-18 after LiveBench revised the dataset in place (see [rankings §2.6](../reference/role-based-model-rankings.md#26-what-changed-in-the-2026-10-18-refresh)). Cost/1k is **output price per 1k tokens** from the LiveBench cost card — an asserted list price, not a metered cost (see [§5](#5-subscription-economics-at-100-utilization)).

| Model | Architect | Implementer | Scout | Leaf Worker | Cost/1k (out) | Role Placement |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Muse Wonder 1.0** | **92.9** (Lead) | 64.9 | 75.1 | 83.3 | $0.0200 | Lead Architect |
| **Claude Opus 5.5** | 81.0 | **82.9** (Lead) | 84.2 | 98.8 | $0.0200 | Lead Implementer |
| **Claude Sonnet 5.5** | 84.2 | 76.9 | **88.1** | 95.4 | $0.0100 | Muddled Middle ([§4](#4-the-sonnet-problem-the-muddle-in-the-middle)) |
| **GPT-6.1 Sol** | 85.3 | 74.3 | 84.7 | 95.8 | $0.0100 | Alternative Architect |
| **Gemini 4 Argon** | 88.7 | 68.9 | 85.4 | 95.8 | $0.0120 | Budget Scout / Domain Reviewer |
| **DeepSeek V4.1 Flash** | **92.2** | 64.2 | 81.7 | 87.8 | **$0.0006** | Best-value Architect / UX partner |
| **DeepSeek V4.1 Flash (`-1017`)** | 84.3 | **72.6** (Value) | 76.0 | **96.9** | **$0.0006** | Solo Implementer / leaf worker |
| **Muse Spark 1.3** | 69.5 | 61.9 | 83.4 | **92.7** (Elite) | **$0.0000\*** | Leaf Worker; supervised-worker candidate |
| **Claude Haiku 5.5** | 76.2 | 63.5 | 86.7 | 88.5 | $0.0005 | Low-latency Subagent |
| **GPT-6 Luna** | 74.6 | 54.8 | 60.1 | 81.2 | $0.0005 | Budget Leaf Candidate |

*\*Note: Muse Spark evaluated at $0.00 cash under `metamuse-coder` contributor quota. Quota is finite and shared across seats; $0 cash is not $0 cost. At commercial list price ($0.00425/1k output), its ordering position falls.*

---

## 4. The Sonnet problem: the "muddle in the middle"

A critical finding exposed by this role-based decomposition is the **Sonnet Dilemma** — stated here for the **latest generation, Claude Sonnet 5.5**. An earlier version of this section argued from Sonnet 5's scores (Implementer 59.8, Long-Run Operations 5.6, $3/$15 pricing) against a table that already ranked Sonnet 5.5; that generation-mixing was corrected on 2026-10-16, and every line in this document is now evaluated at its latest generation.

Sonnet 5.5 occupies an awkward dead zone in the operator's workflow:

1. **Not Good Enough for Architecture (Role 1):**
   Sonnet 5.5 scores **84.2** on the Architect Index compared to Muse Wonder 1.0's **92.9** and Claude Opus 5.5's stronger sparring record. In practice, Sonnet exhibits subtle edge-case omissions and agrees too readily with flawed user prompts, whereas the frontier leads reliably identify negative invariants and challenge assumptions.
2. **Capable, but Not Cheap Enough for Implementation (Role 2):**
   In Autonomous Implementation, Sonnet 5.5 scores **76.9 — rank 3 overall**, with Long-Run Operations at **36.1** (not the older generation's 5.6). Capability is not the problem; price is. At $2.00/Mtok input and $10.00/Mtok output on the LiveBench card, it costs far more per token than DeepSeek V4.1 Flash ($0.15/$0.60; Implementer 72.6 for the dated `-1017` entry, 64.2 for the base row), and the operator's implementation volume makes that gap decisive. Per-task dollar figures quoted in earlier drafts ($1.42 vs $0.13) were asserted, not metered, and are withdrawn (see [§5](#5-subscription-economics-at-100-utilization)).
3. **Poor Value for Leaf Subagents (Role 4):**
   Sonnet 5.5's Leaf score is high (95.4), but its blended effective cost (~$3.60/Mtok at the 80/20 leaf mix) puts it far down the dispatchable ordering when Muse Spark (contributor quota), Haiku 5.5, or DeepSeek Flash can perform leaf infilling at a fraction of the price.

**Verdict:** Sonnet 5.5 is deprecated from default agent configurations **on cost at implementation volume, not on capability collapse** (settled per [OQ-2](#7-decision-ledger), corrected 2026-10-16). If its price falls or a route with materially cheaper effective cost appears, this verdict should be revisited — the capability case against it no longer exists.

---

## 5. Subscription Economics at 100% Utilization

> [!WARNING]
> **Asserted, not metered.** Every dollar figure in this section is a list-price or 100%-utilization floor calculation, not a measured cost. The operator will not hold all of these subscriptions at once, real utilization is capped by rolling windows and resets, and heavily discounted subscriptions may never admit a decidable per-token cost at all. The project's eventual cost source is **TokenBadger's own telemetry — cost and quota burn per landed (gate-passing) task** — and until that metering exists, no routing decision should rest on the per-task figures below. They are retained only as theoretical floors.

Per the project capacity model ([price-model.md §5](price-model.md#5-the-capacity-model-at-100-utilization)), the operator does not evaluate subscriptions under zero-marginal-cost assumptions. Instead, **all subscriptions are assumed to operate at 100% utilization**, establishing the true floor price per token and per task across the operator's actual tier options ($100/mo Codex, $100/mo Claude Max, $50/mo Muse, and $20/mo AGY baseline).

$$\text{Amortized Floor Rate} = \frac{\text{Monthly Subscription Fee}}{\text{100\% Window Capacity Tokens}} \quad (\text{USD per token})$$

Using empirical OLS calibration from TokenBadger telemetry and plan rate cards:

| Plan / Service | Monthly Fee | Effective Capacity (100% Mix) | Amortized Floor Rate | Cost per 150k Task | Operational Constraint |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **OpenAI Codex** (`openai-codex`) | $100.00 | ~24.0B tokens / mo (~6.0B/wk) | **$0.0042 / Mtok** | **$0.00063** | Fixed 7-day weekly reset deadline |
| **Anthropic Claude Max** (`anthropic-claude`) | $100.00 | ~1.25B tokens / mo (5x allowance) | **$0.0800 / Mtok** | **$0.01200** | Rolling 5-hour window (~225 msgs) |
| **Meta Muse Coder** (`metamuse-coder`) | $50.00* | ~12.0B tokens / mo (~3.0B/wk) | **$0.0042 / Mtok** | **$0.00063** | Rolling 5-hour window (*$0 on contributor) |
| **Google Antigravity** (`antigravity` baseline) | $20.00** | ~500M tokens / mo | **$0.0400 / Mtok** | **$0.00600** | 5-hour refresh + weekly dual pools (**$0 marginal) |
| **Google Antigravity Pro** (`antigravity` tier) | $100.00 | ~2.5B tokens / mo (native Argon) | **$0.0400 / Mtok** | **$0.00600** | In-editor Argon (uneconomic vs web) |
| **OpenRouter Floor** (`openrouter`) | $0.00 (Metered) | Linear / Pay-as-you-go | **$0.0098 / Mtok** (effective, cache-dependent, asserted) | not derived — see note | Zero walls, zero pacing delays |

*\*Meta Muse is $0.00 out-of-pocket under active contributor quota.*  
*\*\*The $20/mo Google Antigravity seat is retained unconditionally for non-coding reasons, representing $0.00 marginal cost to the coding workflow.*

The OpenRouter row previously paired the $0.0098/Mtok effective rate with a $0.13000 cost per 150k task; those two figures are irreconcilable at 150k tokens (the rate implies ~$0.0015) and the per-task figure is withdrawn until TokenBadger metering replaces it. The same withdrawal applies to every \"$X/task\" figure quoted in earlier drafts of this document and the Rankings.

### 5.1 Optimization Across Subscription Combos

1. **Option A: $100/mo OpenAI Codex Primary:**
   - **Architect & UX Lead:** `gpt-6-astra` (Index 86.3, UX 87.5) or `gpt-6.1-sol` (Index 85.3, UX 88.1).
   - **Autonomous Implementer:** `gpt-6.1-sol` (Index 74.3) / `gpt-6-sol` (Index 75.9).
   - **Bounded Leaf Worker:** `gpt-6-luna` (Index 81.2) or `qwen3.8-flash` (Index 96.9) / `qwen3.8-27b` (Index 88.2).
   - **Scientific Reviewer:** `gemini-4-argon` (via $20/mo AGY baseline / web interface at $0 marginal cost).
   - **Characteristics:** Massive token headroom (~24B tokens/mo), cheapest per-token floor ($0.0042/Mtok), Sol 6.1 handles heavy terminal test repair, and Luna/Qwen handles cheap leaf subagents.

2. **Option B: $100/mo Anthropic Claude Max Primary (5x Tier):**
   - **Architect & UX Lead:** `claude-fable-5.1` (Index 84.0, UX 86.8) or `claude-opus-5.5` (UX 83.7).
   - **Autonomous Implementer:** `claude-opus-5.5` (Index 82.9 — #1 in entire benchmark!).
   - **Agentic Scout:** `claude-fable-5.1` (Index 90.7) / `claude-haiku-5.5` (Index 86.7).
   - **Bounded Leaf Worker:** `claude-haiku-5.5` (Index 88.5).
   - **Scientific Reviewer:** `gemini-4-argon` (via $20/mo AGY baseline / web interface at $0 marginal cost).
   - **Characteristics:** Unlike Claude Pro ($20/mo) which stalls in 15–30 minutes, the $100/mo Max 5x tier grants ~225 messages per 5 hours. This allows running `claude-opus-5.5` directly as the autonomous implementer without hitting early quota walls.

3. **Option C: $50/mo Meta Muse Primary (+ OpenRouter DeepSeek Implementer):**
   - **Architect & UX Lead:** `muse-wonder-1.0` (Index 92.9 — #1 overall on Architect).
   - **Bounded Leaf Worker:** `muse-spark-1.3` (Index 92.7 — zero out-of-pocket on contributor quota).
   - **Autonomous Implementer:** **OpenRouter DeepSeek V4.1 Flash (`:floor`)** (per-task cost asserted in earlier drafts, withdrawn — see [§5](#5-subscription-economics-at-100-utilization)).
   - **Scientific Reviewer:** `gemini-4-argon` (via $20/mo AGY baseline / web interface at $0 marginal cost).
   - **Characteristics:** The **cost-optimal hybrid**. For $50/mo (or $0 on contributor) plus ~$5–10/mo of pay-as-you-go OpenRouter traffic (~$55–60/mo total), you get the highest-scoring Architect in the benchmark (`muse-wonder-1.0`), unlimited free subagent boilerplate (`muse-spark-1.3`), and 98% cached StreamLake execution on DeepSeek Flash.

4. **The Google Antigravity Tiers ($20/mo Baseline vs $100/mo Pro):**
   - **The $20/mo Baseline:** Retained for non-coding tasks ($0 marginal coding cost). Accessible models include `gemini-3.1-pro` and `gemini-3.8-flash`. `gemini-4-argon` is accessed via the web interface.
   - **The $100/mo Pro Option:** Unlocks `gemini-4-argon` inside AGY today. However, because Argon is utilized as an architectural and physical-modeling reviewer for passing documents back and forth at design milestones, the web interface already fulfills this role at $0 marginal cost. Paying an extra $80/mo simply to avoid copy-pasting review documents into the web UI is uneconomic, especially given that Argon will roll into base tiers over time.

---

## 6. The Domain Specialist Reviewer: Gemini Argon vs Wonder Full

A critical lesson emerged from the physical modeling and acoustic physics engineering in `example-repo`:

### 6.1 The Piano Acoustics Natural Experiment

During the implementation of the physical grand piano model (`piano-core`), documents synthesizing complex acoustics research were submitted for external critique and review:
- Wave impedance $Z_0 = \sqrt{T\mu} = 2 f_0 m_{\text{modal}}$ and Steinway D A0 bass hammer mass ratios ($M_h/M_s \sim 0.12 - 0.20$ vs engine $M_h \ge M_s$).
- Hammer-string contact mechanics governed by outgoing wave reflection throwing the hammer off in 3.5–5 ms (citing Boutillon 1988, Hall 1987 JASA).
- Horizontal/vertical string polarization excitation (15–30% initial amplitude) and asymmetric bridge coupling ($\gamma \sim 0$).
- Envelope degradation from detuned unison beating confounding piecewise regression residuals.

When `gemini-4-argon` reviewed these documents, it proved **vastly superior to Meta Muse Wonder Full**, immediately diagnosing the acoustic physics, literature provenance, and PDE boundary dynamics.

### 6.2 Why Generic Benchmarks Fail to Measure Domain Review

In standard synthetic benchmarks (LiveBench, LMSYS):
- `muse-wonder-1.0` scores **92.9** on the Architect Partner Index.
- `gemini-4-argon` scores **88.7**.

This occurs because LiveBench tests generic spatial grid pathfinding, LeetCode syntax, and high-school math puzzles. It has **zero coverage of graduate-level physical sciences, scientific literature retrieval, and complex mechanical engineering**.

Google's deep pre-training on academic STEM literature, physical review papers, and mathematical physics gives Gemini Argon a decisive advantage on specialized scientific review.

### 6.3 Wonder Full vs Wonder 1.0

- In LiveBench 2.0, the benchmarked endpoint is `muse-wonder-1.0`.
- In Metamuse's production tier, **Wonder Full** is the unpruned, full-parameter model. While Wonder Full excels at pure software architecture and conversational direction, it operates on generic analogies when asked to reason about physical acoustics.
- **Architect Sub-Role Separation:**
  - **General Software & CLI Architecture:** `muse-wonder-1.0` / `claude-opus-5.5`
  - **Scientific, DSP, and Physical Modeling Review:** `gemini-4-argon`

---

## 7. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| [OQ-1](#7-decision-ledger) | Baseline 20% constraint adherence (A) plus UX-heavy variant (C) | 2026-10-15 | [§2.1](#21-role-1-the-architect-partner-index) | Pending |
| [OQ-2](#7-decision-ledger) | Deprecate Sonnet from primary routing — corrected 2026-10-16 to Sonnet 5.5 and to a cost-at-volume rationale (capability-collapse rationale withdrawn as generation-mixing) | 2026-10-16 | [§4](#4-the-sonnet-problem-the-muddle-in-the-middle) | Built — rankings and calculator use latest generations only |
| [OQ-3](#7-decision-ledger) | Leaf selection is an **ordering** (score, both price legs, blended cost, speed when known), not a threshold gate — owner ruling 2026-10-16: thresholds here are arbitrary | 2026-10-16 | [§2.4](#24-role-4-the-bounded-leaf-worker-index) | Built — calculator emits `leaf_rank` and blended cost, no qualification flag |
| [OQ-4](#7-decision-ledger) | Confabulation/context penalties **removed** from the mechanical score — owner ruling 2026-10-16; escalation honesty is measured by the local benchmark, not asserted | 2026-10-16 | [§2.2](#22-role-2-the-autonomous-implementer-index) | Built — calculator applies no penalty; dataset regenerated |
