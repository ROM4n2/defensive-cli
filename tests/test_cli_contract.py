"""CLI Contract snapshot tests pinning every subcommand and flag in CLI-CONTRACT.md."""
from __future__ import annotations

import pathlib
import re

import pytest

from conftest import run_cli_inproc

CONTRACT_PATH = pathlib.Path.home() / ".config" / "dfs" / "CLI-CONTRACT.md"

# Explicit in-repo mirror of all 21 commands & canonical flags from CLI-CONTRACT.md
CONTRACT_MIRROR: list[tuple[list[str], list[str]]] = [
    (["ledger", "init"], ["--spec-json", "--milestones", "--branch", "--files-allow", "--test-cmd", "--gate-cmd", "--force"]),
    (["ledger", "start"], ["--milestone"]),
    (["ledger", "amend-scope"], ["--milestone", "--add-files"]),
    (["ledger", "eval-pass"], ["--milestone", "--verdict", "--commit"]),
    (["ledger", "pause"], ["--milestone", "--reason"]),
    (["ledger", "resume"], ["--json"]),
    (["ledger", "status"], ["--json"]),
    (["ledger", "close"], ["--force", "--reason"]),
    (["ledger", "reset"], []),
    (["gate"], ["--milestone"]),
    (["verify-stop"], ["--ci", "--hook-stdin"]),
    (["bench"], ["--dir", "--lang", "--race", "--bench"]),
    (["repo", "init"], ["--target", "--mode", "--dry-run", "--no-gates", "--adopt", "--force-hook", "--take-hooks-path"]),
    (["repo", "doctor"], ["--target", "--mode", "--verify"]),
    (["repo", "emit-ci"], ["--provider"]),
    (["repo", "emit-checks"], []),
    (["repo", "hygiene"], ["--staged", "--all", "--no-git", "--emit-baseline", "--ratchet-guard", "--json", "--explain"]),
    (["repo", "structure"], ["--staged", "--all", "--emit-baseline", "--ratchet-guard", "--json", "--explain"]),
    (["repo", "scan"], ["--scan-dir", "--check-defects", "--fail-fast", "--banned-pattern"]),
    (["repo", "map-status"], ["--target", "--max-stale-commits"]),
    (["leak-check"], ["--staged", "--push", "--allowlist", "--budget-s"]),
    (["ship", "ddl-lint"], ["--dialect"]),
    (["ship", "changelog"], ["--version", "--write", "--version-file"]),
    (["handoff", "rotate"], ["--target"]),
    (["handoff", "verify"], ["--target"]),
]


@pytest.mark.parametrize("cmd_parts,expected_flags", CONTRACT_MIRROR)
def test_subcommand_help_and_flags(
    cmd_parts: list[str], expected_flags: list[str], capsys: pytest.CaptureFixture[str]
) -> None:
    rc, out, err = run_cli_inproc([*cmd_parts, "--help"], capsys)
    assert rc == 0, f"--help failed for {cmd_parts}: {err}"
    for flag in expected_flags:
        assert flag in out, f"missing flag {flag} in `dfs-cli {' '.join(cmd_parts)} --help`"


def test_top_level_global_cwd_option(capsys: pytest.CaptureFixture[str]) -> None:
    rc, out, _ = run_cli_inproc(["--help"], capsys)
    assert rc == 0
    assert "-C" in out
    assert "--version" in out


def test_external_cli_contract_markdown_parity(capsys: pytest.CaptureFixture[str]) -> None:
    """When ~/.config/dfs/CLI-CONTRACT.md is present, verify every command listed in it parses."""
    if not CONTRACT_PATH.is_file():
        pytest.skip("External CLI-CONTRACT.md not present on this host")
    text = CONTRACT_PATH.read_text(encoding="utf-8")
    # Extract backtick-wrapped `dfs-cli <cmd> [<subcmd>]` entries from Section 3 table
    found = re.findall(r"`dfs-cli ([a-z-]+)(?: ([a-z-]+))?", text)
    assert len(found) >= 15, "Expected >= 15 commands in CLI-CONTRACT.md"
    seen: set[tuple[str, ...]] = set()
    for top, sub in found:
        if sub in ("", "init", "start", "amend-scope", "eval-pass", "pause", "resume", "status", "close",
                   "doctor", "emit-ci", "emit-checks", "hygiene", "structure", "scan", "map-status",
                   "ddl-lint", "changelog", "rotate", "verify"):
            parts = (top, sub) if sub else (top,)
        else:
            parts = (top,)
        if parts in seen:
            continue
        seen.add(parts)
        rc, _out, err = run_cli_inproc([*parts, "--help"], capsys)
        assert rc == 0, f"Contract command `dfs-cli {' '.join(parts)}` failed --help: {err}"
