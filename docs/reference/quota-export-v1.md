---
title: "Quota export v1: CLI JSON reference"
date: 2026-12-10
status: accepted
stage: CURRENT
tags: [interface, quota, json]
summary: "Wire contract for `tokenbadger quota export --json` (schema v1), including field presence rules, empty-array guarantees, all six built-in vendor IDs, and golden fixtures."
---

# Quota export v1: CLI JSON reference

**Status:** Written 2026-12-10 against `cmd/tokenbadger/quota_export.go` and
`internal/quota/plan.go`. Golden fixtures in
[`quota-export-v1-fixtures/`](quota-export-v1-fixtures/README.md) are verified
byte-for-byte by `TestQuotaExportGoldenFixtures` in
`cmd/tokenbadger/quota_export_golden_test.go`.

`tokenbadger quota export --json` is the stable, machine-readable v1 contract
for reading quota utilization and prepaid balances across all tracked LLM
plans. Consumers such as Sidescope and Waybar read this single JSON document
rather than scraping vendor CLIs or internal state files.

## Command and flags

```sh
tokenbadger quota export [--json] [--live] [--max-age 10m] [--web-url URL] [--include-disabled]
```

- `--json` (default `true`): emits indented UTF-8 JSON to stdout.
- `--live` (default `false`): probes configured vendors directly via
  `NativeProber` instead of reading cached readings from `quota_state.json`.
- `--max-age` (default `10m`): age threshold above which a cached `"ok"` plan
  is marked `"stale": true`.
- `--web-url` (default `"http://127.0.0.1:8099/#quota"`): copied verbatim into
  the top-level `web_url` field.
- `--include-disabled` (default `false`): includes disabled plans from
  `quota_config.json` in `plans` (`"enabled": false`).

Exit code is `0` on success (including when individual plans are
`"unavailable"` or `"error"`, or when `quota_state.json` does not exist yet)
and `1` on flag/registry/JSON-parse failure.

## Top-level envelope (`QuotaExportEnvelope`)

| Field | JSON type | Presence | Notes |
| --- | --- | --- | --- |
| `schema_version` | integer | always | Always `1` for v1. |
| `generated_at` | string | always | UTC RFC 3339 timestamp (`YYYY-MM-DDTHH:MM:SSZ`). |
| `web_url` | string | always | Value of `--web-url` (default `"http://127.0.0.1:8099/#quota"`). |
| `plans` | array of `QuotaExportPlan` | always | Sorted lexicographically by `id`. Never `null`; empty list serializes as `[]`. |

## Plan entry (`QuotaExportPlan`)

| Field | JSON type | Presence | Notes |
| --- | --- | --- | --- |
| `id` | string | always | Canonical plan identifier (see [Built-in plans and vendor IDs](#built-in-plans-and-vendor-ids)). |
| `vendor` | string | always | Vendor slug (distinct from `id` for `anthropic-claude`, `metamuse-coder`, and `openai-codex`). |
| `display_name` | string | always | Human-readable plan name from `quota_config.json`. |
| `plan` | string | always | Plan tier (`"pro"`, `"agy"`, `"credits"`, `"prepaid"`, `"mimo-coder"`, or live tier override). Never omitted or `null`; `""` only if unset in both config and snapshot. |
| `enabled` | boolean | always | Whether the plan is enabled in `quota_config.json`. |
| `status` | string | always | One of `"ok"`, `"unavailable"`, or `"error"`. |
| `error` | string | omitted when empty | Present only when `status` is `"unavailable"` or `"error"`. Never `null` or `""`. |
| `stale` | boolean | always | `true` for all `"unavailable"` and `"error"` entries, and for cached `"ok"` entries older than `--max-age` (or missing a timestamp). `false` for fresh `"ok"` entries and `--live` `"ok"` entries. |
| `fetched_at` | string | omitted when absent | UTC RFC 3339 timestamp of the underlying snapshot. Omitted (never `null` or `""`) when no snapshot timestamp exists (e.g., `"unavailable"`). May be present on `"error"` if the cached failure snapshot had a timestamp. |
| `binding` | `QuotaExportBinding` object | omitted when absent | Highest-utilization window selected by `quota.SelectBindingWindow`. Omitted (never `null`) for balance-only plans (OpenRouter, DeepSeek) and for `"unavailable"` / `"error"` entries. |
| `metrics` | array of `QuotaExportMetric` | always | Always a JSON array (`[]` when empty — never `null`, never omitted). |
| `balances` | array of `QuotaExportBalance` | always | Always a JSON array (`[]` when empty — never `null`, never omitted). |

## Binding window (`QuotaExportBinding`)

| Field | JSON type | Presence | Notes |
| --- | --- | --- | --- |
| `label` | string | always | Formatted window label (e.g., `"Session (5h)"`, `"Weekly (7d)"`). |
| `percent` | number (`float64`) | always | Utilization percentage as a JSON number (e.g., `42.5` or `12`, never a string). |
| `reset_at` | string | omitted when absent | UTC RFC 3339 reset timestamp. Omitted (never `null` or `""`) when the vendor does not report a reset time. |
| `window_secs` | integer | always | Window duration in seconds (`WindowMinutes * 60`; `0` if unknown). |

## Metric entry (`QuotaExportMetric`)

Other windows flagged `NoPercent` are omitted from `metrics`. A window flagged `Disabled` (a limit the plan has that does not currently apply, such as Gemini's 5-hour limit while its weekly limit is exhausted) is kept, so the set of bars never shifts with the cycle: it carries `state: "disabled"`, `value: "disabled"`, and no `percent` or `reset_at`.

| Field | JSON type | Presence | Notes |
| --- | --- | --- | --- |
| `label` | string | always | Formatted window label (e.g., `"Session (5h)"`, `"Weekly (7d)"`, `"Daily (24h)"`). |
| `percent` | number (`float64`) | omitted when `state` is `"disabled"` | Utilization percentage as a JSON number (`float64`). |
| `state` | string | omitted for a normal reading | `"disabled"` when the limit does not currently apply. Consumers should draw the bar as disabled, not as 0% or 100%. |
| `value` | string | always | Human-formatted percentage string (`fmt.Sprintf("%.1f%%", percent)`, e.g., `"42.5%"`), or `"disabled"`. |
| `reset_at` | string | omitted when absent | UTC RFC 3339 reset timestamp; omitted (never `null` or `""`) if absent. |
| `window_secs` | integer | always | Window duration in seconds (`0` if unknown). |

## Balance entry (`QuotaExportBalance`)

Emitted in fixed order when present on the snapshot: `"Balance"`, `"Used"`, `"Limit"`.

| Field | JSON type | Presence | Notes |
| --- | --- | --- | --- |
| `label` | string | always | `"Balance"`, `"Used"`, or `"Limit"`. |
| `amount` | number (`float64`) | always | Numeric monetary amount (e.g., `18.42`). |
| `currency` | string | always | ISO currency code (defaults to `"USD"` when blank on snapshot). |
| `formatted` | string | always | Display string (e.g., `"$18.42"`, `"€10.00"`, `"£5.00"`, `"¥25.00"`, or `"12.34 CAD"`). |

## Built-in plans and vendor IDs

`plans` is sorted lexicographically by `id`. The six built-in plans in
`quota.DefaultPlans()` (`internal/quota/plan.go`) have these exact `id`,
`vendor`, and default `plan` values:

| `id` | `vendor` | Default `plan` | Shape when `status == "ok"` |
| --- | --- | --- | --- |
| `anthropic-claude` | `anthropic` | `pro` | `binding` + `metrics`, `balances: []` |
| `antigravity` | `antigravity` | `agy` | `binding` + `metrics`, `balances: []` |
| `deepseek` | `deepseek` | `prepaid` | `balances`, `metrics: []`, `binding` omitted |
| `metamuse-coder` | `metamuse` | `mimo-coder` | `binding` + `metrics`, `balances: []` |
| `openai-codex` | `openai` | `pro` | `binding` + `metrics`, `balances: []` |
| `openrouter` | `openrouter` | `credits` | `balances`, `metrics: []`, `binding` omitted |

## Golden fixtures

See [`docs/reference/quota-export-v1-fixtures/README.md`](quota-export-v1-fixtures/README.md)
for the checked-in golden outputs:

- `all-vendors-ok.json` — all six built-in plans in `status: "ok"` (windowed
  and balance-only shapes, integer and fractional `percent`, present and absent
  `reset_at`).
- `mixed-states.json` — fresh `"ok"`, stale `"ok"`, `"error"` (with `error` and
  `fetched_at`), and `"unavailable"` (including a disabled plan via
  `--include-disabled`).
- `missing-state.json` — behavior when `quota_state.json` does not exist yet.
