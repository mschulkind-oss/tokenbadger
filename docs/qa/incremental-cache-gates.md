# Incremental-cache ship gate

Guards the stat-fingerprint incremental cache in `internal/local/cache.go`
(dev + ino + size + mtime-ns + ctime). Filesystem metadata is not a
cryptographic content proof; full revalidation (`--revalidate`) is the
stronger mode. This checklist is the minimum before landing any change that
touches cache stamps, projections, or scan accounting.

## 1. Mechanical gates (all must pass)

```bash
gofmt -l cmd internal          # must print nothing
go test -count=1 ./...
go test -race -count=1 ./internal/local ./internal/report ./cmd/usage
go vet ./...
```

## 2. Synthetic fixture gate (no live corpus)

```bash
go test ./internal/local/ -run 'TestCacheQA' -count=1
go test -race ./internal/local/ -run 'TestCacheQA' -count=1
```

Fixtures live in `internal/local/cache_qa_test.go` and use only `t.TempDir()`
synthetics, never the live corpus. They pin:

1. Same-size rewrite with restored mtime reparses (ctime distinguishes) and
   reports new numbers, never stale reuse.
2. Delete/recreate with colliding size+mtime does not silently reuse,
   whether or not the inode is recycled.
3. Replace-via-rename reports exactly the new content: no torn old/new mix
   and no resurrection of the old value on the warm follow-up. A true
   mid-scan rename race is not hookable without prod instrumentation; the
   end-of-scan restat (skip cache write on change) is the in-flight guard.
4. Metadata-only chmod causes at most a reparse with identical numbers.
5. Cold (no cache) vs warm (reuse) vs `Revalidate:true` parity harness:
   identical observation units/totals with counters diverging as expected
   (cold parses, warm reuses all via stored partials with zero line-cache
   reads, revalidate parses all, zero reuse).

A fixture failure is a finding about prod code. Report it; do not weaken the
assertion to make the gate pass.

### Sidecar (stored-partial) versioning and drift obligations

The per-file partial sidecars in `internal/local/skip.go` carry both
`partialCacheVersion` and the `sessionCacheVersion` current at write time;
a hit requires both to match the running versions. Any bump of
`sessionCacheVersion` therefore invalidates all existing sidecars
mechanically — no separate sidecar bump is needed for a line-cache change,
and a stale sidecar falls back to a full parse and is rewritten. Bump
`partialCacheVersion` when the sidecar schema itself changes.
`storedObservation` is a hand-maintained mirror of `Observation`:
`TestSkipStoredObservationMirrorsObservation` fails when `Observation`
gains a field that is neither stored nor explicitly allowlisted with a
justification, so a new candidate field cannot silently drop on a partial
hit. Store new fields cheaply where possible; allowlist only fields that
`add()` assigns at replay. Sidecars larger than the 64MiB load cap are
never stored, and a partial hit's `source_bytes_read` is the stamp-time
source size, stable regardless of whether the storing parse was seeded
from a line-cache hit.

### Timing evidence (honesty note)

The original cache-skip lane reported warm-rescan timings of
131ms / 262ms / 1034ms from an uncommitted live-corpus measurement; those
numbers are corpus-dependent and are not reproducible from committed
fixtures, so they must not be cited as a committed benchmark. On review,
an independent merged-tree probe measured cold 4.50s / skip-warm 3.44s /
line-warm 3.57s, with `add()` replay dominating warm scans. No benchmark
fixture is committed; treat all of these as indicative only.

## 3. Live-corpus parity (parent owns; rule summary, not a substitute)

Run from the worktree with a private cache. Collection is not an atomic
filesystem snapshot; live requests change between runs, so equality across
live invocations is not expected. Preserve exit-2 artifacts (partial coverage
is useful evidence, not a discarded failure): shell automation must accept
codes 0 and 2 explicitly and fail on 1, since `set -e` alone discards them.

```bash
umask 077
go build -o .yolo/durable/usage ./cmd/usage
.yolo/durable/usage collect --cache-dir .yolo/durable/accounting-cache --limit 0 > .yolo/durable/all-evidence.json  # cold or warm
.yolo/durable/usage collect --cache-dir .yolo/durable/accounting-cache --limit 0 > .yolo/durable/all-evidence.json  # warm repeat
.yolo/durable/usage collect --cache-dir .yolo/durable/accounting-cache --revalidate --limit 0 > .yolo/durable/all-evidence-reval.json
```

Retain each run's output, exit status, elapsed time, file counts
(reused/parsed), coverage, warnings and bytes. Protect the mode-0700 cache
directory and mode-0600 entries; never emit authentication material, prompt
fields or response content.

## 4. Comparison-readiness rules (from comprehensive-collector and request-evidence QA)

- Unknown requested settings are not equivalent; requested levels are not
  serialized or server-applied parity. Never claim parity from unknowns.
- Timing grains (sdk/tokstats/legacy_tokrate/core/or-upstream) are never
  pooled and never joined by time; output/completion tok/s is
  client-observed, not upstream decode speed. tokStats `wait` is not TTFT.
- Workflow-agent cumulative totals are not requests or daily usage and carry
  no timing; committed `requestObservations` do. Keep retries distinct,
  exclude replay, and keep usage-unknown separate from zero.
- Ambiguous/conflicted views are nonadditive: never sum them into billable
  totals, and never sum raw cross-checks or duplicate snapshots.
- OpenRouter routing claims must use the Era 2 filter
  (`--since 2026-10-07T18:12:00Z`): `:floor` StreamLake-pinned only. Never
  cite Era 1 hopping, cold misses or obsolete rate cards for current behavior.
- Read `coverage`, `warnings`, `matched` and `limited` before claiming a
  comparison is complete; unresolved repeated-call identities stay separate
  nonadditive views.
