---
title: "Per-window series reconstruction: partial, from 2026-10-16"
status: accepted
date: 2026-10-20
summary: "Re-measurement of which quota plans yield per-window percent series from windows[] telemetry: openrouter, antigravity, and muse-code/metamuse-coder reconstruct from 2026-10-16T05:34:58Z; openai-codex, anthropic-claude, and deepseek carry zero windows[] rows. Every windows[] row duplicates each entry exactly twice (33,514/33,514). Per-window separation dissolves the 47->96, 11->99, and 31->2->31 scalar jumps into headline switches and a window reset; the Gemini 10080 +/-17 steps do not dissolve at (label, window_minutes) and need resets_at in the key. Pre-2026-10-16 per-window history and the Session rename junction are lost."
---

# Per-window series reconstruction: partial, from 2026-10-16

**Verdict: PARTIAL.** Per-window percent series rebuild exactly for three
plan families starting `2026-10-16T05:34:58Z` (the first telemetry row
carrying `windows[]`): **openrouter**, **antigravity**, and
**muse-code into metamuse-coder**. Three plans never carry `windows[]` and
do not reconstruct at any date: **openai-codex**, **anthropic-claude**,
**deepseek** (about 12.2k scalar-only rows each, zero `windows[]` rows).

This is a re-measurement, not a copy: every number below was re-derived from
the live logs on 2026-10-20T04:18Z--04:30Z (telemetry 95,377 rows, edges
3,848 rows; both logs are append-only, so later rows do not alter the prefix
measured here). Where the 2026-10-20 scout report does not reproduce, the
section says so explicitly. Counts drift upward by a few rows per hour while
the daemon runs; proportions are stable (windows rows were 35.1% at both
readings).

## 1. Census

Of 95,377 telemetry rows, 33,514 (35.1%) carry `windows[]`. The first such
row is openrouter at `2026-10-16T05:34:58.885819577Z`; no row before that
instant carries the field, for any plan.

| plan | total rows | rows with `windows[]` |
| :--- | ---: | ---: |
| openrouter | 18,646 | 11,372 |
| antigravity | 18,646 | 11,372 |
| muse-code | 5,152 | 4,709 |
| metamuse-coder | 13,096 | 6,061 |
| openai-codex | 12,244 | 0 |
| anthropic-claude | 12,243 | 0 |
| deepseek | 12,241 | 0 |
| muse (legacy `Muse Code Power Usage`, 2026-10-13 only) | 226 | 0 |
| (no plan; pre-2026-10-13 `probe_usage` schema) | 2,883 | 0 |

`windows[]` is an `omitempty` emission for plans whose probe report carries a
metrics array, written by [`Tracker.appendTelemetry`](../../internal/quota/tracker.go#L1273)
from the [`QuotaSnapshot`](../../internal/quota/probe.go#L54). Its absence
for openai-codex, anthropic-claude, and deepseek is a producer property, not
a parser gap: their reports have no per-window metrics, so there is nothing
to reconstruct from. **Inferred, not verified:** whether those providers
expose window structure the probe could someday read; the logs alone cannot
answer that.

## 2. Per plan x window series

Values below are deduplicated as section 3 requires (one value per
timestamp). "Steps" counts nonzero consecutive differences; ">2%" means an
**upward** step over 2 percentage points (the scout table reproduces exactly
only under this reading; downward counts are given separately because resets
and top-ups move down).

| plan x window (label, minutes) | timestamps (deduped) | date range (UTC) | steps | max up | up >2% | down < -2% |
| :--- | ---: | :--- | ---: | ---: | ---: | ---: |
| openrouter `Credit balance` (no minutes) | 11,372 | 2026-10-16T05:34:58 .. 2026-10-20T04:18:44 | 45 | +1 | 0 | 2 |
| antigravity `Claude & GPT OSS`, 300 | 11,372 | 2026-10-16T05:34:58 .. 2026-10-20T04:18:44 | 4 | +12 | 3 | 1 |
| antigravity `Claude & GPT OSS`, 10080 | 11,372 | 2026-10-16T05:34:58 .. 2026-10-20T04:18:44 | 3 | +6 | 3 | 0 |
| antigravity `Gemini`, 300 | 7,320 | 2026-10-17T04:23:50 .. 2026-10-20T04:18:44 | 1 | none | 0 | 0 |
| antigravity `Gemini`, 10080 | 7,320 | 2026-10-17T04:23:50 .. 2026-10-20T04:18:44 | 6 | +17 | 4 | 2 |
| antigravity `Weekly`, 10080 | 317 | 2026-10-20T01:35:42 .. 2026-10-20T04:18:44 | 0 | none | 0 | 0 |
| muse-code `Session quota`, 300 | 2,951 | 2026-10-16T05:34:58 .. 2026-10-17T18:40:02 | 142 | +9 | 32 | 4 |
| muse-code `Weekly quota`, 10080 | 4,709 | 2026-10-16T05:34:58 .. 2026-10-17T20:48:06 | 84 | +3 | 1 | 0 |
| metamuse-coder `Session quota`, 300 | 614 | 2026-10-19T05:01:14 .. 2026-10-20T04:18:44 | 2 | +3 | 1 | 0 |
| metamuse-coder `Weekly quota`, 10080 | 6,061 | 2026-10-17T20:48:30 .. 2026-10-20T04:18:44 | 2 | +1 | 0 | 1 |

Notes on individual rows (all verified in the rows cited):

- openrouter's two downward steps are credit-limit increases, not burn:
  98 to 68 at `2026-10-16T20:51:41Z` (`$110.00` to `$160.00` limit) and 95
  to 72 at `2026-10-18T20:20:02Z` (`$210.00` limit). The remaining 43 steps
  are +/-1 point balance drift. The window carries neither `window_minutes`
  nor `resets_at`; it is a single balance, so no key is needed.
- muse-code Weekly climbs monotonically 6 to 99 in +1/+2/+3 increments:
  genuine weekly burn, with exactly one step over 2 (59 to 62, +3).
- Claude & GPT OSS 300 climbs 0 to 12 to 21 to 31 inside one window
  (`resets_at` fixed at `2026-10-17T09:17:05Z`), then drops 31 to 0 as
  `resets_at` flips to `2026-10-17T14:17:05Z`: three genuine up-steps and
  one window reset.
- metamuse-coder Weekly's two steps are the 99 to 0 weekly reset across
  `2026-10-19T00:00:00Z` (`resets_at` flips to `2026-10-26T00:00:00Z`) and
  one +1 step. Its Session series starts at 0 on
  `2026-10-19T05:01:14Z` and reads 5 at the measurement instant.
- The antigravity `Weekly` 10080 label (flat at 87%) first appears at
  `2026-10-20T01:35:42Z`, the same instant the Gemini oscillation below
  starts. It postdates the scout reading and its pool identity is unknown.

## 3. Identity rules

**Deduplication is mandatory.** Every one of the 33,514 `windows[]` rows
duplicates each entry exactly twice (33,514/33,514, zero exceptions): the
multiset of `(label, window_minutes, used_percent, resets_at)` within a row
is always two identical copies. Within-timestamp values never disagree, so
taking either copy is safe, but counting raw entries doubles every step.

**Key is `(label, window_minutes)`, and label alone is unsafe.** Antigravity
carries `Claude & GPT OSS` at both 300 and 10080 minutes; collapsing by
label would sum a 5-hour session pool with a 7-day pool.

**The key is still not sufficient for Gemini.** The four upward >2% steps
in `Gemini` 10080 (+17, max) alternate `3 <-> 20` with alternating
`resets_at` (`2026-10-22T03:12:06Z` vs `2026-10-24T03:47:44Z`): two pool
identities sharing one `(label, window_minutes)` key. At
`2026-10-20T01:35:42Z` the rows alternate between two full `windows[]`
payloads (one carrying `Gemini` 20 plus the new `Weekly` 87 entry, one
carrying `Gemini` 3 without it). Any series built on `(label,
window_minutes)` alone records +/-17 spend that is really pool alternation;
`resets_at` must join the key, and even then the alternation reads as an
upstream snapshot flip, not consumption. This is where the scout's blanket
"remaining >2% steps are genuine spend" does not reproduce: it holds for
muse-code Session (32 ups), muse-code Weekly, Claude & GPT OSS, openrouter,
and metamuse-coder, but not for Gemini 10080.

## 4. What stored edges can and cannot say about windows

Of 3,848 edges, **575 carry `window_minutes`** and **1,793 carry
`headline_window_label`**, written by
[`Tracker.appendEdge`](../../internal/quota/tracker.go#L1290).

| edge window attribution | count |
| :--- | ---: |
| `window_minutes` set, row dated before 2026-10-16 (all muse/antigravity/openai-codex) | 414 |
| `window_minutes` set, row dated 2026-10-16 or later | 161 |
| of which: muse-code | 151 (145 x 300, 6 x 10080) |
| of which: antigravity 300 | 6 |
| of which: metamuse-coder 10080 | 3 |
| of which: openai-codex 10080 | 1 |
| `headline_window_label` on openrouter, always exactly `Credit balance` | 1,791 |
| `headline_window_label` on metamuse-coder (`Weekly quota`: the 99-to-0 reset and the 0-to-1 step) | 2 |

Two corrections to the scout phrasing. First, the "574 attributable from
2026-10-16" count does not reproduce as stated: 575 rows carry
`window_minutes` in total, but 414 of them predate `windows[]` telemetry and
**cannot be cross-checked against any per-window series** (inferred window
derivation, not verified). The edges that can be joined to a reconstructed
series are the 161 post-16 rows. Second, openrouter's headline label never
discriminates (always `Credit balance`) but never needs to: the plan exposes
a single window. For multi-window plans the headline label is nearly absent
(2 rows), so historical per-window edge attribution must come from joining
edge timestamps to the telemetry series, not from edge fields.

## 5. Payoff: which scalar violations dissolve under separation

Three flagged scalar jumps were re-checked row by row; all three dissolve:

- **muse-code 47 to 96** (`2026-10-17T05:21:51Z` to `05:22:21Z`). The first
  row carries both `Session quota` 47 and `Weekly quota` 96 while the
  headline rule (`shortest`) shows 47. The Session window resets at
  `05:22:04Z`; the second row carries only `Weekly quota` 96, so the scalar
  follows it. Per-window: Session 47 into its reset, Weekly flat at 96. No
  spend.
- **muse-code 11 to 99** (`2026-10-17T18:40:02Z` to `18:40:32Z`). Identical
  shape at the next Session reset (`resets_at` `18:40:03Z`): Session 11
  with Weekly 99 alongside, then Weekly 99 alone. No spend.
- **antigravity 31 to 2 to 31** (`2026-10-17T04:23:20Z` to `04:24:50Z`).
  The middle rows gain a `Gemini` block (`Gemini` 300 = 2) that captures the
  headline; `Claude & GPT OSS` 300 sits flat at 31 throughout. Per-window
  net is zero: headline flicker, not spend. The later scalar 31 to 0 at
  `09:17:20Z` is the genuine Claude & GPT OSS 300 window reset from section
  2, with Weekly flat at 15.

What remains genuine after separation: the 32 muse-code Session up-steps,
the monotonic Weekly 6-to-99 climb, the Claude & GPT OSS 0-to-31 climb, and
openrouter's +/-1 drift. What remains ambiguous: Gemini 10080's +/-17
alternation (section 3) — per-window separation at `(label,
window_minutes)` does not dissolve it.

## 6. Explicit losses

- **Pre-2026-10-16 per-window history.** No `windows[]` rows exist before
  `2026-10-16T05:34:58Z` for any plan; per-window behavior before that
  instant is unrecoverable from these logs.
- **The muse-code to metamuse-coder rename junction.** muse-code telemetry
  ends `2026-10-17T20:48:06Z` (Weekly 99, `resets_at`
  `2026-10-19T00:00:00Z`); metamuse-coder windows begin 24 seconds later at
  `20:48:30Z` (Weekly 99, same `resets_at`). The matching value and reset
  instant support Weekly continuity but do not prove it. Session identity
  cannot be followed at all: muse-code Session ends at 11
  (`2026-10-17T18:40:02Z`) and metamuse-coder Session starts at 0 with a
  different `resets_at` (`2026-10-19T05:01:14Z`, reset `09:59:49Z`).
- **Session history `2026-10-17T18:40:02Z` to `2026-10-19T05:01:14Z`.**
  Zero `Session quota` rows from either plan fall strictly inside that
  interval. Session burn across the junction is unknown, not zero.
- **Non-reconstructable plans.** openai-codex, anthropic-claude, and
  deepseek have only scalar percents; any per-window claim about them would
  need a new probe source, not this log.
- **Pre-16 edge window fields.** 414 edges carry `window_minutes` from
  before per-window telemetry began; treat them as inferred, never as
  verification of a series.

## 7. Scope input for the follow-on build (not a design)

The build that consumes this measurement can assume, as verified scope
input: per-window series exist from `2026-10-16T05:34:58Z` for openrouter
(single balance window), antigravity (two labels x two minute-spans, plus a
third `Weekly` label of unknown pool since `2026-10-20T01:35:42Z`), and the
muse-code/metamuse-coder pair (Weekly continuous across the rename subject
to the proof gap in section 6; Session with a 38-hour hole). The consumer
is read-side over the existing append-only logs: no re-collection is needed
or possible (the past has no more detail than what is recorded). It must
dedupe exact-double entries, key by at least `(label, window_minutes)`, and
carry `resets_at` in the identity for antigravity pools. Nothing in this
section chooses a storage layout, API, or presentation; those decisions
belong to the build.

## 8. The A/B headline-latch question is superseded

With per-window series there is no shared scalar to latch: the 47-to-96,
11-to-99, and 31-to-2-to-31 jumps that motivated the headline-latch debate
are shown in section 5 to be cross-window headline artifacts, each legible
in its own window's series. That finding is the basis on which `OQ-HL1` in
[`host-layout-and-quota-pipeline.md`](../reference/host-layout-and-quota-pipeline.md)
(the open latch decision at lines 345, 821, and 836) should be closed.
Closing it belongs with the follow-on build, which will present per-window
series directly; this commit deliberately leaves that document unedited.
