#!/usr/bin/env python3
"""Unit tests for scrape-livebench.py."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("scrape-livebench.py")


class ScrapeLiveBenchTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def test_local_scraping_and_summary(self):
        # Run scrape on live/cached source with summary
        out_dir = self.root / "livebench"
        r = subprocess.run(
            [sys.executable, str(SCRIPT), "--out-dir", str(out_dir), "--release-label", "2026-10-18", "--summary"],
            capture_output=True,
            text=True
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

        # Check symlink
        latest = out_dir / "latest"
        self.assertTrue(latest.is_symlink())
        self.assertEqual(latest.resolve(), v2_dir.resolve())


if __name__ == "__main__":
    unittest.main()
