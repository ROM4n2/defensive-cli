"""Runtime-state hardening: atomic LF writes, read-only tree hashing, per-worktree receipts."""
from __future__ import annotations

import pathlib

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, write_dfs_toml
from dfs_cli.common import gitops
from dfs_cli.state import load_state, state_path


# ---------------------------------------------------------------------------
# Atomic writes
# ---------------------------------------------------------------------------


def test_write_text_is_atomic_lf_utf8_and_leaves_no_temp_files(tmp_path: pathlib.Path) -> None:
    from dfs_cli.common.fsio import atomic_replace, write_text

    target = tmp_path / ".dfs" / "state.json"
    write_text(target, '{"a": 1}\r\n')
    assert target.read_bytes() == b'{"a": 1}\n'
    atomic_replace(target, '{"a": "h\u00e9llo"}\n'.encode("utf-8"))
    assert target.read_bytes() == '{"a": "h\u00e9llo"}\n'.encode("utf-8")
    assert [p.name for p in target.parent.iterdir()] == ["state.json"]


def test_atomic_replace_cleans_temp_and_keeps_target_on_failure(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.common import fsio

    target = tmp_path / "state.json"
    fsio.atomic_replace(target, b"original\n")
    monkeypatch.setattr(fsio, "_RETRY_SLEEP", 0.0)

    def boom(src: object, dst: object) -> None:
        raise OSError("simulated replace failure")

    monkeypatch.setattr(fsio.os, "replace", boom)
    with pytest.raises(OSError, match="simulated replace failure"):
        fsio.atomic_replace(target, b"replacement\n")
    assert target.read_bytes() == b"original\n"
    assert [p.name for p in target.parent.iterdir()] == ["state.json"]


def test_state_file_lives_in_git_dir_as_lf_without_temp_leftovers(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert run_cli_inproc(["-C", str(gate_repo), "run"], capsys)[0] == 0

    path = state_path(gate_repo)
    assert path is not None
    assert path.parent == gate_repo / ".git"
    body = path.read_bytes()
    assert body.endswith(b"\n") and b"\r" not in body and not body.startswith(b"\xef\xbb\xbf")
    assert [p.name for p in path.parent.iterdir() if p.name.endswith(".tmp")] == []


def test_corrupt_state_reads_as_never_verified(gate_repo: pathlib.Path) -> None:
    path = state_path(gate_repo)
    assert path is not None
    path.write_text("{not json", encoding="utf-8")
    state = load_state(gate_repo)
    assert state.tree_hash == "" and state.fail_count == 0


# ---------------------------------------------------------------------------
# Read-only tree hashing
# ---------------------------------------------------------------------------


def test_tree_hash_never_touches_the_real_index(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "index_repo")
    (repo / "staged.txt").write_text("staged\n", encoding="utf-8", newline="\n")
    git(repo, "add", "staged.txt")
    (repo / "unstaged.txt").write_text("unstaged\n", encoding="utf-8", newline="\n")

    # `git status` may itself refresh the index cache, so snapshot after it has run.
    status_before = git(repo, "status", "--porcelain").stdout
    index_bytes = (repo / ".git" / "index").read_bytes()

    digest = gitops.worktree_tree_hash(repo)
    assert digest and len(digest) == 40

    assert (repo / ".git" / "index").read_bytes() == index_bytes
    assert git(repo, "status", "--porcelain").stdout == status_before
    assert (repo / ".git" / "index.lock").exists() is False


def test_tree_hash_tracks_untracked_but_not_ignored_files(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "hash_repo")
    (repo / ".gitignore").write_text("build/\n", encoding="utf-8", newline="\n")
    git(repo, "add", ".gitignore")
    git(repo, "commit", "-m", "chore: ignore build")

    baseline = gitops.worktree_tree_hash(repo)
    assert baseline

    (repo / "build").mkdir()
    (repo / "build" / "artifact.bin").write_bytes(b"\x00\x01")
    assert gitops.worktree_tree_hash(repo) == baseline

    (repo / "untracked.py").write_text("X = 1\n", encoding="utf-8", newline="\n")
    assert gitops.worktree_tree_hash(repo) != baseline


def test_tree_hash_changes_with_content_and_is_stable_across_calls(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "stable")
    first = gitops.worktree_tree_hash(repo)
    assert first == gitops.worktree_tree_hash(repo)

    (repo / "README.md").write_text("# Changed\n", encoding="utf-8", newline="\n")
    assert gitops.worktree_tree_hash(repo) != first


def test_receipt_is_per_worktree_not_shared(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "shared_main")
    write_dfs_toml(repo, command=python_snippet("print('1 passed')"))
    git(repo, "add", ".dfs.toml")
    git(repo, "commit", "-m", "chore: wire gate")

    linked = tmp_path / "shared_linked"
    assert git(repo, "worktree", "add", "-b", "feat/shared", str(linked)).returncode == 0
    assert state_path(repo) != state_path(linked)
