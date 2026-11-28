"""Tests for `dfs-cli repo init|doctor|emit-ci|emit-checks`, overlay cleanliness, owned neutrality, and hook chaining."""
from __future__ import annotations

import json
import pathlib
import subprocess

import pytest

from conftest import git, init_git_repo, run_cli_inproc


FORBIDDEN_PUBLIC_TOKENS = (
    "WORKMEMORY",
    "coding-vault-search",
    ".vault-exec-ledger.json",
    "AGENTS.dfs.md",
    "WIKI_PATH",
    "dfs-cli",
    "dfs-bootstrap",
)


def test_overlay_default_leaves_tracked_tree_clean(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    # Seed an upstream hook in .githooks/pre-commit to prove chaining without clobbering
    gh_dir = git_repo / ".githooks"
    gh_dir.mkdir()
    upstream_pc = gh_dir / "pre-commit"
    upstream_pc.write_bytes(b"#!/usr/bin/env sh\necho upstream-ran\nexit 0\n")
    git(git_repo, "add", ".githooks/pre-commit")
    git(git_repo, "commit", "-m", "chore: add upstream hook")

    rc, out, err = run_cli_inproc(["repo", "init", "--target", str(git_repo)], capsys)
    assert rc == 0, err
    assert "mode=overlay" in out
    assert git(git_repo, "status", "--porcelain").stdout.strip() == ""
    assert git(git_repo, "diff").stdout.strip() == ""
    assert git(git_repo, "diff", "--cached").stdout.strip() == ""

    # Verify .dfs/ and .worktrees/ excluded via .git/info/exclude, NOT .gitignore
    exclude = (git_repo / ".git" / "info" / "exclude").read_text(encoding="utf-8")
    assert ".dfs/" in exclude
    assert ".worktrees/" in exclude
    assert not (git_repo / ".gitignore").exists()

    # Verify upstream hook recorded in .dfs/upstream-hooks.json and proxies written LF
    upstream_meta = json.loads((git_repo / ".dfs" / "upstream-hooks.json").read_text(encoding="utf-8"))
    assert upstream_meta["pre-commit"] and upstream_meta["pre-commit"].endswith(".githooks/pre-commit")
    pc_proxy = (git_repo / ".git" / "dfs-hooks" / "pre-commit").read_bytes()
    pp_proxy = (git_repo / ".git" / "dfs-hooks" / "pre-push").read_bytes()
    assert b"\r\n" not in pc_proxy and b"\r\n" not in pp_proxy
    assert b'"$DFS_CLI"' in pc_proxy and b'"$UPSTREAM_HOOK"' in pc_proxy
    assert b'trap cleanup EXIT' in pp_proxy

    # Doctor --verify passes on overlay repo
    rc_doc, _, err_doc = run_cli_inproc(["repo", "doctor", "--target", str(git_repo), "--verify"], capsys)
    assert rc_doc == 0, err_doc


def test_owned_mode_is_100_percent_tool_neutral_and_passes_leak_check(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "owned_repo")
    rc, out, err = run_cli_inproc(["repo", "init", "--target", str(repo), "--mode", "owned"], capsys)
    assert rc == 0, err
    assert "mode=owned" in out

    tracked_candidates = [
        repo / ".gitignore",
        repo / ".gitattributes",
        repo / "AGENTS.md",
        repo / "CLAUDE.md",
        repo / ".githooks" / "pre-commit",
        repo / "scripts" / "check_repo_hygiene.py",
        repo / "scripts" / "check_repo_structure.py",
    ]
    for p in tracked_candidates:
        assert p.is_file(), f"Missing owned artifact: {p}"
        raw = p.read_bytes()
        assert b"\r\n" not in raw, f"CRLF detected in {p}"
        txt = raw.decode("utf-8")
        for token in FORBIDDEN_PUBLIC_TOKENS:
            assert token not in txt, f"Forbidden token {token!r} leaked into owned file {p.name}"

    # Private .dfs/ and .worktrees/ must NOT be in tracked .gitignore (only .git/info/exclude)
    gi = (repo / ".gitignore").read_text(encoding="utf-8")
    assert ".dfs/" not in gi and ".worktrees/" not in gi
    ex = (repo / ".git" / "info" / "exclude").read_text(encoding="utf-8")
    assert ".dfs/" in ex and ".worktrees/" in ex

    # Stage all owned artifacts and confirm dfs-cli leak-check --staged passes with ZERO false positives
    git(repo, "add", "-A")
    rc_leak, out_leak, err_leak = run_cli_inproc(["-C", str(repo), "leak-check", "--staged"], capsys)
    assert rc_leak == 0, f"Owned artifacts tripped leak-check: {out_leak} {err_leak}"

    # Doctor passes on owned repo
    rc_doc, _, err_doc = run_cli_inproc(["repo", "doctor", "--target", str(repo), "--mode", "owned"], capsys)
    assert rc_doc == 0, err_doc


def test_owner_alias_and_subdirectory_refusal_and_adopt(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    sub = git_repo / "sub"
    sub.mkdir()
    assert run_cli_inproc(["repo", "init", "--target", str(sub)], capsys)[0] == 2

    # Mutually exclusive flags refused
    assert run_cli_inproc(["repo", "init", "--target", str(git_repo), "--mode", "owner", "--adopt", "--force-hook"], capsys)[0] == 2

    # Project-owned hook adopted cleanly
    gh = git_repo / ".githooks"
    gh.mkdir()
    (gh / "pre-commit").write_bytes(b"#!/usr/bin/env sh\nexit 0\n")
    rc, _, _ = run_cli_inproc(["repo", "init", "--target", str(git_repo), "--mode", "owner", "--adopt"], capsys)
    assert rc == 0
    assert (gh / "pre-commit.adopted").is_file()


def test_emit_ci_and_emit_checks(capsys: pytest.CaptureFixture[str]) -> None:
    rc_ci, out_ci, _ = run_cli_inproc(["repo", "emit-ci", "--provider", "github"], capsys)
    assert rc_ci == 0
    assert "scripts/check_repo_hygiene.py --all" in out_ci
    assert "scripts/check_repo_structure.py --ratchet-guard" in out_ci
    assert "dfs-cli" not in out_ci

    rc_chk, out_chk, _ = run_cli_inproc(["repo", "emit-checks"], capsys)
    assert rc_chk == 0
    assert "check_repo_hygiene.py" in out_chk
