# Request evidence QA and integration tasks

## Regression first

`go test ./internal/local -run TestCommittedSDKEvidenceRegression -count=1`
failed before implementation: a valid committed journal with one start and one
close emitted no `sdk_observations` (agents/observations empty, workflow read=1).
The same test now requires exactly one paired invocation. No live API was called.

Expanded tracked regressions cover reordered/duplicate phases, missing start/close,
conflicting closes/clocks/invocation aliases, replay exclusion, observed retry
identity, schema/enum and negative offset/count rejection, optional normalized zero
versus unknown required zero, observer-close not completion, metadata-only and
legacy dictionaries, removal, inclusive UTC edges, raw/aggregate overlap,
nonadditive SDK summaries, cache v5 invalidation, cold/warm/revalidate parity and
privacy sentinels. Existing committed-chain/uncommitted-tail/array/settlement,
source budgets, raw conflicting views and concurrent-cache tests remain gates.

Compare tests cover nearest-rank quantiles, rate numerator (no reasoning addition),
weighted versus median rate, exact aliases, cohorts, unknowns, boundary isolation,
raw/SDK conservative exclusion, non-success outcomes, empty/one-sided populations,
input schema/caps/windows and deterministic output. CLI tests exercise SDK evidence
in collect/requests/report, complete details, enabled-but-uncollected transport,
private source/cache output, fixed windows and JSON/text partial comparison.
Wrapper tests verify forwarding, explicit old-mode migration, invalid/missing/capped
input rejection, partial exit-2 artifact preservation, atomic mode-0600 output,
no-/ctx guard and symlink input rejection. No paid execution is involved.

## Fast gates

```sh
go test -count=1 ./...
go test -race -count=1 ./internal/local ./internal/report ./cmd/usage
go vet ./...
python3 -m unittest discover -s scripts -p 'test_bench_metrics.py' -v
go test ./internal/local -run '^$' -bench BenchmarkCommittedSDKAppendHydration -benchtime=1x
```

Append hydration fixture: one local single-iteration sample, 100 entries ~54.5 ms,
1,000 entries ~283.5 ms. This is a smoke benchmark with parser/projection overhead,
not a controlled live cold-cache or asymptotic proof. It specifically exercises
one object append per journal line; mutable dictionaries no longer marshal all
previous entries per append. Parent must measure the real corpus after rebuilding.

Fast gates passed during implementation: uncached Go tests, targeted race tests,
`go vet ./...`, and four Python wrapper tests. Live global/music collection and
independent review remain parent-owned; no new live speed claim is made here.

## Complete repeatable local evidence (two commands after build)

```sh
umask 077
go build -o .yolo/durable/usage ./cmd/usage
# First command: capture exit 2 as useful partial evidence, not a discarded failure.
.yolo/durable/usage collect --cache-dir .yolo/durable/accounting-cache --limit 0 > .yolo/durable/all-evidence.json
# Second command: complete report; use --format json for sanitized machine evidence.
.yolo/durable/usage compare --input .yolo/durable/all-evidence.json --grain all --format text > .yolo/durable/route-comparison.md
```

For a fixed window add identical `--since RFC3339 --as-of RFC3339` to both commands.
For repeat/cold/revalidate timing preserve separate outputs and statuses: omit cache
for cold, reuse for warm, add `--revalidate` for forced parse. Shell automation must
accept codes 0 and 2 explicitly and fail on 1; `set -e` alone discards useful partial
artifacts. `requests --limit 0` also exports complete Pi window details. `sources`
provides sanitized home scope without reading bodies. Build once, do not run a
fresh `go run` per live scan when measuring speed.

## Remaining integration tasks (parent owns)

- [x] Implement corrected producer-schema SDK projections and cache migration.
- [x] Preserve nonadditive accounting and privacy; update local public commands.
- [x] Track deterministic comparison and benchmark-wrapper regressions.
- [x] Document boundaries, migration, safe complete collection and limitations.
- [x] Independent implementation reviews and all three regression-first repairs.
- [x] Rebuilt global and music cold/warm/revalidate collection; measured elapsed
  times, fixed UTC scope, schemas, statuses, coverage, limits and bytes.
- [x] Fresh complete route JSON/text report; inspected route counts, metric
  eligibility, SDK outcomes/activation and workload strata.
- [x] Parent full Go/race/vet/wrapper gates and whitespace/no-staging checks;
  one integration commit at landing.

## Parent live verification and report

[The measured report](../research/route-performance-2026-10-03.md) and
[sanitized results](request-evidence-results-2026-10-03.json) record the final
scope and findings. All seven scans preserve exit-2 partial evidence. The first
cache-enabled global scan populated a migrated cache, not a warm measurement;
its true repeat reused 4,366 files and parsed three in 17.3 seconds. Music's warm
repeat took 2.3 seconds. All scans produced identical 4,369 paired SDK projections.

The parent live comparison exposed the deployed direct catalog alias
`deepseek-flash`; a new test failed with an empty direct population before the
explicit V4.1 Flash alias was added. Full tests, full race tests, vet and wrapper
tests passed afterward. Independent review repairs retain clock origins,
sticky snapshot conflicts and deduplicated replay identities. Documentation
render checks use Vantage 0.8.1; no format/done recipes exist in this repository.

No deployment, environment/core-recorder activation or paid provider/model call was
requested or performed. Historical producer/write gaps, opt-in core transport and
current-day upstream attribution remain unrecoverable/uncollected in this slice.

## Independent-review repairs

All three concrete review reproductions failed before repair:
`TestSDKMonotonicOriginIdentityRegression` accepted changed origins;
`TestSDKSnapshotConflictStickyRegression` rehabilitated a conflicted snapshot;
`TestSDKReplaySnapshotDedupRegression` counted four copies as four replays.

Repairs retain and require the finite nonnegative producer monotonic start origin,
include it in phase/duplicate identity checks, make conflict exclusion sticky in
both snapshot orders, and cache hashed replay record identities for global
provenance deduplication. Workflow cache v7 invalidates pre-repair v6 as well as
aggregates-only v5. Fixtures now include the actual required monotonic origin.
Regression coverage includes missing/null/negative/overflow origins, phase and
close-only origin mismatches, three-copy conflict order permutations, replay
cold/warm/revalidate deduplication, replay cache privacy, old-cache invalidation,
and downstream SDK summary/comparison exclusion.

After repairs, affected-package tests, race tests, targeted vet, whitespace checks
and the no-staged-files check passed. No live collection or paid calls were made.
Parent owns renewed independent review and the full final landing gate.

## Settings/readiness regression gate

Run `go test ./internal/local ./internal/report ./cmd/usage` and
`python3 -m unittest discover -s scripts -p test_bench_metrics.py`.
`TestReadinessNoRoutesProminent` first failed because comparison readiness was absent;
it permanently asserts no-route JSON diagnostics and text checklist before tables.
Other readiness tests assert exact missing counts, disabled vs unsupported capture,
partial denominators, unknown non-equivalence, pre-cap counts, generation/connection
separation, distinct serialized caps, mixed-boundary non-pooling and core-cap refusal.
Wrapper tests cover partial/core-grain forwarding and core caps. Fixture validation
is not evidence of enabled capture.

## Final settings/capture integration verification

[The explicit capture checklist](../research/comparison-capture-checklist.md) and
[sanitized results](settings-capture-results-2026-10-03.json) own the fresh
2026-09-26 through 2026-10-03T21:09:18Z Pi-only evidence scope. Requested thinking
was recovered for 379 direct requests and 880 of 881 OpenRouter requests; one
OpenRouter record has conflicting ancestry/message metadata. Five ordinary-session
workload groups now attest matching requested high, never effective parity.
Global capture returned 6,221 SDK observations (6,220 paired, one open) and no
configured core attempt sources. Activation/configuration is still operator work.

The first focused scan missed 475 observations behind a workflow-read warning.
Forced revalidation recovered all request identities and cleared that warning;
one open record completed between reads. This is live snapshot variation, not
producer recording absence or an excuse to erase partial-coverage diagnostics.
Global cached Pi-only collection took 12.4 seconds, focused cached collection
2.1 seconds and focused revalidation 26.4 seconds.

Independent review repairs covered conflicting attempt identities across windows,
settings/assertion conflicts across snapshots, scalar-only private cache metadata,
and actual byte limits for growing sources. All reproduced before repair. A final
re-review then reproduced the three-view known/unknown/known evidence-loss case.
The parent retained regressions for every permutation of levels and assertions,
and propagates accumulated metadata to both candidates before accounting fidelity
selects a winner. The final independent re-review reported no issues.

After the final source repair, the parent observed full Go tests, full race tests,
vet, all five Python wrapper tests and whitespace checks passing. Transcript cache
v6 invalidates unsafe v5; core cache v1 and workflow cache v7 remain separate.
Markdown rendering checks use Vantage 0.8.1. No producer edit, host deployment,
core activation, paid request or credential read occurred. A live provider attempt
file has not been verified: core ingestion is fixture-tested, and capture gaps are
prominent in report text/JSON.
