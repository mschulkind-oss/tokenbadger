---
title: "Explore warmer isolation: landing record"
status: accepted
date: 2026-10-18
summary: "How two commits (cb40b7e, e6ce46b) closed the Explore snapshot warmer's read-mutable-globals-after-start bug class: the commits and diffstats, the bug class and its original symptom, the fix shape (per-cache initialDelay/ttl, scanner captured before the goroutine, request-path-only scanEvidence, constructor-only zero-value semantics, unchanged 5s/120s defaults), the five review MINOR findings with their fixes, the two accepted residuals, the gate results, and the ancestry proof."
---

# Explore warmer isolation: landing record

**Claim.** Two commits that landed on `main` close a bug class in the Explore
snapshot warmer: a background goroutine that outlived its owner could read a
mutable package-level value *after* starting, and therefore act on a later
owner's values. The record below is the durable evidence — commits, diffstats,
gate results, the review findings and how each was closed, the residuals
accepted with reasons, and the ancestry proof.

Captured in a clean worktree whose HEAD equalled `main` at
`e6ce46b79759f519f08d848b52e1ac2974630acd`, before the documentation commit
that adds this file.

## 1. Commits under record

| Commit | Subject | Diffstat |
| :--- | :--- | :--- |
| `cb40b7e` | `test: capture the explore warmer's delay and ttl per cache` | 3 files changed, 124 insertions(+), 44 deletions(-) — `cmd/tokenbadger/explore.go` 58, `cmd/tokenbadger/explore_test.go` 106, `cmd/tokenbadger/web.go` 4 |
| `e6ce46b` | `fix: capture the explore warmer's scanner at start` | 2 files changed, 136 insertions(+), 40 deletions(-) — `cmd/tokenbadger/explore.go` 51, `cmd/tokenbadger/explore_test.go` 125 |

`cb40b7e` follows `b707a4d` (`test: isolate explore snapshot warmer from the
shared scan global`, 2 files, 31 insertions, 21 deletions), which fixed the
first instance of the same class for the scanner global; `f5b2835` (the
LiveBench snapshot) sits between them, so `b707a4d` is a grandparent, not the
direct parent.

## 2. The bug class

A background-refresh goroutine read mutable package-level values after start.
A goroutine that outlives the test that started it then observes whatever a
*subsequent* test stored in those package variables. The original symptom was
a leaked warmer scanning into the next test's counting closure: the test's
scan counter incremented from a goroutine the test no longer owned, so scan
counts attributed to the wrong fixture.

The knobs involved are all package-level production configuration:

- `exploreSnapshotTTL = 120 * time.Second` (`cmd/tokenbadger/explore.go:52`),
  read by the staleness check.
- `backgroundRefreshInitialDelay = 5 * time.Second`
  (`cmd/tokenbadger/explore.go:124`), read by the warmer's first-scan timer.
- `exploreScan` (`cmd/tokenbadger/explore.go:53`), the default evidence-scan
  function that tests override with a fixture.

Before these commits, `startBackgroundRefresh` read
`backgroundRefreshInitialDelay` inside its goroutine, `getWithTime` read
`exploreSnapshotTTL` on the request path, and the warmer resolved a nil
`c.scan` to the package-level `exploreScan` on every refresh. Any of the three
could therefore be repointed by a later owner and reach a running warmer.

## 3. The fix shape

- **Delay and TTL are per cache.** `exploreSnapshotCache` carries its own
  `initialDelay` and `ttl` fields (`cmd/tokenbadger/explore.go:87` and
  `cmd/tokenbadger/explore.go:88`), copied from the package variables once, in
  the constructor (`cmd/tokenbadger/explore.go:363`,
  `cmd/tokenbadger/explore.go:364`). The warmer reads `initialDelay :=
  c.initialDelay` before the goroutine starts (`cmd/tokenbadger/explore.go:138`);
  the staleness check reads `c.ttl` under `c.mu`
  (`cmd/tokenbadger/explore.go:234`). `web.go` passes the cache's own `ttl` as
  the refresh interval (`cmd/tokenbadger/web.go:827`), not a second read of the
  package variable.
- **The scanner is captured before `go func()`.** `scan := c.scan` with the
  package-level fallback resolved beside the delay
  (`cmd/tokenbadger/explore.go:144`), so the goroutine at
  `cmd/tokenbadger/explore.go:169` never dereferences the package-level
  scanner.
- **`scanEvidence` is request-path only.** Its doc says so explicitly and the
  warmer does not call it (`cmd/tokenbadger/explore.go:212`).
- **`newExploreSnapshotCache` is the only supported constructor**, documented
  at `cmd/tokenbadger/explore.go:61`: a struct literal is *not* "inherit the
  package defaults" — zero `initialDelay` scans immediately and zero `ttl`
  makes every snapshot instantly stale, so each request nudges a rescan. This
  is deliberate: there is **no silent runtime default** that would quietly
  disagree with the captured value.
- **Runtime defaults are unchanged:** 5s first-scan delay
  (`cmd/tokenbadger/explore.go:118`) and 120s staleness bound
  (`cmd/tokenbadger/explore.go:46`).

## 4. Review findings and fixes

The review of `cb40b7e` returned five MINOR findings and no blockers. Each was
closed in `e6ce46b`:

| # | Finding | Fix |
| :--- | :--- | :--- |
| 1 | The `exploreScan` residual was closed only by convention: the warmer still resolved a nil `c.scan` to the package global through `refresh()`, so a future warmer-starting test on a bare cache would reopen the leak. | The scanner is captured before the goroutine (`cmd/tokenbadger/explore.go:150`); `refresh()` calls the captured `scan`, and `scanEvidence` is documented as request-path only (`cmd/tokenbadger/explore.go:212`). New test `TestBackgroundRefreshCapturesScanAtStart` (`cmd/tokenbadger/explore_test.go:947`) repoints the global mid-run and asserts the warmer keeps its captured scanner. |
| 2 | Two snapshot tests still pinned `exploreSnapshotTTL`, but `getWithTime` no longer read the global, so the pin was inert and the freshness claim rested on an unconsumed wake channel — a stale snapshot would have passed. | Both tests pin `ttl` on a cache the test owns, give it a wake channel, and assert no nudge: `TestExploreSnapshotSharesOneScan` (`cmd/tokenbadger/explore_test.go:63`) and `TestExploreBreakdownThenByCostedCacheEndToEnd` (`cmd/tokenbadger/explore_test.go:335`). With a tiny ttl both now fail. |
| 3 | Zero-value semantics had silently changed from "120s" to "always stale", so a future non-constructor construction site would rescan continuously. | The constructor-only contract is documented at `cmd/tokenbadger/explore.go:61` and at the constructor itself (`cmd/tokenbadger/explore.go:415`): zero means scan-now and instantly-stale, explicitly not inherit-defaults. No runtime default was added, because a silent default would diverge from the captured value. |
| 4 | The new isolation test hardcoded an expected count of 4 observations, so fixture drift would report as a staleness failure. | The expectation is derived from the fixture: `want := len(fixture.Observations)` (`cmd/tokenbadger/explore_test.go:991`). |
| 5 | A comment still read as if the warmer consults `backgroundRefreshInitialDelay` directly. | Reworded to say the first scan waits for the cache's captured delay, "a value that originates from backgroundRefreshInitialDelay at construction time" (`cmd/tokenbadger/explore.go:125`). |

One correction to finding 2, recorded so the record is not misleading: the
review's premise that those two caches had `ttl` 0 was not literally true —
the global pin preceded `setupTestWebHandler`, so the constructor copied one
hour. The real defect was that the freshness claim was never asserted; the new
wake-empty checks fail at `ttl: 0` and pass at one hour, which is exactly the
hole they close.

## 5. Accepted residuals

Two residuals were accepted rather than fixed:

1. **`c.wake` is still written without the mutex.** The channel is created at
   `cmd/tokenbadger/explore.go:137` and sent on in `RefreshNow`
   (`cmd/tokenbadger/explore.go:196`) with no `c.mu` held. Taking the lock
   would block `RefreshNow` behind a cold scan that `getWithTime` holds under
   `c.mu` for minutes (`cmd/tokenbadger/explore.go:240`,
   `cmd/tokenbadger/explore.go:242`), which would break stale-while-revalidate
   — the property the warmer exists to provide. Production order is construct
   (`cmd/tokenbadger/web.go:819`), start (`cmd/tokenbadger/web.go:827`), then
   serve, so no send can race the creation. The write is accepted as benign
   today, not as correct in general.
2. **The two restructured tests no longer exercise `NewWebHandler`.** They now
   wire `registerExploreRoutes` on a test mux with a test-owned cache
   (`cmd/tokenbadger/explore_test.go:63`,
   `cmd/tokenbadger/explore_test.go:335`), so full-handler cache sharing is no
   longer covered by those two. Route wiring through the handler remains
   covered by the parity, alias, bad-param, and empty-window tests
   (`cmd/tokenbadger/explore_test.go:106`,
   `cmd/tokenbadger/explore_test.go:491`,
   `cmd/tokenbadger/explore_test.go:507`,
   `cmd/tokenbadger/explore_test.go:530`).

## 6. Gate results

Quoted from the run that produced `e6ce46b`, on the committed tree:

```console
ok  github.com/mschulkind-oss/tokenbadger/internal/quota  1.125s
ok  github.com/mschulkind-oss/tokenbadger/internal/quota  6.140s        (-race)
ok  github.com/mschulkind-oss/tokenbadger/cmd/tokenbadger  185.723s     (full, -skip TestCurrentQuotaEndpoint)
ok  github.com/mschulkind-oss/tokenbadger/cmd/tokenbadger  32.465s      (TestExplore|TestBackgroundRefresh -count=50)
ok  github.com/mschulkind-oss/tokenbadger/cmd/tokenbadger  15.730s      (-race, -count=20)
node --test: tests 44 / pass 44 / fail 0
go build ./... → BUILD_OK;  go vet ./internal/quota/ ./cmd/tokenbadger/ → VET_OK
just check-doc-anchors → ok 200, skipped-external 10, skipped-unresolved 14, TOTAL 224, no failures
just check-doc-anchors-selftest → Ran 10 tests ... OK
```

The landing run for `cb40b7e` reported the same nine gates green with
different timings: quota `ok 3.301s`, quota `-race ok 6.836s`, tokenbadger
`ok 153.386s`, Explore/BackgroundRefresh repeats `ok 13.217s`, node `44 pass /
0 fail`, `go build` exit 0, `go vet` exit 0, doc-anchors no failures (205 ok),
selftest `Ran 10 tests OK`.

Two deliberate failures prove the new assertions bite, and were reverted
immediately: reverting the scanner capture fails
`TestBackgroundRefreshCapturesScanAtStart` on its 3.0s deadlock guard, and
setting `ttl: 0` on the two restructured caches fails both wake-empty
assertions. The pre-existing scan-count assertions still pass at `ttl: 0`,
which is exactly the hole the new checks close.

## 7. Git verification

Verbatim output from this worktree at the time of capture:

```console
$ git rev-parse HEAD
e6ce46b79759f519f08d848b52e1ac2974630acd
$ git rev-parse main
e6ce46b79759f519f08d848b52e1ac2974630acd
$ git branch --show-current
pi-subagents/worker-ITEM-56-LAND-TWO-EVIDENCE-DOCS-in-the-repo.-One-commit-on-your-worktree-branch-87a54954-049ba9e-082b-s0-t0
$ git merge-base --is-ancestor e6ce46b main; echo "ancestor exit=$?"
ancestor exit=0
$ git rev-list --left-right --count main...e6ce46b
0	0
$ git show main:cmd/tokenbadger/explore.go | rg -n 'initialDelay := c.initialDelay|scan := c.scan|go func'
139:	initialDelay := c.initialDelay
144:	scan := c.scan
168:	go func() {
```

Reading the proof:

- `rev-parse HEAD` and `rev-parse main` print the same commit: the worktree is
  at `main`'s tip, `e6ce46b`.
- The branch name is a documentation worktree branch, not `main` — this
  re-run happens in a worker worktree whose HEAD equals `main`. The original
  capture recorded `main` as the current branch; the ancestry facts are
  identical.
- `merge-base --is-ancestor e6ce46b main` exits 0, and
  `rev-list --left-right --count main...e6ce46b` prints `0 0`: neither side has
  a commit the other lacks, so `e6ce46b` is reachable from `main` with no
  divergence.
- `git show main:cmd/tokenbadger/explore.go` contains the scan-capture lines at
  139, 144, and 168, so the committed blob on `main` — not just this worktree's
  file — carries the fix.

If `main` has advanced past `e6ce46b` since this record, the sha above is
historical: re-run the ancestry commands and confirm
`git merge-base --is-ancestor e6ce46b main` still exits 0. Ancestry, not
equality, is the durable claim.
