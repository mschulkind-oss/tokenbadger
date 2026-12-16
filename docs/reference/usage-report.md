---
title: "Read-only usage report (tokenbadger report)"
date: 2026-12-07
status: accepted
stage: CURRENT
tags: [reference, usage, report]
summary: "Reference for tokenbadger report: local agent store discovery, extractors, response identity, fresh provider observations, output schema v3, and exit codes."
vantage:
  status-chip: true
---

# Read-only usage report (`tokenbadger report`)

`tokenbadger report` is a stateless, read-only Go CLI (`cmd/tokenbadger/main.go`, `internal/local/`, `internal/provider/`, `internal/report/`) that scans local agent stores and optionally fetches fresh provider account observations, then emits one sorted JSON report or a concise text summary. Coverage and warnings are part of the output, not optional diagnostics.

**Related docs:** [measured QA](../qa/usage-automation.md) (fixture verification and known limits), [request evidence](./request-evidence.md) (collector schema 3 and SDK evidence coverage), [usage ledger v1](./ledger-v1.md) (persistent SQLite ledger interface), [effective route cost](../research/effective-route-cost.md) (OpenRouter generation join), [usage ledger reference](./usage-ledger.md), and [SQLite usage ledger](./sqlite-usage-ledger.md).

---

## CLI contract

- **Invocation:** `tokenbadger report` reads current local files on each run, defaults to a full historical scan, and performs **no network calls by default**.
- **Provider fetch:** `--providers` explicitly requests fresh account observations; no saved observation is silently substituted.
- **Output format:** `--format=json` (default) writes one UTF-8 JSON object to stdout; `--format=text` writes a concise summary.
- **Output file:** `--out PATH` atomically replaces a user-selected file (mode `0600`) instead of stdout; when omitted, no output file is written.
- **Scoping, cache, and opt-in pricing flags:** `--home PATH` (repeatable), `--no-default-homes`, `--since`, `--as-of`, `--repo`, `--agent`, `--cache-dir`, `--revalidate`, `--performance-dir`, `--performance-repo`, `--show-cost`, `--card-version`, `--tag`, `--model`, `--provider`. No other files are created by default.

### Exit codes

| Exit code | Meaning |
| :-: | :--- |
| `0` | Fully successful run, including a deliberately empty `--no-default-homes` scope with no `--home` and no `--providers`. |
| `1` | Invalid flags or an unwritable output path (no partial output file is written). |
| `2` | Partial or empty searched scope: any requested/explicit source failure, unavailable provider, or a searched default/explicit scope that found no readable local stores and no provider data (emits a structured partial or empty report with warnings). |

---

## Discovery roots

Default discovery resolves collector roots (`internal/config/config.go`, `internal/local/local.go`) in precedence order:

1. `TOKENBADGER_COLLECTOR_ROOTS` (path-list environment variable)
2. `collector.session_roots` in user configuration
3. Built-in defaults: `~`, `/home/agent`, `/ctx`, `/workspace`

Each existing root expands known agent dotdirs (`.claude`, `.codex`, `.pi`, `.gemini`, `.copilot`, `.opencode`), workspace homes (`.yolo/home`, `.yolo/unified-home`, `.pi`), setup homes (`.yolo/setups/<name>/home`), `.dotfiles`, and `code`/`projects`/`workspaces` repository trees.

- `--home PATH` (repeatable) replaces defaults with explicit agent-home roots.
- `--no-default-homes` alone yields an empty local corpus rather than an error.
- Missing default roots emit warnings; an explicitly named but missing or unreadable root is a source failure.
- Only known usage paths beneath those roots are traversed: no recursive sweep of arbitrary files, no symlink traversal, and no credential or config files are read.
- Host mounts and container jails may expose the same files; root path is not request identity.

---

## Supported extractors

| Source | Grain and extracted values | Not claimed |
| :--- | :--- | :--- |
| Claude `projects` and `claude-projects` JSONL (including subagents) | Assistant response, model, UTC time, four reported token fields; deduplicated by `message.id` selecting highest output with a stable tie break | `cost-state` is not an invoice; bridged input/cache zeroes are marked unavailable when the route is identifiable, and ambiguous zeroes are flagged rather than certified |
| pi session and nested workflow-session JSONL | Assistant response, provider/model, UTC time, input/output/cache read/cache write; local `cost` is never billed USD | Workflow parent/per-agent aggregate JSON is not additive to sessions; skipped and reported separately |
| Codex rollout JSONL | `token_usage_record.usage` per response, model from preceding turn context; cache input is contained in input, reasoning in output | Cumulative `token_count` and `thread_token_usage` are not additional usage |
| Copilot `session-state` and `copilot-sessions` JSONL | Distinct `(home, session, shutdown timestamp)` segments: model totals and fractional `premium_requests` floats | Premium units are not USD; session-store SQLite is attribution-only and excluded from accounting |
| Antigravity / Gemini | Session-grain brain transcripts (`AntigravitySegments`): per-model step counts, metered-response counts, and token numerics where every metered line in a segment carries the field | Opaque conversation protobufs without token fields keep token sums `null`; unattributed models stay `unknown` rather than guessed |

Unrecognized formats, records missing required identity/time, and unsupported older layouts stay out of totals and increment a counted warning; they are never coerced to zero. One unfinished trailing JSONL line is skipped and warned as `partial_file` (normal for a live session). Complete malformed lines are counted as parse failures with no raw line in output. Files changing during a pass contribute only complete records observed in that pass and are marked `partial_file`. Lines over 8 MiB are rejected and counted, not stored. Empty directories contribute zero observations with explicit coverage.

---

## Coverage, response identity, and token arithmetic

**Coverage** reports discovered roots, readable versus failed stores, files scanned versus rejected, response units counted, and first/last UTC timestamps per agent/root. Coverage shows what was readable, never proof of complete account usage.

**Response identity** is the key for counting one upstream response once (not an account credential or file hash):

- **Within a home:** Claude uses `message.id`; pi uses `responseId` when present and otherwise `(session header id, message record id)` namespaced by agent/home; Codex uses `(rollout id, response_id)`; Copilot uses `(home, session id, shutdown timestamp)`. Absent required fallback identifiers reject the record.
- **Across mounted views:** The same upstream `gen_*` ID joins only when provider/model and UTC time (within one minute) agree. Conflicting fields are recorded as `identity_conflict` and kept separate, never silently discarded.
- **Deterministic winner:** Prefer complete observed counters over unavailable ones, then largest output for Claude partials, then lexicographically first logical source path. Duplicate and conflict counts are recorded without exposing raw source paths or IDs in the public JSON.

**Token arithmetic** is source-specific:

- Codex `input` includes cached input; do not sum `input + cache_read`.
- pi `totalTokens` includes cache and output; reasoning is contained within output — do not add reasoning to output.
- Component fields and derived non-overlapping totals are exposed only where the source's containment is known.
- Claude bridged zeroes, pi missing-price cost zeroes, and Copilot premium units never become observed dollars.
- `actual_usd` is nullable for all local response rows; subscription dollars stay `null`, never `$0` or allocated list-price cost. When present, `actual_usd_source` records the field used: `provider_raw_cost` (preferred), `usage_cost_total`, or `usage_cost`.
- Shadow-cost rollups are opt-in via `--show-cost` (using a pinned rate card and configured subscription capacity) and remain separate from observed `actual_usd`.

---

## Fresh provider observations and reconciliation

With `--providers`, `internal/provider/` fetches each configured account independently using environment variables only (`KILO_API_KEY`, `OPENROUTER_MANAGEMENT_KEY` or `OPENROUTER_API_KEY`, `DEEPSEEK_API_KEY`), never reading credential files on disk and never copying credentials into reports or error messages. HTTP failures, timeouts, rate limits, malformed payloads, and missing keys are recorded per provider as warnings and non-ok status; an unavailable provider never produces `$0` spend.

| Provider | Fresh observation | Joined to local? | Not claimed |
| :--- | :--- | :--- | :--- |
| Kilo (`KILO_API_KEY`) | Daily `/api/profile/usage-history` and `/api/profile/balance` | Account day totals compared to local coverage only | No response join; balance is not spend |
| OpenRouter (`OPENROUTER_MANAGEMENT_KEY`) | `/api/v1/credits`, `/api/v1/activity`, and `analytics/meta` + `analytics/query` when available | Verified pi `gen_*` response/session/model matches only; raw matching keys stay in memory | No attribution of unmatched spend; Analytics is not claimed complete if truncated or mismatched with `/activity` |
| OpenRouter (`OPENROUTER_API_KEY`, plain key) | `/api/v1/key` lifetime key usage/remaining only | None | Not account activity or daily spend |
| DeepSeek (`DEEPSEEK_API_KEY`) | `/user/balance` only | None | Not usage history or spend |

- Analytics pagination/row-limit truncation or disagreement between grouping ID sets or the same closed day's `/activity` totals invalidates the affected OpenRouter comparison (`incomplete_provider_data`).
- A provider UTC day still in progress is marked `partial_day` and never labelled reconciled.
- If Analytics is unavailable, `/activity` supplies day totals but cannot provide generation joins or cached-token truth.
- For Kilo, day comparisons pair local coverage and observed tokens alongside provider billed USD, not a cost difference.
- For OpenRouter, a matched generation may show local estimate versus billed cost when a local estimate exists (explicitly labelled as an estimate); unmatched account spend remains an account-level residual, never attributed to local repos.
- Day-level billed amounts are never copied onto response rows, and joins never rely on model/time alone, unconfirmed Claude message IDs, or subscription model names.

---

## Output schema (`schema_version: 3`) and determinism

The JSON output (`internal/report/report.go`) emits `schema_version: 3` with top-level sections:

- `as_of`, `generated_at` (UTC), `comparison_readiness`, `scope`
- `sources`: status and counted failures
- `local`: aggregates, coverage, `evidence_coverage`, `collection` stats, `sdk_observations` / `sdk_request_summaries`, `workflow_agents`, duplicate/conflict counts, and optional `cost` when `--show-cost` is set
- `providers`: freshness, status, day totals, and safe account fields
- `reconciliation`: matched/unmatched counts and reason-coded findings
- `warnings`: stable `code`, `source` label, and `count`

Privacy and formatting invariants:

- No raw transcript snippets, prompt/response bodies, credentials, raw IDs, absolute home paths, HTTP responses, or provider account identifiers appear in output.
- Arrays are sorted by stable labels and UTC dates; numeric tokens are integers (except fractional Copilot `premium_requests` floats) and USD values are decimal strings or `null`.
- `--as-of YYYY-MM-DDTHH:MM:SSZ` fixes the reporting clock, filters out later records, and determines which UTC day is partial. With frozen inputs and a fixed `--as-of`, output is byte-for-byte deterministic regardless of filesystem traversal order.
- Text mode (`--format=text`) prints coverage, known token totals with unavailable counts, billed provider days when complete, and a warning summary; it never prints a grand dollar total across billing regimes.

---

## Scope boundaries

`tokenbadger report` is a stateless, on-demand read-only CLI: no daemon, timer installation, credential provisioning, wire-bridge changes, or automatic provider snapshots. External provider snapshot scripts are not trusted CLI inputs, and their key lookup or `/activity`-only OpenRouter surfaces are not inherited. Persistent SQLite storage and incremental per-file tailing live separately in `internal/ledger/` (see [usage ledger v1](./ledger-v1.md) and [SQLite usage ledger](./sqlite-usage-ledger.md)).
