"""Atomic file writes with Windows file-lock retry and backup helpers."""
from __future__ import annotations

import os
import pathlib
import tempfile
import time

from .report import say

_RETRIES = 3
_RETRY_SLEEP = 0.15


def atomic_replace(path: pathlib.Path, data: bytes) -> None:
    """Write bytes to a sibling temp file and atomically swap into `path`."""
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(dir=str(path.parent), prefix=f".{path.name}.", suffix=".tmp")
    tmp = pathlib.Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
        last: OSError | None = None
        for attempt in range(_RETRIES):
            try:
                os.replace(tmp, path)
                return
            except OSError as exc:
                last = exc
                time.sleep(_RETRY_SLEEP * (attempt + 1))
        raise last if last is not None else OSError(f"could not replace {path}")
    finally:
        if tmp.exists():
            try:
                tmp.unlink()
            except OSError:
                pass


def write_text(path: pathlib.Path, text: str, dry_run: bool = False, *, planned: str | None = None) -> bool:
    """Write UTF-8 LF text atomically (no BOM)."""
    normalized = text.replace("\r\n", "\n")
    if dry_run:
        say("DRY", planned or f"would write {path}")
        return False
    atomic_replace(path, normalized.encode("utf-8"))
    return True


def append_text(path: pathlib.Path, text: str, dry_run: bool = False, *, planned: str | None = None) -> bool:
    """Append UTF-8 LF text atomically."""
    normalized = text.replace("\r\n", "\n")
    if dry_run:
        say("DRY", planned or f"would append {len(normalized)} bytes to {path}")
        return False
    existing = path.read_bytes() if path.exists() else b""
    atomic_replace(path, existing + normalized.encode("utf-8"))
    return True


def write_bytes(path: pathlib.Path, body: bytes, dry_run: bool = False, *, planned: str | None = None) -> bool:
    """Write raw bytes atomically."""
    if dry_run:
        say("DRY", planned or f"would write {path} ({len(body)} bytes)")
        return False
    atomic_replace(path, body)
    return True


def keep_backup(path: pathlib.Path, suffix: str = ".bak") -> pathlib.Path:
    """Copy existing file bytes to a backup sibling before overwriting."""
    backup = path.with_name(path.name + suffix)
    backup.parent.mkdir(parents=True, exist_ok=True)
    backup.write_bytes(path.read_bytes())
    return backup
