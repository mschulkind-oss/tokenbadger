#!/usr/bin/env python3
"""Unit tests for scrape-livebench.py."""

import functools
import http.server
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock
import urllib.error

SCRIPT = Path(__file__).with_name("scrape-livebench.py")


class ScrapeLiveBenchTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def _write_livebench_fixtures(self, fixture_dir: Path) -> None:
        rows = [
            ("claude-fable-5.1", 88.0, 90.0, 86.0),
            ("muse-wonder-1.0", 85.0, 84.0, 86.0),
            ("deepseek-v4.1-flash", 80.0, 82.0, 78.0),
            ("deepseek-v4.1-flash-1017", 81.0, 83.0, 79.0),
            ("muse-spark-open", 79.0, 78.0, 80.0),
            ("beam-1.0", 75.0, 74.0, 76.0),
        ]
        for i in range(35):
            score = 70.0 - i * 0.2
            rows.append((f"fixture-model-{i:02d}", score, score, score))

        table_lines = ["model,long_horizon,reasoning,coding"]
        for name, lh, reas, cod in rows:
            table_lines.append(f"{name},{lh},{reas},{cod}")
        (fixture_dir / "table_2026_09_02.csv").write_text("\n".join(table_lines) + "\n", encoding="utf-8")

        cost_lines = [
            "model,input_price_per_million,output_price_per_million,coding,nq_coding",
            "claude-fable-5.1,5.0,25.0,12.5,50",
            "muse-wonder-1.0,2.0,10.0,5.0,50",
            "deepseek-v4.1-flash,0.15,0.6,0.5,50",
            "deepseek-v4.1-flash-1017,0.15,0.6,0.5,50",
            "muse-spark-open,0.5,1.5,1.0,50",
            # beam-1.0 intentionally omitted from cost CSV
        ]
        (fixture_dir / "cost_2026_09_02.csv").write_text("\n".join(cost_lines) + "\n", encoding="utf-8")
        (fixture_dir / "categories_2026_09_02.json").write_text(
            json.dumps({"long_horizon": ["lh"], "reasoning": ["r"], "coding": ["c"]}),
            encoding="utf-8",
        )
        (fixture_dir / "breakdown_2026_09_02.json").write_text("{}", encoding="utf-8")
        (fixture_dir / "notes_2026_09_02.json").write_text("{}", encoding="utf-8")

    def test_local_scraping_and_summary(self):
        # Serve local fixture CSV/JSON assets over an ephemeral localhost HTTP server
        fixture_dir = self.root / "fixtures"
        fixture_dir.mkdir()
        self._write_livebench_fixtures(fixture_dir)

        class QuietHandler(http.server.SimpleHTTPRequestHandler):
            def log_message(self, format, *args):
                pass

        handler = functools.partial(QuietHandler, directory=str(fixture_dir))
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.shutdown)
        self.addCleanup(server.server_close)

        env = os.environ.copy()
        env["LIVEBENCH_BASE_URL"] = f"http://127.0.0.1:{server.server_port}"

        out_dir = self.root / "livebench"
        r = subprocess.run(
            [sys.executable, str(SCRIPT), "--out-dir", str(out_dir), "--release-label", "2026-10-18", "--summary"],
            capture_output=True,
            text=True,
            env=env,
        )
        self.assertEqual(r.returncode, 0, f"Scraper failed: {r.stderr}")
        self.assertIn("LiveBench 2.0 Leaderboard Summary", r.stdout)
        self.assertIn("claude-fable-5.1", r.stdout)
        self.assertIn("muse-wonder-1.0", r.stdout)
        self.assertIn("deepseek-v4.1-flash", r.stdout)
        # Models added in the 2026-10-18 refresh of the in-place 2026_09_02 slug.
        self.assertIn("deepseek-v4.1-flash-1017", r.stdout)
        self.assertIn("muse-spark-open", r.stdout)

        # Verify artifacts on disk
        v2_dir = out_dir / "2026-10-18"
        self.assertTrue(v2_dir.is_dir())
        self.assertTrue((v2_dir / "table_2026_09_02.csv").exists())
        self.assertTrue((v2_dir / "leaderboard.json").exists())

        # Verify parsed leaderboard JSON
        with open(v2_dir / "leaderboard.json", encoding="utf-8") as f:
            data = json.load(f)
        self.assertIsInstance(data, list)
        self.assertGreaterEqual(len(data), 40)
        top1 = data[0]
        self.assertEqual(top1["rank"], 1)
        self.assertEqual(top1["model"], "claude-fable-5.1")
        self.assertEqual(top1["overall"], 88.0)

        # beam-1.0 ships with a table row but no cost row: an absent price must
        # stay absent, never be reported as $0.
        beam = next(m for m in data if m["model"] == "beam-1.0")
        self.assertNotIn("pricing", beam)

        # Check relative symlink
        latest = out_dir / "latest"
        self.assertTrue(latest.is_symlink())
        self.assertEqual(os.readlink(latest), "2026-10-18")
        self.assertEqual(latest.resolve(), v2_dir.resolve())

    def test_missing_required_assets_aborts_cleanly(self):
        spec = importlib.util.spec_from_file_location("scrape_livebench", SCRIPT)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)

        with mock.patch.object(mod, "fetch_url", side_effect=urllib.error.URLError("offline")):
            with self.assertRaises(RuntimeError):
                mod.scrape_release_v2(self.root / "out", "2026-10-18")

    def test_existing_latest_directory_is_replaced_with_relative_symlink(self):
        spec = importlib.util.spec_from_file_location("scrape_livebench", SCRIPT)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)

        out_dir = self.root / "livebench"
        (out_dir / "latest").mkdir(parents=True)
        (out_dir / "latest" / "stale.txt").write_text("stale", encoding="utf-8")

        def fake_fetch(url):
            if "table_" in url:
                return b"model,coding\nm1,80.0\n"
            if "categories_" in url:
                return b"{}"
            raise urllib.error.URLError("not needed")

        with mock.patch.object(mod, "fetch_url", side_effect=fake_fetch), \
             mock.patch.object(sys, "argv", [str(SCRIPT), "--out-dir", str(out_dir), "--release-label", "2026-10-18"]):
            mod.main()

        latest = out_dir / "latest"
        self.assertTrue(latest.is_symlink())
        self.assertEqual(os.readlink(latest), "2026-10-18")


if __name__ == "__main__":
    unittest.main()
