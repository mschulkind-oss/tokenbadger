---
title: "Provider Routing and Configuration Eras"
author: "tokenbadger workflow"
date: 2026-11-03
status: accepted
tags: [reference, routing, openrouter, deepseek, eras, caching, quotas]
summary: "Defines and marks chronological eras for OpenRouter provider routing, caching performance, pricing comparisons, and quota tracking. Era 3 (2026-10-29) is Morph-first floor / StreamLake-first nitro, replacing the StreamLake-only Era 2 and the DeepInfra-led interval. Establishes strict data boundaries so historical churn is never used to characterize the current route."
vantage:
  status-chip: true
---

# Provider Routing and Configuration Eras

**Status:** CURRENT — rewritten 2026-11-03. Era 2 is bounded at 2026-10-17; Era 2.5 and Era 3 are new.

This document establishes the historical eras and configuration milestones for LLM routing, prompt caching, effective rates, and quota tracking in this environment.

> [!IMPORTANT]
> **Data Boundary Rule for Agents and Tooling:**
> Never mix data across these eras. Do not cite Era 1 churn (e.g., September "26 of 70 sessions had provider switching") or Era 2's StreamLake-only numbers to characterize current OpenRouter behavior. Analysis of current routing, cache efficiency, and pricing **must** use **Era 3 (since 2026-10-29T00:00:00Z)**. Era 2 samples are `2026-10-07T18:12:00Z` through `2026-10-17T23:59:59Z`; the DeepInfra-led interval in between is Era 2.5 and is also historical.
>
> **`:floor` is not a provider.** It is the route alias. The serving provider is the OpenRouter route cache's `provider` field or the generation metadata. Attribute requests by joining that, not by reading the model suffix.

---

## 1. Timeline of Eras

| Era | Time Window | Primary Configuration | Provider Routing Behavior | Cache Hit Rate |
| :--- | :--- | :--- | :--- | :--- |
| **Era 1: Unpinned Churn** | Before 2026-10-07 18:12 UTC | `deepseek/deepseek-v4.1-flash` (unpinned) | Dynamic inverse-square load balancing across ~20 endpoints; frequent multi-provider sessions (Together, Fireworks, DeepInfra) | Erratic; frequent cache misses due to cross-provider hopping |
| **Era 2: StreamLake-Pinned Floor** | 2026-10-07 18:12 UTC to 2026-10-17 | `deepseek/deepseek-v4.1-flash:floor` + StreamLake-first priority | **100.0% pinned to StreamLake** (121 / 121 requests); **0 provider switches** | **97.7% – 98.2%** steady-state prompt reuse |
| **Era 2.5: DeepInfra-Led Floor** | 2026-10-18 to 2026-10-27 | `:floor` + `order = [deepinfra, gmicloud, together]`, `allow_fallbacks: false` | DeepInfra-led with Cloudflare/GMICloud strays; no StreamLake | DeepInfra ~96% observed |
| **Era 3: Morph-First Floor / Nitro** | 2026-10-29 onward | `:floor` order `[morph, streamlake, cloudflare]`; `:nitro` order `[streamlake, morph, cloudflare]`; `allow_fallbacks: false` | **Morph serves ~99.5% of `:floor` requests**; named-endpoint failover only | Morph **97.7%**, DeepInfra 98.0%, StreamLake **22.1%** on failover |
| **Quota Tracker: Era A** | 2026-10-01 to 2026-10-08 | Fallback to host `codex app-server --stdio` | Daemon stalled on un-timeouted stdin/pipe reads; missed quota transitions | N/A |
| **Quota Tracker: Era B** | 2026-10-08 to present | Direct probe with `select()` timeouts & backoff | Fully non-blocking daemon; clean ground-truth transitions logged in `.yolo/durable/quota_edges.jsonl` | N/A |

---

## 2. OpenRouter Routing Eras

### Era 1: Unpinned Multi-Provider Churn (Pre-2026-10-07T18:12:00Z)

- **Configuration:** Pi and harness used the unadorned model slug `deepseek/deepseek-v4.1-flash` without provider ordering or `:floor` qualifier.
- **Routing Mechanism:** OpenRouter routed requests among candidate endpoints using its default inverse-square price weighting algorithm.
- **Observed Behavior:**
  - In a historical September audit, **26 out of 70 sessions** switched providers mid-session.
  - Calls routed across disparate third-party backends including Together, DeepInfra, Fireworks, and others.
  - On October 6 immediately prior to the fix, traffic routed to Together (25 calls recorded in route cache).
- **Prompt Cache Impact:** OpenRouter prompt caches are isolated per provider endpoint and do not share prefix cache state. Consequently, switching providers mid-session or between closely spaced turns caused complete cache misses and high latency cold starts.
- **Rate Cards:** Rate cards varied by endpoint: StreamLake's older card was quoted at ~$0.21969 / $0.004394 / $0.87876 before dropping; mid-tier endpoints quoted $0.300 / $0.006 / $1.200.

### Era 2: Prioritized Floor and StreamLake Pinning (2026-10-07T18:12:00Z – 2026-10-17)

> [!NOTE]
> **This era ended on 2026-10-18.** The configuration moved to a DeepInfra-led order (Era 2.5) and then to the Morph-first floor (Era 3). The StreamLake numbers below are a historical baseline, not a description of current routing.

- **Configuration:** The user updated the model slug to `deepseek/deepseek-v4.1-flash:floor` (aliased as `deepseek-floor`) and dropped in a prioritized list of providers ordering StreamLake first.
- **Empirical Evidence from `/ctx/.pi/agent/or-route-cache.jsonl`:**
  - **First Era 2 request:** `2026-10-07T18:12:08.519Z`
  - **Total requests tracked:** 122 requests across October 7–9.
  - **Resolved provider telemetry:** **121 out of 121 requests (100.0%) routed to `StreamLake`**.
  - **Zero requests** routed to Together, Fireworks, DeepInfra, or any other provider.
  - **Provider switches:** **Exactly ZERO**.
- **Prompt Cache Performance:**
  - Because traffic stayed locked to StreamLake, prompt cache prefixes remained warm across turns and sessions.
  - Total cached input: ~35.4M tokens.
  - Total uncached input: ~820k tokens.
  - **Observed Cache Hit Rate:** **97.73% – 98.2%**.
- **Active Rate Card:**
  - StreamLake quoted rate: **$0.150 uncached input / $0.003 cached input / $0.600 output** per Mtok.
  - Effective cost: **~$0.0098 per million tokens** (< 1¢ / Mtok).
  - **Flat 24/7:** No peak-hour surcharges apply.

### Era 2.5: DeepInfra-Led Floor (2026-10-18 – 2026-10-27)

- **Configuration:** commit `a568192960` (2026-10-23) routed the floor through `deepinfra`, `gmicloud`, `together` with `allow_fallbacks: false`. The route cache shows the move started on 2026-10-18.
- **Observed routing:** DeepInfra 1,052 requests, Cloudflare 76, DeepSeek 1, GMICloud 2, Morph 3.
- **Cache and cost:** DeepInfra's observed cache hit was ~96% in the later sample. This interval is historical and must not be pooled with Era 3.
- **Why it ended:** the 2026-10-28 four-route set named each upstream in its lead position, then the 2026-10-29 commit collapsed the set back to two tiers.

### Era 3: Morph-First Floor and StreamLake-First Nitro (2026-10-29 Onward)

- **Configuration** (`tag-personal/config/yolo-jail/config.d/personal.toml`, introduced in commit `243d4411de`, 2026-10-29; moved to `config.d` in `ad37bf0411`, 2026-11-01):
  - `model_facts.deepseek-floor-1017.openrouter_routing` = `order = ["morph", "streamlake", "cloudflare"]`, `allow_fallbacks = false`.
  - `model_facts.deepseek-nitro-1017.openrouter_routing` = `order = ["streamlake", "morph", "cloudflare"]`, `allow_fallbacks = false`.
  - Both tiers carry `context = 1048576` and `max_tokens = 131072`; `:floor` is the default OpenRouter model.
- **What `allow_fallbacks: false` means here:** the route is served by one of exactly three named endpoints, in order. An outage degrades to the next **named** endpoint, never to an unnamed one (DeepInfra, Together, Flex, Reka are blocked). That is failover *within* the route, not a switch back to the old price-weighted pool.
- **A client retry does not stay on the failover endpoint.** `order` is consulted per request, so a retry sent after an error re-enters at the top of the list — Morph — not at the endpoint that failed or the one that just served a fallback. Measured 2026-11-02/03: in all four sessions that saw an `Upstream error from Morph`, the next request went back to **Morph**, not StreamLake.
- **Observed routing** (deduped route caches across 41 agent homes, 2026-10-29 – 2026-11-03):

  | Provider | Requests | Share | Cache hit | Effective $/Mtok |
  | :--- | ---: | ---: | ---: | ---: |
  | Morph | 29,367 | 91.5% | 97.7% | 0.0064 |
  | DeepInfra | 2,365 | 7.4% | 98.0% | 0.0077 |
  | StreamLake | 56 | 0.2% | 22.1% | 0.0822 |
  | Cloudflare | 1 | <0.1% | 0% | 0.1004 |

  Joining route-cache entries to Pi requests (2026-10-30 – 2026-11-03) puts **18,690 of 18,777 DeepSeek requests (99.5%) on Morph**.
- **Latency:** Morph p50 3.3s, p90 12.8s, p99 40.5s, max 1,571s. The tail is stalls, not steady-state decode: two zero-token requests ran 1,571s and 949s.
- **Failover cost:** prompt caches are per-endpoint, so a failover request is cold. StreamLake's observed cache hit was **22.1%** against Morph's **97.7%**, and its effective cost was **~12x** Morph's. In 512 attributed sessions, 18 were multi-provider with 62 switches; almost all are 1–7 StreamLake/Cloudflare requests inside an otherwise-Morph session (e.g. `2e38eca4`: 839 Morph + 4 StreamLake; `3587e9fa`: 837 Morph + 7 StreamLake + 1 Cloudflare). These strays are **not** error-driven: every StreamLake request in the sample completed (`stopReason: toolUse` or `stop`), and the post-error retries went back to Morph.
- **Mid-session prefix-cache loss:** the largest slow-request cause is not failover but Morph losing the prefix cache inside a warmed session. Detecting a collapse as "previous request in this session had ≥10k cached tokens, this one has ≥20k uncached input but <5k cache read" gives **74 events on 2026-10-29 – 2026-11-03**: **57 on Morph**, 16 on StreamLake (expected — a different endpoint starts cold), 1 unknown. Morph collapses per day: Oct 29: 4, Oct 30: 5, Oct 31: 10, Nov 1: 13, Nov 2: 5, **Nov 3: 20**. Examples: `2026-11-03T07:38` 268,409 input / 0 cached; `2026-11-03T19:15:42` 78,281 input / 1,024 cached. A full re-prefill is what turns a warm ~120 tok/s decode into ~47 tok/s on a short completion. Only **1 of 57** Morph collapses falls within 30 minutes of a Morph stream error, so this is a separate, chronic symptom, not an error precursor.
- **Known upstream failure:** `Upstream error from Morph: regional pod proxy response stream failed: error decoding response body`, on zero-token requests, at `2026-11-02T20:09:43Z` (e2e 96.5s), `2026-11-02T23:52:43Z` (84.3s), `2026-11-03T07:00:22Z` (1,571s), and `2026-11-03T08:55:14Z` (11.9s), plus four `Stream ended without finish_reason` events. All are Morph-origin. They are **not** a second-provider failure and do not cause a switch to StreamLake: the next request in every affected session returned to Morph.
- **Loops and errors share a window but not a cause:** three degenerate completions (`stopReason: length`, output = reasoning = 131,072 / 95,202 / 131,072, text was a repeated `Let me do it.`) all ran on Morph inside the single `2026-11-03T06:20–07:00Z` window that also produced two Morph stream errors. But Morph stream errors also occurred at 20:08, 23:51, 05:03, 08:55, and 19:02 without any loop. The loops were warm-cache requests, so neither cache loss nor a second provider explains them; the parsimonious reading is that Morph's serving layer degraded for that window and produced both symptoms.
- **What this does not establish:** whether the degradation is a model/deployment change, pod-proxy routing, or cache-topology churn. The `regional pod proxy` error text and the mid-session cache collapses point at the serving layer rather than the weights, but confirming it needs Morph's status page or OpenRouter generation metadata for the affected response IDs.
- **Price caveat:** the config carries `input = 0.098`, `output = 0.294`, `cache_read = 0.00294` across all four routes. Those are the 2026-10-17 DeepInfra/fp8 figures; the StreamLake, Morph, and Cloudflare endpoints were not individually price-captured. `rate-cards.md` lists Morph at `0.120 / 0.480 / 0.0036`, so cost derived from the config's Morph row is a carried figure, not a Morph capture.

---

## 3. Pricing Comparison Rules: OpenRouter Floor vs. DeepSeek Direct

Era 3's floor route is **Morph**, not StreamLake. Compare Morph against DeepSeek Direct for current decisions; the StreamLake column is retained as the Era 2 baseline.

### Era 3 route rates (OpenRouter endpoints, USD/Mtok)

| Route | Input | Output | Cache read | Provenance |
| :--- | ---: | ---: | ---: | :--- |
| `:floor` → Morph | 0.120 | 0.480 | 0.0036 | `MP` ([rate-cards.md](./rate-cards.md), 2026-09-21) |
| `:floor` → StreamLake | 0.150 | 0.600 | 0.003 | `MP` ([rate-cards.md](./rate-cards.md), 2026-09-21) |
| `:floor` → Cloudflare | unverified | unverified | unverified | not captured |
| config-carried floor/nitro | 0.098 | 0.294 | 0.00294 | DeepInfra/fp8 snapshot, 2026-10-17; carried across routes |

> [!WARNING]
> The config-carried row is what the repricer reads. It is **not** a Morph capture. A Morph-served request priced from it understates Morph's published output rate (0.294 vs 0.480) and cache-read rate (0.00294 vs 0.0036). Recapture each endpoint before quoting a Morph cost.

### Historical Era 2 baseline: StreamLake vs. DeepSeek Direct

**Base rate cards (Era 2 baseline):**

| Rate Component | OpenRouter Floor (`StreamLake`) | DeepSeek Direct (Off-Peak) | DeepSeek Direct (Peak) |
| :--- | :--- | :--- | :--- |
| **Input (Uncached)** | $0.150 / Mtok | $0.150 / Mtok | $0.300 / Mtok (2×) |
| **Input (Cached Read)** | $0.003 / Mtok | $0.003 / Mtok | $0.006 / Mtok (2×) |
| **Output** | $0.600 / Mtok | $0.600 / Mtok | $1.200 / Mtok (2×) |
| **Schedule** | 24/7 Flat Rate | Weekends + Off-Peak UTC | Mon–Fri 01:00–04:00 & 06:00–10:00 UTC |
| **Purchase-Side Fees** | 5.5% card fee ($0.80 floor) | 6% VAT at top-up | 6% VAT at top-up |

### Analytical Comparison Guidelines

1. **Under 100% Off-Peak Counterfactual:**
   - Both routes share identical base rates ($0.150 / $0.003 / $0.600).
   - DeepSeek Direct achieves ~99.0% cache reuse vs StreamLake's ~97.8%, giving DeepSeek Direct an effective rate of ~$0.0068 / Mtok (~$0.0079 with 6% VAT) vs StreamLake's ~$0.0098 / Mtok.
   - The pricing advantage of DeepSeek Direct at 100% off-peak is marginal: **~$0.002 to $0.003 per million tokens** (~$0.20 per 100 million tokens).

2. **Under Real-World Operating Conditions:**
   - DeepSeek Direct enforces a **2× surcharge** for 35 hours per week (21% of total hours).
   - If even **4% to 5%** of inference volume touches peak windows, DeepSeek Direct's token-weighted cost exceeds StreamLake's flat rate.
   - OpenRouter Floor completely removes schedule sensitivity and peak-window arbitrage overhead.

---

## 4. Quota Tracker Daemon Eras

### Era A: Host Fallback Hangs (2026-10-01 to 2026-10-08)

- **Architecture:** `quota_tracker.py` fell back to `~/.local/bin/yolo host -- codex app-server --stdio` when probe requests were interrupted.
- **Failure Mode:** The host app-server child process hung indefinitely on pipe reads with no I/O timeout, causing the parent daemon to stall and drop transitions (notably losing 31%–42% timestamps on October 7–8).

### Era B: Non-Blocking Robust Daemon (2026-10-08 Onwards)

- **Architecture:** The host app-server fallback was completely excised. The daemon communicates directly via non-blocking sockets and `select()` timeouts with exponential backoff on transient errors.
- **Verification:** Ground-truth quota transitions are logged monotonically in [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl) (16 clean transitions logged up to 50.0% quota).

---

## 5. Rules for Agents and Automated Analysis

1. **Do Not Mix Eras:** For current routing or pricing, pass `--since 2026-10-29T00:00:00Z` (Era 3). Era 2 samples are `2026-10-07T18:12:00Z` through `2026-10-17T23:59:59Z`; Era 2.5 is `2026-10-18` through `2026-10-27`.
2. **Do Not Claim Provider Instability:** Era 3 has a fixed three-endpoint order and `allow_fallbacks: false`. A provider switch is a named-endpoint failover, not price re-sorting. State which endpoint served a request from the route cache, not from the model suffix.
3. **Reference Rate Cards by Era:** Historical snapshots from September (old StreamLake $0.219 rates or Together routing) belong to Era 1 retrospective reviews. Era 2's StreamLake rates belong to the Era 2 baseline, not to current Morph pricing.
4. **Separate model degeneration from provider failure:** a `stopReason: length` completion that spends its whole budget in reasoning is a model/config failure (lower `max_tokens`); a zero-token `Upstream error from Morph` is a provider stream failure. Do not merge the two counts.
