#!/usr/bin/env python3
"""Supervise yeet-tap and reload it when new Go crypto/tls (agy) binaries appear."""

from __future__ import annotations

import argparse
import importlib.util
import os
import signal
import subprocess
import sys
import time
from pathlib import Path

DEFAULT_SSL_BINS = "libssl.so.4,libssl.so.3,libssl.so.1.1"
DEFAULT_MAX_TARGETS = 8


def _default_max_targets() -> int:
    raw = os.environ.get("YEET_TAP_MAX_TARGETS", "").strip()
    if raw:
        try:
            val = int(raw)
            if val >= 0:
                return val
        except ValueError:
            pass
    return DEFAULT_MAX_TARGETS


def _run_discover(cmd: list[str], fallback: str = "", label: str = "") -> str:
    try:
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=45)
        if res.returncode == 0:
            out = res.stdout.strip()
            if out:
                return out
        elif label:
            print(
                f"[yeet-tap-supervisor] {label} exited {res.returncode}: {res.stderr.strip()}",
                file=sys.stderr,
                flush=True,
            )
    except subprocess.TimeoutExpired:
        if label:
            print(
                f"[yeet-tap-supervisor] {label} timed out after 45s; using fallback",
                file=sys.stderr,
                flush=True,
            )
    except Exception as exc:
        if label:
            print(
                f"[yeet-tap-supervisor] {label} failed: {exc}; using fallback",
                file=sys.stderr,
                flush=True,
            )
    return fallback


def _load_gotls_module(gotls_script: str):
    try:
        spec = importlib.util.spec_from_file_location("discover_gotls_targets", gotls_script)
        if spec is None or spec.loader is None:
            return None
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod
    except Exception:
        return None


def _discover_inode_paths(
    gotls_script: str,
    mod: object | None,
    *,
    active_only: bool = False,
    max_targets: int | None = None,
) -> dict[str, str]:
    if mod is not None and hasattr(mod, "candidate_inode_paths"):
        try:
            return dict(mod.candidate_inode_paths(active_only=active_only, max_targets=max_targets))
        except TypeError:
            try:
                return dict(mod.candidate_inode_paths())
            except Exception:
                pass
        except Exception:
            pass
    extra: list[str] = []
    if active_only:
        extra.append("--active-only")
    if max_targets is not None:
        extra.extend(["--max-targets", str(max_targets)])
    out = _run_discover([sys.executable, gotls_script, "--list-inode-paths", *extra])
    if out:
        mapping: dict[str, str] = {}
        for line in out.splitlines():
            line = line.strip()
            if not line or "\t" not in line:
                continue
            ino, path = line.split("\t", 1)
            if ino.strip() and path.strip():
                mapping[ino.strip()] = path.strip()
        if mapping:
            return mapping
    if mod is not None and hasattr(mod, "candidate_inodes"):
        try:
            return {f"{dev}:{ino}": "" for dev, ino in mod.candidate_inodes(active_only=active_only, max_targets=max_targets)}
        except TypeError:
            try:
                return {f"{dev}:{ino}": "" for dev, ino in mod.candidate_inodes()}
            except Exception:
                pass
        except Exception:
            pass
    out = _run_discover([sys.executable, gotls_script, "--list-inodes", *extra])
    if not out:
        return {}
    return {line.strip(): "" for line in out.splitlines() if line.strip()}


def _terminate_child(proc: subprocess.Popen[bytes] | subprocess.Popen[str]) -> None:
    if proc.poll() is not None:
        return
    try:
        proc.terminate()
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        try:
            proc.kill()
            proc.wait(timeout=5)
        except Exception:
            pass
    except Exception:
        pass


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--yeet-bin", required=True, help="Path to yeet binary")
    ap.add_argument("--install-dir", required=True, help="yeet-tap install directory")
    ap.add_argument("--poll-seconds", type=float, default=30.0, help="Polling interval for new gotls binaries")
    ap.add_argument("--ssl-discover", default="", help="Override discover-ssl-targets.sh path")
    ap.add_argument("--gotls-discover", default="", help="Override discover-gotls-targets.py path")
    ap.add_argument("--boringssl-discover", default="", help="Override discover-boringssl-targets.py path")
    ap.add_argument("--max-targets", type=int, default=None, help="Maximum attached targets per probe type (0 = unlimited)")
    ap.add_argument("--main-js", default="", help="Override src/main.js path")
    args = ap.parse_args(argv)

    max_targets = _default_max_targets() if args.max_targets is None else max(0, args.max_targets)

    install_dir = Path(args.install_dir)
    ssl_script = args.ssl_discover or str(install_dir / "scripts" / "discover-ssl-targets.sh")
    gotls_script = args.gotls_discover or str(install_dir / "scripts" / "discover-gotls-targets.py")
    boringssl_script = args.boringssl_discover or str(install_dir / "scripts" / "discover-boringssl-targets.py")
    gotls_mod = None if args.gotls_discover else _load_gotls_module(gotls_script)
    boringssl_mod = None if args.boringssl_discover else (_load_gotls_module(boringssl_script) if os.path.exists(boringssl_script) else None)
    main_js = args.main_js or str(install_dir / "src" / "main.js")
    poll_secs = max(0.2, float(args.poll_seconds))

    stop_requested = False

    def _handle_stop(_signum: int, _frame: object) -> None:
        nonlocal stop_requested
        stop_requested = True

    signal.signal(signal.SIGTERM, _handle_stop)
    signal.signal(signal.SIGINT, _handle_stop)

    bins = _run_discover([ssl_script], fallback=DEFAULT_SSL_BINS, label="discover-ssl-targets.sh") if os.path.exists(ssl_script) else DEFAULT_SSL_BINS
    print(f"[yeet-tap-supervisor] ssl targets: {bins}", file=sys.stderr, flush=True)
    initial_map = _discover_inode_paths(gotls_script, gotls_mod, max_targets=max_targets)
    attached_inodes = set(initial_map.keys())
    gotls = _run_discover([sys.executable, gotls_script, "--csv", "--max-targets", str(max_targets)])
    attached_specs = {s.strip() for s in gotls.split(",") if s.strip()} if gotls else set()

    bssl_initial_map = (
        _discover_inode_paths(boringssl_script, boringssl_mod, max_targets=max_targets)
        if os.path.exists(boringssl_script)
        else {}
    )
    bssl_attached_inodes = set(bssl_initial_map.keys())
    boringssl = (
        _run_discover(
            [sys.executable, boringssl_script, "--csv", "--max-targets", str(max_targets)],
            label="discover-boringssl-targets.py",
        )
        if os.path.exists(boringssl_script)
        else ""
    )
    bssl_attached_specs = {s.strip() for s in boringssl.split(",") if s.strip()} if boringssl else set()
    if boringssl:
        print(f"[yeet-tap-supervisor] boringssl targets: {boringssl}", file=sys.stderr, flush=True)

    gotls_cap_warned = False
    bssl_cap_warned = False

    cmd = [args.yeet_bin, "run", "-T", main_js, "--binary", bins]
    if gotls:
        cmd.extend(["--gotls", gotls])
    if boringssl:
        cmd.extend(["--boringssl", boringssl])

    main_proc = subprocess.Popen(cmd)
    companions: list[subprocess.Popen[bytes] | subprocess.Popen[str]] = []
    try:
        while not stop_requested:
            rc = main_proc.poll()
            if rc is not None:
                return rc

            deadline = time.monotonic() + poll_secs
            while not stop_requested and time.monotonic() < deadline:
                rc = main_proc.poll()
                if rc is not None:
                    return rc
                time.sleep(min(0.5, max(0.05, deadline - time.monotonic())))

            if stop_requested:
                break

            companions = [c for c in companions if c.poll() is None]

            current_map = _discover_inode_paths(gotls_script, gotls_mod, active_only=True, max_targets=max_targets)
            new_inodes = set(current_map.keys()) - attached_inodes
            if new_inodes:
                if max_targets > 0:
                    remaining = max_targets - len(attached_inodes)
                    if remaining <= 0:
                        if not gotls_cap_warned:
                            print(
                                f"[yeet-tap-supervisor] warning: gotls target cap ({max_targets}) reached; skipping {len(new_inodes)} new target(s)",
                                file=sys.stderr,
                                flush=True,
                            )
                            gotls_cap_warned = True
                        new_inodes = set()
                    elif len(new_inodes) > remaining:
                        print(
                            f"[yeet-tap-supervisor] warning: truncating {len(new_inodes)} new gotls target(s) to remaining cap {remaining} (max_targets={max_targets})",
                            file=sys.stderr,
                            flush=True,
                        )
                        new_inodes = set(sorted(new_inodes)[:remaining])
                if new_inodes:
                    new_paths = [current_map[ino] for ino in sorted(new_inodes) if current_map.get(ino)]
                    if new_paths:
                        raw_new = _run_discover([sys.executable, gotls_script, "--csv", *new_paths])
                        new_specs = [s.strip() for s in raw_new.split(",") if s.strip() and s.strip() not in attached_specs]
                    else:
                        raw_all = _run_discover([sys.executable, gotls_script, "--csv", "--active-only", "--max-targets", str(max_targets)])
                        new_specs = [s.strip() for s in raw_all.split(",") if s.strip() and s.strip() not in attached_specs]

                    attached_inodes.update(new_inodes)
                    if new_specs:
                        attached_specs.update(new_specs)
                        print(
                            f"[yeet-tap-supervisor] detected {len(new_inodes)} new gotls target inode(s); hot-attaching additive yeet-tap",
                            file=sys.stderr,
                            flush=True,
                        )
                        comp_cmd = [
                            args.yeet_bin,
                            "run",
                            "-T",
                            main_js,
                            "--no-loopback",
                            "--no-ssl",
                            "--gotls",
                            ",".join(new_specs),
                        ]
                        companions.append(subprocess.Popen(comp_cmd))

            if os.path.exists(boringssl_script):
                bssl_current = _discover_inode_paths(boringssl_script, boringssl_mod, active_only=True, max_targets=max_targets)
                bssl_new_inodes = set(bssl_current.keys()) - bssl_attached_inodes
                if bssl_new_inodes:
                    if max_targets > 0:
                        remaining = max_targets - len(bssl_attached_inodes)
                        if remaining <= 0:
                            if not bssl_cap_warned:
                                print(
                                    f"[yeet-tap-supervisor] warning: boringssl target cap ({max_targets}) reached; skipping {len(bssl_new_inodes)} new target(s)",
                                    file=sys.stderr,
                                    flush=True,
                                )
                                bssl_cap_warned = True
                            bssl_new_inodes = set()
                        elif len(bssl_new_inodes) > remaining:
                            print(
                                f"[yeet-tap-supervisor] warning: truncating {len(bssl_new_inodes)} new boringssl target(s) to remaining cap {remaining} (max_targets={max_targets})",
                                file=sys.stderr,
                                flush=True,
                            )
                            bssl_new_inodes = set(sorted(bssl_new_inodes)[:remaining])
                    if bssl_new_inodes:
                        bssl_new_paths = [bssl_current[ino] for ino in sorted(bssl_new_inodes) if bssl_current.get(ino)]
                        raw_bssl = _run_discover(
                            [sys.executable, boringssl_script, "--csv", *bssl_new_paths]
                            if bssl_new_paths
                            else [sys.executable, boringssl_script, "--csv", "--active-only", "--max-targets", str(max_targets)],
                            label="discover-boringssl-targets.py",
                        )
                        new_bssl_specs = [
                            s.strip() for s in raw_bssl.split(",") if s.strip() and s.strip() not in bssl_attached_specs
                        ]
                        bssl_attached_inodes.update(bssl_new_inodes)
                        if new_bssl_specs:
                            bssl_attached_specs.update(new_bssl_specs)
                            print(
                                f"[yeet-tap-supervisor] detected {len(bssl_new_inodes)} new boringssl target inode(s); hot-attaching additive yeet-tap",
                                file=sys.stderr,
                                flush=True,
                            )
                            comp_cmd = [
                                args.yeet_bin,
                                "run",
                                "-T",
                                main_js,
                                "--no-loopback",
                                "--no-ssl",
                                "--boringssl",
                                ",".join(new_bssl_specs),
                            ]
                            companions.append(subprocess.Popen(comp_cmd))
    finally:
        for comp in companions:
            _terminate_child(comp)
        _terminate_child(main_proc)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
