"""Exercise the installed dfs-cli entry point and real Git hook dispatch."""
from __future__ import annotations

import pathlib
import shutil
import subprocess
import sys

from conftest import git, init_git_repo, write_dfs_toml


def _assert_exit(result: subprocess.CompletedProcess[str], expected: int = 0) -> None:
    assert result.returncode == expected, (
        f"{result.args!r} exited {result.returncode}, expected {expected}\n"
        f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )


def _dfs(repo: pathlib.Path, *args: str, expected: int = 0) -> subprocess.CompletedProcess[str]:
    entry_point = shutil.which("dfs-cli")
    assert entry_point is not None, "Install the package and put dfs-cli on PATH before running E2E tests."
    result = subprocess.run(
        [entry_point, *args],
        cwd=repo,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=60,
        check=False,
    )
    _assert_exit(result, expected)
    return result


def test_stop_rejects_a_stale_receipt_and_accepts_reverification(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "receipt repo")
    write_dfs_toml(repo, command=[sys.executable, "-m", "pytest", "-q", "-p", "no:cacheprovider"])
    (repo / ".gitignore").write_bytes(b"__pycache__/\n")
    (repo / "test_behavior.py").write_bytes(
        b"from pathlib import Path\n\n"
        b"def test_positive_value():\n"
        b"    assert int(Path('value.txt').read_text()) > 0\n"
    )
    _assert_exit(git(repo, "add", ".dfs.toml", ".gitignore", "test_behavior.py"))
    _assert_exit(git(repo, "commit", "-m", "set up the real test suite"))

    value = repo / "value.txt"
    value.write_bytes(b"1\n")
    assert "1 passed" in _dfs(repo, "run").stdout
    stop = ("check", "--mode", "stop")
    _dfs(repo, *stop)

    value.write_bytes(b"2\n")
    stale = _dfs(repo, *stop, expected=1)
    assert "does not match the last verified tree" in stale.stderr
    assert "[NEXT]" in stale.stderr and "dfs-cli run" in stale.stderr

    assert "1 passed" in _dfs(repo, "run").stdout
    _dfs(repo, *stop)


def test_install_keeps_legacy_hooks_running_on_real_commits(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "hook migration repo")
    hooks = repo / ".githooks"
    hooks.mkdir()
    # Simulate a v4.1 working copy with a displaced custom hook and a retired DFS wrapper.
    scripts = {
        "pre-commit": b"#!/usr/bin/env sh\n# repo-hook-version: 8\nexit 99\n",
        "pre-commit.adopted": (
            b"#!/usr/bin/env sh\n"
            b"printf 'adopted\\n' > .git/adopted-ran\n"
            b"test ! -f .git/reject-commit\n"
        ),
        "commit-msg": b'#!/usr/bin/env sh\ncat "$1" > .git/forwarded-message\n',
    }
    for name, body in scripts.items():
        hook = hooks / name
        hook.write_bytes(body)
        hook.chmod(0o755)
    _assert_exit(git(repo, "config", "core.hooksPath", ".githooks"))

    _dfs(repo, "install")
    _dfs(repo, "install")
    message = "exercise real installed hooks"
    (repo / "example.txt").write_bytes(b"first change\n")
    _assert_exit(git(repo, "add", "example.txt"))
    _assert_exit(git(repo, "commit", "-m", message))
    assert (repo / ".git" / "adopted-ran").read_text(encoding="utf-8").strip() == "adopted"
    assert (repo / ".git" / "forwarded-message").read_text(encoding="utf-8").strip() == message

    head = git(repo, "rev-parse", "HEAD").stdout
    (repo / ".git" / "reject-commit").touch()
    (repo / "example.txt").write_bytes(b"second change\n")
    _assert_exit(git(repo, "add", "example.txt"))
    _assert_exit(git(repo, "commit", "-m", "upstream hook vetoes this"), expected=1)
    assert git(repo, "rev-parse", "HEAD").stdout == head
