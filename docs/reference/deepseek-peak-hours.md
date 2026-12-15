---
title: "DeepSeek peak hours in ET — and why the night is atomic"
status: accepted
tags: [reference, pricing, deepseek, scheduling, timezone]
summary: "DeepSeek's time-of-day price schedule translated to Eastern time, with the atomic-night framing that makes it a decision aid rather than a table, and the DST trap that makes a hard-coded local hour wrong for five months a year."
vantage:
  status-chip: true
---

# DeepSeek peak hours in ET — and why the night is atomic

**Status:** CURRENT. Verified 2026-09-22 by deriving from DeepSeek's published UTC rule with `America/New_York` zone data; re-derive with [`scripts/peak-hours.py`](../../scripts/peak-hours.py) rather than trusting this table.

## Checking OpenRouter prices

When OpenRouter auto-sync is enabled, the quota service checks DeepSeek V4.1
Flash 1017 and 1214 on the sync schedule (default: 15 minutes). Each release
has its own latest snapshot: `openrouter_endpoints_latest.json` for 1017 and
`openrouter_endpoints_1214_latest.json` for 1214. The first successful poll
establishes a baseline. Later polls append changes to the shared
`openrouter_endpoint_events.jsonl` without comparing different releases.
Run `tokenbadger openrouter endpoints --events --json` to see recent changes
by model. Check both snapshots' `fetched_at` times for freshness: no change
events alone cannot distinguish steady prices from a stalled poller.

## 1. The published rule

Verbatim from [DeepSeek's pricing page](https://api-docs.deepseek.com/quick_start/pricing/) (checked 2026-09-21):

> Off-peak rates are half of the peak rates. Peak hours are 01:00 - 04:00 and 06:00 - 10:00 UTC, Monday through Friday, excluding Chinese public holidays. All other hours are off-peak, including weekends and Chinese public holidays in full.

So peak is **7 hours x 5 days = 35 hours of a 168-hour week: 21%**, and 79% of the week is off-peak.

## 2. In Eastern time

| Peak — 2x price | Off-peak — half price |
| :--- | :--- |
| **Sun–Thu 21:00–00:00** | Mon–Fri 00:00–02:00 |
| **Mon–Fri 02:00–06:00** | Mon–Fri 06:00–21:00 |
| | **Fri 21:00 through Sun 21:00 — the whole weekend** |

The evening window shifts a weekday: DeepSeek defines peak on *UTC* weekdays, so the Monday 01:00–04:00 UTC window lands on **Sunday evening** in the Americas. In ET you get five evening slots (Sun–Thu) but five early-morning slots (Mon–Fri).

> [!WARNING]
> **These local hours move on 2026-11-01**, when EDT (UTC−4) becomes EST (UTC−5): peak becomes **20:00–23:00** and **01:00–05:00**. A scheduler hard-coded to 21:00 silently becomes wrong for five months of the year. Derive from the UTC rule plus a timezone database; never store local hours.

## 3. The atomic-night view

This is the framing that turns the table into a decision aid. Define a **night** as 21:00 local through 06:00 the next morning. Then, in ET:

| Night | 21:00–00:00 | 02:00–06:00 | Whole night |
| :--- | :--- | :--- | :--- |
| Sun, Mon, Tue, Wed, Thu | peak | peak | **entirely peak** |
| **Fri, Sat** | clear | clear | **entirely clear** |

**A night is never half peak.** That is the consequence of the UTC weekday definition, and it dissolves the confusion the 02:00–06:00 window creates: **those early hours belong to the night that began the evening before.** Friday's 02:00–06:00 peak is *Thursday night's* tail, which is why "Friday night is clear" and "Friday 02:00 is peak" are both true and not in conflict.

The practical reading, which is how a person actually asks the question:

- **Saturday is the only day clear end to end.**
- **Friday and Saturday nights are clear** (evening straight through to morning).
- On Sun–Thu, everything from 21:00 onward is peak until 06:00 — so a long run started at 19:00 gets roughly two hours before it starts paying double, and one started at 06:00 gets fifteen hours.
- Sunday is clear until 21:00.

## 4. Scope — this is not a universal rule

| Route | Behaviour | Scheduling value |
| :--- | :--- | :--- |
| **DeepSeek direct API** (`api.deepseek.com`) | peak/off-peak as published | **Yes — 50% off for 79% of the week** |
| **Kilo** | flat at DeepSeek's **peak** rate, 24/7 | None. **Measured**, not assumed: ten days of Kilo's own reported billing reconcile at the peak card to four decimal places, across all hours |
| **OpenRouter → DeepSeek-served endpoints** | appears to track this clock | **Under test** — see below |
| **OpenRouter → third-party endpoints** (Morph, DeepInfra, Relace) | flat so far | None |

> [!IMPORTANT]
> **The OpenRouter rows are a hypothesis with two supporting observations, not a settled fact.** OpenRouter's model-level price and its DeepSeek first-party endpoint were read at **~14:5x UTC on 2026-09-21** at `$0.15 / $0.60 / $0.003` (off-peak values) and at **01:48Z and 02:31Z on 2026-09-22** — both inside a peak window — at `$0.30 / $1.20 / $0.006` (peak values). That is exactly a 2x ratio across the boundary, which is consistent with pass-through, but two readings cannot distinguish pass-through from a one-off repricing, and OpenRouter's endpoint roster was growing during the same period (22 → 24 endpoints). Third-party endpoints were identical in every reading. Confirm before acting: run [`scripts/fetch-rate-cards.py --check`](../../scripts/fetch-rate-cards.py) across a boundary and compare.

## 5. The holiday exception

**Chinese public holidays are entirely off-peak**, and 调休 adjusted make-up workdays complicate the calendar further — DeepSeek's own top-up page says *"Weekends with adjusted working days and Chinese public holidays are all billed at off-peak rates"*. The National Day golden week in early October can clear an entire week at half price.

This is **not implemented** in `scripts/peak-hours.py`. The script's output is therefore a lower bound on off-peak time: it may report peak during a holiday that is actually off-peak. Check the official calendar before relying on any date inside a holiday period. This complexity is also the strongest argument for a marketplace route over direct: no calendar to maintain, and a marketplace is flat.

## 6. Re-deriving and re-checking

```bash
python3 scripts/peak-hours.py            # now, plus the next boundaries
python3 scripts/peak-hours.py --week     # the weekly local table
python3 scripts/peak-hours.py --tz America/Los_Angeles
python3 scripts/peak-hours.py --at 2026-10-06T14:00Z
python3 scripts/peak-hours.py --cost 3.5,0.033,11.765   # price a mix both ways
```

The script derives everything from the UTC rule plus the system timezone database, so a DST change needs no edit. It reports `PEAK` or `off-peak` for a given instant, the next six transitions, and — given a token mix — the dollar difference between always-peak and always-off-peak. That last figure is the one worth checking before building a scheduler: if the difference is small relative to the tokens, scheduling is not worth the complexity.

## 7. What this document does not establish

- **Whether Kilo or OpenRouter ever change their cards.** Kilo's flatness is well evidenced (ten days of billing); OpenRouter's is under test.
- **Holiday dates.** Deliberately unimplemented; verify against the official calendar.
- **That the reported savings are real on this workload.** The published *value* of off-peak is a halving of the rate card. Whether that translates into a halving of the bill depends on the token mix, and the measured history shows the input line dominating, so the answer is mix-dependent — price it with [`scripts/reprice.py`](../../scripts/reprice.py) rather than assuming.