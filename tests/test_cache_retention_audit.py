import importlib.util
import pathlib
import sqlite3
import sys
import tempfile
import time
import unittest

SPEC = importlib.util.spec_from_file_location(
    "cache_retention_audit",
    pathlib.Path(__file__).resolve().parents[1] / "tools" / "cache_retention_audit.py",
)
audit = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = audit
SPEC.loader.exec_module(audit)


def _make_db(tmp_dir: pathlib.Path, facts_rows: list[tuple]) -> str:
    db = tmp_dir / "ledger.sqlite"
    con = sqlite3.connect(db)
    con.execute(
        """
        CREATE TABLE facts (
            id INTEGER PRIMARY KEY,
            run_id INTEGER,
            at_ms INTEGER,
            harness TEXT,
            response_kind TEXT,
            terminal INTEGER,
            model TEXT,
            bedrock INTEGER,
            other_provider TEXT,
            channel TEXT,
            input INTEGER,
            cache_read INTEGER,
            cw5m INTEGER,
            cw1h INTEGER,
            cw_unsplit INTEGER
        )
        """
    )
    con.execute(
        """
        CREATE TABLE wire_events (
            pid INTEGER, at_ms INTEGER, model TEXT, provider TEXT,
            input_tokens INTEGER, cache_read_tokens INTEGER, cache_write_tokens INTEGER
        )
        """
    )
    con.executemany(
        "INSERT INTO facts VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
        facts_rows,
    )
    con.commit()
    con.close()
    return str(db)


class TestCacheRetentionAudit(unittest.TestCase):
    def test_compaction_resets_chain_and_pi_auxiliary_rows_excluded(self):
        now = int(time.time() * 1000)
        rows = []
        fid = 1
        # 1) Pi stateless auxiliary/automode rows (response_kind='') on Bedrock Haiku:
        #    alternating single-turn classifier prompts that must NOT be counted as continuations.
        for i in range(15):
            t = now - 600_000 + i * 10_000
            rows.append((fid, 1, t, "pi", "", 1, "global.anthropic.claude-haiku-5-5", 1, "", "metered", 4, 2056, 8000, 0, 0))
            fid += 1
            rows.append((fid, 1, t + 700, "pi", "", 1, "global.anthropic.claude-haiku-5-5", 1, "", "metered", 4, 2453, 8200, 0, 0))
            fid += 1

        # 2) Pi Copilot Haiku session with compaction in the middle:
        #    post-compaction assistant turn has cr=0 and ctx=42000 > compaction ctx=35000,
        #    so without resetting on compaction it would falsely count as an eviction.
        for i in range(12):
            rid = 100 + i
            t = now - 500_000 + i * 20_000
            rows.append((fid, rid, t, "pi", "assistant", 1, "claude-haiku-5.5", 0, "github-copilot", "subscription", 2, 80000, 0, 0, 0))
            fid += 1
            rows.append((fid, rid, t + 5000, "pi", "compaction", 1, "claude-haiku-5.5", 0, "github-copilot", "subscription", 35000, 0, 0, 0, 0))
            fid += 1
            rows.append((fid, rid, t + 5100, "pi", "assistant", 1, "claude-haiku-5.5", 0, "github-copilot", "subscription", 2, 0, 42000, 0, 0))
            fid += 1
            rows.append((fid, rid, t + 10000, "pi", "assistant", 1, "claude-haiku-5.5", 0, "github-copilot", "subscription", 2, 42000, 1500, 0, 0))
            fid += 1

        # 3) Claude Code normal assistant turns use response_kind='' and must still be included.
        for i in range(12):
            t = now - 400_000 + i * 5_000
            rows.append((fid, 3, t, "claude", "", 1, "claude-opus-5-5", 0, "", "subscription", 10, 50000 + i * 1000, 1000, 0, 0))
            fid += 1

        with tempfile.TemporaryDirectory() as td:
            res = audit.run_audit(_make_db(pathlib.Path(td), rows), days=7, min_ctx=10000)

        fc = res["facts_continuations"]

        # Bedrock Haiku stateless pi rows must be completely absent.
        self.assertNotIn("bedrock", fc.get("claude-haiku-5-5", {}))

        # Copilot Haiku must have 12 clean assistant->assistant continuations and 0 evictions.
        haiku_cop = fc["claude-haiku-5-5"]["github-copilot"]["<1m"]
        self.assertEqual(haiku_cop["n"], 12)
        self.assertEqual(haiku_cop["evicted"], 0)

        # Claude Code opus turns (response_kind='') must still be counted (11 transitions, 0 evictions).
        opus = fc["claude-opus-5-5"]["subscription"]["<1m"]
        self.assertEqual(opus["n"], 11)
        self.assertEqual(opus["evicted"], 0)


if __name__ == "__main__":
    unittest.main()
