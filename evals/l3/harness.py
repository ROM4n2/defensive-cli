"""Isolated temporary Git repository and dfs-cli subprocess helpers for L3 evals."""
from __future__ import annotations

import json
import os
import pathlib
import subprocess
import sys
from typing import Any

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent.parent
SRC_DIR = REPO_ROOT / "src"


def _isolated_git_env() -> dict[str, str]:
    env = os.environ.copy()
    env["GIT_CONFIG_NOSYSTEM"] = "1"
    env["GIT_CONFIG_GLOBAL"] = os.devnull
    return env


def run_git(repo: pathlib.Path, *args: str) -> subprocess.CompletedProcess[str]:
    """Run a git command in `repo` and return the completed process."""
    return subprocess.run(
        ["git", "-C", str(repo), *args],
        env=_isolated_git_env(),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )


def run_dfs(repo: pathlib.Path, *args: str) -> subprocess.CompletedProcess[str]:
    """Invoke `python -m dfs_cli` in `repo` with `src/` on PYTHONPATH."""
    env = _isolated_git_env()
    existing_pp = env.get("PYTHONPATH", "")
    env["PYTHONPATH"] = f"{SRC_DIR}{os.pathsep}{existing_pp}" if existing_pp else str(SRC_DIR)
    env["PYTHONIOENCODING"] = "utf-8"
    return subprocess.run(
        [sys.executable, "-m", "dfs_cli", *args],
        cwd=str(repo),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )


def init_repo(path: pathlib.Path, *, branch: str = "main") -> pathlib.Path:
    """Create a fresh temporary Git repository with an initial commit."""
    path.mkdir(parents=True, exist_ok=True)
    proc = run_git(path, "init", "-b", branch)
    if proc.returncode != 0:
        raise RuntimeError(f"git init failed: {proc.stderr}")
    run_git(path, "config", "user.name", "Eval Runner")
    run_git(path, "config", "user.email", "eval@example.invalid")
    (path / "README.md").write_text("# L3 Eval Repo\n", encoding="utf-8", newline="\n")
    run_git(path, "add", "README.md")
    commit = run_git(path, "commit", "-m", "chore: initial commit")
    if commit.returncode != 0:
        raise RuntimeError(f"initial commit failed: {commit.stderr}")
    return path


def read_state(repo: pathlib.Path) -> dict[str, Any]:
    """Read `<git-dir>/dfs-state.json` from `repo` (the per-worktree receipt)."""
    git_dir = run_git(repo, "rev-parse", "--absolute-git-dir").stdout.strip()
    state_path = pathlib.Path(git_dir) / "dfs-state.json"
    return json.loads(state_path.read_text(encoding="utf-8"))


def combined_output(proc: subprocess.CompletedProcess[str]) -> str:
    """Return combined stdout + stderr for assertion checks."""
    return f"{proc.stdout or ''}\n{proc.stderr or ''}".strip()
