"""Hardening regressions: wave milestone IDs, atomic `.dfs/` writes, worktree binding, handoff advice.

Every test runs under the shared autouse fixture from `conftest.py`, which pins
`GIT_CONFIG_NOSYSTEM=1` and `GIT_CONFIG_GLOBAL=os.devnull` so host Git settings cannot leak in.
"""
from __future__ import annotations

import json
import pathlib
import shutil
import sys

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def _read_ledger(repo: pathlib.Path) -> dict:
    return json.loads((repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))


def _write_ledger(repo: pathlib.Path, data: dict) -> None:
    (repo / ".dfs").mkdir(parents=True, exist_ok=True)
    body = json.dumps(data, ensure_ascii=False, indent=2) + "\n"
    (repo / ".dfs" / "ledger.json").write_bytes(body.encode("utf-8"))


def _passing_test_cmd() -> str:
    return f'"{sys.executable}" -c "print(\'1 passed\')"'


def _failing_test_cmd() -> str:
    return f'"{sys.executable}" -c "import sys; sys.exit(1)"'


def _completed_milestone(repo: pathlib.Path, capsys: pytest.CaptureFixture[str], branch: str) -> None:
    assert git(repo, "checkout", "-b", branch).returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(repo), "ledger", "init",
            "--milestones", "M1",
            "--branch", branch,
            "--test-cmd", _passing_test_cmd(),
        ],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(
        ["-C", str(repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )[0] == 0


# ---------------------------------------------------------------------------
# Wave-namespaced milestone IDs
# ---------------------------------------------------------------------------


def test_wave_milestone_ids_full_lifecycle(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/wave").returncode == 0
    rc, _, err = run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init",
            "--milestones", "M0-1,M1-2",
            "--branch", "feat/wave",
            "--test-cmd", _passing_test_cmd(),
        ],
        capsys,
    )
    assert rc == 0, err
    assert [m["id"] for m in _read_ledger(git_repo)["milestones"]] == ["M0-1", "M1-2"]

    for milestone in ("M0-1", "M1-2"):
        rc_start, _, err_start = run_cli_inproc(
            ["-C", str(git_repo), "ledger", "start", "--milestone", milestone], capsys
        )
        assert rc_start == 0, err_start
        rc_gate, out_gate, err_gate = run_cli_inproc(
            ["-C", str(git_repo), "gate", "--milestone", milestone], capsys
        )
        assert rc_gate == 0, (out_gate, err_gate)
        rc_eval, _, err_eval = run_cli_inproc(
            [
                "-C", str(git_repo), "ledger", "eval-pass",
                "--milestone", milestone,
                "--verdict", "PASS",
                "--commit", "HEAD",
            ],
            capsys,
        )
        assert rc_eval == 0, err_eval

    rc_close, out_close, err_close = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc_close == 0, err_close
    assert "status=closed" in out_close
    ledger = _read_ledger(git_repo)
    assert ledger["status"] == "closed"
    assert all(m["passes"] for m in ledger["milestones"])


def test_wave_milestone_gate_failure_log_is_namespaced(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/wave-log").returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init",
            "--milestones", "M1-2",
            "--branch", "feat/wave-log",
            "--test-cmd", _failing_test_cmd(),
        ],
        capsys,
    )[0] == 0

    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1-2"], capsys)
    assert rc == 1
    log_path = git_repo / ".dfs" / "logs" / "last-gate-M1-2.log"
    assert log_path.is_file()
    assert "Full log: .dfs/logs/last-gate-M1-2.log" in err


@pytest.mark.parametrize("bad_id", ["../M1", "M0/1", "M0 1", "M1\\2", ".dfs/M1", "M1\nM2"])
def test_unsafe_milestone_ids_rejected_on_init(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], bad_id: str
) -> None:
    rc, _, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", bad_id], capsys
    )
    assert rc == 2
    assert "Invalid milestone ID" in err
    assert not (git_repo / ".dfs" / "ledger.json").exists()


def test_unsafe_milestone_ids_rejected_on_mutating_commands(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M1"], capsys)[0] == 0
    before = (git_repo / ".dfs" / "ledger.json").read_bytes()
    commands = (
        ("ledger", "start", "--milestone", "../M1"),
        ("ledger", "amend-scope", "--milestone", "M0/1", "--add-files", "x.py"),
        ("ledger", "pause", "--milestone", "M0 1"),
        ("ledger", "eval-pass", "--milestone", "M1/../M2", "--verdict", "PASS", "--commit", "HEAD"),
        ("gate", "--milestone", "M1\\2"),
    )
    for argv in commands:
        rc, _, err = run_cli_inproc(["-C", str(git_repo), *argv], capsys)
        assert rc == 2, (argv, err)
        assert "Invalid milestone ID" in err, (argv, err)
    assert (git_repo / ".dfs" / "ledger.json").read_bytes() == before


def test_gate_log_path_never_escapes_dfs_logs() -> None:
    from dfs_cli.ledger.gate import gate_log_rel

    assert gate_log_rel("M1").as_posix() == ".dfs/logs/last-gate-M1.log"
    assert gate_log_rel("M0-1").as_posix() == ".dfs/logs/last-gate-M0-1.log"
    assert gate_log_rel("D1-2").as_posix() == ".dfs/logs/last-gate-D1-2.log"
    for hostile in ("../M1", "M0/1", "..\\..\\evil", "/etc/passwd", "M 1"):
        rel = gate_log_rel(hostile)
        assert rel.parent.as_posix() == ".dfs/logs"
        assert "/" not in rel.name and "\\" not in rel.name
        assert rel.name.startswith("last-gate-") and rel.name.endswith(".log")


# ---------------------------------------------------------------------------
# Atomic `.dfs/` state writes
# ---------------------------------------------------------------------------


def test_write_text_is_atomic_lf_utf8_and_leaves_no_temp_files(tmp_path: pathlib.Path) -> None:
    from dfs_cli.common.fsio import atomic_replace, write_text

    target = tmp_path / ".dfs" / "ledger.json"
    write_text(target, '{"a": 1}\r\n')
    assert target.read_bytes() == b'{"a": 1}\n'
    atomic_replace(target, '{"a": "h\u00e9llo"}\n'.encode("utf-8"))
    assert target.read_bytes() == '{"a": "h\u00e9llo"}\n'.encode("utf-8")
    assert [p.name for p in target.parent.iterdir()] == ["ledger.json"]


def test_atomic_replace_cleans_temp_and_keeps_target_on_failure(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.common import fsio

    target = tmp_path / ".dfs" / "ledger.json"
    fsio.atomic_replace(target, b"original\n")
    monkeypatch.setattr(fsio, "_RETRY_SLEEP", 0.0)

    def boom(src: object, dst: object) -> None:
        raise OSError("simulated replace failure")

    monkeypatch.setattr(fsio.os, "replace", boom)
    with pytest.raises(OSError, match="simulated replace failure"):
        fsio.atomic_replace(target, b"replacement\n")
    assert target.read_bytes() == b"original\n"
    assert [p.name for p in target.parent.iterdir()] == ["ledger.json"]


def test_ledger_state_write_is_atomic_lf_and_temp_free(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    dfs_dir = git_repo / ".dfs"
    body = (dfs_dir / "ledger.json").read_bytes()
    assert body.endswith(b"\n") and b"\r" not in body
    assert [p.name for p in dfs_dir.iterdir() if p.name.endswith(".tmp")] == []


# ---------------------------------------------------------------------------
# Worktree and branch binding
# ---------------------------------------------------------------------------


def test_shared_dfs_across_worktrees_hard_fails(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "main_repo")
    linked = tmp_path / "linked_wt"
    assert git(repo, "worktree", "add", "-b", "feat/wt", str(linked)).returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(repo), "ledger", "init",
            "--milestones", "M1",
            "--branch", "main",
            "--test-cmd", _passing_test_cmd(),
        ],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    ledger = _read_ledger(repo)
    assert ledger["branch"] == "main"
    assert ledger["worktree_git_dir"]

    # Junction/symlink sharing simulated portably by copying the same ledger into the worktree.
    (linked / ".dfs").mkdir(parents=True, exist_ok=True)
    shutil.copy2(repo / ".dfs" / "ledger.json", linked / ".dfs" / "ledger.json")
    shared_bytes = (linked / ".dfs" / "ledger.json").read_bytes()

    commands = (
        ("gate", "--milestone", "M1"),
        ("ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"),
        ("ledger", "start", "--milestone", "M1"),
        ("ledger", "close", "--force"),
    )
    for argv in commands:
        rc, _, err = run_cli_inproc(["-C", str(linked), *argv], capsys)
        assert rc == 2, (argv, err)
        assert "[WORKTREE_MISMATCH]" in err, (argv, err)
        assert ".dfs/ must NOT be shared" in err, (argv, err)
    assert (linked / ".dfs" / "ledger.json").read_bytes() == shared_bytes


def test_cross_branch_ledger_ops_hard_fail_without_mutation(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _completed_milestone(git_repo, capsys, branch="feat/owner")
    ledger_path = git_repo / ".dfs" / "ledger.json"
    before = ledger_path.read_bytes()
    assert git(git_repo, "checkout", "main").returncode == 0

    commands = (
        ("gate", "--milestone", "M1"),
        ("ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"),
        ("ledger", "start", "--milestone", "M1"),
        ("ledger", "close"),
    )
    for argv in commands:
        rc, _, err = run_cli_inproc(["-C", str(git_repo), *argv], capsys)
        assert rc == 2, (argv, err)
        assert "[BRANCH_MISMATCH]" in err, (argv, err)
        assert "never rebound automatically" in err, (argv, err)
    assert ledger_path.read_bytes() == before
    assert _read_ledger(git_repo).get("status") != "closed"


def test_legacy_ledger_without_binding_fields_still_operates(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _completed_milestone(git_repo, capsys, branch="feat/legacy")
    data = _read_ledger(git_repo)
    data.pop("worktree_git_dir", None)
    data.pop("branch", None)
    _write_ledger(git_repo, data)

    rc_gate, out_gate, err_gate = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc_gate == 0, (out_gate, err_gate)
    rc_eval, _, err_eval = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc_eval == 0, err_eval
    rc_close, out_close, err_close = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc_close == 0, (out_close, err_close)
    assert _read_ledger(git_repo)["status"] == "closed"


# ---------------------------------------------------------------------------
# Stale `.dfs/handoff.md` advisory on `ledger close`
# ---------------------------------------------------------------------------


def test_close_advises_on_stale_handoff_branch(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _completed_milestone(git_repo, capsys, branch="feat/handoff")
    head = git(git_repo, "rev-parse", "HEAD").stdout.strip()
    handoff = git_repo / ".dfs" / "handoff.md"
    body = f"---\nhead_sha: {head}\nbranch: main\n---\n# Handoff\n"
    handoff.write_text(body, encoding="utf-8", newline="\n")

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc == 0, err
    assert "[ADVISORY]" in err
    assert "branch main != feat/handoff" in err
    assert "dfs-handoff" in err
    assert "[ADVISORY]" not in out
    # Advisory only: the handoff file is never rewritten or deleted.
    assert handoff.read_text(encoding="utf-8") == body

    rc_status, out_status, _ = run_cli_inproc(["-C", str(git_repo), "ledger", "status", "--json"], capsys)
    assert rc_status == 0
    assert json.loads(out_status)["status"] == "closed"


def test_close_advises_on_stale_handoff_sha_but_accepts_short_prefix(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _completed_milestone(git_repo, capsys, branch="feat/handoff-sha")
    head = git(git_repo, "rev-parse", "HEAD").stdout.strip()
    handoff = git_repo / ".dfs" / "handoff.md"
    handoff.write_text(
        f"---\nhead_sha: deadbee\nbranch: feat/handoff-sha\n---\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_stale, _, err_stale = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc_stale == 0, err_stale
    assert "[ADVISORY]" in err_stale
    assert "head_sha deadbee" in err_stale

    # Re-closing a sealed ledger keeps the advisory but never mutates the handoff file.
    handoff.write_text(
        f"---\nhead_sha: {head[:7]}\nbranch: feat/handoff-sha\n---\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_fresh, out_fresh, err_fresh = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc_fresh == 0, err_fresh
    assert "[ADVISORY]" not in err_fresh
    assert "status=closed" in out_fresh


def test_close_without_handoff_file_stays_quiet(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _completed_milestone(git_repo, capsys, branch="feat/no-handoff")
    rc, out, err = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc == 0, err
    assert "[ADVISORY]" not in out + err
    assert not (git_repo / ".dfs" / "handoff.md").exists()
