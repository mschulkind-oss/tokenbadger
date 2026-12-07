---
title: "Role-based model indices — scoring models across four operator roles"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: 480996e
covers:
  - scripts/calculate-role-indices.py
  - scripts/test_calculate_role_indices.py
  - data/benchmarks/role-model-indices.json
tags: [reference, benchmarks, livebench, role-indices, routing]
summary: "As-built reference for the four decoupled Role Indices calculated from LiveBench 2.0 assets: operator workflow invariants, index weighting vectors, Empirical Bayes shrinkage, calculator CLI/JSON contract, settled rulings, and domain-review boundaries."
vantage:
  status-chip: true
---

# Role-based model indices — scoring models across four operator roles

**Status:** Verified 2026-12-07 against `480996e`. MEASURED: [`scripts/test_calculate_role_indices.py`](../../scripts/test_calculate_role_indices.py) passes and [`data/benchmarks/role-model-indices.json`](../../data/benchmarks/role-model-indices.json) matches [`data/livebench/2026-10-18`](../../data/livebench/2026-10-18) (51 models).

The role-based model index pipeline replaces a single composite benchmark score with four decoupled **Role Indices** derived from filtered LiveBench 2.0 sub-tasks. Each index matches one seat in the operator's director-to-agent workflow: architectural sparring, autonomous terminal implementation, open-ended research scouting, and bounded leaf-task execution.

| Component | Lives in | Key symbols / artifacts |
| :--- | :--- | :--- |
| Index calculator | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) | `load_livebench_data`, `compute_model_suite_scores`, `get_shrunk_task_score`, `compute_composite_role`, `compute_role_indices`, `MODEL_METADATA` |
| Unit tests | [`scripts/test_calculate_role_indices.py`](../../scripts/test_calculate_role_indices.py) | `CalculateRoleIndicesTests` |
| LiveBench snapshot input | `data/livebench/latest` | `breakdown_2026_09_02.json`, `cost_2026_09_02.csv` (resolves to `data/livebench/2026-10-18`) |
| Generated role matrix | [`data/benchmarks/role-model-indices.json`](../../data/benchmarks/role-model-indices.json) | Schema version `1` (`source_dataset`, `total_models`, `models[]`) |

**Reads with:** [`role-based-model-rankings.md`](role-based-model-rankings.md) (computed Empirical Bayes rankings, Flash canonicalization, and subscription portfolio analysis), [`../research/livebench-2.0.md`](../research/livebench-2.0.md) (underlying LiveBench 2.0 scraped assets), [`personal-pricing-index.md`](personal-pricing-index.md) (workload-normalized pricing index), [`../design/price-model.md`](../design/price-model.md) (100%-utilization subscription capacity model).

---

## Principles and operational invariants

Software in this workflow is produced under a **Director/Orchestrator model** rather than manual autocomplete or line-by-line diff review:

```mermaid
flowchart TD
    Human["Human Director / Architect<br/>(Sets intent, rules on OQ-N, reviews UX)"]

    subgraph Phase1["Phase 1: Architecture & UX Sparring"]
        Arch["Role 1: Architect Partner<br/>• Evaluates trade-offs & edge cases<br/>• Structures design docs & roadmaps<br/>• Formulates crisp OQ-N open questions"]
    end

    subgraph Phase2["Phase 2: Autonomous Implementation"]
        Lead["Role 2: Autonomous Implementer<br/>• Receives settled plan<br/>• Runs multi-turn bash, edits, compilers<br/>• Survives 200k+ token context without drift"]

        Worker["Role 4: Bounded Leaf Worker<br/>• Small <8k context, 1–3 turn lifetime<br/>• Fast syntax infilling & schema transforms<br/>• Low or quota-covered marginal cost"]

        Gate["Automated Repo Test Gate<br/>(just check, go test ./..., vantage-check)"]

        Lead -->|Dispatches modular leaf tasks| Worker
        Worker -->|Returns structured results| Lead
        Lead -->|Executes changes| Gate
        Gate -->|Failing: self-repair loop| Lead
    end

    subgraph Phase3["Phase 3: Open-Ended Discovery"]
        Scout["Role 3: Agentic Scout & Researcher<br/>• Scours web for competitor teardowns<br/>• Tests live web apps and tools<br/>• Synthesizes unstructured reports"]
    end

    Human <-->|1. High-altitude design debate| Arch
    Arch -->|Settled spec & roadmap| Human
    Human -->|2. Handoff| Lead
    Gate -->|Passed: clean commit| Human
    Lead -.->|3. Clean escalation ONLY on genuine blocker| Human
    Human <-->|4. Ad hoc investigation briefs| Scout
```

Three invariants govern the indices:

1. **Zero line-by-line code review:** Correctness is enforced by repository test gates ([`Justfile`](../../Justfile), compilers, static linters).
2. **The escalation contract:** Implementers surface an explicit blocker only when blocked by a genuine architectural fork, never masking failure. Escalation honesty is a governance property measured outside LiveBench rather than embedded as an asserted score penalty.
3. **Context-length isolation:** Primary implementers operate over 200k+ cached token sessions, whereas leaf workers stay bounded to fresh `<8k`-token, 1–3 turn tasks.

---

## The four role indices

Each index is a weighted linear combination over a fixed subset of the 37 LiveBench 2.0 sub-tasks:

```mermaid
flowchart LR
    LB["LiveBench 2.0 Sub-Tasks (37 Tasks)"]

    subgraph Roles["The Four Role Indices"]
        R1["1. Architect Partner Index<br/>(UX, Strategy, Constraints)"]
        R2["2. Autonomous Implementer Index<br/>(Systems, Long-Run Ops, Agent Loop)"]
        R3["3. Agentic Scout Index<br/>(Browser Traversal, Research)"]
        R4["4. Bounded Leaf Worker Index<br/>(Wire Formats, Cloud Infra, Billing)"]
    end

    LB -->|Strategy, Product UX, Constraints| R1
    LB -->|Systems Eng, Long-Run Ops, Agent Loop| R2
    LB -->|Browser Traversal, Compliance, Research| R3
    LB -->|Memory & Tools, Cloud Infra, Billing| R4
```

### Role 1: Architect Partner (`I_arch` and `I_arch_ux`)

Evaluates high-altitude design sparring, trade-off analysis, failure-mode identification, and constraint fidelity.

- **General baseline (`I_arch`):**
  - `Product & UX` (Coding) — **25%**
  - `Strategy` (Research) — **25%**
  - `Constraint Adherence` (Browser) — **20%**
  - `Sequential Planning` (Browser) — **15%**
  - `Science & Evidence` (Research) — **15%**

$$
I_{\text{arch}} = 0.25 s_{\text{ux}} + 0.25 s_{\text{strat}} + 0.20 s_{\text{const}} + 0.15 s_{\text{plan}} + 0.15 s_{\text{sci}}
$$

- **UX-heavy variant (`I_arch_ux`):** For frontend- and interaction-intensive systems ([`OQ-1`](#why-its-this-way)):
  - `Product & UX` (Coding) — **40%**
  - `Constraint Adherence` (Browser) — **25%**
  - `Sequential Planning` (Browser) — **20%**
  - `Strategy` (Research) — **15%**

$$
I_{\text{arch-ux}} = 0.40 s_{\text{ux}} + 0.25 s_{\text{const}} + 0.20 s_{\text{plan}} + 0.15 s_{\text{strat}}
$$

### Role 2: Autonomous Implementer (`I_impl`)

Evaluates autonomous multi-turn execution, test-driven repair, and long-horizon code modification.

- `Systems Engineering` (Long-Horizon) — **30%**
- `Long-Run Operations` (Long-Horizon) — **25%**
- `Agent Loop` (Coding) — **15%**
- `Memory & Tools` (Coding) — **15%**
- `Performance Optimisation` (Long-Horizon) — **15%**

$$
I_{\text{impl}} = \sum_{i=1}^{5} w_i s_i
$$

**No asserted penalties.** The calculator applies zero confabulation or context-saturation deductions (`confabulation_penalty = 0.0`, `implementer_adjusted = implementer_raw`). Embedding unmeasured deductions would present an opinion as a measurement ([`OQ-4`](#why-its-this-way)).

### Role 3: Agentic Scout (`I_scout`)

Evaluates open-ended web traversal, primary-source compliance reading, and competitive teardowns.

- `Data Aggregation` (Browser) — **25%**
- `Analysis-Driven Action` (Browser) — **25%**
- `Regulatory & Compliance` (Research) — **20%**
- `Strategy` (Research) — **15%**
- `Structural Integrity` (Browser) — **15%**

$$
I_{\text{scout}} = 0.25 s_{\text{agg}} + 0.25 s_{\text{act}} + 0.20 s_{\text{reg}} + 0.15 s_{\text{strat}} + 0.15 s_{\text{struct}}
$$

### Role 4: Bounded Leaf Worker (`I_worker`)

Evaluates fast, low-cost subagents executing short (`<8k`-token, 1–3 turn) modular tasks.

- `Cloud Infrastructure` (Coding) — **25%**
- `Memory & Tools` (Coding) — **25%**
- `Billing & Limits` (Coding) — **25%**
- `LLM API Integration` (Coding) — **25%**

$$
I_{\text{worker}} = 0.25 s_{\text{cloud}} + 0.25 s_{\text{mem}} + 0.25 s_{\text{bill}} + 0.25 s_{\text{wire}}
$$

**Ordering, not a threshold gate.** Leaf candidates are never filtered by a score or single-leg price cutoff ([`OQ-3`](#why-its-this-way)). Instead, the calculator assigns `leaf_rank` by sorting candidates on `leaf_worker_eb` descending, breaking ties by `leaf_blended_cost_per_mtok` ascending (80% input / 20% output), with unknown prices ordered after every known price at the same score. The operator picks the highest-ordered candidate with a dispatchable route; `leaf_speed_tok_s` is `null` because LiveBench does not report token throughput.

---

## Statistical scoring: Empirical Bayes shrinkage and tiers

LiveBench 2.0 reports one run per model and several subtasks contain only 3–4 items (for example, Browser *Constraint Adherence* and Research *Strategy*). To damp small-sample noise without discarding observations, `get_shrunk_task_score` applies Empirical Bayes (EB) shrinkage to each subtask:

$$
\hat{s}_i = \frac{n_i s_i + M \mu_0}{n_i + M}
$$

where $n_i$ is the subtask item count from `breakdown_2026_09_02.json` (default `4` if absent), $M$ is `prior_weight`, and $\mu_0$ is the model's task-weighted average across the same suite (falling back to the subtask's grand mean across models, or `50.0` if unavailable).

`compute_composite_role` propagates Wilson/Laplace-smoothed subtask variance across weights to emit a 95% confidence interval clamped to `[0.0, 100.0]`, and maps each EB composite score to a coarse capability tier:

- `Tier 1 (Lead)`: $\ge 85.0$
- `Tier 2 (Workhorse)`: $[70.0, 85.0)$
- `Tier 3 (Specialist)`: $[55.0, 70.0)$
- `Tier 4 (Below Threshold)`: $< 55.0$

Because top-10 confidence intervals frequently overlap by $\pm 15$ points, rankings establish **coarse capability tiers and economic boundaries**, not fine-grained integer ordering.

---

## Calculator CLI and JSON contract

`scripts/calculate-role-indices.py` is a stdlib-only Python CLI:

```bash
python3 scripts/calculate-role-indices.py \
  --livebench-dir data/livebench/latest \
  --out data/benchmarks/role-model-indices.json \
  --top 10
```

- **Inputs:** Requires `breakdown_2026_09_02.json` and `cost_2026_09_02.csv` inside `--livebench-dir`.
- **Provenance:** Resolves `--livebench-dir` via `Path.resolve()` and writes the concrete snapshot path into `source_dataset` so advancing the `latest` symlink cannot silently relabel older artifacts.
- **Canonicalization:** `MODEL_METADATA` tags all Flash-family models with explicit `display_name`, `version`, `release_date`, and `canonical_status` (distinguishing, for example, superseded `deepseek-v4.1-flash (0910)` from canonical `deepseek-v4.1-flash-1017 (1017)`).
- **Pricing and quota:** Missing cost-card entries emit `null` (`input_price_per_m`, `output_price_per_m`, `cost_per_1k_output`, `leaf_blended_cost_per_mtok`) rather than `0.0` — an absent price is unknown, never free. Models in `contributor_quota_models` (`muse-spark-1.3`) are flagged `contributor_quota: true` with effective price `0.0` for leaf-blended ordering while retaining their list prices in `input_price_per_m` / `output_price_per_m`.
- **Output:** Writes JSON schema version `1` to `--out` and prints top-`N` plus `TRACKED_LATEST_SUBSCRIPTION_MODELS` tables to stdout (or prints JSON directly when `--json` is passed).

For the full ranked tables, head-to-head Flash analysis, and subscription portfolio comparison computed from `data/livebench/2026-10-18`, see [`role-based-model-rankings.md`](role-based-model-rankings.md).

---

## Operational routing boundaries

- **The mid-tier cost dead zone (`claude-sonnet-5.5`):** Deprecated from default routing on **cost at implementation volume**, not capability ([`OQ-2`](#why-its-this-way)). It ranks near the top on implementation and scouting, but its list pricing ($2.00/$10.00 per Mtok) is much higher than metered workhorses (`deepseek-v4.1-flash-1017` at $0.15/$0.60) while trailing frontier leads on architecture. Revisit if effective route pricing drops.
- **Subscription economics are theoretical floors, not metered costs:** List prices from the LiveBench cost card and 100%-utilization floor rates in [`../design/price-model.md`](../design/price-model.md#5-the-capacity-model-at-100-utilization) and [`role-based-model-rankings.md`](role-based-model-rankings.md#3-subscription-economics-at-100-utilization) are upper-bound utilization ceilings, not measured per-task spend. Routing decisions wait on metered TokenBadger telemetry per gate-passing task.
- **Domain specialist review boundary:** LiveBench 2.0 tests general coding, browser, and synthetic tasks with zero coverage of graduate-level physical sciences, PDE boundary dynamics, or scientific literature provenance. Route general software and CLI architecture to frontier software leads (`muse-wonder-1.0`, `claude-opus-5.5`, `gpt-6.1-sol`) and specialized scientific, DSP, or physical-modeling review to `gemini-4-argon`.

---

## What this subsystem does not do

- Does not apply asserted confabulation or context-saturation penalties to mechanical scores.
- Does not filter leaf workers through arbitrary score or single-leg price thresholds.
- Does not measure token throughput (`leaf_speed_tok_s` is `null`), metered per-task cost, or empirical escalation honesty.
- Does not integrate into the `tokenbadger` Go CLI or web dashboard; it runs as a standalone offline Python pipeline over archived LiveBench snapshots.

---

## Why it's this way

Retained rulings from the design phase:

| ID | Why |
| :--- | :--- |
| OQ-1 | Architect evaluation emits both the general baseline (`I_arch`, 20% constraint adherence) and a companion UX-heavy variant (`I_arch_ux`, 40% Product & UX / 25% Constraint Adherence) so frontend-heavy work is not diluted by general research tasks. |
| OQ-2 | `claude-sonnet-5.5` is deprecated from default agent routing on cost at implementation volume rather than capability collapse; revisit if a materially cheaper route appears. |
| OQ-3 | Leaf worker selection is an ordering (`leaf_rank` by EB score, then 80/20 blended effective cost, with unknown prices last) rather than a threshold gate, because fixed score/price cutoffs are arbitrary and single-leg input gates hide output cost. |
| OQ-4 | Confabulation and context-saturation penalties are omitted from the mechanical implementer score (`confabulation_penalty = 0.0`) because unmeasured deductions conflate opinion with benchmark data. |

---

## Current values

Verified at `480996e`. The prose above explains what each setting is for; this table is the only place the exact values live.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Default LiveBench input dir | `data/livebench/latest` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`main`) |
| Default JSON output path | `data/benchmarks/role-model-indices.json` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`main`) |
| Output JSON schema version | `1` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`main`) |
| Empirical Bayes prior weight (`M`) | `4.0` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`get_shrunk_task_score`, `compute_role_indices`) |
| Fallback task count (`n_tasks`) | `4` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`get_task_info`) |
| Fallback grand task mean | `50.0` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`compute_model_suite_scores`, `get_shrunk_task_score`) |
| Tier cutoffs (Tier 1 / Tier 2 / Tier 3) | `85.0` / `70.0` / `55.0` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`compute_composite_role`) |
| `recommended_roles` thresholds (`arch` / `impl` / `scout`) | `85.0` (EB) / `65.0` (raw) / `80.0` (EB) | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`compute_role_indices`) |
| Leaf blended cost weights (input / output) | `0.8` / `0.2` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`compute_role_indices`) |
| Default contributor quota models | `{"muse-spark-1.3"}` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`compute_role_indices`) |
| Confabulation penalty | `0.0` | [`scripts/calculate-role-indices.py`](../../scripts/calculate-role-indices.py) (`compute_role_indices`) |
