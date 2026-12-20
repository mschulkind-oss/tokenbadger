---
title: LLM Usage Auditability Specification
status: active
version: "1.0"
---

# LLM Usage Auditability Specification (v1)

## 1. Purpose

Any coding-agent harness, orchestrator, worker runner, or automation tool that makes billable Large Language Model (LLM) API calls **must leave complete, durable, on-disk usage records** so an independent auditor can reconstruct 100% of API traffic and spend after the fact from files alone.

This specification is **tool-neutral**. It does not prescribe a specific observability product, database, or proxy. Any consumer — whether a local ledger, a finance script, or a compliance audit — should be able to read a compliant producer's files after a run ends and reconcile them against provider billing or network telemetry without unexplained gaps.

> [!IMPORTANT]
> If a producer suppresses persistence for any class of billable calls (for example, launching read-only or triage workers with `--no-session`, discarding subagent transcripts, or writing logs into ephemeral `/tmp` directories), **post-hoc file-based auditability is impossible**. Completeness is a producer responsibility.

---

## 2. Terms of Art

- **Producer:** Any program that invokes an LLM API directly or spawns child processes that invoke an LLM API (interactive harnesses, headless CLI runners, orchestrators, CI bots, subagent frameworks).
- **Billable invocation:** A single LLM API request/response turn that reaches a provider and consumes or reports tokens, regardless of whether the turn is interactive, headless, read-only, a retry, a sidecar (title/recap/compaction), or a subagent.
- **Usage record:** A durable, structured on-disk record describing one billable invocation's identity, timing, token counts, outcome, and attribution metadata.
- **Canonical record store:** A documented, non-ephemeral filesystem root where a producer writes its session transcripts or usage-only logs.
- **Ephemeral worker:** A short-lived or headless agent process (such as a triage, scout, classifier, judge, or compaction worker) that may not need a full conversational transcript, yet still makes billable LLM API calls.
- **Independent reconciliation:** Comparing a producer's on-disk usage records against an independent source of truth (such as provider billing, cloud metrics, or host wire telemetry) without pooling the streams.

---

## 3. Compliance Requirements

A producer complies with this specification when it satisfies all six requirements (`REQ-1` through `REQ-6`).

### REQ-1: Zero Silent Suppression

Every billable invocation **must** produce a durable usage record.

- Read-only, headless, triage, scout, classifier, judge, title, recap, compaction, and retry calls are **not exempt**.
- Flags that disable conversational transcript persistence (such as `--no-session` or `--no-session-persistence`) **must not** disable usage recording. If a worker omits full transcript storage, it must still emit a minimal content-free usage record ([§4](#4-minimal-usage-only-record-format)).
- Parent orchestrators that spawn child harnesses must either preserve the child's native session persistence or capture and write a usage record for every child API turn.

### REQ-2: Durable, Discoverable On-Disk Locations

Usage records **must** be written to a documented, durable canonical record store:

- **Never** write the sole copy of usage records to `/tmp`, `/dev/shm`, OS temp directories, or temporary git worktrees that are deleted when a lane or task completes.
- **Deterministic layout:** Use a stable, documented directory root (for example, under `$XDG_STATE_HOME/<producer>/`, `$XDG_DATA_HOME/<producer>/`, or `~/.<producer>/sessions/`) with append-only files (JSONL or SQLite).
- **Symlinked roots:** If a sandbox or session wrapper isolates per-launch config directories (such as per-launch agent directories), its session/usage subdirectory must either symlink into a documented durable root or live under a documented glob that auditors can discover deterministically.
- **No silent overwrites:** Retries, restarts, or reused worktree names must append or create uniquely named files — never truncate or overwrite prior usage records.

### REQ-3: Complete Per-Invocation Usage and Identity Fields

Usage records **must** be emitted **per individual API invocation**, never only as a session-end aggregate roll-up. Each record must include:

| Field | Requirement | Notes |
| :--- | :--- | :--- |
| **Timestamp** | Required | UTC completion time with millisecond precision (ISO-8601 UTC or Unix epoch ms). Start time or duration is recommended. |
| **Provider** | Required | Canonical API provider or billing channel identifier (e.g., `anthropic`, `bedrock`, `github-copilot`, `openai`, `openrouter`). |
| **Model** | Required | Exact wire/API model ID sent to or returned by the provider (e.g., `global.openai.gpt-6.2-sol`), not only a local alias (`review`, `scout`). |
| **Token counts** | Required | Exact provider-reported counts: `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens` (split by TTL tier such as 5m/1h when the provider reports them separately), and `reasoning_tokens` when reported separately. Do not estimate when the provider returned exact counts. |
| **Provider request ID** | Required when returned | Upstream `request_id`, `response_id`, `x-amzn-requestid`, or generation ID. This is the primary join key for independent reconciliation. |
| **Outcome & status** | Required | Turn status (`ok`, `error`, `aborted`, `rate_limited`) and HTTP status code when known. Aborted or errored turns that report nonzero tokens must still be recorded. |

### REQ-4: Attribution and Lineage Metadata

Every usage record — or the immutable header of the session file containing it — **must** provide enough content-free context to attribute spend to work:

- **Run identity:** Stable `session_id` or `run_id` unique to the worker execution.
- **Lineage:** `parent_session_id` / `parent_run_id` (and spawning tool/task ID if applicable) whenever a producer spawns a child agent or subagent.
- **Workspace:** Normalized repository or workspace path representing the logical project (not only an ephemeral worktree path that vanishes after cleanup).
- **Producer & role:** Producer/harness name (e.g., `pi`, `claude`, `codex`) and logical role or seat (e.g., `interactive`, `build`, `review`, `triage`, `scout`).

### REQ-5: Content-Free Sufficiency and Privacy

Auditability **must not** depend on storing prompt text, tool inputs/outputs, response bodies, or credentials.

- A producer that chooses not to store full conversational transcripts for privacy, size, or operational reasons remains 100% compliant by emitting content-free usage records ([§4](#4-minimal-usage-only-record-format)).
- Usage records **must never** contain API keys, bearer tokens, cookies, `Authorization` headers, or secret environment variables.

### REQ-6: Crash-Safe Flushing and Retention

- **Turn-level flush:** Each usage record must be written and flushed immediately when the API turn completes — never buffered in memory until graceful process exit. If a worker is killed (`SIGKILL`), times out, or crashes mid-run, every previously completed API turn must already be on disk.
- **Atomic line appends:** JSONL writers should write each complete record as a single newline-terminated JSON object so concurrent readers never observe torn lines.
- **Retention:** Retain usage records for at least one full billing/reconciliation cycle (recommended minimum: **30 days**) before rotation, compression, or deletion.

---

## 4. Minimal Usage-Only Record Format

When a producer already persists full session transcripts that satisfy `REQ-1` through `REQ-6`, no second file is required.

When an ephemeral worker intentionally omits full transcript storage, it **must** append one line per billable invocation to a durable JSONL file (for example, `<canonical-root>/usage-YYYY-MM-DD.jsonl`) containing at least the following content-free fields:

```json
{
  "schema": "llm-usage-v1",
  "at_ms": 1797729660086,
  "duration_ms": 2840,
  "producer": "pi",
  "orchestrator": "tillr",
  "role": "triage",
  "session_id": "0194b7c2-8f1a-7d3e-9a4b-123456789abc",
  "parent_session_id": "0194b7a0-1122-7000-8000-abcdef012345",
  "workspace": "/path/to/repo",
  "provider": "github-copilot",
  "model": "mai-code-2-flash",
  "request_id": "resp_01abc123",
  "http_status": 200,
  "outcome": "ok",
  "usage": {
    "input_tokens": 19231,
    "output_tokens": 240,
    "cache_read_tokens": 61952,
    "cache_write_tokens": 0,
    "reasoning_tokens": 0
  }
}
```

> [!NOTE]
> Token fields must follow the provider's native accounting without double-counting: if a provider reports `cache_read_tokens` separately from uncached `input_tokens`, store them in their respective fields rather than folding or dropping either value.

---

## 5. Common Anti-Patterns and Required Fixes

| Anti-pattern | Why it breaks auditability | Compliant fix |
| :--- | :--- | :--- |
| Passing `--no-session` to `triage`, `scout`, or helper workers | Billable API calls vanish completely from disk; independent wire/billing telemetry shows permanent unexplained spend. | Keep session persistence enabled, or emit minimal usage-only JSONL records ([§4](#4-minimal-usage-only-record-format)) into the canonical record store. |
| Writing transcripts only inside an ephemeral git worktree or `/tmp` | Worktree cleanup or reboot destroys the audit trail before reconciliation runs. | Write records to a durable canonical store outside `/tmp` and outside disposable worktrees, recording the logical `workspace` path in metadata. |
| Emitting only a final session-end summary | Crashed/timed-out runs lose all spend; per-minute billing and provider-rate reconciliation cannot match individual turns. | Emit and flush one record per completed API invocation (`REQ-3`, `REQ-6`). |
| Recording only a logical alias (e.g., `"scout"` or `"fast"`) | Model routing changes over time; aliases cannot be priced or reconciled against provider billing. | Always record the exact wire/API `model` identifier returned or sent (`REQ-3`). |
| Dropping failed/aborted turns with nonzero tokens | Providers bill for generated tokens even on client aborts or mid-stream timeouts. | Record every turn that received token usage, tagged with `outcome: "aborted"` or `"error"` (`REQ-3`). |

---

## 6. Conformance Verification

A producer should verify compliance with two automated checks:

1. **Producer unit/integration test (required):** For every supported execution mode and worker seat (interactive, headless, read-only, triage, scout, judge, subagent, retry, timeout), assert that invoking the worker with a mock LLM endpoint produces a durable, non-empty usage record in a documented canonical root containing all `REQ-3` and `REQ-4` fields — and that no code path passes `--no-session` (or equivalent) without an alternate durable usage sink.
2. **Independent reconciliation check (recommended):** Over a live window containing all active seats, compare the producer's on-disk usage records against an independent stream (provider billing, cloud invocation metrics, or host wire telemetry). A compliant producer achieves **zero unexplained wire-only or billing-only invocations** from its own processes.
