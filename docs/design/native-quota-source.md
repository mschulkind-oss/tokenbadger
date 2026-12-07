---
title: "Native Quota Source of Truth (Drop ai-usagebar, Feed Waybar & Sidescope)"
date: 2026-12-07
status: accepted
stage: BUILT
next: "Shipped — Slices 1–5 landed; graduate to docs/reference/ when convenient"
depends-on: [../reference/tokenbadger-architecture.md, ../reference/activity-quota-backend.md]
tags: [design, quota, waybar, sidescope, collectors, yolo, credentials]
summary: "Replace ai-usagebar with native collectors for all 6 tracked vendors driven by tokenbadger's own quota plans registry, add binding-window semantics, a state-backed Waybar command, and a versioned v1 all-plans JSON contract for Sidescope."
vantage:
  status-chip: true
---

# Native Quota Source of Truth

**Status:** 2026-12-07 (Slices 1–5 built through `bd46d71`). Built; all 5 slices (`s1`–`s5`) are implemented across `internal/quota/` and `cmd/tokenbadger/` (`NativeProber` and 6 native vendor collectors, `ai-usagebar` removal + `doctor`/`service` updates, deterministic `SelectBindingWindow`, state-backed `tokenbadger quota waybar`, and `tokenbadger quota export --json` v1). Owner direction from `TOKENBADGER-4-replace-ai-usagebar-quota-source` (`3826da5`) set the core mandate and 5-slice contract; supplementary engineering decisions ([OQ-NQ1](#decision-ledger)–[OQ-NQ4](#decision-ledger)) are recorded as designer decisions (overturnable by the owner) in the [Decision Ledger](#decision-ledger).

**Owner decision (`TOKENBADGER-4-replace-ai-usagebar-quota-source`, 2026-12-07):** Invert the legacy dependency on `ai-usagebar`. `tokenbadger` is the single source of truth for LLM quota and usage across CLI, Waybar, and Sidescope. Drop `ai-usagebar` completely (binary, config file, and `AIUsageBarProber`).

**Related tickets:**
- `TOKENBADGER-2-yolo-only-credentials` — all credentials come from `yolo` env (`--credentials-only --with-credentials all`); Claude OAuth token stays read-only until `YOLO-JAIL-14-broker-tokens-for-host-daemons` lands.
- `SIDESCOPE-1-use-tokenbadger-not-ai-usagebar` — Sidescope consumes TokenBadger's versioned all-plans JSON v1 envelope.

**Needs your ruling:** None.

**Reads with:** [`roadmap.md`](../../roadmap.md) (P0 #3 priority), [`tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md) (one-writer lock `D8`, honesty invariants `H1`–`H3`, pull-only [`OQ-ARCH5`](../reference/tokenbadger-architecture.md#settled-decisions)), [`activity-quota-backend.md`](../reference/activity-quota-backend.md) (existing native Claude OAuth sampler and HTTP hygiene), [`antigravity-quota-model.md`](../reference/antigravity-quota-model.md) (Antigravity pools and tier names), and [`rate-limit-capacity.md`](../research/rate-limit-capacity.md) (binding pool semantics).

---

## 1. Architecture and Standing Constraints

```mermaid
flowchart LR
    Config["quota_config.json<br/>(quota plans)"] --> Tracker["Tracker.Tick()<br/>(quota_recorder.lock)"]
    Env["yolo host env<br/>(+ Claude RO fallback)"] --> Prober["CompositeProber<br/>(NativeProber: 6 vendors)"]
    Tracker --> Prober
    Prober -->|"[]QuotaSnapshot<br/>(canonical order)"| Tracker
    Tracker -->|"atomic rename"| State["quota_state.json"]
    Tracker -->|"append-only"| Logs["quota_telemetry.jsonl<br/>quota_edges.jsonl<br/>plan_eras.jsonl"]
    State -->|"read-only, 0 net"| Waybar["tokenbadger quota waybar"]
    State -->|"read-only, 0 net"| Export["tokenbadger quota export --json<br/>(Sidescope v1)"]
    State -->|"read-only, 0 net"| Web["Web UI #quota"]
```

All five slices below obey five load-bearing invariants from [`docs/charter.md`](../charter.md) and [`docs/reference/tokenbadger-architecture.md`](../reference/tokenbadger-architecture.md):

- **P1. `quota_config.json` is the sole plan authority.** `Registry.EnabledPlans()` (`tokenbadger quota plans --enable/--disable`) is the only enabled-plan list. No external config file gates collection.
- **P2. Credentials come from `yolo` process environment only.** Collectors read tokens strictly from process env injected by `yolo host --credentials-only --with-credentials all` ([`internal/quota/service.go`](../../internal/quota/service.go)). Scraping Pi `auth.json`, `.env`, IDE SQLite/protobuf stores, or third-party caches is forbidden. **Sole temporary exception (`YOLO-JAIL-14`):** Anthropic/Claude retains read-only `.credentials.json` discovery via [`internal/quota/activity/credentials.go`](../../internal/quota/activity/credentials.go) (owner-only permissions, zero token refresh) until host broker tokens land; [`tokenbadger doctor`](../../cmd/tokenbadger/doctor.go) flags that fallback.
- **P3. One writer, pull-only, zero-network default readers (`D8`, [`OQ-ARCH5`](../reference/tokenbadger-architecture.md#settled-decisions)).** `tokenbadger quota watch` holds `quota_recorder.lock` and is the sole writer of `<durable>/quota_state.json` and append-only JSONL logs. `tokenbadger quota waybar` and `tokenbadger quota export --json` (default state-backed mode) read `<durable>/quota_state.json` without network calls or lock acquisition (`< 10 ms` target).
- **P4. Honesty invariants (`H1`–`H3`).** Missing credentials, disabled plans, probe failures, and balance-only plans never fabricate `0%` or `$0.00` readings and never emit synthetic reset edges. Unavailable plans carry explicit status/error reasons (`"unavailable"` / `"error"`), and failed ticks append sentinel rows without overwriting `LastSnapshots[plan]`.
- **P5. Content-free bounded HTTP hygiene ([OQ-NQ1](#decision-ledger)).** Collectors never sit in the inference path, never follow redirects (`http.ErrUseLastResponse`), cap 2xx response bodies at `64 KiB`, never read or persist non-2xx error bodies, enforce a `10s` per-vendor timeout (`15s` overall tick timeout), and redact all auth headers before writing `quota_probe_debug.jsonl`.

---

## 2. Implementation Plan (Slices)

### Slice 1 — Native Vendor Collectors & `NativeProber` (`s1`)

- Add `internal/quota/native_prober.go` and per-vendor native collectors (each with a pure `parse<Vendor>(body []byte, now time.Time) (*QuotaSnapshot, error)` parser separated from the HTTP/file effect shell):
  - **`anthropic-claude` (`vendor: anthropic`):** `GET https://api.anthropic.com/api/oauth/usage` (`anthropic-beta: oauth-2025-04-20`, sharing fetcher/parser logic with [`internal/quota/activity/claude.go`](../../internal/quota/activity/claude.go)). Credentials: env `ANTHROPIC_OAUTH_TOKEN` / `CLAUDE_OAUTH_TOKEN` / `CLAUDE_CODE_OAUTH_TOKEN` first, falling back to read-only `activity.ReadClaudeCredentials`, never refreshing. Emits all windows (`five_hour`, `seven_day`, `seven_day_sonnet`, `seven_day_opus`, etc.) with exact `WindowMinutes` and `ResetsAt`.
  - **`openrouter` (`vendor: openrouter`):** `GET https://openrouter.ai/api/v1/credits` + `GET https://openrouter.ai/api/v1/key` (reusing [`internal/provider/provider.go`](../../internal/provider/provider.go)) using `OPENROUTER_API_KEY` / `OPENROUTER_MANAGEMENT_KEY` env only. Emits `BalanceUSD`, `UsedUSD`, `LimitUSD`, `Currency: "USD"` (`NoPercent: true` when no positive limit is set).
  - **`deepseek` (`vendor: deepseek`):** `GET https://api.deepseek.com/user/balance` (reusing [`internal/provider/provider.go`](../../internal/provider/provider.go)) using `DEEPSEEK_API_KEY` env only. Emits `BalanceUSD`, `Currency` (`NoPercent: true`).
  - **`metamuse-coder` (`vendor: metamuse`):** `GET <METAMUSE_API_URL>` (default `https://api.metamuse.ai/v1/user/quota`) using [`MetaAuthResolver`](../../internal/quota/metamuse.go) (`METAMUSE_API_KEY` / `METAMUSE_TOKEN` env only).
  - **`antigravity` (`vendor: antigravity`):** Reads local Antigravity statusline/quota telemetry via [`internal/agy/statusline.go`](../../internal/agy/statusline.go) without invoking `ai-usagebar` or scraping auth files.
  - **`openai-codex` (`vendor: openai`):** `GET <OPENAI_CODEX_USAGE_URL>` (default `https://chatgpt.com/backend-api/wham/usage`, optional `ChatGPT-Account-Id` from `OPENAI_CODEX_ACCOUNT_ID`) using `OPENAI_CODEX_ACCESS_TOKEN` / `CODEX_ACCESS_TOKEN` env only.
- `NewDefaultProber` returns a `CompositeProber` backed by `NativeProber` (probing enabled plans in [`Registry`](../../internal/quota/plan.go) concurrently with bounded concurrency `maxConcurrency = 6`; results are ingested sequentially in canonical plan-ID order under `Tracker.mu`).
- Missing credentials return a structured unavailable error and never fabricate a `0%` reading. `Source` is `"native:<vendor>"`.
- Full `httptest.Server` unit tests for every vendor collector.

### Slice 2 — Remove `ai-usagebar` Dependency Everywhere (`s2`)

- Delete [`internal/quota/aiusagebar.go`](../../internal/quota/aiusagebar.go), `internal/quota/aiusagebar_test.go`, `internal/quota/aiusagebar_collection_test.go`, and `cmd/tokenbadger/aiusagebar_filter_test.go`.
- Remove `AIUsageBarProber` and all `LoadAIUsageBarConfig` / `ai-usagebar` config/binary references across `internal/quota/{probe,probe_debug,plan,plan_health,tracker,continuity}.go`, `internal/derive/antigravity.go`, and `cmd/tokenbadger/{quota,web,doctor}.go`.
- Use `Registry`'s own `plan.Enabled` (`tokenbadger quota plans --enable/--disable`) as the sole enabled-plan list.
- Keep historical `telemetry.jsonl` / `edges.jsonl` / `plan_eras.jsonl` rows that carry `"source": "ai-usagebar"` and legacy plan aliases ([`internal/quota/plan_identity.go`](../../internal/quota/plan_identity.go)) fully readable without migration; existing `quota_state.json` entries transition seamlessly to `"native:<vendor>"` on the first native tick.
- Update [`tokenbadger doctor`](../../cmd/tokenbadger/doctor.go) to report env/`yolo` credential provenance for all six native vendors (flagging any Claude `.credentials.json` read-only fallback) and default `--yolo-host` to `true` in `tokenbadger quota service install` ([OQ-NQ4](#decision-ledger)).
- Update affected unit tests in `internal/quota/` and `cmd/tokenbadger/`.

### Slice 3 — `binding` Window Semantics (`s3`)

- Add `internal/quota/binding.go` with pure `SelectBindingWindow(windows []QuotaWindow) (*QuotaWindow, bool)`:
  1. Filter to windows that report a percent (`!NoPercent`). Return `(nil, false)` if empty.
  2. Pick the highest `UsedPercent`.
  3. Tie-break 1 (`|a - b| <= 1e-9`): longest `WindowMinutes` (e.g. Weekly `10080m` beats Session `300m` when both are `100%`; `0` sorts after positive durations).
  4. Tie-break 2: latest `ResetsAt` (`nil` sorts last).
  5. Tie-break 3 ([OQ-NQ3](#decision-ledger)): lexicographically smallest `Label` for total determinism.
- Add `BindingWindow *QuotaWindow` (or helper method `Binding()`) to `QuotaSnapshot` and surface it in `tokenbadger quota status` (text + JSON) so Weekly `100%` wins over Session `0%`.
- Keep `HeadlineWindowRule` / `UsedPercent` and `pinHeadlineWindow` intact for edge-tracker series continuity (`quota_edges.jsonl` is never mutated by `SelectBindingWindow`).
- Add thorough unit tests in `internal/quota/binding_test.go`.

### Slice 4 — `tokenbadger quota waybar` Command (`s4`)

- Add `cmd/tokenbadger/quota_waybar.go` implementing `tokenbadger quota waybar`:
  - **Flags:** `--plan <id|vendor>`, `--format <tmpl>`, `--color-low`, `--color-mid`, `--color-high`, `--color-critical`, `--max-age <dur>` (default `10m`), `--exec-if`, `--web-url <url>`.
  - **State-only read:** Reads `<durable_dir>/quota_state.json` and `quota_config.json` directly (zero network calls, no lock acquisition, `< 10 ms` target).
  - **Formatting & classes:** Supports `{binding_pct}`, `{binding_reset}` (recomputed relative to `now`, never copied from stale text), `{binding_label}`, `{plan}`, `{vendor}`, `{balance}`, `{used_usd}` placeholders and Pango color markup + CSS classes (`low` `< 50`, `mid` `50–74`, `high` `75–89`, `critical` `>= 90`, `stale` when reading age exceeds `--max-age`).
  - **Graceful hide:** Emits Waybar JSON `{"text": "...", "tooltip": "...", "class": "..."}`; emits `{}` (exit `0` normally, exit `1` under `--exec-if`) when `quota_state.json` is missing/unreadable or the plan is disabled, missing, or failing with no usable state.
- Add unit tests in `cmd/tokenbadger/quota_waybar_test.go`.

### Slice 5 — Stable All-Plans JSON v1 Contract for Sidescope & Web UI URL (`s5`)

- Add `cmd/tokenbadger/quota_export.go` implementing `tokenbadger quota export --json` (state-backed by default, optional `--live`, `--max-age`, `--web-url`) with `schema_version: 1`:
  - **Top-level:** `schema_version: 1`, `generated_at` (RFC 3339), `web_url` (default `http://127.0.0.1:8099/#quota`), `plans: [...]` (sorted by canonical `id` ascending so Sidescope cards never jump as percentages fluctuate).
  - **Per plan:** `id`, `vendor`, `display_name`, `plan`, `enabled`, `status` (`"ok"` | `"error"` | `"unavailable"`), `error` (`omitempty`), `stale` (`bool`), `fetched_at` (RFC 3339), `binding` (optional), `metrics` (`[{label, percent, value, reset_at, window_secs}]`), `balances` (`[{label, amount, currency, formatted}]`).
  - **Degenerate state:** When `quota_state.json` is missing, exit `0` and emit every enabled plan with `status: "unavailable"`, `stale: true`, empty `metrics`/`balances`.
  - **Compatibility rule:** Additive fields may be added within `schema_version: 1`; breaking renames or removals require incrementing `schema_version`.
- Add unit tests in `cmd/tokenbadger/quota_export_test.go`.

---

## 3. Concurrency, Backoff, and Failure Isolation

- **Per-vendor backoff ([OQ-NQ2](#decision-ledger)):** `NativeProber` maintains in-memory per-vendor backoff state:
  - Base cadence: daemon `--interval` (default `30s`, minimum `10s`).
  - On HTTP `429`, `401`/`403`, `5xx`, or transport error: honor `Retry-After` if present and longer; otherwise exponential backoff `60s → 120s → 240s → 480s → 900s` (`15m` ceiling).
  - On missing credentials: back off immediately to `900s` (`15m`) after one startup diagnostic so unconfigured vendors never spam logs.
  - Recovery: reset to base cadence on the first 2xx after `5xx`/transport errors; halve backoff after `3` consecutive 2xx responses following `429`.
- **Failure isolation:** One vendor's timeout, error, or backoff never cancels or delays other vendors on the same tick. Failed probes never overwrite `LastSnapshots[plan]` and never emit synthetic reset edges.

---

## 4. Non-Goals

- **No request-path proxying or active routing** ([`docs/charter.md`](../charter.md)).
- **No OAuth token refresh in TokenBadger** — token lifecycle belongs to `yolo` (`TOKENBADGER-2` / `YOLO-JAIL-14`).
- **No deprecation shim or fallback flag for `ai-usagebar`** — dropped completely per `TOKENBADGER-4`.
- **No Waybar or Sidescope UI packaging in this repository** — TokenBadger ships the CLI contracts (`quota waybar`, `quota export --json`).

---

## 5. Observable Done Criteria

- `tokenbadger quota watch` runs with `ai-usagebar` absent from the host, populates `<durable>/quota_state.json` from enabled plans in `quota_config.json`, and records edges without synthetic resets or `0%` fabrications on missing keys.
- `tokenbadger quota waybar` returns valid `{text, tooltip, class}` in `< 10 ms` with zero network traffic, emits `{}` (exit `1` with `--exec-if`) when no usable state exists, and respects `--max-age`, `--format`, and Pango/CSS classes.
- `tokenbadger quota export --json` returns a `schema_version: 1` document covering every enabled plan with `binding`, `metrics`, `balances`, `status`, `stale`, and `web_url` in `< 10 ms` with zero network traffic (and supports `--live` on explicit request).
- `tokenbadger doctor` reports env/`yolo` credential provenance for all six vendors (flagging any Claude `.credentials.json` read-only fallback), and zero `ai-usagebar` runtime/config references remain in the codebase.

---

## Decision Ledger

Core mandate (`TOKENBADGER-4`) and the 5-slice API surface (`s1`–`s5`) were established by the owner in `3826da5`. The four rows below record supplementary engineering decisions made by the design seat (**designer decisions, overturnable by the owner**).

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| OQ-NQ1 | **Designer decision (overturnable by owner):** Enforce uniform HTTP hygiene across all native collectors: `http.ErrUseLastResponse` (no redirects), `64 KiB` 2xx body cap, non-2xx body discard, `10s` per-vendor / `15s` tick timeouts, auth header redaction in `quota_probe_debug.jsonl`, and shared Claude fetcher logic with `internal/quota/activity/claude.go`. Tier-1 structural fix. | 2026-12-07 | [§1 P5](#1-architecture-and-standing-constraints), [Slice 1](#slice-1--native-vendor-collectors--nativeprober-s1) | yes |
| OQ-NQ2 | **Designer decision (overturnable by owner):** In-memory per-vendor backoff on `NativeProber` (`Retry-After` or exponential `60s`–`900s`, immediate `900s` on missing credentials, reset on 2xx after `5xx`/transport or step-down after `3` consecutive 2xx after `429`) with bounded concurrency `maxConcurrency = 6` and canonical-order ingestion under `Tracker.mu`. Tier-1 structural fix. | 2026-12-07 | [§3 Concurrency, Backoff, and Failure Isolation](#3-concurrency-backoff-and-failure-isolation) | yes |
| OQ-NQ3 | **Designer decision (overturnable by owner):** Add lexicographical `Label` ascending as final tie-breaker in `SelectBindingWindow` (after `UsedPercent` desc, `WindowMinutes` desc, `ResetsAt` desc) and sort `quota export --json` `plans` by canonical `id` ascending for deterministic output. Tier-1 structural fix. | 2026-12-07 | [Slice 3](#slice-3--binding-window-semantics-s3), [Slice 5](#slice-5--stable-all-plans-json-v1-contract-for-sidescope--web-ui-url-s5) | yes |
| OQ-NQ4 | **Designer decision (overturnable by owner):** Default `--yolo-host` to `true` in `tokenbadger quota service install` (safe because `ExecStart` falls back to direct `exec` when `yolo` is absent) and report per-vendor env/`yolo` provenance for all six vendors in `tokenbadger doctor`. Tier-1 structural fix. | 2026-12-07 | [Slice 2](#slice-2--remove-ai-usagebar-dependency-everywhere-s2) | yes |
