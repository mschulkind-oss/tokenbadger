---
title: "A zero-token quota and usage dashboard for active developer agents"
date: 2026-10-12
status: deprecated
stage: SUPERSEDED
tags: [design, quota, web, dashboard, observability, zero-token]
summary: "A read-only web frontend and HTTP API embedded in the Go usage binary for real-time quota telemetry, empirical edge calibration, session cost attribution, and Metamuse coder tracking."
vantage:
  status-chip: true
---

# A zero-token quota and usage dashboard for active developer agents

**Status:** 2026-10-12; superseded — the read-only web tier it specifies shipped in `cmd/tokenbadger/web.go` and was then rebuilt by the R0–R6 slices, so this file records the original argument, not the current dashboard. Ground-truth edge schema verified in [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl) and prober contracts in [`internal/quota/`](file:///workspace/internal/quota/).

> **In short.** A lightweight, read-only web server embedded directly in the Go `usage` binary provides instant visual observability into multi-plan quota depletion, empirical token exchange multipliers, and coordinator-versus-worker session economics without burning inference tokens, exposing secrets, or requiring an `npm` build toolchain.

**Why it matters.** Developers and autonomous agents orchestrating multi-agent workflows across OpenAI Codex, Meta Muse Coder, and OpenRouter currently operate blind between coarse percentage transitions. Without real-time pacing telemetry, coordinator agents slip into implementing localized edits that burn expensive frontier quota (e.g., Astra at 7.18x Sol cost) rather than delegating to low-cost workers, precipitating unexpected quota lockouts.

**The shape.** One Go CLI subcommand (`usage web`) serves a zero-build single-page web interface and four strictly read-only JSON endpoints backed by non-blocking OS-level probes, the append-only quota edge log, and the local session evidence cache.

**Cost.** Adds an embedded HTTP server and static asset payload to the Go `usage` binary (~150 KB). Forecloses server-side mutation, remote plan configuration, and user session management by design.

**Start at [§3](#3-system-architecture-and-api-boundary)** — the component architecture and data flow. The API and UI contracts fall out of it.

**Needs your ruling:** [OQ-1](#OQ-1), [OQ-2](#OQ-2), [OQ-3](#OQ-3), [OQ-4](#OQ-4).

**Reads with:** [`quota-web-frontend-plan.md`](quota-web-frontend-plan.md) (the companion implementation sketch — incomplete while [OQ-1](#OQ-1) and [OQ-2](#OQ-2) are open), [`provider-routing-eras.md`](../reference/provider-routing-eras.md) (ground-truth edge tracking eras), [`skills-briefings-coordinator-handoff.md`](../plans/skills-briefings-coordinator-handoff.md) (empirical model multipliers and coordinator session forensics), [`quota-token-attribution.md`](../qa/quota-token-attribution.md) (why recorded edges carried no token totals and how the multi-window parse was fixed).

---

## 1. Principles and Invariants

Every architectural choice in this design doc satisfies five load-bearing principles:

- **P1. Zero-Token Inference Overhead.** The dashboard and backend probers must never invoke model generation, stream completions, or burn inference tokens to query quota status. All metrics derive from out-of-band CLI tools ([`ai-usagebar`](file:///workspace/.yolo/durable/probe_codex_quota.py#L22-L46)), daemon state protocols ([`codex app-server --stdio`](file:///workspace/.yolo/durable/probe_codex_quota.py#L51-L90)), local quota files, or post-hoc request evidence.
- **P2. Air-Gapped Read-Only Security.** The web server exposes exclusively `GET` and `HEAD` endpoints. It provides zero facilities to modify plans, trigger agent jobs, submit prompts, or alter files. It holds no API credentials in memory and reads no `.env` secret files.
- **P3. Zero Content Disclosure.** The system exposes aggregate token counters, model identities, calculated costs, percentages, and repository keys. It strictly suppresses prompt text, system messages, response strings, and tool arguments, eliminating the risk of accidental secret or source leak over the browser port.
- **P4. Zero-Build Single Binary Deployment.** The frontend UI consists of static, self-contained HTML/CSS/JS embedded into the Go executable via `embed.FS`. Serving the dashboard requires no `npm install`, no Vite/Webpack bundling, no Node.js runtime, and no external CDN dependencies.
- **P5. Empirical Ground Truth Over Provider Claims.** Quota depletion rates and model exchange multipliers are solved dynamically via multiple linear regression against observed integer edge transitions in [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl), never assumed from provider marketing documentation.

---

## 2. Non-Goals and Boundary Exclusions

To prevent scope creep and preserve operational safety, this design explicitly excludes:

- **No Agent Process Control or Enforcement.** The web interface is purely observational; it does not pause, throttle, or kill running agent processes, nor does it enforce quota budget stops.
- **No Remote Credential or Account Administration.** The dashboard cannot add API keys, renew subscriptions, or manage payment methods.
- **No Arbitrary Transcript or Diff Browsing.** It is not a code review tool or a full-text conversation search engine.
- **No Persistent Database Engine.** The server introduces no SQLite, PostgreSQL, or Redis dependencies; it operates directly on in-memory caches populated from local files.
- **No Multi-User Authentication or Public Internet Exposure.** The dashboard is designed for local developer consumption on container loopback or forwarded host interfaces.

---

## 3. System Architecture and Component Altitude

The web front-end subsystem integrates into the existing `cmd/usage` CLI as a native subcommand (`usage web`), consuming services from `internal/quota` and local session stores.

```mermaid
flowchart TD
    subgraph Browser ["Web Browser (User / Agent Inspector)"]
        UI["Single-Page Dashboard\n(HTML5 / Vanilla JS / Embedded Micro-Charts)"]
    end

    subgraph GoServer ["Go usage Binary (usage web --port 8080)"]
        Router["HTTP Multiplexer & Security Guard\n(GET-only, Loopback Binding, Header Sanitizer)"]
        StaticFS["Embedded Assets FS (embed.FS)\n(index.html, app.js, style.css)"]
        
        subgraph Endpoints ["REST API Layer (/api/v1/)"]
            CurrentH["/quota/current Handler"]
            EdgesH["/quota/edges Handler"]
            CorrelateH["/quota/correlate Handler"]
            SessionsH["/sessions/summary Handler"]
        end

        subgraph CoreEngine ["Internal Subsystems"]
            ProberMgr["Quota Prober Manager\n(internal/quota/probe.go)"]
            EdgeReader["Edge & State Parser\n(quota_edges.jsonl, quota_state.json)"]
            Solver["Empirical Regression Engine\n(internal/quota/correlate)"]
            SessionAgg["Session & Evidence Aggregator\n(internal/local, durable/all-evidence.json)"]
        end
    end

    subgraph LocalStores ["Durable Data Stores & System Daemons"]
        UsageBar["ai-usagebar / codex app-server\n(Host & In-Jail Quota Probers)"]
        MetaFile["~/.config/metamuse/quota.json\n(Metamuse Local Telemetry)"]
        EdgeLog[".yolo/durable/quota_edges.jsonl\n(Monotonic Transition Log)"]
        StateLog[".yolo/durable/quota_state.json\n(Polling State Cursors)"]
        EvidenceCache[".yolo/durable/all-evidence.json\n(Session Request Evidence)"]
    end

    UI -->|"HTTP GET"| Router
    Router -->|"/* (Static Files)"| StaticFS
    Router -->|"/api/v1/quota/current"| CurrentH
    Router -->|"/api/v1/quota/edges"| EdgesH
    Router -->|"/api/v1/quota/correlate"| CorrelateH
    Router -->|"/api/v1/sessions/summary"| SessionsH

    CurrentH --> ProberMgr
    EdgesH --> EdgeReader
    CorrelateH --> Solver
    SessionsH --> SessionAgg

    ProberMgr -->|"CLI / JSON Pipe"| UsageBar
    ProberMgr -->|"Read File"| MetaFile
    EdgeReader -->|"Read Log"| EdgeLog
    EdgeReader -->|"Read State"| StateLog
    Solver --> EdgeReader
    SessionAgg -->|"Read Evidence"| EvidenceCache
```

### 3.1 Subsystem Responsibilities

| Subsystem | Primary Responsibility | Backing Files / Interfaces |
| :--- | :--- | :--- |
| **HTTP Multiplexer & Server** | Serves static assets, enforces strict read-only methods (`GET`/`HEAD`), applies security headers, binds to configured network interface. | `cmd/usage/web.go`, `net/http` |
| **Quota Prober Manager** | Orchestrates non-blocking zero-token status queries across active plans with in-memory debouncing (minimum 5s cache) to prevent process thrashing. | [`internal/quota/probe.go`](file:///workspace/internal/quota/probe.go), [`internal/quota/plan.go`](file:///workspace/internal/quota/plan.go) |
| **Edge Log & State Parser** | Streams and validates integer transition entries, computing duration intervals and per-model consumption deltas. | `.yolo/durable/quota_edges.jsonl`, `.yolo/durable/quota_state.json` |
| **Empirical Regression Engine** | Executes ordinary least-squares regression on single-step calibrated edges (delta = 1.0%), deriving burn rates and exchange multipliers. | `internal/quota/correlate.go` (ported from `.yolo/durable/correlate_quota.py`) |
| **Session Evidence Aggregator** | Summarizes token volumes, actual/shadow costs, cache hit rates, and role breakdowns (coordinator vs worker) across discovered projects. | `.yolo/durable/all-evidence.json`, `internal/local` |
| **Embedded Frontend UI** | Zero-build single-page application rendering live gauges, timeline charts, empirical exchange cards, and session attribution tables. | `internal/web/static/*` via `embed.FS` |

---

## 4. HTTP API Contract and Data Models

All API endpoints reside under the `/api/v1/` prefix, return JSON encoded in UTF-8, and emit `Cache-Control: no-store` headers to ensure continuous telemetry freshness.

### 4.1 Live Quota Status: `GET /api/v1/quota/current`

Returns the instantaneous zero-token quota state across all registered subscription and credit plans.

```json
{
  "timestamp": "2026-10-12T19:40:00Z",
  "plans": [
    {
      "id": "openai-codex",
      "name": "OpenAI Codex Subscription",
      "vendor": "openai",
      "plan_type": "pro",
      "used_percent": 18.0,
      "used_percent_known": true,
      "resets_in": "3d 14h",
      "resets_at": "2026-10-16T10:00:00Z",
      "reset_credit": "100 credits expires Oct 16",
      "source": "ai-usagebar (/usr/bin/ai-usagebar)",
      "pacing": {
        "elapsed_window_pct": 51.4,
        "burn_status": "under_budget",
        "velocity_pct_per_hour": 0.22,
        "projected_exhaustion_at": "2026-10-18T04:12:00Z"
      },
      "last_probe_duration_secs": 0.042
    },
    {
      "id": "metamuse-coder",
      "name": "Meta Muse Coder Subscription",
      "vendor": "metamuse",
      "plan_type": "mimo-coder",
      "used_percent": 34.5,
      "used_percent_known": true,
      "resets_in": "4d 08h",
      "resets_at": "2026-10-17T04:00:00Z",
      "reset_credit": "Standard weekly pool",
      "source": "metamuse-file (~/.config/metamuse/quota.json)",
      "pacing": {
        "elapsed_window_pct": 38.2,
        "burn_status": "nominal",
        "velocity_pct_per_hour": 0.31,
        "projected_exhaustion_at": "2026-10-19T12:00:00Z"
      },
      "last_probe_duration_secs": 0.003
    },
    {
      "id": "openrouter",
      "name": "OpenRouter Pay-as-you-go Floor",
      "vendor": "openrouter",
      "plan_type": "credits",
      "used_percent": 0.0,
      "used_percent_known": true,
      "credit_balance_usd": 42.18,
      "source": "balance-cache (unpinned)",
      "pacing": null,
      "last_probe_duration_secs": 0.001
    }
  ]
}
```

`used_percent_known` is always present. `false` means `used_percent` is not a reading — the probe failed, or it returned a no-reading sentinel — so a renderer must show the absence instead of a measured `0.0%`; a genuine `0%` reading keeps it `true`.

### 4.2 Edge Transition History: `GET /api/v1/quota/edges`

Returns recorded monotonic quota step transitions from [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl).

**Query Parameters:**
- `limit` (int, default `50`, `0` = all): Maximum edge records to return.
- `since` (ISO 8601 string, optional): Filter edges recorded on or after this timestamp.
- `plan` (string, default `openai-codex`): Target plan identifier.
- `step_type` (string, enum `all` | `single_step` | `multi_step` | `reset`, default `all`): Filter by transition category.

```json
{
  "total_edges": 138,
  "filtered_count": 2,
  "edges": [
    {
      "index": 137,
      "timestamp": "2026-10-12T00:02:37Z",
      "previous_percent": 99.0,
      "new_percent": 100.0,
      "delta_percent": 1.0,
      "start_timestamp": "2026-10-11T23:48:12Z",
      "duration_seconds": 865,
      "total_tokens": 8412093,
      "total_list_cost": 4.182,
      "step_classification": "calibrated_single_step",
      "models": {
        "gpt-6.1-sol": {
          "calls": 82,
          "uncached_input": 612400,
          "cached_input": 7112000,
          "output": 42100,
          "reasoning": 11200,
          "total_tokens": 7766500,
          "list_cost": 2.451
        },
        "gpt-6-astra": {
          "calls": 6,
          "uncached_input": 18200,
          "cached_input": 620000,
          "output": 1900,
          "reasoning": 493,
          "total_tokens": 640100,
          "list_cost": 0.892
        }
      }
    }
  ]
}
```

`step_classification` is one of `calibrated_single_step`, `multi_step`, `reset`, `window_roll`, or `window_switch`. The last two are window redefinitions whose delta is not burn: `window_roll` marks a `resets_at` re-base, and `window_switch` marks a headline-window identity change (a same-minutes pool flip or a vanished window) that the `resets_at`-only guard cannot see. Such an edge also carries its `window_switch` flag and the `headline_window_label`/`headline_window_rule` naming the window the new percent was measured against. The Edges page treats reset, roll, switch, and gap recovery alike (one non-consumption predicate): they contribute nothing to the consumed-% figure, are never drawn as burn, and badge as Reset / Window Roll / Window Switch / Gap Recovery rather than Multi-Step. Reset, roll, and switch also shade the chart as window boundaries, because each marks a real restart or redefinition of the quota window; a gap recovery does not, because the collection stalled while the window did not, so it gets a row badge but no boundary rule and no shading cut. The consumed-% figure itself is a per-plan within-window ceiling walk (`ConsumptionWithinWindow` in [`consumption.go`](../../internal/quota/consumption.go)), not a sum, so a redefinition raises a ceiling that later burn must beat instead of adding its delta. It is not published on the wire: the browser recomputes it from the rows it holds, because one percentage summed across plans would add fractions of different denominators and have no referent.

The ribbon's **Calibrated 1% Steps** count uses that same notion. It is emitted as `active_1pct_steps` on the WebSocket edges delta ([`checkEdgeDeltas`](../../cmd/tokenbadger/websocket.go#L1037)), and the rendered value was recomputed client-side by the Edges page's `edgeCalibratedStepCount` (deleted with the Edges panel in R6, `8ad5dd5`; the count is now `tokenbadger quota` output) so the live path could never display a stale or divergent total. Both read one definition — [`EdgeIsCalibratedStep`](../../internal/quota/tracker.go#L111), i.e. genuine in-window consumption within the ±0.05 tolerance of +1.0% — so a reset, window roll, or window switch is excluded even when its delta lands inside the tolerance, while a genuine same-identity ~1.0% burn still counts. The `step_type=single_step` filter and the empirical-regression dataset select steps the same way.

### 4.3 Empirical Regression & Multipliers: `GET /api/v1/quota/correlate`

Computes the empirical least-squares regression solution across calibrated single-step transitions, exposing real model exchange multipliers and allowance valuations.

```json
{
  "calibration_dataset": {
    "total_edges_analyzed": 138,
    "calibrated_single_step_edges": 124,
    "total_codex_tokens": 1421094120,
    "total_list_cost_usd": 4812.30,
    "total_delta_percent": 94.0
  },
  "overall_averages": {
    "tokens_per_one_percent": 15118022,
    "list_cost_per_one_percent_usd": 5.12,
    "implied_100pct_weekly_allowance_usd": 512.00,
    "subscription_base_price_usd": 25.00,
    "effective_discount_multiplier": 20.48
  },
  "solved_model_burn_rates": {
    "gpt-6-astra": {
      "pct_burn_per_million_tokens": 0.4292,
      "tokens_per_one_percent_quota": 2329916,
      "cost_per_million_tokens_usd": 15.22
    },
    "gpt-6.1-sol": {
      "pct_burn_per_million_tokens": 0.0598,
      "tokens_per_one_percent_quota": 16722408,
      "cost_per_million_tokens_usd": 2.68
    },
    "gpt-6-luna": {
      "pct_burn_per_million_tokens": 0.0107,
      "tokens_per_one_percent_quota": 93457943,
      "cost_per_million_tokens_usd": 0.18
    }
  },
  "exchange_multipliers": {
    "astra_to_sol_ratio": 7.18,
    "sol_to_luna_ratio": 5.59,
    "astra_to_luna_ratio": 40.18,
    "interpretation": "1 Astra token burns the same quota allowance as 7.18 Sol tokens or 40.18 Luna tokens."
  }
}
```

### 4.4 Session Cost and Role Attribution: `GET /api/v1/sessions/summary`

Extracts and aggregates token usage, role distribution (coordinator vs worker), and prompt caching efficiency from discovered session records and `.yolo/durable/all-evidence.json`.

**Query Parameters:**
- `repo` (string, optional): Filter by repository key (e.g., `example-repo`).
- `since` (ISO 8601 string, optional): Filter sessions started on or after this timestamp.
- `role` (string, enum `all` | `coordinator` | `worker`, default `all`).

```json
{
  "summary_window": {
    "since": "2026-10-08T00:00:00Z",
    "total_sessions": 42,
    "total_turns": 3140,
    "total_tokens": 421098550,
    "actual_cost_usd": 4.12,
    "shadow_list_cost_usd": 182.40
  },
  "by_role": {
    "coordinator": {
      "turns": 720,
      "total_tokens": 128450100,
      "output_tokens": 1152000,
      "reasoning_tokens": 672000,
      "reasoning_ratio_pct": 58.33,
      "shadow_cost_usd": 142.10,
      "primary_models": ["gpt-6-astra", "gpt-6.1-sol"],
      "average_turn_context_tokens": 89400
    },
    "worker": {
      "turns": 2420,
      "total_tokens": 292648450,
      "output_tokens": 3110000,
      "reasoning_tokens": 412000,
      "reasoning_ratio_pct": 13.25,
      "shadow_cost_usd": 40.30,
      "actual_cost_usd": 3.74,
      "primary_models": ["deepseek/deepseek-v4.1-flash:floor", "gpt-6-luna"],
      "average_turn_context_tokens": 18200
    }
  },
  "by_repository": [
    {
      "repo": "example-repo",
      "sessions": 28,
      "total_tokens": 312450000,
      "actual_cost_usd": 2.94,
      "shadow_cost_usd": 138.20,
      "cache_read_tokens": 289100000,
      "cache_hit_rate_pct": 92.52
    }
  ]
}
```

---

## 5. Frontend UI Specification (Zero-Build)

The front-end is implemented as a lightweight, single-page application (SPA) consisting of three static assets embedded directly in the Go binary: `index.html`, `style.css`, and `app.js`. Total compressed asset footprint is under 45 KB.

### 5.1 Dashboard Navigation and Views

The web UI provides four synchronized views accessible via a top navigation bar:

```
┌────────────────────────────────────────────────────────────────────────────────────────┐
│  USAGE & QUOTA DASHBOARD    [Live: 127.0.0.1:8080]    Last Refreshed: 19:40:02 [↻]     │
├─────────────────┬──────────────────────┬──────────────────────┬────────────────────────┤
│ 1. Quota Status │ 2. Edge Calibration  │ 3. Session Analytics │ 4. Metamuse & Telemetry│
└─────────────────┴──────────────────────┴──────────────────────┴────────────────────────┘
```

#### View 1: Multi-Plan Quota Status
- **Gauges & Burn Indicators:** High-contrast radial and horizontal progress bars for `openai-codex`, `metamuse-coder`, and `openrouter`.
- **Pacing Status:** Compares quota percentage used against the elapsed percentage of the reset window. Color-coded badge:
  - `Green (Under Budget)`: Used % < Elapsed % (e.g., 18% used at 51% window elapsed).
  - `Amber (At Risk)`: Used % within 10% of Elapsed %.
  - `Red (Over Burn)`: Used % significantly exceeds Elapsed %, with warning countdown indicating hours until lockout at current velocity.
- **Credit & Reset Metadata:** Displays reset time countdown (e.g., `Resets in 3d 14h`), prober source, and last probe execution latency.

#### View 2: Edge Transition History and Empirical Calibration
- **Interactive Step Timeline:** Visual step-chart plotting integer percentage changes ($N\% \rightarrow N+1\%$) over time.
- **Empirical Model Weights Card:** Highlights the solved regression multipliers:
  - $\mathbf{1\text{ Astra token} = 7.18\times\text{ Sol tokens}}$
  - $\mathbf{1\text{ Sol token} = 5.59\times\text{ Luna tokens}}$
  - $\mathbf{1\text{ Astra token} = 40.18\times\text{ Luna tokens}}$
  - Tokens per 1% quota burn breakdown: Astra (2.33M), Sol (16.7M), Luna (93.5M).
- **Edge Transition Ledger Table:** Sortable and filterable table displaying index, transition edge, timestamp, duration, total tokens, list cost, and per-model token breakdown.

#### View 3: Ad-Hoc Session Cost and Role Analysis
- **Coordinator vs. Worker Comparison:** Side-by-side cards comparing parent thread coordinator metrics against worker subagents:
  - Context size inflation (e.g., 89.4k avg coordinator context vs 18.2k worker).
  - Reasoning overhead (58.3% thinking token ratio in coordinator vs 13.3% in workers).
  - Cost divergence ($142.10 shadow list cost for coordinator vs $3.74 actual billed cost for workers).
- **Project Breakdown:** Filterable table aggregating usage by repository (`example-repo`, `tokenbadger`), reporting cache hit rate % and token volume.

#### View 4: Meta Muse Coder Tracking and Cross-Provider Telemetry
- **Metamuse Status:** Real-time tracking of Meta Muse Coder weekly pool utilization and Mimo model rates ($0.20/M uncached input, $0.005/M cached input, $0.80/M output).
- **Cost Comparison Matrix:** Directly compares Metamuse against StreamLake OpenRouter (`deepseek-floor` at $0.150/M) and OpenAI Codex Sol ($2.00/M), highlighting the most cost-effective routing for active subagent tasks.

---

## 6. Empirical Quota Calibration Algorithm

To resolve model exchange multipliers without depending on proprietary provider internal formulas, the regression engine models quota depletion as an ordinary least squares problem across verified single-step transitions in [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl).

### 6.1 Mathematical Formulation

Let each calibrated edge $i$ represent an observed integer step where $\Delta q_i = 1.0\%$. The total quota percentage delta is expressed as the linear sum of token volumes weighted by model-specific burn rates:

$$\Delta q_i = w_a \cdot T_{a,i} + w_s \cdot T_{s,i} + w_l \cdot T_{l,i} + \epsilon_i$$

Where:
- $T_{a,i}, T_{s,i}, T_{l,i}$ are token volumes (in millions of tokens) for `gpt-6-astra`, `gpt-6.1-sol`, and `gpt-6-luna` consumed during edge interval $i$.
- $w_a, w_s, w_l$ are the unknown model burn rates in percentage quota per million tokens.
- $\epsilon_i$ is measurement noise resulting from sampling quantization and probe latency.

### 6.2 Two-Stage Robust Solution

1. **Stage 1 (Astra & Sol Partition):** Filter for clean edges where Luna tokens are zero ($T_{l,i} = 0$). Solve the $2 \times 2$ normal equations:

$$\begin{bmatrix} w_a \\ w_s \end{bmatrix} = \left( \mathbf{A}^T \mathbf{A} \right)^{-1} \mathbf{A}^T \mathbf{y}$$

2. **Stage 2 (Luna Residual Fitting):** For edges containing Luna tokens, compute residual quota deltas:

$$r_i = \Delta q_i - (w_a \cdot T_{a,i} + w_s \cdot T_{s,i})$$

Fit $w_l$ against residuals where $T_{l,i} > 0$ and $r_i > 0$.

3. **Data Hygiene Rules:**
   - Exclude baseline edge #1 (initial setup jump from 10% to 23%).
   - Exclude macro jumps where $|\Delta q_i| > 1.05\%$ (e.g., overnight unmonitored sessions).
   - Exclude reset transitions where $\Delta q_i < 0$ (e.g., edge #21 resetting from 54% to 6%).

---

## 7. Security, Concurrency, and Operational Invariants

### 7.1 Security Invariants

- **Method Restriction:** All HTTP endpoints reject non-GET/HEAD methods with `405 Method Not Allowed`.
- **Header Hardening:** Every response includes `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Content-Security-Policy: default-src 'self' 'unsafe-inline'`, and `Cache-Control: no-store`.
- **Zero Ingestion of Credentials:** The web server never reads or binds environment variables containing API tokens (`OPENAI_API_KEY`, `OPENROUTER_API_KEY`, etc.).
- **Content Masking:** Session aggregations emit model names, hashes, and token numbers; message bodies and file diffs are never ingested into the web process memory.

### 7.2 Concurrency and Caching Model

- **Probe Debouncing:** To protect underlying tools (`codex app-server --stdio` and `ai-usagebar`) from execution storms caused by concurrent browser refreshes, the probe manager enforces a **5-second memory cache**. If a probe was executed within the last 5 seconds, the cached snapshot is returned immediately.
- **Single-Writer Log Invariance:** The web server acts strictly as a reader of [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl) and [`.yolo/durable/quota_state.json`](file:///workspace/.yolo/durable/quota_state.json). Writing to these files remains the exclusive domain of the quota daemon (`quota_tracker.py` or `usage quota watch`).
- **Graceful File Degradation:** If `quota_edges.jsonl` or `all-evidence.json` is missing, unreadable, or undergoing concurrent atomic rotation, the server returns empty arrays or marked unavailable sections, never crashing.

---

## 8. Risks and Mitigations

| Risk | Impact | Likelihood | Mitigation |
| :--- | :--- | :--- | :--- |
| **R1. Prober Process Stall** | `codex app-server` pipe or `ai-usagebar` hangs indefinitely, freezing HTTP requests. | Low | Strict 10-second `context.WithTimeout` on all probe executions; fails over to cached snapshot with warning badge. |
| **R2. Port 8080 Collision** | Port 8080 already claimed by a dev server on host or jail loopback. | Medium | Provide `--port <N>` flag defaulting to `8080`; if occupied, attempt sequential fallback or fail with clear port error. |
| **R3. Evidence Cache Staleness** | `all-evidence.json` reflects an older historical scan, displaying obsolete session costs. | Medium | UI displays the modification timestamp of the evidence cache file and indicates when a background scan is recommended. |
| **R4. Browser Memory Bloat** | Streaming thousands of historical edges could exhaust browser memory on low-spec systems. | Low | Paginate edge endpoint (`limit=50` default) and downsample chart data points for time-series rendering. |

---

## 9. Alternatives Considered

- **Alternative 1: Node.js / React / Vite Full SPA.**
  - *Disposition:* **Rejected.** Requires Node.js dependencies, npm packages, build steps, and node_modules management. Violates Principle P4 (Zero-Build Single Binary).
- **Alternative 2: SQLite Intermediate Storage Engine.**
  - *Disposition:* **Rejected for v1.** Introducing a local SQLite database adds schema migrations and CGo/driver dependencies. Reading append-only JSONL directly is fast, zero-dependency, and immediately transparent.
- **Alternative 3: Integrating Web UI into Pi or Claude Harness Directly.**
  - *Disposition:* **Rejected.** Tying the UI to a specific harness prevents unified cross-agent monitoring (e.g. tracking Codex, Metamuse, and Pi sessions concurrently). The Go `usage` binary is the established neutral collector.
- **Alternative 4: Cloud-Hosted Telemetry Dashboard.**
  - *Disposition:* **Rejected.** Uploading local multi-agent usage telemetry to third-party cloud services introduces privacy, credential, and cost risks. Local air-gapped inspection is required.

---

## 10. Sequencing: What I Would Build, in Order

1. **Step 1: Core Web Server Scaffold & Static Embedding.** Implement `cmd/usage/web.go` with `net/http` router, static file embedding via `embed.FS`, and security header middleware.
2. **Step 2: Prober Integration & `/api/v1/quota/current`.** Wire `internal/quota/probe.go` into the HTTP handler with 5-second debouncing and pacing calculation.
3. **Step 3: Edge Parser & `/api/v1/quota/edges`.** Implement thread-safe JSONL reader parsing `quota_edges.jsonl` with step filtering.
4. **Step 4: Regression Solver & `/api/v1/quota/correlate`.** Port the two-stage regression algorithm from `correlate_quota.py` into native Go, providing dynamic exchange rate calculations.
5. **Step 5: Session Evidence Adapter & `/api/v1/sessions/summary`.** Implement parser for `.yolo/durable/all-evidence.json`, categorizing tokens by coordinator vs worker roles.
6. **Step 6: Frontend Single-Page Interface.** Author `index.html`, `style.css`, and `app.js` with responsive layout, SVG micro-charts, and live polling.

---

## 11. Open Questions

1. 💬 **OQ-1: Should the web server bind to loopback (127.0.0.1) or all interfaces (0.0.0.0) by default?**

   The network binding controls whether the dashboard is immediately accessible from host browsers when running inside a container jail with bridged port forwarding.

   - **A — Loopback only (`127.0.0.1`).** Strict security default; jail environments require explicit `--host 0.0.0.0` to reach the forwarded port from the host machine.
   - **B — Auto-detect jail environment.** Binds to `0.0.0.0` when running in a sandboxed container jail, and `127.0.0.1` when running on a native host workstation.
   - **C — All interfaces (`0.0.0.0`) unconditionally.** Guaranteed immediate connectivity in both container and native environments without CLI flags, but binds the port locally.

   <!-- vantage: question id=OQ-1 leaning="Auto-detect jail environment — provides seamless host access in sandboxed containers while preserving loopback safety on native machines." -->

   _Leaning:_ Auto-detect jail environment — provides seamless host access in sandboxed containers while preserving loopback safety on native machines.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-2: What charting implementation should be used for the zero-build frontend?**

   The charting approach dictates asset bundle size, rendering performance, and interactive tooltip capabilities for edge step graphs.

   - **A — Embedded Vanilla SVG generation.** Pure native JavaScript SVG generation (<5 KB code, zero external libraries, simple responsive charts).
   - **B — Inlined standalone micro-library (e.g., vendored uPlot or Chartist).** Single pre-bundled JS file (~30 KB), providing advanced canvas tooltips, zoom, and panning.
   - **C — Pure CSS flexbox/grid bar charts.** Absolute minimal complexity (0 KB JS), but lacks continuous time-series curves and scatter plots.

   <!-- vantage: question id=OQ-2 leaning="Embedded Vanilla SVG generation — zero dependencies, fully customizable, minimal footprint, and zero external licenses to vendor." -->

   _Leaning:_ Embedded Vanilla SVG generation — zero dependencies, fully customizable, minimal footprint, and zero external licenses to vendor.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-3: How should the web frontend receive real-time quota telemetry updates?**

   The update mechanism impacts client-server connection overhead, background CPU utilization, and prober frequency.

   - **A — Client-driven polling on a fixed interval (e.g., 30s).** Simple, stateless HTTP requests; pauses when browser tab is hidden via Page Visibility API.
   - **B — Server-Sent Events (SSE) push stream (`/api/v1/quota/events`).** Server pushes updates immediately when probers detect an edge transition or poll cycle.
   - **C — On-demand manual refresh only.** Client only queries endpoints when the user clicks the refresh button; zero automated background requests.

   <!-- vantage: question id=OQ-3 leaning="Client-driven polling on a fixed interval (e.g., 30s) with tab visibility pausing — stateless, resilient to disconnects, and simple to implement." -->

   _Leaning:_ Client-driven polling on a fixed interval (e.g., 30s) with tab visibility pausing — stateless, resilient to disconnects, and simple to implement.

   **Answer:**
   > _(empty — fill in when decided)_

4. 💬 **OQ-4: How should the session summary endpoint handle large historical evidence corpora?**

   The data source for `/api/v1/sessions/summary` dictates memory footprint and response latency when querying hundreds of megabytes of session logs.

   - **A — Direct read of pre-computed `.yolo/durable/all-evidence.json`.** Instant response time (<5 ms); relies on periodic `usage collect` runs to refresh.
   - **B — Lightweight streaming scan over recent session logs.** Always shows current up-to-the-minute sessions, but consumes 100–300 ms CPU per invocation.
   - **C — Hybrid cache with recent log tail merge.** Reads pre-computed evidence baseline and appends sessions created since the cache timestamp.

   <!-- vantage: question id=OQ-4 leaning="Direct read of pre-computed .yolo/durable/all-evidence.json — maintains instant sub-10ms response latency and protects prober responsiveness." -->

   _Leaning:_ Direct read of pre-computed .yolo/durable/all-evidence.json — maintains instant sub-10ms response latency and protects prober responsiveness.

   **Answer:**
   > _(empty — fill in when decided)_

---

## 12. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| — | None settled yet (all questions active in [§11](#11-open-questions)) | — | — | — |

---

## 13. Evidence and References Index

- **Quota edge log:** [`.yolo/durable/quota_edges.jsonl`](file:///workspace/.yolo/durable/quota_edges.jsonl) (138 ground-truth integer transitions verified through 2026-10-12).
- **Quota polling state:** [`.yolo/durable/quota_state.json`](file:///workspace/.yolo/durable/quota_state.json) (last percent and timestamps).
- **Quota prober implementation:** [`internal/quota/probe.go`](file:///workspace/internal/quota/probe.go) (`AIUsageBarProber` is the only registered collector: `NewDefaultProber` builds a `CompositeProber` whose `probers` slice holds just it).
- **Quota plan registry:** [`internal/quota/plan.go`](file:///workspace/internal/quota/plan.go) (`DefaultPlans()`, rate cards for Codex, Metamuse, OpenRouter).
- **Empirical regression prototype:** [`.yolo/durable/correlate_quota.py`](file:///workspace/.yolo/durable/correlate_quota.py) (Astra, Sol, Luna regression formulas and solved ratios).
- **Forensic session audit & multipliers:** [`docs/plans/skills-briefings-coordinator-handoff.md`](../plans/skills-briefings-coordinator-handoff.md) (1 Astra token = 7.18x Sol tokens; Astra context runaway).
- **Provider routing eras:** [`docs/reference/provider-routing-eras.md`](../reference/provider-routing-eras.md) (Era 2 provider pinning and Era B quota tracker specifications).
