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


def load_progress_evidence(
    root: pathlib.Path, tree_hash: str, command: list[str]
) -> tuple[list[str], dict[str, int]]:
    """Return completed shard ids and valid positive evidence; stale/corrupt progress is ignored."""
    path = progress_path(root)
    if path is None or not path.is_file():
        return [], {}
    try:
        raw = json.loads(path.read_text(encoding="utf-8", errors="replace"))
    except (OSError, json.JSONDecodeError):
        return [], {}
    if not isinstance(raw, dict) or raw.get("schema_version") != SCHEMA_VERSION:
        return [], {}
    if raw.get("tree_hash") != tree_hash or raw.get("command") != command:
        return [], {}
    completed = raw.get("completed")
    if not isinstance(completed, list) or not all(isinstance(item, str) for item in completed):
        return [], {}
    ordered = list(dict.fromkeys(completed))
    evidence: dict[str, int] = {}
    raw_evidence = raw.get("evidence")
    if isinstance(raw_evidence, dict):
        done = set(ordered)
        for key, value in raw_evidence.items():
            if (
                key in done
                and isinstance(value, int)
                and not isinstance(value, bool)
                and value > 0
            ):
                evidence[key] = value
    return ordered, evidence


def load_progress(root: pathlib.Path, tree_hash: str, command: list[str]) -> list[str]:
    """Return completed shard ids for this tree and command; stale/corrupt progress is ignored."""
    completed, _evidence = load_progress_evidence(root, tree_hash, command)
    return completed


def save_progress(
    root: pathlib.Path,
    tree_hash: str,
    command: list[str],
    completed: list[str],
    evidence: dict[str, int] | None = None,
) -> bool:
    """Atomically persist completed shard ids and valid positive evidence."""
    path = progress_path(root)
    if path is None:
        return False
    ordered = list(dict.fromkeys(completed))
    payload = {
        "schema_version": SCHEMA_VERSION,
        "tree_hash": tree_hash,
        "command": list(command),
        "completed": ordered,
    }
    if evidence:
        done = set(ordered)
        valid = {
            key: value
            for key, value in sorted(evidence.items())
            if key in done
            and isinstance(value, int)
            and not isinstance(value, bool)
            and value > 0
        }
        if valid:
            payload["evidence"] = valid
    body = json.dumps(payload, indent=2, ensure_ascii=False) + "\n"
    atomic_replace(path, body.encode("utf-8"))
    return True


def prepare_resume_progress(
    root: pathlib.Path, tree_hash: str, command: list[str], shard_ids: list[str]
) -> tuple[list[str], dict[str, int]]:
    """Return trusted shard ids and evidence, consuming any legacy record before a recheck."""
    completed, evidence = load_progress_evidence(root, tree_hash, command)
    completed_set = set(completed)
    trusted = [
        shard_id for shard_id in shard_ids
        if shard_id in completed_set and evidence.get(shard_id, 0) > 0
    ]
    recheck = [
        shard_id for shard_id in shard_ids
        if shard_id in completed_set and evidence.get(shard_id, 0) <= 0
    ]
    trusted_evidence = {shard_id: evidence[shard_id] for shard_id in trusted}
    if recheck:
        if trusted:
            save_progress(root, tree_hash, command, trusted, trusted_evidence)
        else:
            clear_progress(root)
    return trusted, trusted_evidence


def clear_progress(root: pathlib.Path) -> None:
    """Remove persisted shard progress after a successful verified run."""
    path = progress_path(root)
    if path is not None:
        path.unlink(missing_ok=True)
