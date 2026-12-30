"""Regression tests for .pi/skills/spend-breakdown/scripts/spend_breakdown.py."""

import contextlib
import datetime
import importlib.util
import io
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock
from zoneinfo import ZoneInfo

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / ".pi/skills/spend-breakdown/scripts/spend_breakdown.py"
spec = importlib.util.spec_from_file_location("spend_breakdown", SCRIPT)
sb = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sb)


def make_ledger(path: Path, rows: list[tuple]) -> None:
    conn = sqlite3.connect(path)
    conn.execute(
        """
        CREATE TABLE facts (
            id INTEGER PRIMARY KEY,
            at_ms INTEGER,
            model TEXT,
            workspace TEXT,
            input INTEGER DEFAULT 0,
            output INTEGER DEFAULT 0,
            cache_read INTEGER DEFAULT 0,
            cw5m INTEGER DEFAULT 0,
            cw1h INTEGER DEFAULT 0,
            cw_unsplit INTEGER DEFAULT 0,
            cost_pico INTEGER DEFAULT 0,
            priced INTEGER DEFAULT 1,
            channel TEXT DEFAULT 'metered',
            response_kind TEXT DEFAULT 'assistant',
            other_provider TEXT DEFAULT '',
            route TEXT DEFAULT ''
        )
        """
    )
    for row in rows:
        conn.execute(
            """
            INSERT INTO facts (at_ms, model, workspace, input, output, cache_read,
                               cost_pico, priced, channel, response_kind)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
            """,
            row,
        )
    conn.commit()
    conn.close()


class SpendBreakdownTest(unittest.TestCase):
    def test_find_db_prefers_local_state_over_local_share(self):
        with tempfile.TemporaryDirectory() as tmp:
            fake_home = Path(tmp)
            state_db = fake_home / ".local/state/tokenbadger/ledger.sqlite"
            share_db = fake_home / ".local/share/tokenbadger/ledger.sqlite"
            state_db.parent.mkdir(parents=True)
            share_db.parent.mkdir(parents=True)
            state_db.write_text("")
            share_db.write_text("")

            real_exists = Path.exists

            def fake_exists(p: Path) -> bool:
                if str(p) == "/ctx/tokenbadger-state/ledger.sqlite":
                    return False
                return real_exists(p)

            with mock.patch.dict("os.environ", {}, clear=True), \
                    mock.patch.object(Path, "home", return_value=fake_home), \
                    mock.patch.object(Path, "exists", fake_exists):
                found = sb.find_db(None)
            self.assertEqual(found, state_db)

    def test_multi_day_buckets_do_not_collide_on_clock_hour(self):
        tz = ZoneInfo("UTC")
        day1 = datetime.datetime(2026, 12, 28, 12, 30, tzinfo=tz)
        day2 = datetime.datetime(2026, 12, 29, 12, 30, tzinfo=tz)
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "ledger.sqlite"
            make_ledger(db_path, [
                (int(day1.timestamp() * 1000), "openai/gpt-6-sol", "/ws/proj-a", 1_000_000, 0, 0,
                 int(2.0 * 1e12), 1, "metered", "assistant"),
                (int(day2.timestamp() * 1000), "openai/gpt-6-sol", "/ws/proj-a", 1_000_000, 0, 0,
                 int(4.0 * 1e12), 1, "metered", "assistant"),
            ])
            out = io.StringIO()
            with mock.patch.object(sys, "argv", [
                "spend_breakdown.py", "--db", str(db_path), "--hours", "48", "--bucket-min", "240", "--tz", "UTC",
            ]), contextlib.redirect_stdout(out):
                sb.main()

        text = out.getvalue()
        # Total is $6.0, and day1 ($2.0) and day2 ($4.0) must appear in distinct buckets (not $6.0 in both)
        self.assertIn("**$2.0**", text)
        self.assertIn("**$4.0**", text)
        self.assertIn("12-28 12:00", text)
        self.assertIn("12-29 12:00", text)

    def test_excludes_unpriced_and_compaction_failed_from_cpm_and_mpi(self):
        tz = ZoneInfo("UTC")
        now = datetime.datetime(2026, 12, 29, 12, 30, tzinfo=tz)
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "ledger.sqlite"
            make_ledger(db_path, [
                # Priced metered turn: 1M tokens, $2.00 => $2.00/Mtok
                (int(now.timestamp() * 1000), "openai/gpt-6-sol", "/ws/proj-a", 1_000_000, 0, 0,
                 int(2.0 * 1e12), 1, "metered", "assistant"),
                # Unpriced subscription turn: 9M tokens, $0 => must not dilute $/Mtok
                (int(now.timestamp() * 1000) - 1000, "anthropic/claude-opus-5", "/ws/proj-a", 9_000_000, 0, 0,
                 0, 0, "subscription", "assistant"),
                # Failed compaction: 5M tokens, $0 => must not dilute $/Mtok
                (int(now.timestamp() * 1000) - 2000, "anthropic/claude-opus-5", "/ws/proj-a", 5_000_000, 0, 0,
                 0, 1, "metered", "compaction_failed"),
            ])
            out = io.StringIO()
            with mock.patch.object(sys, "argv", [
                "spend_breakdown.py", "--db", str(db_path), "--hours", "4", "--bucket-min", "30", "--tz", "UTC",
            ]), contextlib.redirect_stdout(out):
                sb.main()

        text = out.getvalue()
        self.assertIn("**1 turns** | **1.00M tokens** | **$2.00 API-equiv**", text)
        self.assertIn("`$2.00/Mtok`", text)


if __name__ == "__main__":
    unittest.main()
