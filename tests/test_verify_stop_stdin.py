"""Regression tests: `verify-stop` must never block on an open non-EOF stdin pipe."""
from __future__ import annotations

import os
import pathlib
import subprocess
import sys
import time

import pytest

from conftest import run_cli_inproc


def _run_with_open_pipe(argv: list[str], cwd: pathlib.Path) -> float:
    """Run argv with a pipe whose write end stays open, returning elapsed seconds."""
    read_fd, write_fd = os.pipe()
    os.set_inheritable(read_fd, True)
    start = time.monotonic()
    proc = subprocess.Popen(
        [sys.executable, "-m", "dfs_cli", *argv],
        cwd=str(cwd),
        stdin=read_fd,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    try:
        out, err = proc.communicate(timeout=2)
        elapsed = time.monotonic() - start
        assert proc.returncode == 0, f"rc={proc.returncode} out={out!r} err={err!r}"
        assert elapsed < 2, f"verify-stop took {elapsed:.2f}s with an open stdin pipe"
        return elapsed
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.communicate()
        pytest.fail("verify-stop hung on an open non-EOF stdin pipe")
    finally:
        os.close(read_fd)
        os.close(write_fd)


def test_verify_stop_default_ignores_open_stdin(git_repo: pathlib.Path) -> None:
    _run_with_open_pipe(["-C", str(git_repo), "verify-stop"], git_repo)


def test_verify_stop_hook_stdin_times_out_on_open_pipe(git_repo: pathlib.Path) -> None:
    _run_with_open_pipe(["-C", str(git_repo), "verify-stop", "--hook-stdin"], git_repo)


def test_verify_stop_hook_stdin_active_bypasses_ledger_block(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    blocked = subprocess.run(
        [sys.executable, "-m", "dfs_cli", "-C", str(git_repo), "verify-stop"],
        input="{}",
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=5,
        check=False,
    )
    assert blocked.returncode == 2

    hook = subprocess.run(
        [sys.executable, "-m", "dfs_cli", "-C", str(git_repo), "verify-stop", "--hook-stdin"],
        input='{"stop_hook_active": true}',
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=5,
        check=False,
    )
    assert hook.returncode == 0
