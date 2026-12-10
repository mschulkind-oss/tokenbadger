---
title: "Probe yolo host --help Before Emitting --credentials-only in Systemd Units"
date: 2026-12-10
status: accepted
stage: DECIDED
next: "Implement the shared yolo host capability probe and launch-path logging in internal/quota/service.go and update unit tests"
tags: [design, quota, activity, systemd, yolo-host]
summary: "Specifies unit-generation-time probing of `yolo host --help` so both `tokenbadger.service` and `tokenbadger-activity.service` share one capability decision for `--credentials-only`, fall back safely to full host preparation when absent or unparsable, and log the chosen launch path."
vantage:
  status-chip: true
---

# Probe `yolo host --help` Before Emitting `--credentials-only` in Systemd Units

**Status:** 2026-12-10 (verified against `1ac3c2a`). Nothing built.

> **In short.** At systemd unit generation time, TokenBadger probes `<yolo> host --help` once on the resolved `yolo` binary and uses that single capability decision for both `tokenbadger.service` (`quota watch`) and `tokenbadger-activity.service` (`activity serve`), emitting `--credentials-only` only when the flag is explicitly advertised and logging the chosen launch path in unit comments and install output.

**Why it matters.** Both systemd units currently hardcode `--credentials-only`, which breaks service startup on hosts running an older `yolo` binary that does not recognize the flag, while blindly removing `--credentials-only` regresses startup speed on hosts that support it.

**The shape.** One shared capability probe in `internal/quota/service.go` resolves the target `yolo` binary, runs a bounded `yolo host --help` check, classifies the launch path as either `"credentials-only fast path"` or `"full host preparation"`, and feeds both unit generators and their install/deploy output.

**Cost.** Adds one short-lived subprocess invocation (bounded to 2 seconds) during unit generation and service installation when `yolo host` wrapping is enabled. Existing direct no-`yolo` fallback behavior is unchanged.

**Start at [§3](#3-capability-probe-and-launch-path-contract)** — the shared resolution, probing, parsing, and fallback rules. Unit formatting and logging fall out of it.

**Needs your ruling:** None.

**Reads with:** [`yolo-host-capability-probe-plan.md`](yolo-host-capability-probe-plan.md) (companion implementation plan), [Activity Architecture](activity-architecture.md) (deployment and systemd user unit context).

---

## 1. Principles and Non-Goals

### Principles

- **P1. One capability decision for both units.** `tokenbadger.service` (`quota watch`) and `tokenbadger-activity.service` (`activity serve`) must derive `--credentials-only` support from the same target binary resolution and help-output probe so the two services never disagree on a host.
- **P2. Fail safe to full host preparation.** If `yolo` is absent on the generating machine, fails to execute, times out, exits non-zero, or emits unparsable help text, unit generation succeeds and omits `--credentials-only` rather than failing installation or emitting an unsupported flag.
- **P3. Pure decision, separate effectful shell.** Parsing help output and rendering unit templates are pure functions; subprocess execution (`yolo host --help`) is isolated behind a small probe helper so tests verify both launch paths deterministically without depending on host `PATH`.
- **P4. Visible launch path without breaking no-`yolo` fallback.** Whenever a unit uses `yolo host`, both the generated unit comment and install/deploy output state the chosen launch path verbatim (`"credentials-only fast path"` vs `"full host preparation"`). When `yolo host` is not used, no `yolo` comment is emitted.

### Non-Goals

- **Runtime probing inside systemd `ExecStart`.** Probing happens at unit generation time, not on every service restart.
- **Probing other `yolo` flags.** Only `--credentials-only` is probed; `--with-credentials all` remains the baseline host-preparation invocation.
- **Changing `yolo` resolution order.** `resolveYolo` continues to prefer `PATH` and fall back to `~/.local/bin/yolo`.

---

## 2. Current State and the Gap

Verified on 2026-12-10 against `1ac3c2a` by direct inspection of `internal/quota/service.go`, `internal/quota/service_test.go`, `internal/quota/deploy_test.go`, `cmd/tokenbadger/quota.go`, and `internal/activitycli/deploy.go`:

1. **`tokenbadger.service` hardcodes `--credentials-only`:** `GenerateUnitWithOptions` in `internal/quota/service.go` emits `/bin/sh -c 'if command -v yolo ...; then exec yolo host --credentials-only --with-credentials all -- ...; elif [ -x %h/.local/bin/yolo ]; then exec %h/.local/bin/yolo host --credentials-only --with-credentials all -- ...; else exec ...; fi'` unconditionally whenever `opts.UseYoloHost` is true, without resolving or probing `yolo`.
2. **`tokenbadger-activity.service` hardcodes `--credentials-only`:** `generateActivityUnit` in `internal/quota/service.go` appends `yoloPath, "host", "--credentials-only", "--with-credentials", "all", "--"` unconditionally whenever `yoloPath` (from `resolveYolo(home)` in `RunActivityDeploy`) is non-empty.
3. **No launch-path logging:** Neither generated unit file nor `InstallWithOptions` / `RunActivityDeploy` records whether `"credentials-only fast path"` or `"full host preparation"` was selected.
4. **Tests assume unconditional `--credentials-only`:** `TestGenerateUnit`, `TestGenerateUnitWithOptions_UseYoloHost`, and `TestInstallWithOptions` in `internal/quota/service_test.go`, plus `TestGenerateUnitWithYolo` in `internal/quota/deploy_test.go`, assert `--credentials-only` without configuring a fake `yolo` binary. In addition, `TestGenerateUnitWithYolo` (`fallback without yolo`) asserts that a direct no-`yolo` activity unit contains no `"yolo"` substring at all.

---

## 3. Capability Probe and Launch-Path Contract

A *capability probe* is a non-interactive invocation of `<yolo> host --help` at unit generation time to determine whether the target `yolo` binary supports `--credentials-only`. The probe selects one of two *launch paths*:

- **`credentials-only fast path`**: passes `--credentials-only --with-credentials all --` to `yolo host` (skips full host environment setup when `yolo` supports credential-only forwarding).
- **`full host preparation`**: passes `--with-credentials all --` to `yolo host` without `--credentials-only`.

### 3.1 Target Binary Resolution

Both unit generators resolve the target `yolo` binary with the existing `resolveYolo(home string) string` helper in `internal/quota/service.go`:

1. Check `exec.LookPath("yolo")`.
2. If not on `PATH` and `home != ""`, check `filepath.Join(home, ".local", "bin", "yolo")` for a regular executable file (`!info.IsDir() && info.Mode()&0111 != 0`).
3. Otherwise return `""`.

`GenerateUnitWithOptions` obtains `home` from `os.UserHomeDir()` (ignoring error by passing `""` so `LookPath` still runs). `RunActivityDeploy` continues to pass its resolved `home` to `resolveYolo(home)`.

### 3.2 Probing `yolo host --help`

When a unit needs a `yolo host` capability decision:

1. **Empty binary path (`yoloPath == ""`):** Do not spawn a subprocess; return `"full host preparation"` (`supportsCredentialsOnly = false`).
2. **Subprocess execution:** Execute `exec.CommandContext(ctx, yoloPath, "host", "--help")` with a `2s` timeout (`context.WithTimeout`), `Stdin` unset (non-interactive), capturing combined stdout and stderr via `CombinedOutput()`.
3. **Exit-status check:** If the command fails to start, exceeds the `2s` timeout, or exits non-zero, return `"full host preparation"` (`supportsCredentialsOnly = false`).
4. **Pure help-output parsing:** Scan the combined output for `--credentials-only` as a standalone flag token. A match counts only when the character immediately before `--credentials-only` (if any) is whitespace or flag-list punctuation (` `, `\t`, `\r`, `\n`, `,`, `[`, `(`, `|`, `/`, `'`, `"`) and the character immediately after (if any) is whitespace or flag-value/list punctuation (` `, `\t`, `\r`, `\n`, `,`, `]`, `)`, `|`, `/`, `'`, `"`, `=`, `:`, `.`, `;`). This accepts standard CLI help formats (`--credentials-only`, `[--credentials-only]`, `-c, --credentials-only`, `--credentials-only=bool`) while rejecting unrelated flags such as `--credentials-only-extra` or `--no-credentials-only`.
5. **Result:** Return `"credentials-only fast path"` (`supportsCredentialsOnly = true`) if and only if step 3 succeeded and step 4 matched; otherwise return `"full host preparation"`.

### 3.3 Behavior Matrix Across Both Units

| Unit & generator | Condition | `ExecStart` `yolo host` args | Unit comment | Install / deploy output |
| :--- | :--- | :--- | :--- | :--- |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost == false` | *(none; direct `tokenbadger quota watch`)* | *(none)* | *(unchanged; no launch-path line)* |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost == true`, probe supports `--credentials-only` | `yolo host --credentials-only --with-credentials all --` in both `command -v yolo` and `%h/.local/bin/yolo` branches | `# yolo host launch path: credentials-only fast path` | Appends `yolo host launch path: credentials-only fast path` to `ServiceInstallResult.Message` |
| `tokenbadger.service` (`GenerateUnitWithOptions`) | `UseYoloHost == true`, probe absent / failed / unparsable | `yolo host --with-credentials all --` in both `command -v yolo` and `%h/.local/bin/yolo` branches | `# yolo host launch path: full host preparation` | Appends `yolo host launch path: full host preparation` to `ServiceInstallResult.Message` |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath == ""` | *(none; direct `tokenbadger activity serve`)* | *(none — keeps unit free of `"yolo"`)* | *(unchanged; no launch-path line)* |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath != ""`, probe supports `--credentials-only` | `yoloPath, "host", "--credentials-only", "--with-credentials", "all", "--"` | `# yolo host launch path: credentials-only fast path` | Writes `yolo host launch path: credentials-only fast path` to `out` in `RunActivityDeploy` |
| `tokenbadger-activity.service` (`generateActivityUnit`) | `yoloPath != ""`, probe absent / failed / unparsable | `yoloPath, "host", "--with-credentials", "all", "--"` | `# yolo host launch path: full host preparation` | Writes `yolo host launch path: full host preparation` to `out` in `RunActivityDeploy` |

### 3.4 CLI Help and Deterministic Testing Seam

- **CLI flag help:** Update the `--yolo-host` flag description in `runQuotaService` (`cmd/tokenbadger/quota.go`) from claiming unconditional `--credentials-only` to stating that it wraps `ExecStart` with `yolo host` (using `--credentials-only` when supported by the target `yolo` binary).
- **Deterministic testing seam:** Keep the probe behind a package-internal helper (or an injectable probe function) and keep help-output parsing pure so unit tests in `internal/quota/service_test.go` and `internal/quota/deploy_test.go` test:
  1. `yolo host --help` advertising `--credentials-only` → `"credentials-only fast path"` in both units and logs.
  2. `yolo host --help` omitting `--credentials-only` → `"full host preparation"` in both units and logs.
  3. `yolo host --help` exiting non-zero or timing out → `"full host preparation"` without error.
  4. `yolo` absent from `PATH` and `~/.local/bin/yolo` → `"full host preparation"` for `tokenbadger.service` (`UseYoloHost: true`) and direct no-`yolo` `ExecStart` (with no `"yolo"` text) for `tokenbadger-activity.service`.
  5. Both units matching the same capability decision for the same fake `yolo` binary.
- **Concurrency and ordering:** Unit generation and installation are infrequent operator-invoked CLI operations with no shared mutable probe cache; each generation runs a fresh bounded probe, so concurrent invocations are independent and safe.

---

## 4. Alternatives Considered

1. **Probe `yolo host --help` at service start inside `ExecStart` shell script.** Rejected: adds subprocess latency and shell-parsing fragility on every systemd restart, and cannot be applied cleanly to `tokenbadger-activity.service`, which invokes `ExecStart` directly without `/bin/sh -c`.
2. **Parse `yolo --version` and compare semver.** Rejected: couples TokenBadger to `yolo` release numbering and breaks on dev/untagged builds; probing `yolo host --help` directly tests the flag capability requested.
3. **Fail unit generation when `yolo host --help` fails or `yolo` is absent.** Rejected: breaks unit generation in containers, CI, and older hosts where `tokenbadger quota service install` writes host helper scripts or degrades cleanly to full host preparation.

---

## 5. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| A host upgrades `yolo` after unit generation, leaving an older unit on `"full host preparation"`. | Re-running `tokenbadger quota service install` or `tokenbadger activity deploy` re-probes and upgrades the unit; the unit comment makes the active launch path immediately inspectable. |
| A broken or hung `yolo` binary stalls unit generation indefinitely. | Bound `yolo host --help` with a 2-second context timeout and degrade to `"full host preparation"` on timeout. |
| Emitting a `yolo` comment when `yolo` is disabled/absent breaks existing no-`yolo` unit assertions. | Emit `# yolo host launch path: ...` only when `yolo host` wrapping is active (`opts.UseYoloHost` for quota watch; `yoloPath != ""` for activity serve). |

---

## 6. What Done Looks Like

- On a host (or test `PATH`) where `yolo host --help` advertises `--credentials-only`, both `tokenbadger quota service cat` / `install` and `tokenbadger activity deploy` emit `--credentials-only --with-credentials all --`, include `# yolo host launch path: credentials-only fast path` in the unit file, and report `credentials-only fast path` in install/deploy output.
- On a host (or test `PATH`) where `yolo` is absent, `yolo host --help` fails/times out, or `--credentials-only` is absent from help output, both units omit `--credentials-only` while keeping `--with-credentials all --` (when `yolo host` is enabled), include `# yolo host launch path: full host preparation`, and report `full host preparation` in install/deploy output.
- Direct no-`yolo` units (`UseYoloHost: false` for quota watch; `yoloPath == ""` for activity serve) remain free of `yolo host` arguments and `yolo` comments.

---

## 7. Decision Ledger

All entries below are designer decisions derived from the operator request (`TOKENBADGER-2-restore-credentials-only-with-probe`) and existing `internal/quota/service.go` behavior; the owner may overturn any of them.

| ID | Decision | Rationale | Date | Provenance |
| :--- | :--- | :--- | :--- | :--- |
| **D1** | Resolve the target `yolo` binary for both units with `resolveYolo(home)` and probe `<yolo> host --help` with a 2-second timeout. | Keeps both systemd units on one capability decision and prevents hung binaries from stalling unit generation. | 2026-12-10 | Designer decision from operator request (overturnable by owner) |
| **D2** | Match `--credentials-only` as a standalone flag token in combined stdout/stderr, and degrade to `"full host preparation"` on absence, non-zero exit, timeout, or unparsable output. | Avoids false positives on similarly named flags and prevents installation failures on older hosts or containers without `yolo`. | 2026-12-10 | Designer decision from operator request (overturnable by owner) |
| **D3** | Emit `# yolo host launch path: <mode>` in generated units and log the same mode in `InstallWithOptions` and `RunActivityDeploy` output whenever `yolo host` wrapping is active, omitting the comment when `yolo host` is not used. | Makes the chosen launch path visible in both `quota service cat` and install/deploy output while preserving the no-`yolo` fallback unit invariant. | 2026-12-10 | Designer decision from operator request (overturnable by owner) |
