"""Command-surface snapshot and the binary exit-code contract."""
from __future__ import annotations

import pytest

from conftest import run_cli_inproc

SURFACE: list[tuple[list[str], list[str]]] = [
    (["run"], []),
    (["check"], ["--mode", "--only", "--emit-baseline", "--ratchet-guard"]),
    (["handoff", "rotate"], ["--target", "--json"]),
    (["handoff", "verify"], ["--target"]),
    (["install"], ["--target", "--agent", "--dry-run", "--print"]),
]

REMOVED = ("ledger", "gate", "verify-stop", "bench", "ship", "repo", "leak-check")


@pytest.mark.parametrize("cmd_parts,expected_flags", SURFACE)
def test_help_lists_every_kept_flag(
    cmd_parts: list[str], expected_flags: list[str], capsys: pytest.CaptureFixture[str]
) -> None:
    rc, out, err = run_cli_inproc([*cmd_parts, "--help"], capsys)
    assert rc == 0, err
    for flag in expected_flags:
        assert flag in out, f"missing {flag} in `dfs-cli {' '.join(cmd_parts)} --help`"


def test_top_level_reports_version_and_cwd_option(capsys: pytest.CaptureFixture[str]) -> None:
    rc, out, _ = run_cli_inproc(["--help"], capsys)
    assert rc == 0
    assert "-C" in out and "--version" in out


@pytest.mark.parametrize("removed", REMOVED)
def test_removed_commands_exit_one(removed: str, capsys: pytest.CaptureFixture[str]) -> None:
    rc, _, err = run_cli_inproc([removed], capsys)
    assert rc == 1
    assert "[BLOCK] bad usage" in err


def test_usage_error_never_exits_two(capsys: pytest.CaptureFixture[str]) -> None:
    rc, _, err = run_cli_inproc(["check", "--mode", "nonsense"], capsys)
    assert rc == 1
    assert "[BLOCK]" in err and "[NEXT]" in err


def test_handoff_requires_a_subcommand(capsys: pytest.CaptureFixture[str]) -> None:
    rc, _, err = run_cli_inproc(["handoff"], capsys)
    assert rc == 1
    assert "[NEXT]" in err
