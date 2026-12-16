# Provider Reconciliation Matrix

The **Provider Reconciliation Matrix** is a standardized, reproducible error view that measures how well TokenBadger's independent telemetry and billing sources agree for each provider.

## Source Key

| Code | Source | Description |
| --- | --- | --- |
| `P` | Provider Management / Billing API | Authoritative provider-side usage or billing export (for example, OpenRouter Management API `openrouter_generations.jsonl` or AWS CUR2/CE). |
| `S` | Local Agent Session Transcripts | Offline agent transcript and session stores scanned from disk (`pi`, `codex`, `claude`, Antigravity brain directories). |
| `T` | TokenBadger Live Activity / Ledger | Persistent SQLite `facts` ledger (`ledger.sqlite`) and live activity pipeline. |
| `W` | Yeet Wire Proxy Capture | HTTP/SSE wire-level usage capture emitted by `yeet-tap` (`wire-usage.jsonl` / `wire_events`). |
| `Q` | Quota & Statusline Telemetry | Probed quota snapshots, edge transitions (`quota_telemetry.jsonl`), and AGY statusline captures (`agy-capture/statusline.jsonl`). |

## Asymmetric Error Semantics

Each matrix is intentionally **asymmetric**:

- **Row (`r`)** defines the denominator (`row_total`)—the set of distinct join keys observed by source `r` in the selected window.
- **Column (`c`)** is the comparison target.
- **Diagonal (`r == c`)** is left empty (`—`).
- **Off-diagonal cell `(r, c)`** reports `unmatched (error_pct%)`, where:
  - `unmatched = row_total - |keys(r) ∩ keys(c)|`
  - `error_pct = (unmatched / row_total) * 100`
  - `n/a` indicates that either `r` or `c` is unavailable in the current environment.

Because `row_total(r)` differs from `row_total(c)`, cell `(r, c)` and cell `(c, r)` represent distinct error rates and denominators.

## Time Windows (`overlap` / Good Period vs `all_time`)

- **`overlap` (Good Period)**: Bounded by `[max(min_ts), min(max_ts)]` across all available non-empty sources for the provider, and optionally tightened with `--since`, `--until`, and `--reason`. Using `max(min_ts)` excludes historical records from before a collector or join key was enabled (or after rotation), while `min(max_ts)` excludes the lagging unflushed tail at the end of a stream. Every `overlap` report prints the exact `Good Period:` bounds, the `Why:` provenance explaining which source or flag set each bound, and per-source `excluded` counts (`all_time - overlap`) so exclusions remain transparent without inflating error rates.
- **`all_time`**: Includes every distinct key recorded by each source regardless of start time, rotation, or flush lag.

## Provider Profiles

### Personal Setup

| Provider | Sources | Primary Join Key | Notes |
| --- | --- | --- | --- |
| `openrouter` | `P`, `S`, `T`, `W` | `request_id` | OpenRouter generation ID (`gen-...`) across Management API, local sessions (including `-pi-automode.jsonl` and `.recap-usage.jsonl`), ledger `facts`, and `yeet-tap` wire capture. |
| `antigravity` | `S`, `T`, `Q` | `conversation_id` / `session_day` | Antigravity brain transcripts (`S`), ledger SQLite `antigravity` facts (`T`, from `transcript.jsonl`), and `quota_edges.jsonl` + `agy-capture/statusline.jsonl` (`Q`). Joined by `session_day` (`YYYY-MM-DD` UTC) when `quota_edges.jsonl` is present, else `conversation_id`. Yeet wire capture (`W`) is unavailable because `/home/agent/.local/bin/agy` is a stripped Go binary using Go `crypto/tls` with zero `libssl.so` dependency. |
| `openai-codex` | `S`, `T`, `W`, `Q` | `session_day` | Codex local transcripts, ledger `facts`, wire capture, and Codex quota snapshots grouped by UTC day (`YYYY-MM-DD`). |

### Work Setup

| Provider | Sources | Primary Join Key | Notes |
| --- | --- | --- | --- |
| `claude` | `S`, `T`, `W`, `Q` | `session_id` | Claude Code transcripts, ledger `facts`, wire capture, and Claude quota telemetry. |
| `bedrock` | `P`, `S`, `T`, `W` | `request_id` | AWS CUR2 / Cost Explorer billing export vs local transcripts, ledger `facts`, and wire capture. |
| `github-copilot` | `P`, `S`, `T`, `Q` | `session_day` | GitHub Copilot metered/plan usage vs local transcripts, ledger `facts`, and quota telemetry. |

## Standard Reproduction

Generate the full personal JSON snapshot and print the `overlap` tables without acquiring the SQLite writer lock:

```bash
tokenbadger ledger reconcile --matrix --provider personal --window overlap --format table
tokenbadger ledger reconcile --matrix --provider openrouter --since 2026-12-16T18:11:49Z --reason "post-deploy request_id capture" --format table
tokenbadger ledger reconcile --matrix --provider personal --format json --out reconciliation-matrix.json
```

Each JSON `ProviderMatrix` payload includes `sources`, `good_period` (`start`, `end`, `start_reason`, `end_reason`, `reasons`, `excluded_count`), `all_time`, `overlap`, and a deterministic `digest_sha256` computed over the canonical matrix contents.
