---
title: "Telemetry scan-cache persist-gate red/green transcript"
status: accepted
date: 2026-10-17
summary: "Shown failure (not asserted): deleting the `if !c.backgroundPersist` gate in summaryLocked makes TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns fail; the gate is restored byte-identical, so this is a transcript, not a code change."
---

# Telemetry scan-cache persist-gate red/green transcript

**Claim.** While a background warmer owns the telemetry scan cache, a
request-initiated read must advance the in-memory summary but must not
rewrite the on-disk snapshot. `TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns`
(in `internal/quota/telemetry_scan_cache_test.go`) pins that: it grows the
source past `telemetryCachePersistMinDelta` so a persisting read would rewrite
the snapshot, performs a request read, and asserts the snapshot bytes and mtime
are unchanged. The guard that makes this true is the `if !c.backgroundPersist`
gate around `persistLocked` in `summaryLocked`
(`internal/quota/telemetry_scan_cache.go`). Deleting that gate must turn the
test red.

The demo below removes the gate, shows the failing run, restores the gate
byte-identical, and shows the passing run. The source is **unchanged** apart
from the one-line pointer comment in the test (and this doc), so the artifact
is a transcript of a temporary edit, not a code change.

Captured on 2026-10-17 against commit
`a026bad87440740eb66035b1838037169cdc33de`.

## Commands

```bash
go test ./internal/quota/ -run '^TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns$' -count=1 -v
git diff internal/quota/telemetry_scan_cache.go
sha256sum internal/quota/telemetry_scan_cache.go internal/quota/telemetry_scan_cache_test.go
git hash-object internal/quota/telemetry_scan_cache.go internal/quota/telemetry_scan_cache_test.go
```

## Temporary removal

```diff
diff --git a/internal/quota/telemetry_scan_cache.go b/internal/quota/telemetry_scan_cache.go
index 3a89530..b915a53 100644
--- a/internal/quota/telemetry_scan_cache.go
+++ b/internal/quota/telemetry_scan_cache.go
@@ -384,9 +384,7 @@ func (c *TelemetryScanCache) summaryLocked(path string) (*telemetrySummary, bool
 	}
 
 	e.dev, e.ino, e.mtime = dev, ino, mtime
-	if !c.backgroundPersist {
-		c.persistLocked(path, e)
-	}
+	c.persistLocked(path, e)
 	return e, true, nil
 }
```

## RED: failing run with the gate removed

```text
$ go test ./internal/quota/ -run '^TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns$' -count=1 -v
=== RUN   TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns
    telemetry_scan_cache_test.go:795: request read rewrote the snapshot while the warmer owns persisting: mtime 2026-10-17 17:27:15.902764449 -0400 EDT -> 2026-10-17 17:27:16.107034158 -0400 EDT, size 293 -> 912156
--- FAIL: TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns (0.24s)
FAIL
FAIL	github.com/mschulkind-oss/tokenbadger/internal/quota	0.261s
FAIL
```

(The `telemetry_scan_cache_test.go:795` line number is from the capture commit,
before this run added the one-line pointer comment below; the comment adds one
line above it, so the same call now sits at `:796`.)

## GREEN: passing run after restoring the gate

```text
$ go test ./internal/quota/ -run '^TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns$' -count=1 -v
=== RUN   TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns
--- PASS: TestTelemetryScanCacheRequestReadDoesNotPersistWhenWarmerOwns (0.13s)
PASS
ok  	github.com/mschulkind-oss/tokenbadger/internal/quota	0.134s
```

## Hashes

The gate was restored by writing the pre-removal bytes back verbatim; the
before-removal and after-restore hashes match exactly. The test file was not
touched by the experiment, so its hash is identical across it too (the final
commit adds one pointer comment line to that file, which is not part of this
before/after pair).

| File | sha256 before | sha256 after | git blob before | git blob after |
| :--- | :--- | :--- | :--- | :--- |
| `internal/quota/telemetry_scan_cache.go` | `4cb2df04e1067f8c2e663145c8cce285752ef32b7003451b4ec222301aae9e18` | `4cb2df04e1067f8c2e663145c8cce285752ef32b7003451b4ec222301aae9e18` | `3a89530569a8548a00279f0a0fc47eb5e8f54c3d` | `3a89530569a8548a00279f0a0fc47eb5e8f54c3d` |
| `internal/quota/telemetry_scan_cache_test.go` | `bc7193a6b0848472225235881197f1baff4fe1bfc85a9f26c1a2c1bbad616af1` | `bc7193a6b0848472225235881197f1baff4fe1bfc85a9f26c1a2c1bbad616af1` | `4623f3a835bfe2591d49ef314903f7238bc2d00f` | `4623f3a835bfe2591d49ef314903f7238bc2d00f` |

`git diff --stat internal/quota/telemetry_scan_cache.go` after restore printed
nothing: the gate is byte-identical to `a026bad`.
