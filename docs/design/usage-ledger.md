---
title: "A usage ledger that can tell a zero from an unknown"
status: in-review
tags: [design, usage, cost, observability, post-hoc]
summary: "A post-hoc usage ledger and cost-optimization base for LLM inference across this machine's agent homes: a normalized event carrying per-field fidelity, nullable actual and shadow cost, an explicit dedupe identity, and provider reconciliation."
vantage:
  status-chip: true
---

# A usage ledger that can tell a zero from an unknown

**Status:** DESIGN, 2026-09-21; partially built. The event model, null-vs-zero fidelity,
identity rule and aggregate coverage vocabulary ship in `internal/local/evidence.go`,
`internal/aggregate/` and `internal/pricing/`, read-only through `cmd/tokenbadger/collect.go`.
The persistent SQLite store in [§9](#9-storage-and-one-writer) does not exist (`go.mod` has no
SQLite dependency), so [OQ-2](#OQ-2) and [OQ-6](#OQ-6) still gate it. Evidence verified across
this machine's agent homes 2026-09-21 ([§16](#16-evidence-index)).

> **In short.** Every usage event carries a value *and* a fidelity for each token field, because in this environment a missing count and a genuine zero are written identically — so the ledger's first property is that it never silently turns an unknown into a zero, in the event, in a price lookup, or in an aggregate.

**Why it matters.** The status quo is worse than having no numbers. One transcript alone reports three different output-token totals for the same session (43,450 raw, 12,940 deduped, 18,783 self-reported) and a dollar figure priced at an unexplained $25.00/Mtok, while every input and cache token is structurally zero; summing that produces a plausible-looking bill that is wrong in several directions at once.

**The shape.** Per-source adapters normalize each store into one immutable usage event; a pricing resolver attaches a shadow cost from a versioned price table; a single-writer SQLite ledger (the [OQ-2](#OQ-2) lean) holds events, source cursors, price rows and reconciliation findings; a reconciler compares derived estimates against provider billing APIs where one exists, and the same events feed post-hoc cost advice on provider, caching and model choice — analysis, never enforcement.

**Cost.** It forecloses live enforcement by construction — by the time an event is in the ledger the request is over. (Enforcing which models an agent may call is a separate policy layer with its own question, [OQ-7](#OQ-7), and is not foreclosed here.) It commits us to maintaining one adapter per store against format drift, and to a price table that must be kept current or shadow cost goes null.

**Start at [§4.2](#42-fidelity-per-token-field)** — per-field fidelity is the idea the rest of the document earns. The field inventory in [§4.1](#41-fields) falls out of it.

**Needs your ruling:** [OQ-1](#OQ-1), [OQ-2](#OQ-2), [OQ-4](#OQ-4), [OQ-5](#OQ-5), [OQ-6](#OQ-6), [OQ-7](#OQ-7), [OQ-8](#OQ-8), [OQ-9](#OQ-9), [OQ-10](#OQ-10).

**Reads with:** the [companion implementation sketch](usage-ledger-plan.md), open beside this doc (build order, adapter detail, library notes — a parking lot, not a hand-off; it makes no decisions), [corpus inventory](../reference/corpus-inventory.md) (what the in-scope corpus contains), and [data sufficiency](../research/data-sufficiency.md) (what that corpus can and cannot answer).

---

## 1. Goal

Build a local, post-hoc usage ledger for LLM inference that serves two goals from evidence already on disk.

**Goal one — accounting.** Answer three questions, and reconcile the first two against provider billing where a provider exposes it:

1. **What was used** — tokens, per session, project, model, agent and credential.
2. **What it would have cost** — a shadow cost at list API rates, for every event, including subscription and marketplace traffic that produces no dollars.
3. **What it did cost** — an actual cost, present only where a real dollar figure exists, and explicitly absent where none does.

**Goal two — cost and usage optimization (added 2026-09-21).** Use the same events to advise on **provider choice, caching strategy and model choice**. Optimization here means **post-hoc analysis producing advice**: the ledger reads history and recommends, it never enforces and never steers traffic mid-flight. The [§2](#2-non-goals) non-goals still stand — no budget gate, no in-path proxy, no redirecting requests. This is not a second pipeline: the optimization goal competes with the accounting goal for the same event data, which is why the coverage, fidelity and dedupe rules below are stated as invariants rather than reporting conveniences. A number good enough to bill against is the number an optimization claim needs.

Five principles constrain every decision below. They are numbered so later sections and sibling documents can cite them.

- **P1. Fidelity over completeness.** An unknown is recorded as unknown. Supplying a plausible number where the source has none is a defect, not a convenience.
- **P2. Observations are immutable; derivations are recomputed.** A raw event is written once and never edited. Shadow cost and aggregates are derived and may be recomputed as prices and rules change.
- **P3. Never in the path.** Ingestion is read-only and asynchronous. The ledger never sits between an agent and a provider, never changes a request, and never blocks a caller.
- **P4. One writer per piece of state** ([§9](#9-storage-and-one-writer)).
- **P5. Coverage is part of every answer.** An aggregate reports how much of its input was observed, never only a total.

## 2. Non-goals

These are out of scope, not by omission. The 2026-09-21 rulings set two goals — post-hoc accounting and post-hoc cost optimization ([§1](#1-goal)) — and explicitly deprioritize quota watching; the remaining rows follow from those goals or from the wire-bridge's own contract, and each names its basis.

| Out of scope | Why |
| :--- | :--- |
| Live enforcement or budget gates | Not the goal: a post-hoc ledger cannot act on a request it sees after the fact. |
| Rate-limit pacing or throttling | A consequence of the post-hoc goal — the design does not centre on it — and the relevant data (usage percentages) is not stored on disk anyway; it is read live from credentials. |
| Redirecting traffic mid-flight | A consequence of the post-hoc goal: the ledger reads history, it does not steer requests. |
| A proxy or gateway in the request path **as this project's accounting source** | Outside the post-hoc goal, and the ledger must never depend on an in-path component. Note carefully what the constraint is: the wire-bridge's contract restricts *the bridge*, and says nothing about a separate gateway someone might run elsewhere. A gateway adopted for policy is [OQ-7](#OQ-7), not a non-goal. |
| Enforcing which models an agent may call | Not an accounting concern, and deliberately not this layer's job. The need is real and lives at a different layer ([OQ-7](#OQ-7)). If a gateway is adopted to satisfy it, its logs are an opportunistic extra source — never the source of record. |
| Modifying the wire-bridge to record usage | It is a yolo-owned component configured outside this repo, and its design forbids body logging and caching ([§3.4](#34-what-the-wire-bridge-preserves)). |
| Per-prompt content analysis / semantic attribution | Not needed for cost or attribution by project, model and session. Content retention is a separate question ([OQ-5](#OQ-5)). |
| Cross-machine aggregation (a second computer) | v1 reads this machine's agent homes only — every project jail's home plus the host's own homes ([§14](#14-decision-ledger), [OQ-3](#14-decision-ledger)). A second computer is out of scope. |
| Real-time dashboards | Read-only queries over a file are enough; "live" is not a requirement of post-hoc analysis. |

## 3. What exists today

This design is grounded in what is actually on disk across this machine's agent homes, measured 2026-09-21. Nothing here is aspirational.

The topology matters to the interpretation. `ANTHROPIC_BASE_URL` points at `http://127.0.0.1:8214`, yolo's **wire-bridge**: an Anthropic-messages endpoint that translates to upstream OpenAI-shaped providers (here, Kilo's gateway). So the agents in play write transcripts whose accounting reflects what the bridge emitted, which is not necessarily what the upstream charged. `~/.pi/agent/sessions/` shows provider `kilo`, model `deepseek/deepseek-v4.1-flash`.

**The in-scope corpus is now the whole machine (2026-09-21 scope change).** Every project jail keeps its own agent home, and the host keeps its own; both are read-only here. That is ~45 jail homes under `/ctx/code/*/.yolo/home/` and `/ctx/projects/*/.yolo/home/`, plus the host homes mounted at `/ctx/.claude`, `/ctx/.codex`, `/ctx/.pi` and `/ctx/.gemini`. Measured across it: ~2,939 Claude transcripts (~2.5 GB), ~66 Codex rollouts (~566 MB), ~41 pi sessions (~31 MB) plus 41 workflow-run JSON files, and agy (Antigravity) stores (~226 transcript files plus ~115 conversation databases). Cross-machine aggregation — a second computer — stays out of scope. The full inventory, per-store counts, sizes and date ranges live in [corpus inventory](../reference/corpus-inventory.md); what each store can and cannot answer, and its per-store token/cost coverage, is in [data sufficiency](../research/data-sufficiency.md). Several of the jail-local blind spots below are narrower corpus-wide, so the corpus-wide characterization in those two documents is the one to build against.

The stores in this jail are five, in three agent families (the in-scope corpus adds Codex and agy):

| Store | Path | Volume | Accounting it carries |
| :--- | :--- | :--- | :--- |
| Claude Code transcripts | `~/.claude/projects/-workspace/*.jsonl` | 1 file, 168,994 bytes, 88 lines | Anthropic-shaped `usage`, values gutted ([§3.1](#31-blind-spot-one-claude-zeroes-its-own-accounting)) |
| Claude Code state mirror | `~/.claude/claude.json` | `projects["/workspace"]` | `lastCost`, `lastTotalOutputTokens` — a second channel, contradicting the transcript |
| pi sessions | `~/.pi/agent/sessions/--workspace--/*.jsonl` | 1 file, 479,994 bytes, 81 lines | Full-fidelity tokens, zero cost until priced, then a local-table estimate ([§3.2](#32-blind-spot-two-pi-has-tokens-but-no-price)) |
| Copilot session-state | `~/.copilot/session-state/*/events.jsonl` | 62 dirs, 44 files, 27,824 events, 33,889,433 bytes | Compaction accounting only ([§3.3](#33-blind-spot-three-copilot-carries-neither)) |
| Copilot session-store | `~/.copilot/session-store.db` | 44 sessions, 875 turns, 34,705,408 bytes | No token, cost or model column anywhere |

These stores cover different eras and do not join: the two Copilot stores share **zero** session ids, and the Claude and pi sessions do not overlap in time (Claude's last record is 2026-09-20T22:16:59.659Z; pi's session begins 2026-09-21T00:51:10.309Z).

### 3.1 Blind spot one: Claude zeroes its own accounting

In `~/.claude/projects/-workspace/8a758dc3-971a-48e1-a905-85f1deb2cfd5.jsonl`, all 26 assistant records carry `input_tokens: 0`, `cache_creation_input_tokens: 0` and `cache_read_input_tokens: 0`, with only `output_tokens` populated. The schema is intact and the values are not.

Three further problems compound it:

- **Duplication.** Claude writes one record per content block (`apiBlockIndex` 0 through 5), each repeating the **full response usage**. There are 26 assistant records but only 7 unique `message.id` values. Summing the raw field gives 43,450 output tokens; deduping by `message.id` gives 12,940 — a 3.36x overcount. Per-block sums are `{0: 12940, 1: 8005, 2: 8005, 3: 8005, 4: 4914, 5: 1581}`.
- **A contradictory cost record.** The file's last two lines are `cost-state` records reporting `totalCostUSD: 0.469575` with `modelUsage["deepseek/deepseek-v4.1-flash[1m]"].outputTokens = 18783` and `hasUnknownModelCost: true`. The figure is mirrored in `~/.claude/claude.json`. It matches neither the raw nor the deduped sum, and no subset of the 7 distinct per-message output values sums to it. The implied price is exactly $25.00/Mtok.
- **No request id.** Claude's records contain no `requestId` field at all.

The practical consequence: a naive scraper inflates a number that is already missing its input and cache components, and any actual-cost column taken from `cost-state` is a provenance-unknown estimate that the agent itself flags as unknown.

### 3.2 Blind spot two: pi has tokens but no price

In `~/.pi/agent/sessions/--workspace--/2026-09-21T00-51-10-309Z_01a0c172-0564-7233-9947-44ca9f940874.jsonl`, 29 assistant messages carry full-fidelity counters:

| Field | Total |
| :--- | ---: |
| input | 57,087 |
| output | 35,404 |
| cacheRead | 1,182,336 |
| cacheWrite | 0 |
| reasoning | 15,641 |
| totalTokens | 1,274,827 |
| cost.total | 0 at first read; a nonzero local-table estimate once a price row exists |

Messages carry `provider: kilo`, `model: deepseek/deepseek-v4.1-flash`, `api: openai-completions`. The zero cost on these 29 records is not a free model, and it is no longer a standing catalogue gap: it is a **price-table miss that was repaired on 2026-09-21 at 12:15:13 -0400 (16:15:13Z)**. `~/.pi/agent/models-store.json` still declares only `cerebras`, `zai` and `anthropic` (no `kilo` provider, no `deepseek` substring), but `~/.pi/agent/models.json` now carries a `kilo -> deepseek/deepseek-v4.1-flash` row with `cost {input:0.3,output:1.2,cacheRead:0.006,cacheWrite:0}`. Records written after the row existed carry a nonzero `cost.total` computed from it, while the earlier records stay 0 ([local sources](../reference/local-sources.md#blind-spot-2--pis-tokens-are-complete-but-its-price-lookup-misses) records the live split). That nonzero figure is a **shadow cost from pi's own price table**, never an actual charge. Each assistant message carries a unique `responseId` in the `gen_01…` namespace.

### 3.3 Blind spot three: Copilot carries neither

Copilot's accounting exists only as compaction bookkeeping. Across 27,824 events in 44 `events.jsonl` files, the token-ish fields are `compactionTokensUsed.{input,output,cachedInput}` (26 records), `preCompactionTokens` (26), and `toolTelemetry.metrics.responseTokenLimit` (1,317, a tool-result truncation budget, not model usage). There are no per-request tokens and no cost.

`~/.copilot/session-store.db` is worse for our purposes: `sessions` (id, cwd, repository, branch, summary, created_at, updated_at, host_type) and `turns` (id, session_id, turn_index, user_message, assistant_response, timestamp) have **no token, cost or model column anywhere**, and a sweep of every table finds none. Repository and branch attribution is better here than anywhere else — 19 distinct repositories, `session_refs` holding 355 commit SHAs — but the numbers must come from the provider, not from disk.

The two Copilot stores cover disjoint eras with zero shared session ids: session-state spans 2026-02-13 to 2026-02-17, the database 2026-02-28 to 2026-04-07, and only 28 of 44 database sessions have any turns. Model strings differ in kind from the other agents too — bare vendor names (`gpt-4.1`, `claude-opus-4.6`) with no marketplace path.

### 3.4 What the wire-bridge preserves

A read of the running bridge's source (pinned as `/nix/store/0530i3gyzj32msyjzjj0342fc1md28w2-source`, wirebridge hash `c73e83add1e4`) explains the zeroes. The short version, with anchors:

- **Non-streaming, OpenAI route.** `internal/wirebridge/response.go:58-63` maps upstream `prompt_tokens` to `input_tokens` and `completion_tokens` to `output_tokens`, and nothing else. The emitted `anthropicUsage` struct (`response.go:118-120`) has exactly those two fields, so cache-read and cache-creation tokens are **never** represented. Absent upstream usage is defaulted to zeros (`response_test.go:36`, `"missing usage maps to zeros"`).
- **Streaming, both routes.** `message_start` always carries a zero-value usage struct (`stream.go:221`). The OpenAI stream translator never reads `input_tokens` at all, and its `message_delta` usage struct (`stream.go:316-317`) has only `output_tokens` — so streamed input tokens are unconditionally lost. Output tokens are captured only from a chunk before the finish chunk, because `stream.go:68-69` discards every chunk after `finished` is set; a usage-only trailing chunk (`choices: []`, which the code itself calls "the standard final chunk", `stream.go:91-92`) arriving after the finish chunk is therefore dropped — the ordering the bridge's own research note calls standard. Which ordering the in-use upstreams actually emit was not observed live. The bridge never sends `stream_options.include_usage` (`request.go:107-118`).
- **Contract and constraints.** The design doc's contract row says usage is "map through" (`docs/reference/wire-bridge.md:221`) — permitted, not recorded. The bridge is "Not a gateway… no budgets" (`:80-81`), "a stateless proxy… no shared mutable state after boot" (`:284`), and forbidden to "log request or response bodies, or the key; never cache bodies to disk" (`:289`). Its only per-request record is a stderr line of method, path, status and duration (`internal/wirebridged/handler.go:136-137`). `count_tokens` refuses rather than estimating (`docs/reference/wire-bridge.md:232-234`, WB-D14).

The bridge is a **chokepoint that deliberately records nothing**, and its stream path structurally loses input and cache accounting. It is not the recorder this project needs ([§10](#10-alternatives-considered)).

## 4. The unit of record

The ledger's atom is a **usage event** *(coined here)*: one immutable record of one upstream model response as observed by one source. "One response" is the unit, not one token and not one session, because it is the finest grain the sources agree on and the grain at which deduplication is meaningful.

### 4.1 Fields

| Field | Meaning | Nullable | Notes |
| :--- | :--- | :--- | :--- |
| `event_id` | Ledger-assigned stable id | no | Assigned once; never reused. |
| `dedupe_key` | Canonical request identity | no | `gen_*` upstream id when present, else the fallback composite ([§6](#6-identity-and-deduplication)). Unique. |
| `occurred_at` | When the response completed, UTC | no | ms precision where the source has it; see the granularity column below. |
| `timestamp_granularity` | `ms` \| `s` \| `day` \| `unknown` | no | Never assume ms: an aggregate bucketed by hour must not silently treat a day-granularity row as hour-precise. |
| `agent` | Producing agent family | no | `claude-code`, `pi`, `copilot-cli`, or an explicit `unknown`. Never inferred from a model name. |
| `source_store` | Which store it came from | no | Distinguishes the two disjoint Copilot eras and the Claude mirror. |
| `source_record_id` | Native id within the store | yes | Claude `message.id`, pi record `id`; Copilot has none. |
| `session_id` | Native session id | yes | Namespaced by `source_store` — Copilot session ids are not unique across the two stores. |
| `project`, `repository`, `git_branch`, `cwd` | Attribution dimensions | yes | Copilot's database supplies repository and branch; pi has neither; Claude has branch only. |
| `model_id_reported` | Model string exactly as the agent wrote it | no | May be a marketplace path, a vendor name, or an alias. Stored verbatim; normalization is a separate, versioned mapping. |
| `provider_id_routed` | Provider the request was routed to | yes | pi records `kilo`; Claude and Copilot record none. |
| `credential_id` | Which credential paid for the request | no | An opaque local label (e.g. the env var *name*, never its value). Determines the billing regime. |
| `billing_regime` | `metered` \| `subscription` \| `marketplace` | no | Attached to the credential. |
| `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens`, `reasoning_tokens` | Counts | yes | Each with its own fidelity ([§4.2](#42-fidelity-per-token-field)). Null, never 0, when unavailable. |
| `total_tokens_reported` | Source's own total, verbatim | yes | Recorded for cross-checking only. Never summed into cost or into other aggregates. |
| `cost_actual` | Dollars actually incurred, USD | yes | Null is a real value ([§4.3](#43-what-null-means)). |
| `cost_actual_state` | `known` \| `not_yet_reconciled` \| `none_by_regime` | no | Disambiguates a null. |
| `cost_shadow` | What it would have cost at list API rates, USD | yes | Null when no price row matches. |
| `price_version` | Price-table version used | yes | Set together with `cost_shadow`; empty when shadow is null. |
| `ingested_at`, `ingest_run_id`, `schema_version` | Bookkeeping | no | For reproducibility and re-derivation. |

The counterpart, and what the event deliberately **omits**: no prompt or completion text, no tool arguments, no credential values, no request bodies. Token fields are siblings of content in the Claude and pi schemas, so the ledger is extractable without reading content at all. This is what makes [P3](#1-goal) more than an aspiration.

### 4.2 Fidelity per token field

**Fidelity** *(coined here)* is a per-token-field label saying how the value came to exist. It is not a general data-quality score and not a confidence percentage; it is a three-valued claim about provenance.

| Fidelity | Value | Meaning |
| :--- | :--- | :--- |
| `observed` | a number | The source reported this field **and** its route is known to preserve it. A genuine zero is `observed`. |
| `estimated` | a number | A number was computed, with a named basis (a local price table, a reconstruction, an agent self-report). |
| `unavailable` | null | The field was not produced, or its route is known to destroy it. |

The load-bearing rule, and the reason the label exists:

> Each token field stores a `{value, fidelity}` pair. A field is only `observed` when the adapter's route knowledge says the source preserves it. **A zero is not evidence of observation.**

Applied to the measured blind spots, concretely:

- Claude's `input_tokens: 0` is `unavailable`, because the bridge zeroes it on this route ([§3.4](#34-what-the-wire-bridge-preserves)). Its `output_tokens` is `observed`, because the route does pass it through.
- Claude's `cost-state.totalCostUSD` is `estimated` with basis `agent-self-report`, and `hasUnknownModelCost:true`, never `cost_actual = known`. Its unexplained 18,783 output tokens is why: the ledger's own deduped count is 12,940.
- pi's `input`, `output`, `cacheRead` and `reasoning` are `observed`; its `cacheWrite: 0` is `observed` (pi reports the field and the route preserves it — this is a real zero); its `cost.total` is never an actual cost: records written before a price row existed report 0 (a price-table miss, `unavailable`), and records written after it report a nonzero **shadow** cost `estimated` from pi's own table (the row added in [§3.2](#32-blind-spot-two-pi-has-tokens-but-no-price)), never `cost_actual = known`.
- Copilot contributes no token fields; anything there is `unavailable` until a provider API supplies a number, at which point it is `observed` but attributable only to a session or day, not a request.

Fidelity is assigned by the adapter, from explicit per-source, per-route rules that are part of the adapter's definition. It is never inferred downstream. If a route's behavior changes, the adapter's rule is versioned and revised — the events already written keep the fidelity they were written with.

### 4.3 What null means

Null is a first-class value here, and it means different things in each direction. Every null is disambiguated by a companion field rather than left to be guessed.

| Field | Null means | Never means |
| :--- | :--- | :--- |
| a token field | fidelity is `unavailable`: no count exists, or the route destroys it | zero tokens consumed |
| `cost_actual` with `none_by_regime` | this regime produces no dollar figure — a subscription or marketplace credential, by design | free |
| `cost_actual` with `not_yet_reconciled` | a dollar figure may exist at the provider; we have not fetched it | no charge |
| `cost_actual` with `known` | — | the field is non-null |
| `cost_shadow` | no price row matched the model id | the model is free |
| `total_tokens_reported` | the source did not emit one | the total is zero |

Two failure modes this rules out explicitly:

- **Coalescing null to zero.** Writes must never use `COALESCE(x, 0)` anywhere in the ingest or aggregate path. This is a reviewable property of the queries.
- **Double meaning for one null.** A consumer asking "did this cost money?" must read `cost_actual_state`, not test `cost_actual IS NULL`.

### 4.4 Aggregates and null

Aggregates obey [P5](#1-goal). A sum over a set that contains unobserved fields reports three numbers, not one:

- `sum_known` — `SUM(x) FILTER (WHERE x IS NOT NULL)`
- `count_known` / `count_unavailable` — how many rows contributed and how many could not
- `coverage = count_known / (count_known + count_unavailable)`

Rules:

- If `coverage = 0`, the aggregate's value is **null**, not 0, and the report says "no observed data".
- If `0 < coverage < 1`, the sum is reported **with** its coverage; a report that shows a dollar total without coverage is a defect.
- `total_tokens_reported` is excluded from all sums; it is a cross-check field only.
- Sums that mix fidelities report the split: observed contribution and estimated contribution are separate columns.
- Deduplication happens before aggregation, never after ([§6](#6-identity-and-deduplication)).

## 5. Pricing and shadow cost

Shadow cost exists so that subscription and marketplace traffic — which produces no dollars — is comparable against metered traffic on one axis. It is always derived, never observed, and never overwrites an actual cost.

### 5.1 The price table

A single versioned table of list prices, checked into the repo, currency USD, unit **US dollars per 1,000,000 tokens** per field:

| Field | Meaning |
| :--- | :--- |
| `model_key` | A normalized model key (see below). |
| `input`, `output`, `cache_read`, `cache_write`, `reasoning` | Per-Mtok rates. A field the vendor does not price separately is set to the same rate as the corresponding base field, and the row says which. |
| `currency` | `USD`. Single-currency by decision; multi-currency is not a v1 concern. |
| `effective_from`, `effective_to` | Validity window. `effective_to` null means "current". |
| `source` | The URL and the date the row was read. |
| `version` | Monotonic table version; the whole table is stamped, and each row carries its window. |

Rows are **append-only**. A price change adds a row with a new `effective_from` and closes the old row's `effective_to`; it never edits history. This is what makes retroactive repricing answerable ([§5.3](#53-when-a-price-changes-retroactively)).

### 5.2 Matching, and what an unknown model does

Matching is a versioned process, and it has exactly three outcomes:

1. **Exact match** on `model_id_reported`.
2. **Normalized match** through an explicit alias/normalization map: strip a context-window suffix such as the `[1m]` in Claude's `deepseek/deepseek-v4.1-flash[1m]`, strip a `provider/` prefix, lowercase.
3. **No match** — `cost_shadow` is null, `price_version` is empty, and the run appends one `price_gap` row for the distinct model id. It never falls back to a nearby model's price, and never writes 0.

The worked example is pi's `deepseek/deepseek-v4.1-flash` ([§3.2](#32-blind-spot-two-pi-has-tokens-but-no-price)). pi's own catalogue miss first produced `cost.total: 0`, then — once a price row was added — a nonzero local-table estimate; the ledger must repeat neither mistake. With no price row, the event's `cost_shadow` is null and a `price_gap` row names the model. Once a row is added, shadow cost is recomputed for every affected event — the events themselves are untouched ([P2](#1-goal)).

> [!WARNING]
> A hard-coded price for an unknown marketplace model is the tempting shortcut, and it is how a ledger acquires a number nobody can source. Claude's own `cost-state` did exactly this: it priced `deepseek/deepseek-v4.1-flash` at an implied $25.00/Mtok and flagged `hasUnknownModelCost: true`. If a price is supplied, it is a table row with a source and a date, or it is null.

### 5.3 When a price changes retroactively

Repricing is a derived recomputation keyed on `price_version`:

- The repricing job recomputes `cost_shadow` for every event whose matched row's window has changed or whose previously-missed model now resolves.
- It derives a value per `(event_id, price_version)`; the prior derivation is retained so a report can say which table produced which number. Whether that derivation is a persisted row or a read-time computation is [OQ-6](#OQ-6).
- Events are never mutated ([P2](#1-goal)). There is no in-place shadow-cost edit anywhere in the system.

## 6. Identity and deduplication

The same underlying request can appear in more than one store, and Claude alone repeats one response once per content block ([§3.1](#31-blind-spot-one-claude-zeroes-its-own-accounting)). Deduplication is therefore mandatory, and it happens **before** aggregation.

### 6.1 The identity rule

- **Primary key: `dedupe_key`.** When the source carries an upstream response id, that id is the key. Claude's `message.id` and pi's `message.responseId` are the same namespace — both observed as `gen_01…` strings — so the same upstream response seen through either agent resolves to one key. This is format-verified. It was not collision-verified in this jail, whose two sessions do not overlap in time, but the full corpus does show real duplication in that namespace: one Claude session shared between two project jails contributes the same 49 `message.id` values to both, so [§6.2](#62-behavior-under-repetition-and-concurrency)'s collision handling is load-bearing, not hypothetical. No cross-agent `gen_*` collision has been observed.
- **Fallback key.** With no upstream id, the key is a deterministic composite of `source_store`, `session_id`, and `source_record_id`. Copilot participates in no upstream-id namespace, so Copilot events deduplicate only within their own store.
- **Intra-store duplication.** The Claude adapter groups assistant records by `message.id` and emits **one event per unique id**, taking the record with the largest output for that id rather than the first — per-block copies repeat the full response, but a streaming id can appear with differing partial and final usage, so the repeats are not always identical. It never sums them. This is the difference between 12,940 and 43,450 output tokens in the measured file, and between 97.6M and 159.6M across the corpus.
- **Tie-break between stores.** If two events share a `dedupe_key`, the one with the higher fidelity rank wins — a field that is `observed` beats the same field `estimated` or `unavailable`. Ties break on earliest `ingested_at`, then on `source_store` in a fixed order. The loser is not discarded: the canonical event records a `seen_in` list naming every source that observed it, so "which stores saw this" stays answerable.

### 6.2 Behavior under repetition and concurrency

- **Re-ingesting the same record** is a no-op via a `UNIQUE(dedupe_key)` constraint and an upsert that only ever enriches `seen_in`.
- **A genuine collision** (same `gen_*` key, different fields) increments a `dedupe_collision` counter and records both source references; it never silently drops one. If collisions turn out to be common, the identity rule is reopened with evidence.
- **Concurrency** is serialized: exactly one ingest process writes events ([§9](#9-storage-and-one-writer)). No cross-process dedupe race can arise.
- **Attribution merging.** When two events share a key but carry different attribution (one has `repository`, the other `git_branch`), the canonical event takes the union, marking each dimension's provenance; it never invents a value.

## 7. Ingestion

### 7.1 Trigger

Ingestion is triggered **on demand** (`ingest run`, the default and only required mode) and, optionally, on a **timer with a default interval of 15 minutes** (unit: minutes, configurable; `0` disables the timer). There is no in-path trigger and no write-triggered trigger. A single run is bounded and exits.

### 7.2 Incremental and idempotent cursors

Each source has a `source_cursors` row:

| Field | Meaning |
| :--- | :--- |
| `source_store`, `path` | The file or database. |
| `file_identity` | Inode and, for databases, the `schema_version`. |
| `last_offset` or `last_record_id` | Position: byte offset for append-only JSONL, monotonic row id for SQLite. |
| `last_ingested_at` | For reporting only. |

The rule: **advance the cursor only to the last fully-processed, committed record, and only inside the same transaction that writes its event.** A crash between event write and cursor write is impossible; a crash after both is a no-op on rerun.

Sources already on disk on first run are read from offset 0 / first record; this is the backfill. The ruled scope is every agent home on this machine — all project jails plus the host's own homes — backfilled in full; a second computer is out of scope ([§14](#14-decision-ledger), [OQ-3](#14-decision-ledger)).

### 7.3 Failure paths

Every step has a named failure behavior. The default posture is **fail that source only, never the run, and never block on unreadable input**.

| Stage | Happy path | On failure | Observable |
| :--- | :--- | :--- | :--- |
| Source discovery | Glob matches files | No files match | `source_absent` recorded; run continues. |
| Source open | Read-only (`mode=ro`) | Locked / permission denied | `source_unreadable`; cursor unchanged; run continues. |
| Line read | Complete lines up to the last newline | Trailing partial line | Partial line left unread; cursor stops before it; retried next run. Not an error. |
| JSON parse | Object decoded | Complete but malformed line | `quarantine` row with path and offset; line skipped; cursor advances past it. |
| Schema check | Required fields present | Fingerprint mismatch | `schema_drift` finding; **that source's cursor stops advancing**; other sources continue. |
| Identity | `gen_*` present | No upstream id | Fallback composite key used; no error. |
| Dedupe | New key | Key already present | Upsert enriches `seen_in`; no duplicate row. |
| Price lookup | Row matched | No row | `cost_shadow` null; one `price_gap` row per distinct model id. |
| Commit | Transaction commits | Crash / busy | SQLite `busy_timeout` default 5,000 ms; on timeout the run aborts cleanly and reruns from the last committed cursor. |

Additional rules:

- **Degenerate inputs.** Zero events across all sources is a successful run reporting `0 ingested`. An empty session contributes no events. A record with no timestamp is rejected to `quarantine`, not defaulted to "now". A source larger than the per-line maximum (default 8 MiB, unit bytes) is quarantined at that line and the cursor advances.
- **Source removed or renamed.** A previously-seen path that disappears is reported as `source_missing`; its events are retained (the ledger is history, not a mirror of disk).
- **Format drift is fail-closed per source.** Guessing at a changed schema is how a ledger silently ingests zeros. The run reports the drift and the source stalls until its adapter is updated.
- **Forbidden behavior.** Ingestion must never write to a source store (databases are opened read-only), never read credential files such as `~/.copilot/config.json` (which holds a plaintext GitHub OAuth token — adapters whitelist fields), never hold a file open across runs, and never emit an event with a null `dedupe_key`.

## 8. Reconciliation

Reconciliation compares what the ledger derived against what a provider says it billed, and its primary product is a **finding**, not a pass/fail.

### 8.1 Bucketing and the drift metric

Both sides are bucketed by `(provider, UTC day, model)` and compared per bucket:

- `token_drift = observed_tokens - billed_tokens`
- `cost_drift = observed_shadow_cost - billed_cost`
- `drift_ratio = cost_drift / billed_cost`, defined only when `billed_cost > 0`

A bucket is **matched** when both sides are non-null and `|drift_ratio| <= 0.02` and `|token_drift| / billed_tokens <= 0.02` (defaults, unitless ratios; configurable). Everything else produces a finding.

### 8.2 Failure looks like a named row

A reconciliation failure is a row in `reconciliation_findings`, never an exception and never silence:

| Reason class | Condition |
| :--- | :--- |
| `price_mismatch` | Tokens match within threshold but cost drifts — the price table is wrong. |
| `missing_events` | Billed tokens exceed observed; local stores saw only part of the traffic. |
| `double_count` | Observed exceeds billed beyond threshold; a dedupe or adapter bug. |
| `bucket_misalignment` | Totals match across a window but not day by day — a timezone or granularity error. |
| `no_provider_api` | The provider exposes no usage API; recorded once per provider, not per run. |

A clean run with zero findings writes zero finding rows. A run whose provider API is unreachable writes a `no_provider_api` or transport finding — never "0 discrepancies".

### 8.3 What is reachable from here

Only some providers expose a post-hoc dollar or token API, and the ones with the strongest APIs are the ones whose credentials are absent from this jail.

| Provider | Post-hoc API | Reachable in this jail |
| :--- | :--- | :--- |
| OpenRouter | Per-generation and per-day activity with dollars | No key present |
| Anthropic (org) | Usage and Cost APIs, tokens and cents | No admin key; the credential here is subscription OAuth |
| OpenAI (org) | Usage and Costs APIs | No admin key; only ChatGPT OAuth for Codex |
| GitHub Copilot | Billing usage reports, **including a user-level path** | Plausible — a CLI login exists; enhanced-billing access unverified |
| Kilo | No documented usage endpoint; tracks per-request cost server-side but exposes none | Console only |
| Cerebras | No usage/cost API; a Prometheus endpoint exists for dedicated endpoints only | Console CSV only |
| z.ai | No usage/cost API | Console only |

So reconciliation is **per-provider and optional**. Adding a provider API later adds rows to a derived table and never touches events. The Copilot user-level billing endpoint is the one in-principle path to actual dollars for an individual account; whether this jail's login can call it is unverified, and that is part of [OQ-4](#OQ-4).

## 9. Storage and one writer

The lean for the v1 store, pending [OQ-2](#OQ-2), is a single SQLite database in WAL mode. It is one file, it handles the write volume of a personal ledger, and its uniqueness and transaction guarantees carry the idempotency rules above without a separate dedupe pass.

| State | Sole writer | Readers |
| :--- | :--- | :--- |
| `events` (immutable) | the ingest run | everyone, read-only |
| `source_cursors`, `quarantine`, `ingest_runs` | the ingest run | reconciler, reports |
| `price_rows` (append-only) | the pricing job | ingest, reports |
| `reconciliation_findings` | the reconciler | reports |
| derived shadow-cost and aggregate views | [OQ-6](#OQ-6) decides whether the pricing job persists rows; aggregate views are computed on read | everyone |

Rules:

- Readers open the file read-only; the ingest process is the only writer, and it runs at most once at a time.
- `PRAGMA busy_timeout` default 5,000 ms; `journal_mode=WAL` so reports read during ingest.
- All writes for a record and its cursor happen in one transaction.
- No mutable counters. Anything that looks like a running total is a view over `events`, recomputed, so a bug in aggregation is fixable by redeploying a query rather than repairing state.
- Migrations are append-only in effect: new columns get defaults, and no migration rewrites a committed event.

If [OQ-2](#OQ-2) rules against a database, the event contract is storage-neutral: an append-only JSONL ledger plus a derived index preserves every rule in [§4](#4-the-unit-of-record) through [§8](#8-reconciliation). SQLite is the lean, and the one-writer discipline is what the design actually depends on.

## 10. Alternatives considered

| Alternative | Disposition |
| :--- | :--- |
| **Stand a proxy/gateway in the request path** (LiteLLM, Helicone, Claude Code Router) | **Deferred, not rejected on principle.** Nothing in the post-hoc goal needs it, and this ledger must not depend on an in-path component — so it is out of scope *here* without being forbidden anywhere. It is not the bridge contract that rules it out: that contract restricts the bridge. A gateway may yet be adopted for policy ([OQ-7](#OQ-7)), and then its logs are an opportunistic source. Two caveats recorded there: an in-path translator on this wire can *worsen* cache fidelity, and gateway dollar budgets are only as trustworthy as the price table that has already failed on `deepseek/deepseek-v4.1-flash` ([§5.2](#52-matching-and-what-an-unknown-model-does)). |
| **Extend the wire-bridge to record usage** | **Rejected.** Its contract forbids body logging and caching, it is stateless by design, and its stream path structurally destroys input and cache accounting ([§3.4](#34-what-the-wire-bridge-preserves)). Recording would require fixing its translation first — a yolo change, not a workspace one. |
| **Adopt `ccusage` wholesale as the engine** | **Rejected as the engine, adopted as prior art.** It covers many agents' formats, but it models a token count and a cost estimate, not a per-field fidelity — so it cannot represent "this zero is an unknown". Its per-agent parsers are candidate adapter starting points. |
| **OpenTelemetry as the primary channel** | **Rejected as primary, retained as an adapter.** Some agents can emit OTel token/cost metrics when enabled, but there is no `~/.copilot/otel/` store in this jail, and OTel is thin on attribution. A future adapter can feed the same event contract. |
| **Provider billing APIs as the primary source** | **Rejected as primary.** They give coarse, org-scoped dollars with no project or session attribution, and the three metered providers actually in play expose no usage API at all. |
| **Scrape the bridge's stderr line** | **Rejected.** It records method, path, status and duration — no tokens ([§3.4](#34-what-the-wire-bridge-preserves)). |
| **Trust Claude's `cost-state` as actual cost** | **Rejected.** `hasUnknownModelCost:true`, an implied price of $25.00/Mtok, and an output-token figure unreconcilable with the transcript. It is an estimate with unknown provenance ([§3.1](#31-blind-spot-one-claude-zeroes-its-own-accounting)). |

## 11. Risks

| Risk | Consequence | Mitigation |
| :--- | :--- | :--- |
| Source schema drift on an agent update | Silent zeros or lost events | Adapter schema fingerprint; fail-closed cursor per source; drift finding ([§7.3](#73-failure-paths)). |
| Price table rots | Shadow cost nulls or misprices | Versioned rows with windows; `price_gap` queue; repricing recomputes, never edits ([§5](#5-pricing-and-shadow-cost)). |
| Claude's self-reported cost is trusted by a consumer | A wrong "actual" number | Fidelity marks it `estimated`; `cost_actual_state` never `known` from that channel ([§4.2](#42-fidelity-per-token-field)). |
| Dedupe key is not universal | Copilot double-count risk across eras | Fallback composite key scoped to the store; Copilot stores are disjoint and cannot collide ([§6](#6-identity-and-deduplication)). |
| The `gen_*` collision assumption is wrong | Cross-store double count | Collision counter and both-source retention; reopen the rule if collisions appear ([§6.2](#62-behavior-under-repetition-and-concurrency)). |
| Privacy exposure from source content | Secrets or prompt text leak into the ledger | Content-free event by design; field whitelisting; never read credential files ([§7.3](#73-failure-paths), [OQ-5](#OQ-5)). |
| Live Copilot database changes under us | Cursor drift on a WAL database | Read-only open; cursor by monotonic row id, not byte offset; tolerate a moving WAL. |
| Reconciliation has almost nothing to call | The drift check is vacuous | `no_provider_api` is recorded explicitly so a missing check is visible ([§8.3](#83-what-is-reachable-from-here)). |

## 12. What I would build, in order

1. **The event contract and its fidelity vocabulary**, frozen first, with two adapters — Claude and pi — because they are the two that expose the whole problem: one has zeroed tokens, the other has zeroed cost. If the contract cannot represent both faithfully, nothing later can.
2. **The price table, shadow-cost resolver, and `price_gap` queue.** This closes pi's measured gap and makes the unknown-model case a first-class path rather than an exception.
3. **The Copilot adapter, content-free.** Copilot is the purest test of [§4.2](#42-fidelity-per-token-field): it has no tokens at all, so every field must come out `unavailable` until a provider API says otherwise. If the schema survives Copilot, it survives anything.
4. **Reconciliation, starting with whichever provider is actually callable.** That may be only Copilot's user-level billing API, and it may be nothing until [OQ-4](#OQ-4) and the credential-provisioning question [OQ-R1](../research/provider-billing-apis.md#OQ-R1) are ruled. Either way, an unrunnable provider is recorded as `no_provider_api`.
5. **Reporting** — session, project and model rollups that always carry coverage.

The contract in step 1 is the only thing expensive to change later; everything else is derived. That is why it is first and why it is the bulk of this document.

**Not in this order: the Kilo model allowlist ([OQ-7](#OQ-7)).** It is a policy control on a different layer, no number this ledger produces depends on it, and nothing here waits on it.

**Gated on [OQ-9](#OQ-9): the Codex and agy adapters the wider corpus adds.** Codex is a normal adapter once its decoded rollout schema is mapped; agy is blocked on an unpublished protobuf schema. Either can be declared `unavailable` for v1 rather than built, and that is the question [OQ-9](#OQ-9) puts to you.

## 13. Open Questions

1. 💬 **OQ-1: Is this a private personal tool, or the seed of a public project?**

   The answer changes schema stability, packaging, documentation weight and how much the privacy posture is a feature. The repo currently holds two docs-only commits and no source code, and the surrounding portfolio has public-project conventions, but the first job is your own ledger.

   <!-- vantage: oq id=OQ-1 leaning="Private personal tool first, designed so it could be published later — the event contract is the hard part either way, and building it as a private tool first keeps the schema free to change." -->

   _Leaning:_ Private personal tool first, publishable later. Nothing here depends on a public audience, and privacy constraints are cheaper to relax than to retro-fit.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-2: Where does the ledger live — SQLite, an append-only JSONL plus index, or a columnar file (DuckDB/Parquet)?**

   This is largely a preference, but it decides the one-writer mechanism and how queries are written. SQLite is the lean; the event contract is storage-neutral ([§9](#9-storage-and-one-writer)).

   <!-- vantage: oq id=OQ-2 leaning="SQLite in WAL mode — single file, real uniqueness and transaction guarantees for the dedupe and cursor rules, and enough scale for one person's usage." -->

   _Leaning:_ SQLite in WAL mode. It carries idempotency and single-writer discipline without extra machinery.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-4: Are the metered marketplace providers — Kilo, z.ai, Cerebras — worth reconciling at all?**

   None of the three documents a usage or cost API; their analytics live in vendor consoles, some with CSV export. Kilo computes exact per-request cost server-side but exposes no endpoint. Reconciling them would mean building a manual CSV importer, or accepting shadow cost as the only number they ever get.

   <!-- vantage: oq id=OQ-4 leaning="No API reconciliation for these three; shadow cost plus an optional manual CSV import later. Build reconciliation against a provider that actually exposes an API, and treat console export as a separate, opt-in feature." -->

   _Leaning:_ Shadow cost only for these three; no importer until a provider API or a real need appears.

   **Answer:**
   > _(empty — fill in when decided)_

4. 💬 **OQ-5: Does the ledger ever retain prompt or completion content?**

   The design is content-free, and token fields are siblings of content in the Claude and pi schemas, so nothing forces a change. Retaining content would unlock semantic attribution but import a much larger privacy surface — the Copilot stores alone contain roughly 20 MB of tool-result payloads and 25 MB of workspace file backups, and `~/.copilot/config.json` already holds a plaintext OAuth token.

   <!-- vantage: oq id=OQ-5 leaning="Content-free: whitelist token, cost and attribution fields; never read content or credential files. Revisit only if a concrete attribution question cannot be answered without text." -->

   _Leaning:_ Content-free, permanently unless a question demands otherwise.

   **Answer:**
   > _(empty — fill in when decided)_

5. 💬 **OQ-6: Where do derived shadow and actual cost physically live — as columns, as persisted derived rows, or only as read-time computations?**

   [P2](#1-goal) keeps events immutable and derives nothing into them, but [§5.3](#53-when-a-price-changes-retroactively) describes a repricing job that derives a value per `(event_id, price_version)`, while [§9](#9-storage-and-one-writer) lists derived shadow cost as computed on read. The choice changes the write path and what a report can reconstruct: a persisted derivation lets a report name the price version that produced a historical number, whereas a read-time computation leaves only the current table. This is the sketch's D8, opened here because it must be settled before the events table is written.

   <!-- vantage: oq id=OQ-6 leaning="An append-only derived table keyed by (event_id, price_version) for shadow and actual cost, with aggregate views computed on read — it keeps events immutable, leaves the historical price version auditable, and matches §5.3's requirement that a report can name the table that priced an event." -->

   _Leaning:_ Append-only derived rows for shadow and actual cost; aggregates computed on read.

   **Answer:**
   > _(empty — fill in when decided)_

6. 💬 **OQ-7: Where does the Kilo model allowlist actually get enforced — and does that layer also become an accounting source?**

   Raised 2026-09-21: restrict Kilo to a small set of models. Nothing enforces that today. Claude reaches Kilo through the wire-bridge, which passes model names through and is forbidden from remapping them, so the only constraint is the `ANTHROPIC_MODEL` / `ANTHROPIC_DEFAULT_*_MODEL` aliases; pi is narrower only because `~/.pi/agent/models.json` lists a single Kilo model. Both are prevention, not enforcement — a client that names another model is not stopped. Three placements, strongest first: **Kilo org-scoped gateway tokens** (Kilo's own docs say org tokens enforce model allow lists, provider restrictions and per-user spending limits, with a 15-minute expiry — server-side and unbypassable, but whether this account can mint them is unverified); **a gateway with a per-key model allowlist** (LiteLLM virtual keys carry a `models` list); or **client config only**. Two constraints if a gateway is chosen: make the allowlist the control and treat dollar budgets as advisory, because they rest on a price table that has already mispriced this model once ([§5.2](#52-matching-and-what-an-unknown-model-does)); and keep it away from the subscription OAuth paths, where yolo's brokers serialize single-use refreshes. Third, decide whose job protocol translation is rather than stacking a translator behind the bridge — LiteLLM's `/v1/messages` translation to an OpenAI-shaped upstream drops `cache_control`, the mechanism behind cache-read tokens, on a wire where cache accounting is already damaged ([§3.1](#31-blind-spot-one-claude-zeroes-its-own-accounting)).

   <!-- vantage: oq id=OQ-7 leaning="Enforce at the narrowest layer that owns the credential: Kilo org tokens if this account can mint them, otherwise a gateway allowlist on the metered and marketplace paths only. Whatever is chosen, every number this ledger produces must be obtainable with no gateway running." -->

   _Leaning:_ Kilo-side if available, else a gateway allowlist on the metered and marketplace paths; the ledger never depends on it.

   **Answer:**
   > _(empty — fill in when decided)_

7. 💬 **OQ-8: Should the provider-cost comparison drive a migration off Kilo — and what evidence threshold would justify switching?**

   The user suspects Kilo costs more than OpenRouter for the same DeepSeek model, and the schedule comparison supports the suspicion at face value: Kilo publishes a flat $0.30/$1.20/$0.006 per Mtok ([Kilo `/models` API](https://api.kilo.ai/api/gateway/models), checked 2026-09-21), while OpenRouter lists the same model at $0.15/$0.60/$0.003 off-peak ([OpenRouter `/models`](https://openrouter.ai/api/v1/models), checked 2026-09-21) and doubles to exactly Kilo's numbers in DeepSeek's peak windows (Mon–Fri 01:00–04:00 and 06:00–10:00 UTC). So Kilo equals OpenRouter's peak and is 2× its off-peak. But the measured 97.4% cache-hit rate moves the total far more than the headline rate does, and it is a workload property (prompt-prefix stability, request spacing, endpoint stickiness), not a provider constant — so it cannot be assumed to survive a switch, and OpenRouter's default routing spreads across 22 endpoints of which only one caches. This question decides whether the ledger's optimization output is a comparison with its coverage and inputs, or a migration recommendation carrying a numeric threshold. The stakes are the reporting contract and whether switching is a v1 deliverable at all; the comparison inputs and what must be held equal are in [data sufficiency](../research/data-sufficiency.md) and [provider cost comparison](../research/provider-cost-comparison.md).

   <!-- vantage: oq id=OQ-8 leaning="Advice, not a verdict — v1 reports the comparison and its coverage; a migration recommendation waits for a like-for-like measurement (an OpenRouter credential and the same prompt sequence), because the hit rate is a workload property and the schedule gap is time-of-day dependent." -->

   _Leaning:_ Report the comparison; do not recommend a switch until a like-for-like measurement exists.

   **Answer:**
   > _(empty — fill in when decided)_

8. 💬 **OQ-9: Do the agents whose adapters need real work — Codex and agy — get built in v1, or declared unavailable?**

   The in-scope corpus adds two agent families the jail-local design never saw. Codex is real work but tractable: its rollout JSONL format is now decoded and carries a first-class `token_usage_record` with per-response usage, a model field and a cwd, so building its adapter is writing code, not reverse-engineering. agy (Antigravity) is the genuine unknown: its transcript JSONL carries no token, cost or model fields at all, and its conversation SQLite databases hold token metadata as protobuf blobs in `gen_metadata.data` with a recoverable model-identity string but no decodable token schema. So agy's fields come out `unavailable` unless someone decodes the protobuf. This decides how much of the corpus the first ledger actually covers, and whether an adapter is blocked on unpublished format knowledge.

   <!-- vantage: oq id=OQ-9 leaning="Ship the Codex adapter (schema decoded, worth the work); declare agy unavailable for v1 and record the gap, rather than block the ledger on an unpublished .proto." -->

   _Leaning:_ Codex in v1; agy recorded `unavailable` rather than blocked on.

   **Answer:**
   > _(empty — fill in when decided)_

9. 💬 **OQ-10: Enable a richer capture channel — an agent OTel export, for example — to close the token-fidelity gaps?**

   The fidelity gaps are structural: the wire-bridge drops input and cache tokens on the Claude path, and agy carries none. An agent-side export such as Claude Code's OpenTelemetry (`claude_code.token.usage`, `claude_code.cost.usage`) reports tokens the transcript path loses. It is **additive instrumentation** — it runs beside the agent and writes to a collector the ledger reads — so it does not put the ledger in the request path and does not violate [P3](#1-goal). But it is a second source with its own fidelity, its own attribution limits (OTel is thin on project and session), and its own enablement and maintenance cost. The question is whether closing a fidelity gap is worth standing up and maintaining that channel for v1, or whether the transcript path plus an honest `unavailable` is enough.

   <!-- vantage: oq id=OQ-10 leaning="Not for v1 — the transcript path stays the source of record, `unavailable` is a legal value, and OTel attribution is weaker than the transcripts it would supplement; revisit if a concrete optimization question cannot be answered at transcript fidelity." -->

   _Leaning:_ Transcript path for v1; OTel retained as a future adapter.

   **Answer:**
   > _(empty — fill in when decided)_

## 14. Decision Ledger

The ledger is append-only and is the compaction target for the questions above: when one is ruled, its row lands here and the ruling is folded into the body section it governs. Rows that compact a question carry that question's id; the goal rulings were recorded before any question was opened, so they are named `GOAL` and `GOAL-2` rather than given `OQ-N` ids.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| GOAL | Primary goal is **post-hoc analysis**, not quota watching; quota watching is explicitly deprioritized. The 2026-09-21 direction is not to centre the design on live enforcement, budget gates, rate-limit pacing, or redirecting traffic mid-flight. No gateway stands in this project's accounting path; that is a scope decision, not a prohibition — the wire-bridge contract restricts the bridge, not a separate gateway, and a policy gateway is tracked separately as [OQ-7](#OQ-7). | 2026-09-21 | [§2](#2-non-goals) | — |
| GOAL-2 | Second goal added 2026-09-21: **cost and usage optimization** — post-hoc analysis producing advice on provider choice, caching strategy and model choice. It is analysis, never enforcement or traffic steering; the [§2](#2-non-goals) non-goals stand. It competes with the accounting goal for the same event data, so the coverage, fidelity and dedupe rules serve both. | 2026-09-21 | [§1](#1-goal) | — |
| OQ-3 | In-scope corpus is every agent home on this machine — all ~45 project jails plus the host's own agent homes — backfilled in full. Cross-machine (a second computer) stays out of scope. | 2026-09-21 | [§3](#3-what-exists-today), [§7.2](#72-incremental-and-idempotent-cursors) | — |

## 15. What done looks like

Observable outcomes, each checkable by a human against the running system. None of these are test names or coverage numbers.

- A query over the two 2026-09-20/21 sessions reports Claude's input tokens as **unavailable** (null), never 0, and reports pi's input as **observed** rather than null — a moving figure (72,472 at 2026-09-21), because that session is still being written.
- The same query reports Claude's `cost_actual_state` as `estimated` with basis `agent-self-report`, never `known`, and reports no 18,783-token or $0.469575 figure as ground truth.
- A pi event whose model has no price row produces a **null** shadow cost and exactly one `price_gap` row per distinct model id — no zero, no borrowed price.
- Running ingestion twice back-to-back changes no event count and no aggregate sum ([P2](#1-goal), idempotency).
- Killing ingestion mid-file and rerunning yields no duplicate events, no lost records, and a cursor that resumes at the last committed record.
- An aggregate over a window containing any null-bearing events reports a total **and** a coverage figure; the total alone is never shown.
- A duplicate `gen_*` key observed in two stores yields one canonical event with a `seen_in` list of both, and the aggregate counts it once.
- A reconciliation run against a callable provider produces either matched buckets within threshold or named finding rows — never a silent zero-finding success, and never a crash on `no_provider_api`.

## 16. Evidence index

Every quantitative claim above comes from these artifacts, measured on 2026-09-21. The single-jail blind-spot measurements are the original artifacts; the corpus-wide counts are enumerated in [corpus inventory](../reference/corpus-inventory.md) and characterized in [data sufficiency](../research/data-sufficiency.md).

| Artifact | Size | sha256 (where recorded) |
| :--- | :--- | :--- |
| `~/.claude/projects/-workspace/8a758dc3-971a-48e1-a905-85f1deb2cfd5.jsonl` | 168,994 bytes, 88 lines | `b775f7756f4d5bf7ba575d99cd5cdd82133f73b61fc7ff8832aeb45efb2e0baf` |
| `~/.pi/agent/sessions/--workspace--/2026-09-21T00-51-10-309Z_01a0c172-0564-7233-9947-44ca9f940874.jsonl` | 479,994 bytes, 81 lines | `4beadf432aed5e2a78d7098bf31a7e5fe0bd86b3e7682a4761c49c1fe1bb5d5a` |
| `~/.copilot/session-store.db` | 34,705,408 bytes; live `-wal` 49,472 bytes | `955ef8afa86710cd5c1bc9b6ef3f04c8d20144dad5ef5f27ae9e039233ae5dc8` |
| `~/.copilot/session-state/` | 44 `events.jsonl`, 27,824 events, 33,889,433 bytes | — |
| `~/.claude/claude.json` | mirror of the `cost-state` figures | — |
| `~/.pi/agent/models.json`, `~/.pi/agent/models-store.json` | `models.json` carries the `kilo` → `deepseek/deepseek-v4.1-flash` row (price added 2026-09-21 12:15:13 -0400, i.e. 16:15:13Z); `models-store.json` has no `kilo`/`deepseek` row | — |
| `/nix/store/0530i3gyzj32msyjzjj0342fc1md28w2-source/internal/wirebridge/` | running bridge source, wirebridge hash `c73e83add1e4` | — |
| `/nix/store/0530i3gyzj32msyjzjj0342fc1md28w2-source/docs/reference/wire-bridge.md` | contract rows and constraints | — |
| `/ctx/code/*/.yolo/home/`, `/ctx/projects/*/.yolo/home/` | ~45 project-jail agent homes in scope, read-only | — |
| `/ctx/.claude`, `/ctx/.codex`, `/ctx/.pi`, `/ctx/.gemini` | the host's own agent homes in scope, read-only | — |
| [`docs/reference/corpus-inventory.md`](../reference/corpus-inventory.md) | machine-wide inventory: per-store counts, sizes and date ranges | — |
| [`docs/research/data-sufficiency.md`](../research/data-sufficiency.md) | per-store token/cost coverage; what the corpus can and cannot answer | — |
| [`docs/research/kilo-pricing-handoff.md`](../research/kilo-pricing-handoff.md) | the user's preserved Kilo pricing handoff and the project's checked annotations | — |
| [`docs/research/provider-cost-comparison.md`](../research/provider-cost-comparison.md) | Kilo-vs-OpenRouter schedule comparison for the in-use model | — |

The Copilot database has an active WAL file that is not folded into its hash, so that identity is a point-in-time snapshot and its content can shift between runs. The pi session row is likewise point-in-time: it is the live workflow session and grows while the session runs, so its size, line count and hash will not reproduce on a later read.
