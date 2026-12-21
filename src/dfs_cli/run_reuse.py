"""A single successful full-suite result, local to the current Git worktree."""
from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import sys

from . import __version__
from .common.fsio import atomic_replace
from .common.gitops import git_dir
from .go_reuse import probe_go_inputs

CACHE_NAME = "dfs-run-last-pass.json"
_SCHEMA = 1
_MAX_RECORD = 4096
_GO_PASS = re.compile(r"^--- PASS: (?:Test|Example)", re.MULTILINE)


def runner_inputs(root: Path, invocations: list[tuple[list[str], str]], deadline: float | None) -> str | None:
    if any(os.environ.get(key) for key in ("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID")):
        return None
    tools = probe_go_inputs(root, invocations, deadline)
    if tools is None:
        return None
    payload = [__version__, sys.platform, invocations, tools, sorted(os.environ.items())]
    # Do not persist raw argv/environment values, which can contain secrets.
    return hashlib.sha256(json.dumps(payload, ensure_ascii=True).encode("ascii")).hexdigest()


@dataclass(frozen=True)
class LastPass:
    path: Path
    tree: str
    fingerprint: str

    @classmethod
    def resolve(cls, root: Path, tree: str, fingerprint: str | None) -> LastPass | None:
        if not fingerprint:
            return None
        directory = git_dir(root)
        return cls(directory / CACHE_NAME, tree, fingerprint) if directory else None

    def timestamp(self) -> str | None:
        try:
            with self.path.open("rb") as record:
                body = record.read(_MAX_RECORD + 1)
            if len(body) > _MAX_RECORD:
                return None
            raw = json.loads(body)
        except (OSError, ValueError):
            return None
        if not isinstance(raw, dict) or raw.get("schema") != _SCHEMA:
            return None
        if raw.get("tree") != self.tree or raw.get("fingerprint") != self.fingerprint:
            return None
        value = raw.get("verified_at")
        if not isinstance(value, str) or not 0 < len(value) < 64:
            return None
        try:
            return value if datetime.fromisoformat(value).utcoffset() is not None else None
        except ValueError:
            return None

    def discard(self) -> bool:
        try:
            self.path.unlink(missing_ok=True)
        except OSError:
            return False
        return True

    def record(self, timestamp: str, output: str) -> None:
        if not _GO_PASS.search(output):
            return
        raw = {"schema": _SCHEMA, "tree": self.tree, "fingerprint": self.fingerprint, "verified_at": timestamp}
        try:
            atomic_replace(self.path, (json.dumps(raw, indent=2) + "\n").encode("utf-8"))
        except OSError:
            pass  # A cache failure may cost time; it must not replace the actual test result.
