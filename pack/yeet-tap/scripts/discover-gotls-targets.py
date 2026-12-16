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
import os
import re
import shutil
import struct
import subprocess
import sys
from pathlib import Path
from typing import Iterable

PCLNTAB_MAGIC_GO120 = b"\xf1\xff\xff\xff\x00\x00"
R_X86_64_RELATIVE = 8
R_AARCH64_RELATIVE = 1027
PT_LOAD = 1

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


def inspect_binary(path: str) -> str | None:
    elf = ElfInfo(path)
    try:
        pcln_off = find_pclntab_offset(elf)
        if pcln_off is None:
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
            return None

        write_foff = elf.vaddr_to_foff(write_range[0])
        read_foff = elf.vaddr_to_foff(read_range[0])
        ret_vaddrs = find_ret_vaddrs(path, read_range[0], read_range[1])
        if not ret_vaddrs:
            return None
        ret_foffs = [f"0x{elf.vaddr_to_foff(va):x}" for va in ret_vaddrs]
        return f"{path}@0x{write_foff:x}@0x{read_foff:x}@{':'.join(ret_foffs)}"
    finally:
        elf.close()


def default_candidate_paths() -> list[str]:
    seen: set[str] = set()
    candidates: list[str] = []

    def add_path(raw: str) -> None:
        if not raw:
            return
        try:
            real = os.path.realpath(raw)
        except OSError:
            return
        if real in seen or not os.path.isfile(real):
            return
        seen.add(real)
        candidates.append(real)

    for name in ("agy",):
        found = shutil.which(name)
        if found:
            add_path(found)
        local_bin = Path.home() / ".local" / "bin" / name
        if local_bin.exists():
            add_path(str(local_bin))

    proc = Path("/proc")
    if proc.is_dir():
        for entry in proc.iterdir():
            if not entry.name.isdigit():
                continue
            exe = entry / "exe"
            try:
                target = os.readlink(exe)
            except OSError:
                continue
            base = os.path.basename(target)
            if base == "agy":
                add_path(target)

    return candidates


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("binaries", nargs="*", help="ELF binaries to inspect (defaults to agy on PATH / /proc)")
    ap.add_argument("--csv", action="store_true", help="Join discovered specs with commas")
    args = ap.parse_args(argv)

    paths = [os.path.realpath(p) for p in args.binaries] if args.binaries else default_candidate_paths()
    specs: list[str] = []
    for path in paths:
        try:
            spec = inspect_binary(path)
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
