#!/usr/bin/env python3
"""Discover stripped BoringSSL SSL_write & SSL_read ELF file offsets for yeet-tap.

Targets single-file Bun executables (such as Claude Code at
~/.local/share/claude/versions/*) whose statically linked BoringSSL omits
exported SSL_write/SSL_read symbols but retains the BoringSSL source path
("vendor/boringssl/ssl/ssl_lib.cc") and immutable ERR_put_error reason codes.

Output format (one binary per line, or comma-separated with --csv):
  <path>@0x<write_off>@0x<read_off>
"""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import os
import struct
import sys
from pathlib import Path

PT_LOAD = 1
PF_X = 1
DEFAULT_MAX_TARGETS = 8

# BoringSSL ERR_put_error reason codes in ssl/ssl_lib.cc:
#   SSL_write: ERR_R_SHOULD_NOT_HAVE_BEEN_CALLED (0x42),
#              SSL_R_UNINITIALIZED (0xe2),
#              SSL_R_PROTOCOL_IS_SHUTDOWN (0xd7),
#              SSL_R_BAD_LENGTH (0x6f).
#   SSL_read:  ERR_R_SHOULD_NOT_HAVE_BEEN_CALLED (0x42) + calls ssl_read_impl
#              (neighboring ssl_lib.cc function with 0xe2 + 0xd7) + consumes
#              pending_app_data (sub + add on 0x80/0x88, distinguishing SSL_read
#              from SSL_peek).
SSL_WRITE_REASONS = frozenset({0x42, 0xE2, 0xD7, 0x6F})
SSL_LIB_NEEDLES = (
    b"../../vendor/boringssl/ssl/ssl_lib.cc\x00",
    b"vendor/boringssl/ssl/ssl_lib.cc\x00",
    b"boringssl/ssl/ssl_lib.cc\x00",
)


def _cache_dir() -> Path:
    xdg = os.environ.get("XDG_CACHE_HOME", "").strip()
    base = Path(xdg) if xdg else Path.home() / ".cache"
    return base / "tokenbadger" / "yeet-tap-boringssl"


def _load_cache(path: str, st: os.stat_result) -> tuple[int, int] | None:
    key = hashlib.sha256(os.path.realpath(path).encode("utf-8", errors="surrogateescape")).hexdigest()[:24]
    cpath = _cache_dir() / f"{key}.json"
    try:
        raw = json.loads(cpath.read_text(encoding="utf-8"))
        if raw.get("mtime_ns") == st.st_mtime_ns and raw.get("size") == st.st_size:
            w = raw.get("write_off")
            r = raw.get("read_off")
            if isinstance(w, int) and isinstance(r, int) and w > 0 and r > 0:
                return w, r
    except Exception:
        pass
    return None


def _save_cache(path: str, st: os.stat_result, write_off: int, read_off: int) -> None:
    key = hashlib.sha256(os.path.realpath(path).encode("utf-8", errors="surrogateescape")).hexdigest()[:24]
    cdir = _cache_dir()
    try:
        cdir.mkdir(parents=True, exist_ok=True)
        tmp = cdir / f"{key}.{os.getpid()}.tmp"
        tmp.write_text(
            json.dumps(
                {
                    "path": os.path.realpath(path),
                    "mtime_ns": st.st_mtime_ns,
                    "size": st.st_size,
                    "write_off": write_off,
                    "read_off": read_off,
                }
            ),
            encoding="utf-8",
        )
        os.replace(tmp, cdir / f"{key}.json")
    except Exception:
        pass


def _parse_pt_loads(data: bytes) -> tuple[int, list[tuple[int, int, int, int]]]:
    if len(data) < 64 or data[:4] != b"\x7fELF" or data[4] != 2 or data[5] != 1:
        return 0, []
    e_machine = struct.unpack_from("<H", data, 18)[0]
    e_phoff = struct.unpack_from("<Q", data, 32)[0]
    e_phentsize, e_phnum = struct.unpack_from("<HH", data, 54)
    loads: list[tuple[int, int, int, int]] = []
    for i in range(e_phnum):
        off = e_phoff + i * e_phentsize
        if off + 56 > len(data):
            break
        p_type, p_flags, p_offset, p_vaddr, _p_paddr, p_filesz, _p_memsz = struct.unpack_from(
            "<IIQQQQQ", data, off
        )
        if p_type == PT_LOAD and p_filesz > 0:
            loads.append((p_offset, p_offset + p_filesz, p_vaddr, p_flags))
    return e_machine, loads


def _off_to_vaddr(loads: list[tuple[int, int, int, int]], foff: int) -> int | None:
    for a, b, v, _ in loads:
        if a <= foff < b:
            return v + (foff - a)
    return None


def _vaddr_to_off(loads: list[tuple[int, int, int, int]], vaddr: int) -> int | None:
    for a, b, v, _ in loads:
        size = b - a
        if v <= vaddr < v + size:
            return a + (vaddr - v)
    return None


def _find_func_start(seg: bytes, ref_idx: int, max_back: int = 1024) -> int | None:
    """Walk backward from ref_idx to an aligned x86-64 function prologue."""
    lo = max(0, ref_idx - max_back)
    # Prefer `cc`/`90` padding immediately preceding `55 48 89 e5` (push rbp; mov rsp, rbp)
    # or `f3 0f 1e fa 55 48 89 e5` (endbr64; push rbp; mov rsp, rbp).
    cur = ref_idx
    while cur >= lo:
        pos = seg.rfind(b"\x55\x48\x89\xe5", lo, cur)
        if pos < 0:
            break
        start = pos
        if start >= 4 and seg[start - 4 : start] == b"\xf3\x0f\x1e\xfa":
            start -= 4
        if start == 0 or seg[start - 1] in (0xCC, 0x90, 0xC3):
            return start
        cur = pos
    return None


def _extract_err_reason(seg: bytes, ref_idx: int) -> int | None:
    """Extract ERR_put_error's 3rd arg (`mov $reason, %edx` = `ba <u32>`) after the filename mov/lea."""
    # Skip past the 5-byte `mov imm32` or 7-byte `lea [rip+disp32]` instruction itself
    # so we never match a `0xba` byte embedded inside the string address operand.
    start = ref_idx + (7 if seg[ref_idx] in (0x48, 0x4C) else 5)
    window = seg[start : min(len(seg), start + 32)]
    i = 0
    while True:
        j = window.find(b"\xba", i)
        if j < 0 or j + 5 > len(window):
            break
        i = j + 1
        val = struct.unpack_from("<I", window, j + 1)[0]
        if 0x20 <= val <= 0x3FF:
            return val
    return None


def _find_direct_calls(seg: bytes, func_start: int, func_end: int, seg_vaddr: int) -> list[int]:
    targets: list[int] = []
    i = func_start
    while i < func_end - 5:
        if seg[i] == 0xE8:
            disp = struct.unpack_from("<i", seg, i + 1)[0]
            targets.append(seg_vaddr + i + 5 + disp)
        i += 1
    return targets


def discover_binary_offsets(path: str) -> tuple[int, int] | None:
    """Return (ssl_write_file_off, ssl_read_file_off) for a BoringSSL ELF64 x86-64 binary."""
    try:
        st = os.stat(path)
    except OSError:
        return None
    if not os.path.isfile(path) or st.st_size < 1_000_000:
        return None

    cached = _load_cache(path, st)
    if cached is not None:
        return cached

    try:
        with open(path, "rb") as fp:
            data = fp.read()
    except OSError:
        return None

    e_machine, loads = _parse_pt_loads(data)
    if e_machine != 62 or not loads:  # EM_X86_64 = 62
        return None

    str_pos = -1
    for needle in SSL_LIB_NEEDLES:
        str_pos = data.find(needle)
        if str_pos >= 0:
            break
    if str_pos < 0:
        return None

    str_vaddr = _off_to_vaddr(loads, str_pos)
    if str_vaddr is None:
        return None

    imm32 = struct.pack("<I", str_vaddr) if str_vaddr < 0x100000000 else None

    for seg_off, seg_end, seg_vaddr, flags in loads:
        if not (flags & PF_X):
            continue
        seg = data[seg_off:seg_end]
        refs: list[int] = []

        # 1. Non-PIE `mov r32, imm32` (0xb8..0xbf + imm32) — used by Bun x86-64.
        if imm32 is not None:
            idx = 0
            while True:
                i = seg.find(imm32, idx)
                if i < 0:
                    break
                idx = i + 1
                if i >= 1 and 0xB8 <= seg[i - 1] <= 0xBF:
                    refs.append(i - 1)

        # 2. PIE `lea reg, [rip + disp32]` (48/4c 8d modrm disp32).
        if not refs:
            idx = 0
            while True:
                i = seg.find(b"\x8d", idx)
                if i < 0:
                    break
                idx = i + 1
                if i >= 1 and seg[i - 1] in (0x48, 0x4C) and i + 6 <= len(seg):
                    if (seg[i + 1] & 0xC7) == 0x05:
                        disp = struct.unpack_from("<i", seg, i + 2)[0]
                        if seg_vaddr + i + 6 + disp == str_vaddr:
                            refs.append(i - 1)

        if not refs:
            continue

        by_func: dict[int, set[int]] = {}
        for ref in refs:
            fstart = _find_func_start(seg, ref)
            if fstart is None:
                continue
            reason = _extract_err_reason(seg, ref)
            reasons = by_func.setdefault(fstart, set())
            if reason is not None:
                reasons.add(reason)

        write_starts = [fs for fs, rs in by_func.items() if SSL_WRITE_REASONS.issubset(rs)]
        if len(write_starts) != 1:
            continue
        write_start = write_starts[0]

        # Identify ssl_read_impl (has 0xe2 + 0xd7, is not SSL_write) and SSL_read
        # (has 0x42, calls ssl_read_impl, and advances pending_app_data with `add`/`sub`).
        read_impl_vaddrs = {
            seg_vaddr + fs
            for fs, rs in by_func.items()
            if fs != write_start and {0xE2, 0xD7}.issubset(rs)
        }

        read_candidates: list[int] = []
        for fs, rs in by_func.items():
            if fs == write_start or 0x42 not in rs:
                continue
            fend = min(len(seg), fs + 384)
            # Trim at int3 padding marking end of function
            pad = seg.find(b"\xcc\xcc\xcc", fs + 16, fend)
            if pad > 0:
                fend = pad
            calls = _find_direct_calls(seg, fs, fend, seg_vaddr)
            if not any(c in read_impl_vaddrs for c in calls):
                continue
            body = seg[fs:fend]
            # SSL_read consumes pending_app_data (updates both data pointer + remaining len);
            # SSL_peek only copies without subtracting remaining len (`48 29` = sub r64, r64).
            if b"\x48\x29" in body and b"\x48\x01" in body:
                read_candidates.append(fs)

        if len(read_candidates) != 1:
            continue
        read_start = read_candidates[0]

        write_off = _vaddr_to_off(loads, seg_vaddr + write_start)
        read_off = _vaddr_to_off(loads, seg_vaddr + read_start)
        if write_off is not None and read_off is not None:
            _save_cache(path, st, write_off, read_off)
            return write_off, read_off

    return None


def _default_max_targets() -> int:
    for env_key in ("YEET_TAP_MAX_BORINGSSL_TARGETS", "YEET_TAP_MAX_TARGETS"):
        raw = os.environ.get(env_key, "").strip()
        if raw:
            try:
                val = int(raw)
                if val >= 0:
                    return val
            except ValueError:
                pass
    return DEFAULT_MAX_TARGETS


def _is_old_binary(path: str) -> bool:
    base = os.path.basename(path).split(" ")[0]
    return base.endswith(".old")


def _content_hash(path: str) -> tuple[int, str] | None:
    try:
        st = os.stat(path)
        with open(path, "rb") as fp:
            digest = hashlib.file_digest(fp, "sha256").hexdigest()
        return (st.st_size, digest)
    except OSError:
        return None


def _default_candidate_paths(*, active_only: bool = False) -> tuple[list[str], list[str]]:
    home = os.environ.get("DISCOVER_HOME") or str(Path.home())
    proc_root = os.environ.get("PROC_ROOT") or "/proc"
    active_out: list[str] = []
    cold_out: list[str] = []

    # 1. Running /proc/<pid>/exe first so live Claude Code processes attach immediately.
    try:
        for entry in os.scandir(proc_root):
            if not entry.name.isdigit():
                continue
            exe_link = os.path.join(entry.path, "exe")
            try:
                target = os.readlink(exe_link)
            except OSError:
                continue
            if target.endswith(" (deleted)"):
                continue
            base = os.path.basename(target)
            if "/claude/versions/" in target or base == "claude" or base.startswith("claude."):
                active_out.append(target)
    except OSError:
        pass

    if active_only or active_out:
        return active_out, cold_out

    # 2. Cold boot-time scan (only when no active /proc/<pid>/exe targets exist):
    #    keep only the newest non-.old version per `claude/versions/` directory.
    from workspace_discovery import workspace_dirs

    dir_patterns = [f"{home}/.local/share/claude/versions"]
    for ws in workspace_dirs(Path(home)):
        dir_patterns.extend([
            str(ws / ".yolo" / "setups" / "*" / "home" / "local" / "share" / "claude" / "versions"),
            str(ws / ".yolo" / "unified-home" / ".local" / "share" / "claude" / "versions"),
            str(ws / ".yolo" / "home" / "local" / "share" / "claude" / "versions"),
        ])
    for dpat in dir_patterns:
        for vdir in sorted(glob.glob(dpat)):
            if not os.path.isdir(vdir):
                continue
            best_path = ""
            best_mtime = -1.0
            try:
                with os.scandir(vdir) as it:
                    for e in it:
                        if not e.is_file() or e.name.endswith(".old"):
                            continue
                        try:
                            st = e.stat()
                        except OSError:
                            continue
                        if st.st_size >= 1_000_000 and st.st_mtime >= best_mtime:
                            best_mtime = st.st_mtime
                            best_path = e.path
            except OSError:
                continue
            if best_path:
                cold_out.append(best_path)
    return active_out, cold_out


def candidate_inode_paths(
    explicit: list[str] | None = None,
    *,
    active_only: bool = False,
    max_targets: int | None = None,
) -> dict[str, str]:
    seen: dict[str, str] = {}
    seen_sizes: set[int] = set()
    seen_hashes: set[tuple[int, str]] = set()

    def _add(p: str, *, is_active: bool, dedup_content: bool) -> None:
        try:
            real = os.path.realpath(p)
            st = os.stat(real)
        except OSError:
            return
        if not os.path.isfile(real) or st.st_size < 1_000_000:
            return
        if not is_active and _is_old_binary(real):
            return
        key = f"{st.st_dev}:{st.st_ino}"
        if key in seen:
            return
        if dedup_content and not is_active:
            if st.st_size in seen_sizes:
                for existing in seen.values():
                    try:
                        if os.stat(existing).st_size == st.st_size:
                            ch = _content_hash(existing)
                            if ch is not None:
                                seen_hashes.add(ch)
                    except OSError:
                        continue
                ch = _content_hash(real)
                if ch is not None and ch in seen_hashes:
                    return
                if ch is not None:
                    seen_hashes.add(ch)
            seen_sizes.add(st.st_size)
        seen[key] = real

    if explicit:
        for p in explicit:
            _add(p, is_active=True, dedup_content=False)
    else:
        active_paths, cold_paths = _default_candidate_paths(active_only=active_only)
        for p in active_paths:
            _add(p, is_active=True, dedup_content=False)
        for p in cold_paths:
            _add(p, is_active=False, dedup_content=True)

    cap = _default_max_targets() if max_targets is None else max_targets
    if cap > 0 and len(seen) > cap:
        print(
            f"[discover-boringssl-targets] warning: truncating {len(seen)} candidate targets to max_targets={cap}",
            file=sys.stderr,
        )
        seen = dict(list(seen.items())[:cap])
    return seen


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--csv", action="store_true", help="Emit comma-separated specs on one line")
    ap.add_argument("--active-only", action="store_true", help="Only discover active /proc/<pid>/exe targets")
    ap.add_argument("--max-targets", type=int, default=None, help="Maximum candidate targets to return (0 = unlimited)")
    ap.add_argument("--list-inode-paths", action="store_true", help="List dev:ino<TAB>path for candidates")
    ap.add_argument("--list-candidates", action="store_true", help="List candidate binary paths without ELF inspection")
    ap.add_argument("paths", nargs="*", help="Explicit binary paths to inspect")
    args = ap.parse_args(argv)

    ino_map = candidate_inode_paths(
        args.paths or None,
        active_only=args.active_only,
        max_targets=args.max_targets,
    )
    if args.list_candidates:
        paths = list(ino_map.values())
        if args.csv:
            if paths:
                print(",".join(paths))
        else:
            for p in paths:
                print(p)
        return 0
    if args.list_inode_paths:
        for ino, p in sorted(ino_map.items()):
            print(f"{ino}\t{p}")
        return 0

    specs: list[str] = []
    for _ino, p in ino_map.items():
        res = discover_binary_offsets(p)
        if res is not None:
            w_off, r_off = res
            specs.append(f"{p}@0x{w_off:x}@0x{r_off:x}")

    if args.csv:
        if specs:
            print(",".join(specs))
    else:
        for s in specs:
            print(s)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
