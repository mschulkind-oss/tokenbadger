---
title: "Measuring provider performance beyond the bill: latency, throughput, and upstream switching"
author: "pi (write-perfdoc)"
date: 2026-09-21
status: in-review
tags: [research, performance, throughput, latency, openrouter, providers, measurement]
summary: "What is actually measurable about inference speed per agent and per provider, how to derive output tokens per second locally without mistaking a derived ratio for a measurement, and the OpenRouter per-generation surface that is the only place in this environment where speed can be attributed to a named upstream provider."
vantage:
  status-chip: true
---

# Measuring provider performance beyond the bill

**Status:** RESEARCH, measured and read in this jail on **2026-09-21**. Every local count is a point-in-time snapshot of a live corpus; every provider claim carries a URL and a check date, and a cell the primary source did not support says `unverified` rather than a guess.

**The one-sentence answer.** Speed is measurable in three tiers, and they are not interchangeable: the **provider** (OpenRouter) reports generation time per request attributed to a named upstream — that is ground truth; the **agents** leave enough local timing to *derive* an effective output rate, with a confound whose size you can measure but not eliminate; and **agy** leaves nothing usable at all. A per-model speed number with no named upstream is not a weaker measurement, it is an incomparable one, because one model slug is routinely served by many upstreams at different speeds and different cache behaviour.

**Reads with:** [usage-ledger](../design/usage-ledger.md) (the fidelity, shadow/actual, regime and coverage vocabulary this document extends with a timing counterpart), [data-sufficiency](./data-sufficiency.md) (what the corpus can and cannot answer for cost), [provider-cost-comparison](./provider-cost-comparison.md) (the same model on two gateways, cost side), [local-sources](../reference/local-sources.md) (exact per-store field shapes), and [provider-billing-apis](./provider-billing-apis.md) (which provider exposes a usage or cost API).

## Astra and local Qwen: live check, October 5, 2026

**Descriptive evidence, not a matched benchmark.** Collection at approximately
18:07 UTC found 743 Astra requests in the music repository, all requesting
`xhigh` reasoning. Only 252 exported legacy timing; 491 lacked it. The newest
50 exported requests had no timing. Both comprehensive scans exited 2 (partial
coverage), with uncapped request details. No model calls or configuration changes
were made.

Source reinspection found newer `message.tokStats.e2e` timing that the collector
currently omits. Across 402 successful Astra responses through 18:08 UTC, this
millisecond duration agreed with record completion minus message start within
5 ms for 90% of records. It supports client completion duration, not provider
streaming speed. The meaning of `tokStats.wait` was not source-verified and it is
not treated as time to first content.

| Population | Timed calls | Median completion | 90th-percentile completion | Median output / completion |
| :--- | ---: | ---: | ---: | ---: |
| Astra, newest 50 source responses | 50 | 34.70 s | 125.72 s | 19.84 tokens/s |
| Astra, all newer source timing | 402 | 31.54 s | 140.10 s | 19.53 tokens/s |
| Local Qwen 3.8 27B, retained Pi history | 17 | 36.87 s | 270.65 s | 9.72 tokens/s |

Output includes reasoning, not just visible text. The local samples came from
September 16 through October 1, outside the music repository, with thinking
requested off. Eight of 25 local requests lacked timing. Astra's older 252 timed
calls had median first content of 15.93 s versus 3.26 s locally; this does not
establish first-content latency for the latest Astra run. Astra's latest 50 calls
had median output 699 tokens and reasoning 431 tokens (separate medians, not a
fraction). Its requested effort is a plausible latency contributor, not an
isolated cause. Provider queueing and server-applied settings were not measured.

**Verdict:** Astra is visibly slow on the current recorded workload. Local Qwen
historically starts sooner but has lower effective total-output throughput;
there is no evidence here that it would finish equivalent tasks faster. The
collector needs support for the already-recorded newer timing before its missing
performance fields can be interpreted as producer absence. Exact settings and
transport comparison requirements remain in the
[request evidence contract](../reference/request-evidence.md).

Private collector inputs remain under the durable workspace directory. The
source cross-check projected only timing and usage, without using prompt or
response content. No roadmap priority or dependency changed in this check.

## 1. What is measurable

Speed is four different quantities that are casually collapsed into one word. Keeping them apart is most of the work:

- **Time to first token (TTFT)** — dispatch to the first streamed token. Network + queue + prefill.
- **Total latency** — dispatch to the last token. TTFT + decode + client overhead. This is the number a user feels on a single turn.
- **Output tokens per second** — decode or *effective* rate. Dividing output tokens by total latency gives an **effective** rate that silently includes TTFT; only fitting the intercept out gives a **marginal decode** rate.
- **Throughput including tool time** — wall-clock output tokens per second across a turn or an agent, where most of the elapsed time may be tool execution or idle, not inference. This is an agent-fleet metric, not a model metric.

### 1.1 Fidelity vocabulary for timing

The ledger assigns each token field `observed` / `estimated` / `unavailable` ([usage-ledger §4.2](../design/usage-ledger.md#42-fidelity-per-token-field)). Timing needs a parallel triple, because a *derived* duration is not the same kind of thing as an *observed* one and the difference is exactly what an error bar describes:

| Timing fidelity | Meaning | Error character |
| :--- | :--- | :--- |
| `measured` | The provider itself reported the duration for that request, attributed to the request. | Provider-side boundary; may still include prefill/queue (see [§3](#3-openrouter-the-one-place-with-ground-truth)). |
| `derived` | Computed locally from two timestamps or from a session aggregate. | Carries a stated confound and, where measurable, its size. Never present as a measured latency. |
| `unavailable` | The store has no timing, or no token count to divide by. | Not zero, not "fast". |

The load-bearing rule mirrors the token rule: **a derived rate is not evidence of a provider's decode speed.** It is a ratio of two locally observed quantities, one of which (the duration) is a whole round trip and the other of which (the token count) may itself be an estimate. A `measured` field can still be the wrong quantity — OpenRouter's `generation_time` is provider-measured *and* starts at upstream dispatch, so it includes queue and prefill; provenance and semantic scope are two separate axes.

### 1.2 The measurability matrix

Cell text names the mechanism and its fidelity. `—` means the store does not exist; `impossible` means it exists but structurally lacks the input.

| Agent (store) | Time to first token | Total latency | Output tokens/s | Throughput incl. tool time |
| :--- | :--- | :--- | :--- | :--- |
| **Claude Code** (`cost-state`) | `impossible` — no request-start timestamp anywhere in the transcript | `derived` session aggregate — `totalAPIDuration` (207 usable records) | `derived` session aggregate — `outputTokens / totalAPIDuration` | `derived` — `totalAPIDuration` + `totalToolDuration` against `totalDuration` |
| **Claude Code** (transcript records) | `impossible` — no start timestamp | `impossible` | `impossible` | `impossible` |
| **Claude Code** (OpenTelemetry, not enabled here) | `measured` — span `claude_code.llm_request.ttft_ms` | `measured` — event `claude_code.api_request.duration_ms` | `derived` from the two above | `unavailable` (metrics are token/cost/active-time only) |
| **pi** (`sessions`) | `unavailable` at request grain; a `derived` upper bound from ≤20-token responses | `derived` — record `timestamp` minus `message.timestamp` (2,947 usable records) | `derived` effective — `output / round-trip`, with a measurable TTFT confound | n/a — per-response, no turn aggregate |
| **pi** (`workflows`) | `unavailable` | `derived` — per-agent `startedAt`/`endedAt` (238 agents) | `derived` wall-clock | yes — this *is* the wall-clock metric, includes tool time and idle |
| **Codex** (`rollouts`) | `measured` per turn — `time_to_first_token_ms` on 284 `task_complete` events | `measured` per turn — `duration_ms`; `derived` per item from `started_at_ms`/`completed_at_ms` | `derived` on a 4.3% subset (text-only responses); turn-level `derived` otherwise | `derived` turn-level — spans the whole tool loop |
| **agy** (Antigravity) | `impossible` | `derived` crude — `created_at` at 1-second resolution; protobuf seconds+nanos pairs `unverified` | `impossible` — no token counts exist in any store | `impossible` |
| **Copilot** | `impossible` | `unavailable` per request; `derived` session aggregate — `totalApiDurationMs` at `session.shutdown` | `impossible` per request (session token totals exist but no duration pairing per model) | `derived` session-level only |

**Per-metric caveats.** The same matrix, read by metric:

| Metric | Agent | Caveat |
| :--- | :--- | :--- |
| TTFT | Claude, pi, agy, Copilot | Not recoverable per request from any local store. For pi and Claude the round trip is all you have; subtracting a tiny-output median gives an **upper bound** on prefill+queue, not TTFT. |
| TTFT | Codex | Genuinely measured per turn, but "turn" is the wrong grain for a model claim: a turn spans the tool loop, so its TTFT includes the client's resend after each tool result. |
| TTFT | Claude OTel | The only per-request local TTFT in the ecosystem, and it requires `CLAUDE_CODE_ENABLE_TELEMETRY=1` plus an exporter; neither is set here. |
| Total latency | pi | The derived round trip is millisecond-resolution and client-bounded: it includes the client's own serialization and streaming handling, not just the provider. |
| Total latency | Codex | `duration_ms` per turn includes tool execution between model calls. |
| Output tokens/s | Claude, pi | Derived effective rate, TTFT-included. See [§2.6](#26-where-a-local-figure-is-misleading). |
| Output tokens/s | Codex | Reliable only on the ~4% of responses that are pure text; a tool-call response's argument tokens have no per-item duration, so the naive pairing overestimates. |
| Throughput incl. tool | pi workflows, Codex turns | This is the number that decides wall-clock cost of a fan-out, and it is dominated by tool and queue time, not by decode rate. |

### 1.3 Provider-side surfaces

Only one provider in this environment exposes per-request generation timing, and it is the one the operator wants to compare.

| Provider | Per-request timing | Per-provider speed statistics | Dollars? | Precondition | Checked |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **OpenRouter** | Yes, live (`X-OpenRouter-Metadata: enabled`) and post-hoc (`GET /api/v1/generation?id=`) | Yes — per endpoint `latency_last_30m`, `throughput_last_30m`, `perf_last_30m_by_workload` | Yes, per generation and per day | API key for `/generation`; key or cookie for the percentile block | 2026-09-21 |
| **Kilo** | Yes on the wire (`usage.time_to_first_token`, `usage.provider`) — **dropped before it reaches any transcript** | No | `cost_microdollars` on the wire; no read-back API | normal key | 2026-09-21 |
| **Cerebras** | No | Prometheus `ttft_seconds`, `tpot`, `e2e_latency_seconds`, `queue_time_seconds` — **dedicated endpoints only**, last complete minute | no (metrics only) | dedicated endpoint + org id | 2026-09-21 |
| **Anthropic** | No field in the Messages API; only client-side OTel | No | org admin only | — | 2026-09-21 |
| **z.ai** | No — `latency`/`ttft`/`throughput` do not appear in its OpenAPI | No | console only | — | 2026-09-21 |
| **OpenAI** | No timing field in the OpenAPI; the `openai-processing-ms` response header is unverified | No | org admin only | — | 2026-09-21 |
| **Google Gemini** | No — responses carry `usageMetadata` only | No | Cloud Billing → BigQuery | — | 2026-09-21 |
| **GitHub Copilot** | No | No | yes, user-level billing API | PAT / App token with `Plan:read` | 2026-09-21 |

The Kilo row is the sharpest finding in this table. The gateway **documents** `usage.time_to_first_token` ("Latency to first token (streaming only)") and `usage.provider` ("Inference provider that served the request") in the response usage object ([Kilo usage-and-billing](https://kilo.ai/docs/gateway/usage-and-billing), checked 2026-09-21), and pi **does not persist them**: pi's usage object is `{input, output, cacheRead, cacheWrite, reasoning, totalTokens, cost}` with no `ttft` and no upstream provider. On the wire-bridge path the loss is in source: `internal/wirebridge/response.go` maps only `prompt_tokens`→`input_tokens` and `completion_tokens`→`output_tokens`, and `internal/wirebridge/stream.go` emits a zero-value `message_start` usage and only `output_tokens` in `message_delta` ([usage-ledger §3.4](../design/usage-ledger.md#34-what-the-wire-bridge-preserves)). So the dominant metered path currently has **neither upstream attribution nor TTFT**, and both are one pass-through change away — no spend, no provider change.

## 2. Local derivation: output tokens per second from what exists

Nothing here is a measurement of a provider's decode rate. Each is a derived effective rate with a named denominator.

### 2.1 Claude: per-session, from the cost-state aggregate

`cost-state` is a session-terminating record, not a per-request one. Its timing fields are `totalAPIDuration`, `totalAPIDurationWithoutRetries`, `totalToolDuration` and `totalDuration`, and its per-model `modelUsage` map carries `outputTokens` (plus `thinkingTokens`, which is a subset of output) but **no duration**. So a rate is defined only for the session:

```text
output_tokens_per_second = modelUsage[*].outputTokens.sum / (totalAPIDuration / 1000)
```

Coverage measured corpus-wide: 280 `cost-state` records across 257 top-level session files; 119 files (46%) carry at least one `cost-state` line; 207 records have `totalAPIDuration > 0` (the other 73 have `totalAPIDuration == 0` with an empty `modelUsage` map and `totalCostUSD == 0` — "nothing recorded", not a fast session). Grouped by the dominant model per session, the derived rates were: `claude-opus-5` 73.1 tok/s (n=25), `claude-opus-5[1m]` 74.1 (n=50), `glm-5.3[1m]` 39.4 (n=7), `deepseek/deepseek-v4.1-flash[1m]` 115.6 (n=1).

**What the ratio contains.** The denominator is the full API round trip (dispatch to stream end), so it **includes TTFT, prefill, queue and retries**; `totalAPIDurationWithoutRetries` exists precisely to subtract retry time. The numerator **includes thinking tokens**. It **excludes** tool time, which is in the disjoint `totalToolDuration`. So this is an effective average rate *while the API was generating*.

**Why the numerator is the weak part.** Claude's own token counts are the least trustworthy in the corpus. On the same session that yields three different output totals (43,450 raw, 12,940 deduped by `message.id`, 18,783 self-reported), `cost-state` carries the 18,783 figure and sets `hasUnknownModelCost: true`; the implied rate is exactly $25.00/Mtok ([local-sources blind spot 1](../reference/local-sources.md#blind-spot-1--claudes-accounts-carry-three-disagreeing-output-token-counts)). Using the deduped transcript count in the numerator instead of the cost-state count moves `opus-5[1m]` from 74.1 to 30.4 tok/s, because on long or compacted sessions `cost-state` accumulates across resumes the current transcript file does not contain. A tok/s figure built on `cost-state` is therefore a **ratio of two uncertain quantities**. Report it as a session-level effective rate with the numerator's provenance attached, never as a decode rate.

### 2.2 pi: per-response, from the two timestamps

pi is the only local store that gives a genuine per-response duration without instrumentation. Each assistant `message` carries `timestamp` set at **request dispatch**, while the enclosing record's `timestamp` is set at **record write** (response completion). The evidence is structural and consistent: on consecutive turns the assistant `message.timestamp` lands 9–31 ms after the preceding user/toolResult record, and the record `timestamp` lands 1.8–6.6 s later.

```text
round_trip_s = (record.timestamp - message.timestamp) / 1000
effective_tok_s = message.usage.output / round_trip_s
```

Coverage: all 3,074 assistant records carry `message.timestamp`; 2,947 yield a usable positive delta (126 discarded for `output == 0`, 1 for `dt <= 0`). This is **this document's own snapshot** of a live store: [usage-by-repo §2](../reference/usage-by-repo.md#2-the-corpus-at-a-glance) reads 3,700 assistant records for the same store on the same day, and the store grows during a working day. The two counts are readings taken at different moments, not a definitional disagreement about the store; the rates below are reported at this snapshot's record set. Naive aggregate rates (`sum(output)/sum(delta)`) measured: `kilo/deepseek-v4.1-flash` 112.3 tok/s (n=1,419), `zai/glm-5.3` 37.8 (n=963), `openai-codex/gpt-5.6-terra` 39.1 (n=446), `zai/glm-4.6` 27.3 (n=107), `openai-codex/gpt-5.6-luna` 26.8 (n=11).

**The confound is large and measurable.** The per-record distribution spans p10 12.9 to p90 145.5 tok/s — about an 11× spread — because short responses amortise a fixed TTFT over few tokens. Fitting `delta = a + b·output_tokens` by least squares per (provider, model) separates the intercept from the marginal rate:

| Provider / model | Intercept `a` | Marginal `1/b` | Naive aggregate | Stratified naive by output length |
| :--- | ---: | ---: | ---: | :--- |
| kilo / deepseek-v4.1-flash | 5.41 s | 234.2 tok/s | 112.3 tok/s | 22.3 (<200 tok), 51.5 (200–500), 82.9 (500–1,000), 116.8 (1,000–2,000), 178.5 (>2,000) |
| zai / glm-5.3 | 5.09 s | 57.9 tok/s | 37.8 tok/s | — |
| openai-codex / gpt-5.6-terra | 2.27 s | 55.4 tok/s | 39.1 tok/s | — |
| zai / glm-4.6 | 4.40 s | 33.5 tok/s | 27.3 tok/s | — |

Two numbers in the same row differ by 2×, and the naive figure is not wrong — it is the effective rate at *that* output-length mix. The pure TTFT+prefill+queue floor is visible in tiny responses (`output ≤ 20`): median round trip 0.78 s for `glm-5.3` (n=98, min 0.31), 0.91 s for `deepseek` (n=17, min 0.57), 2.38 s for `gpt-5.6-terra` (n=3, min 1.86). At ≤100 tokens the median is ~5 s, so on real turns **prefill and queue, not the floor, dominate** — a large part of that intercept scales with prompt size, which is why a fixed-prompt protocol ([§4](#4-the-fair-comparison-protocol)) is mandatory.

**Cross-check.** The two independent local channels agree closely on shared models: `glm-5.3` 39.4 (Claude) vs 37.8 (pi); `deepseek-v4.1-flash` 115.6 (Claude) vs 112.3 (pi). That is real evidence the *method* is consistent — but both channels amortise TTFT, so agreement of two derived estimators is corroboration, not independent ground truth.

**Assumption to flag.** The dispatch/completion reading of the two timestamps is inferred from record ordering and sub-100 ms gaps, **not confirmed from pi source**. It could be wrong by a constant client-side offset; the only clean disproof is to instrument one request end to end. pi also records served-model substitution: 108 of 3,074 records (3.5%) requested `glm-4.6` and carry `message.responseModel: "glm-5.3-flash"`, and pi records no upstream provider at all on the `kilo` path (`provider` is the gateway).

### 2.3 Codex: per-turn and per-item, from rollout telemetry

Codex is the best locally-timed agent for latency. Every `event_msg` of type `task_complete` (284 records) carries `duration_ms` and `time_to_first_token_ms`; `turn_aborted` (40) carries `duration_ms`; and every `item_completed` event carries `started_at_ms`/`completed_at_ms` with **0 missing** timestamps (n=5,497 Reasoning, 1,063 AgentMessage, 3,368 CommandExecution, 444 CollabAgentToolCall, 26 ContextCompaction). Turn TTFT measured p10 1,969 / p50 3,946 / p90 13,460 ms.

Two derived throughput views, both qualified:

- **Turn-level** (includes the tool loop): 25.9 tok/s aggregate over 1,680,359 output tokens / 64,897 s; median per-turn 34.5.
- **Per-response** (the honest model-speed view): pair each `token_usage_record` with the sum of Reasoning+AgentMessage item durations since the previous one, and keep only responses with a text AgentMessage and no tool call. That yields **239 responses, 4.3% of all responses**, median 54.8 tok/s, aggregate 48.5 tok/s. The subset is small because most Codex responses emit a tool call, and **tool-call argument tokens have no item duration**, so extending this pairing to tool-call responses overestimates throughput. The 48.5 figure agrees with pi's independent fitted `gpt-5.6-terra` marginal rate (55.4), which is reassuring but not proof.

### 2.4 agy: impossible, not slow

226 transcript files / 16,890 records carry only `{step_index, source, type, status, created_at, content, tool_calls, thinking, truncated_fields, exit_code, error}` — zero token, cost, usage or model keys. `created_at` has **1-second resolution across all 39,200 timestamp values** (none with fractional seconds), so per-step latency is coarse, and there is no token count to divide by. The conversation DBs contain seconds+nanos protobuf pairs that look like per-step start/end timestamps, but no schema was found and the roles are `unverified`. **Even if decoded, agy throughput stays impossible**, because the denominator does not exist in any store.

### 2.5 Copilot: session-level `totalApiDurationMs` and nothing per request

`session.shutdown` events carry `totalApiDurationMs` and per-model token totals in `modelMetrics.<model>.usage`, but no per-request timing and no pairing of one model's tokens to its own duration. A session-level effective rate is derivable; a model-comparative rate is not.

### 2.6 Where a local figure is misleading

State these plainly rather than shipping the number:

- **Tool execution inside the same turn.** A pi response delta or a Codex turn spans the client's tool loop; a pi per-response delta does not include the preceding tool call (it starts at dispatch), but a **turn-level** or **workflow-agent** figure does. Never compare an agent-wall-clock rate to a decode rate.
- **Retries.** Claude exposes the difference directly (`totalAPIDuration − totalAPIDurationWithoutRetries`); a retried pi request inflates the delta; OpenRouter's `attempts[]` records fallbacks ([§3.2](#32-live-routing-metadata)). Retries are both a timing confound and a token-cost amplifier ([§5](#5-what-speed-is-worth)).
- **Streaming versus buffered.** TTFT is only defined for streaming, and on a buffered response the whole generation folds into "time to first byte". The wire-bridge's stream path also drops the trailing usage chunk, which corrupts the *token* side on exactly the requests where timing is cleanest ([usage-ledger §3.4](../design/usage-ledger.md#34-what-the-wire-bridge-preserves)).
- **Thinking tokens.** Claude's `thinkingTokens` is a subset of `outputTokens` (0 of 483 `modelUsage` entries have thinking > output; 180 have thinking > 0), so a reasoning-heavy model's output rate is not comparable to a non-reasoning one's. For pi, `reasoning` is a separate counter; decide explicitly whether the numerator is `output` or `output + reasoning` and say so.
- **Prompt growth and cache warmth.** The minute-scale intercept scales with prompt size and cache state; within one session the prompt grows monotonically. A rate averaged over a session is an average over a moving prompt.
- **Duplicate records.** Claude writes one record per content block repeating the full usage; the raw record stream inflates any per-record timing. Dedupe by `message.id` first ([usage-ledger §6](../design/usage-ledger.md#6-identity-and-deduplication)).
- **Served-model substitution.** pi's `responseModel` shows the provider returning a different model than requested (108 records). A rate attributed to the requested slug can belong to another model.
- **Workflow wall clock includes idle.** pi workflow agent rates (p10 31.1 / p50 55.1 / p90 133.8 tok/s over 238 agents) include waiting, so they bound agent throughput, not model speed.

## 3. OpenRouter: the one place with ground truth

OpenRouter is the only provider reachable from this environment that reports per-request generation timing *and names the upstream provider that served the request*. That combination is what makes an upstream-switching analysis possible at all.

### 3.1 The per-generation surface

Two ways in, same fields: send `X-OpenRouter-Metadata: enabled` (legacy `X-OpenRouter-Experimental-Metadata`) and read `openrouter_metadata` from the live response ([create-a-chat-completion](https://openrouter.ai/docs/api/api-reference/chat/create-a-chat-completion.md), checked 2026-09-21), or look the generation up afterwards with `GET /api/v1/generation?id=<id>` ([OpenRouter OpenAPI](https://openrouter.ai/openapi.json), checked 2026-09-21). The fields that matter here:

| Field | What it is | Use |
| :--- | :--- | :--- |
| `generation_time` | Milliseconds "from dispatching the upstream request until its response body ended" — the docs say verbatim "Divide the completion token count by this for throughput" | The provider-measured numerator/denominator for a per-upstream rate |
| `latency` | Total latency in milliseconds | End-to-end; the difference from `generation_time` is client/network overhead |
| `provider_name` | "Name of the provider that served the request" | **Upstream attribution** |
| `upstream_id` | Identifier of the serving upstream | Distinguishes deployments behind one provider name |
| `provider_responses` | "List of provider responses for this generation, including fallback attempts" | Detects fallback switching |
| `tokens_completion`, `native_tokens_completion`, `native_tokens_reasoning` | Completion tokens, native count, reasoning count | Choose the right numerator; reasoning may be reported separately |
| `tokens_prompt`, `native_tokens_cached` | Prompt tokens and cached tokens | Cache state per request |
| `total_cost`, `upstream_inference_cost` | Dollars charged and upstream cost | The cost axis to join against speed |
| `streamed`, `service_tier`, `is_byok`, `data_region`, `model`, `created_at` | Serving descriptors | Controls: a buffered response has no usable TTFT; a different tier or region is a different product |

**Two caveats before dividing.** `generation_time` starts at *upstream dispatch* — it excludes the gateway's own overhead but **includes the upstream queue, prefill and TTFT**, so `tokens_completion / (generation_time/1000)` is an *effective* rate, not a pure decode rate. OpenRouter's own latency documentation gives the decomposition "Total Latency = TTFT (Network + Queue + Prefill) + (Output Tokens / Generation TPS)" ([provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md), checked 2026-09-21), so TTFT and decode are separable in principle, but not from `generation_time` alone. And if a response is not `streamed`, timing semantics change. Retention for `/generation` is **not documented** — whether a generation record survives long enough for a retroactive backfill is `unverified`.

### 3.2 Live routing metadata

The metadata block adds the routing decision that produced the response: `endpoints.available[]` as `{model, provider, selected}` (which upstream was chosen out of the candidate set), `attempt` and `attempts[]` as `{provider, model, status}` (the fallback chain), and `strategy` (`direct` / `auto` / `fallback` / `pareto`). That is the raw material for a switching analysis: a `selected` provider other than the pinned one, or an `attempts[]` entry with a non-success status, is a switching event with a cause.

### 3.3 Per-provider speed statistics

`GET /api/v1/models/{author}/{slug}/endpoints` returns per endpoint `provider_name`, `tag`, `quantization`, `status`, `uptime_last_5m/30m/1d`, `latency_last_30m` and `throughput_last_30m` (`PercentileStats` with p50/p75/p90/p99; latency is documented as time-to-first-token for text), plus `perf_last_30m_by_workload`, which is documented as visible only when authenticated. **Measured here unauthenticated on 2026-09-21: all 22 endpoints of `deepseek/deepseek-v4.1-flash` returned `latency_last_30m: null` and `throughput_last_30m: null`, and 0 of 28 endpoints across three other models returned either.** So the percentile block is real but key-gated in this environment; the machine-readable route to it needs a key. OpenRouter's routing controls confirm the same internal data exists per (model, provider): `provider.sort.by` ∈ `{price, throughput, latency}`, `provider.preferred_min_throughput`, `provider.preferred_max_latency`, and the docs' statement that it "tracks latency and throughput metrics for each model and provider using percentile statistics calculated over a rolling 5-minute window".

### 3.4 The upstream-switching analysis

**Attribute every generation to an upstream.** For each response, record `provider_name` and, where present, `upstream_id`; where only aggregate data is available, `GET /api/v1/activity` breaks per-UTC-day usage down by `model`, `model_permaslug`, `provider_name` and `endpoint_id` with `requests`, tokens and `usage` USD ([usage-accounting](https://openrouter.ai/docs/cookbook/administration/usage-accounting.md), checked 2026-09-21) — provider switching visible as share, but **without latency or throughput**. The per-generation endpoint is the only source that pairs a provider with a speed.

**Define the switching rate.** With a window of generations and a reference upstream (the one you pinned or intended):

```text
share(provider)         = generations served by provider / total generations
switching_rate          = 1 - share(reference)
consecutive_switch_rate = switches to a different provider than the previous
                          generation / (total generations - 1)
fallback_rate           = generations whose attempts[] contain a non-success
                          status before success / total generations
```

Report all four rather than one number: `share` describes routing outcomes, `consecutive_switch_rate` describes churn (and therefore cache thrash), and `fallback_rate` separates *price-based* routing from *failure-recovery* switching. A fallback switch is a quality signal; a price-routing switch is not.

**Compare upstreams fairly.** You cannot attribute a speed sample to an upstream you did not control. Pin with `provider.only` / `provider.order` (or `:nitro` / `:floor` deliberately, understanding what they optimise) and then compare; an unpinned run measures the router's blend, which changes with the load balancer's inputs and with sticky routing (OpenRouter documents sticky routing to preserve cache hits; the exact pin duration is `unverified` here). Hold the model version, the endpoint quantization, the service tier and the time of day constant, and stratify by output length because the TTFT intercept dominates short responses.

**Join speed to cost per upstream.** `total_cost` and `upstream_inference_cost` arrive on the same generation record, so the analysis produces a frontier, not a ranking: for `deepseek/deepseek-v4.1-flash`, the same slug has 22 endpoints whose output rates run from $0.42/M (DeepInfra) to $0.66/M (Fireworks) against Kilo's $1.20/M flat peak ([provider-cost-comparison](./provider-cost-comparison.md), per-endpoint roster read 2026-09-21). Whether the cheapest endpoint is also the fastest is exactly what the protocol in [§4](#4-the-fair-comparison-protocol) answers.

### 3.5 Why a per-model speed claim is meaningless without the upstream

Three documented facts combine into this conclusion:

1. **One slug, many upstreams.** `deepseek/deepseek-v4.1-flash` has 22 endpoints; each is a different operator with its own hardware, quantization (`quantization` is a per-endpoint field) and price.
2. **Different cache behaviour.** Only DeepSeek's own endpoint advertises implicit prefix caching; an unpinned deployment can land on a host without it, which changes both prefill time (a speed effect) and the cache-read price (a cost effect) ([usage-accounting](https://openrouter.ai/docs/cookbook/administration/usage-accounting.md), [provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md), checked 2026-09-21).
3. **Default routing load-balances by price**, so consecutive identical requests can be served by different upstreams.

Therefore "`deepseek-v4.1-flash` runs at X tok/s" is undefined until the upstream is named. The correct unit is **`(model slug, upstream provider, endpoint)`** — and `upstream_id` is the tie-breaker when a provider name spans multiple deployments. This is the speed counterpart of the cost document's rule that an unpinned OpenRouter deployment is not the same product as a pinned one.

### 3.6 What the other providers leave on the floor

- **Kilo** returns `time_to_first_token` and the serving `provider` on the wire and there is no documented read-back endpoint, so unless the harness or the bridge persists them they are gone ([Kilo usage-and-billing](https://kilo.ai/docs/gateway/usage-and-billing), checked 2026-09-21). This is the cheapest available fix: a pass-through and a pi usage-field extension, no spend.
- **Cerebras** publishes real TTFT/TTOT/e2e/queue Prometheus metrics but only for **dedicated** inference endpoints, aggregated to the last complete minute with no history ([Cerebras metrics](https://inference-docs.cerebras.ai/api-reference/metrics/retrieve-metrics.md), checked 2026-09-21). The pay-as-you-go key present here cannot call it; a rate is obtainable only as `output_tokens_total` per minute on a dedicated endpoint.
- **z.ai** exposes nothing: its OpenAPI contains zero occurrences of `latency`, `time_to_first`, `ttft` or `throughput` ([z.ai OpenAPI](https://docs.z.ai/openapi.json), checked 2026-09-21).
- **Anthropic** exposes nothing per request in the Messages API; the only route is client-side Claude Code OTel (`ttft_ms` on the `claude_code.llm_request` span, `duration_ms` on the `claude_code.api_request` event), which requires `CLAUDE_CODE_ENABLE_TELEMETRY=1` and is not enabled ([Claude Code monitoring](https://docs.claude.com/en/docs/claude-code/monitoring-usage.md), checked 2026-09-21). This is the only per-request local TTFT in the ecosystem; it is off, and turning it on is the capture-channel decision settled in [OQ-10](../design/usage-ledger.md#decision-ledger).
- **OpenAI** documents no timing field; the widely-seen `openai-processing-ms` response header could not be verified from here (the docs host returns 403 in this jail) and is marked `unverified`.

## 4. The fair-comparison protocol

The point of a protocol is that a single request is not evidence. Two measurements from this corpus make that concrete: pi's per-record effective rate spans **p10 12.9 to p90 145.5 tok/s (~11×)** on one model, and the *same model's* aggregate naive rate moves **22 → 179 tok/s** purely as output length grows. A one-shot comparison is a draw from an 11×-wide distribution confounded with the shape of the task.

### 4.1 What to hold constant

1. **The prompt.** Same system prompt, same context length, same tool-definition payload. Prefill and queue scale with prompt size, and the measured intercepts are 2.3–5.4 s — large enough to dominate a short response.
2. **The output shape.** Fix target output lengths and report a rate **at a stated length**, or fit `duration = TTFT + output/rate` and report the intercept and the marginal rate separately. Never compare a short reply on A to a long code block on B.
3. **Streaming on both arms.** TTFT is only defined for streaming; buffering folds it into generation.
4. **Cache and session state.** A warm KV cache changes prefill by seconds. Either replay the same prefix sequence on both arms or state the cache state and hold it equal.
5. **The upstream.** Pin `provider.only` / `provider.order`. Otherwise you are measuring the router.
6. **Model version, quantization, service tier.** One slug spans many endpoints; a quantized host and a full-precision host are different products.
7. **Time of day and day.** DeepSeek halves its price off-peak ([DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing), checked 2026-09-21), and OpenRouter's own statistics are 5-minute rolling with 30-minute summaries. Repeat across both windows.
8. **Retries.** Exclude or record them; a retried request inflates duration and re-bills tokens.
9. **Overhead separation.** For an agent, separate model time from tool and queue time; do not present a wall-clock agent rate as a model rate.

### 4.2 How many samples

Heavy-tailed distributions need rank statistics, not means. A practical, honest default:

- **≥30 samples per (upstream × output-length bucket)** to estimate a median with a usable interval; **50 is better**. With fewer than ~10 you cannot distinguish a slow provider from a tail draw.
- Report **p50 and p90**, plus n, as a distribution. A mean alone hides the tail that decides whether a turn feels fast.
- Use a rank test (e.g. Mann–Whitney) for the pairwise claim, and accept that n=30 gives modest power to detect a 1.5× difference. State the interval; do not overclaim a winner from overlapping ones.

### 4.3 A concrete cheap run

One model, two pinned upstreams, three target output lengths, 30 samples each = **180 requests**; repeat the whole block in the off-peak window for a time-of-day control. At the measured baseline card ($0.30 in / $1.20 out / $0.006 cache read) a ~200-token prompt plus ~600 output tokens is about **$0.0008 per request**, so the full protocol lands **under $0.50** — less than a single measured interactive conversation-day ($2.44). The expensive part is the analysis, not the spend.

```bash
# Sketch: one pinned-arm sample, metadata returned live. Fill in the key.
# provider.order pins the upstream; metadata returns generation_time + provider.
curl -sS https://openrouter.ai/api/v1/chat/completions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'X-OpenRouter-Metadata: enabled' \
  -H 'Content-Type: application/json' \
  -d '{"model":"deepseek/deepseek-v4.1-flash",
       "provider":{"only":["DeepInfra"]},
       "stream":true,
       "messages":[{"role":"user","content":"Write exactly 400 words of lorem ipsum."}]}' \
| jq '{provider:.openrouter_metadata.endpoints.available,
       gen_ms:.openrouter_metadata.generation_time,
       attempts:.openrouter_metadata.attempts}'

# Post-hoc: same fields for a generation you already made.
curl -sS "https://openrouter.ai/api/v1/generation?id=$GEN_ID" \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
| jq '{provider_name, upstream_id, generation_time, latency,
       tokens_completion, native_tokens_reasoning, streamed,
       tokens_prompt, native_tokens_cached, total_cost}'
```

### 4.4 What the protocol cannot conclude

It measures the upstreams on the days and hours tested, at the prompt and output shapes tested, on one model. It cannot generalize to other models, to other times, or to an unpinned router. It cannot separate TTFT from decode unless you fit across output lengths. And with no OpenRouter key in this jail, even the cheap run is blocked until one is provisioned ([provider-billing-apis OQ-R1](./provider-billing-apis.md#OQ-R1)) — the zero-cost alternative is to build the local view from Claude `cost-state` and pi deltas first ([§2](#2-local-derivation-output-tokens-per-second-from-what-exists)) and treat it as the baseline the paid run refines.

## 5. What speed is worth

Speed does not reduce token cost. Cost is `sum(tokens × rate)` ([usage-ledger §1](../design/usage-ledger.md#1-goal)), and a faster host generates the same tokens for the same rate. So the honest accounting is narrower than it first appears.

**Where speed is a cost lever:**

- **It changes which endpoint you choose.** The same slug is listed at $0.42/M output on OpenRouter (DeepInfra) and $1.20/M on Kilo's flat-peak card ([provider-cost-comparison](./provider-cost-comparison.md), per-endpoint roster read 2026-09-21). If the cheap endpoint is also fast, speed and cost align; if the fast one is the pricier one, then speed has a price. Cerebras's `gpt-oss-120b` at ~3,000 tok/s costs $0.75/M output against Kilo's $0.17/M for the same model ([Cerebras pricing](https://www.cerebras.ai/pricing), checked 2026-09-21) — that is a speed purchase, and it is a cost lever.
- **It is sometimes sold explicitly.** OpenAI's Fast tier is 2× standard ([OpenAI pricing](https://platform.openai.com/docs/pricing.md), checked 2026-09-21); Anthropic's `service_tier` includes a priced `priority` tier ([Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing), checked 2026-09-21). Buying latency has a per-token price, and that belongs in the ledger as a rate, not a footnote.
- **Slow or flaky upstreams raise token cost indirectly.** Retries and fallback attempts re-bill tokens. Claude exposes `totalAPIDurationWithoutRetries` precisely because retried time is real; OpenRouter's `attempts[]` records failed attempts. A provider that fails 5% of requests and is retried can cost more in tokens than a slightly pricier reliable one. This is the one pure-token-cost consequence of speed.
- **Cache behaviour travels with the endpoint.** The same slug on a host without prefix caching pays full input price and re-prefills, so the endpoint choice couples speed and cache cost, not speed alone.

**Where speed is pure convenience:**

- **Metered traffic with the same rate.** A faster upstream at the same price is free performance. It improves wall-clock and nothing in the bill changes.
- **Interactive subscription use.** On the one measured Claude session, wall clock was 36,193,310 ms while API time was 162,444 ms and tool time 47,627 ms — **about 0.4% of the session was inference**. Per-turn user latency is dominated by the human, not the model. Faster decode is a nicer experience, not more work.
- **Fixed-fee subscriptions generally.** The fee does not move with speed, and the quota is measured in tokens or price-weighted units, not seconds. Community measurement indicates Claude's meter is price-weighted rather than raw-token ([community evidence](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits), checked 2026-09-21, single-account, secondary), and Copilot's newer regime is explicitly token-priced in AI credits ([Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md), checked 2026-09-21). So speed does not buy allowance; it lets you spend the same allowance in less wall-clock time — which can exhaust a window *sooner in the day*, not later.

**The capacity connection, stated carefully.** The operator's ruling is that capacity at 100% utilization is the quantity of interest, not utilization. Throughput is the *time derivative* of capacity consumption: it says how fast a fixed allowance is drawn down, not how large the allowance is. Combined with a cap that is bounded only from below — Codex's per-response `used_percent` series is the one window-state series on disk, and it never reached 100% ([rate-limit-capacity §4.1](./rate-limit-capacity.md#41-what-the-corpus-already-bounds-without-any-new-instrumentation)) — a throughput figure yields a **bound** on the time-to-exhaustion, not a measured time. It does not enlarge the cap. So the honest use of a speed measurement is: (a) as an input to endpoint selection, where it can track with price; (b) as the binding constraint in agent fan-out, where wall clock gates how many agents run at once; and (c) as a usability input for a capped subscription, where it changes whether a 5-hour window is workable, not whether it is bigger.

## 6. Results table

The columns a measurement would fill. Deliberately left empty rather than pre-filled with a plausible-looking number; populate from a dated run once a key exists. One row per (agent or upstream × output-length bucket).

| Date | Agent | Upstream provider | Model slug | Output bucket | n | TTFT p50 / p90 (ms) | Effective tok/s p50 / p90 | Marginal decode tok/s | Cache state | Source / fidelity | Notes |
| :--- | :--- | :--- | :--- | :--- | :-: | :--- | :--- | :--- | :--- | :--- | :--- |
| — | — | — | — | — | — | — | — | — | — | — | — |

Suggested fill rule: a cell from OpenRouter is `measured` (provider-reported, upstream named); a cell from Claude `cost-state` or pi deltas is `derived` (state the formula and the output-length bucket); a cell from agy or Copilot per-request is `unavailable`, written as such and never as zero.

## Fast-moving — verify before building

- **OpenRouter per-provider percentile fields.** `latency_last_30m` / `throughput_last_30m` returned `null` unauthenticated on 2026-09-21. Re-check with a key before relying on them; they may also be superseded by `perf_last_30m_by_workload`.
- **OpenRouter `/generation` retention.** Not documented. Whether per-request records survive long enough for a retroactive backfill is `unverified` and decides whether measurement must be live.
- **The endpoint roster and per-endpoint prices/quantizations.** 22 endpoints for `deepseek/deepseek-v4.1-flash` on 2026-09-21; the roster moves and the cheapest endpoint is not guaranteed servable.
- **Kilo's wire `time_to_first_token` and `provider`.** Documented but not observed live; the bridge drop is measured in source. Verify after any pass-through change.
- **Cerebras metrics scope.** Dedicated endpoints only, last complete minute, no history; the pay-as-you-go key cannot call it.
- **OpenAI `openai-processing-ms`.** Unverified — the docs host 403s from this jail and the OpenAPI lists no response headers.
- **Claude Code OTel field names.** `ttft_ms` / `duration_ms` are documented; the exact attribute set can change with the CLI version, and telemetry is off here.
- **pi's two-timestamp interpretation.** Inferred, not source-confirmed; a single instrumented request settles it.
- **The `unverified` OpenRouter sticky-routing pin duration.** Affects how long a pinned cache state can be assumed.

## Sources

- [OpenRouter OpenAPI description](https://openrouter.ai/openapi.json) — the `GenerationResponse` schema (`generation_time`, `latency`, `provider_name`, `provider_responses`, `upstream_id`) and the routing-parameter and percentile field names; read 2026-09-21.
- [OpenRouter create-a-chat-completion reference](https://openrouter.ai/docs/api/api-reference/chat/create-a-chat-completion.md) — the `X-OpenRouter-Metadata` header and the verbatim throughput instruction for `generation_time`; read 2026-09-21.
- [OpenRouter provider selection](https://openrouter.ai/docs/guides/routing/provider-selection.md) — `sort.by`, `preferred_min_throughput`, `preferred_max_latency`, the "rolling 5-minute window" statement, and the latency decomposition; read 2026-09-21.
- [OpenRouter per-endpoint rates](https://openrouter.ai/api/v1/models/deepseek/deepseek-v4.1-flash/endpoints) — the 22-endpoint roster, per-endpoint prices, quantization and the null percentile fields; read 2026-09-21.
- [OpenRouter usage accounting](https://openrouter.ai/docs/cookbook/administration/usage-accounting.md) — `/activity` per-day per-provider breakdown, `/generation` dollar fields, the 30-day window; read 2026-09-21.
- [Kilo gateway usage and billing](https://kilo.ai/docs/gateway/usage-and-billing) — the wire usage object including `time_to_first_token` and `provider`; read 2026-09-21.
- [Cerebras inference metrics](https://inference-docs.cerebras.ai/api-reference/metrics/retrieve-metrics.md) — `ttft_seconds`, `tpot`, `e2e_latency_seconds`, `queue_time_seconds`, dedicated-endpoint scope; read 2026-09-21.
- [Claude Code monitoring and OpenTelemetry](https://docs.claude.com/en/docs/claude-code/monitoring-usage.md) — `ttft_ms` on the LLM span and `duration_ms` on the API-request event; read 2026-09-21.
- [z.ai OpenAPI description](https://docs.z.ai/openapi.json) — the absence of any latency/TTFT/throughput field; read 2026-09-21.
- [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) and [OpenAI pricing](https://platform.openai.com/docs/pricing.md) — the off-peak windows and the 2× Fast tier that make time-of-day and tier controls necessary; read 2026-09-21.
- [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing) and [Copilot models and pricing](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing.md) — the priority/Fast tier precedents and the token-priced credit regime; read 2026-09-21.
- [The Claude usage-limit reverse-engineering write-up](https://www.claudecodecamp.com/p/i-tried-to-reverse-engineer-claude-code-s-usage-limits) — community, single-account, secondary: the claim that the subscription meter is price-weighted, which is why speed does not buy allowance; read 2026-09-21.
- [Usage-ledger design](../design/usage-ledger.md) — the fidelity, dedupe, regime and coverage vocabulary this document extends.
- [Data sufficiency](./data-sufficiency.md) — the token and cost coverage the local timing view is built on.
- [Provider cost comparison](./provider-cost-comparison.md) — the same slug across endpoints on the cost axis, and the cache hit rate as the dominant variable.
- [Local sources](../reference/local-sources.md) — exact per-store field shapes and the Claude three-totals blind spot behind [§2.1](#21-claude-per-session-from-the-cost-state-aggregate).
- [Provider billing APIs](./provider-billing-apis.md) — which provider exposes a usage or cost endpoint, and [OQ-R1](./provider-billing-apis.md#OQ-R1) on provisioning an OpenRouter key.

## What this document does not establish

- It does not measure any provider's speed. Every local number is derived from the corpus as it stood on 2026-09-21, and the one protocol that would produce a measured number has not been run.
- It does not resolve pi's two-timestamp interpretation from source, nor Claude's `cost-state` numerator provenance; both are flagged where they affect a number.
- It does not claim OpenRouter's percentile fields are usable here — they are key-gated and were null when probed.
- It does not evaluate model quality, only speed. A faster endpoint is not a better one, and the operator's recorded-verdict rule keeps quality out of these metrics.
- It does not add a live open question of its own; the decisions it touches are the existing [OQ-R1](./provider-billing-apis.md#OQ-R1) (provision credentials), the design's settled [OQ-8](../design/usage-ledger.md#decision-ledger) (whether a provider-cost comparison drives a migration) and [OQ-10](../design/usage-ledger.md#decision-ledger) (a richer capture channel).
