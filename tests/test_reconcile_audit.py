"""Regression tests for tools/reconcile_audit.py."""

import contextlib
import importlib.util
import io
import sqlite3
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("reconcile_audit", ROOT / "tools/reconcile_audit.py")
ra = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ra)


def make_db(path: Path, now_ms: int) -> None:
    conn = sqlite3.connect(path)
    conn.execute("PRAGMA user_version = 14")
    conn.execute(
        """
        CREATE TABLE facts (
            id INTEGER PRIMARY KEY,
            at_ms INTEGER,
            harness TEXT,
            bedrock INTEGER DEFAULT 0,
            other_provider TEXT DEFAULT '',
            model TEXT,
            terminal INTEGER DEFAULT 1,
            response_kind TEXT DEFAULT '',
            priced INTEGER DEFAULT 1,
            reason TEXT DEFAULT '',
            input INTEGER DEFAULT 0,
            output INTEGER DEFAULT 0,
            cache_read INTEGER DEFAULT 0,
            cw5m INTEGER DEFAULT 0,
            cw1h INTEGER DEFAULT 0,
            cw_unsplit INTEGER DEFAULT 0
        )
        """
    )
    conn.execute(
        """
        CREATE TABLE wire_events (
            event_id INTEGER PRIMARY KEY,
            at_ms INTEGER,
            provider TEXT,
            model TEXT,
            comm TEXT DEFAULT '',
            pid INTEGER DEFAULT 0,
            http_status INTEGER DEFAULT 200,
            request_id TEXT DEFAULT '',
            input_tokens INTEGER DEFAULT 0,
            output_tokens INTEGER DEFAULT 0,
            cache_read_tokens INTEGER DEFAULT 0,
            cache_write_tokens INTEGER DEFAULT 0,
            matched_fact_id INTEGER
        )
        """
    )
    conn.execute(
        """
        CREATE TABLE requests (
            id INTEGER PRIMARY KEY,
            fact_id INTEGER,
            request_id TEXT
        )
        """
    )
    # 1) compaction_failed with tokens and no wire_events: should be excluded from misses
    conn.execute(
        """
        INSERT INTO facts (id, at_ms, harness, model, terminal, response_kind, input, output)
        VALUES (1, ?, 'claude', 'claude-compaction-model', 1, 'compaction_failed', 500, 10)
        """,
        (now_ms - 60_000,),
    )
    # 2) regular assistant turn with tokens and no wire_events: should be reported as miss
    conn.execute(
        """
        INSERT INTO facts (id, at_ms, harness, model, terminal, response_kind, input, output)
        VALUES (2, ?, 'claude', 'claude-assistant-model', 1, 'assistant', 500, 50)
        """,
        (now_ms - 60_000,),
    )
    conn.commit()
    conn.close()


class ReconcileAuditTest(unittest.TestCase):
    def test_compaction_failed_excluded_from_coverage_and_recent_misses(self):
        now_ms = int(time.time() * 1000)
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "ledger.sqlite"
            make_db(db_path, now_ms)
            out = io.StringIO()
            with mock.patch.object(sys, "argv", ["reconcile_audit.py", "--db", str(db_path)]), \
                    contextlib.redirect_stdout(out):
                rc = ra.main()
        self.assertEqual(rc, 0)
        text = out.getvalue()
        self.assertNotIn("claude-compaction-model", text)
        self.assertNotIn("compaction_failed", text)
        self.assertIn("claude-assistant-model", text)


if __name__ == "__main__":
    unittest.main()
