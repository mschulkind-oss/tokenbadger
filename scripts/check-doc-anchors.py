#!/usr/bin/env python3
"""Check Markdown line-anchored code references against the source tree.

WHAT THIS IS
    Documentation in this repo points at source lines with anchors of the form
    `file.go#L123` (a Markdown link target), `file.go:123`, a bare `:123`
    continuation, or a range (`file.go:33-58`, `#L33-L58`). Code moves; the
    anchors do not. A hand sweep missed one -- docs/reference/host-layout-and-
    quota-pipeline.md cited two blank lines for the ai-usagebar config
    discovery -- so this script re-checks the whole docs tree mechanically.

WHAT IT FLAGS (exit 1)
    * a cited line that is blank
    * a cited line beyond end-of-file
    * a cited range whose start or end is out of bounds, or whose lines are all blank
    * a cited line that carries nothing but closing punctuation (`}`, `});`,
      `},`, `);`). That is the shape a stale anchor takes when an edit moved the
      construct it named upward and left the number on the brace that closed the
      block: of the eleven stale anchors the 47929af sweep re-pointed, two
      (docs/qa/item-verification-evidence-bundle.md's `app.js:2842` and
      `:2939`) cited a bare `});`. Measured over the whole docs tree before
      adoption: 0 of the 439 passing anchors cite such a line, so the rule has
      no false positives. A comment-only cited line was measured as the same
      rule and rejected -- 43 passing anchors deliberately cite the comment
      above a declaration.
    * a cited in-repo file that no longer exists, whether the anchor is written
      root-relative (`internal/quota/gone.go:5`) or relative to the linking doc
      (`../../internal/quota/gone.go` from docs/x/y.md). A relative anchor is
      normalized lexically against the doc's directory; if it lands inside the
      repo root, a missing file is a failure, not a skip.
    * an anchor whose neighbourhood names, as inline code, a symbol the cited
      file declares, when the cited line is consistent with none of them: not
      on (or within SYMBOL_NEIGHBOR lines of) a use of the name, not within
      SYMBOL_NEAR lines of the declaration, and not inside the declaration's
      body. That is the drift the line-only checks cannot see -- an anchor
      that has moved onto a real but unrelated line, e.g. naming
      `runQuotaWatch` while citing `quota.go:285` after the function moved to
      310. One consistent symbol is enough, so a paragraph naming several
      symbols is never failed by a neighbour's name. A path is not a name:
      no component of a backticked `path.ext:NNN` -- the file stem above all
      -- counts as a symbol the prose named (see DECLARATIONS), because a
      file that declares a variable named after its own stem used to charge
      the anchor's own label against that variable.
    * an anchor whose sentence quotes an output message ("excluded cutoff-day
      (...) timing rows: N, generations: M") when no two-word run of that
      message appears within MESSAGE_NEIGHBOR lines of the cited lines. A
      quoted message is a claim about what the cited line prints, and the
      symbol check cannot see it: a message is not a declared name. This is
      the drift that produced the rule -- docs/qa/era-cutoff-day-rule.md cited
      `performance.go:338-339` for that message after the printf moved to
      344-345, and both cited lines were real, non-blank, and name-free.
    * an anchor whose citation clause names, as inline code, a code-shaped
      token the cited file contains (`created_at__day`, `window_minutes`, a
      declared name) when that token appears nowhere in the cited lines or
      their SYMBOL_NEIGHBOR neighbours, and the anchor does not sit inside
      that name's declaration body. This is the systemic hole the other
      checks leave: commit d2f5922 shifted `internal/provider/sync.go` by +28
      lines and left nine anchors in docs/qa/era-cutoff-day-rule.md on
      unrelated lines -- `sync.go:515-536` cited for the `created_at__day`
      fallback was `return nil, errors.New("missing data rows")`,
      `upstream_test.go:791` cited for a test was the closing brace of a
      different test -- and every line was real, non-blank, and either
      name-free or near a name the sentence happened to carry. Only a
      code-shaped token is judged (snake_case, CamelCase, dotted,
      underscore-bearing); ordinary prose words, all-caps acronyms, paths,
      hyphenated compounds, file names, and a token the cited file merely
      uses from another file's declaration are not. See METHOD for how the
      clause is delimited.
    * an anchor whose citation clause quotes a STRING LITERAL (`/workspace`,
      `~/.pi/agent/auth.json`, `--home-user-projects-app--`) when that
      literal appears nowhere within SYMBOL_NEIGHBOR lines of the cited lines
      and the anchor does not cite a declaration's own first line (a
      declaration-line anchor speaks for its whole body, so a literal inside
      it is on point). A literal is the one claim the other content checks
      cannot read: a path is not code-shaped, and a string constant is not a
      declared name. That is how `docs/reference/host-layout-and-quota-
      pipeline.md` cited `sync.go:216` and `:290` for `/workspace` and
      `~/.pi/agent/auth.json` after they moved to 245 and 319, and how the
      same file cited `doctor.go:960` for `/ctx/.pi/agent` when the only such
      line is 1002. All three cited lines were real, non-blank, and free of
      every token the symbol, message and code checks read.
    * any of the above, whatever its syntax: a plain-prose `path.ext:NNN` and
      a `// path:NNN` comment marker inside a fenced block are read too, not
      just a Markdown link target and a backticked span. See PLAIN ANCHORS
      for the shapes that stay unread.

WHAT IT REPORTS (advisory, exit 0)
    * a symbol named just before the anchor that is declared in the file but
      not within 25 lines of it. This is a hint to re-read, never an
      automatic failure: a line can legitimately sit inside a long function.

WHAT THE CHECKS CANNOT SEE (anchors that pass, by design)
    A symbol named in unmarked prose rather than inline code (`value`,
    `edge`), a struct field or any other name with no Go `func`/`type`/
    `const`/`var` or JavaScript `function`/`const`/`let`/`var` declaration (see
    DECLARATIONS), and a file that declares no symbol the prose names. Nor does
    the message check read prose quoted as a plain sentence: it only judges a
    quoted span that looks like output (MESSAGE_MIN_TOKENS tokens, a colon or
    parenthesis, mostly lowercase words), and it credits a message to the
    anchor that follows it in the same sentence, so a message assembled in the
    code from constants (`provider.TimingAggregationNote`) rather than spelled
    out near the cited line is a false alarm this check can raise. Those
    anchors stay the reader's responsibility. The check is deliberately biased
    towards passing on everything it cannot evaluate: a checker that cries
    wolf gets ignored, which is worse than a documented blind spot.

    The content check is biased the same way, and five anchor shapes stay
    invisible to it: a clause that names no code-shaped token at all ("still
    dropped by the day check at `upstream.go:1006`" claims a behavior, not a
    name); a claim whose only token is a plain lowercase word (`granularity`),
    which is indistinguishable from prose; a claim whose only token is a file
    name (`openrouter_generations.jsonl`), because the same shape is a correct
    citation of the struct field that carries the datum; a token introduced
    more than CONTEXT_CHARS before the anchor, as when one sentence lists five
    conventions and cites a line only for the last; and a token declared in a
    different file, which is a cross-file reference rather than a claim about
    the cited file's own content.

    The literal check is narrower still, on purpose. It reads a literal only
    when it is quoted -- backticked, or in single or double quotes -- and only
    when it is literal-shaped: a path (`/`, `~/`, `./`, `../`) or a `--`
    marker. A bare word a line carries as a string (`granularity`) is prose to
    this check, and so is a literal the sentence names without quoting it. A
    literal abbreviated with an ellipsis (`/ctx/.dotfiles/…`) is matched on
    the prefix before the ellipsis, so it verifies the path did not move
    rather than the exact glob. In a table row the literal is read from the
    anchor's own cell and the cells after it, up to the next cell that
    carries an anchor, because the file:line cell and the literal cell beside
    it are one claim; a literal in a cell before the anchor, or behind a
    later anchor, belongs to that anchor and is not judged here.

TOLERANCE: A GREEN CENSUS IS NOT AN EXACT-LINE PROOF
    Every content check above validates a claim in a neighbourhood, never on
    the cited line alone, so for an anchor that names a symbol `no failures`
    means "no more than N lines out", not "every anchor is on its exact
    line". The slack, by constant (defined below this docstring):
    * SYMBOL_NEAR = 2 (line 437) -- a declared symbol the prose names is
      credited when its declaration is within 2 lines of the anchor's first
      cited line. The 3-10 band was measured empty on two corpora before it
      was closed; see docs/qa/doc-anchor-tolerance-measurement.md.
    * SYMBOL_NEIGHBOR = 2 (line 440) -- a use of the name, a code-shaped
      token, or a quoted literal is credited within 2 lines either side of
      the cited range. A declaration line carries its own name, so this is
      also what forgives an anchor one or two lines above the declaration.
    * MESSAGE_NEIGHBOR = 3 (line 443) -- a quoted output message is
      credited within 3 lines either side of the cited range.
    * The declaration body has no distance limit: any line from the named
      declaration through its closing brace is credited by the symbol and
      content checks, so a long function can hide an anchor on a statement
      the prose does not describe.
    * SYMBOL_WINDOW = 25 (line 432) is advisory only: it prints a hint and
      never fails the run.
    * MESSAGE_MIN_TOKENS = 4 (line 446): a quoted span shorter than four
      tokens is prose, never a message claim.
    * CONTEXT_CHARS = 70 (line 450) and SENTENCE_LINES = 4 (line 449) bound
      how much prose a claim is read from; a token further back is not judged.
    What the tolerance hides:
    * an anchor one or two lines above or below the declaration it names.
      Item 76's landing left six such anchors one line above the declaration
      they named (a `probe.go` re-point measured a 62-line insertion where
      the actual insertion was 63) and two more in the new document pointed
      at unrelated lines; item 78's landing re-pointed anchors across 11
      documents. Item 76's census read 401 ok / 0 fail / TOTAL 420 before and
      after; item 78's was again identical before and after.
    * a plain-prose anchor that is real, non-blank, and names no code token
      or quoted literal. Reading the shape (see PLAIN ANCHORS) makes it
      visible; it does not make it checkable. Three of the four stale
      citations in docs/qa/contrast-audit.md are this case: `style.css:885`
      for the `#c084fc` text precedent, `:1274` for the same row, and `:1154`
      for the purple gradient stop. Only `:1274` (a blank line) failed the
      run; `:885` and `:1154` are real lines carrying no token the checks
      read. All three were re-pointed to 960, 1405, and 1285 by hand.
    * an anchor inside the declaration body that is not the line the prose
      describes, however deep in the body it sits.
    * a near-miss that lands on a plausible-looking neighbouring statement:
      a `print`, a `return`, or a closing brace a line or two from the use
      or printf the sentence is about.
    * an anchor whose citation clause names no declared symbol at all, so no
      content check runs and only blank/EOF is tested. The four citations in
      docs/qa/collection-gate-verification.md that named `plan_health.go`
      lines 482, 493, 623, and 628 for constructs now at 495, 506, 633, and
      638 passed this way: 482 and 493 were parsed and named no symbol;
      623 and 628 wrapped onto a new line and are not read. Census: unchanged.
    A green census demonstrably cannot see that drift, so a hand sweep is the
    only guard the tolerance leaves. Do not tighten these numbers without
    measuring false positives over the whole docs tree first: a noisy gate
    gets ignored, which is worse than a known hole. That measurement is now
    on record for SYMBOL_NEAR, which was the one tightening proposed but
    never run: at 10, 5, 3, 2, 1 and 0 over the docs tree, and again over
    the parent commit where the eleven stale anchors of 47929af still stood,
    no anchor newly failed. Of the 77 anchors that name a declared symbol,
    65 are credited by a use in the neighbour window and 12 by the named
    declaration's body; none by declaration distance, so SYMBOL_NEAR was
    inert. The eleven were green for other reasons: nine name no declared
    symbol at all, one names a JavaScript `function` the declaration scan
    does not match, and the one that does was forgiven by SYMBOL_NEIGHBOR,
    not by SYMBOL_NEAR. Two is adopted because it costs nothing measured and
    closes the 3-10 band; see docs/qa/doc-anchor-tolerance-measurement.md.

DECLARATIONS: WHAT COUNTS AS A DECLARED NAME
    `declaration_spans` reads Go `func`/`type`/`const`/`var` and, since item
    99, the two JavaScript shapes that pattern cannot see: `function NAME(`
    and `let NAME =`. It already read JavaScript's `const NAME` and `var
    NAME`, because those keywords are shared with Go. Without the two, a claim
    like "the rendered value is recomputed by `edgeCalibratedStepCount`
    (`app.js:2009`)" was unjudgeable: the name is a JavaScript declaration, is
    not a Go one, and carries no `_` or `.`, so the content check dropped the
    token and the anchor passed on a comment line six lines above the
    declaration. Measured over the whole docs tree, adding the two failed
    exactly two anchors -- that one and its duplicate in
    docs/qa/item-verification-evidence-bundle.md -- and both were the drift,
    with no false positives. Class methods (`NAME(...) {`) were measured in
    the same run and caught nothing the two did not, so they stay unread.

    Both JavaScript forms are matched at the start of the declaration's own
    line, so the line `declaration_spans` records is the keyword's line: the
    line the failure detail names and the line the `SYMBOL_NEAR` credit
    measures from. The first pattern started its match on the newline before
    the keyword, which recorded every JavaScript declaration one line early --
    the detail named the comment above the declaration and the credit reached
    one line further than the constant documents. Correcting it moved no
    anchor: the census is identical, 467 ok / 12 external / 10 unresolved.

    A declaration's body is the run of lines through the brace that closes it.
    A JavaScript binding that ends its statement with `;` before any brace
    opens has no body, so a `const` cannot credit an anchor twenty lines below
    it; the `;` boundary was measured with and without the JavaScript forms and
    failed nothing either way.

    A PATH IS NOT A SYMBOL NAME. The name set is read from the backticked
    spans in the anchor's window, and the anchor's own label is one of them:
    `internal/quota/gaps.go:164` contributed `internal`, `quota`, `gaps` and
    `go`, gaps.go declares a local `var gaps` at 74, and the symbol check
    therefore failed a citation of `flagStaleRestart` as if the prose had
    named that variable. The consequence was concrete and worse than a missed
    drift: the doc's author reworded an entirely correct citation to escape
    the failure. `symbol_tokens` now drops every path: any chunk carrying
    a separator, and any chunk that is a single file name. The
    collision is not specific to one file -- four files in the tree declare a
    symbol named after their own stem (`gaps`, `main`, `settings`,
    `readiness`), and any of them would do the same. A bare backticked name is
    untouched, even when it equals a stem (`gaps`), because it names the
    declaration rather than a path. Measured over the whole docs tree: the
    census is unchanged at 467 ok / 12 external / 10 unresolved, no anchor's
    name set moved, and no anchor names a declaration equal to its own file's
    stem -- so nothing that passes today passes only because of a stem match.

PLAIN ANCHORS: THE SHAPE THE LINK AND BACKTICK PASSES COULD NOT SEE
    A `path.ext:NNN` written as prose, with no backticks and no link target,
    and a `// path:NNN` comment marker annotating a quoted code block, used to
    be invisible: not read, not tolerated, not counted as skipped. The docs
    tree held 92 such occurrences, in 14 of the 84 scanned documents, and the
    shape hid real drift (docs/qa/contrast-audit.md's `style.css:885,1274`,
    docs/qa/openrouter-cache-inventory.md's `openrouter.go:261`). A plain pass
    now reads them and holds each one to every check above.

    What the plain pass reads:
    * a `path.ext:NNN` or `path.ext:N-M` on a prose line, when the extension
      is in ANCHOR_EXTENSIONS and the link or backtick pass has not already
      claimed that span on that line.
    * a comma list after one file name (`websocket.go:315-320,435-440`), every
      member of it. INLINE_COLON_RE is `$`-anchored, so the backticked form of
      that span is dropped whole; the plain pass reads the members instead.
    * a comment-marker line inside a fenced block (`// internal/quota/
      tracker.go:478`), because it annotates the quoted code with the line it
      came from. That is a citation.

    What the plain pass does NOT read, as an explicit rule and not by luck:
    any other line inside a fenced block. A fence is quoted material -- a
    captured command, a `go test` failure log, an `rg` listing, a pasted
    source excerpt, a BEFORE/AFTER table -- and its numbers are where things
    stood when it was captured. Of the 92 occurrences, 79 were fenced and 63
    of those are quoted output; excluding them costs no coverage and removes
    every false positive measured for this pass (three `rg` lines in
    openrouter-cache-inventory.md and one BEFORE row in
    single-mechanism-post-freeze.md). The link and backtick passes stay
    fence-blind on purpose: a backticked citation inside a log is the author's
    deliberate inline reference.

WHAT IT SKIPS (reported, never failures)
    * host-only and out-of-repo anchors: absolute paths, `file://` URLs,
      `/ctx` paths, relative anchors that climb above the repo root, and the
      pinned wirebridge project's files that
      docs/design/usage-ledger.md quotes from that project's own tree
      (internal/wirebridge*, docs/reference/wire-bridge.md). Other projects'
      files synthesize the same paths (repo-gates/vibe-benchmark quote
      sample_repo's `pkg/web/palette.go`), hence the `pkg/` skip prefix.
    * bare file names that match nothing anywhere in the tree -- another
      project's file (Pi's `runner.js`, wirebridge's `stream.go`).
    * docs/design/performance-analytics.md's "version 6 -> 7 / no named
      constant" paragraph. That is a stated design decision recorded for the
      tokStats work, not a line anchor, so this tool does not evaluate it.

METHOD / LIMITS
    The census counts *line-anchored* references only: references that pin a
    line. Symbol-only references (e.g. `parseQuotaWindows` with no line) and
    prose mentions of a file with no line are deliberately out of scope, so
    this count is smaller than a count of every code-ish token in the docs.
    Anchors are resolved relative to the linking document first, then the
    repo root, then by unique basename for bare names. A bare-name match is
    discarded when its path *relative to the repo root* crosses `.git`,
    `node_modules`, or `.yolo`; root-relative, not absolute, so a checkout
    that itself lives under a directory named `.yolo` (a worktree) still
    resolves its own bare names, while a `.yolo` inside the repo stays out.
    The census TOTAL counts everything this tool reports, so it includes the
    advisory skips: a green run of `130 ok + 19 skipped = 149` is 130 anchors
    verified against real lines, 19 deliberately not evaluated
    (external/unresolved), and 0 failures. Read the TOTAL as "anchors seen",
    never as "anchors verified".

    Three passes feed the census: link targets (`#L123`), backticked spans
    (`f.go:123`, `:123`, `123-456`), and the plain pass described under PLAIN
    ANCHORS. The plain pass added 32 anchors to the docs tree (401 ok / 10
    external / 9 unresolved / TOTAL 420 became 430 ok / 12 external / 10
    unresolved / TOTAL 452), of which 16 are comment markers, 3 are comma-list
    members, and 13 are prose citations.

    The content check reads the anchor's citation clause, not the whole
    paragraph: CONTEXT_CHARS before the anchor plus a parenthetical that
    immediately follows it, with neighbouring anchors' own labels and link
    targets blanked first, the window cut at the previous anchor and at its
    parenthetical, and the tail cut at a symbol that introduces the next
    anchor, at the next anchor, at the clause end, and (in a table row) at
    the next cell. A sentence that cites several lines therefore never
    charges one line's code token to another's. Measured on the docs tree
    when the rule was added, 125 anchors carry such a token and every one of
    them resolved; the only failures were the stale anchors the rule exists
    to catch.

    The literal check was measured the same way before it was adopted: 25
    anchors in the docs tree carry a quoted literal, and the rule failed 4 of
    them. Each was inspected: `probe.go:208` (declaration at 214),
    `sync.go:216` and `:290` (`/workspace` at 245, `~/.pi/agent/auth.json`
    at 319), and `doctor.go:960` (`/ctx/.pi/agent` at 1002) -- four real
    drifts, no false positives, and all four were re-pointed. Two permissive
    details are what kept the set clean: a path the doc abbreviates with an
    ellipsis is matched on its prefix (`aiusagebar.go:64` and `:69` would
    otherwise fail on a correct anchor), and a row's literals are read only
    up to the next anchor (`tokenbadger-config-location.md:73` would
    otherwise be charged the `plan.go:164` cell's `/ctx/tokenbadger`).
"""

from __future__ import annotations

import os
import re
import sys
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

DOC_ROOTS = [ROOT / "docs", ROOT / "README.md", ROOT / "roadmap.md", ROOT / "AGENTS.md"]

# Only these extensions are treated as code/doc anchors. This keeps IP:port
# pairs (127.0.0.1:8214) and version numbers out of the census.
ANCHOR_EXTENSIONS = {
    "go", "py", "ts", "js", "tsx", "jsx", "sh", "json", "jsonc", "toml",
    "md", "yaml", "yml", "css", "html",
}

# A token ending in one of these is a file name, not a claim about a line;
# claimed_code leaves file names unjudged.
FILE_EXTENSIONS = ANCHOR_EXTENSIONS | {"jsonl", "mjs", "txt", "csv", "log"}

# Anchors into an external project's tree, quoted here from that tree's own
# layout. They are not defects in this repo. docs/design/usage-ledger.md §3.4
# reads the pinned wirebridge source; repo-gates/vibe-benchmark quote
# sample_repo's paths under pkg/.
EXTERNAL_PREFIXES = (
    "internal/wirebridge/",
    "internal/wirebridged/",
    "pkg/",
    "docs/reference/wire-bridge.md",
)

LINK_RE = re.compile(r"\[([^\]]*)\]\(([^)\s]+)\)")
LINK_LINE_RE = re.compile(r"#L(\d+)(?:-L?(\d+))?")
INLINE_RE = re.compile(r"`([^`]*)`")
INLINE_COLON_RE = re.compile(
    r"(?P<path>[A-Za-z0-9_./-]+\.[A-Za-z0-9]+):(?P<a>\d+)(?:-(?P<b>\d+))?$"
)
INLINE_HASH_RE = re.compile(
    r"(?P<path>[A-Za-z0-9_./-]+\.[A-Za-z0-9]+)#L(?P<a>\d+)(?:-L?(?P<b>\d+))?$"
)
COLON_CONT_RE = re.compile(r"^:(?P<a>\d+)(?:-(?P<b>\d+))?$")
RANGE_CONT_RE = re.compile(r"^(?P<a>\d+)-(?P<b>\d+)$")
# The plain pass reads the shape the link and backtick passes cannot see: a
# `path.ext:NNN` written as prose, or as a `// path:NNN` comment marker that
# annotates a quoted code block with its source location.
PLAIN_ANCHOR_RE = re.compile(
    r"(?P<path>[A-Za-z0-9_./-]+\.[A-Za-z0-9]+):(?P<a>\d+)(?:-(?P<b>\d+))?"
)
# A comma list after one file name (`websocket.go:315-320,435-440`). The span
# form goes unread today because INLINE_COLON_RE is `$`-anchored, which drops
# every member of the list, so the plain pass reads the members it lists.
LIST_TAIL_RE = re.compile(r"(?:,\s*\d+(?:-\d+)?)+")
LIST_MEMBER_RE = re.compile(r"\d+(?:-\d+)?")
# A fenced block is quoted material -- captured command output, a test log, an
# `rg` listing, a pasted source excerpt -- not prose about the tree. The plain
# pass reads an anchor inside one only on a comment-marker line, where the
# author annotates the quoted code with the line it came from.
FENCE_RE = re.compile(r"^\s*(?:```+|~~~+)")
QUOTED_MARKER_RE = re.compile(r"^\s*(?://|#)\s*[A-Za-z0-9_./-]+\.[A-Za-z0-9]+:\d+")
IDENT_RE = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")
# Inline code and a double quote closed on the same line. An unbalanced quote
# left open across lines is prose punctuation, not a quoted message.
SPAN_RE = re.compile(r"`[^`\n]*`|\"[^\"\n]*\"")
# An escaped quote is not a delimiter: the YAML frontmatter's
# `summary: "... `\"window_switch\":true` ..."` used to read the prose before
# the escape as a quoted output message, and charged it to the citation inside.
DOUBLE_QUOTE_RE = re.compile(r'(?<!\\)"((?:\\.|[^"\\\n]){8,})"')
# A literal may be quoted either way: `--flag` in code, '--flag' in a sentence.
SINGLE_OR_DOUBLE_QUOTE_RE = re.compile(r'"([^"\n]{2,})"|\'([^\'\n]{2,})\'')
# The content check reads the citation clause, not the paragraph: one context
# window either side of the anchor, cut at the neighbouring anchors.
CLAUSE_RE = re.compile(
    r"`(?:[A-Za-z0-9_./-]+\.[A-Za-z0-9]+[:#]L?\d+(?:-L?\d+)?|:\d+(?:-\d+)?|\d+-\d+)`"
    r"|\[[^\]]*\]\([^)\s]+#L\d+[^)\s]*\)"
)
CLAUSE_PAREN_RE = re.compile(r"\s*\([^()]*\)")
CLAUSE_END_RE = re.compile(r"[.!?;:][\"')\]]*\s")
URL_RE = re.compile(r"[a-zA-Z][a-zA-Z0-9+.-]*://\S+")
TOKEN_PUNCTUATION = ".,;:()[]\"'!?"
# A sentence ends at terminal punctuation followed by whitespace; spans are
# masked before this runs so the dots in `(...)` and `file.go:12` do not count.
SENTENCE_END_RE = re.compile(r"[.!?:][\"')\]]*\s")

# A literal claim ends where the doc abbreviates it; the prefix before the
# ellipsis is still a claim about the line, so it is matched, not discarded.
ELLIPSIS = ("\u2026", "...")
SYMBOL_WINDOW = 25
# A named symbol within this many lines of the anchor is plausibly what the
# anchor means. Two, not ten: the neighbour window below already credits a
# declaration on or beside the cited line, and the 3-10 band measured empty
# (docs/qa/doc-anchor-tolerance-measurement.md).
SYMBOL_NEAR = 2
# A citation may sit a line or two off a wrapped use of the name (a call split
# across lines), so the "on the symbol" test reads this many lines either side.
SYMBOL_NEIGHBOR = 2
# The message check reads this many lines either side of the cited range: a
# printf routinely splits its format string from the arguments that fill it.
MESSAGE_NEIGHBOR = 3
# Four tokens, not two: "the day rule" is an ordinary prose quote, and the
# threshold is what keeps prose quotes out of the check.
MESSAGE_MIN_TOKENS = 4
# A sentence that wraps over more lines than this is quoted prose, not a claim
# introducing an anchor, so the walk back stops rather than reaching upward.
SENTENCE_LINES = 4
CONTEXT_CHARS = 70
IN_REPO_TOP_DIRS = {"cmd", "internal", "docs", "scripts", "extensions", "data"}
# Directories a bare-name anchor must never resolve into: a git store, a
# vendored dependency tree, or the durable scratch tree. Matched against the
# path RELATIVE TO ROOT so an ancestor of ROOT with one of these names (the
# `.yolo` worktree root) does not hide every file in the checkout.
EXCLUDED_PARTS = {".git", "node_modules", ".yolo"}
# A cited line carrying only closing punctuation. The rule exists because a
# block that shrinks leaves the anchor on the brace that closed it, which is a
# real, non-blank line no content check can judge: `app.js:2842` was `});` after
# the plot geometry moved to 2848. Zero of the 439 passing anchors cite such a
# line, so it costs nothing; a comment-only line does not qualify, because
# citing the comment above a declaration is a deliberate and common anchor.
PUNCTUATION_ONLY_RE = re.compile(r"^[}\]);,]+$")


def doc_files() -> list[Path]:
    files: list[Path] = []
    for root in DOC_ROOTS:
        if root.is_dir():
            files.extend(sorted(root.rglob("*.md")))
        elif root.exists():
            files.append(root)
    return files


def is_external_path(raw: str) -> bool:
    if raw.startswith("file://") or raw.startswith("/"):
        return True
    if raw == "ctx" or raw.startswith("ctx/") or "/ctx/" in raw:
        return True
    return False


def is_excluded(path: Path) -> bool:
    """Whether a bare-name candidate sits in an excluded directory of the
    repo itself. Only parts below ROOT count: a checkout under `.yolo/...`
    has no excluded part of its own, and its bare names must still resolve."""
    try:
        parts = path.relative_to(ROOT).parts
    except ValueError:
        return True
    return bool(EXCLUDED_PARTS & set(parts))


def resolve(doc: Path, raw: str) -> tuple[str, object]:
    """Resolve an anchor path to (status, target), status in
    ok / external / missing / ambiguous."""
    raw = raw.split("#")[0]
    if not raw:
        return ("external", raw)
    if is_external_path(raw) or raw.startswith(EXTERNAL_PREFIXES):
        return ("external", raw)
    candidate = doc.parent / raw
    if candidate.exists():
        return ("ok", candidate.resolve())
    root_candidate = ROOT / raw
    if root_candidate.exists():
        return ("ok", root_candidate.resolve())
    if "/" not in raw and not raw.startswith("."):
        matches = [p for p in ROOT.rglob(raw) if not is_excluded(p)]
        if len(matches) == 1:
            return ("ok", matches[0])
        if len(matches) > 1:
            return ("ambiguous", matches)
    return ("missing", raw)


def repo_relative(doc: Path, raw: str) -> str | None:
    """Lexically normalize a relative anchor against the linking doc's
    directory and return its repo-root-relative form, or None when the anchor
    is a bare name, an absolute/URL path, or climbs above the repo root.

    `../` is normalized without touching the filesystem, so a leading `..`
    can no longer masquerade as "outside the repo":
    `../../internal/quota/gone.go` from docs/x/y.md normalizes to
    `internal/quota/gone.go` and is then judged in-repo."""
    if "/" not in raw or raw.startswith("/") or raw.startswith("file://"):
        return None
    normalized = Path(os.path.normpath(doc.parent / raw))
    try:
        return str(normalized.relative_to(ROOT))
    except ValueError:
        return None


def around(line: str, start: int, end: int) -> str:
    """The prose that introduces an anchor. In this repo the symbol a line
    anchor names sits immediately before it ("`QuotaConfig` at `plan.go:184`"),
    so a short leading window catches the claim without pulling in a whole
    table row or a neighboring anchor's symbol."""
    return line[max(0, start - CONTEXT_CHARS):end]


def symbol_like(token: str, basename: str) -> bool:
    if token == basename or token.lower() in {"http", "https", "json"}:
        return False
    if len(token) < 4:
        return False
    return "_" in token or any(c.isupper() for c in token[1:])


def identifier_window(line: str, start: int, end: int, chars: int = CONTEXT_CHARS) -> tuple[int, int]:
    """The character span the symbol check reads around an anchor: `chars`
    either side of the anchor's own label, snapped outward to identifier
    boundaries so a window never cuts a symbol in half (a truncated
    `nQuotaWatch` matches nothing). Inline-code spans must sit wholly inside
    the window to count."""
    lo = max(0, start - chars)
    while lo > 0 and (line[lo - 1].isalnum() or line[lo - 1] == "_"):
        lo -= 1
    hi = min(len(line), end + chars)
    while hi < len(line) and (line[hi].isalnum() or line[hi] == "_"):
        hi += 1
    return lo, hi


def decl_body_end(lines: list[str], decl: int) -> int:
    """0-based index of the line closing the declaration at 0-based `decl`,
    or the last line when it never closes (no body, or braces inside a string
    literal). Being generous only makes the symbol check more permissive.

    A statement that ends with `;` before any brace opens has no body: the
    JavaScript bindings `declaration_spans` now reads (`const w = 1000;`) are
    statements, not blocks, and without this boundary each would claim every
    line through the next block's closing brace as its body -- which is the
    credit the symbol and content checks use for `decl <= anchor <= body_end`.
    Go declarations never end a signature with `;`, so a wrapped `func`
    signature whose brace sits on a later line still opens its body."""
    depth = 0
    opened = False
    for i in range(decl, len(lines)):
        for ch in lines[i]:
            if ch == "{":
                depth += 1
                opened = True
            elif ch == "}" and opened:
                depth -= 1
                if depth <= 0:
                    return i
        if not opened and lines[i].rstrip().endswith(";"):
            return i
    return len(lines) - 1


# The two JavaScript declaration shapes the Go pattern above cannot see: it
# already reads `const NAME` and `var NAME`, because those keywords are shared,
# but it has no `function` or `let` keyword to match. The statement has to
# start its line, so an inline `x = function foo()` expression is not read;
# `export` and `async` are the prefixes that keep the keyword off the line
# start. Class methods (`NAME(...) {`) were measured and added nothing.
#
# `(?m)^` matches at the line start, so `match.start()` is the declaration's
# own line and `declaration_spans` records that line. A `(?:^|\n)` alternative
# matches the newline *before* the line instead, one character into the
# previous line, which recorded every JavaScript declaration one line early:
# the failure detail named the comment above the declaration and the
# `SYMBOL_NEAR` distance credit reached one line further than documented.
JS_DECL_RE = re.compile(
    r"(?m)^[ \t]*(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_$][\w$]*)"
    r"|^[ \t]*(?:export\s+)?let\s+([A-Za-z_$][\w$]*)\s*="
)


def declaration_spans(lines: list[str], methods: bool = False) -> dict[str, tuple[int, int]]:
    """Declaration line and body span (1-based, inclusive) of every
    func/type/const/var the file declares, keyed by name.

    `methods` also matches a receiver form (`func (t *Tracker) Tick`). The
    symbol check leaves it off: a method named in prose would then be judged
    by the same window as a function, which is a separate tightening. The
    content check turns it on, because a line inside a named method is a
    legitimate anchor for a claim that names that method.

    A JavaScript file names its functions with `function NAME(` and its
    bindings with `const`/`let`/`var` `NAME =`; the Go pattern above already
    reads the `const` and `var` forms, so only `function` and `let` are added
    here. A name declared with either was invisible to every content check
    before them (see DECLARATIONS in the module docstring). Class methods were
    measured and added nothing, so they are not read."""
    receiver = r"(?:\([^)\n]*\)\s*)?" if methods else ""
    file_text = "\n".join(lines)
    spans: dict[str, tuple[int, int]] = {}
    patterns = [
        rf"\b(?:func|type|const|var)\s+{receiver}([A-Za-z_][A-Za-z0-9_]*)",
        JS_DECL_RE,
    ]
    for pattern in patterns:
        for match in re.finditer(pattern, file_text):
            name = next(group for group in match.groups() if group)
            if name in spans:
                continue
            decl = file_text[:match.start()].count("\n")
            spans[name] = (decl + 1, decl_body_end(lines, decl) + 1)
    return spans


def symbol_tokens(span: str) -> set[str]:
    """The identifiers in one inline-code span that can name a symbol.

    A path is not a name. `internal/quota/gaps.go:164` contributes the
    identifiers `internal`, `quota`, `gaps` and `go`, and gaps.go declares a
    local `var gaps` at 74 -- so reading the stem as a symbol name charged a
    citation of `flagStaleRestart` against a variable the prose never
    mentions, and the doc's author reworded an entirely correct citation to
    escape the failure. A gate that degrades a document is worse than one
    that misses a drift, so every path component is dropped here: a chunk
    carrying a separator is a path, and so is a chunk that is a single file
    name. The same collision waits at every other stem (`tracker.go`, `web.go`,
    `plan.go`, `plan_identity.go`, `telemetry_scan_cache.go`, ...), which is
    why this is a shape rule rather than an exception for one file.

    A bare backticked name is untouched, even when it equals a stem: `gaps`
    names the declaration, and a doc that says so is making a symbol claim.
    The path test is per chunk rather than per span, so a span that carries a
    citation and a name (`gaps.go:164 flagStaleRestart`) still contributes the
    name."""
    tokens: set[str] = set()
    for chunk in re.split(r"[\s()\[\],;'\"=]+", span):
        if not chunk or "/" in chunk or "\\" in chunk:
            continue
        name = chunk.split(":", 1)[0].split("#", 1)[0].rstrip(",.;")
        if name.rsplit(".", 1)[-1].lower() in FILE_EXTENSIONS:
            continue
        tokens.update(IDENT_RE.findall(chunk))
    return tokens


def named_declarations(anchor: dict) -> dict[str, tuple[int, int]]:
    """The symbols an anchor's neighbourhood names as inline code that the
    cited file declares, mapped to their (declaration line, body end). Only
    backticked spans count: a bare prose word can equal a declared name by
    accident (`value` in a JS file, `edge` in tracker.go) and would make the
    check cry wolf. A path contributes no names at all -- see
    `symbol_tokens` for the file-stem false positive that rule removes."""
    lines = anchor.get("lines") or []
    line = anchor.get("line", "")
    if not lines or not line:
        return {}
    lo, hi = identifier_window(line, anchor.get("col", 0), anchor.get("col_end", 0))
    spans = declaration_spans(lines)
    named: set[str] = set()
    for match in INLINE_RE.finditer(line):
        if match.start(1) >= lo and match.end(1) <= hi:
            named.update(symbol_tokens(match.group(1)))
    return {name: spans[name] for name in named if name in spans}


def symbol_mismatch(anchor: dict) -> str:
    """The failure detail when the anchor's prose names a declared symbol but
    the cited line is consistent with none of them, else ""."""
    named = named_declarations(anchor)
    lines = anchor.get("lines") or []
    if not named or not lines:
        return ""
    start = anchor["start"]
    end = int(anchor["end"]) if anchor["end"] else start
    for name, (decl, body_end) in named.items():
        window = range(max(0, start - 1 - SYMBOL_NEIGHBOR), min(len(lines), end + SYMBOL_NEIGHBOR))
        if any(re.search(rf"\b{re.escape(name)}\b", lines[i]) for i in window):
            return ""
        if abs(decl - start) <= SYMBOL_NEAR:
            return ""
        if decl <= start <= body_end or decl <= end <= body_end:
            return ""
    where = ", ".join(f"{name} (declared at line {decl})" for name, (decl, _) in sorted(named.items()))
    return (f"cites line {start}, but the prose names {where}; cite the symbol "
            f"without a line number, or re-point the anchor")


def mask_spans(text: str) -> str:
    """`text` with inline-code and quoted spans blanked, so punctuation inside
    them cannot read as a sentence boundary."""
    return SPAN_RE.sub(lambda match: " " * len(match.group(0)), text)


def doc_sentence(anchor: dict) -> str:
    """The prose that introduces the anchor: its own line up to the label,
    plus the lines above it, cut after the first sentence end outside code and
    quotes. Unlike `around`, this follows a sentence that wraps, which is how
    a claim and its anchor end up on different lines."""
    lines = anchor.get("doc_lines") or []
    parts: list[str] = []
    last = anchor["lineno"] - 1
    for i in range(last, max(-1, last - SENTENCE_LINES), -1):
        line = lines[i]
        if i == anchor["lineno"] - 1:
            parts.append(line[: anchor["col"]])
        elif not line.strip() or line.lstrip().startswith("#"):
            break
        else:
            parts.append(line)
        joined = "\n".join(reversed(parts))
        ends = list(SENTENCE_END_RE.finditer(mask_spans(joined)))
        if ends:
            return joined[ends[-1].end():]
    return "\n".join(reversed(parts))


def message_shaped(text: str) -> bool:
    """True for a quoted output message ("timing rows: N"), false for a nested
    anchor, a path, a code fragment, or a sentence quoted from the prose. The
    shape test is the whole guard against crying wolf: a message is prose
    words, so it is mostly lowercase and carries a colon or a parenthesized
    placeholder, which no symbol name or CLI usage line does."""
    if INLINE_COLON_RE.match(text) or INLINE_HASH_RE.match(text):
        return False
    if any(ch in text for ch in "/={}"):
        return False
    tokens = text.split()
    if len(tokens) < MESSAGE_MIN_TOKENS or (":" not in text and "(" not in text):
        return False
    plain = [
        token for token in tokens
        if token.strip(TOKEN_PUNCTUATION).isalpha()
        and token.strip(TOKEN_PUNCTUATION).islower()
    ]
    return len(plain) * 2 >= len(tokens)


def message_words(text: str) -> list[str]:
    """The lowercase words of a message, with printf verbs, digits and
    one-letter placeholders (`N`, `M`) dropped so they never have to match."""
    words = []
    for token in IDENT_RE.findall(text):
        token = token.lower().strip("_")
        if len(token) >= 3:
            words.append(token)
    return words


def word_runs(words: list[str], size: int = 2) -> set[tuple[str, ...]]:
    """Every `size`-word run in `words`. Two texts are compared on a shared
    phrase, not on single words, which any line can carry by accident."""
    return {tuple(words[i:i + size]) for i in range(len(words) - size + 1)}


def quoted_messages(anchor: dict) -> list[str]:
    """Message-shaped spans quoted in the sentence that introduces the anchor.
    A span before an earlier anchor-shaped reference belongs to that anchor, so
    a sentence citing several lines does not charge every message to each."""
    sentence = doc_sentence(anchor)
    link_labels = [(match.start(1), match.end(1)) for match in LINK_RE.finditer(sentence)]
    spans: list[tuple[int, str]] = []
    for match in INLINE_RE.finditer(sentence):
        if any(match.start(1) >= start and match.end(1) <= end for start, end in link_labels):
            continue  # a Markdown link's label is the link's, not a quoted message
        spans.append((match.start(1), match.group(1)))
    spans.extend(
        (match.start(1), match.group(1)) for match in DOUBLE_QUOTE_RE.finditer(sentence)
    )
    spans.sort()
    messages: list[str] = []
    for _, text in spans:
        if INLINE_COLON_RE.match(text) or INLINE_HASH_RE.match(text):
            messages.clear()  # an earlier anchor owns what precedes it
            continue
        if message_shaped(text):
            messages.append(text)
    return messages


def message_mismatch(anchor: dict) -> str:
    """The failure detail when the anchor's sentence quotes an output message
    and no two-word run of it appears near the cited lines, else ""."""
    lines = anchor.get("lines") or []
    if not lines:
        return ""
    messages = [m for m in quoted_messages(anchor) if len(message_words(m)) >= 2]
    if not messages:
        return ""
    start = anchor["start"]
    end = int(anchor["end"]) if anchor["end"] else start
    window = word_runs(message_words(" ".join(
        lines[max(0, start - 1 - MESSAGE_NEIGHBOR):min(len(lines), end + MESSAGE_NEIGHBOR)]
    )))
    if any(word_runs(message_words(message)) & window for message in messages):
        return ""
    cited = f"{start}-{end}" if end > start else str(start)
    return (f"cites line {cited}, but the sentence quotes the message "
            f"\"{messages[0]}\" and no two words of it appear within "
            f"{MESSAGE_NEIGHBOR} lines; re-point the anchor at the line that prints it")


def code_shaped(token: str) -> bool:
    """True for an identifier-shaped claim token -- snake_case, CamelCase,
    dotted, or underscore-bearing -- and false for an ordinary prose word.

    The shape test is what keeps the check from crying wolf: `window_minutes`
    and `g.CreatedAt` are claims a source line must carry, while `the`,
    `window`, all-caps acronyms (`RECORDED`, `TTL`, `GET`) and hyphenated or
    slashed compounds (`openai-completions`, `pkg/web`) are prose. A token is
    matched with its separators removed, so a JSON key and the Go field it
    fills (`window_minutes` / `WindowMinutes`) count as the same claim."""
    if len(token) < 3 or token[0] == "." or token[-1] == ".":
        return False
    if "-" in token or "/" in token:
        return False
    core = token.replace(".", "")
    if core.isupper() or not any(ch.islower() for ch in core):
        return False
    return "_" in token or "." in token or any(ch.isupper() for ch in token[1:])


def normalized(token: str) -> str:
    """`token` without identifier separators, lowercased, so a JSON key and
    the Go field it fills compare equal."""
    return re.sub(r"[_.]", "", token).lower()


def masked_clause(text: str) -> str:
    """`text` with URLs, link labels and targets, and anchor labels removed,
    so the claim window carries only the prose and the code the prose names.

    An anchor span is replaced whole -- delimiters included -- by one space,
    not by a run of blanks: a window that later cuts the text at a fixed
    width must never leave half a span's backtick behind, because a lone
    delimiter pairs with the next span's and hides it from the blanking."""
    text = URL_RE.sub(lambda match: " " * len(match.group(0)), text)
    spans: list[tuple[int, int]] = []
    for match in LINK_RE.finditer(text):
        spans.append((match.start(1), match.end(1)))
        spans.append((match.start(2), match.end(2)))
    for match in INLINE_RE.finditer(text):
        content = match.group(1)
        if (INLINE_COLON_RE.match(content) or INLINE_HASH_RE.match(content)
                or COLON_CONT_RE.match(content) or RANGE_CONT_RE.match(content)):
            spans.append((match.start(), match.end()))
    out: list[str] = []
    cursor = 0
    for lo, hi in sorted(spans):
        if lo < cursor:
            continue
        out.append(text[cursor:lo])
        out.append(" ")
        cursor = hi
    out.append(text[cursor:])
    return re.sub(r" {2,}", " ", "".join(out))


def trailing_window(text: str, chars: int) -> str:
    """The last `chars` characters of `text`, minus a straddling inline span.
    An odd number of backticks means the window cut a code span in half; the
    first delimiter closes it, so everything up to and including that
    delimiter is dropped rather than read as prose."""
    window = text[-chars:]
    if window.count("`") % 2:
        cut = window.find("`")
        if cut >= 0:
            window = window[cut + 1:]
    return window


def claim_clause(anchor: dict) -> str:
    """The code the anchor's own citation clause names.

    The clause is CONTEXT_CHARS before the anchor plus a parenthetical
    immediately after it, minus the neighbouring anchors' claims: the leading
    window starts after the previous anchor and its parenthetical ("`A`
    (`f.go:3`), and at `f.go:9`" charges nothing to `f.go:9` from `A`), and
    the trailing one stops at a symbol that introduces the next anchor, at
    the next anchor, at the end of the clause, and -- in a table row, where
    each cell is its own claim -- at the next cell. A link label is included
    when it is the claim (`[`checkEdgeDeltas`](...#L1036)`), never when it is
    the anchor's path.

    The trailing window is limited to a parenthetical because that is the one
    shape in this docs tree where a claim follows its anchor ("`f.go:342` (in
    `filterCollectablePlanIDs`, which then ...)"). An unrestricted trailing
    window picks up the next clause's symbols and charges them to this line."""
    row = anchor["line"].lstrip().startswith("|")
    leading = anchor["line"][: anchor["col"]] if row else doc_sentence(anchor)
    previous = None
    for match in CLAUSE_RE.finditer(leading):
        previous = match
    if previous:
        cut = previous.end()
        parenthetical = CLAUSE_PAREN_RE.match(leading, cut)
        leading = leading[parenthetical.end() if parenthetical else cut:]
    # The anchor's own opening backtick ends the leading text; it would pair
    # with the next span's delimiter and hide that span from the blanking.
    if leading.count("`") % 2:
        leading = leading[:-1]
    before = trailing_window(masked_clause(leading), CONTEXT_CHARS)

    tail_start = anchor["col_end"]
    if anchor["form"] == "link":
        close = anchor["line"].find(")", anchor["col_end"])
        if close >= 0:
            tail_start = close + 1
    after = anchor["line"][tail_start:tail_start + CONTEXT_CHARS]
    if after.count("`") % 2 and after.startswith("`"):
        after = after[1:]
    if not re.match(r"\s*\(", after):
        after = ""
    for span in INLINE_RE.finditer(after):
        following = after[span.end():]
        if re.match(r"\s*(?:at|in|is|from)?\s*\[", following) or re.match(r"\s*:?\s*\[", following):
            after = after[:span.start()]
            break
    after = masked_clause(after)
    end = CLAUSE_END_RE.search(after)
    if end:
        after = after[:end.start()]
    if row:
        cell = after.find("|")
        if cell >= 0:
            after = after[:cell]

    label = anchor["label"] if anchor["form"] == "link" else ""
    return label + " " + before + " " + after


def claimed_code(anchor: dict, lines: list[str]) -> tuple[set[str], dict[str, tuple[int, int]]]:
    """The code-shaped tokens the anchor's clause claims the cited file
    contains, plus the file's declarations.

    A token is kept only when the cited file mentions it somewhere (a claim
    about a file that never contains the name is unjudgeable, and failing it
    would cry wolf on prose that names another file's symbol), and only when
    the file itself declares it or it is data-shaped (`_` or `.`: a JSON key,
    a log field). A plain CamelCase name declared in another file is a
    cross-file reference -- the cited file merely uses it -- so it is not
    judged either. A file name is not judged: a row that names the log a
    datum is stored in and cites the struct field that carries it
    (docs/qa/openrouter-cache-inventory.md's `cached_tokens` row) is correct,
    and no shape test separates it from a stale citation of the writer."""
    clause = claim_clause(anchor)
    file_text = "\n".join(lines)
    file_names = {normalized(word) for word in IDENT_RE.findall(file_text)}
    declared = declaration_spans(lines, methods=True)
    basename = normalized(Path(anchor["target"]).name)
    spans = [match.group(1) for match in INLINE_RE.finditer(clause)]
    if anchor["form"] == "link":
        spans.append(anchor["label"])
    tokens: set[str] = set()
    for span in spans:
        for token in re.split(r"[^A-Za-z0-9_.\-/]+", span):
            if not code_shaped(token) or normalized(token) == basename:
                continue
            if token.rsplit(".", 1)[-1].lower() in FILE_EXTENSIONS:
                continue
            if not any(normalized(part) in file_names for part in token.split(".")):
                continue
            if token not in declared and "_" not in token and "." not in token:
                continue
            tokens.add(token)
    return tokens, declared


def content_mismatch(anchor: dict) -> str:
    """The failure detail when the anchor's clause names a code-shaped token
    the cited file contains but the cited lines do not, else ""."""
    lines = anchor.get("lines") or []
    if not lines:
        return ""
    tokens, declared = claimed_code(anchor, lines)
    if not tokens:
        return ""
    start = anchor["start"]
    end = int(anchor["end"]) if anchor["end"] else start
    window = {normalized(word) for word in IDENT_RE.findall("\n".join(
        lines[max(0, start - 1 - SYMBOL_NEIGHBOR):min(len(lines), end + SYMBOL_NEIGHBOR)]
    ))}
    for token in tokens:
        forms = {normalized(token)} | {normalized(part) for part in token.split(".")}
        if forms & window:
            return ""
        for part in token.split("."):
            span = declared.get(part)
            if span and (span[0] <= start <= span[1] or span[0] <= end <= span[1]):
                return ""
    cited = f"{start}-{end}" if end > start else str(start)
    named = ", ".join(f"`{token}`" for token in sorted(tokens))
    return (f"cites line {cited}, but the sentence names {named} and none of it appears "
            f"within {SYMBOL_NEIGHBOR} lines; re-point the anchor at the line that has it")


def literal_shaped(token: str) -> str:
    """`token` reduced to the part of it that claims something about a line,
    or "" when it is not a literal at all.

    A path (`/workspace`, `~/code`, `./bin`) and a `--` marker
    (`--home-user-projects-app--`) are literal claims: a source line has
    to carry them verbatim. Anything with a space in it, a URL, or a bare
    word is prose that happens to be quoted. A path the doc abbreviates with
    an ellipsis (`/ctx/.dotfiles/…`) is cut at the ellipsis: the prefix still
    has to be there, so the check catches a move without demanding the doc
    spell out a glob."""
    token = token.strip().strip("\"'")
    if not token or any(ch.isspace() for ch in token) or "://" in token:
        return ""
    for ellipsis in ELLIPSIS:
        token = token.split(ellipsis)[0]
    # A wildcard is an abbreviation like an ellipsis: `--bg-*` names the
    # `--bg-` family, and no source line carries the asterisk itself.
    token = token.split("*")[0]
    if token.startswith("--"):
        return token if len(token) >= 4 else ""
    if token.startswith(("/", "~/", "./", "../")) and len(token) >= 3:
        return token
    return ""


def quoted_literals(text: str) -> list[str]:
    """The string literals `text` quotes, backticked or in quotes."""
    spans = [match.group(1) for match in INLINE_RE.finditer(text)]
    spans.extend(
        match.group(1) or match.group(2)
        for match in SINGLE_OR_DOUBLE_QUOTE_RE.finditer(text)
    )
    literals = {literal_shaped(span) for span in spans}
    return sorted(literal for literal in literals if literal)


def row_literal_text(anchor: dict) -> str:
    """The part of a table row whose literals are this anchor's claim: the
    rest of the anchor's own cell, then the cells after it up to the next cell
    that carries an anchor.

    A row's file:line cell and the literal cell beside it are one claim, which
    is why the cell after the anchor is read at all; the cut at the next
    anchor is why a later cell's literal is not charged to this one
    (docs/reference/tokenbadger-config-location.md cites `config.go:48` in a
    row whose `plan.go:164` cell names `/ctx/tokenbadger`). A literal in a
    cell *before* the anchor is not read: it introduces the claim, it is not
    it."""
    line = anchor["line"]
    ticks = [i for i, ch in enumerate(line) if ch == "`"]
    pipes = [
        i for i, ch in enumerate(line)
        if ch == "|" and sum(1 for tick in ticks if tick < i) % 2 == 0
    ]
    cells = [(pipes[i] + 1, pipes[i + 1]) for i in range(len(pipes) - 1)]
    own = next(
        (index for index, (lo, hi) in enumerate(cells) if lo <= anchor["col_end"] <= hi),
        None,
    )
    if own is None:
        return ""
    parts = [line[anchor["col_end"]:cells[own][1]]]
    for lo, hi in cells[own + 1:]:
        cell = line[lo:hi]
        if CLAUSE_RE.search(cell):
            break
        parts.append(cell)
    return " ".join(parts)


def literal_mismatch(anchor: dict) -> str:
    """The failure detail when the anchor's citation quotes a string literal
    that the cited lines do not carry, else ""."""
    lines = anchor.get("lines") or []
    if not lines:
        return ""
    row = anchor["line"].lstrip().startswith("|")
    literals = quoted_literals(row_literal_text(anchor) if row else claim_clause(anchor))
    if not literals:
        return ""
    start = anchor["start"]
    end = int(anchor["end"]) if anchor["end"] else start
    window = "\n".join(
        lines[max(0, start - 1 - SYMBOL_NEIGHBOR):min(len(lines), end + SYMBOL_NEIGHBOR)]
    )
    # A declaration-line anchor speaks for the whole declaration, so a literal
    # anywhere in its body is on point. A line inside a body is a claim about
    # that line only -- which is the difference between `plan.go:164` (the
    # `DefaultDbDir` declaration, whose body holds `/ctx/tokenbadger`) and
    # `sync.go:216` (inside `ResolveOpenRouterKeys`, 29 lines above the
    # `/workspace` it was cited for).
    body = ""
    for decl, body_end in declaration_spans(lines, methods=True).values():
        if decl == start:
            body = "\n".join(lines[decl - 1:body_end])
            break
    for literal in literals:
        if literal in window or (body and literal in body):
            return ""
    cited = f"{start}-{end}" if end > start else str(start)
    return (f"cites line {cited}, but the citation quotes the literal "
            f"\"{literals[0]}\" and it appears nowhere within "
            f"{SYMBOL_NEIGHBOR} lines; re-point the anchor at the line that carries it")


def quoted_lines(doc_lines: list[str]) -> set[int]:
    """The 1-based line numbers inside a fenced block.

    Only the plain pass consults this. The link and backtick passes stay
    fence-blind on purpose: a backticked `f.go:12` or a `[x](f.go#L12)` inside
    a quoted log is the author's deliberate inline citation, while a bare
    `f.go:12` beside it is the log's own text. An unterminated fence runs to
    end-of-document, as Markdown reads it."""
    inside: set[int] = set()
    fenced = False
    for lineno, line in enumerate(doc_lines, 1):
        if FENCE_RE.match(line):
            fenced = not fenced
            inside.add(lineno)
        elif fenced:
            inside.add(lineno)
    return inside


def plain_anchor(doc: Path, lineno: int, line: str, path: str, a: str,
                 b: str | None, col: int, col_end: int) -> dict:
    """An anchor the link and backtick passes cannot see: a `path.ext:NNN` in
    plain prose, a `// path:NNN` comment marker inside a fenced block, or a
    later member of a comma list. The label carries the file name even for a
    list member, whose own text is only the line number (`style.css:1274`,
    not `1274`)."""
    status, target = resolve(doc, path)
    return {
        "doc": doc, "lineno": lineno,
        "label": f"{path}:{a}" + (f"-{b}" if b else ""),
        "status": status, "target": target, "start": int(a), "end": b,
        "form": "plain", "line": line, "col": col, "col_end": col_end,
        "text": around(line, col, col_end),
    }


def extract_anchors(doc: Path) -> list[dict]:
    found: list[dict] = []
    doc_lines = doc.read_text().splitlines()
    for lineno, line in enumerate(doc_lines, 1):
        label_spans: list[tuple[int, int]] = []
        for match in LINK_RE.finditer(line):
            label_spans.append((match.start(1), match.end(1)))
            line_ref = LINK_LINE_RE.search(match.group(2))
            if line_ref:
                status, target = resolve(doc, match.group(2))
                found.append({
                    "doc": doc, "lineno": lineno, "label": match.group(1),
                    "status": status, "target": target, "start": int(line_ref.group(1)),
                    "end": line_ref.group(2), "form": "link", "line": line,
                    "col": match.start(1), "col_end": match.end(1),
                    "text": around(line, match.start(1), match.end(1)),
                })
        for match in INLINE_RE.finditer(line):
            s, e = match.start(1), match.end(1)
            if any(s >= cs and e <= ce for cs, ce in label_spans):
                continue  # a Markdown link's label; the link pass owns it
            content = match.group(1)
            anchor = INLINE_COLON_RE.match(content) or INLINE_HASH_RE.match(content)
            if anchor and anchor.group("path").rsplit(".", 1)[-1].lower() in ANCHOR_EXTENSIONS:
                status, target = resolve(doc, anchor.group("path"))
                found.append({
                    "doc": doc, "lineno": lineno, "label": content, "status": status,
                    "target": target, "start": int(anchor.group("a")),
                    "end": anchor.group("b"), "form": "inline", "line": line,
                    "col": s, "col_end": e,
                    "text": around(line, s, e),
                })
                continue
            cont = COLON_CONT_RE.match(content) or RANGE_CONT_RE.match(content)
            if cont:
                prior = [a for a in found if a["doc"] == doc and a["lineno"] == lineno and a["status"] == "ok"]
                if prior:
                    found.append({
                        "doc": doc, "lineno": lineno, "label": content, "status": "continuation",
                        "target": prior[-1]["target"], "start": int(cont.group("a")),
                        "end": cont.group("b"), "form": "continuation", "line": line,
                        "col": s, "col_end": e,
                        "text": around(line, s, e),
                    })
    covered: dict[int, list[tuple[int, int]]] = {}
    for anchor in found:
        covered.setdefault(anchor["lineno"], []).append((anchor["col"], anchor["col_end"]))
    quoted = quoted_lines(doc_lines)
    for lineno, line in enumerate(doc_lines, 1):
        if lineno in quoted and not QUOTED_MARKER_RE.match(line):
            continue
        spans = covered.get(lineno, [])
        for match in PLAIN_ANCHOR_RE.finditer(line):
            if match.group("path").rsplit(".", 1)[-1].lower() not in ANCHOR_EXTENSIONS:
                continue
            if any(match.start() >= lo and match.end() <= hi for lo, hi in spans):
                continue  # the link or backtick pass already owns this one
            found.append(plain_anchor(doc, lineno, line, match.group("path"),
                                      match.group("a"), match.group("b"),
                                      match.start(), match.end()))
            tail = LIST_TAIL_RE.match(line, match.end())
            if not tail:
                continue
            for member in LIST_MEMBER_RE.finditer(tail.group(0)):
                a, _, b = member.group(0).partition("-")
                col = match.end() + member.start()
                found.append(plain_anchor(doc, lineno, line, match.group("path"),
                                          a, b or None, col, match.end() + member.end()))
    for anchor in found:
        anchor["doc_lines"] = doc_lines
    return found


def looks_in_repo(raw: str) -> bool:
    return "/" in raw and raw.split("/", 1)[0] in IN_REPO_TOP_DIRS


def evaluate(anchor: dict) -> dict:
    if anchor["status"] == "external":
        return {**anchor, "result": "skipped-external", "detail": str(anchor["target"])}
    if anchor["status"] == "missing":
        raw = str(anchor["target"])
        rel = repo_relative(anchor["doc"], raw)
        in_repo = looks_in_repo(raw) or (
            rel is not None and not rel.startswith(EXTERNAL_PREFIXES)
        )
        if in_repo:
            return {**anchor, "result": "fail", "detail": f"no such file in the repo: {raw}"}
        return {**anchor, "result": "skipped-unresolved", "detail": f"no file named {raw} in the repo"}
    if anchor["status"] == "ambiguous":
        matches = ", ".join(str(p.relative_to(ROOT)) for p in anchor["target"])
        return {**anchor, "result": "skipped-unresolved", "detail": f"ambiguous bare name: {matches}"}
    lines = Path(anchor["target"]).read_text().splitlines()
    start = anchor["start"]
    end = int(anchor["end"]) if anchor["end"] else start
    anchor["lines"] = lines
    if start > len(lines) or end > len(lines):
        return {**anchor, "result": "fail",
                "detail": f"line {start}-{end} beyond EOF ({len(lines)} lines)"}
    if end > start and all(lines[n - 1].strip() == "" for n in range(start, end + 1)):
        return {**anchor, "result": "fail", "detail": f"lines {start}-{end} are all blank"}
    if lines[start - 1].strip() == "":
        return {**anchor, "result": "fail", "detail": f"line {start} is blank"}
    if PUNCTUATION_ONLY_RE.match(lines[start - 1].strip()):
        return {**anchor, "result": "fail",
                "detail": f"line {start} carries only closing punctuation "
                          f"({lines[start - 1].strip()}); re-point the anchor at the "
                          f"statement it claims"}
    mismatch = symbol_mismatch(anchor)
    if mismatch:
        return {**anchor, "result": "fail", "detail": mismatch}
    mismatch = message_mismatch(anchor)
    if mismatch:
        return {**anchor, "result": "fail", "detail": mismatch}
    mismatch = content_mismatch(anchor)
    if mismatch:
        return {**anchor, "result": "fail", "detail": mismatch}
    mismatch = literal_mismatch(anchor)
    if mismatch:
        return {**anchor, "result": "fail", "detail": mismatch}
    return {**anchor, "result": "ok", "detail": ""}


def symbol_note(anchor: dict) -> str:
    lines = anchor.get("lines")
    if not lines or anchor["result"] != "ok":
        return ""
    basename = Path(anchor["target"]).name
    text = anchor.get("text", "") + " " + anchor["label"]
    start = anchor["start"]
    end = int(anchor["end"]) if anchor["end"] else start
    window = lines[max(0, start - 1 - SYMBOL_WINDOW): min(len(lines), end + SYMBOL_WINDOW)]
    file_text = "\n".join(lines)
    window_text = "\n".join(window)
    candidates = {t for t in IDENT_RE.findall(text) if symbol_like(t, basename)}
    declared = [
        t for t in candidates
        if re.search(rf"\b(?:func|type|const|var)\s+{re.escape(t)}\b", file_text)
    ]
    nearby = [t for t in declared if re.search(rf"\b{re.escape(t)}\b", window_text)]
    far = sorted(t for t in declared if t not in nearby)
    if far:
        return "declared symbol(s) named in prose but not within %d lines: %s" % (SYMBOL_WINDOW, ", ".join(far))
    return ""


def main(argv: list[str]) -> int:
    verbose = "--verbose" in argv
    anchors = [evaluate(a) for doc in doc_files() for a in extract_anchors(doc)]
    census = Counter(a["result"] for a in anchors)
    failures = [a for a in anchors if a["result"] == "fail"]
    skipped = [a for a in anchors if a["result"].startswith("skipped")]
    notes = [a for a in anchors if a["result"] == "ok" and symbol_note(a)]

    print("doc anchor census (line-anchored references under docs/ + README/roadmap/AGENTS):")
    for key in ("ok", "continuation", "skipped-external", "skipped-unresolved", "fail"):
        if census.get(key):
            print(f"  {key:18} {census[key]}")
    print(f"  {'TOTAL':18} {len(anchors)}")

    if failures:
        print("\nFAILURES:")
        for a in failures:
            print(f"  {a['doc'].relative_to(ROOT)}:{a['lineno']}: {a['label']} -> {a['detail']}")
    else:
        print("\nno failures")

    if notes:
        print("\nADVISORY (symbol named in prose but not near the anchor; re-read, not a failure):")
        for a in notes:
            print(f"  {a['doc'].relative_to(ROOT)}:{a['lineno']}: {a['label']} -> {symbol_note(a)}")

    if verbose:
        print("\nSKIPPED (host-only / out-of-repo / unresolved; not failures):")
        for a in skipped:
            print(f"  {a['doc'].relative_to(ROOT)}:{a['lineno']}: {a['label']} [{a['result']}] {a['detail']}")

    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
