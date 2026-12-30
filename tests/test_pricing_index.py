"""Offline tests for tools/pricing_index.py using tiny synthetic fixtures."""

import contextlib
import importlib.util
import io
import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("pricing_index", ROOT / "tools/pricing_index.py")
pi = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pi)

SOL = {"input": 2, "output": 10, "cache_read": 0.1, "cache_write": 2.5}
SHAPE = {"input": 1_000_000, "output": 1_000_000, "cache_read": 100_000_000, "cache_write": 10_000_000}
T0 = pi.parse_time("2026-11-01T00:00:00Z")
COLUMNS = ("minute workspace harness model role responses input output cache_read cw5m cw1h cw_unsplit"
           " cost_pico unpriced non_terminal unknown_counter route_assumed duration_inferred provider_unknown"
           " sub_responses sub_input sub_output sub_cache_read sub_cw5m sub_cw1h sub_cw_unsplit").split()


def ledger(path, rows):
    conn = sqlite3.connect(path)
    conn.execute("create table minute_usage (%s)" % ", ".join(
        c + (" text" if c in ("workspace", "harness", "model", "role") else " integer default 0") for c in COLUMNS))
    for row in rows:
        names = ", ".join(row)
        conn.execute("insert into minute_usage (%s) values (%s)" % (names, ", ".join("?" * len(row))),
                     list(row.values()))
    conn.commit()
    conn.close()


def reading(at, five, week, five_reset="2026-11-01T05:00:00Z", week_reset="2026-11-07T13:00:00Z",
            account="a", status="ok"):
    return json.dumps({"status": status, "accountKey": account, "observedAt": at, "windows": [
        {"id": "five_hour", "utilizationPercent": five, "resetsAt": five_reset},
        {"id": "seven_day", "utilizationPercent": week, "resetsAt": week_reset},
        {"id": "seven_day_opus", "utilizationPercent": None, "resetsAt": None}]})


class IndexTest(unittest.TestCase):
    def test_reference_is_two_and_half_the_rates_is_one(self):
        half = {k: v / 2 for k, v in SOL.items()}
        self.assertAlmostEqual(pi.list_index(SHAPE, SOL, SOL), 2)
        self.assertAlmostEqual(pi.list_index(SHAPE, half, SOL), 1)

    def test_shape_cost_prices_each_class(self):
        # 1M in at 2, 1M out at 10, 100M read at 0.1, 10M write at 2.5
        self.assertAlmostEqual(pi.shape_cost(SHAPE, SOL), 2 + 10 + 10 + 25)

    def test_no_write_premium_prices_writes_as_input(self):
        free_writes = dict(SOL, cache_write=None)
        self.assertAlmostEqual(pi.shape_cost(SHAPE, free_writes), 2 + 10 + 10 + 20)

    def test_a_range_reaching_zero_is_shown_from_zero_and_marked_unidentified(self):
        self.assertEqual(pi.index_range_text((0.065, 0.0704)), "0.065 to 0.070")
        self.assertEqual(pi.index_range_text((-0.001, 0.015)), "0 to 0.015, not identified")
        self.assertEqual(pi.index_range_text((0, 0.015)), "0 to 0.015, not identified")

    def test_subscription_factor_is_weekly_price_over_full_week_dollars(self):
        # 0.1 points per dollar: a full week is $1,000. $100 a month is 1200/52 a week.
        self.assertAlmostEqual(pi.subscription_factor(0.1, 100), (1200 / 52) / 1000)

    def test_parse_time_respects_timezone_offsets(self):
        utc_ts = pi.parse_time("2026-11-01T12:00:00Z")
        self.assertEqual(pi.parse_time("2026-11-01T08:00:00-04:00"), utc_ts)
        self.assertEqual(pi.parse_time("2026-11-01T17:30:00+05:30"), utc_ts)
        self.assertEqual(pi.parse_time("2026-11-01T12:00:00"), utc_ts)


class ModelFileTest(unittest.TestCase):
    def setUp(self):
        self.data = pi.load_models()

    def test_catalog_models_take_their_rates_from_the_price_catalog(self):
        by_key = {m["key"]: m for m in self.data["models"]}
        raw = {m["key"]: m for m in json.loads((ROOT / "tools/pricing_index_models.json").read_text())["models"]}
        self.assertGreaterEqual(sum("catalog_model" in m for m in raw.values()), 10)
        for key, m in raw.items():
            if "catalog_model" in m:
                self.assertNotIn("input", m, key)
        opus = by_key["opus-5.5"]
        self.assertEqual([opus[k] for k in ("input", "output", "cache_read", "cache_write", "cache_write_1h")],
                         [4, 20, 0.2, 5, 8])
        self.assertEqual(by_key["sol-6.1"]["cache_write"], 2.5)  # GPT's 30-minute write rate
        # Billed-rate entries: the flex tier, and no write premium on the bill
        self.assertEqual([by_key["kimi-k3.1-flex"][k] for k in ("input", "output", "cache_read", "cache_write")],
                         [2, 10, 0.1, None])
        self.assertEqual(by_key["kimi-k3.1-flex"]["source"], "billed rates")
        self.assertIsNone(by_key["glm-5.3"]["cache_write"])

    def test_a_catalog_model_may_not_also_state_rates(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "m.json"
            path.write_text(json.dumps({"reference": "a", "models": [
                dict(SOL, key="a", catalog_model="openai.gpt-6.1-sol")]}))
            with self.assertRaisesRegex(ValueError, "also states rates"):
                pi.load_models(path)

    def test_a_model_missing_from_the_catalog_is_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "m.json"
            path.write_text(json.dumps({"reference": "a", "models": [{"key": "a", "catalog_model": "no.such-model"}]}))
            with self.assertRaisesRegex(ValueError, "found 0"):
                pi.load_models(path)

    def test_subscription_models_carry_an_hour_write_rate(self):
        for m in self.data["models"]:
            if m.get("subscription_model"):
                self.assertIn("cache_write_1h", m, m["key"])

    def test_duplicate_key_is_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "m.json"
            path.write_text(json.dumps({"reference": "a", "models": [dict(SOL, key="a"), dict(SOL, key="a")]}))
            with self.assertRaises(ValueError):
                pi.load_models(path)


class LedgerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.path = str(Path(self.tmp.name) / "ledger.sqlite")
        base = int(T0 // 60)
        ledger(self.path, [
            {"minute": base, "harness": "pi", "model": "global.openai.gpt-6.1-sol",
             "input": 10, "output": 20, "cache_read": 300, "cw_unsplit": 40},
            {"minute": base + 1, "harness": "claude", "model": "claude-opus-5-5", "sub_responses": 1,
             "sub_input": 1_000_000, "sub_output": 1_000_000, "sub_cache_read": 10_000_000,
             "sub_cw5m": 1_000_000, "sub_cw1h": 1_000_000, "sub_cw_unsplit": 1_000_000},
            {"minute": base + 2, "harness": "claude", "model": "claude-unknown", "sub_responses": 1, "sub_output": 5},
            {"minute": base + 3, "harness": "pi", "model": "claude-opus-5-5", "sub_responses": 1, "sub_output": 7},
            {"minute": base + 100, "harness": "pi", "model": "x", "output": 999},
        ])

    def test_shape_sums_both_channels_inside_the_range_only(self):
        conn = pi.connect(self.path)
        self.addCleanup(conn.close)
        shape = pi.load_shape(conn, T0, T0 + 600)
        self.assertEqual(shape, {"input": 1_000_010, "output": 1_000_032,
                                 "cache_read": 10_000_300, "cache_write": 3_000_040})

    def test_subscription_dollars_use_each_write_rate_and_only_claude_code(self):
        conn = pi.connect(self.path)
        self.addCleanup(conn.close)
        usage = pi.load_subscription_dollars(conn, pi.load_models()["models"])
        # Opus: 1M in 4 + 1M out 20 + 10M read 2 + 2M short writes 10 + 1M hour writes 8
        self.assertEqual(list(usage), [int(T0 // 60) + 1])
        self.assertAlmostEqual(usage[int(T0 // 60) + 1]["opus-5.5"], 44)


class FitTest(unittest.TestCase):
    KEYS = ["a", "b"]

    def usage(self, per_minute):
        return {int(T0 // 60) + m: dict(zip(self.KEYS, d)) for m, d in per_minute.items()}

    def readings(self, points):
        return [(T0 + 900 * i, {"seven_day": (p, T0 + 500000)}) for i, p in enumerate(points)]

    def test_recovers_each_models_points_per_dollar(self):
        # a costs 0.1 points per dollar, b 0.3; each 15-minute interval uses a different mix
        mixes = [(10, 0), (0, 10), (20, 10), (10, 30), (30, 0), (5, 5)]
        usage = self.usage({15 * i + 1: mix for i, mix in enumerate(mixes)})
        points, level = [0], 0
        for a, b in mixes:
            level += 0.1 * a + 0.3 * b
            points.append(level)
        rows = pi.intervals(self.readings(points), usage, "seven_day", self.KEYS)
        self.assertEqual(len(rows), 6)
        result = pi.fit(rows, self.KEYS, bootstrap=50)
        self.assertAlmostEqual(result["a"]["points_per_dollar"], 0.1)
        self.assertAlmostEqual(result["b"]["points_per_dollar"], 0.3)
        self.assertAlmostEqual(result["a"]["dollars"], 75)
        self.assertIsNotNone(result["a"]["range"])

    def test_a_model_never_used_gets_no_coefficient(self):
        usage = self.usage({1: (10, 0), 16: (20, 0)})
        rows = pi.intervals(self.readings([0, 1, 3]), usage, "seven_day", self.KEYS)
        result = pi.fit(rows, self.KEYS, bootstrap=0)
        self.assertAlmostEqual(result["a"]["points_per_dollar"], 0.1)
        self.assertIsNone(result["b"]["points_per_dollar"])

    def test_resets_caps_gaps_and_idle_intervals_are_left_out(self):
        stamp = T0 + 500000
        usage = self.usage({m: (10, 0) for m in (1, 16, 31, 46, 61, 401)})
        readings = [
            (T0, {"seven_day": (10, stamp)}),
            (T0 + 900, {"seven_day": (11, stamp)}),            # kept
            (T0 + 1800, {"seven_day": (2, stamp)}),            # fell: an off-schedule reset
            (T0 + 2700, {"seven_day": (3, stamp + 7 * 86400)}),  # reset time moved
            (T0 + 3600, {"seven_day": (99, stamp + 7 * 86400)}),  # reaches the cap
            (T0 + 4500, {"seven_day": (99, stamp + 7 * 86400)}),  # at the cap
            (T0 + 24000, {"seven_day": (50, stamp + 7 * 86400)}),  # fell, and after a long gap
            (T0 + 24900, {"seven_day": (51, stamp + 7 * 86400 + 30)}),  # kept: the stamp only drifted
            (T0 + 25800, {"seven_day": (51, stamp + 7 * 86400)}),  # nothing used, nothing moved
            (T0 + 40000, {"seven_day": (60, stamp + 7 * 86400)}),  # long gap
        ]
        rows = pi.intervals(readings, usage, "seven_day", self.KEYS)
        self.assertEqual(rows, [(1, [10.0, 0.0]), (1, [10.0, 0.0])])

    def test_readings_come_from_the_account_read_most_and_skip_failures(self):
        with tempfile.TemporaryDirectory() as tmp:
            Path(tmp, "observations-2026-11-01.jsonl").write_text("\n".join([
                reading("2026-11-01T00:00:00.123456789Z", 1, 2),
                reading("2026-11-01T00:00:01Z", 50, 60, account="b"),
                "not json",
                reading("2026-11-01T00:15:00Z", 0, 0, status="http_error"),
                reading("2026-11-01T00:30:00Z", 3, 4, five_reset=None),
            ]) + "\n")
            readings = pi.load_readings(tmp)
        self.assertEqual(readings, [
            (T0, {"five_hour": (1, T0 + 5 * 3600), "seven_day": (2, pi.parse_time("2026-11-07T13:00:00Z"))}),
            (T0 + 1800, {"five_hour": (3, None), "seven_day": (4, pi.parse_time("2026-11-07T13:00:00Z"))}),
        ])


class CommandTest(unittest.TestCase):
    def test_prints_the_listing_sorted_by_index(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = str(Path(tmp) / "ledger.sqlite")
            base = int(T0 // 60)
            rows = [{"minute": base, "harness": "pi", "model": "m", "input": 1_000_000, "output": 1_000_000,
                     "cache_read": 100_000_000, "cw_unsplit": 10_000_000}]
            lines = [reading("2026-11-01T00:00:00Z", 0, 0)]
            # Opus subscription usage of $20 (1M output) per interval moves the weekly bar 2 points
            for i in range(4):
                rows.append({"minute": base + 15 * i + 1, "harness": "claude", "model": "claude-opus-5-5",
                             "sub_responses": 1, "sub_output": 1_000_000})
                lines.append(reading("2026-11-01T%02d:%02d:00Z" % divmod(15 * (i + 1), 60), 10 * (i + 1), 2 * (i + 1)))
            ledger(path, rows)
            Path(tmp, "observations-2026-11-01.jsonl").write_text("\n".join(lines) + "\n")
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                code = pi.main(["--ledger", path, "--quota-dir", tmp, "--end", "2026-11-01T06:00:00Z",
                                "--days", "1", "--bootstrap", "0"])
        self.assertEqual(code, 0)
        text = out.getvalue()
        self.assertIn("| 2.00 | Sol 6.1 | List price | Bedrock and Copilot |", text)
        self.assertIn("| 4.00 | Opus 5.5 | List price | Bedrock and Copilot |", text)
        # 0.1 points per dollar -> $1,000 a week; $23.08 a week buys it: 4.00 * 0.02308
        self.assertIn("| 0.092 | Opus 5.5 | Claude subscription | Claude Code |", text)
        self.assertIn("| Opus 5.5 | 80 | 0.100 | n/a | 1,000 |", text)
        index_lines = [l for l in text.split("Index, seat price")[1].splitlines() if l.startswith("| ") and l[2].isdigit()]
        values = [float(l.split("|")[1]) for l in index_lines]
        self.assertEqual(values, sorted(values))
        self.assertEqual(len(index_lines), len(pi.load_models()["models"]) + 1)

    def test_writes_the_fitted_weights_for_the_ledger(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = str(Path(tmp) / "ledger.sqlite")
            base = int(T0 // 60)
            rows = [{"minute": base, "harness": "pi", "model": "m", "output": 1_000_000}]
            lines = [reading("2026-11-01T00:00:00Z", 0, 0)]
            # $20 of Opus per interval moves the five-hour bar 10 points and the weekly bar 2
            for i in range(4):
                rows.append({"minute": base + 15 * i + 1, "harness": "claude", "model": "claude-opus-5-5",
                             "sub_responses": 1, "sub_output": 1_000_000})
                lines.append(reading("2026-11-01T%02d:%02d:00Z" % divmod(15 * (i + 1), 60), 10 * (i + 1), 2 * (i + 1)))
            ledger(path, rows)
            Path(tmp, "observations-2026-11-01.jsonl").write_text("\n".join(lines) + "\n")
            target = Path(tmp) / "weights.json"
            with contextlib.redirect_stdout(io.StringIO()):
                code = pi.main(["--ledger", path, "--quota-dir", tmp, "--end", "2026-11-01T06:00:00Z",
                                "--days", "1", "--bootstrap", "0", "--write-weights", str(target)])
            written = json.loads(target.read_text())
        self.assertEqual(code, 0)
        self.assertEqual(written["generated"], "2026-11-01T06:00:00Z")
        self.assertEqual((written["fitted_from"], written["fitted_through"]),
                         ("2026-11-01T00:00:00Z", "2026-11-01T01:00:00Z"))
        self.assertEqual(written["intervals"], {"five_hour": 4, "seven_day": 4})
        opus = written["models"]["claude-opus-5-5"]
        self.assertEqual(opus["percent_per_usd"], {"five_hour": 0.5, "seven_day": 0.1})
        self.assertEqual(opus["usd_per_million_tokens"],
                         {"input": 4, "output": 20, "cache_read": 0.2, "cache_write": 5, "cache_write_1h": 8})
        # A model with no subscription dollars in the fit has no weight, and says so with null.
        self.assertEqual(written["models"]["claude-fable-5-2"]["percent_per_usd"],
                         {"five_hour": None, "seven_day": None})
        self.assertEqual(set(written["models"]),
                         {"claude-opus-5-5", "claude-fable-5-2", "claude-sonnet-5-5", "claude-haiku-5-5"})

    def test_a_weight_whose_range_reaches_zero_is_not_identified(self):
        data = {"models": [{"key": "a", "name": "A", "subscription_model": "model-a", "input": 1, "output": 5,
                            "cache_read": 0.1, "cache_write": 1.25, "cache_write_1h": 2}]}
        entry = lambda value, spread: {"a": {"dollars": 1, "points_per_dollar": value, "range": spread}}
        fits = {"five_hour": entry(0.2, (-0.01, 0.4)), "seven_day": entry(0.05, (0.01, 0.09))}
        written = pi.weights_document(data, fits, {"five_hour": 3, "seven_day": 3}, [], 100, T0)
        self.assertEqual(written["models"]["model-a"]["percent_per_usd"], {"five_hour": None, "seven_day": 0.05})
        self.assertIsNone(written["fitted_through"])

    def test_an_empty_range_is_an_error(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = str(Path(tmp) / "ledger.sqlite")
            ledger(path, [])
            err = io.StringIO()
            with contextlib.redirect_stderr(err):
                code = pi.main(["--ledger", path, "--quota-dir", tmp, "--end", "2026-11-01T06:00:00Z"])
        self.assertEqual(code, 1)
        self.assertIn("no usage recorded", err.getvalue())

    def test_subscription_model_without_cache_write_rates_does_not_keyerror(self):
        models = [{"key": "m", "name": "M", "subscription_model": "model-m",
                   "input": 2.0, "output": 10.0, "cache_read": 0.2, "cache_write": None}]
        with tempfile.TemporaryDirectory() as tmp:
            path = str(Path(tmp) / "ledger.sqlite")
            ledger(path, [{
                "minute": 100, "workspace": "w", "harness": "claude", "model": "model-m", "role": "main",
                "sub_responses": 1, "sub_input": 1_000_000, "sub_output": 0, "sub_cache_read": 0,
                "sub_cw5m": 500_000, "sub_cw1h": 500_000, "sub_cw_unsplit": 0,
            }])
            conn = sqlite3.connect(path)
            try:
                usage = pi.load_subscription_dollars(conn, models)
            finally:
                conn.close()
        self.assertAlmostEqual(usage[100]["m"], 4.0)

        fits = {"five_hour": {"m": {"dollars": 1, "points_per_dollar": 0.2, "range": (0.1, 0.3)}},
                "seven_day": {"m": {"dollars": 1, "points_per_dollar": 0.1, "range": (0.05, 0.2)}}}
        doc = pi.weights_document({"models": models}, fits, {"five_hour": 1, "seven_day": 1}, [], 100, T0)
        self.assertIsNone(doc["models"]["model-m"]["usd_per_million_tokens"]["cache_write"])
        self.assertIsNone(doc["models"]["model-m"]["usd_per_million_tokens"]["cache_write_1h"])


if __name__ == "__main__":
    unittest.main()
