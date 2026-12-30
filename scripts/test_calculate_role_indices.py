#!/usr/bin/env python3
"""Unit tests for calculate-role-indices.py."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("calculate-role-indices.py")
DATA_DIR = Path(__file__).resolve().parent.parent / "data" / "livebench" / "latest"


class CalculateRoleIndicesTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def test_calculate_roles_on_livebench_data(self):
        out_json = self.root / "role-indices.json"
        r = subprocess.run(
            [
                sys.executable,
                str(SCRIPT),
                "--livebench-dir",
                str(DATA_DIR),
                "--out",
                str(out_json),
                "--top",
                "5",
            ],
            capture_output=True,
            text=True,
        )
        self.assertEqual(r.returncode, 0, f"Script failed: {r.stderr}")
        self.assertIn("FOUR ROLE-BASED MODEL INDICES", r.stdout)
        self.assertIn("1. Architect Partner (General Baseline)", r.stdout)
        self.assertIn("2. Autonomous Implementer (Vibe Coding)", r.stdout)
        self.assertIn("3. Agentic Scout (Research & Exploration)", r.stdout)
        self.assertIn("4. Bounded Leaf Worker (Sub-Agent Delegation)", r.stdout)

        # Verify output JSON exists and is valid
        self.assertTrue(out_json.exists())
        with open(out_json, encoding="utf-8") as f:
            data = json.load(f)

        self.assertEqual(data["version"], 1)
        self.assertGreaterEqual(data["total_models"], 50)

        # The source dataset records the resolved snapshot, never the `latest`
        # symlink, so regenerating after a refresh cannot relabel old scores.
        self.assertNotEqual(Path(data["source_dataset"]).name, "latest")
        self.assertEqual(Path(data["source_dataset"]).name, DATA_DIR.resolve().name)

        # Check DeepSeek V4.1 Flash scores against the refreshed 2026-10-18 data.
        ds_matches = [m for m in data["models"] if m["model"] == "deepseek-v4.1-flash"]
        self.assertEqual(len(ds_matches), 1)
        ds = ds_matches[0]
        self.assertAlmostEqual(ds["implementer_adjusted"], 64.2, delta=1.0)
        # The 2026-10-18 rescoring dropped the base Flash row below the 65-point
        # implementer threshold; the dated -1017 entry is the implementer pick.
        self.assertNotIn("autonomous_implementer", ds["recommended_roles"])

        ds_new = next(m for m in data["models"] if m["model"] == "deepseek-v4.1-flash-1017")
        self.assertAlmostEqual(ds_new["implementer_adjusted"], 72.6, delta=1.0)
        self.assertIn("autonomous_implementer", ds_new["recommended_roles"])

        # Flash models must be labeled with their date/version and canonical status
        self.assertEqual(ds.get("version"), "2026-09-10")
        self.assertEqual(ds.get("canonical_status"), "superseded")
        self.assertEqual(ds_new.get("version"), "2026-10-17")
        self.assertEqual(ds_new.get("canonical_status"), "canonical_latest")

        flash_models = [m for m in data["models"] if "flash" in m["model"]]
        self.assertGreaterEqual(len(flash_models), 4)
        for fm in flash_models:
            self.assertIsNotNone(fm.get("version"), f"Model {fm['model']} missing version")
            self.assertIsNotNone(fm.get("release_date"), f"Model {fm['model']} missing release_date")
            self.assertIsNotNone(fm.get("display_name"), f"Model {fm['model']} missing display_name")

        # Muse Spark 1.3: no asserted confabulation penalty in the mechanical
        # score (owner ruling 2026-10-16), and leaf selection is an ordering,
        # not a threshold gate.
        spark_matches = [m for m in data["models"] if m["model"] == "muse-spark-1.3"]
        self.assertEqual(len(spark_matches), 1)
        spark = spark_matches[0]
        self.assertEqual(spark["confabulation_penalty"], 0.0)
        self.assertAlmostEqual(spark["implementer_raw"], 61.9, delta=1.0)
        self.assertAlmostEqual(spark["implementer_adjusted"], spark["implementer_raw"], delta=0.01)
        self.assertNotIn("leaf_worker_qualified", spark)
        self.assertGreaterEqual(spark["leaf_rank"], 1)
        self.assertIsNone(spark["leaf_speed_tok_s"])

        # Empirical Bayes shrinkage and confidence intervals:
        # Check that EB scores and 95% CIs are computed for all models
        for m in data["models"]:
            self.assertIn("architect_ux_eb", m)
            self.assertIn("architect_ux_ci95", m)
            self.assertIn("implementer_eb", m)
            self.assertIn("implementer_ci95", m)
            self.assertIn("leaf_worker_eb", m)
            self.assertIn("leaf_worker_ci95", m)
            ci = m["architect_ux_ci95"]
            self.assertLessEqual(ci[0], m["architect_ux_eb"] + 0.1)
            self.assertGreaterEqual(ci[1], m["architect_ux_eb"] - 0.1)

        # Under EB shrinkage, 0910 does not top UX Architect because its 3-task
        # constraint adherence fluke is shrunk toward its broader suite baseline.
        # claude-fable-5 or claude-fable-5.1 is at the top.
        ux_models = sorted(data["models"], key=lambda x: x["architect_ux_eb"], reverse=True)
        self.assertNotEqual(ux_models[0]["model"], "deepseek-v4.1-flash")
        self.assertIn("fable", ux_models[0]["model"])

    def test_unknown_price_is_not_treated_as_free(self):
        """A model missing from the cost card has an unknown price, not $0.00.

        LiveBench ships table rows without cost rows (beam-1.0 in the 2026-10-18
        snapshot). Reading the missing price as zero would rank it as the
        cheapest leaf candidate, so the calculator must keep the price null and
        order it after a priced model with the same leaf score.
        """
        data_dir = self.root / "livebench"
        data_dir.mkdir()
        scores = {
            "LLM API Integration": 100.0,
            "Memory & Tools": 100.0,
            "Billing & Limits": 100.0,
            "Cloud Infrastructure": 100.0,
        }
        breakdown = {"Coding": {"models": {"priced-model": {"scores": scores},
                                            "unpriced-model": {"scores": scores}}}}
        (data_dir / "breakdown_2026_09_02.json").write_text(json.dumps(breakdown), encoding="utf-8")
        (data_dir / "cost_2026_09_02.csv").write_text(
            "model,input_price_per_million,output_price_per_million\n"
            "priced-model,0.15,0.6\n",
            encoding="utf-8",
        )

        out_json = self.root / "role-indices.json"
        r = subprocess.run(
            [sys.executable, str(SCRIPT), "--livebench-dir", str(data_dir),
             "--out", str(out_json), "--top", "5"],
            capture_output=True,
            text=True,
        )
        self.assertEqual(r.returncode, 0, f"Script failed: {r.stderr}")

        with open(out_json, encoding="utf-8") as f:
            models = {m["model"]: m for m in json.load(f)["models"]}

        priced = models["priced-model"]
        unpriced = models["unpriced-model"]
        self.assertEqual(priced["leaf_worker"], unpriced["leaf_worker"])
        self.assertEqual(priced["leaf_rank"], 1)
        self.assertEqual(unpriced["leaf_rank"], 2)
        self.assertIsNone(unpriced["input_price_per_m"])
        self.assertIsNone(unpriced["output_price_per_m"])
        self.assertIsNone(unpriced["cost_per_1k_output"])
        self.assertIsNone(unpriced["leaf_blended_cost_per_mtok"])
        self.assertEqual(priced["cost_per_1k_output"], 0.0006)

    def test_missing_task_score_falls_back_to_prior_not_zero(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("calc_role_indices", SCRIPT)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)

        breakdown = {
            "Coding": {
                "tasks": [{"name": "TaskA", "tasks": 10}, {"name": "TaskB", "tasks": 10}],
                "models": {
                    "partial-model": {"scores": {"TaskA": 80.0}},
                    "other-model": {"scores": {"TaskA": 60.0, "TaskB": 60.0}},
                },
            }
        }
        model_suites, grand_means = mod.compute_model_suite_scores(breakdown)
        raw_s, shrunk_s, _, eff_n = mod.get_shrunk_task_score(
            breakdown, "Coding", "TaskB", "partial-model", model_suites, grand_means
        )
        self.assertEqual(eff_n, 0)
        self.assertAlmostEqual(raw_s, 80.0)
        self.assertAlmostEqual(shrunk_s, 80.0)


if __name__ == "__main__":
    unittest.main()
