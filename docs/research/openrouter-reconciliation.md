---
title: "OpenRouter three-stream reconciliation"
date: 2026-12-15
status: in-review
tags: [openrouter, accounting, reconciliation]
summary: "Provider analytics and Pi generations share exact IDs for most requests; all 200 provider-only rows are attributed (51/52 probe sessions log-confirmed, 1 inferred: 97 headless smoke probes, 99 pi-automode classifier side-channel calls, 4 session-recap auxiliary calls) alongside three provider-billed zero-usage aborts; historical backfill preview is complete at 335,723 rows/$372.971 and the timeout/resume and classification fixes are merged to main but not yet deployed."
---

# OpenRouter three-stream reconciliation

Fixed UTC window: 2026-12-14T00:00Z through 2026-12-15T18:00Z. Provider evidence is OpenRouter management analytics queried read-only on December 15; local evidence is mounted Pi session metadata and the frozen 19-file transport snapshot. No paid inference was made and no raw IDs, prompts or credentials are reproduced here.

## Provider canonical totals

Three separate analytics queries used the same generation IDs grouped by model, provider and session. Each returned the same 1,677 unique IDs with no conflicts; summing all dimensions without canonicalizing them would overcount by 3×.

| Release | Generations | Prompt tokens | Cached tokens | Completion tokens | Cost USD |
|---|---:|---:|---:|---:|---:|
| 1017 | 248 | 13,019,882 | 12,262,912 | 60,297 | 0.123426 |
| 1214 | 1,429 | 110,145,505 | 104,640,504 | 1,049,725 | 1.286738 |
| **Total** | **1,677** | **123,165,387** | **116,903,416** | **1,110,022** | **1.410164** |

Prompt plus completion equals total tokens for every canonical row, and the two day totals reconcile to the provider queries.

## Session match

Exact `responseId` matching against deduplicated Pi session records gives **1,477 exact ID matches**: 1,472 inside the query window and five created slightly after 18:00 whose provider rows were visible at query time. Successful matched calls agree exactly: 1,474/1,477 cost within $0.000001, prompt/completion/total exact on 1,474/1,477, cached exact on 1,476/1,477, and session headers agree for every matched row.

The three differences are all **provider-billed aborts with zero local usage**, not token-count or price drift on successful calls. All three are `stopReason=aborted`, error-bearing `code/tillr` subagent-session messages at 2026-12-15T17:32:56Z with zero local input/output/cache/cost. Provider analytics billed them $0.009026 total: one DeepInfra call ($0.001340; 157,647 prompt, 157,440 cached, 2,915 completion) and two Inferact calls ($0.005231 and $0.002455; 91,059 prompt, 1,747 completion on the first). One abort matches a retained transport attempt with HTTP 200, a response handle, aborted outcome, unavailable raw usage and `cost.absentReason=error_or_aborted`. These rows must remain visible as provider-billed work missing from local usage, not be forced into token equality.

**200 provider-only generations** remain, totaling 1,881,897 tokens and $0.061028: 173 belong to 1017, 27 to 1214. None matches a scanned local session header, transport handle or local session. They carry 54 distinct session identifiers: one `pi-`-prefixed 44-character session (the locally derived `pi-automode-<hash>` side-channel label) accounts for 99 Dec 14 generations, four use literal `none`, and 52 UUID-shaped sessions cover 97 Dec 15 generations. Their provider mix spans 15 endpoints, led by Particle AI 105, Relace 34 and Inferact 12.

A follow-up metadata pass (aggregate evidence only, no raw IDs) resolved both halves:

- **97 generations (52 UUIDv7 sessions, Dec 15, $0.031149, 921,702 tokens) are prior local headless Pi smoke/probe runs.** 51 of the 52 session IDs match local Pi perf logs under the unified home's `agent/logs`, all one-shot `mode=json` processes in a 07:35–08:08 UTC wave on Dec 15; most loaded debug smoke extensions since removed. Their session-creation timestamps line up with the probe wave and prompt tokens cluster tightly around a fixed probe shape. None left a session transcript, consistent with ephemeral headless runs. **1 session is unlogged** (no perf log) but its timing, provider, model and token shape fit the same probe window; it cannot be proven from a log. These rows are **attributed to prior local smoke probes**, not another client.
- **103 generations (99 under one `pi-`-prefixed 44-character session, 4 with literal `none`; Dec 14, $0.029879, 960,195 tokens) are local side-channel calls made by one already-local Pi session** (`--home-matt-sysadmin--`, started 2026-12-13T23:35:07Z), not another client or machine and not ordinary assistant turns. These are auxiliary/side-channel uses on behalf of that session and are distinct from its matched main-turn responses:
  - **99 `pi-automode` classifier calls.** The 44-character ID is `pi-automode-<32 hex>` from the extension's `sha256(source)` cache-session derivation; hashing local candidates matched exactly that sysadmin session's ID. Its `-pi-automode.jsonl` holds 99 classifier attempt messages in 2026-12-14T00:00–04:00Z on the same model/provider, matching the provider cohort exactly on aggregate tokens (943,788 prompt, 498,688 cached, 13,666 completion) and cost ($0.029549564), with 98/99 exact per-row second/token/cost tuples and one row offset by one second across the request-start boundary. They appeared provider-only because the extension derives its own attribution session rather than the parent session UUID.
  - **4 `pi-session-recap` auxiliary calls.** The same session's `.recap-usage.jsonl` holds 4 settled `recap_auxiliary` receipts matching the four literal-`none` rows exactly on timestamp, prompt/completion tokens (2,431/310 total), and cost ($0.000329740). They appeared with null session ID because `generateRecap()` streams without an OpenRouter session attribution header; local receipt accounting records the owning session. These are idle/away recap side calls, not sessionless human turns.

With both cohorts resolved, **all 200 provider-only rows are attributed (51/52 probe sessions log-confirmed; 1 inferred) and none remain unexplained**. **All 103 Dec 14 rows collapse into side-channel calls of the same local session whose 75 main-turn rows were already matched**; any future session join should recognize the derived `pi-automode-` label and recap receipts as side-channel signals.

No successful local response ID inside the window lacks a provider row. There are 278 distinct IDs in a one-hour buffer after 18:00; 283 total outside the provider context (240 inside the extended provider data, 43 beyond), so the apparent session-only count depends on the fixed boundary. There are also 411 in-window Pi error/aborted turns without generation IDs (409 errors, 2 aborts), with zero recorded usage; these are failed turns, not successful requests.

## Transport cross-check

The frozen transport snapshot covers a small subset: 132 OpenRouter attempts in the window, **88 successes, 42 HTTP errors and 2 aborts**. All 88 successes match both a Pi response handle and a provider generation; prompt, completion, cache, total and cost agree exactly within $0.000001 (summed cost difference about $0.00000003). The 42 HTTP errors correspond to 429s previously observed in the 17:16–17:45 UTC burst. Another 63 transport successes are outside the provider window. The snapshot also contains 3,289 route-not-instrumented coverage-gap records, which are not additional requests.

## Historical backfill preview

A preview of the merged pairwise sync against the full ~63-day window (`since=2026-10-13T13:35:15Z` through `2026-12-15T20:03:28Z`) found the 512-request budget sufficient but the CLI deadline too small:

- **Current CLI run failed early on the hard-coded 60s deadline** (`cmd/tokenbadger/openrouter.go:221`): exit 1, `timeout` during the model-dimension query of the next leaf after 52 analytics queries, 14 truncated provider probes, 12 completed leaves and 73,017 unique generations (contiguous ~5.93 days, 9.4% of the window). The failure path wrote no generations log and discarded partial progress, so reruns restart from the beginning. The fix raises the CLI default deadline to 10m (`--timeout`, configurable via `AutoSyncer`), makes historical backfill resumable/chunked with incremental leaf persistence, and discards stale progress when the requested `since` does not match the saved window start (`5b004bd`, `f708725`); it is merged to main but not deployed yet.
- **No-deadline mirror of the merged adaptive pairwise algorithm completed the full window** in **224 / 512 queries** (57 leaves: 110 provider, 57 model, 57 session_id; ~147s wall time): **335,723 unique generations, $372.971157216** billed, 40,265,994,620 prompt, 38,993,368,637 cached, 222,084,003 completion, 40,488,078,623 total tokens; 50 active UTC days, 5 models, 31 providers, 174 day/model/provider buckets; `completed=true` with no truncation error (53 truncated provider probes were split).
- **Integrity checks passed:** **zero duplicate generation IDs**, zero metric conflicts, all 57 completed leaves matched ID sets, and **zero mismatches against an independent day/model/provider aggregate across all 174 buckets** (cost delta ~1e-12 USD, token deltas 0). The 12-leaf partial range also matched its aggregate exactly on 73,017 rows and $74.312673245. A Go run with the raised deadline remains the acceptance check.

## Freshness and remaining work

The deployed account sync is stale and currently blocked: `/ctx/tokenbadger/openrouter_sync.json` shows `status: "error"`, `consecutive_failures: 2`, `last_error_category: "auth"`, `last_error_component: "analytics"`, `last_attempt_at: "2026-12-15T20:05:18Z"`, while `last_success_at: "2026-10-13T15:35:15Z"` and its 10,915-generation log stop on 2026-10-13 (~63 days stale). The status file's old schema (no `analytics_metadata`/`component_errors`) confirms the deployed binary is still unhardened. Public endpoint monitoring remains current. Prior data and summary were preserved by the failure path; the failed attempt did not modify the generation log.

- **Blocked on owner/sysadmin provisioning:** the service environment is most likely missing a management-capable key, so management-only `/activity` and `/analytics/query` authenticate with the inference key (or the key lacks analytics permission / was rotated) and return 401/403. Remediation: provision a valid OpenRouter **management key with analytics access**, expose it to the user service as `OPENROUTER_MANAGEMENT_KEY` through the unit's env file or host credential grant without printing it, restart the unit, and confirm `tokenbadger doctor` reports management-key provenance and the next sync clears the auth error and advances past 10,915 generations. The status file cannot distinguish 401 from 403 or missing vs. revoked/insufficient permission.
- **Source hardening is merged to main (`8b6f88b`, `b365db3`) but not deployed:** merged source handles sanitized failure health, preserves prior data, splits truncated and over-31-day ranges, queries three valid pairwise dimensions (the prior four-dimension request was rejected with HTTP 400 every run), validates identical ID sets and agreeing metrics before joining, and reconciles sessions by exact generation ID only rather than heuristics that could pair provider-only rows with unrelated local failures. The audit findings on missing-key classification (`missing_key` rather than `auth`), dropped earlier component failures when analytics fails, and auto-sync cancellation/forced reconcile are fixed in merged main. The backfill timeout/resume fix (`5b004bd`, `f708725`) is merged to main but not deployed; reconciliation output now also separates normal matches, zero-local-usage matches/cost, and provider-only unmatched rows without changing exact-ID matching or legacy JSON compatibility (`af4b98b`, `c4cafc8`). Live scratch validation with the pairwise path imported 2,751 generations for Dec 14–15 without touching the host durable store; a 35-day range had already imported 46,854 before the last query-shape change.

Next: provision the management key so deployed sync recovers, deploy the merged source hardening plus the merged timeout/resume and classification fixes, rerun the full historical backfill under the raised deadline, compare the repaired sync against this independent snapshot after rollout, and preserve the abort distinction in reports. These findings cover OpenRouter metered API usage only; subscription quotas are separate.
