# Local request evidence and comparison contract

## Commands and schemas

- `sources`: metadata-only recognized-home discovery; hashed `source_key`, repo,
  recognized store kinds and explicit uncollected transport scope. No source paths.
  Store kinds describe supported projections, not proof that each root contains
  each kind. Automatic missing homes are not explicit-source failures.
- `collect` schema **3**: complete details by default (`--limit 0`). `requests`
  and `request_summaries` retain existing transcript/model-segment accounting.
  `sdk_observations`, `sdk_request_summaries` and `evidence_coverage` are independent
  **nonadditive** request evidence, never added to transcripts or cumulative
  `workflow_agents`. `matched_local_units` is transcript/model-segment evidence
  views; `evidence_coverage.matched` counts reduced SDK evidence views.
- `requests` schema **2**: Pi/last 24 hours by default, `--limit 100`; `--limit 0`
  returns all per-grain rows. Transcript rows remain newest first; SDK rows are
  ascending UTC start/key, with the newest slice when capped. `limited` and
  `sdk_limited` are separate, and coverage denominators precede row caps.
- `report` schema **3**: accounting summaries plus complete SDK observations,
  independent SDK summaries, coverage and cache statistics. Text reports SDK
  pairing/recording coverage; use JSON for full evidence/comparison details.
- `compare` schema **2**: required complete schema-3 `--input`; unsupported schema,
  capped input and windows exceeding collection bounds are rejected. Opt-in
  `--allow-partial` admits caps but marks status partial and exits 2. No network.

Local scan commands support `--home`, `--no-default-homes`, `--repo`, `--agent`,
`--cache-dir`, `--revalidate`, `--since`, `--as-of`. Compare consumes the collected
scope rather than rescanning. Report `--providers` preserves the existing optional
account client; it is **not** a new current-day analytics timing implementation.
Authenticated OpenRouter analytics/meta and analytics/query remain necessary for
upstream attribution; account activity alone omits current-day performance.

Time windows are inclusive **invocation-start UTC** for SDK evidence and existing
transcript observation UTC for raw sessions. A completion may be later than as-of;
this is a start-cohort filter, not reconstruction of historical knowledge. No
window turns cumulative agents into daily/request usage. UTC zero means unbounded
for collect/compare, not an actual year-one observation. Report keeps its reporting
clock default. Files are individually verified; global stores are not atomic.

Exit 0 means usable recognized-source scope without known warnings; it does not
prove producer recording completeness. Exit 2 preserves useful JSON/text for
partial or insufficient evidence; exit 1 denotes invalid input/flags/output.
Missing SDK dictionaries produce `sdk_recording_unobserved` and partial recording
scope, without erasing available cumulative accounting. Open/close-only evidence
remains visible; compare excludes it rather than pretending exact complete calls.

## Seatbench invocation receipts

To check one private version 1 receipt without scanning default homes, run:

```sh
tokenbadger collect --no-default-homes --seatbench-receipt "$RECEIPT"
```

Set `RECEIPT` to an absolute path ending in either
`.seatbench/runs/<sweep>/<task>/<candidate>/attempts/<run>/receipt.json` or
`.seatbench/sweeps/<sweep>/grading-attempts/<run>/receipt.json`. Each file must
belong to the current user, have no group or public permissions, and be at most
64 KiB. Symlinks are rejected. Repeat the flag for up to 256 files. Do not use
`--repo` or an agent filter. The importer never searches neighboring files.

`seatbench_invocations` reports one adapter run, not individual API requests.
These rows are fallback evidence only: they never increase request or spend
totals. Identical copies with the same sweep and run IDs count once; conflicting
copies are excluded with a warning. Unknown token counts stay null. Start times
include both window endpoints. `seatbench_matched` counts rows before `--limit`;
`seatbench_limited` indicates truncation. Invalid or conflicting receipts yield
exit 2, as does an empty collection.

## Historical Pi requested thinking metadata

Raw Pi request rows now carry `requested_settings` and a separate
`message_requested_thinking_level` assertion. The former resolves the nearest
explicit `thinking_level_change` on that message's **parent path**, across all
metadata-only entries in its file, before applying request time windows. It never
uses append order, the selected leaf, current configuration or output reasoning
tokens. Levels are restricted to off/minimal/low/medium/high/xhigh/max.

`requested_settings` includes nullable `thinking_level`, provenance
`pi_parent_ancestry` or `unknown`, status `known`/`unknown`/`conflict`, a bounded
reason, hashed `settings_entry_key`, and independent ancestry health
`complete`/`gap`/`invalid`. A local explicit change can prove a requested level
while older inherited ancestry remains a gap. Roots without an explicit change
are unknown, not default off. Missing/invalid parents, invalid nearest changes,
conflicting duplicate IDs, cycles, unsupported schemas and resource bounds stay
explicit. Fork files are not opened to resolve inherited parents. Assistant
annotations never replace missing ancestry; mismatches have conflict status.

Transcript cache **v6** introduced retention of only protected entry/parent IDs, skeleton metadata
and allowlisted thinking assertions, plus existing accounting fields (the current transcript line-cache version in `internal/local/cache.go` is **v11**, read-compatible with **v7** and invalidating v6 and earlier). Explicit
null parents are distinct from absent/invalid parents. Caches v4/v5 are reparsed;
workflow cache v7 is unchanged. Cold, warm and revalidated scans use the same
projection. Existing collect/requests schemas receive these additive fields;
legacy comparison inputs lacking them retain unknown settings. Raw comparison
cohorts include requested provenance, status, reason and ancestry health.

**Comparisons are still not settings-ready:** workflow SDK invocation options,
serialized output caps/settings, exact SDK/core linkage and upstream attribution
remain uncaptured or uncollected here. Requested thinking is not effective payload
or server-applied parity. Transport ingestion and first-class readiness diagnostics
are separate work; no capture is enabled by this change.

## Projection, identities and overlaps

One committed-prefix reader validates newline, generation, increasing sequence,
previous hashes, final hash and run identity. Uncommitted tails are ignored;
damaged/missing committed logs never fall back to backups. Legacy request
dictionaries and metadata-only containers are supported. Object set/remove and
replacement are applied before projection; mutable dictionaries avoid repeated
reconstruction of all prior observations. File-stamp mutation is fail-closed.

Schema-1 observation/replay kind, source, role, phase, grain, safe model labels,
UTC starts, usage provenance and finite nonnegative offsets are checked. Malformed
or unsupported records yield bounded codes, never record payload diagnostics.
Starts and closes pair by observation ID, independent of append order. The required
finite nonnegative `started_at_monotonic_ms` origin is retained and must match
across phases and duplicate closes, within the hashed producer clock. Identical
phase copies deduplicate; conflicting closes/identity boundaries stay excluded.
SDK invocation identity deduplicates snapshots across containers; conflicting
invocation evidence is one excluded view, not two calls. Split start/close views
can pair when identity/start boundaries match exactly. Distinct retry invocations
remain distinct, with hashed retry/child-attempt attribution. Replay records count
as non-request provenance only, deduplicated globally by hashed producer record ID.
Snapshot conflicts stay excluded regardless of duplicate input order. Fallback assistant-message grain stays distinct.

SDK evidence preserves hashed run/root/frame/execution/call/work/child-attempt,
clock, session and invocation attribution; requested/observed/returned models;
outcome; token fidelity; content/reasoning/visible/last-content/completion/observer
close offsets; explicit SDK boundaries and transport activation health. It does
not invent an exact transcript/core/provider join. Activation enabled does not
mean attempts were collected. Attempts, connections, gaps and provider aggregates
are **not** SDK calls or an additional cost ledger.

Cumulative agents retain the preexisting conservative raw cross-check and
ambiguous-overlap dispositions. SDK summaries are cross-checks, not additive
accounting. Compare conservatively excludes every raw session with any SDK
session evidence in the selected collected corpus, even conflict/open views;
without an exact join this can exclude otherwise usable raw calls. Raw-only
sessions may be compared separately with `--grain legacy_tokrate`, or alongside
separate strata with `--grain all`; they never blend with SDK timing boundaries.

## Cache and security

Workflow cache **v7** invalidates aggregates-only v5 and pre-repair v6 (missing monotonic origins/replay identities); transcript cache **v11** (read-compatible with **v7**)
invalidates v6 and earlier (following v6's replacement of old raw-ID/ancestry-incomplete projections and unsafe v5 skeleton metadata). Cold, cached and revalidated parsing use the
same one-way identity projection. Stable public keys changed with this privacy
migration; old schema outputs should be recollected, not joined blindly. Provider
reconciliation hashes both sides consistently without changing billed-day logic.

Only normalized accounting/evidence and safe diagnostic codes are cached. No
prompt/output bodies, credentials, raw session/request/process IDs or source
paths are serialized. Source path is hashed for cache filenames; file fingerprints
contain stat metadata, not paths. Caches require an existing/new mode-0700 directory
and private atomic mode-0600 files. Source readability/nonregular/symlink changes
cannot be hidden by workflow cache hits. Fresh cache metadata is not fresh provider
telemetry. Source bytes are scanner accounting (transcript stat sizes and successful
workflow committed reads), not exact syscall I/O; failed workflow parses may not
contribute to byte totals. Old files in the private cache are replaced as sources are visited;
clear an obsolete cache if retained pre-migration raw-ID files must be purged.

Bounds: recognized-file budget 100,000/store (embedding option only lowers it),
walk depth 20, known Pi subtree allowlist, no symlink traversal, workflow head and
committed prefix 128 MiB each, journal line 8 MiB and 1,000,000 entries, arrays 100,000 entries, transcript
file 256 MiB, transcript line 8 MiB, workflow cache read 32 MiB. A cache too large
for reuse is reparsed, not silently omitted. Compare input is regular nonsymlink
JSON at most 512 MiB; larger populations need narrower collected scopes. No
arbitrary directory search, config/authentication-file discovery or core activation.

## Existing core transport evidence

**Comparison capture is still incomplete.** Standalone transport ingestion does
not recover historical workflow invocation options, exact SDK/core shared IDs,
server-applied settings, lost/unfinished attempts, durable recorder-loss counters,
or OpenRouter upstream attribution. Collection does not enable capture, deploy
packages, inspect authentication/configuration files, or make provider calls.

`collect`, `requests`, `report`, and `sources` accept repeatable
`--performance-dir ABSOLUTE_PRIVATE_DIRECTORY`. Explicit directories override
`PI_API_PERFORMANCE_DIR`. If neither is set, TokenBadger checks selected Pi
stores (`.pi` or `pi`) for `agent/work-control/<slug>/transport-attempts` and
`.yolo-sessions/<session>/agent/work-control/<slug>/transport-attempts`.
The selected home supplies the workspace label, not the slug or session ID.

`requests` and `collect` report `pi_transport_coverage` before applying row limits.
For each workspace, provider, and model, a session request and a successful
assistant attempt form an inferred pair only if they share a protected session
key, have equal positive output counts, and finish within one second. Each must
be the other's only candidate. The report separates ties, missing evidence,
unmatched records on each side, connections, and background work. A null
`heuristic` means comparison was unavailable; see `unavailable_reason`.
These counts describe observed records, not additional spend or proof of
complete recording. They do not join workflow SDK records to transport events.

For YOLO workspace homes and explicit `--home` selections, TokenBadger also
checks `agent/transport-attempts` under the Pi store. This supports the proposed
persistent workspace jail path `$HOME/.pi/agent/transport-attempts`; it does not
imply that jails have enabled it. Default native profiles do not use this direct
path. Discovery does not follow symlinks or search recursively. A missing source
does not rule out capture elsewhere.

For a directory outside recognized selected homes, supply `--performance-repo
example-repo` alongside `--repo example-repo`. This is **caller-assigned
scope ownership**, not observed per-request origin. A directory contained in a
recognized selected home may inherit that home's scope, also not an exact request
join. Unknown/mismatched attribution excluded by `--repo` remains visible as a
source plus `core_excluded_repo_scope` diagnostic; it is never silently discarded.
Source discovery emits opaque keys, kinds, statuses and attribution, never paths,
filenames, PID/UUID or raw correlation IDs. Missing, nonprivate, symlink, empty and
unreadable explicitly selected sources produce exit-2 evidence, not successful
coverage. `sources` checks directory metadata/names, not attempt record contents.

Operator-only capture example (NOT performed by the collector):

```sh
umask 077
install -d -m 700 "$YOLO_DURABLE_DIR/pi-api-performance"
export PI_API_PERFORMANCE_DIR="$YOLO_DURABLE_DIR/pi-api-performance"
# Start/restart the actual supported Pi/workflow process with this environment.
# ModelRuntime.create({performanceDirectory: absolutePrivateDirectory}) is the
# programmatic equivalent; performanceDirectory:null explicitly disables capture.
usage collect --repo example-repo --agent pi \
  --performance-dir "$YOLO_DURABLE_DIR/pi-api-performance" \
  --performance-repo example-repo --since FIXED_RFC3339 --as-of FIXED_RFC3339 \
  --cache-dir "$YOLO_DURABLE_DIR/accounting-cache" --limit 0 > evidence.json
```

The destination must actually be writable inside the recording jail/process.
Validate public runtime recording health and emitted metadata-only record counts;
no credential/config searches are needed. Recorder defaults retain four 8-MiB
files with queue 128 and roughly 250-ms exit drain. Rotation/crashes can lose
history. Archive privately or adjust producer retention for longer cohorts;
enabling now cannot restore missing historical data.

Additive fields retain collect/report schema 3 and requests schema 2 compatibility.
`core_attempts` and `core_coverage_gaps` are independent nonadditive projections of
producer schemaVersion 1 (`pi_core_performance_v1`). Unsupported versions, malformed
records, invalid numeric capture and uncommitted terminal tails have bounded
warning codes/counts. Generation attempts (`transport_generation_attempt`) are
separate from WebSocket connections (`transport_connection`); retries/operations
are not collapsed into SDK calls. Identical process-run/attempt snapshots dedup;
conflicting duplicates become a single excluded conflict view with no selected
settings, usage or timing. Coverage gaps are diagnostics, never zero-token calls.
Attempts and gaps never enter accounting summaries. Successful assistant generation
attempts enter separate nonadditive descriptive comparison strata; connections and
gaps never enter completion cohorts. `sdk_core_join=unavailable` is deliberate.

`core_matched_attempts`, `core_generation_attempts`, `core_connection_attempts`,
`core_conflicted_attempts`, and `core_matched_gaps` precede detail caps.
`--limit` independently caps attempt and gap rows (`core_limited`,
`core_gaps_limited`); report returns all bounded records. Generation/connection
windows use startedAtUtc, gaps use observedAtUtc. Capture completeness remains
unattested even with a valid empty-warning terminal-record population.

Core settings are serialized-payload observations, NOT requested thinking levels
or server-applied settings. Snake-case field projections carry value, provenance,
and availability: known_serialized, producer_not_recorded, or invalid. A null
producer field lacks field-presence/capability metadata: it does not prove omitted
serialized field, default, disabled, or API-not-supported. Codex-only optional
settings are accepted only on its API. Content/reasoning/visible offsets and
completion/socket boundaries remain separate client measurements, not upstream
decode speed. Unknown normalized usage differs from known zero; input/cache and
gateway conventions, total-source and raw-report provenance are preserved.
Raw reports are re-allowlisted numeric vocabularies (nesting at most two);
provider_metrics stays empty because this producer has no supported metric
vocabulary. Only api.deepseek.com, openrouter.ai and api.openai.com hostnames are
public labels; other endpoints become opaque hostname keys. No URL/header/query,
error body, prompt, response content, or unknown nested string is exported/cached.

Only immediate regular nonsymlink `attempts-PID-UUID-6DIGITS.jsonl` files qualify.
Directory/files must be owned by the collector uid with no group/other access;
all path components must be nonsymlink. Bounds are 4,096 directory entries/files,
8 MiB per file, 256 KiB per line, 64 MiB total source bytes and 20,000 records per
collection/file. Exceeding bounds yields partial exit-2 evidence. Complete
newline records only are consumed; mutation detected by before/after file-stat
fingerprints fails closed. Dedicated private `-core.json` cache version 2 contains
only normalized projections, not raw lines, and rechecks source metadata on reuse.
Cold/warm/revalidate exports are equivalent; transcript v6/workflow v7 caches
remain separate. Internal identity hashing and public session-key projection are
shared with existing views, without guessing a cross-grain join.

## Mechanical comparison

Defaults: requested routes deepseek/openrouter, exact DeepSeek v4.1 Flash model
family, SDK stream invocation, prompt bins 100k tokens, output bins 1k tokens,
cache share bins 0.1, minimum five eligible calls **per route per cohort**. Explicit
aliases are `deepseek-flash` (the deployed direct-provider catalog's name for
DeepSeek V4.1 Flash), `deepseek-v4.1-flash`, `deepseek/deepseek-v4.1-flash`, and
`deepseek/deepseek-v4.1-flash-20260910`; no substring model matching.

Cohorts separate repo, UTC day, source, grain/start/completion boundary, requested
model family, returned model, outcome, prompt/output/cache bins and reasoning
settings. Requested aliases are explicit; actual upstream server attribution is
unknown. Unknown values have their own buckets. Unknown prompt/output/cache bins
are not eligible workload matches. Reasoning settings and returned model can stay
unknown; even a matched workload cohort does **not** establish settings or causal
provider equivalence. Different/known settings must never be assumed identical.

Rate = known normalized output / positive completed SDK seconds. Reasoning is not
added. `observer_close` is not completion. First content/reasoning/visible answer
are separate metrics. Legacy rate requires usage numerator, turn_start anchor and
positive endedAt-turnStartedAt; it remains client turn completion, not SDK/HTTP
completion. Estimates/character numerators are excluded. Raw outcome is unknown
and cannot be equated with SDK success. Non-success SDK calls are excluded with
outcome-specific reasons but remain population counts.

Each metric reports eligible/excluded denominators, nearest-rank p50/p90
(sorted index ceil(q*n)-1). Weighted throughput sums outputs divided by summed
eligible durations, separately from median per-call throughput. Route populations,
per-boundary summaries, workload distributions and every cohort are emitted without
default truncation. Mixed timing boundaries suppress pooled timing/rate metrics;
cohort/boundary strata remain available. Exclusion maps may overlap and are not an
additive population partition. First-reasoning/visible metrics remain unknown for
legacy evidence, not zero. No winner is reported when no adequate shared cohort.

`scripts/bench-metrics.py` is now a thin tested compare wrapper requiring complete
`--input` and a built CLI (or `--usage-bin`/`USAGE_BIN`). Old automatic corpus,
style/cost and gap modes, `--min-records`, and `--repo-filter` fail with explicit
migration instructions; they cannot delegate faithfully. Collect with `--repo`,
then compare with `--min-count`. `--json` and private atomic `--out` are retained;
output under `/ctx` remains refused. Inter-turn gaps were never request latency.
Paid benchmark runners and historical snapshots are not changed by this slice.

## Comparison readiness and separate transport strata

Comparison JSON is now **schema 2**; collect/report retain schema 3 with additive
`comparison_readiness` (the transcript cache migration began at v6 and is now v11; normalized core
cache v2 preserves `recap`, `session_name`, and `unspecified` request purposes). Complete legacy schema-3 exports remain descriptive inputs: absent
requested metadata is `collector_omitted_existing_metadata`, not proof of a
producer omission. Recollect original sources to recover it. Old workflow options
and exact logical-ID links remain producer-absent; do not synthesize them.

`compare --grain transport_generation_attempt` consumes standalone core generation
attempts; `--grain all` preserves SDK, legacy and transport boundaries separately.
Connections and coverage gaps are not completions. Only successful assistant
attempts ending at `adapter_terminal` enter transport latency. Retries stay distinct;
no SDK/core temporal join or additive accounting occurs. Cohorts stratify serialized
allowlisted settings plus API, including output cap and streaming; requested Pi
levels remain separate provenance-aware strata. Direct mode and gateway effort are
not assumed equivalent. `comparable` is **descriptive workload** matching only;
`requested_settings_match` attests known ancestry matching, never effective parity.
`effective_settings_parity` remains false without a cross-route semantics contract.

Readiness is printed before performance tables and exported in collect/report/compare
JSON. Route/grain counts include missing, known, conflicting and not-applicable fields,
bounded reasons, fix owner, producer/consumer availability, historical recovery and
next action. Collect/report use full pre-cap populations; compare rejects capped raw,
SDK, attempts or gaps unless `--allow-partial` (then denominators are explicit lower
bounds). The benchmark wrapper forwards that option and the core grain. Readiness
remains **NOT settings-ready**: standalone settings cannot be attached to historical
SDK calls, terminal capture cannot attest loss completeness, and client boundaries
are not provider decode speed. Mode/effort, budget/display are route-conditional;
unknown conditional fields are not declared unsupported/default/off. A known mode
or effort is necessary serialized reasoning evidence, not equivalence proof.

### Mechanical future capture (operator action, not collection)

Inside the **actual writable jail** used by Pi/workflow:

```sh
umask 077
mkdir -p -m 0700 "$HOME/pi/agent/performance"
chmod 0700 "$HOME/pi/agent/performance"
export PI_API_PERFORMANCE_DIR="$HOME/pi/agent/performance"
# Start/restart the actual Pi/workflow process in this environment.
# ModelRuntime.create({performanceDirectory: absolutePrivateDirectory, ...}) is the programmatic alternative.
# performanceDirectory:null disables capture even with the environment set.
```

This repository does not deploy/activate that environment. Use supported runtime
versions and inspect public recording health plus metadata-only attempt/gap counts.
Archive privately before rotation (default four 8 MiB files); missing unfinished
attempts and durable loss snapshots require producer work. Enabling now cannot
recover historical settings or attempts.

```sh
umask 077
usage collect --repo REPO --agent pi --performance-dir "$HOME/pi/agent/performance" --performance-repo REPO --since FIXED_START_RFC3339 --as-of FIXED_END_RFC3339 --limit 0 > evidence.json
usage compare --input evidence.json --grain all --since FIXED_START_RFC3339 --as-of FIXED_END_RFC3339 --format text
python3 scripts/bench-metrics.py --input evidence.json --grain all --json
```

`--performance-repo` is caller-assigned scope, not observed origin. An omitted root
is not proof no configured absolute directory exists. Retain exit-2 artifacts.
Workflow producer must snapshot closed-vocabulary requested reasoning, maxTokens and
thinkingBudgets at invocation start/close without serializing context/options, and
version its capability. A public SDK hook must share logical identity **after**
correlation assembly, preserving retry grouping; timestamps/random observer IDs do
not repair old null links. Generic sampling and serialized-field presence/capability
need allowlisted producer extension. New **OpenRouter workflow samples** in matched
workloads/settings are required (minimum five eligible per route/cohort); an absent
route is a blocker. Upstream causal/provider-speed claims additionally need private,
authenticated current-day OpenRouter `analytics/meta` + `analytics/query`, not
hostname/returned-model guesses or `/activity` alone. No such calls are made here.

### Review repairs: conflicting snapshots and resource boundaries

Attempt identities are reconciled across all scanned snapshots before applying start
windows. If any conflicting view intersects the window, one excluded identity view
is retained without settings/usage/timing. No outside-window snapshot can silently
validate an inside-window duplicate. Transcript duplicate accounting identities
likewise retain a settings conflict when known requested levels or assistant
assertions disagree; source priority cannot choose a known level. Token accounting
remains deduplicated separately.

Transcript cache v6 validates ancestry skeleton metadata as bounded scalar values,
normalizes unknown entry types to a closed marker, and reparses v5 caches. Arbitrary
objects nested under type/timestamp/version/recordType cannot be cached. Core file
reading enforces its byte budget during ingestion, accounts bytes actually read and
passes the remaining collection-wide budget to each source. Budget exhaustion is
fail-closed (including an exact exhausted boundary), independently of the final
mutation/fingerprint check. These repairs do not enable capture or supply missing
historical workflow options, SDK/core identities or upstream attribution.
