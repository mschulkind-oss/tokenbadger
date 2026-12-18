#!/bin/sh
# Discover live OpenSSL shared libraries (e.g. Nix store / container libssl.so*)
# and statically-linked Node.js binaries (which export SSL_read/SSL_write in
# .dynsym) from running processes under /proc and well-known install locations.
#
# Prints a single comma-separated --binary list starting with the default
# system libssl names, deduplicated by (dev:ino) or canonical path.
#
# Environment:
#   PROC_ROOT      Override /proc for deterministic testing (default: /proc).
#   DISCOVER_HOME  Override $HOME for static node install discovery (default: $HOME).
#   NIX_STORE_DIR  Override /nix/store for static Nix OpenSSL/Node discovery (default: /nix/store).

set -eu

PROC_ROOT="${PROC_ROOT:-/proc}"
DISCOVER_HOME="${DISCOVER_HOME:-${HOME:-}}"
NIX_STORE_DIR="${NIX_STORE_DIR:-/nix/store}"

if command -v python3 >/dev/null 2>&1; then
  exec python3 - "$PROC_ROOT" "$DISCOVER_HOME" "$NIX_STORE_DIR" <<'PY'
import glob
import os
import sys

proc_root, discover_home, nix_store = sys.argv[1], sys.argv[2], sys.argv[3]
out = ["libssl.so.4", "libssl.so.3", "libssl.so.1.1"]
seen_keys: set[str] = set()

SYS_PREFIXES = (
    "/usr/lib/libssl.so.",
    "/usr/lib64/libssl.so.",
    "/lib/libssl.so.",
    "/lib64/libssl.so.",
    "/usr/lib/x86_64-linux-gnu/libssl.so.",
    "/usr/lib/aarch64-linux-gnu/libssl.so.",
)

def add_target(path: str) -> None:
    if not path or path.startswith(SYS_PREFIXES):
        return
    try:
        st = os.stat(path)
    except OSError:
        return
    key = f"{st.st_dev}:{st.st_ino}"
    if key in seen_keys:
        return
    seen_keys.add(key)
    out.append(path)

# 1 & 2. Single-pass scan over /proc/<pid> for mapped libssl.so* and running node exes.
try:
    pids = [e.name for e in os.scandir(proc_root) if e.name.isdigit() and e.is_dir()]
except OSError:
    pids = []

for pid in pids:
    try:
        target = os.path.realpath(os.path.join(proc_root, pid, "exe"))
        if os.path.basename(target) in ("node", "nodejs"):
            add_target(target)
    except OSError:
        pass
    try:
        with open(os.path.join(proc_root, pid, "maps"), "r", encoding="utf-8", errors="ignore") as f:
            for line in f:
                if "/libssl.so" not in line or "(deleted)" in line:
                    continue
                idx = line.find("/")
                if idx >= 0:
                    p = line[idx:].strip()
                    if "/libssl.so" in p:
                        add_target(p)
    except OSError:
        pass

# 3. Boot-time static scan of well-known Node install locations.
if discover_home:
    for pat in (
        ".local/share/yolo-jail/host-floor/node/*/bin/node",
        ".local/share/yolo-jail/mise/installs/node/*/bin/node",
        ".local/share/mise/installs/node/*/bin/node",
        ".nvm/versions/node/*/bin/node",
    ):
        for p in glob.glob(os.path.join(discover_home, pat)):
            if os.path.isfile(p) and os.access(p, os.X_OK):
                add_target(p)

# 4. Fast single-scandir Nix store scan (no multi-glob shell overhead).
if nix_store and os.path.isdir(nix_store):
    try:
        with os.scandir(nix_store) as it:
            for entry in it:
                name = entry.name
                if name.endswith(("-dev", "-debug", "-man", "-doc")):
                    continue
                if "-openssl-" in name:
                    p = os.path.join(entry.path, "lib", "libssl.so.3")
                    if os.path.isfile(p):
                        add_target(p)
                elif "-nodejs-" in name:
                    p = os.path.join(entry.path, "bin", "node")
                    if os.path.isfile(p) and os.access(p, os.X_OK):
                        add_target(p)
    except OSError:
        pass

print(",".join(out))
PY
fi

printf 'libssl.so.4,libssl.so.3,libssl.so.1.1\n'
