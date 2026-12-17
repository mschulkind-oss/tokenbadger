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


def _run_discover(cmd: list[str], fallback: str = "") -> str:
    try:
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=15)
        if res.returncode == 0:
            out = res.stdout.strip()
            if out:
                return out
    except Exception:
        pass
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


def _discover_inodes(gotls_script: str, mod: object | None) -> set[str]:
    if mod is not None and hasattr(mod, "candidate_inodes"):
        try:
            return {f"{dev}:{ino}" for dev, ino in mod.candidate_inodes()}
        except Exception:
            pass
    out = _run_discover([sys.executable, gotls_script, "--list-inodes"])
    if not out:
        return set()
    return {line.strip() for line in out.splitlines() if line.strip()}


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
    ap.add_argument("--main-js", default="", help="Override src/main.js path")
    args = ap.parse_args(argv)

    install_dir = Path(args.install_dir)
    ssl_script = args.ssl_discover or str(install_dir / "scripts" / "discover-ssl-targets.sh")
    gotls_script = args.gotls_discover or str(install_dir / "scripts" / "discover-gotls-targets.py")
    gotls_mod = None if args.gotls_discover else _load_gotls_module(gotls_script)
    main_js = args.main_js or str(install_dir / "src" / "main.js")
    poll_secs = max(0.2, float(args.poll_seconds))

    stop_requested = False

    def _handle_stop(_signum: int, _frame: object) -> None:
        nonlocal stop_requested
        stop_requested = True

    signal.signal(signal.SIGTERM, _handle_stop)
    signal.signal(signal.SIGINT, _handle_stop)

    while not stop_requested:
        bins = _run_discover([ssl_script], fallback=DEFAULT_SSL_BINS) if os.path.exists(ssl_script) else DEFAULT_SSL_BINS
        attached_inodes = _discover_inodes(gotls_script, gotls_mod)
        gotls = _run_discover([sys.executable, gotls_script, "--csv"])

        cmd = [args.yeet_bin, "run", "-T", main_js, "--binary", bins]
        if gotls:
            cmd.extend(["--gotls", gotls])

        proc = subprocess.Popen(cmd)
        try:
            while not stop_requested:
                rc = proc.poll()
                if rc is not None:
                    return rc

                deadline = time.monotonic() + poll_secs
                while not stop_requested and time.monotonic() < deadline:
                    rc = proc.poll()
                    if rc is not None:
                        return rc
                    time.sleep(min(0.5, max(0.05, deadline - time.monotonic())))

                if stop_requested:
                    break

                current_inodes = _discover_inodes(gotls_script, gotls_mod)
                new_inodes = current_inodes - attached_inodes
                if new_inodes:
                    print(
                        f"[yeet-tap-supervisor] detected {len(new_inodes)} new gotls target inode(s); reloading yeet-tap",
                        file=sys.stderr,
                        flush=True,
                    )
                    _terminate_child(proc)
                    break
        finally:
            if stop_requested:
                _terminate_child(proc)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
