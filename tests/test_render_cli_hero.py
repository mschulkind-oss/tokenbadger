"""Unit tests for scripts/render-cli-hero.py."""

import importlib.util
import io
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("render_cli_hero", ROOT / "scripts/render-cli-hero.py")
rch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rch)


class RenderCliHeroTest(unittest.TestCase):
    def test_xterm256_ranges(self):
        self.assertEqual(rch.xterm256(1), rch.STANDARD_16[1])
        self.assertEqual(rch.xterm256(16), "#000000")
        self.assertEqual(rch.xterm256(196), "#ff0000")
        self.assertEqual(rch.xterm256(232), "#080808")
        self.assertEqual(rch.xterm256(255), "#eeeeee")
        self.assertEqual(rch.xterm256(999), "#e6edf3")

    def test_ansi_to_html_styles_and_escaping(self):
        raw = "\x1b[1;31m<hi>&\x1b[39;22m \x1b[38;5;196;48;2;1;2;3mX\x1b[0m \u2500"
        out = rch.ansi_to_html(raw)
        self.assertIn('<span style="color:#ff7b72;font-weight:700">&lt;hi&gt;&amp;</span>', out)
        self.assertIn('<span style="color:#ff0000;background:#010203">X</span>', out)
        self.assertIn('<span class="cell">\u2500</span>', out)

    def test_build_html_and_main_writes_escaped_output(self):
        with tempfile.TemporaryDirectory() as tmp:
            out_path = Path(tmp) / "hero.html"
            fake_stdin = io.StringIO("\x1b[32mok\x1b[0m\n")
            with mock.patch.object(sys, "stdin", fake_stdin), \
                    mock.patch.object(sys, "argv", [
                        "render-cli-hero.py",
                        "--title", "$ tokenbadger <demo>",
                        "--footer", "a & b",
                        "-o", str(out_path),
                    ]):
                rc = rch.main()
            self.assertEqual(rc, 0)
            html_text = out_path.read_text(encoding="utf-8")
            self.assertIn('<span class="title">$ tokenbadger &lt;demo&gt;</span>', html_text)
            self.assertIn("a &amp; b", html_text)
            self.assertIn('<span style="color:#56d364">ok</span>', html_text)


if __name__ == "__main__":
    unittest.main()
