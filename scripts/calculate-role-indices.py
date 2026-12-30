#!/usr/bin/env python3
"""Calculate the Four Role-Based Model Indices from LiveBench 2.0 assets.

Architecture and invariants: docs/reference/role-based-model-indices.md

Computes:
1. Architect Partner Index (General baseline and UX-heavy variant)
2. Autonomous Implementer Index (mechanical; no asserted penalties)
3. Agentic Scout Index (web research and app testing)
4. Bounded Leaf Worker Index (syntax infilling, ordered by score and blended cost)

Usage:
    python3 scripts/calculate-role-indices.py [--livebench-dir DIR] [--out FILE] [--top N]
"""

from __future__ import annotations

import argparse
import csv
import json
import math
from pathlib import Path
import sys
from typing import Any, Dict, List, Optional


def load_livebench_data(livebench_dir: Path) -> tuple[Dict[str, Any], Dict[str, Dict[str, str]]]:
    breakdown_file = livebench_dir / "breakdown_2026_09_02.json"
    cost_file = livebench_dir / "cost_2026_09_02.csv"

    if not breakdown_file.exists():
        raise FileNotFoundError(f"Missing breakdown file: {breakdown_file}")
    if not cost_file.exists():
        raise FileNotFoundError(f"Missing cost file: {cost_file}")

    with open(breakdown_file, encoding="utf-8") as f:
        breakdown = json.load(f)

    costs: Dict[str, Dict[str, str]] = {}
    with open(cost_file, encoding="utf-8") as f:
        reader = csv.DictReader(f)
        for row in reader:
            costs[row["model"]] = row

    return breakdown, costs


# Explicit model metadata for release date, version, and canonicalization status.
# All flash models must be labeled with their date/version.
MODEL_METADATA: Dict[str, Dict[str, Any]] = {
    "deepseek-v4.1-flash": {
        "canonical_name": "deepseek-v4.1-flash-0910",
        "display_name": "deepseek-v4.1-flash (0910)",
        "version": "2026-09-10",
        "release_date": "2026-09-10",
        "canonical_status": "superseded",
        "family": "deepseek-flash",
        "notes": "Initial DeepSeek V4.1 Flash release (2026-09-10); superseded by 1017",
    },
    "deepseek-v4.1-flash-1017": {
        "canonical_name": "deepseek-v4.1-flash-1017",
        "display_name": "deepseek-v4.1-flash-1017 (1017)",
        "version": "2026-10-17",
        "release_date": "2026-10-17",
        "canonical_status": "canonical_latest",
        "family": "deepseek-flash",
        "notes": "Canonical DeepSeek V4.1 Flash update (2026-10-17); primary implementer/leaf workhorse",
    },
    "deepseek-v4-flash-vision": {
        "canonical_name": "deepseek-v4-flash-vision-exp",
        "display_name": "deepseek-v4-flash-vision (exp)",
        "version": "exp",
        "release_date": "2026-07-31",
        "canonical_status": "experimental",
        "family": "deepseek-flash",
        "notes": "Experimental multimodal vision release (2026-07-31)",
    },
    "deepseek-v4-flash": {
        "canonical_name": "deepseek-v4-flash-legacy",
        "display_name": "deepseek-v4-flash (legacy)",
        "version": "2026-06",
        "release_date": "2026-06",
        "canonical_status": "legacy",
        "family": "deepseek-flash",
        "notes": "Legacy DeepSeek V4 Flash",
    },
    "gemini-3.8-flash": {
        "canonical_name": "gemini-3.8-flash",
        "display_name": "gemini-3.8-flash (2026-08)",
        "version": "2026-08",
        "release_date": "2026-08",
        "canonical_status": "canonical_latest",
        "family": "gemini-flash",
        "notes": "Fast multimodal lead (Google Antigravity baseline)",
    },
    "gemini-3.7-flash": {
        "canonical_name": "gemini-3.7-flash",
        "display_name": "gemini-3.7-flash (2026-02)",
        "version": "2026-02",
        "release_date": "2026-02",
        "canonical_status": "superseded",
        "family": "gemini-flash",
        "notes": "Previous generation Gemini Flash (2026-02)",
    },
    "qwen3.8-flash": {
        "canonical_name": "qwen3.8-flash-next",
        "display_name": "qwen3.8-flash (next)",
        "version": "next",
        "release_date": "2026-09",
        "canonical_status": "canonical_latest",
        "family": "qwen-flash",
        "notes": "Qwen3.8-Flash-Next release (2026-09)",
    },
    "glm-5.3-flash": {
        "canonical_name": "glm-5.3-flash",
        "display_name": "glm-5.3-flash (2026-08)",
        "version": "2026-08",
        "release_date": "2026-08",
        "canonical_status": "canonical_latest",
        "family": "glm-flash",
        "notes": "Z.AI fast release (2026-08)",
    },
    "smaug-flash": {
        "canonical_name": "smaug-flash",
        "display_name": "smaug-flash (2026-09)",
        "version": "2026-09",
        "release_date": "2026-09",
        "canonical_status": "canonical_latest",
        "family": "smaug-flash",
        "notes": "Smaug fast release (2026-09)",
    },
}


def get_task_info(breakdown: Dict[str, Any], suite: str, task: str) -> tuple[int, str]:
    suite_data = breakdown.get(suite, {})
    parts = suite_data.get("parts", [])
    for p in parts:
        if p.get("name") == task:
            return int(p.get("tasks", 4)), p.get("gloss", "")
    return 4, ""


def compute_model_suite_scores(
    breakdown: Dict[str, Any]
) -> tuple[Dict[str, Dict[str, float]], Dict[str, Dict[str, float]]]:
    """Computes each model's weighted average score per suite, plus grand task means."""
    model_suite_scores: Dict[str, Dict[str, float]] = {}
    grand_task_means: Dict[str, Dict[str, float]] = {}

    for suite_name, suite_data in breakdown.items():
        parts = suite_data.get("parts", [])
        grand_task_means[suite_name] = {}
        for p in parts:
            tname = p.get("name", "")
            t_scores = [
                float(m_data["scores"][tname])
                for m_data in suite_data.get("models", {}).values()
                if isinstance(m_data, dict) and "scores" in m_data and tname in m_data["scores"]
            ]
            grand_task_means[suite_name][tname] = sum(t_scores) / len(t_scores) if t_scores else 50.0

        for model_name, m_data in suite_data.get("models", {}).items():
            if not isinstance(m_data, dict):
                continue
            if model_name not in model_suite_scores:
                model_suite_scores[model_name] = {}
            m_scores = m_data.get("scores", {})
            tot_tasks = sum(p.get("tasks", 0) for p in parts if p.get("name") in m_scores)
            if tot_tasks > 0:
                weighted_score = sum(
                    m_scores[p["name"]] * p.get("tasks", 0)
                    for p in parts
                    if p.get("name") in m_scores
                ) / tot_tasks
                model_suite_scores[model_name][suite_name] = weighted_score
            elif m_scores:
                model_suite_scores[model_name][suite_name] = sum(m_scores.values()) / len(m_scores)

    return model_suite_scores, grand_task_means


def get_shrunk_task_score(
    breakdown: Dict[str, Any],
    suite: str,
    task: str,
    model: str,
    model_suite_scores: Dict[str, Dict[str, float]],
    grand_task_means: Dict[str, Dict[str, float]],
    prior_weight: float = 4.0,
) -> tuple[float, float, float, int]:
    """Returns (raw_score, eb_shrunk_score, standard_error, n_tasks).

    Uses Empirical Bayes to shrink low-sample tasks toward the model's overall
    suite capability (or task grand mean if unavailable).
    """
    suite_data = breakdown.get(suite, {})
    models = suite_data.get("models", {})
    model_data = models.get(model, {}) if isinstance(models, dict) else {}
    scores = model_data.get("scores", {}) if isinstance(model_data, dict) else {}
    n_tasks, _ = get_task_info(breakdown, suite, task)

    prior = model_suite_scores.get(model, {}).get(suite)
    if prior is None or prior == 0.0:
        prior = grand_task_means.get(suite, {}).get(task, 50.0)

    if isinstance(scores, dict) and task in scores and scores[task] is not None:
        raw_s = float(scores[task])
        # Empirical Bayes shrinkage: (n * raw + M * prior) / (n + M)
        shrunk_s = (n_tasks * raw_s + prior_weight * prior) / (n_tasks + prior_weight)
        eff_n = n_tasks
    else:
        raw_s = float(prior)
        shrunk_s = float(prior)
        eff_n = 0

    # Wilson / Laplace smoothed standard error for proportion
    p = shrunk_s / 100.0
    var_p = (p * (1.0 - p) + 0.25 / max(1, eff_n)) / (eff_n + 1.0)
    se_s = 100.0 * math.sqrt(max(0.0, var_p))

    return raw_s, shrunk_s, se_s, eff_n


def compute_composite_role(
    task_specs: List[tuple[str, str, float]],
    breakdown: Dict[str, Any],
    model: str,
    model_suite_scores: Dict[str, Dict[str, float]],
    grand_task_means: Dict[str, Dict[str, float]],
    prior_weight: float = 4.0,
) -> tuple[float, float, float, List[float], str]:
    raw_tot = 0.0
    eb_tot = 0.0
    var_tot = 0.0
    for suite, task, weight in task_specs:
        raw_s, eb_s, se_s, _ = get_shrunk_task_score(
            breakdown, suite, task, model, model_suite_scores, grand_task_means, prior_weight
        )
        raw_tot += weight * raw_s
        eb_tot += weight * eb_s
        var_tot += (weight ** 2) * (se_s ** 2)

    se_tot = math.sqrt(var_tot)
    ci_low = max(0.0, round(eb_tot - 1.96 * se_tot, 1))
    ci_high = min(100.0, round(eb_tot + 1.96 * se_tot, 1))

    if eb_tot >= 85.0:
        tier = "Tier 1 (Lead)"
    elif eb_tot >= 70.0:
        tier = "Tier 2 (Workhorse)"
    elif eb_tot >= 55.0:
        tier = "Tier 3 (Specialist)"
    else:
        tier = "Tier 4 (Below Threshold)"

    return raw_tot, eb_tot, se_tot, [ci_low, ci_high], tier


def compute_role_indices(
    breakdown: Dict[str, Any],
    costs: Dict[str, Dict[str, str]],
    contributor_quota_models: Optional[set[str]] = None,
    prior_weight: float = 4.0,
) -> List[Dict[str, Any]]:
    # No confabulation penalty is applied to any mechanical score. Escalation
    # honesty is a governance concern with no event log, rubric, or measured
    # per-model rate behind it; embedding an asserted deduction in a
    # calculated index would present an opinion as a measurement
    # (docs/reference/role-based-model-indices.md#why-its-this-way, OQ-4).
    if contributor_quota_models is None:
        contributor_quota_models = {"muse-spark-1.3"}

    # Discover all evaluated models across all suites
    all_models: set[str] = set()
    for suite in breakdown.values():
        if isinstance(suite, dict) and "models" in suite:
            all_models.update(suite["models"].keys())

    model_suite_scores, grand_task_means = compute_model_suite_scores(breakdown)
    results: List[Dict[str, Any]] = []

    # Role task specifications: [(suite, task, weight)]
    arch_gen_tasks = [
        ("Coding", "Product & UX", 0.25),
        ("Research", "Strategy", 0.25),
        ("Browser", "Constraint Adherence", 0.20),
        ("Browser", "Sequential Planning", 0.15),
        ("Research", "Science & Evidence", 0.15),
    ]

    arch_ux_tasks = [
        ("Coding", "Product & UX", 0.40),
        ("Browser", "Constraint Adherence", 0.25),
        ("Browser", "Sequential Planning", 0.20),
        ("Research", "Strategy", 0.15),
    ]

    impl_tasks = [
        ("Long-Horizon", "Systems Engineering", 0.30),
        ("Long-Horizon", "Long-Run Operations", 0.25),
        ("Coding", "Agent Loop", 0.15),
        ("Coding", "Memory & Tools", 0.15),
        ("Long-Horizon", "Performance Optimisation", 0.15),
    ]

    scout_tasks = [
        ("Browser", "Data Aggregation", 0.25),
        ("Browser", "Analysis-Driven Action", 0.25),
        ("Research", "Regulatory & Compliance", 0.20),
        ("Research", "Strategy", 0.15),
        ("Browser", "Structural Integrity", 0.15),
    ]

    leaf_tasks = [
        ("Coding", "Cloud Infrastructure", 0.25),
        ("Coding", "Memory & Tools", 0.25),
        ("Coding", "Billing & Limits", 0.25),
        ("Coding", "LLM API Integration", 0.25),
    ]

    for model in sorted(all_models):
        # 1. Architect Partner (General Baseline)
        arch_gen_raw, arch_gen_eb, arch_gen_se, arch_gen_ci, arch_gen_tier = compute_composite_role(
            arch_gen_tasks, breakdown, model, model_suite_scores, grand_task_means, prior_weight
        )

        # 1b. Architect Partner (UX-Heavy Variant)
        arch_ux_raw, arch_ux_eb, arch_ux_se, arch_ux_ci, arch_ux_tier = compute_composite_role(
            arch_ux_tasks, breakdown, model, model_suite_scores, grand_task_means, prior_weight
        )

        # 2. Autonomous Implementer
        impl_raw, impl_eb, impl_se, impl_ci, impl_tier = compute_composite_role(
            impl_tasks, breakdown, model, model_suite_scores, grand_task_means, prior_weight
        )
        impl_adjusted = impl_raw

        # 3. Agentic Scout
        scout_raw, scout_eb, scout_se, scout_ci, scout_tier = compute_composite_role(
            scout_tasks, breakdown, model, model_suite_scores, grand_task_means, prior_weight
        )

        # 4. Bounded Leaf Worker
        leaf_raw, leaf_eb, leaf_se, leaf_ci, leaf_tier = compute_composite_role(
            leaf_tasks, breakdown, model, model_suite_scores, grand_task_means, prior_weight
        )

        # Economic attributes.
        cost_row = costs.get(model)
        price_known = cost_row is not None and cost_row.get("input_price_per_million") not in (None, "") \
            and cost_row.get("output_price_per_million") not in (None, "")
        if price_known:
            in_price: Optional[float] = float(cost_row["input_price_per_million"])
            out_price: Optional[float] = float(cost_row["output_price_per_million"])
        else:
            in_price = None
            out_price = None
        out_per_1k = out_price / 1000.0 if out_price is not None else None

        is_contributor = model in contributor_quota_models
        effective_in_price = 0.0 if is_contributor else in_price
        effective_out_price = 0.0 if is_contributor else out_price

        # Leaf selection ordering by score then blended cost
        if effective_in_price is None or effective_out_price is None:
            leaf_blended_cost: Optional[float] = None
        else:
            leaf_blended_cost = 0.8 * effective_in_price + 0.2 * effective_out_price

        # Recommended roles classification
        roles: List[str] = []
        if arch_gen_eb >= 85.0:
            roles.append("architect_partner")
        if impl_adjusted >= 65.0:
            roles.append("autonomous_implementer")
        if scout_eb >= 80.0:
            roles.append("agentic_scout")

        meta = MODEL_METADATA.get(model, {})
        display_name = meta.get("display_name", model)
        version = meta.get("version")
        release_date = meta.get("release_date")
        canonical_status = meta.get("canonical_status")

        results.append({
            "model": model,
            "display_name": display_name,
            "version": version,
            "release_date": release_date,
            "canonical_status": canonical_status,
            "architect_general": round(arch_gen_eb, 1),
            "architect_general_raw": round(arch_gen_raw, 1),
            "architect_general_eb": round(arch_gen_eb, 1),
            "architect_general_se": round(arch_gen_se, 1),
            "architect_general_ci95": arch_gen_ci,
            "architect_general_tier": arch_gen_tier,

            "architect_ux": round(arch_ux_eb, 1),
            "architect_ux_raw": round(arch_ux_raw, 1),
            "architect_ux_eb": round(arch_ux_eb, 1),
            "architect_ux_se": round(arch_ux_se, 1),
            "architect_ux_ci95": arch_ux_ci,
            "architect_ux_tier": arch_ux_tier,

            "implementer_raw": round(impl_raw, 1),
            "implementer_adjusted": round(impl_adjusted, 1),
            "implementer_eb": round(impl_eb, 1),
            "implementer_se": round(impl_se, 1),
            "implementer_ci95": impl_ci,
            "implementer_tier": impl_tier,

            "confabulation_penalty": 0.0,

            "scout": round(scout_eb, 1),
            "scout_raw": round(scout_raw, 1),
            "scout_eb": round(scout_eb, 1),
            "scout_se": round(scout_se, 1),
            "scout_ci95": scout_ci,
            "scout_tier": scout_tier,

            "leaf_worker": round(leaf_eb, 1),
            "leaf_worker_raw": round(leaf_raw, 1),
            "leaf_worker_eb": round(leaf_eb, 1),
            "leaf_worker_se": round(leaf_se, 1),
            "leaf_worker_ci95": leaf_ci,
            "leaf_worker_tier": leaf_tier,

            "leaf_blended_cost_per_mtok": None if leaf_blended_cost is None else round(leaf_blended_cost, 4),
            "leaf_speed_tok_s": None,
            "recommended_roles": roles,
            "input_price_per_m": in_price,
            "output_price_per_m": out_price,
            "cost_per_1k_output": None if out_per_1k is None else round(out_per_1k, 4),
            "contributor_quota": is_contributor,
        })

    # Leaf ordering: EB score first, then blended effective cost
    def leaf_order_key(r: Dict[str, Any]) -> tuple:
        blended = r["leaf_blended_cost_per_mtok"]
        return (
            -r["leaf_worker_eb"],
            1 if blended is None else 0,
            0.0 if blended is None else blended,
        )

    leaf_order = sorted(results, key=leaf_order_key)
    for rank, r in enumerate(leaf_order, 1):
        r["leaf_rank"] = rank

    return results


TRACKED_LATEST_SUBSCRIPTION_MODELS = {
    # OpenAI Codex
    "gpt-6-astra", "gpt-6.1-sol", "gpt-6-sol", "gpt-6-luna",
    # Anthropic Claude
    "claude-opus-5.5", "claude-fable-5.1", "claude-haiku-5.5", "claude-sonnet-5.5",
    # Meta Muse
    "muse-wonder-1.0", "muse-spark-1.3",
    # Google Antigravity
    "gemini-4-argon", "gemini-3.8-flash",
    # Meta Muse (additional tracked variant)
    "muse-spark-open",
    # Workhorses & Subagent Contenders
    "deepseek-v4.1-flash", "deepseek-v4.1-flash-1017", "mimo-v2.6-pro",
    "qwen3.8-flash", "qwen3.8-27b",
}


def print_rankings(results: List[Dict[str, Any]], top_n: int = 10) -> None:
    print("=" * 90)
    print("FOUR ROLE-BASED MODEL INDICES — LIVEBENCH 2.0 EVALUATION (EMPIRICAL BAYES)")
    print("=" * 90)

    categories = [
        ("1. Architect Partner (General Baseline)", "architect_general", "architect_general_raw", "architect_general_ci95"),
        ("1b. Architect Partner (UX-Heavy Variant)", "architect_ux", "architect_ux_raw", "architect_ux_ci95"),
        ("2. Autonomous Implementer (Vibe Coding)", "implementer_eb", "implementer_raw", "implementer_ci95"),
        ("3. Agentic Scout (Research & Exploration)", "scout", "scout_raw", "scout_ci95"),
        ("4. Bounded Leaf Worker (Sub-Agent Delegation)", "leaf_worker", "leaf_worker_raw", "leaf_worker_ci95"),
    ]

    for title, key, raw_key, ci_key in categories:
        print(f"\n--- Top {top_n}: {title} ---")
        sorted_models = sorted(results, key=lambda x: x[key], reverse=True)

        top_models = sorted_models[:top_n]
        remaining_tracked = [
            (rank, r) for rank, r in enumerate(sorted_models, 1)
            if rank > top_n and r["model"] in TRACKED_LATEST_SUBSCRIPTION_MODELS
        ]

        print(f"{'Rank':<4} {'Model':<30} {'Score(EB)':<10} {'95% CI':<16} {'Raw':<6} {'Cost/1k':<9} {'Notes / Status'}")
        print("-" * 90)

        def print_row(rank: int, r: Dict[str, Any]) -> None:
            if r["contributor_quota"]:
                cost_str = "$0.0000*"
            elif r["cost_per_1k_output"] is None:
                cost_str = "n/a"
            else:
                cost_str = f"${r['cost_per_1k_output']:.4f}"
            notes: List[str] = []
            if key == "leaf_worker":
                blended = r["leaf_blended_cost_per_mtok"]
                blended_str = "n/a" if blended is None else f"${blended:.2f}"
                notes.append(f"leaf order #{r['leaf_rank']}, blended {blended_str}/Mtok")
            if r["model"] == "claude-sonnet-5.5":
                notes.append("Muddle in Middle")
            elif r["model"] == "deepseek-v4.1-flash":
                notes.append("Initial 0910 release (superseded by 1017)")
            elif r["model"] == "deepseek-v4.1-flash-1017":
                notes.append("Canonical 1017 update; value workhorse")
            elif r.get("version"):
                notes.append(f"ver {r['version']}")

            disp_name = r.get("display_name", r["model"])
            ci = r.get(ci_key, [0.0, 100.0])
            ci_str = f"[{ci[0]:4.1f}, {ci[1]:4.1f}]"
            raw_val = r.get(raw_key, 0.0)
            print(f"{rank:<4} {disp_name:<30} {r[key]:<10.1f} {ci_str:<16} {raw_val:<6.1f} {cost_str:<9} {', '.join(notes)}")

        for rank, r in enumerate(top_models, 1):
            print_row(rank, r)

        for rank, r in remaining_tracked:
            print_row(rank, r)


def main() -> int:
    parser = argparse.ArgumentParser(description="Calculate Role-Based Model Indices from LiveBench data.")
    parser.add_argument("--livebench-dir", type=Path, default=Path("data/livebench/latest"),
                        help="Directory containing breakdown_2026_09_02.json and cost_2026_09_02.csv "
                             "(default: data/livebench/latest)")
    parser.add_argument("--out", type=Path, default=Path("data/benchmarks/role-model-indices.json"),
                        help="Output JSON file path")
    parser.add_argument("--top", type=int, default=10, help="Number of models to display per role ranking")
    parser.add_argument("--json", action="store_true", help="Output JSON directly to stdout")

    args = parser.parse_args()

    try:
        breakdown, costs = load_livebench_data(args.livebench_dir)
    except FileNotFoundError as err:
        print(f"Error loading LiveBench data: {err}", file=sys.stderr)
        return 1

    results = compute_role_indices(breakdown, costs)

    # Record the snapshot the data actually came from, not the `latest` symlink
    # used to select it, so a later refresh cannot silently re-label these scores.
    resolved_dataset = args.livebench_dir.resolve()
    try:
        source_dataset = str(resolved_dataset.relative_to(Path.cwd().resolve()))
    except ValueError:
        source_dataset = str(resolved_dataset)

    # Ensure parent dir exists and save JSON
    args.out.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "version": 1,
        "source_dataset": source_dataset,
        "total_models": len(results),
        "models": results,
    }
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(payload, f, indent=2)

    if args.json:
        print(json.dumps(payload, indent=2))
    else:
        print_rankings(results, top_n=args.top)
        print(f"\n[Saved structured indices to {args.out}]")

    return 0


if __name__ == "__main__":
    sys.exit(main())
