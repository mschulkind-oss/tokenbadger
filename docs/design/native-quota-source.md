---
title: "Native Quota Source of Truth (Drop ai-usagebar, Feed Waybar & Sidescope)"
date: 2026-12-07
status: accepted
tags: [design, quota, waybar, sidescope]
summary: "Replace ai-usagebar with native collectors for all 6 tracked vendors driven by tokenbadger's own quota plans registry, add binding-window semantics, a state-backed Waybar command, and a versioned v1 all-plans JSON contract for Sidescope."
---

# Native Quota Source of Truth

**Owner decision (`TOKENBADGER-4-replace-ai-usagebar-quota-source`, 2026-12-07):** Invert the legacy dependency on `ai-usagebar`. `tokenbadger` is the single source of truth for LLM quota and usage across CLI, Waybar, and Sidescope. Drop `ai-usagebar` completely (binary, config file, and `AIUsageBarProber`).

**Related tickets:**
- `TOKENBADGER-2-yolo-only-credentials` — all credentials come from `yolo` env (`--credentials-only --with-credentials all`); Claude OAuth token stays read-only until `YOLO-JAIL-14-broker-tokens-for-host-daemons` lands.
- `SIDESCOPE-1-use-tokenbadger-not-ai-usagebar` — Sidescope consumes TokenBadger's versioned all-plans JSON v1 envelope.

## Implementation Plan (Slices)

### Slice 1 — Native Vendor Collectors & `NativeProber` (`s1`)
- Add `internal/quota/native_prober.go` and per-vendor native collectors:
  - `anthropic-claude` (`vendor: anthropic`): `https://api.anthropic.com/api/oauth/usage` (env `ANTHROPIC_OAUTH_TOKEN` / `CLAUDE_OAUTH_TOKEN` first, falling back to read-only `activity.ReadClaudeCredentials`, never refreshing). Emits all windows (`five_hour`, `seven_day`, `seven_day_sonnet`, `seven_day_opus`, etc.) with exact `WindowMinutes` and `ResetsAt`.
  - `openrouter` (`vendor: openrouter`): `https://openrouter.ai/api/v1/credits` + `/api/v1/key` using `OPENROUTER_API_KEY` / `OPENROUTER_MANAGEMENT_KEY` env only. Emits `BalanceUSD`, `UsedUSD`, `LimitUSD`, `Currency: "USD"`.
  - `deepseek` (`vendor: deepseek`): `https://api.deepseek.com/user/balance` using `DEEPSEEK_API_KEY` env only. Emits `BalanceUSD`, `Currency`.
  - `metamuse-coder` (`vendor: metamuse`): `METAMUSE_API_URL` (default `https://api.metamuse.ai/v1/user/quota`) using `MetaAuthResolver` (`METAMUSE_API_KEY` / `METAMUSE_TOKEN` env only).
  - `antigravity` (`vendor: antigravity`): reads local Antigravity statusline/quota telemetry without invoking `ai-usagebar` or scraping auth files.
  - `openai-codex` (`vendor: openai`): `OPENAI_CODEX_USAGE_URL` (default `https://chatgpt.com/backend-api/wham/usage`) using `OPENAI_CODEX_ACCESS_TOKEN` / `CODEX_ACCESS_TOKEN` env only.
- `NewDefaultProber` returns a `CompositeProber` backed by `NativeProber` (probing enabled plans in `Registry` concurrently).
- Missing credentials return a structured unavailable error and never fabricate a `0%` reading. `Source` is `"native:<vendor>"`.
- Full `httptest.Server` unit tests for every vendor collector.

### Slice 2 — Remove `ai-usagebar` Dependency Everywhere (`s2`)
- Delete `internal/quota/aiusagebar.go`, `internal/quota/aiusagebar_test.go`, `internal/quota/aiusagebar_collection_test.go`, and `cmd/tokenbadger/aiusagebar_filter_test.go`.
- Remove `AIUsageBarProber` and all `LoadAIUsageBarConfig` / `ai-usagebar` config/binary references across `internal/quota/{probe,probe_debug,plan,plan_health,tracker,continuity}.go`, `internal/derive/antigravity.go`, and `cmd/tokenbadger/{quota,web,doctor}.go`.
- Use `Registry`'s own `plan.Enabled` (`tokenbadger quota plans --enable/--disable`) as the sole enabled-plan list.
- Keep historical `telemetry.jsonl` / `edges.jsonl` rows that carry `"source": "ai-usagebar"` fully readable for backward compatibility.
- Update affected unit tests in `internal/quota/` and `cmd/tokenbadger/`.

### Slice 3 — `binding` Window Semantics (`s3`)
- Add `internal/quota/binding.go` with `SelectBindingWindow(windows []QuotaWindow) (*QuotaWindow, bool)`:
  - Selects the window actually gating the user: highest `UsedPercent` among windows that report a percent (`!NoPercent`); ties broken by longest `WindowMinutes` (e.g. Weekly 7d beats Session 5h when both are 100%), then latest `ResetsAt`.
- Add `BindingWindow *QuotaWindow` (or helper method `Binding()`) to `QuotaSnapshot` and surface it in `tokenbadger quota status` (text + JSON) so Weekly 100% wins over Session 0%.
- Keep `HeadlineWindowRule` / `UsedPercent` intact for edge-tracker series continuity.
- Add thorough unit tests in `internal/quota/binding_test.go`.

### Slice 4 — `tokenbadger quota waybar` Command (`s4`)
- Add `cmd/tokenbadger/quota_waybar.go` implementing `tokenbadger quota waybar`:
  - Flags: `--plan <id|vendor>`, `--format <tmpl>`, `--color-low`, `--color-mid`, `--color-high`, `--color-critical`, `--max-age <dur>` (default `10m`), `--exec-if`, `--web-url <url>`.
  - State-only read from `<durable_dir>/quota_state.json` (never triggers a live network probe per Waybar tick).
  - Supports `{binding_pct}`, `{binding_reset}`, `{binding_label}`, `{plan}`, `{vendor}`, `{balance}`, `{used_usd}` placeholders and Pango color markup + CSS classes (`low` <50, `mid` 50–74, `high` 75–89, `critical` >=90, `stale`).
  - Emits Waybar JSON `{"text": "...", "tooltip": "...", "class": "..."}`; emits `{}` (and exits 1 under `--exec-if`) when the plan is disabled, missing, or failing with no usable state.
- Add unit tests in `cmd/tokenbadger/quota_waybar_test.go`.

### Slice 5 — Stable All-Plans JSON v1 Contract for Sidescope & Web UI URL (`s5`)
- Add `cmd/tokenbadger/quota_export.go` implementing `tokenbadger quota export --json` (state-backed by default, optional `--live`, `--max-age`, `--web-url`) with schema v1:
  - Top-level: `schema_version: 1`, `generated_at` (RFC 3339), `web_url` (default `http://127.0.0.1:8099/#quota`), `plans: [...]`.
  - Per plan: `id`, `vendor`, `display_name`, `plan`, `enabled`, `status` (`ok` | `error` | `unavailable`), `error` (omitempty), `stale` (bool), `fetched_at` (RFC 3339), `binding` (optional), `metrics` (`[{label, percent, value, reset_at, window_secs}]`), `balances` (`[{label, amount, currency, formatted}]`).
- Add unit tests in `cmd/tokenbadger/quota_export_test.go`.
