---
title: "Systemd yolo host capability probe"
status: accepted
stage: CURRENT
verified: 2026-12-11
verified_commit: 369fbbb
covers:
  - internal/quota/service.go
  - cmd/tokenbadger/quota.go
tags: [reference, quota, activity, systemd, yolo-host]
summary: "As-built reference for TokenBadger's unit-generation-time yolo host --help capability probe, which selects one shared --credentials-only launch path for both tokenbadger.service and tokenbadger-activity.service, degrades safely to full host preparation, and logs the chosen mode."
vantage:
  status-chip: true
---

# Systemd `yolo host` capability probe

**Status:** Verified 2026-12-11 against `369fbbb`. Unit tests in `internal/quota` and `cmd/tokenbadger` verify both launch paths, standalone flag parsing, timeout/non-zero fallback, absent-binary behavior, and shared-decision parity across both systemd units.

At systemd unit generation time, TokenBadger resolves the target `yolo` binary once and probes `<yolo> host --help` to determine whether `--credentials-only` is supported. Both `tokenbadger.service` (`quota watch`) and `tokenbadger-activity.service` (`activity serve`) consume that same capability decision, emit `--credentials-only` only when explicitly advertised, degrade safely to full host preparation otherwise, and record the chosen launch path in unit comments and install/deploy output.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Binary resolution, help probe & token parser | `internal/quota` (`service.go`) | `resolveYolo`, `probeYoloHostCredentialsOnly`, `helpAdvertisesCredentialsOnly` |
| Quota daemon unit generator & installer | `internal/quota` (`service.go`) | `GenerateUnit`, `GenerateUnitWithOptions`, `InstallWithOptions`, `UnitOptions`, `ServiceInstallResult` |
| Activity daemon unit generator & deployer | `internal/quota` (`service.go`) | `generateActivityUnit`, `RunActivityDeploy`, `ActivityDeployOptions`, `ActivityUnitName` |
| Quota service CLI flag surface | `cmd/tokenbadger` (`quota.go`) | `runQuotaService` (`--yolo-host`) |

**Reads with:** [`native-quota-source.md`](native-quota-source.md) (quota daemon credential provenance and systemd installation), [`tokenbadger-architecture.md`](tokenbadger-architecture.md) (overall service topology), and [`activity-architecture.md`](../design/activity-architecture.md) (activity daemon deployment context).

---

## Principles and invariants

### Principles

- **P1. One capability decision for both units.** `tokenbadger.service` (`quota watch`) and `tokenbadger-activity.service` (`activity serve`) derive `--credentials-only` support from the same target binary resolution and help-output probe so the two services never disagree on a host.
- **P2. Fail safe to full host preparation.** If `yolo` is absent on the generating machine, fails to execute, times out, exits non-zero, or emits unparsable help text, unit generation succeeds and omits `--credentials-only` rather than failing installation or emitting an unsupported flag.
- **P3. Pure decision, separate effectful shell.** Parsing help output and rendering unit templates are pure functions; subprocess execution (`yolo host --help`) is isolated behind a small probe helper so tests verify both launch paths deterministically without depending on host `PATH`.
- **P4. Visible launch path without breaking no-`yolo` fallback.** Whenever a unit uses `yolo host`, both the generated unit comment and install/deploy output state the chosen launch path verbatim. When `yolo host` is not used, no `yolo` comment or launch-path line is emitted.

### Invariants

- **Probe once per install or deploy.** `InstallWithOptions` and `RunActivityDeploy` each generate the unit and capture its launch path in a single call (`generateUnitWithLaunchPath` and `generateActivityUnitWithLaunchPath`), so the unit header comment and CLI output never disagree.
- **No cross-invocation probe cache.** Each unit generation runs a fresh bounded probe with no shared mutable state, making concurrent invocations independent and ensuring a re-run after upgrading `yolo` immediately picks up new flags.
- **No `yolo` text in direct units.** When `UseYoloHost` is false for `tokenbadger.service` or no `yolo` binary is resolved for `tokenbadger-activity.service`, the generated unit contains neither `yolo host` arguments nor a `# yolo host launch path:` comment.

### Non-goals

- **Runtime probing inside systemd `ExecStart`.** Probing happens at unit generation time, never on every service restart.
- **Probing other `yolo` flags.** Only `--credentials-only` is probed. Activity uses `--with-credentials all`; quota resolves its credential list from [host policy and the generated default](native-quota-source.md#host-owned-quota-service-grants).
- **Changing `yolo` resolution order.** `resolveYolo` continues to prefer `PATH` and fall back to the user's local bin directory.

---

## How it works

A **capability probe** *(coined here)* is a bounded, non-interactive invocation of `<yolo> host --help` at unit generation time to test whether the target `yolo` binary advertises `--credentials-only`. It is not a runtime check inside `ExecStart` and not a version-number comparison.

A **launch path** *(coined here)* is the `yolo host` invocation mode chosen by the capability probe for a generated systemd unit (as distinct from direct execution without `yolo`):

- **Credentials-only fast path** — passes `--credentials-only` and a credential list to `yolo host`, skipping full host environment setup when the target binary advertises the flag.
- **Full host preparation** — passes the same credential list without `--credentials-only`, keeping service startup compatible with older `yolo` binaries and hosts where `yolo` cannot be probed.

Activity's list is `all`. Quota passes one quoted argument from
`TOKENBADGER_YOLO_GRANTS`, falling back to the generated default. See
[host-owned quota service grants](native-quota-source.md#host-owned-quota-service-grants)
for precedence, legacy opt-in preservation, and migration.

```mermaid
flowchart LR
    Resolve["resolveYolo(home)<br/>(PATH, then local bin)"] --> Check{"yoloPath empty?"}
    Check -->|yes| Full["full host preparation<br/>(no subprocess)"]
    Check -->|no| Probe["exec &lt;yolo&gt; host --help<br/>(bounded timeout, combined output)"]
    Probe -->|"error / timeout / non-zero"| Full
    Probe -->|"exit 0"| Parse["helpAdvertisesCredentialsOnly<br/>(standalone flag token)"]
    Parse -->|match| Fast["credentials-only fast path<br/>(--credentials-only plus credential list)"]
    Parse -->|"no match"| Full
```

### Target binary resolution

Both unit generators resolve the target `yolo` binary through `resolveYolo` in `internal/quota`:

1. Look up `yolo` on `PATH` via `exec.LookPath`.
2. If not found on `PATH` and a home directory is available, check the user-local `yolo` path for a regular, executable file.
3. Otherwise return an empty path.

`generateUnitWithLaunchPath` obtains the home directory from `os.UserHomeDir`, falling back to an empty string on error so `PATH` lookup still runs. `RunActivityDeploy` resolves the home directory once and passes the result of `resolveYolo` into `generateActivityUnitWithLaunchPath`, which also rejects paths containing NUL or newline characters before probing.

### Subprocess probe and standalone flag parsing

When a unit requires a `yolo host` capability decision, `probeYoloHostCredentialsOnly` runs:

1. **Empty binary path:** returns full host preparation immediately without spawning a subprocess.
2. **Bounded execution:** runs `<yolo> host --help` under a short single-digit-second context timeout (long enough for a local CLI help invocation, short enough that a wedged binary degrades cleanly instead of hanging unit generation), with standard input unset and stdout/stderr combined.
3. **Exit check:** any start error, timeout, or non-zero exit returns full host preparation.
4. **Standalone token match:** `helpAdvertisesCredentialsOnly` scans combined output for `--credentials-only` bounded on the left by start-of-output, whitespace, or opening/list punctuation, and on the right by end-of-output, whitespace, or closing/value/list punctuation. This accepts standard help formats (bare flag, bracketed optional flag, comma-separated short/long list, `=value` syntax) while rejecting lookalikes such as `--credentials-only-extra` or `--no-credentials-only`.
5. **Decision:** returns the credentials-only fast path if and only if step 3 succeeded and step 4 matched; otherwise returns full host preparation.

> [!WARNING]
> Do not replace the standalone token boundary check with `strings.Contains(output, "--credentials-only")`. Substring matching false-positives on flags like `--credentials-only-extra` or `--no-credentials-only`.

> [!WARNING]
> Do not move probing into `ExecStart` shell logic or switch to parsing `yolo --version`. Runtime shell probing adds latency and fragility on every systemd restart (and `tokenbadger-activity.service` invokes `ExecStart` directly without `/bin/sh -c`), while version parsing couples TokenBadger to `yolo` release numbering and breaks on untagged builds.

### Behavior across both systemd units

| Unit & generator | Condition | `ExecStart` `yolo host` arguments | Unit header comment | Install / deploy output |
| :--- | :--- | :--- | :--- | :--- |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost` is `false` | *(none; direct `tokenbadger quota watch`)* | *(none)* | *(unchanged; no launch-path line)* |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost` is `true`, probe matches | `--credentials-only` plus the quoted host-policy/default credential list in both `PATH` and local-bin shell branches | Fast-path comment | Appends fast-path line to `ServiceInstallResult.Message` |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost` is `true`, probe absent / failed / unmatched | Quoted host-policy/default credential list without `--credentials-only` in both shell branches | Full-prep comment | Appends full-prep line to `ServiceInstallResult.Message` |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath` is empty | *(none; direct `tokenbadger activity serve`)* | *(none — keeps unit free of `"yolo"`)* | *(unchanged; no launch-path line)* |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath` non-empty, probe matches | `yoloPath`, `"host"`, `"--credentials-only"`, `"--with-credentials"`, `"all"`, `"--"` | Fast-path comment | Writes fast-path line to deploy output |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath` non-empty, probe absent / failed / unmatched | `yoloPath`, `"host"`, `"--with-credentials"`, `"all"`, `"--"` | Full-prep comment | Writes full-prep line to deploy output |

`InstallWithOptions` appends the launch-path line to `ServiceInstallResult.Message` in both the live-systemd path and the container host-helper-script fallback path whenever `UseYoloHost` is `true`.

### Failure modes and operational notes

- **Upgrading `yolo` after unit generation:** an existing unit generated before `yolo` gained `--credentials-only` stays on full host preparation until the operator re-runs `tokenbadger quota service install` or `tokenbadger activity deploy`. The unit header comment makes the active mode directly inspectable via `tokenbadger quota service cat` or the installed unit file.
- **Container or CI generation without `yolo`:** `tokenbadger.service` (`UseYoloHost: true`) succeeds and emits full host preparation so host helper scripts remain valid; `tokenbadger-activity.service` omits `yolo` entirely.
- **Hung or broken `yolo` binary:** the bounded probe timeout prevents unit generation from stalling and degrades cleanly to full host preparation without returning an error.

---

## Current values

Verified at `369fbbb`. The prose above explains what each setting is for; this table is the single home for the exact values.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Probe timeout | `2s` | `yoloProbeTimeout` in `internal/quota/service.go` |
| Fast-path mode string | `"credentials-only fast path"` | `yoloHostLaunchPathFast` in `internal/quota/service.go` |
| Full-preparation mode string | `"full host preparation"` | `yoloHostLaunchPathFull` in `internal/quota/service.go` |
| Unit header comment format | `# yolo host launch path: <mode>` | `generateUnitWithLaunchPath`, `generateActivityUnitWithLaunchPath` in `internal/quota/service.go` |
| Install / deploy log line format | `yolo host launch path: <mode>` | `InstallWithOptions`, `RunActivityDeploy` in `internal/quota/service.go` |
| Fallback `yolo` binary path | `~/.local/bin/yolo` | `resolveYolo` in `internal/quota/service.go` |
| Quota unit name | `tokenbadger.service` | `ServiceFile` in `internal/quota/service.go` |
| Activity unit name | `tokenbadger-activity.service` | `ActivityUnitName` in `internal/quota/service.go` |
| Quota service `--yolo-host` default | `true` | `runQuotaService` in `cmd/tokenbadger/quota.go` |
| Left token boundary characters | space, `\t`, `\r`, `\n`, `,`, `[`, `(`, `\|`, `/`, `'`, `"` | `isYoloFlagBeforeChar` in `internal/quota/service.go` |
| Right token boundary characters | space, `\t`, `\r`, `\n`, `,`, `]`, `)`, `\|`, `/`, `'`, `"`, `=`, `:`, `.`, `;` | `isYoloFlagAfterChar` in `internal/quota/service.go` |

---

## Settled Decisions

All entries below were designer decisions derived from the operator request (`TOKENBADGER-2-restore-credentials-only-with-probe`) and verified in the shipped code; the owner may overturn any of them.

| ID | Decision | Rationale | Date | Where built |
| :--- | :--- | :--- | :--- | :--- |
| **D1** | Resolve the target `yolo` binary for both units with `resolveYolo(home)` and probe `<yolo> host --help` with a 2-second timeout. *(Designer decision from operator request, overturnable by owner.)* | Keeps both systemd units on one capability decision and prevents hung binaries from stalling unit generation. | 2026-12-10 | `internal/quota/service.go` |
| **D2** | Match `--credentials-only` as a standalone flag token in combined stdout/stderr, and degrade to `"full host preparation"` on absence, non-zero exit, timeout, or unparsable output. *(Designer decision from operator request, overturnable by owner.)* | Avoids false positives on similarly named flags and prevents installation failures on older hosts or containers without `yolo`. | 2026-12-10 | `internal/quota/service.go` |
| **D3** | Emit `# yolo host launch path: <mode>` in generated units and log the same mode in `InstallWithOptions` and `RunActivityDeploy` output whenever `yolo host` wrapping is active, omitting the comment when `yolo host` is not used. *(Designer decision from operator request, overturnable by owner.)* | Makes the chosen launch path visible in both `quota service cat` and install/deploy output while preserving the no-`yolo` fallback unit invariant. | 2026-12-10 | `internal/quota/service.go`, `cmd/tokenbadger/quota.go` |
