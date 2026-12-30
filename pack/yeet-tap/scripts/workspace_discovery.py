"""Shared workspace directory discovery for yeet-tap target scanners."""

from __future__ import annotations

import json
from pathlib import Path


def workspace_dirs(home: Path) -> list[Path]:
    """Return registered and conventional workspace directories under home."""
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
