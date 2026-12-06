---
title: "Matt's Pricing Index: one workload priced on every model"
author: Matthew Schulkind
date: 2026-11-18
status: draft
next: "Re-run the tool after the weekly reset of 2026-11-19 13:00 UTC, once Fable has been used on the subscription again, and replace the listing."
tags: [research, pricing, quota, claude, models]
summary: "For the owner's recorded workload, Opus 5.5 through the Claude subscription indexes at 0.07 and Fable 5.2 at 0.26, against 2.00 for Sol 6.1 at list price. The Opus figure is solid; the Fable figure rests on four days."
---

# Matt's Pricing Index: one workload priced on every model

**Verdict, 2026-11-18.** For the workload the owner actually ran in the two weeks to
2026-11-19 00:00 UTC, a fully used $100-a-month Claude subscription is the cheapest way
to run a large model by a wide margin: Opus 5.5 indexes at **0.068** and Fable 5.2 at
**0.256**, against **2.00** for Sol 6.1 at list price. The index holds only up to the
weekly allowance, which covers about 14% of this workload's volume.

The numbers come from [`tools/pricing_index.py`](../../tools/pricing_index.py), which
reads the usage ledger and the quota journal and prints every table below. Nothing
here was measured by hand.

## What the index is

**Matt's Pricing Index** (MPI) is a term the owner coined on 2026-11-18. It answers one
question: what would my workload cost on this model, on a scale where the model I use as
a yardstick is 2?

- The **workload shape** is the recorded token mix over a range: uncached input, cache
  read, cache write and output tokens, summed over every model and harness in the
  [usage ledger](../reference/ledger-v1.md).
- The **reference** is GPT-6.1 Sol at list price, the "$2 per million input tokens"
  price level. It is index **2**.
- A model whose rates make the same shape cost half as much is index 1; a quarter as
  much is 0.5.

$$
\text{MPI}(m) = 2 \times \frac{\text{cost of the shape at } m\text{'s rates}}{\text{cost of the shape at Sol 6.1's rates}}
$$

A model reached through the Claude subscription has no per-token price, so its index
takes one more step. Assume the weekly allowance is fully used every week:

$$
\text{MPI}_{\text{subscription}}(m) = \text{MPI}(m) \times \frac{\text{weekly seat price}}{\text{API-equivalent dollars a full week buys on } m}
$$

**API-equivalent dollars** means recorded token counts priced at the model's list API
rates. It is a replacement-cost measure, not a bill. The denominator is fitted from the
owner's own usage; see [the subscription path](#the-subscription-path).

## The listing

Sorted by index, cheapest first. It holds every model in the owner's Pi selector lists
(the Bedrock work profile and the Copilot menu, see [sources](#sources)), the four
Claude models reachable through the subscription in Claude Code, and two Copilot models
the owner asked to see that are not in the Pi menu: MAI Code 2 and MAI Code 2 Flash.

| Index | Model | Basis | Selectable in | Cost of the workload | 5-95% range |
| ---: | :--- | :--- | :--- | ---: | :--- |
| 0.008 | Haiku 5.5 | Claude subscription | Claude Code | $39 | 0 to 0.015, not identified |
| 0.06 | MAI Code 2 Flash | List price | Copilot, not in the Pi menu | $314 | |
| 0.068 | Opus 5.5 | Claude subscription | Claude Code | $338 | 0.065 to 0.070 |
| 0.070 | Sonnet 5.5 | Claude subscription | Claude Code | $351 | 0.042 to 0.111 |
| 0.13 | Haiku 5.5 | List price | Bedrock and Copilot | $672 | |
| 0.13 | Luna 6 | List price | Bedrock and Copilot | $672 | |
| 0.256 | Fable 5.2 | Claude subscription | Claude Code | $1,280 | 0.201 to 0.298 |
| 0.46 | MAI Code 2 | List price | Copilot, not in the Pi menu | $2,278 | |
| 0.94 | Flash 3.8 | List price | Copilot | $4,708 | |
| 1.00 | Terra 6.1 | List price | Bedrock and Copilot | $4,997 | |
| 1.37 | Hydrogen 4 | List price | Copilot | $6,834 | |
| 1.82 | Argon 4 | List price | Copilot | $9,112 | |
| 1.82 | Carbon 4 | List price | Copilot | $9,112 | |
| 1.82 | Kimi K3.1, flex tier | List price | Bedrock | $9,112 | |
| 2.00 | Sol 6.1 | List price | Bedrock and Copilot | $9,994 | |
| 2.00 | Sol 6.2 | List price | Bedrock | $9,994 | |
| 2.00 | Sonnet 5.5 | List price | Bedrock and Copilot | $9,994 | |
| 2.74 | Neon 4 | List price | Copilot | $13,668 | |
| 2.99 | GLM 5.3 | List price | Bedrock | $14,924 | |
| 3.65 | Carbon 4, from 2026-12-01 | List price | Copilot | $18,224 | |
| 4.00 | Kimi K3.1 | List price | Bedrock | $19,988 | |
| 4.00 | Opus 5.5 | List price | Bedrock and Copilot | $19,988 | |
| 6.62 | Fable 5.2 | List price | Bedrock | $33,091 | |
| 8.00 | Astra 6.2 | List price | Bedrock and Copilot | $39,976 | |

How to read it:

- **Cost of the workload** is the two-week shape below, in dollars, on that row's basis.
- **The range** is a bootstrap range on the subscription rows: the fit is repeated on
  500 resamplings of the intervals and the 5th and 95th percentiles are shown. It
  measures how much the fit moves with the data it has, not whether the model is right.
- **Opus on the subscription is solid; Fable is provisional; Sonnet is weak; Haiku is
  not identified.** The fit's range for Haiku runs slightly below zero, which would mean
  using Haiku gives quota back. It cannot, so the listing shows the range from zero and
  marks the row. The row says only that Haiku is cheap, not how cheap.
- **Copilot rows are what Copilot charges.** Since 2026-06-01 Copilot bills by token at
  each model's published rate, drawn first from the plan's included monthly credits and
  then charged at the same rates
  ([GitHub's billing reference](https://docs.github.com/copilot/concepts/billing/usage-based-billing-for-organizations-and-enterprises)).
  A model selectable in both Bedrock and Copilot has the same rates in both.
- **MAI Code 2 and MAI Code 2 Flash are the cheapest per-token rows.** Both are
  promotional rates until 2027-05-17 and then double, to 0.91 and 0.13. Neither has
  been run on the owner's work, so nothing here says what they can do.
- **Carbon 4 doubles on 2026-12-01.** Its current Copilot rate is promotional. The
  listing carries both rows: 1.82 now, 3.65 from December.
- **Same rates, same index.** Sonnet 5.5 has Sol's rates in every token class, Opus 5.5
  is exactly double and Terra 6.1 exactly half. Argon 4 and Carbon 4 match Sol except
  that they charge no premium for cache writes, which is why they land at 1.82.
- **Fable 5.2 is 6.62, not 8.** Its input, output and cache-write rates are four times
  Sol's, but its cache-read rate is only twice Sol's, and this workload is mostly cache
  reads.

## The workload shape

Range: 2026-11-05 00:00 UTC to 2026-11-19 00:00 UTC, every model, both harnesses
(Claude Code and Pi), metered and subscription responses together.

| Token class | Tokens | Per output token |
| :--- | ---: | ---: |
| Uncached input | 144,975,863 | 0.78 |
| Cache read | 34,422,402,590 | 185.80 |
| Cache write | 1,763,639,214 | 9.52 |
| Output | 185,265,123 | 1.00 |

Each model prices the cache-write class at its short-lived write rate: five minutes for
Claude, thirty minutes for GPT. A model with no write premium prices those tokens as
input.

## The subscription path

The provider reports quota as percentages on two bars: a **five-hour bar** and a
**weekly bar**. One percentage point on a bar is a **quota point**. The quota recorder
journals both bars every fifteen minutes, and the usage ledger counts subscription
tokens per model per minute, so the two can be joined.

The fit takes each pair of consecutive readings, the points the bar gained between them,
and the API-equivalent dollars each Claude model's subscription responses used in the
same interval. It then finds, by least squares with no intercept, the points per dollar
for each model. Journal range: 2026-10-11 to 2026-11-19.

| Bar | Model | Dollars in fit | Points per dollar | 5-95% range | Dollars per full bar |
| :--- | :--- | ---: | ---: | :--- | ---: |
| Weekly | Opus 5.5 | 4,945 | 0.073 | 0.071 to 0.076 | 1,363 |
| Weekly | Fable 5.2 | 141 | 0.168 | 0.132 to 0.195 | 597 |
| Weekly | Sonnet 5.5 | 162 | 0.152 | 0.092 to 0.241 | 657 |
| Weekly | Haiku 5.5 | 31 | 0.253 | -0.042 to 0.490 | 396 |
| Five-hour | Opus 5.5 | 4,585 | 0.441 | 0.432 to 0.451 | 227 |
| Five-hour | Fable 5.2 | 129 | 1.161 | 1.050 to 1.285 | 86 |
| Five-hour | Sonnet 5.5 | 144 | 0.975 | 0.673 to 1.505 | 103 |
| Five-hour | Haiku 5.5 | 29 | 1.140 | -0.703 to 2.202 | 88 |

The weekly fit used 701 intervals and the five-hour fit 670. The index uses the weekly
bar, because the weekly allowance is what a fully used subscription runs out of.

### What the fit says

- **A full week on Opus buys about $1,363 of API-equivalent work.** At $100 a month the
  seat costs $23.08 a week, so each list dollar of Opus costs 1.7 cents.
- **Fable draws 2.3 times (weekly) to 2.6 times (five-hour) as much quota as Opus per
  API-equivalent dollar.** Both bars agree, and they are separate counters.
- **Part of that gap is Fable's cheap cache reads at list price, not the subscription.**
  Fable's cache-read rate equals Opus's while its other rates are double. If the quota
  meter weights Fable cache reads at double Opus's like every other class, the gap
  narrows to about 1.7 times. The rest is unexplained.
- **A full week is about six five-hour bars** (1,363 / 227).

### What limits it

- **The Fable allowance is capped at half the week.** The provider reports a separate
  Fable bar whose allowance is 50% of the weekly one. Fable's 0.256 assumes the other
  half of the week goes to other models. Running only Fable doubles it to about 0.51.
- **The index is a price, not a capacity.** This workload on Opus is about $9,994 of
  list-price work a week; a full subscription week covers $1,363 of it.
- **Fable rests on four days.** All Fable subscription usage in the journal falls on
  2026-11-13 to 2026-11-16, about $141 of it.
- **Haiku is priced at its base rate.** The ledger's per-minute totals cannot tell which
  Haiku prompts crossed 100,000 tokens, where the rate is five times higher. Its dollars
  are understated and its points per dollar overstated by an unknown amount.
- **Usage the ledger cannot see inflates every coefficient.** Browser chats and other
  machines on the same account move the bars without appearing as dollars.
- **Quota is assumed to track API-equivalent dollars.** The fit measures that on
  subscription traffic that is mostly cache reads; a different token mix could be
  weighted differently.

### Resets do not fool the fit

An interval is left out when the percentage fell, when the reported reset time moved by
more than two minutes, when either reading is at 99% or above, or when the readings are
more than two hours apart.

That matters because resets are not always on schedule. On 2026-11-14 between 16:32 and
16:47 UTC the weekly bar fell from 98% to 2% while its reset time stayed at 2026-11-19
13:00 UTC. That week the account received nearly two allowances. The index assumes one
a week, so a bonus reset makes the subscription cheaper than stated; one has been seen
in five weeks.

## How this compares with other people's measurements

Checked 2026-11-19 by web search. Three people have published the same kind of
estimate: API-equivalent dollars set against the reported quota percentage.

| Who and when | Plan and model | Their weekly figure | Scaled to this plan | Ours |
| :--- | :--- | ---: | ---: | ---: |
| Theo Browne, 2026-08-11 to 2026-11-09 | Ultra ($200), Opus 5.5 | $14,662 a month, which is $3,410 a week | $1,705 | $1,363 |
| Theo Browne, same data | Ultra, Fable 5.2 only (the half-week cap) | $3,021 a month, which is $703 a week | $351 | $299 |
| Abhishek Ray, 2026-04 | Max 20x ($200), Opus 4.6 | $1,378 median (middle half $1,189 to $1,644) | $689 | $1,363 |
| Alex Dobrushskiy, 2026-02 | Max 5x ($100), Opus 4.6 | $523, stated as a lower bound | $523 | $1,363 |

"Scaled to this plan" halves a $200-plan figure, because that plan's weekly allowance
is twice the $100 plan's: ten times Pro's against five times. The "20x" in the old plan
name described the five-hour limit only, which was four times the $100 plan's.
Anthropic's [pricing page](https://claude.com/pricing), read 2026-11-19, says so in
its own words: the $100 plan is "5x Pro usage every 5 hours and every week" and the
$200 plan is "10x Pro usage every week" with "No 5-hour limit". Dobrushskiy measured
the weekly ratio directly at 2.1. If the weekly ratio were four, the scaled figures
would be half of those shown: $852 and $176 for Theo Browne's two rows, which would
put ours 60% to 70% above his instead of 15% to 20% below.

The factor of two is the provider's statement and one outside measurement, not
something measured here: the quota journal holds only the owner's $100 seat. The
owner's experience is that the $200 plan gives more than twice the week. With no
five-hour limit that plan can spend its week in one stretch, where the $100 plan
waits out about six five-hour bars, so it can feel larger than its weekly allowance
is. A journal from a $200 seat would settle it.

- **The one current measurement agrees.** Theo Browne's figures are for the same models
  at the same list prices. Ours are 80% of his for Opus and 85% for Fable. His window
  includes five weeks when weekly limits were 50% above standard, not today's 25%,
  which pushes his figure up; how much of his calibration fell in those weeks is not
  stated.
- **The Fable weight matches closely.** His numbers put half an Opus month at $7,331
  against a Fable-only month at $3,021, so Fable draws 2.4 times as much quota as Opus
  per API-equivalent dollar. Ours is 2.3 on the weekly bar and 2.6 on the five-hour bar.
  He flags his Fable figure as early, as ours is.
- **The two older measurements are a half to a third of ours and are not comparable.**
  Both predate Opus 5.5 and price Opus 4.6, whose cache-read rate was two and a half
  times higher. Since then the five-hour limit was doubled (2026-05), the weekly limit
  was raised 25% (2026-09-14) and the five-hour limit was raised again with Opus 5.5
  (2026-09-22). Dobrushskiy also states his as a lower bound, because unmeasured use
  on the same account moved the bar.
- **The common claim that quota tracks API price does not hold for Fable.** A
  much-cited reading is that models are weighted by list price (five to three to one
  for the older Opus, Sonnet and Haiku). Ours and Theo Browne's Fable figures both
  contradict that for Fable. Nobody found has measured Sonnet 5.5 or Haiku 5.5.
- **One caution for our assumption.** Ray reports that the bar "barely moved" during
  sessions that were almost all cache reads. If cache reads are weighted below their
  list price, a workload with a different cache share would not get the dollars per
  week measured here.

## What was ruled out

- **Per-model weekly bars for Opus and Sonnet.** The provider's `seven_day_opus` and
  `seven_day_sonnet` fields were null in all 5,018 successful readings.
- **Reading the Fable weight off the Fable bar.** It has been recorded since 2026-11-17
  06:08 UTC, and every reading that carries a number shows the same one: 46%, which is
  23 points of the week. There
  is no change to fit against yet.
- **The earlier single-window estimate.** A fit on one five-hour window on 2026-10-08,
  recorded in the backplane repository's `docs/research/claude-quota-window.md`, gave
  $203 per five-hour bar and $1,229 per week for Opus. Five weeks of data put it at
  $227 and $1,363. That document's hint that Haiku draws several times Opus's quota per
  dollar is neither confirmed nor refuted here.

## Reproduce

```bash
python3 tools/pricing_index.py \
  --ledger "$STATE/ledger.sqlite" \
  --quota-dir "$STATE/quota" \
  --end 2026-11-19T00:00:00Z
```

`$STATE` is the running service's state directory, which holds `ledger.sqlite` and the
`quota` journal directory. `--days`
changes the length of the workload range and `--seat-price` the monthly price. Without
`--end` the range ends now, so the numbers move as usage accrues.

`--write-weights PATH` also writes the fitted points per dollar as JSON. The ledger
embeds that file,
[`internal/ledger/quotaweights/weights.json`](../../internal/ledger/quotaweights/weights.json),
and uses it to report Claude plan usage as an estimated percent of the two quota bars
([estimated quota percent](../reference/ledger-v1.md#estimated-quota-percent)). The file
in the repository was written on 2026-11-20 from readings through that day, so its
weights differ slightly from the table above, which stops at 2026-11-19. A weight the
fit does not identify is written as null. Rerun with the flag and commit the file to
refresh the weights; the running service picks them up at its next deploy.

Rates have one home. The model list,
[`tools/pricing_index_models.json`](../../tools/pricing_index_models.json), names a
[price catalog](../../engines/bedrock-spend/catalog.json) model for every model the
catalog holds, and the tool reads the rates from the catalog: the same record the ledger
prices with, built from the AWS price list and from rates taken off the bill. The model
list states rates only for models the catalog lacks, and the tool refuses an entry that
does both.

## Fast-moving — verify before building

| Fact | Value used | Checked |
| :--- | :--- | :--- |
| Seat price | $100 a month, the owner's figure | 2026-11-18 |
| Claude and GPT rates | The price catalog's global route, standard tier (AWS price list) | catalog dates, 2026-10-08 to 2026-11-16 |
| GLM 5.3 and Kimi K3.1 flex tier | The price catalog's entries taken from the bill; neither shows a cache-write charge, so writes are priced as input | billed 2026-11-10 to 2026-11-14 |
| Kimi K3.1 standard tier | Input and output from the bill ([billed rates](../../tools/bedrock_billed_rates.json)); cache read and write from models.dev, not yet seen on a bill | 2026-11-19 |
| Gemini and MAI rates (Argon 4, Carbon 4, Hydrogen 4, Neon 4, Flash 3.8, MAI Code 2, MAI Code 2 Flash) | Copilot's published per-token rates, which models.dev matches (Neon 4 read from models.dev only); these are not Bedrock models, so no AWS bill covers them | 2026-11-19 |
| Copilot promotions | Carbon 4 and Argon 4 until 2026-12-01, Flash 3.8 through 2026-12-31, MAI Code 2 and MAI Code 2 Flash until 2027-05-17. Carbon 4 then becomes $4 input, $0.20 cache read, $20 output; MAI Code 2 becomes $1, $0.05, $5 and its Flash $0.10, $0.01, $0.50. The later Argon 4 and Flash 3.8 rates were not read | 2026-11-19 |
| Bedrock selector list | 11 models in the dotfiles work profile, `tag-work/config/yolo-jail/config.d/work.toml` at `dcb76fe41` | 2026-11-18 |
| Copilot selector list | 12 models in the dotfiles pack `yolo-packs/copilot-models/pack.toml` at `90f68aa7b` | 2026-11-19 |
| Quota weights | Fitted above; the provider publishes none | journal to 2026-11-19 |

The dotfiles work profile carries Fable 5.2 at $10 input, $50 output, $0.25 cache read
and $12.50 cache write. The price catalog (AWS price list, checked 2026-11-16) and
models.dev both say $8, $40, $0.20 and $10. This document uses the latter.

## Sources

- [Usage ledger reference](../reference/ledger-v1.md): what the per-minute token totals
  and the subscription billing channel mean.
- [Quota backend](../quota/backend.md): what the journal records for each bar, including
  the Fable bar's share of the weekly allowance.
- [Price catalog](../../engines/bedrock-spend/catalog.json): the rates the ledger itself
  prices with.
- [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing):
  the per-token rates Copilot charges, and the promotional end dates.
- [models.dev](https://models.dev/api.json): rates for Kimi K3.1's standard-tier cache
  classes, which the catalog lacks, and a cross-check on the Copilot rates.
- [Theo Browne's Ultra valuation, as summarized by Rubén Domínguez Ibar](https://www.linkedin.com/posts/rubendominguezibar_a-200-claude-ultra-plan-is-worth-14662-activity-7525905313225633792-tnHc):
  the only other measurement on Opus 5.5 and Fable 5.2. Read as a summary; the original
  was not found.
- [The True Price of a Claude Max Weekly Limit](https://botfarm.run/blog/claude-max-true-price):
  Alex Dobrushskiy's dollars per weekly point on Max 5x and Max 20x, 2026-02.
- [I Tried to Reverse Engineer Claude Code's Usage Limits](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits):
  Abhishek Ray's per-window budgets from the rate-limit response headers, 2026-04.
- Backplane repository, `docs/research/claude-quota-window.md`: the 2026-10-08
  single-window fit this replaces.
