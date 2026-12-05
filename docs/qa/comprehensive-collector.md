---
title: "Comprehensive collector verification"
status: accepted
date: 2026-10-03
summary: "Regression results, repeat latency, coverage and remaining limits."
---

# Comprehensive collector verification

**Historical schema-2 measurements below are not SDK timing coverage.** The
aggregates-only collector omitted separate workflow requestObservations. See
[request-evidence QA](request-evidence.md) and the
[corrected schema contract](../reference/request-evidence.md). Schema 3 adds SDK
evidence and changes cache versions; old latency/count measurements must not be
claimed as current comprehensive performance coverage. Cumulative agents still
have no request timing; separate SDK dictionaries do.


## Automated checks

The three initial reproductions failed before implementation: null became an
observed zero, absent automatic homes became failures, and legacy workflow usage
was omitted. They now pass.

Fixtures cover committed journal chains and damaged generation/sequence/hash/byte
boundaries, missing companions, uncommitted tails, replacement snapshots, array
shrink, object patches, removal, settlement, failed agents, run-scoped identities,
ambiguous repeated calls, raw/aggregate disagreements and raw/artifact duplicates.
Cache tests cover unchanged reuse, append, incomplete-tail completion, truncation,
replacement, deletion, permission loss, concurrent private-cache readers, content
exclusion and private permissions. Existing tests
cover malformed records, oversized lines, unavailable counters and performance.

Passed:

```bash
gofmt -w cmd internal
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
```

## Reproducible collection

```bash
go build -o .yolo/durable/usage ./cmd/usage
time .yolo/durable/usage collect --repo example-repo \
  --cache-dir .yolo/durable/accounting-cache > .yolo/durable/music.json
time .yolo/durable/usage collect \
  --cache-dir .yolo/durable/accounting-cache > .yolo/durable/all.json
```

Use `--revalidate` to force parsing, or omit `--cache-dir` for no cache. Use
`--limit 0` to emit every local request/model-segment unit; schema 3 defaults to all units (schema 2 returned
100 newest units), ; summaries and aggregate records remain complete for the
recognized readable corpus.

## Measurements and caveats

The first whole-corpus attempt timed out at 240 seconds; a later extractor-version
rebuild took 159.127 seconds, scanning files totaling approximately 6.26 GB. This is process timing,
not a controlled cold-disk benchmark. Music's corresponding transcript rebuild took
15.211 seconds. A workflow-only cache rebuild took 8.229 seconds; its repeat took
1.050 seconds. Full-corpus workflow rebuild/repeat took 22.388/11.687 seconds.
Large actively changed transcripts still dominate repeat latency. The final
built-command repeat took 1.181 seconds for music and 9.106 seconds for all
recognized mounted stores, returning 17,139/167,995 local units and 1,251/2,346
workflow entries respectively.

The music repeat returned 17,136 local units and 1,250 final workflow agent
entries. Of those agents, 979 were included, 255 had ambiguous repeated-call
overlap and 16 had unavailable usage. Included agents carried 16,805,825 recorded
output tokens; this is not an exact billable total. The 36 latest usage-bearing
agent entries carried approximately 1.61 million output tokens, consistent with
the reported magnitude of omitted workflow work, not a reproduction of the
original interval. No aggregate agent supplied request timing.

The full repeat returned 167,994 local units and 2,344 workflow entries. Its 327
ambiguous entries remain nonadditive, not silently discarded. These counts
describe that live invocation, not lifetime completeness.

All live runs exit 2, correctly indicating partial coverage. Warnings include two
unreadable host Claude paths, seven oversized Codex lines, one oversized Copilot
file, unsupported Codex/Gemini formats, fractional premium units, missing identities,
fork ancestry and ambiguous workflow logical calls. Absent optional roots no longer
become source failures.

Collection is not an atomic snapshot across files. A source changed during parsing
is warned; cached files are restatted each invocation. Live requests and agents
changed between full runs, so equality across live invocations is not expected.
Workflow cumulative totals are not assigned to request windows or days. Aggregate
entries with unresolved call overlap must not be summed into billable totals.

## Independent-review repairs

The review's raw/raw and raw/subagent-artifact fixtures initially reproduced
output 6 from conflicting copies with output counters 2 and 4. Both fixtures now
retain two `ambiguous_identity` views sharing an `identity_key`, with distinct
view keys, zero included summary units, two `conflicted_views` and unavailable
summary output. Tests exercise uncached, newly cached and reused-cache collection,
including a third matching copy that must not clear the conflict. Conflicted
requests cannot establish provider reconciliation or a workflow raw cross-check.
Healthy evidence still contributes to explicitly partial summaries.

Workflow-only and mixed raw/workflow fixtures also reproduced a bypass of the
recognized-file limit. Both parsers now consume the same per-store budget before
opening a recognized file. Tests lower the production 100,000-file maximum to two
files, assert that only two files are parsed and require `discovery_bound` and
partial source coverage. The embedding option can lower, but not raise, the limit.

After repair, full tests, race tests and vet passed again. The built collector's
music runs took 1.242/0.994 seconds and returned identical accounting, coverage
and warnings: 17,146 evidence units and 1,255 workflow entries. The all-store runs
took 11.553/9.354 seconds; the repeat reused 4,336 files and reparsed none. Both
returned 168,003 evidence views, of which 168,001 entered additive summaries and
two were excluded as conflicted, plus 2,353 workflow entries. All four runs exited
2 for the existing explicit coverage warnings. Full-store file inventory changed
between runs, illustrating that the collection is not an atomic filesystem snapshot.

Reproduction logs, gate logs, timing and accounting-only outputs are under:

```text
.yolo/durable/repair-reproductions.log
.yolo/durable/repair-1/
```

These repair runs reused the existing private cache; they are not new cold-disk
measurements. No cache extractor version bump was needed: cached normalized
accounting fields are reconciled afresh on every invocation.

## Privacy and remaining verification gaps

No authentication files, prompt fields or response content are emitted or cached.
Caches contain private identities needed for matching; protect the mode-0700
cache directory and mode-0600 entries. Output redirection inherits the caller's
umask; use `umask 077` before saving results.

Known-store discovery does not establish lifetime or machine-wide completeness.
Other host homes, unmounted jail state, custom temporary/archive roots and retained
fork ancestry without response IDs remain unknown. Linux change time improves
rewrite detection, but filesystem metadata is not a cryptographic content proof;
full revalidation is the stronger mode. Adversarial symlink replacement races and
cache behavior under adversarial filesystem changes were not exhaustively
stress-tested. No source was modified and no provider API was called.
