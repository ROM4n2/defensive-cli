"""Tests for `dfs-cli leak-check --staged` and `--push` (exemptions, move exemption, fail-closed budget)."""
from __future__ import annotations

import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc
from dfs_cli.leak.patterns import Allowlist
from dfs_cli.leak.push import run_push_check


def test_staged_blocks_secret_name_magic_eol_private_pkm_and_host_path(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    # 1. Synthetic secret -> [LINE]
    secret = "sk-" + "A" * 28
    (git_repo / "app.py").write_text(f"TOKEN = '{secret}'\n", encoding="utf-8")
    git(git_repo, "add", "app.py")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 1 and "[LINE]" in err
    git(git_repo, "reset", "-q", "HEAD", "app.py")
    (git_repo / "app.py").unlink()

    # 2. Sensitive filename -> [NAME]
    (git_repo / ".env").write_text("FOO=bar\n", encoding="utf-8")
    git(git_repo, "add", "-f", ".env")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 1 and "[NAME]" in err
    git(git_repo, "reset", "-q", "HEAD", ".env")
    (git_repo / ".env").unlink()

    # 3. Container magic in .dat -> [MAGIC]
    (git_repo / "cache.dat").write_bytes(b"\xfe\xed\xfe\xed00000000")
    git(git_repo, "add", "cache.dat")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 1 and "[MAGIC]" in err
    git(git_repo, "reset", "-q", "HEAD", "cache.dat")
    (git_repo / "cache.dat").unlink()

    # 4. CRLF in executable hook -> [EOL]
    gh = git_repo / ".githooks"
    gh.mkdir()
    (gh / "sibling").write_bytes(b"#!/usr/bin/env sh\r\nexit 0\r\n")
    git(git_repo, "add", ".githooks/sibling")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 1 and "[EOL]" in err
    git(git_repo, "reset", "-q", "HEAD", ".githooks/sibling")
    (gh / "sibling").unlink()

    # 5. Private path `.dfs/` -> [PRIVATE]
    (git_repo / ".dfs").mkdir(exist_ok=True)
    (git_repo / ".dfs" / "ledger.json").write_text("{}\n", encoding="utf-8")
    git(git_repo, "add", "-f", ".dfs/ledger.json")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 1 and "[PRIVATE]" in err
    git(git_repo, "reset", "-q", "HEAD", ".dfs/ledger.json")

    # 6. PKM keyword & machine path -> [PKM] + [ABS_PATH]
    pkm = "coding-" + "vault-search"
    host_p = "C:/" + "Users/alice/notes.md"
    (git_repo / "notes.md").write_text(f"call {pkm}\npath={host_p}\n", encoding="utf-8")
    git(git_repo, "add", "notes.md")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 1 and "[PKM]" in err and "[ABS_PATH]" in err


def test_leak_check_exemptions_fixture_pragma_and_allowlist(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    secret = "sk-" + "B" * 28
    # Fixture directory exemption
    fx = git_repo / "tests" / "fixtures" / "sample.txt"
    fx.parent.mkdir(parents=True)
    fx.write_text(f"key = {secret}\n", encoding="utf-8")
    # Inline pragma exemption
    (git_repo / "doc.md").write_text(f"example = {secret}  # dfs-leak-ignore\n", encoding="utf-8")
    # Repo allowlist exemption
    (git_repo / ".dfs").mkdir(exist_ok=True)
    (git_repo / ".dfs" / "leak-allowlist").write_text("path:custom_allow/*\nALLOW_TOKEN_LINE\n", encoding="utf-8")
    (git_repo / "custom_allow").mkdir()
    (git_repo / "custom_allow" / "data.txt").write_text(f"k={secret}\n", encoding="utf-8")
    (git_repo / "extra.py").write_text(f"x = '{secret}'  # ALLOW_TOKEN_LINE\n", encoding="utf-8")

    git(git_repo, "add", "tests/fixtures/sample.txt", "doc.md", "custom_allow/data.txt", "extra.py")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "leak-check", "--staged"], capsys)
    assert rc == 0, err

    # Same exemptions hold under --push after committing
    assert git(git_repo, "commit", "-m", "test: exempt fixtures").returncode == 0
    rc_push, _, err_push = run_cli_inproc(
        ["-C", str(git_repo), "leak-check", "--push", "--range", "HEAD~1..HEAD"],
        capsys,
    )
    assert rc_push == 0, err_push


def test_push_parent_move_exemption_and_fail_closed_budget(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "push_repo")
    host_line = "root = 'C:/" + "Users/alice/project'"

    # Commit 1 introduces the line (blocked if scanned as new)
    (repo / "old.py").write_text(host_line + "\n", encoding="utf-8")
    git(repo, "add", "old.py")
    git(repo, "commit", "-m", "feat: add path")
    sha1 = git(repo, "rev-parse", "HEAD").stdout.strip()
    assert run_push_check(repo, Allowlist([], []), rev_range=f"{sha1}~1..{sha1}") == 1

    # Commit 2 moves the exact same line to another file -> parent-commit move exemption passes
    (repo / "old.py").unlink()
    (repo / "moved.py").write_text(host_line + "\n", encoding="utf-8")
    git(repo, "add", "-A")
    git(repo, "commit", "-m", "refactor: move line")
    sha2 = git(repo, "rev-parse", "HEAD").stdout.strip()
    assert run_push_check(repo, Allowlist([], []), rev_range=f"{sha1}..{sha2}") == 0

    # Fail-closed time budget: simulate elapsed > budget_s -> exit 1 with [LEAK_BUDGET]
    ticks = iter([100.0, 500.0])
    monkeypatch.setattr("dfs_cli.leak.push.time.monotonic", lambda: next(ticks))
    rc_budget = run_push_check(repo, Allowlist([], []), budget_s=10, rev_range=f"{sha1}..{sha2}")
    assert rc_budget == 1
    assert "[LEAK_BUDGET]" in capsys.readouterr().err
