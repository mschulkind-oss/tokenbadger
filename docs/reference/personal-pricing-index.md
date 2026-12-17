---
title: "Personal Pricing Index — one number per model at your workload shape"
author: "tokenbadger workflow"
date: 2026-11-12
status: accepted
tags: [reference, pricing, index, workload-shape, openrouter, subscription]
summary: "MPI collapses a model's input, output and cache rates into one effective $/Mtok at the operator's measured workload shape (98.4% cache, out/in 0.178, cache/in 48.3), normalized to input price so models can be compared on the axis the operator actually reasons in. Includes API list rates and full-utilization subscription rates."
vantage:
  status-chip: true
---

# Personal Pricing Index

**Status:** HISTORICAL BASELINE (MPI, November 2026) — superseded for public CLI/API use by [`personal-pricing-index-v2.md`](../design/personal-pricing-index-v2.md). This **reference** preserves the original November 2026 `MPI` personal baseline tables and arithmetic; the public `tokenbadger pricing index` and `tokenbadger pricing shape` commands compute `PPI` from user-derived workload shapes normalized against `UnitPPIAnchor()` (`$1 / $5 / $0.05 / $1.25`). A row is a price comparison at a stated workload, not a recommendation.

## 1. Why an index

A model's headline rate is three numbers (input, output, cache read), and the operator reads them on **input price** — $2 for Sol, $4 for Opus 5.5, and the rest follows because output is ~5x input and cache read ~0.05–0.1x input. That mental model works for list prices but not for cost: at a 97–98% cache hit the **cache-read rate**, not the input rate, sets the bill.

MPI bridges the two: it keeps the input price as the anchor and collapses the other two rates into an **input-anchored multiple** at the operator's real token shape.

## 2. The workload shape & profile policy

**Profile policy (2026-11-13):**
- **Never fold per-provider observed cache hit into MPI.** Apart from discrete cold-cache drops (`Drop<5m`), per-provider observed cache hit is workload randomness and distorts rate-card comparisons.
- **Workhorse baseline:** Use the **past 7 days aggregate DeepSeek usage mix** (`input`, `cacheRead`, `cacheWrite`, `output` across all DeepSeek turns, assuming perfectly behaved providers that never lose cache) as the fixed workload proxy for all workhorse-tier pricing.
- **Designer baseline:** Similarly, when pricing designer-tier models, use the **past 7 days aggregate usage mix of designer models** as the fixed workload proxy.

**Current 7-day DeepSeek workhorse baseline (2026-11-07 – 2026-11-13, `n = 16,877` turns):**
`54.74M input / 2,053.55M cacheRead / 0M cacheWrite / 11.88M output` (`97.40%` cache hit):

```text
out/in   = 0.2170
cache/in = 37.52
cw/in    = 0.000
total/in = 1 + 0.2170 + 37.52 = 38.734
```

At this 2026-11-13 workhorse shape, the **Sol 6.1 (OR)** anchor (`$2.00 / $10.00 / $0.10`) has `M = 3.9607` and `actual_eff = $0.20451/Mtok` (the invariant `MPI(5x out / 0.05x cache) = list_in` still holds exactly).

*(Historical 2026-11-12 table snapshot below used the 2026-11-12 7-day window: `38.49M input / 2,433.5M cache / 8.37M output`, `98.44%` cache hit, `out/in = 0.178`, `cache/in = 48.3`, `total/in = 49.478`, `Sol 6.1 OR = $0.17402/Mtok`.)*

This is the load-bearing assumption. A different workload shape moves every row: a cold-cache run is far more sensitive to the input rate, a cache-heavy run to the cache-read rate.

## 3. The arithmetic

The `in $` column is always the **list input price** — the anchor the operator reasons in ($0.10 Ember, $2 Sol, $10 Astra). The index then folds the workload shape and the subscription discount in:

```text
M         = 1 + (out/in)(0.178) + (cache/in)(48.3)     # input-anchored multiple
list eff  = in * M / 49.478                            # $/Mtok at list, at this shape
actual    = list eff / discount                        # sub rows: full-utilization shadow
```

`M` is how many input-priced units one input token plus its 48.3 cache and 0.178 output tokens costs. `disc` is the subscription's full-utilization discount (1x for metered API rows).

## 3b. The Sol-OR-normalized index

The list-anchored table is the wrong ordering for cost: on list input DeepSeek ($0.03) looks cheaper than Ember ($0.10), but at the workload Ember ($0.00086) is 5x cheaper than DeepSeek ($0.00443). The index makes the **ratio of index values equal the ratio of actual workload cost**, anchored on the one model whose list input is already the operator's mental datum: Sol 6.1 at list, $2.00.

```text
MPI(model) = 2 * (actual_eff(model) / actual_eff(Sol 6.1 at OR list))
```

The anchor is Sol **OR** ($2 list input), not Sol sub. That choice matters: Sol sub is $0.0174 effective, so anchoring on it would put "2.00" on a model the operator thinks of as $0.10, and every reader would read the wrong ratio. Sol OR has list input $2, so MPI(Sol OR) = 2.00 and the number agrees with the list price for every model whose shape is the standard 5x output / 0.05x cache.

| Model | MPI (Sol OR=$2) | vs Sol OR | actual $/Mtok | list in $ | src |
|---|---:|---:|---:|---:|---|
| Spark contributor (sub) | 0.0084 | 0.004x | 0.00073 | 0.10 | sub |
| Ember ≤200K (sub) | 0.0099 | 0.005x | 0.00086 | 0.10 | sub |
| Codex Luna (sub) | 0.0283 | 0.014x | 0.00246 | 0.10 | sub |
| Ember >200K (sub) | 0.0297 | 0.015x | 0.00258 | 0.30 | sub |
| DeepSeek Particle AI | 0.0509 | 0.025x | 0.00443 | 0.03 | api |
| DeepSeek Ionstream flex | 0.0534 | 0.027x | 0.00465 | 0.08 | api |
| Spark contributor (OR) | 0.0539 | 0.027x | 0.00469 | 0.10 | api |
| DeepSeek DeepInfra flex | 0.0548 | 0.027x | 0.00477 | 0.08 | api |
| DeepSeek Morph (current) | 0.0665 | 0.033x | 0.00579 | 0.02 | api |
| DeepSeek StreamLake | 0.0688 | 0.034x | 0.00599 | 0.11 | api |
| Wonder (sub) | 0.0827 | 0.041x | 0.00720 | 4.00 | sub |
| Ember ≤200K (OR) | 0.0887 | 0.044x | 0.00772 | 0.10 | api |
| DeepSeek 1p | 0.0933 | 0.047x | 0.00812 | 0.15 | api |
| Gemini pool — Flash + Hydrogen (AGY sub) | 0.1461 | 0.073x | 0.01271 | — | sub |
| Luna (OR) | 0.1561 | 0.078x | 0.01358 | 0.10 | api |
| Sol 6.1 (sub) | 0.2000 | 0.100x | 0.01740 | 2.00 | sub |
| Wonder Full (sub) | 0.2195 | 0.110x | 0.01910 | 8.00 | sub |
| Ember >200K (OR) | 0.2663 | 0.133x | 0.02317 | 0.30 | api |
| Gemini 4 Argon (AGY sub) | 0.9410 | 0.471x | 0.08187 | — | sub |
| Terra (OR) | 1.0000 | 0.500x | 0.08701 | 1.00 | api |
| Codex Astra (sub) | 1.1263 | 0.563x | 0.09800 | 10.00 | sub |
| Gemini 3.8 Flash (OR) | 1.2878 | 0.644x | 0.11205 | 0.825 | api |
| Gemini 4 Hydrogen (OR) | 1.5000 | 0.750x | 0.13051 | 1.50 | api |
| **Sol 6.1 (OR) — anchor** | **2.0000** | **1.0x** | 0.17402 | 2.00 | api |
| Gemini 4 Argon (OR) | 2.0000 | 1.0x | 0.17402 | 2.00 | api |
| Gemini 4 Carbon (OR) | 2.0000 | 1.0x | 0.17402 | 2.00 | api |
| Sonnet 5 (OR) | 3.1219 | 1.56x | 0.27164 | 2.00 | api |
| Opus 5.5 (OR) | 3.9999 | 2.0x | 0.34803 | 4.00 | api |
| Wonder (OR) | 3.9999 | 2.0x | 0.34803 | 4.00 | api |
| Opus 5 (OR) | 7.8047 | 3.9x | 0.67909 | 5.00 | api |
| Astra (OR) | 15.6095 | 7.8x | 1.35818 | 10.00 | api |

**The invariant:** MPI equals the list input price for every model whose shape is the standard 5x output / 0.05x cache (Terra 1.00, Sol 2.00, Opus 5.5 4.00, Wonder 4.00). Models with a different shape move off it, and that movement is the information: Opus 5 ($5 → 7.80) and Astra ($10 → 15.61) carry a 0.1x cache ratio, so the cache-heavy workload penalizes them; Morph ($0.02 → 0.0665) carries an 18x output ratio, so the shape inflates it 3.3x.

## 3c. AGY (Antigravity) rows

AGY is one $20/mo subscription that reports two independent pools: a weekly
pool that only Argon draws on, and a pool Flash and Hydrogen share. Each
pool's capacity is measured by burning a known fraction of it and reading the
telemetry percent, then converting with the §6 formula
(`$fee / (tokens_per_1pct * 100 * 52/12)`):

| Pool | window tokens | pool % | tokens / 1% | weekly 100% | monthly | actual $/Mtok | MPI |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Argon (weekly only) | 51.30M | 91% | 563.7k | 56.4M | 244.3M | 0.08187 | 0.941 |
| Flash + Hydrogen (shared) | 25.42M | 7% | 3.63M | 363.1M | 1,573.6M | 0.01271 | 0.146 |

**The split inside the shared pool is token-measured, the percent is not.**
`tokenbadger quota correlate --plan antigravity` joins each AGY session's model
segments to the quota window that contains it, so Flash's 21.83M and
Hydrogen's 3.59M are measured per model. The 7% is the pool's, and nothing
records which model caused it. Dividing 25.42M by 7% is measured; dividing
*that* between Flash and Hydrogen is not — it assumes both burn the pool at
the same rate per token, which nothing verifies. Presenting a per-model
percent-per-Mtok therefore needs either windows in which only one of the two
ran, or a least-squares fit of `pool_delta = a·Flash + b·Hydrogen` over
per-window edges; the `window_series` edge log landed for exactly that
(`internal/quota/tracker.go`, `WindowSeries`) and is still accumulating.

The AGY rows carry no `list in $` anchor of their own, because the subscription
prices tokens rather than models; the same models do have OpenRouter list prices
(§3d), which is what makes the two views comparable: Argon is 0.941 on the sub
and 2.00 metered, the Flash+Hydrogen pool 0.146 pooled against 1.29 and 1.50
metered. The pool MPI comes from measured capacity and needs no list anchor.

## 3d. Google Gemini on OpenRouter (2026-11-13)

Live `GET /api/v1/models` and `/models/<slug>/endpoints`. Two facts matter, and
neither is visible from the model names:

- **Argon and Carbon are the same price.** Both list $2.00 in / $10.00 out /
  $0.10 cache on the Google-vertex and AI-Studio defaults, so both land at
  exactly MPI 2.00 — indistinguishable on cost. What separates them is
  capability, not price: `gemini-4-argon` ranks #4 architect (87.8) and #5 UX in
  the role indices; Carbon has no ranking row at all in this corpus.
- **Flash 3.8 pays a 0.1x cache ratio while the Gemini 4s pay 0.05x.** At this
  cache-heavy shape that doubles `M` (6.72 vs 4.30), so Flash 3.8's $0.825 list
  buys an MPI of 1.29, not 0.83. It is 45% cheaper than Hydrogen on list but only
  14% cheaper in practice.

| Model | endpoint | in $ | out $ | cache $ | M | MPI |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Gemini 4 Argon | vertex/global, AI Studio | 2.00 | 10.00 | 0.10 | 4.30 | 2.000 |
| Gemini 4 Carbon | vertex/global, AI Studio | 2.00 | 10.00 | 0.10 | 4.30 | 2.000 |
| Gemini 4 Hydrogen | vertex/global, AI Studio | 1.50 | 7.50 | 0.075 | 4.30 | 1.500 |
| Gemini 3.8 Flash | catalog default | 0.825 | 4.125 | 0.0825 | 6.72 | 1.288 |
| Gemini 3.8 Flash | vertex/global, AI Studio | 0.75 | 3.75 | 0.075 | 6.72 | 1.171 |
| Gemini 4 Argon / Carbon | `google-ai-studio/flex` | 1.00 | 5.00 | 0.05 | 4.30 | 1.000 |
| Gemini 4 Hydrogen | `google-ai-studio/flex` | 0.75 | 3.75 | 0.0375 | 4.30 | 0.750 |
| Gemini 3.8 Flash | `google-ai-studio/flex` | 0.375 | 1.875 | 0.0375 | 6.72 | 0.585 |

The subscription rows in §3c and these metered rows measure different things and
should be read together: on the $20/mo AGY subscription Argon costs MPI 0.941
against 2.00 on OpenRouter (2.1x cheaper), and the shared Flash+Hydrogen pool
costs 0.146 against 1.29 and 1.50 (about 9x cheaper). The pool figure is
capacity-measured and pooled; the metered figures are list prices.

Note also that the Gemini 4 models carry a **priority** endpoint at 1.8x list
(3.60 / 18.00 / 0.18), which is the same shape and simply scales MPI to 3.60 —
the tier this workload would pay for latency headroom.

## 4. The table (2026-11-12)

Sorted by list input price — the anchor. `M` is the input-anchored multiple; `list eff` is the cost of this shape at list; `actual eff` is what it costs (sub shadow or metered); `disc` is the sub discount.

| Model | list in $ | out/in | cache/in | M | list eff | actual eff | disc | src |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| DeepSeek Morph (current) | 0.02 | 18.18 | 0.182 | 13.02 | 0.0058 | 0.00579 | 1x | api |
| DeepSeek Particle AI | 0.03 | 8.33 | 0.100 | 7.31 | 0.0044 | 0.00443 | 1x | api |
| DeepSeek Ionstream flex | 0.08 | 3.00 | 0.030 | 2.97 | 0.0046 | 0.00465 | 1x | api |
| DeepSeek DeepInfra flex | 0.08 | 3.00 | 0.031 | 3.01 | 0.0048 | 0.00477 | 1x | api |
| Ember ≤200K | 0.10 | 5.00 | 0.040 | 3.82 | 0.0077 | 0.00086 | 9x | sub |
| Spark contributor | 0.10 | 2.00 | 0.020 | 2.32 | 0.0047 | 0.00073 | 6x | sub |
| Luna | 0.10 | 5.00 | 0.100 | 6.72 | 0.0136 | 0.00246 | 6x | sub |
| Ember ≤200K (OR) | 0.10 | 5.00 | 0.040 | 3.82 | 0.0077 | 0.00772 | 1x | api |
| Luna (OR) | 0.10 | 5.00 | 0.100 | 6.72 | 0.0136 | 0.01358 | 1x | api |
| DeepSeek StreamLake | 0.11 | 4.00 | 0.020 | 2.67 | 0.0060 | 0.00599 | 1x | api |
| DeepSeek 1p | 0.15 | 4.00 | 0.020 | 2.68 | 0.0081 | 0.00812 | 1x | api |
| Ember >200K | 0.30 | 5.00 | 0.040 | 3.82 | 0.0232 | 0.00258 | 9x | sub |
| Ember >200K (OR) | 0.30 | 5.00 | 0.040 | 3.82 | 0.0232 | 0.02317 | 1x | api |
| Terra | 1.00 | 5.00 | 0.050 | 4.30 | 0.0870 | 0.08701 | 1x | api |
| Sol 6.1 | 2.00 | 5.00 | 0.050 | 4.30 | 0.1740 | 0.01740 | 10x | sub |
| Sol 6.1 (OR) | 2.00 | 5.00 | 0.050 | 4.30 | 0.1740 | 0.17402 | 1x | api |
| Sonnet 5 (OR) | 2.00 | 5.00 | 0.100 | 6.72 | 0.2716 | 0.27164 | 1x | api |
| Wonder | 4.00 | 5.00 | 0.050 | 4.30 | 0.3480 | 0.00720 | 48x | sub |
| Opus 5.5 (OR) | 4.00 | 5.00 | 0.050 | 4.30 | 0.3480 | 0.34803 | 1x | api |
| Opus 5 (OR) | 5.00 | 5.00 | 0.100 | 6.72 | 0.6791 | 0.67909 | 1x | api |
| Wonder Full | 8.00 | 5.00 | 0.050 | 4.30 | 0.6961 | 0.01910 | 36x | sub |
| Astra | 10.00 | 5.00 | 0.100 | 6.72 | 1.3582 | 0.09800 | 14x | sub |
| Astra (OR) | 10.00 | 5.00 | 0.100 | 6.72 | 1.3582 | 1.35818 | 1x | api |

## 5. Reading it

- **`list in $` is the anchor.** Ember/Spark/Luna are the $0.10 tier; Sol/Sonnet $2; Wonder/Opus 5.5 $4; Opus 5 $5; Wonder Full $8; Astra $10.
- **`M` is what the shape does to that anchor.** At 48.3 cache reads per input token, a model with a cheap cache-read rate has a small `M` (DeepInfra 3.01, Ember 3.82) and a model with an expensive one has a large `M` (Morph 13.02). `M` is why Morph loses to Particle AI despite the cheaper input.
- **`disc` is where the subscription lives.** Metered rows are 1x; the sub is 6–48x, and it is not constant. Wonder (48x) and Wonder Full (36x) get far more than Ember/Sol (~9–10x) because the quota meter compresses price differences — Wonder's list is 40x Ember's, but it only burns 7.8x the quota.
- **Sub rows are full-utilization floors**, not marginal prices. On the sub the marginal cost is $0 until the window bites; `actual eff` is what the same tokens would cost if the fee were fully amortized.
- **The frontier ladder survives.** Luna/Ember/Spark~$0.10, Sol/Sonnet $2, Opus 5.5/Wonder $4, Opus 5 $5, Astra $10. The index only reorders *within* a tier, where cache/output ratios differ.

## 6. Re-deriving it

1. Read the live rates: `GET https://openrouter.ai/api/v1/models` (or `/models/<slug>/endpoints` for sub-endpoint spreads).
2. Recompute the shape from a recent metered window (the 7-day DeepSeek route-cache aggregate is the current proxy).
3. Apply §3. The multiple column is the only arithmetic; a new model is one row.
4. Subscription rates: `tokenbadger quota analyze --plan <plan> --json` gives burn rates; convert with `$fee / (tokens_per_1pct * 100 * 52/12)`.

## 7. Known limits

- **One shape.** This is the operator's cache-heavy coding mix; it is the wrong index for cold-cache or long-output work.
- **Sub rows are measured at a different mix** than the shape (the regression's observed mix), then normalized. The integer 1% quota steps give each measured rate roughly ±20%.
- **Ember has a 200K input cliff.** Meta bills by the request's input tokens, cached included: over 200K the *entire* request bills at 3x ($0.30/$1.50/$0.012). The measured Ember run crossed it on 7.7% of calls (51 of 660), so the Ember sub row is a blend of the two tiers; the standard-tier rate is lower than the blend and the long-context rate is 3x it. A dedicated above-200K run (20 calls, 620KB prompts, 337K input each) burned 4% of the weekly window for 9.54M tokens at 22% cache (0.419%/Mtok), confirming the 3x tier and a list value per 1% that matches the standard tier. At the operator's ~185K input shape the standard tier applies, but only by ~15K tokens.
- **Wonder Full has no OR listing**; its OR ratios are a 2x-Wonder proxy.
- **Codex fee ambiguity:** `quota analyze --plan openai-codex` still reports `subscription_base_price_usd: 50` while the documented fee is $100. The sub rows here use $100.
- **The AGY pools may overlap.** Whether Argon also draws on the shared
  Gemini pool is unverified: the Gemini window moved 3%→7% during sessions
  whose transcripts name only Argon. If it does, the two AGY rows above each
  treat the $20 fee as belonging to one pool, so both are lower bounds on
  cost and the Argon MPI is the larger error.
- **Endpoint variants matter:** `deepinfra/fp8` and `deepinfra/fp8/flex` differ by ~20%; the row uses the flex rate.
- **MPI assumes cache stability; eviction rates dominate in practice.** MPI measures rate-card efficiency assuming continuous prompt cache reuse. If an endpoint cannot hold cache, cold re-reads at full uncached input rates overwhelm the rate card. For example, **Particle AI** posts the lowest paper MPI in the table (**0.0509**), but in empirical testing (2026-11-13) suffered 72.7 resets/1k turns and a 27.8% 5-minute drop rate, burning 24% of its bill on cold reads and driving actual effective cost to $0.01719/Mtok (realized MPI 0.170, 3.1x worse than Ionstream Flex). A low paper MPI is a necessary condition for a workhorse route, not a sufficient one; route selection requires verification against `tokenbadger routes health`.
