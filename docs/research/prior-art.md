---
title: "Prior Art: LLM Usage, Cost, and Quota Accounting"
author: "Agent"
date: 2026-09-21
status: in-review
tags: [research, llm-cost, observability, telemetry, prior-art]
summary: "Survey of local log scrapers, quota monitors, gateways, SaaS aggregators, and OpenTelemetry conventions for LLM usage accounting, checked against the gap this project targets."
---

# Prior Art: LLM Usage, Cost, and Quota Accounting

**Survey date:** 2026-09-21. **Method:** primary sources — repository READMEs, `LICENSE` files, source files, vendor docs, and standards documents — read on 2026-09-21 unless a cell or sentence says otherwise. Nothing here is published or built by this project; it is a report on what other people already ship.

**Why this document exists.** A prior session concluded that the useful thing to measure is per-operator spend across several agents, where the *actual* cost, the *shadow* cost (what the same usage would cost at API rates), and the *billing regime* (metered / subscription / marketplace) travel together, and where a token count of zero is distinguishable from a token count nobody recorded. This document checks that framing against the field. It reports what each tool does, what it does not do, and where the framing is already partly served — because the honest answer is that several tools cover pieces of it, and the interesting question is which pieces.

The four mechanisms the prior session identified all still exist, and they map cleanly onto four classes. The diagram is the shape of the survey, not a recommendation.

```mermaid
flowchart LR
    A["Agent CLI"] --> B["Local logs on disk"]
    A --> C["In-path proxy or gateway"]
    A --> D["Provider quota and billing APIs"]
    B --> E["Local scrapers (post-hoc)"]
    C --> F["Gateways and observability (in-path)"]
    D --> G["Quota monitors and SaaS aggregators"]
```

> [!NOTE]
> **Vocabulary.** *Post-hoc* means the number is reconstructed after the call, from data already on disk or from a provider report. *In-path* means the tool sees the request while it is happening and must be configured into the traffic path. *Actual* cost is what the operator is billed; *shadow* cost is what the same tokens would have cost at published API rates. *Billing regime* is how a given credential is charged — metered, subscription, or marketplace-routed.

## 1. Local log scrapers

This is the most crowded class and the one most directly relevant. Every tool below reads files the agent CLIs already write, computes or estimates a cost, and reports. The differences that matter are: which agents, which on-disk shapes (JSONL, SQLite, OTel, protobuf), which price table, whether cache tokens are modelled, whether usage can be attributed to a project, whether the tool persists the history it reads (so a CLI's 30-day deletion does not erase it), and the licence.

### ccusage — the de-facto standard

[ccusage](https://github.com/ccusage/ccusage) (repo moved from `ryoppippi/ccusage`; site [ccusage.com](https://ccusage.com/)) is a JS CLI plus a Rust adapter workspace. MIT-licensed ([`apps/ccusage/LICENSE`](https://raw.githubusercontent.com/ccusage/ccusage/main/apps/ccusage/LICENSE), "Copyright (c) 2025 ryoppippi", checked 2026-09-21).

- **Coverage:** 18 agents — Claude Code, Codex, OpenCode, Amp, Droid, Codebuff, Hermes Agent, pi-agent, Goose, OpenClaw, Kilo, Kimi, Qwen, GitHub Copilot CLI, Gemini CLI, Antigravity, Grok Build CLI, ZCode ([guide.md](https://ccusage.com/guide.md), checked 2026-09-21).
- **Formats:** JSONL for most; read-only SQLite for Kilo (`kilo.db`), OpenCode (`opencode.db`), and Hermes (`state.db`); SQLite plus protobuf-style decoding for Antigravity; OTel JSONL for Copilot (`~/.copilot/otel/**/*.jsonl`). Verified in the repository tree (`rust/adapters/kilo/src/loader.rs`, `rust/adapters/opencode/src/paths.rs`, `rust/adapters/hermes/src/paths.rs`, `rust/adapters/antigravity/src/parser.rs`, `rust/adapters/copilot/src/parser.rs`), all 2026-09-21.
- **Cost and price table:** yes. Three modes — `auto` (prefer the source's own `costUSD`, else calculate), `calculate` (always recompute), `display` (pre-calculated only) ([cost-modes.md](https://raw.githubusercontent.com/ccusage/ccusage/main/docs/guide/cost-modes.md)). Prices come from an embedded LiteLLM snapshot plus a models.dev catalog plus built-in historical schedules, with runtime refresh and `pricingOverrides` for private models ([pricing.rs](https://raw.githubusercontent.com/ccusage/ccusage/main/rust/crates/ccusage-core/src/pricing.rs), [config-files.md](https://raw.githubusercontent.com/ccusage/ccusage/main/docs/guide/config-files.md)). The `auto`/`display` split is itself an acknowledgement that *recorded* cost and *computed* cost are different numbers.
- **Cache tokens:** yes, modelled separately — 5-minute cache creation, 1-hour cache creation, and cache read are priced as distinct rates.
- **Project attribution:** session-level reports are first-class; a per-project report is not in the documented command set, so project attribution here is **partial/unverified** rather than absent. The source records carry `cwd` and `gitBranch`.
- **State:** the privacy section advertises "Read-Only … never modifies them" ([guide.md](https://ccusage.com/guide.md)); the pricing snapshot is embedded, so it persists no usage database. That is the opposite of toktrack's design and a real trade-off: ccusage re-derives everything on each run.
- **Notable:** its Copilot adapter reads `gen_ai.usage.*` OpenTelemetry attributes, and accepts both `gen_ai.usage.cache_write.input_tokens` and the older `gen_ai.usage.cache_creation.input_tokens` spelling ([`rust/adapters/copilot/src/parser.rs`](https://raw.githubusercontent.com/ccusage/ccusage/main/rust/adapters/copilot/src/parser.rs), lines around 331–345). That alias is evidence of a renamed convention, not a typo (see [§5](#5-standards-and-interchange)).

### tokenusage

A Rust CLI/TUI/GUI, crate [`tokenusage`](https://crates.io/crates/tokenusage) v1.5.2 (published 2026-03-10, MIT per crates.io), homepage [tokenusage.org](https://tokenusage.org/), described as a "fast, zero-config token usage tracker for Codex, Claude Code, and Antigravity" that "computes per-model, per-day" cost. **Caveat:** the repository URL recorded by crates.io (`github.com/hanbu97/tokenusage`) returns HTTP 404 as of 2026-09-21, and the homepage is a one-line placeholder. Everything beyond the crate metadata — price table, cache-token handling, storage location, project attribution — is **unverified**. Treat this tool as a crate that exists and a coverage claim that could not be checked.

### TokenTracker

[xiufengsun/TokenTracker](https://github.com/xiufengsun/TokenTracker) (`npx tokentracker-cli`), MIT, 39 tools. Reads JSONL, SQLite, OTel, and hybrid formats, including `~/.copilot/session-store.db` for per-request Copilot usage, `~/.pi/agent/sessions/**/*.jsonl`, `~/.local/share/kilo/kilo.db`, and Antigravity transcripts. Pricing is LiteLLM (2,200+ models) with a 24-hour disk cache and a bundled offline snapshot; models with no published vendor rate are tracked by tokens and reported at `$0` — the README says so explicitly, which is an honesty affordance, not a correctness fix. Project attribution is a dashboard feature; the store holds prompts never, only token counters.

### TokenTelemetry

[VasiHemanth/tokentelemetry](https://github.com/VasiHemanth/tokentelemetry) (site [tokentelemetry.com](https://tokentelemetry.com/docs)), MIT, 365 stars. Local dashboard bound to `127.0.0.1` (opt-in remote access with token). About 16 agents including Claude Code, Codex, Gemini CLI, Cursor, Copilot, Qwen, OpenCode, Antigravity, Grok Build, and pi. It is the only scraper here that also does quota: "Plan Limits — live session, weekly and monthly quota windows read from the coding-agent logins already on your machine", with per-project budgets that are explicitly *observational, never blocking*. Pricing is "provider-aware … direct / OpenRouter / Together / Fireworks", but the underlying price table is not named in the README, so it is **unverified**. State lives in `~/.tokentelemetry/`.

### toktrack

[mag123c/toktrack](https://github.com/mag123c/toktrack), MIT, 190 stars, Rust. Nine CLIs (Claude Code, Copilot CLI, Codex, Gemini, Qwen, OpenCode, PI Agent, Antigravity, Grok). Its distinguishing feature is a **persistent cache** (`~/.toktrack/cache/`) so cost history survives a CLI's own 30-day deletion — the trade ccusage declines. Where a source records its own price it uses it; otherwise it estimates from LiteLLM and prefixes the figure with `~`; a model LiteLLM has no price for shows `?` instead of a number, so a `$0` row is not mistaken for free usage. For Copilot it states plainly that the displayed figure is "the API-equivalent cost rather than your actual subscription/credit spend". It has a Projects tab and can sync remote Codex JSONL over SSH.

### CodeBurn

[getagentseal/codeburn](https://github.com/getagentseal/codeburn) (site [codeburn.app](https://codeburn.app/)), MIT, 11k stars, 41 tools. Prices every call from LiteLLM, cached 24 hours at `~/.cache/codeburn/`, with hardcoded fallbacks for Claude and GPT-5 models. It is the most sophisticated of the scrapers on the exact axis this project cares about, and it is worth naming the features precisely because they are partial answers to "what nobody covers":

- `model-savings` maps a free local model to a paid baseline — the local calls stay `$0` and the dashboard shows what the same tokens *would have cost* on the baseline. That is a shadow cost.
- `model-flat-rate` marks a subscription-billed SKU so that `$0` is correct and the unpriced warning stays quiet; `proxy-path` marks a project routed through a subscription-backed proxy so its API-rate cost is reported as subscription-covered; `price-override` and `model-alias` cover private and gateway-routed ids.
- It tracks subscription plans (Claude Pro/Max, Cursor Pro, Copilot AI credits, custom plans) and shows overage lines per active plan.
- `codeburn models --unpriced` isolates usage that prices at `$0`, and `codeburn audit` prints a per-provider-model table of *where every number comes from*.

So CodeBurn already distinguishes "zero because flat-rate" from "zero because unpriced" at the config level, and already carries a subscription/plan notion. What it does not do is carry those three facts — actual, shadow, regime — as a per-event tuple, and it does not distinguish a token count of zero from a token count that was never recorded.

### Local scraper comparison

| Tool | Covers | Cost and price table | Cache tokens | Project attribution | State on disk | Licence | Notes |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| ccusage | 18 agents | Yes; LiteLLM + models.dev + historical; `auto`/`calculate`/`display` | Yes; 5m/1h creation + read | Partial/unverified | None (read-only; embedded pricing) | MIT | Widest coverage; consumes OTel for Copilot |
| tokenusage | 3 agents (claimed) | Claimed per-model/day; table **unverified** | **unverified** | **unverified** | **unverified** | MIT (crate) | Repo URL 404s as of 2026-09-21 |
| TokenTracker | 39 tools | Yes; LiteLLM 2,200+ models; 24h cache + offline snapshot | Reads split where source has it | Yes | Disk cache (location not read) | MIT | Reads newer Copilot per-request SQLite |
| TokenTelemetry | ~16 agents | Yes; provider-aware; table unnamed/**unverified** | **unverified** | Yes | `~/.tokentelemetry/` | MIT | Also reads live plan-limit windows |
| toktrack | 9 CLIs | Yes; LiteLLM; `~` estimated vs recorded; `?` unpriced | Yes where source provides | Yes | `~/.toktrack/cache/` | MIT | Persistent cache survives 30-day deletion |
| CodeBurn | 41 tools | Yes; LiteLLM 24h cache + fallbacks | Yes; input/output/cache-read/cache-write/web-search | Yes, plus git-commit correlation | `~/.cache/codeburn/` | MIT | Shadow baseline, flat-rate and proxy-path handling |

## 2. Quota and rate-limit monitors

This class looks adjacent and is adjacent, but it is measuring a different quantity. A quota monitor reports *how much of a subscription window is consumed*, as a server-side percentage. It does not report tokens, dollars, or per-repo attribution, and — critically — it cannot be reconstructed after the fact from a transcript, because the numbers are not written to the transcript at all. The orchestrator's brief listed four tools by name; three of those names resolve to real repositories (two of them obscure), and the fourth — `claude-usage-desktop` — resolves to no notable project. That is reported rather than smoothed over.

There are four distinct data sources in this class, and which one a tool uses determines what it can possibly show:

1. **Claude Code's status-line payload.** Claude Code hands its status-line command a JSON document containing `rate_limits.five_hour.used_percentage`, `rate_limits.seven_day.used_percentage`, their `resets_at`, and (behind a Claude apps gateway with spend limits) `rate_limits.spend_limit.*`. The object is only present for Pro/Max subscribers or behind such a gateway, and only after the first API response ([Claude Code statusline docs](https://docs.claude.com/en/docs/claude-code/statusline.md), checked 2026-09-21).
2. **The OAuth usage endpoint.** `https://api.anthropic.com/api/oauth/usage`, authenticated with the OAuth token the CLI already stored, returns server-computed utilization for the 5-hour and 7-day windows.
3. **Rate-limit response headers.** Anthropic returns `anthropic-ratelimit-*` headers on responses; Claude Code's subscription windows surface as `anthropic-ratelimit-unified-*`. A local proxy can capture them ([Feature request: write rate-limit headers to `~/.claude/rate-limits.json`](https://github.com/anthropics/claude-code/issues/39874), opened 2026-03-27, checked 2026-09-21). That issue is the single best primary source for the class: it says the tools "currently depend on reading the OAuth token from the system Keychain", lists the affected ecosystem (claude-code-meter, claude-quota, ccburn, claudometer, tokemon, "at least 10+ projects"), and compares alternatives — including the telling row "Estimate from local JSONL — ~5% error, no ground truth for window utilization".
4. **Provider-specific endpoints.** Codex reports its own rate-limit windows through the ChatGPT backend; Gemini and OpenAI have their own.

The named tools:

- **[claude-code-meter](https://github.com/gxjansen/claude-code-meter)** (`gxjansen`, MIT, 92 stars, checked 2026-09-21). A macOS Übersicht widget. It reads the OAuth token from the Keychain and polls `https://api.anthropic.com/api/oauth/usage`. Its README is explicit: "It does **not** track local sessions or count tokens client-side — it reads the same server-side utilization percentages that Anthropic calculates." Source 2.
- **[quota-watch](https://github.com/IvanSevill/quota-watch)** (`IvanSevill`, MIT, checked 2026-09-21). Zero-dependency Node. It "tees" Claude Code's status-line rate limits to a file an agent can read, and also reads Codex's local app-server, Gemini, and OpenAI limits. Source 1, plus source 4.
- **[quotapane](https://github.com/cipherpine/quotapane)** (`cipherpine`, Apache-2.0 per the GitHub API while the README badge says "MIT OR Apache-2.0"; 0 stars, created 2026-07-09, checked 2026-09-21). Rust desktop app plus a headless `quotapane-cli`. It reads the local CLI credential files read-only, has a compile-time egress allowlist of exactly `api.anthropic.com` and `chatgpt.com` (plus `api.github.com` for an opt-in update check), and offers a `--statusline` mode that reads the Claude Code status-line JSON and makes no request at all. Its architecture note is directly relevant here: a milestone to consume the vendors' *official billing APIs* was **withdrawn** because "Both vendors' usage/cost endpoints require an organization **admin** API key, are unavailable to individual subscribers, measure a different thing than subscription quota, and would force this trust boundary to hold the highest-blast-radius secret" (ADR-002, quoted in its README).
- **claude-usage-desktop** — the exact name listed in the brief does not resolve to a notable project. The closest match is [DabbleLabs-UK/claude-usage-desktop](https://github.com/DabbleLabs-UK/claude-usage-desktop), a Windows C# app (0.1.x, 3 stars, **no licence file declared**, checked 2026-09-21) that reads Claude Code's local credential and usage data and calls "an undocumented internal endpoint", showing session, weekly, and per-model bars with projections, plus an opt-in data-only relay for a second PC. Also nearby: [SelectorsHub/Claude-Usage-Meter-Desktop](https://github.com/SelectorsHub/Claude-Usage-Meter-Desktop) (JavaScript, 9 stars, no licence) and [SlavomirDurej/claude-usage-widget](https://github.com/SlavomirDurej/claude-usage-widget). The general shape is a crowded, mostly unlicensed long tail.
- **"quotapane"** resolves (above); **"quota-watch"** resolves (above). Neither is large. Other verified near-neighbours: [wusimpl/AntigravityQuotaWatcher](https://github.com/wusimpl/AntigravityQuotaWatcher) (MIT, 2.3k stars — the one quota monitor here with real adoption), [InertiaUK/claude-quota-proxy](https://github.com/InertiaUK/claude-quota-proxy) (a local proxy that captures rate-limit headers and writes a status file — source 3), [joinnow-io/claude-quota](https://github.com/joinnow-io/claude-quota) (macOS menu-bar app, since archived by the author), and [biokraft/claude-pulse](https://github.com/biokraft/claude-pulse) (Garmin watch, host-your-own relay).

**Why this class is adjacent but different.** Three reasons, all with sources:

1. It reports a **percentage of a window**, not tokens or dollars, so it cannot reconcile against a bill or attribute to a repo.
2. The percentage is **server-side state**; the local transcript holds no ground truth for it. That is why these tools either read the status-line payload, hold an OAuth token, or run a proxy — and why the JSONL-estimate alternative is dismissed at "~5% error" in the upstream issue.
3. The one API family that *does* return dollars — Anthropic's and OpenAI's Admin Usage & Cost APIs — is **org-admin-only**, unavailable to individual accounts, and, per QuotaPane's ADR-002, "measure a different thing than subscription quota". The same applies to the Copilot billing APIs, which do work at user level but require the enhanced-billing platform and a fine-grained `Plan:read` token.

So quota monitoring answers "am I about to be throttled?", and post-hoc accounting answers "what did this cost and who caused it?". They share a data source only in the status-line case, and even there the shared object is percentages, not spend.

## 3. Gateways and observability platforms

These are the in-path and instrumentation-heavy options. All four record per-call data; the differences are whether they sit in the request path, what price table they know, and what running them costs.

- **[LiteLLM](https://github.com/BerriAI/litellm)** (`BerriAI/litellm`, ~59k stars, checked 2026-09-21). **In-path** — it is an OpenAI-compatible proxy/gateway. MIT for everything outside `enterprise/` (its `LICENSE` splits the two, verified 2026-09-21). Records per-request usage with model prices from `model_prices_and_context_window.json`, and advertises "multi-tenant cost tracking and spend management per project/user", virtual keys, budgets, and an admin dashboard. It is also the price table that several local scrapers (ccusage, toktrack, CodeBurn, TokenTracker) embed. **2026 note:** not acquired, but on 2026-03-24 two malicious PyPI releases (v1.82.7, v1.82.8) were published after CI credentials were stolen, with remediation stated as v1.83.14-stable on 2026-04-25 ([CSA research note](https://labs.cloudsecurityalliance.org/research/csa-research-note-litellm-ai-gateway-attack-chain-20260617-c), [NetSPI](https://www.netspi.com/blog/executive-blog/ai-ml-pentesting/litellm-supply-chain-compromise), both checked 2026-09-21). The supply-chain incident is a fair argument for keeping any accounting layer *out* of the request path.
- **[Helicone](https://github.com/Helicone/helicone)** (`Helicone/helicone`, 6.2k stars, Apache-2.0, checked 2026-09-21). **In-path** base-URL proxy plus observability. **Acquired by Mintlify on 2026-03-03** ([Mintlify announcement](https://www.mintlify.com/blog/mintlify-acquires-helicone)) and now in **maintenance mode** — security patches and new-model support only, no new features, no roadmap, and the founders moved to Mintlify. Last push 2026-09-16 is consistent with "bug fixes only". For a new project this is a weak foundation.
- **[Langfuse](https://github.com/langfuse/langfuse)** (`langfuse/langfuse`, ~35k stars, checked 2026-09-21). **Post-hoc by default** — SDK or OTel ingestion of traces, with optional prompt management and evals; it does not have to sit in the request path. MIT except the `ee/` directories; the `LICENSE` now reads "Copyright (c) 2023-2026 ClickHouse, Inc.", direct evidence of the **ClickHouse acquisition announced January 2026** ([ClickHouse](https://clickhouse.com/blog/clickhouse-raises-400-million-series-d-acquires-langfuse-launches-postgres)). Self-hostable in minutes locally with Docker Compose, and the README notes the project is "Proudly made with ClickHouse open source database" — production deployments carry real infrastructure (ClickHouse or Postgres, plus workers). Cost tracking uses per-model definitions you configure.
- **[Langtrace](https://github.com/Scale3-Labs/langtrace)** (`Scale3-Labs/langtrace`, 1.2k stars, AGPL-3.0, checked 2026-09-21). **OTel-native** and explicitly framed as an OpenTelemetry-based observability tool. It is the weak link in this set: the last commit is 2025-11-17, no 2026 acquisition or release cadence was found, and the repository is neither archived nor evidently active. Whether it is maintained is **unverified**; the commit date suggests it is not.

> [!NOTE]
> **The 2026 consolidation pattern.** Three tools that would appear on any 2026 shortlist changed hands within five months: Langfuse to ClickHouse (January), Helicone to Mintlify (March), and Portkey to Palo Alto Networks (intent announced 2026-04-30, closed in fiscal Q4 2026) ([Palo Alto Networks](https://www.paloaltonetworks.com/company/press/2026/palo-alto-networks-to-acquire-portkey-to-secure-the-rise-of-ai-agents)). LiteLLM stayed independent but was compromised. Independence is not a feature anyone puts on a comparison table, and it is the variable that most changed which of these is still being built on.

**Cost to run** is not comparable to the local scrapers. LiteLLM self-hosted is free software plus the infrastructure to run a proxy; Helicone self-hosted is free Apache-2.0 code but frozen upstream; Langfuse self-hosted is free MIT code plus a ClickHouse/Postgres stack; Langtrace is free AGPL code plus a collector. For a single operator, all four are heavier than a read-only scraper, and the first two put a proxy in the path.

## 4. SaaS spend aggregators

These are hosted products that aggregate spend across providers and tools for a team or finance function. The common thread is that **the numbers leave the machine**, and the ingestion method determines how much and what kind of data leaves.

- **[Grafient](https://grafient.ai/)** (grafient.ai, checked 2026-09-21). "Add your API key and start seeing costs in under two minutes." It ingests **provider API keys** (read-only in effect) for Anthropic, OpenAI, OpenRouter, Cursor, xAI, ElevenLabs, Google AI, Amazon Bedrock, Vercel AI Gateway, and Azure AI Foundry, and shows a unified dashboard with budget alerts. It is a hosted dashboard; there is no local component. Provider usage and billing metadata are transmitted to Grafient.
- **[ToolSpend](https://www.producthunt.com/products/toolspend)** (checked 2026-09-21). It connects via **Plaid** to company accounts and personal cards, so the financial ground truth is bank and card transactions. The vendor describes three layers: financial (Plaid), usage (provider token/project metadata where exposed), and attribution rules (tagging conventions, allocation logic). This is the most invasive ingestion model here: it pulls transaction data, not just API metadata.
- **[AI SpendOps](https://www.aispendops.com/)** (aispendops.com, checked 2026-09-21). **In-path**: it is a "high-performance proxy … Route your traffic through us" on a global edge network, promising token-level cost attribution, budgets, and model policies, with UK/EU data residency. This is the same class as LiteLLM/Helicone rather than the read-only-key class — the operator routes inference traffic through the vendor.
- **[Glynn](https://glynn.io/)** (glynn.io, checked 2026-09-21). "No … proxy to route traffic through, and no SDK to integrate. You link your accounts, and your dashboard is live in under two minutes"; "Glynn connects directly to your providers' billing APIs." Its FAQ contrasts itself explicitly with Portkey and Helicone on the grounds that those require traffic routing. At the check date the site was still a waitlist, so supported providers and pricing are **unverified**.

**The privacy implication is the point of the class.** Read-only provider keys still transmit usage and billing metadata to a third party; Plaid transmits financial transactions; a proxy sees the request and response bodies, which is a different and larger disclosure than cost. A single operator running this on a jail that deliberately records nothing in-path is trading away the property that made the local scraper attractive.

**A catalogue-level correction.** The brief named "Grafient". No AI-spend product by that spelling was verifiable; `grafient.ai` resolves and is an AI cost dashboard, while most search results for "Grafient" return Gradient AI, an insurance underwriting vendor — an unrelated company. The AI cost dashboard is reported above; the name should be confirmed before it is cited anywhere else.

## 5. Standards and interchange

The relevant standard is the OpenTelemetry GenAI semantic conventions. **As of 2026-09-21 they no longer live in the main `semantic-conventions` repository** — they have moved to a dedicated repository, [`open-telemetry/semantic-conventions-genai`](https://github.com/open-telemetry/semantic-conventions-genai). The old pages now return a short "Moved" stub. All attribute names below are read from the new repository's generated docs on 2026-09-21.

**Usage attributes (span attributes):**

- `gen_ai.usage.input_tokens` — input/prompt tokens. The convention says this SHOULD include all input token types, including cached tokens.
- `gen_ai.usage.output_tokens` — output/completion tokens.
- `gen_ai.usage.cache_read.input_tokens` — input tokens served from a provider-managed cache.
- `gen_ai.usage.cache_write.input_tokens` — input tokens written to a provider-managed cache.
- `gen_ai.usage.reasoning.output_tokens` — output tokens used for reasoning; SHOULD be included in `gen_ai.usage.output_tokens`.
- Per-modality variants exist alongside them: `gen_ai.usage.text.*`, `gen_ai.usage.image.*`, `gen_ai.usage.audio.*`.

Source: [`docs/gen-ai/gen-ai-spans.md`](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/gen-ai/gen-ai-spans.md) and the [attribute registry](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/registry/attributes/gen-ai.md).

> [!IMPORTANT]
> **Naming correction.** The brief for this survey used `gen_ai.usage.cache_creation.input_tokens`. That is **not** the current name. The current registry defines `gen_ai.usage.cache_write.input_tokens`, and `cache_creation` does not appear in the registry at all. An earlier spelling evidently existed: ccusage's Copilot OTel parser lists `cache_creation` as an explicit fallback for `cache_write`. Anyone building against this convention should treat the attribute name as a moving target and accept both spellings on the read path, as ccusage does.

**The metric:**

- `gen_ai.client.token.usage` — a **Histogram**, unit `{token}`, description "Number of input and output tokens used". It is **Development** stability.
- Required attributes: `gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.token.type` (values `input` and `output`), and conditionally `gen_ai.request.model` / `gen_ai.response.model`. `gen_ai.token.type` is a two-value enum, so the metric deliberately does **not** carry a cache/read/write distinction at the metric layer — that lives on the span attributes.
- Recommended bucket boundaries run from 1 to 67,108,864.
- The convention says: "When systems report both used tokens and billable tokens, instrumentation MUST report billable tokens."

Source: [`docs/gen-ai/gen-ai-metrics.md`](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/gen-ai/gen-ai-metrics.md).

**Content capture.** Message and tool content attributes (`gen_ai.input.messages`, `gen_ai.output.messages`, `gen_ai.system_instructions`, `gen_ai.tool.definitions`) are marked **`Opt-In`** in the attribute table — i.e. not emitted by default. Usage counters are the recommended signal; content is an explicit opt-in.

**Who emits these, among the tools surveyed?**

- **Claude Code** can emit OTel, but under its **own metric names**: `claude_code.token.usage` (unit `tokens`), `claude_code.cost.usage` (unit `USD`), `claude_code.session.count`, and others, with the token metric broken down by a `type` attribute (input/output). Its logs and beta traces use `gen_ai.*` attributes (`gen_ai.system` is always `anthropic`, plus `gen_ai.request.model`, `gen_ai.response.id`, `gen_ai.tool.call.id`). It is off unless `CLAUDE_CODE_ENABLE_TELEMETRY` and `OTEL_METRICS_EXPORTER`/`OTEL_LOGS_EXPORTER` are set ([Claude Code monitoring docs](https://docs.claude.com/en/docs/claude-code/monitoring-usage.md), checked 2026-09-21). So the one in-scope agent that can emit cost data does so under a vendor-specific metric name, not `gen_ai.client.token.usage`.
- **GitHub Copilot CLI** can emit OTel carrying `gen_ai.usage.*` attributes; that is exactly what ccusage's and TokenTracker's Copilot adapters parse. In this jail the relevant store is not populated, but the standard path exists.
- **The local scrapers do not emit GenAI metrics.** ccusage's only OTel code is a *reader* for Copilot (verified in its tree: the only `gen_ai` references are in `rust/adapters/copilot/`). The same is true in kind for the others: they consume files. OTel is their input format, not their output.
- **Langfuse and Langtrace** are OTel-native consumers and can receive GenAI spans; whether LiteLLM itself emits OTel GenAI metrics was **unverified** in this survey.

The practical implication for this project: the standard already defines the attributes needed to distinguish input, output, cache-read, cache-write, and reasoning tokens, and to mark content opt-in. It defines **no** attribute for billing regime, and no attribute for shadow cost. A tool that follows the convention perfectly still cannot express "this credential is a subscription, so actual is $0 and shadow is $4.12".

## 6. What nobody covers

Evaluated honestly against this project's specific gap: **multi-agent, multi-regime accounting for a single operator**, where actual cost, shadow cost, and the billing regime travel together on the usage record, and where a token count of zero is distinguishable from a token count nobody recorded.

**Parts of the gap that are already covered, and by whom:**

- **Shadow cost.** CodeBurn's `model-savings` maps a free local model to a paid baseline and reports what the same tokens would have cost. toktrack reports API-equivalent cost for Copilot while stating it is not the user's actual subscription spend. So "shadow cost" as a concept is not a vacuum. What differs is that in both tools it is a **configuration or a per-source presentation choice**, not a field carried on every event.
- **Billing regime.** CodeBurn has explicit `model-flat-rate` and `proxy-path` settings, tracks named subscription plans (Claude Pro/Max, Cursor Pro, Copilot AI credits), and shows overage lines. QuotaPane models subscription windows directly. So "this credential is a subscription" is representable. What is missing is the regime being attached to a *credential* and travelling with the *event*; in CodeBurn it is a per-model-id or per-project annotation, which is a global setting, not a property of the call.
- **Recorded vs computed cost.** ccusage's `auto`/`calculate`/`display` modes, toktrack's `~` and `?` markers, and TokenTracker's documented `$0`-for-unpriced behaviour all distinguish "a cost we were told" from "a cost we inferred". That is the right instinct. None of them distinguishes a *token count* of zero from an absent token count; they distinguish cost provenance.
- **Provenance of a number.** CodeBurn's `codeburn audit` ("Per provider-model token source table: where every number comes from") is the closest thing in the field to per-number provenance. It is a reporting command, not a data model.
- **Zero vs unknown, in the standard.** The OTel convention says an input-token count SHOULD include cached tokens and that the metric must report billable tokens when both are available, but it does not define a sentinel or absent-value semantics for "the agent did not report usage". A missing attribute and an attribute of `0` are indistinguishable at the protocol level.

**Parts of the gap that nothing in this survey covers:**

- **The tuple.** No tool found models `(actual, shadow, billing_regime)` as three fields on one record such that a query can ask "what did this repo cost me in real money, and what would it have cost at list, given that three of the calls were subscription and two were marketplace"? CodeBurn gets closest on subscriptions, toktrack closest on shadow labelling, ccusage closest on cost provenance — separately, and none of them carries all three per event.
- **Multi-agent single-operator reconciliation.** ccusage, toktrack, TokenTracker, TokenTelemetry, and CodeBurn all span many agents, which is the multi-agent half. But they reconcile by reading each CLI's own store. None of them deduplicates the *same upstream response observed in two stores* — which is precisely the collision this project has an opportunity to exploit, because at least two in-scope agents expose the same upstream response id (`gen_01<ULID>`) in their local records. That is a cross-agent join key the survey found no tool using.
- **The bridge as a chokepoint.** Nothing in the survey reads a deliberately recording-free in-path bridge and reconstructs accounting from the agents on both sides of it. The whole class either scrapes post-hoc (and inherits whatever the agent chose to write) or sits in-path (and violates the property the bridge is designed to preserve).
- **A zero that means "not recorded".** This is the sharpest gap and the one with the most direct evidence. ccusage's `display` mode prints `$0.00` for entries with no pre-calculated cost; TokenTracker documents `$0` for models with no published rate; CodeBurn warns on unpriced models. All three are handling *cost* zeros. When the underlying token counts themselves are zeroed by a translation layer — as they are on this project's streaming path — every scraper surveyed will faithfully report a small or zero number and none will flag it as missing. The standard does not help, because OTel cannot distinguish an absent count from a zero.

**Verdict on the framing.** The prior session's three-field framing survives contact with the field. It is not a restatement of an existing tool; it is a data-model choice that no surveyed tool makes. But it would be dishonest to describe the space as a vacuum: CodeBurn in particular already ships a subscription-aware, shadow-capable, provenance-reporting cost model, and toktrack already labels estimated versus recorded cost. The project's genuine differentiator is narrower and more defensible than "nobody tracks cost": it is **carrying actual, shadow, and regime together per event for a single operator across agents, while preserving the distinction between a measured zero and an unmeasured value**, and it can do the cross-agent deduplication that the shared `gen_01<ULID>` id makes possible.

### Open question this survey leaves standing

1. 💬 **OQ-PA1: Build on an existing scraper's adapters, or own a thin set of readers?**

   The survey found that ccusage already has read-only adapters for the exact agents present here (Claude Code, pi, Copilot, Kilo, Gemini, Codex), MIT-licensed, with cache-token and OTel handling, and that CodeBurn already carries subscription and shadow annotations. Reusing either as an ingestion dependency would remove a large body of parsing work and inherit its treatment of the zeroed-stream and unknown-price cases — which is exactly the treatment this project wants to improve on. Owning thin readers keeps control of provenance semantics at the cost of re-implementing per-agent parsing. The decision changes the shape of the whole accounting layer, so it belongs to the operator, not to this document.

   <!-- vantage: oq id=OQ-PA1 leaning="Reuse ccusage's adapters as an optional, read-only ingestion dependency only if its provenance semantics can be extended; otherwise own thin per-agent readers so a measured zero and an unmeasured value stay distinguishable." -->

   _Leaning:_ Reuse where the semantics can be extended; own otherwise.

   **Answer:**
   > _(empty — fill in when decided)_

## Fast-moving — verify before building

These facts are perishable and were true as checked on 2026-09-21. Re-check before depending on them.

- **Acquisitions and status:** Langfuse under ClickHouse (Jan 2026); Helicone under Mintlify, maintenance mode (Mar 2026); Portkey under Palo Alto Networks (2026); Langtrace commit-dormant since 2025-11-17; LiteLLM independent but subject to a 2026 PyPI supply-chain incident. Ownership determines whether a platform is still being built on.
- **OpenTelemetry GenAI conventions:** all attributes and the `gen_ai.client.token.usage` metric are **Development** stability, the docs have moved repositories in 2026, and the cache attribute was renamed (`cache_creation` to `cache_write`). Treat the names as moving.
- **Model counts and price tables:** the 18/39/41/16 agent counts and the 2,200+ model count are vendor claims read from READMEs on 2026-09-21 and drift monthly. LiteLLM's `model_prices_and_context_window.json` is the shared dependency of several scrapers; a pricing bug there propagates.
- **Licences and licences-that-are-not:** DabbleLabs-UK/claude-usage-desktop, SelectorsHub's desktop meter, and several other quota widgets declare no licence at all. "Open source" claims for those are unverified.
- **Provider plan prices and credit allotments** (Copilot AI-credit tiers, Claude Pro/Max, Cursor Pro) are quoted by CodeBurn as of April/August 2026 and are exactly the kind of number that changes without notice.
- **The exact `quotapane` licence** is reported inconsistently (GitHub API says Apache-2.0; the README badge says "MIT OR Apache-2.0"). Confirm before reuse.

## Sources

- [ccusage documentation](https://ccusage.com/guide.md) — supported agents, data locations, privacy and read-only claims.
- [ccusage repository](https://github.com/ccusage/ccusage) — adapters, pricing modes, licence (`apps/ccusage/LICENSE`).
- [ccusage cost modes](https://raw.githubusercontent.com/ccusage/ccusage/main/docs/guide/cost-modes.md) — `auto`/`calculate`/`display` and the cache-token cost formula.
- [ccusage config files](https://raw.githubusercontent.com/ccusage/ccusage/main/docs/guide/config-files.md) — pricing overrides and offline behaviour.
- [ccusage pricing source](https://raw.githubusercontent.com/ccusage/ccusage/main/rust/crates/ccusage-core/src/pricing.rs) — embedded LiteLLM and models.dev snapshots.
- [ccusage Copilot adapter](https://raw.githubusercontent.com/ccusage/ccusage/main/rust/adapters/copilot/src/parser.rs) — `gen_ai.usage.*` parsing including the `cache_creation` fallback.
- [tokenusage on crates.io](https://crates.io/crates/tokenusage) — version, licence, and the repository URL that 404s.
- [TokenTracker repository](https://github.com/xiufengsun/TokenTracker) — 39 tools, LiteLLM pricing, per-source storage table.
- [TokenTelemetry docs](https://tokentelemetry.com/docs) — agents, plan limits, pricing claims, `~/.tokentelemetry/` state.
- [toktrack repository](https://github.com/mag123c/toktrack) — persistent cache, estimated vs recorded cost, per-project view.
- [CodeBurn repository](https://github.com/getagentseal/codeburn) — shadow baseline, flat-rate and proxy-path handling, subscription plans, `--unpriced`, `codeburn audit`.
- [Claude Code status-line docs](https://docs.claude.com/en/docs/claude-code/statusline.md) — the `rate_limits` object and its Pro/Max availability.
- [Claude Code rate-limit-headers issue](https://github.com/anthropics/claude-code/issues/39874) — the quota-monitor ecosystem, the header names, and the "~5% error" dismissal of JSONL estimates.
- [Claude Code monitoring docs](https://docs.claude.com/en/docs/claude-code/monitoring-usage.md) — `claude_code.*` metrics and `gen_ai.*` attributes.
- [claude-code-meter](https://github.com/gxjansen/claude-code-meter) — OAuth usage endpoint, no local token counting.
- [quota-watch](https://github.com/IvanSevill/quota-watch) — status-line teeing and multi-provider limits.
- [QuotaPane](https://github.com/cipherpine/quotapane) — credential handling, egress allowlist, and the withdrawn billing-API milestone.
- [DabbleLabs-UK/claude-usage-desktop](https://github.com/DabbleLabs-UK/claude-usage-desktop) — Windows app, undocumented internal endpoint, no licence.
- [wusimpl/AntigravityQuotaWatcher](https://github.com/wusimpl/AntigravityQuotaWatcher) — the most-adopted quota watcher found.
- [LiteLLM](https://github.com/BerriAI/litellm) — gateway feature set, spilt licence, spend tracking.
- [Mintlify acquires Helicone](https://www.mintlify.com/blog/mintlify-acquires-helicone) — acquisition and maintenance mode.
- [ClickHouse acquires Langfuse](https://clickhouse.com/blog/clickhouse-raises-400-million-series-d-acquires-langfuse-launches-postgres) — acquisition and continued open-source commitment.
- [Palo Alto Networks to acquire Portkey](https://www.paloaltonetworks.com/company/press/2026/palo-alto-networks-to-acquire-portkey-to-secure-the-rise-of-ai-agents) — the third 2026 consolidation.
- [Langtrace](https://github.com/Scale3-Labs/langtrace) — AGPL licence and the last-commit date that suggests dormancy.
- [LiteLLM supply-chain compromise](https://www.netspi.com/blog/executive-blog/ai-ml-pentesting/litellm-supply-chain-compromise) and [CSA research note](https://labs.cloudsecurityalliance.org/research/csa-research-note-litellm-ai-gateway-attack-chain-20260617-c) — affected versions and remediation.
- [Grafient](https://grafient.ai/) — read-only provider-key ingestion and supported providers.
- [ToolSpend on Product Hunt](https://www.producthunt.com/products/toolspend) — Plaid financial layer, usage layer, attribution rules.
- [AI SpendOps](https://www.aispendops.com/) — in-path proxy and token-level attribution claims.
- [Glynn](https://glynn.io/) — provider billing APIs, no proxy, waitlist status.
- [OpenTelemetry GenAI conventions (moved)](https://github.com/open-telemetry/semantic-conventions-genai) — the new home for the conventions.
- [GenAI spans](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/gen-ai/gen-ai-spans.md) and [attribute registry](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/registry/attributes/gen-ai.md) — `gen_ai.usage.*` names and opt-in content attributes.
- [GenAI metrics](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/gen-ai/gen-ai-metrics.md) — `gen_ai.client.token.usage` and `gen_ai.token.type`.
