"""Tests for `dfs-cli repo init|doctor|emit-ci|emit-checks`, overlay cleanliness, owned neutrality, and hook chaining."""
from __future__ import annotations

import json
import os
import pathlib
import shutil
import subprocess
import sys

import pytest

from conftest import git, init_git_repo, run_cli_inproc


FORBIDDEN_PUBLIC_TOKENS = (
    "WORKMEMORY",  # dfs-leak-ignore
    "coding-vault-search",  # dfs-leak-ignore
    ".vault-exec-ledger.json",  # dfs-leak-ignore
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
    assert b"leak-check --staged >&2" in pc_proxy
    assert b"repo hygiene --staged >&2" in pc_proxy
    assert b"leak-check --push < \"$TMP\" >&2" in pp_proxy
    assert b'trap cleanup EXIT' in pp_proxy

    # Doctor --verify passes on overlay repo with clean stderr
    rc_doc, out_doc, err_doc = run_cli_inproc(["repo", "doctor", "--target", str(git_repo), "--verify"], capsys)
    assert rc_doc == 0, err_doc
    assert "[OK] verify probe:" in out_doc
    assert err_doc == ""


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


def _owned_repo(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> pathlib.Path:
    repo = init_git_repo(tmp_path / "owned")
    rc, _, err = run_cli_inproc(["repo", "init", "--target", str(repo), "--mode", "owned"], capsys)
    assert rc == 0, err
    return repo


def _stage_benign(repo: pathlib.Path) -> None:
    (repo / "benign.txt").write_text("benign\n", encoding="utf-8", newline="\n")
    assert git(repo, "add", "benign.txt").returncode == 0


def test_adopted_hook_not_executable_fails_closed(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = _owned_repo(tmp_path, capsys)
    adopted = repo / ".githooks" / "pre-commit.adopted"
    adopted.write_bytes(b"#!/usr/bin/env sh\nprintf 'adopted-ran\\n'\nexit 0\n")
    assert git(repo, "add", ".githooks/pre-commit.adopted").returncode == 0
    assert git(repo, "ls-files", "-s", ".githooks/pre-commit.adopted").stdout.startswith("100644")

    _stage_benign(repo)
    proc = git(repo, "commit", "-m", "probe")
    assert proc.returncode != 0
    assert "not executable" in (proc.stdout + proc.stderr)

    rc_doc, out_doc, err_doc = run_cli_inproc(["repo", "doctor", "--target", str(repo), "--mode", "owned"], capsys)
    assert rc_doc != 0
    assert "not executable" in (out_doc + err_doc)


def test_legacy_adopted_suffix_orphan_fails_closed(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = _owned_repo(tmp_path, capsys)
    orphan = repo / ".githooks" / "pre-commit.dfsadopted"
    orphan.write_bytes(b"#!/usr/bin/env sh\nprintf 'legacy-ran\\n'\nexit 0\n")
    assert git(repo, "add", ".githooks/pre-commit.dfsadopted").returncode == 0
    git(repo, "update-index", "--chmod=+x", "--", ".githooks/pre-commit.dfsadopted")

    _stage_benign(repo)
    proc = git(repo, "commit", "-m", "probe")
    assert proc.returncode != 0
    assert "Orphaned adopted hook" in (proc.stdout + proc.stderr)

    rc_doc, out_doc, err_doc = run_cli_inproc(["repo", "doctor", "--target", str(repo), "--mode", "owned"], capsys)
    assert rc_doc != 0
    assert "orphan" in (out_doc + err_doc).lower()


def test_adopted_hook_100755_is_executed_and_passes_doctor_verify(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _owned_repo(tmp_path, capsys)
    adopted = repo / ".githooks" / "pre-commit.adopted"
    adopted.write_bytes(
        b"#!/usr/bin/env sh\n"
        b"printf 'adopted-ran\\n' > \"$(git rev-parse --show-toplevel)/adopted-marker\"\n"
        b"exit 0\n"
    )
    assert git(repo, "add", ".githooks/pre-commit.adopted").returncode == 0
    git(repo, "update-index", "--chmod=+x", "--", ".githooks/pre-commit.adopted")
    assert git(repo, "ls-files", "-s", ".githooks/pre-commit.adopted").stdout.startswith("100755")

    _stage_benign(repo)
    proc = git(repo, "commit", "-m", "probe")
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert (repo / "adopted-marker").is_file()

    rc_doc, out_doc, err_doc = run_cli_inproc(
        ["repo", "doctor", "--target", str(repo), "--mode", "owned", "--verify"], capsys
    )
    assert rc_doc == 0, out_doc + err_doc
    assert "adopted chain probe" in out_doc


def test_emit_ci_and_emit_checks(capsys: pytest.CaptureFixture[str]) -> None:
    rc_ci, out_ci, _ = run_cli_inproc(["repo", "emit-ci", "--provider", "github"], capsys)
    assert rc_ci == 0
    assert "scripts/check_repo_hygiene.py --all" in out_ci
    assert "scripts/check_repo_structure.py --ratchet-guard" in out_ci
    assert "dfs-cli" not in out_ci

    rc_chk, out_chk, _ = run_cli_inproc(["repo", "emit-checks"], capsys)
    assert rc_chk == 0
    assert "check_repo_hygiene.py" in out_chk


def test_overlay_pre_commit_redirects_to_stderr_and_blocks_conflicts(
    tmp_path: pathlib.Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    repo = init_git_repo(tmp_path / "overlay_conflict")
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    src_root = pathlib.Path(__file__).resolve().parents[1] / "src"
    py_exe = pathlib.Path(sys.executable).as_posix()
    shim = bin_dir / "dfs-cli"
    shim.write_text(
        "#!/usr/bin/env sh\n"
        f'PYTHONPATH="{src_root.as_posix()}" "{py_exe}" -m dfs_cli "$@"\n',
        encoding="utf-8",
        newline="\n",
    )
    os.chmod(shim, 0o755)
    monkeypatch.setenv("PATH", f"{bin_dir}{os.pathsep}{os.environ.get('PATH', '')}")

    rc, _, err = run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)
    assert rc == 0, err

    # Benign staged file: hook passes and emits all diagnostics to stderr (empty stdout)
    (repo / "clean.txt").write_text("clean\n", encoding="utf-8", newline="\n")
    assert git(repo, "add", "clean.txt").returncode == 0
    hook = repo / ".git" / "dfs-hooks" / "pre-commit"
    sh_bin = shutil.which("sh")
    if sh_bin is None:
        git_exe = shutil.which("git")
        if git_exe:
            cand = pathlib.Path(git_exe).resolve().parents[1] / "bin" / "sh.exe"
            if cand.is_file():
                sh_bin = str(cand)
    assert sh_bin, "POSIX sh executable not found for hook execution test"
    ok_proc = subprocess.run(
        [sh_bin, hook.as_posix()],
        cwd=repo,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert ok_proc.returncode == 0, ok_proc.stderr
    assert ok_proc.stdout == ""
    assert "[PASS]" in ok_proc.stderr

    # Staged merge conflict markers must be blocked via repo hygiene --staged on stderr
    conflict_lines = ("<" * 7 + " HEAD\n", "ours\n", "=" * 7 + "\n", "theirs\n", ">" * 7 + " branch\n")
    (repo / "conflict.txt").write_text("".join(conflict_lines), encoding="utf-8", newline="\n")
    assert git(repo, "add", "conflict.txt").returncode == 0
    commit_proc = git(repo, "commit", "-m", "probe: staged conflict")
    assert commit_proc.returncode != 0
    assert "[CONFLICT]" in commit_proc.stderr


def test_doctor_emits_gap_diagnostics_to_stderr(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "doctor_gaps")
    rc, _, err = run_cli_inproc(["repo", "doctor", "--target", str(repo), "--verify"], capsys)
    assert rc == 1
    assert "[GAP]" in err
