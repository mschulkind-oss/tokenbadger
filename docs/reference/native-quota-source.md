---
title: "Native quota source of truth — collectors, binding windows, Waybar, and Sidescope v1"
status: accepted
stage: CURRENT
verified: 2026-12-07
verified_commit: 2becdab
covers:
  - internal/quota/native_prober.go
  - internal/quota/binding.go
  - internal/quota/probe.go
  - internal/quota/plan.go
  - internal/quota/service.go
  - cmd/tokenbadger/quota.go
  - cmd/tokenbadger/quota_waybar.go
  - cmd/tokenbadger/quota_export.go
  - cmd/tokenbadger/doctor.go
tags: [reference, quota, waybar, sidescope, collectors, yolo, credentials]
summary: "As-built reference for TokenBadger's native quota subsystem: Registry-driven NativeProber across all six tracked vendors using yolo env credentials, per-vendor backoff and bounded HTTP hygiene, SelectBindingWindow projection, state-backed tokenbadger quota waybar, versioned v1 tokenbadger quota export --json for Sidescope, and doctor/systemd alignment."
vantage:
  status-chip: true
---

# Native quota source of truth — collectors, binding windows, Waybar, and Sidescope v1

**Status:** Verified 2026-12-07 against `2becdab`. Covers the native six-vendor quota prober (`internal/quota/native_prober.go`), deterministic binding-window selection (`internal/quota/binding.go`), state-backed Waybar output (`cmd/tokenbadger/quota_waybar.go`), the versioned v1 all-plans JSON export for Sidescope (`cmd/tokenbadger/quota_export.go`), and `doctor`/`quota service install` credential alignment. The legacy `ai-usagebar` binary, `AIUsageBarProber`, and `ai-usagebar/config.toml` collection gate have been removed; historical JSONL rows carrying `"source": "ai-usagebar"` remain readable without migration.

TokenBadger is the single source of truth for LLM quota and usage across CLI, Waybar, Sidescope, and web dashboards (`TOKENBADGER-4-replace-ai-usagebar-quota-source`). `tokenbadger quota watch` is the sole writer of `<durable>/quota_state.json`, while downstream consumers read cached state with zero outbound network calls.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Six-vendor native prober & credential provenance | `internal/quota/native_prober.go`, `internal/quota/probe.go` | `NativeProber`, `NewNativeProber`, `NewNativeProberWithRegistry`, `NewDefaultProberForRegistry`, `ErrUnavailable`, `UnavailableError`, `CredentialProvenance` |
| Binding-window selection | `internal/quota/binding.go` | `SelectBindingWindow`, `(*QuotaSnapshot).Binding` |
| Plan registry & systemd unit generator | `internal/quota/plan.go`, `internal/quota/service.go` | `Registry`, `EnabledPlans`, `GenerateUnitWithOptions` (`--yolo-host` default `true`) |
| State-backed Waybar projection | `cmd/tokenbadger/quota_waybar.go` | `runQuotaWaybar`, `waybarOutput` |
| Versioned v1 all-plans export (Sidescope) | `cmd/tokenbadger/quota_export.go`, `cmd/tokenbadger/quota.go` | `runQuotaExport`, `QuotaExportEnvelope`, `QuotaExportPlan`, `QuotaExportBinding`, `QuotaExportMetric`, `QuotaExportBalance` |
| Credential provenance diagnostics | `cmd/tokenbadger/doctor.go` | `doctor` native vendor checks |

**Reads with:** [`tokenbadger-architecture.md`](tokenbadger-architecture.md) (one-writer lock `D8`, honesty invariants `H1`–`H3`, pull-only [`OQ-ARCH5`](tokenbadger-architecture.md#settled-decisions)), [`yolo-host-capability-probe.md`](yolo-host-capability-probe.md) (unit-generation-time `yolo host --help` `--credentials-only` capability probe and launch-path logging), [`activity-quota-backend.md`](activity-quota-backend.md) (Claude OAuth sampler and read-only `.credentials.json` discovery), [`antigravity-quota-model.md`](antigravity-quota-model.md) (Antigravity pools and tiers), [`rate-limit-capacity.md`](../research/rate-limit-capacity.md) (binding pool semantics), and [`roadmap.md`](../../roadmap.md) (P0 #3 shipped).

---

## Architecture and Standing Invariants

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

- **P1. `quota_config.json` is the sole plan authority.** `Registry.EnabledPlans()` (`tokenbadger quota plans --enable/--disable`) is the only enabled-plan list; no external config file gates collection.
- **P2. Credentials come from `yolo` process environment only (`TOKENBADGER-2`).** Collectors read tokens strictly from process env injected by `yolo host` (`--with-credentials all`, with `--credentials-only` added when advertised by `<yolo> host --help` at unit generation time; see [`yolo-host-capability-probe.md`](yolo-host-capability-probe.md) and `internal/quota/service.go`). Scraping Pi `auth.json`, `.env`, IDE SQLite/protobuf stores, or third-party caches is forbidden. **Superseded 2026-12-14 for vendors that offer a supported helper:** the default way to wire a quota source is a vendor or Yolo helper the service is explicitly granted (`agy usage --json`, `yolo openai-auth token`), never a scraped credential file and never a stale-file fallback; when the helper fails the probe fails visibly. Codex credential files are not read or refreshed (a first attempt that did returned HTTP 401 on the host, where the owner uses Pi only). Tokens stay in memory and never reach logs, errors, or telemetry. **Earlier temporary exception (`YOLO-JAIL-14`):** Anthropic/Claude retains read-only `.credentials.json` discovery (`internal/quota/activity/credentials.go`, owner-only permissions, zero token refresh) until host broker tokens land; `tokenbadger doctor` flags that fallback.
- **P3. One writer, pull-only, zero-network default readers (`D8`, [`OQ-ARCH5`](tokenbadger-architecture.md#settled-decisions)).** `tokenbadger quota watch` holds `quota_recorder.lock` and is the sole writer of `<durable>/quota_state.json` and append-only JSONL logs. `tokenbadger quota waybar` and `tokenbadger quota export --json` (default state-backed mode) fast-path in `cmd/tokenbadger/quota.go` before tracker initialization, reading `<durable>/quota_state.json` with zero network calls and no lock acquisition.
- **P4. Honesty invariants (`H1`–`H3`).** Missing credentials return `*UnavailableError` (wrapping `ErrUnavailable`) and never fabricate `0%` or `$0.00` readings or emit synthetic reset edges. Failed probes do not overwrite `LastSnapshots[plan]`.
- **P5. Content-free bounded HTTP hygiene ([OQ-NQ1](#settled-decisions)).** `newNativeHTTPClient` enforces TLS 1.2+, disables redirects (`http.ErrUseLastResponse`), ignores ambient proxy env (`Proxy: nil`), caps 2xx response bodies at `64 KiB` (`nativeMaxBodyBytes`), discards non-2xx bodies, enforces `10s` per-vendor (`nativePerVendorTimeout`) and `15s` tick (`nativeProbeAllTimeout`) timeouts, and redacts authorization headers before writing `quota_probe_debug.jsonl`.

---

## Native Vendor Collectors (`NativeProber`)

`NewDefaultProber` / `NewDefaultProberForRegistry` returns a `CompositeProber` backed by `NativeProber`, probing `Registry.EnabledPlans()` concurrently with `nativeMaxConcurrency = 6` and returning snapshots in canonical plan-ID order for sequential ingestion under `Tracker.mu`.

| Plan ID (`Vendor`) | Endpoint / Telemetry Source | Credential Env Priority | Source Tag & Extracted Metrics |
| :--- | :--- | :--- | :--- |
| **`anthropic-claude`** (`anthropic`) | `GET https://api.anthropic.com/api/oauth/usage` (`anthropic-beta: oauth-2025-04-20`, shared with `internal/quota/activity/claude.go`) | `ANTHROPIC_OAUTH_TOKEN`, `CLAUDE_OAUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, temporary read-only `.credentials.json` fallback (`YOLO-JAIL-14`) | `native:anthropic` — all windows (`five_hour`, `seven_day`, `seven_day_sonnet`, `seven_day_opus`, etc.) with `WindowMinutes` and `ResetsAt` |
| **`openrouter`** (`openrouter`) | `GET https://openrouter.ai/api/v1/credits` + `GET https://openrouter.ai/api/v1/key` | `OPENROUTER_API_KEY`, `OPENROUTER_MANAGEMENT_KEY` | `native:openrouter` — `BalanceUSD`, `UsedUSD`, `LimitUSD`, `Currency: "USD"` (`NoPercent: true` when no positive limit) |
| **`deepseek`** (`deepseek`) | `GET https://api.deepseek.com/user/balance` | `DEEPSEEK_API_KEY` | `native:deepseek` — `BalanceUSD`, `Currency` (`NoPercent: true`) |
| **`metamuse-coder`** (`metamuse`) | `GET <METAMUSE_API_URL>` (default `https://api.metamuse.ai/v1/user/quota`) | `METAMUSE_API_KEY`, `METAMUSE_TOKEN` via `MetaAuthResolver` | `native:metamuse` — reported windows, `ResetsAt`, `PlanType` |
| **`antigravity`** (`antigravity`) | Live `agy usage --json` run on each probe (`internal/quota/antigravity_usage.go`); no statusline-file fallback, so a missing or failing `agy` fails visibly | None (`agy` signs itself in; never scrapes auth files) | `native:antigravity` — per-pool utilization, `ResetsAt`, `PlanType` |
| **`openai-codex`** (`openai`) | `GET <OPENAI_CODEX_USAGE_URL>` (default `https://chatgpt.com/backend-api/wham/usage`; optional `ChatGPT-Account-Id` from `OPENAI_CODEX_ACCOUNT_ID`) | Yolo's renewable OpenAI subscription grant: the host service runs under `yolo host --credentials-only --with-credentials all,openai-codex` (opt-in: `tokenbadger quota service install --openai-codex-grant`) and each probe runs `yolo openai-auth token` (in-memory token, fixed `wham/usage` endpoint, one re-ask after a 401). An explicit `OPENAI_CODEX_ACCESS_TOKEN` is used only when no grant is present | `native:openai-codex` — primary/secondary rate-limit windows, `ResetsAt`, `PlanType` |

### Concurrency and Per-Vendor Backoff

`NativeProber` maintains in-memory per-vendor `vendorBackoff` state ([OQ-NQ2](#settled-decisions)):
- **Error / `429` backoff:** Honors `Retry-After` if present and longer; otherwise exponential backoff from `60s` (`nativeBaseBackoff`) up to `900s` (`nativeMaxBackoff`, 15m ceiling).
- **Missing credentials:** Backs off immediately to `900s` so unconfigured vendors do not spam diagnostics.
- **Recovery:** Resets to base cadence on the first 2xx after `5xx`/transport errors; steps down after `3` consecutive 2xx responses following `429`.
- **Isolation:** One vendor's timeout, error, or backoff never cancels or delays other vendors on the same tick.

### Systemd Unit & `tokenbadger doctor`

- `tokenbadger quota service install` defaults `--yolo-host` to `true` (`GenerateUnitWithOptions` probes `<yolo> host --help` for `--credentials-only` at unit generation time, logs the chosen launch path, and wraps `ExecStart` with a runtime fallback to direct `exec` when `yolo` is absent from `PATH`; see [`yolo-host-capability-probe.md`](yolo-host-capability-probe.md) and [OQ-NQ4](#settled-decisions)).
- `tokenbadger doctor` calls `(*NativeProber).CredentialProvenance` to report env/`yolo` credential provenance for all six vendors and explicitly warns when Anthropic/Claude falls back to read-only `.credentials.json`.

### Host-owned quota service grants

Host credential policy belongs in a systemd **drop-in** (a separate configuration
file that supplements the generated unit). The installer, reinstall, and host
helper never write or delete this directory. For Codex quota, the host operator
creates `~/.config/systemd/user/tokenbadger.service.d/50-host-grants.conf`:

```ini
[Service]
Environment=TOKENBADGER_YOLO_GRANTS=all,openai-codex
```

Both Yolo launcher paths pass this value as one quoted argument after
`--with-credentials`. The generated unit uses `$$` so systemd leaves the dollar
sign for the shell to expand at service startup. Policy is evaluated when the
service starts, not from the installer's environment.

Precedence:

1. A nonempty `TOKENBADGER_YOLO_GRANTS` in the service environment wins.
   Set it to `all` in the drop-in to explicitly opt out of Codex access.
2. Otherwise the generated default applies. An install with
   `--openai-codex-grant` chooses `all,openai-codex`; an explicit
   `--openai-codex-grant=false` chooses `all`.
3. When that flag is omitted, reinstall preserves the installed unit's explicit
   Codex default, including legacy units with a literal credential list.
   Fresh installs default to `all`, which does not grant Codex access.

An empty environment value falls back to the generated default. Removing the
drop-in can therefore restore a preserved legacy opt-in. To revoke access, use
an explicit `all` policy; the CLI opt-out changes only the generated default and
does not override host policy. With `--yolo-host=false`, no Yolo grant is requested.

Migration on an already opted-in host: install a binary supporting this contract,
create the drop-in above, regenerate the unit with `tokenbadger quota service
install`, then run `systemctl --user daemon-reload` and restart the service.
Coordinate the restart with the host operator: installation can restart the
service. Confirm the effective unit with `systemctl --user cat tokenbadger.service`
and check fresh `quota status`, `quota export --json`, and Waybar readings.
The helper resolves the default against the destination host's installed unit,
rather than copying a jail-generated unit over it. No host deployment is implied
by these instructions.

---

## Binding-Window Semantics (`SelectBindingWindow`)

Multi-window subscriptions separate edge-tracking continuity from user-facing gating:

- **Pinned headline window (existing):** `Tracker.Tick()` pins `(HeadlineWindowLabel, WindowMinutes)` via `pinHeadlineWindow` so `quota_edges.jsonl` deltas never cross pools.
- **Binding window (`internal/quota/binding.go`):** Pure read-time projection `SelectBindingWindow(windows []QuotaWindow) (*QuotaWindow, bool)` (also exposed via `(*QuotaSnapshot).Binding()`) selects the window closest to throttling the user right now without mutating `UsedPercent` or `quota_edges.jsonl`:
  1. Filter out windows with `NoPercent == true`; return `(nil, false)` if empty.
  2. Pick highest `UsedPercent`.
  3. Tie-break 1 (`|a - b| <= 1e-9`): longest positive `WindowMinutes` (`0` sorts after positive durations, so Weekly `10080m` beats Session `300m` at `100%`).
  4. Tie-break 2: latest non-nil `ResetsAt`.
  5. Tie-break 3 ([OQ-NQ3](#settled-decisions)): lexicographically smallest `Label`.

---

## Downstream Read Projections

### `tokenbadger quota waybar` (`cmd/tokenbadger/quota_waybar.go`)

State-only Waybar `custom/*` module formatter emitting `{"text": "...", "tooltip": "...", "class": "..."}`:

- **Flags & defaults:** `--plan <id|vendor>`, `--format <tmpl>` (default `{vendor}: {binding_pct}` for window plans or `{vendor}: {balance}` for balance-only plans), `--color-low` (`#a6e3a1`), `--color-mid` (`#f9e2af`), `--color-high` (`#fab387`), `--color-critical` (`#f38ba8`), `--max-age` (`10m`), `--exec-if` (exit `1` when no usable reading exists), `--web-url` (`http://127.0.0.1:8099/#quota`).
- **Placeholders:** `{binding_pct}`, `{binding_reset}` (recomputed relative to `now`), `{binding_label}`, `{plan}`, `{vendor}`, `{balance}`, `{used_usd}`.
- **CSS classes & Pango markup:** `low` (`< 50%`), `mid` (`50–74%`), `high` (`75–89%`), `critical` (`>= 90%`), with ` stale` appended when reading age exceeds `--max-age`.
- **Graceful hide:** When `quota_state.json` is missing/unreadable or the target plan is disabled, missing, or has no usable reading, emits `{}` and exits `0` (or exits `1` under `--exec-if`).

### `tokenbadger quota export --json` (`cmd/tokenbadger/quota_export.go`)

Versioned all-plans JSON v1 contract for Sidescope (`SIDESCOPE-1-use-tokenbadger-not-ai-usagebar`):

- **Flags & defaults:** `--json` (default `true`), `--live` (default `false`; reads `quota_state.json` unless set), `--max-age` (`10m`), `--web-url` (`http://127.0.0.1:8099/#quota`), `--include-disabled` (default `false`).
- **Top-level envelope (`QuotaExportEnvelope`):** `schema_version: 1`, `generated_at` (RFC 3339), `web_url`, `plans` (sorted by canonical `id` ascending; [OQ-NQ3](#settled-decisions)).
- **Per-plan entry (`QuotaExportPlan`):** `id`, `vendor`, `display_name`, `plan`, `enabled`, `status` (`"ok"` | `"error"` | `"unavailable"`), `error` (`omitempty`), `stale` (`bool`), `fetched_at` (RFC 3339, `omitempty`), `binding` (`{label, percent, reset_at?, window_secs}`, `omitempty`), `metrics` (`[{label, percent?, value, reset_at?, window_secs}]`), `balances` (`[{label, amount, currency, formatted}]`).
- **Degenerate state:** When `quota_state.json` is missing in cached mode, exits `0` and emits every target plan with `status: "unavailable"`, `stale: true`, and empty `metrics`/`balances`.
- **Compatibility:** Additive fields may be added within `schema_version: 1`; breaking renames or removals require incrementing `schema_version`.

---

## Historical Data Compatibility

Historical `quota_telemetry.jsonl`, `quota_edges.jsonl`, and `plan_eras.jsonl` rows carrying `"source": "ai-usagebar"` and legacy plan aliases (`internal/quota/plan_identity.go`) remain readable without migration. Existing `quota_state.json` entries transition to `"native:<vendor>"` on the first native tick.

---

## Settled Decisions

Core mandate (`TOKENBADGER-4-replace-ai-usagebar-quota-source`) and the five-slice API surface were settled by the owner in `3826da5`. The four rows below record the supplementary engineering decisions settled during design and verified in the shipped code.

| ID | Decision | Date | Where built |
| :--- | :--- | :--- | :--- |
| OQ-NQ1 | Uniform HTTP hygiene across all native collectors: TLS 1.2+, no redirects (`http.ErrUseLastResponse`), `64 KiB` 2xx cap, non-2xx discard, `10s`/`15s` timeouts, auth header redaction, and shared Claude fetcher logic. *(Designer decision, overturnable by owner.)* | 2026-12-07 | `internal/quota/native_prober.go` |
| OQ-NQ2 | In-memory per-vendor backoff (`Retry-After` or exponential `60s`–`900s`, immediate `900s` on missing credentials, reset on 2xx after `5xx`/transport or step-down after `3` consecutive 2xx after `429`), bounded concurrency `6`, canonical-order ingestion under `Tracker.mu`. *(Designer decision, overturnable by owner.)* | 2026-12-07 | `internal/quota/native_prober.go` |
| OQ-NQ3 | Lexicographical `Label` ascending as final tie-breaker in `SelectBindingWindow` (with `1e-9` float tolerance and `0` sorting after positive `WindowMinutes`) and canonical `id` ascending sort on `quota export --json` `plans`. *(Designer decision, overturnable by owner.)* | 2026-12-07 | `internal/quota/binding.go`, `cmd/tokenbadger/quota_export.go` |
| OQ-NQ4 | Default `--yolo-host` to `true` in `tokenbadger quota service install` and report per-vendor env/`yolo` credential provenance for all six vendors in `tokenbadger doctor`. *(Designer decision, overturnable by owner.)* | 2026-12-07 | `internal/quota/service.go`, `cmd/tokenbadger/quota.go`, `cmd/tokenbadger/doctor.go` |
