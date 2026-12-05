#!/usr/bin/env python3
"""Tests for scripts/check-doc-anchors.py (synthetic fixture trees only).

Pins the gap an independent vacuity test found: a missing in-repo file cited
with a doc-relative anchor (`../../internal/quota/gone.go` from docs/x/y.md)
used to be classified `skipped-unresolved` and the run stayed green, while the
same anchor written root-relative failed. The relative case below must fail.

It also pins the quoted-literal drift: a table row claims a source line carries a
string literal (`/workspace`), and the line the row cites is real, non-blank,
and free of every token the other checks read -- a path is not code-shaped and
is not a declared name, so only the literal check sees that drift.
`LITERAL_GO` reproduces it.

And it pins the quoted-message drift: docs/qa/era-cutoff-day-rule.md cited
`performance.go:338-339` for the message "excluded cutoff-day (...) timing
rows: N, generations: M" after the printf moved to 344-345. Both cited lines
were real, non-blank, and named no symbol, so only the message check can see
that drift; `MATRIX_GO` reproduces it.

And it pins the content drift commit d2f5922 left behind: the same doc cited
`sync.go:515-536` for the `created_at__day` fallback after the parser moved to
545-558, so the anchor landed on `return nil, errors.New("missing data rows")`.
The cited line was real, non-blank, and carried no declared symbol, so every
earlier check passed it. `SYNC_GO` reproduces the move: `created_at__day` is a
JSON key, not a declaration, and the cited line is four lines away from it.

And it pins the checker's own tolerance, which is what keeps the census green
while an anchor drifts: an anchor one line above its declaration passes (on
SYMBOL_NEIGHBOR's window, not SYMBOL_NEAR's), a declaration two lines out is
credited while three is not, a declaration eight lines out fails where the
old ten-line window credited it, a use two lines out is credited while three
is not, and a message three lines out is credited while four is not. Those
boundaries are the contract; tightening a constant has to update them in the
same change, deliberately.

And it pins the two rules item 99 adopted after measuring them over the whole
corpus. A cited line that is nothing but closing punctuation fails -- the shape
a shrunk block leaves behind -- while a line that opens with a brace and
continues stays a legitimate anchor, and a fenced block quoting one is still
not read. And a JavaScript `function NAME(` or `let NAME =` counts as a
declaration, so a claim naming one is judged; `APP_JS` reproduces the
`app.js:2009 -> 2015` drift that the Go-only scan could not see, and pins that
a `const` statement has no body. The declaration's own line is the one the
failure detail names, for both JavaScript forms: the first pattern started its
match on the newline before the keyword and reported the line above.

Run: python3 scripts/test_check_doc_anchors.py
"""

import importlib.util
import io
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path

SCRIPT = Path(__file__).with_name("check-doc-anchors.py")
REAL_GO = "package quota\n\nfunc Real() {}\n"      # line 2 is blank
BLANK_GO = "package quota\n\n\nfunc Blank() {}\n"  # lines 2-3 are blank

# The symbol fixtures pad the body of the first function so that its early
# lines and the declaration the prose names are further apart than the
# checker's SYMBOL_NEAR window. That is the drift the new check exists for: an
# anchor that has moved onto a real but unrelated line.
PAD = "".join(f"\t_ = {i}\n" for i in range(1, 25))
WATCH_GO = (
    "package quota\n\n"
    "func runQuotaStatus() int {\n"
    + PAD
    + "\treturn 0\n"
    "}\n\n"
    "func runQuotaWatch() int {\n"     # line 31
    "\t_ = runQuotaStatus()\n"          # line 32, the call site
    "\treturn 0\n"
    "}\n"
)
SAMPLE_GO = (
    "package quota\n\n"
    "func windowSwitch() int {\n"
    + PAD
    + "\treturn 0\n"
    "}\n\n"
    "var edge = 1\n"                   # line 31
)

# The matrix renderer of docs/qa/era-cutoff-day-rule.md: line 5 prints the
# status header the stale anchor cited, line 10 prints the cutoff-day counts
# the doc quotes. Five lines apart, like 338-339 and 344-345 in performance.go,
# so the drift sits outside MESSAGE_NEIGHBOR and the check can see it.
MATRIX_GO = (
    "package quota\n\n"
    "func renderMatrix() {\n"
    "\tif status != \"ok\" {\n"                                             # line 4
    "\t\tprint(\"## Matrix: %s (%s)\\n\")\n"                                # line 5
    "\t\tif command != \"\" {\n"                                            # line 6
    "\t\t\tprint(\"run: %s\\n\")\n"                                         # line 7
    "\t\t}\n"                                                               # line 8
    "\t} else {\n"                                                          # line 9
    "\t\tprint(\"excluded cutoff-day (%s) timing rows: %d, "
    "generations: %d\\n\")\n"                                               # line 10
    "\t}\n"
    "}\n"
)
MESSAGE = "excluded cutoff-day (...) timing rows: N, generations: M"

# The tolerance fixtures pin the checker's own neighbourhood slack: an anchor
# one line above its declaration (the drift item 76's landing left behind),
# a declaration credited SYMBOL_NEAR lines away, a use credited
# SYMBOL_NEIGHBOR lines away, and a message credited MESSAGE_NEIGHBOR lines
# away. Each test also pins the boundary, so tightening a constant fails a
# test instead of silently shrinking what the gate forgives.
NEAR_GO = (
    "package quota\n"
    "\n"
    "// runQuotaWatch is the watch loop.\n"   # line 3, one above the declaration
    "func runQuotaWatch() int {\n"            # line 4
    "\treturn 0\n"
    "}\n"
)
# The distance fixture: `tail` is declared at line 5, so line 3 is two lines
# above it and line 2 is three above. Both cited lines carry a statement, so
# neither is failed by the blank-line or punctuation rule instead of by the
# distance rule under test.
DISTANCE_GO = (
    "package quota\n"                  # line 1
    "var first = 0\n"                  # line 2, three above the declaration
    "var second = 1\n"                 # line 3, two above the declaration
    "\n"
    "func tail() int {\n"              # line 5
    "\treturn 2\n"
    "}\n"
)
NEIGHBOR_GO = (
    "package quota\n"
    "\n"
    "func runQuotaStatus() int {\n"      # line 3
    + PAD                                 # lines 4-27
    + "\treturn 0\n"                       # line 28
    "}\n"                                 # line 29
    "\n"                                  # line 30
    "func runQuotaWatch() int {\n"        # line 31
    "\t// watch the status\n"             # line 32
    "\t// retry the call\n"               # line 33
    "\t_ = runQuotaStatus()\n"            # line 34, the use
    "\treturn 0\n"
    "}\n"
)
MESSAGE_TOLERANCE_GO = (
    "package quota\n"
    "\n"
    "func renderMatrix() {\n"                                                # line 3
    "\tprint(\"excluded cutoff-day (%s) timing rows: %d, generations: %d\\n\")\n"  # line 4
    "\t_ = 1\n"                                                              # line 5
    "\t_ = 2\n"                                                              # line 6
    "\t_ = 3\n"                                                              # line 7
    "\t_ = 4\n"                                                              # line 8
    "}\n"                                                                    # line 9
)

# The content-drift fixture. Line 5 carries the `created_at__day` fallback the
# prose names; line 9 is the closing brace the same anchor lands on after a
# shift, and line 12 is where the generations log is written. `created_at__day`
# is a string key, not a func/type/const/var, so the symbol check cannot see
# it and only the content check can.
SYNC_GO = (
    "package provider\n\n"
    "func parseRows() {\n"                                    # line 3
    "\tfor _, row := range load() {\n"                        # line 4
    "\t\tif stamp, ok := row[\"created_at__day\"].(string); ok {\n"  # line 5
    "\t\t\t_ = stamp\n"                                      # line 6
    "\t\t}\n"
    "\t}\n"
    "}\n"                                                    # line 9, the drift
    "\n"
    "func writeLog() {\n"                                     # line 11
    "\twrite(\"openrouter_generations.jsonl\")\n"            # line 12
    "}\n"
    "\n"
    "func TestExcludesCutoffDay(t *testing.T) {\n"            # line 15
    "\t_ = t\n"
    "}\n"
    "\n"
    "func TestUnknownNotZero(t *testing.T) {\n"               # line 19
    "\t_ = t\n"
    "}\n"                                                    # line 21
)


# The quoted-literal fixture. Line 3 declares `resolveKeys`, its body runs to
# line 31, and only line 28 carries the `/workspace` literal the prose claims.
# An anchor on line 3 is a legitimate citation of the whole declaration; an
# anchor on line 15 (inside that body, on none of the literal's neighbours) is
# the drift `internal/provider/sync.go:216` carried for `/workspace`.
LITERAL_GO = (
    "package provider\n"
    "\n"
    "func resolveKeys() (string, string) {\n"   # line 3
    + PAD                                         # lines 4-27
    + "\tkeys := []string{\"/workspace\"}\n"     # line 28
    "\t_ = keys\n"
    "\treturn \"\", \"\"\n"
    "}\n"                                         # line 31
)


# A JavaScript fixture: `function NAME(` and `let NAME =` are the two shapes
# app.js declares its helpers with that the Go-only declaration scan cannot
# read (it already reads `const`/`var`, whose keywords Go shares). Lines 2 and
# 6 are the comments a +6-line edit left two anchors on
# (docs/design/quota-web-frontend.md:247 and
# docs/qa/item-verification-evidence-bundle.md:435 cited app.js:2009 for a
# declaration that had moved to 2015); lines 8 and 12 are those declarations.
# Line 5 is a `const` statement, so its body is its own line and not the run
# through line 10's brace. Its name is mixed case so the content check reads it
# (an all-caps name is prose to `code_shaped`). Lines 16 and 17 are the two
# brace shapes the punctuation rule has to tell apart: a bare `});` and an
# annotated one.
APP_JS = (
    "// rendered calibrated-step count\n"                 # line 1
    "// one definition, two readers\n"                    # line 2, the stale anchor
    "// (the ribbon and the live path)\n"                 # line 3
    "// the tolerance is shared\n"                        # line 4
    "const stepTolerance = 0.05;\n"                      # line 5
    "// the helper below counts them\n"                   # line 6, the stale anchor
    "// keep the two readers in step\n"                   # line 7
    "function edgeCalibratedStepCount(edges) {\n"        # line 8
    "\treturn edges.filter(edgeIsCalibratedSingle).length;\n"  # line 9
    "}\n"                                                # line 10
    "\n"
    "let edgeIsCalibratedSingle = (edge) =>\n"            # line 12
    "\tMath.abs(edge.delta - 1) <= stepTolerance;\n"      # line 13
    "\n"
    "// the matrix panel closes\n"                        # line 15
    "\t});\n"                                            # line 16, punctuation only
    "\t}); // end of the panel render\n"                  # line 17
)

# The brace shapes the punctuation rule tells apart: line 2 is the bare `});`
# a shrunk block leaves behind (docs/qa/item-verification-evidence-bundle.md
# cited app.js:2842 and :2939 for one), line 3 opens with a brace and continues.
BRACES_GO = (
    "func renderPlot() {\n"
    "\t});\n"                              # line 2, punctuation only
    "\t}); // end of the plot render\n"    # line 3, a real statement
    "}\n"
)

# A stylesheet fragment for the wildcard-literal case: `--bg-*` is the family
# the six `--bg-` variables share, and no line carries the asterisk itself.
SURFACES_CSS = (
    ":root {\n"
    "  --bg-primary: #0a0e17;\n"   # line 2
    "  --bg-secondary: #101626;\n"  # line 3
    "}\n"
)


def gaps_go() -> str:
    """The stem-collision fixture: `gaps.go` declares a local `var gaps` at
    line 74 and the line a doc correctly cites is 164, inside
    `flagStaleRestart`, ninety lines away. The anchor's own label used to
    contribute the file stem `gaps` as a name, and the file really declares
    `gaps` at 74, so the symbol check charged a correct citation against a
    variable the prose never mentions."""
    lines = [
        "package quota",                                       # line 1
        "",
        "// collectGaps walks the telemetry log and records each hole.",
        "func collectGaps() []CollectionGap {",
    ]
    lines += [f"\t_ = {i}" for i in range(1, 70)]                # lines 5-73
    lines += [
        "\tvar gaps []CollectionGap",                          # line 74
        "\tfor _, g := range load() {",
        "\t\tgaps = append(gaps, g)",
        "\t}",
        "\treturn gaps",
        "}",
        "",
        "// flagStaleRestart records a restart_stale marker when the",
        "// comparison base is too old to rule out a missed transition.",
        "func (t *Tracker) flagStaleRestart(planID string, prev *QuotaSnapshot, "
        "curr time.Time) {",
    ]
    lines += [f"\t_ = {i}" for i in range(1, 81)]                # lines 84-163
    lines += [
        "\tthreshold := StaleThreshold(t.pollInterval)",         # line 164
        "\t_ = threshold",
        "}",
    ]
    return "\n".join(lines) + "\n"


def stem_file(stem: str) -> str:
    """A file that declares a local variable named after its own stem, well
    away from the line the doc cites (line 40)."""
    lines = [
        "package quota",                                  # line 1
        "",
        "func fill() {",
        f"\tvar {stem} []int",                            # line 4
        "\tfor range load() {",
        f"\t\t{stem} = append({stem}, 1)",
        "\t}",
        "}",
        "",
        "// read records the value.",
        "func read() int {",                              # line 11
    ]
    lines += [f"\t_ = {i}" for i in range(1, 30)]          # lines 12-40
    lines += ["\treturn 0", "}"]
    return "\n".join(lines) + "\n"


def literal_row(line: int) -> str:
    """The host-layout table shape: the file:line cell first, the `/workspace`
    literal it claims in the next cell."""
    return (f"| [`sync.go:{line}`](../../internal/provider/sync.go#L{line}) | "
            "`/workspace` | OpenRouter key discovery |\n")


def matrix_doc(line: int) -> str:
    """The era note's shape: the claim wraps, so the quoted message ends one
    line and the anchor that is supposed to prove it starts the next."""
    return (f'The counts surface in the matrix text as "{MESSAGE}"\n'
            f"(`internal/quota/perf.go:{line}`), so the exclusion is reported, "
            "never silent.\n")

_spec = importlib.util.spec_from_file_location("check_doc_anchors", SCRIPT)
check_doc_anchors = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(check_doc_anchors)


class CheckDocAnchorsTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.addCleanup(
            setattr, check_doc_anchors, "ROOT", check_doc_anchors.ROOT
        )
        self.addCleanup(
            setattr, check_doc_anchors, "DOC_ROOTS", check_doc_anchors.DOC_ROOTS
        )

    def run_fixture(
        self, doc_text: str, files: dict,
        root: Path | None = None, argv: list[str] | None = None,
    ) -> tuple:
        """Plant a minimal repo tree (docs/design/fixture.md + sources) and run
        the checker's own main() against it. Returns (exit_code, stdout).
        `root` overrides the tree location, `argv` the checker's flags."""
        root = root or self.root
        (root / "docs" / "design").mkdir(parents=True, exist_ok=True)
        (root / "internal" / "quota").mkdir(parents=True, exist_ok=True)
        (root / "docs" / "design" / "fixture.md").write_text(doc_text)
        for rel, text in files.items():
            path = root / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        check_doc_anchors.ROOT = root
        check_doc_anchors.DOC_ROOTS = [root / "docs"]
        out = io.StringIO()
        with redirect_stdout(out):
            code = check_doc_anchors.main(argv or [])
        return code, out.getvalue()

    def test_relative_missing_in_repo_file_fails(self):
        # The pinned gap: `../../` from docs/design lands on the repo root.
        code, out = self.run_fixture(
            "Relative: [gone](../../internal/quota/gone.go#L5)\n", {}
        )
        self.assertEqual(code, 1, out)
        self.assertIn("no such file in the repo: ../../internal/quota/gone.go", out)

    def test_root_relative_missing_in_repo_file_fails(self):
        code, out = self.run_fixture("Root: `internal/quota/gone.go:5`\n", {})
        self.assertEqual(code, 1, out)
        self.assertIn("no such file in the repo: internal/quota/gone.go", out)

    def test_blank_line_fails(self):
        code, out = self.run_fixture(
            "Blank: [real](../../internal/quota/real.go#L2)\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("line 2 is blank", out)

    def test_line_beyond_eof_fails(self):
        code, out = self.run_fixture(
            "Eof: [real](../../internal/quota/real.go#L99)\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("beyond EOF", out)

    def test_all_blank_range_has_its_own_message(self):
        # The all-blank branch must be reachable, not shadowed by the
        # single-line blank check.
        code, out = self.run_fixture(
            "Range: [blank](../../internal/quota/blank.go#L2-L3)\n",
            {"internal/quota/blank.go": BLANK_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("lines 2-3 are all blank", out)

    def test_cited_line_carrying_only_closing_punctuation_fails(self):
        # Two of the eleven stale anchors the 47929af sweep re-pointed cited a
        # bare `});` after the block they described shrank. The line is real
        # and non-blank, and no content check can judge it, so it needs its own
        # line rule.
        code, out = self.run_fixture(
            "The plot geometry (`internal/quota/braces.go:2`).\n",
            {"internal/quota/braces.go": BRACES_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("line 2 carries only closing punctuation", out)

    def test_cited_line_that_starts_with_a_brace_but_carries_code_passes(self):
        # The rule's narrow boundary: a line that opens with a closing brace
        # and continues is a real statement, so it stays a legitimate anchor.
        code, out = self.run_fixture(
            "The fallthrough is (`internal/quota/braces.go:3`).\n",
            {"internal/quota/braces.go": BRACES_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_punctuation_only_line_in_a_captured_output_block_is_ignored(self):
        # The fence exclusion still holds for the new rule: a console block is
        # a captured log, and its `braces.go:2:` prefix is where the failure
        # was when the log was taken, not a citation.
        code, out = self.run_fixture(
            "The log:\n\n```console\n    braces.go:2: unexpected token\n"
            "--- FAIL: TestBraces (0.00s)\n```\n",
            {"internal/quota/braces.go": BRACES_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertNotIn("braces.go", out)

    def test_js_function_declaration_makes_a_six_line_out_anchor_fail(self):
        # app.js:2009 cited for `edgeCalibratedStepCount` while the declaration
        # had moved to 2015. The declaration is five lines out, past the
        # two-line window, so the symbol check reports the anchor -- and the
        # Go-only scan could not see a JavaScript `function`, so the name was
        # not a declaration at all and the anchor passed.
        code, out = self.run_fixture(
            "The rendered value is recomputed by `edgeCalibratedStepCount` "
            "(`cmd/tokenbadger/web/static/app.js:2`).\n",
            {"cmd/tokenbadger/web/static/app.js": APP_JS},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("cites line 2", out)
        self.assertIn("the prose names edgeCalibratedStepCount", out)

    def test_js_declaration_failure_names_the_declaration_line(self):
        # The failure detail is a claim about the file too: it must name the
        # line the declaration starts on, not the line above it. `JS_DECL_RE`
        # used to consume the preceding newline, so every JavaScript
        # declaration was recorded one line early -- the message named the
        # comment above the declaration and the `SYMBOL_NEAR` distance credit
        # reached one line further than the constant says. Assert the exact
        # line, and the off-by-one line, so a regression cannot pass by
        # merely failing somewhere.
        for anchor, name, decl_line, early_line in (
            (2, "edgeCalibratedStepCount", 8, 7),
            (6, "edgeIsCalibratedSingle", 12, 11),
        ):
            code, out = self.run_fixture(
                f"The value is `{name}` "
                f"(`cmd/tokenbadger/web/static/app.js:{anchor}`).\n",
                {"cmd/tokenbadger/web/static/app.js": APP_JS},
            )
            self.assertEqual(code, 1, out)
            self.assertIn(f"declared at line {decl_line}", out)
            self.assertNotIn(f"declared at line {early_line}", out)

    def test_js_let_declaration_makes_a_six_line_out_anchor_fail(self):
        # The `let NAME =` form: the same six-line drift, and no Go keyword
        # declares the name.
        code, out = self.run_fixture(
            "The tolerance lives in `edgeIsCalibratedSingle` "
            "(`cmd/tokenbadger/web/static/app.js:6`).\n",
            {"cmd/tokenbadger/web/static/app.js": APP_JS},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("cites line 6", out)
        self.assertIn("the prose names edgeIsCalibratedSingle", out)

    def test_anchor_on_a_js_declaration_line_passes(self):
        # Anti-cry-wolf: the correct anchor for the same claim is green.
        code, out = self.run_fixture(
            "The rendered value is recomputed by `edgeCalibratedStepCount` "
            "(`cmd/tokenbadger/web/static/app.js:8`).\n",
            {"cmd/tokenbadger/web/static/app.js": APP_JS},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_js_const_statement_does_not_claim_a_body(self):
        # `const stepTolerance = 0.05;` is a statement, not a block. Without
        # the `;` boundary its body would run through the brace that closes
        # line 8's function, and every anchor in between would be credited by
        # a declaration that does not cover it.
        code, out = self.run_fixture(
            "The tolerance is `stepTolerance` "
            "(`cmd/tokenbadger/web/static/app.js:8`).\n",
            {"cmd/tokenbadger/web/static/app.js": APP_JS},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("the prose names stepTolerance", out)

    def test_symbol_named_in_prose_far_from_the_cited_line_fails(self):
        # The class the line-only checks cannot see: a non-blank line that is
        # no longer the symbol the prose claims it is.
        code, out = self.run_fixture(
            "The watch daemon `runQuotaWatch` lives here "
            "([`watch.go:5`](../../internal/quota/watch.go#L5)).\n",
            {"internal/quota/watch.go": WATCH_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("cites line 5", out)
        self.assertIn("runQuotaWatch (declared at line 31)", out)

    def test_symbol_named_in_prose_at_its_declaration_passes(self):
        code, out = self.run_fixture(
            "The watch daemon `runQuotaWatch` is declared at "
            "[`watch.go:31`](../../internal/quota/watch.go#L31).\n",
            {"internal/quota/watch.go": WATCH_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_symbol_cited_at_its_call_site_passes(self):
        # The name on the cited line is a use, not the declaration: a call
        # site far from the definition is a legitimate anchor.
        code, out = self.run_fixture(
            "`runQuotaStatus` is called at [`watch.go:32`]"
            "(../../internal/quota/watch.go#L32).\n",
            {"internal/quota/watch.go": WATCH_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_anchor_one_line_above_its_declaration_still_passes(self):
        # The drift item 76's landing left: the cited line is the doc comment
        # directly above the declaration, not the declaration. The name on the
        # declaration line sits inside SYMBOL_NEIGHBOR's window, so the census
        # stays green -- SYMBOL_NEAR cannot change that, which is why the
        # tightened constant still passes this one.
        code, out = self.run_fixture(
            "The watch daemon `runQuotaWatch` is documented at "
            "[`near.go:3`](../../internal/quota/near.go#L3).\n",
            {"internal/quota/near.go": NEAR_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_declaration_two_lines_below_is_credited_and_three_is_not(self):
        # SYMBOL_NEAR = 2 is the floor: SYMBOL_NEIGHBOR already credits a
        # declaration within two lines of the cited range, so the near window
        # adds no slack of its own and no setting of it can forgive -- or
        # fail -- a one-line offset. Two lines above the declaration passes,
        # three does not. Both cited lines carry a statement, because a bare
        # closing brace now fails on the punctuation rule before any distance
        # is measured.
        code, out = self.run_fixture(
            "`tail` is declared two lines below "
            "([`boundary.go:3`](../../internal/quota/boundary.go#L3)).\n",
            {"internal/quota/boundary.go": DISTANCE_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        code, out = self.run_fixture(
            "`tail` is declared three lines below "
            "([`boundary.go:2`](../../internal/quota/boundary.go#L2)).\n",
            {"internal/quota/boundary.go": DISTANCE_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("tail (declared at line 5)", out)

    def test_declaration_eight_lines_out_fails(self):
        # The band the tighter constant closes: at SYMBOL_NEAR = 10 an anchor
        # eight lines from the declaration it names was credited, which is the
        # shape of the continuity.go:189 drift (the switch read had moved to
        # 197). Eight lines out now fails.
        code, out = self.run_fixture(
            "The guard drops `edge` eight lines above its declaration "
            "([`sample.go:23`](../../internal/quota/sample.go#L23)).\n",
            {"internal/quota/sample.go": SAMPLE_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("edge (declared at line 31)", out)

    def test_anchor_two_lines_above_a_use_passes_and_three_fails(self):
        # SYMBOL_NEIGHBOR = 2: a use of the name two lines below the anchor
        # satisfies the symbol check even though the declaration is 29 lines
        # away; three lines below is outside the window.
        code, out = self.run_fixture(
            "`runQuotaStatus` is called two lines below "
            "([`neighbor.go:32`](../../internal/quota/neighbor.go#L32)).\n",
            {"internal/quota/neighbor.go": NEIGHBOR_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        code, out = self.run_fixture(
            "`runQuotaStatus` is called three lines below "
            "([`neighbor.go:31`](../../internal/quota/neighbor.go#L31)).\n",
            {"internal/quota/neighbor.go": NEIGHBOR_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("runQuotaStatus (declared at line 3)", out)

    def test_cited_file_stem_is_not_a_symbol_name(self):
        # The live false positive: `internal/quota/gaps.go:164` cited for
        # `flagStaleRestart` was rejected because the anchor's own label
        # contributed the stem `gaps`, which the file declares as a local
        # variable at 74 -- a citation that was entirely correct, charged
        # against a name the prose never mentions. The doc's author reworded
        # the citation to avoid the failure, so the gate degraded the doc.
        text = gaps_go()
        self.assertEqual(text.splitlines()[73], "\tvar gaps []CollectionGap")
        self.assertEqual(
            text.splitlines()[163],
            "\tthreshold := StaleThreshold(t.pollInterval)",
        )
        code, out = self.run_fixture(
            "The stale-restart marker is written when the previous snapshot is "
            "too old (`internal/quota/gaps.go:164`).\n",
            {"internal/quota/gaps.go": text},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_every_file_stem_is_kept_out_of_the_symbol_names(self):
        # The rule is about paths, not about `gaps`: any file whose stem is
        # also a declared name collides the same way, which is why the fix
        # drops path components at the extraction site rather than naming one
        # stem as an exception.
        for stem in ("gaps", "tracker", "web", "quota", "doctor",
                     "consumption", "continuity", "probe", "websocket",
                     "plan", "plan_identity", "aiusagebar",
                     "telemetry_scan_cache"):
            code, out = self.run_fixture(
                f"The value is read here (`internal/quota/{stem}.go:40`).\n",
                {f"internal/quota/{stem}.go": stem_file(stem)},
            )
            self.assertEqual(code, 0, out)
            self.assertIn("no failures", out)

    def test_a_bare_backticked_name_equal_to_a_stem_is_still_judged(self):
        # The inverse risk: dropping path components must not stop a real
        # symbol being found. A doc that backticks `gaps` as a name is still
        # a claim about the cited file's declaration, and still fails when the
        # anchor is nowhere near it.
        code, out = self.run_fixture(
            "`gaps` is declared at the top (`internal/quota/gaps.go:40`).\n",
            {"internal/quota/gaps.go": stem_file("gaps")},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("gaps (declared at line 4)", out)

    def test_quoted_message_three_lines_below_the_printf_passes_and_four_fails(self):
        # MESSAGE_NEIGHBOR = 3: the message is three lines above the anchor and
        # the census stays green; four lines out is the boundary.
        code, out = self.run_fixture(
            matrix_doc(7),
            {"internal/quota/perf.go": MESSAGE_TOLERANCE_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        code, out = self.run_fixture(
            matrix_doc(8),
            {"internal/quota/perf.go": MESSAGE_TOLERANCE_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("within 3 lines", out)

    def test_unmarked_prose_word_matching_a_declaration_does_not_fail(self):
        # Anti-cry-wolf: a plain prose word that happens to equal a declared
        # name is not a symbol claim, so the anchor is not judged by it. The
        # same anchor with the name in inline code is a claim, and fails.
        code, out = self.run_fixture(
            "Every window switch is an edge the guard drops "
            "([`sample.go:5`](../../internal/quota/sample.go#L5)).\n",
            {"internal/quota/sample.go": SAMPLE_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        code, out = self.run_fixture(
            "The guard drops `edge` here "
            "([`sample.go:5`](../../internal/quota/sample.go#L5)).\n",
            {"internal/quota/sample.go": SAMPLE_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("edge (declared at line 31)", out)

    def test_code_token_far_from_a_real_unrelated_line_fails(self):
        # The d2f5922 drift: the cited line is real and non-blank, the claim
        # names a code token, and the token is nowhere near the line. No
        # earlier check sees it -- the line declares nothing and quotes no
        # message -- so this is the hole the content check closes. The cited
        # line is 12, a real statement; 9 is the bare `}` that closes
        # `parseRows`, which the punctuation rule owns and would report first.
        code, out = self.run_fixture(
            "The parser falls back to the `created_at__day` dimension "
            "(`internal/provider/sync.go:12`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("cites line 12", out)
        self.assertIn("`created_at__day`", out)

    def test_code_token_at_the_cited_line_passes(self):
        code, out = self.run_fixture(
            "The parser falls back to the `created_at__day` dimension "
            "(`internal/provider/sync.go:5`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_code_token_inside_the_named_declaration_passes(self):
        # A line inside the function the prose names is a legitimate anchor:
        # the claim is about the declaration's body, not its first line. Line 6
        # is the body statement; 8 is a bare `}` and would be failed by the
        # punctuation rule before the body credit was consulted.
        code, out = self.run_fixture(
            "`parseRows` does the parsing (`internal/provider/sync.go:6`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_declared_test_name_anchored_in_another_test_fails(self):
        # The other half of d2f5922: `upstream_test.go:791` was cited for
        # TestGenerationCacheTokensExcludesCutoffDay while that line closed a
        # different test. The name is declared in the file, so the body credit
        # must be the *named* declaration's body, not any nearby one. Line 20 is
        # the body statement of the other test; 21 is its bare closing brace,
        # which the punctuation rule now fails before a symbol check runs. Either
        # way the declaration is out of reach at SYMBOL_NEAR = 2, so the symbol
        # check is what reports the anchor.
        code, out = self.run_fixture(
            "The synthetic fixture `TestExcludesCutoffDay` covers it "
            "(`internal/provider/sync.go:20`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("TestExcludesCutoffDay (declared at line 15)", out)

    def test_neighbouring_anchors_are_not_charged_to_each_other(self):
        # Two claims in one sentence, each with its own line: neither anchor
        # is judged by the other's symbol.
        code, out = self.run_fixture(
            "`parseRows` reads the rows (`internal/provider/sync.go:4`), and "
            "`writeLog` writes the log (`internal/provider/sync.go:12`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_prose_anchor_without_a_code_token_passes(self):
        # Anti-cry-wolf: a claim that names no code is not judged at all.
        code, out = self.run_fixture(
            "The day rule hides nothing on live data "
            "(`internal/provider/sync.go:12`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_file_name_only_claim_is_not_judged(self):
        # The documented blind spot: a claim whose only token is a file name
        # is left alone, because the same shape correctly cites the struct
        # field that carries the datum (docs/qa/openrouter-cache-inventory.md).
        # Line 6 is a body statement that does not carry the log name.
        code, out = self.run_fixture(
            "The log is `openrouter_generations.jsonl` "
            "(`internal/provider/sync.go:6`).\n",
            {"internal/provider/sync.go": SYNC_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_string_literal_far_from_the_cited_line_fails(self):
        # The host-layout drift: the row claims the cited line carries
        # `/workspace`, the line is real and non-blank, and nothing else the
        # checker reads is there -- a path is not code-shaped, so the content
        # check never judged it.
        code, out = self.run_fixture(
            literal_row(15), {"internal/provider/sync.go": LITERAL_GO}
        )
        self.assertEqual(code, 1, out)
        self.assertIn("cites line 15", out)
        self.assertIn("quotes the literal", out)

    def test_string_literal_at_the_cited_line_passes(self):
        code, out = self.run_fixture(
            literal_row(28), {"internal/provider/sync.go": LITERAL_GO}
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_literal_in_the_cited_declarations_body_passes(self):
        # Citing the declaration line is a claim about the declaration, so a
        # literal anywhere in its body is on point (probe.go:214 /
        # plan.go:164 in the real tree).
        code, out = self.run_fixture(
            "The keys come from `/workspace` (`internal/provider/literal.go:3`).\n",
            {"internal/provider/literal.go": LITERAL_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_literal_in_an_enclosing_body_but_not_on_the_cited_line_fails(self):
        # The other half of the body rule: a line inside a long function is a
        # claim about that line, not about the function, so the body does not
        # excuse it. `sync.go:216` sat inside the body holding `/workspace` at
        # 245 and was still the wrong line.
        code, out = self.run_fixture(
            "The keys come from `/workspace` (`internal/provider/literal.go:15`).\n",
            {"internal/provider/literal.go": LITERAL_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("cites line 15", out)
        self.assertIn("quotes the literal", out)

    def test_a_neighbouring_anchors_literal_is_not_charged_to_this_one(self):
        # Two anchors in one row, each owning the cells up to the next anchor:
        # the literal cell belongs to `sync.go:28`, the line that carries it,
        # and not to `sync.go:15`, thirteen lines away. Reading the rest of
        # the row would fail the first anchor (the tokenbadger-config-location
        # row cites `config.go:48` beside a `plan.go:164` cell holding
        # `/ctx/tokenbadger`), so this case is green only because the cell scan
        # stops at the next anchor.
        code, out = self.run_fixture(
            "| [`sync.go:15`](../../internal/provider/sync.go#L15) | "
            "[`sync.go:28`](../../internal/provider/sync.go#L28) | `/workspace` |\n",
            {"internal/provider/sync.go": LITERAL_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_quoted_message_far_from_the_cited_line_fails(self):
        # The drift the message check exists for: the cited line is real,
        # non-blank, and declares nothing, so every line-only check passes it.
        code, out = self.run_fixture(
            matrix_doc(5), {"internal/quota/perf.go": MATRIX_GO}
        )
        self.assertEqual(code, 1, out)
        self.assertIn("quotes the message", out)
        self.assertIn("no two words of it appear", out)
        self.assertIn("cites line 5,", out)

    def test_quoted_message_at_the_printf_passes(self):
        code, out = self.run_fixture(
            matrix_doc(10), {"internal/quota/perf.go": MATRIX_GO}
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_plain_prose_quote_is_not_a_message(self):
        # Anti-cry-wolf: a sentence quoted from the prose (no colon, no
        # placeholder) is not a claim about output, so it is not judged.
        code, out = self.run_fixture(
            'The note says "the day rule hides nothing on live data"\n'
            "(`internal/quota/perf.go:5`), which is the whole argument.\n",
            {"internal/quota/perf.go": MATRIX_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_message_before_an_earlier_anchor_is_not_charged_to_the_next(self):
        # A sentence that cites several lines charges a message to the first
        # anchor after it, not to every anchor that follows; the alternative
        # fails table rows that name five files in one line. Here the message
        # matches line 10 and line 3 is seven lines away, so only the credit
        # rule keeps the second anchor green.
        code, out = self.run_fixture(
            f'The message "{MESSAGE}" is printed by\n'
            "(`internal/quota/perf.go:10`), echoed by\n"
            "(`internal/quota/perf.go:3`).\n",
            {"internal/quota/perf.go": MATRIX_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_bare_name_resolves_when_the_checkout_lives_under_a_dot_yolo_dir(self):
        # A pi-subagents worktree is checked out under `.yolo/durable/...`, so
        # every absolute path has a `.yolo` part. Reading the exclusion against
        # absolute parts made every bare-name anchor in a worktree degrade to
        # skipped-unresolved -- a weaker gate than the one that runs on main.
        root = self.root / ".yolo" / "durable" / "worktrees" / "lane"
        code, out = self.run_fixture(
            "The parser reads rows (`real.go:1`).\n",
            {"internal/quota/real.go": REAL_GO},
            root=root,
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        self.assertNotIn("skipped-unresolved", out)

    def test_bare_name_inside_a_dot_yolo_dir_in_the_repo_is_still_excluded(self):
        # The other half of the rule: a genuine `.yolo` inside the repo (durable
        # scratch, vendored checkouts) is not repo source, so a bare name that
        # matches only there stays unresolved rather than resolving to a copy.
        code, out = self.run_fixture(
            "The parser reads rows (`real.go:1`).\n",
            {".yolo/scratch/real.go": REAL_GO},
            argv=["--verbose"],
        )
        self.assertEqual(code, 0, out)
        self.assertIn(
            "real.go:1 [skipped-unresolved] no file named real.go in the repo", out
        )

    def test_plain_prose_citation_on_a_blank_line_fails(self):
        # The shape the link and backtick passes cannot see: a citation written
        # as prose, with no backticks and no link target. Before the plain
        # pass, docs/qa/contrast-audit.md's `style.css:1274` was invisible to
        # every check and cited a blank line.
        code, out = self.run_fixture(
            "The helper is at real.go:2 in the tree.\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("line 2 is blank", out)

    def test_plain_prose_citation_at_the_right_line_passes(self):
        # Anti-cry-wolf: reading the shape must not fail a correct citation.
        code, out = self.run_fixture(
            "The helper is at real.go:3 in the tree.\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        self.assertIn("ok ", out)

    def test_plain_prose_citation_naming_a_symbol_far_off_fails(self):
        # A plain citation is judged by the same content checks as a backticked
        # one: the symbol the prose names is 26 lines from the cited line.
        code, out = self.run_fixture(
            "The guard drops `edge` here (sample.go:5).\n",
            {"internal/quota/sample.go": SAMPLE_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("edge (declared at line 31)", out)

    def test_comment_marker_inside_a_code_block_is_checked(self):
        # A `// path:NNN` line annotates the quoted code with the line it came
        # from, so it is a citation even though it sits in a fence. The quoted
        # code below is docs/qa/collection-gate-verification.md's shape.
        code, out = self.run_fixture(
            "The gate:\n\n```go\n\t// internal/quota/real.go:2\n\tfunc Real() {}\n```\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("line 2 is blank", out)

    def test_captured_output_block_is_not_checked(self):
        # A console block is a captured test log. Its `x_test.go:NNN:` numbers
        # are where the failure was when the log was taken, not citations, so
        # the plain pass leaves the whole block alone.
        code, out = self.run_fixture(
            "The log:\n\n```console\n    real.go:2: the helper went missing\n"
            "--- FAIL: TestReal (0.00s)\n```\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertNotIn("real.go", out)

    def test_before_block_is_not_checked(self):
        # docs/qa/single-mechanism-post-freeze.md quotes the row a fix replaced
        # under a BEFORE heading. The old `probe.go:208` is history, not a
        # claim about today's tree, and the block is quoted material.
        code, out = self.run_fixture(
            "BEFORE (the row this note replaced):\n\n```text\n"
            "| real.go:2 | `/workspace` |\n```\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertNotIn("real.go", out)

    def test_comma_list_members_are_checked(self):
        # `real.go:1,2` is one citation with two members. INLINE_COLON_RE is
        # `$`-anchored, so a backticked span of this shape is dropped whole;
        # the plain pass reads every member it lists.
        code, out = self.run_fixture(
            "Both helpers: real.go:1,2 are in the file.\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 1, out)
        self.assertIn("line 2 is blank", out)
        code, out = self.run_fixture(
            "Both helpers: real.go:1,3 are in the file.\n",
            {"internal/quota/real.go": REAL_GO},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_wildcard_literal_is_a_family_not_a_literal(self):
        # docs/qa/contrast-audit.md writes the six background variables as
        # `--bg-*`. A wildcard is an abbreviation like an ellipsis: the prefix
        # has to be on the cited line, the asterisk never is.
        code, out = self.run_fixture(
            "The surfaces are (`--bg-*` in surfaces.css:1-3), which is all.\n",
            {"internal/quota/surfaces.css": SURFACES_CSS},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_escaped_quote_is_not_a_message_delimiter(self):
        # The YAML frontmatter of docs/qa/switch-classification-replay.md is one
        # double-quoted `summary:` string holding an escaped quote. Reading the
        # escaped `\"` as the closing delimiter made the prose before it look
        # like a quoted output message and charged it to the citation inside.
        doc = (
            "---\n"
            'summary: "Audits the literal (it is correct: `\\"window_switch\\":true`, '
            "struct tag at internal/quota/real.go:3, written by appendEdge), "
            "states the form.\"\n"
            "---\n"
            "\n"
            "# Doc\n"
        )
        code, out = self.run_fixture(doc, {"internal/quota/real.go": REAL_GO})
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)

    def test_external_and_unresolved_anchors_still_skip(self):
        # Genuinely out-of-repo targets must keep skipping, not start failing.
        code, out = self.run_fixture(
            "Ctx: `/ctx/.pi/agent/AGENTS.md#L1`\n"
            "Bare: `runner.js#L10`\n"
            "Escape: [out](../../../../outside/thing.go#L1)\n",
            {},
        )
        self.assertEqual(code, 0, out)
        self.assertIn("no failures", out)
        self.assertIn("skipped-external", out)
        self.assertIn("skipped-unresolved", out)


if __name__ == "__main__":
    unittest.main()
