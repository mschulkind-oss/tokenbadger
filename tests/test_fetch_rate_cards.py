"""Regression tests for scripts/fetch-rate-cards.py."""

import contextlib
import datetime as dt
import importlib.util
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("fetch_rate_cards", ROOT / "scripts/fetch-rate-cards.py")
frc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(frc)


def fake_fetch(url: str) -> dict:
    model = frc.TRACKED[0]
    if url == frc.KILO:
        return {"data": [{"id": model, "context_length": 128000,
                          "pricing": {"prompt": "0.00000015", "completion": "0.0000006"}}]}
    if url == frc.OPENROUTER:
        return {"data": [{"id": model, "context_length": 128000,
                          "pricing": {"prompt": "0.0000003", "completion": "0.0000012",
                                      "input_cache_read": "0.00000003"}}]}
    if url == frc.OPENROUTER_ENDPOINTS.format(model):
        return {"data": {"endpoints": [
            {"provider_name": "DeepInfra", "context_length": 128000,
             "pricing": {"prompt": "0.0000002", "completion": "0.0000008", "input_cache_read": "0.00000002"}},
            {"provider_name": "Together", "context_length": 128000,
             "pricing": {"prompt": "0.0000004", "completion": "0.0000016", "input_cache_read": "0.00000004"}},
        ]}}
    return {"data": []}


def build_snapshot_rows(together_prompt: float = 0.4) -> list[dict]:
    model = frc.TRACKED[0]
    return [
        {"model": model, "catalog": "kilo", "endpoint": None,
         "input": 0.15, "output": 0.6, "cache_read": None, "cache_write": None},
        {"model": model, "catalog": "openrouter", "endpoint": "default",
         "input": 0.3, "output": 1.2, "cache_read": 0.03, "cache_write": None},
        {"model": model, "catalog": "openrouter", "endpoint": "DeepInfra",
         "input": 0.2, "output": 0.8, "cache_read": 0.02, "cache_write": None},
        {"model": model, "catalog": "openrouter", "endpoint": "Together",
         "input": together_prompt, "output": 1.6, "cache_read": 0.04, "cache_write": None},
    ]


class FetchRateCardsCheckTest(unittest.TestCase):
    def test_check_multi_endpoint_unchanged_passes_and_is_non_destructive(self):
        with tempfile.TemporaryDirectory() as tmp:
            out_dir = Path(tmp)
            yesterday = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(days=1)).strftime("%Y-%m-%d")
            snap_file = out_dir / f"{yesterday}-rate-cards.json"
            latest_file = out_dir / "latest.json"
            sentinel = {"fetched_at": "yesterday", "sources": [], "rows": build_snapshot_rows()}
            snap_file.write_text(json.dumps(sentinel))
            latest_file.write_text(json.dumps(sentinel))

            today = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%d")
            today_snap = out_dir / f"{today}-rate-cards.json"

            buf = io.StringIO()
            with mock.patch.object(frc, "TRACKED", [frc.TRACKED[0]]), \
                    mock.patch.object(frc, "fetch", side_effect=fake_fetch), \
                    mock.patch.object(sys, "argv", ["fetch-rate-cards.py", "--out", str(out_dir), "--check"]), \
                    contextlib.redirect_stdout(buf):
                rc = frc.main()

            self.assertEqual(rc, 0, buf.getvalue())
            self.assertNotIn("PRICE CHANGED", buf.getvalue())
            # --check must not overwrite latest.json or create today's snapshot
            self.assertEqual(json.loads(latest_file.read_text())["fetched_at"], "yesterday")
            self.assertFalse(today_snap.exists())

    def test_check_detects_single_endpoint_price_change(self):
        with tempfile.TemporaryDirectory() as tmp:
            out_dir = Path(tmp)
            yesterday = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(days=1)).strftime("%Y-%m-%d")
            snap_file = out_dir / f"{yesterday}-rate-cards.json"
            latest_file = out_dir / "latest.json"
            # Together endpoint used to be 0.35, now 0.4
            sentinel = {"fetched_at": "yesterday", "sources": [], "rows": build_snapshot_rows(together_prompt=0.35)}
            snap_file.write_text(json.dumps(sentinel))
            latest_file.write_text(json.dumps(sentinel))

            buf = io.StringIO()
            with mock.patch.object(frc, "TRACKED", [frc.TRACKED[0]]), \
                    mock.patch.object(frc, "fetch", side_effect=fake_fetch), \
                    mock.patch.object(sys, "argv", ["fetch-rate-cards.py", "--out", str(out_dir), "--check"]), \
                    contextlib.redirect_stdout(buf):
                rc = frc.main()

            self.assertEqual(rc, 1)
            self.assertIn("PRICE CHANGED", buf.getvalue())
            self.assertIn("Together", buf.getvalue())


if __name__ == "__main__":
    unittest.main()
