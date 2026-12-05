---
title: "Window-switch pin wiring red/green mutation transcript"
status: accepted
date: 2026-10-17
summary: "Shown failure (not asserted): removing the Tick pin call, dropping the !windowSwitch attribution guard, dropping the pin verdict from the switch decision, or removing the minutes-only ambiguity guard each turns a window_switch_tick_test.go test red; every mutation is restored byte-identical, so this is a transcript, not a code change."
---

# Window-switch pin wiring red/green mutation transcript

**Claim.** Item 28 pinned the headline quota window across polls
(`pinHeadlineWindow`) and suppresses token attribution on a window switch. An
independent review found that the existing `internal/quota/window_switch_test.go`
only exercised `pinHeadlineWindow` and `Tracker.createEdge` *directly*, so the
Tick wiring and the restart-persistence claim were unpinned: removing
`pinHeadlineWindow(prev, snap)` from `Tracker.Tick` or the `!windowSwitch`
suppression from edge creation left the whole `internal/quota` suite green.

This transcript shows four temporary mutations, each turning one
`internal/quota/window_switch_tick_test.go` assertion red, then restores every
mutation byte-identical and shows the green run. The source is unchanged apart
from the item-33 change itself, so the artifact records temporary edits, not a
code change.

The tests:
`TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart` drives four real
`Tick` calls over a temp durable dir (seed -> vanished-window switch ->
same-identity rise control -> restart over the same dir) and asserts (a) the
switch edge carries no attributed tokens, (b) the next same-identity rise is
attributed, and (c) a second `Tracker` over the same dir still pins the
persisted headline window.
`TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn` is the P2-3
repro; `TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools`
is the P2-4 repro.

Captured on 2026-10-17 against base commit
`f55c2ef9a0ceedb12ec5c41eb279adaa53450eea` with the item-33 working tree applied.

## Commands

```bash
go test ./internal/quota/ -run '^TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart$' -count=1 -v
go test ./internal/quota/ -run '^TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn$' -count=1 -v
go test ./internal/quota/ -run '^TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools$' -count=1 -v
sha256sum internal/quota/tracker.go internal/quota/probe.go
```

## Mutation A: remove the pin from the Tick path

```diff
@@ -355,10 +355,7 @@
 		pinSwitched := false
 		if hasPrev && prev != nil {
-			// Pin the headline to the window the previous poll selected while it
-			// is still reported; a vanished window is left on the stateless
-			// selection and recorded as a window switch, not burn.
-			pinSwitched = pinHeadlineWindow(prev, snap)
+			// MUTATION A: pinHeadlineWindow removed from the Tick path.
 		}
```

### RED: pin removed from Tick

```text
$ go test ./internal/quota/ -run '^TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart$' -count=1 -v
=== RUN   TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart
    window_switch_tick_test.go:113: a vanished pinned window must record window_switch, got &{Plan:antigravity EdgeID:edge-antigravity-1792242030-10-to-31 FromPercent:10 ToPercent:31 DeltaPercent:21 IsReset:false StartTime:2026-10-17 13:00:00 +0000 UTC EndTime:2026-10-17 13:00:30 +0000 UTC DurationSecs:30 WindowMinutes:300 ResetsAt:2026-10-17 18:00:19 +0000 UTC ResetCredit: WindowRoll:false WindowSwitch:false HeadlineWindowLabel: HeadlineWindowRule: GapRecovery:false GapSecs:0 Source:test Tokens:0x1d029846ca80 Models:map[gemini-2.5-pro:{Calls:1 UncachedInput:1000 CachedInput:0 CacheWrite:0 Output:200 Reasoning:0 TotalTokens:1200 ListCost:0.0022500000000000003}] FromBalanceUSD:<nil> ToBalanceUSD:<nil> DeltaUSD:<nil>}
--- FAIL: TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart (0.08s)
FAIL
FAIL	github.com/mschulkind-oss/tokenbadger/internal/quota	0.141s
FAIL
```

The snapshot shows the damage: without the pin the vanished window is not
detected, `WindowSwitch:false`, and the in-window turn is attributed
(`Tokens:...`, `Models:map[gemini-2.5-pro:...]`).

## Mutation B: drop the `!windowSwitch` attribution guard

```diff
@@ -698,7 +698,7 @@
 	// Tokens/Models). A window switch is likewise a redefinition, so its delta
 	// is not attributable burn either.
-	if t.sessionIndex != nil && !isReset && !windowSwitch {
+	if t.sessionIndex != nil && !isReset { // MUTATION B: switch suppression removed
```

### RED: suppression removed

```text
$ go test ./internal/quota/ -run '^TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart$' -count=1 -v
=== RUN   TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart
    window_switch_tick_test.go:122: a switch edge must carry no attributed tokens, got &{Calls:1 UncachedInput:1000 CachedInput:0 Output:200 Reasoning:0 Total:1200 ListCost:0.0022500000000000003}
--- FAIL: TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart (0.12s)
FAIL
FAIL	github.com/mschulkind-oss/tokenbadger/internal/quota	0.132s
FAIL
```

## Mutation C: drop the pin verdict from the switch decision (P2-3)

The pin is the only place that knows the previously selected window was not
found in the current report. Threading its `switched` result into `createEdge`
is what makes the entry-level percent path a switch instead of burn; this
mutation reverts `createEdge` to the snapshot-identity comparison alone.

```diff
@@ -654,8 +654,7 @@
-	windowSwitch := pinSwitched ||
-		(prev.headlineIdentity().present() && !prev.headlineIdentity().same(curr.headlineIdentity()))
+	windowSwitch := prev.headlineIdentity().present() && !prev.headlineIdentity().same(curr.headlineIdentity()) // MUTATION C: pin verdict dropped
```

### RED: pin verdict dropped (prev `Gemini`, curr entry-path blank)

```text
$ go test ./internal/quota/ -run '^TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn$' -count=1 -v
=== RUN   TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn
    window_switch_tick_test.go:195: the pin's switch must mark WindowSwitch, got &{Plan:antigravity EdgeID:edge-antigravity-1792211060-2-to-31 FromPercent:2 ToPercent:31 DeltaPercent:29 IsReset:false StartTime:2026-10-17 04:23:50 +0000 UTC EndTime:2026-10-17 04:24:20 +0000 UTC DurationSecs:30 WindowMinutes:300 ResetsAt:<nil> ResetCredit: WindowRoll:false WindowSwitch:false HeadlineWindowLabel: HeadlineWindowRule: GapRecovery:false GapSecs:0 Source: Tokens:<nil> Models:map[] FromBalanceUSD:<nil> ToBalanceUSD:<nil> DeltaUSD:<nil>}
--- FAIL: TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn (0.00s)
FAIL
FAIL	github.com/mschulkind-oss/tokenbadger/internal/quota	0.004s
FAIL
```

The edge records `DeltaPercent:29` with `WindowSwitch:false`: the review's
`prev ('Gemini',300,2%) -> curr entry-path ('',300,31%)` jump read as burn.

## Mutation D: remove the minutes-only ambiguity guard (P2-4)

A pre-upgrade state row pins antigravity by 300 minutes with no label, and the
report names two 300-minute pools. The guard makes the pin decline to choose
between them; this mutation reverts to the first/last wildcard match.

```diff
@@ -802,10 +802,6 @@
 		if !windowIdentity(w).same(id) {
 			continue
 		}
-		if id.Label == "" && match >= 0 {
-			// A second same-length candidate: do not pick either pool.
-			return true
-		}
 		match = i
```

### RED: ambiguity guard removed

```text
$ go test ./internal/quota/ -run '^TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools$' -count=1 -v
=== RUN   TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools
    window_switch_tick_test.go:227: an ambiguous minutes-only pin must report a switch, not adopt a pool
--- FAIL: TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools (0.00s)
FAIL
FAIL	github.com/mschulkind-oss/tokenbadger/internal/quota	0.004s
FAIL
```

What happens on that first tick with the guard: the pin declines to re-point
(the report's own labelled selection stands) and returns `true`, so the first
labelled tick records a `window_switch` edge with suppressed attribution, never
a burn. On the next tick the pinned identity carries the label again, so a
same-identity rise is attributed normally.

## GREEN: all three tests after restoring every mutation

```text
$ go test ./internal/quota/ -run 'TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart|TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn|TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools' -count=1 -v
=== RUN   TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart
--- PASS: TestTickPinsHeadlineWindowSuppressesSwitchAndSurvivesRestart (0.06s)
=== RUN   TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn
--- PASS: TestPinSwitch_LabeledWindowVanishingToEntryPathIsSwitchNotBurn (0.00s)
=== RUN   TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools
--- PASS: TestPinHeadlineWindow_MinutesOnlyPreUpgradeDoesNotMisPinSameLengthPools (0.00s)
PASS
ok  	github.com/mschulkind-oss/tokenbadger/internal/quota	0.073s
```

## Restore hashes

Each mutation was reverted by writing the pre-mutation bytes back; `diff -q`
against the saved copies printed nothing, so the restored files are
byte-identical.

| File | sha256 after restore |
| :--- | :--- |
| `internal/quota/tracker.go` | `9960bc41bfa1f8f723d49eb86e2136343858540db8000367bbbc2cea1ad82de0` |
| `internal/quota/probe.go` | `f91b8e46fa8ed981627ff5f474f3dc90b9e55e97b91929c3718c5f14e85649e4` |

## Design note (P2-3 and P2-4)

P2-3 was fixed by threading the pin's `switched` result into `createEdge`
(`windowSwitch := pinSwitched || ...`) rather than by making the identity
wildcard one-directional. The pin is the only place with the report's window
list, so it is the only place that can see a window move when the current
snapshot's identity looks blank (the entry-level percent path) or when a
label-less pinned identity could match a different same-length pool; a
snapshot-to-snapshot label rule cannot recover either.

P2-4 was fixed in the pin: a label-less pinned identity matches by length only
when the report names exactly one pool of that length; with two (antigravity's
`Gemini` and `Claude & GPT OSS`, both at 300 minutes) the pin declines to
re-point and reports a switch, so the first labelled tick cannot mis-pin a pool
or record the jump as burn.
