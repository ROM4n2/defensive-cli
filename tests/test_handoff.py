"""Tests for ledger-optional `dfs-cli handoff rotate` and `dfs-cli handoff verify`."""
from __future__ import annotations

import json
import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def test_handoff_ledger_optional_rotate_and_verify(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "handoff_no_ledger")
    # Ensure .dfs/ is excluded via overlay init
    assert run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)[0] == 0

    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    # First rotate with no ledger and no prior handoff -> succeeds with ledger_milestone: none
    rc, out, _ = run_cli_inproc(["handoff", "rotate", "--target", str(repo), "--json"], capsys)
    assert rc == 0
    data = json.loads(out)
    assert data["head_sha"] == sha
    assert data["ledger_milestone"] == "none"
    assert data["rotated"] is False

    # Write matching .dfs/handoff.md with ledger_milestone: none -> verify exits 0
    handoff = repo / ".dfs" / "handoff.md"
    handoff.write_text(
        f"---\nhead_sha: {sha}\nbranch: main\nledger_milestone: none\n---\n# Handoff 1\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_v, out_v, err_v = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_v == 0, err_v
    assert "ledger_milestone=none" in out_v

    # Second rotate rolls .dfs/handoff.md -> .dfs/handoff.prev.md
    rc2, out2, _ = run_cli_inproc(["handoff", "rotate", "--target", str(repo), "--json"], capsys)
    assert rc2 == 0
    data2 = json.loads(out2)
    assert data2["rotated"] is True
    assert not handoff.exists()
    assert "# Handoff 1" in (repo / ".dfs" / "handoff.prev.md").read_text(encoding="utf-8")


def test_handoff_with_active_ledger_and_mismatch_detection(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "handoff_ledger")
    assert run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)[0] == 0
    assert git(repo, "checkout", "-b", "feat/h").returncode == 0
    assert run_cli_inproc(["-C", str(repo), "ledger", "init", "--milestones", "M1,M2", "--branch", "feat/h"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    rc, out, _ = run_cli_inproc(["handoff", "rotate", "--target", str(repo)], capsys)
    assert rc == 0
    assert "ledger_milestone: M1" in out

    # Mismatched milestone -> verify fails exit 1
    handoff = repo / ".dfs" / "handoff.md"
    handoff.write_text(f"---\nhead_sha: {sha}\nledger_milestone: none\n---\n", encoding="utf-8")
    rc_bad, _, err_bad = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_bad == 1 and "ledger_milestone mismatch" in err_bad

    # Matching milestone + sha -> verify passes exit 0
    handoff.write_text(f"---\nhead_sha: {sha}\nledger_milestone: M1\n---\n", encoding="utf-8")
    assert run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)[0] == 0

    # If .dfs/ is NOT ignored by git -> verify fails exit 1
    (repo / ".git" / "info" / "exclude").write_text("", encoding="utf-8")
    rc_ign, _, err_ign = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_ign == 1 and "not ignored by git" in err_ign
