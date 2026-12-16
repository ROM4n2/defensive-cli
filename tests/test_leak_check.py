"""Anti-leak scanning: staged (pre-commit), whole-tree (ci), and pre-push."""
from __future__ import annotations

import io
import os
import pathlib
import subprocess
import sys

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, write_dfs_toml
from dfs_cli.leak.patterns import Allowlist
from dfs_cli.leak.push import read_stdin_nonblocking, run_push_check


def _pre_commit(repo: pathlib.Path, capsys: pytest.CaptureFixture[str]):
    return run_cli_inproc(["-C", str(repo), "check", "--mode", "pre-commit"], capsys)


def test_staged_blocks_secret_name_magic_eol_private_pkm_and_host_path(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    # 1. Synthetic secret -> [LINE]
    secret = "sk-" + "A" * 28
    (git_repo / "app.py").write_text(f"TOKEN = '{secret}'\n", encoding="utf-8", newline="\n")
    git(git_repo, "add", "app.py")
    rc, _, err = _pre_commit(git_repo, capsys)
    assert rc == 1 and "[LINE]" in err
    git(git_repo, "reset", "-q", "HEAD", "app.py")
    (git_repo / "app.py").unlink()

    # 2. Sensitive filename -> [NAME]
    (git_repo / ".env").write_text("FOO=bar\n", encoding="utf-8", newline="\n")
    git(git_repo, "add", "-f", ".env")
    rc, _, err = _pre_commit(git_repo, capsys)
    assert rc == 1 and "[NAME]" in err
    git(git_repo, "reset", "-q", "HEAD", ".env")
    (git_repo / ".env").unlink()

    # 3. Container magic in .dat -> [MAGIC]
    (git_repo / "cache.dat").write_bytes(b"\xfe\xed\xfe\xed00000000")
    git(git_repo, "add", "cache.dat")
    rc, _, err = _pre_commit(git_repo, capsys)
    assert rc == 1 and "[MAGIC]" in err
    git(git_repo, "reset", "-q", "HEAD", "cache.dat")
    (git_repo / "cache.dat").unlink()

    # 4. CRLF in an executable hook -> [EOL]
    hooks = git_repo / ".githooks"
    hooks.mkdir()
    (hooks / "sibling").write_bytes(b"#!/usr/bin/env sh\r\nexit 0\r\n")
    git(git_repo, "add", ".githooks/sibling")
    rc, _, err = _pre_commit(git_repo, capsys)
    assert rc == 1 and "[EOL]" in err
    git(git_repo, "reset", "-q", "HEAD", ".githooks/sibling")
    (hooks / "sibling").unlink()

    # 5. Private path `.dfs/` -> [PRIVATE]
    (git_repo / ".dfs").mkdir(exist_ok=True)
    (git_repo / ".dfs" / "handoff.md").write_text("x\n", encoding="utf-8", newline="\n")
    git(git_repo, "add", "-f", ".dfs/handoff.md")
    rc, _, err = _pre_commit(git_repo, capsys)
    assert rc == 1 and "[PRIVATE]" in err
    git(git_repo, "reset", "-q", "HEAD", ".dfs/handoff.md")

    # 6. PKM keyword & machine path -> [PKM] + [ABS_PATH]
    pkm = "coding-" + "vault-search"
    host_p = "C:/" + "Users/alice/notes.md"
    (git_repo / "notes.md").write_text(f"call {pkm}\npath={host_p}\n", encoding="utf-8", newline="\n")
    git(git_repo, "add", "notes.md")
    rc, _, err = _pre_commit(git_repo, capsys)
    assert rc == 1 and "[PKM]" in err and "[ABS_PATH]" in err


def test_leak_exemptions_fixture_pragma_and_allowlist(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    secret = "sk-" + "B" * 28
    fixture = git_repo / "tests" / "fixtures" / "sample.txt"
    fixture.parent.mkdir(parents=True)
    fixture.write_text(f"key = {secret}\n", encoding="utf-8", newline="\n")
    (git_repo / "doc.md").write_text(f"example = {secret}  # dfs-leak-ignore\n", encoding="utf-8", newline="\n")
    (git_repo / ".dfs").mkdir(exist_ok=True)
    (git_repo / ".dfs" / "leak-allowlist").write_text("path:custom_allow/*\nALLOW_TOKEN_LINE\n", encoding="utf-8")
    exclude = git_repo / ".git" / "info" / "exclude"
    exclude.write_text(exclude.read_text(encoding="utf-8") + ".dfs/\n", encoding="utf-8", newline="\n")
    (git_repo / "custom_allow").mkdir()
    (git_repo / "custom_allow" / "data.txt").write_text(f"k={secret}\n", encoding="utf-8", newline="\n")
    (git_repo / "extra.py").write_text(f"x = '{secret}'  # ALLOW_TOKEN_LINE\n", encoding="utf-8", newline="\n")

    git(git_repo, "add", "tests/fixtures/sample.txt", "doc.md", "custom_allow/data.txt", "extra.py")
    rc, out, err = _pre_commit(git_repo, capsys)
    assert rc == 0, out + err


def test_push_parent_move_exemption_and_fail_closed_budget(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "push_repo")
    host_line = "root = 'C:/" + "Users/alice/project'"

    # Commit 1 introduces the line (blocked if scanned as new)
    (repo / "old.py").write_text(host_line + "\n", encoding="utf-8", newline="\n")
    git(repo, "add", "old.py")
    git(repo, "commit", "-m", "feat: add path")
    sha1 = git(repo, "rev-parse", "HEAD").stdout.strip()
    assert run_push_check(repo, Allowlist([], []), rev_range=f"{sha1}~1..{sha1}") == 1

    # Commit 2 moves the exact same line to another file -> parent-commit move exemption passes
    (repo / "old.py").unlink()
    (repo / "moved.py").write_text(host_line + "\n", encoding="utf-8", newline="\n")
    git(repo, "add", "-A")
    git(repo, "commit", "-m", "refactor: move line")
    sha2 = git(repo, "rev-parse", "HEAD").stdout.strip()
    assert run_push_check(repo, Allowlist([], []), rev_range=f"{sha1}..{sha2}") == 0

    # Fail-closed time budget: simulate elapsed > budget_s -> exit 1
    ticks = iter([100.0, 500.0])
    monkeypatch.setattr("dfs_cli.leak.push.time.monotonic", lambda: next(ticks))
    rc_budget = run_push_check(repo, Allowlist([], []), budget_s=10, rev_range=f"{sha1}..{sha2}")
    assert rc_budget == 1
    assert "exceeded 10s scan budget" in capsys.readouterr().err


def test_pre_push_mode_via_cli(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = init_git_repo(tmp_path / "cli_push")
    write_dfs_toml(repo, command=python_snippet("print('1 passed')"))
    git(repo, "add", ".dfs.toml")
    git(repo, "commit", "-m", "chore: config")

    secret = "sk-" + "C" * 28
    (repo / "creds.py").write_text(f"KEY = '{secret}'\n", encoding="utf-8", newline="\n")
    git(repo, "add", "creds.py")
    git(repo, "commit", "-m", "feat: leak")

    rc, _, err = run_cli_inproc(["-C", str(repo), "check", "--mode", "pre-push", "--range", "HEAD~1..HEAD"], capsys)
    assert rc == 1
    assert "[LINE]" in err
    assert "[BLOCK] pre-push leak scan failed" in err


def _seed_leaking_commit(tmp_path: pathlib.Path, name: str) -> tuple[pathlib.Path, str, str]:
    repo = init_git_repo(tmp_path / name)
    base_sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    secret = "sk-" + "D" * 28
    (repo / "creds.py").write_text(f"KEY = '{secret}'\n", encoding="utf-8", newline="\n")
    git(repo, "add", "creds.py")
    git(repo, "commit", "-m", "feat: add secret")
    leak_sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    return repo, base_sha, leak_sha


def test_pre_push_open_empty_pipe_does_not_hang(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "open_pipe_repo")
    env = os.environ.copy()
    env["PYTHONPATH"] = str(pathlib.Path(__file__).resolve().parents[1] / "src")
    proc = subprocess.Popen(
        [sys.executable, "-m", "dfs_cli", "-C", str(repo), "check", "--mode", "pre-push"],
        env=env,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    try:
        # Leave proc.stdin open with zero bytes written (simulating a non-TTY background runner).
        rc = proc.wait(timeout=5)
        out = proc.stdout.read() if proc.stdout else ""
        err = proc.stderr.read() if proc.stderr else ""
        assert rc == 0, out + err
        assert "0 commits to scan" in err
    finally:
        if proc.stdin and not proc.stdin.closed:
            proc.stdin.close()
        if proc.stdout:
            proc.stdout.close()
        if proc.stderr:
            proc.stderr.close()


def test_pre_push_reads_refs_from_closed_pipe(tmp_path: pathlib.Path) -> None:
    repo, base_sha, leak_sha = _seed_leaking_commit(tmp_path, "closed_pipe_repo")
    env = os.environ.copy()
    env["PYTHONPATH"] = str(pathlib.Path(__file__).resolve().parents[1] / "src")
    ref_line = f"refs/heads/main {leak_sha} refs/heads/main {base_sha}\n"
    proc = subprocess.run(
        [sys.executable, "-m", "dfs_cli", "-C", str(repo), "check", "--mode", "pre-push"],
        env=env,
        input=ref_line,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=10,
        check=False,
    )
    assert proc.returncode == 1, proc.stdout + proc.stderr
    assert "[LINE]" in proc.stderr
    assert "[BLOCK] pre-push leak scan failed" in proc.stderr


def test_pre_push_range_and_stdin_text_bypass_sys_stdin(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    repo, base_sha, leak_sha = _seed_leaking_commit(tmp_path, "bypass_stdin_repo")

    class _ExplodingStdin:
        closed = False

        def isatty(self) -> bool:
            raise AssertionError("stdin should not be inspected")

        def fileno(self) -> int:
            raise AssertionError("stdin.fileno should not be called")

        def read(self) -> str:
            raise AssertionError("stdin.read should not be called")

    monkeypatch.setattr(sys, "stdin", _ExplodingStdin())
    assert run_push_check(repo, Allowlist([], []), rev_range=f"{base_sha}..{leak_sha}") == 1
    ref_line = f"refs/heads/main {leak_sha} refs/heads/main {base_sha}\n"
    assert run_push_check(repo, Allowlist([], []), stdin_text=ref_line) == 1


def test_read_stdin_nonblocking_variants(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(sys, "stdin", None)
    assert read_stdin_nonblocking() == ""

    closed_stream = io.StringIO("ignored")
    closed_stream.close()
    monkeypatch.setattr(sys, "stdin", closed_stream)
    assert read_stdin_nonblocking() == ""

    class _TtyStream:
        closed = False

        def isatty(self) -> bool:
            return True

        def read(self) -> str:
            raise AssertionError("TTY stream should not be read")

    monkeypatch.setattr(sys, "stdin", _TtyStream())
    assert read_stdin_nonblocking() == ""

    monkeypatch.setattr(sys, "stdin", io.StringIO("refs/heads/main abc\n"))
    assert read_stdin_nonblocking() == "refs/heads/main abc\n"

    reg = tmp_path / "refs.txt"
    reg.write_text("refs/heads/main def\n", encoding="utf-8", newline="\n")
    with reg.open("r", encoding="utf-8") as handle:
        monkeypatch.setattr(sys, "stdin", handle)
        assert read_stdin_nonblocking() == "refs/heads/main def\n"

    r_fd, w_fd = os.pipe()
    try:
        with os.fdopen(r_fd, "r", encoding="utf-8") as pipe_reader:
            monkeypatch.setattr(sys, "stdin", pipe_reader)
            assert read_stdin_nonblocking(timeout=0.05) == ""
    finally:
        os.close(w_fd)
