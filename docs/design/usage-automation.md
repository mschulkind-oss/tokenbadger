---
title: "A reproducible usage report before a persistent ledger"
date: 2026-09-25
status: accepted
stage: BUILT
next: "Graduate to docs/reference/ (or consolidate with docs/reference/request-evidence.md) — BUILT with zero open questions"
tags: [design, usage, automation]
summary: "Read-only Go report (`tokenbadger report`) over local agent logs and fresh provider account observations."
vantage:
  status-chip: true
---

# A reproducible usage report before a persistent ledger

**Status:** 2026-12-07 (verified against `c8ae8db`). MEASURED: Go fixture tests and vet passed in `internal/report/`, `internal/local/`, and `internal/provider/`; live all-source completeness remains unmeasured. Ready to graduate to `docs/reference/`.

> **In short.** A one-shot report can make the whole local corpus and reachable provider accounts visible without first choosing a database or pretending that an estimate is a bill. Coverage and warnings are part of the result, not optional diagnostics.

**Why it matters.** Re-running the inventory by hand misses live files, duplicate records, zeroed counters and provider failures. A later dashboard needs a trustworthy, machine-readable observation before it needs storage.

**The shape.** One Go CLI (`tokenbadger report`) discovers known stores, extracts accounting fields, fetches provider observations on request, deduplicates, then emits one sorted JSON report or a human summary.

**Cost.** Every invocation rescans the corpus unless an explicit `--cache-dir` is supplied; provider history is bounded by provider retention. The persistent SQLite ledger ships separately rather than inside this command.

**Start at [Coverage and identity](#coverage-and-identity)** — it determines what any reported total can mean.

**Needs your ruling:** None.

**Reads with:** [measured QA](../qa/usage-automation.md) (fixture verification and remaining limits), [request evidence](../reference/request-evidence.md) (collector schema 3 and evidence coverage), [effective route cost](../research/effective-route-cost.md) (verified OpenRouter join), [ledger design](./usage-ledger.md) and [SQLite usage ledger](./sqlite-usage-ledger.md) (persistent ledger architecture), [usage ledger v1](../reference/ledger-v1.md) (shipped ledger interface).

---

## Release contract

The read-only report is `tokenbadger report` in the Go CLI (`cmd/tokenbadger/`). It reads current local files on each invocation, defaults to a full historical scan, and performs **no network calls by default**. `--providers` explicitly requests fresh account observations; no saved observation is silently substituted. `--format=json` (default) writes one UTF-8 JSON object to stdout; `--format=text` writes a concise summary. `--out PATH` atomically replaces a user-selected file (mode 0600) instead of stdout; absent means no output file. Optional scoping, cache, and pricing flags (`--since`, `--as-of`, `--repo`, `--agent`, `--cache-dir`, `--revalidate`, `--performance-dir`, `--performance-repo`, `--show-cost`, `--card-version`, `--tag`, `--model`, `--provider`) narrow or price the report on demand without turning `report` into a background service. No other files are created by default. JSON is the dashboard foundation, not a promise of a server API.

Discovery defaults resolve collector roots in precedence order: `TOKENBADGER_COLLECTOR_ROOTS`, then `collector.session_roots` in user config, then the built-in roots (`~`, `/home/agent`, `/ctx`, `/workspace`). Each existing root expands known agent dotdirs (`.claude`, `.codex`, `.pi`, `.gemini`, `.copilot`, `.opencode`), workspace homes (`.yolo/home`, `.yolo/unified-home`, `.pi`), setup homes (`.yolo/setups/<name>/home`), `.dotfiles`, and `code`/`projects`/`workspaces` repository trees. `--home PATH` (repeatable) replaces these defaults with explicit agent-home roots; `--no-default-homes` alone yields an empty local corpus, not an error. Missing default roots are warnings; an explicitly named but missing or unreadable root is a source failure. Only known usage paths beneath those roots are traversed; no recursive sweep of arbitrary files, no symlink traversal, no credential/config files. Host mounts and container jails may show the same records: root path is not request identity. The report covers this machine's visible corpus, not another machine or undiscoverable agent installations.

Supported extractors:

| Source | Grain and values | Not claimed |
| :--- | :--- | :--- |
| Claude `projects` and `claude-projects` JSONL, including subagents | Assistant response, model, UTC time, four reported token fields; dedupe by `message.id` selecting highest output, stable tie break | `cost-state` is not an invoice; bridged input/cache zeros are unavailable when route is identifiable, and ambiguous zeros are flagged rather than certified |
| pi session and nested workflow-session JSONL | Assistant response, provider/model, UTC time, input/output/cache read/cache write; local `cost` is never billed USD | Workflow parent/per-agent aggregate JSON is not additive to sessions; skipped and reported separately |
| Codex rollout JSONL | `token_usage_record.usage` per response, model from preceding turn context; cache input is contained in input, reasoning in output | Cumulative `token_count` and `thread_token_usage` are not additional usage |
| Copilot `session-state` and `copilot-sessions` JSONL | Distinct `(home, session, shutdown timestamp)` segments: model totals and fractional `premium_requests` floats | Premium units are not USD; session-store SQLite is attribution-only and excluded from accounting |
| Antigravity / Gemini | Session-grain brain transcripts (`AntigravitySegments`): per-model step counts, metered-response counts, and token numerics where every metered line in a segment carries the field | Opaque conversation protobufs without token fields keep token sums `null`; unattributed models stay `unknown` rather than guessed |

An unrecognized format, missing required identity/time for a token-bearing record, or an older layout not handled by its extractor stays out of totals and produces a counted warning; it is never coerced into zero. One unfinished trailing JSONL line is skipped and warned as `partial_file` (normal for a live session). Complete malformed lines are counted as parse failures, with no raw line in output. A file that changes while being read contributes only complete records observed in that pass and is marked `partial_file`; this is a snapshot of observations, not a transactional view of all homes. Large lines (over 8 MiB) are rejected and counted, not stored. Empty directories contribute zero observations with explicit coverage.

## Coverage and identity

**Coverage** *(coined here)* is a count of discovered stores/files, successfully read files, rejected records, and response/segment units by agent and root. It is not a percentage of all provider traffic or proof that no logs were lost. Every total carries a count of contributing units and unavailable units for each field; when none contribute, the value is `null`, not zero. Report overall and per-repo/per-agent/per-UTC-day/model summaries; repo is derived from containing jail (`code/name`, `projects/name`, `DOTFILES`) or `HOST`/`LOCAL` for homes without a reliable repository. Never infer repo from `/workspace` alone. Unknown model, provider or regime is labelled `unknown`, not guessed. UTC is the only bucketing timezone; undated records are rejected with warning.

**Response identity** *(coined here)* is the key for counting one upstream response once, not an account credential or a file hash. Within a home Claude uses `message.id`; pi uses `responseId` when present and otherwise `(session header id, message record id)`, namespaced by agent/home; Codex uses `(rollout id, response_id)` and Copilot uses `(home, session id, shutdown timestamp)`; absent required fallback identifiers reject the record. Across mounted views, the same upstream `gen_*` ID joins only if provider/model and UTC time (within one minute) agree; conflicting fields are recorded as `identity_conflict` and kept separate, never silently discarded. Deterministic winner for duplicate observations: prefer complete observed counters over unavailable ones, then largest output for Claude partials, then lexicographically first logical source path. Do not add two observations of the same response. Repeated Copilot stores and Claude layouts are collapsed on their native identities; pi workflow aggregate overlap is avoided by excluding aggregate JSON. Record duplicate and conflict counts, not raw source paths or IDs in the public JSON.

Token arithmetic is source-specific: Codex input includes cached input; pi `totalTokens` includes cache and output; reasoning is within output. Expose component fields plus a derived non-overlapping total only where the source's containment is known. In particular, do not sum `input + cacheRead` for Codex, or add reasoning to output. Claude bridged zeroes, pi missing-price cost zeroes, and Copilot premium units do not become observed dollars. `actual_usd` is nullable for all local response rows; subscription dollars stay null, not `$0` or allocated list-price cost. Shadow-cost rollups are opt-in via `--show-cost` (using a pinned rate card and configured subscription capacity) and stay separate from observed `actual_usd`.

## Fresh provider observations and comparison

With `--providers`, fetch each configured account independently using environment variables only: `KILO_API_KEY`, `OPENROUTER_MANAGEMENT_KEY`, `OPENROUTER_API_KEY`, `DEEPSEEK_API_KEY`. Missing credentials produce `unavailable` warnings; never open a provider env file or read the repository's `.env`. Use HTTPS, a 20-second timeout per HTTP request, one attempt (no retry), verify HTTP status and expected JSON shape before accepting a result. No response bodies or headers are logged. A failed provider leaves other sources usable and its section unavailable, not zero. No Kilo failure should turn the entire CLI into a success-looking zero-spend report.

| Provider | Fresh observation | Comparison allowed |
| :--- | :--- | :--- |
| Kilo | `/api/profile/usage?period=all&viewType=personal` day-level billed total (microdollars → USD), plus balance if reachable | Day-level billed totals only; `total_cache_hit_tokens: 0` is not reliable evidence of zero cache use; no request-level join |
| OpenRouter | Management-key Analytics grouped by UTC day and generation ID (plus separate model/provider and session groupings); `/activity` cross-check where retained. Plain-key `/key` is account balance/context only | Join pi `responseId` to Analytics `generation_id` only when ID, session and model agree; compare native token semantics and billed usage on joined records; day totals include unjoined traffic |
| DeepSeek | `/user/balance` point-in-time balance | No usage/day spend API; one balance is not a bill or daily delta |
| Other providers, including subscription accounts | No supported first-release endpoint | Explicit `unsupported` status, not zero usage |

Analytics pagination/row-limit or disagreement between grouping ID sets or the same closed day's `/activity` totals invalidates the affected OpenRouter comparison (`incomplete_provider_data`); partial provider results may be shown only as such, never as complete billed totals. Provider UTC day still in progress is marked `partial_day` and never passed as reconciled. If Analytics is unavailable, `/activity` can supply day totals but **cannot** provide generation joins or cached-token truth. For Kilo, day comparisons show local **coverage and observed tokens** alongside provider billed USD, not a cost difference: local shadow rates and credential ownership are not proven. For OpenRouter, a matched generation may show local estimate versus billed cost *if* a local estimate exists, explicitly labelled estimate; unmatched account spend remains a residual, never attributed to local repos. Do not join by model/time alone, by Claude message ID without confirmed upstream generation identity, or by a subscription account's model name. A day-level billed amount is never copied to response rows.

The output schema is currently `schema_version: 3` (evolved from `1`) with `as_of`, `generated_at` UTC, `comparison_readiness`, `scope`, `sources` (status and counted failures), `local` (aggregates, coverage, evidence coverage, collection stats, SDK/workflow views, duplicate/conflict counts, and optional `cost` when `--show-cost` is set), `providers` (freshness, status, day totals and safe account fields), `reconciliation` (matched/unmatched counts and reason-coded findings), and `warnings` (stable code, source label, count). No raw transcript snippets, tokens, credentials, raw IDs, absolute home paths, HTTP responses or provider account identifiers appear. Sort arrays by stable labels and UTC dates, write numeric tokens as integers and USD as decimal strings (or null); avoid binary float rounding. A run's timestamp and live data make two live runs different; `--as-of YYYY-MM-DDTHH:MM:SSZ` sets the reporting clock for fixtures/reproducibility, filters out later records and determines which UTC day is partial. With frozen inputs and fixed `--as-of`, byte-for-byte output is deterministic; request order and filesystem traversal order cannot affect it.

A valid invocation that searched default or explicitly named homes but found no readable local stores and no provider data exits `2` after emitting a structured empty report and warning. Any requested/explicit source failure or unavailable provider exits `2` after emitting a partial report; invalid flags or an unwritable output path exit `1` (no partial file). Fully successful invocations exit `0`, including a deliberately empty `--no-default-homes` corpus with no `--home` and no `--providers`. Text mode prints coverage, known token totals with unavailable counts, billed provider days when complete, and a warning summary; it does not print a grand dollar total across regimes.

## Boundaries and what done looks like

`tokenbadger report` itself remains a stateless, on-demand read-only CLI: no daemon, timer installation, credential provisioning, wire-bridge changes, or automatic provider snapshots. External provider snapshot scripts are not trusted CLI inputs, and their key lookup or `/activity`-only OpenRouter surfaces are not silently inherited. Persistent SQLite storage and incremental per-file tailing live separately in `internal/ledger/` (see [the SQLite ledger design](./sqlite-usage-ledger.md) and [usage ledger v1](../reference/ledger-v1.md)); this design does not resolve the remaining open questions in [usage-ledger.md](./usage-ledger.md#13-open-questions).

A completed build can be checked by: a frozen run yielding identical JSON twice; Claude repeated blocks and pi nested sessions counted once; Codex cached input not added twice; unavailable bridged counters and subscription actual dollars printed as null; an absent key and a simulated Kilo HTTP 500 both visible in JSON, text and exit status; an OpenRouter fixture joining one pi generation while preserving the unjoined account remainder; and a partial UTC day never labelled reconciled. Fixture verification and limits are recorded in [measured QA](../qa/usage-automation.md).
