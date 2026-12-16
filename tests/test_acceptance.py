"""Opt-in local acceptance is not implied by a quick or legacy receipt."""
from __future__ import annotations

import json
import pathlib
import sys

import pytest

from conftest import git, python_snippet, run_cli_inproc, toml_array, write_dfs_toml
from dfs_cli.state import state_path


def _configure(repo: pathlib.Path, command: list[str]) -> None:
    write_dfs_toml(
        repo, command=python_snippet("print('1 passed')"),
        extra=f"acceptance_command = {toml_array(command)}",
    )
    assert git(repo, "add", ".dfs.toml").returncode == 0
    assert git(repo, "commit", "-m", "configure independent acceptance").returncode == 0


def _cli(repo: pathlib.Path, capsys: pytest.CaptureFixture[str], *args: str) -> tuple[int, str, str]:
    return run_cli_inproc(["-C", str(repo), *args], capsys)


def test_quick_and_legacy_receipts_cannot_satisfy_acceptance(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str],
) -> None:
    _configure(git_repo, python_snippet("print('acceptance ran')"))
    # Deliberately make the ordinary path label equal to the acceptance label.
    path = git_repo / "acceptance"
    path.write_text("first tree\n", encoding="utf-8")
    check = ("check", "--require-acceptance")

    rc, out, _ = _cli(git_repo, capsys, "run", "acceptance")
    assert rc == 0 and "1 passed" in out and "acceptance ran" not in out
    assert _cli(git_repo, capsys, "check", "--mode", "stop")[0] == 1
    assert _cli(git_repo, capsys, "run")[0] == 0
    assert _cli(git_repo, capsys, "check", "--mode", "stop")[0] == 0
    assert _cli(git_repo, capsys, *check)[0] == 1

    state = state_path(git_repo)
    assert state is not None
    old = json.loads(state.read_bytes())
    old.pop("acceptance_key")
    state.write_text(json.dumps(old), encoding="utf-8")
    assert _cli(git_repo, capsys, *check)[0] == 1

    rc, out, _ = _cli(git_repo, capsys, "run", "--acceptance")
    assert rc == 0 and "acceptance ran" in out and "verified (repository):" in out
    assert _cli(git_repo, capsys, *check)[0] == 0
    assert _cli(git_repo, capsys, "run", "acceptance")[0] == 0
    assert _cli(git_repo, capsys, *check)[0] == 0

    path.write_text("different tree\n", encoding="utf-8")
    assert _cli(git_repo, capsys, "run")[0] == 0
    assert _cli(git_repo, capsys, *check)[0] == 1


def test_acceptance_is_opt_in_and_never_takes_a_target(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str],
) -> None:
    assert _cli(git_repo, capsys, "run", "--acceptance")[0] == 1
    assert _cli(git_repo, capsys, "check", "--require-acceptance")[0] == 1
    _configure(git_repo, python_snippet("print('acceptance ran')"))
    # A clean tree with no receipt doesn't count as accepted.
    assert _cli(git_repo, capsys, "check", "--require-acceptance")[0] == 1
    rc, out, err = _cli(git_repo, capsys, "run", "--acceptance", "README.md")
    assert rc == 1 and "cannot be combined with a target" in err and "acceptance ran" not in out
    assert _cli(git_repo, capsys, "check", "--mode", "ci", "--require-acceptance")[0] == 1


@pytest.mark.parametrize("command", [
    python_snippet("raise SystemExit(7)"),
    [sys.executable, "-m", "pytest", "-q"],
    python_snippet("from pathlib import Path; Path('README.md').write_text('changed')"),
])
def test_unsuccessful_acceptance_never_records_a_receipt(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], command: list[str],
) -> None:
    _configure(git_repo, command)
    assert _cli(git_repo, capsys, "run", "--acceptance")[0] == 1
    assert _cli(git_repo, capsys, "check", "--require-acceptance")[0] == 1
    state = state_path(git_repo)
    assert state is not None and not state.exists()

def test_acceptance_binds_the_command_even_when_config_is_ignored(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str],
) -> None:
    (git_repo / ".git" / "info" / "exclude").write_text(".dfs.toml\n", encoding="utf-8")
    for old in (True, False):
        script = python_snippet(f"print({str(old)!r})")
        write_dfs_toml(git_repo, extra=f"[tests]\nacceptance_command = {toml_array(script)}")
        if old:
            assert _cli(git_repo, capsys, "run", "--acceptance")[0] == 0
            assert _cli(git_repo, capsys, "check", "--require-acceptance")[0] == 0
        else:
            assert _cli(git_repo, capsys, "check", "--require-acceptance")[0] == 1
