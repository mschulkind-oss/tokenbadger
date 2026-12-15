---
title: "DeepSeek 1214 provider evidence"
date: 2026-12-15
status: in-review
tags: [deepseek, openrouter, pricing]
summary: "Personal billing shows provider reliability differences hidden by platform uptime; cache-hit rate is not a quality ranking."
---

# DeepSeek 1214 provider evidence

Snapshot through 2026-12-15 19:00 UTC. Personal account analytics, the 19-file local transport snapshot, OpenRouter endpoint snapshots/events and public endpoint metadata are kept separate. No inference calls were made; 1017 is historical comparison only.

## Personal requests and reliability

OpenRouter account analytics reports **2,180 successful 1214 generations** ($2.23308) versus **2,474 total attempts** across all providers. The 294-attempt difference is an inferred failure count because analytics does not document the metric or expose a 429 counter. Treat it as an anomaly signal, not a measured HTTP failure rate.

| Provider | Successes | Attempts | Inferred excess | Cost USD | p50 TTFT | p50 tok/s |
|---|---:|---:|---:|---:|---:|---:|
| Morph | 970 | 971 | 1 | 1.17425 | 791 ms | 139 |
| DeepInfra | 417 | 635 | 218 | 0.33850 | 2,869 ms | 44 |
| Cohere | 369 | 369 | 0 | 0.35248 | 821 ms | 192 |
| Inferact vLLM | 342 | 342 | 0 | 0.28793 | 502 ms | 227 |
| StepFun | 29 | 29 | 0 | 0.02579 | 600 ms | 174 |
| InferenceNet | 18 | 18 | 0 | 0.02362 | 338 ms | 210 |
| Tenstorrent | 10 | 67 | 57 | 0.00714 | 1,134 ms | 68 |
| Pareto | 10 | 10 | 0 | 0.00756 | 2,399 ms | 75 |
| CoreWeave | 8 | 8 | 0 | 0.01154 | 539 ms | 255 |

Small samples (Pareto, CoreWeave, StepFun, InferenceNet) cannot establish steady-state quality. At the same time the platform snapshot showed `uptime_30m=100` for DeepInfra and Tenstorrent, demonstrating why platform uptime is not personal routing success. Transport metadata confirms 42 HTTP 429 attempts in the 17:16–17:45 UTC burst, concentrated on DeepInfra/Tenstorrent sessions. Bench those routes rather than retrying unchanged.

## Pricing and availability

The fixed basket is 3,454,210 fresh input, 72,516,600 cached input and 709,578 output tokens. At 17:28 UTC it reproduced the earlier comparison: 1214 had 36 active endpoints and a median shared-endpoint quote $1.108 versus 1017's $1.328; cheapest 1214 quote was $0.581, while 1017's cheapest was $0.468 (FP4 ModelRun, outside current scope).

- **Peak schedule:** DeepSeek direct and Pareto 1017 matched 59 and 54 observed schedule boundaries with roughly 15-minute median detection lag consistent with polling. Pareto 1214 moved from $0.15 to $0.075 fresh input at 10:16 UTC, a scheduled off-peak drop; 1214 Pareto is $0.581 off-peak and about $1.161 at peak.
- **Independent repricing:** Inferact 1214 changed six times from 09:44 to 16:56 UTC; its fixed-basket cost rose from $0.422 to $1.062, including five changes after peak ended. StepFun stayed at $0.581 throughout observed 1214 peak/off-peak boundaries and has no recorded change in this slice. Other changes are endpoint-specific; do not assume one provider's schedule.
- **Tiers:** all 2,180 1214 successes were billed `default`. The raw 19:06 roster had zero 1214 Flex endpoints; priority/ultrafast quotes were $2.90–$3.01 on this basket. 1017 Flex evidence (DeepInfra 0.8×, sparse Fireworks) is historical only. Stored snapshots omit tier and quantization; public raw metadata or provenance is required before labeling a route FP8.

## Cache quality

Aggregate cache-hit share (95.5% account-wide) is driven by task shape and **must not rank providers**. Unexpected cold starts require proof that a prior request warmed an unchanged prefix on the same route/cache namespace within retention. Retained metadata lacks content-free prefix fingerprints, cache namespace/TTL and per-request provider before joining, so exact cold-cache rates are unavailable.

On 151 joined transport successes, only 140 had a preceding success within 600 seconds and a prompt of at least 1,024 tokens. Two had zero reported cache reads, both Morph and followed closely by a larger prompt; they are **candidates**, not confirmed misses, because prefix changes cannot be ruled out. The five recap auxiliary calls look spuriously cold and are excluded. Do not count unknown eligibility as zero.

## Recommendation

For known-FP8 1214 routes, test **StepFun** and **Pareto** against **Morph** on matched productive work. StepFun has stable $0.581 pricing and higher platform throughput; Pareto is cheapest off-peak but slower on the platform and doubles at peak. Morph has the strongest personal history (970 successes, one inferred excess attempt) and $0.847 fixed-basket cost. DeepInfra and Tenstorrent require a success-rate gate before reconsideration. Inferact remains a speed observation, not a durable FP8 price favorite until quantization and price stability are verified.

See [the floor comparison process](./effective-route-cost.md#repeatable-floor-comparison).
