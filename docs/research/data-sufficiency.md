---
title: "Do we have the data to compute cost by model and by project?"
author: "pi (write-sufficiency)"
date: 2026-09-21
status: in-review
tags: [research, coverage, sufficiency, tokens, cost, attribution]
summary: "The answer to whether the corpus on disk can compute inference cost by model and by project today: a per-agent fidelity matrix, every gap assigned to computable-now / needs-logging / needs-a-provider-fetch, the validatability of the local dollar figures, and the coverage arithmetic."
vantage:
  status-chip: true
---

# Do we have the data to compute cost by model and by project?

**Status:** CURRENT — measured in this jail on **2026-09-21**. Every number below is derived from the counts in the corpus scout, the Kilo scout, the OpenRouter scout and the validation scout, plus first-hand recounting of file counts and byte sizes. Commands appear beside the claims that need them.

**Reads with:** [local-sources](../reference/local-sources.md) (what each store holds), [environment](../reference/environment.md) (where traffic flows), [provider-billing-apis](./provider-billing-apis.md) (what each provider exposes), [usage-ledger](../reference/usage-ledger.md) (the fidelity / actual-vs-shadow / regime vocabulary this doc uses), and the [Kilo pricing handoff](./kilo-pricing-handoff.md) (the $8.8757 figure under audit).

## 1. The verdict

> [!IMPORTANT]
> **Partly — and the split is by billing regime, not by agent.** Tokens by model are observable today for four of five agents. **Actual cost by model is observable for none of them at the event grain.** The single provider-reported dollar total reachable today is the Kilo account's per-UTC-day figure — the provider's own meter, closer to actual than a local table but not a settled invoice ([§3.2](#32-what-can-actually-validate-it--and-what-cannot)) — and it cannot be decomposed by model or by project. Project attribution exists today at jail granularity for every agent, and at repository granularity for Copilot only.

The user's question has three parts, and they have three different answers:

| Question | Answer today | Confidence |
| :--- | :--- | :--- |
| **Tokens, by model** | Yes for claude, pi, codex; yes at session grain for copilot; no for agy | High — measured counts, commands below |
| **Cost, by model** | **Shadow cost** (list-rate equivalent) is computable for claude, pi, codex, copilot once priced; **actual cost** is not observable per model for any agent. Kilo gives provider-reported dollars only for the whole account per day | High that no per-event actual exists; medium that the Kilo account-day figure is the whole truth (undocumented endpoint) |
| **Cost, by project** | Jail-directory granularity for all five agents; repository granularity for Copilot only; no per-project dollars from any provider | High |

Stated as a sentence the user can act on: **you can compute what the tokens were, what they would have cost at list rates, and which jail they came from — for claude, pi and codex. You cannot compute what any single request actually cost. The one real dollar number you can fetch is Kilo's account total per day, and it will not tell you which model or which project spent it.**

### 1.1 Coverage matrix

One row per agent. Each cell carries a fidelity word from the [ledger vocabulary](../reference/usage-ledger.md#per-field-fidelity) — `observed`, `estimated`, or `unavailable` — plus the basis. No cell is marked supported without a command in [§1.2](#12-commands-behind-the-matrix).

| Agent | Tokens | Cost | Model | Timestamp | Project attribution |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **claude** | 283,885 assistant records, of which 21,075 are malformed (null/missing usage); output `observed` in the rest, input `observed` (>0) in 262,092 (92.3%) and zero/absent in 21,793 on the fable/glm/deepseek paths | actual `estimated` — `cost-state`, 280 records / $18,316.37, 36 flagged `hasUnknownModelCost`; shadow computable once priced | `observed` per record (`message.model`) | `observed`, ms UTC | `unavailable` in-record; jail path only; 43,463 records (15.3%) name a different cwd |
| **pi** | all six counters `observed` — 3,032 session records + 261 workflow-agent records | actual `unavailable`; `estimated` shadow from a local price table where a row exists (some kilo and openai-codex records), 0 where the table misses (zai, local); shadow computable | `observed` per record (`provider` + `model`) | `observed`, ms UTC | `unavailable` in-record; jail path only |
| **codex** | `observed` — 5,521 `token_usage_record`, per-response | actual `unavailable` — no cost field anywhere; shadow computable | `observed` (`turn_context.model`) | `observed`, ms UTC | `unavailable` in-record; `cwd=/workspace`; jail path only |
| **agy** | `unavailable` — 0 of 226 transcript files carry any token/cost/model key; conversation-DB blobs undecoded | actual `unavailable`; shadow `unavailable` (no token data) | `unavailable` at record level; a model enum string exists inside the protobuf, undecoded | `observed` in transcript | `unavailable` in-record; no session-level field; jail path only |
| **copilot** | `observed` at **session** grain only — 61 `session.shutdown` records carry per-model totals; no per-request tokens | actual `unavailable` in USD — `requests.cost` is premium-request units (803.64 corpus-wide), not dollars; shadow computable from tokens | `observed` (bare vendor names, no marketplace path) | `observed`, ms UTC | `observed` in-record — `workspace.yaml` `repository` in 65 of 71 session-state dirs (91.5%) |

Two corrections to prior docs are load-bearing here and are folded into the matrix:

- [local-sources](../reference/local-sources.md) blind spot 3 ("Copilot has no token or cost data on disk") is **wrong for this corpus**. Copilot's `events.jsonl` carries per-model `inputTokens`/`outputTokens`/`cacheReadTokens`/`cacheWriteTokens` and a `requests.cost` field in `session.shutdown` events; the SQLite `session-store.db` remains empty of accounting columns, which is what the earlier single-home read saw.
- [provider-billing-apis](./provider-billing-apis.md) says Kilo has "no documented usage or cost API" and reads the gateway's 405s as route-presence. Both are corrected by the validation scout: the gateway base really has no usage route (the 405 is a catch-all), but an **undocumented dashboard endpoint** at `GET https://api.kilo.ai/api/profile/usage` returns per-day account dollars and tokens, and is the surface the vendor's own `kilo-pi-provider` already calls.

### 1.2 Commands behind the matrix

| Agent | Verification command (run 2026-09-21) |
| :--- | :--- |
| claude | `cat /tmp/claude_files.txt \| tr '\n' ' ' \| xargs cat \| jq -r 'select(.type=="assistant") \| [.message.id,.message.usage.input_tokens,.message.usage.cache_read_input_tokens,.message.usage.output_tokens,.message.model,.timestamp] \| @tsv'` → 283,885 rows; `input>0` in 262,092 |
| claude cost | `cat /tmp/claude_files.txt \| tr '\n' ' ' \| xargs cat \| jq -c 'select(.type=="cost-state") \| {modelUsage,totalCostUSD,hasUnknownModelCost}'` → 280 records, $18,316.37 |
| pi | `for g in $(find /ctx/*/*/.yolo/home/pi/agent/sessions -name '*.jsonl'); do jq -c 'select(.type=="message" and .message.role=="assistant") \| .message.usage' $g; done \| jq -s '{n:length,input:(map(.input)\|add),output:(map(.output)\|add),cacheRead:(map(.cacheRead)\|add),total:(map(.totalTokens)\|add)}'` → 3,032 records, all counters present |
| pi workflows | Python over `/ctx/*/*/.yolo/home/pi/workflows/projects/*/runs/*.json`, summing each agent's `tokenUsage` (not the parent's) → 261 agents, 710,042,140 tokens, $46.996 |
| codex | `grep -h '"type":"token_usage_record"' $(find /ctx/*/*/.yolo/home/codex/sessions -name '*.jsonl') \| jq -s '{n:length,input:(map(.payload.usage.input_tokens)\|add),output:(map(.payload.usage.output_tokens)\|add)}'` → 5,521 records |
| codex model | `grep -h '"type":"turn_context"' $(find .../codex/sessions -name '*.jsonl') \| jq -r '.payload.model' \| sort \| uniq -c` → gpt-5.6-terra 298, gpt-5.6-sol 70, gpt-6-astra 9 |
| agy | `for g in $(find /ctx/*/*/.yolo/home/gemini/antigravity-cli/brain -name 'transcript*.jsonl'); do jq -r 'keys[]' $g; done \| grep -ciE 'token\|cost\|usage\|model\|price'` → 0 across 226 files |
| agy DB | `sqlite3.connect('file:PATH?immutable=1', uri=True)` + a schema-less wire walk of `gen_metadata.data` → model enum strings present, no token field names |
| copilot | `for g in $(find /ctx/*/*/.yolo/home/copilot/session-state -name events.jsonl); do jq -r 'select(.data.modelMetrics != null) \| .data.modelMetrics \| to_entries[] \| "\(.key) \(.value.usage.inputTokens) \(.value.usage.outputTokens) \(.value.requests.cost)"' $g; done` → per-model tokens + premium-request cost |

## 2. The three-way split

Every gap in the corpus is assigned to exactly one of three buckets: computable from local records now, needing a local logging change, or needing a provider fetch. The rule is that a gap lives in one bucket, not several.

```mermaid
flowchart TD
    Q["What did inference cost, by model and by project?"] --> R{"Which regime?"}
    R -->|"marketplace (Kilo)"| M["tokens + model observed in pi<br/>shadow cost computable<br/>account-day dollars fetchable<br/>no per-model or per-project dollars"]
    R -->|"metered first-party (zai, cerebras)"| F["tokens observed in pi<br/>shadow cost computable<br/>no dollars anywhere"]
    R -->|"subscription (claude, codex, agy, copilot)"| S["tokens partial<br/>no actual dollars<br/>quota percentages only"]
```

### 2.1 Computable today from local records

These are answerable with the stores already on disk, no new logging and no provider call. Each names the command that computes it.

- **Per-response tokens, model and timestamp for claude, codex and pi.** The three commands in [§1.2](#12-commands-behind-the-matrix) produce a record-per-response table for each. This is the whole of the ledger's [event grain](../reference/usage-ledger.md#unit-of-record-and-per-field-fidelity) except cost.
- **Deduplicated claude totals.** Claude writes one record per content block, repeating the full usage. `jq -s 'group_by(.message.id) | map(max_by(.message.usage.output_tokens))'` collapses 283,885 records to 134,836 distinct `message.id` and yields output 97,589,580 instead of the naive 159,628,495. Dedupe is mandatory; the identity is `message.id` and the value is not constant across an id's records — take the max, not the first.
- **Cache-hit rate for pi.** `cacheRead / (cacheRead + input)` over the pi records; the same formula the handoff used, now reproducible from the corpus rather than one jail.
- **Copilot per-model session token totals.** `session.shutdown` events carry per-model `inputTokens`/`outputTokens`/`cacheReadTokens`/`cacheWriteTokens`. This is `observed`, at session grain, not request grain.
- **Quota percentages for codex.** Codex rollout `event_msg` type `token_count` carries `rate_limits.{primary.used_percent,window_minutes,resets_at,credits,plan_type}` — read with `grep -m1 'rate_limits' <rollout>.jsonl`.
- **Project attribution at jail granularity.** Every file sits under `/ctx/<code|projects>/<project>/.yolo/home/`; the containing directory names the project. `ls -d /ctx/code/*/.yolo/home /ctx/projects/*/.yolo/home | wc -l` → 45 homes.
- **Shadow cost, once a price row exists.** `cost_shadow = input×p_in + output×p_out + cacheRead×p_cache + cacheWrite×p_write`. The rates are public and already read: Kilo's catalog `0.30/1.20/0.006` per M for `deepseek/deepseek-v4.1-flash` ([Kilo `/models` API](https://api.kilo.ai/api/gateway/models), checked 2026-09-21), and equivalents for every other observed model. This is a computation over local tokens plus a checked-in table — no provider call.
- **Claude's `cost-state` as an estimated actual.** 280 records, $18,316.37, `hasUnknownModelCost: true` in 36. Read it, but keep its fidelity `estimated` ([§3](#3-are-the-local-cost-figures-validatable)).
- **Dedupe across stores.** Claude `message.id` and pi `message.responseId` share the `gen_*` ULID namespace; cross-jail claude duplication is real (`juce-projects` / `juce-projects2` share 49 message ids); Copilot's two stores share 53 session UUIDs, 29 with byte-identical `events.jsonl`. All of this is detectable locally with `comm`/`jq`, and it must run before any sum.

### 2.2 Needs more logging or a local change

These are gaps that no amount of re-reading the existing corpus can close. Each says what would have to be recorded, where, and roughly what it costs.

- **agy token accounting.** The 226 transcript files carry no token field, and the conversation-DB `gen_metadata.data` is protobuf with no decodable schema. Three routes, cheapest first: (a) **headless capture** — `agy -p '<prompt>' --output-format json` emits provider-reported per-step `input_tokens`/`output_tokens`/`thinking_tokens`/`cache_read_tokens`/`total_tokens`; run future work through it and the tokens are `observed`, at the cost of spending quota and changing how agy is invoked. (b) **Decode the protobuf** — obtain or reverse-engineer the `.proto` and validate the varints; this is real schema work with no guarantee, because the integer fields are unlabelled. (c) **Leave it `unavailable`** — which is what the ledger's [fidelity rule](../reference/usage-ledger.md#per-field-fidelity) is for. There is no local change that recovers agy history.
- **Claude Code per-request cost.** The transcript's `cost-state` is one session-level record of unknown provenance. Enabling Claude Code's OpenTelemetry export (`CLAUDE_CODE_ENABLE_TELEMETRY=1` plus an OTLP metrics exporter) emits `claude_code.token.usage` and `claude_code.cost.usage` per session, locally. It is a **local config change** with a collector to run, and the vendor's own docs call the cost metric an approximation — so it yields an `estimated` shadow, never an `actual`.
- **Per-request provider cost from Kilo.** Kilo returns `usage.cost_microdollars` in every response body and final SSE chunk, but the wire-bridge maps only `prompt_tokens`/`completion_tokens` into its Anthropic-shaped reply and drops everything else, and no agent records the raw field. Capturing it would mean either a **yolo change to the bridge** (which its contract forbids: no body logging, no state) or **extending the pi Kilo provider** to persist the field it already receives. The pi path is the cheaper local change; the bridge path is out of scope by design.
- **Per-request Copilot tokens.** Copilot writes token metrics only in `session.shutdown`; there is no per-request record to recover, and a session that crashes or is killed writes none. The provider billing surface in [§2.3](#23-needs-a-provider-fetch) gives per-model per-day aggregates, not per-request. So the durable local change is behavioural — let sessions shut down cleanly — and the historical per-request grain is simply gone.
- **A sourced price table.** Shadow cost is null, by design, wherever no price row matches. Adding rows for every observed model — `deepseek/deepseek-v4.1-flash`, the zai GLMs, the `openai-codex` GPTs, Copilot's bare vendor names — is a **repo change** with a vendor URL and a date per row. Without it, every pi/zai event has a null shadow cost, which is correct and useless.
- **Project attribution finer than the jail.** The design's `project`/`repository` fields are only fillable in-record for Copilot. A local change that would help: record a project id in agent config (`~/.pi/...`, `.kilo/config.json`) and, more usefully, capture whatever per-session identifier the provider will accept. That last point is unverified (see [§5](#5-what-to-do-next)); until it is tested, per-project attribution for pi/claude/codex/agy is jail-only.

### 2.3 Needs a provider fetch

These are gaps only a provider can close, with what each surface yields and what it cannot.

| Regime / provider | Surface | Yields | Cannot yield |
| :--- | :--- | :--- | :--- |
| **Kilo (marketplace, the dominant path)** | `GET https://api.kilo.ai/api/profile/usage?period=all&viewType=personal` + `/api/profile/balance` (undocumented; Bearer `$KILO_API_KEY`) | per-UTC-day **provider-reported** `total_cost` in microdollars, `request_count`, and input/output/cache-write/cache-hit token totals, for the whole account | per-model, per-project, or per-request decomposition — `groupBy=model`, `model=`, `projectId=` are silently ignored and `/api/profile/projects` is a 404 |
| **OpenRouter** (not in use) | `GET /api/v1/key` (plain key), `/generation?id=` (per request), `/activity` (per day×model×provider) | exact USD per request and per day×model×provider, plus native token counts | project attribution (no project dimension); requires a key that does not exist in the jail |
| **GitHub Copilot (subscription)** | `GET /users/{u}/settings/billing/premium_request/usage` and `.../ai_credit/usage` (fine-grained PAT or GitHub App user token, `Plan:read`) | billed USD / AI credits per model per day or month | per-request or per-session granularity; token eligibility unverified here (`gh auth status` → not logged in; the local `gho_` token is likely ineligible) |
| **Anthropic / Claude (subscription)** | no dollar surface for an individual; `GET /api/oauth/usage` (undocumented, credential-derived) | quota percentages (`five_hour`, `seven_day`) and possibly overage credits | dollars — the org Cost API is admin-only and explicitly excludes individual accounts |
| **OpenAI / Codex (subscription)** | `GET /v1/organization/costs` (admin key) or internal `/backend-api/wham/usage` (`estimated_usage_usd_micros`, unverified) | org-level dollars for API-key usage; tokens and quota exactly from the local rollout | dollars for the subscription; no admin key is present |
| **Antigravity / agy (subscription)** | `/usage` panel; internal `RetrieveUserQuota` RPC | per-model quota percentages and AI-credit counts | any dollar figure |
| **Cerebras (metered)** | console Cost CSV; dedicated-endpoint Prometheus gauges (tokens only) | monthly cost by model in a CSV | a programmatic dollar API or history |
| **z.ai (metered)** | console only | credit consumption in the UI | any programmatic dollar or token read-back |

## 3. Are the local cost figures validatable?

This is the hardest finding, and the reason the audit exists. The handoff's $8.8757 is the number most likely to be mistaken for money spent.

### 3.1 A perfect fit is not evidence of correct billing

The handoff fitted a three-variable schedule to 171 pi records and got R² = 1.000000 with residuals below 4e-16. That is evidence of exactly one thing: **one invariant component schedule was applied to those records.** It is not evidence that Kilo charged those amounts.

The schedule is now identified, and it is not a fabrication:

```bash
jq -c '.providers.kilo' /home/agent/.pi/agent/models.json
# {"api":"openai-completions","baseUrl":"https://api.kilo.ai/api/gateway",
#  "models":[{"id":"deepseek/deepseek-v4.1-flash",
#             "cost":{"input":0.3,"output":1.2,"cacheRead":0.006,"cacheWrite":0}}]}
```

Those rates are pi's own price row (added 2026-09-21 12:15:13 -0400, i.e. 16:15:13Z), and they are byte-for-byte Kilo's published catalog headline (`GET https://api.kilo.ai/api/gateway/models` → `0.000000300000` / `0.000001200000` / `0.000000006000`), which is exactly DeepSeek's **peak** list rate. So the estimate is `estimated, source = Kilo's published schedule`, not a made-up number. It is still not an invoice.

The correction to the earlier caveat: `~/.pi/agent/models.json` **does** now carry a Kilo price row; the earlier claim that it has none was true before 16:15:13Z on 2026-09-21 and is false now. The fit is self-referential either way — a harness that applies its own table and then measures the fit has measured its own table.

### 3.2 What can actually validate it — and what cannot

One provider number is reachable, and it validates the **rate**, not the per-record amounts:

```bash
curl -s 'https://api.kilo.ai/api/profile/usage?period=all&viewType=personal' \
  -H "Authorization: Bearer $KILO_API_KEY"
# usage:[{date,total_cost,request_count,total_input_tokens,
#         total_output_tokens,total_cache_write_tokens,total_cache_hit_tokens}]
```

For every day on which a single model dominated, Kilo's own `total_cost` is reproduced exactly by the same schedule, with the cache-read share **solved from the day's dollars** rather than read from `total_cache_hit_tokens` -- that field is unpopulated (0 on every day, including 1.03B-token days), so substituting it literally would make `uncached_input` equal the whole prompt total and overstate the bill by about 12.8x ([provider cost comparison §5](./provider-cost-comparison.md#the-total_cache_hit_tokens-trap)). The solve is what makes `uncached_input` available at all: `uncached = total_input_tokens - C`, with `C` solved as in that section. The 2026-09-21 row is the current UTC day and was still growing when read, so it reads differently at different times; each read fits the same schedule (a later live read in [provider cost comparison](./provider-cost-comparison.md#the-honest-limitation-the-kilo-rate-is-a-schedule-estimate-not-a-kilo-invoice) recorded $17.375172 for the same day, and a later read still $25.2252):

```text
2026-09-21  provider-reported = estimated = $16.031543   (still-growing day; later read $17.375172)
2026-09-19  provider-reported $1.039107  vs  $1.039106
2026-09-16  provider-reported $0.109951  vs  $0.109950
2026-09-20  provider-reported $3.477694  vs  $3.477470   (diff $0.000224)
```

That is a genuine cross-check: the rate schedule is confirmed against a provider-computed number at the account-day level. It also proves the semantics the ledger needs — `total_input_tokens` is **inclusive** of cache hits, so a naive local sum of prompt tokens would double-count cache reads.

What it cannot do is decompose. There is no per-model and no per-project read-back; the profile endpoint ignores grouping parameters, and the gateway base has no usage route. So:

- The **account-day total** moves from `estimated` to `provider-reported` — the provider's own meter, closer to actual than a local table but not a settled invoice ([provider cost comparison](./provider-cost-comparison.md#the-honest-limitation-the-kilo-rate-is-a-schedule-estimate-not-a-kilo-invoice)). **This is possible today.**
- The **per-record dollar** stays `estimated` forever against Kilo, because Kilo exposes no per-request read-back and the only per-request dollar (`usage.cost_microdollars`) is dropped by the wire-bridge. **This is not possible at all** through any surface found.

### 3.3 The decisive unresolved question: peak or off-peak

Kilo publishes a **flat** `0.30/1.20/0.006` ([Kilo `/models` API](https://api.kilo.ai/api/gateway/models), checked 2026-09-21) and does not document time-of-day billing. DeepSeek's off-peak rate is half (`0.15/0.60/0.003`) ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21), and OpenRouter passes that through with peak overrides. If Kilo bills its flat catalog rate, the handoff's $8.8757 is the right order of magnitude; if Kilo passes through DeepSeek off-peak, that estimate is roughly 2× too high for off-peak traffic. Nothing in the documentation resolves it. The cheap decisive test is one known-token request compared against `microdollars_used` and the response's `cost_microdollars` at the request's UTC time; it has not been run because it spends money and mutates account state.

### 3.4 What would move a number from `estimated` to `reconciled`, per regime

| Regime | Reconciliation path | Possible today? |
| :--- | :--- | :--- |
| **Kilo (marketplace)** | account × UTC day × dollars, via `/api/profile/usage`; per-record and per-model are not exposed | **Account-day: yes. Per-model/per-record: no, not at all.** |
| **OpenRouter** | `/generation` per request, `/activity` per day×model | Not today — no key in the jail |
| **GitHub Copilot** | user billing endpoint, per model per day | Not today — no eligible token; would need a fine-grained PAT |
| **Claude Max/Pro** | none — org Cost API excludes individual accounts; OTel is a local list-price estimate | No |
| **ChatGPT/Codex** | none for the subscription; at best an undocumented `estimated_usage_usd_micros` | No |
| **Antigravity** | none — quota percentages and credits only | No |
| **Cerebras, z.ai** | none — console CSV only | No |

**Bottom line: no per-record dollar figure in the corpus is currently reconcilable. The one number that can be moved to `provider-reported` is the Kilo account's per-UTC-day total, and it is account-cumulative — it includes Claude-Code bridge traffic and every other model on the account.** Every other dollar figure is shadow or estimate, and for four of the five agents no provider dollar surface exists for the credential actually in use.

## 4. Coverage arithmetic

The denominator is the corpus as enumerated by the scout, measured 2026-09-21. "Files" counts each store's primary file type (session directories are counted by their `events.jsonl`; conversation DBs and `session-store.db` count as files). "Volume" is `du` bytes. The Copilot denominator uses `events.jsonl` (2.7 GB) rather than the whole session directories (5.4 GB), because the difference is rewind-snapshot file backups, not transcripts.

| Store | Files | Volume |
| :--- | ---: | ---: |
| claude `projects/` | 2,939 | 2.5 GB |
| codex `sessions/` | 66 | 566 MB |
| pi `sessions/` | 41 | 31 MB |
| pi `workflows/` run JSON | 41 | 30 MB |
| agy `brain/` transcripts | 226 | 709 MB |
| agy `conversations/` DBs | 115 | 492 MB |
| copilot `events.jsonl` | 86 | 2.7 GB |
| copilot `session-store.db` | 29 | 966 MB |
| **Total** | **3,543** | **7.99 GB** |

Arithmetic: files `2939+66+41+41+226+115+86+29 = 3543`; volume `2.5+0.566+0.031+0.030+0.709+0.492+2.7+0.966 = 7.994 GB`.

### 4.1 Attributable to a project

| Granularity | By file count | By volume |
| :--- | :--- | :--- |
| **Jail directory** (the containing `/ctx/<project>/` path) | 3,543 / 3,543 = **100%** | 7.99 / 7.99 = **100%** |
| **In-record repository field** | 65 / 3,543 = **1.8%** | well under 1% (the field lives in tiny `workspace.yaml` files) |

The 65 is Copilot's `workspace.yaml` `repository` coverage (65 of 71 session-state dirs = 91.5%). claude, codex, pi and agy carry **no repository field at all**; their only axis is the jail path. So "by project" is answerable today at jail granularity and is answerable at repository granularity only for Copilot.

### 4.2 Has usable token data

| Agent | Files with readable per-response tokens | Volume |
| :--- | :--- | :--- |
| claude | 2,939 (output in the non-malformed records; input>0 in 262,092 / 283,885 = 92.3%) | 2.5 GB |
| codex | 66 (5,521 records) | 566 MB |
| pi | 82 (41 sessions + 41 runs) | 61 MB |
| agy | 0 | 1.20 GB |
| copilot | 0 per-response; 41 files contain a `session.shutdown` with session-grain per-model totals | 2.7 GB |

Per-response token data, aggregate:

```text
files:  (2939 + 66 + 82) / 3543 = 3087 / 3543 = 87.1%
volume: (2.5 + 0.566 + 0.061) / 7.994 = 3.127 / 7.994 = 39.1%
```

Adding Copilot's session-grain totals (`41 / 86 × 2.7 GB = 1.29 GB`):

```text
files:  (3087 + 41) / 3543 = 3128 / 3543 = 88.3%
volume: (3.127 + 1.29) / 7.994 = 4.417 / 7.994 = 55.3%
```

So **39% of the corpus by volume carries per-response tokens**, and the shortfall is entirely agy (1.2 GB, none) and Copilot (per-request, none). By file count the coverage is 87% because the token-bearing stores are numerous; by volume it collapses because the token-less stores are large.

### 4.3 Has any cost data

| Agent | Files with a dollar cost field | Basis |
| :--- | :--- | :--- |
| claude | 119 of 2,939 (280 `cost-state` records) | estimated, agent self-report |
| pi | 82 | local price table; zero for zai, nonzero for some kilo and openai-codex |
| codex | 0 | none |
| agy | 0 | none |
| copilot | 0 in USD; 41 carry premium-request units | not dollars |

```text
dollar cost data, files:  (119 + 82) / 3543 = 201 / 3543 = 5.7%
dollar cost data, volume: (119 × 0.851 MB + 61 MB) / 7994 MB
                        = (101 MB + 61 MB) / 7994 MB = 162 / 7994 = 2.0%
cost-shaped incl. Copilot premium units, files: (201 + 41) / 3543 = 6.8%
```

The claude per-file average is `2.5 GB / 2,939 = 0.851 MB`. **Under 6% of corpus files carry any dollar figure, and only ~2% of bytes; none of it is a reconciled bill.**

## 5. What to do next

Ordered by value per unit of effort, written so a build plan can consume it directly.

1. **Fetch the Kilo account meter — one read-only GET, no cost.** `curl -s 'https://api.kilo.ai/api/profile/usage?period=all&viewType=personal' -H "Authorization: Bearer $KILO_API_KEY"` plus `/api/profile/balance`. This is the only provider-reported dollar total currently obtainable, and it costs nothing to run. Treat it as a non-contract (undocumented).
2. **Ingest the three token-bearing agents (claude, codex, pi) into the ledger.** Dedupe claude by `message.id` (max output per id), sum pi workflow per-agent `tokenUsage` (never the parent), and key on `gen_*`. This implements the ledger's [event contract and deduplication](../reference/usage-ledger.md#identity-and-deduplication) and produces tokens by model by jail-project with coverage.
3. **Populate the price table with sourced, dated rows** for every observed model. Until this exists, every pi/zai event has a null shadow cost by design. Each row needs a vendor URL and a read date.
4. **Enable Claude Code OTel locally** (`CLAUDE_CODE_ENABLE_TELEMETRY=1` + an OTLP exporter) so future sessions emit `claude_code.token.usage` and `claude_code.cost.usage`. It is an approximation, not a bill, but it is per-request cost the transcript does not have.
5. **Recover agy tokens, or stop counting them.** Cheapest: route future agy work through `agy -p --output-format json` and ingest the emitted per-step token fields. The alternative (decode the conversation-DB protobuf) is real schema work with an unverified payoff.
6. **Provision an OpenRouter key and probe `/api/v1/key`.** It is the strongest per-request dollar surface and the natural comparison point for the Kilo rate question, but it only matters if traffic can move.
7. **Mint a fine-grained Copilot PAT (`Plan:read`) and probe the user billing endpoint.** It is the only subscription with user-level dollars; the local `gho_` token is likely ineligible.
8. **Test Kilo project attribution with one deliberately attributable request.** Place `.kilo/config.json` with a project id, send a request, and check whether the dashboard or profile endpoint attributes it; also inspect whether `X-KiloCode-TaskId` is honoured. Until this is tested, per-project cost on Kilo is unverifiable and the "adding Kilo projects" plan is unproven.
9. **Settle peak vs off-peak with one known-token request** (read `microdollars_used`, send one request, compare the response `cost_microdollars` against both schedules at the request's UTC time). This mutates account state and spends money — ask first.

**Single cheapest probe per regime:**

| Regime | Cheapest probe | Cost |
| :--- | :--- | :--- |
| Kilo | `curl -s '.../api/profile/usage?period=all&viewType=personal' -H "Authorization: Bearer $KILO_API_KEY"` (+ `/balance`) | free, read-only |
| OpenRouter | `curl -s https://openrouter.ai/api/v1/key -H "Authorization: Bearer $OR_KEY"` | needs a key |
| Copilot | `gh api /users/{user}/settings/billing/premium_request/usage` with a fine-grained PAT | needs a token |
| Codex | read one existing rollout `token_count` event locally | free, offline |
| Claude | `/usage` panel, or enable OTel export | free local config |
| Agy | `agy -p '<prompt>' --output-format json` | spends quota |
| Cerebras, z.ai | console Cost CSV export | manual |

## 6. What this doc does not establish

Stated plainly so the next reader does not mistake a finding for a guarantee.

- **That Kilo billed the handoff's per-record amounts.** It establishes only that the rate equals Kilo's published schedule and that Kilo's own account-day totals are reproduced by that schedule. The per-record figure remains an estimate.
- **Whether Kilo charges flat peak or pass-through off-peak.** Unresolved, and worth ~2× on off-peak traffic.
- **Whether agy's protobuf integer fields are token counts.** No `.proto` schema was found; the varints are unlabelled.
- **The premium-request-to-USD multiplier for Copilot.** `requests.cost` correlates with `totalPremiumRequests` (803.64) but is not dollars, and the rate is not on disk.
- **Whether the Copilot `gho_` token can call the billing API.** Not probed; the endpoint was identified but not called.
- **Whether Kilo honours `.kilo/config.json` or any project header.** The client sends only `Authorization` and `X-KiloCode-OrganizationId`; per-project attribution on Kilo is untested.
- **A full pairwise dedupe of the 2,939 claude files.** Only session-id and basename checks were done; content hashes were not.
- **Whether the local OTel estimate matches any provider number.** For a subscription it never will; OTel is a local list-price estimate by its own docs.
- **Anything on the host or other machines.** The jail sees only this container home; host agent stores are out of reach by construction.
- **That the rate cards are stable.** Kilo's `/models`, OpenRouter's `/models`, and the DeepSeek pricing page are point-in-time; the undocumented Kilo endpoints may change without notice.

## Sources

- [local-sources](../reference/local-sources.md) — the per-store schema and the three measured blind spots this doc extends; its Copilot blind spot 3 is corrected in [§1.1](#11-coverage-matrix).
- [environment](../reference/environment.md) — the wire-bridge constraint and the billing regimes present.
- [provider-billing-apis](./provider-billing-apis.md) — the per-provider survey; its Kilo row is corrected in [§1.1](#11-coverage-matrix) and [§3.2](#32-what-can-actually-validate-it--and-what-cannot).
- [usage-ledger](../reference/usage-ledger.md) — the fidelity, actual-vs-shadow, regime, coverage and dedupe vocabulary this doc uses.
- [Kilo pricing handoff](./kilo-pricing-handoff.md) — the $8.8757 figure whose validity [§3](#3-are-the-local-cost-figures-validatable) audits.
- [prior-art](./prior-art.md) — why no surveyed tool carries actual, shadow and regime together per event.
