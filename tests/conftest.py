"""Shared fixtures and subprocess runners for dfs-cli test suites."""
from __future__ import annotations

import os
import pathlib
import subprocess
import sys

import pytest

from dfs_cli.main import main as cli_main


def _isolated_git_env() -> dict[str, str]:
    env = os.environ.copy()
    env["GIT_CONFIG_NOSYSTEM"] = "1"
    env["GIT_CONFIG_GLOBAL"] = os.devnull
    return env


@pytest.fixture(autouse=True)
def _isolate_git_config(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GIT_CONFIG_NOSYSTEM", "1")
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", os.devnull)


def git(repo: pathlib.Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", "-C", str(repo), *args],
        env=_isolated_git_env(),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )


def init_git_repo(path: pathlib.Path, *, branch: str = "main", initial_commit: bool = True) -> pathlib.Path:
    path.mkdir(parents=True, exist_ok=True)
    assert git(path, "init", "-b", branch).returncode == 0
    git(path, "config", "user.name", "Test User")
    git(path, "config", "user.email", "test@example.invalid")
    if initial_commit:
        (path / "README.md").write_text("# Sample Repo\n", encoding="utf-8", newline="\n")
        git(path, "add", "README.md")
        assert git(path, "commit", "-m", "chore: initial commit").returncode == 0
    return path


def run_cli_inproc(argv: list[str], capsys: pytest.CaptureFixture[str]) -> tuple[int, str, str]:
    try:
        rc = cli_main(argv)
    except SystemExit as exc:
        rc = int(exc.code) if isinstance(exc.code, int) else 2
    out = capsys.readouterr()
    return rc, out.out, out.err


def run_cli_subproc(
    argv: list[str], *, cwd: pathlib.Path | None = None, input_text: str | None = None
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, "-m", "dfs_cli", *argv],
        cwd=str(cwd) if cwd else None,
        env=_isolated_git_env(),
        input=input_text,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )


@pytest.fixture
def git_repo(tmp_path: pathlib.Path) -> pathlib.Path:
    return init_git_repo(tmp_path / "repo")
