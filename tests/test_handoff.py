"""`dfs-cli handoff rotate|verify` with no ledger coupling at all."""
from __future__ import annotations

import json
import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc

HANDOFF = pathlib.Path(".dfs") / "handoff.md"
HANDOFF_PREV = pathlib.Path(".dfs") / "handoff.prev.md"


def _ignore_dfs(repo: pathlib.Path) -> None:
    exclude = repo / ".git" / "info" / "exclude"
    existing = exclude.read_text(encoding="utf-8") if exclude.exists() else ""
    exclude.write_text(existing + ".dfs/\n", encoding="utf-8", newline="\n")


def _rotate(repo: pathlib.Path, capsys: pytest.CaptureFixture[str], *extra: str):
    return run_cli_inproc(["handoff", "rotate", "--target", str(repo), *extra], capsys)


def _verify(repo: pathlib.Path, capsys: pytest.CaptureFixture[str]):
    return run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)


def test_rotate_scaffolds_head_sha_and_branch_only(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _ignore_dfs(git_repo)
    sha = git(git_repo, "rev-parse", "HEAD").stdout.strip()

    rc, out, err = _rotate(git_repo, capsys, "--json")
    assert rc == 0, err
    payload = json.loads(out)
    assert payload["head_sha"] == sha
    assert payload["branch"] == "main"
    assert payload["rotated"] is False
    assert "ledger_milestone" not in payload

    header = (git_repo / HANDOFF).read_text(encoding="utf-8")
    assert f"head_sha: {sha}" in header
    assert "branch: main" in header
    assert "ledger_milestone" not in header
    assert _verify(git_repo, capsys)[0] == 0


def test_second_rotate_moves_the_previous_file(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    _ignore_dfs(git_repo)
    assert _rotate(git_repo, capsys)[0] == 0
    (git_repo / HANDOFF).write_text(
        (git_repo / HANDOFF).read_text(encoding="utf-8") + "# Handoff body\n", encoding="utf-8"
    )

    rc, out, err = _rotate(git_repo, capsys, "--json")
    assert rc == 0, err
    assert json.loads(out)["rotated"] is True
    assert "# Handoff body" in (git_repo / HANDOFF_PREV).read_text(encoding="utf-8")


def test_verify_requires_an_ignored_untracked_file(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert _rotate(git_repo, capsys)[0] == 0  # .dfs/ is NOT ignored yet

    rc, _, err = _verify(git_repo, capsys)
    assert rc == 1
    assert "not ignored by git" in err
    assert "[NEXT]" in err

    _ignore_dfs(git_repo)
    assert _verify(git_repo, capsys)[0] == 0

    git(git_repo, "add", "-f", HANDOFF.as_posix())
    rc_tracked, _, err_tracked = _verify(git_repo, capsys)
    assert rc_tracked == 1
    assert "is tracked by git" in err_tracked


def test_verify_detects_sha_and_branch_drift(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _ignore_dfs(git_repo)
    assert _rotate(git_repo, capsys)[0] == 0

    handoff = git_repo / HANDOFF
    handoff.write_text("---\nhead_sha: deadbee\nbranch: main\n---\n", encoding="utf-8", newline="\n")
    rc_sha, _, err_sha = _verify(git_repo, capsys)
    assert rc_sha == 1 and "head_sha mismatch" in err_sha

    assert git(git_repo, "checkout", "-b", "feat/other").returncode == 0
    assert _rotate(git_repo, capsys)[0] == 0
    handoff.write_text(
        f"---\nhead_sha: {git(git_repo, 'rev-parse', 'HEAD').stdout.strip()}\nbranch: main\n---\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_branch, _, err_branch = _verify(git_repo, capsys)
    assert rc_branch == 1 and "branch mismatch" in err_branch


def test_verify_accepts_a_short_sha_prefix(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    _ignore_dfs(git_repo)
    sha = git(git_repo, "rev-parse", "HEAD").stdout.strip()
    (git_repo / ".dfs").mkdir()
    (git_repo / HANDOFF).write_text(
        f"---\nhead_sha: {sha[:7]}\nbranch: main\n---\n", encoding="utf-8", newline="\n"
    )
    assert _verify(git_repo, capsys)[0] == 0


def test_missing_handoff_file_blocks(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    _ignore_dfs(git_repo)
    rc, _, err = _verify(git_repo, capsys)
    assert rc == 1
    assert "missing .dfs/handoff.md" in err


def test_rotate_outside_a_repository_blocks(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    plain = tmp_path / "plain"
    plain.mkdir()
    rc, _, err = _rotate(plain, capsys)
    assert rc == 1
    assert "requires a valid git repository" in err
