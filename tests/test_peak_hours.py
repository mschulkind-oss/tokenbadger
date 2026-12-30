"""Unit tests for scripts/peak-hours.py."""

import contextlib
import datetime as dt
import importlib.util
import io
from pathlib import Path
import unittest
from zoneinfo import ZoneInfo

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("peak_hours", ROOT / "scripts/peak-hours.py")
ph = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ph)


class PeakHoursTest(unittest.TestCase):
    def test_boundaries_detects_transition_at_next_minute(self):
        # 00:59:30 UTC is off-peak; 01:00:00 UTC (30s later) becomes peak.
        now = dt.datetime(2026, 10, 6, 0, 59, 30, tzinfo=dt.timezone.utc)
        b = ph.boundaries(now, count=2)
        self.assertEqual(b[0], (dt.datetime(2026, 10, 6, 1, 0, tzinfo=dt.timezone.utc), True))
        self.assertEqual(b[1], (dt.datetime(2026, 10, 6, 4, 0, tzinfo=dt.timezone.utc), False))

    def test_weekly_table_reflects_est_vs_edt_and_non_et_zones(self):
        est_out = io.StringIO()
        with contextlib.redirect_stdout(est_out):
            ph.weekly_table(ZoneInfo("America/New_York"), dt.datetime(2026, 1, 14, 12, 0, tzinfo=dt.timezone.utc))
        # In EST (UTC-5), 01:00-04:00 UTC is 20:00-23:00 and 06:00-10:00 UTC is 01:00-05:00.
        self.assertIn("20:00-23:00", est_out.getvalue())
        self.assertIn("01:00-05:00", est_out.getvalue())

        utc_out = io.StringIO()
        with contextlib.redirect_stdout(utc_out):
            ph.weekly_table(ZoneInfo("UTC"), dt.datetime(2026, 1, 14, 12, 0, tzinfo=dt.timezone.utc))
        self.assertIn("01:00-04:00, 06:00-10:00", utc_out.getvalue())
        self.assertIn("off-peak (all day)", utc_out.getvalue())


if __name__ == "__main__":
    unittest.main()
