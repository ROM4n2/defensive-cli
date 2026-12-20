"""Resumable shard progress persisted at `<git-dir>/dfs-run-progress.json`.

Progress is bound to the worktree tree hash and the effective test command template, so a
different tree or command can never reuse earlier shard results. Like the receipt, it lives
inside the Git directory and never touches the worktree.
"""
from __future__ import annotations

import json
import pathlib

from .common import gitops
from .common.fsio import atomic_replace

PROGRESS_NAME = "dfs-run-progress.json"
SCHEMA_VERSION = "1"


def progress_path(root: pathlib.Path) -> pathlib.Path | None:
    """Resolve `<git-dir>/dfs-run-progress.json`, or None outside a Git repository."""
    gdir = gitops.git_dir(root)
    return (gdir / PROGRESS_NAME) if gdir is not None else None


def load_progress(root: pathlib.Path, tree_hash: str, command: list[str]) -> list[str]:
    """Return completed shard ids for this tree and command; stale/corrupt progress is ignored."""
    path = progress_path(root)
    if path is None or not path.is_file():
        return []
    try:
        raw = json.loads(path.read_text(encoding="utf-8", errors="replace"))
    except (OSError, json.JSONDecodeError):
        return []
    if not isinstance(raw, dict) or raw.get("schema_version") != SCHEMA_VERSION:
        return []
    if raw.get("tree_hash") != tree_hash or raw.get("command") != command:
        return []
    completed = raw.get("completed")
    if not isinstance(completed, list) or not all(isinstance(item, str) for item in completed):
        return []
    return list(dict.fromkeys(completed))


def save_progress(root: pathlib.Path, tree_hash: str, command: list[str], completed: list[str]) -> bool:
    """Atomically persist completed shard ids; returns False when there is no Git directory."""
    path = progress_path(root)
    if path is None:
        return False
    payload = {
        "schema_version": SCHEMA_VERSION,
        "tree_hash": tree_hash,
        "command": list(command),
        "completed": list(dict.fromkeys(completed)),
    }
    body = json.dumps(payload, indent=2, ensure_ascii=False) + "\n"
    atomic_replace(path, body.encode("utf-8"))
    return True


def clear_progress(root: pathlib.Path) -> None:
    """Remove persisted shard progress after a successful verified run."""
    path = progress_path(root)
    if path is not None:
        path.unlink(missing_ok=True)
