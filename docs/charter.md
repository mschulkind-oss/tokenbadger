# TokenBadger Charter

## Core Value

TokenBadger exists to help developers understand and **minimize** their LLM inference spend without sacrificing quality for their actual workload.

Inference pricing is hard to reason about in the abstract: coding agents write separate local logs, providers span incompatible payment regimes (metered APIs, flat-rate subscriptions, marketplace gateways), headline input prices mislead when 95%+ of tokens are cache reads, and public benchmarks rarely match the mix of tasks you actually run.

TokenBadger brings those pieces together into one local, offline-first toolkit.

## The Four Pillars

1. **Measure & Attribute**
   Read local agent stores (Claude Code, Codex, Gemini, OpenCode, Copilot, pi, Antigravity) and optional provider usage APIs to attribute tokens, requests, and shadow/actual dollars by project, model, and payment regime.

2. **Diagnose Waste (Cache, Routing, & Quota)**
   Surface what actually moves the bill: prompt cache hit rates, mid-session provider switches, peak-hour surcharges, and subscription quota utilization.

3. **Price to *Your* Workload (Personal Pricing Index)**
   Collapse multi-part rate cards (`input`, `cacheRead`, `cacheWrite`, `output`) into a single effective `$/Mtok` anchored to your own measured token shape (see [Personal Pricing Index](reference/personal-pricing-index.md)).

4. **Choose Models & Providers (Quality-per-Dollar)**
   Join your Personal Pricing Index with quality signals—starting with public leaderboards such as LiveBench re-weighted to your roles (coding, design, review) and extensible to external benchmark outputs—so you can pick the cheapest model and provider that clears your quality bar.

## Scope Boundaries (Non-Goals)

- **Not a proxy or interception layer.** TokenBadger reads what agents have already written to disk and reconciles it against provider APIs. It never sits in the request path.
- **Not a general-purpose eval harness.** Running custom benchmarks against live models belongs in external tools. TokenBadger's job is the *decision and index layer*: ingesting public leaderboards or external scorecards and combining them with your measured cost and workload data.
- **Content-free by default.** Usage accounting extracts token counts, timing, model/provider metadata, and cost—never prompt or completion bodies.
