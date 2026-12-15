---
title: "DeepSeek 1214 provider evidence"
date: 2026-12-15
status: in-review
tags: [deepseek, openrouter, pricing]
summary: "Personal billing shows provider reliability differences hidden by platform uptime; cache-hit rate is not a quality ranking. Four dated snapshots: 19:00 UTC, 20:04:28 UTC, 20:38:59 UTC, and 21:02:43 UTC."
---

# DeepSeek 1214 provider evidence

Four dated snapshots, never pooled: the original **2026-12-15 19:00 UTC** snapshot in the sections below, a **Round 2** snapshot through **2026-12-15 20:04:28 UTC** (personal analytics frozen 20:04:28Z; platform snapshot 20:05:18Z; public cards 20:05:53Z), a **Round 3** snapshot through **2026-12-15 20:38:59 UTC** (personal analytics frozen 20:38:59Z; platform snapshot 20:28:28Z; public cards 20:39:02Z), and a **Round 4** snapshot through **2026-12-15 21:02:43 UTC** (personal analytics frozen 21:02:43Z; platform snapshot 21:00:33Z; public cards 21:02:43Z). Personal account analytics, local transport/session metadata, OpenRouter endpoint snapshots/events and public endpoint metadata are kept separate. No inference calls were made; 1017 is historical comparison only.

**Route staging scope:** all 11 named FP8 DeepSeek 1214 routes, including Makora, are already committed in Dotfiles at HEAD `36876f6afa` (commit `7b54181faf`); Pi also exposes two Floor twins inheriting StepFun FP8 (`:floor`, `:floor@300k`), for 13 Pi model IDs. No active 1017, FP4, MXFP4 or Batch routes are staged. This is stored config only, not a deployment, routing-default, or live-probe claim.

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

## Round 2 — snapshot through 2026-12-15 20:04:28 UTC

This snapshot extends the 19:00 UTC sections above without replacing them. Personal account analytics are frozen at `2026-12-15T00:00:00Z–20:04:28Z`; platform health is the 20:05:18Z cross-account snapshot; four-worker batch rows are the parent workflow launched 19:49:48Z and completed 19:50:51–20:02:23Z. No inference calls were made for this update; the four workers were the normal productive workload.

### Account totals and provider table

**2,948 successes / 3,247 attempts => 299 inferred failures (9.2%)**, $3.347452, 339.57M prompt (327.48M cached, 11.90M fresh), 2.419M output. Inferred failures remain `max(0, attempts − successes)` from the undocumented `total_request_count` metric: they are an anomaly signal, not proof of provider error and not a 429 counter (account analytics exposes `provider_5xx`/`gateway_5xx` but no 429 metric). Only one `provider_5xx` (DeepInfra) and zero `gateway_5xx` account-wide. Platform `uptime_30m` was `100` for all 38 active 1214 endpoints, including DeepInfra and Tenstorrent, so platform uptime again hides this account's inferred-failure concentration.

| Provider | Success | Attempts | Inferred fail | Cost USD | Prompt (cached) | Output | p50 TTFT | p90 TTFT | p50 tok/s |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Morph | 1,158 | 1,159 | 1 (0.1%) | 1.411635 | 175.15M (169.40M) | 819,989 | 816 ms | 1,954 ms | 136.3 |
| Cohere | 474 | 474 | 0 | 0.483523 | 39.53M (38.04M) | 479,110 | 909 ms | 1,536 ms | 195.1 |
| DeepInfra | 428 | 646 | **218 (33.7%)** | 0.356608 | 37.44M (35.74M) | 289,721 | 2,847 ms | 4,375 ms | 44.1 |
| Inferact vLLM | 342 | 342 | 0 | 0.287934 | 22.19M (20.92M) | 232,349 | 502 ms | 730 ms | 226.9 |
| InferenceNet | 180 | 180 | 0 | 0.403661 | 34.02M (33.53M) | 190,173 | 443 ms | 809 ms | 183.0 |
| Pareto Inference | 105 | 105 | 0 | 0.082726 | 11.15M (10.77M) | 127,937 | 2,059 ms | 3,849 ms | 81.5 |
| CoreWeave | 86 | 86 | 0 | 0.133836 | 8.57M (8.28M) | 108,696 | 732 ms | 1,315 ms | 244.8 |
| StepFun | 84 | 84 | 0 | 0.069826 | 7.60M (7.28M) | 117,644 | 612 ms | 846 ms | 210.8 |
| Parasail | 40 | 45 | 5 (11.1%) | 0.044843 | 1.65M (1.45M) | 19,329 | 609 ms | 889 ms | 159.8 |
| Crusoe | 34 | 34 | 0 | 0.061451 | 2.03M (1.92M) | 30,736 | 698 ms | 1,660 ms | 166.7 |
| Tenstorrent | 10 | 67 | **57 (85.1%)** | 0.007138 | 0.16M (0.10M) | 3,150 | 1,134 ms | 1,567 ms | 68.0 |
| Relace | 4 | 4 | 0 | 0.001686 | 37,293 (17,664) | 98 | 793 ms | 973 ms | 27.2 |
| PrimaLabs | 3 | 3 | 0 | 0.002586 | 28,143 (9,472) | 73 | 528 ms | 660 ms | 40.7 |
| *(unattributed)* | 0 | 18 | 18 (100%) | 0 | — | — | — | — | — |

Personal-table highlights: Morph dominates volume (1,158 successes) but almost all of it is non-worker traffic and only 29 turns came from our workers; Cohere, Inferact and the four-worker providers are clean; **DeepInfra (33.7% inferred fail) and Tenstorrent (85.1%) are reliability flags today**, with Tenstorrent's earlier 57/67 pattern unchanged; **Parasail shows bursty failures** (5 inferred failures day-wide, 4 of them in the 20:00–20:04:28 tail, where local transport metadata records 3 explicit HTTP 429s all followed by successful retry). The 19:00–19:59Z hour was clean (652/652, 0 explicit 429s); the combined 19:00–20:04:28Z window was 769/773 with 4 inferred failures, all Parasail. Featherless was absent because a pinned worker failed at 18:57:05Z with HTTP 404 route-unavailable.

### Four-worker batch and worker evidence

The four-worker productive batch (one worker each pinned to CoreWeave, Pareto, StepFun and InferenceNet) produced **194 assistant turns, 194/194 successes, 0 errors, 0 explicit 429s, 100% responseId join to account generations, $0.307994**, 31.49M prompt (30.86M cached, 98.0%), 164,474 output. Local client-observed latency was TTFT p50 720ms / p90 2888ms, total p50 3422ms, streaming output p50 227.9 tok/s; account generation rows for the same turns show p50 TTFT 583ms, p50 tok/s 168.8. Cost reconciled per turn to $0.000000 (both sides use provider-reported cost).

| Provider (four-worker batch) | Turns / tools | Cost USD | Prompt (cached) / output | Local TTFT p50 / p90 | Local tok/s p50 | Account TTFT / tok/s p50 |
| :--- | ---: | ---: | :--- | ---: | ---: | ---: |
| CoreWeave | 20 / 35 | 0.020849 | 0.94M (0.87M) / 13,128 | 633 / 1,326 ms | 342.2 | 548 ms / 231.5 |
| InferenceNet | 105 / 176 | 0.239730 | 26.03M (25.70M) / 72,927 | 692 / 1,109 ms | 218.7 | 534 ms / 166.1 |
| Pareto Inference | 33 / 42 | 0.018342 | 2.00M (1.90M) / 28,448 | 2,994 / 5,902 ms | 127.4 | 2,779 ms / 62.1 |
| StepFun | 36 / 51 | 0.029073 | 2.52M (2.38M) / 49,971 | 694 / 1,474 ms | 250.0 | 577 ms / 223.0 |
| **Total** | **194 / 304** | **0.307994** | **31.49M (30.86M) / 164,474** | **720 / 2,888 ms** | **227.9** | **583 ms / 168.8** |

Across all 13 completed single-worker runs in 18:55–20:04Z: 623 successes / 2 errors (both Parasail 429s), $0.918819, 81.41M prompt (97.3% cached), 758,527 output, 100% responseId match. Every Dec-15 1214 success for InferenceNet (180/180), CoreWeave (86/86), StepFun (84/84) and Pareto (105/105, including 10 still-running turns) is explained by our worker runs; each is clean on worker and account data. Morph worker evidence is marginal (29 of 1,158 turns, 2.5%); Cohere (127 turns) and Crusoe (34 turns) add clean non-batch evidence; Parasail's workers show the bursty 429s rather than a clean sample. Our workers sent zero requests to DeepInfra, Tenstorrent and Inferact, so their rows are unchanged and add no new worker evidence.

**Task-confounding caveat:** workers were provider-pinned by model suffix and each provider received a different real task, prompt size and turn count (20 vs 105 turns; 0.94M vs 26.0M prompt tokens). Per-turn cost and mean latency are task-confounded; do not treat this as a randomized benchmark or rank cache quality. Latency/throughput direction is useful only because it repeats across two independent worker batches (18:57 and 19:49) and agrees with platform ordering.

### Platform comparison (20:05:18Z, not pooled)

Public cards at Tuesday 20:05 UTC are off-peak; the round-1 peak-schedule caveat still applies. All listed endpoints report `uptime_30m=100`.

| Provider / tag | Card prompt / cache / completion $/M | Platform p50 latency | Platform p50 tok/s | Personal day TTFT p50 | Personal day tok/s p50 |
| :--- | :--- | ---: | ---: | ---: | ---: |
| StepFun `stepfun/fp8` | 0.075 / 0.0015 / 0.30 | 419 ms | 199 | 612 ms | 210.8 |
| Pareto `pareto-inference/fp8` | 0.075 / 0.0015 / 0.30 | 1,329 ms | 67.5 | 2,059 ms | 81.5 |
| InferenceNet `inference-net/fp8[/us]` | 0.070 / 0.0070 / 0.50 | 471 (us) / 614 ms | 144 (us) / 157 | 443 ms | 183.0 |
| CoreWeave `coreweave/fp8` | 0.150 / 0.0030 / 0.60 | 622 ms | 224 | 732 ms | 244.8 |
| Morph `morph/fp8` | 0.100 / 0.0030 / 0.40 | 593 ms | 176 | 816 ms | 136.3 |
| Cohere `cohere/fp8` | 0.100 / 0.0025 / 0.50 | 1,223 ms | 183 | 909 ms | 195.1 |
| Parasail `parasail/fp8` | 0.150 / 0.0030 / 0.60 | 645 ms | 153 | 609 ms | 159.8 |
| Crusoe `crusoe/fp8` | 0.2117 / 0.00511 / 0.876 | 596 ms | 151 | 698 ms | 166.7 |
| DeepInfra `deepinfra/fp8` | 0.098 / 0.00294 / 0.294 | 977 ms | 60 | 2,847 ms | 44.1 |
| Tenstorrent `tenstorrent/fp8` | 0.150 / 0.0025 / 0.50 | 380 ms | 73 | 1,134 ms | 68.0 |
| Inferact `inferact-vllm` | 0.049 / 0.0080 / 0.44 | 549 ms | 219 | 502 ms | 226.9 |

Platform latency is lower than personal TTFT across the board (different boundary and population), but ordering agrees: StepFun is fastest of the cheap pair, Pareto is consistently slowest, CoreWeave and InferenceNet are fast, and DeepInfra/Tenstorrent look healthy on platform latency while carrying poor account inferred-failure rates. For this cached-heavy workload (97.3% cached prompt across completed workers), the cache-read price is decisive: StepFun = Pareto $0.0015 < Cohere $0.0025 < CoreWeave = Morph $0.0030 < InferenceNet $0.0070; completion is StepFun = Pareto $0.30 < Morph $0.40 < Cohere = InferenceNet $0.50 < CoreWeave $0.60; fresh prompt is InferenceNet $0.07 < StepFun = Pareto $0.075 < Cohere = Morph $0.10 < CoreWeave $0.15. No aggregate cache-hit-rate ranking is made: the 95.5–98% cached share is workload shape, not provider quality, and the same cold-start proof requirements from the cache section above still apply.

### Round 2 recommendation

- **StepFun is the best balanced candidate:** clean reliability (84/84 successes, 0 inferred failures, 0 explicit 429s), fastest on platform (419ms p50), ~0.6s personal TTFT, ~211–223 tok/s account throughput, and cheapest cache-read ($0.0015) and completion ($0.30) pricing. It remains a challenger to Morph pending matched productive work.
- **Pareto is cheap but slow:** shares StepFun's cheap card and is clean, but consistently slowest (personal TTFT ~2.1–2.8s p50, ~62–82 tok/s). Best for price-sensitive, latency-tolerant work; off-peak pricing only.
- **InferenceNet is fast but cache-price expensive:** clean and among the fastest (443–534ms TTFT), cheap fresh prompt ($0.07), but its $0.007/M cache-read price made it the most expensive of the four on our cached-heavy 105-turn worker (78% of batch-B cost).
- **CoreWeave is fast but expensive:** clean, highest throughput (~232–245 tok/s account), but 2× cache-read ($0.0030) and prompt ($0.15) cost relative to StepFun/Pareto, and completion $0.60.
- **Morph:** clean with the largest sample (1,158 successes, 1 inferred failure) but mostly non-worker traffic, so it stays the incumbent baseline rather than a worker-validated ranking.
- **Reliability flags:** DeepInfra (33.7% inferred fail) and Tenstorrent (85.1%) are not clean floors today; Parasail showed bursty explicit 429s at 20:01–20:03Z; Featherless returned HTTP 404 route-unavailable.
- **Cohere/Inferact/Crusoe:** Cohere clean but mid-speed/mid-priced; Inferact clean and fast but quantization/price-stability still unverified; Crusoe clean but expensive ($0.2117 prompt).

## Round 3 — snapshot through 2026-12-15 20:38:59 UTC

This snapshot extends the 19:00 and 20:04:28 UTC sections above without replacing them. Personal account analytics are frozen at `2026-12-15T00:00:00Z–20:38:59Z`; platform health is the 20:28:28Z cross-account snapshot (public cards at 20:39 omit platform latency/throughput); local evidence is the Round-3 single-worker runs started after 20:04:28Z plus the post-20:04 tail of the earlier 19:59–20:11Z batch-C runs. No inference calls were made for this update; 1017 is unchanged and remains historical only.

### Account totals and provider table

**3,963 successes / 4,265 attempts => 302 inferred failures (7.1%)**, $4.644776, 491.70M prompt (475.04M cached, 96.6%), 3.175M output. Day inferred-failure totals drift across refreshes by composition (Parasail 5→3, Morph 1→2, Crusoe 0→4, InferenceNet 2→0), so window counts are noisy and non-additive; the metric is still an anomaly signal, not a proven error rate or 429 counter.

| Provider | Success | Attempts | Inferred fail | Cost USD | p50 TTFT | p50 tok/s | p50 gen ms |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Morph | 1,487 | 1,489 | 2 (0.1%) | 1.914696 | 793 ms | 132.3 | 2,581 |
| DeepInfra | 539 | 757 | **218 (28.8%)** | 0.519761 | 2,456 ms | 46.1 | 7,331 |
| Cohere | 501 | 501 | 0 | 0.500530 | 879 ms | 196.5 | 2,333 |
| Inferact vLLM | 342 | 342 | 0 | 0.287934 | 502 ms | 226.9 | 1,280 |
| StepFun | 230 | 230 | 0 (see note) | 0.173815 | 641 ms | 195.2 | 2,692 |
| InferenceNet | 217 | 217 | 0 | 0.428296 | 422 ms | 185.0 | 2,767 |
| CoreWeave | 177 | 177 | 0 | 0.226595 | 634 ms | 244.1 | 2,248 |
| Pareto Inference | 142 | 142 | 0 | 0.108178 | 1,526.5 ms | 87.7 | 8,307 |
| Crusoe | 138 | 142 | **4 (2.8%)** | 0.248316 | 496.5 ms | 162.4 | 2,985.5 |
| Parasail | 104 | 107 | 3 (2.8%) | 0.142111 | 625.5 ms | 160.6 | 2,606 |
| Makora | 69 | 69 | 0 | 0.083134 | 389 ms | 401.5 | 1,092 |
| Tenstorrent | 10 | 67 | **57 (85.1%)** | 0.007138 | 1,134 ms | 68.0 | 3,104 |
| Relace | 4 | 4 | 0 | 0.001686 | 792.5 ms | 27.2 | 809 |
| PrimaLabs | 3 | 3 | 0 | 0.002586 | 528 ms | 40.7 | 565 |
| *(unattributed)* | 0 | 18 | 18 (100%) | 0 | — | — | — |

StepFun day rollup shows 230/230 while the post-20:04 window shows 146/147: that single inferred failure is an observed attempt/success metric-lag inconsistency with no matching local error and is not from our worker runs. Keep it as a watch flag, not a disqualifier. In the post-20:04 window (20:04:28–20:38:59Z) all 7 inferred failures concentrate in Crusoe 4, Morph 1, StepFun 1, Parasail 1; DeepInfra was 110/110 clean there despite its 28.8% day flag.

### Local worker traffic after 20:04Z

After 20:04:28Z our single-worker traffic was **547 turns** (541 joined successes + 2 still-running + 4 errors), $0.599053, 30.13M prompt (28.16M cached), 444,529 output — 541/1,012 (53.5%) of post-window account successes. The new Round-3 wave was 27 runs: 481 successful turns + 4 explicit 429s (Crusoe), 2 running turns not yet in the account join.

| Provider (post-20:04 local turns) | Turns | Errors / 429 | Cost USD | Prompt (cached) / output | Local TTFT p50 / p90 | Local tok/s p50 | Account TTFT / tok/s p50 |
| :--- | ---: | ---: | ---: | :--- | ---: | ---: | ---: |
| StepFun | 48 | 0 / 0 | 0.031822 | 1.88M (1.67M) / 46,414 | 714 / 1,115 ms | 310.5 | 549 ms / 200.2 |
| Makora | 68 | 0 / 0 | 0.071004 | 3.62M (3.32M) / 50,769 | 509 / 884 ms | 605.2 | 386 ms / 392.6 |
| CoreWeave | 91 | 0 / 0 | 0.092760 | 5.93M (5.66M) / 59,617 | 668 / 1,126 ms | 367.0 | 542 ms / 238.9 |
| InferenceNet | 37 | 0 / 0 | 0.024634 | 1.01M (0.91M) / 22,297 | 477 / 806 ms | 251.4 | 326 ms / 195.0 |
| Morph | 68 | 0 / 0 | 0.055630 | 3.16M (2.90M) / 54,288 | 531 / 1,516 ms | 169.4 | 413 ms / 144.1 |
| Cohere | 27 | 0 / 0 | 0.017007 | 0.80M (0.73M) / 16,973 | 795 / 1,173 ms | 361.0 | 637 ms / 224.5 |
| Pareto Inference | 37 | 0 / 0 | 0.025451 | 2.04M (1.92M) / 46,515 | 1,177 / 1,623 ms | 126.6 | 1,112 ms / 105.6 |
| Parasail | 61 | 0 / 0 | 0.093878 | 5.01M (4.67M) / 46,791 | 715 / 1,425 ms | 247.0 | 634 ms / 165.5 |
| Crusoe | 104 (+4 errors) | **4 / 4** | 0.186866 | 6.69M (6.38M) / 100,865 | 608 / 914 ms | 210.1 | 449 ms / 161.4 |

Local transport confirms **no 429 after 20:04:28Z except Crusoe's four** (20:37:06–20:37:21Z, message `temporarily rate-limited upstream`, worker paused at 20:37:22Z), one transport abort at 20:20:12Z (an abort category, not a provider error), and **no local StepFun 429/error at any point**. The 2 running turns are excluded from the joined counts; several other workers were still running at the cutoff.

### Fixed-basket quotes and platform comparison (20:28:28Z, not pooled)

Fixed basket unchanged: **3,454,210 fresh input, 72,516,600 cached input, 709,578 output tokens**. The only 1214 price change since Round 2 is Tenstorrent at 20:21:08Z reverting `$0.15/$0.0025/$0.50` to `$0.10/$0.002/$0.39` (basket $1.054 → $0.767). All other active 1214 quotes matched between 20:28:28Z and 20:39:02Z. Tuesday 20:28–20:39 UTC is **off-peak** (peak is Mon–Fri 01:00–04:00 and 06:00–10:00 UTC, 2×); no peak boundary occurred in this refresh, so StepFun's observed Round-1 schedule immunity is not re-confirmed here and should be repriced live at the next boundary. Fireworks `fireworks/spot` also quotes $0.581 but has unknown quantization and no local worker evidence.

| Provider / tag | Basket USD | Prompt / cache / completion $/M | Quant | Platform lat p50 | Platform tok/s p50 | Post-20:04 local turns / errors |
| :--- | ---: | :--- | :--- | ---: | ---: | :--- |
| StepFun `stepfun/fp8` | **0.581** | 0.075 / 0.0015 / 0.30 | fp8 | **397 ms** | 202 | 48 / 0 |
| Pareto `pareto-inference/fp8` | **0.581** | 0.075 / 0.0015 / 0.30 | fp8 | 1,064 ms | 86 | 37 / 0 |
| DeepInfra `deepinfra/fp8` | 0.760 | 0.098 / 0.00294 / 0.294 | fp8 | 669.5 ms | 80 | 0 (110 non-worker clean) |
| Tenstorrent `tenstorrent/fp8` | 0.767 | 0.10 / 0.002 / 0.39 | fp8 | 206 ms | 110 | 0 |
| Morph `morph/fp8` | 0.847 | 0.10 / 0.003 / 0.40 | fp8 | 616 ms | 155 | 68 / 0 |
| Cohere `cohere/fp8` | 0.881 | 0.10 / 0.0025 / 0.50 | fp8 | 1,364 ms | 179 | 27 / 0 |
| Makora `makora/fp8` | 0.989 | 0.10 / 0.003 / 0.60 | fp8 | 750 ms | 153 | 68 / 0 |
| Inferact `inferact-vllm` | 1.062 | 0.049 / 0.008 / 0.44 | unknown | 539 ms | 218 | 0 |
| InferenceNet `inference-net/fp8[/us]` | 1.104 | 0.07 / 0.007 / 0.50 | fp8 | 321 (us) / 534 ms | 165 | 37 / 0 |
| CoreWeave `coreweave/fp8` | 1.161 | 0.15 / 0.003 / 0.60 | fp8 | 685 ms | 223 | 91 / 0 |
| Parasail `parasail/fp8` | 1.161 | 0.15 / 0.003 / 0.60 | fp8 | 678 ms | 145 | 61 / 0 (3 earlier 429s) |
| Crusoe `crusoe/fp8` | 1.723 | 0.2117 / 0.00511 / 0.876 | fp8 | 465 ms | 154 | 104 / **4** |

All 12 listed platform-table endpoints reported `uptime_30m=100` (37 of 38 active endpoints overall; `chutes/fp8` reported no 30-minute uptime), again hiding account inferred failures. No cache-hit-rate ranking is made: cached share is cost shape only, and the cold-start proof requirements above are unchanged.

### Round 3 recommendation

**StepFun remains the provisional new floor**, chosen while gathering more data: tied cheapest known-FP8 basket ($0.581 with Pareto), fastest platform latency among the two cheapest FP8 routes (~397 ms p50 vs ~1,064 ms for Pareto; Tenstorrent's 206 ms is benched and InferenceNet US 321 ms costs $1.104), clean 48/48 worker turns after 20:04Z with 0 local 429s, and ~200 tok/s account throughput. The single post-20:04 inferred failure (147 attempts / 146 successes, not from our worker runs) is a watch flag to recheck, not a disqualifier.

- **Makora is the throughput leader** (~392–402 tok/s account, ~605 tok/s local; InferenceNet's 326 ms account TTFT is lower) and clean on 68/68 turns, but $0.989 on the fixed basket (~70% more than StepFun); use as a speed alternate, not the floor. Makora was already staged as one of the 11-route Dotfiles set; Round 3 adds evidence about it, not a new route to stage.
- **Pareto** shares the cheapest basket ($0.581) but is consistently slow (personal TTFT ~1.1–1.5s p50; platform 1,064 ms) and doubles at peak if it follows the schedule; keep only as an off-peak price twin.
- **CoreWeave** remains the high-throughput alternate (~239–367 tok/s) but costs $1.161; **InferenceNet** is fast and clean but cache-expensive ($1.104); **Morph** remains the incumbent baseline with mostly non-worker volume and $0.847.
- **Crusoe is now flagged:** 4 explicit 429s at 20:37:06–20:37:21Z paused its worker and match 4 inferred account failures; do not promote. **Parasail** remains bursty (3 explicit 429s at 20:01–20:03Z). **DeepInfra (28.8%)** and **Tenstorrent (85.1%)** stay excluded despite clean post-20:04 non-worker DeepInfra traffic and Tenstorrent's price revert; both need a success-rate gate and explicit 429 telemetry.
- **Caveats unchanged:** task-mixed, small-sample worker runs (19–155 turns per provider), local > account timing boundaries, no 429 account metric, and no cache-hit-rate ranking. Treat all ordering as directional until matched-work comparisons land.

## Round 4 — snapshot through 2026-12-15 21:02:43 UTC

This snapshot extends the earlier sections without replacing them. Personal account analytics are frozen at `2026-12-15T00:00:00Z–21:02:43Z`; platform health is the 21:00:33Z cross-account snapshot (public cards at 21:02:43Z omit platform latency/throughput); local evidence is the Round-4 single-worker runs started after 20:38:59Z plus the post-20:38:59 tail of earlier runs. No inference calls were made for this update; 1017 is historical only.

**Recommendation unchanged — StepFun still leads.** Since 20:38:59Z StepFun added **230/230 clean account successes** (day **480/480**, zero inferred failures) and **42/42 clean worker turns across 5 runs** (0 errors/429s), clearing the Round 3 single inferred-failure watch item: post-20:04 StepFun is now 377/377 with zero inferred failures. Fixed-basket quote remains tied-lowest at **$0.581** (with Pareto); platform snapshot shows **423 ms p50 latency / 198 tok/s p50**; local TTFT p50 622 ms, account TTFT p50 485 ms, account throughput 199.9 tok/s. No new explicit 429 or provider error appeared in local or account traffic during the window.

| Provider (post-R3 window) | Success | Attempts | Inferred fail | Cost USD | Prompt (cached) / output | p50 TTFT | p50 tok/s |
| :--- | ---: | ---: | ---: | ---: | :--- | ---: | ---: |
| StepFun | 230 | 230 | 0 | 0.127971 | 26.67M (25.99M) / 126,004 | 620 ms | 183.2 |
| Morph | 126 | 126 | 0 | 0.120850 | 9.02M (8.26M) / 51,574 | 644.5 ms | 131.3 |
| InferenceNet | 100 | 100 | 0 | 0.084691 | 4.25M (4.05M) / 84,048 | 342.5 ms | 188.3 |
| Parasail | 76 | 76 | 0 | 0.090301 | 4.45M (4.24M) / 78,651 | 589 ms | 226.4 |
| Makora | 53 | 53 | 0 | 0.053760 | 2.34M (2.10M) / 38,205 | 362 ms | 260.3 |
| CoreWeave | 27 | 27 | 0 | 0.023042 | 0.78M (0.71M) / 17,202 | 449 ms | 281.7 |
| Pareto Inference | 25 | 25 | 0 | 0.015143 | 0.73M (0.62M) / 19,309 | 1,161 ms | 88.3 |
| DeepInfra | 16 | 16 | 0 | 0.009499 | 0.17M (0.08M) / 1,657 | 414.5 ms | 69.9 |
| Cohere | 12 | 12 | 0 | 0.005819 | 0.42M (0.41M) / 6,713 | 705 ms | 212.6 |

New-window query: **665/665 successes, 0 inferred failures**, $0.531076, 95.1% cached. Day rollup: **4,689/4,990 => 301 inferred failures (6.0%)**, $5.216047; day-minus-window arithmetic is noisy and non-additive (about +61 successes / +$0.0402 revised into earlier buckets by metric lag). Post-20:04 window: 1,679/1,684 => 5 inferred failures (Crusoe 4, Morph 1); StepFun, Parasail, DeepInfra and CoreWeave were clean there. Crusoe stayed 429-paused with zero post-R3 account rows; Parasail's only R4 non-success was one controller abort, not a provider error or 429.

Local Round-4 wave: 37 runs started after 20:38:59Z, **443 turns, 441 matched successes + 1 unmatched in-flight success, 1 aborted, 0 explicit 429s**. All single-worker turns after 20:38:59Z: 481 turns, 479 matched successes, 1 aborted, 0 explicit 429s, $0.388122 account cost. Retained transport metadata is partial (7 files, 20:22:53–21:02:41Z; 171/171 post-R3 attempts HTTP 200, 0 429s).

**Quotes and platform:** no 1214 price or status changes since Round 3; all 38 active endpoints, tags, quantization and basket quotes are identical (zero diffs). Tuesday 21:02 UTC is off-peak; no peak boundary occurred (next 2026-12-16T01:00Z), and StepFun's Round-1 peak immunity is not re-confirmed. Basket unchanged: **$0.581** StepFun/Pareto; Fireworks spot also $0.581 with unknown quantization and no local evidence; DeepInfra $0.760, Tenstorrent $0.767, Morph $0.847, Cohere $0.881, Makora $0.989, Inferact $1.062, InferenceNet $1.104, CoreWeave/Parasail $1.161, Crusoe $1.723. Platform latency/throughput moved with the rolling 30-minute window (e.g. Makora 737 ms / 133 tok/s here), so short-run ordering is less stable; StepFun remains fastest of the cheap tied pair (423 ms / 198 tok/s).

**Bounded recommendation (unchanged):** keep StepFun as the default cheap-FP8 floor candidate; Makora remains the speed alternate and CoreWeave the high-throughput alternate (70%–100% costlier); Pareto remains the off-peak price twin with latency and possible peak-doubling caveats. Do not promote Crusoe (429-paused, most expensive), Parasail (bursty 429 history, 2 day inferred fails), DeepInfra (28.2% day inferred fail) or Tenstorrent (85.1%) without a success-rate gate and explicit 429 telemetry; Fireworks spot lacks local evidence. Caveats unchanged: small 23.7-minute refresh, provider samples from 6 to 111 turns, task-confounded workload differences, no cache-hit-rate ranking (cached share is cost shape only), no FP4/MXFP4 or Batch/priority endpoints, and 1017 historical only.
