#!/usr/bin/env python3
"""Offline SYNTHETIC producer fixtures; never discovers or opens live histories.

Ordinary responses use the independent Python price oracle. Metadata and v2
expectations are closed-form for this deliberately restricted wire vocabulary.
No production Go parser, selector, reducer or normalizer is invoked here.
"""

import argparse
from collections import Counter
from decimal import Decimal
import hashlib
import json
import os
from pathlib import Path
import sqlite3
import sys

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "engines/bedrock-spend"))
from core import extract
from pricing import load_catalog, money, price_event

VERSION = 2
TIERS = {"100mb": 100_000_000, "1gb": 1_000_000_000, "10gb": 10_000_000_000}
STAMP = "2026-10-08T12:00:00+00:00"
# v1 request metadata admission requires precisely three fractional digits/Z.
METADATA_STAMP = "2026-10-08T12:00:00.000Z"
METADATA_FLAGS = (
    "CLAUDE_CODE_USE_BEDROCK",
    "CLAUDE_CODE_USE_VERTEX",
    "CLAUDE_CODE_USE_FOUNDRY",
    "CLAUDE_CODE_USE_MANTLE",
    "CLAUDE_CODE_USE_ANTHROPIC_AWS",
    "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD",
    "CLAUDE_CODE_USE_GATEWAY",
    "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST",
)
METADATA_ENDPOINTS = (
    "ANTHROPIC_BASE_URL",
    "ANTHROPIC_BEDROCK_BASE_URL",
    "ANTHROPIC_BEDROCK_MANTLE_BASE_URL",
    "ANTHROPIC_AWS_BASE_URL",
    "ANTHROPIC_VERTEX_BASE_URL",
    "ANTHROPIC_FOUNDRY_BASE_URL",
    "AWS_ENDPOINT_URL",
    "AWS_ENDPOINT_URL_BEDROCK_RUNTIME",
    "AWS_ENDPOINT_URL_BEDROCK",
)
MARKER = ".synthetic-qualification-owner.json"
TOKEN_KEYS = ("input", "output", "cacheRead", "cacheWrite")
READABLE_KEYS = (
    "input_tokens",
    "output_tokens",
    "cache_read_input_tokens",
    "cache_creation_input_tokens",
)
FAMILIES = (
    "pi",
    "claude",
    "legacy-v1",
    "generic-v1",
    "independent-v2",
    "pi",
    "claude",
    "generic-v1",
)
CATALOG = load_catalog()


def encoded(value):
    return (
        json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False) + "\n"
    ).encode()


def digest_file(path):
    h = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def unlinked(path):
    path = Path(os.path.abspath(path))
    if Path(path.anchor).joinpath(*path.parts[1:]) != path:
        raise ValueError("invalid absolute path")
    for component in (path, *path.parents):
        if component.is_symlink():
            raise ValueError("symlink paths are not owned output")
    return path


def inside(root, relative):
    relative = Path(relative)
    if (
        relative.is_absolute()
        or not relative.parts
        or any(p in (".", "..") for p in relative.parts)
    ):
        raise ValueError("output path must be a nonempty owned relative path")
    target = unlinked(root / relative)
    if not target.is_relative_to(root):
        raise ValueError("output path escapes ownership")
    if target.exists() and target.is_file() and target.stat().st_nlink != 1:
        raise ValueError("hardlinked files are not exclusively owned output")
    return target


def owned(output):
    output = unlinked(output)
    if output == ROOT or output.is_relative_to(ROOT):
        raise ValueError("generated state must stay outside committed source")
    marker = inside(output, MARKER)
    try:
        owner = json.loads(marker.read_text())
    except (OSError, ValueError) as error:
        raise ValueError(
            "output requires an explicit generator ownership marker"
        ) from error
    if owner != {"version": VERSION, "output": str(output), "synthetic": True}:
        raise ValueError("ownership marker does not match this output")
    return output


def read_manifest(output):
    return json.loads(inside(owned(output), "manifest.json").read_text())


def read_rows(output):
    # Convenience for tiny tests only; generation and verification stream.
    with inside(owned(output), "rows.jsonl").open() as stream:
        return [json.loads(line) for line in stream]


def source_spec(index, seed, directories):
    family = FAMILIES[index % len(FAMILIES)]
    native = index % 8 >= 5
    agent = "pi" if family == "pi" else "claude"
    prefix = (
        f"native/{agent}"
        if native
        else f"workspaces/w-{index % max(1, min(directories, 32)):04d}/.yolo/home/"
        + ("pi/agent/sessions" if agent == "pi" else "claude/projects")
    )
    bucket = f"d-{index % max(1, directories):05d}"
    if family in ("legacy-v1", "generic-v1", "independent-v2"):
        prefix += (
            "/.bedrock-spend/claude-v1"
            if family == "legacy-v1"
            else "/.cloud-usage/"
            + ("claude-v2" if family == "independent-v2" else "claude-v1")
        )
    filename = f"source-{index:05d}.jsonl"
    relative = (
        f"{prefix}/{filename}"
        if family in ("legacy-v1", "generic-v1", "independent-v2")
        else f"{prefix}/{bucket}/{filename}"
    )
    return {
        "index": index,
        "family": family,
        "agent": agent,
        "path": relative,
        "session": f"synthetic-v{VERSION}-{seed}-{index:05d}",
        "writer": hashlib.sha256(
            f"synthetic-v{VERSION}:{seed}:{index}".encode()
        ).hexdigest()[:32],
    }


def metadata_record(spec, sequence):
    # Intentionally unjoined request: receipt counts metadata without inventing
    # a provider transport observation from configuration intent.
    flags = dict.fromkeys(METADATA_FLAGS, "unset")
    flags["CLAUDE_CODE_USE_BEDROCK"] = "on"
    result = dict(
        schema_version=1,
        record_type="request",
        writer_id=spec["writer"],
        sequence=sequence,
        captured_at=METADATA_STAMP,
        session_id=spec["session"],
        request_id=f"unjoined-{sequence:09d}",
        telemetry_model="anthropic.claude-opus-5-5",
        provider="amazon-bedrock",
        provider_evidence="native-bedrock-env",
        provider_reason=None,
        requested_model=None,
        route=None,
        tier=None,
        flags=flags,
        endpoint_overrides=dict.fromkeys(METADATA_ENDPOINTS, "unset"),
        diagnostics=[],
    )
    if spec["family"] == "generic-v1":
        result["producer"] = "claude-code"
    return result


def independent_record(spec, sequence):
    observation = f"{spec['writer']}:{sequence}"
    operation = hashlib.sha256(observation.encode()).hexdigest()[:32]
    counters = dict(
        input_tokens=3,
        output_tokens=7,
        cache_read_input_tokens=0,
        cache_creation_input_tokens=0,
    )
    return dict(
        schema_version=2,
        record_type="inference_observation",
        producer={"name": "claude-code-cloud-usage", "version": "2.0.0"},
        writer_id=spec["writer"],
        sequence=sequence,
        observation_id=observation,
        operation_id=f"local:{operation}",
        operation_id_origin="producer-local",
        source="model.complete",
        phase="result",
        captured_at=STAMP,
        identity={
            "session": {
                "state": "observed",
                "source": "runtime.session.id",
                "value": spec["session"],
            }
        },
        usage=dict(
            state="observed",
            source_schema="claude-mods-ModelUsage",
            aggregation="operation-total",
            mode="cumulative",
            unit="token",
            input_cache_inclusion="excludes-read-and-write",
            normalization="runtime-defaults-omitted-counts-to-zero",
            billing_completeness="unknown",
            counters=counters,
        ),
        usage_details={
            "readable_counters": {
                key: {
                    "state": "observed",
                    "source": f"model.complete.usage.{key}",
                    "value": value,
                }
                for key, value in counters.items()
            }
        },
    )


def transcript_record(spec, sequence, output=5, padding=0):
    entry = f"entry-{sequence:09d}"
    if spec["agent"] == "pi":
        return dict(
            type="message",
            id=entry,
            timestamp=STAMP,
            message=dict(
                role="assistant",
                provider="amazon-bedrock",
                api="bedrock-converse-stream",
                model="global.openai.gpt-6.1-sol",
                usage=dict(input=2, output=output, cacheRead=0, cacheWrite=0),
                content="SYNTHETIC-" + "x" * padding,
            ),
        )
    return dict(
        type="assistant",
        uuid=entry,
        sessionId=spec["session"],
        timestamp=STAMP,
        message=dict(
            role="assistant",
            id=f"synthetic-response-{spec['session']}-{sequence:09d}",
            provider="non-bedrock",
            model="synthetic-unknown-model",
            usage=dict(
                input_tokens=2,
                output_tokens=output,
                cache_read_input_tokens=0,
                cache_creation_input_tokens=0,
            ),
            content="SYNTHETIC-" + "x" * padding,
        ),
    )


def record(spec, sequence, output=5, padding=0):
    if spec["family"] in ("legacy-v1", "generic-v1"):
        return metadata_record(spec, sequence)
    if spec["family"] == "independent-v2":
        return independent_record(spec, sequence)
    return transcript_record(spec, sequence, output, padding)


def header(spec):
    return dict(
        type="session",
        version=3,
        id=spec["session"],
        cwd="/synthetic",
        parentSession="",
    )


def expected_row(spec, sequence, path, output=5):
    if spec["family"] in ("legacy-v1", "generic-v1"):
        return None
    row = dict(
        identity="",
        evidenceRole="selected-response",
        agent=spec["agent"],
        kind="message",
        entryId=f"entry-{sequence:09d}",
        responseId=None,
        requestId=None,
        sourcePath=str(path),
        provider="amazon-bedrock",
        model="global.openai.gpt-6.1-sol",
        timestamp=STAMP,
        tokens=dict(input=2, output=output, cacheRead=0, cacheWrite=0),
        lineageRoot=spec["session"],
        lineageMissing=False,
        priceStatus="",
        knownCostUSD="0",
        costUSD=None,
        currency="USD",
        listEstimate=True,
        reasons=[],
        unpricedTokens=0,
        warnings=[],
    )
    if spec["family"] == "independent-v2":
        row.update(
            identity=f"{spec['writer']}:{sequence}",
            evidenceRole="independent-operation",
            kind="model.complete",
            entryId=None,
            provider=None,
            model=None,
            tokens=dict(input=3, output=7, cacheRead=0, cacheWrite=0),
            lineageRoot=None,
            priceStatus="excluded",
            listEstimate=False,
            reasons=["independent-non-additive"],
            warnings=[
                "independent-non-additive",
                "billing-completeness-unknown",
                "cross-source-correlation-unresolved",
                "runtime-defaults-omitted-counts-to-zero",
            ],
        )
        return row
    event = extract(
        transcript_record(spec, sequence, output), spec["agent"], header(spec)
    )
    price = price_event(event, catalog=CATALOG, mode="best_available")
    row.update(
        priceStatus=price["status"],
        knownCostUSD=price["known_cost_usd"],
        costUSD=price["cost_usd"],
        reasons=price["reasons"],
        unpricedTokens=price["unpriced_tokens"],
        warnings=event["warnings"],
    )
    if spec["agent"] == "pi":
        row["identity"] = f"pi:{spec['session']}:entry-{sequence:09d}"
    else:
        response = f"synthetic-response-{spec['session']}-{sequence:09d}"
        row.update(
            identity=f"claude:{response}",
            responseId=response,
            provider="non-bedrock",
            model="synthetic-unknown-model",
            kind="assistant",
            lineageRoot=None,
        )
    return row


def write_source(output, spec):
    path = inside(output / "producers", spec["path"])
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    with path.open("wb") as stream:
        if spec["agent"] == "pi":
            stream.write(encoded(header(spec)))
        for sequence in range(1, spec["count"] + 1):
            stream.write(
                encoded(record(spec, sequence, spec["output"], spec["padding"]))
            )
    path.chmod(0o600)


def token_dict(values):
    return dict(zip(TOKEN_KEYS, values))


def build_oracle(output, specs, config, *, fault=None):
    # SQLite external sort keeps oracle generation bounded even at 10GB.
    staging = inside(output, "oracle-staging.sqlite")
    if staging.exists():
        raise ValueError("unfinished oracle staging exists; refuse to overwrite it")
    db = sqlite3.connect(staging)
    os.chmod(staging, 0o600)
    db.execute("PRAGMA temp_store=FILE")
    db.execute("PRAGMA cache_size=-2048")
    db.execute(
        "CREATE TABLE rows(identity TEXT PRIMARY KEY, stamp TEXT NOT NULL, row TEXT NOT NULL)"
    )
    selected_tokens = [0, 0, 0, 0]
    independent_count = 0
    selected_count = 0
    known_cost = Decimal(0)
    status_counts = Counter()
    reason_counts = Counter()
    contributions = []
    metadata_sources = []
    sources = []
    try:
        for spec in specs:
            if spec.get("deleted"):
                continue
            path = inside(output / "producers", spec["path"])
            size = path.stat().st_size
            sources.append(
                dict(
                    path=spec["path"],
                    frontier=size,
                    sha256=digest_file(path),
                    family=spec["family"],
                    records=spec["count"],
                )
            )
            metadata_count = 0
            if spec["family"] in ("legacy-v1", "generic-v1"):
                metadata_count = spec["count"]
                metadata_sources.append(
                    dict(
                        path=spec["path"],
                        records=metadata_count,
                        record=metadata_record(spec, 1),
                    )
                )
            contribution = dict(
                path=spec["path"],
                metadataRecords=metadata_count,
                selectedEvents=0,
                independentOperations=0,
                tokens=token_dict([0, 0, 0, 0]),
                independentTokens=token_dict([0, 0, 0, 0]),
                independentNonAdditive=True,
                knownCostUSD="0",
            )
            source_cost = Decimal(0)
            for sequence in range(1, spec["count"] + 1):
                row = expected_row(spec, sequence, path, spec["output"])
                if row is None:
                    continue
                db.execute(
                    "INSERT INTO rows VALUES(?,?,?)",
                    (row["identity"], row["timestamp"], encoded(row).decode().rstrip()),
                )
                if row["evidenceRole"] == "independent-operation":
                    independent_count += 1
                    contribution["independentOperations"] += 1
                    for key in TOKEN_KEYS:
                        contribution["independentTokens"][key] += row["tokens"][key]
                else:
                    selected_count += 1
                    contribution["selectedEvents"] += 1
                    for i, key in enumerate(TOKEN_KEYS):
                        selected_tokens[i] += row["tokens"][key]
                        contribution["tokens"][key] += row["tokens"][key]
                    value = Decimal(row["knownCostUSD"])
                    known_cost += value
                    source_cost += value
                    status_counts[row["priceStatus"]] += 1
                    reason_counts.update(row["reasons"])
                if sequence % 1000 == 0:
                    db.commit()
            contribution["knownCostUSD"] = money(source_cost)
            contributions.append(contribution)
            db.commit()
        rows_path = inside(output, "rows.jsonl")
        with rows_path.open("wb") as stream:
            for (row,) in db.execute("SELECT row FROM rows ORDER BY stamp,identity"):
                stream.write(row.encode() + b"\n")
        rows_path.chmod(0o600)
    finally:
        db.close()
        staging.unlink()
    missing = token_dict([0, 0, 0, 0])
    independent = None
    if independent_count:
        independent = dict(
            nonAdditive=True,
            operations=independent_count,
            tokens=token_dict([3 * independent_count, 7 * independent_count, 0, 0]),
            missing=missing,
            summaryRecords=0,
            diagnosticRecords=0,
            readableCounters={
                key: dict(
                    knownSum=value * independent_count, missing=0, nonAdditive=True
                )
                for key, value in zip(READABLE_KEYS, (3, 7, 0, 0))
            },
            summaryReadableCounters={
                key: dict(knownSum=None, missing=0, nonAdditive=True)
                for key in READABLE_KEYS
            },
            summaryClientCost=dict(
                knownUSD="0", records=0, missing=0, nonAdditive=True
            ),
            summaryObserved=dict(
                events=0, tokens=token_dict([None] * 4), missing=missing, writes={}
            ),
        )
    partial = bool(
        status_counts["excluded"] or status_counts["unpriced"] or independent_count
    )
    summary = dict(
        observed=dict(
            events=selected_count,
            tokens=token_dict(selected_tokens),
            missing=missing,
            writes={},
        ),
        pricing=dict(
            currency="USD",
            listEstimate=True,
            knownCostUSD=money(known_cost),
            costUSD=None if partial else money(known_cost),
            partial=partial,
            pricedEvents=status_counts["priced"],
            unpricedEvents=status_counts["unpriced"],
            excludedEvents=status_counts["excluded"],
            zeroUsageEvents=status_counts["zero-usage"],
            reasons=dict(reason_counts),
        ),
        independentEvidence=independent,
    )
    sources.sort(key=lambda source: source["path"])
    oracle = dict(
        version=1,
        sources=[dict(path=s["path"], frontier=s["frontier"]) for s in sources],
        rowsFile="rows.jsonl",
        rowsSha256=digest_file(rows_path),
        summary=summary,
    )
    inside(output, "oracle.json").write_bytes(encoded(oracle))
    directory_count = sum(
        1 for _, dirs, _ in os.walk(output / "producers", followlinks=False)
    )
    manifest = dict(
        version=VERSION,
        synthetic=True,
        generator="synthetic-qualification",
        seed=config["seed"],
        config=config,
        cutoff=STAMP,
        pricingOracle="independent-python-best-available",
        catalogRevision=CATALOG["revision"],
        qualifiable=fault is None,
        fault=fault,
        sources=sources,
        specs=specs,
        metadataOracle=dict(
            sources=metadata_sources,
            summary=dict(
                schema_version=1,
                records=sum(s["records"] for s in metadata_sources),
                joinable_records=sum(s["records"] for s in metadata_sources),
                unjoinable_records=0,
                matched_keys=0,
                unmatched_keys=sum(s["records"] for s in metadata_sources),
                ambiguous_keys=0,
                conflict_keys=0,
                stale_keys=0,
            ),
            diagnostic="claude-metadata-unmatched",
            evidenceRole="unjoined-provider-intent-not-observed-usage",
        ),
        summary=summary,
        nativeRoots={"pi": ["native/pi"], "claude": ["native/claude"]},
        contributions=contributions,
        historicalCohorts=dict(
            qualificationEvents=12216, diagnosticRows=12250, recreated=False
        ),
        coverage=dict(
            invoiceComplete=False,
            liveActivity=False,
            metadataCorrelation="deliberately-unjoined",
            independentCorrelation="unresolved-non-additive",
            providerAccess="none",
        ),
        dimensions=dict(
            sourceCount=len(sources),
            sourceBytes=sum(s["frontier"] for s in sources),
            directoryCount=directory_count,
            families=sorted({s["family"] for s in sources}),
            selectedEvents=selected_count,
            independentOperations=independent_count,
            metadataRecords=sum(
                s["records"]
                for s in sources
                if s["family"] in ("legacy-v1", "generic-v1")
            ),
        ),
        mutationSemantics="fresh fixed-cutoff oracle; retained deletion keeps stale evidence and needs a separate preservation check",
    )
    inside(output, "manifest.json").write_bytes(encoded(manifest))
    for name in ("oracle.json", "manifest.json"):
        inside(output, name).chmod(0o600)
    return manifest


def generate(
    output,
    *,
    owned_parent,
    seed=1,
    sources=8,
    records=2,
    byte_floor=0,
    skew=True,
    directories=32,
):
    parent = unlinked(owned_parent)
    output = unlinked(output)
    if (
        not parent.is_dir()
        or output.parent != parent
        or output.exists()
        or output.is_relative_to(ROOT)
    ):
        raise ValueError(
            "output must be a new direct child of explicit owned parent outside source"
        )
    if (
        sources < 8
        or records < 1
        or byte_floor < 0
        or directories < 1
        or not 0 <= seed < 2**63
    ):
        raise ValueError(
            "sources >=8, records >=1, directories >=1 and nonnegative byte floor/63-bit seed required"
        )
    output.mkdir(mode=0o700)
    inside(output, MARKER).write_bytes(
        encoded(dict(version=VERSION, output=str(output), synthetic=True))
    )
    inside(output, MARKER).chmod(0o600)
    (output / "producers").mkdir(mode=0o700)
    for agent in ("pi", "claude"):
        inside(output, f"producers/native/{agent}").mkdir(parents=True, mode=0o700)
    for index in range(directories):
        decoy = inside(output, f"producers/decoy-topology/d-{index:05d}/nested")
        decoy.mkdir(parents=True, mode=0o700)
        (decoy / "not-a-session.txt").write_text("SYNTHETIC discovery decoy\n")
    specs = []
    # Allocate desired byte work to supported sources, not padding-only files.
    weights = [sources if skew and index == 0 else 1 for index in range(sources)]
    weight_sum = sum(weights)
    for index in range(sources):
        spec = source_spec(index, seed, directories)
        spec.update(
            count=records, padding=8192 if byte_floor else 0, output=5, deleted=False
        )
        target = (byte_floor * weights[index] + weight_sum - 1) // weight_sum
        record_size = len(encoded(record(spec, 1, padding=spec["padding"])))
        spec["count"] = max(records, (target + record_size - 1) // record_size)
        specs.append(spec)
        write_source(output, spec)
    outside = inside(output, "decoys/unregistered.jsonl")
    outside.parent.mkdir(mode=0o700)
    outside.write_bytes(
        encoded(
            dict(type="assistant", message={"content": "SYNTHETIC unregistered decoy"})
        )
    )
    config = dict(
        seed=seed,
        sources=sources,
        records=records,
        byteFloor=byte_floor,
        skew=skew,
        directories=directories,
    )
    manifest = build_oracle(output, specs, config)
    profile = dict(
        version=1,
        stateDir=str(output / "state"),
        timezone="America/New_York",
        collectionPaths=[str(output / "producers")],
        nativeRoots={
            agent: [str(output / "producers" / path) for path in paths]
            for agent, paths in manifest["nativeRoots"].items()
        },
    )
    inside(output, "profile.json").write_bytes(encoded(profile))
    inside(output, "profile.json").chmod(0o600)
    return manifest


def verify(output, *, allow_fault=False):
    output = owned(output)
    manifest = read_manifest(output)
    if manifest.get("version") != VERSION or not manifest.get("metadataOracle"):
        raise ValueError("generator-v2 metadata admission oracle required")
    if not manifest["qualifiable"] and not allow_fault:
        raise ValueError("fault fixture is intentionally not a qualifying oracle")
    for source in manifest["sources"]:
        path = inside(output / "producers", source["path"])
        if (
            not path.is_file()
            or path.stat().st_size != source["frontier"]
            or digest_file(path) != source["sha256"]
        ):
            raise ValueError(
                "source frontier or digest differs from saved synthetic cutoff"
            )
    oracle = json.loads(inside(output, "oracle.json").read_text())
    if digest_file(inside(output, oracle["rowsFile"])) != oracle["rowsSha256"]:
        raise ValueError("oracle row digest differs from saved synthetic cutoff")
    return manifest


def mutate(output, action):
    output = owned(output)
    manifest = verify(output, allow_fault=action == "restore")
    specs = manifest["specs"]
    target = specs[0]
    path = inside(output / "producers", target["path"])
    fault = None
    if action == "late-source":
        index = len(specs)
        late = source_spec(index, manifest["seed"], manifest["config"]["directories"])
        late.update(
            family="pi",
            agent="pi",
            count=1,
            output=11,
            padding=0,
            deleted=False,
            path=f"late/nested/non-git-workspace/.yolo/home/pi/agent/sessions/late-{index:05d}.jsonl",
        )
        specs.append(late)
        write_source(output, late)
    elif action == "append":
        sequence = target["count"] + 1
        with path.open("ab") as stream:
            stream.write(
                encoded(record(target, sequence, target["output"], target["padding"]))
            )
        target["count"] = sequence
    elif action == "rewrite":
        target.update(count=1, output=20, padding=0)
        write_source(output, target)
    elif action == "delete":
        path.unlink()
        target["deleted"] = True
    elif action == "restore":
        config = manifest["config"]
        baseline = source_spec(0, config["seed"], config["directories"])
        baseline.update(
            count=config["records"],
            padding=8192 if config["byteFloor"] else 0,
            output=5,
            deleted=False,
        )
        weight_sum = config["sources"] * 2 - 1 if config["skew"] else config["sources"]
        weight = config["sources"] if config["skew"] else 1
        allocation = (config["byteFloor"] * weight + weight_sum - 1) // weight_sum
        length = len(encoded(record(baseline, 1, padding=baseline["padding"])))
        baseline["count"] = max(baseline["count"], (allocation + length - 1) // length)
        specs[0] = baseline
        write_source(output, baseline)
    elif action in ("partial-tail", "malformed"):
        with path.open("ab") as stream:
            stream.write(
                b'{"type":"message","id":"synthetic-partial"'
                if action == "partial-tail"
                else b"SYNTHETIC malformed record\n"
            )
        fault = action
    else:
        raise ValueError("unknown mutation action")
    return build_oracle(output, specs, manifest["config"], fault=fault)


def snapshot(output, *, daemon_stopped=False):
    """Closed backup of owned accounting only; never accepts a host DB path."""
    output = owned(output)
    if not daemon_stopped:
        raise ValueError("snapshot requires explicit stopped-daemon acknowledgement")
    source = inside(output, "state/usage.sqlite")
    if not source.is_file():
        raise ValueError("owned accounting database is unavailable")
    destination = inside(output, "export/usage.sqlite")
    if destination.exists():
        raise ValueError("refuse to overwrite an existing exported snapshot")
    destination.parent.mkdir(mode=0o700, exist_ok=True)
    read = sqlite3.connect(source.as_uri() + "?mode=ro", uri=True)
    write = sqlite3.connect(destination)
    destination.chmod(0o600)
    try:
        read.backup(write)
        write.execute("PRAGMA journal_mode=DELETE")
        if write.execute("PRAGMA integrity_check").fetchone()[0] != "ok":
            raise ValueError("exported SQLite snapshot failed integrity check")
    finally:
        write.close()
        read.close()
    for suffix in ("-wal", "-shm", "-journal"):
        if Path(str(destination) + suffix).exists():
            raise ValueError("exported snapshot has unexpected sidecars")
    destination.chmod(0o400)
    receipt = dict(
        synthetic=True,
        database="usage.sqlite",
        sha256=digest_file(destination),
        closed=True,
        sidecars=[],
        producerCutoff=read_manifest(output)["cutoff"],
    )
    inside(output, "export/snapshot.json").write_bytes(encoded(receipt))
    inside(output, "export/snapshot.json").chmod(0o400)
    return receipt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    gen = commands.add_parser(
        "generate", help="create a new owned SYNTHETIC fixture outside source"
    )
    gen.add_argument("--output", type=Path, required=True)
    gen.add_argument("--owned-parent", type=Path, required=True)
    gen.add_argument("--seed", type=int, default=1)
    gen.add_argument("--sources", type=int, default=8)
    gen.add_argument("--records", type=int, default=2)
    gen.add_argument("--bytes", type=int, default=0, dest="byte_floor")
    gen.add_argument("--tier", choices=TIERS)
    gen.add_argument("--directories", type=int, default=32)
    gen.add_argument("--even", action="store_true")
    mutation = commands.add_parser(
        "mutate",
        help="mutate only an owned generated producer and refresh expectations",
    )
    mutation.add_argument("--output", type=Path, required=True)
    mutation.add_argument(
        "action",
        choices=(
            "append",
            "rewrite",
            "delete",
            "restore",
            "late-source",
            "partial-tail",
            "malformed",
        ),
    )
    check = commands.add_parser(
        "verify", help="stream-check saved source cutoffs and row digest"
    )
    check.add_argument("--output", type=Path, required=True)
    export = commands.add_parser(
        "snapshot", help="export a closed owned SQLite backup, never a host database"
    )
    export.add_argument("--output", type=Path, required=True)
    export.add_argument("--daemon-stopped", action="store_true")
    args = parser.parse_args()
    try:
        if args.command == "generate":
            if args.byte_floor < 0:
                raise ValueError("nonnegative byte floor required")
            manifest = generate(
                args.output,
                owned_parent=args.owned_parent,
                seed=args.seed,
                sources=args.sources,
                records=args.records,
                byte_floor=max(args.byte_floor, TIERS.get(args.tier, 0)),
                skew=not args.even,
                directories=args.directories,
            )
        elif args.command == "mutate":
            manifest = mutate(args.output, args.action)
        elif args.command == "snapshot":
            receipt = snapshot(args.output, daemon_stopped=args.daemon_stopped)
            print(json.dumps(dict(label="SYNTHETIC", snapshot=receipt), sort_keys=True))
            return
        else:
            manifest = verify(args.output)
    except (ValueError, OSError, sqlite3.Error) as error:
        parser.exit(2, f"SYNTHETIC fixture refused: {error}\n")
    print(
        json.dumps(
            dict(
                label="SYNTHETIC",
                output=str(args.output),
                qualifiable=manifest["qualifiable"],
                dimensions=manifest["dimensions"],
            ),
            sort_keys=True,
        )
    )


if __name__ == "__main__":
    main()
