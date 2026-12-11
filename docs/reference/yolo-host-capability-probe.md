---
title: "Systemd yolo host capability probe — --credentials-only detection and launch-path logging"
status: accepted
stage: CURRENT
verified: 2026-12-11
verified_commit: 5548dd2
covers:
  - internal/quota/service.go
  - cmd/tokenbadger/quota.go
tags: [reference, quota, activity, systemd, yolo-host]
summary: "As-built reference for unit-generation-time probing of `yolo host --help` so `tokenbadger.service` and `tokenbadger-activity.service` share one `--credentials-only` capability decision, fall back safely to full host preparation, and log the selected launch path."
vantage:
  status-chip: true
---

# Systemd `yolo host` capability probe — `--credentials-only` detection and launch-path logging

**Status:** Verified 2026-12-11 against `5548dd2` (shipped in `479748b`). Covers the shared `yolo host --help` capability probe, standalone-token help parser, unit comment emission, and install/deploy launch-path logging across both `tokenbadger.service` (`quota watch`) and `tokenbadger-activity.service` (`activity serve`).

At systemd unit generation time, TokenBadger resolves the target `yolo` binary once and probes `<yolo> host --help` to decide whether to emit `--credentials-only`. Both systemd units derive their launch arguments from that same capability decision, degrading safely to full host preparation whenever `yolo` is absent, fails, times out, or does not advertise the flag, and recording the chosen launch path in both the generated unit header and install/deploy CLI output.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Target `yolo` binary resolution | `internal/quota/service.go` | `resolveYolo` |
| Pure help-output parser & bounded probe | `internal/quota/service.go` | `helpAdvertisesCredentialsOnly`, `isCredentialsOnlyBeforeBoundary`, `isCredentialsOnlyAfterBoundary`, `probeYoloHostCredentialsOnly`, `yoloProbeTimeout`, `yoloHostLaunchPathFast`, `yoloHostLaunchPathFull` |
| Quota daemon unit generator & installer | `internal/quota/service.go` | `GenerateUnitWithOptions`, `generateUnitWithLaunchPath`, `InstallWithOptions` |
| Activity service unit generator & deployer | `internal/quota/service.go` | `generateActivityUnit`, `generateActivityUnitWithLaunchPath`, `RunActivityDeploy` |
| CLI `--yolo-host` flag help | `cmd/tokenbadger/quota.go` | `runQuotaService` |
| Deterministic probe & parity unit tests | `internal/quota/service_test.go`, `internal/quota/deploy_test.go`, `internal/quota/quota_test.go`, `cmd/tokenbadger/quota_test.go` | `TestYoloHostCapabilityProbeAndSharedDecision`, `TestGenerateUnitWithYolo`, `TestInstallWithOptions`, `TestServiceUnitGeneration`, `TestQuotaServiceDefaultsYoloHostTrue` |

**Reads with:** [`native-quota-source.md`](native-quota-source.md) (quota daemon credential injection and `--yolo-host` default), [`activity-architecture.md`](../design/activity-architecture.md) (activity service deployment and systemd user unit context), and [`roadmap.md`](../../roadmap.md) (P0 #9).

---

## Invariants and Scope

- **P1. One capability decision for both units.** `tokenbadger.service` (`quota watch`) and `tokenbadger-activity.service` (`activity serve`) resolve `yolo` through `resolveYolo(home)` and probe it through `probeYoloHostCredentialsOnly`, so both services always select the same launch path on a given host.
- **P2. Fail safe to full host preparation.** If `yolo` is absent on the generating machine, fails to execute, exceeds the 2-second timeout, exits non-zero, or emits unparsable help text, unit generation succeeds and omits `--credentials-only` while keeping `--with-credentials all --`.
- **P3. Pure decision, separate effectful shell.** Help-output parsing (`helpAdvertisesCredentialsOnly`) is pure; subprocess execution (`probeYoloHostCredentialsOnly`) is isolated behind a small helper with a package-internal `yoloProbeTimeout` variable so tests verify both launch paths and timeouts deterministically with fake `yolo` binaries.
- **P4. Visible launch path without breaking no-`yolo` fallback.** Whenever `yolo host` wrapping is active, both the generated unit header comment (`# yolo host launch path: <mode>`) and install/deploy output (`yolo host launch path: <mode>`) state the chosen mode verbatim. When `yolo host` wrapping is inactive, no `yolo` comment or launch-path line is emitted.

### Explicit Non-Goals

- **No runtime probing inside systemd `ExecStart`.** Verified across `internal/` and `cmd/` via `rg -n "host.*--help|probeYoloHost" internal/ cmd/`: `probeYoloHostCredentialsOnly` is invoked only during unit generation (`generateUnitWithLaunchPath` and `generateActivityUnitWithLaunchPath` in `internal/quota/service.go`), and neither generated `ExecStart` runs `yolo host --help`.
- **No probing of other `yolo` flags.** Verified across `internal/` and `cmd/` via `rg -n "helpAdvertises|credentialsOnlyFlag|host.*--help" internal/ cmd/`: `probeYoloHostCredentialsOnly` checks only `credentialsOnlyFlag` (`--credentials-only`) via `helpAdvertisesCredentialsOnly`, leaving `--with-credentials all` as the baseline host-preparation invocation.
- **Unchanged `yolo` resolution order.** `resolveYolo` continues to check `PATH` first and fall back to `~/.local/bin/yolo`.

---

## Capability Probe and Launch-Path Contract

A *capability probe* runs `<yolo> host --help` non-interactively at unit generation time and selects one of two *launch paths*:

- **`credentials-only fast path`** (`yoloHostLaunchPathFast`): emits `--credentials-only --with-credentials all --` to `yolo host`.
- **`full host preparation`** (`yoloHostLaunchPathFull`): emits `--with-credentials all --` to `yolo host` without `--credentials-only`.

### Target Binary Resolution

Both unit generators resolve the target `yolo` binary with `resolveYolo(home string) string` in `internal/quota/service.go`:

1. Check `exec.LookPath("yolo")`.
2. If not on `PATH` and `home != ""`, check `filepath.Join(home, ".local", "bin", "yolo")` for a regular executable file (`!info.IsDir() && info.Mode()&0111 != 0`).
3. Otherwise return `""`.

`generateUnitWithLaunchPath` obtains `home` from `os.UserHomeDir()` (ignoring any error by passing `""` so `LookPath` still runs). `RunActivityDeploy` passes its resolved `home` to `resolveYolo(home)`.

### Probing `yolo host --help`

`probeYoloHostCredentialsOnly(yoloPath string) (bool, string)` executes the following steps:

1. **Empty binary path (`yoloPath == ""`):** Does not spawn a subprocess; returns `(false, "full host preparation")`.
2. **Bounded subprocess execution:** Runs `exec.CommandContext(ctx, yoloPath, "host", "--help")` with `yoloProbeTimeout = 2 * time.Second`, `Stdin` unset (non-interactive), capturing combined stdout and stderr via `CombinedOutput()`.
3. **Exit-status check:** If starting the process fails, the 2-second timeout expires, or the command exits non-zero, returns `(false, "full host preparation")`.
4. **Standalone flag-token parsing:** `helpAdvertisesCredentialsOnly(output string) bool` scans combined output for `--credentials-only` as a standalone token:
   - The character immediately before `--credentials-only` (if any) must be whitespace or flag-list punctuation (` `, `\t`, `\r`, `\n`, `,`, `[`, `(`, `|`, `/`, `'`, `"`).
   - The character immediately after `--credentials-only` (if any) must be whitespace or flag-value/list punctuation (` `, `\t`, `\r`, `\n`, `,`, `]`, `)`, `|`, `/`, `'`, `"`, `=`, `:`, `.`, `;`).
   - Accepts standard CLI help forms (`--credentials-only`, `[--credentials-only]`, `-c, --credentials-only`, `--credentials-only=bool`) and rejects lookalikes (`--credentials-only-extra`, `--no-credentials-only`).
5. **Result:** Returns `(true, "credentials-only fast path")` if and only if step 3 succeeded and step 4 matched; otherwise returns `(false, "full host preparation")`.

### Behavior Matrix Across Both Units

Each install/deploy command probes once via its `*WithLaunchPath` helper so the unit file comment and CLI output always agree.

| Unit & generator | Condition | `ExecStart` `yolo host` args | Unit comment | Install / deploy output |
| :--- | :--- | :--- | :--- | :--- |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost == false` | *(none; direct `tokenbadger quota watch`)* | *(none)* | *(unchanged; no launch-path line)* |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost == true`, probe supports `--credentials-only` | `yolo host --credentials-only --with-credentials all --` in both `command -v yolo` and `%h/.local/bin/yolo` branches | `# yolo host launch path: credentials-only fast path` | Appends `yolo host launch path: credentials-only fast path` to `ServiceInstallResult.Message` (both live-systemd and container-fallback paths) |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost == true`, probe absent / failed / unparsable | `yolo host --with-credentials all --` in both `command -v yolo` and `%h/.local/bin/yolo` branches | `# yolo host launch path: full host preparation` | Appends `yolo host launch path: full host preparation` to `ServiceInstallResult.Message` (both live-systemd and container-fallback paths) |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath == ""` | *(none; direct `tokenbadger activity serve`)* | *(none — keeps unit free of `"yolo"`)* | *(unchanged; no launch-path line)* |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath != ""`, probe supports `--credentials-only` | `yoloPath, "host", "--credentials-only", "--with-credentials", "all", "--"` | `# yolo host launch path: credentials-only fast path` | Writes `yolo host launch path: credentials-only fast path` to `out` in `RunActivityDeploy` |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath != ""`, probe absent / failed / unparsable | `yoloPath, "host", "--with-credentials", "all", "--"` | `# yolo host launch path: full host preparation` | Writes `yolo host launch path: full host preparation` to `out` in `RunActivityDeploy` |

### CLI Surface and Concurrency

- **`tokenbadger quota service install` (`cmd/tokenbadger/quota.go`):** `--yolo-host` defaults to `true` with help text `"wrap ExecStart with yolo host (using --credentials-only when supported by the target yolo binary)"`.
- **No shared probe cache:** Verified across `internal/quota/service.go` via `rg -n "^var " internal/quota/service.go`: `yoloProbeTimeout` (`2 * time.Second`) is the sole package-level variable, so `probeYoloHostCredentialsOnly` holds no cached state and concurrent CLI invocations run independent 2-second-bounded probes.

---

## Operational Notes

- **Upgrading `yolo` after install:** If a host upgrades `yolo` to a version supporting `--credentials-only` after units were generated, re-running `tokenbadger quota service install` or `tokenbadger activity deploy` re-probes and upgrades the unit; `# yolo host launch path: ...` in the unit file makes the active mode immediately inspectable.
- **Hung or broken `yolo` binaries:** Bounded by the 2-second context timeout; unit generation degrades to `"full host preparation"` rather than stalling or failing installation.
- **Direct no-`yolo` invariant:** Omitting the `# yolo host launch path:` comment when `yolo host` wrapping is inactive preserves the guarantee that a direct no-`yolo` activity unit contains no `"yolo"` references.

---

## Settled Decisions

All entries below were designer decisions derived from the operator request (`TOKENBADGER-2-restore-credentials-only-with-probe`) and verified in the shipped code; the owner may overturn any of them.

| ID | Decision | Rationale | Date | Where built |
| :--- | :--- | :--- | :--- | :--- |
| **D1** | Resolve the target `yolo` binary for both units with `resolveYolo(home)` and probe `<yolo> host --help` with a 2-second timeout. *(Designer decision from operator request, overturnable by owner.)* | Keeps both systemd units on one capability decision and prevents hung binaries from stalling unit generation. | 2026-12-10 | `internal/quota/service.go` |
| **D2** | Match `--credentials-only` as a standalone flag token in combined stdout/stderr, and degrade to `"full host preparation"` on absence, non-zero exit, timeout, or unparsable output. *(Designer decision from operator request, overturnable by owner.)* | Avoids false positives on similarly named flags and prevents installation failures on older hosts or containers without `yolo`. | 2026-12-10 | `internal/quota/service.go` |
| **D3** | Emit `# yolo host launch path: <mode>` in generated units and log the same mode in `InstallWithOptions` and `RunActivityDeploy` output whenever `yolo host` wrapping is active, omitting the comment when `yolo host` is not used. *(Designer decision from operator request, overturnable by owner.)* | Makes the chosen launch path visible in both `quota service cat` and install/deploy output while preserving the no-`yolo` fallback unit invariant. | 2026-12-10 | `internal/quota/service.go`, `cmd/tokenbadger/quota.go` |
