---
title: "Provider billing APIs: what can be reconciled against, and what cannot"
author: "pi (write-providerapis)"
date: 2026-09-21
status: accepted
tags: [research, billing, providers, reconciliation, llm-usage]
summary: "Per-provider survey of programmatic usage and cost surfaces for OpenRouter, Anthropic, OpenAI, Google Gemini, GitHub Copilot, Cerebras, Kilo and z.ai, checked 2026-09-21, and what each one means for a single operator on subscription plans."
---

# Provider billing APIs: what can be reconciled against, and what cannot

Every provider documentation claim in this file was fetched and read on **2026-09-21**. Links are to the exact page that was read; endpoint paths and limits are quoted from those pages or from the provider's own OpenAPI description. Where the primary source did not state a fact, the cell says `unverified` rather than repeating a guess.

**Reconciliation** — matching one set of records (here, locally reconstructed token and cost estimates) against an independent second set (a provider's own accounting) to find and explain the differences. Standard accounting vocabulary; see [Reconciliation (accounting)](https://en.wikipedia.org/wiki/Reconciliation_(accounting)).

## Context

`tokenbadger` aims to reconstruct actual spend and attribute it to sessions, repos, models and agents from what is already on disk — the transcripts and databases that coding agents leave behind. Provider billing APIs are the second of four candidate mechanisms (the others are local-log ingestion, a proxy, and OpenTelemetry) and they are the only *external* check on the local numbers: without one, every figure the tool produces is self-referential.

This document answers one question per provider: **is there a programmatic surface that reports usage or cost for the credential actually in use, and does it report dollars?** It is deliberately organised by billing regime as much as by vendor, because the same vendor can expose dollars for one kind of credential and nothing at all for another. A **single operator** here means one person with no meaningful organisation layer: a personal Claude or ChatGPT subscription, a personal GitHub account, and a handful of metered API keys.

The original 2026-09-21 survey predates the OpenRouter keys added to this jail. A **regular OpenRouter key and management key now exist**; the management key's Analytics API has been tested against this account ([measured report](./effective-route-cost.md)). Other credential observations below are historical snapshots, not promises about the current launch.

## The reconciliation matrix

| Provider | Usage/cost API | Primary endpoint(s) | Auth / prerequisite | Granularity | Unit | Retention | Dollars for a subscription operator |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| OpenRouter | Yes | `GET /api/v1/activity`, `/generation`, `/analytics/query`, `/key`, `/credits` | Normal key for `/generation` and `/key`; management key for the rest | per request; per UTC day; arbitrary | USD and tokens | Activity: last 30 completed UTC days; others `unverified` | n/a — prepaid credits, no subscription; dollars fully available |
| Anthropic | Yes, organisation only | `GET /v1/organizations/usage_report/messages`; `GET /v1/organizations/cost_report` | Admin API key, `org:admin` OAuth, or non-workspace key; **individual accounts excluded** | usage `1m`/`1h`/`1d`; cost `1d` only | tokens (usage); USD (cost) | `unverified` | **No** — quota bars/percentages; dollars only for API-key (metered) usage |
| OpenAI | Yes, organisation only | `GET /v1/organization/usage/*`; `GET /v1/organization/costs` | Admin API key (`OPENAI_ADMIN_KEY`) + org admin | usage `1m`/`1h`/`1d`; cost `1d` only | tokens (usage); USD (cost) | `unverified` | **No** — `/usage` reports token activity only |
| Google Gemini | No | none (`usageMetadata` on responses only) | n/a | per response | tokens | n/a | **No** — quota/percentage; dollars only via Cloud Billing → BigQuery |
| GitHub Copilot | Partial | `GET /users/{u}/settings/billing/premium_request/usage`, `.../ai_credit/usage`; org equivalents; Copilot metrics reports | fine-grained PAT or GitHub App user token; `Plan` (user) or `Administration` (org) read | per day/month/year, by model and SKU | USD and AI credits; metrics reports are counts | 24 months for billing | **Yes** — the only subscription with user-level dollar data (subject to token type) |
| Cerebras | No | `GET https://cloud.cerebras.ai/api/v1/metrics/organizations/{org}` (dedicated endpoints only) | API key + dedicated endpoint + org id | last complete minute | tokens (no USD) | none — last minute only | **No** — console Cost CSV only |
| Kilo | No documented API | none in the API reference; `cost_microdollars` in the response `usage` | normal gateway key | per request | tokens + microdollars | `unverified` | **No** — grouped analytics are dashboard-only |
| z.ai / ZAI | No | none (its OpenAPI has 14 paths, none usage/cost) | normal key | per request | tokens | n/a | **No** — console credit consumption only |

## Billing regime, not vendor, is the unit of reconciliation

The matrix's last column is the point of the whole survey. A provider's usage API does not reconcile "the provider"; it reconciles a **credential under a billing regime**.

- **Metered (API key).** The provider charges per token and its billing API sees those charges. Anthropic's Cost API, OpenAI's `/organization/costs`, OpenRouter's activity, Cerebras' console Cost tab and z.ai's charge history all live here.
- **Subscription (OAuth/seat).** The provider charges a flat fee; per-token usage is usually *invisible* to the same billing API. Anthropic states the exclusion directly for its Admin API ("The Admin API is unavailable for individual accounts"), and OpenAI's cost API is org-admin-only. The subscription's usage surfaces as quota, credits or token-activity counters, not dollars.
- **Marketplace (resold models).** The wire traffic goes to a reseller (Kilo in this jail) that computes its own per-request cost, but exposes no documented endpoint to read it back.

So a reconciliation pass must be keyed on `(provider, credential, regime)`, and the answer to "can this be reconciled?" changes when the same person switches from an API key to a subscription on the same vendor.

## Per-provider detail

### OpenRouter

**Yes, and it is the strongest surface of the eight.** Verified from OpenRouter's own [OpenAPI description](https://openrouter.ai/openapi.json) and [usage-accounting](https://openrouter.ai/docs/cookbook/administration/usage-accounting.md) docs.

- **Per request.** Every response's `usage` object carries `cost` (USD charged) and `cost_details.upstream_inference_cost`, plus prompt/completion/reasoning tokens and `cached_tokens` / `cache_write_tokens`. Separately, `GET /api/v1/generation?id=<id>` returns `total_cost`, `upstream_inference_cost`, `tokens_prompt`, `tokens_completion`, `native_tokens_*`, `model`, `provider_name`, `created_at`, `workspace_id` and `is_byok`.
- **Aggregate by day.** `GET /api/v1/activity` returns per-UTC-day rows grouped by model, provider and endpoint, with metrics `usage` (USD, OpenRouter credits), `byok_usage_inference`, `prompt_tokens`, `completion_tokens`, `reasoning_tokens` and `requests`. Filters: `date`, `api_key_hash`, `user_id`, `workspace_id`, `group_by=workspace`. The endpoint description states it covers "the last 30 (completed) UTC days" and requires a **management key**.
- **Generation-level historical export, verified 2026-09-23.** `GET /api/v1/analytics/meta` advertises metrics `cached_tokens`, `tokens_prompt`, `tokens_completion`, `total_usage` and dimensions `generation_id`, `provider`, `model`, `session_id`. `POST /api/v1/analytics/query` accepts two grouping dimensions per query; three queries grouped by day × `generation_id` × one of provider/model/session_id returned 3,357 matching, untruncated rows for 2026-09-21–22. This is a bulk *metadata* report, not a prompt/content export; no cookie or browser CSV is required. Join those genuine generation IDs to regular-key `/generation` for precise native-token fields and timestamps. One join succeeded; pi's own stored `responseId` returned 404 and is **not** proven equivalent. See the [measured report](./effective-route-cost.md).
- **Arbitrary queries.** `POST /api/v1/analytics/query` takes metrics, dimensions, filters and a time range (management key). `GET /api/v1/credits` returns `total_credits` / `total_usage` (management key).
- **Single key, no management key.** `GET /api/v1/key` works with an ordinary bearer key and returns `usage`, `usage_daily`, `usage_weekly`, `usage_monthly`, `byok_usage*`, `limit`, `limit_remaining` and `is_management_key` — a dollar aggregate available to an individual without any organisation plumbing.
- **Prerequisites.** A normal API key covers `/generation` and `/key`; the analytics endpoints need a management key, which individual accounts can create from the [Management API Keys page](https://openrouter.ai/settings/management-keys). No organisation is required (the `user_id` filter is org-only but is not needed).
- **Retention.** Documented only for `/activity` (30 days). `/generation` and `/analytics/query` retention is `unverified`; the UI can export CSV/PDF for longer windows but that is not an API ([Activity Export](https://openrouter.ai/docs/cookbook/administration/activity-export.md)).
- **Single operator.** Dollars, native cached-token counts, provider and session groupings have now been read from this account. The locally saved identifier-bearing raw report is gitignored (`data/private/`); only aggregate findings belong in committed research.

### Anthropic

**Yes, but organisation-only, and it cannot see a Claude Max/Pro subscription.** Verified from the [Usage and Cost API](https://platform.claude.com/docs/en/manage-claude/usage-cost-api) and the [Claude Code Analytics API](https://platform.claude.com/docs/en/manage-claude/claude-code-analytics-api).

- **Usage.** `GET /v1/organizations/usage_report/messages` reports tokens only — uncached input, cached input, cache creation, output, and server-tool use. Buckets `1m`/`1h`/`1d` with default/max limits 60/1440, 24/168, 7/31. Group/filter by `api_key_id`, `workspace_id`, `model`, `service_tier`, `context_window`, `inference_geo` and `speed` (the last two are behind a beta header for `speed`).
- **Cost.** `GET /v1/organizations/cost_report` reports USD as decimal strings in cents, daily (`1d`) only, grouped by `workspace_id` and `description`. The `description` grouping parses out model, inference geo, token type and `cost_type` (`tokens`, `web_search`, `code_execution`, `session_usage`). **Priority Tier costs are excluded.**
- **Auth.** An Admin API key (`sk-ant-admin01-...`), an OAuth token with the `org:admin` scope, or a personal/service key that is *not* scoped to a workspace; workspace keys do not work. The page states flatly: "The Admin API is unavailable for individual accounts." Claude Enterprise (claude.ai) organisations use a separate Analytics API key instead, and the programmatic endpoints are not available on Claude Platform on AWS.
- **Freshness.** Usage and cost "typically appear within 5 minutes", with polling recommended at once per minute. **Retention is not stated** on these pages → `unverified`.
- **Claude Code, org-level.** `GET /v1/organizations/usage_report/claude_code` returns daily per-user sessions, lines of code, commits, PRs, tool accept/reject counts, per-model tokens and `estimated_cost.amount` (USD cents). Same Admin/enterprise credential; freshness up to one hour.
- **Single operator on a Max/Pro subscription.** **Dollars are not obtainable from the provider API.** `/usage` shows plan usage bars (session and weekly percentages) plus an attribution breakdown; the Session block's dollar figure is "computed locally from token counts at list price" and, per the [costs doc](https://docs.claude.com/en/docs/claude-code/costs), "isn't relevant for billing purposes" for subscribers. The underlying percentage data comes from a rate-limited usage endpoint reached with local OAuth credentials and is cached on the machine for at most 60 minutes. The one USD-denominated stream a subscriber can obtain is their own: Claude Code OpenTelemetry emits `claude_code.cost.usage` (USD) and `claude_code.token.usage` to *your* collector when `CLAUDE_CODE_ENABLE_TELEMETRY=1` and an OTLP exporter are set, and it works on every plan — but the docs call it an approximation ("Cost metrics are approximations. For official billing data, refer to your API provider"). It is an estimate you own, not a provider ground truth.

### OpenAI

**Yes at organisation level, with an excellent cost endpoint; nothing for a ChatGPT/Codex subscription.** Verified from the [OpenAI OpenAPI description](https://raw.githubusercontent.com/openai/openai-openapi/master/openapi.json) and the [Admin APIs guide](https://developers.openai.com/api/docs/guides/admin-apis.md).

- **Usage.** `GET /v1/organization/usage/completions` (and siblings `embeddings`, `images`, `moderations`, `audio_*`, `vector_stores`, `code_interpreter_sessions`, `file_search_calls`, `web_search_calls`) reports token counts, including cached and cache-write splits, plus `num_model_requests`. Buckets `1m`/`1h`/`1d` with limits 60/1440, 24/168, 7/31; group by `project_id`, `user_id`, `api_key_id`, `model`, `batch`, `service_tier`.
- **Cost.** `GET /v1/organization/costs` reports `amount.value` and `amount.currency`, `line_item`, `quantity` and `quantity_unit` (e.g. `tokens`). Daily (`1d`) only; group by `project_id`, `line_item`, `api_key_id`; returns 1–180 buckets with cursor pagination.
- **Auth.** The operation security is `AdminApiKeyAuth`: an Admin API key plus organisation admin rights. "Admin API keys cannot be used for non-administration endpoints." There is no individual-account usage endpoint.
- **Retention.** Not stated in the specification or the guide → `unverified`.
- **Single operator on ChatGPT/Codex.** **Dollars are not obtainable.** The [Codex CLI reference](https://developers.openai.com/codex/cli/reference.md) describes `/usage` as "account token usage" (daily, weekly or cumulative ChatGPT token activity) and `/status` as session configuration and token usage; the [pricing page](https://developers.openai.com/codex/pricing.md) points at a UI usage dashboard. Enterprise workspaces get credit and spend analytics in the Admin Console ([Usage Insights](https://learn.chatgpt.com/docs/enterprise/usage-insights.md)) and a Compliance API for Codex tasks — neither applies to a personal subscription, and neither is a per-request cost feed. API-key Codex usage is metered and therefore *does* appear in `/v1/organization/costs`.

### Google Gemini

**No usage or cost API.** Verified from the [token docs](https://ai.google.dev/gemini-api/docs/tokens), the [billing docs](https://ai.google.dev/gemini-api/docs/billing) and the [Cloud Billing BigQuery export](https://cloud.google.com/billing/docs/how-to/export-data-bigquery) page.

- **Per response.** The API returns `usageMetadata` with `total_input_tokens`, `total_output_tokens`, `total_thought_tokens`, `total_cached_tokens`, `total_tool_use_tokens` and `total_tokens`, and offers a `count_tokens` method. There is no historical usage endpoint.
- **Monitoring is UI-only.** "You can monitor your usage of the Gemini API in Google AI Studio in Dashboard > Usage." Prepay balance lives on the AI Studio Billing page.
- **Dollars.** For Postpay accounts, line-item cost detail comes from exporting Google Cloud billing data to BigQuery (FOCUS, Standard and Detailed usage cost tables). The Cloud Billing API manages accounts and budgets, not line-item usage. Vertex AI follows the same pattern: `usageMetadata` on responses, Cloud Billing for dollars.
- **Single operator.** **No dollars from the CLI or the Gemini API.** Gemini CLI `/stats model` reports token counts and quota information for the current session; the free/Code Assist allowance is percentage/allowance only. A dollar figure requires a Cloud Billing account with BigQuery export configured — a GCP-project exercise, not a Gemini feature.

### GitHub Copilot

**Partial, and the only subscription in the set with user-level dollars.** Verified from the [Billing usage REST reference](https://docs.github.com/en/rest/billing/usage) (and its OpenAPI description) plus the [Copilot usage metrics reference](https://docs.github.com/en/copilot/reference/copilot-usage-metrics/copilot-usage-metrics.md).

- **Dollars.** `GET /users/{username}/settings/billing/premium_request/usage` and `.../ai_credit/usage` (and the organisation variants) return `usageItems[]` with `product`, `sku`, `model`, `unitType`, `pricePerUnit`, `grossQuantity`, `grossAmount`, `discountQuantity`, `discountAmount`, `netQuantity` and `netAmount`. The endpoint description states: "Only data from the past 24 months is accessible." Query by `year`, `month`, `day`, `model`, `product`. Note that these are *billed* amounts — inside an included allowance the net is typically zero — plus AI-credit quantities; they are not a shadow/API-rate cost.
- **Counts, not tokens.** The `copilot/metrics/reports/*` endpoints (org and enterprise) return signed, expiring download links to NDJSON adoption and engagement reports. Per-user reports carry `ai_credits_used`, which the reference labels "for consumption analysis, not invoicing totals", with per-surface breakdowns. There are no per-request tokens and no per-request dollars.
- **CLI.** `/usage` shows per-model token totals and, for token-based-billing accounts, each model's AI-credit consumption (for example "1 AIC").
- **Auth and prerequisites.** User-level billing requires a **fine-grained personal access token or GitHub App user access token** with `Plan` (user) read; organisation billing requires `Administration` (org) read. The `/settings/billing/usage` (not `premium_request`) report additionally requires access to the enhanced billing platform. An organisation administrator is required for the org variants.
- **Single operator.** **Dollars are obtainable programmatically at user level** — the best subscription story here — *provided* the caller holds one of the supported token types. The jail's Copilot login is an OAuth token (`gho_` prefix) stored in `~/.copilot/config.json`; the billing docs list only fine-grained PATs and GitHub App user tokens for these endpoints, so whether that token can call them is `unverified` and likely negative. This is the one credential worth probing before ruling Copilot reconciliation in or out. It also matters here because the local Copilot stores contain no token or cost data at all, so the API is the only path to a Copilot number.

### Cerebras

**No public usage or cost API; one token-only metrics endpoint for dedicated capacity.** Verified from the [usage and monitoring](https://inference-docs.cerebras.ai/console/usage-monitoring.md) and [metrics](https://inference-docs.cerebras.ai/capabilities/metrics.md) docs.

- **Console.** Analytics has Usage, Cached-Usage and Cost tabs, each with "Download Report" CSV export. The Cost tab is monthly, broken down by model and token type, delayed by up to 10 minutes, and explicitly "excludes requests made under an active monthly subscription". Request and audit logs are CSV-exportable too.
- **One endpoint.** `GET https://cloud.cerebras.ai/api/v1/metrics/organizations/{organization_id}` with `Authorization: Bearer $CEREBRAS_API_KEY` returns Prometheus text: `requests_count_total`, `requests_success/failure_total`, `input_tokens_total`, `output_tokens_total`, `cache_reads_total`, `cache_rate` and latency gauges. It is scoped to **dedicated inference endpoints**, aggregated at the minute level ("the last complete minute"), and rate-limited to 6 requests per minute. There are no dollars and no history.
- **Single operator.** With the pay-as-you-go `CEREBRAS_API_KEY` present, the only programmatic data is per-response `usage` tokens; dollars exist only in the console Cost CSV. So Cerebras gives a token cross-check at best, never a ground-truth dollar total.

### Kilo

**No documented usage or cost API, despite the gateway computing exact per-request cost.** Verified from the [gateway usage and billing](https://kilo.ai/docs/gateway/usage-and-billing), [API reference](https://kilo.ai/docs/gateway/api-reference) and [team analytics](https://kilo.ai/docs/collaborate/teams/analytics) pages.

- **Per request.** The OpenAI-compatible gateway at `https://api.kilo.ai/api/gateway` returns a `usage` object that, per the docs, includes `model`, `provider`, `input_tokens`, `output_tokens`, `cache_write_tokens`, `cache_hit_tokens`, **`cost_microdollars`** (1 USD = 1,000,000 microdollars), `time_to_first_token` and `is_byok`. This is delivered in the response body for non-streaming calls and in the final SSE chunk for streaming.
- **No read-back endpoint.** The API reference documents only `/chat/completions`, `/api/fim/completions`, `/models` and `/providers`. Aggregate analytics — total spent, per day, per model, per user, per project — live in the dashboard's Usage Details section.
- **Undocumented routes.** Probing `GET https://api.kilo.ai/api/gateway/{usage,costs,credits,analytics,balance,me}` returned HTTP 405 for every one — route present, method not allowed. This is not a contract and must not be relied on.
- **Single operator.** Kilo knows the dollar cost of every request but will not hand it over through a documented API. The only programmatic number is the per-response `usage` field — and note the cross-cutting consequence below: the jail's wire-bridge maps only `prompt_tokens`/`completion_tokens` into its Anthropic-shaped response and drops every other field, so even `cost_microdollars` does not survive the hop to an agent.

### z.ai / Z.AI

**No usage or cost API.** Verified from the [docs index](https://docs.z.ai/llms.txt) and the [OpenAPI description](https://docs.z.ai/openapi.json): 14 paths covering chat, images, video, audio, tools and agents — none for usage, cost, billing or credits.

- **Per response.** Chat completions return `usage.prompt_tokens`, `usage.completion_tokens`, `usage.prompt_tokens_details.cached_tokens` and `usage.total_tokens`.
- **Console only.** Usage data lives in the console: Usage Statistics shows 5-hour and weekly credit consumption for the Coding Plan; Billing History and Charge Type show token counts per pricing type; Team Plan adds per-member usage insights. The [credit formula](https://docs.z.ai/devpack/teamplan.md) is documented — `(input × input multiplier + cached input × cached-input multiplier + output × output multiplier) / 10,000`, with an off-peak 50% rate — but no endpoint exposes consumption.
- **Single operator.** No dollars programmatically; only credited-quota consumption in the UI, plus per-response tokens. The in-play endpoints are `https://api.z.ai/api/coding/paas/v4` (GLM coding plan) and `https://api.z.ai/api/anthropic` (Anthropic-compatible).

## What a reconciliation pass can therefore conclude

The survey resolves into three tiers, and only the first tier can calibrate anything.

**Tier 1 — a ground-truth total a local estimate can be checked against.**

- OpenRouter `/activity` (USD per day) or `/key` (USD current day/week/month), if an OpenRouter key exists. No key exists in this jail today.
- Anthropic `/organization/cost_report` (USD per day), if an organisation Admin key exists. It reconciles *metered API-key* usage only; a Claude Max/Pro subscription never appears there.
- OpenAI `/organization/costs` (USD per day), under the same org-Admin constraint, covering API-key usage including API-key Codex.
- GitHub Copilot user billing (USD/AI credits per model per day/month), if a fine-grained PAT or GitHub App user token with `Plan:read` can be minted — `unverified` against the `gho_` token present.
- Google Cloud Billing → BigQuery, for paid Gemini/Vertex, as a GCP-project data pipeline rather than a provider API.

**Tier 2 — token-level cross-checks with no dollars.**

Cerebras (per-response `usage`, or the dedicated-endpoint Prometheus gauges), Kilo (per-response `usage`), and z.ai (per-response `usage`). These can validate a local token counter but cannot tell anyone what was charged.

**Tier 3 — nothing programmatic.**

Claude Max/Pro and ChatGPT/Codex subscriptions have no dollar surface reachable by a single operator. Claude's plan-percentage data is available only through the app's own rate-limited usage endpoint and a ≤60-minute local cache, and the only USD-denominated artifacts a subscriber controls are local estimates: Claude Code's list-price session figure and its OpenTelemetry `claude_code.cost.usage`. ChatGPT/Codex gives token-activity counters and a UI dashboard. Neither is a bill.

Three consequences for the design that follow directly.

1. **Reconciliation is not a universal fallback.** The three metered providers configured in this jail — Kilo, Cerebras, z.ai — are precisely the three with no dollar API, and Kilo is the wire-bridge's upstream. A reconciliation layer would find nothing to reconcile against for the traffic that dominates the transcripts.
2. **Local estimates cannot be calibrated where it matters most.** The measured accounting defects (zeroed input/cache tokens on the bridge, a missing price catalogue for marketplace model paths, no token data in Copilot) all sit on credentials that Tier 2 or Tier 3 covers. Copilot is the exception: if its billing API is reachable, it is the one place a local token/cost estimate can be validated end-to-end against a provider number.
3. **The reconciliation unit must be the credential and regime, not the provider.** A design that says "reconcile against Anthropic" will silently reconcile only API-key traffic and report the subscription as zero. The per-credential billing regime the project already proposes is the right key; this survey is the evidence for it.

Whether to provision any new credential in order to move a provider from Tier 2/3 into Tier 1 is a decision for the operator, not a technical one — it is recorded below.

## Fast-moving — verify before building

- **Bucket caps and grouping dimensions.** Anthropic and OpenAI both cap `1d` windows (31 and 31/168/1440 by width) and change group-by lists. Re-read the API references before wiring a paginator.
- **Retention windows.** Only OpenRouter `/activity` (30 completed UTC days) and GitHub Copilot billing (24 months) state a retention window. Anthropic, OpenAI, and OpenRouter's `/generation` and `/analytics/query` do not — assume nothing and test.
- **Copilot token eligibility.** The fine-grained permission set (`Plan:read` user, `Administration:read` org) and the enhanced-billing-platform requirement for `/settings/billing/usage` are the most likely things to have changed by the time an ingester is written. Re-check before designing around Copilot.
- **Kilo's undocumented routes.** The 405 responses on `/usage`, `/costs` and friends may become real endpoints or may be generic routing. Do not build against them.
- **OpenAI spec drift.** The endpoint and field details above come from the `master` branch of `openai-openapi` on 2026-09-21; that description is ahead of any versioned release and its `line_item` examples name models that may not be generally available.
- **Gemini billing mechanics.** Prepay versus Postpay changes whether dollars exist at all; the AI Studio billing page is the authority.

## Sources

- [OpenRouter OpenAPI description](https://openrouter.ai/openapi.json) — endpoint, parameter, auth and response-schema detail for `/activity`, `/generation`, `/analytics/query`, `/key` and `/credits`.
- [OpenRouter usage accounting](https://openrouter.ai/docs/cookbook/administration/usage-accounting.md) — `usage.cost`, `cost_details.upstream_inference_cost`, cached and cache-write tokens in every response.
- [OpenRouter activity export](https://openrouter.ai/docs/cookbook/administration/activity-export.md) — CSV/PDF export is UI-only; the 30-day API window sits alongside it.
- [OpenRouter Management API Keys](https://openrouter.ai/docs/guides/overview/auth/management-api-keys.md) — individual accounts can create management keys; they cannot call completion endpoints.
- [Anthropic Usage and Cost API](https://platform.claude.com/docs/en/manage-claude/usage-cost-api) — the individual-account exclusion, key types, bucket limits, grouping dimensions, cost-in-cents behaviour, freshness and polling guidance.
- [Anthropic Cost API reference](https://docs.anthropic.com/en/api/admin-api/usage-cost/get-cost-report.md) — daily-only cost buckets, `description` grouping and `cost_type` values.
- [Anthropic Claude Code Analytics API](https://platform.claude.com/docs/en/manage-claude/claude-code-analytics-api) — daily per-user tokens and `estimated_cost` for organisations.
- [Claude Code costs](https://docs.claude.com/en/docs/claude-code/costs) — `/usage` semantics for subscribers, local list-price computation, the 60-minute cache, and the fact that OTel is the only per-user streaming cost path.
- [Claude Code monitoring with OpenTelemetry](https://docs.claude.com/en/docs/claude-code/monitoring-usage.md) — `claude_code.cost.usage` in USD, the approximation caveat, and the `ANTHROPIC_BASE_URL` streaming-usage note.
- [OpenAI OpenAPI description](https://raw.githubusercontent.com/openai/openai-openapi/master/openapi.json) — `/organization/usage/*` and `/organization/costs` parameters, `AdminApiKeyAuth`, bucket caps and result schemas.
- [OpenAI Admin APIs guide](https://developers.openai.com/api/docs/guides/admin-apis.md) — Admin key creation and the restriction to administration endpoints.
- [Codex CLI reference](https://developers.openai.com/codex/cli/reference.md) and [Codex pricing](https://developers.openai.com/codex/pricing.md) — `/usage` as token activity, `/status` as limits, and the UI usage dashboard.
- [ChatGPT Usage Insights](https://learn.chatgpt.com/docs/enterprise/usage-insights.md) — enterprise-only credits/spend analytics, for contrast with the personal subscription.
- [Gemini API tokens](https://ai.google.dev/gemini-api/docs/tokens) and [billing](https://ai.google.dev/gemini-api/docs/billing) — per-response `usageMetadata`, `count_tokens`, and the UI-only usage dashboard.
- [Cloud Billing data export to BigQuery](https://cloud.google.com/billing/docs/how-to/export-data-bigquery) — the only authoritative dollar source for paid Gemini/Vertex.
- [GitHub Billing usage REST reference](https://docs.github.com/en/rest/billing/usage) — premium-request and AI-credit usage reports, their `usageItems` fields, the 24-month window, and the fine-grained permission requirements.
- [GitHub Copilot usage metrics](https://docs.github.com/en/copilot/reference/copilot-usage-metrics/copilot-usage-metrics.md) — report granularities and the `ai_credits_used` "consumption analysis, not invoicing totals" caveat.
- [GitHub Copilot CLI command reference](https://docs.github.com/en/copilot/reference/cli-command-reference) — `/usage` per-model tokens and AI credits.
- [Cerebras usage and monitoring](https://inference-docs.cerebras.ai/console/usage-monitoring.md) and [metrics](https://inference-docs.cerebras.ai/capabilities/metrics.md) — console CSV exports, the 10-minute cost delay, subscription exclusion, and the dedicated-endpoint Prometheus gauges.
- [Kilo gateway usage and billing](https://kilo.ai/docs/gateway/usage-and-billing), [API reference](https://kilo.ai/docs/gateway/api-reference) and [team analytics](https://kilo.ai/docs/collaborate/teams/analytics) — `cost_microdollars` tracking, the absence of a usage endpoint, and dashboard-only aggregates.
- [z.ai docs index](https://docs.z.ai/llms.txt), [OpenAPI description](https://docs.z.ai/openapi.json) and [Team Plan](https://docs.z.ai/devpack/teamplan.md) — the absence of a usage endpoint, response `usage` fields, and the documented credit formula.
- [Gemini CLI commands](https://raw.githubusercontent.com/google-gemini/gemini-cli/main/docs/reference/commands.md) — `/stats session|model|tools`.

## Open questions

1. 💬 **OQ-R1: Provision provider credentials for reconciliation, or accept local-only estimates for v1?**

   The matrix above leaves only one provider whose dollar API might be reachable with a credential a single operator could mint: GitHub Copilot, and only if a fine-grained PAT or GitHub App user token with `Plan:read` can call the user-level billing endpoints — which the jail's `gho_` OAuth token likely cannot. Anthropic and OpenAI expose dollars only to organisation Admin keys, and the three metered providers actually in play here (Kilo, Cerebras and z.ai) document no usage endpoint at all. So this choice decides whether a reconciliation module is built in v1 and whether Copilot is the one place a local estimate can be validated end-to-end, or whether v1 ships with shadow cost as its only number.

   <!-- vantage: oq id=OQ-R1 leaning="Local-only for v1 — no dollar API is reachable with the credentials present, and the three metered providers configured here expose none to provision against." -->

   _Leaning:_ Local-only for v1, with reconciliation as a per-credential enricher added later.

   **Answer:**
   > **Settled (2026-12-10):** Local-only for v1 — accept local shadow-cost estimates and do not provision new provider billing credentials now; add per-credential reconciliation later as an enricher.
