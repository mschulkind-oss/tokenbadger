"""Offline tests for tools/bedrock_catalog.py using small synthetic offer files."""

import copy
import importlib.util
import io
import json
import random
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("bedrock_catalog", ROOT / "tools/bedrock_catalog.py")
bc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bc)

FM_URL = "https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonBedrockFoundationModels/20990101000000/us-east-1/index.json"


def product(sku, usagetype, price, unit="1M tokens", model="Claude Test 9.1", provider="Anthropic",
            region="us-east-1", **attrs):
    a = {"usagetype": usagetype, "regionCode": region, "model": model, "provider": provider,
         "location": "US East (N. Virginia)", "servicename": "Amazon Bedrock", "operation": ""}
    a.update(attrs)
    term = {sku + ".TERM": {"priceDimensions": {sku + ".TERM.DIM": {
        "unit": unit, "pricePerUnit": {"USD": price}, "description": "synthetic"}}}}
    return sku, {"sku": sku, "productFamily": "Amazon Bedrock", "attributes": a}, term


def offer(code, version, published, products):
    return {"formatVersion": "v1.0", "offerCode": code, "version": version, "publicationDate": published,
            "products": {s: p for s, p, _ in products}, "terms": {"OnDemand": {s: t for s, _, t in products}}}


def claude_new(model="Claude Test 9.1", prefix="SKUN"):
    rows = []
    for i, (ut, price) in enumerate([
        ("input_tokens_global_standard", "3.0000000000"), ("input_tokens_standard", "3.3000000000"),
        ("output_tokens_global_standard", "15.0000000000"), ("output_tokens_standard", "16.5000000000"),
        ("cache_read_tokens_global_standard", "0.3000000000"), ("cache_read_tokens_standard", "0.3300000000"),
        ("cache_write_tokens_global_standard", "3.7500000000"), ("cache_write_tokens_standard", "4.1250000000"),
        ("cache_write_tokens_1h_global_standard", "6.0000000000"), ("cache_write_tokens_1h_standard", "6.6000000000"),
        ("input_tokens_global_batch", "1.5000000000"),
    ]):
        rows.append(product(f"{prefix}{i:02d}", f"USE1-MP:USE1_{ut}-Units", price, model=model))
    rows.append(product(prefix + "R1", "USE1-MP:USE1_Reserved_1Month_InputTPM_Global-Units", "0.18", unit="1M TPM Hour",
                        model=model))
    return rows


def claude_old(model="Claude Old 8.5", prefix="SKUO"):
    rows = []
    for i, (ut, price) in enumerate([
        ("InputTokenCount_Global", "1.0000000000"), ("InputTokenCount", "1.1000000000"),
        ("OutputTokenCount_Global", "5.0000000000"), ("OutputTokenCount", "5.5000000000"),
        ("CacheReadInputTokenCount_Global", "0.1000000000"), ("CacheReadInputTokenCount", "0.1100000000"),
        ("CacheWriteInputTokenCount_Global", "1.2500000000"), ("CacheWriteInputTokenCount", "1.3750000000"),
        ("CacheWrite1hInputTokenCount_Global", "2.0000000000"), ("CacheWrite1hInputTokenCount", "2.2000000000"),
        ("InputTokenCount_Global_Batch", "0.5000000000"), ("OutputTokenCount_Batch", "2.7500000000"),
    ]):
        rows.append(product(f"{prefix}{i:02d}", f"USE1-MP:USE1_{ut}-Units", price, model=model))
    return rows


def mantle(prefix="SKUM"):
    rows = []
    for i, (cls, route, tier, price) in enumerate([
        ("input-tokens", "-global", "standard", "0.0030000000"), ("input-tokens", "", "standard", "0.0033000000"),
        ("output-tokens", "-global", "standard", "0.0150000000"), ("output-tokens", "", "standard", "0.0165000000"),
        ("cache-read-tokens", "-global", "standard", "0.0003000000"), ("cache-read-tokens", "", "standard", "0.0003300000"),
        ("cache-write-tokens-30m", "-global", "standard", "0.0037500000"),
        ("cache-write-tokens-30m", "", "standard", "0.0041250000"),
        ("input-tokens", "-global", "flex", "0.0015000000"), ("output-tokens", "-global", "flex", "0.0075000000"),
        ("cache-read-tokens", "-global", "flex", "0.0001500000"),
        ("cache-write-tokens-30m", "-global", "flex", "0.0018750000"),
        ("input-tokens", "", "batch", "0.0016500000"),
    ]):
        rows.append(product(f"{prefix}{i:02d}", f"USE1-vendorx.model-z3-mantle-{cls}{route}-{tier}", price,
                            unit="1K tokens", model="Model Z3", provider="Vendor X", service_tier=tier))
    return rows


def long_ctx(prefix="SKUL"):
    rows = []
    for i, (ut, price) in enumerate([
        ("input_tokens_global_standard", "2"), ("input_tokens_long_ctx_global_standard", "4"),
        ("output_tokens_global_standard", "10"), ("output_tokens_long_ctx_global_standard", "15"),
        ("cache_read_tokens_global_standard", "0.2"), ("cache_read_tokens_long_ctx_global_standard", "0.4"),
        ("cache_write_tokens_30m_global_standard", "2.5"), ("cache_write_tokens_30m_long_ctx_global_standard", "5"),
    ]):
        rows.append(product(f"{prefix}{i:02d}", f"USE1-MP:USE1_{ut}-Units", price, model="OpenAI GPT-9 Sol",
                            provider="OpenAI"))
    return rows


def hand(model, route, tier, **rates):
    e = {"model": model, "route": route, "tier": tier, "effective_from": None, "input": "3", "output": "15",
         "cache_read": "0.3", "cache_write": {"5m": "3.75", "1h": "6"}, "long_context_threshold": None,
         "source_url": "https://docs.aws.amazon.com/x", "confidence": "high", "checked_on": "2099-01-01",
         "route_confidence": "high", "rate_id": f"{model}:{route}:{tier}:hand"}
    e.update(rates)
    return e


def catalog(*entries):
    return {"currency": "USD", "per_tokens": 1000000, "checked_on": "2099-01-01", "list_estimate": True,
            "entries": list(entries), "revision": "old-rev"}


def offers(*rows, code="AmazonBedrockFoundationModels", version="20990101000000", published="2099-01-01T00:00:00Z"):
    return [bc.read_offer_data(offer(code, version, published, [r for rs in rows for r in rs]), "us-east-1")]


class GenerateTest(unittest.TestCase):
    def gen(self, cat, offs, models, **kw):
        return bc.generate(cat, offs, models, "2099-01-02", "new-rev", **kw)

    def test_new_style_anthropic_rows_cover_routes_and_durations(self):
        out, report = self.gen(catalog(), offers(claude_new()), ["anthropic.claude-test-9-1"])
        es = out["entries"]
        self.assertEqual([(e["route"], e["tier"]) for e in es],
                         [("global", "standard"), ("us_geo", "standard"), ("commercial_regional", "standard")])
        g, us = es[0], es[1]
        self.assertEqual((g["input"], g["output"], g["cache_read"], g["cache_write"]),
                         ("3", "15", "0.3", {"5m": "3.75", "1h": "6"}))
        self.assertEqual((us["input"], us["cache_write"]), ("3.3", {"5m": "4.125", "1h": "6.6"}))
        self.assertIsNone(g["long_context_threshold"])
        self.assertNotIn("long_multipliers", g)
        self.assertEqual(g["source_url"], FM_URL)
        self.assertEqual(g["source_published"], "2099-01-01T00:00:00Z")
        self.assertEqual(g["rate_id"], "anthropic.claude-test-9-1:global:standard:aws-list-2099-01-01")
        self.assertEqual(g["generated_by"], "tools/bedrock_catalog.py")
        self.assertEqual((out["revision"], out["checked_on"]), ("new-rev", "2099-01-02"))
        self.assertIn("added anthropic.claude-test-9-1:global:standard:aws-list-2099-01-01", report)

    def test_old_style_anthropic_rows(self):
        out, _ = self.gen(catalog(), offers(claude_old()), ["anthropic.claude-old-8-5"])
        g, us = out["entries"][0], out["entries"][1]
        self.assertEqual((g["route"], g["input"], g["output"], g["cache_read"], g["cache_write"]),
                         ("global", "1", "5", "0.1", {"5m": "1.25", "1h": "2"}))
        self.assertEqual((us["route"], us["input"], us["cache_write"]), ("us_geo", "1.1", {"5m": "1.375", "1h": "2.2"}))

    def test_mantle_rows_per_thousand_and_tiers(self):
        out, _ = self.gen(catalog(), offers(mantle()), ["vendorx.model-z3"])
        got = {(e["route"], e["tier"]): (e["input"], e["output"], e["cache_read"], e["cache_write"]) for e in out["entries"]}
        self.assertEqual(got[("global", "standard")], ("3", "15", "0.3", {"30m": "3.75"}))
        self.assertEqual(got[("us_geo", "standard")], ("3.3", "16.5", "0.33", {"30m": "4.125"}))
        self.assertEqual(got[("global", "flex")], ("1.5", "7.5", "0.15", {"30m": "1.875"}))
        self.assertNotIn(("us_geo", "batch"), got)
        self.assertEqual([(e["route"], e["tier"]) for e in out["entries"]],
                         [("global", "standard"), ("global", "flex"), ("us_geo", "standard"),
                          ("commercial_regional", "standard")])

    def test_long_context_needs_a_threshold(self):
        with self.assertRaisesRegex(bc.CatalogError, "--long-threshold openai.gpt-9-sol=TOKENS"):
            self.gen(catalog(), offers(long_ctx()), ["openai.gpt-9-sol"])
        out, _ = self.gen(catalog(), offers(long_ctx()), ["openai.gpt-9-sol"],
                          explicit_thresholds={"openai.gpt-9-sol": 272000})
        e = out["entries"][0]
        self.assertEqual(e["long_context_threshold"], 272000)
        self.assertEqual(e["long_multipliers"], {"input": "2", "output": "1.5", "cache_read": "2", "cache_write": "2"})

    def test_long_context_threshold_from_hand_checked_entry(self):
        h = hand("openai.gpt-9-sol", "us_geo", "standard", long_context_threshold=128000)
        out, _ = self.gen(catalog(h), offers(long_ctx()), ["openai.gpt-9-sol"])
        self.assertEqual(out["entries"][1]["long_context_threshold"], 128000)

    def test_unclassifiable_usage_type_fails_for_requested_model_only(self):
        odd = claude_new() + [product("SKUX", "USE1-MP:USE1_input_tokens_global_turbo_mode-Units", "1")]
        with self.assertRaisesRegex(bc.CatalogError, "cannot classify usage type 'USE1-MP:USE1_input_tokens_global_turbo_mode-Units'"):
            self.gen(catalog(), offers(odd), ["anthropic.claude-test-9-1"])
        out, _ = self.gen(catalog(), offers(odd, claude_old()), ["anthropic.claude-old-8-5"])
        self.assertEqual({e["model"] for e in out["entries"]}, {"anthropic.claude-old-8-5"})

    def test_cache_write_without_duration_is_an_error_outside_anthropic(self):
        rows = long_ctx()[:2] + [product("SKUW", "USE1-MP:USE1_cache_write_tokens_global_standard-Units", "2.5",
                                         model="OpenAI GPT-9 Sol", provider="OpenAI")]
        with self.assertRaisesRegex(bc.CatalogError, "cannot classify"):
            self.gen(catalog(), offers(rows), ["openai.gpt-9-sol"])

    def test_missing_model_and_missing_class_fail(self):
        with self.assertRaisesRegex(bc.CatalogError, "no products"):
            self.gen(catalog(), offers(claude_new()), ["moonshotai.kimi-k9"])
        rows = [r for r in claude_new() if "cache_read" not in r[1]["attributes"]["usagetype"]]
        with self.assertRaisesRegex(bc.CatalogError, "has no cache_read rate"):
            self.gen(catalog(), offers(rows), ["anthropic.claude-test-9-1"])

    def test_two_prices_for_one_rate_fail(self):
        rows = claude_new() + [product("SKUD", "USE1-MP:USE1_input_tokens_global_standard-Units", "3.1")]
        with self.assertRaisesRegex(bc.CatalogError, "two prices"):
            self.gen(catalog(), offers(rows), ["anthropic.claude-test-9-1"])

    def test_inexact_price_fails(self):
        rows = claude_new() + [product("SKUE", "USE1-MP:USE1_cache_write_tokens_30m_global_standard-Units", "0.0000001")]
        with self.assertRaisesRegex(bc.CatalogError, "pico-dollars"):
            self.gen(catalog(), offers(rows), ["anthropic.claude-test-9-1"])

    def test_other_region_products_are_ignored(self):
        rows = claude_new() + [product("SKUZ", "USW2-MP:USW2_input_tokens_global_standard-Units", "9", region="us-west-2")]
        out, _ = self.gen(catalog(), offers(rows), ["anthropic.claude-test-9-1"])
        self.assertEqual(out["entries"][0]["input"], "3")

    def test_hand_checked_wins_and_disagreement_is_reported(self):
        h = hand("anthropic.claude-test-9-1", "global", "standard", input="3.5", cache_write={"5m": "3.75"})
        before = copy.deepcopy(h)
        out, report = self.gen(catalog(h), offers(claude_new()), ["anthropic.claude-test-9-1"])
        self.assertEqual(out["entries"][0], before)
        self.assertEqual([(e["route"], e.get("generated_by")) for e in out["entries"]],
                         [("global", None), ("us_geo", bc.GENERATOR), ("commercial_regional", bc.GENERATOR)])
        self.assertIn("kept hand-checked anthropic.claude-test-9-1 global standard; official entry not added", report)
        self.assertIn("compared 1 hand-checked entries in effect on 2099-01-01 with the offer files: 2 disagreements", report)
        self.assertIn("disagree: anthropic.claude-test-9-1:global:standard:hand input: catalog 3.5 official 3", report)
        self.assertIn("disagree: anthropic.claude-test-9-1:global:standard:hand cache_write 1h: catalog absent official 6", report)

    def test_hand_checked_entries_not_in_effect_are_not_compared(self):
        old = hand("anthropic.claude-test-9-1", "global", "standard", input="9", effective_before="2098-01-01")
        _, report = self.gen(catalog(old), offers(claude_new()), ["anthropic.claude-test-9-1"])
        self.assertFalse([r for r in report if r.startswith("disagree")])

    def test_regeneration_replaces_generated_entries_and_is_deterministic(self):
        h = hand("vendorx.model-z3", "global", "standard", cache_write={"30m": "3.75"})
        first, _ = self.gen(catalog(h), offers(claude_new()), ["anthropic.claude-test-9-1"])
        second, _ = self.gen(first, offers(claude_new()), ["anthropic.claude-test-9-1"])
        self.assertEqual(first, second)
        rows = claude_new()
        random.Random(7).shuffle(rows)
        third, _ = self.gen(catalog(h), offers(rows), ["anthropic.claude-test-9-1"])
        self.assertEqual(json.dumps(first), json.dumps(third))
        dropped, _ = self.gen(first, offers(claude_old()), ["anthropic.claude-old-8-5"])
        self.assertEqual({e["model"] for e in dropped["entries"]}, {"vendorx.model-z3", "anthropic.claude-old-8-5"})
        self.assertEqual(dropped["entries"][0], h)

    def test_models_from_two_offer_files_record_their_own_file(self):
        offs = offers(claude_new()) + offers(mantle(), code="AmazonBedrock", version="20990102000000",
                                             published="2099-01-02T00:00:00Z")
        out, _ = self.gen(catalog(), offs, ["anthropic.claude-test-9-1", "vendorx.model-z3"])
        urls = {e["model"]: e["source_url"] for e in out["entries"]}
        self.assertEqual(urls["anthropic.claude-test-9-1"], FM_URL)
        self.assertIn("/AmazonBedrock/20990102000000/us-east-1/", urls["vendorx.model-z3"])


def billed_file(*rates, thresholds=None):
    return {"about": "synthetic", "region": "us-east-1", "long_context_thresholds": thresholds or {},
            "rates": [{"model": m, "usage_type": ut, "unit": unit, "usd": usd, "observed_from": a, "observed_to": b, "days": 2}
                      for m, ut, unit, usd, a, b in rates]}


def billed(data):
    with tempfile.TemporaryDirectory() as d:
        path = Path(d) / "billed.json"
        path.write_text(json.dumps(data))
        return bc.read_billed(path, "us-east-1")


KIMI = [("vendorq.model-q9", "USE1-vendorq.model-q9-mantle-input-tokens-global-flex", "1K tokens", "0.002", "2099-01-03", "2099-01-05"),
        ("vendorq.model-q9", "USE1-vendorq.model-q9-mantle-output-tokens-global-flex", "1K tokens", "0.01", "2099-01-02", "2099-01-05"),
        ("vendorq.model-q9", "USE1-vendorq.model-q9-mantle-cache-read-tokens-global-flex", "1K tokens", "0.0001", "2099-01-04", "2099-01-04"),
        ("vendorq.model-q9", "USE1-vendorq.model-q9-mantle-input-tokens-global-standard", "1K tokens", "0.004", "2099-01-02", "2099-01-02")]
TERRA = [("openai.gpt-9-sol", "USE1-MP:USE1_" + ut + "-Units", "1M tokens", usd, "2099-01-01", "2099-01-02") for ut, usd in [
    ("input_tokens_global_standard", "2"), ("input_tokens_long_ctx_global_standard", "4"),
    ("output_tokens_global_standard", "10"), ("output_tokens_long_ctx_global_standard", "15"),
    ("cache_read_tokens_global_standard", "0.2"), ("cache_read_tokens_long_ctx_global_standard", "0.4"),
    ("cache_write_tokens_30m_global_standard", "2.5"), ("cache_write_tokens_30m_long_ctx_global_standard", "5")]]


class BilledTest(unittest.TestCase):
    def gen(self, cat, offs, models, b, **kw):
        return bc.generate(cat, offs, models, "2099-01-09", "new-rev", billed=b, **kw)

    def test_billed_rates_become_entries_that_say_so(self):
        out, report = self.gen(catalog(), [], [], billed(billed_file(*KIMI)))
        (e,) = out["entries"]
        self.assertEqual((e["model"], e["route"], e["tier"], e["input"], e["output"], e["cache_read"], e["cache_write"]),
                         ("vendorq.model-q9", "global", "flex", "2", "10", "0.1", {}))
        self.assertEqual((e["source"], e["confidence"], e["observed_from"], e["observed_to"]),
                         ("billed-usage", "billed", "2099-01-02", "2099-01-05"))
        self.assertEqual(e["rate_id"], "vendorq.model-q9:global:flex:billed-2099-01-05")
        self.assertTrue(e["source_url"].startswith("billed-usage:"))
        self.assertNotIn("source_published", e)
        self.assertIn("skipped billed vendorq.model-q9 global standard: no billed output, cache_read rate", report)

    def test_billed_long_context_uses_the_file_threshold(self):
        with self.assertRaisesRegex(bc.CatalogError, "--long-threshold openai.gpt-9-sol=TOKENS"):
            self.gen(catalog(), [], [], billed(billed_file(*TERRA)))
        out, _ = self.gen(catalog(), [], [], billed(billed_file(*TERRA, thresholds={"openai.gpt-9-sol": 272000})))
        e = out["entries"][0]
        self.assertEqual((e["long_context_threshold"], e["long_multipliers"]),
                         (272000, {"input": "2", "output": "1.5", "cache_read": "2", "cache_write": "2"}))

    def test_catalog_entries_win_over_billed_ones_and_disagreements_are_reported(self):
        h = hand("openai.gpt-9-sol", "global", "standard", input="2", cache_write={"30m": "2.5"}, long_context_threshold=272000,
                 long_multipliers={"input": "2", "output": "1.5", "cache_read": "2", "cache_write": "2"}, output="11", cache_read="0.2")
        out, report = self.gen(catalog(h), [], [], billed(billed_file(*TERRA)))
        self.assertEqual(out["entries"], [h])
        self.assertIn("kept openai.gpt-9-sol global standard from the catalog; billed entry not added", report)
        self.assertIn("disagree with billed: openai.gpt-9-sol:global:standard:hand output: catalog 11 official 10", report)
        out, _ = self.gen(catalog(), offers(long_ctx()), ["openai.gpt-9-sol"],
                          billed(billed_file(*TERRA, thresholds={"openai.gpt-9-sol": 272000})))
        self.assertEqual({e["rate_id"].rsplit(":", 1)[1] for e in out["entries"]}, {"aws-list-2099-01-01"})

    def test_billed_entries_are_regenerated(self):
        b = billed(billed_file(*KIMI))
        first, _ = self.gen(catalog(), [], [], b)
        second, _ = self.gen(first, [], [], b)
        self.assertEqual(first, second)
        third, _ = self.gen(first, offers(claude_new()), ["anthropic.claude-test-9-1"], None)
        self.assertFalse([e for e in third["entries"] if e.get("source") == "billed-usage"])

    def test_a_malformed_billed_file_fails(self):
        with self.assertRaisesRegex(bc.CatalogError, "not a billed-rates file"):
            billed({"rates": [{"model": "m"}]})
        with self.assertRaisesRegex(bc.CatalogError, "rates are for eu-west-1"):
            billed({"region": "eu-west-1", "rates": []})


class MainTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.cat = self.dir / "catalog.json"
        self.cat.write_text(json.dumps(catalog(), indent=2) + "\n")
        self.off = self.dir / "offer.json"
        self.off.write_text(json.dumps(offer("AmazonBedrockFoundationModels", "20990101000000",
                                             "2099-01-01T00:00:00Z", claude_new())))

    def tearDown(self):
        self.tmp.cleanup()

    def run_main(self, *args):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = bc.main(list(args))
        return code, out.getvalue(), err.getvalue()

    def main_args(self, *args):
        return self.run_main(*args, "--billed", "")

    def test_write_in_place_and_report_on_stderr(self):
        code, out, err = self.main_args(str(self.off), "--catalog", str(self.cat), "--model", "anthropic.claude-test-9-1",
                                        "--revision", "r2", "--checked-on", "2099-01-02", "--write")
        self.assertEqual((code, out), (0, ""))
        self.assertIn("added anthropic.claude-test-9-1:us_geo:standard:aws-list-2099-01-01", err)
        written = json.loads(self.cat.read_text())
        self.assertEqual((written["revision"], len(written["entries"])), ("r2", 3))
        self.assertTrue(self.cat.read_text().endswith("}\n"))

    def test_stdout_by_default_and_errors_exit_2(self):
        code, out, _ = self.main_args(str(self.off), "--catalog", str(self.cat), "--model", "anthropic.claude-test-9-1")
        self.assertEqual(code, 0)
        self.assertEqual(len(json.loads(out)["entries"]), 3)
        self.assertEqual(json.loads(self.cat.read_text())["entries"], [])
        code, out, err = self.run_main(str(self.off), "--catalog", str(self.cat), "--model", "zai.glm-9")
        self.assertEqual((code, out), (2, ""))
        self.assertIn("zai.glm-9: no products in the offer files", err)
        code, _, err = self.run_main(str(self.off), "--catalog", str(self.cat))
        self.assertEqual(code, 2)
        self.assertIn("--model", err)
        self.off.write_text("{}")
        code, _, err = self.run_main(str(self.off), "--catalog", str(self.cat), "--model", "anthropic.claude-test-9-1")
        self.assertEqual(code, 2)
        self.assertIn("not an AWS price list offer file", err)

    def test_default_billed_file_is_merged(self):
        code, out, err = self.run_main("--catalog", str(self.cat))
        self.assertEqual(code, 0, err)
        self.assertTrue(json.loads(out)["entries"])
        self.assertTrue(all(e["source"] == "billed-usage" for e in json.loads(out)["entries"]))

    def test_fetch_refuses_a_nonempty_directory_without_network(self):
        code, _, err = self.run_main("--fetch", str(self.dir), "--catalog", str(self.cat), "--model", "m")
        self.assertEqual(code, 2)
        self.assertIn("new or empty directory", err)


class CommittedCatalogTest(unittest.TestCase):
    def test_rates_do_not_overlap_and_generated_entries_are_traceable(self):
        cat = json.loads(bc.DEFAULT_CATALOG.read_text())
        spans = {}
        for e in cat["entries"]:
            spans.setdefault((e["model"], e["route"], e["tier"]), []).append(
                (e.get("effective_from") or "", e.get("effective_before") or "9999"))
            if e.get("source") == "billed-usage":
                self.assertEqual((e["source_url"], e["confidence"]), ("billed-usage:tools/bedrock_billed_rates.json", "billed"))
                self.assertTrue(e["rate_id"].endswith(":billed-" + e["observed_to"]), e["rate_id"])
            elif e.get("generated_by"):
                self.assertTrue(e["source_url"].startswith(bc.PRICING_HOST + "/offers/v1.0/aws/"), e["rate_id"])
                self.assertTrue(e["rate_id"].endswith(":aws-list-" + e["source_published"][:10]), e["rate_id"])
        for key, s in spans.items():
            s.sort()
            for (_, end), (start, _) in zip(s, s[1:]):
                self.assertLessEqual(end, start, key)


class ProviderEntriesTest(unittest.TestCase):
    """provider_entries holds rates of providers other than Bedrock; the generator carries it through unchanged."""

    ROW = {"provider": "github-copilot", "model": "gpt-9-sol", "route": "copilot", "tier": "standard",
           "effective_from": "2099-01-01", "input": "2", "output": "10", "cache_read": "0.1",
           "cache_write": {"5m": "2.5"}, "long_context_threshold": None, "rate_id": "gpt-9-sol:copilot:standard:x"}

    def test_regeneration_keeps_provider_entries(self):
        cat = catalog(hand("anthropic.claude-test-9-1", "global", "standard"))
        cat["provider_entries"] = [copy.deepcopy(self.ROW)]
        out, _ = bc.generate(cat, offers(claude_new()), ["anthropic.claude-test-9-1"], "2099-01-02", "new-rev")
        self.assertEqual(out["provider_entries"], [self.ROW])
        out, _ = bc.generate(cat, [], [], "2099-01-02", "new-rev", billed=billed(billed_file(*KIMI)))
        self.assertEqual(out["provider_entries"], [self.ROW])
        self.assertFalse([e for e in out["entries"] if e["route"] == "copilot"])

    def test_committed_provider_entries_stay_apart_from_bedrock(self):
        cat = json.loads(bc.DEFAULT_CATALOG.read_text())
        rows = cat["provider_entries"]
        self.assertTrue(rows)
        self.assertEqual({(e["provider"], e["route"], e["tier"]) for e in rows}, {("github-copilot", "copilot", "standard")})
        self.assertFalse({e["route"] for e in cat["entries"]} & {"copilot"})
        self.assertFalse({e["model"] for e in cat["entries"]} & {e["model"] for e in rows})
        spans = {}
        for e in rows:
            self.assertTrue(
                isinstance(e.get("source_url"), str) and e["source_url"].startswith("https://"),
                e["rate_id"],
            )
            self.assertEqual(len(e["cache_write"]), 1, e["rate_id"])
            spans.setdefault(e["model"], []).append((e.get("effective_from") or "", e.get("effective_before") or "9999"))
        for model, s in spans.items():
            s.sort()
            for (_, end), (start, _) in zip(s, s[1:]):
                self.assertLessEqual(end, start, model)
        self.assertEqual(len({e["rate_id"] for e in rows}), len(rows))


class BilledFileTest(unittest.TestCase):
    def test_the_tracked_billed_file_holds_rates_only(self):
        data = json.loads(bc.DEFAULT_BILLED.read_text())
        self.assertEqual(set(data), {"about", "region", "long_context_thresholds", "rates"})
        for r in data["rates"]:
            self.assertEqual(set(r), {"model", "usage_type", "unit", "usd", "observed_from", "observed_to", "days"}, r)
        bc.read_billed(bc.DEFAULT_BILLED, "us-east-1")


if __name__ == "__main__":
    unittest.main()
