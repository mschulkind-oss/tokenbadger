# Workflow request evidence: correction and producer research

2026-10-03. Source inspection, not a deployment or account-completeness claim.

## Correction

Earlier collector documentation correctly said cumulative workflow agents have no
request timings, but incorrectly generalized that to workflow storage. The producer
persists **separate** `requestObservations` dictionaries. Agent histories are not
usage records. SDK observation recording defaults on; the core HTTP attempt
recorder is a separate explicit opt-in. Absence of attempts files does not imply
absence of SDK usage or timing.

Authoritative inspected sources under `/ctx/.dotfiles/.forks`:

- `pi-dynamic-workflows/src/request-recording.ts`: schemaVersion 1, started/closed
  phases, request evidence versus replay provenance, fallback message grain,
  retry relationships, normalized usage and process-relative offsets.
- `pi-dynamic-workflows/src/run-record-store.ts`: committed head bytes, generation,
  sequence, previous-line SHA256 and final hash; object set/remove patches.
- `pi-dynamic-workflows/docs/request-recording/implementation.md`: storage and
  completion boundaries. Deployment-history prose is not universal coverage.
- `pi/packages/ai/src/api/openai-completions.ts` (`normalizeUsage`, around 1525):
  input excludes cache read **and write**; total includes input, output, read,
  write. Reasoning is already a subset of output. Direct DeepSeek and OpenRouter
  use this adapter. A normalized total minus output can recover total prompt
  context without converting individual unknown cache zeros to known zeros.
- `pi/packages/coding-agent/src/core/api-performance-recorder.ts` and
  `pi/packages/ai/src/api/performance.ts`: transport attempt/connection/gap grain
  and opt-in directory. These are **not ingested** by this implementation.

## Mechanism and privacy

Required SDK usage counters default to zero even when unreported, so schema-1
required zeros remain unknown. Optional reasoning/cacheWrite1h zero can retain
`sdk_normalized` provenance. Offset durations are process-clock relative; no
cross-process monotonic subtraction is valid. `observer_close` is not completion.
Replay refers to saved evidence, not a new paid call. Distinct observed SDK retry
invocations are separate calls; hidden transport retries cannot be inferred.

The old hydrator incidentally retained request dictionaries but discarded them
when projecting cumulative agents. It also repeatedly marshaled the growing
object dictionary on every patch. The new reader retains mutable dictionaries
until the committed prefix has been validated, then projects both views once.

Scout newest-three sample (not a global measurement): 1,966 closes, 1,959 known
outputs, 1,966 completion offsets, one open start. Exact counts drift as runs
change. Cold comprehensive scout collection timed out at 90 seconds. No attempt
files in the two inspected Pi stores is only narrow negative evidence. The parent
integration run must record new live timings, coverage and matched cohorts.
