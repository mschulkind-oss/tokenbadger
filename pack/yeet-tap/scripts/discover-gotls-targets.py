#!/usr/bin/env python3
"""Discover Go crypto/tls.(*Conn).Write and Read ELF file offsets for yeet-tap.

Supports both standard Go binaries (with .gopclntab and non-zero textStart)
and stripped PIE C++/Go hybrids such as agy (where textStart in .gopclntab is 0
and moduledata.text is relocated via .rela.dyn inside .go.module).

Output format (one binary per line, or comma-separated with --csv):
  <path>@0x<write_off>@0x<read_entry_off>@0x<read_ret1_off>:0x<read_ret2_off>...
"""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import time
from pathlib import Path

PCLNTAB_MAGIC_GO120 = b"\xf1\xff\xff\xff\x00\x00"
R_X86_64_RELATIVE = 8
R_AARCH64_RELATIVE = 1027
PT_LOAD = 1
DEFAULT_MAX_TARGETS = 8

TARGET_READ = b"crypto/tls.(*Conn).Read"
TARGET_WRITE = b"crypto/tls.(*Conn).Write"

OBJDUMP_LINE_RE = re.compile(r"^\s*([0-9a-fA-F]+):\s+(?:[0-9a-fA-F]{2}\s+)+\s*(retq?|ret)\b")


class ElfInfo:
    def __init__(self, path: str) -> None:
        self.path = path
        self.fp = open(path, "rb")
        ident = self.fp.read(16)
        if len(ident) < 16 or ident[:4] != b"\x7fELF" or ident[4] != 2 or ident[5] != 1:
            raise ValueError(f"{path}: not a little-endian ELF64 binary")

        self.fp.seek(0)
        ehdr = self.fp.read(64)
        (
            _e_ident,
            _e_type,
            self.e_machine,
            _e_version,
            _e_entry,
            e_phoff,
            e_shoff,
            _e_flags,
            _e_ehsize,
            e_phentsize,
            e_phnum,
            e_shentsize,
            e_shnum,
            e_shstrndx,
        ) = struct.unpack("<16sHHIQQQIHHHHHH", ehdr)

        self.pt_loads: list[tuple[int, int, int]] = []
        for i in range(e_phnum):
            self.fp.seek(e_phoff + i * e_phentsize)
            ph = self.fp.read(56)
            p_type, _p_flags, p_offset, p_vaddr, _p_paddr, p_filesz, _p_memsz, _p_align = struct.unpack(
                "<IIQQQQQQ", ph
            )
            if p_type == PT_LOAD and p_filesz > 0:
                self.pt_loads.append((p_vaddr, p_vaddr + p_filesz, p_offset))

        self.sections: dict[str, tuple[int, int, int, int]] = {}
        if e_shoff and e_shnum:
            raw_shdrs = []
            for i in range(e_shnum):
                self.fp.seek(e_shoff + i * e_shentsize)
                sh = self.fp.read(64)
                (
                    sh_name,
                    sh_type,
                    _sh_flags,
                    sh_addr,
                    sh_offset,
                    sh_size,
                    _sh_link,
                    _sh_info,
                    _sh_addralign,
                    sh_entsize,
                ) = struct.unpack("<IIQQQQIIQQ", sh)
                raw_shdrs.append((sh_name, sh_type, sh_addr, sh_offset, sh_size, sh_entsize))

            shstrtab = b""
            if e_shstrndx < len(raw_shdrs):
                _, _, _, str_off, str_sz, _ = raw_shdrs[e_shstrndx]
                self.fp.seek(str_off)
                shstrtab = self.fp.read(str_sz)

            for sh_name, sh_type, sh_addr, sh_offset, sh_size, sh_entsize in raw_shdrs:
                end = shstrtab.find(b"\x00", sh_name)
                name = shstrtab[sh_name:end].decode("utf-8", errors="replace") if end != -1 else ""
                if name:
                    self.sections[name] = (sh_addr, sh_offset, sh_size, sh_entsize)

    def close(self) -> None:
        self.fp.close()

    def vaddr_to_foff(self, vaddr: int) -> int:
        for va_start, va_end, p_offset in self.pt_loads:
            if va_start <= vaddr < va_end:
                return p_offset + (vaddr - va_start)
        raise ValueError(f"{self.path}: vaddr 0x{vaddr:x} not in any PT_LOAD segment")

    def read_at(self, foff: int, size: int) -> bytes:
        self.fp.seek(foff)
        return self.fp.read(size)


def _valid_pcln_header(buf: bytes) -> bool:
    if len(buf) < 72 or buf[:6] != PCLNTAB_MAGIC_GO120:
        return False
    min_lc, ptr_size = buf[6], buf[7]
    if min_lc not in (1, 2, 4) or ptr_size != 8:
        return False
    nfunc = struct.unpack_from("<Q", buf, 8)[0]
    if nfunc < 10 or nfunc > 2_000_000:
        return False
    funcname_off, _cu_off, _filetab_off, _pctab_off, pcln_off = struct.unpack_from("<5Q", buf, 32)
    return 72 <= funcname_off < pcln_off < 256 * 1024 * 1024


def find_pclntab_offset(elf: ElfInfo) -> int | None:
    if ".gopclntab" in elf.sections:
        _, sh_offset, sh_size, _ = elf.sections[".gopclntab"]
        hdr = elf.read_at(sh_offset, min(72, sh_size))
        if _valid_pcln_header(hdr):
            return sh_offset

    # Fallback for stripped C++/Go hybrids where .gopclntab is merged into .lrodata/.rodata
    candidate_sections = [
        elf.sections[name]
        for name in (".lrodata", ".rodata", ".data.rel.ro")
        if name in elf.sections
    ]
    if not candidate_sections:
        candidate_sections = [(va, off, va_end - va, 0) for va, va_end, off in elf.pt_loads]

    chunk_size = 4 * 1024 * 1024
    for _, base_off, total_size, _ in candidate_sections:
        pos = 0
        while pos < total_size:
            to_read = min(chunk_size, total_size - pos)
            data = elf.read_at(base_off + pos, to_read)
            search_from = 0
            while True:
                idx = data.find(PCLNTAB_MAGIC_GO120, search_from)
                if idx == -1:
                    break
                abs_off = base_off + pos + idx
                if _valid_pcln_header(elf.read_at(abs_off, 72)):
                    return abs_off
                search_from = idx + 1
            pos += max(1, to_read - 72)
            if to_read < chunk_size:
                break
    return None


def resolve_text_start(elf: ElfInfo) -> int:
    if ".text" not in elf.sections:
        raise ValueError(f"{elf.path}: textStart is 0 and .text section is missing")

    text_addr, _, text_size, _ = elf.sections[".text"]
    if ".go.module" in elf.sections:
        mod_addr, _, mod_size, _ = elf.sections[".go.module"]
        rel_type_expected = R_AARCH64_RELATIVE if elf.e_machine == 183 else R_X86_64_RELATIVE
        candidates: list[int] = []
        for rela_sec in (".rela.dyn", ".rela"):
            if rela_sec not in elf.sections:
                continue
            _, rela_off, rela_size, rela_entsize = elf.sections[rela_sec]
            entsize = rela_entsize or 24
            rela_data = elf.read_at(rela_off, rela_size)
            for off in range(0, len(rela_data) - entsize + 1, entsize):
                r_offset, r_info, r_addend = struct.unpack_from("<QQq", rela_data, off)
                if (r_info & 0xFFFFFFFF) != rel_type_expected:
                    continue
                if mod_addr <= r_offset < mod_addr + mod_size and text_addr <= r_addend < text_addr + text_size:
                    candidates.append(r_addend)
        if candidates:
            return min(candidates)

    return text_addr


def find_ret_vaddrs(path: str, start_vaddr: int, end_vaddr: int) -> list[int]:
    cmd = [
        "objdump",
        "-d",
        f"--start-address=0x{start_vaddr:x}",
        f"--stop-address=0x{end_vaddr:x}",
        path,
    ]
    res = subprocess.run(cmd, check=True, capture_output=True, text=True)
    rets: list[int] = []
    for line in res.stdout.splitlines():
        m = OBJDUMP_LINE_RE.match(line)
        if m:
            rets.append(int(m.group(1), 16))
    return rets


def _binary_fingerprint(path: str) -> tuple[int, str] | None:
    try:
        st = os.stat(path)
        with open(path, "rb") as fp:
            head = fp.read(65536)
        return (st.st_size, hashlib.sha256(head).hexdigest())
    except OSError:
        return None


def inspect_binary(path: str, cache: dict[tuple[int, str], str | None] | None = None) -> str | None:
    fp_key = _binary_fingerprint(path) if cache is not None else None
    if cache is not None and fp_key is not None and fp_key in cache:
        cached = cache[fp_key]
        return f"{path}@{cached}" if cached else None

    elf = ElfInfo(path)
    try:
        pcln_off = find_pclntab_offset(elf)
        if pcln_off is None:
            if cache is not None and fp_key is not None:
                cache[fp_key] = None
            return None

        hdr = elf.read_at(pcln_off, 72)
        nfunc = struct.unpack_from("<Q", hdr, 8)[0]
        text_start, funcname_off, _cu_off, _filetab_off, _pctab_off, ftab_off = struct.unpack_from(
            "<6Q", hdr, 24
        )
        if text_start == 0:
            text_start = resolve_text_start(elf)

        ftab_bytes = elf.read_at(pcln_off + ftab_off, (nfunc + 1) * 8)
        funcname_base = pcln_off + funcname_off
        funcname_end = pcln_off + _cu_off
        funcnames = elf.read_at(funcname_base, max(0, funcname_end - funcname_base))

        max_func_off = 0
        for i in range(nfunc):
            _, foff = struct.unpack_from("<II", ftab_bytes, i * 8)
            if foff > max_func_off:
                max_func_off = foff
        functab_blob = elf.read_at(pcln_off + ftab_off, max_func_off + 8)

        write_range: tuple[int, int] | None = None
        read_range: tuple[int, int] | None = None

        for i in range(nfunc):
            entry_off, func_off = struct.unpack_from("<II", ftab_bytes, i * 8)
            next_entry_off, _ = struct.unpack_from("<II", ftab_bytes, (i + 1) * 8)
            if func_off + 8 > len(functab_blob):
                continue
            name_off = struct.unpack_from("<i", functab_blob, func_off + 4)[0]
            if name_off < 0 or name_off >= len(funcnames):
                continue
            nul = funcnames.find(b"\x00", name_off)
            if nul == -1:
                continue
            name = funcnames[name_off:nul]
            if name == TARGET_WRITE:
                write_range = (text_start + entry_off, text_start + next_entry_off)
            elif name == TARGET_READ:
                read_range = (text_start + entry_off, text_start + next_entry_off)
            if write_range and read_range:
                break

        if not write_range or not read_range:
            if cache is not None and fp_key is not None:
                cache[fp_key] = None
            return None

        write_foff = elf.vaddr_to_foff(write_range[0])
        read_foff = elf.vaddr_to_foff(read_range[0])
        ret_vaddrs = find_ret_vaddrs(path, read_range[0], read_range[1])
        if not ret_vaddrs:
            if cache is not None and fp_key is not None:
                cache[fp_key] = None
            return None
        ret_foffs = [f"0x{elf.vaddr_to_foff(va):x}" for va in ret_vaddrs]
        suffix = f"0x{write_foff:x}@0x{read_foff:x}@{':'.join(ret_foffs)}"
        if cache is not None and fp_key is not None:
            cache[fp_key] = suffix
        return f"{path}@{suffix}"
    finally:
        elf.close()


def _workspace_dirs(home: Path) -> list[Path]:
    dirs: list[Path] = []
    seen: set[str] = set()

    def add_dir(p: Path) -> None:
        key = str(p)
        if key not in seen and p.is_dir():
            seen.add(key)
            dirs.append(p)

    disc_path = home / ".local" / "state" / "tokenbadger" / "discovery.json"
    if disc_path.is_file():
        try:
            data = json.loads(disc_path.read_text(encoding="utf-8"))
            for root in data.get("Roots") or []:
                ws = root.get("Workspace")
                if ws:
                    add_dir(Path(ws))
            for col in data.get("Collections") or []:
                col_path = Path(col)
                if col_path.is_dir():
                    for child in col_path.iterdir():
                        if child.is_dir():
                            add_dir(child)
        except Exception:
            pass

    for parent in (home / "code", home / "projects"):
        if parent.is_dir():
            try:
                for child in parent.iterdir():
                    if child.is_dir():
                        add_dir(child)
            except OSError:
                pass

    return dirs


def _default_max_targets() -> int:
    for env_key in ("YEET_TAP_MAX_GOTLS_TARGETS", "YEET_TAP_MAX_TARGETS"):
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


def default_candidate_paths(
    max_age_days: float = 1.0,
    *,
    active_only: bool = False,
    max_targets: int | None = None,
) -> list[str]:
    home = Path(os.environ.get("DISCOVER_HOME") or str(Path.home()))
    seen_inodes: set[tuple[int, int]] = set()
    active_proc_inodes: set[tuple[int, int]] = set()
    candidates: list[str] = []
    seen_sizes: set[int] | None = None
    seen_hashes: set[tuple[int, str]] | None = None

    def _ensure_hash_index() -> None:
        nonlocal seen_sizes, seen_hashes
        if seen_sizes is not None and seen_hashes is not None:
            return
        seen_sizes = set()
        seen_hashes = set()
        for existing in candidates:
            try:
                seen_sizes.add(os.stat(existing).st_size)
            except OSError:
                continue

    def _populate_hashes_for_size(size: int) -> None:
        assert seen_hashes is not None
        for existing in candidates:
            try:
                if os.stat(existing).st_size == size:
                    ch = _content_hash(existing)
                    if ch is not None:
                        seen_hashes.add(ch)
            except OSError:
                continue

    def add_path(
        raw: str,
        *,
        resolve_realpath: bool = True,
        is_active: bool = False,
        dedup_content: bool = False,
    ) -> None:
        if not raw:
            return
        try:
            target = os.path.realpath(raw) if resolve_realpath else raw
            st = os.stat(target)
        except OSError:
            return
        if not os.path.isfile(target):
            return
        ino_key = (st.st_dev, st.st_ino)
        if is_active:
            active_proc_inodes.add(ino_key)
        elif _is_old_binary(target) and ino_key not in active_proc_inodes:
            return
        if ino_key in seen_inodes:
            return
        if dedup_content and not is_active:
            _ensure_hash_index()
            assert seen_sizes is not None and seen_hashes is not None
            if st.st_size in seen_sizes:
                _populate_hashes_for_size(st.st_size)
                ch = _content_hash(target)
                if ch is not None and ch in seen_hashes:
                    return
                if ch is not None:
                    seen_hashes.add(ch)
            seen_sizes.add(st.st_size)
        seen_inodes.add(ino_key)
        candidates.append(target)

    now = time.time()
    max_age_secs = max_age_days * 86400.0 if max_age_days > 0 else 0.0
    ws_by_inode: dict[tuple[int, int], str] = {}
    fresh_ws_bins: list[tuple[float, str]] = []
    for ws in _workspace_dirs(home):
        patterns = (
            str(ws / ".yolo" / "setups" / "*" / "home" / "local" / "bin" / "agy"),
            str(ws / ".yolo" / "unified-home" / ".local" / "bin" / "agy"),
            str(ws / ".yolo" / "home" / "local" / "bin" / "agy"),
        )
        old_patterns = (
            str(ws / ".yolo" / "setups" / "*" / "home" / "local" / "bin" / "agy.*.old"),
            str(ws / ".yolo" / "unified-home" / ".local" / "bin" / "agy.*.old"),
            str(ws / ".yolo" / "home" / "local" / "bin" / "agy.*.old"),
        )
        for pattern in patterns:
            for match in glob.glob(pattern):
                try:
                    real = os.path.realpath(match)
                    st = os.stat(real)
                except OSError:
                    continue
                ws_by_inode.setdefault((st.st_dev, st.st_ino), real)
                if not active_only and (max_age_secs <= 0 or (now - st.st_mtime) <= max_age_secs):
                    fresh_ws_bins.append((st.st_mtime, real))
        for pattern in old_patterns:
            for match in glob.glob(pattern):
                try:
                    real = os.path.realpath(match)
                    st = os.stat(real)
                except OSError:
                    continue
                ws_by_inode.setdefault((st.st_dev, st.st_ino), real)

    # Prioritize currently running /proc/<pid>/exe agy processes first (regardless
    # of binary mtime), preferring clean host workspace paths when inodes match.
    proc = Path(os.environ.get("PROC_ROOT") or "/proc")
    if proc.is_dir():
        for entry in proc.iterdir():
            if not entry.name.isdigit():
                continue
            exe = entry / "exe"
            try:
                target = os.readlink(exe)
            except OSError:
                continue
            base = os.path.basename(target).split(" ")[0]
            if base != "agy" and not base.startswith("agy."):
                continue
            if os.path.isfile(target):
                try:
                    st = os.stat(os.path.realpath(target))
                    add_path(ws_by_inode.get((st.st_dev, st.st_ino), target), is_active=True)
                except OSError:
                    add_path(target, is_active=True)
            elif os.path.isfile(str(exe)):
                try:
                    st = os.stat(str(exe))
                    mapped = ws_by_inode.get((st.st_dev, st.st_ino))
                    if mapped:
                        add_path(mapped, is_active=True)
                    else:
                        add_path(str(exe), resolve_realpath=False, is_active=True)
                except OSError:
                    add_path(str(exe), resolve_realpath=False, is_active=True)

    if not active_only:
        for name in ("agy",):
            found = shutil.which(name)
            if found:
                add_path(found, dedup_content=True)
            local_bin = home / ".local" / "bin" / name
            if local_bin.exists():
                add_path(str(local_bin), dedup_content=True)

        # Prefer active /proc/<pid>/exe targets; only scan per-workspace .yolo/
        # copies at cold start when no active agy processes were found.
        if not active_proc_inodes:
            fresh_ws_bins.sort(key=lambda item: item[0], reverse=True)
            for _, match in fresh_ws_bins:
                add_path(match, dedup_content=True)

    cap = _default_max_targets() if max_targets is None else max_targets
    if cap > 0 and len(candidates) > cap:
        print(
            f"[discover-gotls-targets] warning: truncating {len(candidates)} candidate targets to max_targets={cap}",
            file=sys.stderr,
        )
        candidates = candidates[:cap]

    return candidates


def candidate_inode_paths(
    max_age_days: float = 1.0,
    *,
    active_only: bool = False,
    max_targets: int | None = None,
) -> dict[str, str]:
    inode_paths: dict[str, str] = {}
    for path in default_candidate_paths(max_age_days, active_only=active_only, max_targets=max_targets):
        try:
            st = os.stat(path)
            inode_paths[f"{st.st_dev}:{st.st_ino}"] = path
        except OSError:
            continue
    return inode_paths


def candidate_inodes(
    max_age_days: float = 1.0,
    *,
    active_only: bool = False,
    max_targets: int | None = None,
) -> set[tuple[int, int]]:
    inodes: set[tuple[int, int]] = set()
    for path in default_candidate_paths(max_age_days, active_only=active_only, max_targets=max_targets):
        try:
            st = os.stat(path)
            inodes.add((st.st_dev, st.st_ino))
        except OSError:
            continue
    return inodes


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("binaries", nargs="*", help="ELF binaries to inspect (defaults to agy on PATH / /proc / workspaces)")
    ap.add_argument("--csv", action="store_true", help="Join discovered specs with commas")
    ap.add_argument("--max-age-days", type=float, default=1.0, help="Only include workspace binaries modified within N days (0 = unlimited)")
    ap.add_argument("--active-only", action="store_true", help="Only discover active /proc/<pid>/exe targets")
    ap.add_argument("--max-targets", type=int, default=None, help="Maximum candidate targets to return (0 = unlimited)")
    ap.add_argument("--list-candidates", action="store_true", help="Print candidate binary paths without ELF inspection")
    ap.add_argument("--list-inodes", action="store_true", help="Print candidate (dev:ino) pairs without ELF inspection")
    ap.add_argument("--list-inode-paths", action="store_true", help="Print candidate (dev:ino<TAB>path) pairs without ELF inspection")
    args = ap.parse_args(argv)

    if args.binaries:
        paths = [os.path.realpath(p) for p in args.binaries]
        cap = args.max_targets
        if cap is not None and cap > 0 and len(paths) > cap:
            print(
                f"[discover-gotls-targets] warning: truncating {len(paths)} candidate targets to max_targets={cap}",
                file=sys.stderr,
            )
            paths = paths[:cap]
    else:
        paths = default_candidate_paths(
            args.max_age_days,
            active_only=args.active_only,
            max_targets=args.max_targets,
        )
    if args.list_candidates:
        if not paths:
            return 1
        print(",".join(paths) if args.csv else "\n".join(paths))
        return 0

    if args.list_inode_paths:
        rows: list[str] = []
        for path in paths:
            try:
                st = os.stat(path)
                rows.append(f"{st.st_dev}:{st.st_ino}\t{path}")
            except OSError:
                continue
        if not rows:
            return 1
        print("\n".join(rows))
        return 0

    if args.list_inodes:
        pairs: list[str] = []
        for path in paths:
            try:
                st = os.stat(path)
                pairs.append(f"{st.st_dev}:{st.st_ino}")
            except OSError:
                continue
        if not pairs:
            return 1
        print(",".join(pairs) if args.csv else "\n".join(pairs))
        return 0

    cache: dict[tuple[int, str], str | None] = {}
    specs: list[str] = []
    for path in paths:
        try:
            spec = inspect_binary(path, cache=cache)
        except Exception as exc:
            print(f"[discover-gotls-targets] warning: {path}: {exc}", file=sys.stderr)
            continue
        if spec:
            specs.append(spec)

    if not specs:
        return 1
    print(",".join(specs) if args.csv else "\n".join(specs))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
