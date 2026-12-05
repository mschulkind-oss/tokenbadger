# `check-doc-anchors` tolerance: the `SYMBOL_NEAR` measurement

Read 2026-10-18 at HEAD `47929af`, and again at its parent `31a4827`, where the
eleven stale anchors `47929af` re-pointed still stood. `SYMBOL_NEAR` was the one
tightening the checker's own docstring proposed and never ran. This records the
run, its result, and the setting adopted from it.

Result in one line: **no setting from 10 down to 0 newly failed a single anchor
on either corpus, so the tolerance has no measured false positives; `SYMBOL_NEAR`
was inert rather than load-bearing, and the eleven stale anchors were green for
reasons other than declaration distance.**

## 1. The constants and what each governs

All seven live in one block in `scripts/check-doc-anchors.py` (lines 369-387).
None of them is used by the line-number check. That check is blank / past-EOF /
all-blank-range only; every constant below governs one of the four content
checks or the advisory hint.

| Constant | Value | Line | What it governs |
| --- | --- | --- | --- |
| `SYMBOL_WINDOW` | 25 | 369 | Advisory only. `symbol_note` prints "declared symbol(s) named in prose but not within 25 lines" for an `ok` anchor; it never fails the run. |
| `SYMBOL_NEAR` | **2** (was 10) | 374 | The symbol check's declaration-distance credit: a declared symbol the prose names is credited when `abs(declaration - start) <= SYMBOL_NEAR`. |
| `SYMBOL_NEIGHBOR` | 2 | 377 | ±2 lines around the cited range for a *use* of the named symbol (symbol check), a code-shaped token (content check), or a quoted literal (literal check). |
| `MESSAGE_NEIGHBOR` | 3 | 380 | ±3 lines around the cited range for a two-word run of a quoted output message (message check). |
| `MESSAGE_MIN_TOKENS` | 4 | 383 | A quoted span shorter than four tokens is prose, never a message claim. |
| `SENTENCE_LINES` | 4 | 386 | How far back `doc_sentence` walks for the sentence that introduces an anchor. |
| `CONTEXT_CHARS` | 70 | 387 | Clause width for the content check, and the width of `identifier_window`, which decides which inline-code names count as symbol claims. |

How `SYMBOL_NEAR` is applied (`symbol_mismatch`, line 570):

* **Symmetric** -- `abs(decl - start)`, so a declaration above or below the
  anchor counts the same.
* **Against the first cited line only** -- a range that cites lines 10-30
  compares its declaration to 10, not to the range's nearer end.
* **Per named symbol, and any one is enough** -- the loop returns as soon as one
  named symbol is consistent, so a paragraph naming several symbols is never
  failed by a neighbour's name.
* **After two cheaper credits** -- a use of the name anywhere in the
  `SYMBOL_NEIGHBOR` window, or an anchor inside the named declaration's body,
  each clear the anchor before distance is consulted. Because a declaration
  line carries its own name, `SYMBOL_NEAR <= SYMBOL_NEIGHBOR` is fully subsumed
  by that first credit: at 2 the constant adds no slack of its own.

## 2. Method

A sweep harness imported the checker (so `ROOT` resolved from the script's own
`__file__`), extracted every anchor once, then re-ran `evaluate` over all of them
with `SYMBOL_NEAR` set to 10, 5, 3, 2, 1, and 0, diffing each run's failure set
against the baseline's. Two trees were measured:

* `47929af` -- today's docs tree, with all eleven anchors already re-pointed.
* `31a4827` (`47929af^`, extracted with `git archive`) -- the same docs tree
  with the eleven still on their stale numbers, which is the only corpus in
  which a tightening can show a win.

Every newly-failing anchor would have been read against its cited line and
classified GENUINELY STALE (the line does not say what the prose claims) or
LEGITIMATE TOLERANCE (the cited line is correct or acceptably adjacent). There
were no such anchors, on either tree, at any setting.

## 3. Per-setting census

Identical on both trees:

| `SYMBOL_NEAR` | ok | external | unresolved | TOTAL | failures | newly failing |
| --- | --- | --- | --- | --- | --- | --- |
| 10 (baseline) | 439 | 12 | 10 | 461 | 0 | -- |
| 5 | 439 | 12 | 10 | 461 | 0 | 0 |
| 3 | 439 | 12 | 10 | 461 | 0 | 0 |
| 2 | 439 | 12 | 10 | 461 | 0 | 0 |
| 1 | 439 | 12 | 10 | 461 | 0 | 0 |
| 0 | 439 | 12 | 10 | 461 | 0 | 0 |

## 4. Newly-failing anchors, classified

None. Both lists are empty:

* **GENUINELY STALE (wins):** 0.
* **LEGITIMATE TOLERANCE (false positives):** 0.

That is not a near miss. Instrumenting the credit path explains it: 77 anchors
name a declared symbol, and every one of them is credited by a *use* of the name
in the `SYMBOL_NEIGHBOR` window (65) or by the named declaration's body (12).
Zero are credited by declaration distance at 10, so the constant is inert on the
corpus. No anchor has its nearest consistent declaration in the 3-10 band.

## 5. The eleven historical cases, and what actually forgave them

Each was re-read at the stale number in `31a4827`, then checked per-check
(`symbol_mismatch`, `message_mismatch`, `content_mismatch`, `literal_mismatch`)
to see which one cleared it.

| Doc (line) | Cited | The cited line said | Should have said | What cleared it |
| --- | --- | --- | --- | --- |
| `switch-classification-replay.md` 110 | `continuity.go` 189 | `if e.IsReset \|\| e.DeltaPercent <= ContinuityJumpThreshold {` -- the sub-threshold guard | 197, `if e.WindowSwitch {` | No declared symbol named; all four checks passed |
| `switch-classification-replay.md` 112 | `continuity.go` 197 | `if e.WindowSwitch {` | 205, the OK-finding `Detail:` | The quoted message *follows* the anchor; `quoted_messages` reads only the sentence before it |
| `item-verification-evidence-bundle.md` 237 | `continuity.go` 131 | `// Resets and sub-threshold steps stay silent...` | 132, `func CheckEdgesContinuity` | Label is the bare line form, so no symbol name is read; the name sits on the previous line, outside the same-line `identifier_window` |
| `edge-continuity-failures-2026-10-08.md` 25 | `continuity.go` 131 | same comment line | 132 | **`SYMBOL_NEIGHBOR`**: the name on 132 is one line inside its ±2 window |
| `item-verification-evidence-bundle.md` 85 | `app.js` 2842 | `});` | 2848, `const w = 1000;` | No declared symbol named |
| `item-verification-evidence-bundle.md` 87 | `app.js` 2839 | `const ta = new Date(...).getTime();` | 2845, the defect comment | No declared symbol named |
| `item-verification-evidence-bundle.md` 98 | `app.js` 2861 | `const nowMs = Date.now();` | 2867, `xHelpers.edgeXDomain(...)` | No declared symbol named |
| `item-verification-evidence-bundle.md` 115 | `app.js` 2939 | `});` | 2945, the two label baselines | No declared symbol named |
| `item-verification-evidence-bundle.md` 435 | `app.js` 2009 | a comment above the helper | 2015, `function edgeCalibratedStepCount` | No declared symbol named |
| `docs/design/quota-web-frontend.md` 247 | `app.js` 2009 | same comment line | 2015 | The name *is* inline code, but `app.js` declares it with `function`, which `declaration_spans` does not match (only `func`/`type`/`const`/`var`), so it is not a declaration |
| `openrouter-cache-inventory.md` 38 | `app.js` 5582 | `t += '</tr>';` | 5588, the matrix panel copy | No declared symbol named |

So the eleven break down as nine anchors that name no declared symbol at all,
one that names a symbol JavaScript declares with `function` (invisible to the
declaration scanner), and one forgiven by `SYMBOL_NEIGHBOR`. **`SYMBOL_NEAR`
forgave none of them**, at 10 or at any other value.

## 6. The setting adopted, and its honest reach

`SYMBOL_NEAR = 2`.

* **Measured cost:** zero -- identical census on both corpora at every setting.
* **Prospective gain:** it closes the 3-10 line band for the one shape the
  constant governs, an anchor that names a Go `func`/`type`/`const`/`var` and
  has drifted a few lines onto a neighbouring statement. That is the shape of
  `runQuotaWatch` cited at `quota.go` 285 after it moved to 310, and of the
  8-line `continuity.go` 189 drift had that clause named the symbol.
* **Measured catch on the eleven: zero.** Adopting it is not a fix for them.
  They were green because the symbol check did not run, not because it forgave
  10 lines. The shapes that would have caught them are different work: reading
  symbol names across the sentence rather than the anchor's own line, treating
  JavaScript `function`/`let` as declarations, and reading a quoted message
  that follows the anchor. None of those is in this change.
* **Why 2 and not 0 or 1:** all three are indistinguishable here, because
  `SYMBOL_NEIGHBOR = 2` already credits any declaration within two lines. Two is
  the value the docstring proposed, and it states in the code's own terms that
  declaration distance gets no slack beyond the neighbour window.
* **What no setting can do:** make a *one-line-off* anchor fail. A declaration
  one line away is inside `SYMBOL_NEIGHBOR`'s window, so it is credited before
  distance is consulted. The selftests therefore pin the real boundary (two
  lines passes, three fails) rather than a one-line case that cannot exist.

## 7. Selftests pinning the new behaviour

In `scripts/test_check_doc_anchors.py`:

* `test_declaration_two_lines_below_is_credited_and_three_is_not` -- the new
  boundary: a declaration two lines above the anchor passes (on the neighbour
  window), three lines above fails.
* `test_declaration_eight_lines_out_fails` -- the band the change closes: at 10
  this anchor passed; at 2 it fails with `edge (declared at line 31)`.
* `test_anchor_one_line_above_its_declaration_still_passes` -- unchanged and
  still green, which is the proof that the ±1 tolerance is `SYMBOL_NEIGHBOR`'s
  and survives the tightening.
* `test_declared_test_name_anchored_in_another_test_fails` -- updated to the
  symbol check's message, which now reaches that fixture first (its declaration
  is six lines out); the anchor still fails.

## 8. Re-running the measurement

Change the constant in place and run the census, reading every new failure
against its cited line:

```console
$ python3 scripts/check-doc-anchors.py
$ python3 scripts/test_check_doc_anchors.py
```

For the historical corpus, extract the parent tree with
`git archive <sha> | tar -x -C /tmp/tree` and run the same script from there --
it resolves its root from its own `__file__`, so a `/workspace`-rooted run
measures the clean checkout instead.
