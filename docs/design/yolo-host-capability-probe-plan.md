---
title: "Plan: Probe yolo host --help Before Emitting --credentials-only in Systemd Units"
date: 2026-12-10
status: accepted
stage: DECIDED
planning-actions: none
next: "s1: implement shared yolo host --help capability probe, launch-path unit comments, and install/deploy logging in internal/quota/service.go and update CLI help and tests"
depends-on: [yolo-host-capability-probe.md]
---

# Plan: Probe `yolo host --help` Before Emitting `--credentials-only` in Systemd Units

**Status:** 2026-12-10. Completed against the tree, written against `b479075`.
**Design:** [`yolo-host-capability-probe.md`](yolo-host-capability-probe.md).
Precedence: the design wins on behavior, the tree wins on fact (cosmetic drift only), this file is advice and is the first thing to be wrong.

**Stop and report; do not commit** when: a test does not fail the way the task predicted; a named file is dirty with someone else's work; a named symbol is gone; the fix needs a file outside the task's fence; a gate fails outside the task's scope.

## Map

| Path | Change |
| :--- | :--- |
| `internal/quota/service.go` | Add pure `--credentials-only` help-output parser and 2s-bounded `<yolo> host --help` capability probe; wire shared capability decision, `# yolo host launch path: <mode>` unit comment, and install/deploy output logging into `GenerateUnitWithOptions` (`~42-100`), `InstallWithOptions` (`~139-249`), `generateActivityUnit` (`~465-495`), and `RunActivityDeploy` (`~497-552`) |
| `internal/quota/service_test.go` | Rewrite `TestGenerateUnit` (`~10`), `TestGenerateUnitWithOptions_UseYoloHost` (`~39`), and `TestInstallWithOptions` (`~63`) to use deterministic fake `yolo` binaries; add unit tests for pure help-output parsing, timeout/non-zero fallback, absent `yolo` fallback, `UseYoloHost: false` comment omission, and install output logging |
| `internal/quota/deploy_test.go` | Rewrite `TestGenerateUnitWithYolo` (`~122`) to use a fake executable `yolo` for `"credentials-only fast path"`, add `"full host preparation"` subtests (flag absent, non-zero exit) and a shared-decision parity test across both unit generators, while keeping `fallback without yolo` free of `"yolo"` |
| `internal/quota/quota_test.go` | Rewrite `TestServiceUnitGeneration` (`~157-161`) to configure a fake `yolo` binary on `PATH` instead of asserting unconditional `--credentials-only` |
| `cmd/tokenbadger/quota.go` | Update `--yolo-host` flag help text in `runQuotaService` (`~1030`) so it describes conditional `--credentials-only` probing |
| `cmd/tokenbadger/quota_test.go` | Rewrite `TestQuotaServiceDefaultsYoloHostTrue` (`~165-177`) to configure a fake `yolo` binary on `PATH` and verify both `GenerateUnit` and `quota service cat` |

## Reuse

- `internal/quota/service.go`: `resolveYolo(home string) string` (`~452-463`) already resolves `yolo` from `PATH` with `~/.local/bin/yolo` fallback. Use it for both `tokenbadger.service` and `tokenbadger-activity.service` so both units share one binary resolution order.
- `internal/quota/deploy_test.go`: `TestResolveYolo` (`~154-189`) already demonstrates creating fake executable `yolo` scripts in `t.TempDir()` and isolating `PATH` via `t.Setenv("PATH", ...)`. Follow that pattern for deterministic probe tests.

## House style

- Pass `-timeout 60s` to every `go test` call and run targeted `-run` batches during development.
- `grep` and `find` are blocked in this environment; use `rg` and `fd`.

## Traps

- **Tests asserting unconditional `--credentials-only`:** Six existing tests assert `--credentials-only` without placing a fake `yolo` binary on `PATH` or at the given path: `TestGenerateUnit`, `TestGenerateUnitWithOptions_UseYoloHost`, and `TestInstallWithOptions` (`internal/quota/service_test.go`), `TestServiceUnitGeneration` (`internal/quota/quota_test.go:159`), `TestGenerateUnitWithYolo` (`internal/quota/deploy_test.go:133`), and `TestQuotaServiceDefaultsYoloHostTrue` (`cmd/tokenbadger/quota_test.go:166,174`). Rewrite them to the probed behavior rather than bypassing the probe.
- **No-`yolo` activity unit invariant:** `TestGenerateUnitWithYolo` (`fallback without yolo`, `internal/quota/deploy_test.go:148`) asserts `!strings.Contains(unit, "yolo")`. Emit `# yolo host launch path: ...` only when `yoloPath != ""` (for activity) and `opts.UseYoloHost` (for quota watch).
- **Probe once per install/deploy:** `InstallWithOptions` (`~168-248`) writes the unit and builds `res.Message` in two return branches (live systemd at `~215` and container fallback at `~246`), and `RunActivityDeploy` (`~521-550`) writes the unit and prints summary lines to `out`. Return `(unit, launchPath)` from internal helpers so each install/deploy probes once and never disagrees between unit comment and CLI output.
- **Standalone flag token matching:** Do not use bare `strings.Contains(output, "--credentials-only")`, which false-positives on `--credentials-only-extra` or `--no-credentials-only`. Enforce the boundary character check specified in [§3.2](yolo-host-capability-probe.md#32-probing-yolo-host---help).

---

## Tasks

### Task s1: Shared `yolo host --help` capability probe, unit comments, and install/deploy logging

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Both `GenerateUnitWithOptions` (`tokenbadger.service`) and `generateActivityUnit` (`tokenbadger-activity.service`) resolve `yolo` via `resolveYolo(home)`, probe `<yolo> host --help` with a 2-second timeout and combined stdout/stderr, match `--credentials-only` strictly as a standalone flag token, and emit `--credentials-only --with-credentials all --` if and only if the probe exits 0 and matches (otherwise falling back to `--with-credentials all --`).
  - **c2:** When `yolo host` wrapping is active (`opts.UseYoloHost` for `tokenbadger.service`; `yoloPath != ""` for `tokenbadger-activity.service`), the generated unit includes `# yolo host launch path: credentials-only fast path` or `# yolo host launch path: full host preparation`, and `InstallWithOptions` (`res.Message`) and `RunActivityDeploy` (`out`) log the same `yolo host launch path: <mode>` line. When `yolo host` wrapping is inactive, no `yolo` comment or launch-path line is emitted.
  - **c3:** `cmd/tokenbadger/quota.go` updates the `--yolo-host` flag help text, and all unit tests in `internal/quota` and `cmd/tokenbadger` pass under `go test -timeout 60s ./internal/quota ./cmd/tokenbadger` and `go vet ./internal/quota ./cmd/tokenbadger`.
- **Settled ([§3](yolo-host-capability-probe.md#3-capability-probe-and-launch-path-contract), D1–D3, do not re-open):**
  - Target binary resolution uses `resolveYolo(home)` (`PATH` first, then `~/.local/bin/yolo`).
  - Subprocess probe runs `<yoloPath> host --help` with `2s` `context.WithTimeout`, non-interactive (`Stdin` unset), `CombinedOutput()`. Empty `yoloPath`, start error, timeout, or non-zero exit degrades to `"full host preparation"` (`supportsCredentialsOnly = false`) without failing unit generation.
  - Standalone token boundary: character before `--credentials-only` (if any) must be in `` ` `, `\t`, `\r`, `\n`, `,`, `[`, `(`, `|`, `/`, `'`, `"` `` and character after (if any) must be in `` ` `, `\t`, `\r`, `\n`, `,`, `]`, `)`, `|`, `/`, `'`, `"`, `=`, `:`, `.`, `;` ``.
  - Exact mode strings: `"credentials-only fast path"` and `"full host preparation"`.
  - Unit comment format: `# yolo host launch path: <mode>`; install/deploy output line: `yolo host launch path: <mode>`.
- **Preconditions:** `git status` is clean; `go test -timeout 60s ./internal/quota -run 'TestGenerateUnit|TestInstallWithOptions|TestServiceUnitGeneration|TestResolveYolo'` passes on base `b479075`. Stop and report if `GenerateUnitWithOptions`, `generateActivityUnit`, or `resolveYolo` is missing or dirty.
- **Tests first:** Add `TestYoloHostCapabilityProbeAndSharedDecision` to `internal/quota/service_test.go`:

```go
func writeFakeYolo(t *testing.T, dir, script string) string {
	t.Helper()
	p := filepath.Join(dir, "yolo")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestYoloHostCapabilityProbeAndSharedDecision(t *testing.T) {
	t.Run("help parser rejects substring lookalikes", func(t *testing.T) {
		for _, tc := range []struct {
			out  string
			want bool
		}{
			{"  --credentials-only   fast path\n", true},
			{"usage: yolo host [--credentials-only] [--with-credentials all]\n", true},
			{"  -c, --credentials-only=bool\n", true},
			{"  --credentials-only-extra\n", false},
			{"  --no-credentials-only\n", false},
			{"  --with-credentials all\n", false},
			{"", false},
		} {
			if got := helpAdvertisesCredentialsOnly(tc.out); got != tc.want {
				t.Errorf("helpAdvertisesCredentialsOnly(%q) = %v, want %v", tc.out, got, tc.want)
			}
		}
	})

	t.Run("both units share fast path when advertised", func(t *testing.T) {
		binDir := t.TempDir()
		yoloPath := writeFakeYolo(t, binDir, `echo "  --credentials-only  forward credentials only"`)
		t.Setenv("PATH", binDir)
		t.Setenv("HOME", t.TempDir())

		qUnit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", IntervalSec: 30, UseYoloHost: true})
		aUnit, err := generateActivityUnit("/usr/local/bin/tokenbadger", ActivityDeployOptions{}, yoloPath)
		if err != nil {
			t.Fatal(err)
		}
		for name, unit := range map[string]string{"quota": qUnit, "activity": aUnit} {
			if !strings.Contains(unit, "--credentials-only") {
				t.Errorf("%s unit missing --credentials-only:\n%s", name, unit)
			}
			if !strings.Contains(unit, "# yolo host launch path: credentials-only fast path") {
				t.Errorf("%s unit missing fast-path comment:\n%s", name, unit)
			}
		}
	})

	t.Run("both units fall back to full host preparation when flag absent or probe fails", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{"flag absent", `echo "  --with-credentials all"`},
			{"non-zero exit", `echo "--credentials-only" >&2; exit 1`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir := t.TempDir()
				yoloPath := writeFakeYolo(t, binDir, tc.script)
				t.Setenv("PATH", binDir)
				t.Setenv("HOME", t.TempDir())

				qUnit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", IntervalSec: 30, UseYoloHost: true})
				aUnit, err := generateActivityUnit("/usr/local/bin/tokenbadger", ActivityDeployOptions{}, yoloPath)
				if err != nil {
					t.Fatal(err)
				}
				for name, unit := range map[string]string{"quota": qUnit, "activity": aUnit} {
					if strings.Contains(unit, "--credentials-only") {
						t.Errorf("%s unit unexpectedly emitted --credentials-only:\n%s", name, unit)
					}
					if !strings.Contains(unit, "--with-credentials") {
						t.Errorf("%s unit missing --with-credentials:\n%s", name, unit)
					}
					if !strings.Contains(unit, "# yolo host launch path: full host preparation") {
						t.Errorf("%s unit missing fallback comment:\n%s", name, unit)
					}
				}
			})
		}
	})
}
```

Red command: `go test -timeout 60s ./internal/quota -run TestYoloHostCapabilityProbeAndSharedDecision` (fails to compile until `helpAdvertisesCredentialsOnly` exists).

- **Change:**
  - `internal/quota/service.go`:
    - Add constants `yoloHostLaunchPathFast = "credentials-only fast path"`, `yoloHostLaunchPathFull = "full host preparation"`, and `yoloProbeTimeout = 2 * time.Second` (cheap choice: internal constant/type names).
    - Add pure `helpAdvertisesCredentialsOnly(output string) bool` implementing the standalone-token boundary check.
    - Add `probeYoloHostCredentialsOnly(yoloPath string) (bool, string)` running `exec.CommandContext(ctx, yoloPath, "host", "--help")` with `yoloProbeTimeout` and `CombinedOutput()` (empty `yoloPath`, error, or unmatched output returns `false, yoloHostLaunchPathFull`). Keep a package-internal probe timeout or injectable helper if needed for a fast timeout test without sleeping 2s.
    - Factor `generateUnitWithLaunchPath(opts UnitOptions) (unit string, launchPath string)` called by `GenerateUnitWithOptions` (`~42`) and `InstallWithOptions` (`~168`). When `opts.UseYoloHost` is true, resolve `yoloPath := resolveYolo(home)` (reusing `home` from `os.UserHomeDir()`), probe once, emit `--credentials-only --with-credentials all --` or `--with-credentials all --` in both `command -v yolo` and `%h/.local/bin/yolo` branches, and include `# yolo host launch path: <mode>` in the unit header. In `InstallWithOptions`, append `\nyolo host launch path: <mode>` to `res.Message` in both the live-systemd (`~215`) and container-fallback (`~246`) paths when `opts.UseYoloHost` is true.
    - Factor `generateActivityUnitWithLaunchPath(binary string, options ActivityDeployOptions, yoloPath string) (unit string, launchPath string, err error)` called by `generateActivityUnit` (`~465`) and `RunActivityDeploy` (`~521`). When `yoloPath != ""`, probe once, emit `--credentials-only` only when supported, prepend `# yolo host launch path: <mode>\n` to the unit, and in `RunActivityDeploy` write `yolo host launch path: <mode>\n` to `out` (`~550`). When `yoloPath == ""`, emit neither comment nor launch-path line.
  - `cmd/tokenbadger/quota.go`: update `--yolo-host` flag description (`~1030`) to `"wrap ExecStart with yolo host (using --credentials-only when supported by the target yolo binary)"`.
  - `internal/quota/service_test.go`, `internal/quota/deploy_test.go`, `internal/quota/quota_test.go`, `cmd/tokenbadger/quota_test.go`: rewrite the six existing unconditional `--credentials-only` tests to set up a fake `yolo` binary (or test fallback), and add coverage for timeout fallback, `yolo` absent, `UseYoloHost: false` (no comment / no launch-path log), and `InstallWithOptions` message logging.
- **Gates:**
  - `go test -timeout 60s ./internal/quota -run 'TestYoloHost|TestGenerateUnit|TestInstallWithOptions|TestServiceUnitGeneration|TestResolveYolo'`
  - `go test -timeout 60s ./cmd/tokenbadger -run TestQuotaServiceDefaultsYoloHostTrue`
  - `go vet ./internal/quota ./cmd/tokenbadger`
- **Fences (tier-3):** Touch only `internal/quota/service.go`, `internal/quota/service_test.go`, `internal/quota/deploy_test.go`, `internal/quota/quota_test.go`, `cmd/tokenbadger/quota.go`, and `cmd/tokenbadger/quota_test.go`. Do not touch `cmd/tokenbadger/doctor.go` or `internal/activitycli/`.
- **Commit message:** `feat(quota): probe yolo host --help before emitting --credentials-only in systemd units`
- **Report:** Paste the red compile/test output, the green targeted `go test` and `go vet` output, and any line-number drift.

---

## Ships with

- **Unit tests:**
  - `internal/quota/service_test.go`: pure parser edge cases (standalone token vs `--credentials-only-extra` / `--no-credentials-only` / stderr output), fast path vs fallback path across both unit generators, timeout and non-zero exit fallback, absent `yolo` fallback, `UseYoloHost: false` no-comment check, and `InstallWithOptions` launch-path message.
  - `internal/quota/deploy_test.go`: `TestGenerateUnitWithYolo` rewritten for fake `yolo` fast path, fallback when flag absent or probe fails, and `fallback without yolo` still containing no `"yolo"` substring.
  - `internal/quota/quota_test.go` and `cmd/tokenbadger/quota_test.go`: rewritten to provide a fake `yolo` binary on `PATH`.
- **Existing docs:** `docs/reference/native-quota-source.md` (line 58 mentions `yolo host --credentials-only --with-credentials all`; check during graduation and update to note `--credentials-only` is probed at unit generation time). Graduate [`yolo-host-capability-probe.md`](yolo-host-capability-probe.md) after `s1` lands.
- **Surfaces:** `# yolo host launch path: <mode>` comment in generated systemd units, `yolo host launch path: <mode>` line in `tokenbadger quota service install` and `tokenbadger activity deploy` output, and `--yolo-host` help text in `tokenbadger quota service install`.
- **Cheap and yours:** Internal helper/struct names, probe timeout test hook (e.g., package var `yoloProbeTimeout`), and exact placement of the `# yolo host launch path: <mode>` comment line inside the unit header. **Stop and ask** if runtime probing inside `ExecStart` or failing install on probe error is requested (both are explicit non-goals in [`yolo-host-capability-probe.md`](yolo-host-capability-probe.md#1-principles-and-non-goals)).

## Don't

- Don't cache probe results across invocations or in package globals.
- Don't emit any `# yolo ...` comment in `tokenbadger-activity.service` when `yoloPath == ""` or in `tokenbadger.service` when `UseYoloHost == false`.
- Don't change `resolveYolo` search order (`PATH` then `~/.local/bin/yolo`) or probe any flag other than `--credentials-only`.
- Don't touch `cmd/tokenbadger/doctor.go` remedy text in this task (separate doctor slice).
