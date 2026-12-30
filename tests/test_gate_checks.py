"""Schema and tier/scope checks for tools/gate/checks/*.json."""

import json
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CHECKS_DIR = ROOT / "tools" / "gate" / "checks"

VALID_SCOPES = {"tree", "change"}
VALID_TIERS = {"fast", "heavy"}


class GateChecksTest(unittest.TestCase):
    def test_all_check_schemas_valid(self):
        files = sorted(CHECKS_DIR.glob("*.json"))
        self.assertGreater(len(files), 0, "expected check declarations in tools/gate/checks")
        for path in files:
            with self.subTest(check=path.name):
                data = json.loads(path.read_text(encoding="utf-8"))
                self.assertEqual(data["id"], path.stem)
                self.assertIsInstance(data["label"], str)
                self.assertTrue(data["label"].strip())
                self.assertIsInstance(data["command"], list)
                self.assertGreater(len(data["command"]), 0)
                self.assertTrue(all(isinstance(arg, str) and arg for arg in data["command"]))
                self.assertIn(data["scope"], VALID_SCOPES)
                self.assertIn(data["tier"], VALID_TIERS)
                self.assertIsInstance(data["reads"], list)
                self.assertGreater(len(data["reads"]), 0)
                if data["tier"] == "fast":
                    self.assertIsInstance(data.get("budget_ms"), int)
                    self.assertGreater(data["budget_ms"], 0)
                else:
                    self.assertIsInstance(data.get("timeout_ms"), int)
                    self.assertGreater(data["timeout_ms"], 0)

    def test_staticcheck_is_heavy_tier(self):
        data = json.loads((CHECKS_DIR / "staticcheck.json").read_text(encoding="utf-8"))
        self.assertEqual(data["tier"], "heavy")
        self.assertEqual(data["scope"], "tree")

    def test_go_vet_is_fast_change_scoped(self):
        data = json.loads((CHECKS_DIR / "go-vet.json").read_text(encoding="utf-8"))
        self.assertEqual(data["tier"], "fast")
        self.assertEqual(data["scope"], "change")

    def test_go_vet_command_skips_when_no_go_files_changed(self):
        data = json.loads((CHECKS_DIR / "go-vet.json").read_text(encoding="utf-8"))
        # 4ebfd4b~1..4ebfd4b only touches pack/yeet-tap (no Go files under cmd/internal/web).
        cmd = [*data["command"], "4ebfd4b~1", "4ebfd4b"]
        res = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, check=False)
        self.assertEqual(res.returncode, 0, msg=res.stderr)

    def test_go_checks_include_release_gate(self):
        for name in ("go-test.json", "go-vet.json", "gofmt.json", "staticcheck.json", "go-affected.json"):
            data = json.loads((CHECKS_DIR / name).read_text(encoding="utf-8"))
            self.assertIn("tools/release-gate/", data["reads"], msg=name)
            if name != "go-affected.json":
                joined = " ".join(data["command"])
                self.assertIn("tools/release-gate", joined, msg=name)

    def test_python_check_includes_scripts(self):
        data = json.loads((CHECKS_DIR / "python-test.json").read_text(encoding="utf-8"))
        self.assertIn("scripts/", data["reads"])
        self.assertIn("scripts", " ".join(data["command"]))


if __name__ == "__main__":
    unittest.main()
