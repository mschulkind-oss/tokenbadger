---
title: "Antigravity ($20/mo) Quota Pool Model — API-Dollar Caps, Regime Shift, and MPI"
author: "tokenbadger"
date: 2026-11-14
status: accepted
tags: [reference, antigravity, quota, pricing, mpi]
summary: "Antigravity ($20/mo) meters behave as API-dollar-denominated pools billed at posted Google API rates: ~$16/week list ($0.160/1%) for Argon (post-2026-10-25), ~$102/week list ($1.015/1%) for the shared Gemini Flash+Hydrogen pool, and ~$27/5h ($0.269/1%) for Gemini's 5h burst window."
vantage:
  status-chip: true
---

# Antigravity ($20/mo) Quota Pool Model

**Status:** CURRENT — verified 2026-11-14 against `quota_telemetry.jsonl` (`211,803` Argon samples), `quota_edges.jsonl`, AGY brain transcripts, and a controlled `4%` cache-read stress experiment (Leg A).

## 1. Core Conclusion

Antigravity (`$20/mo`) exposes two independent quota pools that behave as **API-dollar-denominated caps** billed at Google's posted API list rates:

| Pool / Window | Models | API List Cap (`100%`) | List `$ / 1%` | Fit (`R²`) | Monthly Cap (`4.333 wk/mo`) | OR Flex Value (`50%` list) |
| :--- | :--- | ---: | ---: | ---: | ---: | ---: |
| **Argon weekly (`10080m`)** *(Post-2026-10-25)* | `Gemini 4 Argon` | **`~$16.0 / week`** | `$0.160` | `0.9564` (`n=44`, `RMSE=1.77%`) | `~$69.3 / mo` list | **`~$34.7 / mo`** |
| **Gemini weekly (`10080m`)** | `Flash` + `Hydrogen` | **`~$101.5 / week`** | `$1.015` | `20%` span (`$20.30` list) | `~$439.9 / mo` list | **`~$220.0 / mo`** |
| **Gemini 5h (`300m`)** | `Flash` + `Hydrogen` | **`~$26.9 / 5h`** | `$0.269` | `0.9621` (`n=12`) | *(burst cap only)* | *(~3.8x tighter/wk)* |

Under `google-ai-studio/flex` (`50%` of standard list), full weekly utilization of the `$20/mo` subscription yields **`~$255/mo` of OR Flex value** (`~12.7x` subscription cost), split ~`86%` Gemini pool / ~`14%` Argon pool.

> **Tier names (`plan_eras.jsonl`):** Use `ai-pro` (`1x`), `ai-ultra-5x` (`5x`), and `ai-ultra-20x` (`20x`) when recording tier transitions with `tokenbadger quota record-tier`. The pool fits in this document measure `ai-pro`; `ai-ultra-5x` and `ai-ultra-20x` are unmeasured until post-upgrade edges accumulate.

## 2. Controlled Cache-Read Experiment (Leg A, 2026-11-14)

To test whether Argon ignores `cache_read` (`1 / 0 / 1`) or charges Google's `0.05x` cache rate (`1 / 0.05 / 5`), we ran a `31`-turn isolated session on `gemini-4-argon-low` (`cid = a56f3b5d-7f1c-47c9-8870-ef037392aed4`, `2026-11-15T02:35:27Z .. 02:40:39Z`):

- **Prime (turn 0):** `100,216` `input`, `0` `cache_read`, `5` `output` (`Argon` stayed at `4%`).
- **Warm turns (1–30):** `67,450` `input`, **`3,036,680` `cache_read`**, `150` `output` (`94.8%` cache hit overall).
- **Observed meter burn:** **`+4.0%` (`4% → 8%`)** — `+1%` at turn 1, then **`+3.0%` (`5% → 8%`)** across warm turns `2–30` (`Gemini 10080m` remained flat at `14%`).
- **Falsification:** `1 / 0 / 1` (`cache = 0x` at `17.11 %/Mtok`) predicted only `1.15%` (`~1` tick) for warm turns `2–30` (`2.87%` total) and is **falsified**. `1 / 0.05 / 5` (`13.3 %/API_u`) predicted `2.92%` warm (`4.26%` total), matching the observed `+3%` warm / `+4%` total.

## 3. Historical Evidence & Regime Split

### 3.1 Argon Regime Shift (2026-10-25)
Do not pool Argon edges across `2026-10-25`:
- **Pre-Oct-25 (`2026-10-23 .. 10-24`, `4` components, `29%`):** `3.31–5.11 %` per API-weighted Mtok (`input + 0.05·cache + 5·output`), i.e. `~$39–$60 / week` list.
- **Post-Oct-25 (`2026-10-25 .. 11-14`, `n = 44` clean components + Leg A, `176%`):** `12.52 %/API_u` OLS (`R² = 0.9564`, `RMSE = 1.77%`), i.e. **`$0.160 / 1%`** (`~$16.0 / week` list at `$2 / $10 / $0.10`).
  *(Note: two earlier components on `10-25 19:33` and `10-27 16:16` were excluded from that fit because a `168h` plateau matcher swept `30m–20h`-old sessions across telemetry gaps into them.)*

### 3.2 Gemini Pool (`300m` and `10080m`)
Evaluated at posted Vertex / AI Studio list rates (`Flash $0.75 / $3.75 / $0.075`, `Hydrogen $1.50 / $7.50 / $0.075`):
- **Gemini `300m` (`n = 12` clean `Flash`/`Hydrogen` components):** `R² = 0.9621`, `3.72 %/$` → **`$0.2687 / 1%`** (`~$26.9 / 5h window` list).
- **Gemini `10080m` (`2026-11-13 17:44Z .. 11-14 23:01Z`, `20.0%` weekly vs `68.0%` `300m`):** `107.23M` tokens (`35.33M` Flash + `71.90M` Hydrogen) = `$20.30` list → **`$1.015 / 1%`** (`~$101.5 / week` list).

## 4. MPI at `$10/mo` per Weekly Meter (`50%` of `$20/mo`)

Evaluated at the `2026-11-13` workhorse traffic shape (`97.40%` cache hit, `out/in = 0.2170`, `cache/in = 37.52`, `total/in = 38.734`) against `Sol 6.1 (OR) = $0.20451/Mtok = 2.000 MPI`:

- At this workhorse shape, `1.000 Mtok` costs `$0.20451` list for Argon (`1 / 0.05 / 5`), `$0.15339` list for Hydrogen, and `$0.11302` list for Flash (`$0.75 / $3.75 / $0.075`).
- Allocating **`$10/mo`** to each weekly meter (`$69.3/mo` list Argon, `$439.9/mo` list Gemini):
  - **Gemini 3.8 Flash:** `~3,892 Mtok/mo` → `$0.00257/Mtok` → **`MPI = 0.0251`** (vs `0.553` OR Flex)
  - **Gemini 4 Hydrogen:** `~2,868 Mtok/mo` → `$0.00349/Mtok` → **`MPI = 0.0341`** (vs `0.750` OR Flex)
  - **Gemini 4 Argon:** `~339 Mtok/mo` (at `97.4%` cache; `~241 Mtok/mo` at `86.5%` observed cache) → `$0.02950/Mtok` → **`MPI = 0.2885`** (`0.406` at `86.5%` cache, vs `1.000` OR Flex)

## 5. Open / Caveats

1. **Telemetry edge extraction:** `quota_edges.jsonl` historically omitted non-headline `antigravity` windows (`151` Argon edges only exist in `quota_telemetry.jsonl` `raw_payload`).
2. **AGY transcript model labeling (resolved):** `internal/local/antigravity.go` historically fell back to mutable `antigravity-cli/settings.json` state, mislabeling `gemini-4-argon-low` (`a56f3b5d`) as `Gemini 4 Hydrogen (Medium)`. That fallback has been removed; model attribution now uses positive per-session evidence only ([`agy-token-accounting.md`](agy-token-accounting.md)).
3. **Output multiplier (`5x` vs `1x`) on Argon:** Leg A pinned `cache_read ≈ 0.05x`, while `output` was tiny (`155` tokens). A cold-cache output-heavy run (`~40k` output tokens) would directly confirm `5x` output vs `1x`.
