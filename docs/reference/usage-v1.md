---
title: "Historical usage API v1"
date: 2026-11-16
status: accepted
stage: CURRENT
next: "Maintain emitted-wire regression coverage; verify host coverage separately"
tags: [interface, usage]
summary: "Read-only token and list-price cost totals, answered from the usage ledger."
---

# Historical usage API v1

`GET /api/usage` returns version 1 JSON behind the same Host/Origin/GET guards as
activity. The answer is computed from the usage ledger: `ledger.sqlite` in the state
directory, which stores one fact per model response and prices each metered response
once at Bedrock list prices. Subscription responses are counted in tokens and kept
apart from that price; those sent to GitHub Copilot also carry an estimate at
Copilot's published rates (see [billing channels](#billing-channels)). [Usage ledger v1](ledger-v1.md) documents the ledger's own HTTP
and CLI interface; this page documents the older, coarser shape that the Usage tab
and `tokenbadger activity report` read.

A request reads no history file and starts no collection. The ledger's collector
runs in the background inside `serve`; the request reads the ledger's stored
per-minute totals and reuses the previous answer until the ledger changes or the
minute rolls over. Activity SSE remains separate; historical records never
establish agent liveness.

The code that produces this shape is the ledger projection, in
`internal/ledger/project`; its design is in
[public usage projection](sqlite-usage-ledger.md#public-usage-projection).

## What is counted

Only histories the ledger collector reads are counted: the Claude Code and Pi
histories of registered workspaces, and the configured native history roots.
Producer workspace, CWD and project labels do not select filesystem roots. Which
files are read, and how a file that is behind or in error is reported, is in
[usage ledger v1](ledger-v1.md).

`serve` no longer opens, creates or updates `usage.sqlite`, the older index. An
existing `usage.sqlite` is left where it is.

## Response shape

Top-level fields:

| Field | Meaning |
| :--- | :--- |
| `version` | Integer 1 |
| `mode` | `live`, or explicitly synthetic `demo` |
| `status` | `ready`; `updating` while any ledger file is behind (windows are still present); `unavailable` when the ledger cannot be read |
| `generatedAt` | UTC time of this answer, or null when `unavailable` |
| `timezone` | The zone the windows are computed in: the profile's zone |
| `coverageComplete` | Always false: observed records are not invoice or client coverage |
| `coverageNote`, `pricingScope` | Fixed safe explanations, not raw source messages |
| `undatedEvents` | Responses with no usable timestamp; absent from dated totals |
| `diagnostics` | Fixed code/count entries, without raw paths or errors |
| `windows` | Null when `unavailable`; otherwise `today`, `lastHour`, `monthToDate`, `allTime` |
| `daily` | One window per local day of the current month, oldest first |
| `cache` | The state of the ledger's files (see below) |

Window bounds:

| Window | Start | End |
| :--- | :--- | :--- |
| `today` | Local midnight in the zone | The minute boundary after now, so the current minute counts |
| `lastHour` | 60 minutes before the end | Same |
| `monthToDate` | Local midnight on the first of the month | Same |
| `allTime` | The Unix epoch | Same |

Each window contains `start`, `end`, optional `date`, `observed`, `pricing`,
`subscription`, and `byModel`, `byAgent`, `byWorkspace` arrays. Each group has safe
`key`/`name` labels plus the same observation, pricing and subscription shape.

### Billing channels

A *billing channel* (a term coined in the
[SQLite usage ledger reference](sqlite-usage-ledger.md#terms)) says how a response is paid
for, as far as its record shows. `metered` responses are priced at Bedrock list
rates. `subscription` responses are responses the harness recorded as going to a
provider other than Bedrock: Claude Code responses with no Bedrock evidence, usually
billed through a Claude subscription, and pi responses whose recorded provider is not
`amazon-bedrock`, such as `github-copilot`. The product counts them in tokens and
keeps them out of `pricing`. GitHub Copilot bills by token, so a response sent to it
is also priced at Copilot's published rates, and that estimate is reported only in
`subscription`. A pi response that recorded no provider is metered. A response sent
with a direct API key has the same record, so it is classed `subscription` too.

`observed` and `pricing` describe **metered** responses only. `subscription` has
the `observed` shape, describes subscription responses only, and adds the GitHub
Copilot estimate:

| Field | Meaning |
| :--- | :--- |
| `subscription.knownCostUSD` | Exact decimal cost of the Copilot responses priced at Copilot's published rates. Never part of `pricing.knownCostUSD`. |
| `subscription.costUSD` | Equal to `knownCostUSD` when no Copilot response is unpriced and no file is behind or in error. Otherwise `null`. |
| `subscription.pricedEvents` | Copilot responses priced at Copilot's rates. |
| `subscription.unpricedEvents` | Copilot responses with no Copilot rate. |

Other subscription responses are in neither count. A subscription response never
adds to `pricing.unpricedEvents` or `pricing.reasons` and never makes
`pricing.costUSD` null. When a window or group has no subscription responses,
`subscription.events` is `0`, its token components are `0`, a known zero, and its
cost is `"0"`. The service that answered before the ledger omits `subscription`; a
client treats a missing one as "not reported", not as zero.

A window's `subscription` with three responses: a Claude Code subscription
response, and two Copilot responses, one of them for a model Copilot lists no rate
for:

```json
"subscription": {
  "events": 3,
  "tokens": { "input": 3000, "output": 300, "cacheRead": 0, "cacheWrite": 0 },
  "missing": { "input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0 },
  "writes": {},
  "knownCostUSD": "0.003",
  "costUSD": null,
  "pricedEvents": 1,
  "unpricedEvents": 1
}
```

`observed` contains the response count (`events`), token components (`input`,
`output`, `cacheRead`, `cacheWrite`), the matching `missing` counts, and `writes`,
which splits cache-write tokens by duration.

| Field | Meaning |
| :--- | :--- |
| `observed.tokens.*` | `null` only when every response in the group lacks that counter. Otherwise the sum of the responses that recorded it. No observed value is null, never a measured zero. |
| `observed.missing.*` | The number of responses with that counter unknown. A known partial sum accompanies a missing count. |
| `observed.writes` | Cache-write tokens by duration: `5m`, `1h`, or `unknown` when the duration was not recorded. Duration buckets are not extra tokens. |

`pricing` contains `currency` (`USD`), `listEstimate: true`, the exact decimal
string `knownCostUSD`, the nullable decimal string `costUSD`, `partial`, the priced
and unpriced response counts, and allowlisted reason counts.

| Field | Meaning |
| :--- | :--- |
| `pricing.knownCostUSD` | Cost of the priced responses only. |
| `pricing.costUSD` | Equal to `knownCostUSD` when no response is unpriced and no file is behind or in error. Otherwise `null` and `partial` is `true`. Missing is never zero. |
| `pricing.reasons` | Why responses are unpriced, by allowlisted code (for example `model-not-in-catalog`). Any other code is counted under the diagnostic `history-pricing-reason-unknown`. |
| `pricingScope` | `Bedrock list-price estimates for metered responses, including those with no recorded provider; never an invoice. Subscription responses, which the harness recorded as not going to Bedrock, are counted in tokens and reported separately; those sent to GitHub Copilot are estimated at Copilot's published rates there, never in this price.` |
| `excludedEvents`, `zeroUsageEvents` | Always `0`; no metered provider is excluded from pricing. Subscription responses are not counted here; they are in `subscription`. |
| `clientCost`, `independentEvidence` | Not present. |

A response with no recorded route is priced at the `global` route and counted under
`ledger-route-assumed`; the price may be off if the real route costs differently
(see [pricing, billing channels, and fast advance](sqlite-usage-ledger.md#pricing-billing-channels-and-fast-advance)).

Group labels:

| Group | Key |
| :--- | :--- |
| `byModel` | The model identifier. One that is not a bounded technical string is shown as `(unknown)`. |
| `byAgent` | `pi` or `claude`; any other harness is `(unknown)`. |
| `byWorkspace` | The workspace's absolute path. A label that is not an absolute path is shown as `(unknown)`. |

Groups beyond 128 per dimension merge into `(unknown)` without losing totals, and
the merged responses count under `history-group-limit`.

`cache` describes the ledger's files, under the field names the older index used.
`phase` repeats `status`. `complete` is `false` and `stale` is `true` while any file
is behind or in error. `lastSuccessAt` and `updatedAt` give the last ledger commit.
`filesCompleted`, `filesPending` and `bytesCommitted` count progress.

`diagnostics` codes:

| Code | Counts |
| :--- | :--- |
| `ledger-files-error`, `ledger-files-gone` | Files in error, and files that disappeared (in `cache.diagnostics`) |
| `ledger-bytes-behind` | Bytes not yet read (in `cache.diagnostics`) |
| `ledger-non-terminal` | Responses, of either billing channel, whose last record was not a final one |
| `ledger-unknown-counter` | Responses, of either billing channel, with a token counter missing |
| `ledger-route-assumed` | Responses priced at the assumed `global` route |
| `ledger-duration-inferred` | Responses whose cache-write duration was inferred |
| `ledger-provider-unknown` | Metered responses with no recorded provider |
| `history-undated` | Responses with no usable timestamp |
| `history-dated-outside-windows` | Dated responses outside every window |
| `history-group-limit` | Responses merged into `(unknown)` by the group cap |

## Empty, failure and privacy semantics

A ready, truly empty result has four empty windows, null token components, missing
counts of 0 and cost strings of 0, within its explicitly incomplete observed scope.
It means no retained usage, not free operation.

When the ledger cannot be read, the answer is still HTTP 200 with the v1 shape:
`status` is `unavailable`, `windows` and `generatedAt` are null, and `diagnostics`
holds one entry. That entry's code is the ledger's own reason (for example
`ledger-not-created` before the first collection has created the file), or
`usage-projection-failed` when the ledger opened but the totals could not be
computed. An unavailable answer is never an empty success.

`serve --demo` answers with a fixed synthetic sample labeled `mode: demo`. It
opens no ledger, no `usage.sqlite`, and no history root.

No prompts or transcripts, arbitrary CWD or project labels, tool data, request,
session or event IDs, raw filenames, error text or metadata dumps enter the
response. Harness attribution names only Pi and Claude; unknown or freeform
identities remain unknown. Model identifiers are bounded technical strings.

The public API does not promise complete recorder capture, attribution, effective
prices, retries, other clients or host mappings. See [QA](../qa.md),
[architecture](../design/architecture.md) and the [pack limitations](../../pack/README.md).
