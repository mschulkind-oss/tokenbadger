---
title: "Usage ledger v1: HTTP and CLI reference"
date: 2026-11-16
status: accepted
stage: CURRENT
tags: [interface, usage, ledger]
summary: "Read-only questions about coordinator and worker cost, answered from the ledger's rollups, with coverage in every answer."
---

# Usage ledger v1: HTTP and CLI reference

**Status:** Written 2026-11-16 against the code that first wired the ledger into
`serve`. The reasoning behind the shape is in the
[SQLite usage ledger reference](sqlite-usage-ledger.md); this page does not repeat it.

The usage ledger is one SQLite file, `ledger.sqlite`, in the profile's state
directory. A collector tails approved coding-agent history files into it, stores
one fact per model response, prices each fact once, and keeps per-minute and
per-run rollups, so every question below is a sum over small tables. **Ledger
v1** is the read interface to it: five HTTP routes and seven CLI subcommands
that return the same answers.

The ledger measures recorded usage. It is not a control surface: no route starts,
stops or changes anything. A query never causes a source file to be read; it
reports what the collector has already committed. Quiet is not stopped, and a
missing value is never zero. Every answer is a list-price estimate, not an
invoice.

**Reads with:** [usage v1](usage-v1.md) (the older public usage projection),
[activity v1](activity-v1.md) (current-state observations, unrelated to cost).

## Terms

Each term is defined here, on this page. The ones marked _(coined here)_ were
coined for this project in the [ledger reference's terms list](sqlite-usage-ledger.md#terms);
the rest are ordinary words used in one fixed sense.

- **Session** is one conversation in one coding-agent harness (Claude Code or
  pi), identified by the harness's own session id. It has one main thread and
  zero or more subagent threads.
- **Run** _(coined here)_ is one agent's sequence of model responses inside one
  session: the main thread, or one subagent. A run is not a process. It says
  nothing about whether anything is still executing.
- **Coordinator** _(coined here)_ is a session's main run, when at least one
  subagent run is linked to it. In the owner's strategy it is the top-tier model
  that directs cheaper workers. The label is structural. It is not a judgment
  about how well the session delegates.
- **Worker** _(coined here)_ is a subagent run: an agent the coordinator
  launched. Not a headless or separately started agent (see unlinked session).
- **Response** is one model API response, identified by the harness's own id.
  It is the unit of usage and of cost.
- **Cutoff** is the start of the range a session answer uses: an explicit
  `from`, or the instant the main run first responded on the `sinceModel`
  model. With neither, there is no cutoff and the range is the whole session.
- **New worker** is a worker whose first response is at or after the cutoff.
  **Continuing worker** is a worker whose first response is before the cutoff
  and that has responses in range; only its in-range usage is summed. A worker
  with no responses in range has scope `outside` and adds to no total.
- **Requested model** is what the launch asked for: an alias such as `sonnet`
  and optionally an effort, read from the launching tool call or the sidecar
  file. **Resolved model** is the wire model id the launch result reports.
  **Observed model** is the model recorded on the responses themselves. They can
  differ, and the ledger reports all three rather than choosing one.
- **Token classes** are the six counters kept per response: `input`, `output`,
  `cacheRead`, and three cache-write counters, `cacheWrite5m` and `cacheWrite1h`
  (by cache lifetime) and `cacheWriteUnsplit` (a write whose lifetime the
  source did not record).
- **Pico-dollar** is one trillionth of a US dollar. Each response is priced once
  as an integer count of pico-dollars, so sums are exact. The wire carries
  money as decimal USD strings, never as floats.
- **Catalog revision** names the embedded price catalog that priced a fact. When
  the binary's catalog changes, facts whose price provably cannot differ move to
  the new revision at once, and the collector re-prices the rest in batches. Status
  reports `mixedPrices` until it finishes
  ([fast advance](sqlite-usage-ledger.md#pricing-billing-channels-and-fast-advance)).
- **Billing channel** *(coined in the
  [SQLite usage ledger reference](sqlite-usage-ledger.md#terms))* is how a response is
  paid for, as far as its record shows. `metered` responses are priced at Bedrock
  list rates. `subscription` responses are responses the harness recorded as going
  to a provider other than Bedrock: Claude Code responses with no Bedrock evidence,
  and pi responses whose recorded provider is not `amazon-bedrock` (such as
  `github-copilot`). They are counted in tokens and kept out of every metered figure.
  GitHub Copilot bills by token, so a response sent to it is also priced at
  Copilot's published rates, and that cost is reported only in the `subscription`
  object. A pi response that recorded no provider is metered. A response sent with a direct API key is also
  classed `subscription`, because its record looks the same.
- **Background fact**, **held record**, **legacy response** and **unlinked worker
  run** *(coined in the
  [provider requests and auxiliary usage logs](sqlite-usage-ledger.md#provider-requests-and-auxiliary-usage-logs))*:
  a background fact is a Claude Code cloud-usage record that no transcript response
  names, counted as its own response. A legacy response is a transcript response that
  never named its request id. A held record is a record written within ten minutes
  after an unpaired legacy response of its session and model that the match rule could not pair
  with exactly one of them; it is counted but adds no usage, because it may repeat one
  of them. An unlinked worker run holds a
  session's background facts whose `query_source` names an agent: worker calls with no
  worker transcript and no link to the coordinator.
- **Scenario** is the same recorded in-range metered tokens priced at a different
  model's list rates, as of the range end. Subscription responses are left out. It is arithmetic on recorded tokens,
  not a prediction of what that model would have used. It appears only in its
  own `scenario` object, always with its label, and is never added to observed
  cost.
- **Coverage** is the block in every answer saying what was read, what is behind,
  and what was skipped or unpriced and why.
- **Generation** is a counter that increases with every committed write to the
  ledger. Two answers with the same generation were computed from the same
  ledger contents. One committed write can carry the reads of several files, so
  the generation counts commits, not files or reads.
- **Unlinked session** is a main run in the same workspace that was active in
  the same window but has no recorded link to the coordinator, such as a
  headless or separately launched agent. It is never attributed to the
  coordinator and is listed outside its totals.

## Conventions

- Every instant is a UTC string with milliseconds, such as
  `2026-11-16T15:04:05.123Z`. Query parameters take RFC 3339.
- Every answer begins with the header fields in the first table below.
- `null` is used for "not recorded" or "not applicable". The per-field tables say
  which. A `null` cost is not zero (see [Reading an answer honestly](#reading-an-answer-honestly)).
- Ids (session, agent) appear in these local views. The older
  [usage v1](usage-v1.md) projection still omits them.

Header fields, present in every answer:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `version` | string | `ledger-v1` |
| `generation` | integer | Ledger generation the answer was computed from |
| `generatedAt` | instant | When the answer was computed |
| `listEstimate` | boolean | Always `true`: costs are list-price estimates |
| `range` | object | `from` and `to` instants (`null` for an open end) and `source`: `explicit`, `default`, `sinceModel`, `session` or `none` |
| `coverage` | object | The [coverage block](#the-coverage-block) |

### Usage object

Every sum of responses is a usage object, used by all the answers below. Its
tokens, cost and quality counts describe **metered** responses only. Subscription
responses are in its `subscription` object and nowhere else, so they never make a
metered cost `null`.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `responses` | integer | Metered response count |
| `tokens` | object | Sums of known counters: `input`, `output`, `cacheRead`, `cacheWrite5m`, `cacheWrite1h`, `cacheWriteUnsplit` |
| `knownCostUSD` | string | Cost of the priced responses only |
| `costUSD` | string or null | Equals `knownCostUSD` when `unpriced` is 0. `null` when any response is unpriced |
| `unpriced` | integer | Responses with no price, and why in coverage `unpricedReasons` |
| `nonTerminal` | integer | Responses that never showed a stop reason, so their output count may be a placeholder |
| `unknownCounter` | integer | Responses with at least one token counter absent from the source |
| `routeAssumed` | integer | Responses priced at the `global` route because no route was recorded |
| `durationInferred` | integer | Responses whose cache-write lifetime was assumed |
| `providerUnknown` | integer | Metered responses not shown to have gone through Bedrock but priced the same way |
| `subscription` | object | Subscription responses, as in the table below. All zero, with `costUSD` `"0"`, when there are none; it is always present |

The `subscription` object:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `responses` | integer | Subscription response count |
| `tokens` | object | The same six token classes, summed over subscription responses |
| `nonTerminal`, `unknownCounter` | integer | As in the usage object, for subscription responses |
| `knownCostUSD` | string | Cost of the GitHub Copilot responses priced at Copilot's published rates. Never part of the usage object's `knownCostUSD` |
| `costUSD` | string or null | Equals `knownCostUSD` when `unpriced` is 0. `null` when any GitHub Copilot response is unpriced |
| `priced` | integer | GitHub Copilot responses priced at Copilot's rates |
| `unpriced` | integer | GitHub Copilot responses with no Copilot rate, such as a model Copilot does not list. Not in the usage object's `unpriced` or in coverage `unpricedReasons` |

Other subscription responses (Claude Code with no Bedrock evidence, and pi
providers that do not bill by token) are in neither `priced` nor `unpriced`, so
`responses` can exceed their sum.

### The coverage block

Every answer carries one, for the workspaces the answer touched.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `workspaces` | array of strings | Workspaces the block covers |
| `filesBehind` | integer | History files with unread bytes |
| `bytesBehind` | integer | Unread bytes in those files |
| `filesError` | integer | Files that could not be read at the last attempt |
| `filesGone` | integer | Files whose path no longer exists. Their facts stay |
| `oldestUnreadModifiedAt` | instant or null | Oldest modification time among files with unread bytes. `null` when nothing is behind |
| `responses` | object | Response counts in range by concern: `nonTerminal`, `undated`, `unknownCounter`, `unpriced`, `routeAssumed`, `durationInferred`, `providerUnknown`, `subscription`, `modelInferred`. `nonTerminal`, `undated`, `unknownCounter` and `modelInferred` count both billing channels; `unpriced`, `routeAssumed`, `durationInferred` and `providerUnknown` count metered responses only, and `subscription` counts the rest. `undated` responses have no parseable timestamp and are left out of every time-range answer |
| `unpricedReasons` | object | Reason code to count. Reasons include `model-not-in-catalog`, `tier-not-in-catalog`, `missing-token-count` and `timestamp-unknown`; the price catalog code owns the full set |
| `statement` | string | Fixed text: "Headless and other-client usage may be absent. No answer claims complete coverage." |

## HTTP

All routes are `GET` under `/api/ledger/`, behind the same loopback, Host and
Origin guards as the rest of the API. Bodies are `application/json`. There is no
route that writes. Each request has a five-second deadline.

Parameters are optional unless stated. An unknown parameter, or one given twice,
is refused (400) rather than ignored. `from` is inclusive and `to` is exclusive.

### Errors

An error body is `{"error":"<code>"}` and carries no other text. Example:

```json
{ "error": "too-many-buckets" }
```

| Status | Codes | When |
| :--- | :--- | :--- |
| 400 | `unknown-parameter`, `repeated-parameter` | A parameter the route does not take, or given twice |
| 400 | `invalid-time` | `from` or `to` is not RFC 3339 |
| 400 | `invalid-range` | `from` is not before `to`, or `from` alone is not before now |
| 400 | `invalid-bucket`, `invalid-group`, `invalid-layout`, `invalid-columns`, `invalid-timezone`, `invalid-harness` | Bad enumerated value. `invalid-columns` is an unknown or repeated column name, or `columns` without `layout=columns`. `Local` and an empty `timezone` are refused. `invalid-group` also covers a repeated dimension and more than three |
| 400 | `too-many-buckets` | The range holds more than 400 buckets |
| 400 | `too-many-groups` | A series answer would hold more than 60,000 values (groups times buckets) |
| 400 | `invalid-session-id` | The id does not match `^[A-Za-z0-9._:-]{1,128}$` |
| 400 | `harness-required` | The session id exists under both harnesses and `harness` was not given |
| 400 | `since-model-not-observed` | The main run never observed the `sinceModel` model |
| 400 | `reprice-model-not-in-catalog` | The `repriceAs` model has no catalog price |
| 404 | `session-not-found` | No such session |
| 404 | `not-found` | Any other path under `/api/ledger/`, including an id containing `/` |
| 503 | `ledger-unavailable`, `ledger-not-created`, `ledger-state-unsafe`, `ledger-schema-newer`, `ledger-foreign-file`, `ledger-migration-failed`, `catalog-load-failed` | The ledger could not be opened. Activity and quota routes keep working. A reader also answers `ledger-migration-failed` for a ledger on an older schema until the writer has migrated it ([provider requests and auxiliary usage logs](sqlite-usage-ledger.md#provider-requests-and-auxiliary-usage-logs)). See [failure and degraded states](sqlite-usage-ledger.md#failure-and-degraded-states) |
| 500 | `ledger-read-failed` | Any other read failure. The underlying error text is never returned |

A 503 means the ledger is not available. It does not mean there is no usage.

### GET /api/ledger/status

No parameters. Where the collector is, how far behind it is, and what the
ledger skipped.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| header fields | | As above. `range.source` is `none` |
| `collector` | object | `present` (boolean). `reason`: `collector-elsewhere` or `not-observable` when not present, else `null`. `phase`: `reading`, `idle`, `repricing` or `error`, `null` when not present. `watch`: `on` or `off`, `null` when not present. `errorCode`: set when `phase` is `error` |
| `lastCommitAt` | instant or null | Last committed write. `null` before the first commit |
| `files` | object | Counts of tracked files by state: `behind`, `current`, `error`, `gone` |
| `bytesBehind` | integer | Unread bytes across behind files |
| `catalog` | object | `revision`; `repriceRemaining` (facts still on an older revision); `mixedPrices` (true while that count is above 0) |
| `skips` | object | Lines not counted as responses: `synthetic`, `apiError`, `malformed`, `oversize`, and for usage logs `incomplete` (a record lacking a field the merge needs) and `otherRecord` (a record type the reader ignores) |
| `crossRunDuplicates` | integer | Responses claimed by two runs and counted once |
| `requests` | object | Claude Code provider requests: `recorded` (cloud-usage records read), `twinned` (records whose transcript response was also read, by request id or by the legacy match rule), `background` (records counted as their own facts), `unlinkedWorker` (of background, worker calls on an unlinked worker run), `unmatched` (held records: counted, no usage) and `ambiguous` (of unmatched, those that fit more than one legacy response), `idConflict` (requests a second transcript response also named; folded into the first only), `tokenMismatch` and `channelMismatch` (twinned requests whose record and transcript disagree on counters or on Bedrock evidence; the transcript wins except for a non-terminal transcript's counters) |
| `dirsCapped` | integer | Directories the last full scan listed in part because they held more than 20,000 entries; files past the cap are not read |

`collector.present` is false when the server did not start a collector (another
process holds the writer lock) or when the answer comes from the CLI, which does
not observe a live collector.

```json
{
  "version": "ledger-v1",
  "generation": 4182,
  "generatedAt": "2026-11-16T15:04:05.123Z",
  "listEstimate": true,
  "range": { "from": null, "to": null, "source": "none" },
  "coverage": { "...": "see the coverage block" },
  "collector": {
    "present": true,
    "reason": null,
    "phase": "reading",
    "watch": "on",
    "errorCode": null
  },
  "lastCommitAt": "2026-11-16T15:04:04.900Z",
  "files": { "behind": 2, "current": 120, "error": 0, "gone": 3 },
  "bytesBehind": 1048576,
  "catalog": {
    "revision": "aws-list-2026-11-16-v1",
    "repriceRemaining": 0,
    "mixedPrices": false
  },
  "skips": { "synthetic": 0, "apiError": 1, "malformed": 0, "oversize": 0, "incomplete": 0, "otherRecord": 3 },
  "crossRunDuplicates": 0,
  "requests": { "recorded": 12, "twinned": 10, "background": 2, "tokenMismatch": 1, "channelMismatch": 0,
                "unmatched": 3, "ambiguous": 1, "idConflict": 0, "unlinkedWorker": 1 },
  "dirsCapped": 0
}
```

### GET /api/ledger/coordinators

Sessions that have at least one linked worker and any response in range, newest
last response first.

| Parameter | Form | Default |
| :--- | :--- | :--- |
| `from`, `to` | RFC 3339 | The 24 hours ending now. With only `from`, the range runs from it to now; with only `to`, it is the 24 hours before it |
| `workspace` | exact workspace label | All workspaces |

| Field | Type | Meaning |
| :--- | :--- | :--- |
| header fields | | `range.source` is `default` or `explicit` |
| `workspace` | string or null | The filter, `null` when none |
| `truncated` | boolean | True when more than 1000 sessions matched and the list was cut |
| `sessions` | array | One row per session, below |

Session row:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `sessionId` | string | The harness's session id |
| `harness` | string | `claude` or `pi` |
| `workspace` | string | Workspace label |
| `firstResponseAt`, `lastResponseAt` | instant or null | Earliest and latest in-range response |
| `coordinator` | usage object plus `models` | In-range usage of the main run; `models` is the sorted list of observed models |
| `workers` | usage object plus `models` | Summed in-range usage of all its workers |
| `workerCount` | integer | Linked workers |
| `unlinkedWorkerCalls` | object | In-range usage of the session's unlinked worker run; in neither side's sums |
| `flags` | object | Run count for each flag code; all four keys are always present. See [flags](#run-flags) |

Trimmed example (the `workers` object has the same shape as `coordinator`):

```json
{
  "workspace": null,
  "truncated": false,
  "sessions": [
    {
      "sessionId": "0f3c9a52-1d2e-4b7a-9c11-5e6f7a8b9c0d",
      "harness": "claude",
      "workspace": "/home/user/code/alpha",
      "firstResponseAt": "2026-11-16T09:00:01.000Z",
      "lastResponseAt": "2026-11-16T14:59:58.250Z",
      "coordinator": {
        "responses": 412,
        "tokens": { "input": 9120, "output": 210400, "cacheRead": 48200000,
                    "cacheWrite5m": 1900000, "cacheWrite1h": 0,
                    "cacheWriteUnsplit": 0 },
        "knownCostUSD": "38.4512",
        "costUSD": "38.4512",
        "unpriced": 0, "nonTerminal": 1, "unknownCounter": 0,
        "routeAssumed": 0, "durationInferred": 0, "providerUnknown": 0,
        "subscription": { "responses": 37,
                          "tokens": { "input": 1200, "output": 3400,
                                      "cacheRead": 250000, "cacheWrite5m": 8000,
                                      "cacheWrite1h": 0, "cacheWriteUnsplit": 0 },
                          "nonTerminal": 0, "unknownCounter": 0,
                          "knownCostUSD": "0.0213", "costUSD": null,
                          "priced": 2, "unpriced": 1 },
        "models": ["claude-fable-5-2"]
      },
      "workers": { "...": "same shape", "models": ["claude-haiku-5-5", "claude-sonnet-5-5"] },
      "workerCount": 4,
      "unlinkedWorkerCalls": { "...": "usage", "responses": 0 },
      "flags": { "older-than-catalog": 0, "request-not-recorded": 0,
                 "resolved-differs-from-observed": 1,
                 "several-observed-models": 0 }
    }
  ]
}
```

### GET /api/ledger/sessions/{sessionId}

One session in detail. The route is `sessions` (plural) followed by the id.

| Parameter | Form | Default |
| :--- | :--- | :--- |
| `harness` | `claude` or `pi` | Either; required only when the id exists under both |
| `from`, `to` | RFC 3339 | The whole session (`range.source` is `session`) |
| `sinceModel` | an observed model id | None. When given and `from` is not, the cutoff is the main run's first response on that model (`range.source` is `sinceModel`). An explicit `from` wins |
| `repriceAs` | a catalog model id | None. Adds the labeled `scenario` object |

| Field | Type | Meaning |
| :--- | :--- | :--- |
| header fields | | |
| `sessionId`, `harness`, `workspace` | string | Identity of the session |
| `sinceModel` | string or null | The `sinceModel` parameter, `null` when not given |
| `segments` | array | Each maximal stretch of consecutive main-run responses on one observed model: `model`, `start`, `end`, `responses` (both billing channels, since the stretch is about the model), `subscriptionResponses` (how many of those are subscription), `knownCostUSD`, `costUSD` (metered responses only; null when any of them is unpriced). This is how a model switch is found |
| `runs` | array | The coordinator first, then workers by first response. See the run table |
| `totals` | object | Usage objects `coordinator`, `newWorkers`, `continuingWorkers` and `sum` (the three added) |
| `launchesWithoutUsage` | array | Launches with no observed child usage yet: `at`, `requestedAlias`, `agentType`. A launch is not evidence of cost, and not evidence of none |
| `scenario` | object or null | `null` unless `repriceAs` was given. See below |
| `concurrentUnlinked` | array | [Unlinked sessions](#terms) active in the same workspace and window: `sessionId`, `harness`, `firstResponseAt`, `lastResponseAt`, `inRange` (usage). Outside every total above |
| `unlinkedWorkerCalls` | object | In-range usage of the session's [unlinked worker run](#terms). Outside every total above |

Run row:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `role` | string | `coordinator` or `worker` |
| `sessionId` | string | The run's session id. For pi workers this differs from the session's |
| `agentId` | string or null | Harness agent id. `null` for the main thread |
| `parentAgentId` | string or null | Agent id of the launching run; `null` when the parent is the main thread or unknown |
| `agentType` | string or null | Subagent type, such as `general-purpose`. `null` if not recorded |
| `depth` | integer or null | Nesting depth. `null` if not recorded |
| `linkEvidence` | string or null | How the link was established: `launch-record`, `path` or `session-header`. `null` for the coordinator |
| `requestedAlias` | string or null | Requested model alias. `null` means not recorded, which is different from "none requested" |
| `requestedEffort` | string or null | Requested effort, same reading |
| `resolvedModel` | string or null | Resolved wire model id; `null` when no launch result was found |
| `observedModels` | array of strings | Models recorded on the run's responses |
| `firstResponseAt`, `lastResponseAt` | instant or null | Over the whole run, not only the range |
| `scope` | string | `coordinator`, `new`, `continuing` or `outside` (no responses in range) |
| `inRange`, `beforeRange` | usage object | Usage inside the range, and before it |
| `flags` | array of strings | Sorted subset of the [run flags](#run-flags) |

Scenario object, present only when `repriceAs` was given:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `label` | string | Fixed text: "Scenario: the recorded in-range metered tokens priced at this model's list rates as of the range end; subscription responses are excluded. Arithmetic on recorded tokens, not a prediction of what this model would have consumed." |
| `model` | string | The model the tokens were priced as |
| `at` | instant | The pricing instant: the range end, else the session's last response |
| `knownCostUSD`, `costUSD` | string, string or null | As in a usage object |
| `unpriced`, `unpricedReasons` | integer, object | As in a usage object and coverage |
| `subscriptionExcluded` | integer | Subscription responses in range, left out of the scenario |

Trimmed example of the parts that carry the coordinator-versus-worker
comparison (usage objects shortened to their cost fields):

```json
{
  "range": { "from": "2026-11-16T11:20:00.500Z", "to": null, "source": "sinceModel" },
  "sessionId": "0f3c9a52-1d2e-4b7a-9c11-5e6f7a8b9c0d",
  "harness": "claude",
  "workspace": "/home/user/code/alpha",
  "sinceModel": "claude-fable-5-2",
  "segments": [
    { "model": "claude-opus-5-5", "start": "2026-11-16T09:00:01.000Z",
      "end": "2026-11-16T11:19:40.000Z", "responses": 120,
      "subscriptionResponses": 0, "knownCostUSD": "11.02", "costUSD": "11.02" },
    { "model": "claude-fable-5-2", "start": "2026-11-16T11:20:00.500Z",
      "end": "2026-11-16T14:59:58.250Z", "responses": 310,
      "subscriptionResponses": 18, "knownCostUSD": "27.4312", "costUSD": "27.4312" }
  ],
  "runs": [
    { "role": "worker", "agentId": "a91f04c2", "agentType": "general-purpose",
      "depth": 1, "linkEvidence": "launch-record",
      "requestedAlias": "sonnet", "requestedEffort": null,
      "resolvedModel": "global.anthropic.claude-sonnet-4-5-20250929-v1:0",
      "observedModels": ["claude-sonnet-4-5-20250929"],
      "scope": "new", "flags": ["older-than-catalog"],
      "inRange": { "responses": 40, "knownCostUSD": "3.2", "costUSD": "3.2" } }
  ],
  "launchesWithoutUsage": [
    { "at": "2026-11-16T14:59:00.000Z", "requestedAlias": "haiku",
      "agentType": "Explore" }
  ],
  "scenario": {
    "label": "Scenario: the recorded in-range metered tokens priced at this model's list rates as of the range end; subscription responses are excluded. Arithmetic on recorded tokens, not a prediction of what this model would have consumed.",
    "model": "claude-sonnet-5-5",
    "at": "2026-11-16T14:59:58.250Z",
    "knownCostUSD": "9.8", "costUSD": "9.8",
    "unpriced": 0, "unpricedReasons": {}, "subscriptionExcluded": 18
  },
  "concurrentUnlinked": [
    { "sessionId": "7a1b2c3d-0000-4000-8000-000000000001", "harness": "claude",
      "firstResponseAt": "2026-11-16T12:00:00.000Z",
      "lastResponseAt": "2026-11-16T13:00:00.000Z",
      "inRange": { "responses": 18, "knownCostUSD": "1.5", "costUSD": "1.5" } }
  ],
  "unlinkedWorkerCalls": { "responses": 2, "knownCostUSD": "0.0042", "costUSD": "0.0042" }
}
```

#### Run flags

A flag marks a run for a human to look at. It is not an error.

| Flag | Meaning |
| :--- | :--- |
| `resolved-differs-from-observed` | The launch resolved to one model and the responses record another |
| `older-than-catalog` | The catalog has a newer model of the same family than the one observed, such as an alias that resolved to Sonnet 4.5 while Sonnet 5.5 is cataloged |
| `several-observed-models` | The run recorded more than one model. Expected for a coordinator that switched models |
| `request-not-recorded` | No launch record or sidecar was found, so the requested alias is unknown |

### GET /api/ledger/series

Sums bucketed over time and grouped, for charts and for a status display that
runs the [`series` command](#command-line) on a timer.

| Parameter | Form | Default |
| :--- | :--- | :--- |
| `from`, `to` | RFC 3339 | The 24 hours ending now, with the same single-end rule as `coordinators`. Both ends are aligned outward to bucket starts in the chosen zone |
| `bucket` | `minute`, `5min`, `15min`, `hour` or `day` | `hour` |
| `timezone` | IANA zone name | The profile's time zone, else `America/New_York` |
| `groupBy` | One to three of `model`, `workspace`, `role`, `harness` and `channel`, comma-separated, such as `model,channel`; or `none` for one total | `model` |
| `workspace` | exact workspace label | All workspaces |
| `model`, `harness`, `role`, `channel` | exact value of that dimension | No filter |
| `layout` | `objects` or `columns` | `objects` |
| `columns` | With `layout=columns`, the counters to return, comma-separated, such as `knownCostUSD,unpriced` | All of them |

A range of more than 400 buckets is refused (`too-many-buckets`), so one answer
reaches back 400 minutes at `minute`, 33 hours at `5min`, 100 hours at `15min`,
16 days at `hour` and 400 days at `day`. An answer of more than 60,000 values
(groups times buckets) is refused (`too-many-groups`). Day buckets follow the
zone's calendar days, so a daylight-saving day is 23 or 25 hours long. Shorter
buckets start on the clock's whole minutes, fives and quarters.

A workspace is a project: one workspace directory is one project, and work in a
worktree inside that directory is counted under it. There is no separate project
identity, so a chart by project groups by `workspace`. A response from a
directory that is not a registered workspace is labeled with the name of its
history folder, such as `--home-user--`.

With `groupBy=none` the answer has exactly one group, whose `keys` is empty and
whose `key` is `""`. It is present even when nothing was counted, and it equals
the sum of the groups any other grouping of the same query returns.

A filter keeps the responses whose dimension has exactly that value, and filters
combine. The `model` filter takes `(unknown)` for responses with no recorded
model, and the `channel` filter takes the channel keys below. An empty filter is
no filter, and a value nothing has gives an answer with no groups (or zeros under
`groupBy=none`), not a refusal. The answer names the filters it applied in
`filters`. The `coverage` block is about the workspaces read and ignores the
other filters.

The `channel` dimension is the billing channel, split by provider. Its keys are
`metered`, `subscription` for a subscription response that named no provider
(Claude Code on a Claude plan), and `subscription:` followed by the provider for
one that did, such as `subscription:github-copilot`. The other four dimensions
are read from the per-minute rollup. The rollup does not keep the provider, so a
series that groups or filters by `channel` sums the responses themselves and
costs more to answer over a long range.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| header fields | | |
| `bucket`, `timezone`, `groupBy`, `layout` | string | The values used |
| `lastCommitAt` | instant or null | When the collector last wrote to the ledger, the same value `status` reports; null for a ledger never written. It moves only when the collector finds something new, so an old value means either a stopped collector or a quiet machine. It is not a statement that every response before it was read: `coverage` says what is still unread |
| `filters` | object | The filters applied, by dimension name. Absent when there were none |
| `range.requested` | object | The `from` and `to` the query named, before they were widened to whole buckets; null for an end the query left out. `range.from` and `range.to` are the bounds the answer covers |
| `buckets` | array | Half-open intervals `start` and `end`, UTC, in order. A bucket that ends after `generatedAt` also has `state`, with the value `open`. No other state is ever reported |
| `groups` | array | Sorted by `keys`. Each has `keys`, one value per `groupBy` dimension in order, and `key`, those values joined by ` \| `. A response with no recorded model has model key `(unknown)`. In the `objects` layout each group has `values`, a usage object per bucket, aligned by index with `buckets`. In the `columns` layout it has `columns` instead |

The last bucket of a range that reaches the present is still filling: it is the
one whose `end` is after `generatedAt`, and it carries `"state": "open"`. A
bucket with no `state` is past, not final. No bucket is ever final, because a
response is counted when its file is read, which can be long after it was made
(a session synced from another machine, a file the collector was behind on). The
late-correction pair among the [fixtures](ledger-v1-fixtures/README.md) shows an
old bucket changing.

The `columns` layout is the compact form for drawing: one array per counter,
each aligned by index with `buckets`. A counter that is zero in every bucket of
a group is left out, and a reader treats a missing counter as all zeros. A usage
object is about 500 bytes for each bucket of each group, empty or not, and the
same bucket takes 10 to 40 bytes here, which matters to a reader with an output
limit. It drops the quality counters (`nonTerminal`,
`unknownCounter`, `routeAssumed`, `durationInferred`, `providerUnknown`) and
gives `knownCostUSD` without the nullable `costUSD`, so a reader that needs to
know whether a cost is complete reads the matching `unpriced` counter.

With `columns`, each group carries only the named counters, still leaving out
one that is zero throughout; the values are the same as in the full answer. The
[capabilities](#get-apiledgercapabilities) answer lists the column names.

| Column | Counts |
| :--- | :--- |
| `responses`, `input`, `output`, `cacheRead` | Metered responses and their tokens |
| `cacheWrite` | Metered cache-write tokens, the three cache-write counters added together |
| `knownCostUSD`, `unpriced` | Metered cost as decimal USD strings, and the metered responses with no price |
| `subscriptionResponses`, `subscriptionInput`, `subscriptionOutput`, `subscriptionCacheRead`, `subscriptionCacheWrite` | The same counts for subscription responses |
| `subscriptionKnownCostUSD`, `subscriptionUnpriced` | Cost at the provider's published rates for a provider that bills by token (GitHub Copilot), and its responses with no price. A Claude plan response has no cost here |
| `subscriptionFiveHourPercent`, `subscriptionWeeklyPercent` | Estimated percent of the Claude plan's five-hour and weekly quota bars that the bucket's Claude Code subscription responses consumed. Numbers, rounded to four decimal places |
| `subscriptionFiveHourUnweighted`, `subscriptionWeeklyUnweighted` | The Claude Code subscription responses the estimate leaves out, because their model has no fitted weight for that bar |
| `subscriptionPlanListUSD`, `subscriptionPlanUnpriced` | The Claude Code subscription responses priced at their model's list API rates, as decimal USD strings: what the same tokens would have cost metered, priced the way the [quota estimate](#estimated-quota-percent) prices them. A replacement-cost estimate, not a charge; the plan bills nothing per response, and these dollars are in no other cost column. `subscriptionPlanUnpriced` counts the plan responses left out because their model has no list rates |
| `billedCostUSD`, `billedUnpriced` | What was charged across both channels: `knownCostUSD` plus `subscriptionKnownCostUSD`, so metered cost and the cost of a provider that bills by token (GitHub Copilot), with no Claude plan response in it. `billedUnpriced` is `unpriced` plus `subscriptionUnpriced`. Use it for "what did today cost", where the metered column alone leaves out Copilot |

#### Estimated quota percent

A Claude plan has no price per response. What it has is two quota bars, a
five-hour one and a weekly one, that the provider reports as a percentage used.
The two percent columns say how much of each bar the usage in a bucket is
estimated to have taken, so plan usage can be charted in the unit its limit is in.

The estimate for one response is its **API-equivalent dollars** (its recorded
tokens at the model's list rates, a term from the
[pricing index research](../research/pricing-index.md#what-the-index-is)) times a
**quota weight** *(coined here)*: the percent of a bar that one such dollar of
that model consumes. The research calls the same number points per dollar and
[fits it](../research/pricing-index.md#the-subscription-path) from the owner's
own quota readings against the ledger; the provider publishes none. The weights are a file in the build
(`internal/ledger/quotaweights/weights.json`), written by the fit tool, so they
are as current as the build and no more.

Read the columns with these limits:

- **It counts Claude Code subscription responses only.** Metered responses and
  responses sent to another provider do not move these bars and add nothing. A
  Claude Code response sent with a direct API key is also classed `subscription`
  and would be counted here by mistake.
- **It is what the usage added, not where the bar stands.** A column adds up
  across buckets and groups. The bar itself also resets, and other clients on the
  same account move it; neither is in the ledger.
- **It is a share of the bars of the plan the fit was measured on.** The answer
  says which in `quotaWeights.seatPriceUSDPerMonth`.
- **A model with no weight is left out, not counted as free.** Its responses are
  in the matching `Unweighted` column.

In the `columns` layout the answer carries the weights it used:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `quotaWeights.generated` | string | When the fit was run, RFC 3339 |
| `quotaWeights.fittedFrom`, `quotaWeights.fittedThrough` | string or null | The first and last quota reading the fit used |
| `quotaWeights.seatPriceUSDPerMonth` | number | The plan the readings came from |
| `quotaWeights.percentPerUSD` | object | By model: `fiveHour` and `weekly`, the percent of each bar one API-equivalent dollar consumes; null where the fit identified no weight |

Checked on the host ledger for 2026-11-19 08:00 to 2026-11-20 12:00 Eastern: the
weekly estimate added up to 50.5 points and the provider's bar read 49, and the
two stayed within 3 points at every hour between. That range is inside the
readings the weights were fitted on, so it shows the fit describes its own data,
not that it predicts.

```json
{
  "range": { "from": "2026-11-16T05:00:00.000Z", "to": "2026-11-16T07:00:00.000Z",
             "source": "explicit" },
  "bucket": "hour", "timezone": "America/New_York", "groupBy": "model", "layout": "objects",
  "buckets": [
    { "start": "2026-11-16T05:00:00.000Z", "end": "2026-11-16T06:00:00.000Z" },
    { "start": "2026-11-16T06:00:00.000Z", "end": "2026-11-16T07:00:00.000Z" }
  ],
  "groups": [
    { "key": "claude-fable-5-2", "keys": ["claude-fable-5-2"],
      "values": [ { "...": "usage object" }, { "...": "usage object" } ] },
    { "key": "(unknown)", "keys": ["(unknown)"],
      "values": [ { "...": "usage object" }, { "...": "usage object" } ] }
  ]
}
```

The same two hours with `groupBy=model,channel&layout=columns`:

```json
{
  "bucket": "hour", "timezone": "America/New_York", "groupBy": "model,channel", "layout": "columns",
  "buckets": [ { "...": "as above" }, { "...": "as above" } ],
  "groups": [
    { "key": "claude-fable-5-2 | metered", "keys": ["claude-fable-5-2", "metered"],
      "columns": { "responses": [12, 0], "input": [900, 0], "output": [4100, 0],
                   "cacheRead": [250000, 0], "knownCostUSD": ["0.2212", "0"] } },
    { "key": "gemini-4-carbon | subscription:github-copilot",
      "keys": ["gemini-4-carbon", "subscription:github-copilot"],
      "columns": { "subscriptionResponses": [0, 31], "subscriptionOutput": [0, 9000],
                   "subscriptionKnownCostUSD": ["0", "0.09"] } }
  ]
}
```

### GET /api/ledger/capabilities

What the series endpoint of this build accepts and what its columns mean, for a
reader that wants to check compatibility without reading this page. It takes no
parameters, reads no ledger and describes the contract only, never the data.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `version` | string | `ledger-v1` |
| `series.layouts`, `series.buckets`, `series.dimensions`, `series.filters` | arrays | The accepted values of `layout`, `bucket` and `groupBy`, and the filter parameters |
| `series.groupNone` | string | The `groupBy` value for one total |
| `series.limits` | object | `buckets`, `values` and `groupDimensions`: the refusal limits |
| `series.columnsOmitAllZero` | boolean | True: a column that is zero in every bucket is left out |
| `series.decimal` | object | Money strings are plain decimals (`format`) with at most `maxFractionDigits` fraction digits, which is 12 because money is counted in pico-dollars |
| `series.columns` | object | By column name: `unit` (`count`, `tokens`, `USD` or `percent`), `quantity`, `channel` (`metered`, `subscription`, or `billed` for the two `billed` columns, which add the metered channel and the subscription providers that bill by token), `estimate` (true for a cost and for an estimated quota percent) and, for an estimate, `completenessColumn`, the counter of responses the estimate leaves out |

`quantity` is always `interval_total`: the amount that accrued within the bucket,
which adds up across buckets. The whole answer is among the
[fixtures](ledger-v1-fixtures/capabilities.json).

### GET /api/ledger/coverage

Coverage alone, with no usage sums.

| Parameter | Form | Default |
| :--- | :--- | :--- |
| `from`, `to` | RFC 3339 | All time (open ends; `range.source` is `none`) |
| `workspace` | exact workspace label | All workspaces |

| Field | Type | Meaning |
| :--- | :--- | :--- |
| header fields | | `coverage` covers all requested workspaces together |
| `byWorkspace` | array | `workspace` and its own `coverage` block, one entry per workspace |

```json
{
  "range": { "from": null, "to": null, "source": "none" },
  "coverage": { "...": "all requested workspaces together" },
  "byWorkspace": [
    { "workspace": "/home/user/code/alpha", "coverage": { "...": "one workspace" } }
  ]
}
```

## CLI

`tokenbadger ledger <command> [flags]`. The CLI opens the ledger read-only and
calls the same query code as the HTTP routes, so `--format json` prints the same
body for the same query. Flags may come before or after the session id.

Common flags:

| Flag | Default | Meaning |
| :--- | :--- | :--- |
| `--profile` | The default profile path | Profile whose state directory holds the ledger |
| `--format` | `table` | `table` or `json` |
| `--timeout` | `10s` (`0` for `sync`) | Deadline for the command. `0` means none |

| Command | Flags | Default range | Output |
| :--- | :--- | :--- | :--- |
| `status` | none | none | Key/value lines for generation, collector, phase, watch, file states, bytes behind, last commit, catalog, reprice remaining, skips, cross-run duplicates, requests, dirs capped, subscription responses in coverage |
| `sync` | none | none | Runs the collector once, in the foreground, until nothing is behind. One line `generation <before> -> <after>  files <n>  bytes <n>  facts <n>`. JSON keys `generationBefore`, `generationAfter`, `filesRead`, `bytesRead`, `factsChanged`, `behind` |
| `verify` | none | none | Recomputes both rollups from the facts. Prints `ok generation <n> minute rows <n> run rows <n>`, or a table `TABLE KEY COLUMN STORED RECOMPUTED` of differences. A `requests` difference names a request id and, as its column, the broken rule: `fact-missing`, `held-with-fact`, `fact-not-background`, `fact-twinned-twice`, `background-near-legacy-response` or `named-fact-unmarked`. JSON keys `generation`, `ok`, `minuteRows`, `runRows`, `differences` (at most 100; `stored` is `null` for a missing row) |
| `coordinators` | `--from`, `--to`, `--workspace` | Last 24 hours | One row per session: `SESSION HARNESS WORKSPACE FIRST LAST WORKERS COORD_COST WORKER_COST TOTAL_COST COORD_MODELS WORKER_MODELS FLAGS` |
| `session <id>` | `--harness`, `--from`, `--to`, `--since-model`, `--reprice-as` | Whole session | Sections `RANGE`, `SEGMENTS`, `RUNS`, `TOTALS`, `LAUNCHES WITHOUT USAGE`, `SCENARIO` (only with `--reprice-as`, label line first), `CONCURRENT UNLINKED`, `COVERAGE` |
| `series` | `--from`, `--to`, `--bucket`, `--timezone`, `--group-by`, `--workspace`, `--model`, `--harness`, `--role`, `--channel`, `--layout` and `--columns` (JSON only) | Last 24 hours | One row per bucket and group: `BUCKET_START GROUP RESPONSES INPUT OUTPUT CACHE_READ CACHE_WRITE COST` |
| `coverage` | `--from`, `--to`, `--workspace` | All time | A key/value block per workspace |
| `capabilities` | none | | The accepted values and limits, then one row per column: `COLUMN UNIT CHANNEL ESTIMATE COMPLETENESS`. Reads no profile and no ledger |

The query flags mean what the HTTP parameters of the same name mean, with
`--since-model`, `--reprice-as` and `--group-by` for `sinceModel`, `repriceAs`
and `groupBy`. A flag left empty is the same as the parameter being absent. An
unknown flag, a bad value or a refused query is a usage failure (exit 2), and the
query is checked before the ledger is opened.

A status display that draws from the ledger runs `series` as a subprocess and
reads its JSON. These three cover a live rate, a day by project and a month by
model; each exits 0 with one JSON object on standard output:

```sh
# The last two hours in five-minute steps, by model and billing channel.
tokenbadger ledger series --format json --layout columns \
  --bucket 5min --group-by model,channel --from "$(date -u -d '2 hours ago' +%FT%TZ)"
# The last 24 hours by hour and project (the default range).
tokenbadger ledger series --format json --layout columns --group-by workspace
# The last 30 days by day and billing channel.
tokenbadger ledger series --format json --layout columns \
  --bucket day --group-by channel --from "$(date -u -d '30 days ago' +%FT%TZ)"
```

Claude plan usage as an estimated share of the weekly quota bar, by model and hour:

```sh
tokenbadger ledger series --format json --layout columns --group-by model \
  --channel subscription --columns subscriptionWeeklyPercent,subscriptionWeeklyUnweighted
```

Everything charged today, metered and Copilot together, in 15-minute buckets:

```sh
tokenbadger ledger series --format json --layout columns --bucket 15min \
  --group-by none --columns billedCostUSD,billedUnpriced \
  --from "$(date +%FT00:00:00%:z)" --timezone America/New_York
```

One total with no grouping, here metered spend by minute for the last three hours:

```sh
tokenbadger ledger series --format json --layout columns --bucket minute \
  --group-by none --channel metered --from "$(date -u -d '3 hours ago' +%FT%TZ)"
```

Synthetic answers for testing a reader are in the
[series fixtures](ledger-v1-fixtures/README.md).

The command opens the ledger read-only beside the running server, so it never
waits on the writer lock, and a figure is as fresh as the server's last collection
pass (the `coverage` block says how far behind it is).

Table conventions:

- A cost prints as `costUSD`, or as `<knownCostUSD>+ (<n> unpriced)` when it is
  `null`. The `+` means "at least this much".
- `CACHE_WRITE` is `cacheWrite5m + cacheWrite1h + cacheWriteUnsplit`.
- Times print as `2006-01-02 15:04:05` in the profile's time zone, except in
  `series`, where bucket starts print in the series' own zone. Null prints `-`.
- Every table ends with the coverage statement and a line saying the costs are a
  list-price estimate of metered responses, that subscription responses are counted
  in tokens, and that a GitHub Copilot response's cost there is at Copilot's
  published rates, never in `COST`.
- Subscription columns print `-` at zero, else `<n> resp <tokens> tok`. When any of
  them went to GitHub Copilot, ` cost <cost>` follows, printed as a cost above.
- `coordinators` adds `truncated: more than 1000 sessions` when cut.

`sync` takes the writer lock, which the running server holds for its lifetime. It
refuses with exit 4 while `serve` runs, so run it only when the server is stopped.
If it finishes its pass with files still behind, it prints its line and exits 1.

### Exit codes

| Exit | Meaning |
| :--- | :--- |
| 0 | Success. For `verify`, no difference found |
| 1 | Runtime failure: the ledger could not be opened or read (the code is in the message), the profile could not be loaded, or `sync` stopped with files still behind |
| 2 | Bad arguments or flags, a refused query (any 400 code above), or a missing session (404) |
| 3 | `verify` found differences between the rollups and the facts |
| 4 | `sync` refused: another process holds the writer lock. Message: `ledger sync: the collector is already running (another process holds the writer lock)` |

## Reading an answer honestly

The ledger records what history files said. These rules say what a client may and
may not conclude.

**Cost.**

- `costUSD: null` means at least one response in that sum has no price. It is
  not zero and not free. Show `knownCostUSD` only as a floor, labeled so (`+`),
  with `unpriced` beside it. Never add a null cost as 0.
- A subscription response is not counted in the metered `unpriced`, and it is not
  free. Read its `subscription` object for responses and tokens. Only GitHub
  Copilot responses have a cost there, and the same `costUSD: null` rule applies to
  it. Never add the subscription cost into the metered cost: the metered cost is a
  Bedrock list-price estimate, compared against the AWS bill.
- `unpriced` counts metered responses; the reasons are in coverage `unpricedReasons`. A
  model missing from the catalog is the common one, and it hides real spend.
- Any cost may change after a catalog change. While `catalog.mixedPrices` is
  true, an answer mixes old and new prices.
- Compare two answers by `generation`: the same generation means the same
  ledger contents.

**Counts that qualify a number.** None of these is an error. Each says how much
to trust the figure beside it.

| Field | Read it as |
| :--- | :--- |
| `nonTerminal` | Responses with no stop reason yet or ever. They are still streaming or never finished, and their `output` count may be a placeholder. Not evidence that a run ended |
| `unknownCounter` | Some token counter was absent from the source. It is stored as unknown, not 0, so the response is unpriced with `missing-token-count`, while its known counters still add to token totals |
| `routeAssumed` | No route evidence was on the line, so the response was priced at the `global` route. The price may be off if the real route costs differently |
| `durationInferred` | A cache write had no recorded lifetime. A Pi response was priced at one hour where the rate offers it; any other at the catalog's only duration, else the shortest. |
| `providerUnknown` | A metered response, in practice a pi response with no provider recorded, that nothing shows went through Bedrock. It was priced as if it did. Treat as a list-price guess |
| `undated` (coverage) | Counted in the run's all-time totals but in no time-range answer, so range sums can be lower than run totals |
| `modelInferred` (coverage) | A pi response that recorded no model, in practice a compaction or branch summary row. It is attributed to the model named by the nearest earlier row in its own session file that named one: a reply that recorded a model, or a record of the user switching models. It takes that row's provider, and so its billing channel, unless it recorded a provider itself. It is priced, or classed `subscription`, as that model would be. Pi records no model on these rows, but the call runs on the session's selected model. A response with no earlier row naming a model stays unpriced with `model-not-in-catalog` and is not counted here |

**Coverage reasons.**

- `behind` (`filesBehind`, `bytesBehind`, `oldestUnreadModifiedAt`): there is
  history the collector has not read. Totals are low by an unknown amount. The
  collector reads recently modified files first.
- `filesError`: a file could not be read. Its unread part is missing until the
  next full scan succeeds. A large count that appears at once means a whole history
  directory stopped resolving, for example a jail layout the collector does not
  know: the directory is still there as a symbolic link, but its target is missing
  or outside the workspace. Usage written there since is not in the ledger.
- `filesGone`: the file was deleted by the harness. Facts already read are kept.
  Usage in transcripts deleted before they were read is not in the ledger.
- The fixed `statement` always applies: headless and other-client usage may be
  absent. No answer claims complete coverage.

**What a client must not infer.**

- That a run, a worker or a session has ended or is idle. There is no such state.
  A file is `current` until it grows. Elapsed quiet time is not a signal.
- That a coordinator has no workers, or that a launch cost nothing, because none
  is listed. A launch with no child file yet appears in `launchesWithoutUsage`;
  a child whose parent link is not recorded appears as an unlinked session or
  not at all.
- That a missing value is zero. `null` and an absent session both mean "not
  recorded here".
- That an `unlinked` session belongs to, or does not belong to, the coordinator.
  Its cost is shown beside the tree, never in it.
- That the `scenario` figure is what a different model would have cost. It prices
  the recorded tokens only; a different model would have behaved differently.
  Do not add it to, or subtract it from, observed cost.
- That a list-price estimate is a bill. These figures are not reconciled against
  any invoice. See [usage v1](usage-v1.md) for the older projection's limits.
- That an empty list means no usage. Check `coverage` first: an empty ledger, a
  ledger still catching up and a range with no activity look alike in the sums
  and differ in coverage and `status`.
- That requested, resolved and observed models agree. Compare them, and use the
  `resolved-differs-from-observed` flag.

## Not covered

From the [boundaries and non-goals list](sqlite-usage-ledger.md#boundaries-and-non-goals):

- **pi requested model and effort per launch.** They are in pi's launch artifact
  files, which name the parent session but not the child session. The join is
  exact but not built, so a pi worker's `requestedAlias` and `requestedEffort` are
  `null`, and `request-not-recorded` applies.
- **pi `subagent-artifacts`.** The directory is not read because its
  transcripts repeat responses the child sessions already hold. Pi's recap,
  auto-mode and work-control calls are read since schema 3; see
  [provider requests and auxiliary usage logs](sqlite-usage-ledger.md#provider-requests-and-auxiliary-usage-logs).
- **Headless and other-client calls** that leave neither a history file nor a
  Claude Code cloud-usage record.
- **Judging coordination quality.** The ledger measures usage by role. Whether a
  coordinator delegates well is a human reading.
- **Invoice reconciliation.** The offline billing tool keeps that job; see the
  [offline billing backtest reference](offline-billing-backtest.md).
- **Harnesses beyond Claude Code and pi.**
- **Usage from before the ledger started** whose transcripts are already gone.
  The older usage index is not imported; the ledger starts empty and reads what
  is on disk. See [OQ-L3](sqlite-usage-ledger.md#settled-decisions) in the ledger reference's settled decisions.
- **Host deployment.**

## Where it lives

| Component | Lives in |
| :--- | :--- |
| Wire types and query rules, shared by HTTP and CLI | `internal/ledger/wire` |
| HTTP routes and error mapping | `internal/server` (`ledger.go`) |
| CLI subcommands and tables | `cmd/tokenbadger` (`ledger.go`, `ledger_table.go`) |
| Store, rollups, readers | `internal/ledger` |
| Collector | `internal/ledger/collect` |
| Prices and catalog | `internal/ledger/price` |
| Synthetic example answers | `frontend/src/testdata/ledger-*.json` |

## Current values

Perishable settings, as of `c4a697c`. The prose above says what each is for.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Series bucket limit | 400 | `wire.MaxBuckets` |
| Series value limit | 60,000 | `wire.MaxCells` |
| Default range | 24 hours ending now | `internal/ledger/wire` (`params.go`) |
| Series fallback zone | `America/New_York` | `internal/ledger/wire` (`params.go`) |
| Coordinator list cap | 1000 sessions | `internal/ledger` readers |
| HTTP request deadline | 5 seconds | `internal/server` (`ledger.go`) |
| CLI default timeout | 10 seconds, none for `sync` | `cmd/tokenbadger` (`ledger.go`) |
| Session id pattern | `^[A-Za-z0-9._:-]{1,128}$` | `internal/ledger/wire` (`params.go`) |
| Verify difference cap | 100 | `ledger.Verify` |
