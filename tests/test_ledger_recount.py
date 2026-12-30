"""Offline tests for tools/ledger_recount.py using tiny synthetic fixtures."""

import importlib.util
import io
import json
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("ledger_recount", ROOT / "tools/ledger_recount.py")
rc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rc)

SESSION = "sess-1"
AFTER = "2026-10-20T10:00:00Z"
BEFORE = "2026-10-01T10:00:00Z"


def line(rid, ts=AFTER, stop="end_turn", model="claude-sonnet-5-5",
         wire="global.anthropic.claude-sonnet-5-5", inp=0, out=0, cr=0, cc=None, split=None, **extra):
    usage = {"input_tokens": inp, "output_tokens": out, "cache_read_input_tokens": cr}
    if cc is not None:
        usage["cache_creation_input_tokens"] = cc
    if split is not None:
        usage["cache_creation"] = {"ephemeral_5m_input_tokens": split[0],
                                   "ephemeral_1h_input_tokens": split[1]}
    obj = {"type": "assistant", "timestamp": ts,
           "message": {"id": rid, "model": model, "stop_reason": stop, "usage": usage}}
    if wire is not None:
        obj["requestedModel"] = wire
    obj.update(extra)
    return json.dumps(obj)


class RecountTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        (self.dir / SESSION / "subagents").mkdir(parents=True)

    def tearDown(self):
        self.tmp.cleanup()

    def main_file(self, *lines, tail=""):
        (self.dir / (SESSION + ".jsonl")).write_text("".join(l + "\n" for l in lines) + tail)

    def agent(self, aid, *lines, meta=None):
        sub = self.dir / SESSION / "subagents"
        (sub / ("agent-%s.jsonl" % aid)).write_text("".join(l + "\n" for l in lines))
        if meta is not None:
            (sub / ("agent-%s.meta.json" % aid)).write_text(json.dumps(meta))

    def run_it(self, **kw):
        return rc.recount(self.dir, SESSION, **kw)

    def test_lines_of_one_response_count_once_with_max_output(self):
        self.main_file(line("r1", stop=None, inp=10, out=5, cr=7, cc=3),
                       line("r1", stop=None, inp=10, out=40, cr=7, cc=3),
                       line("r1", stop="end_turn", inp=10, out=25, cr=7, cc=3))
        t = self.run_it()["total"]
        self.assertEqual((t["responses"], t["nonTerminal"], t["input"], t["output"], t["cacheRead"]),
                         (1, 0, 10, 40, 7))

    def test_in_progress_only_response_is_non_terminal(self):
        self.main_file(line("r1", stop=None, out=3))
        t = self.run_it()["total"]
        self.assertEqual((t["responses"], t["nonTerminal"], t["output"]), (1, 1, 3))

    def test_skips_synthetic_error_and_non_assistant(self):
        self.main_file(line("a", model="<synthetic>", out=9), line("b", isApiErrorMessage=True, out=9),
                       json.dumps({"type": "user", "message": {"id": "u", "usage": {}}}),
                       json.dumps({"type": "assistant", "message": {"model": "x", "usage": {}}}),
                       line("c", out=1))
        r = self.run_it()
        self.assertEqual((r["total"]["responses"], r["total"]["output"], r["malformedLines"]), (1, 1, 0))

    def test_malformed_counted_and_half_written_tail_ignored(self):
        self.main_file(line("a", out=1), "{not json", tail=line("b", out=100)[:-5])
        r = self.run_it()
        self.assertEqual((r["total"]["responses"], r["malformedLines"]), (1, 1))

    def test_subagent_with_and_without_sidecar(self):
        self.main_file(line("m", out=1))
        self.agent("bbb", line("b", ts="2026-10-20T10:00:02Z", out=2))
        self.agent("aaa", line("a", ts="2026-10-20T10:00:01Z", out=3),
                   meta={"model": "sonnet", "agentType": "worker", "toolUseId": "t"})
        self.agent("ccc", line("c", ts="2026-10-19T00:00:00Z", out=4), meta={})
        r = self.run_it(start="2026-10-20T00:00:00Z")
        self.assertEqual([x["run"] for x in r["runs"]], ["main", "agent-aaa", "agent-bbb", "agent-ccc"])
        aaa = r["runs"][1]
        self.assertEqual((aaa["agentId"], aaa["requestedAlias"], aaa["agentType"]), ("aaa", "sonnet", "worker"))
        self.assertEqual(r["runs"][2]["requestedAlias"], None)
        self.assertEqual(r["runs"][3]["total"]["responses"], 0)
        self.assertIsNone(r["runs"][3]["firstTimestamp"])
        self.assertEqual(r["subagentFilesWithoutSidecar"], 1)
        self.assertEqual(r["subagents"]["output"], 5)
        self.assertEqual(r["total"]["output"], 6)

    def test_response_in_two_files_owned_by_earlier(self):
        self.main_file(line("x", ts="2026-10-20T10:00:05Z", out=5))
        self.agent("a1", line("x", ts="2026-10-20T10:00:01Z", out=9), line("y", out=1))
        r = self.run_it()
        self.assertEqual(r["responsesSeenInSeveralFiles"], 1)
        self.assertEqual(r["main"]["responses"], 0)
        self.assertEqual(r["subagents"]["responses"], 2)
        self.assertEqual(r["total"]["output"], 10)

    def test_tie_goes_to_main(self):
        self.main_file(line("x", out=5))
        self.agent("a1", line("x", out=5))
        r = self.run_it()
        self.assertEqual((r["main"]["responses"], r["subagents"]["responses"]), (1, 0))

    def test_window_inclusive_from_exclusive_to(self):
        self.main_file(line("a", ts="2026-10-20T10:00:00Z", out=1),
                       line("b", ts="2026-10-20T10:00:00.5Z", out=2),
                       line("c", ts="2026-10-20T10:00:01Z", out=4))
        r = self.run_it(start="2026-10-20T10:00:00Z", end="2026-10-20T10:00:01Z")
        self.assertEqual(r["total"]["output"], 3)
        self.assertEqual(r["runs"][0]["lastTimestamp"], "2026-10-20T10:00:00.5Z")
        self.assertEqual(self.run_it(end="2026-10-20T10:00:00Z")["total"]["responses"], 0)

    def test_unsplit_cache_write_is_five_minute(self):
        self.main_file(line("a", cc=1000000))
        t = self.run_it()["total"]
        self.assertEqual((t["cacheWrite5m"], t["cacheWrite1h"], t["costUSD"]), (1000000, 0, "2.5"))

    def test_split_cache_write_uses_max_of_each(self):
        self.main_file(line("a", stop=None, cc=7, split=(100, 5)), line("a", cc=7, split=(100, 20)))
        t = self.run_it()["total"]
        self.assertEqual((t["cacheWrite5m"], t["cacheWrite1h"]), (100, 20))

    def test_unknown_model_unpriced_but_counted(self):
        self.main_file(line("msg_bdrk_a", model="claude-nonesuch-1", wire="global.x", inp=50, out=6))
        t = self.run_it()["total"]
        self.assertEqual((t["responses"], t["input"], t["output"], t["unpriced"], t["costUSD"]),
                         (1, 50, 6, 1, "0"))
        self.assertEqual(t["unpricedReasons"], {"model-not-in-catalog": 1})

    def test_missing_token_class_is_unpriced(self):
        obj = json.loads(line("a", inp=5, out=1, cc=0))
        del obj["message"]["usage"]["cache_read_input_tokens"]
        self.main_file(json.dumps(obj))
        t = self.run_it()["total"]
        self.assertEqual((t["unpriced"], t["input"]), (1, 5))

    def test_route_from_wire_id_versus_assumed(self):
        us = line("us", wire="us.anthropic.claude-sonnet-5-5", inp=1000000, cc=0)
        glob = line("gl", wire="global.anthropic.claude-sonnet-5-5", inp=1000000, cc=0)
        none = line("msg_bdrk_no", wire=None, inp=1000000, cc=0)
        self.main_file(us, glob, none)
        t = self.run_it()["total"]
        self.assertEqual(t["routeAssumed"], 1)
        self.assertEqual(t["costUSD"], "6.2")  # 2.2 + 2 + 2

    def test_subscription_counted_apart_and_never_priced(self):
        self.main_file(line("msg_01a", wire="claude-sonnet-5-5", inp=1000000, out=7, cc=0),
                       line("msg_01b", wire=None, stop=None, inp=3, out=1, cc=0),
                       line("msg_bdrk_c", wire=None, inp=1000000, cc=0),
                       line("d", wire=None, provider="amazon-bedrock", inp=1000000, cc=0))
        t = self.run_it()["total"]
        self.assertEqual((t["responses"], t["input"], t["costUSD"], t["unpriced"]), (2, 2000000, "4", 0))
        self.assertEqual(t["subscription"], {"responses": 2, "nonTerminal": 1, "input": 1000003, "output": 8,
                                             "cacheRead": 0, "cacheWrite5m": 0, "cacheWrite1h": 0})

    def test_sonnet_cost_on_both_sides_of_cache_read_change(self):
        # 1000 in, 2000 out, 1e6 cache read, 100000 5m writes, 10000 1h writes, global.
        # before: 1000*2 + 2000*10 + 1e6*0.2 + 100000*2.5 + 10000*4 = 512000 -> 0.512
        # after:  cache read at 0.1 -> 412000 -> 0.412
        kw = dict(inp=1000, out=2000, cr=1000000, split=(100000, 10000))
        self.main_file(line("pre", ts=BEFORE, **kw), line("post", ts=AFTER, **kw),
                       line("edge", ts="2026-10-07T00:00:00Z", **kw))
        r = self.run_it()
        self.assertEqual(r["total"]["costUSD"], "1.336")  # 0.512 + 0.412 + 0.412
        self.assertEqual(self.run_it(end="2026-10-07T00:00:00Z")["total"]["costUSD"], "0.512")
        self.assertEqual(r["total"]["unpriced"], 0)

    def test_haiku_long_context_multiplier(self):
        # 90000 + 20000 = 110000 > 100000, all rates x5: in 0.5, out 2.5, cache read 0.05
        # 90000*0.5 + 1000*2.5 + 20000*0.05 = 48500 -> 0.0485
        self.main_file(
            line("h", model="claude-haiku-5-5", wire="global.anthropic.claude-haiku-5-5",
                 inp=90000, out=1000, cr=20000, cc=0),
            line("s", model="claude-haiku-5-5", wire="global.anthropic.claude-haiku-5-5",
                 inp=100000, out=0, cr=0, cc=0))  # exactly at threshold: not long; 100000*0.1 = 10000
        t = self.run_it()["total"]
        self.assertEqual((t["longContext"], t["costUSD"]), (1, "0.0585"))

    def test_observed_model_from_last_terminal_line(self):
        self.main_file(line("a", stop=None, model="claude-haiku-5-5"),
                       line("a", stop="end_turn", model="claude-sonnet-5-5"),
                       line("a", stop=None, model="claude-haiku-5-5"))
        models = self.run_it()["runs"][0]["models"]
        self.assertEqual([m["model"] for m in models], ["claude-sonnet-5-5"])

    def test_money_formatting(self):
        from decimal import Decimal
        self.assertEqual(rc.money(Decimal("10.6832058000")), "10.6832058")
        self.assertEqual(rc.money(Decimal("0E-10")), "0")
        self.assertEqual(rc.money(Decimal("100")), "100")

    def test_missing_session_exits_2(self):
        err = io.StringIO()
        with redirect_stderr(err), redirect_stdout(io.StringIO()):
            code = rc.main(["--projects-dir", str(self.dir), "--session", "nope"])
        self.assertEqual(code, 2)
        self.assertEqual(len(err.getvalue().strip().splitlines()), 1)

    def test_cli_json_and_text(self):
        self.main_file(line("a", inp=1, out=2))
        for fmt in ("json", "text"):
            out = io.StringIO()
            with redirect_stdout(out):
                self.assertEqual(rc.main(["--projects-dir", str(self.dir), "--session", SESSION,
                                          "--format", fmt]), 0)
            if fmt == "json":
                self.assertEqual(json.loads(out.getvalue())["total"]["output"], 2)
            else:
                self.assertIn("claude-sonnet-5-5", out.getvalue())

    def test_price_handles_empty_or_30m_only_cache_write_map(self):
        entries = [(
            {
                "model": "openai.gpt-6.1-sol",
                "route": "global",
                "tier": "standard",
                "input": "2",
                "output": "10",
                "cache_read": "0.1",
                "cache_write": {},
            },
            None,
            None,
        )]
        from decimal import Decimal
        tokens_no_cw = {"input": 1_000_000, "output": 0, "cacheRead": 0, "cacheWrite5m": 0, "cacheWrite1h": 0}
        cost, _, reason = rc.price(tokens_no_cw, "openai.gpt-6.1-sol", "global", 0, Decimal("1000000"), entries)
        self.assertIsNone(reason)
        self.assertEqual(cost, Decimal("2"))

        tokens_5m = {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite5m": 100, "cacheWrite1h": 0}
        cost, _, reason = rc.price(tokens_5m, "openai.gpt-6.1-sol", "global", 0, Decimal("1000000"), entries)
        self.assertIsNone(cost)
        self.assertEqual(reason, "cache-write-5m-rate-missing")


if __name__ == "__main__":
    unittest.main()
