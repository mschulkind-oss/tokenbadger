---
title: "Usage as a ledger: every source file current on its own, every answer a rollup"
date: 2026-11-16
status: in-review
stage: DESIGN
next: "Rule OQ-L1 to OQ-L5; slices 1 and 2 are built on the leanings, and slice 3 (deleting the old ingestion) waits on OQ-L4"
depends-on: []
tags: [design, usage, ledger, coordinators]
summary: "Replace all-or-nothing usage indexing with a per-file tailing collector, a response-level fact table and incrementally maintained rollups, and add session-tree analysis of coordinators and their workers."
---

# Usage as a ledger: every source file current on its own, every answer a rollup

**Status:** 2026-11-16. Slices 1 and 2 are built at `42eeb28` on the leanings below:
the ledger, its collector inside `serve`, the ledger v1 routes and CLI, the
Coordinators tab, and `GET /api/usage` and `report` answered from the ledger. Slice 3,
deleting the old ingestion, is not started and waits on [OQ-L4](#OQ-L4). The five
questions are still open, so a ruling may send built work back. Billing channels
(schema 2) were added the same day on the owner's ruling, [D-L2](#decision-ledger). Schema 3
(2026-11-17) adds the auxiliary usage readers in [§3.5](#35-provider-requests-and-usage-logs):
Claude Code cloud-usage records, workflow subagents, and pi auto mode, recap, work-control,
nested-run and fork files. Schema 4 (2026-11-17) classes a pi response whose recorded
provider is not Bedrock as `subscription` and re-reads pi history to correct stored facts
([§3.3](#33-pricing-happens-once-at-merge)). Schema 5 (2026-11-17) gives a pi response that
recorded no model its session's [carried model](#terms) and re-reads pi history again. Schema 6
(2026-11-18) prices GitHub Copilot responses at Copilot's published rates, beside the
subscription tokens and apart from metered cost ([§3.3](#33-pricing-happens-once-at-merge)),
on the owner's approval, [D-L3](#decision-ledger). MEASURED: on one
workspace's real histories and a synthetic million responses, in
[usage ledger verification](../usage-ledger-qa.md); not on the host. Format evidence
was read from live Claude Code and pi histories on 2026-11-16
([§2](#2-what-the-sources-actually-record)).

> **In short.** Usage accounting stops being one index that is either complete or
> useless. Each transcript file carries its own cursor and is current on its own, each
> model response is one deduplicated fact, and every question the product answers,
> including "what did this coordinator and its workers cost since it switched models",
> is a sum over small rollups that the collector maintains as it reads.

**Why it matters.** The retained host index has been `initializing` since 2026-10-11
with 49 files complete and 369 pending, and its newest priced usage is from
2026-10-13 ([§1](#1-why-the-current-index-cannot-catch-up)). The owner is now running
an expensive coordinating model over cheaper workers in two repositories and cannot
see what that costs from this product at all.

**The shape.** A *collector* tails approved history files into a *ledger* (one SQLite
file); the ledger holds per-file cursors, response facts, run linkage and rollups; the
HTTP API, the CLI and the dashboard only ever read rollups and indexed facts.

**Cost.** The October index (`usage.sqlite`) stops being read by `serve`. Usage whose
transcripts are already gone from disk is not in the ledger unless it is imported
([OQ-L3](#OQ-L3)). The 17,000-line ingestion engine becomes dead weight to remove
([OQ-L4](#OQ-L4)).

**Start at [§3](#3-the-ledger-facts-that-merge-rollups-that-follow)** — the merge rule
that makes re-reading harmless. Everything else falls out of it.

**Needs your ruling:** [OQ-L1](#OQ-L1), [OQ-L2](#OQ-L2), [OQ-L3](#OQ-L3), [OQ-L4](#OQ-L4),
[OQ-L5](#OQ-L5).

**Reads with:** [`usage-ledger-plan.md`](usage-ledger-plan.md) (the implementation
plan's seed, completed by the planner), [`usage-v1.md`](../reference/usage-v1.md) (the
public projection this must keep serving), [`ledger-v1.md`](../reference/ledger-v1.md)
(the interface as built), [`usage-ledger-qa.md`](../usage-ledger-qa.md) (what was
verified), [`indexing-pipeline.md`](indexing-pipeline.md)
and [`delivery.md`](delivery.md) (the pipeline this replaces; their product rules carry
over in [§9](#9-rules-carried-over-unchanged)).

---

## Terms

- **Ledger** *(coined here)*: the single SQLite file `ledger.sqlite` in the state
  directory, holding cursors, facts and rollups. It is retained state, not a cache:
  harnesses delete old transcripts, so the ledger is eventually the only record.
- **Collector** *(coined here)*: the one goroutine inside `serve` (or the one-shot
  `ledger sync` command) that reads history files and writes the ledger. It is not
  the existing activity collector in `internal/collector`, which reads producer
  snapshots and is unchanged.
- **Response**: one model API response, identified by the harness's own response id.
  It is the unit of usage and of cost.
- **Run** *(coined here)*: one agent's sequence of responses inside one session: the
  session's main thread, or one subagent. A run is not a process and says nothing
  about whether anything is still executing.
- **Coordinator** *(coined here)*: a main run that has at least one linked subagent
  run. **Worker**: a subagent run. These are structural labels from recorded linkage,
  not a judgement about how well the session delegates.
- **Rollup**: a table of sums that the collector updates in the same transaction as
  the facts it summarizes.
- **Billing channel** *(coined here, 2026-11-16)*: how a response is paid for, as far
  as its record shows. `metered` responses are priced at Bedrock list rates.
  `subscription` responses are responses the harness recorded as going to a provider
  other than Bedrock: a Claude Code response with no Bedrock evidence, usually billed
  through a Claude subscription, or a pi response whose recorded provider is not
  `amazon-bedrock`, such as `github-copilot`. They are counted in tokens and kept
  apart from metered cost. Those sent to GitHub Copilot, which bills by token, are
  also priced at Copilot's published rates and reported beside the subscription
  tokens ([§3.3](#33-pricing-happens-once-at-merge)).
- **Model fingerprint** *(coined here, 2026-11-18)*: a digest of every field of one
  catalog model's rows that can change which row a response gets or what it costs,
  stored per adopted catalog revision
  ([§3.3](#33-pricing-happens-once-at-merge)).
- **Fast advance** *(coined here, 2026-11-18)*: moving a fact to a new catalog
  revision without re-pricing it, because its price provably cannot differ: its
  model's fingerprint is unchanged and its ids resolve the same way
  ([§3.3](#33-pricing-happens-once-at-merge)).
- **Carried model** *(coined here, 2026-11-17)*: for one pi session file, the model and
  the recorded provider of the nearest earlier row in that file, in file order, that
  named one: a response that recorded a model, or a `model_change` row (pi's record
  of the user switching models). A response that recorded no model is attributed to
  it and counted as model-inferred ([§3.3](#33-pricing-happens-once-at-merge)).

## 1. Why the current index cannot catch up

Verified in the code at `afdea40` on 2026-11-16.

- **One global completion gate.** The index reports `initializing` until every
  discovered file is complete and no failure diagnostic exists. A file is complete
  only when its stored size and timestamps equal the current ones. A transcript that
  an agent is still appending to returns to pending on every pass, so on a machine
  with live agents the gate never opens.
- **Re-read from byte zero.** A changed file is reset and parsed again from the start.
- **Global work per batch.** Each step is one transaction that reloads all sources,
  re-runs discovery, reads one file slice and recomputes selection, pricing and
  minute bins.
- **Reports recompute.** Each 30-second report scans every priced row and re-prices
  it with arbitrary-precision arithmetic.
- **It looks in the wrong place.** Discovery reads only `<workspace>/.yolo/home/...`
  (`engines/bedrock-spend/internal/spend/discovery.go:274`). Current jails keep
  histories under `<workspace>/.yolo/setups/<setup>/home/...`, so present-day jail
  usage is never discovered.
- **The current models are unpriced.** `engines/bedrock-spend/catalog.json` has no row
  for Fable 5.2 or Haiku 5.5.
- **No session tree.** Nothing records which run launched which, or what model a
  launch asked for.

The first three are the design, not defects in it: completeness of the whole corpus
is the precondition for any answer. This design removes that precondition.

## 2. What the sources actually record

Read from live histories on 2026-11-16 (Claude Code 2.1.296, one session with four
subagents; one pi session with subagents). The counts are small; the shapes are what
matter.

**Claude Code.**

- A session is `<projects>/<project-dir>/<sessionId>.jsonl`. Each subagent is
  `<projects>/<project-dir>/<sessionId>/subagents/agent-<agentId>.jsonl` with a
  sidecar `agent-<agentId>.meta.json`.
- One API response is written as several `assistant` lines, one per content block,
  all carrying the same `message.id`. Token counts for input, cache read and cache
  write are identical on every repeat; `output_tokens` only grows, and the last line
  (with a non-null `stop_reason`) has the greatest value. Summing lines over-counts
  about 2.7 times.
- A response that is still streaming, or that never finished, has only lines with
  `stop_reason: null` and a placeholder output count.
- Usage carries `input_tokens`, `output_tokens`, `cache_read_input_tokens`, and
  cache writes split into 5-minute and 1-hour durations.
- `message.model` is the observed model (`claude-sonnet-5-5`). The line's
  `requestedModel` is the resolved wire id with its route prefix
  (`global.anthropic.claude-sonnet-5-5`).
- The alias that was asked for (`sonnet`) appears in two places only: the launching
  `Agent` tool call's input, and the sidecar's `model`. The sidecar's `toolUseId`
  equals the launching tool call's id. The launch result line carries the resolved id
  and the child's `agentId`.
- A subagent's lines carry the parent's `sessionId`; `agentId` is the only thing that
  tells runs apart. Line timestamps are not monotonic within a file.
- Files were newline-terminated at every observation and only grew.

**pi.**

- A session is `<sessions>/<dir>/<timestamp>_<uuid>.jsonl`. A subagent's session is
  `<sessions>/<dir>/<timestamp>_<uuid>/<child>/run-<n>/session.jsonl`, and its first
  line names its parent in `parentSession` as the absolute path of the parent's
  file, as the writing process saw it. One child session is reused across several
  launches of the same worker.
- Usage is one record per response with unique ids: `input`, `output`, `cacheRead`,
  `cacheWrite`. Cache writes have no duration. Compaction, branch-summary and
  standalone usage lines carry their own usage record, but no model and no provider:
  the summarizing call runs on the session's current model.
- `<sessions>/<dir>/subagent-artifacts/` holds one set of files per launch:
  `<runId>_<agent>_meta.json` (requested and resolved model, parent session id, a
  usage total) and `<runId>_<agent>_transcript.jsonl`. Across 39 launches and 12
  child sessions, the artifact transcripts held exactly the 1,383 responses the
  child sessions held, so they are a second copy and not more usage. Nothing in a
  launch's files names the child session it ran in.
- `<session>.jsonl.recap-usage.jsonl` records usage of an auxiliary summarizing
  call that the session file does not hold.

**Read again on 2026-11-17** (key names, types and counts only) across the host and
24 jails:

- **Claude Code workflow subagents** are
  `<session>/subagents/workflows/wf_<id>/agent-<agentId>.jsonl`, with the same sidecar
  shape (`toolUseId` or `workflowPhase`) and a `journal.jsonl` that names agent ids but no
  parent: 915 files.
- **Claude Code cloud-usage records** are `<projects>/.cloud-usage/claude-v2/<hex>.jsonl`,
  about 9.7 GB across jails and the host. A `collector.api_request` record with
  `phase: result` is one API call: provider request id, session id, response and
  configured model, `configuration.bedrock` (`on` or `unset`), four token counters
  (cache writes without a duration) and a `query_source` label. Each field is
  `{state, value}` with state `observed` or `unavailable`. 145,175 records; 57 have no
  request id. The other record sources (`turn.step`, `session.append` and four more) carry
  no usage. A transcript line's top-level `requestId` is that same provider request id
  (233,409 of 233,420 lines carry one).
- **pi auto mode** writes `<dir>/<timestamp>_<uuid>-pi-automode.jsonl` beside the
  session (host only, 16 files). Its `message` records carry the classifier call's usage
  and model but no row id or stop reason; its `classifier` records repeat the same usage;
  `decision` records carry none.
- **pi recap** files hold `started` and `settled` records; a settled record carries
  `usage`, `attemptId`, `sessionId`, `timestamp` and `model`.
- **pi work-control** logs are `<jail>/home/pi/agent/work-control/<dir>/session-name.jsonl`
  and `item-judge.jsonl`: one record per call with `sessionId`, `purpose`,
  `requestStartedAt`, an optional `batchIndex` and `attempts[]`, each with model, provider
  and usage. The records also hold request and response text, which the reader never
  keeps. `events.jsonl` and `transport-attempts/` carry no usage.
- **pi nested runs** are `<parent>/<child>/run-<n>/session/<grandchild>/run-<m>/session.jsonl`,
  whose header names the child's `run-<n>/session.jsonl`. **pi forks** are
  `<parent>/forks/<uuid>/<timestamp>_<fork>.jsonl`: a new session id, a header naming the
  parent's file, then the parent's rows copied with the same row ids and usage, then new
  rows.

**Not observed, so not designed around:** resumed Claude sessions, synthetic error
lines, nesting below a pi grandchild. The rules in
[§3](#3-the-ledger-facts-that-merge-rollups-that-follow) and
[§5](#5-linking-runs) say what happens when one of them appears.

## 3. The ledger: facts that merge, rollups that follow

The ledger is one SQLite database in WAL mode with exactly one writer, the collector.
Everything else opens it read-only.

### 3.1 The merge rule

A response fact is keyed by harness and response id. Every line that mentions a
response is folded into its fact with operations that give the same result in any
order and any number of times:

| Field | Merge |
| :--- | :--- |
| Each token count | Greatest value seen; a count never seen stays unknown |
| Terminal flag | True once any line has a stop reason |
| Timestamp | Earliest line timestamp seen |
| Observed model, route, tier | From the line with the terminal flag if any, else the latest seen |
| Owning run | The run named by the line; if two runs claim one response, the earlier line timestamp wins, then the smaller session id |

This is the whole reason the collector can be simple. Reading a file twice, reading
it from the start after it was replaced, or reading the same content through two
paths changes nothing. No fact is ever deleted because a file changed or vanished.

A response claimed by two runs is counted once and reported in the status counts as
a cross-run duplicate.

### 3.2 What a fact holds

Structural metadata only: harness, run, response id, timestamp, observed model,
route, tier, provider evidence, billing channel, the five token counts (input,
output, cache read, cache write 5-minute, cache write 1-hour) plus cache write of
unrecorded duration, the terminal flag, and the price outcome. No prompt, content, tool input, tool
result, task description, title or error text is stored.

**Unknown is not zero.** A counter absent from the source is stored as unknown. A
response with an unknown counter is unpriced with reason `missing-token-count`; its
known counters still add to token totals, and results carry the number of responses
with unknown counters.

**Undated responses.** A response none of whose lines has a parseable timestamp is
kept, counted in its run's totals, left out of every time-window answer, and
reported as an undated count.

**Skipped lines.** A line whose model is the harness's synthetic marker, or that the
harness flags as an API error message, is not a response. Malformed lines and lines
over 64 MiB are skipped. Each kind of skip is counted per file and surfaced in
status.

### 3.3 Pricing happens once, at merge

When a fact is created or changes, it is priced from the embedded catalog and the
result is stored on the fact as an integer number of pico-dollars (10⁻¹² USD), with
the rate row's id and the catalog revision. One catalog rate per million tokens is
one integer pico-dollar rate per token, so sums are exact integers and SQLite can
add them.

- **Rate selection.** Model, route and tier pick the rate; the response timestamp
  picks among rows with effective bounds. A bound is a day (`2026-11-05`, from
  midnight UTC) or an RFC 3339 instant (`2026-11-05T18:00:00Z`). The offline
  billing engine compares bounds by day, so it applies an instant bound from the
  next day.
- **Route.** From the wire id's prefix on the line. With no route evidence the
  response is priced at the `global` route and counted as route-assumed.
- **Tier.** From the line; a tier with no catalog row is unpriced with reason
  `tier-not-in-catalog`.
- **Unknown model.** Unpriced with reason `model-not-in-catalog`. Unpriced is never
  shown as free.
- **Model not recorded (pi).** A pi session response that recorded no model takes
  its file's [carried model](#terms): the model named by the nearest earlier row in
  the same file that named one. It also takes that row's provider, and so its
  billing channel, unless it recorded a provider itself. A provider of its own,
  including a Bedrock-named custom provider that is neither Bedrock nor another
  provider, keeps the response's own classification. It is then priced, or classed
  `subscription`, as that model's own response would be, and counted as
  model-inferred (`facts.model_inferred`, schema 5). The count covers both billing
  channels. Which rows name or lack a model, from pi's session code
  (`session-manager.ts`, read 2026-11-17):
  - Assistant `message` rows record `model` and `provider`, and set the carried model.
  - `model_change` rows (`type`, `id`, `parentId`, `timestamp`, `provider`,
    `modelId`) are written when the user switches models. They carry no usage, so
    they yield no fact, but they set the carried model. A compaction after a switch,
    before any reply on the new model, therefore runs on the new model and not on
    the one the last reply used. On the host, 69 session files held 36 such rows, all
    before their file's first reply.
  - `compaction` and `branch_summary` rows record `usage` but no model and no
    provider. These are the rows that inherit. Pi runs the summary on the session's
    selected model, so that is the model attributed. On the host, 5 compaction rows
    carried usage, all with no model and no provider.
  - `usage` rows (kinds `cache_warm`, `cache_warm_failed`, `compaction_failed`,
    `branch_summary_failed`) record their own `provider` and `model`, so they keep
    them. One inherits only if its model is missing, on the same assumption that it
    ran on the session model.

  A model recorded on the response's own line always wins over a carried one, and a
  carried one over none, whatever order the lines arrive in. When two re-reads
  carry different models into one response, the provider comes with whichever model
  wins and is never mixed from both. A response with no earlier row naming a model
  stays unpriced with `model-not-in-catalog`. A model is never carried across files,
  so a subagent's session never takes its parent's. The collector keeps the carried
  model on the file's cursor (`files.carried_model`, `carried_bedrock`,
  `carried_provider`), so a read resumed in a later pass carries on from it, and a
  read from byte 0 starts with none, which gives the same facts as reading
  incrementally.

  The attribution has known limits:
  - A line skipped as oversize (over 64 MiB) is not decoded. If it named a new
    model, the carry stays on the old one until the next row that names a model.
  - A `model_change` may name a virtual (router) model. Pi resolves it to a
    physical model for the summary call, but the summary row records no model at
    all, so the inferred fact carries the virtual id and can stay unpriced.
  - A session is a tree. After the user returns to an earlier branch, file order
    can differ from branch order, so the carried model is the last one in the file,
    not necessarily the branch's.
  - A response whose stored model fields came from a carried model forgets the
    provider evidence of any earlier line without a model once a line with its own
    model arrives. Re-reads of one row record the same provider, so this has no
    effect in practice.

  On the owner's ledger for 12 days to 2026-11-17, 204 such facts held 30.7M
  cache-write tokens with no model. Attributed this way, 18.7M of those tokens fall on GPT-6.1 Sol and
  9.9M on GPT-6 Luna, which is most of a known shortfall against the AWS bill. That
  attribution was measured on the ledger. The re-read that applies it was not run
  on the host.
- **Long context.** Where a rate row has a threshold and multipliers, they apply to
  a response whose prompt tokens (input plus cache read plus cache writes) exceed
  it, and then to every token class of that response. The thresholds were fitted to
  the bill's long-context quantities per day (2026-11-17): GPT-6.1 Terra is 272,000
  tokens (exact on both days with long-context use), and Haiku 5.5 is 100,000.
  GPT-6 Sol, GPT-6.1 Sol and GPT-6 Luna were billed no long-context usage until
  2026-11-05 between 17:26 and 20:19 UTC, though requests above 272,000 tokens were
  made, so their rows split at `2026-11-05T18:00:00Z`. Before it they have no
  threshold.
- **Cache write of unrecorded duration.** A Pi response is priced at one hour when
  the row offers it, because the owner's Pi runs with `PI_CACHE_RETENTION=long`,
  which asks Bedrock for one-hour cache points. Bedrock billing for 2026-11-02
  through 2026-11-16 bears this out: each day's unsplit Pi cache writes per Claude
  model equal the billed one-hour writes. Any other response is priced at the row's
  only duration if it has one, otherwise at the shortest. Either way it is counted
  as duration-inferred. A Pi line that records `cacheWrite1h`, the one-hour part of
  its cache writes, is split exactly for Claude models and is not inferred.
- **Model id spelling.** Before the catalog lookup, a trailing `[1m]`, a Bedrock
  version (`-v1`, `-v1:0`) and a date (`-20251001`) are dropped. A route prefix
  (`global.`, `us.`, `in.`) counts only when what follows is a catalog model id. A
  bare `claude-` id gains the `anthropic.` vendor prefix, and a bare `gpt-` id
  gains `openai.` when that is a catalog model. This applies only to metered
  responses, so a pi response that recorded a provider other than Bedrock is never
  given an assumed Bedrock route. A GitHub Copilot response is looked up by its
  exact recorded model id, such as `gpt-6.1-sol` or `gemini-4-carbon`, with none of
  these rewrites. The 1,329 bare `gpt-6.1-sol` pi responses of
  2026-11-10 21:53 to 2026-11-11 00:16 UTC recorded provider `github-copilot`; the ledger had
  priced them at $71.79 as Bedrock usage, and the Bedrock bill for those hours shows
  almost nothing. Schema 4 classes them `subscription`.
- **Service tier not recorded.** Pi lines carry no service-tier field. The
  owner's Pi `bedrock-flex` extension sends `serviceTier: "flex"` for Kimi K3 from
  2026-10-05 21:37:54 UTC and Kimi K3.1 from 2026-11-10 22:09:40 UTC, the times of
  the dotfiles commits that added each. A Pi response for those models at or after
  that time with no recorded tier is priced at `flex`. Every other response
  without a tier is priced at `standard`. No flag counts the inference yet.
- **Billing channel.** A response with no Bedrock evidence is `subscription` when it
  is a Claude Code response (evidence: its id, its wire id or its recorded provider)
  or when pi recorded a provider for it that is not `amazon-bedrock`, compared
  without regard to case. This holds for pi message rows, usage, compaction and
  branch-summary rows, and auto mode, recap and work-control records. A recorded
  provider decides even when the model id looks like a Bedrock inference profile;
  only a pi record with no provider falls back to the model id (auto mode and
  recap) or to no Bedrock evidence. Every other response is `metered`. Bedrock
  evidence on any line of a response wins over another provider on another line. A
  subscription response never adds to metered cost or to the metered unpriced count,
  and a metered cost stays complete when subscription responses are present. Its
  responses and token classes are reported separately, beside every metered figure.
- **Per-token subscription pricing.** GitHub Copilot bills by token, so a pi
  response whose recorded provider is `github-copilot` is priced at Copilot's
  published rates, on catalog route `copilot`, tier `standard`
  (the Copilot catalog rows below). It stays a `subscription` response.
  Its price outcome (priced, cost, rate id, reason, route and the flags) is stored
  on the fact as a metered response's is, and its cost goes to the subscription
  cost, never to metered cost. A Copilot response whose model has no Copilot row is
  counted as unpriced on the subscription side, with its reason kept on the fact,
  and makes the subscription cost partial; the metered unpriced count and reasons
  are untouched. Pi records a cache write without its duration, so it is priced at
  the row's single cache-write rate and counted as duration-inferred. Every other
  subscription response carries no price, reason, rate id, route or flag. The set
  of providers billed this way is one list in the ledger code; today it holds
  GitHub Copilot alone.
- **Provider.** Every metered figure is a Bedrock list-price estimate, never an
  invoice. A metered response whose id, wire id or recorded provider shows it went
  through Bedrock is marked so. The rest are pi responses that recorded no provider,
  priced the same way and counted as provider-unknown. A fact keeps the non-Bedrock
  provider pi recorded in `facts.other_provider` (schema 4): a lowercase identifier
  of at most 64 characters of `[a-z0-9._-]`, or `?` when the recorded value is not
  one, so no free text is stored. No answer groups by it yet.
- **Known limit of the channel.** A Claude Code response sent with a direct
  Anthropic API key leaves the same record as a subscription response, so it is
  classed `subscription` and not priced. Likewise a pi response sent with a direct
  API key to a provider other than Bedrock is classed `subscription`. Pricing
  subscription usage that is not billed by token needs a proxy that does not exist
  yet; the owner ruled on 2026-11-16 to count it in tokens and identify it
  separately until then ([D-L2](#decision-ledger)).
- **A rate with more than six decimal places per million tokens** cannot be
  represented and fails catalog load, which fails startup of the ledger
  ([§7](#7-failure-and-degraded-states)).

**Catalog change.** When the binary's catalog revision differs from the one recorded
in the ledger, the writer first takes the fast advance described below, then the
collector re-prices every fact still on another revision in batches of 10,000 per
transaction, applying rollup differences as it goes: facts the old catalog could not
price first, then the most recently recorded. Status shows `repricing` with a count
remaining. Answers stay available throughout and are a mix of old and new prices
until it finishes; status says so.

**Model fingerprints and the fast advance.** Both [terms](#terms) are coined here
(2026-11-18). A *model fingerprint* is a SHA-256 digest over all of one catalog
model's rows, sorted into a fixed order, covering every field that can change which
row a response gets or what it costs: route, tier, `effective_from` and
`effective_before`, the integer input, output, cache-read and cache-write rates, the
cache-write durations offered, the long-context threshold and the long-context
rates its multipliers produce, and the rate id. Cosmetic fields (`source_url`,
`checked_on`, `confidence`, notes) are not included, so editing them moves no
fingerprint. The writer stores the fingerprints of each catalog revision it adopts
in `meta`, one row per revision under the key `catalog_models:<revision>`; a
revision's row is deleted once no fact carries that revision. No schema change was
needed.

The *fast advance* runs when a ledger is opened with a new revision. It moves to the
new revision, without re-pricing, every fact whose price provably cannot differ. It
changes no cost, so no rollup changes. It works through the old revision's facts in
transactions of 20,000 ids each, so an open never holds the write lock for long, and
each transaction that moved a fact bumps the generation once. Each moved fact is
correct on its own, so stopping between transactions loses nothing; the next open
continues. Once an old revision's facts have all been considered, its row records
the revision they were advanced into, and later opens at that revision do not scan
them again. That is sound because facts are only ever written at the current
revision. It rests on two assumptions. First, one writer holds the state directory
at a time (the writer lock `config.HoldWriter` takes), so no binary with another
catalog writes meanwhile. Second, no binary from before fingerprints opens the
ledger later: it would write facts at an old revision without clearing that mark. A fact moves only when it carries a revision whose fingerprints are
trusted (below) and one of these holds:

- It is a `subscription` fact, as `channelOf` decides from the fact's own columns,
  whose provider is not billed by token, and it carries no price, reason, rate id,
  route or flag. No catalog prices it. A GitHub Copilot fact never moves this way,
  priced or not: its rows are outside the fingerprints, so it always goes through
  the batched reprice.
- It is a priced `metered` fact, and all of these hold. Its model id and wire id
  resolve to the same catalog model and the same route under the old catalog's set
  of model ids as under the new one's. That model's fingerprint is the same in both
  revisions. The fact's rate id is one of that model's rows.

The resolution check exists because resolving an id reads the whole catalog's set
of model ids, not just the matched model's rows: a route prefix (`us.`, `global.`,
`in.`) counts only when the rest is a catalog model id, and a bare `gpt-` id gains
`openai.` only when that is one. So adding or removing a model can move another
model's facts to a different route or model. Price reads nothing else from the
catalog besides the matched model's rows, which the fingerprint covers. Every other
fact stays stale and goes through the batched reprice. That includes every unpriced
metered fact, since a new model or row may now price it, even one that would still be
unpriced. It also includes facts of a model that changed, was added or was removed,
and facts on a revision whose fingerprints are missing or untrusted.

**Whoever records fingerprints vouches for the facts already at that revision.** A
revision's row is written as trusted only when no fact carries the revision yet,
which is the case when a revision is adopted for the first time. Otherwise the row
is written `untrusted`, and those facts never advance; they are re-priced at the
next catalog change. This covers:

- A ledger written before fingerprints existed. Its facts were priced by older
  code, so the first open records the current revision untrusted, even at the
  revision the ledger already has.
- A row whose rule version differs from the running code's, or that cannot be read.
- A revision string that reappears with a different catalog.

Each stored row carries the ledger's rule version, and each digest the price
package's version. Either is bumped when the code that turns a fact into a price
changes: resolution, row selection, arithmetic, the channel rule, tier inference or
the unsplit cache-write duration. Then old fingerprints never match, and the next
catalog change re-prices every fact. Two golden tests enforce the bump. One hashes
`fact.reprice` over a fixed synthetic corpus, and the flex-tier list. The other hashes
`Price` and the fingerprints over a fixed catalog. Each fails with "pricing behavior
changed: bump the constant and record the new hash". A code change with no catalog
change still re-prices nothing, as before.

So the fast path needs one catalog change to pass with trusted fingerprints first.
On a ledger from before fingerprints, the first open records its revision untrusted.
The first catalog change after that re-prices everything and records the new
revision trusted. The change after that is the first fast one.

A test proves the bar: after the fast advance and the batched reprice, facts and both
rollups equal what a full reprice produces, byte for byte, with one transaction and
with two ids per transaction. Its catalog change adds a model that unpriced facts
use, changes one model's rate, another's cosmetic fields only, another's
long-context threshold, another's effective bound and another's long-context
multiplier, and it adds a model that moves one unchanged model's fact to a new
route. MEASURED (synthetic, loaded machine, 2026-11-18): an open that advanced
224,008 of 644,023 facts in 20,000-id transactions took 2.2 seconds in all. An earlier
build that did it as one transaction took 13.5 seconds for 280,000 of 665,000.
Re-pricing them in batches would have taken hours at the measured pace.

**Catalog rows added with this design.** Fable 5.2 and Haiku 5.5, global and US
routes, from the AWS price list file published 2026-11-09 (read 2026-11-16): Fable
5.2 global is 8 input, 40 output, 0.20 cache read, 10 and 16 cache write per million
tokens. The machine's own agent configuration lists 10 and 50 for Fable 5.2, which
are the Fable 5.1 prices.

**Generated catalog rows.** `tools/bedrock_catalog.py` reads the public AWS price
list offer files and writes rows into `engines/bedrock-spend/catalog.json`.
Revision `aws-list-2026-11-17-v1` added Claude Haiku 4.5, Sonnet 4.5, Sonnet 4.6,
Sonnet 5, Opus 4.6, Opus 4.7, Opus 4.8 and Opus 5 this way, at the global, US and
commercial regional routes, standard tier, from the `AmazonBedrockFoundationModels`
offer published 2026-11-09. A generated row carries `generated_by`,
`source_published` and the versioned offer file URL as `source_url`. A row without
`generated_by` is *hand-checked* (a term this document coins: entered and verified
by a person), and the two kinds coexist by these rules:

- The tool never changes a hand-checked row. It adds a generated row only for a
  model, route and tier with no hand-checked row.
- A rerun drops every generated row and regenerates it, so the same offer files
  always give the same catalog.
- Its report names every rate where a hand-checked row in effect on the offer's
  publication date disagrees with the offer file. A disagreement is resolved by a
  person, by editing or retiring the hand-checked row.
- A usage type it cannot classify fails the run. So do long-context rates with no
  known threshold; pass `--long-threshold MODEL=TOKENS`, or rely on a hand-checked
  row's threshold.

To regenerate, download the current offer files into a new, empty directory and
merge them, then bump the revision so the collector re-prices stored facts:

```sh
python3 -I tools/bedrock_catalog.py --fetch "$DIR" \
  --model anthropic.claude-opus-4-8 --model anthropic.claude-haiku-4-5 \
  --revision aws-list-YYYY-MM-DD-v1 --write
```

Pass each model to keep generated. A model left out loses its generated rows. Pass
saved offer files as arguments instead of `--fetch` to reproduce an earlier run. The
standard output and the `--write` output are the catalog. The report goes to
standard error. Kimi K3.1 and GLM 5.3 are in no public offer file, so they stay
unpriced.

**Billed-usage rows.** For a model with no public offer file price, the rate is
taken from the bill. `tools/bedrock_billed_rates.json` holds, per model and
usage type, the billed rate per unit with the usage-type spelling and the first
and last day it was observed. It also holds the long-context thresholds fitted
to the bill. It holds no account id, cost total or per-day quantity. A rate goes
in only when each day's billed cost divided by quantity gives the same rate
(every rate in the 2026-11-17 file has a spread of zero). The generator reads it
by default, or another file named with `--billed`, and `--billed ""` reads none.
A billed row says `source: "billed-usage"`, `confidence: "billed"` and an
`observed_from` and `observed_to` range, and its rate id ends in
`billed-<observed_to>`. A class with an incomplete set of billed rates is
skipped and reported. Precedence is hand-checked, then price list, then billed: a
billed rate that a row of the first two covers is not added, and the report says
whether they disagree. Revision `aws-list-2026-11-17-v4` added GPT-6.2 Sol and GPT-6.2 Astra at OpenAI's list rates, which Bedrock mirrors by the owner's statement; the AWS price list published 2026-11-09 does not carry either yet. Revision `aws-list-2026-11-17-v2` added Kimi K3.1 flex,
GLM 5.3 and GPT-5.6 Terra this way, and GPT-6.1 Terra from the price list. Kimi
K3.1 standard (no billed cache read) and GPT-5.6 Terra long context (never billed)
stay unpriced.

**Copilot catalog rows.** GitHub Copilot has billed by token at published per-model
rates since 2026-06-01, in AI credits of 0.01 USD
([Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing),
read 2026-11-19). Since revision `aws-list-2026-11-18-v1` those rates are a separate
`provider_entries` list in `engines/bedrock-spend/catalog.json`, beside `entries`:
one hand-checked row per Copilot model id on route `copilot`, tier `standard`, in
the same row format. Copilot publishes one cache-write rate, listed under the `5m`
duration, and charges no cache-write premium for Gemini models, so their rate is
`0`. A Copilot response whose cache writes pi recorded by lifetime (five-minute
and one-hour) has them added together and priced at that one rate. Long-context rows follow the published thresholds: Claude Haiku 5.5 above
100,000 prompt tokens, and the GPT models above 272,000. Promotional rates carry
their end as `effective_before`: Gemini 4 Carbon doubles to 4, 20 and 0.20 on
2026-12-01, Gemini 4 Argon's rate ends then, and Gemini 3.8 Flash's on 2027-01-01.
After those dates the models are unpriced until a row is added. Revision
`aws-list-2026-11-18-v2` adds GPT-6.2 Astra, Gemini 4 Neon, and MAI Code 2 and MAI
Code 2 Flash, whose promotional rates double on 2027-05-17. The list is kept
apart from `entries` for three reasons:

- The `bedrock-spend` engine reads only `entries`, so it prices nothing new and
  reports the same reasons as before.
- Bedrock model id resolution reads the set of catalog model ids. Copilot's bare
  ids, such as `gpt-6.1-sol` and `claude-opus-5.5`, are not in that set, so no
  Bedrock id resolves differently and no model fingerprint moves.
- `tools/bedrock_catalog.py` copies every top-level key it does not generate, so a
  regeneration keeps the list unchanged.

### 3.4 Rollups

Two rollups, each updated in the transaction that changes a fact, by subtracting the
fact's old contribution and adding its new one:

| Rollup | Key | Serves |
| :--- | :--- | :--- |
| Minute usage | UTC minute, workspace, harness, observed model, role (main or subagent) | Windows, time series, the public usage projection |
| Run totals | Run | All-time totals, the coordinator list |

Each row holds the count of all responses, then metered columns: the six token
sums, the pico-dollar sum, and counts of unpriced, non-terminal, unknown-counter,
route-assumed, duration-inferred and provider-unknown responses. Beside them are
subscription columns: responses, the six token sums, and the non-terminal and
unknown-counter counts. Then comes the count of model-inferred responses of both
channels (schema 5). Last are the subscription price columns (schema 6): the
pico-dollar sum of priced GitHub Copilot responses and the counts of Copilot
responses priced and unpriced. A subscription response whose provider is not billed
by token adds to neither count. Answers derive metered responses as all responses
minus subscription responses. Keeping the channel in columns, not in the rollup key, keeps
every read the same shape and lets `ledger verify` check both channels with the
same fold.

**Schema 2 migration.** Schema 1 priced subscription responses at Bedrock list. When
a schema 1 ledger is opened by the writer, one transaction adds the channel and the
subscription columns, reclassifies facts by harness and Bedrock evidence, clears
their cost and price outcome, rebuilds both rollups from facts, sets schema 2 and
bumps the generation. It does not re-read any history. A failure rolls back the
whole transaction and leaves schema 1 in place. A reader refuses a schema 1 ledger
with `ledger-migration-failed` until a writer has opened it, so no answer mixes the
two pricing rules.

**Invariant:** each rollup equals the fold of the facts. `ledger verify` recomputes
both from facts and reports any difference; it is the check an operator runs and the
check the tests run.

Per-run sums inside a time window are not a rollup. They are an indexed range read
of one session's facts, which is tens of runs and thousands of rows.

### 3.5 Provider requests and usage logs

**Provider request** *(term used here for the API call one request id names)*. Claude
Code records each call twice: as transcript lines keyed by `message.id` that also carry
`requestId`, and as a cloud-usage record keyed by the same request id. The ledger keeps
one fact per call by joining on **(harness, provider request id)**, the only id both
sides carry. The message id stays the fact's key, so facts made before schema 3 keep
their identity, and a table `requests` maps each request id to its fact.

| Situation | Result |
| :--- | :--- |
| Transcript first, record later | The record folds into the transcript's fact |
| Record first, no transcript yet | A **background fact** *(coined here)* keyed `request:<id>`, with the record's `query_source` kept as a bounded label (64 characters of `[A-Za-z0-9:_.-]`, else `other`). A `query_source` starting `agent:` is a worker's call: its fact belongs to the session's **unlinked worker run** *(coined here)*, agent id `request:unlinked-worker`, a worker run no evidence links to the coordinator. Any other belongs to the session's main run |
| Record written soon after a legacy response of its session and model | See the legacy match rule below: twinned with the one response it fits, else **held** *(coined here)*: counted, with no fact |
| A second transcript response names a request already twinned | Not folded into the second response; the conflict is counted as `idConflict` |
| Transcript arrives for a background fact | The background fact is deleted and its rollup contribution moved; the transcript's fact takes the record |
| Record and transcript disagree on Bedrock | The transcript's evidence wins (its `msg_bdrk_` id, wire id or provider); the disagreement is counted |
| Counters disagree, transcript terminal | The transcript's counters are kept; the mismatch is counted |
| Counters disagree, transcript not terminal | The record's counters are used and the fact becomes terminal; the transcript's cache-write split is kept only if its total equals the record's, otherwise the record's total is unsplit |
| A record without a request id, session, input or output | Skipped and counted as `incomplete` |
| Any other record type | Skipped and counted as `other-record` |

The transcript's own counters are kept beside the request, so a later terminal line
replaces the record's numbers again. Both orders give the same fact, rollups and request
row. Cloud-usage files, like sidecars, are read after transcripts.

**Legacy response** *(coined here)*: a Claude transcript response of the session that
never named a request id, from a transcript written before Claude Code recorded
`requestId` or read before schema 3 from a file that is now gone. Its call may also
have a record, under an id the ledger cannot join on. So a record that no transcript
names is settled against its session's legacy responses by the **legacy match rule**:

- A record fits a legacy response when the model is the same, all four counters are
  present and equal (cache writes compared as a total), and the record was written no
  earlier than the response's timestamp and at most ten minutes after it. On the cold
  read of 2026-11-17, 99.9% of joined records were written within 86 seconds of their
  response, the latest 510 seconds after it.
- A record that fits exactly one legacy response, which no other record fits, is twinned
  with it (`by_tokens`).
- Any other record written at most ten minutes after an untaken legacy response of its
  session and model (or with either timestamp missing) is **held**: it keeps its `requests` row
  and gets no fact, and `ledger status` counts it as `unmatched`, and as `ambiguous`
  when it fits more than one response. Tokens need not agree for a hold, since a gone
  transcript may have kept only a streaming response's partial counters; the model must,
  since none of the 180,301 records joined by request id on the 2026-11-17 cold read
  named a different model from its response. A missing call
  is undercounted visibly; a call counted twice would not be visible.
- Any other record gets a background fact.

The rule is applied again whenever the session gains a legacy response or a legacy
response learns its request id, so a background fact can become held or twinned and back,
and the outcome does not depend on read order. A named request id always wins over a
match by counters. `ledger verify` also checks `requests`: no row points at a missing
fact, no held row has a fact, no untwinned row points at a fact other than its own
background fact, no fact is twinned twice, no background fact was written within ten
minutes after an untaken legacy response of its session and model, and every fact a
transcript named by request id is marked as named.

**Labels.** A background fact takes its session's workspace label: the label of the
session's main run when a transcript of it has been read, otherwise none (empty) until
one is. When the transcript arrives later its label is given to the session's unlabeled
runs and their facts. A native root's cloud-usage file has no label of its own.

**Auxiliary pi calls** are facts of the session they name:

- **Auto mode:** `<session>:automode:<hash>`, where the hash covers the record's timestamp,
  model and four token counts, because the records carry no row id. Two calls with the same
  timestamp, model and counts would count once; none were seen among 1,177.
- **Recap:** `<sessionId>:recap:<attemptId>` from settled records.
- **Work-control:** `<sessionId>:wc:<purpose>:<requestStartedAt>:<batchIndex>:<attempt>`,
  one fact per attempt with usage. A record without a `sessionId` is skipped as
  `incomplete`; 195 of 2,964 are.
- **Fork:** a fork's rows are keyed by the parent session's id (the uuid in the parent's
  directory name), so copied rows are the parent's facts claimed twice and only new rows
  add usage. The fork is its own run, linked to the parent by its header.

**Migration 2 → 3** adds `requests` and the two skip counters, and returns every Claude
transcript and pi auto mode cursor to byte 0, in every state, so old facts learn their
request ids and auto mode lines, skipped as malformed before, are read. A cursor that is
`gone` or `error` keeps its state and is read from byte 0 if its file returns. Unlike the
schema 2 migration, this one deliberately re-reads history: re-reading folds into the
same facts, and a response whose file never returns stays a legacy response.
On a copy of the host's schema 2 ledger, on 2026-11-17, the migration and its first sync
re-read 7,978 files and 16.3 GB in 123 seconds of wall time (125 s user, 25 s system,
111 MiB peak memory). Before it runs, the ledger file is copied as described in
[failure and degraded states](#7-failure-and-degraded-states).

**Migration 3 → 4** adds `facts.other_provider` and returns every pi transcript and
usage-log cursor (sessions, auto mode, recap and work-control files) whose file
still exists to byte 0 and clears its skip counts, so each response learns the
provider pi recorded and a response sent elsewhere than Bedrock moves to
`subscription`. It touches no fact itself: re-reading folds into the same facts by
response id, moving each changed fact's rollup contribution, so nothing is counted
twice. A cursor that is `gone` is left exactly as it was, with its facts still
metered, until its file returns and is read from byte 0; a cursor in `error` keeps
its state and is retried from byte 0. Only the provider recorded on a line can tell
the channel, so no cheaper route corrects stored facts.

The re-read applies every extractor change made since a line was first read, not
only the provider rule. Replayed on a copy of the host ledger of 2026-11-17 (649,417
facts, 6,557 pi files, 7.3 GB), it took 2 minutes 57 seconds unpaced with 147 MiB
peak memory (MEASURED; `serve` paces its reads, so it takes longer there), lost and
duplicated no fact, and left `ledger verify` passing. It moved 2,382 facts to
`subscription`: 1,330 `github-copilot` ($71.79 of assumed Bedrock cost removed),
711 `faux` and 340 `local` test-provider responses, and 1 `bedrock-mantle` response
(since excluded: a provider name containing `bedrock` is treated as no provider
recorded). It also gave 10,863 metered pi Claude responses the five-minute and
one-hour cache-write split they were first read without; 107 of them are
five-minute writes that had been priced at the assumed one-hour rate, which lowers
metered cost by $2.31. The ledger is copied to `ledger.sqlite.bak-v3` first.

**Migration 4 → 5** adds the carried-model columns to `files`, `facts.model_inferred`
and the model-inferred rollup count, and returns every pi transcript and usage-log
cursor whose file still exists to byte 0, as the 3 → 4 migration does, so each
response stored without a model learns its file's carried model. The re-read folds
into the same facts by response id: the fact keeps its id, and its rollup
contribution moves from the empty model to the carried one. A ledger still at
schema 3 runs both migrations in one open, before any file is read, so its pi
history is re-read once, not twice. A cursor that is `gone` is left as it was, and
its facts keep no model. The ledger is copied to `ledger.sqlite.bak-v4` first, or to
`ledger.sqlite.bak-v3` when it starts at schema 3.

**Migration 5 → 6** prices GitHub Copilot responses without re-reading any history.
One transaction adds the three subscription price columns to both rollups, fills
them from the facts as schema 5 stored them, gives every Copilot fact the catalog
revision `schema-6-reprice`, sets schema 6 and bumps the generation. Schema 5 stored
every subscription fact with no price, so the filled columns count each Copilot
response as unpriced, which is the contribution the old fact makes. The catalog
change then re-prices those facts in batches like any stale fact, moving each one's
contribution to its Copilot price. `schema-6-reprice` names no catalog, so it has no
trusted fingerprints and no Copilot fact is fast-advanced. A reader refuses a schema
5 ledger until a writer has opened it. The ledger is copied to
`ledger.sqlite.bak-v5` first. On a copy of the host ledger taken 2026-11-19 (708,046
facts), the migration took 2.1 seconds. The batched reprice that followed took 2
minutes 23 seconds, because the pricing rule version also changed and every fact
was re-priced (MEASURED, loaded machine). It priced all 4,309 Copilot facts at
$172.53, left metered cost unchanged to the pico-dollar, and left `ledger verify`
passing.

## 4. The collector

### 4.1 What it reads

For every registered workspace `W` and every approved native root, the history roots
are:

- `W/.yolo/home/claude/projects`, `W/.yolo/unified-home/.claude/projects` and
  `W/.yolo/setups/*/home/claude/projects`
- `W/.yolo/home/pi/agent/sessions`, `W/.yolo/unified-home/.pi/agent/sessions` and
  `W/.yolo/setups/*/home/pi/agent/sessions`
- `W/.yolo/home/pi/agent/work-control`, `W/.yolo/unified-home/.pi/agent/work-control`
  and `W/.yolo/setups/*/home/pi/agent/work-control`
  (schema 3; only `<dir>/session-name.jsonl` and `<dir>/item-judge.jsonl`)
- each configured native Claude and pi root

`W/.yolo/unified-home` is the home that all of a workspace's jail setups share. Since
2026-11-27 a restarted jail keeps its histories there and leaves each setup's old
directory as a symbolic link to `/workspace/.yolo/unified-home/...`, a path that
exists only inside the jail.

A root is read only if its resolved physical path stays inside the workspace or an
approved native root; the existing approval rule is unchanged. A root that is present
but does not resolve that way, such as one of those links seen from the host, is not
read, and the files already tracked under it become `error` with the code
`root-unresolved`, not `gone`: the root was not deleted, so its disappearance is a
reading failure that the coverage block has to show. A file that moved with its
history keeps its cursor, because a file is known by device and inode. Within a root the
collector tracks Claude Code `*.jsonl` transcripts, subagent and workflow subagent
transcripts with their sidecar files, and `.cloud-usage/claude-v2/*.jsonl`; and pi
session, subagent run, nested run and fork files, `*-pi-automode.jsonl` and
`*.recap-usage.jsonl`. It never reads pi's `subagent-artifacts` directory, whose
transcripts repeat responses the child sessions already hold, nor pi's per-run event
streams, which repeat the session files. The walk goes at most eight directories deep and
lists at most 20,000 entries per directory. A longer directory is walked in part: the
20,000 last names in name order are kept, which are the newest for pi's time-stamped file
names; nothing under it is marked gone; and `ledger sync` and the status field
`dirsCapped` report how many directories the last full scan capped. Two paths with the same
device and inode are one file.

**Workspace label.** A file under `W`'s jail home belongs to `W`. A file under a
native root belongs to the registered workspace that contains the working directory
recorded on its first line that has one; if none does, the label is the history's own
project directory name. A session's label is fixed by these rules alone, so it does
not depend on which of its files is read first.

### 4.2 Cursors

Each tracked file has a durable cursor: path, device and inode, bytes consumed, a
hash of its first 4,096 bytes (or the whole file if shorter), last observed size and
modification time, and a state.

```mermaid
stateDiagram-v2
    [*] --> behind: discovered
    behind --> current: consumed to the last complete line
    current --> behind: size grew
    current --> behind: head hash or inode changed (cursor returns to 0)
    behind --> error: unreadable
    current --> error: root present but unresolved
    error --> behind: next full scan
    current --> gone: path no longer exists
    behind --> gone: path no longer exists
    gone --> behind: path reappears
```

- The collector consumes complete lines only. A trailing partial line is left for
  the next read.
- A file smaller than its cursor, or whose head hash changed, is read again from
  byte 0. The merge rule makes that safe.
- `gone` deletes nothing. It is a fact about the path, not about the session.
- There is no state meaning "finished". A file is `current` until it grows.

### 4.3 Triggers and order

- **At start:** one full scan of every root.
- **On change:** a file-system watch on history directories, debounced 2 seconds.
- **Periodically:** a full scan every 60 seconds, which is also what picks up new
  workspaces, new setups and missed watch events. If a watch cannot be established
  the scan alone drives collection and status says the watch is off.

Work order is fixed: files modified in the last 24 hours first, most recently
modified first, each read to its end; then everything else, most recently modified
first. One read step is at most 4 MiB of complete lines. A line longer than the
step is read whole up to the 64 MiB limit.

**Commit queue.** A read step does not commit on its own. It joins the *commit
queue* (a term this design coins: the read steps a pass has applied in memory but
not yet written), and the whole queue is written in one transaction. Inside that
transaction each step runs in its own SQLite savepoint (a rollback point nested
inside the transaction), so a step's facts, rollup differences and new cursor
still commit together or not at all. The generation is bumped once per transaction. Pages that every step touches (the generation row, the
current minute's rollup rows, the right edge of each facts index and the cursor row)
are then written once per commit rather than once per step, which is most of the
write volume of a ledger fed by many live transcripts.

- **When the queue commits.** At the end of every pass. During a long pass, such as
  catching up at start, it also commits once it is `CommitWindow` (2 seconds) old or
  holds `CommitBytes` (4 MiB) of consumed lines. Each backlog step commits on its own,
  as before. Because passes follow the 2-second debounce, steady-state collection
  makes one commit per pass and adds no delay beyond the pass itself.
- **Order.** The queue is committed before any other ledger write (a new cursor, a
  file marked gone or in error, the capped-directory count). The ledger therefore
  sees every write in the order the collector made it, exactly as if each step had
  committed alone; only the number of generations differs.
- **A failed step.** The first step that fails is rolled back to its savepoint, the
  steps before it commit, and the steps after it are not applied, so a later step of
  a file never commits without an earlier one. The collector reloads its cursors
  from the ledger and backs off as for any write failure; the steps not applied are
  read again. If the transaction itself cannot commit, nothing in it is applied.
- **Shutdown.** However a pass ends, including by the process being told to stop,
  the queue is committed before the pass returns. A crash before that commit loses
  only the queued steps, whose cursors were never written, so they are read again.

**Low power.** Recent files are read as fast as they arrive. Backlog reading is
limited to a quarter of wall time: after each backlog step the collector sleeps three
times as long as the step took. A scan with nothing to read touches no file contents
and commits nothing.

### 4.4 One writer

`serve` holds the existing application writer lock for its lifetime and runs the
collector. `ledger sync` takes the same lock, reads until nothing is behind, and
exits; if `serve` holds the lock it refuses and says the collector is already
running. Readers never take the lock.

Other writers inside `serve` (the inventory refresh and, until it is removed, the
earlier usage index) borrow the held lock in turn and do not fail against it. Every
other command that writes the state directory (`inventory add`, `inventory remove`,
`cache rebuild`) refuses while `serve` runs and says so. If another process holds the
lock when `serve` starts, `serve` starts on the retained inventory, without a
collector.

## 5. Linking runs

A run is identified by harness, session id and agent id (empty for the main thread),
taken from the line itself, with the file's position in the tree as the fallback.

**Claude Code.** The collector records each launch it sees in a parent transcript
(tool call id, launching run, requested alias, agent type, requested effort,
timestamp) and each launch result (child agent id, resolved model id). It records
each sidecar (child agent id, tool call id, requested alias, depth). A child run's
parent is then:

1. the run that made the launch whose tool call id the sidecar names, or whose
   result names the child's agent id (`evidence: launch-record`);
2. otherwise the main run of the session whose directory the child file is in
   (`evidence: path`);
3. otherwise none, and the run is **unlinked**.

Linkage is resolved from whatever has been read so far and never depends on reading
order: a child read before its parent's launch line is linked when the launch line
arrives.

**Claude Code workflow subagents** link the same way. Their sidecars rarely name a
tool call and their journals name no parent, so most link by `path` to the session's
main run.

**pi.** A child's parent is the session whose file has the same base name as the
path in the child's first line (`evidence: session-header`). Base names are compared
because the path was written inside a jail whose mount point can differ from the
collector's. When the named file is a run's `session.jsonl`, the last four path
components are compared instead (`<parent>/<child>/run-<n>/session.jsonl`), since every
run file has that base name. A name that matches no session file, or more than one, leaves
the child unlinked. Usage is counted from session files only. Compaction, branch-summary
and standalone usage records are responses of the run they appear in. A pi run's
requested model is reported as not recorded: the launch files that hold it name no
child session ([§11](#11-not-covered)).

**Unlinked sessions.** A headless or separately launched agent has no recorded link
to the coordinator that started it. It is never attributed. A coordinator's detail
lists main runs in the same workspace that were active in the same window as
*concurrent unlinked sessions*, with their own totals, clearly outside the tree's
sums.

**Never inferred:** that a run has ended, that a run with no responses cost nothing,
that a missing child means no child. A launch with no child file yet is shown as a
launch with no observed usage.

## 6. What it answers

All of this is one read-only interface, **ledger v1** *(coined here)*, exposed
identically by HTTP (`GET` under `/api/ledger/`, same loopback, Host and Origin
guards as the rest of the API) and by the CLI (`tokenbadger ledger ...`,
`--format json|table`). Every answer carries the time range it used, a `listEstimate`
marker, the coverage block from [§6.4](#64-coverage-is-part-of-every-answer), and
the ledger's generation number.

### 6.1 Status

Generation (a counter that increases with every committed write), collector phase
(`reading`, `idle`, `repricing`, `error`), files by state, bytes behind, time of the
last commit, watch on or off, catalog revision, and the skip and duplicate counts.

### 6.2 Coordinator list

For a time range and optional workspace: every session with at least one linked
worker and any response in range. Per session: session id, workspace, harness,
first and last response time in range, coordinator totals, worker totals, number of
workers, models observed on each side, and the flags from
[§6.3](#63-session-detail).

### 6.3 Session detail

For one session and a range:

- **Model segments** of the main run: each maximal stretch of consecutive responses
  on one observed model, with start, end, response count and cost. This is how a
  model switch is found mechanically.
- **Range selection.** `from` and `to` are explicit instants. `sinceModel=<id>` sets
  `from` to the main run's earliest response observed on that model; an explicit
  `from` wins. With neither, the range is the whole session.
- **Per run:** agent id, agent type, depth, link evidence, requested alias, resolved
  id, observed models, first and last response time, in-range tokens by class,
  in-range cost, non-terminal count, and totals before the range.
- **Scope.** A worker whose first response is at or after `from` is **new**; one
  whose first response is earlier and that has responses in range is **continuing**,
  and only its in-range usage is summed.
- **Totals:** coordinator, new workers, continuing workers, and their sum.
- **Flags per run:**
  - `resolved-differs-from-observed`: the launch resolved to one model and responses
    record another.
  - `older-than-catalog`: the catalog has a newer model of the same family than the
    one observed, for example an alias that resolved to Sonnet 4.5 while Sonnet 5.5
    is cataloged.
  - `several-observed-models`: the run recorded more than one model.
  - `request-not-recorded`: no launch or sidecar was found, so the requested alias is
    unknown.
- **Scenario.** `repriceAs=<model>` adds a separately labeled figure: the same
  in-range metered tokens priced at that model's rates as of the end of the range.
  Subscription responses are left out and counted. It is arithmetic on recorded
  tokens, not a prediction of what that model would have consumed, and it is
  labeled so in every output.
- **Concurrent unlinked sessions**, as in [§5](#5-linking-runs).
- **Unlinked worker calls.** The session's in-range usage on its unlinked worker run
  ([§3.5](#35-provider-requests-and-usage-logs)), in no total. The coordinator list
  carries the same figure per row, outside both the coordinator's and the workers' sums.

### 6.4 Coverage is part of every answer

Each answer includes, for the workspaces it touched: files behind and their unread
bytes, files in error, files gone, the oldest unread modification time, counts of
non-terminal, undated, unknown-counter, unpriced, route-assumed, duration-inferred,
provider-unknown, subscription and model-inferred responses in range, and a fixed statement that headless and
other-client usage may be absent. The unpriced count and its reasons cover metered
responses only; a GitHub Copilot response with no Copilot rate is counted unpriced in
the subscription block of the answer it belongs to. No answer claims complete coverage.

### 6.5 Time series

Sums from the minute rollup for a range, bucketed by hour or day in a named time
zone (default `America/New_York`) and grouped by model, workspace or role. Ranges
are limited to 400 buckets; a larger request is refused with a reason.

### 6.6 The public usage projection

`GET /api/usage` keeps its v1 shape and its privacy rules; its subscription blocks
gain the GitHub Copilot estimate as added fields
([`usage-v1.md`](../reference/usage-v1.md)). Its windows are computed
from the minute rollup and run totals on request and cached by generation. The old
usage service is no longer started by `serve`.

### 6.7 The dashboard

A **Coordinators** tab: the coordinator list for a chosen range, and a session view
with the model segments, the parent, new-worker and continuing-worker totals, the
per-run table with requested, resolved and observed models and flags, the coverage
block, and the unlinked sessions. It polls status every 5 seconds while visible and
refetches a view only when the generation changed. It shows no control of any kind.

## 7. Failure and degraded states

| Situation | Behavior | Who finds out |
| :--- | :--- | :--- |
| State directory or ledger file fails the existing ownership and permission check, or overlaps a source root | Ledger is not opened; `/api/ledger/*` answers 503 with a reason code; activity and quota keep working | Status, startup log line |
| Ledger written by a newer schema | Refuse to open, same as above; never downgrade | Status, startup log line |
| Ledger written by an older schema | Copy the file to `ledger.sqlite.bak-v<N>` (once per source version, with `VACUUM INTO`; skipped when free space is under the file's size plus 64 MiB), then migrate in place in one transaction; if the migration fails, do not open | `backup_v<N>` in `meta`: `copied`, `skipped-free-space` or `failed`; the migration itself rolls back as one transaction, so a skipped copy loses nothing already committed |
| Write fails (disk full, I/O error) | Transaction rolls back, cursor does not move, retry after 5 s doubling to 60 s | Status phase `error` with a code |
| A source file is unreadable | That file is `error`; others continue; retried at each full scan | Status, coverage block |
| A root or file disappears | Files become `gone`; facts stay | Status, coverage block |
| Another process holds the writer lock | `serve` starts without a collector and reads the ledger; status says the collector is elsewhere | Status |
| Catalog fails to load | Ledger does not open | Startup log line |
| Crash mid-step | The transaction holding the step, and every other step in the commit queue, never committed; their cursors are where they were and the lines are read again | Nothing to report |

## 8. State that already exists

- **`usage.sqlite` and its generations** are left exactly where they are, unopened
  and unmodified. Nothing in this design deletes, resets or migrates them.
- **The ledger starts empty** and reads whatever histories are on disk. First run on
  a machine with a large backlog serves recent files within seconds and fills in
  older ones at the backlog rate, with the gap visible in coverage the whole time.
- **Profiles** need no change; the ledger sits in the profile's existing state
  directory and reads the profile's existing roots.

## 9. Rules carried over unchanged

- Freshness is not execution state; quiet is not stopped; missing is not zero.
- The product is read-only: no mutation endpoint, no control of agents.
- Answering a query never triggers reading sources.
- Approved physical roots are the only authority to read.
- Loopback by default, with Host and Origin checks.
- Cost is a list-price estimate and is labeled as one.
- Deploying to the host, restarting the service and touching retained host state
  need the owner's separate authority.
- Test fixtures are synthetic: they reproduce counting and linkage cases, never
  conversation content.

## 10. What done looks like

1. On this workspace's own histories, `ledger sync` then `ledger session <id>` shows
   a Fable 5.2 coordinator and its Sonnet, Haiku and Opus workers with requested,
   resolved and observed models, and the token totals equal an independent recount
   (group lines by response id, take the greatest output) exactly.
2. Running `ledger sync` again with no new bytes commits nothing: the generation is
   unchanged.
3. Appending to a transcript causes exactly the appended bytes to be read.
4. Killing the collector mid-backlog and restarting ends with totals identical to an
   uninterrupted run, and `ledger verify` passes.
5. A transcript read twice, in two orders, and after truncation yields identical
   facts.
6. With live agents appending continuously, status reaches `idle` between writes and
   recent usage appears in the dashboard within 10 seconds.
7. The coordinator list and a session detail answer in under 50 ms on a ledger of
   one million responses.

## 11. Not covered

- Importing the October index ([OQ-L3](#OQ-L3)) and deleting the old engine
  ([OQ-L4](#OQ-L4)).
- Judging coordination quality. The ledger measures usage by role; whether the
  parent delegates well is a human reading.
- Observing headless or other-client calls that leave no history file.
- Reconciling against AWS invoices; the offline billing tool keeps that job.
- New harness formats beyond Claude Code and pi.
- pi's requested model and effort for each launch. They are in
  `subagent-artifacts/<runId>_<agent>_meta.json`, which names the parent session but
  not the child session, so joining a launch to a child run needs the artifact
  transcript's rows matched to the child's. That join is exact but not built.
- Auxiliary usage that nothing this collector reads records with usage (2026-11-17):
  - pi work-control logs on the host, which sit outside every approved root.
  - Work-control records with no session id.
  - Claude Code cloud-usage `claude-v1` files and the host's `.bedrock-spend/claude-v1`
    recorder files, whose records carry no `collector.api_request`.
  - pi transport-attempt and event logs, which carry no usage or repeat the session files.
  - pi run nesting below a grandchild, which is deeper than the walk's eight levels.
- Host deployment.

## 12. Alternatives considered

| Alternative | Verdict |
| :--- | :--- |
| Repair the existing pipeline | Rejected. Its completion gate is the design; live-appended sources defeat it by construction, and it has no place for run linkage. |
| DuckDB or Parquet files for analysis | Rejected. Needs cgo or a second process; with rollups maintained at write time there is no heavy query left to accelerate. |
| ClickHouse or another server | Rejected. A database service to operate for a single-user, loopback tool. |
| Prometheus-style metrics and an exporter | Rejected. Per-session labels are unbounded cardinality, and counters cannot express "the same response, seen again, with a larger count". |
| Harness telemetry export (OpenTelemetry) as the source | Not now. It needs every jail configured to export to the host, has no history, and records no launch linkage. A telemetry source could feed the same ledger later. |
| Recompute on demand from transcripts | Rejected. It is what the sending analyst's scripts do; it costs a full read per question and cannot back a live view. |

## Open Questions

1. 💬 **OQ-L1: May the local coordinator views show session and agent ids?**

   Matt has two coordinator sessions running and wants the cost of one of them since
   it switched models. He opens the Coordinators tab or runs
   `tokenbadger ledger coordinators`. Today the only usage interface deliberately
   leaves out every session, request and event id, a privacy rule written for a
   projection that might be shown or shared. Without an id he cannot say which
   session he means or match it to the session he is looking at in a terminal.

   - **A — Show ids on the local views only.** The list and detail show the session
     id and each worker's agent id; the existing usage page and its API stay id-free.
     A screenshot of the Coordinators tab would contain those ids.
   - **B — Never show ids.** Sessions appear as workspace, start time and model. Two
     sessions started in the same minute in one workspace are told apart only by
     their numbers, and nothing can be pasted into a command.

   <!-- vantage: question id=OQ-L1 leaning="Show ids on the local views only — the ids are random strings with no content, and the view is unusable for picking a session without them." -->

   _Leaning:_ Show ids on the local views only — the ids are random strings with no content, and the view is unusable for picking a session without them.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-L2: Should a worker row show the short task label its launcher wrote?**

   Matt opens a coordinator with nine workers and wants to know which one burned the
   most. Each launch records a three-to-five-word label written by the coordinating
   model, such as "Verify published model prices". Today the product stores no text
   that came from a prompt or a tool call, and that label is tool-call text.

   - **A — No label.** Workers are told apart by agent type, requested model, start
     time and order. Matt matches a row to a task by its start time.
   - **B — Store and show the label.** Rows read as tasks at a glance. The ledger
     then holds model-written text that can name customers, files or intentions, and
     the privacy rule gains an exception.

   <!-- vantage: question id=OQ-L2 leaning="No label — it keeps the rule that nothing prompt-derived is stored, and start time plus model is enough to find a worker." -->

   _Leaning:_ No label — it keeps the rule that nothing prompt-derived is stored, and start time plus model is enough to find a worker.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-L3: Should October's usage be carried into the new store?**

   Matt upgrades the host and opens the usage page to look at all-time spend. The
   old index holds priced usage up to 2026-10-13, some of it from transcripts the
   harness may have deleted since. The new store reads what is on disk now, so any
   usage whose transcript is gone is absent from its totals.

   - **A — Leave the old index untouched and do not import.** All-time totals start
     from the oldest transcript still on disk and say so. The old file stays where it
     is and can still be read by the old binary.
   - **B — Import it once.** All-time totals include October. This needs a one-time
     importer, owner-run against retained host state with a backup, and imported
     rows have no run linkage.

   <!-- vantage: question id=OQ-L3 leaning="Leave it untouched and do not import — the live coordinator question does not need October, and an importer can be added later without redesign because the old file is never modified." -->

   _Leaning:_ Leave it untouched and do not import — the live coordinator question does not need October, and an importer can be added later without redesign because the old file is never modified.

   **Answer:**
   > _(empty — fill in when decided)_

4. 💬 **OQ-L4: When is the old indexing engine deleted?**

   Matt runs `tokenbadger activity serve` after this lands. The new collector runs and the
   old indexing engine is no longer started, but its 17,000 lines and their tests
   are still in the repository, still compiled, and the offline billing tool still
   uses its pricing code.

   - **A — Delete the ingestion half after the host has run the new collector for a
     week.** Until then a bad surprise can be compared against the old code. The
     test suite stays slow in the meantime.
   - **B — Delete it in the same change.** The repository is smaller and the test
     suite faster at once, and there is nothing to compare against if the new numbers
     look wrong.
   - **C — Keep it indefinitely.** Nothing is lost, and every change keeps paying for
     tests of code nothing runs.

   <!-- vantage: question id=OQ-L4 leaning="Delete the ingestion half after a week of host use — the comparison is worth one week and not more." -->

   _Leaning:_ Delete the ingestion half after a week of host use — the comparison is worth one week and not more.

   **Answer:**
   > _(empty — fill in when decided)_

5. 💬 **OQ-L5: Should Copilot cost be folded into the metered totals?**

   Matt opens the Coordinators tab to see what a coordinator and its workers cost
   this week, and some of its pi workers ran on GitHub Copilot. Today the session's
   cost shows the Bedrock list-price estimate, and a separate subscription line shows
   the Copilot tokens with their estimate at Copilot's published rates. Adding the
   two is the cost he wants, but the first number is the one compared against the
   AWS bill.

   - **A — Keep them apart.** The cost figure stays Bedrock-only and can be checked
     line for line against the AWS bill. Matt adds the subscription line's estimate
     himself to see the whole.
   - **B — Fold Copilot into the cost.** One figure shows everything that bills by
     token. It no longer matches the AWS bill, and a Copilot model without a rate
     makes the whole cost partial.

   <!-- vantage: question id=OQ-L5 leaning="No: metered totals are reconciled against the AWS bill." -->

   _Leaning:_ No: metered totals are reconciled against the AWS bill.

   **Answer:**
   > _(empty — fill in when decided)_

## Decision Ledger

| ID | Decision | Date | Built |
| :--- | :--- | :--- | :--- |
| D-L1 | Build proceeds on the open questions' leanings; a ruling may send work back (owner, 2026-11-16: "implement without delay ... we can go back and change"). | 2026-11-16 | n/a |
| D-L2 | Subscription Claude usage is counted in tokens and reported apart, never priced, until a pricing proxy exists (owner, 2026-11-16: "for now just count those in tokens and identify them separately"). The [billing channel](#terms) carries it. | 2026-11-16 | yes, schema 2 |
| D-L3 | GitHub Copilot responses are priced at Copilot's published rates and reported beside subscription tokens, apart from metered cost, on the owner's approval. They stay in the `subscription` [billing channel](#terms) ([§3.3](#33-pricing-happens-once-at-merge)). | 2026-11-18 | yes, schema 6 |
