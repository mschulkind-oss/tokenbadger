"""Permanent offline tests for the explicitly SYNTHETIC qualification tool."""

import hashlib
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location(
    "synthetic_qualification", ROOT / "tools/synthetic_qualification.py"
)
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)


class SyntheticQualificationTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.parent = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def generate(self, name="case", **options):
        return fixture.generate(
            self.parent / name,
            owned_parent=self.parent,
            seed=17,
            sources=8,
            records=2,
            **options,
        )

    def test_deterministic_bytes_identity_and_exact_oracle(self):
        a = self.generate("a")
        b = self.generate("b")
        self.assertEqual(a["dimensions"], b["dimensions"])
        self.assertEqual(a["sources"], b["sources"])
        for source in a["sources"]:
            self.assertEqual(
                (self.parent / "a/producers" / source["path"]).read_bytes(),
                (self.parent / "b/producers" / source["path"]).read_bytes(),
            )
        rows = fixture.read_rows(self.parent / "a")
        selected = [row for row in rows if row["evidenceRole"] == "selected-response"]
        independent = [
            row for row in rows if row["evidenceRole"] == "independent-operation"
        ]
        self.assertEqual(len(selected), 8)
        self.assertEqual(len(independent), 2)
        self.assertEqual(len({r["identity"] for r in rows}), 10)
        self.assertEqual(a["summary"]["observed"]["events"], 8)
        self.assertEqual(
            a["summary"]["observed"]["tokens"],
            dict(input=16, output=40, cacheRead=0, cacheWrite=0),
        )
        self.assertEqual(
            a["summary"]["independentEvidence"]["tokens"],
            dict(input=6, output=14, cacheRead=0, cacheWrite=0),
        )
        self.assertEqual(a["summary"]["independentEvidence"]["operations"], 2)
        self.assertTrue(a["summary"]["independentEvidence"]["nonAdditive"])
        self.assertTrue(a["summary"]["pricing"]["partial"])
        self.assertGreater(float(a["summary"]["pricing"]["knownCostUSD"]), 0)
        self.assertIsNone(a["summary"]["pricing"]["costUSD"])
        fixture.verify(self.parent / "a")
        oracle = json.loads((self.parent / "a/oracle.json").read_text())
        self.assertEqual(
            set(oracle), {"version", "sources", "rowsFile", "rowsSha256", "summary"}
        )
        self.assertEqual(
            oracle["rowsSha256"],
            hashlib.sha256((self.parent / "a/rows.jsonl").read_bytes()).hexdigest(),
        )
        self.assertEqual(
            rows, sorted(rows, key=lambda r: (r["timestamp"], r["identity"]))
        )

    def test_supported_family_specific_metadata_wire_contract(self):
        manifest = self.generate()
        flags = {
            "CLAUDE_CODE_USE_BEDROCK": "on",
            "CLAUDE_CODE_USE_VERTEX": "unset",
            "CLAUDE_CODE_USE_FOUNDRY": "unset",
            "CLAUDE_CODE_USE_MANTLE": "unset",
            "CLAUDE_CODE_USE_ANTHROPIC_AWS": "unset",
            "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD": "unset",
            "CLAUDE_CODE_USE_GATEWAY": "unset",
            "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST": "unset",
        }
        endpoints = dict.fromkeys(
            (
                "ANTHROPIC_BASE_URL",
                "ANTHROPIC_BEDROCK_BASE_URL",
                "ANTHROPIC_BEDROCK_MANTLE_BASE_URL",
                "ANTHROPIC_AWS_BASE_URL",
                "ANTHROPIC_VERTEX_BASE_URL",
                "ANTHROPIC_FOUNDRY_BASE_URL",
                "AWS_ENDPOINT_URL",
                "AWS_ENDPOINT_URL_BEDROCK_RUNTIME",
                "AWS_ENDPOINT_URL_BEDROCK",
            ),
            "unset",
        )
        accepted = 0
        for source in manifest["sources"]:
            if source["family"] not in ("legacy-v1", "generic-v1"):
                continue
            records = [
                json.loads(line)
                for line in (self.parent / "case/producers" / source["path"])
                .read_bytes()
                .splitlines()
            ]
            self.assertEqual(len(records), source["records"])
            for sequence, record in enumerate(records, 1):
                self.assertEqual(record["captured_at"], "2026-10-08T12:00:00.000Z")
                self.assertEqual(record["flags"], flags)
                self.assertEqual(record["endpoint_overrides"], endpoints)
                self.assertEqual(record["schema_version"], 1)
                self.assertEqual(record["record_type"], "request")
                self.assertEqual(record["sequence"], sequence)
                self.assertRegex(record["writer_id"], r"^[0-9a-f]{32}$")
                self.assertEqual(record["provider"], "amazon-bedrock")
                self.assertEqual(record["provider_evidence"], "native-bedrock-env")
                self.assertIsNone(record["provider_reason"])
                self.assertEqual(record["request_id"], f"unjoined-{sequence:09d}")
                self.assertEqual(record["telemetry_model"], "anthropic.claude-opus-5-5")
                self.assertEqual(record["diagnostics"], [])
                for key in ("requested_model", "route", "tier"):
                    self.assertIsNone(record[key])
                if source["family"] == "generic-v1":
                    self.assertEqual(record["producer"], "claude-code")
                    self.assertEqual(len(record), 18)
                else:
                    self.assertNotIn("producer", record)
                    self.assertEqual(len(record), 17)
                accepted += 1
        self.assertEqual(accepted, 6)
        metadata = manifest["metadataOracle"]
        self.assertEqual(
            metadata["summary"],
            dict(
                schema_version=1,
                records=6,
                joinable_records=6,
                unjoinable_records=0,
                matched_keys=0,
                unmatched_keys=6,
                ambiguous_keys=0,
                conflict_keys=0,
                stale_keys=0,
            ),
        )
        self.assertEqual(len(metadata["sources"]), 3)
        for source in metadata["sources"]:
            first = (
                (self.parent / "case/producers" / source["path"])
                .read_bytes()
                .splitlines()[0]
            )
            self.assertEqual(source["record"], json.loads(first))
            self.assertEqual(source["records"], 2)
        self.assertEqual(metadata["diagnostic"], "claude-metadata-unmatched")
        self.assertEqual(
            metadata["evidenceRole"], "unjoined-provider-intent-not-observed-usage"
        )

    def test_verify_refuses_missing_metadata_admission_expectations(self):
        self.generate()
        output = self.parent / "case"
        path = output / "manifest.json"
        manifest = json.loads(path.read_text())
        del manifest["metadataOracle"]
        path.write_bytes(fixture.encoded(manifest))
        with self.assertRaisesRegex(ValueError, "metadata admission oracle"):
            fixture.verify(output)

    def test_cli_negative_bytes_refused_before_output_creation(self):
        for tier in (None, "100mb"):
            with self.subTest(tier=tier):
                # A missing parent is a safety sentinel: RED cannot allocate a
                # large tier. Byte validation must precede even ownership checks.
                parent = self.parent if tier is None else self.parent / "missing-parent"
                output = parent / "negative"
                command = [
                    sys.executable,
                    str(ROOT / "tools/synthetic_qualification.py"),
                    "generate",
                    "--owned-parent",
                    str(parent),
                    "--output",
                    str(output),
                    "--bytes",
                    "-1",
                    "--sources",
                    "8",
                    "--records",
                    "1",
                ]
                if tier:
                    command += ["--tier", tier]
                result = subprocess.run(command, capture_output=True, text=True)
                self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                self.assertIn("nonnegative byte floor", result.stderr)
                self.assertFalse(output.exists())

    def test_old_invalid_metadata_generator_version_is_not_reusable(self):
        self.assertEqual(fixture.VERSION, 2)
        self.generate()
        output = self.parent / "case"
        marker = output / fixture.MARKER
        old = json.loads(marker.read_text())
        old["version"] = 1
        marker.write_bytes(fixture.encoded(old))
        before = (output / "manifest.json").read_bytes()
        for operation in (fixture.verify, lambda path: fixture.mutate(path, "append")):
            with self.assertRaisesRegex(ValueError, "ownership marker"):
                operation(output)
        self.assertEqual((output / "manifest.json").read_bytes(), before)

    def test_ten_thousand_source_plan_has_unique_supported_dimensions(self):
        specs = [fixture.source_spec(index, 17, 12000) for index in range(10000)]
        self.assertEqual(len({s["path"] for s in specs}), 10000)
        self.assertEqual(len({s["writer"] for s in specs}), 10000)
        self.assertEqual(len({s["session"] for s in specs}), 10000)
        self.assertEqual(sum(s["family"] == "pi" for s in specs), 2500)
        self.assertEqual(sum(s["family"] == "independent-v2" for s in specs), 1250)
        changed = fixture.source_spec(0, 18, 12000)
        self.assertNotEqual(changed["session"], specs[0]["session"])
        self.assertNotEqual(changed["writer"], specs[0]["writer"])

    def test_byte_floor_skew_native_topology_and_tier_sizes(self):
        self.assertEqual(
            fixture.TIERS,
            {"100mb": 100_000_000, "1gb": 1_000_000_000, "10gb": 10_000_000_000},
        )
        even = self.generate("even", byte_floor=50_000, skew=False, directories=12)
        skew = self.generate("skew", byte_floor=50_000, skew=True, directories=12)
        self.assertGreaterEqual(skew["dimensions"]["sourceBytes"], 50_000)
        self.assertGreater(
            max(s["frontier"] for s in skew["sources"]),
            max(s["frontier"] for s in even["sources"]),
        )
        self.assertEqual(skew["dimensions"]["sourceCount"], 8)
        self.assertGreaterEqual(skew["dimensions"]["directoryCount"], 12)
        self.assertEqual(
            skew["nativeRoots"], {"pi": ["native/pi"], "claude": ["native/claude"]}
        )
        self.assertEqual(
            set(skew["dimensions"]["families"]),
            {"pi", "claude", "legacy-v1", "generic-v1", "independent-v2"},
        )
        self.assertTrue(all(s["frontier"] > 0 for s in skew["sources"]))

    def test_mutations_change_semantics_and_restore_original_digest(self):
        initial = self.generate()
        initial_ids = {r["identity"] for r in fixture.read_rows(self.parent / "case")}
        appended = fixture.mutate(self.parent / "case", "append")
        self.assertEqual(appended["summary"]["observed"]["events"], 9)
        self.assertEqual(
            len(
                {r["identity"] for r in fixture.read_rows(self.parent / "case")}
                - initial_ids
            ),
            1,
        )
        rewritten = fixture.mutate(self.parent / "case", "rewrite")
        self.assertEqual(rewritten["summary"]["observed"]["events"], 7)
        self.assertEqual(rewritten["summary"]["observed"]["tokens"]["output"], 50)
        deleted = fixture.mutate(self.parent / "case", "delete")
        self.assertEqual(deleted["dimensions"]["sourceCount"], 7)
        self.assertEqual(deleted["summary"]["observed"]["events"], 6)
        restored = fixture.mutate(self.parent / "case", "restore")
        self.assertEqual(restored["sources"], initial["sources"])
        self.assertEqual(restored["summary"], initial["summary"])
        fixture.verify(self.parent / "case")

    def test_safety_refusals_and_tampered_frontiers(self):
        with self.assertRaises(ValueError):
            fixture.generate(ROOT / "unsafe-generated", owned_parent=self.parent)
        existing = self.parent / "existing"
        existing.mkdir()
        with self.assertRaises(ValueError):
            fixture.generate(existing, owned_parent=self.parent)
        self.generate()
        source = (
            self.parent
            / "case/producers"
            / fixture.read_manifest(self.parent / "case")["sources"][0]["path"]
        )
        source.write_bytes(source.read_bytes() + b"{}\n")
        with self.assertRaises(ValueError):
            fixture.verify(self.parent / "case")
        with self.assertRaises(ValueError):
            fixture.mutate(self.parent / "case", "append")
        link = self.parent / "link"
        link.symlink_to(self.parent / "case", target_is_directory=True)
        with self.assertRaises(ValueError):
            fixture.mutate(link, "delete")
        with self.assertRaises(ValueError):
            fixture.mutate(existing, "delete")
        hardlink_case = self.generate("hardlink")
        linked_source = (
            self.parent / "hardlink/producers" / hardlink_case["sources"][0]["path"]
        )
        os.link(linked_source, self.parent / "outside-hardlink.jsonl")
        with self.assertRaises(ValueError):
            fixture.mutate(self.parent / "hardlink", "append")

    def test_decoys_faults_and_no_ambient_provider_dependencies(self):
        self.generate()
        manifest = fixture.read_manifest(self.parent / "case")
        self.assertTrue(manifest["synthetic"])
        self.assertEqual(
            manifest["historicalCohorts"],
            {"qualificationEvents": 12216, "diagnosticRows": 12250, "recreated": False},
        )
        self.assertTrue((self.parent / "case/decoys/unregistered.jsonl").exists())
        self.assertNotIn(
            "decoys/unregistered.jsonl", {s["path"] for s in manifest["sources"]}
        )
        fault = fixture.mutate(self.parent / "case", "partial-tail")
        self.assertFalse(fault["qualifiable"])
        with self.assertRaises(ValueError):
            fixture.verify(self.parent / "case")
        fixture.mutate(self.parent / "case", "restore")
        fixture.mutate(self.parent / "case", "malformed")
        self.assertFalse(fixture.read_manifest(self.parent / "case")["qualifiable"])
        with self.assertRaises(ValueError):
            fixture.verify(self.parent / "case")
        command = [
            sys.executable,
            str(ROOT / "tools/synthetic_qualification.py"),
            "generate",
            "--owned-parent",
            str(self.parent),
            "--output",
            str(self.parent / "cli"),
            "--sources",
            "8",
            "--records",
            "1",
        ]
        result = subprocess.run(
            command,
            env={
                "PATH": os.environ["PATH"],
                "HOME": "/missing-synthetic-home",
                "PYTHONDONTWRITEBYTECODE": "1",
            },
            capture_output=True,
            text=True,
            check=True,
        )
        self.assertIn("SYNTHETIC", result.stdout)
        self.assertNotIn("timestamp", result.stdout)

    def test_late_non_git_workspace_and_closed_snapshot(self):
        self.generate()
        output = self.parent / "case"
        late = fixture.mutate(output, "late-source")
        self.assertEqual(late["dimensions"]["sourceCount"], 9)
        self.assertEqual(late["summary"]["observed"]["events"], 9)
        late_path = next(
            s["path"] for s in late["sources"] if s["path"].startswith("late/")
        )
        self.assertIn("non-git-workspace/.yolo/", late_path)
        self.assertFalse(
            (output / "producers/late/nested/non-git-workspace/.git").exists()
        )
        fixture.verify(output)
        with self.assertRaises(ValueError):
            fixture.snapshot(output)
        import sqlite3

        (output / "state").mkdir()
        database = sqlite3.connect(output / "state/usage.sqlite")
        database.execute("PRAGMA journal_mode=WAL")
        database.execute("CREATE TABLE synthetic(value INTEGER)")
        database.execute("INSERT INTO synthetic VALUES(17)")
        database.commit()
        database.close()
        receipt = fixture.snapshot(output, daemon_stopped=True)
        self.assertTrue(receipt["closed"])
        self.assertEqual(receipt["sidecars"], [])
        export = output / "export/usage.sqlite"
        self.assertEqual(export.stat().st_mode & 0o777, 0o400)
        reader = sqlite3.connect(export.as_uri() + "?mode=ro", uri=True)
        try:
            self.assertEqual(
                reader.execute("SELECT value FROM synthetic").fetchone()[0], 17
            )
        finally:
            reader.close()
        with self.assertRaises(ValueError):
            fixture.snapshot(output, daemon_stopped=True)

    def test_small_python_serial_oracle_parity(self):
        self.generate()
        sys.path.insert(0, str(ROOT / "engines/bedrock-spend"))
        from core import Collector
        from discovery import Discovery, Source
        from pricing import price_event

        producer = self.parent / "case/producers"

        # The older Python discovery requires Git and treats metadata as Claude
        # transcripts. Feed only the independently registered transcript cohort;
        # non-Git collection discovery is exercised by the real Go consumer.
        def registered():
            current = fixture.read_manifest(self.parent / "case")
            sources = [
                Source(str(producer / s["path"]), s["family"])
                for s in current["sources"]
                if s["family"] in ("pi", "claude")
            ]
            return Discovery(sources, [], [])

        discovery = registered()
        self.assertEqual(len(discovery.sources), 4)
        collector = Collector(self.parent / "serial.sqlite")
        try:
            collector.update(discovery)
            actual = collector.events()
            expected = [
                r
                for r in fixture.read_rows(self.parent / "case")
                if r["evidenceRole"] == "selected-response"
            ]
            self.assertEqual(
                {e["event_id"] for e in actual}, {e["identity"] for e in expected}
            )
            by_id = {r["identity"]: r for r in expected}
            for event in actual:
                row = by_id[event["event_id"]]
                price = price_event(event, mode="best_available")
                self.assertEqual(row["knownCostUSD"], price["known_cost_usd"])
                self.assertEqual(row["reasons"], price["reasons"])
                self.assertEqual(row["tokens"]["input"], event["tokens"]["input"])
                self.assertEqual(row["lineageRoot"], event.get("lineage_root"))
            fixture.mutate(self.parent / "case", "append")
            collector.update(registered())
            self.assertEqual(len(collector.events()), 9)
        finally:
            collector.close()


if __name__ == "__main__":
    unittest.main()
