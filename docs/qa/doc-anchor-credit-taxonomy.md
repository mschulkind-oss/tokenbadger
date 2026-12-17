# `check-doc-anchors`: what actually credits an anchor, and what the eleven were

Read 2026-10-18 at HEAD `f096132`, and again over the `47929af^` tree
(`31a4827`), where the eleven stale anchors `47929af` re-pointed still stood.
Item 98 measured `SYMBOL_NEAR` and found it inert; this records what *is*
crediting anchors, what a rule for the majority case costs, and the two rules
this item adopted.

Result in one line: **57% of the passing anchors (251 of 439) are judged by no
check at all; the eleven stale anchors split 7 vacuous (two of them citing a
bare `});`), 2 whose only claim was a JavaScript function the declaration scan
could not see, 1 content-credited and 1 symbol-credited. Two new rules measured
at zero false positives and now catch 4 of the 11; every rule that would catch
the other 7 flags between 9 and 42 correct anchors.**

## 1. The credit taxonomy (the backbone)

Every anchor that passes today, classified by the check that credits it.
Measured over the docs tree at `f096132` **before this document existed**, so
both columns describe the same 439 anchors. This document is itself full of
anchors, so the census it prints is larger than 461 -- what has to hold is that
the run ends at `no failures`. Read with `evaluate` unchanged and the credit
paths instrumented (recipe in [§7](#7-re-running-the-measurement)).
"Vacuous" means no check fired: the anchor names no declared symbol, quotes no
output message, names no code-shaped token the cited file contains, and quotes
no literal.

| Primary class | Before | After | What credits it |
| --- | ---: | ---: | --- |
| vacuous | **251** | **245** | nothing: blank / past-EOF is the whole gate |
| sentence-matched | 80 | 83 | the content check: a code-shaped token in the clause, found within `SYMBOL_NEIGHBOR` lines |
| symbol-credited | 78 | 81 | the symbol check: a declared name the prose names, credited by a use nearby, the declaration body, or declaration distance |
| literal-matched | 25 | 25 | the literal check: a quoted path or `--` marker within `SYMBOL_NEIGHBOR` lines |
| message-matched | 5 | 5 | the message check: a two-word run of a quoted output message within `MESSAGE_NEIGHBOR` lines |
| TOTAL ok | 439 | 439 | |

Anchors by how many checks fired: 0 checks 251, 1 check 118, 2 checks 69, 3
checks 1 (before); 245 / 121 / 72 / 1 (after). The census is identical in both
columns -- 439 ok / 12 external / 10 unresolved / TOTAL 461 / no failures --
because both adopted rules only add *credits* on today's tree and fail nothing
there.

So the ranking of what does the work is: **nothing (57%)**, then the content
check (18%), then the symbol check (18%), then the literal check (6%), then the
message check (1%). The line-number gate is the real gate; the four content
checks together judge 188 of 439 anchors.

## 2. What each constant actually gates

Constants at `scripts/check-doc-anchors.py:417-450`; the checks that read them
are `symbol_mismatch` (:698), `message_mismatch` (:812), `content_mismatch`
(:1000), `literal_mismatch` (:1099), and the line rule in `evaluate` (:1247).

| Constant | Value | Line | Reached by | What it decides |
| --- | ---: | ---: | ---: | --- |
| `SYMBOL_NEAR` | 10 | 400 | 7 anchors | declaration distance, after the neighbour and body credits. Re-measured this run at 10/5/3/2/1/0: **every setting gives the identical census on both corpora**, and the 7 distance-credited anchors fall back to the body credit at 2. Confirms item 98: inert, not load-bearing. |
| `SYMBOL_NEIGHBOR` | 2 | 403 | 66 anchors (symbol) + all of the content and literal checks | the one tolerance that matters. Every content check is a "within 2 lines" test, so it is also what forgives an anchor 1-2 lines off its target -- including two of the eleven ([§5](#5-the-eleven-one-by-one)). |
| `MESSAGE_NEIGHBOR` | 3 | 406 | 5 anchors | a quoted message is credited 3 lines either side of the cited range; nothing else reads it. |
| `MESSAGE_MIN_TOKENS` | 4 | 409 | 0 anchors alone | shape test for "is this quoted span an output message at all"; 5 anchors pass the test, all 5 match. |
| `SYMBOL_WINDOW` | 25 | 396 | 0 | advisory only (`symbol_note`); never fails. |
| `CONTEXT_CHARS` | 70 | 413 | all four checks | clause width, and the width of `identifier_window`, which decides which inline-code names are symbol claims. |
| `SENTENCE_LINES` | 4 | 412 | all four checks | how far back `doc_sentence` walks for the introducing sentence. |

The symbol check's three credit paths, before -> after: neighbour 66 -> 69,
body 5 -> 5, distance 7 -> 7. Zero anchors name a declared symbol and fail
(`symbol-FAIL` = 0 in both runs), which is the strongest evidence that the
symbol check is not doing the work the eleven needed.

## 3. JavaScript declarations: `function NAME(` and `let NAME =`

`declaration_spans` (:614) read only Go `func`/`type`/`const`/`var`. It turns
out that already covered JavaScript's `const NAME` and `var NAME`, because the
keywords are shared -- the shapes it genuinely could not see were
`function NAME(` and `let NAME =`. `JS_DECL_RE` (:608) adds exactly those two.

Measured over the whole docs tree: **0 newly failing anchors, 0 false
positives**; the census stays 439/12/10/461. On the stale corpus it fails
exactly two anchors, and both are the drift:

| Doc (line) | Cited | What the cited line was | Why it now fails |
| --- | --- | --- | --- |
| `docs/design/quota-web-frontend.md` (line 247) | `app.js` 2009 | `// "Calibrated 1% Steps" ribbon and the live delta path both read this one` | the sentence names `edgeCalibratedStepCount`, declared at 2015; the symbol check credits the 6-line distance, so only the content check can fail it, and it can only see the name once `function` counts as a declaration |
| `item-verification-evidence-bundle.md:435` (retired) | `app.js` 2009 | same comment line | same drift, cited a second time |

Both are GENUINELY STALE: the declaration is at 2015, the anchors point at a
comment six lines above it. Class methods (`NAME(...) {`) were measured in the
same run and failed nothing the two forms did not, so they stay unread.

**The recorded line is the keyword's line.** `JS_DECL_RE` matches at the start
of the declaration's own line, so `declaration_spans` records the line the
`function`/`let` keyword sits on: that is the line `symbol_mismatch` names in
its failure detail ("declared at line N") and the line the `SYMBOL_NEAR`
distance credit measures from. The first version matched `(?:^|\n)`, whose
newline alternative starts the match on the newline *before* the line, so every
JavaScript declaration was recorded one line early -- the failure detail named
the comment above the declaration and the distance credit reached one line
further than `SYMBOL_NEAR = 2` documents. Correcting it to `(?m)^` moved no
anchor: the census is unchanged at 467 ok / 12 external / 10 unresolved, and
`test_js_declaration_failure_names_the_declaration_line` pins the reported line
(8 and 12, not 7 and 11) so a regression cannot pass by merely failing.

**One guard is part of the rule.** `decl_body_end` (:567) now returns the
declaration's own line when the statement ends with `;` before any brace opens.
Without it `const w = 1000;` would claim every line through the next block's
closing brace as its body, which is the span the symbol and content checks
credit with `decl <= anchor <= body_end`. Measured with and without: 0 failures
either way; shipped because the alternative silently widens the body credit for
every JavaScript binding. Go never ends a signature with `;`, so a wrapped
`func` signature whose brace sits on a later line still opens its body.

## 4. Candidate rules for the majority case (251 vacuous anchors)

Each was implemented against the checker's own machinery and run over the whole
docs tree; every hit was read against its cited line. "False positives" are
hits whose cited line is correct or acceptably adjacent; "of the eleven" is how
many of the item-98 stale anchors the rule would fail on the `31a4827` tree.

| # | Rule | Newly failing | False positives | Of the eleven | Verdict |
| --- | --- | ---: | ---: | ---: | --- |
| A1 | cited line is only closing punctuation (`}`, `});`, `},`, `);`) | **0** | **0** | **2** | **adopted** |
| A2 | cited line is comment-only | 43 | 43 | 2 | rejected: 42 correct anchors cite the comment above a declaration on purpose |
| A3 | cited line carries no identifier (>= 3 chars) | 8 | 8 | 1 | rejected: a literal line (`"~",`) and seven `// ---` banner or package-comment lines; 9 false positives on the stale corpus for its one win |
| B | a code token in the sentence must appear within `SYMBOL_NEIGHBOR` lines | 29 | 29 | 0 | rejected |
| B2 | B, without the declared-or-data restriction | 24 | 24 | 0 | rejected |
| B3 | B, reading plain prose tokens too | 33 | 33 | 0 | rejected |
| C | the anchor must be owned by a declaration (containment) | 28 | 28 | 2 | rejected |
| D | content check judges every code-shaped token (drop declared-or-data) | 1 | 1 | 2 | rejected: redundant with the JavaScript rule and carries a false positive |
| E | a quoted message that *follows* the anchor counts too | 13 | 13 | 1 | rejected: 12 false positives for its one win |

### A1 -- adopted

`app.js` line 2842 was `});` and line 2939 was `});` after the block each one
described shrank. A bare brace is a real, non-blank line that no content check
can judge, so it needs a line rule. Zero of the 439 passing anchors cite such a
line, on either corpus; the two hits on the stale corpus are both the drift.
`PUNCTUATION_ONLY_RE` is at :463 and the rule runs in `evaluate` (:1247) right
after the blank-line rule, so the reader gets "this is a brace" rather than a
downstream content mismatch.

The task's candidate said "not a closing brace, not a comment-only line, not a
bare `}` or `);`". The comment-only half is exactly A2: 43 false positives. Only
the punctuation half measures at zero, so only that half shipped.

### B/B2/B3 -- rejected, and why they are noisy by construction

B extends the content check from the citation *clause* to the whole *sentence*.
The clause exists because a sentence that cites several lines must not charge
one line's token to another (`claim_clause`, :903). Reading the sentence without
that cut reproduces the problem at scale: `continuity.go:28` (the
`ContinuityJumpThreshold` declaration) is charged with `ContinuityStaleSpan`,
`sync.go:1125` (the line that writes `openrouter_generations.jsonl`) with the
previous clause's `cached_tokens`, `explore.go:87`/`:88` (struct fields) with
the sentence's other names. 29 hits, 29 correct citations, 0 of the eleven.

B2 (24) and B3 (33) are the same rule with a wider token set, and are noisier
for the same reason. D is the clause-scoped version of the same idea, so it has
the anchor cut and only one hit -- `explore_test.go` line 63, where the sentence
names `registerExploreRoutes` and the anchor is the *test* that wires it twelve
lines into its body. That is the declaration-line shape the literal check
already treats as speaking for its whole body; granting the same credit to the
content check would clear it, but D then catches exactly the two anchors the
JavaScript rule already catches, so it earns nothing and was dropped.

### C -- rejected

Requiring the cited line to sit inside some declaration's body fails 28 correct
anchors: members of a `const (...)` block (`continuity.go:28`, `gaps.go` lines
32 and 35), the doc comment directly above a declaration (`explore.go:61`,
`tracker.go:638`, `continuity.go:26`), struct fields and literals inside a
composite literal (`probe.go:297`), HTML sections in `index.html`, and a
Markdown table row cited by line. It catches 2 of the eleven -- the same two
A2 catches, which are the `continuity.go` line 131 case that `SYMBOL_NEIGHBOR`
deliberately forgives.

One false positive class surfaced while writing this note and was left out of
scope then: a backticked `path.ext:NNN` inside the symbol check's
`identifier_window` contributes the file's stem as a name, so a sentence
citing `gaps.go` line 32 is charged with `gaps`, which that file declares at
74. **Fixed at the extraction site.** `symbol_tokens` now reads a backticked
span only when it is not a path: a chunk carrying a separator, and a chunk
that is a single file name, contribute no names at all. The cost of leaving it was
not hypothetical -- a doc that correctly cited `flagStaleRestart` at
`internal/quota/gaps.go` line 164 was failed as if the prose had named the
local `var gaps` at 74, and its author reworded the correct citation to
escape the gate, which is a worse outcome than the gate missing a drift. The
rule is a shape rule rather than an exception for one file because four files
in the tree declare a symbol named after their own stem (`gaps`, `main`,
`settings`, `readiness`), and the JavaScript table row above had the same
collision through a doc path's own `item`. A bare backticked name is still a
symbol claim, even when it equals a stem. Measured over the whole docs tree:
the census did not move (467 ok / 12 external / 10 unresolved / TOTAL 489),
no anchor's name set changed, and no anchor names a declaration equal to its
own file's stem -- so nothing that passed before passed only because of a
stem match, and nothing breaks.

### E -- rejected

Item 98's table names the shape of `switch-classification-replay.md:112`: the
quoted message *follows* the anchor, and `quoted_messages` (:787) reads only the
sentence before it. Reading the text from the anchor to the next anchor catches
that anchor -- and 13 correct ones, because a trailing prose clause frequently
ends in a colon and then a backticked fragment (`index.html:13-29` "collapses to
one row: `brand mark + ...`", `session_cache.go:975` "`. - **Endpoint or panel
that would need it:**"). 1 win for 13 false positives is the trade the standing
rule refuses.

## 5. The eleven, one by one

Measured by running the committed checker over `31a4827`, where all eleven still
stand on their stale numbers. Four fail; seven stay green, and the reason for
each is named.

| # | Doc (line) | Cited -> real | Now | Why it is still green, or what catches it |
| --- | --- | --- | --- | --- |
| 1 | `docs/qa/switch-classification-replay.md` (line 110) | `continuity.go` 189 -> 197 | green | vacuous: "reads it first in the audit" names no code token, quotes no message, quotes no literal. Nothing to judge without judging prose. |
| 2 | `docs/qa/switch-classification-replay.md` (line 112) | 197 -> 205 | green | the quoted message is on the *next* line; the message check reads only the sentence before the anchor. Rule E catches it at 13 false positives. |
| 3 | `docs/qa/item-verification-evidence-bundle.md` (line 237) | 131 -> 132 | green | the cited line is the doc comment one line above `func CheckEdgesContinuity`; the name is credited by the content check's `SYMBOL_NEIGHBOR` window. A2/C catch it at 42 and 28 false positives. |
| 4 | `docs/qa/edge-continuity-failures-2026-10-08.md` (line 25) | 131 -> 132 | green | same line, same reason: `SYMBOL_NEIGHBOR` credits the declaration one line below. |
| 5 | `docs/qa/item-verification-evidence-bundle.md` (line 85) | `app.js` 2842 -> 2848 | **FAIL** | A1: line 2842 is `});`. |
| 6 | `docs/qa/item-verification-evidence-bundle.md` (line 87) | 2839 -> 2845 | green | vacuous: the cited line is a real statement (`const ta = ...getTime();`) and the clause names no code token. |
| 7 | `docs/qa/item-verification-evidence-bundle.md` (line 98) | 2861 -> 2867 | green | vacuous: the claim (`xHelpers.edgeXDomain({...})`) is on the line *after* the anchor, so the clause does not contain it. |
| 8 | `docs/qa/item-verification-evidence-bundle.md` (line 115) | 2939 -> 2945 | **FAIL** | A1: line 2939 is `});`. |
| 9 | `docs/qa/item-verification-evidence-bundle.md` (line 435) | `app.js` 2009 -> 2015 | **FAIL** | JavaScript `function` declaration: the content check now sees `edgeCalibratedStepCount`. |
| 10 | `docs/design/quota-web-frontend.md` (line 247) | `app.js` 2009 -> 2015 | **FAIL** | same, the same drift cited a second time. |
| 11 | `docs/qa/openrouter-cache-inventory.md` (line 38) | `app.js` 5582 -> 5588 | green | vacuous: line 5582 is `t += '</tr>';` -- a real statement whose only identifier is one character, and the clause names no token. |

Four of eleven caught, every one of the four genuinely stale, zero false
positives on either corpus. The seven that stay green are the honest limit of a
checker that refuses to judge prose it cannot read: three name no code token at
all (#1, #6, #11), one quotes a message that sits on the next line (#2), one
puts its claim on the line after the anchor (#7), and two sit inside the
deliberate `SYMBOL_NEIGHBOR` tolerance (#3, #4).

Note that #3 and #4 are not really the same kind of failure as #5-#10: they are
one line off a declaration they correctly name, which is the ±2-line slack the
checker keeps on purpose (a wrapped call or a doc comment is a legitimate
anchor). Every rule measured here that catches them also flags 28 to 42 correct
anchors. Treating them as catchable is a decision to ban comment-line citations,
not a bug fix.

## 6. Selftests

`scripts/test_check_doc_anchors.py`: 42 tests before, **49 after**. New:

* `test_cited_line_carrying_only_closing_punctuation_fails` -- A1's caught-stale
  case (`BRACES_GO` line 2, a bare `});`).
* `test_cited_line_that_starts_with_a_brace_but_carries_code_passes` -- A1's
  must-still-pass case: `}); // end of the plot render` is a real statement.
* `test_punctuation_only_line_in_a_captured_output_block_is_ignored` -- a
  fenced `console` block quoting a `braces.go` failure line is still not read,
  pinning the fence exclusion in `extract_anchors` (:1170) against the new
  rule.
* `test_js_function_declaration_makes_a_six_line_out_anchor_fail` -- the
  `app.js` 2009 -> 2015 shape.
* `test_js_let_declaration_makes_a_six_line_out_anchor_fail` -- the `let` form.
* `test_anchor_on_a_js_declaration_line_passes` -- must-still-pass for both.
* `test_js_const_statement_does_not_claim_a_body` -- pins `decl_body_end`'s `;`
  boundary: without it the `const` body runs through line 10's brace and the
  anchor is credited.

Each was verified by mutation: deleting the punctuation rule fails exactly the
punctuation test, deleting `JS_DECL_RE` fails both JavaScript tests, deleting
the `;` boundary fails the body test, and widening `PUNCTUATION_ONLY_RE` to
comment-only lines fails four tests including the two that pin a comment-line
citation as legitimate.

The declaration-line fix adds one more, for **50**:
`test_js_declaration_failure_names_the_declaration_line` asserts the exact
`declared at line 8` / `declared at line 12` in the failure detail and the
absence of the one-line-early `7` / `11`. Run against the old pattern it fails
naming line 7, which is the point: the two drift tests above only assert that a
failure happened, and would not have caught a message pointing one line up.

Five existing tests cited line 9, 8, or 21 of `SYNC_GO`, which are bare `}` and
`}` lines; the new rule reports those before the content check can, so their
premise ("a real line no check reads") was no longer true. They now cite lines
12, 6, and 20 -- real statements in the same fixture -- and assert the same
thing they did before. No assertion was deleted.

The stem exclusion adds three, for **53**:

* `test_cited_file_stem_is_not_a_symbol_name` -- the live false positive.
  `GAPS_GO` declares `var gaps` at 74 and the doc cites line 164 inside
  `flagStaleRestart`; before the fix the run failed with `the prose names gaps
  (declared at line 74)`, and it now ends at `no failures`. The fixture
  asserts both line numbers so a padding edit cannot silently move the
  collision out of range.
* `test_every_file_stem_is_kept_out_of_the_symbol_names` -- the same shape for
  thirteen stems (`gaps`, `tracker`, `web`, `quota`, `doctor`, `consumption`,
  `continuity`, `probe`, `websocket`, `plan`, `plan_identity`, `aiusagebar`,
  `telemetry_scan_cache`), each a file declaring a variable named after
  itself and cited 36 lines away. It fails on all thirteen before the fix, so
  the rule cannot regress into an exception for one stem.
* `test_a_bare_backticked_name_equal_to_a_stem_is_still_judged` -- the
  inverse risk: a doc that backticks `gaps` as a name is still judged against
  the cited file's declaration and still fails when the anchor is nowhere
  near it.

## 7. Re-running the measurement

The taxonomy and the candidate sweep both import the checker so `ROOT` resolves
from the script's own `__file__`; nothing is hard-coded. For a candidate rule,
run it over the whole corpus and read every hit against its cited line:

```console
$ python3 scripts/check-doc-anchors.py            # census
$ python3 scripts/test_check_doc_anchors.py       # 50 tests
```

For the historical corpus, where the eleven still stand:

```console
$ git archive 47929af^ | tar -x -C /tmp/stale
$ cp scripts/check-doc-anchors.py /tmp/stale/scripts/
$ (cd /tmp/stale && python3 scripts/check-doc-anchors.py)
```

That prints the four failures above and nothing else. To reproduce the credit
taxonomy, instrument the three credits rather than editing the checker:

```python
import importlib.util
spec = importlib.util.spec_from_file_location("cda", "scripts/check-doc-anchors.py")
cda = importlib.util.module_from_spec(spec); spec.loader.exec_module(cda)
for anchor in (cda.evaluate(a) for doc in cda.doc_files() for a in cda.extract_anchors(doc)):
    if anchor["result"] != "ok":
        continue
    named = cda.named_declarations(anchor)
    lines = anchor.get("lines") or []
    msgs = [m for m in cda.quoted_messages(anchor) if len(cda.message_words(m)) >= 2]
    toks = cda.claimed_code(anchor, lines)[0]
    lits = cda.quoted_literals(cda.claim_clause(anchor))
    print(anchor["doc"], anchor["lineno"], bool(named), bool(msgs), bool(toks), bool(lits))
```

An anchor whose four booleans are all false is vacuous -- there are 245 of them.

## Appendix: every hit, per candidate

Each list below is the full set of currently passing anchors a candidate
rule would fail, in the order the checker walks the tree. Every line was
read against its cited line: all of them are LEGITIMATE TOLERANCE (a
correct or acceptably adjacent citation), which is what the count in [§4](#4-candidate-rules-for-the-majority-case-251-vacuous-anchors)
reports. The lists sit in a fenced block so this document's own gate does
not read them as citations. D (1 hit) and E (13 hits) are not listed here
because their hits are named in [§4](#4-candidate-rules-for-the-majority-case-251-vacuous-anchors): D's single hit is the citation of a test's
declaration line whose body wires the named route, and E's are the
trailing-prose fragments.

### A2 -- 43 hits

```text
docs/design/performance-analytics.md:90  internal/report/compare.go:139
docs/design/token-badger-overhaul.md:154  cmd/tokenbadger/websocket.go:315-320
docs/design/token-badger-overhaul.md:203  cmd/tokenbadger/websocket.go:324-328
docs/design/token-badger-overhaul.md:203  cmd/tokenbadger/websocket.go:1429-1432
docs/qa/edge-trigger-identity.md:19  headlineWindowMoved
docs/qa/era-cutoff-day-rule.md:18  internal/provider/upstream.go:25-28
docs/qa/era-cutoff-day-rule.md:24  internal/provider/upstream.go:991-994
docs/qa/explore-warmer-isolation-landing.md:78  cmd/tokenbadger/explore.go:61
docs/qa/explore-warmer-isolation-landing.md:96  cmd/tokenbadger/explore.go:61
docs/qa/explore-warmer-isolation-landing.md:98  cmd/tokenbadger/explore.go:120
docs/qa/item-verification-evidence-bundle.md:87  app.js:2858
docs/qa/item-verification-evidence-bundle.md:176  continuity.go:26
docs/qa/openrouter-cache-inventory.md:109  internal/provider/sync.go:922
docs/qa/single-mechanism-post-freeze.md:160  probe.go:208
docs/qa/single-mechanism-post-freeze.md:38  internal/quota/probe.go:93-103
docs/reference/host-layout-and-quota-pipeline.md:667  headlineWindowMoved
docs/research/agy-capture-evidence.md:38  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:101  internal/agy/statusline.go:97-125
docs/research/agy-capture-evidence.md:102  internal/agy/statusline.go:201-219
docs/research/agy-capture-evidence.md:108  internal/agy/statusline.go:201-219
docs/research/agy-capture-evidence.md:127  128-141
docs/research/agy-capture-evidence.md:131  internal/agy/statusline.go:144-166
docs/research/agy-capture-evidence.md:136  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:143  internal/local/antigravity.go:9-25
docs/research/agy-capture-evidence.md:156  internal/local/antigravity.go:12-15
docs/research/agy-capture-evidence.md:166  internal/local/antigravity.go:29-100
docs/research/agy-capture-evidence.md:167  internal/agy/statusline.go:144-166
docs/research/agy-capture-evidence.md:181  internal/agy/statusline.go:144-166
docs/research/agy-capture-evidence.md:182  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:210  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:232  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:242  scripts/agy-statusline-capture.py:1-89
docs/research/agy-capture-evidence.md:245  cmd/tokenbadger/agy.go:13-52
docs/research/agy-capture-evidence.md:251  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:251  27-33
docs/research/agy-capture-evidence.md:273  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:301  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:304  internal/local/antigravity.go:9-25
docs/research/agy-capture-evidence.md:307  internal/agy/statusline.go:97-105
docs/research/agy-capture-evidence.md:310  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:311  internal/local/antigravity.go:12-15
docs/research/agy-capture-evidence.md:340  scripts/agy-statusline-capture.py:1-89
docs/research/agy-capture-evidence.md:340  cmd/tokenbadger/agy.go:13-52
```

### A3 -- 8 hits

```text
docs/reference/host-layout-and-quota-pipeline.md:192  config.go:224
docs/research/agy-capture-evidence.md:38  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:156  internal/local/antigravity.go:12-15
docs/research/agy-capture-evidence.md:182  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:210  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:273  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:301  internal/agy/statusline.go:36-50
docs/research/agy-capture-evidence.md:311  internal/local/antigravity.go:12-15
```

### B -- 29 hits

```text
docs/design/performance-analytics.md:90  internal/report/compare.go:139
docs/qa/collection-gate-verification.md:220  internal/quota/aiusagebar.go:342
docs/qa/edge-continuity-failures-2026-10-08.md:27  continuity.go:28
docs/qa/edge-continuity-failures-2026-10-08.md:262  StaleSnapshotMultiple
docs/qa/edge-trigger-identity.md:14  tracker.go:755
docs/qa/era-cutoff-day-rule.md:36  internal/provider/upstream.go:49
docs/qa/era-cutoff-day-rule.md:37  internal/provider/upstream.go:1088
docs/qa/era-cutoff-day-rule.md:94  internal/provider/upstream_test.go:995
docs/qa/explore-warmer-isolation-landing.md:61  cmd/tokenbadger/explore.go:87
docs/qa/explore-warmer-isolation-landing.md:62  cmd/tokenbadger/explore.go:88
docs/qa/explore-warmer-isolation-landing.md:73  cmd/tokenbadger/explore.go:168
docs/qa/item-verification-evidence-bundle.md:512  correlate.go:43
docs/qa/item-verification-evidence-bundle.md:514  regression.go:136
docs/qa/openrouter-cache-inventory.md:35  internal/provider/sync.go:1125
docs/qa/openrouter-cache-inventory.md:35  internal/provider/sync.go:1143
docs/qa/openrouter-cache-inventory.md:40  internal/quota/cache_analysis.go:303
docs/qa/openrouter-cache-inventory.md:110  internal/quota/session_cache.go:975
docs/qa/openrouter-cache-inventory.md:132  internal/provider/upstream.go:1160
docs/qa/openrouter-cache-inventory.md:221  internal/provider/sync.go:1143
docs/qa/openrouter-cache-inventory.md:282  internal/provider/upstream.go:1031
docs/qa/openrouter-cache-inventory.md:400  internal/provider/sync.go:78
docs/qa/switch-classification-replay.md:54  internal/quota/tracker.go:785
docs/qa/switch-classification-replay.md:99  tracker.go:77
docs/reference/host-layout-and-quota-pipeline.md:192  config.go:224
docs/reference/host-layout-and-quota-pipeline.md:194  plan.go:220
docs/reference/host-layout-and-quota-pipeline.md:674  tracker.go:755
docs/reference/host-layout-and-quota-pipeline.md:716  tracker.go:479
docs/reference/tokenbadger-config-location.md:63  config.go:300
docs/research/agy-capture-evidence.md:102  internal/agy/statusline.go:201-219
```

### B2 -- 24 hits

```text
docs/design/performance-analytics.md:90  internal/report/compare.go:139
docs/design/token-badger-overhaul.md:203  cmd/tokenbadger/websocket.go:1429-1432
docs/qa/collection-gate-verification.md:220  internal/quota/aiusagebar.go:342
docs/qa/era-cutoff-day-rule.md:36  internal/provider/upstream.go:49
docs/qa/era-cutoff-day-rule.md:37  internal/provider/upstream.go:1088
docs/qa/era-cutoff-day-rule.md:94  internal/provider/upstream_test.go:995
docs/qa/explore-warmer-isolation-landing.md:73  cmd/tokenbadger/explore.go:168
docs/qa/explore-warmer-isolation-landing.md:123  cmd/tokenbadger/explore_test.go:64
docs/qa/item-verification-evidence-bundle.md:514  regression.go:136
docs/qa/openrouter-cache-inventory.md:35  internal/provider/sync.go:1125
docs/qa/openrouter-cache-inventory.md:35  internal/provider/sync.go:1143
docs/qa/openrouter-cache-inventory.md:40  internal/quota/cache_analysis.go:303
docs/qa/openrouter-cache-inventory.md:132  internal/provider/upstream.go:1160
docs/qa/openrouter-cache-inventory.md:211  internal/quota/session_cache.go:975
docs/qa/openrouter-cache-inventory.md:221  internal/provider/sync.go:1143
docs/qa/openrouter-cache-inventory.md:282  internal/provider/upstream.go:1031
docs/qa/switch-classification-replay.md:54  internal/quota/tracker.go:785
docs/reference/host-layout-and-quota-pipeline.md:192  config.go:224
docs/reference/host-layout-and-quota-pipeline.md:194  plan.go:220
docs/reference/host-layout-and-quota-pipeline.md:205  aiusagebar.go:64
docs/reference/host-layout-and-quota-pipeline.md:205  :69
docs/reference/host-layout-and-quota-pipeline.md:607  doctor.go:803
docs/reference/tokenbadger-config-location.md:63  config.go:300
docs/research/agy-capture-evidence.md:102  internal/agy/statusline.go:201-219
```

### B3 -- 33 hits

```text
docs/design/performance-analytics.md:90  internal/report/compare.go:139
docs/design/token-badger-overhaul.md:203  cmd/tokenbadger/websocket.go:1429-1432
docs/qa/collection-gate-verification.md:220  internal/quota/aiusagebar.go:342
docs/qa/era-cutoff-day-rule.md:36  internal/provider/upstream.go:49
docs/qa/era-cutoff-day-rule.md:37  internal/provider/upstream.go:1088
docs/qa/era-cutoff-day-rule.md:94  internal/provider/upstream_test.go:995
docs/qa/explore-warmer-isolation-landing.md:73  cmd/tokenbadger/explore.go:168
docs/qa/explore-warmer-isolation-landing.md:123  cmd/tokenbadger/explore_test.go:64
docs/qa/item-verification-evidence-bundle.md:514  regression.go:136
docs/qa/openrouter-cache-inventory.md:35  internal/provider/sync.go:1125
docs/qa/openrouter-cache-inventory.md:35  internal/provider/sync.go:1143
docs/qa/openrouter-cache-inventory.md:36  internal/provider/provider.go:595
docs/qa/openrouter-cache-inventory.md:36  internal/provider/provider.go:57
docs/qa/openrouter-cache-inventory.md:36  internal/provider/provider.go:601
docs/qa/openrouter-cache-inventory.md:40  internal/quota/cache_analysis.go:303
docs/qa/openrouter-cache-inventory.md:40  cmd/tokenbadger/web/static/index.html:757
docs/qa/openrouter-cache-inventory.md:78  internal/quota/cache_analysis.go:240
docs/qa/openrouter-cache-inventory.md:132  internal/provider/upstream.go:1160
docs/qa/openrouter-cache-inventory.md:211  internal/quota/session_cache.go:975
docs/qa/openrouter-cache-inventory.md:221  internal/provider/sync.go:1143
docs/qa/openrouter-cache-inventory.md:282  internal/provider/upstream.go:1031
docs/qa/switch-classification-replay.md:54  internal/quota/tracker.go:785
docs/reference/host-layout-and-quota-pipeline.md:192  config.go:224
docs/reference/host-layout-and-quota-pipeline.md:194  plan.go:220
docs/reference/host-layout-and-quota-pipeline.md:198  doctor.go:235
docs/reference/host-layout-and-quota-pipeline.md:199  doctor.go:362
docs/reference/host-layout-and-quota-pipeline.md:199  :443
docs/reference/host-layout-and-quota-pipeline.md:200  doctor.go:1014
docs/reference/host-layout-and-quota-pipeline.md:205  aiusagebar.go:64
docs/reference/host-layout-and-quota-pipeline.md:205  :69
docs/reference/host-layout-and-quota-pipeline.md:607  doctor.go:803
docs/reference/tokenbadger-config-location.md:63  config.go:300
docs/research/agy-capture-evidence.md:102  internal/agy/statusline.go:201-219
```

### C -- 28 hits

```text
docs/design/token-badger-overhaul.md:154  cmd/tokenbadger/websocket.go:315-320
docs/design/token-badger-overhaul.md:203  cmd/tokenbadger/websocket.go:324-328
docs/design/web-dashboard-ux-redesign.md:49  cmd/tokenbadger/web/static/index.html:33-59
docs/design/web-dashboard-ux-redesign.md:77  index.html:13-29
docs/qa/edge-continuity-failures-2026-10-08.md:27  continuity.go:28
docs/qa/edge-continuity-failures-2026-10-08.md:29  continuity.go:31
docs/qa/edge-continuity-failures-2026-10-08.md:262  StaleSnapshotMultiple
docs/qa/edge-continuity-failures-2026-10-08.md:265  DefaultPollInterval
docs/qa/edge-trigger-identity.md:19  headlineWindowMoved
docs/qa/explore-warmer-isolation-landing.md:78  cmd/tokenbadger/explore.go:61
docs/qa/explore-warmer-isolation-landing.md:96  cmd/tokenbadger/explore.go:61
docs/qa/item-verification-evidence-bundle.md:100  edge_chart_helpers.js:38
docs/qa/item-verification-evidence-bundle.md:111  edge_chart_helpers.js:113
docs/qa/item-verification-evidence-bundle.md:176  continuity.go:26
docs/qa/single-mechanism-post-freeze.md:143  docs/reference/host-layout-and-quota-pipeline.md:202
docs/reference/host-layout-and-quota-pipeline.md:169  probe.go:276
docs/reference/host-layout-and-quota-pipeline.md:169  probe.go:280
docs/reference/host-layout-and-quota-pipeline.md:667  headlineWindowMoved
docs/research/agy-capture-evidence.md:58  internal/quota/probe.go:297
docs/research/agy-capture-evidence.md:131  internal/agy/statusline.go:144-166
docs/research/agy-capture-evidence.md:136  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:156  internal/local/antigravity.go:12-15
docs/research/agy-capture-evidence.md:167  internal/agy/statusline.go:144-166
docs/research/agy-capture-evidence.md:181  internal/agy/statusline.go:144-166
docs/research/agy-capture-evidence.md:232  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:251  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:310  internal/agy/statusline.go:1-11
docs/research/agy-capture-evidence.md:311  internal/local/antigravity.go:12-15
```

