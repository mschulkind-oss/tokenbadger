---
title: "Role-Based Model Indices — Implementation Sketch"
status: draft
stage: SKETCH
depends-on: [role-based-model-indices.md#7-decision-ledger]
---

# Role-Based Model Indices — Implementation Sketch

**Status:** 2026-10-15 — ready to implement against settled rulings in [`role-based-model-indices.md`](role-based-model-indices.md#7-decision-ledger).

> **In short.** Implementation sketch for the four Role Indices calculator: an offline aggregation engine that parses LiveBench 2.0 assets and TokenBadger telemetry, applies the four role weighting vectors, and outputs a structured role matrix JSON for CLI and web consumption.

**Reads with:** [`role-based-model-indices.md`](role-based-model-indices.md) (the design document — precedence rule: the design doc wins on all behavior).

---

## 1. Scope and boundaries

This sketch captures settled implementation details and sequencing for computing the four role indices:
- Architect Index task weights are settled per [OQ-1](role-based-model-indices.md#7-decision-ledger).
- Sonnet's placement in routing tables is settled per [OQ-2](role-based-model-indices.md#7-decision-ledger).
- Subagent leaf worker admission criteria are settled per [OQ-3](role-based-model-indices.md#7-decision-ledger).
- Implementer escalation penalty constants are settled per [OQ-4](role-based-model-indices.md#7-decision-ledger).

---

## 2. Component architecture

```mermaid
flowchart LR
    LB["data/livebench/latest/<br/>breakdown + cost + table"] --> Calc["scripts/calculate-role-indices.py"]
    TB["TokenBadger Durables<br/>(rate cards + session cache)"] --> Calc
    Calc --> OutJSON["data/benchmarks/<br/>role-model-indices.json"]
    OutJSON --> CLI["tokenbadger report --roles"]
    OutJSON --> WebTab["/api/v1/benchmarks/roles"]
```

### 2.1 Aggregator script (`scripts/calculate-role-indices.py`)

A stdlib Python script that:
1. Loads `breakdown_2026_09_02.json` and `cost_2026_09_02.csv` from the snapshot directory given by `--livebench-dir` (default `data/livebench/latest`, which points at the newest capture; the 2026-10-18 capture is current — see [livebench-2.0.md](../research/livebench-2.0.md)).
2. Computes the four indices per model:
   - **Architect Partner Index:** Weighted linear combination of Product & UX, Strategy, Constraint Adherence, Sequential Planning, Science & Evidence.
   - **Autonomous Implementer Index:** Weighted linear combination of Systems Engineering, Long-Run Operations, Agent Loop, Memory & Tools, Performance Optimisation, minus context/confabulation penalties.
   - **Agentic Scout Index:** Weighted linear combination of Data Aggregation, Analysis-Driven Action, Regulatory & Compliance, Strategy, Structural Integrity.
   - **Bounded Leaf Worker Index:** Weighted linear combination of Cloud Infrastructure, Memory & Tools, Billing & Limits, LLM API Integration, adjusted by cost and speed.
3. Produces a structured JSON file at `data/benchmarks/role-model-indices.json`.

### 2.2 Output schema sketch

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "version": 1,
  "generated_at": "2026-10-15T21:10:00Z",
  "models": [
    {
      "id": "claude-opus-5",
      "display_name": "Claude Opus 5",
      "scores": {
        "architect_partner": 94.2,
        "autonomous_implementer": 76.4,
        "agentic_scout": 88.4,
        "bounded_leaf_worker": 93.8
      },
      "recommended_roles": ["architect_partner", "agentic_scout"],
      "cost_tier": "premium"
    },
    {
      "id": "deepseek-v4.1-flash",
      "display_name": "DeepSeek V4.1 Flash (:floor)",
      "scores": {
        "architect_partner": 69.4,
        "autonomous_implementer": 68.9,
        "agentic_scout": 72.1,
        "bounded_leaf_worker": 85.4
      },
      "recommended_roles": ["autonomous_implementer", "bounded_leaf_worker"],
      "cost_tier": "budget"
    },
    {
      "id": "muse-spark-1.3",
      "display_name": "Muse Spark 1.3",
      "scores": {
        "architect_partner": 62.1,
        "autonomous_implementer": 40.4,
        "agentic_scout": 61.4,
        "bounded_leaf_worker": 92.7
      },
      "recommended_roles": ["bounded_leaf_worker"],
      "cost_tier": "contributor_quota"
    }
  ]
}
```

---

## 3. Build sequencing

1. **Phase 1: Decision Settlement.** Rulings settled on [OQ-1](role-based-model-indices.md#7-decision-ledger) through [OQ-4](role-based-model-indices.md#7-decision-ledger).
2. **Phase 2: Aggregator Script & Tests.** Implement `scripts/calculate-role-indices.py` with test coverage in `scripts/test_calculate_role_indices.py`.
3. **Phase 3: CLI Integration.** Add `--roles` flag to TokenBadger report CLI.
4. **Phase 4: Web UI Role Matrix View.** Render the four-quadrant role matrix in TokenBadger's web dashboard.
