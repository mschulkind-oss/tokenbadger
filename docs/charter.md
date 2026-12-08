# TokenBadger Charter

## Core Value

TokenBadger exists to help developers **get the most out of their coding agents across both budgets—dollars and time/compute—without sacrificing quality for their actual workload.**

Agent efficiency is hard to reason about in the abstract: coding agents write separate local logs (and skip transcripts altogether for ephemeral subagents), providers span incompatible payment regimes (metered APIs, flat-rate subscriptions, marketplace gateways), headline input prices mislead when 95%+ of tokens are cache reads, wall-clock time disappears into provider TTFT, streaming, 429 retries, or slow local builds that silently expire prompt caches, and public benchmarks rarely match the mix of tasks you actually run.

TokenBadger brings those pieces together into one local, content-free, offline-first observatory and decision toolkit.

## The Five Pillars

1. **Measure & Attribute (Transcripts + Wire Reality)**
   Read local agent stores (Claude Code, Codex, Gemini, OpenCode, Copilot, pi, Antigravity), optional provider usage APIs, and optional local read-only eBPF wire capture (`pack/yeet-tap/`) to attribute tokens, requests, unlogged subagent calls, and shadow/actual dollars by project, agent, model, and payment regime.

2. **Diagnose Waste (Cache, Routing, Retries, & Quota)**
   Surface what actually moves the bill and burns quota: prompt cache hit rates, **cold-cache root-cause attribution** (distinguishing cache expiry caused by long local builds/tests vs. human idle vs. provider 429 retry storms vs. mid-session model switches), mid-session provider switches, peak-hour surcharges, HTTP 429/5xx retry burn, and subscription quota utilization.

3. **Price to *Your* Workload (Personal Pricing Index)**
   Collapse multi-part rate cards (`input`, `cacheRead`, `cacheWrite`, `output`) into a single effective `$/Mtok` anchored to your own measured token shape (see [Personal Pricing Index](reference/personal-pricing-index.md)).

4. **Choose Models & Providers (Quality-per-Dollar)**
   Join your Personal Pricing Index with quality signals—starting with public leaderboards such as LiveBench re-weighted to your roles (coding, design, review) and extensible to external benchmark outputs—so you can pick the cheapest model and provider that clears your quality bar.

5. **Agent Execution, Latency & Resource Efficiency**
   Measure where wall-clock time and local machine resources actually go during agent sessions:
   - **Session time breakdown:** `% waiting on TTFT`, `% streaming output`, `% retrying / rate-limited`, `% local execution` (builds, tests, tools), and `% idle / waiting on human`.
   - **Compute & jail attribution:** per-agent and per-jail CPU, memory, and GPU utilization sampled read-only from Linux cgroup v2, `/proc`, `yeet.graph`, and GPU sysfs/NVML, joined onto the same `ledger.sqlite` timeline as inference requests so local bottlenecks and cold-cache triggers are directly visible.

## Scope Boundaries (Non-Goals)

- **Not a proxy or interception layer.** TokenBadger observes what agents write to disk, copies plaintext buffers asynchronously via read-only eBPF ring buffers, and samples OS/cgroup/GPU counters out-of-band. It never sits in the request path; if TokenBadger stops, agents continue unaffected.
- **Not a general-purpose eval harness.** Running custom benchmarks against live models belongs in external tools. TokenBadger's job is the *decision and index layer*: ingesting public leaderboards or external scorecards and combining them with your measured cost and workload data.
- **Not a cloud APM or hosted telemetry SaaS.** Everything runs 100% locally with zero cloud accounts, zero telemetry exfiltration, and zero required external infrastructure.
- **Content-free by default.** Usage and performance accounting extracts token counts, timing, HTTP status, model/provider metadata, process/jail resource counters, and cost—never authentication headers, prompt text, or completion bodies.
