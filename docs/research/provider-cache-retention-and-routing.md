---
title: Provider Prompt-Cache Retention and Dual-Source Routing Audit
status: living
updated: 2026-12-20
---

# Provider Prompt-Cache Retention and Dual-Source Routing Audit

## Goal

Decide which single provider (**GitHub Copilot** vs. **Amazon Bedrock**) to route dual-source Claude and OpenAI models through for background/autonomous workloads, where **time to first token (TTFT) does not matter** and **unexpected prompt-cache evictions + cache-write billing** dominate cost.

## Methodology (Repeatable Process)

Raw cache hit rate (`cache_read / total_input`) is workload-confounded: single-turn sessions or turns that append large new tool outputs look like "low hit rate" even when the provider preserved 100% of the prior prefix.

Instead, we measure **unexpected prefix eviction** on true multi-turn continuations:

- **True continuation:** Consecutive turns `(i-1, i)` in the same `run_id` (or `pid` for wire-only streams), normalized model, and provider where:
  1. `prev_ctx >= 10,000` tokens (meaningful cacheable prefix existed on turn `i-1`), and
  2. `cur_ctx >= prev_ctx` (excludes context compaction or session resets where the prefix intentionally shrank).
- **Unexpected eviction:** `cur.cache_read < 0.50 * prev_ctx` (at least half of the prior turn's prefix failed to hit cache).
- **Zero-cache cold miss (`zero`):** `cur.cache_read == 0`.
- **Uncertainty:** Every idle-gap bucket reports a **Wilson 95% confidence interval** so small-sample cells and data gaps are explicit.
- **Wire denominator note:** On Copilot's OpenAI `/responses` endpoint, raw `wire_events.input_tokens` *includes* `cache_read_tokens`; the audit script uses `max(input_tokens, cache_read_tokens)` as `ctx` for those rows.

### Re-running the audit

```bash
python3 tools/cache_retention_audit.py --days 30 --min-ctx 10000
# Optional JSON export:
python3 tools/cache_retention_audit.py --days 30 --min-ctx 10000 --json-out scratch/cache-retention.json
```

## Baseline Findings (30-day ledger snapshot, `min_ctx = 10,000`)

### 1. Base unit prices are identical across dual-source models

From `engines/bedrock-spend/catalog.json`, Bedrock (global standard) and GitHub Copilot publish identical base rates (`input / cache_read / cache_write(5m) / output` per 1M tokens):

| Model | Input | Cache Read | Cache Write (5m / 30m) | Cache Write (1h, Bedrock) | Output |
|---|---|---|---|---|---|
| `claude-opus-5.5` | `$4.00` | `$0.20` | `$5.00` (`1.25×`) | `$8.00` (`2.0×`) | `$20.00` |
| `claude-sonnet-5.5` | `$2.00` | `$0.10` | `$2.50` (`1.25×`) | `$4.00` (`2.0×`) | `$10.00` |
| `claude-haiku-5.5` | `$0.10` | `$0.01` | `$0.125` (`1.25×`) | `$0.20` (`2.0×`) | `$0.50` |
| `gpt-6.1-sol` / `gpt-6.2-sol` | `$2.00` | `$0.10` | `$2.50` (`1.25×`) | — | `$10.00` |
| `gpt-6.1-terra` | `$1.00` | `$0.05` | `$1.25` (`1.25×`) | — | `$5.00` |
| `gpt-6-luna` | `$0.10` | `$0.01` | `$0.125` (`1.25×`) | — | `$0.50` |

Because base rates match, **real cost differences come purely from cache retention (eviction frequency) and cache-write surcharges**.

### 2. Claude 5.5 (`haiku`, `sonnet`, `opus`): Copilot 1-hour retention vs. Bedrock 5-minute cliff

Unexpected eviction rate (`cur.cache_read < 0.50 * prev_ctx`) by inter-turn idle gap (`facts`, 30d):

| Model & Provider | `<1m` | `3–5m` | `5–6m` | `6–15m` | `15–30m` | `30–55m` | `55–65m` | `>65m` |
|---|---|---|---|---|---|---|---|---|
| `claude-haiku-5-5` (**Copilot**) | `1.2%` (n=100,472) | `0.3%` (n=365) | **`1.1%`** `[0.3–3.8%]` (n=187) | **`0.6%`** `[0.2–1.4%]` (n=732) | **`0.0%`** `[0.0–2.5%]` (n=147) | **`0.0%`** `[0.0–7.9%]` (n=45) | `53.3%` (n=15) | `100.0%` (n=89) |
| `claude-sonnet-5-5` (**Copilot**) | `0.0%` (n=1,503) | `0.0%` (n=16) | **`0.0%`** (n=4) | **`0.0%`** (n=7) | **`0.0%`** (n=5) | *no data* | *no data* | *no data* |
| `claude-sonnet-5-5` (**Bedrock**) | `0.0%` (n=25,298) | `0.0%` (n=398) | **`92.3%`** `[79.7–97.3%]` (n=39) | **`97.5%`** `[94.9–98.8%]` (n=281) | `100.0%` (n=41) | `100.0%` (n=8) | `100.0%` (n=3) | `100.0%` (n=16) |
| `claude-opus-5-5` (**Bedrock**) | `0.0%` (n=21,920) | `0.0%` (n=454) | **`90.3%`** `[75.1–96.7%]` (n=31) | **`97.9%`** `[95.2–99.1%]` (n=237) | `100.0%` (n=49) | `100.0%` (n=28) | `100.0%` (n=9) | `100.0%` (n=33) |

- **Takeaway (high confidence):** Copilot retains Claude prefixes for a full **60 minutes** (`0.0%` evictions across `15–55m` on Haiku, `n=192`) at its published `1.25×` cache-write rate, whereas Bedrock's default 5m tier drops to `90–98%` eviction at minute 5 (and Bedrock's 1h tier costs `2.0×` per write).

### 3. OpenAI (`gpt-6.2-sol`, `gpt-6.1-sol`, `gpt-6.1-terra`, `gpt-6-luna`)

Unexpected eviction rate by inter-turn idle gap (30d):

| Model & Provider | Source | `<1m` | `1–3m` | `3–5m` | `5–6m` | `6–15m` | `15–30m` | `30–55m` |
|---|---|---|---|---|---|---|---|---|
| `gpt-6.2-sol` (**Bedrock**) | `facts` | **`2.8%`** `[2.6–2.9%]` (1,907/68,876; `173.7M` lost) | `4.2%` (15/356) | `5.4%` (3/56) | `0.0%` (0/26) | `3.7%` (1/27) | `0.0%` (0/1) | `100%` (1/1) |
| `gpt-6.2-sol` (**Copilot**) | `wire` | **`0.0%`** `[0.0–0.5%]` (0/754) | `0.0%` (0/10) | `0.0%` (0/3) | *no data* | *no data* | *no data* | *no data* |
| `gpt-6.1-sol` (**Bedrock**) | `facts` | **`5.5%`** `[5.2–5.8%]` (1,077/19,645; `180.5M` lost) | **`41.6%`** (173/416) | `16.7%` (6/36) | `0.0%` (0/10) | `0.0%` (0/34) | `6.2%` (1/16) | `100%` (5/5) |
| `gpt-6-luna` (**Bedrock**) | `facts` | `0.1%` (2/3,513) | `0.0%` (0/42) | `0.0%` (0/7) | `0.0%` (0/2) | `7.1%` (1/14) | `5.3%` (1/19) | `100%` (4/4) |
| `gpt-6-luna` (**Copilot**) | `facts` | **`0.0%`** `[0.0–0.2%]` (0/2,461) | `0.0%` (0/44) | `0.0%` (0/1) | `0.0%` (0/2) | `0.0%` (0/1) | *no data* | *no data* |
| `gpt-6.1-terra` (**Bedrock**) | `facts` | `0.5%` (19/4,016) | `0.0%` (0/21) | `0.0%` (0/2) | `0.0%` (0/1) | `0.0%` (0/5) | `0.0%` (0/1) | *no data* |
| `gpt-6.1-terra` (**Copilot**) | `facts` | `2.1%` `[0.4–11.1%]` (1/47) | `0.0%` (0/1) | *no data* | *no data* | *no data* | *no data* | *no data* |

- **Takeaways:**
  - **Surprise Bedrock `<1m` cold misses:** Bedrock `gpt-6.1-sol` suffered `5.5%` zero-cache cold evictions even at `<1m` (`180.5M` lost tokens) and `41.6%` at `1–3m`; Bedrock `gpt-6.2-sol` had `2.8%` `<1m` evictions in `facts` (`173.7M` lost tokens), while Copilot `gpt-6.2-sol` showed `0.0%` (`0/754`, `[0.0–0.5%]`).
  - **Cache-write billing on OpenAI models:** Bedrock bills a `1.25×` `30m` cache-write surcharge (`463M` cw tokens on `gpt-6.2-sol` over 30d = `$1,158` at `$2.50/M` vs. `$927` at `$2.00/M`, a `~$230/30d` / `~14%` surcharge). On the wire, Copilot's OpenAI `/responses` endpoint reports `cache_write_tokens = 0`; actual Copilot invoice verification is needed to confirm whether misses bill at `1.0×` or `1.25×`.

## Recommended Action & Data Gaps to Close

**Plan:** Route all dual-source **Claude** and **OpenAI** models through **GitHub Copilot** for a measurement window, then re-run `python3 tools/cache_retention_audit.py --days 14 --min-ctx 10000` to close the remaining data gaps:

| Data Gap | Current Evidence | How to Close It |
|---|---|---|
| **Copilot OpenAI cache TTL past 5 minutes** (`gpt-6.2-sol`, `gpt-6.1-sol`, `gpt-6.1-terra`, `gpt-6-luna`) | `n=0` past `5m` on `gpt-6.2-sol`/`gpt-6.1-terra`; `n=3` on `gpt-6-luna` | Run normal background lanes on Copilot for 7–14 days, or run one synthetic probe session pausing `4m`, `6m`, `12m`, `25m`, `45m`, `65m` between turns. |
| **Copilot `gpt-6.2-sol` `<1m` eviction rate at scale** | `0.0%` (`0/754`, wire PID-grouped only; `0` in `facts`) | Route `gpt-6.2-sol` through Copilot so `facts` accumulates `n >= 5,000` true `run_id` continuations and verify `<1m` eviction stays `< 0.5%` (vs. Bedrock's `2.8%`). |
| **Copilot `claude-opus-5-5` & `claude-sonnet-5-5` `5–65m` TTL** | `claude-opus-5-5` has `n=0` past `5m` on Copilot; `claude-sonnet-5-5` has `n=16` (`0%` evicted) across `5–30m` | Confirm both match `claude-haiku-5-5`'s proven 60-minute Copilot retention (`0%` evictions through `55m`). |
| **Copilot OpenAI cache-write billing verification** | Wire reports `cache_write_tokens = 0`, while `catalog.json` lists `1.25×` `5m` for Copilot OpenAI entries | Compare a 24h Copilot `gpt-6.2-sol` billing statement against `tokenbadger` token totals (`1.0×` uncached input vs. `1.25×` cache-write). |
| **Copilot `gpt-6.1-sol` & `gpt-6.1-terra` volume** | `n=0` for `gpt-6.1-sol` and `n=48` for `gpt-6.1-terra` on Copilot | Confirm whether Copilot eliminates Bedrock `gpt-6.1-sol`'s `5.5%` `<1m` / `41.6%` `1–3m` unexpected cold misses. |
